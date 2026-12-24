package ccore

// The tree cell and the public tree object (lifetime.go, steps 4, 6, 7 and 9;
// the drain attempts, the drain and the end of the store of steps 8, 10 and 11
// are in lifetime.go and store.go).
//
// A Tree is a handle on one root in a store. The Tree points to a cell; the
// cell holds the store, the generation, the root and the released flag, and
// has no pointer back to the Tree. A finalizer on the cell therefore runs
// when the Tree and any views of it become unreachable, even when they form a
// cycle. Go 1.22 is the language version of the module, so runtime.AddCleanup
// is not available and the finalizer is runtime.SetFinalizer on the cell.

import (
	"runtime"
	"slices"
	"sync/atomic"
)

// cell is the owner of one root: one count in the store's cell count.
type cell struct {
	store          *storeCore
	gen            uint64
	root           atomic.Uint64
	released       atomic.Bool
	stateLost      bool          // immutable, see ScannerStateLost
	editing        bool          // an Edit is running on this cell (guarded by store.mu); a release then leaves the queueing of its entry to the Edit's commit
	deferred       bool          // drop met a running Edit and did not queue the release of the root; Edit queues it at its commit (guarded by store.mu)
	shortcut       *shortcutMemo // guarded by store.mu
	includedRanges *rangeArray   // immutable, guarded by store.mu
	notes          *notes        // how the parser came to the tree, or nil; immutable, guarded by store.mu
	noted          byteEdit      // the edit of the tree after those notes, or noEdit; guarded by store.mu
	local          bool          // a local reparse made this tree or one before it that it can have nodes from; immutable
}

// Local reports whether a local reparse made the tree or one before it that it can have nodes
// from. Its hidden nodes need not be those of C's reparse then. Its visible nodes differ from them
// only where C's reparse gives another tree than C's fresh parse.
func (t *Tree) Local() bool { return t.c.local }

// wholeLine reports whether an edit has to change every node on its line that depends on its
// column (planEdit). A broken tree without a local reparse has C's shape. Its next reparse
// must do what C does, so its edit must too.
func (cl *cell) wholeLine(s *Store, root Handle) bool {
	return cl.notes != nil && (cl.local || s.errorCost(root) == 0)
}

// noteEdit keeps the notes of a tree right after an edit.
func (cl *cell) noteEdit(e *editRange) {
	if cl.notes == nil {
		return
	}
	if cl.noted != noEdit {
		cl.notes = cl.notes.edited(&cl.noted)
	}
	cl.noted = byteEdit{e.start.bytes, e.oldEnd.bytes, e.newEnd.bytes}
}

// Tree is a parse result: a root in a store. Readers of a published tree take
// no lock: the Tree keeps its own copy of the page table headers, which it
// refreshes only in Edit, and a page table only grows.
type Tree struct {
	c        *cell
	rd       Store
	lastEdit int // records the last Edit created (0: it was made in place)
}

// newCell counts a new cell of the store (the caller holds the lease or a live cell of the store).
func (c *storeCore) newCell(root Handle) *cell {
	c.cells.Add(1)
	cl := &cell{store: c, gen: c.gen}
	cl.root.Store(uint64(root))
	runtime.SetFinalizer(cl, (*cell).finalize)
	return cl
}

// drop is the first half of Release and of the finalizer: in one section of
// the short mutex it tests and sets released, reads the root and queues the
// release of that root and any retained pre-edit root, except while an Edit of
// the same tree is running: then the current root's release is deferred to its commit.
// Edit and Copy test and change the root in the same mutex, so a release sees
// either the root before an edit or the root after it, never one that the edit
// has already given up. It reports whether this call released the tree.
func (cl *cell) drop() bool {
	c := cl.store
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl.released.Load() {
		return false
	}
	cl.released.Store(true)
	if cl.shortcut != nil && cl.shortcut.base != 0 {
		c.pending = append(c.pending, op{kind: opRelease, h: cl.shortcut.base, gen: cl.gen})
		cl.shortcut.base = 0
	}
	cl.shortcut = nil
	cl.includedRanges = nil
	if cl.editing {
		// A running Edit reads the records of this root. Queueing their release
		// now could let a drain on another goroutine free them under the edit, so
		// the Edit queues the release when it commits.
		cl.deferred = true
		return true
	}
	c.pending = append(c.pending, op{kind: opRelease, h: Handle(cl.root.Load()), gen: cl.gen})
	return true
}

