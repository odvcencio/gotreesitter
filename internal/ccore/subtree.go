package ccore

import (
	"encoding/binary"
	"fmt"
	"io"
)

// Subtree records and the Store (C/subtree.c, C/subtree.h).

// rec is the hot 64-byte portion of C SubtreeHeapData (without ref_count).
// Keeping rec at exactly 64 bytes aligns every record to a single CPU cache
// line (two records per 128-byte Apple Silicon line, zero straddling) and lets
// page indexing compile to a single shift (idx<<6). The 6 cold metadata bytes
// live in a parallel [recPageLen]recMeta page that balance and findMultiBits
// never touch.
type rec struct { // C SubtreeHeapData without ref_count (hot 64 bytes)
	padding, size          Length
	lookaheadBytes         uint32
	errorCost              uint32
	childCount             uint32
	childrenStart          uint32
	visibleChildCount      uint32
	namedChildCount        uint32
	visibleDescendantCount uint32
	dynamicPrecedence      int32
	symbol                 Symbol
	parseState             uint16
	flags                  uint16
	repeatDepth            uint16
}

// recMeta holds the 6 cold metadata bytes of an internal subtree record.
type recMeta struct {
	productionID    uint16
	firstLeafSymbol Symbol
	firstLeafState  uint16
}

// claim takes a record slot for the running parse and returns its handle
// (lifetime.go, step 1). While a parse logs (an incremental parse) it takes from
// the free list first, sets the new bit, logs what it took and leaves an empty
// record in the slot, so that the sweep of an aborted parse finds and frees it;
// otherwise it bumps. A record that will own storage (a child list, scanner-state
// bytes) is claimed before that storage is allocated and filled afterwards (fill):
// the slot is the parse's own from the claim on, so no other allocator can take
// its place, and a refusal of the storage leaves an empty record, never storage
// that no record owns. An index from the free list is checked against the record
// limit like a bumped one.
func (s *Store) claim() Handle {
	c := s.core
	if !s.logging { // a fresh parse: bump into the current page; the store is dropped if the parse fails, so the slot is not written
		cur := &c.pc
		if cur.recSlot < recPageLen {
			idx := uint32(cur.recPage)<<recShift | uint32(cur.recSlot)
			if idx > s.recLimit {
				c.limitPanic("record index limit reached")
			}
			cur.recSlot++
			return Handle(idx) << 1
		}
		return Handle(s.bumpRec(cur)) << 1
	}
	var idx uint32
	if idx = c.freeRec; idx != 0 {
		if idx > s.recLimit {
			c.limitPanic("record index limit reached")
		}
		// The record is logged as taken before it leaves the free list. A
		// refused reservation of room in the log then leaves the free list as it
		// was, and the abort sweep, which finds taken records only through the
		// log, cannot lose the slot. Nothing between the log entry and the
		// unlinking can fail.
		if len(c.taken) == cap(c.taken) {
			c.taken = grow(s.lg(), c.taken, 1)
		}
		c.taken = append(c.taken, idx)
		w := &s.refs[idx>>recShift].refs[idx&recMask]
		c.freeRec = *w & countMask
		*w = 0 // a record taken from the free list has one owner
	} else {
		cur := &c.pc
		if cur.recSlot == recPageLen {
			s.closeSpan()
			s.growRec(cur)
			c.spanFirst = cur.recSlot
		}
		idx = s.bumpRec(cur)
	}
	*s.recAt(idx) = rec{flags: heapNew}
	*s.recMetaAt(idx) = recMeta{}
	return Handle(idx) << 1
}

// fill sets the record that claim gave out.
func (s *Store) fill(h Handle, r rec) {
	if s.logging {
		r.flags |= heapNew
	}
	*s.recAt(uint32(h >> 1)) = r
}

// add is claim and fill for a record that owns no storage.
func (s *Store) add(r rec) Handle {
	h := s.claim()
	s.fill(h, r)
	return h
}

// bumpRec takes the next slot of cur's page.
func (s *Store) bumpRec(cur *arenaCur) uint32 {
	if cur.recSlot == recPageLen {
		s.growRec(cur)
	}
	idx := uint32(cur.recPage)<<recShift | uint32(cur.recSlot)
	if idx > s.recLimit {
		s.core.limitPanic("record index limit reached")
	}
	cur.recSlot++
	return idx
}

// addKids copies a child list into the store and returns its start (0 for no children).
func (s *Store) addKids(children []Handle) uint32 {
	n := uint32(len(children))
	if n == 0 {
		return 0
	}
	if s.led != nil {
		s.nKids += int(n)
	}
	c := s.core
	if n == 2 {
		if s.logging {
			if start := c.freeKid[1]; start != 0 {
				pg := s.kids[start>>kidShift]
				o := start & kidMask
				c.freeKid[1] = uint32(pg[o])
				pg[o] = children[0]
				pg[o+1] = children[1]
				return start
			}
		}
		if cur := &c.pc; cur.kidPage >= 0 && cur.kidOff+2 <= kidPageLen {
			o := cur.kidOff
			pg := s.kids[cur.kidPage]
			pg[o] = children[0]
			pg[o+1] = children[1]
			cur.kidOff = o + 2
			return uint32(cur.kidPage)<<kidShift | uint32(o)
		}
	} else if n == 1 {
		if s.logging {
			if start := c.freeKid[0]; start != 0 {
				pg := s.kids[start>>kidShift]
				o := start & kidMask
				c.freeKid[0] = uint32(pg[o])
				pg[o] = children[0]
				return start
			}
		}
		if cur := &c.pc; cur.kidPage >= 0 && cur.kidOff+1 <= kidPageLen {
			o := cur.kidOff
			s.kids[cur.kidPage][o] = children[0]
			cur.kidOff = o + 1
			return uint32(cur.kidPage)<<kidShift | uint32(o)
		}
	} else if cur := &c.pc; n <= 8 && !s.logging && cur.kidPage >= 0 && cur.kidOff+int(n) <= kidPageLen { // a fresh parse: lists of 1 to 8 handles have exact size classes
		o := cur.kidOff
		copy(s.kids[cur.kidPage][o:o+int(n)], children)
		cur.kidOff += int(n)
		return uint32(cur.kidPage)<<kidShift | uint32(o)
	}
	start := s.allocKids(&c.pc, n, s.logging)
	copy(s.kidSpan(start, n), children)
	return start
}

// copyKids copies the child list [start, start+n) and returns the copy's start.
func (s *Store) copyKids(start, n uint32) uint32 {
	if n == 0 {
		return 0
	}
	if s.led != nil {
		s.nKids += int(n)
	}
	at := s.allocKids(&s.core.pc, n, s.logging)
	copy(s.kidSpan(at, n), s.kidSpan(start, n))
	return at
}

// recWatermark is the index the next bumped record gets: records below it
// existed before the parse that is starting. A page that is full has slot
// recPageLen, which is the first bit of the page number: the two are added, not
// or-ed.
func (s *Store) recWatermark() uint32 {
	if s.core == nil {
		return 0
	}
	cur := &s.core.pc
	if cur.recPage < 0 {
		return 0
	}
	return uint32(cur.recPage)<<recShift + uint32(cur.recSlot)
}

// allocatedRecords is the number of record slots the store has handed out.
func (s *Store) allocatedRecords() int {
	w := int(s.recWatermark())
	if w == 0 {
		return 0
	}
	return w - 1
}

// capBytes is the memory the pages hold, in bytes (a statistic, not C's).
func (s *Store) capBytes() int {
	if s.core == nil {
		return 0
	}
	return s.core.pageBytes()
}

// arenaUse returns the page bytes held and the bytes reachable from root.
func (s *Store) arenaUse(root Handle) (used, reachable int) {
	const kidBytes = 8
	used = s.core.pageBytes()
	seen := make(map[Handle]bool)
	stack := []Handle{root}
	for len(stack) > 0 {
		h := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if h == 0 || h&1 != 0 || seen[h] {
			continue
		}
		seen[h] = true
		r := s.rec(h)
		reachable += recBytes + int(r.childCount)*kidBytes
		stack = append(stack, s.kidSpan(r.childrenStart, r.childCount)...)
	}
	return used, reachable
}

