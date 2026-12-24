package ccore

// The store: fixed pages of records, child lists and scanner state bytes, and
// a side array of reference counts (the protocol is described at the head of
// lifetime.go). Pages never move, so a *rec or a []Handle taken from a page
// stays valid while the page lives. A page table only grows.
//
// Differences from C that this file introduces, semantics kept:
//   - C allocates every subtree with malloc/free and counts owners in each
//     subtree (C/subtree.c ts_subtree_retain, ts_subtree_release). Here the
//     parse loop counts nothing; counts are changed only when a tree is
//     published, edited, copied or released (see lifetime.go).

import (
	"fmt"
	"math/bits"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	// The page sizes. A tree holds at least one page of each kind that it uses, so they
	// are the smallest for which a large parse is as fast as with larger pages.
	recShift   = 8 // records per page: 256
	recPageLen = 1 << recShift
	recMask    = recPageLen - 1
	kidShift   = 9 // handles per child page: 512
	kidPageLen = 1 << kidShift
	kidMask    = kidPageLen - 1
	stShift    = 12 // bytes per state page: 4,096
	stPageLen  = 1 << stShift
	stMask     = stPageLen - 1

	largeBit uint32 = 1 << 31 // childrenStart of a list that has a page of its own

	inlinePages = 32 // page-table slots kept inside the store (see storeCore.recsIn)

	numKidClasses = 14 // exact sizes 1 to 8, then 16 to 512
	numStClasses  = 8  // 8, 16, ... 1,024 bytes, the most that a scanner saves (extSerializationBufferSize)
)

// Bits of a word of the side array refs. The low bits count the owners of a
// record beyond the first (0 means one owner, as a fresh node in C has
// ref_count 1). While a record of the edit allocator is free, the low bits hold
// the next free index.
//
// flagEdit marks a record, child list or state block that the edit allocator
// made. They are freed to the edit allocator's own free lists (guarded by the
// short mutex), because a copying edit never takes the lease and so cannot use
// the lease's lists; without this, every such edit would add its path records to the
// store for good (measured on the Python chain: 14 records a step, 3.6 times the
// fresh store after 10,000 edits).
const (
	flagFree  uint32 = 1 << 29 // on a free list
	flagEdit  uint32 = 1 << 28 // made by the edit allocator
	countMask uint32 = flagEdit - 1
)

// recSidePage holds the parallel reference-count word and 6-byte cold metadata
// for one record page, and the marks of a running incremental parse. Keeping them
// in one page allocation avoids adding a third page table to storeCore/Store or an
// extra presize allocation while letting [recPageLen]rec remain an exact
// 64-byte-aligned 16 KiB array.
type recSidePage struct {
	refs  [recPageLen]uint32
	meta  [recPageLen]recMeta
	marks [recPageLen / 64]recMarks
}

// recMarks are the marks of 64 records, one bit for each. An incremental parse sets
// them, and its sweep clears them before the tree is published, so they are zero
// between parses. They are not flags of the record, because then a parse that builds
// most of the tree again would have to write to every new record three more times: to
// mark it, to clear the mark, and to clear new. Here a cache line has the marks of 170
// records.
type recMarks struct {
	made     uint64 // the running parse allocated the record
	reached  uint64 // the finished tree has the record (findMulti)
	balanced uint64 // the balance step has been there
}

// marksOf returns the marks that hold h's bit, and the bit.
func (s *Store) marksOf(h Handle) (*recMarks, uint64) {
	return s.marksAt(uint32(h >> 7)), 1 << ((h >> 1) & 63)
}

// marksAt returns the marks of the records from 64*group on.
func (s *Store) marksAt(group uint32) *recMarks {
	return &s.refs[group>>(recShift-6)].marks[group&(recPageLen/64-1)]
}

var (
	recBytes     = int(reflect.TypeOf(rec{}).Size())
	recMetaBytes = int(reflect.TypeOf(recMeta{}).Size())
)

// The bytes of a page, as the ledger charges them: a record page with its side
// array of counts, a child page, a scanner-state page.
const (
	handleBytes      = 8 // unsafe.Sizeof(Handle(0))
	ptrBytes         = 8
	sliceHeaderBytes = 24
	kidPageBytes     = kidPageLen * handleBytes
)

// chargePage reserves n bytes on the ledger of this view before the page is
// taken or made. A refusal unwinds by ledgerStop (parseWith and EditWithin turn
// it into a stop); nothing was claimed then.
func (s *Store) chargePage(n int64) {
	if s.led != nil {
		if reason := s.led.reserveClassified(n); reason != reservationOK {
			panic(ledgerStop{reason: reason})
		}
	}
}

// arenaCur is one allocator's position: the page it fills and the next free
// position in it. The parse and the edit allocator each own one.
type arenaCur struct {
	recPage, recSlot int
	kidPage, kidOff  int
	stPage, stOff    int
}

func newArenaCur() arenaCur {
	return arenaCur{recPage: -1, recSlot: recPageLen, kidPage: -1, kidOff: kidPageLen, stPage: -1, stOff: stPageLen}
}

// storeCore is the part of a store that all views share.
type storeCore struct {
	// Optional child-page observational sidecar; counters guarded by mu.
	childAccount atomic.Pointer[childPageAccount]
	parseTables  *Tables    // table identity, read and cleared under lease
	mu           sync.Mutex // short mutex: page tables, pending operations
	emu          sync.Mutex // edit allocator: serializes Tree.Edit and guards ec
	// page tables (guarded by mu for growth; views hold copies of the headers)
	recs      []*[recPageLen]rec
	refs      []*recSidePage
	kids      []*[kidPageLen]Handle
	large     []*largeList
	state     [][]byte
	freeLarge []uint32

	// allocator state of the parse (guarded by the lease)
	pc arenaCur
	ec arenaCur // the edit allocator's position (guarded by emu)

	// Free records, child lists and state blocks. The parse takes the last one. They
	// are arrays and not lists through the freed memory itself: what was freed is
	// seldom in the cache, and a parse that takes its next slot from there waits for
	// that memory each time. A batch (a sweep or a drain) goes in from the highest
	// record to the lowest (flushFree), so that the next parse allocates in ascending
	// order, as a bump allocator would.
	freeRec []uint32
	freeKid [numKidClasses][]uint32
	freeSt  [numStClasses][]uint32
	batch   freeCounts // see beginFree
	sortTmp []uint32

	// The same for what the edit allocator made. These free lists do run through the
	// freed memory: an edit frees and takes few records. The free lists are guarded
	// by mu (Tree.Edit pops from them without the lease); the batches by the lease.
	editFreeRec   uint32
	editFreeKid   [numKidClasses]uint32
	editFreeSt    [numStClasses]uint32
	freedEditRecs []uint32
	freedEditSt   [numStClasses][]uint32

	// The groups of 64 records in which the running parse made one (guarded by the lease).
	// The marks of a group (marksAt) say which records.
	touched []uint32
	lease   sync.Mutex // held by a parse from its start to its exit

	// ownership: operations queued away from the lease (guarded by mu)
	pending []op
	spare   []op
	gen     uint64
	rel     []Handle // release walk stack (lease)

	// The first page-table slots live in the store itself, so a small parse
	// allocates no table; a larger one takes a table sized by presize.
	recsIn [inlinePages]*[recPageLen]rec
	refsIn [inlinePages]*recSidePage
	kidsIn [inlinePages]*[kidPageLen]Handle
	// pages claimed so far (tables may hold more pages, taken from the pool)
	nextRec, nextKid, nextState int

	// cells counts the live tree cells; a running parse counts as one more.
	cells    atomic.Int64
	ended    atomic.Bool // set under the lease when the store has ended
	poisoned atomic.Bool // a panic or a limit refusal stopped a publication, a sweep, a drain or an edit (see poisonOnPanic)
	static   bool        // immutable package-level store (NewStoppedTree); never mutated or pooled
	failure  atomic.Pointer[string]

	recLimit, countLimit, kidPageLimit atomic.Uint32
	statePageLimit                     atomic.Uint64

	hook atomic.Pointer[hookFn] // test hook (see fire)
}