// finalize is step 9 of lifetime.go. It runs on the one finalizer goroutine of the
// process, so it never waits for a lease and walks nothing: it appends its
// entry; if no cell is left it ends the store inline when the lease is free
// (which hands the store's pages to the pool, page by page); otherwise it starts
// one goroutine that tries the drain. A drain that fails there poisons the store
// and returns quietly.
func (cl *cell) finalize() {
	if !cl.drop() {
		return
	}
	c := cl.store
	if c.cells.Add(-1) == 0 {
		c.endIfIdle()
		return
	}
	scheduleFinalizeDrain(c)
}

// endIfIdle ends the store when the lease is free and no cell is left. A held
// lease means a parse or a drain is running; its holder ends the store (the
// exit of a parse and every round of tryDrain test the cell count again).
func (c *storeCore) endIfIdle() {
	if !c.lease.TryLock() {
		return
	}
	defer c.lease.Unlock()
	if !c.ended.Load() && c.cells.Load() == 0 {
		c.endLocked()
	}
}

// release is steps 8 and 9 of lifetime.go: Release does what the finalizer does,
// then drains on the caller's goroutine.
func (cl *cell) release() {
	if !cl.drop() {
		return
	}
	runtime.SetFinalizer(cl, nil)
	c := cl.store
	c.cells.Add(-1)
	c.tryDrain()
}

// Root is the root handle of the tree (the edited root after an Edit); 0 for a
// released tree, whose pages may be free or pooled.
func (t *Tree) Root() Handle {
	if t.c.released.Load() {
		return 0
	}
	return Handle(t.c.root.Load())
}

// emptyStore is what Reader returns for a released tree: it has no pages, and
// Root is 0, so a walker that starts at the root finds nothing.
var emptyStore Store

// stoppedErrorRoot is the handle of the immutable empty ERROR record held in
// stoppedErrorStore (index 1, Handle(1<<1)).
const stoppedErrorRoot Handle = 1 << 1

var (
	stoppedErrorRecPage [recPageLen]rec
	stoppedErrorRefPage recSidePage
	stoppedErrorStore   storeCore
)

func init() {
	stoppedErrorRecPage[1] = rec{
		symbol:     symError,
		parseState: stateNone,
		flags:      heapVisible | heapNamed,
		errorCost:  1,
	}
	stoppedErrorStore.recsIn[0] = &stoppedErrorRecPage
	stoppedErrorStore.refsIn[0] = &stoppedErrorRefPage
	stoppedErrorStore.recs = stoppedErrorStore.recsIn[:1]
	stoppedErrorStore.refs = stoppedErrorStore.refsIn[:1]
	stoppedErrorStore.nextRec = 1
	stoppedErrorStore.pc = arenaCur{recPage: 0, recSlot: 2, kidPage: -1, kidOff: kidPageLen, stPage: -1, stOff: stPageLen}
	stoppedErrorStore.ec = newArenaCur()
	stoppedErrorStore.poisoned.Store(true)
	stoppedErrorStore.static = true
}

// NewStoppedTree returns an immutable empty ERROR tree backed by a shared
// static record, used when a parse stops early (timeout, cancellation, memory
// budget, or work limit) where C returns NULL (C/parser.c:1581-1597).
// It allocates no store pages and never enters the page pool.
func NewStoppedTree() *Tree {
	cl := &cell{store: &stoppedErrorStore}
	cl.root.Store(uint64(stoppedErrorRoot))
	return &Tree{
		c: cl,
		rd: Store{
			core:  &stoppedErrorStore,
			owner: cl,
			recs:  stoppedErrorStore.recs,
			refs:  stoppedErrorStore.refs,
		},
	}
}