// liveRecords counts the record slots of the store that are in use: every slot
// the parse and edit allocators have handed out, minus the slots on their free
// lists. Unlike pageBytes it does not move in steps of a whole page, so a store
// bound on it measures retention, not page rounding. The caller holds no lock;
// it takes the lease and the edit lock as Store.Info does.
func (c *storeCore) liveRecords() int {
	if c.static {
		return 0
	}
	c.lease.Lock()
	defer c.afterParse()
	defer c.lease.Unlock()
	c.emu.Lock()
	defer c.emu.Unlock()
	if c.ended.Load() {
		return 0
	}
	v := c.view()
	cur, ecur := &c.pc, &c.ec
	n := 0
	for pg := 0; pg < c.nextRec; pg++ {
		k := recPageLen // a page that is not the current page of an allocator is full
		if pg == cur.recPage {
			k = cur.recSlot
		} else if pg == ecur.recPage {
			k = ecur.recSlot
		}
		n += k
	}
	if n > 0 {
		n-- // index 0 is Handle 0, never handed out
	}
	for i := c.freeRec; i != 0; i = v.refs[i>>recShift].refs[i&recMask] & countMask {
		n--
	}
	for i := c.editFreeRec; i != 0; i = v.refs[i>>recShift].refs[i&recMask] & countMask {
		n--
	}
	return n
}

// hashArena writes every record, child handle and state byte the parse has
// used to w (determinism checks). The caller holds the lease and emu.
func (s *Store) hashArena(w io.Writer) {
	c := s.core
	var b [8]byte
	cur, ecur := &c.pc, &c.ec // the caller holds the lease and emu
	for pg := 0; pg < c.nextRec; pg++ {
		n := recPageLen // a page that is not the current page of an allocator is full
		if pg == cur.recPage {
			n = cur.recSlot
		} else if pg == ecur.recPage {
			n = ecur.recSlot // slots past it hold stale records of a pooled page
		}
		for i := 0; i < n; i++ {
			r := &s.recs[pg][i]
			if s.refs[pg].refs[i]&flagFree != 0 {
				continue // a free record: its contents are stale
			}
			fmt.Fprintf(w, "%v%v", *r, s.refs[pg].meta[i])
			if r.childCount > 0 {
				for _, k := range s.kidSpan(r.childrenStart, r.childCount) {
					binary.LittleEndian.PutUint64(b[:], uint64(k))
					w.Write(b[:])
				}
			} else if r.flags&heapHasExternalTokens != 0 && r.namedChildCount > 0 {
				w.Write(s.stateBytes(r.visibleDescendantCount, r.namedChildCount))
			}
		}
	}
}

// Read accessors for adapters and tests. They read through the view they are
// called on; a handle is valid while the tree it came from is held and not
// edited or released by the goroutine that owns it (see Tree.Reader).
func (p *Store) Symbol(h Handle) Symbol     { return p.symbol(h) }
func (p *Store) ParseState(h Handle) uint16 { return p.parseState(h) }
func (p *Store) Visible(h Handle) bool      { return p.visible(h) }
func (p *Store) Named(h Handle) bool        { return p.named(h) }
func (p *Store) Extra(h Handle) bool        { return p.extra(h) }
func (p *Store) Missing(h Handle) bool      { return p.missing(h) }
func (p *Store) HasChanges(h Handle) bool   { return p.hasChanges(h) }
func (p *Store) Padding(h Handle) Length    { return p.padding(h) }
func (p *Store) Size(h Handle) Length       { return p.size(h) }
func (p *Store) ChildCount(h Handle) uint32 { return p.childCount(h) }

// Children returns the child list of h. The slice points into a page: it is
// valid until the tree that the view belongs to is edited or released (see
// Tree.Reader); the caller must not write it.
func (p *Store) Children(h Handle) []Handle {
	if h&1 != 0 {
		return nil
	}
	return p.children(h)
}
func (p *Store) ErrorCost(h Handle) uint32 { return p.errorCost(h) }

// VisibleDescendants is how many visible nodes are below h.
func (p *Store) VisibleDescendants(h Handle) uint32 { return p.visibleDescendants(h) }

// VisibleChildCount is C ts_subtree_visible_child_count (C/subtree.h:323): the
// visible children of h, with hidden children counted through. It is 0 for a leaf:
// a leaf with scanner state stores other data in the field (C reads it only when
// child_count > 0).
func (p *Store) VisibleChildCount(h Handle) uint32 {
	if h&1 != 0 || h == 0 {
		return 0
	}
	r := p.rec(h)
	if r.childCount == 0 {
		return 0
	}
	return r.visibleChildCount
}

// NamedChildCount is the count that C ts_node_named_child_count reads (C/node.c:795):
// named_child_count, 0 for a leaf (see VisibleChildCount).
func (p *Store) NamedChildCount(h Handle) uint32 {
	if h&1 != 0 || h == 0 {
		return 0
	}
	r := p.rec(h)
	if r.childCount == 0 {
		return 0
	}
	return r.namedChildCount
}

// ProductionID is C ts_subtree_production_id (C/subtree.h:343): the production
// that built h, and 0 for any record with no children.
func (p *Store) ProductionID(h Handle) uint16 {
	if h&1 != 0 || h == 0 {
		return 0
	}
	r := p.rec(h)
	if r.childCount == 0 {
		return 0
	}
	return p.recMeta(h).productionID
}

// DynamicPrecedence is the dynamic precedence of h (C: ts_subtree_dynamic_precedence).
func (p *Store) DynamicPrecedence(h Handle) int32 { return p.dynPrec(h) }

// DependsOnColumn is C's Subtree.depends_on_column.
func (p *Store) DependsOnColumn(h Handle) bool { return p.dependsOnColumn(h) }

// ChildSlots returns where the child list of h starts and how many handles it
// holds. start is a slot key: the position of the first handle in the child
// pages, or, when the list is longer than a page, the index of the list with
// the top bit set (see LargeSlot). n is 0 for a leaf.
func (p *Store) ChildSlots(h Handle) (start, n uint32) {
	if h&1 != 0 || h == 0 {
		return 0, 0
	}
	r := p.rec(h)
	return r.childrenStart, r.childCount
}

// HandleAt returns the handle in a slot of a list that is not large.
func (p *Store) HandleAt(slot uint32) Handle { return p.kids[slot>>kidShift][slot&kidMask] }

// ChildHandle returns child i of the list that starts at start and has n handles.
func (p *Store) ChildHandle(start, n, i uint32) Handle {
	if start&largeBit != 0 {
		return p.large[start&^largeBit].h[i]
	}
	return p.kids[(start+i)>>kidShift][(start+i)&kidMask]
}

// LargeSlot reports whether a list start (see ChildSlots) names a list that
// has a page of its own.
func LargeSlot(start uint32) bool { return start&largeBit != 0 }

// ExtState returns the scanner-state bytes of a heap leaf that has external
// tokens (C ts_subtree_external_scanner_state); nil for any other handle. The
// slice points into a page and is valid until the tree that the view belongs to
// is edited or released (see Tree.Reader); the caller must not write it.
func (p *Store) ExtState(h Handle) []byte {
	if h == 0 || h&1 != 0 {
		return nil
	}
	r := p.rec(h)
	if r.flags&heapHasExternalTokens == 0 || r.childCount != 0 {
		return nil
	}
	return p.stateBytes(r.visibleDescendantCount, r.namedChildCount)
}

func (p *Store) symbol(h Handle) Symbol {
	if h&1 != 0 {
		return Symbol((h >> 8) & 0xff)
	}
	return p.rec(h).symbol
}

func (p *Store) parseState(h Handle) uint16 {
	if h&1 != 0 {
		return uint16(h >> 16)
	}
	return p.rec(h).parseState
}

func (p *Store) hasFlag(h Handle, inl uint64, heap uint16) bool {
	if h&1 != 0 {
		return uint64(h)&inl != 0
	}
	return p.rec(h).flags&heap != 0
}

func (p *Store) visible(h Handle) bool { return p.hasFlag(h, inlVisible, heapVisible) }
func (p *Store) named(h Handle) bool   { return p.hasFlag(h, inlNamed, heapNamed) }
func (p *Store) extra(h Handle) bool   { return p.hasFlag(h, inlExtra, heapExtra) }
func (p *Store) missing(h Handle) bool { return p.hasFlag(h, inlMissing, heapMissing) }
func (p *Store) isKeyword(h Handle) bool {
	return p.hasFlag(h, inlKeyword, heapKeyword)
}

func (p *Store) padding(h Handle) Length { // C ts_subtree_padding
	if h&1 != 0 {
		return Length{bytes: uint32(h>>48) & 0xff, row: uint32(h>>40) & 0xf, col: uint32(h>>32) & 0xff}
	}
	return p.rec(h).padding
}

