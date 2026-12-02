package query

import (
	"math"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// TreeStep mirrors C TreeCursorStep (C/tree_cursor.h).
type TreeStep uint8

const (
	TreeStepNone TreeStep = iota
	TreeStepHidden
	TreeStepVisible
)

// treeCursorEntry mirrors C TreeCursorEntry (C/tree_cursor.h) over ccore handles.
type treeCursorEntry struct {
	h                    ccore.Handle
	pos                  ccore.Length
	list                 uint32
	slot                 uint32
	childIndex           uint32
	structuralChildIndex uint32
	visOrdinal           uint32
	occID                uint32
}

// occStep records one visible-child link in the occurrence ancestry arena of a
// ccoreTreeCursor so captures can be resolved back to exact (parent, ordinal)
// occurrences even when shared zero-width parent records repeat at the same byte.
type occStep struct {
	parent uint32
	ord    uint32
}

// NodeStatus holds the facts C ts_tree_cursor_current_status computes
// (C/tree_cursor.c:506-624).
type NodeStatus struct {
	FieldID                           uint16
	HasLaterSiblings                  bool
	HasLaterNamedSiblings             bool
	CanHaveLaterSiblingsWithThisField bool
	Supertypes                        [8]uint16
	SupertypeCount                    uint8
	ExtraSupertypes                   []uint16
}

// AddSupertype records a supertype symbol on s without truncating past 8 entries.
func (s *NodeStatus) AddSupertype(sym uint16) {
	if int(s.SupertypeCount) < len(s.Supertypes) {
		s.Supertypes[s.SupertypeCount] = sym
		s.SupertypeCount++
		return
	}
	s.ExtraSupertypes = append(s.ExtraSupertypes, sym)
}

// HasAnySupertype reports whether s carries at least one supertype symbol.
func (s *NodeStatus) HasAnySupertype() bool {
	return s.SupertypeCount > 0 || len(s.ExtraSupertypes) > 0
}

// HasSupertype reports whether sym is among the recorded supertypes on s.
func (s *NodeStatus) HasSupertype(sym uint16) bool {
	for k := uint8(0); k < s.SupertypeCount; k++ {
		if s.Supertypes[k] == sym {
			return true
		}
	}
	for _, extra := range s.ExtraSupertypes {
		if extra == sym {
			return true
		}
	}
	return false
}

// TreeCursor is the store-agnostic cursor contract driven by GenericCursor.
// Implementations operate on value or pointer node types N without boxing.
type TreeCursor[N comparable] interface {
	GotoFirstChildInternal() TreeStep
	GotoNextSiblingInternal() TreeStep
	GotoParent() bool
	CurrentNode() N
	ParentNode() N
	IsNull(N) bool
	CurrentSubtreeIsRepetition() (uint16, bool)
	CurrentStatus() NodeStatus
	NodeSymbol(N) uint16
	NodeType(N) string
	NodeIsNamed(N) bool
	NodeIsMissing(N) bool
	NodeStartByte(N) uint32
	NodeEndByte(N) uint32
	NodeStartPoint(N) Point
	NodeEndPoint(N) Point
	HasChildWithField(N, uint16) bool
	SameNode(a, b N) bool
}

// ccoreTreeCursor walks a ccore.NodeReader tree in exact C TSTreeCursor order
// (C/tree_cursor.c) with zero heap node allocations.
type ccoreTreeCursor struct {
	reader    ccore.NodeReader
	lang      *Language
	rootAlias ccore.Symbol
	rootMask  uint32
	stack     []treeCursorEntry
	occNodes  []occStep
}

var _ TreeCursor[ccore.Node] = (*ccoreTreeCursor)(nil)

type cursorChildIter struct {
	s          *ccore.Store
	lang       *Language
	list       uint32
	count      uint32
	prod       uint16
	pos        ccore.Length
	childIdx   uint32
	structIdx  uint32
}

// reset is C ts_tree_cursor_init / ts_tree_cursor_reset (C/tree_cursor.c:168-186).
func (tc *ccoreTreeCursor) reset(reader ccore.NodeReader, lang *Language, node ccore.Node) {
	tc.reader = reader
	tc.lang = lang
	tc.rootAlias = node.Alias
	tc.rootMask = node.Mask
	if cap(tc.stack) < 64 {
		tc.stack = make([]treeCursorEntry, 0, 64)
	} else {
		tc.stack = tc.stack[:0]
	}
	if cap(tc.occNodes) < 64 {
		tc.occNodes = make([]occStep, 1, 64)
	} else {
		tc.occNodes = tc.occNodes[:1]
		tc.occNodes[0] = occStep{}
	}
	if node.H != 0 {
		tc.stack = append(tc.stack, treeCursorEntry{
			h:    node.H,
			pos:  node.Start,
			list: node.List,
			slot: node.Slot,
		})
	}
}

// isEntryVisible is C ts_tree_cursor_is_entry_visible (C/tree_cursor.c:23-37).
func (tc *ccoreTreeCursor) isEntryVisible(index int) bool {
	entry := &tc.stack[index]
	if index == 0 || tc.reader.S.Visible(entry.h) {
		return true
	}
	if !tc.reader.S.Extra(entry.h) {
		parent := &tc.stack[index-1]
		prod := tc.reader.S.ProductionID(parent.h)
		return tc.lang.aliasAt(prod, entry.structuralChildIndex) != 0
	}
	return false
}

// iterateChildren is C ts_tree_cursor_iterate_children (C/tree_cursor.c:39-63).
func (tc *ccoreTreeCursor) iterateChildren() cursorChildIter {
	top := &tc.stack[len(tc.stack)-1]
	list, count := tc.reader.S.ChildSlots(top.h)
	if count == 0 {
		return cursorChildIter{}
	}
	return cursorChildIter{
		s:     tc.reader.S,
		lang:  tc.lang,
		list:  list,
		count: count,
		prod:  tc.reader.S.ProductionID(top.h),
		pos:   top.pos,
	}
}

// next is C ts_tree_cursor_child_iterator_next (C/tree_cursor.c:65-102).
func (it *cursorChildIter) next(out *treeCursorEntry, visible *bool) bool {
	if it.childIdx >= it.count {
		return false
	}
	s := it.s
	child := s.ChildHandle(it.list, it.count, it.childIdx)
	slot := it.childIdx
	if !ccore.LargeSlot(it.list) {
		slot = it.list + it.childIdx
	}
	*out = treeCursorEntry{
		h:                    child,
		pos:                  it.pos,
		list:                 it.list,
		slot:                 slot,
		childIndex:           it.childIdx,
		structuralChildIndex: it.structIdx,
	}
	vis := s.Visible(child)
	if !s.Extra(child) {
		if it.lang.aliasAt(it.prod, it.structIdx) != 0 {
			vis = true
		}
		it.structIdx++
	}
	*visible = vis

	it.pos = it.pos.Add(s.Size(child))
	it.childIdx++
	if it.childIdx < it.count {
		nextChild := s.ChildHandle(it.list, it.count, it.childIdx)
		it.pos = it.pos.Add(s.Padding(nextChild))
	}
	return true
}

// GotoFirstChildInternal is C ts_tree_cursor_goto_first_child_internal
// (C/tree_cursor.c:195-211).
func (tc *ccoreTreeCursor) GotoFirstChildInternal() TreeStep {
	vis := uint32(0)
	if len(tc.stack) > 0 && !tc.isEntryVisible(len(tc.stack)-1) {
		vis = tc.stack[len(tc.stack)-1].visOrdinal
	}
	it := tc.iterateChildren()
	var entry treeCursorEntry
	var visible bool
	for it.next(&entry, &visible) {
		if visible {
			entry.visOrdinal = vis
			tc.stack = append(tc.stack, entry)
			return TreeStepVisible
		}
		if tc.reader.S.VisibleChildCount(entry.h) > 0 {
			entry.visOrdinal = vis
			tc.stack = append(tc.stack, entry)
			return TreeStepHidden
		}
	}
	return TreeStepNone
}

// GotoNextSiblingInternal is C ts_tree_cursor_goto_next_sibling_internal /
// ts_tree_cursor_goto_sibling_internal (C/tree_cursor.c:316-354).
func (tc *ccoreTreeCursor) GotoNextSiblingInternal() TreeStep {
	initialSize := len(tc.stack)
	for len(tc.stack) > 1 {
		entry := tc.stack[len(tc.stack)-1]
		tc.stack = tc.stack[:len(tc.stack)-1]
		vis := entry.visOrdinal

		it := tc.iterateChildren()
		it.childIdx = entry.childIndex
		it.structIdx = entry.structuralChildIndex
		it.pos = entry.pos

		var visible bool
		it.next(&entry, &visible)
		if visible && len(tc.stack)+1 < initialSize {
			break
		}
		if visible {
			vis++
		} else {
			vis += tc.reader.S.VisibleChildCount(entry.h)
		}

		for it.next(&entry, &visible) {
			if visible {
				entry.visOrdinal = vis
				tc.stack = append(tc.stack, entry)
				return TreeStepVisible
			}
			if tc.reader.S.VisibleChildCount(entry.h) > 0 {
				entry.visOrdinal = vis
				tc.stack = append(tc.stack, entry)
				return TreeStepHidden
			}
		}
	}
	tc.stack = tc.stack[:initialSize]
	return TreeStepNone
}

// GotoParent is C ts_tree_cursor_goto_parent (C/tree_cursor.c:415-424).
func (tc *ccoreTreeCursor) GotoParent() bool {
	for i := len(tc.stack) - 2; i >= 0; i-- {
		if tc.isEntryVisible(i) {
			tc.stack = tc.stack[:i+1]
			return true
		}
	}
	return false
}

func (tc *ccoreTreeCursor) ensureVisibleOccID(idx int) uint32 {
	if idx <= 0 {
		return 0
	}
	if id := tc.stack[idx].occID; id != 0 {
		return id
	}
	pIdx := idx - 1
	for pIdx > 0 && !tc.isEntryVisible(pIdx) {
		pIdx--
	}
	parentOcc := tc.ensureVisibleOccID(pIdx)
	if uint64(len(tc.occNodes)) >= math.MaxUint32 {
		return 0
	}
	id := uint32(len(tc.occNodes))
	tc.occNodes = append(tc.occNodes, occStep{
		parent: parentOcc,
		ord:    tc.stack[idx].visOrdinal,
	})
	tc.stack[idx].occID = id
	return id
}

// CurrentNode is C ts_tree_cursor_current_node (C/tree_cursor.c:483-502).
func (tc *ccoreTreeCursor) CurrentNode() ccore.Node {
	top := len(tc.stack) - 1
	last := &tc.stack[top]
	isExtra := tc.reader.S.Extra(last.h)
	var alias ccore.Symbol
	if !isExtra {
		if top > 0 {
			parent := &tc.stack[top-1]
			prod := tc.reader.S.ProductionID(parent.h)
			alias = ccore.Symbol(tc.lang.aliasAt(prod, last.structuralChildIndex))
		} else {
			alias = tc.rootAlias
		}
	}
	var occID uint32
	if top > 0 && (alias != 0 || tc.reader.S.Visible(last.h)) {
		occID = tc.ensureVisibleOccID(top)
	}
	return ccore.Node{
		H:       last.h,
		List:    last.list,
		Slot:    last.slot,
		Start:   last.pos,
		Alias:   alias,
		Ordinal: occID,
	}
}

// ParentNode is C ts_tree_cursor_parent_node (C/tree_cursor.c:637-662).
func (tc *ccoreTreeCursor) ParentNode() ccore.Node {
	for i := len(tc.stack) - 2; i >= 0; i-- {
		entry := &tc.stack[i]
		isVisible := true
		var alias ccore.Symbol
		if i > 0 {
			if !tc.reader.S.Extra(entry.h) {
				parent := &tc.stack[i-1]
				prod := tc.reader.S.ProductionID(parent.h)
				alias = ccore.Symbol(tc.lang.aliasAt(prod, entry.structuralChildIndex))
			}
			isVisible = alias != 0 || tc.reader.S.Visible(entry.h)
		} else if !tc.reader.S.Extra(entry.h) {
			alias = tc.rootAlias
		}
		if isVisible {
			var occID uint32
			if i > 0 {
				occID = tc.ensureVisibleOccID(i)
			}
			return ccore.Node{
				H:       entry.h,
				List:    entry.list,
				Slot:    entry.slot,
				Start:   entry.pos,
				Alias:   alias,
				Ordinal: occID,
			}
		}
	}
	return ccore.Node{}
}

// IsNull reports whether n is the zero/null ccore.Node.
func (tc *ccoreTreeCursor) IsNull(n ccore.Node) bool {
	return n.Null()
}

// CurrentSubtreeIsRepetition is C ts_subtree_is_repetition on
// ts_tree_cursor_current_subtree (C/subtree.h:315-319, C/query.c:3985-3986).
func (tc *ccoreTreeCursor) CurrentSubtreeIsRepetition() (uint16, bool) {
	h := tc.stack[len(tc.stack)-1].h
	s := tc.reader.S
	if !s.Named(h) && !s.Visible(h) && s.ChildCount(h) != 0 {
		return uint16(s.Symbol(h)), true
	}
	return 0, false
}

// CurrentStatus is C ts_tree_cursor_current_status (C/tree_cursor.c:506-624).
func (tc *ccoreTreeCursor) CurrentStatus() NodeStatus {
	var status NodeStatus
	s := tc.reader.S
	lang := tc.lang

	if len(tc.stack) == 1 && tc.rootMask != 0 && tc.reader.T != nil {
		for sym, bit := range tc.reader.T.SuperBit {
			if bit != 0 && (tc.rootMask&bit) != 0 {
				status.AddSupertype(lang.publicSymbol(uint16(sym)))
			}
		}
		return status
	}

	for i := len(tc.stack) - 1; i > 0; i-- {
		entry := &tc.stack[i]
		parent := &tc.stack[i-1]
		parentProd := s.ProductionID(parent.h)

		var entryAlias uint16
		if !s.Extra(entry.h) {
			entryAlias = lang.aliasAt(parentProd, entry.structuralChildIndex)
		}
		entrySym := entryAlias
		if entrySym == 0 {
			entrySym = uint16(s.Symbol(entry.h))
		}
		entryMeta := lang.symbolMetadata(entrySym)
		entryVisible := s.Visible(entry.h)
		if entryAlias != 0 {
			entryVisible = entryMeta.Visible
		}
		if i != len(tc.stack)-1 && entryVisible {
			break
		}

		if entryMeta.Supertype {
			status.AddSupertype(entrySym)
		}

		if !status.HasLaterNamedSiblings {
			list, sibCount := s.ChildSlots(parent.h)
			structIdx := entry.structuralChildIndex
			if !s.Extra(entry.h) {
				structIdx++
			}
			for j := entry.childIndex + 1; j < sibCount; j++ {
				sib := s.ChildHandle(list, sibCount, j)
				var sibAlias uint16
				if !s.Extra(sib) {
					sibAlias = lang.aliasAt(parentProd, structIdx)
				}
				sibVisible := s.Visible(sib)
				sibNamed := s.Named(sib)
				if sibAlias != 0 {
					sibMeta := lang.symbolMetadata(sibAlias)
					sibVisible = sibMeta.Visible
					sibNamed = sibMeta.Named
				}
				if sibVisible {
					status.HasLaterSiblings = true
					if sibNamed {
						status.HasLaterNamedSiblings = true
						break
					}
				} else if s.VisibleChildCount(sib) > 0 {
					status.HasLaterSiblings = true
					if s.NamedChildCount(sib) > 0 {
						status.HasLaterNamedSiblings = true
						break
					}
				}
				if !s.Extra(sib) {
					structIdx++
				}
			}
		}

		if !s.Extra(entry.h) {
			fmap := lang.fieldMap(parentProd)
			if status.FieldID == 0 {
				for _, m := range fmap {
					if !m.Inherited && uint32(m.ChildIndex) == entry.structuralChildIndex {
						status.FieldID = m.FieldID
						break
					}
				}
			}
			if status.FieldID != 0 {
				for _, m := range fmap {
					if m.FieldID == status.FieldID && uint32(m.ChildIndex) > entry.structuralChildIndex {
						status.CanHaveLaterSiblingsWithThisField = true
						break
					}
				}
			}
		}
	}
	return status
}

// NodeSymbol is C ts_node_symbol (C/node.c:457-461): alias if present else
// record symbol, mapped through ts_language_public_symbol.
func (tc *ccoreTreeCursor) NodeSymbol(n ccore.Node) uint16 {
	sym := uint16(n.Alias)
	if sym == 0 {
		sym = uint16(tc.reader.S.Symbol(n.H))
	}
	return tc.lang.publicSymbol(sym)
}

// NodeType is C ts_node_type (C/node.c:463-467).
func (tc *ccoreTreeCursor) NodeType(n ccore.Node) string {
	sym := uint16(n.Alias)
	if sym == 0 {
		sym = uint16(tc.reader.S.Symbol(n.H))
	}
	return tc.lang.symbolName(sym)
}

// NodeIsNamed is C ts_node_is_named (C/node.c:505-510).
func (tc *ccoreTreeCursor) NodeIsNamed(n ccore.Node) bool {
	if n.Alias != 0 {
		return tc.lang.symbolMetadata(uint16(n.Alias)).Named
	}
	return tc.reader.S.Named(n.H)
}

// NodeIsMissing is C ts_node_is_missing (C/node.c:512-514).
func (tc *ccoreTreeCursor) NodeIsMissing(n ccore.Node) bool {
	return tc.reader.S.Missing(n.H)
}

// NodeStartByte is C ts_node_start_byte (C/node.c:39).
func (tc *ccoreTreeCursor) NodeStartByte(n ccore.Node) uint32 {
	return n.Start.Bytes()
}

// NodeEndByte is C ts_node_end_byte (C/node.c:449).
func (tc *ccoreTreeCursor) NodeEndByte(n ccore.Node) uint32 {
	return n.Start.Bytes() + tc.reader.S.Size(n.H).Bytes()
}

// NodeStartPoint is C ts_node_start_point (C/node.c:43).
func (tc *ccoreTreeCursor) NodeStartPoint(n ccore.Node) Point {
	return Point{Row: n.Start.Row(), Column: n.Start.Col()}
}

// NodeEndPoint is C ts_node_end_point (C/node.c:453).
func (tc *ccoreTreeCursor) NodeEndPoint(n ccore.Node) Point {
	end := n.Start.Add(tc.reader.S.Size(n.H))
	return Point{Row: end.Row(), Column: end.Col()}
}

// HasChildWithField reports whether C ts_node_child_by_field_id(n, fieldID)
// returns a non-null node (C/node.c:601-671, called at C/query.c:4312).
func (tc *ccoreTreeCursor) HasChildWithField(n ccore.Node, fieldID uint16) bool {
	return tc.hasChildWithField(n.H, fieldID)
}

// hasChildWithField mirrors C ts_node_child_by_field_id (C/node.c:601-671)
// without assuming FieldMapEntries are sorted by FieldID.
func (tc *ccoreTreeCursor) hasChildWithField(h ccore.Handle, fieldID uint16) bool {
	s := tc.reader.S
	lang := tc.lang
recur:
	if fieldID == 0 || s.VisibleChildCount(h) == 0 {
		return false
	}
	prod := s.ProductionID(h)
	fmap := lang.fieldMap(prod)
	if len(fmap) == 0 {
		return false
	}
	var local [8]FieldEntry
	sub := local[:0]
	for _, e := range fmap {
		if e.FieldID == fieldID {
			sub = append(sub, e)
		}
	}
	if len(sub) == 0 {
		return false
	}
	k := 0

	list, count := s.ChildSlots(h)
	var structIdx uint32
	for i := uint32(0); i < count; i++ {
		child := s.ChildHandle(list, count, i)
		if s.Extra(child) {
			continue
		}
		idx := structIdx
		structIdx++
		if idx < uint32(sub[k].ChildIndex) {
			continue
		}
		if sub[k].Inherited {
			if k+1 == len(sub) {
				h = child
				goto recur
			}
			if tc.hasChildWithField(child, fieldID) {
				return true
			}
			k++
			if k == len(sub) {
				return false
			}
			continue
		}
		relevant := s.Visible(child) || lang.aliasAt(prod, idx) != 0
		if relevant || s.VisibleChildCount(child) > 0 {
			return true
		}
		k++
		if k == len(sub) {
			return false
		}
	}
	return false
}

// SameNode reports whether a and b refer to the exact same node occurrence in
// the tree (mirroring C `left.id == right.id` in query.c:3671, :3708).
func (tc *ccoreTreeCursor) SameNode(a, b ccore.Node) bool {
	return a.H == b.H && a.List == b.List && a.Slot == b.Slot && a.Start == b.Start && a.Alias == b.Alias
}