// Reader returns a read-only view of the tree's store.
//
// Reader contract (the same as C's for a TSTree): one Tree value may be read by
// many goroutines at the same time (Reader, Root, the accessors of a view,
// Digest and the other readers of Parser). Edit and Release of a Tree value need
// exclusive use of that value: no goroutine may read it while another edits or
// releases it. A goroutine that wants to read while another edits takes its own
// Copy and reads that. The returned view keeps the tree's cell reachable, also
// when the caller copies the Store value, so the cell's finalizer cannot run
// while a view exists. A view, the handles read through it and every slice its
// accessors returned are valid until the owning tree is edited or released; a
// caller that needs them longer reads an unedited Copy. No lock is taken on the
// read path.
//
// For a released tree it returns an empty store: its accessors that index a
// page (Symbol, Size, Children of a heap handle) panic, so a walker must test
// the tree's Root first (Root is 0 for a released tree) and not walk from it;
// accessors that decode an inline handle, and ExtState(0), do not index pages.
func (t *Tree) Reader() *Store {
	if t.c.released.Load() {
		return &emptyStore
	}
	return &t.rd
}

// StoreFailure is the reason the store of the tree was poisoned (a panic or a
// limit refusal in a publication, a sweep, a drain or an edit), or "" if it was
// not. A poisoned store frees nothing piecemeal; it is a failure that no
// caller could receive (an exit drain, a finalizer), so tests and gates ask.
func (t *Tree) StoreFailure() string {
	if t.c.store.static || !t.c.store.poisoned.Load() {
		return ""
	}
	return t.c.store.failureText()
}

// Released reports whether the tree has been released.
func (t *Tree) Released() bool { return t.c.released.Load() }

// PageBytes is the memory the pages of the tree's store hold, in bytes (0 once the
// store has ended). It is the base of the ledger of an EditWithin.
func (t *Tree) PageBytes() int { return t.c.store.pageBytes() }

// LastEditRecords is the number of records the last Edit of this tree created. It
// is 0 for an edit that was made in place.
func (t *Tree) LastEditRecords() int { return t.lastEdit }

// Release is C ts_tree_delete (C/tree.c): it gives up the tree's ownership of
// its root, and clears the Tree's view of the store's pages (once no Edit of
// this Tree is running; a running Edit clears it at its commit), so that a
// released Tree that stays reachable holds no page. A second call does nothing.
//
// Release needs exclusive use of this Tree value, like Edit: no goroutine may
// read it (Reader, Root and the accessors of a view taken from it) while it is
// released. A goroutine that reads while another goroutine edits or releases
// takes its own Copy first and reads that.
func (t *Tree) Release() {
	c := t.c.store
	if c.static {
		t.c.released.Store(true)
		t.rd = Store{}
		return
	}
	defer func() { // also when the release panics in a place that is not guarded
		c.mu.Lock()
		if t.c.released.Load() && !t.c.editing {
			t.rd = Store{}
		}
		c.mu.Unlock()
	}()
	t.c.release()
}

// Copy returns a tree with the same root (C ts_tree_copy). It queues one
// retain of the root. Copy may run while other goroutines read this Tree value
// (the reader contract is at Reader); it is the way to get a Tree of one's own
// for reading while another goroutine edits or releases this one. The range
// snapshot is immutable and may be shared. An edit installs a new snapshot.
func (t *Tree) Copy() *Tree {
	c := t.c.store
	if c.static {
		if t.c.released.Load() {
			return nil
		}
		return NewStoppedTree()
	}
	c.mu.Lock() // the test of released, the read of the root and the queued retain are one section
	defer c.mu.Unlock()
	if t.c.released.Load() {
		return nil
	}
	root := Handle(t.c.root.Load())
	n := &Tree{c: c.newCell(root), rd: t.rd}
	n.rd.owner = n.c
	n.c.gen, n.c.stateLost = t.c.gen, t.c.stateLost
	n.c.includedRanges = t.c.includedRanges
	n.c.notes, n.c.noted, n.c.local = t.c.notes, t.c.noted, t.c.local
	c.pending = append(c.pending, op{kind: opRetain, h: root, gen: t.c.gen})
	if t.c.shortcut != nil {
		memo := *t.c.shortcut
		n.c.shortcut = &memo
		if memo.base != 0 {
			c.pending = append(c.pending, op{kind: opRetain, h: memo.base, gen: t.c.gen})
		}
	}
	runtime.KeepAlive(t) // t's finalizer must not run before the retain is queued
	return n
}