func (p *Store) size(h Handle) Length { // C ts_subtree_size
	if h&1 != 0 {
		b := uint32(h>>56) & 0xff
		return Length{bytes: b, col: b}
	}
	return p.rec(h).size
}

func (p *Store) totalSize(h Handle) Length { return lenAdd(p.padding(h), p.size(h)) }

// LookaheadBytes returns the stored lookahead of a subtree (C/subtree.h:246).
func (p *Store) LookaheadBytes(h Handle) uint32 { return p.lookaheadBytes(h) }

func (p *Store) lookaheadBytes(h Handle) uint32 {
	if h&1 != 0 {
		return uint32(h>>44) & 0xf
	}
	return p.rec(h).lookaheadBytes
}

func (p *Store) childCount(h Handle) uint32 {
	if h&1 != 0 {
		return 0
	}
	return p.rec(h).childCount
}

func (p *Store) children(h Handle) []Handle {
	r := p.rec(h)
	return p.kidSpan(r.childrenStart, r.childCount)
}

func (p *Store) errorCost(h Handle) uint32 { // C ts_subtree_error_cost
	if p.missing(h) {
		return costPerMissingTree + costPerRecovery
	}
	if h&1 != 0 {
		return 0
	}
	return p.rec(h).errorCost
}

func (p *Store) dynPrec(h Handle) int32 {
	if h&1 != 0 || p.rec(h).childCount == 0 {
		return 0
	}
	return p.rec(h).dynamicPrecedence
}

func (p *Store) visibleDescendants(h Handle) uint32 {
	if h&1 != 0 || p.rec(h).childCount == 0 {
		return 0
	}
	return p.rec(h).visibleDescendantCount
}

// repeatDepth is C/subtree.h:307 ts_subtree_repeat_depth. C reads
// ptr->repeat_depth for every heap subtree, and for a leaf with external
// tokens that field overlays bytes 16 and 17 of the union member
// external_scanner_state (C/subtree.h:132-152, ExternalScannerState at
// subtree.h:31-37). A state of 24 bytes or fewer is stored in short_data, and
// the bytes past its length are zero because ts_subtree_new_leaf
// (C/subtree.c:201) builds the record from a compound literal. A longer state
// is stored through long_data (8 bytes), so bytes 16 and 17 stay zero.
func (p *Parser) repeatDepth(h Handle) uint32 {
	if h&1 != 0 {
		return 0
	}
	r := p.rec(h)
	if r.childCount == 0 && r.flags&heapHasExternalTokens != 0 {
		return p.repeatDepthExt(h)
	}
	return uint32(r.repeatDepth)
}

func (p *Parser) repeatDepthExt(h Handle) uint32 {
	st := p.extState(h)
	var d uint32
	if len(st) <= 24 {
		if len(st) > 16 {
			d = uint32(st[16])
		}
		if len(st) > 17 {
			d |= uint32(st[17]) << 8
		}
	}
	return d
}

func (p *Store) leafSymbol(h Handle) Symbol { // C ts_subtree_leaf_symbol
	if h&1 != 0 {
		return p.symbol(h)
	}
	r := p.rec(h)
	if r.childCount == 0 {
		return r.symbol
	}
	return p.recMeta(h).firstLeafSymbol
}

func (p *Store) leafParseState(h Handle) uint16 { // C ts_subtree_leaf_parse_state
	if h&1 != 0 {
		return p.parseState(h)
	}
	r := p.rec(h)
	if r.childCount == 0 {
		return r.parseState
	}
	return p.recMeta(h).firstLeafState
}

func (p *Store) fragileLeft(h Handle) bool {
	return h&1 == 0 && p.rec(h).flags&heapFragileLeft != 0
}
func (p *Store) fragileRight(h Handle) bool {
	return h&1 == 0 && p.rec(h).flags&heapFragileRight != 0
}

func (p *Store) hasExternalTokens(h Handle) bool {
	return h&1 == 0 && h != 0 && p.rec(h).flags&heapHasExternalTokens != 0
}

func (p *Store) hasExternalStateChange(h Handle) bool {
	return h&1 == 0 && h != 0 && p.rec(h).flags&heapExternalStateChange != 0
}

func (p *Store) dependsOnColumn(h Handle) bool {
	return p.hasFlag(h, inlDependsOnColumn, heapDependsOnColumn)
}

func (p *Store) isFragile(h Handle) bool {
	return h&1 == 0 && p.rec(h).flags&(heapFragileLeft|heapFragileRight) != 0
}

func (p *Store) hasChanges(h Handle) bool { return p.hasFlag(h, inlHasChanges, heapHasChanges) }

func (p *Store) errorExtentCost(size Length) uint32 {
	return costPerRecovery + size.bytes + 30*size.row
}

// ts_subtree_make_mut + ts_subtree_set_extra: a heap leaf is copied (no ref counts).
func (p *Store) setExtra(h Handle, extra bool) Handle {
	if h&1 != 0 {
		if extra {
			return h | Handle(inlExtra)
		}
		return h &^ Handle(inlExtra)
	}
	r := *p.rec(h)
	if extra {
		r.flags |= heapExtra
	} else {
		r.flags &^= heapExtra
	}
	nh := p.claim()
	if r.childCount > 0 { // C ts_subtree_make_mut clones the child list (C/subtree.c:261-278): two records must not own one list
		r.childrenStart = p.copyKids(r.childrenStart, r.childCount)
	} else {
		p.cloneState(&r, &p.core.pc)
	}
	p.nCopy++
	p.fill(nh, r)
	*p.recMeta(nh) = *p.recMeta(h)
	return nh
}

// C/subtree.c:166 ts_subtree_new_leaf (has_external_tokens and
// depends_on_column are false here: no external scanner, no get_column).
func (p *Parser) newLeaf(sym Symbol, padding, size Length, lookahead uint32, state uint16, keyword, external, dependsOnColumn bool) Handle {
	vis, nam := p.meta(sym)
	extra := sym == 0
	inline := sym <= 255 && !external && padding.bytes < 255 && padding.row < 16 && padding.col < 255 &&
		size.bytes < 255 && size.row == 0 && size.col < 255 && lookahead < 16
	if inline {
		f := inlInline
		if vis {
			f |= inlVisible
		}
		if nam {
			f |= inlNamed
		}
		if extra {
			f |= inlExtra
		}
		if keyword {
			f |= inlKeyword
		}
		if dependsOnColumn {
			f |= inlDependsOnColumn
		}
		return Handle(f | uint64(sym)<<8 | uint64(state)<<16 | uint64(padding.col)<<32 |
			uint64(padding.row)<<40 | uint64(lookahead)<<44 | uint64(padding.bytes)<<48 | uint64(size.bytes)<<56)
	}
	if p.hasDeferredSkip() {
		// Preserve record ownership, reservation order and limit failures before
		// the sibling claims any heap token, including an error leaf.
		p.materializeDeferredSkip()
	}
	var fl uint16
	if vis {
		fl |= heapVisible
	}
	if nam {
		fl |= heapNamed
	}
	if extra {
		fl |= heapExtra
	}
	if keyword {
		fl |= heapKeyword
	}
	if external {
		fl |= heapHasExternalTokens
	}
	if dependsOnColumn {
		fl |= heapDependsOnColumn
	}
	p.nLeaf++
	return p.add(rec{padding: padding, size: size, lookaheadBytes: lookahead, symbol: sym, parseState: state, flags: fl})
}

// ts_subtree_make_mut + ts_subtree_set_symbol (C/subtree.c).
func (p *Parser) setSymbol(h Handle, sym Symbol) Handle {
	vis, nam := p.meta(sym)
	if h&1 != 0 {
		h = h&^(0xff<<8) | Handle(sym)<<8
		h &^= Handle(inlVisible | inlNamed)
		if vis {
			h |= Handle(inlVisible)
		}
		if nam {
			h |= Handle(inlNamed)
		}
		return h
	}
	r := *p.rec(h)
	nh := p.claim()
	p.cloneState(&r, &p.core.pc)
	r.symbol = sym
	r.flags &^= heapVisible | heapNamed
	if vis {
		r.flags |= heapVisible
	}
	if nam {
		r.flags |= heapNamed
	}
	p.nCopy++
	p.fill(nh, r)
	*p.recMeta(nh) = *p.recMeta(h)
	return nh
}