// hookFn is a test hook: it is called at named points inside a drain, a sweep,
// a publication and a lease-holding statistic ("drain", "sweep", "sweep-record",
// "publish", "hold"). A test installs one on one store core, so a drain that a
// finalizer started on another store never sees it. It is nil in production.
type hookFn func(point string)

// A store is poisoned when a panic stops a publication, a sweep or a drain:
// those leave counts raised or records unfreed that nothing records. A poisoned
// store frees nothing piecemeal again; a parse that is given a tree of it
// parses afresh in a new store; its pages go back to the pool when its last
// tree is released or dropped.
//
// poisonOnPanic is deferred by publish, sweep and drain: when the function
// panics (an injected failure, or a limit refusal) it marks the store poisoned,
// records the reason and swallows the panic. A caller that has a result to give
// (ParseWith) reads the reason with failure; a drain that runs in the background
// has no caller and simply returns, so nothing in the store can terminate the
// process.
func (c *storeCore) poisonOnPanic() {
	if r := recover(); r != nil {
		c.poison(r)
	}
}

// poison marks the store poisoned and keeps the first reason.
func (c *storeCore) poison(r any) {
	reason := "store failure: "
	if le, ok := r.(*limitError); ok {
		reason += le.Error()
	} else {
		reason += fmt.Sprint("panic: ", r)
	}
	c.failure.CompareAndSwap(nil, &reason)
	c.poisoned.Store(true)
}

// failureText is the reason the store was poisoned.
func (c *storeCore) failureText() string {
	if p := c.failure.Load(); p != nil {
		return *p
	}
	return "store failure"
}

// limitError is the panic value of a store limit: the record index or the
// count of owners would not fit the 28 bits that the reference word gives them
// (a free-list link and a count share them with the flags). ParseWith turns it
// into a stop text; Tree.Edit passes it on.
type limitError struct{ what string }

func (e *limitError) Error() string { return "ccore: " + e.what }

// The limits of a store; they are fields of the store (the defaults are the
// largest values that the encodings can hold) so that a test can lower them for
// one store without touching any other.
const (
	defaultRecLimit       = countMask                   // the highest record index that may be handed out
	defaultCountLimit     = countMask                   // the highest number of owners beyond the first
	defaultKidPageLimit   = 1 << (31 - kidShift)        // child pages whose start offset does not reach largeBit
	defaultStatePageLimit = uint64(1) << (32 - stShift) // state pages whose offset fits 32 bits
)

// storeLimits are lowered limits that a Parser gives to the stores it creates
// (tests only; nil in production).
type storeLimits struct {
	rec, count, kidPages uint32
	statePages           uint64
}

func (p *Parser) applyTestLimits(c *storeCore) {
	if l := p.testLimits; l != nil {
		c.recLimit.Store(l.rec)
		c.countLimit.Store(l.count)
		c.kidPageLimit.Store(l.kidPages)
		c.statePageLimit.Store(l.statePages)
	}
}

func (c *storeCore) limitPanic(what string) { panic(&limitError{what}) }

// fire calls the store's test hook, if there is one.
func (c *storeCore) fire(point string) {
	if f := c.hook.Load(); f != nil {
		(*f)(point)
	}
}

// counters are the integrity counters of every store in the process.
var counters struct {
	shared    atomic.Int64 // new records met in two slots of one tree at publication
	double    atomic.Int64 // releases that reached a record already on the free list
	badRetain atomic.Int64 // retains that reached a record already on the free list
}

func newStoreCore() *storeCore {
	c := &storeCore{pc: newArenaCur(), ec: newArenaCur()}
	c.recs, c.refs, c.kids = c.recsIn[:0:inlinePages], c.refsIn[:0:inlinePages], c.kidsIn[:0:inlinePages]
	c.recLimit.Store(defaultRecLimit)
	c.countLimit.Store(defaultCountLimit)
	c.kidPageLimit.Store(defaultKidPageLimit)
	c.statePageLimit.Store(defaultStatePageLimit)
	return c
}

// presizeBytes is the bytes of the tables that presize makes for these counts.
func presizeBytes(recPages, kidPages int) int64 {
	var n int64
	if recPages > inlinePages {
		n += 2 * int64(recPages) * ptrBytes
	}
	if kidPages > inlinePages {
		n += int64(kidPages) * ptrBytes
	}
	return n
}

// presize gives the page tables of a store that has no page yet room for
// recPages record pages and kidPages child pages, so that the tables do not
// grow by doubling (one allocation each instead of one per doubling). The
// tables are the same slices append would have made; only their capacity
// differs. The caller holds the lease of a new store.
func (c *storeCore) presize(recPages, kidPages int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.recs) != 0 || len(c.kids) != 0 {
		return
	}
	if recPages > inlinePages {
		c.recs = make([]*[recPageLen]rec, 0, recPages)
		c.refs = make([]*recSidePage, 0, recPages)
	}
	if kidPages > inlinePages {
		c.kids = make([]*[kidPageLen]Handle, 0, kidPages)
	}
}

// Store is a reader's and a writer's view of a storeCore: copies of the page
// table headers. Every read and write of a record or a child list goes
// through its methods.
// largeList is a child list longer than a page.
type largeList struct{ h []Handle }

type Store struct {
	recs  []*[recPageLen]rec
	refs  []*recSidePage
	kids  []*[kidPageLen]Handle
	large []*largeList // lists longer than a page; the pointer is stable, so freeing a list clears what every snapshot of the table sees
	state [][]byte
	core  *storeCore
	// owner is the cell of the tree this view belongs to (nil for the parser's
	// own view). A copy of the view keeps the cell reachable, so the cell's
	// finalizer cannot run while a view of its tree exists.
	owner *cell

	fresh    bool   // the running parse is the first of a new store: every record is new, nothing is logged
	logging  bool   // the running parse logs its allocations and sets the new bit
	recLimit uint32 // cached copy of core.recLimit (copied on view/sync/beginParse) so claim/bumpRec avoid atomic loads

	nLeaf, nNode, nCopy int // records the running parse allocated, by source (statistics)
	nKids               int // handles in the child lists the running parse made (statistics)
	// led is the request account, nil outside a limited parse or EditWithin.
	led *Ledger
}

func (c *storeCore) view() Store {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Store{recs: c.recs, refs: c.refs, kids: c.kids, large: c.large, state: c.state, core: c, recLimit: c.recLimit.Load()}
}

// syncLocked refreshes the headers of s (c.mu held).
func (s *Store) syncLocked() {
	c := s.core
	s.recs, s.refs, s.kids, s.large, s.state = c.recs, c.refs, c.kids, c.large, c.state
	s.recLimit = c.recLimit.Load()
}