// ScannerStateLost reports whether a scanner did not save all of its state
// (ExtScan.CheckpointIncomplete) in the parse that made this tree, or in the parse of an
// older tree that this one was made from. C goes on with the saved part, and so does the
// core. What such a scanner returns can depend on more than the saved part, so a reparse
// need not give the tree of a fresh parse.
func (t *Tree) ScannerStateLost() bool { return t.c.stateLost }

// IncludedRanges returns an owned copy of the explicit ranges of this tree.
func (t *Tree) IncludedRanges() []Range {
	c := t.c.store
	c.mu.Lock()
	defer c.mu.Unlock()
	if t.c.includedRanges == nil {
		return nil
	}
	return slices.Clone([]Range(*t.c.includedRanges))
}

// Edit is C ts_tree_edit. It writes into the records of the tree when no other
// tree shares the nodes that it changes (EditInPlace), and copies them if one
// does (lifetime.go, step 6). It never waits for a parse. Its cost is the length
// of the path to the changed text and of the child lists on it.
//
// Edit needs exclusive use of this Tree value (see Reader); the store-level
// handling below keeps the store consistent if a Release of the same Tree
// overlaps, but readers of this Tree value are not protected from the Edit.
//
// A copying Edit queues the retains and the release of the old root and sets
// the cell's root. It takes no lease and drains nothing (but see the last case
// below), and the records published earlier are not written. While it runs it
// holds one count in the store's cell count and marks the cell as editing, so
// that a Release of the same tree on another goroutine neither ends the store
// (and hands its pages to another document) nor queues the release of the root
// the edit is reading; the Edit does both at its commit. If a Release ran
// meanwhile, the Edit queues the release of the edit's new root and of the old
// root at its commit and drains them itself, once, after it has let go of its
// locks.
func (t *Tree) Edit(e Edit) {
	if t.c.store.static {
		return
	}
	if !t.EditInPlace(e) {
		t.editWith(e, nil)
	}
}