// C/subtree.c:492 ts_subtree_new_node. The children are copied into the
// children arena (C appends the node data to the children allocation).
func (p *Parser) newNode(sym Symbol, children []Handle, productionID uint16) Handle {
	h, _ := p.newNodeRec(sym, children, productionID)
	return h
}

func (p *Parser) newNodeRec(sym Symbol, children []Handle, productionID uint16) (Handle, *rec) {
	vis, nam := p.meta(sym)
	var fl uint16
	if vis {
		fl |= heapVisible
	}
	if nam {
		fl |= heapNamed
	}
	if sym == symError || sym == symErrorRepeat {
		fl |= heapFragileLeft | heapFragileRight
	}
	h := p.claim() // before the child list: a refused record strands no storage
	start := p.addKids(children)
	if p.logging {
		p.core.fire("storage") // test hook: the child list exists; the record must already be ours
	}
	p.nNode++
	if p.logging {
		fl |= heapNew
	}
	self := p.rec(h)
	self.symbol = sym
	self.childCount = uint32(len(children))
	self.childrenStart = start
	self.flags = fl
	self.parseState = 0
	m := p.recMeta(h)
	m.productionID = productionID
	if len(children) == 0 {
		self.padding, self.size = Length{}, Length{}
		m.firstLeafSymbol, m.firstLeafState = 0, 0
	}
	p.summarizeKids(self, m, children)
	if self.size.bytes == 0 {
		p.zeroNodes++ // see findMulti
	}
	return h, self
}

// C/subtree.c:349 ts_subtree_summarize_children.
func (p *Parser) summarize(h Handle) {
	self := p.rec(h)
	p.summarizeKids(self, p.recMeta(h), p.kidSpan(self.childrenStart, self.childCount))
}

// summarizeKids fills the summary fields of self and meta from kids. It is the
// body of summarize, split so that a candidate that owns no record
// (selectChildren) summarizes through the same code as a node.
func (p *Parser) summarizeKids(self *rec, meta *recMeta, kids []Handle) {
	alias := p.aliasSeq(meta.productionID)
	if len(kids) == 2 && len(alias) == 0 && self.symbol != symError && self.symbol != symErrorRepeat {
		c0, c1 := kids[0], kids[1]
		if c0&1 == 0 && c1&1 == 0 {
			r0, r1 := p.rec(c0), p.rec(c1)
			self.flags &^= heapHasExternalTokens | heapDependsOnColumn | heapExternalStateChange | heapRepeatSpineAlias
			if p.ext.active {
				if r0.flags&heapDependsOnColumn != 0 || (r0.size.row == 0 && r1.flags&heapDependsOnColumn != 0) {
					self.flags |= heapDependsOnColumn
				}
				self.flags |= (r0.flags | r1.flags) & (heapExternalStateChange | heapHasExternalTokens)
			}
			self.padding = r0.padding
			self.size = lenAdd(r0.size, lenAdd(r1.padding, r1.size))
			lookaheadEnd := r0.padding.bytes + r0.size.bytes + r0.lookaheadBytes
			if end1 := self.padding.bytes + self.size.bytes + r1.lookaheadBytes; end1 > lookaheadEnd {
				lookaheadEnd = end1
			}
			self.lookaheadBytes = lookaheadEnd - self.size.bytes - self.padding.bytes
			var err0, err1 uint32
			if r0.flags&heapMissing != 0 {
				err0 = costPerMissingTree + costPerRecovery
			} else {
				err0 = r0.errorCost
			}
			if r0.symbol == symErrorRepeat {
				err0 -= p.errorExtentCost(r0.size)
			}
			if r1.flags&heapMissing != 0 {
				err1 = costPerMissingTree + costPerRecovery
			} else {
				err1 = r1.errorCost
			}
			if r1.symbol == symErrorRepeat {
				err1 -= p.errorExtentCost(r1.size)
			}
			self.errorCost = err0 + err1
			var dyn int32
			var vdesc, vchild, nchild uint32
			if r0.childCount > 0 {
				dyn = r0.dynamicPrecedence
				vdesc = r0.visibleDescendantCount
			}
			if r0.flags&heapVisible != 0 {
				vdesc++
				vchild = 1
				if r0.flags&heapNamed != 0 {
					nchild = 1
				}
			} else if r0.childCount > 0 {
				vchild = r0.visibleChildCount
				nchild = r0.namedChildCount
			}
			if r1.childCount > 0 {
				dyn += r1.dynamicPrecedence
				vdesc += r1.visibleDescendantCount
			}
			if r1.flags&heapVisible != 0 {
				vdesc++
				vchild++
				if r1.flags&heapNamed != 0 {
					nchild++
				}
			} else if r1.childCount > 0 {
				vchild += r1.visibleChildCount
				nchild += r1.namedChildCount
			}
			self.dynamicPrecedence = dyn
			self.visibleDescendantCount = vdesc
			self.visibleChildCount = vchild
			self.namedChildCount = nchild
			if r0.symbol == symError || r1.symbol == symError {
				self.flags |= heapFragileLeft | heapFragileRight
				self.parseState = stateNone
			}
			if r0.childCount == 0 {
				meta.firstLeafSymbol = r0.symbol
				meta.firstLeafState = r0.parseState
			} else {
				fm := p.recMeta(c0)
				meta.firstLeafSymbol = fm.firstLeafSymbol
				meta.firstLeafState = fm.firstLeafState
			}
			self.flags |= (r0.flags & heapFragileLeft) | (r1.flags & heapFragileRight)
			self.repeatDepth = 0
			if self.flags&(heapVisible|heapNamed) == 0 && r0.symbol == self.symbol {
				if r0.repeatDepth > 0 && r0.flags&heapRepeatSpineAlias != 0 {
					self.flags |= heapRepeatSpineAlias
				}
				d1, d2 := uint32(r0.repeatDepth), uint32(r1.repeatDepth)
				if p.ext.active {
					if r0.childCount == 0 && r0.flags&heapHasExternalTokens != 0 {
						d1 = p.repeatDepthExt(c0)
					}
					if r1.childCount == 0 && r1.flags&heapHasExternalTokens != 0 {
						d2 = p.repeatDepthExt(c1)
					}
				}
				if d1 > d2 {
					self.repeatDepth = uint16(d1 + 1)
				} else {
					self.repeatDepth = uint16(d2 + 1)
				}
			}
			return
		}
	}
	self.namedChildCount, self.visibleChildCount, self.errorCost = 0, 0, 0
	self.repeatDepth, self.visibleDescendantCount, self.dynamicPrecedence = 0, 0, 0
	self.flags &^= heapHasExternalTokens | heapDependsOnColumn | heapExternalStateChange | heapRepeatSpineAlias
	structural := 0
	var lookaheadEnd uint32
	var firstRec, lastRec *rec
	lastIdx := len(kids) - 1
	for i, child := range kids {
		// One record lookup per child; an inline leaf (cr nil) has its fields in the handle.
		var cr *rec
		var cpad, csize Length
		var clook, grandchildren, cerr uint32
		var csym Symbol
		var cextra, cvis, cnamed bool
		if child&1 == 0 {
			cr = p.rec(child)
			cpad, csize, clook, grandchildren, csym = cr.padding, cr.size, cr.lookaheadBytes, cr.childCount, cr.symbol
			cextra, cvis, cnamed = cr.flags&heapExtra != 0, cr.flags&heapVisible != 0, cr.flags&heapNamed != 0
			if cr.flags&heapMissing != 0 {
				cerr = costPerMissingTree + costPerRecovery
			} else {
				cerr = cr.errorCost
			}
		} else {
			u := uint64(child)
			cpad = Length{bytes: uint32(u>>48) & 0xff, row: uint32(u>>40) & 0xf, col: uint32(u>>32) & 0xff}
			sb := uint32(u>>56) & 0xff
			csize = Length{bytes: sb, col: sb}
			clook = uint32(u>>44) & 0xf
			csym = Symbol((u >> 8) & 0xff)
			cextra = u&inlExtra != 0
			cvis = u&inlVisible != 0
			cnamed = u&inlNamed != 0
			if u&inlMissing != 0 {
				cerr = costPerMissingTree + costPerRecovery
			}
		}
		if i == 0 {
			firstRec = cr
		}
		if i == lastIdx {
			lastRec = cr
		}
		if p.ext.active {
			extSummarize(self, cr, child, i == 0)
		}
		if i == 0 {
			self.padding = cpad
			self.size = csize
		} else {
			self.size = lenAdd(self.size, lenAdd(cpad, csize))
		}
		if end := self.padding.bytes + self.size.bytes + clook; end > lookaheadEnd {
			lookaheadEnd = end
		}
		if csym == symErrorRepeat {
			self.errorCost += cerr - p.errorExtentCost(csize)
		} else {
			self.errorCost += cerr
			if self.symbol == symError || self.symbol == symErrorRepeat {
				if !cextra && !(csym == symError && grandchildren == 0) {
					if cvis {
						self.errorCost += costPerSkippedTree
					} else if grandchildren > 0 {
						self.errorCost += costPerSkippedTree * cr.visibleChildCount
					}
				}
			}
		}
		if grandchildren > 0 { // dynPrec and visibleDescendants are 0 for a leaf
			self.dynamicPrecedence += cr.dynamicPrecedence
			self.visibleDescendantCount += cr.visibleDescendantCount
		}
		if !cextra && csym != 0 && structural < len(alias) && alias[structural] != 0 {
			self.visibleDescendantCount++
			self.visibleChildCount++
			if _, named := p.meta(alias[structural]); named {
				self.namedChildCount++
			}
		} else if cvis {
			self.visibleDescendantCount++
			self.visibleChildCount++
			if cnamed {
				self.namedChildCount++
			}
		} else if grandchildren > 0 {
			self.visibleChildCount += cr.visibleChildCount
			self.namedChildCount += cr.namedChildCount
		}
		if csym == symError {
			self.flags |= heapFragileLeft | heapFragileRight
			self.parseState = stateNone
		}
		if !cextra {
			structural++
		}
	}
	self.lookaheadBytes = lookaheadEnd - self.size.bytes - self.padding.bytes
	if self.symbol == symError || self.symbol == symErrorRepeat {
		self.errorCost += p.errorExtentCost(self.size)
	}
	if len(kids) > 0 {
		first, last := kids[0], kids[lastIdx]
		var firstSym Symbol
		if firstRec == nil {
			firstSym = Symbol((first >> 8) & 0xff)
			meta.firstLeafSymbol = firstSym
			meta.firstLeafState = uint16(first >> 16)
		} else {
			firstSym = firstRec.symbol
			if firstRec.childCount == 0 {
				meta.firstLeafSymbol = firstSym
				meta.firstLeafState = firstRec.parseState
			} else {
				fm := p.recMeta(first)
				meta.firstLeafSymbol = fm.firstLeafSymbol
				meta.firstLeafState = fm.firstLeafState
			}
			self.flags |= firstRec.flags & heapFragileLeft
		}
		if lastRec != nil {
			self.flags |= lastRec.flags & heapFragileRight
		}
		if len(kids) >= 2 && self.flags&(heapVisible|heapNamed) == 0 && firstSym == self.symbol {
			if (len(alias) > 0 && p.t.hasNonZeroAlias(meta.productionID)) || (firstRec != nil && firstRec.repeatDepth > 0 && firstRec.flags&heapRepeatSpineAlias != 0) {
				self.flags |= heapRepeatSpineAlias
			}
			var d1, d2 uint32
			if firstRec != nil {
				if p.ext.active && firstRec.childCount == 0 && firstRec.flags&heapHasExternalTokens != 0 {
					d1 = p.repeatDepthExt(first)
				} else {
					d1 = uint32(firstRec.repeatDepth)
				}
			}
			if lastRec != nil {
				if p.ext.active && lastRec.childCount == 0 && lastRec.flags&heapHasExternalTokens != 0 {
					d2 = p.repeatDepthExt(last)
				} else {
					d2 = uint32(lastRec.repeatDepth)
				}
			}
			if d1 > d2 {
				self.repeatDepth = uint16(d1 + 1)
			} else {
				self.repeatDepth = uint16(d2 + 1)
			}
		}
	}
}