func (s *Store) recAt(idx uint32) *rec { return &s.recs[idx>>recShift][idx&recMask] }

func (s *Store) rec(h Handle) *rec { return &s.recs[h>>(recShift+1)][(h>>1)&recMask] }

func (s *Store) recMetaAt(idx uint32) *recMeta { return &s.refs[idx>>recShift].meta[idx&recMask] }

func (s *Store) recMeta(h Handle) *recMeta { return &s.refs[h>>(recShift+1)].meta[(h>>1)&recMask] }

// growRec adds a record page and its side page (refs + cold metadata), and
// points cur at it. The pages come from the pool one at a time, so a store
// holds exactly the pages it has claimed.
func (s *Store) growRec(cur *arenaCur) {
	c := s.core
	if s.led != nil {
		s.led.pollNext()                                 // records are most of a tree, so ask the limit about each page
		s.chargePage(int64(recPageBytes()) + 2*ptrBytes) // the page, its side page, two table entries
	}
	ticket := c.reserveFixedPage(fixedRecord)
	if ticket.active {
		defer ticket.cancel()
		c.fire("fixed-record-reserved")
	}
	pg, rf := takeRecPage()
	if pg == nil {
		pg, rf = new([recPageLen]rec), new(recSidePage)
	} else {
		*rf = recSidePage{} // a page of the pool: records are overwritten on use, counts, marks and metadata must start at zero
	}
	if ticket.active {
		c.fire("fixed-record-acquired")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// The limit is checked and the page claimed in this one section: the
	// allocators of a parse and of an edit both grow the tables, so a check
	// outside it could pass for both and the second page would pass the limit.
	// A page taken from the pool above and refused here is left to the collector.
	if uint64(len(c.recs))<<recShift > uint64(c.recLimit.Load()) { // the first index of the new page is over the limit
		c.limitPanic("record index limit reached")
	}
	first := len(c.recs) == 0
	// Grow both tables before publishing either header. If the second growth
	// panics, record and ref tables must still describe the same pages.
	recs := slices.Grow(c.recs, 1)
	if ticket.active {
		c.fire("fixed-record-table-prepared")
	}
	refs := slices.Grow(c.refs, 1)
	recs = append(recs, pg)
	refs = append(refs, rf)
	c.recs, c.refs = recs, refs
	cur.recPage, cur.recSlot = len(c.recs)-1, 0
	c.nextRec = len(c.recs)
	if first {
		c.recs[0][0] = rec{} // index 0 is Handle 0, C's NULL_SUBTREE: an empty record
		c.refs[0].meta[0] = recMeta{}
		cur.recSlot = 1
	}
	s.syncLocked()
	ticket.commitLocked()
}

// childPageAccount observes fixed child, record/ref, and state pages only. It does not enforce a
// memory budget or account for page tables, other pages, or cleanup buffers.
// It is installed under the store lease after excluding edits with emu and
// remains active until store end.
type childPageAccount struct {
	record, state         fixedPageCounts // partial extra categories, guarded by store mu
	held, pending, volume uint64
	overflow              bool
}

// childPageTicket is owned by one acquisition; canceled reservations remain
// in the monotonic volume even when no page was checked out.
type childPageTicket struct {
	c      *storeCore
	a      *childPageAccount
	gen    uint64
	active bool
}

const childPageCharge = uint64(kidPageLen) * 8

// Caller holds the store lease and neither emu nor mu. emu excludes edit-side
// tickets that started before installation. Never call during page acquisition.
func (c *storeCore) attachChildAccountUnderLease() bool {
	if !c.emu.TryLock() {
		// Test hook: the caller holds the lease, but not emu or mu.
		c.fire("child-attach-blocked")
		c.emu.Lock()
	}
	defer c.emu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended.Load() {
		return false
	}
	if c.childAccount.Load() != nil {
		return true
	}
	n := uint64(len(c.kids))
	if n > ^uint64(0)/childPageCharge {
		return false
	}
	if len(c.recs) != len(c.refs) {
		return false
	}
	rn, sn := uint64(len(c.recs)), uint64(len(c.state))
	rb, sb := uint64(recPageBytes()), uint64(stPageLen)
	if rb == 0 || rn > ^uint64(0)/rb || sn > ^uint64(0)/sb {
		return false
	}
	for _, pg := range c.state {
		if len(pg) != stPageLen {
			return false
		}
	}
	c.childAccount.Store(&childPageAccount{held: n * childPageCharge, record: fixedPageCounts{held: rn * rb}, state: fixedPageCounts{held: sn * sb}})
	return true
}
func (c *storeCore) reserveChildPage() childPageTicket {
	a := c.childAccount.Load()
	if a == nil {
		return childPageTicket{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	const max = ^uint64(0)
	if c.childAccount.Load() != a || a.overflow || c.ended.Load() || a.pending > max-childPageCharge || a.volume > max-childPageCharge || a.held > max-a.pending-childPageCharge {
		a.overflow = true
		return childPageTicket{}
	}
	a.pending += childPageCharge
	a.volume += childPageCharge
	return childPageTicket{c: c, a: a, gen: c.gen, active: true}
}
func (t *childPageTicket) cancel() {
	if !t.active {
		return
	}
	c := t.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != t.gen || c.childAccount.Load() != t.a || t.a.pending < childPageCharge {
		t.a.overflow = true
	} else {
		t.a.pending -= childPageCharge
	}
	t.active = false
}
func (t *childPageTicket) commitLocked() {
	if !t.active {
		return
	}
	c := t.c
	if c.gen != t.gen || c.childAccount.Load() != t.a || t.a.pending < childPageCharge || t.a.held > ^uint64(0)-childPageCharge {
		t.a.overflow = true
	} else {
		t.a.pending -= childPageCharge
		t.a.held += childPageCharge
	}
	t.active = false
}

// childVolumeCursor is request-owned: use from one goroutine and do not copy.
// volume includes all reservations, including canceled ones before checkout.
type childVolumeCursor struct {
	a              *childPageAccount
	gen, watermark uint64
	valid          bool
}

func (c *storeCore) childVolumeAttach() (uint64, childVolumeCursor, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.childAccount.Load()
	if a == nil || a.overflow || c.ended.Load() || a.held > ^uint64(0)-a.pending {
		return 0, childVolumeCursor{}, false
	}
	return a.held + a.pending, childVolumeCursor{a: a, gen: c.gen, watermark: a.volume, valid: true}, true
}

// finish atomically captures the last delta and invalidates this cursor.
func (p *childVolumeCursor) finish(c *storeCore) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.childAccount.Load()
	if !p.valid || a == nil || p.a != a || a.overflow || c.ended.Load() || p.gen != c.gen || a.volume < p.watermark {
		p.a = nil
		p.valid = false
		return 0, false
	}
	d := a.volume - p.watermark
	p.a = nil
	p.valid = false
	return d, true
}
func (p *childVolumeCursor) pull(c *storeCore) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.childAccount.Load()
	if !p.valid || a == nil || p.a != a || a.overflow || c.ended.Load() || p.gen != c.gen || a.volume < p.watermark {
		p.a = nil
		p.valid = false
		return 0, false
	}
	d := a.volume - p.watermark
	p.watermark = a.volume
	return d, true
}
func (s *Store) growKids(cur *arenaCur) {
	c := s.core
	if s.led != nil {
		s.chargePage(int64(kidPageBytes) + ptrBytes) // the page and its table entry
	}
	ticket := c.reserveChildPage()
	// Test hooks may run while the caller holds either the parse lease or emu;
	// they run outside mu and are not budget callbacks.
	if ticket.active {
		defer ticket.cancel()
		c.fire("child-reserved")
	}
	pg := takeKidPage() // a page of the pool: list contents are written before they are read
	if pg == nil {
		pg = new([kidPageLen]Handle)
	}
	if ticket.active {
		c.fire("child-acquired")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if uint32(len(c.kids)) >= c.kidPageLimit.Load() { // check and claim in one section (see growRec): the start offset would reach largeBit and be read as a large-list index
		c.limitPanic("child page limit reached")
	}
	first := len(c.kids) == 0
	c.kids = append(c.kids, pg)
	cur.kidPage, cur.kidOff = len(c.kids)-1, 0
	c.nextKid = len(c.kids)
	if first {
		cur.kidOff = 1 // start 0 means no list
	}
	s.syncLocked()
	ticket.commitLocked()
}

// fixedPageCounts track record/ref pairs and scanner-state pages separately.
// Observational only: table arrays, buffers, large lists and other storage are excluded.
type fixedPageCounts struct {
	held, pending, volume uint64
	overflow              bool
}
type fixedPageKind uint8

const (
	fixedRecord fixedPageKind = iota
	fixedState
)

func (a *childPageAccount) fixed(k fixedPageKind) (*fixedPageCounts, uint64) {
	switch k {
	case fixedRecord:
		return &a.record, uint64(recPageBytes())
	case fixedState:
		return &a.state, uint64(stPageLen)
	default:
		return nil, 0
	}
}

type fixedPageTicket struct {
	c      *storeCore
	a      *childPageAccount
	gen    uint64
	kind   fixedPageKind
	active bool
}

func (c *storeCore) reserveFixedPage(k fixedPageKind) fixedPageTicket {
	a := c.childAccount.Load()
	if a == nil {
		return fixedPageTicket{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	x, n := a.fixed(k)
	if x == nil {
		return fixedPageTicket{}
	}
	max := ^uint64(0)
	if c.childAccount.Load() != a || x.overflow || c.ended.Load() || n == 0 || x.pending > max-n || x.volume > max-n || x.held > max-x.pending-n {
		x.overflow = true
		return fixedPageTicket{}
	}
	x.pending += n
	x.volume += n
	return fixedPageTicket{c: c, a: a, gen: c.gen, kind: k, active: true}
}
func (t *fixedPageTicket) cancel() {
	if !t.active {
		return
	}
	c := t.c
	c.mu.Lock()
	defer c.mu.Unlock()
	x, n := t.a.fixed(t.kind)
	if x == nil {
		t.active = false
		return
	}
	if c.gen != t.gen || c.childAccount.Load() != t.a || x.pending < n {
		x.overflow = true
	} else {
		x.pending -= n
	}
	t.active = false
}
func (t *fixedPageTicket) commitLocked() {
	if !t.active {
		return
	}
	c := t.c
	x, n := t.a.fixed(t.kind)
	if x == nil {
		t.active = false
		return
	}
	if c.gen != t.gen || c.childAccount.Load() != t.a || x.pending < n || x.held > ^uint64(0)-n {
		x.overflow = true
	} else {
		x.pending -= n
		x.held += n
	}
	t.active = false
}

// fixedPageCursor is request-owned: use from one goroutine and do not copy.
type fixedPageCursor struct {
	a              *childPageAccount
	gen, watermark uint64
	kind           fixedPageKind
	valid          bool
}

func (c *storeCore) fixedPageAttach(k fixedPageKind) (uint64, fixedPageCursor, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.childAccount.Load()
	if a == nil || c.ended.Load() {
		return 0, fixedPageCursor{}, false
	}
	x, _ := a.fixed(k)
	if x == nil || x.overflow || x.held > ^uint64(0)-x.pending {
		return 0, fixedPageCursor{}, false
	}
	return x.held + x.pending, fixedPageCursor{a: a, gen: c.gen, watermark: x.volume, kind: k, valid: true}, true
}
func (p *fixedPageCursor) pull(c *storeCore, finish bool) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.childAccount.Load()
	if !p.valid || a == nil || p.a != a || c.ended.Load() || p.gen != c.gen {
		p.a = nil
		p.valid = false
		return 0, false
	}
	x, _ := a.fixed(p.kind)
	if x == nil || x.overflow || x.volume < p.watermark {
		p.a = nil
		p.valid = false
		return 0, false
	}
	d := x.volume - p.watermark
	p.watermark = x.volume
	if finish {
		p.a = nil
		p.valid = false
	}
	return d, true
}
func (s *Store) growState(cur *arenaCur) {
	c := s.core
	if s.led != nil {
		s.chargePage(int64(stPageLen) + sliceHeaderBytes) // the page and its table entry
	}
	ticket := c.reserveFixedPage(fixedState)
	if ticket.active {
		defer ticket.cancel()
		c.fire("fixed-state-reserved")
	}
	pg := takeStatePage() // a page of the pool: state bytes are written before they are read
	if pg == nil {
		pg = make([]byte, stPageLen)
	}
	if ticket.active {
		c.fire("fixed-state-acquired")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if uint64(len(c.state)) >= c.statePageLimit.Load() { // check and claim in one section: the offset would wrap past 32 bits
		c.limitPanic("scanner state page limit reached")
	}
	first := len(c.state) == 0
	c.state = append(c.state, pg)
	cur.stPage, cur.stOff = len(c.state)-1, 0
	c.nextState = len(c.state)
	if first {
		cur.stOff = 8 // offset 0 means no bytes
	}
	s.syncLocked()
	ticket.commitLocked()
}

// kidClass returns the size class of a child list of n handles (n >= 1, n <= kidPageLen).
func kidClass(n uint32) (class int, size uint32) {
	if n <= 8 {
		return int(n - 1), n
	}
	b := bits.Len32(n - 1)
	return 8 + b - 4, 1 << b
}

// kidClassSize is the size of a list of the class, in handles.
func kidClassSize(class int) int {
	if class < 8 {
		return class + 1
	}
	return 16 << (class - 8)
}

func stClass(n uint32) (class int, size uint32) {
	if n <= 8 {
		return 0, 8
	}
	b := bits.Len32(n - 1)
	return b - 3, 1 << b
}

// allocKids returns the start of a list of n handles (n >= 1). The list's
// contents are not cleared.
func (s *Store) allocKids(cur *arenaCur, n uint32, takeFree bool) uint32 {
	c := s.core
	if n > kidPageLen {
		if s.led != nil {
			s.chargePage(int64(n) * handleBytes) // a list longer than a page has an array of its own
		}
		c.mu.Lock()
		var idx uint32
		if k := len(c.freeLarge); k > 0 {
			idx = c.freeLarge[k-1]
			c.freeLarge = c.freeLarge[:k-1]
			c.large[idx].h = make([]Handle, n)
		} else {
			idx = uint32(len(c.large))
			c.large = append(c.large, &largeList{h: make([]Handle, n)})
		}
		s.syncLocked()
		c.mu.Unlock()
		return largeBit | idx
	}
	class, size := kidClass(n)
	if takeFree { // an edit must not even look: the list belongs to the parse that runs beside it
		if free := c.freeKid[class]; len(free) > 0 {
			c.freeKid[class] = free[:len(free)-1]
			return free[len(free)-1]
		}
	}
	if cur.kidPage < 0 || cur.kidOff+int(size) > kidPageLen {
		s.growKids(cur)
	}
	start := uint32(cur.kidPage)<<kidShift | uint32(cur.kidOff)
	cur.kidOff += int(size)
	return start
}

// kidSpan returns the list [start, start+n).
func (s *Store) kidSpan(start, n uint32) []Handle {
	if n == 0 { // a node without children has no list: no child page need exist yet
		return nil
	}
	if start&largeBit != 0 {
		return s.large[start&^largeBit].h[:n]
	}
	o := start & kidMask
	return s.kids[start>>kidShift][o : o+n]
}

// allocState returns the offset of n bytes of scanner state (n >= 1).
func (s *Store) allocState(cur *arenaCur, n uint32, takeFree bool) uint32 {
	c := s.core
	class, size := stClass(n)
	if takeFree { // see allocKids
		if free := c.freeSt[class]; len(free) > 0 {
			c.freeSt[class] = free[:len(free)-1]
			return free[len(free)-1]
		}
	}
	if cur.stPage < 0 || cur.stOff+int(size) > stPageLen {
		s.growState(cur)
	}
	off := uint32(cur.stPage)<<stShift | uint32(cur.stOff)
	cur.stOff += int(size)
	return off
}

// stateBytes returns the n scanner-state bytes at off.
func (s *Store) stateBytes(off, n uint32) []byte {
	if n == 0 {
		return nil
	}
	o := off & stMask
	return s.state[off>>stShift][o : o+n]
}

// pageBytes is the memory the pages of the store hold, in bytes: every record,
// refs, child and state page in the tables and every large list.
func (c *storeCore) pageBytes() int {
	if c.static {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.recs)*recPageBytes() + len(c.kids)*kidPageLen*8
	for _, pg := range c.state {
		n += len(pg)
	}
	for _, l := range c.large {
		n += len(l.h) * 8
	}
	return n
}

// claimEdit takes the next record slot of the edit allocator (the caller holds
// c.emu) and returns its handle; the record is empty until fill. It never takes
// from the parse's free list: that list belongs to the lease. An index from the
// edit free list is checked against the limit like a fresh one. The record
// exists before the storage it will own is allocated, so no other allocator can
// take its place in between.
func (s *Store) claimEdit() Handle {
	idx := s.claimEditIdx()
	*s.recAt(idx) = rec{}
	*s.recMetaAt(idx) = recMeta{}
	return Handle(idx) << 1
}

func (s *Store) claimEditIdx() uint32 {
	c := s.core
	if idx, ok := s.popEditFree(); ok {
		return idx
	}
	cur := &c.ec // the edit allocator's page belongs to the holder of emu
	if cur.recSlot == recPageLen {
		s.growRec(cur)
	}
	idx := uint32(cur.recPage)<<recShift | uint32(cur.recSlot)
	if idx > s.recLimit {
		c.limitPanic("record index limit reached")
	}
	cur.recSlot++
	s.refs[idx>>recShift].refs[idx&recMask] = flagEdit
	return idx
}

// popEditFree takes a record from the edit free list, if there is one and its
// index is within the record limit.
func (s *Store) popEditFree() (uint32, bool) {
	c := s.core
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := c.editFreeRec
	if idx == 0 {
		return 0, false
	}
	if idx > c.recLimit.Load() {
		c.limitPanic("record index limit reached")
	}
	w := &s.refs[idx>>recShift].refs[idx&recMask]
	c.editFreeRec = *w & countMask
	*w = flagEdit
	return idx, true
}

// fillEdit sets the record that claimEdit gave out.
func (s *Store) fillEdit(h Handle, r rec) { *s.recAt(uint32(h >> 1)) = r }

// addEdit is claimEdit and fillEdit for a record that owns no storage.
func (s *Store) addEdit(r rec) Handle {
	h := s.claimEdit()
	s.fillEdit(h, r)
	return h
}

// allocKidsEdit is allocKids for the edit allocator: a list of the class from
// the edit free list if there is one, else the next of the edit allocator's page.
func (s *Store) allocKidsEdit(n uint32) uint32 {
	c := s.core
	if n > kidPageLen {
		return s.allocKids(&c.ec, n, false)
	}
	class, _ := kidClass(n)
	c.mu.Lock()
	if start := c.editFreeKid[class]; start != 0 {
		c.editFreeKid[class] = uint32(s.kids[start>>kidShift][start&kidMask])
		c.mu.Unlock()
		return start
	}
	c.mu.Unlock()
	return s.allocKids(&c.ec, n, false)
}

// allocStateEdit is allocState for the edit allocator.
func (s *Store) allocStateEdit(n uint32) uint32 {
	c := s.core
	class, _ := stClass(n)
	c.mu.Lock()
	if off := c.editFreeSt[class]; off != 0 {
		pg := s.state[off>>stShift]
		o := off & stMask
		c.editFreeSt[class] = uint32(pg[o]) | uint32(pg[o+1])<<8 | uint32(pg[o+2])<<16 | uint32(pg[o+3])<<24
		c.mu.Unlock()
		return off
	}
	c.mu.Unlock()
	return s.allocState(&c.ec, n, false)
}

// isNew reports whether the running parse allocated h (the one
// test that C decides by ref_count).
func (s *Store) isNew(h Handle) bool {
	if s.fresh {
		return true
	}
	m, bit := s.marksOf(h)
	return m.made&bit != 0
}

// beginParse sets up the allocation log (the caller holds the lease).
func (s *Store) beginParse(fresh bool) {
	c := s.core
	s.fresh = fresh
	s.logging = !fresh
	s.recLimit = c.recLimit.Load()
	s.nLeaf, s.nNode, s.nCopy, s.nKids = 0, 0, 0, 0
}

// publish is step 3 of lifetime.go (the caller holds the lease): count the owners
// that the tree of the last findMulti adds, then sweep what the parse allocated
// and the tree does not reach. older holds a record of an older tree once for each
// new owner, and multi the new records with more than one.
func (s *Store) publish(older []Handle, multi map[Handle]uint32) {
	c := s.core
	defer c.poisonOnPanic()
	hk := c.hook.Load()
	countLimit := c.countLimit.Load()
	for _, h := range older {
		if hk != nil {
			(*hk)("publish") // a panic here leaves the counts raised so far, so it must poison the store
		}
		w := &s.refs[h>>(recShift+1)].refs[(h>>1)&recMask]
		if *w&flagFree != 0 { // the old tree was released under the caller: count it and leave the free record alone
			counters.badRetain.Add(1)
			continue
		}
		if *w&countMask >= countLimit {
			c.limitPanic("reference count limit reached")
		}
		*w++
	}
	s.addOwners(multi)
	s.sweep(false)
}

// addOwners gives the owners beyond the first that findMulti found for new records
// to their reference words.
func (s *Store) addOwners(multi map[Handle]uint32) {
	c := s.core
	for h, n := range multi {
		w := &s.refs[h>>(recShift+1)].refs[(h>>1)&recMask]
		if uint64(*w&countMask)+uint64(n) > uint64(c.countLimit.Load()) {
			c.limitPanic("reference count limit reached")
		}
		*w += n
		counters.shared.Add(int64(n))
	}
}

// sweep frees every record the parse allocated that the finished tree does not
// reach, and clears the marks of all. It does not touch a record that stays. A
// parse that ends without a tree passes all: it frees every record it allocated,
// reached or not, so that a panic inside the publication leaks nothing it
// allocated (the counts it had already added to older records stay raised, so
// those records are kept, never freed twice).
func (s *Store) sweep(all bool) {
	c := s.core
	defer c.poisonOnPanic()
	if c.poisoned.Load() { // a poisoned store frees nothing piecemeal
		return
	}
	c.fire("sweep")
	hk := c.hook.Load()
	c.beginFree()
	for i := len(c.touched) - 1; i >= 0; i-- { // about from the highest record to the lowest: see flushFree
		group := c.touched[i]
		m := s.marksAt(group)
		dead := m.made
		if !all {
			dead &^= m.reached
		}
		*m = recMarks{}
		for dead != 0 {
			bit := uint32(bits.Len64(dead) - 1)
			dead &^= 1 << bit
			if hk != nil {
				(*hk)("sweep-record")
			}
			idx := group<<6 | bit
			s.freeRecord(idx, s.recAt(idx), &s.refs[idx>>recShift].refs[idx&recMask])
		}
	}
	c.touched = c.touched[:0]
	s.flushFree()
}

// forgetWalk clears the marks of the last findMulti, so that another one can start.
func (s *Store) forgetWalk() {
	for _, group := range s.core.touched {
		m := s.marksAt(group)
		m.reached, m.balanced = 0, 0
	}
}

// freeRecord is the free step of C/subtree.c:601-605 ts_subtree_release: the
// record, its child list and its state bytes become free (the caller holds the
// lease). The caller has fetched the record r and its count word w.
func (s *Store) freeRecord(idx uint32, r *rec, w *uint32) {
	c := s.core
	edit := *w&flagEdit != 0
	switch {
	case r.childCount > 0:
		s.freeKidList(r.childrenStart, r.childCount, edit)
	case r.flags&heapHasExternalTokens != 0 && r.namedChildCount > 0:
		s.freeStateBytes(r.visibleDescendantCount, r.namedChildCount, edit)
	}
	if edit {
		*w = flagFree | flagEdit
		if len(c.freedEditRecs) == cap(c.freedEditRecs) {
			c.freedEditRecs = fgrow(s.led, c.freedEditRecs, 1)
		}
		c.freedEditRecs = append(c.freedEditRecs, idx)
		return
	}
	*w = flagFree
	if len(c.freeRec) == cap(c.freeRec) {
		c.freeRec = fgrow(s.led, c.freeRec, 1)
	}
	c.freeRec = append(c.freeRec, idx)
}

// freeKidList frees a child list. One that has a page of its own goes at once. A
// list of the size classes that the edit allocator made waits in its record:
// flushFreeEdit links it, in the order of the sorted records.
func (s *Store) freeKidList(start, n uint32, edit bool) {
	c := s.core
	if start&largeBit != 0 {
		idx := start &^ largeBit
		c.mu.Lock()
		c.large[idx].h = nil
		if len(c.freeLarge) == cap(c.freeLarge) {
			c.freeLarge = fgrow(s.led, c.freeLarge, 1)
		}
		c.freeLarge = append(c.freeLarge, idx)
		c.mu.Unlock()
	} else if !edit {
		class, _ := kidClass(n)
		free := c.freeKid[class]
		if c.batch.kids&(1<<class) == 0 {
			c.batch.kids |= 1 << class
			c.batch.kid[class] = len(free)
		}
		if len(free) == cap(free) {
			free = fgrow(s.led, free, 1)
		}
		free = append(free, start)
		c.freeKid[class] = free
	}
}

// pushKidList puts the small child list of the freed record r on the edit allocator's
// free list of its class.
func (s *Store) pushKidList(r *rec, head *[numKidClasses]uint32) {
	if r.childCount == 0 || r.childrenStart&largeBit != 0 {
		return
	}
	class, _ := kidClass(r.childCount)
	start := r.childrenStart
	s.kids[start>>kidShift][start&kidMask] = Handle(head[class])
	head[class] = start
}

// freeCounts are the lengths of the parse's free lists before a batch of frees. The batch
// notes the length of a list when it adds the first entry, and sets the bit of its class,
// because most batches are small and use few of the lists.
type freeCounts struct {
	rec          int
	kids, states uint32
	kid          [numKidClasses]int
	st           [numStClasses]int
}

// beginFree begins a batch of frees, and flushFree ends it.
func (c *storeCore) beginFree() {
	c.batch.rec, c.batch.kids, c.batch.states = len(c.freeRec), 0, 0
}

// flushFree puts what the batch freed in descending order of address, so that the parse
// takes the lowest first. A tree that a parse builds from freed memory then lies in memory
// in the order in which it was built, like a tree in new pages. For the child lists and
// the states that pays only when a batch frees much of a tree: a small edit would spend
// more time on sorting its lists than it saves.
func (s *Store) flushFree() {
	const sortLists = 1024 // records
	c := s.core
	s.sortFree(c.freeRec, c.batch.rec)
	if len(c.freeRec)-c.batch.rec >= sortLists {
		for set := c.batch.kids; set != 0; set &= set - 1 {
			class := bits.TrailingZeros32(set)
			s.sortFree(c.freeKid[class], c.batch.kid[class])
		}
		for set := c.batch.states; set != 0; set &= set - 1 {
			class := bits.TrailingZeros32(set)
			s.sortFree(c.freeSt[class], c.batch.st[class])
		}
	}
	s.flushFreeEdit()
}

// sortFree sorts the free list from the entry kept on, or all of it when most of it is new.
func (s *Store) sortFree(free []uint32, kept int) {
	if kept < len(free)/2 {
		kept = 0
	}
	batch := free[kept:]
	for i := 1; i < len(batch); i++ {
		if batch[i] > batch[i-1] {
			sortU32(batch, &s.core.sortTmp, s.led)
			slices.Reverse(batch)
			return
		}
	}
}

// flushFreeEdit is flushFree for what the edit allocator made; the free lists
// it feeds are guarded by mu.
func (s *Store) flushFreeEdit() {
	c := s.core
	empty := len(c.freedEditRecs) == 0
	for cl := range c.freedEditSt {
		empty = empty && len(c.freedEditSt[cl]) == 0
	}
	if empty {
		return
	}
	sortU32(c.freedEditRecs, &c.sortTmp, s.led)
	for cl := range c.freedEditSt {
		sortU32(c.freedEditSt[cl], &c.sortTmp, s.led)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.freedEditRecs) - 1; i >= 0; i-- {
		idx := c.freedEditRecs[i]
		s.refs[idx>>recShift].refs[idx&recMask] = flagFree | flagEdit | c.editFreeRec
		c.editFreeRec = idx
		s.pushKidList(s.recAt(idx), &c.editFreeKid)
	}
	c.freedEditRecs = c.freedEditRecs[:0]
	for cl := range c.freedEditSt {
		l := c.freedEditSt[cl]
		for i := len(l) - 1; i >= 0; i-- {
			off := l[i]
			pg := s.state[off>>stShift]
			o := off & stMask
			next := c.editFreeSt[cl]
			pg[o], pg[o+1], pg[o+2], pg[o+3] = byte(next), byte(next>>8), byte(next>>16), byte(next>>24)
			c.editFreeSt[cl] = off
		}
		c.freedEditSt[cl] = l[:0]
	}
}

// sortU32 sorts a in ascending order (insertion sort for tiny slices,
// slices.Sort for moderate slices to avoid radix bucket clearing, and
// 11-bit LSD radix sort for large slices; tmp is scratch).
func sortU32(a []uint32, tmp *[]uint32, led *Ledger) {
	n := len(a)
	if n < 2 {
		return
	}
	if n < 48 {
		for i := 1; i < n; i++ {
			v := a[i]
			j := i
			for ; j > 0 && a[j-1] > v; j-- {
				a[j] = a[j-1]
			}
			a[j] = v
		}
		return
	}
	if n < 1024 {
		slices.Sort(a)
		return
	}
	var max uint32
	for _, v := range a {
		if v > max {
			max = v
		}
	}
	if cap(*tmp) < n {
		*tmp = fmake[uint32](led, n)
	}
	src, dst := a, (*tmp)[:n]
	for shift := uint(0); shift < 32 && max>>shift != 0; shift += 11 {
		var cnt [2048]uint32
		for _, v := range src {
			cnt[(v>>shift)&2047]++
		}
		var pos uint32
		for i := range cnt {
			c := cnt[i]
			cnt[i] = pos
			pos += c
		}
		for _, v := range src {
			d := (v >> shift) & 2047
			dst[cnt[d]] = v
			cnt[d]++
		}
		src, dst = dst, src
	}
	if &src[0] != &a[0] {
		copy(a, src)
	}
}

func (s *Store) freeStateBytes(off, n uint32, edit bool) {
	c := s.core
	class, _ := stClass(n)
	if edit {
		if len(c.freedEditSt[class]) == cap(c.freedEditSt[class]) {
			c.freedEditSt[class] = fgrow(s.led, c.freedEditSt[class], 1)
		}
		c.freedEditSt[class] = append(c.freedEditSt[class], off)
		return
	}
	if c.batch.states&(1<<class) == 0 {
		c.batch.states |= 1 << class
		c.batch.st[class] = len(c.freeSt[class])
	}
	if len(c.freeSt[class]) == cap(c.freeSt[class]) {
		c.freeSt[class] = fgrow(s.led, c.freeSt[class], 1)
	}
	c.freeSt[class] = append(c.freeSt[class], off)
}

// Info describes the pages and the free lists of the store (a statistic for
// the memory gates, not for hot paths). It
// takes the lease, so it waits for a running parse and must not be called from
// a callback of one.
func (s *Store) Info() string {
	c := s.core
	c.lease.Lock()
	defer c.afterParse() // a release that failed TryLock while this held the lease is looked at again
	defer c.lease.Unlock()
	c.fire("hold")
	if c.ended.Load() {
		return "store ended"
	}
	c.mu.Lock()
	rp, kp, sp, lp := len(c.recs), len(c.kids), len(c.state), len(c.large)
	largeBytes := 0
	for _, l := range c.large {
		largeBytes += len(l.h) * 8
	}
	c.mu.Unlock()
	var kids [numKidClasses]int
	kidHandles := 0
	for cl := range kids {
		kids[cl] = len(c.freeKid[cl])
		kidHandles += kids[cl] * kidClassSize(cl)
	}
	return fmt.Sprintf("rec_pages=%d kid_pages=%d state_pages=%d large_lists=%d large_bytes=%d free_records=%d free_kid_lists=%v free_kid_handles=%d",
		rp, kp, sp, lp, largeBytes, len(c.freeRec), kids, kidHandles)
}

// The pool: the pages of a store that has ended wait here for the next
// parse, so that a long session of fresh parses does not allocate and zero new
// pages. A store takes one page at a time, when it claims it; it never holds a
// page it does not use. The rule that bounds the pool: it holds at most
// poolMaxBytes, pages beyond that go to the garbage collector, and a page that
// has waited more than poolIdle is dropped by a timer that runs only while the
// pool is not empty.
const poolIdle = 30 * time.Second

// poolMaxBytes is a variable so that a test can lower it.
var poolMaxBytes = 128 << 20

type recPagePair struct {
	recs *[recPageLen]rec
	refs *recSidePage
	at   int64
}

type kidPageEnt struct {
	pg *[kidPageLen]Handle
	at int64
}

type statePageEnt struct {
	pg []byte
	at int64
}

func recPageBytes() int { return int(unsafe.Sizeof([recPageLen]rec{}) + unsafe.Sizeof(recSidePage{})) }

var pool struct {
	mu    sync.Mutex
	recs  []recPagePair
	kids  []kidPageEnt
	state []statePageEnt
	bytes int
}

func takeRecPage() (*[recPageLen]rec, *recSidePage) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	n := len(pool.recs)
	if n == 0 {
		return nil, nil
	}
	e := pool.recs[n-1]
	pool.recs[n-1] = recPagePair{}
	pool.recs = pool.recs[:n-1]
	pool.bytes -= recPageBytes()
	return e.recs, e.refs
}

func takeKidPage() *[kidPageLen]Handle {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	n := len(pool.kids)
	if n == 0 {
		return nil
	}
	e := pool.kids[n-1]
	pool.kids[n-1] = kidPageEnt{}
	pool.kids = pool.kids[:n-1]
	pool.bytes -= kidPageLen * 8
	return e.pg
}

func takeStatePage() []byte {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	n := len(pool.state)
	if n == 0 {
		return nil
	}
	e := pool.state[n-1]
	pool.state[n-1] = statePageEnt{}
	pool.state = pool.state[:n-1]
	pool.bytes -= stPageLen
	return e.pg
}

// putPages gives the pages of an ended store to the pool, up to the byte bound.
func putPages(recs []*[recPageLen]rec, refs []*recSidePage, kids []*[kidPageLen]Handle, state [][]byte) {
	now := time.Now().UnixNano()
	pool.mu.Lock()
	defer pool.mu.Unlock()
	for i := range recs {
		if pool.bytes+recPageBytes() > poolMaxBytes {
			break
		}
		pool.recs = append(pool.recs, recPagePair{recs: recs[i], refs: refs[i], at: now})
		pool.bytes += recPageBytes()
	}
	for _, pg := range kids {
		if pool.bytes+kidPageLen*8 > poolMaxBytes {
			break
		}
		pool.kids = append(pool.kids, kidPageEnt{pg: pg, at: now})
		pool.bytes += kidPageLen * 8
	}
	for _, pg := range state {
		if len(pg) != stPageLen || pool.bytes+stPageLen > poolMaxBytes {
			continue
		}
		pool.state = append(pool.state, statePageEnt{pg: pg, at: now})
		pool.bytes += stPageLen
	}
	armPoolTimerLocked(now)
}

// trimPool drops every page that has waited in the pool for more than poolIdle
// at time now (nanoseconds), and arms the timer again while pages remain.
func trimPool(now int64) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	trimPoolLocked(now)
	rearmPoolTimerLocked()
}

func trimPoolLocked(now int64) {
	cutoff := now - int64(poolIdle)
	k := 0
	for k < len(pool.recs) && pool.recs[k].at < cutoff {
		pool.recs[k] = recPagePair{}
		k++
	}
	n0 := len(pool.recs)
	pool.recs = append(pool.recs[:0], pool.recs[k:]...)
	clear(pool.recs[len(pool.recs):n0])
	pool.bytes -= k * recPageBytes()
	k = 0
	for k < len(pool.kids) && pool.kids[k].at < cutoff {
		pool.kids[k] = kidPageEnt{}
		k++
	}
	n1 := len(pool.kids)
	pool.kids = append(pool.kids[:0], pool.kids[k:]...)
	clear(pool.kids[len(pool.kids):n1])
	pool.bytes -= k * kidPageLen * 8
	k = 0
	for k < len(pool.state) && pool.state[k].at < cutoff {
		pool.state[k] = statePageEnt{}
		k++
	}
	n2 := len(pool.state)
	pool.state = append(pool.state[:0], pool.state[k:]...)
	clear(pool.state[len(pool.state):n2])
	pool.bytes -= k * stPageLen
}

// endLocked ends the store (lifetime.go, step 11). The caller holds the lease and
// has seen the cell count at zero: no tree and no parse uses the pages any
// more, so they are dropped whole, without a walk. The generation rises, so an
// operation made for the old store is never applied to a new one.
func (c *storeCore) endLocked() {
	if c.ended.Load() {
		return
	}
	c.mu.Lock()
	recs, refs, kids, state := c.recs, c.refs, c.kids, c.state
	c.recs, c.refs, c.kids, c.large, c.state = nil, nil, nil, nil, nil
	c.pending, c.spare, c.freeLarge = nil, nil, nil
	c.editFreeRec = 0
	c.editFreeKid = [numKidClasses]uint32{}
	c.editFreeSt = [numStClasses]uint32{}
	c.nextRec, c.nextKid, c.nextState = 0, 0, 0
	if a := c.childAccount.Load(); a != nil {
		if a.pending != 0 {
			a.overflow = true
		}
		if a.record.pending != 0 {
			a.record.overflow = true
		}
		if a.state.pending != 0 {
			a.state.overflow = true
		}
		a.record.held = 0
		a.state.held = 0
		a.held = 0
		c.childAccount.Store(nil)
	}
	c.gen++
	c.ended.Store(true)
	c.parseTables = nil
	c.mu.Unlock()
	putPages(recs, refs, kids, state)
	// The first page-table slots live in the core (recsIn, refsIn, kidsIn). The
	// tables above alias them, and putPages has now copied the pointers, so the
	// arrays are cleared here and not before. A parser or a released tree that
	// stays reachable keeps the core; without this it would keep every page of a
	// small store alive after the pool dropped them.
	c.mu.Lock()
	clear(c.recsIn[:])
	clear(c.refsIn[:])
	clear(c.kidsIn[:])
	c.mu.Unlock()
	// The lease holder's lists of an ended store are dropped too: they can be as
	// long as the store was large, and a reachable core would keep them.
	c.rel, c.touched, c.sortTmp, c.freeRec, c.freedEditRecs = nil, nil, nil, nil, nil
	c.freeKid = [numKidClasses][]uint32{}
	c.freeSt, c.freedEditSt = [numStClasses][]uint32{}, [numStClasses][]uint32{}
}

// fixedPagesSnapshot is an observational atomic snapshot in child, record/ref,
// state order. held contains held plus pending; watermark is conservative
// reservation volume, including cancellations.
type fixedPagesSnapshot struct{ held, watermark [3]uint64 }

// fixedPagesCursor is request-owned: use from one goroutine and do not copy.
type fixedPagesCursor struct {
	a         *childPageAccount
	gen       uint64
	watermark [3]uint64
	valid     bool
}

func (c *storeCore) fixedPagesAttach() (fixedPagesSnapshot, fixedPagesCursor, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.childAccount.Load()
	if a == nil || c.ended.Load() {
		return fixedPagesSnapshot{}, fixedPagesCursor{}, false
	}
	counts := [3]fixedPageCounts{{held: a.held, pending: a.pending, volume: a.volume, overflow: a.overflow}, a.record, a.state}
	var s fixedPagesSnapshot
	for i, x := range counts {
		if x.overflow || x.held > ^uint64(0)-x.pending {
			return fixedPagesSnapshot{}, fixedPagesCursor{}, false
		}
		s.held[i] = x.held + x.pending
		s.watermark[i] = x.volume
	}
	return s, fixedPagesCursor{a: a, gen: c.gen, watermark: s.watermark, valid: true}, true
}
func (p *fixedPagesCursor) pull(c *storeCore, finish bool) ([3]uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var d [3]uint64
	a := c.childAccount.Load()
	if !p.valid || a == nil || p.a != a || c.ended.Load() || p.gen != c.gen {
		p.valid = false
		p.a = nil
		return d, false
	}
	counts := [3]fixedPageCounts{{volume: a.volume, overflow: a.overflow}, a.record, a.state}
	for i, x := range counts {
		if x.overflow || x.volume < p.watermark[i] {
			p.valid = false
			p.a = nil
			return [3]uint64{}, false
		}
		d[i] = x.volume - p.watermark[i]
	}
	for i, x := range counts {
		p.watermark[i] = x.volume
	}
	if finish {
		p.valid = false
		p.a = nil
	}
	return d, true
}

// DropPooledPages empties the page pool. The pool's retention (at most poolMaxBytes,
// pages idle for 30 s dropped) is stated, not charged to a request: a request that
// claims a pooled page is charged for it, but the page costs the heap nothing. A test
// that compares the ledger with the heap starts from an empty pool.
func DropPooledPages() {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	clear(pool.recs)
	clear(pool.kids)
	clear(pool.state)
	pool.recs, pool.kids, pool.state = pool.recs[:0], pool.kids[:0], pool.state[:0]
	pool.bytes = 0
}

// scratchBytes is the memory the store core keeps for reclamation and the allocation log,
// by capacity: the free lists, the batches of what the edit allocator freed, the sort
// scratch, the walk stack, the groups a parse touched, and the queues of operations. It
// stays with the store between requests, so a request's account starts with it.
func (c *storeCore) scratchBytes() int {
	if c == nil {
		return 0
	}
	n := (cap(c.freeRec)+cap(c.sortTmp)+cap(c.freedEditRecs)+cap(c.touched))*4 +
		cap(c.rel)*int(unsafe.Sizeof(Handle(0)))
	for i := range c.freeKid {
		n += cap(c.freeKid[i]) * 4
	}
	for i := range c.freeSt {
		n += (cap(c.freeSt[i]) + cap(c.freedEditSt[i])) * 4
	}
	c.mu.Lock()
	n += cap(c.freeLarge) * 4
	n += (cap(c.pending) + cap(c.spare)) * int(unsafe.Sizeof(op{}))
	// page tables beyond the inline slots (presize or growth made them)
	n += (max(cap(c.recs), inlinePages) + max(cap(c.refs), inlinePages) + max(cap(c.kids), inlinePages) - 3*inlinePages) * ptrBytes
	c.mu.Unlock()
	return n
}

// accountBase is what a request holds before it claims anything: the store's pages, the
// store's reclamation scratch and allocation log (scratchBytes) and every buffer of the parser.
// The account of a request (Ledger.Begin) starts with it.
func (p *Parser) accountBase() int64 {
	return int64(p.StoreBytes() + p.core.scratchBytes() + p.bufferBytes())
}