// EditInPlace makes the edit in the records of the tree and reports true. C
// does the same with the nodes that no other tree shares. It first applies what
// is queued in the store, so that the counts of owners are exact. The edit adds
// no page to the store. EditInPlace refuses, and has then changed nothing in the
// tree, when
//   - a parse or a drain runs in the store, or another goroutine has queued an
//     operation meanwhile;
//   - a node that the edit changes has a second owner;
//   - a leaf outgrows its handle and no page has a free slot for its record, or
//     two leaves do (planEdit);
//   - the next parse may want the tree from before the edit for a shortcut
//     (shortcutMemo.serves);
//   - the tree is released, or its store is poisoned.
//
// The whole edit is one section of the short mutex under the lease, so a Copy or
// a Release on another goroutine meets the tree from before the edit or from
// after it. Like Edit, it needs exclusive use of this Tree value.
func (t *Tree) EditInPlace(e Edit) bool {
	c, cl := t.c.store, t.c
	if c.static || !c.lease.TryLock() {
		return false
	}
	defer c.afterParse() // a Release that failed TryLock while this held the lease is looked at again
	defer c.lease.Unlock()
	if c.ended.Load() {
		return false
	}
	if c.cells.Load() == 0 {
		c.endLocked()
		return false
	}
	if c.hasPending() {
		v := c.view()
		v.drain()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	root := Handle(cl.root.Load())
	if cl.released.Load() || cl.editing || len(c.pending) != 0 || c.poisoned.Load() || root == 0 || root&1 != 0 {
		return false
	}
	edit, memo := e.lengths(), cl.shortcut
	if memo != nil && (memo.base != 0 || memo.edits == 0 && memo.serves(&edit)) {
		return false
	}
	var buf [editStepsOnStack]editStep
	steps, grown, ok := t.rd.planEdit(buf[:0], root, edit, true, cl.wholeLine(&t.rd, root))
	if !ok {
		return false
	}
	if grown != 0 {
		st := &steps[grown]
		if st.h = t.rd.addWithoutPage(t.rd.grownLeaf(st)); st.h == 0 {
			return false
		}
	}
	t.rd.writePlan(steps)
	t.lastEdit = 0
	cl.noteEdit(&edit)
	if memo != nil {
		memo.edits++
		memo.src, memo.patches, memo.patchBytes = nil, nil, 0
	}
	if cl.includedRanges != nil {
		cl.includedRanges = editIncludedRanges(cl.includedRanges, edit, nil)
	}
	return true
}

// lengths is the edit in the lengths of the store.
func (e *Edit) lengths() editRange {
	return editRange{
		start:  Length{bytes: e.StartByte, row: e.StartRow, col: e.StartCol},
		oldEnd: Length{bytes: e.OldEndByte, row: e.OldEndRow, col: e.OldEndCol},
		newEnd: Length{bytes: e.NewEndByte, row: e.NewEndRow, col: e.NewEndCol},
	}
}

// EditWithin is the copying Edit with the pages that it claims reserved on led
// (nil: no limit) before they are claimed. It returns false when the ledger
// refuses a reservation. A refusal after the edit begins to allocate poisons the
// store; a refusal before the edit begins leaves it unchanged. led is not used
// after the call.
func (t *Tree) EditWithin(e Edit, led *Ledger) (ok bool) {
	if t.c.store.static {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			if _, stop := r.(ledgerStop); !stop {
				panic(r)
			}
			ok = false
		}
	}()
	t.editWith(e, led)
	return true
}

func (t *Tree) editWith(e Edit, led *Ledger) {
	c := t.c.store
	var counted, releasedMeanwhile bool
	// The edit's count is lowered after emu is let go: ending the store or
	// draining takes the lease, which comes before emu in the lock order. The
	// defer also runs when the edit panics, so that a panic leaves no count behind.
	defer func() {
		if !counted {
			return
		}
		if c.cells.Add(-1) == 0 { // the edit held the last count of a store whose trees were all released
			c.endIfIdle()
		} else if releasedMeanwhile {
			c.tryDrain() // the only case in which an Edit drains: it queued entries that no other release or parse is sure to ask for
		}
	}()
	t.edit(e, led, &counted, &releasedMeanwhile)
}