// C/subtree.c:609 ts_subtree_compare.
func (p *Parser) compare(left, right Handle) int {
	stack := p.scratch[:0]
	if 2 > cap(stack)-len(stack) {
		stack = grow(&p.led, stack, 2)
	}
	stack = append(stack, left, right)
	return p.compareStack(stack)
}

// compareCandidate is compare(left, right) for a right tree that has no
// record: a symbol and a child list (see selectChildren). The first level is
// compared here, the rest by compareStack.
func (p *Parser) compareCandidate(left Handle, rsym Symbol, rkids []Handle) int {
	ls, lc, rc := p.symbol(left), p.childCount(left), uint32(len(rkids))
	switch {
	case ls < rsym:
		return -1
	case rsym < ls:
		return 1
	case lc < rc:
		return -1
	case rc < lc:
		return 1
	}
	stack := p.scratch[:0]
	for i := lc; i > 0; i-- {
		if 2 > cap(stack)-len(stack) {
			stack = grow(&p.led, stack, 2)
		}
		stack = append(stack, p.children(left)[i-1], rkids[i-1])
	}
	return p.compareStack(stack)
}

// compareStack runs the comparison over the pairs of trees in stack (left
// below right, the last pair first) and keeps the stack's storage as p.scratch.
func (p *Parser) compareStack(stack []Handle) int {
	defer func() { p.scratch = stack[:0] }()
	for len(stack) > 0 {
		right, left := stack[len(stack)-1], stack[len(stack)-2]
		stack = stack[:len(stack)-2]
		size := p.totalSize(left).bytes
		if left == right {
			p.notes.shapeAt += size
			continue
		}
		ls, rs := p.symbol(left), p.symbol(right)
		if ls < rs {
			return -1
		}
		if rs < ls {
			return 1
		}
		p.notes.shapeEnd = min(p.notes.shapeEnd, p.notes.shapeAt+min(size, p.totalSize(right).bytes))
		lc, rc := p.childCount(left), p.childCount(right)
		switch {
		case lc < rc:
			return -1
		case rc < lc:
			return 1
		case lc == 0:
			p.notes.shapeAt += size
		}
		for i := lc; i > 0; i-- {
			if 2 > cap(stack)-len(stack) {
				stack = grow(&p.led, stack, 2)
			}
			stack = append(stack, p.children(left)[i-1], p.children(right)[i-1])
		}
	}
	return 0
}

// C/subtree.c:93 ts_subtree_array_remove_trailing_extras.
func (p *Parser) removeTrailingExtras(self []Handle, dest []Handle) ([]Handle, []Handle) {
	dest = dest[:0]
	for len(self) > 0 && p.extra(self[len(self)-1]) {
		if len(dest) == cap(dest) {
			dest = grow(&p.led, dest, 1)
		}
		dest = append(dest, self[len(self)-1])
		self = self[:len(self)-1]
	}
	for i, j := 0, len(dest)-1; i < j; i, j = i+1, j-1 {
		dest[i], dest[j] = dest[j], dest[i]
	}
	return self, dest
}

// C/subtree.c:293 ts_subtree_compress (ref counts taken as 1).
func (p *Parser) compress(tree Handle, count uint32, stack *[]Handle) bool {
	zeroHasSymChild, _, _ := p.compressCount(tree, count, stack)
	return zeroHasSymChild
}

func (p *Parser) compressCount(tree Handle, count uint32, stack *[]Handle) (zeroHasSymChild bool, rotated uint32, aliasBlocked bool) {
	if tree&1 != 0 || count == 0 {
		return false, 0, false
	}
	tr := p.rec(tree)
	if !p.fresh && tr.flags&heapNew == 0 {
		return false, 0, false
	}
	if p.t.hasNonZeroAlias(p.recMeta(tree).productionID) {
		return false, 0, true
	}
	hasMulti := p.multi != nil
	if hasMulti {
		if _, twice := p.multi[tree]; twice {
			p.balanceRefusals++
			return false, 0, false
		}
	}
	if tr.childCount < 2 {
		return false, 0, false
	}
	initial := len(*stack)
	sym := tr.symbol
	tk := p.kidSpan(tr.childrenStart, tr.childCount)
	for i := uint32(0); i < count; i++ {
		child := tk[0]
		if child&1 != 0 {
			break
		}
		cr := p.rec(child)
		if cr.childCount < 2 || (!p.fresh && cr.flags&heapNew == 0) {
			break
		}
		if p.t.hasNonZeroAlias(p.recMeta(child).productionID) {
			aliasBlocked = true
			break
		}
		if hasMulti {
			if _, twice := p.multi[child]; twice {
				p.balanceRefusals++
				break
			}
		}
		if cr.symbol != sym {
			break
		}
		ck := p.kidSpan(cr.childrenStart, cr.childCount)
		grand := ck[0]
		if grand&1 != 0 {
			break
		}
		gr := p.rec(grand)
		if gr.childCount < 2 || (!p.fresh && gr.flags&heapNew == 0) {
			break
		}
		if p.t.hasNonZeroAlias(p.recMeta(grand).productionID) {
			aliasBlocked = true
			break
		}
		if hasMulti {
			if _, twice := p.multi[grand]; twice {
				p.balanceRefusals++
				break
			}
		}
		if gr.symbol != sym {
			break
		}
		gk := p.kidSpan(gr.childrenStart, gr.childCount)
		tk[0] = grand
		ck[0] = gk[len(gk)-1]
		gk[len(gk)-1] = child
		if len(*stack) == cap(*stack) {
			*stack = grow(&p.led, *stack, 1)
		}
		*stack = append(*stack, tree)
		tree, tr, tk = grand, gr, gk
		rotated++
	}
	child, cr, ck := tree, tr, tk
	for len(*stack) > initial {
		top := (*stack)[len(*stack)-1]
		*stack = (*stack)[:len(*stack)-1]
		grand := ck[len(ck)-1]
		gr := p.rec(grand)
		gk := p.kidSpan(gr.childrenStart, gr.childCount)
		p.summarizeKids(gr, p.recMeta(grand), gk)
		if gr.repeatDepth == 0 && !zeroHasSymChild {
			for _, c := range gk {
				if c&1 == 0 && p.rec(c).symbol == sym {
					zeroHasSymChild = true
					break
				}
			}
		}
		p.summarizeKids(cr, p.recMeta(child), ck)
		if cr.repeatDepth == 0 && !zeroHasSymChild {
			for _, c := range ck {
				if c&1 == 0 && p.rec(c).symbol == sym {
					zeroHasSymChild = true
					break
				}
			}
		}
		trTop := p.rec(top)
		tkTop := p.kidSpan(trTop.childrenStart, trTop.childCount)
		// C summarizes tree here as well. Every tree but the outermost is the
		// first child of the tree popped next, which summarizes it again after
		// its last child. summarizeKids resets every field except
		// fragile_left, fragile_right and parse_state, which it only sets.
		// Between the two calls, tree's child list is the same, its first
		// child is final, and its last child keeps every fragile flag it had.
		// The first call sets nothing the second does not, so only the
		// outermost tree is summarized here.
		if len(*stack) == initial {
			p.summarizeKids(trTop, p.recMeta(top), tkTop)
			if trTop.repeatDepth == 0 && !zeroHasSymChild {
				for _, c := range tkTop {
					if c&1 == 0 && p.rec(c).symbol == sym {
						zeroHasSymChild = true
						break
					}
				}
			}
		} else {
			child, cr, ck = top, trTop, tkTop
		}
	}
	return zeroHasSymChild, rotated, aliasBlocked
}

// shared is C's ref_count > 1 for the balance: a record that this parse did
// not allocate belongs to a tree that is still alive (the old tree). A record
// that the running parse allocated has one owner unless the finished tree
// reaches it more than once. Cached heap tokens are handed out once (lifetime.go,
// step 2), but nothing in the parser stops a new internal node from being placed
// in two slots (a node of byte size zero can be; for a node of positive size the
// tree's byte spans make it unlikely, but that is not a proof the code relies
// on). So the balance step asks findMulti, for every finished tree, for the new
// records that the tree reaches more than once, and treats them as shared, which
// is C's ref_count > 1 test. The test of the balance step does not depend on the
// size of a node.
func (p *Parser) shared(h Handle) bool {
	if h&1 != 0 {
		return false
	}
	if !p.isNew(h) {
		return true
	}
	if p.multi != nil {
		if _, twice := p.multi[h]; twice {
			p.balanceRefusals++
			return true
		}
	}
	return false
}

// findMulti walks the finished tree before it is balanced and records, for each
// new record that it reaches more than once, how many times more than once
// (p.multi: the number of owners beyond the first, the count that the reference
// word keeps). It marks the records it visits (new records only: an old record
// has only old children, and a parse never writes to one) and clears the marks
// before it returns. A fresh parse has no publication walk, so countFreshShared adds these
// counts to the reference words; an incremental parse's publication walk counts
// the same owners itself.
//
// When repeat-spine roots were collected during the walk (p.progress == nil and
// either findMultiBits or incremental findMultiWalk ran), findMulti returns
// those roots and true.
func (p *Parser) findMulti() bool {
	_, ok, _ := p.findMultiInto()
	return ok
}

func (p *Parser) findMultiInto() (repeats []Handle, hasRepeats bool, ok bool) {
	p.balanceChecks++
	p.multi = nil
	if p.fresh {
		reps, used, cont := p.findMultiBitsInto()
		if !cont {
			return nil, false, false
		}
		if used {
			return reps, p.progress == nil, true
		}
	}
	return p.findMultiWalkInto()
}

// clearNewMarks clears heapMark on every record slot the running incremental
// parse allocated (its completed spans, its current open span, and its popped
// free-list slots), avoiding a per-record seen slice during findMultiWalk.
func (p *Parser) clearNewMarks() {
	c := p.core
	for _, sp := range c.spans {
		pg := p.recs[sp.page]
		for slot := sp.first; slot < sp.last; slot++ {
			pg[slot].flags &^= heapMark
		}
	}
	if c.pc.recPage >= 0 && c.pc.recSlot > c.spanFirst {
		pg := p.recs[c.pc.recPage]
		for slot := c.spanFirst; slot < c.pc.recSlot; slot++ {
			pg[slot].flags &^= heapMark
		}
	}
	for _, idx := range c.taken {
		p.recAt(idx).flags &^= heapMark
	}
}

// findMultiWalk is the walk of findMulti: it marks the records it visits in
// their flags word, so it also serves an incremental parse, where only new
// records are visited. A fresh parse uses findMultiBits, which gives the same result.
func (p *Parser) findMultiWalk() {
	p.findMultiWalkInto()
}

func (p *Parser) findMultiWalkInto() ([]Handle, bool, bool) {
	stack := p.scratch[:0]
	if len(stack) == cap(stack) {
		stack = grow(&p.led, stack, 1)
	}
	stack = append(stack, p.finished)
	if p.logging {
		// Every new record of an incremental parse is tracked in the allocation
		// log (spans + taken), so we clear heapMark from the log instead of
		// building a per-record seen slice.
		collectRepeats := p.progress == nil
		ledActive := p.led.Active()
		// discoveryWork bounds this Go-only walk's ledger polls; it is not
		// parser progress (C/parser.c:1933 counts the balance visit once).
		discoveryWork := 0
		nInline := 0
		spilled := false
		if ledActive {
			defer func() {
				p.scratch = stack[:0]
				p.clearNewMarks()
			}()
		}
		for len(stack) > 0 {
			entry := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			h := Handle(uint32(entry))
			if h == 0 || h&1 != 0 {
				continue
			}
			r := p.rec(h)
			if r.flags&heapNew == 0 {
				continue
			}
			if r.flags&heapMark != 0 {
				p.addMulti(h)
				continue
			}
			r.flags |= heapMark
			if ledActive && r.childCount > 0 {
				discoveryWork++
				if discoveryWork >= operationsPerCheck {
					discoveryWork = 0
					if !p.led.Check(false) {
						p.stop = stopProgress
						return nil, false, false
					}
				}
			}
			var tag Handle
			if collectRepeats && r.repeatDepth > 0 {
				if Symbol(entry>>32) != r.symbol {
					if !spilled && nInline < len(p.repeatInline) {
						p.repeatInline[nInline] = h
						nInline++
					} else {
						if !spilled {
							spilled = true
							s := p.seen[:0]
							values := p.repeatInline[:nInline]
							if len(values) > cap(s)-len(s) {
								s = grow(&p.led, s, len(values))
							}
							s = append(s, values...)
							p.seen = s
						}
						if len(p.seen) == cap(p.seen) {
							p.seen = grow(&p.led, p.seen, 1)
						}
						p.seen = append(p.seen, h)
					}
				}
				tag = Handle(r.symbol) << 32
			}
			if r.childCount > 0 {
				for _, k := range p.kidSpan(r.childrenStart, r.childCount) {
					if k&1 == 0 && k != 0 {
						if len(stack) == cap(stack) {
							stack = grow(&p.led, stack, 1)
						}
						stack = append(stack, k|tag)
					}
				}
			}
		}
		if !ledActive {
			p.clearNewMarks()
		}
		p.scratch = stack[:0]
		if spilled {
			return p.seen, collectRepeats, true
		}
		return p.repeatInline[:nInline], collectRepeats, true
	}
	seen := p.seen[:0]
	ledActive := p.led.Active()
	// discoveryWork: ledger-only polls, as in the logging walk above.
	discoveryWork := 0
	if ledActive {
		defer func() {
			for _, h := range seen {
				p.rec(h).flags &^= heapMark
			}
			p.scratch, p.seen = stack[:0], seen[:0]
		}()
	}
	for len(stack) > 0 {
		h := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if h == 0 || h&1 != 0 || !p.isNew(h) {
			continue
		}
		r := p.rec(h)
		if r.flags&heapMark != 0 {
			p.addMulti(h)
			continue
		}
		if len(seen) == cap(seen) {
			seen = grow(&p.led, seen, 1)
		}
		seen = append(seen, h)
		r.flags |= heapMark
		if ledActive && r.childCount > 0 {
			discoveryWork++
			if discoveryWork >= operationsPerCheck {
				discoveryWork = 0
				if !p.led.Check(false) {
					p.stop = stopProgress
					return nil, false, false
				}
			}
		}
		if r.childCount > 0 {
			for _, k := range p.kidSpan(r.childrenStart, r.childCount) {
				if k&1 == 0 && k != 0 {
					if len(stack) == cap(stack) {
						stack = grow(&p.led, stack, 1)
					}
					stack = append(stack, k)
				}
			}
		}
	}
	for _, h := range seen {
		p.rec(h).flags &^= heapMark
	}
	p.scratch, p.seen = stack[:0], seen[:0]
	return nil, false, true
}