// edit does the work of a copying Edit under emu. It sets *counted once the edit holds
// its count in the cell count (the caller lowers it, also after a panic), and
// *releasedMeanwhile when a Release of the tree ran during the edit. If the
// edit stops before its commit (a panic in the hook or in copyPlan), it
// clears the editing mark and, when a Release was deferred, queues the release
// of the old root, which the tree still holds. Records that a panicking
// copyPlan had already made are not freed.
func (t *Tree) edit(e Edit, led *Ledger, counted, releasedMeanwhile *bool) {
	c := t.c.store
	cl := t.c
	c.emu.Lock()
	defer c.emu.Unlock()
	c.mu.Lock()
	if cl.released.Load() { // a released tree owns nothing: editing it would queue a release of a root that others own
		c.mu.Unlock()
		return
	}
	if led != nil && cl.shortcut != nil {
		bytes := cl.shortcut.retainedBytes()
		c.mu.Unlock()
		if reason := led.reserveClassified(bytes); reason != reservationOK {
			panic(ledgerStop{reason: reason})
		}
		c.mu.Lock()
		if cl.released.Load() {
			c.mu.Unlock()
			return
		}
	}
	included := cl.includedRanges
	cl.editing = true
	c.cells.Add(1)
	*counted = true
	c.mu.Unlock()
	committed, armed := false, false
	defer func() {
		if committed {
			return
		}
		r := recover()
		if armed && r != nil {
			// The edit failed after it began to allocate and before its new records
			// were owned and published: the records it made (and the child lists or
			// state bytes they own) are not tracked, so the store is poisoned; its
			// pages return when its last tree goes. The failure goes on to the
			// caller of Edit (a panic of its own is not turned into a result: Edit
			// has none).
			c.poison(r)
		}
		c.mu.Lock()
		cl.editing = false
		if cl.deferred {
			cl.deferred = false
			c.pending = append(c.pending, op{kind: opRelease, h: Handle(cl.root.Load()), gen: cl.gen})
			*releasedMeanwhile = true
		}
		if cl.released.Load() {
			t.rd = Store{}
		}
		c.mu.Unlock()
		if r != nil {
			panic(r)
		}
	}()
	old := Handle(cl.root.Load()) // only Edit changes the root, and emu serializes Edits
	s := &t.rd
	if led != nil { // an edit without a ledger writes nothing here: Release writes t.rd under c.mu
		c.mu.Lock()
		s.led = led
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			s.led = nil
			c.mu.Unlock()
		}()
	}
	c.mu.Lock() // the edit allocator's current pages may have been added after this tree's headers were taken
	s.syncLocked()
	line := cl.wholeLine(s, old)
	c.mu.Unlock()
	c.fire("edit")
	span := e.lengths()
	if included != nil {
		included = editIncludedRanges(included, span, led)
	}
	var stepsBuf [editStepsOnStack]editStep
	steps, _, _ := s.planEdit(stepsBuf[:0], old, span, false, line)
	armed = true // from the first subtree allocation until publication, a failure poisons the store
	t.lastEdit = s.copyPlan(steps)
	root := old
	var opsBuf [64]op
	var ops []op
	if len(steps) > 0 {
		root = steps[0].h
		c.fire("edit-retain")
		ops = s.retainShared(steps, cl.gen, opsBuf[:0])
	}
	t.commitEdit(old, root, ops, span, included, releasedMeanwhile, &committed)
}

// commitEdit is the end of an edit: in one section of the short mutex it queues
// the operations, publishes the new root and clears the editing mark. The unlock
// is deferred, so a failure inside leaves the mutex free; *committed is set last,
// after everything is published, so a failure before that point is handled as a
// failed edit (poisoned store, editing mark cleared) by the caller's defer.
func (t *Tree) commitEdit(old, root Handle, ops []op, edit editRange, included *rangeArray, releasedMeanwhile, committed *bool) {
	c, cl, s := t.c.store, t.c, &t.rd
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fire("edit-commit")
	meanwhile := cl.released.Load()
	keepOld := false
	if m := cl.shortcut; m != nil && !meanwhile {
		m.edits++
		if m.edits == 1 && root != old {
			m.base = old
			m.edit = edit
			keepOld = true
		} else {
			if m.base != 0 {
				ops = append(ops, op{kind: opRelease, h: m.base, gen: cl.gen})
				m.base = 0
			}
			m.src = nil
			m.patches = nil
			m.patchBytes = 0
		}
	}
	switch {
	case root == old: // nothing changed
		if cl.deferred { // released while the edit ran: the release of the root that drop deferred
			ops = append(ops, op{kind: opRelease, h: old, gen: cl.gen})
		}
	case meanwhile: // the edit's new root is thrown away: release it (this frees its path again), and the old one
		ops = append(ops, op{kind: opRelease, h: root, gen: cl.gen}, op{kind: opRelease, h: old, gen: cl.gen})
	case !keepOld:
		ops = append(ops, op{kind: opRelease, h: old, gen: cl.gen})
	}
	c.pending = append(c.pending, ops...)
	s.syncLocked()
	if !meanwhile {
		cl.includedRanges = included
		cl.noteEdit(&edit)
	}
	if root != old && !meanwhile {
		cl.root.Store(uint64(root))
	}
	if meanwhile {
		t.rd = Store{} // the Release that ran meanwhile left the view to the edit
	}
	cl.editing = false
	cl.deferred = false
	*releasedMeanwhile = meanwhile
	*committed = true
}