// addMulti accounts for map buckets before inserting a new key. The conservative
// per-entry reservation covers bucket slack and growth, including the first bucket.
func (p *Parser) addMulti(h Handle) {
	if p.led.Active() {
		if _, exists := p.multi[h]; !exists {
			if reason := p.led.reserveClassified(256); reason != reservationOK {
				panic(ledgerStop{reason: reason})
			}
		}
	}
	if p.multi == nil {
		p.multi = map[Handle]uint32{}
	}
	p.multi[h]++
}

// maxMarkIndex bounds the record index for which findMultiBits keeps its marks
// in a bit set (one bit per slot: 2 MiB at the bound). A fresh parse that has
// handed out more slots takes the walk with flag marks.
var maxMarkIndex uint32 = 1 << 24 // a variable so that a test can lower it

// findMultiBits is findMultiWalk for a fresh parse, with the marks kept in a bit
// set indexed by record slot instead of in the flags word of each record. It
// visits the same records in the same order and counts the same owners, so p.multi
// is the same map. It writes nothing in the store (the flag walk dirties the line
// of every record twice, once to mark and once to clear) and needs no list of the
// visited records. Every record of a fresh parse is new. It reports false, having
// changed nothing, when the slot count is over maxMarkIndex.
func (p *Parser) findMultiBits() bool {
	_, used, _ := p.findMultiBitsInto()
	return used
}

func (p *Parser) findMultiBitsInto() ([]Handle, bool, bool) {
	wm := p.recWatermark()
	if wm > maxMarkIndex {
		return nil, false, true
	}
	collectRepeats := p.progress == nil
	ledActive := p.led.Active()
	// discoveryWork bounds this Go-only walk's ledger polls; it is not
	// parser progress (C/parser.c:1933 counts the balance visit once).
	discoveryWork := 0
	words := int(wm>>6) + 1
	if cap(p.reachBits) < words {
		p.reachBits = mk[uint64](&p.led, words) // reserved before it is made; bufferBytes counts it from then on
	}
	p.reachBits = p.reachBits[:words]
	marks := p.reachBits
	clear(marks)
	stack := p.scratch[:0]
	nInline := 0
	spilled := false
	if ledActive {
		defer func() { p.scratch = stack[:0] }()
	}
	if len(stack) == cap(stack) {
		stack = grow(&p.led, stack, 1)
	}
	stack = append(stack, p.finished)
	for len(stack) > 0 {
		entry := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		h := Handle(uint32(entry))
		if h == 0 || h&1 != 0 {
			continue
		}
		idx := uint32(h >> 1)
		bit := uint64(1) << (idx & 63)
		if marks[idx>>6]&bit != 0 {
			p.addMulti(h)
			continue
		}
		marks[idx>>6] |= bit
		r := p.rec(h)
		if ledActive && r.childCount > 0 {
			discoveryWork++
			if discoveryWork >= operationsPerCheck {
				discoveryWork = 0
				if !p.led.Check(false) {
					p.stop = stopProgress
					return nil, true, false
				}
			}
		}
		var tag Handle
		if collectRepeats && r.repeatDepth > 0 {
			if Symbol(entry>>32) != r.symbol {
				if !spilled && nInline < len(p.repeatInline) {
					p.repeatInline[nInline] = h
					nInline++
				} else {
					if !spilled {
						spilled = true
						s := p.seen[:0]
						values := p.repeatInline[:nInline]
						if len(values) > cap(s)-len(s) {
							s = grow(&p.led, s, len(values))
						}
						s = append(s, values...)
						p.seen = s
					}
					if len(p.seen) == cap(p.seen) {
						p.seen = grow(&p.led, p.seen, 1)
					}
					p.seen = append(p.seen, h)
				}
			}
			tag = Handle(r.symbol) << 32
		}
		if r.childCount > 0 {
			for _, k := range p.kidSpan(r.childrenStart, r.childCount) {
				if k&1 == 0 && k != 0 {
					if len(stack) == cap(stack) {
						stack = grow(&p.led, stack, 1)
					}
					stack = append(stack, k|tag)
				}
			}
		}
	}
	p.scratch = stack[:0]
	if spilled {
		return p.seen, true, true
	}
	return p.repeatInline[:nInline], true, true
}

// countFreshShared gives the owners that findMulti found to the reference words
// of a fresh tree, so that releasing the tree and a later tree that also owns
// the record count it once per owner, as C does (the caller holds the lease).
func (p *Parser) countFreshShared() {
	c := p.core
	for h, n := range p.multi {
		w := &p.refs[h>>(recShift+1)].refs[(h>>1)&recMask]
		if uint64(*w&countMask)+uint64(n) > uint64(c.countLimit.Load()) {
			c.limitPanic("reference count limit reached")
		}
		*w += n
		counters.shared.Add(int64(n))
	}
}

// cloneState gives the heap leaf copy r its own scanner-state bytes (C/subtree.c:271-275).
func (p *Store) cloneState(r *rec, cur *arenaCur) {
	if r.childCount != 0 || r.flags&heapHasExternalTokens == 0 || r.namedChildCount == 0 {
		return
	}
	var off uint32
	if cur == &p.core.ec {
		off = p.allocStateEdit(r.namedChildCount)
	} else {
		off = p.allocState(cur, r.namedChildCount, cur == &p.core.pc && p.logging)
	}
	copy(p.stateBytes(off, r.namedChildCount), p.stateBytes(r.visibleDescendantCount, r.namedChildCount))
	r.visibleDescendantCount = off
}

// compressionProgressOperations is the public progress contribution of one
// requested compression: C/parser.c:1955-1956 adds the requested size i (not the
// rotations C/subtree.c:333 actually completed), shifted by 4 and raised to
// at least 1, narrowed to uint8_t. The minimum applies before narrowing, so
// i=4096 contributes 0.
func compressionProgressOperations(i uint32) int {
	n := i >> 4
	if n == 0 {
		n = 1
	}
	return int(uint8(n))
}

// C/parser.c:1919 ts_parser__balance_subtree. The work stack and the temporary
// stack of compress grow through the ledger (push), so that every array they make is
// counted when it is made; the deferred function keeps them for the next balance.
func (p *Parser) balance() bool {
	if p.preBalance != nil {
		p.preBalance() // tests only
	}
	repeats, hasRepeats, ok := p.findMultiInto()
	if !ok {
		p.seen = p.seen[:0]
		return false
	}
	if hasRepeats && p.multi == nil && p.progress == nil {
		// findMulti already walked every new node in DFS pre-order and collected
		// every new repeat-spine root. Balance only those spines instead of
		// traversing the entire tree a second time.
		if len(repeats) == 0 {
			p.seen = p.seen[:0]
			return true
		}
		stack := p.scratch[:0]
		tmp := p.compressTmp[:0]
		ledActive := p.led.Active()
		// ledgerWork is the ledger-only counterpart of the public counter
		// on this no-callback path: actual compression work polls the
		// ledger here, never p.opCount (see compressionProgressOperations).
		ledgerWork := 0
		anyZero := false
		trackVisited := len(repeats) > 1
		if ledActive {
			defer func() {
				if anyZero && !p.fresh {
					p.clearNewMarks()
				}
				p.scratch, p.compressTmp, p.seen = stack[:0], tmp[:0], p.seen[:0]
			}()
		}
		for _, root := range repeats {
			rr := p.rec(root)
			if rr.repeatDepth == 0 {
				continue
			}
			// C/parser.c:1919-1974 ts_parser__balance_subtree visits each node at
			// most once. When an earlier root compressed through a same-symbol
			// repeatDepth==0 node (zeroHasSymChild), its walk may already have
			// balanced a descendant that findMulti also listed in repeats; skip
			// it here instead of compressing it a second time.
			if anyZero {
				if p.fresh {
					idx := uint32(root >> 1)
					if p.reachBits[idx>>6]&(uint64(1)<<(idx&63)) == 0 {
						continue
					}
				} else if rr.flags&heapMark != 0 {
					continue
				}
			}
			sym := rr.symbol
			zeroHasSymChild := false
			if len(stack) == cap(stack) {
				stack = grow(&p.led, stack, 1)
			}
			stack = append(stack, root)
			for len(stack) > 0 {
				if ledActive {
					ledgerWork++
					if ledgerWork >= operationsPerCheck {
						ledgerWork = 0
						if !p.led.Check(false) {
							p.stop = stopProgress
							return false
						}
					}
				}
				tree := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				r := p.rec(tree)
				if zeroHasSymChild && trackVisited {
					if p.fresh {
						idx := uint32(tree >> 1)
						p.reachBits[idx>>6] &^= uint64(1) << (idx & 63)
					} else {
						r.flags |= heapMark
					}
				}
				k := p.kidSpan(r.childrenStart, r.childCount)
				var r1, r2 *rec
				compressed := false
				if r.repeatDepth > 0 && r.flags&heapRepeatSpineAlias == 0 {
					c1, c2 := k[0], k[len(k)-1]
					var d1, d2 uint32
					if c1&1 == 0 {
						r1 = p.rec(c1)
						if p.ext.active && r1.childCount == 0 && r1.flags&heapHasExternalTokens != 0 {
							d1 = p.repeatDepthExt(c1)
						} else {
							d1 = uint32(r1.repeatDepth)
						}
					}
					if c2&1 == 0 {
						r2 = p.rec(c2)
						if p.ext.active && r2.childCount == 0 && r2.flags&heapHasExternalTokens != 0 {
							d2 = p.repeatDepthExt(c2)
						} else {
							d2 = uint32(r2.repeatDepth)
						}
					}
					if d1 > d2 {
						compressed = true
						for i := (d1 - d2) / 2; i > 0; i /= 2 {
							zero, rotated, aliasBlocked := p.compressCount(tree, i, &tmp)
							if zero {
								zeroHasSymChild = true
								anyZero = true
							}
							p.compressions++
							if ledActive { // scaled by the compression work performed
								ops := int(rotated >> 4)
								if ops == 0 {
									ops = 1
								}
								ledgerWork += ops
								if ledgerWork >= operationsPerCheck {
									ledgerWork = 0
									if !p.led.Check(false) {
										p.stop = stopProgress
										return false
									}
								}
							}
							if rotated == 0 || aliasBlocked {
								break
							}
						}
					}
				}
				if !compressed && r.repeatDepth > 0 && len(k) == 2 && r.flags&heapRepeatSpineAlias == 0 {
					if r1 != nil && (zeroHasSymChild || r1.repeatDepth > 0) && r1.symbol == sym && r1.childCount >= 2 && (p.fresh || r1.flags&heapNew != 0) {
						if len(stack) == cap(stack) {
							stack = grow(&p.led, stack, 1)
						}
						stack = append(stack, k[0])
					}
					if r2 != nil && (zeroHasSymChild || r2.repeatDepth > 0) && r2.symbol == sym && r2.childCount >= 2 && (p.fresh || r2.flags&heapNew != 0) {
						if len(stack) == cap(stack) {
							stack = grow(&p.led, stack, 1)
						}
						stack = append(stack, k[1])
					}
					continue
				}
				for _, child := range k {
					if child&1 == 0 {
						cr := p.rec(child)
						if (zeroHasSymChild || cr.repeatDepth > 0) && cr.symbol == sym && cr.childCount >= 2 && (p.fresh || cr.flags&heapNew != 0) {
							if len(stack) == cap(stack) {
								stack = grow(&p.led, stack, 1)
							}
							stack = append(stack, child)
						}
					}
				}
			}
		}
		if !ledActive {
			if anyZero && !p.fresh {
				p.clearNewMarks()
			}
			p.scratch, p.compressTmp, p.seen = stack[:0], tmp[:0], p.seen[:0]
		}
		return true
	}
	p.seen = p.seen[:0]
	stack := p.scratch[:0]
	if p.childCount(p.finished) > 0 && !p.shared(p.finished) {
		if len(stack) == cap(stack) {
			stack = grow(&p.led, stack, 1)
		}
		stack = append(stack, p.finished)
	}
	tmp := p.compressTmp[:0] // the compress stack: kept on the parser, so a balance step allocates nothing in steady state
	if p.led.Active() {
		defer func() { p.scratch, p.compressTmp = stack[:0], tmp[:0] }()
	}
	// ledgerWork accumulates actual compression work for ledger polls only;
	// the public counter uses compressionProgressOperations' requested size.
	ledgerWork := 0
	for len(stack) > 0 {
		if p.led.Active() || p.progress != nil {
			if !p.checkProgress(1) { // C/parser.c:1933
				return false
			}
		}
		tree := stack[len(stack)-1]
		r := p.rec(tree)
		k := p.kidSpan(r.childrenStart, r.childCount)
		if r.repeatDepth > 0 && r.flags&heapRepeatSpineAlias == 0 {
			c1, c2 := k[0], k[len(k)-1]
			delta := int64(p.repeatDepth(c1)) - int64(p.repeatDepth(c2))
			if delta > 0 {
				for i := uint32(delta) / 2; i > 0; i /= 2 {
					_, rotated, aliasBlocked := p.compressCount(tree, i, &tmp)
					p.compressions++
					if p.led.Active() {
						ops := int(rotated >> 4)
						if ops == 0 {
							ops = 1
						}
						ledgerWork += ops
					}
					if p.led.Active() || p.progress != nil { // C/parser.c:1955-1956
						ops := compressionProgressOperations(i)
						before := p.opCount
						if !p.checkProgress(ops) {
							return false
						}
						if before+ops >= operationsPerCheck {
							ledgerWork = 0
						} else if p.led.Active() && ledgerWork >= operationsPerCheck {
							ledgerWork = 0
							if !p.led.Check(false) {
								p.stop = stopProgress
								return false
							}
						}
					}
					if rotated == 0 || aliasBlocked {
						// Keep the break for the tree work, but C/parser.c:1948-1958
						// has no break: it still calls check_progress once for
						// every remaining i. Issue those calls separately, in
						// C's order, because C resets its counter at each
						// threshold crossing.
						if p.led.Active() || p.progress != nil {
							for j := i / 2; j > 0; j /= 2 {
								if !p.checkProgress(compressionProgressOperations(j)) {
									return false
								}
							}
						}
						break
					}
				}
			}
		}
		stack = stack[:len(stack)-1]
		for _, child := range k {
			if child&1 == 0 && p.rec(child).childCount > 0 && !p.shared(child) {
				if len(stack) == cap(stack) {
					stack = grow(&p.led, stack, 1)
				}
				stack = append(stack, child)
			}
		}
	}
	p.scratch, p.compressTmp = stack[:0], tmp[:0]
	return true
}

// copyHeapLeaf returns a new record with the content of the heap leaf h and
// its own copy of the scanner-state bytes (C/subtree.c:271-275).
func (p *Store) copyHeapLeaf(h Handle) Handle {
	r := *p.rec(h)
	r.flags &^= heapNew | heapMark
	nh := p.claim()
	p.cloneState(&r, &p.core.pc)
	p.nCopy++
	p.fill(nh, r)
	*p.recMeta(nh) = *p.recMeta(h)
	return nh
}
