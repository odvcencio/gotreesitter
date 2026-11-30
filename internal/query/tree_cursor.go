package query

import "github.com/odvcencio/gotreesitter/internal/ccore"

// treeCursorStep mirrors C TreeCursorStep (C/tree_cursor.h).
type treeCursorStep uint8

const (
	treeCursorStepNone treeCursorStep = iota
	treeCursorStepHidden
	treeCursorStepVisible
)

// treeCursorEntry mirrors C TreeCursorEntry (C/tree_cursor.h) over ccore handles.
type treeCursorEntry struct {
	h                    ccore.Handle
	pos                  ccore.Length
	list                 uint32
	slot                 uint32
	childIndex           uint32
	structuralChildIndex uint32
}

// nodeStatus holds the facts C ts_tree_cursor_current_status computes
// (C/tree_cursor.c:506-624).
type nodeStatus struct {
	fieldID                          uint16
	hasLaterSiblings                 bool
	hasLaterNamedSiblings            bool
	canHaveLaterSiblingsWithThisField bool
	supertypes                       [8]uint16
	supertypeCount                   uint8
}

// ccoreTreeCursor walks a ccore.NodeReader tree in exact C TSTreeCursor order
// (C/tree_cursor.c) with zero heap node allocations.
type ccoreTreeCursor struct {
	reader    ccore.NodeReader
	lang      *Language
	rootAlias ccore.Symbol
	stack     []treeCursorEntry
}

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
	if cap(tc.stack) < 64 {
		tc.stack = make([]treeCursorEntry, 0, 64)
	} else {
		tc.stack = tc.stack[:0]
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

// gotoFirstChildInternal is C ts_tree_cursor_goto_first_child_internal
// (C/tree_cursor.c:195-211).
func (tc *ccoreTreeCursor) gotoFirstChildInternal() treeCursorStep {
	it := tc.iterateChildren()
	var entry treeCursorEntry
	var visible bool
	for it.next(&entry, &visible) {
		if visible {
			tc.stack = append(tc.stack, entry)
			return treeCursorStepVisible
		}
		if tc.reader.S.VisibleChildCount(entry.h) > 0 {
			tc.stack = append(tc.stack, entry)
			return treeCursorStepHidden
		}
	}
	return treeCursorStepNone
}

// gotoNextSiblingInternal is C ts_tree_cursor_goto_next_sibling_internal /
// ts_tree_cursor_goto_sibling_internal (C/tree_cursor.c:316-354).
func (tc *ccoreTreeCursor) gotoNextSiblingInternal() treeCursorStep {
	initialSize := len(tc.stack)
	for len(tc.stack) > 1 {
		entry := tc.stack[len(tc.stack)-1]
		tc.stack = tc.stack[:len(tc.stack)-1]

		it := tc.iterateChildren()
		it.childIdx = entry.childIndex
		it.structIdx = entry.structuralChildIndex
		it.pos = entry.pos

		var visible bool
		it.next(&entry, &visible)
		if visible && len(tc.stack)+1 < initialSize {
			break
		}

		for it.next(&entry, &visible) {
			if visible {
				tc.stack = append(tc.stack, entry)
				return treeCursorStepVisible
			}
			if tc.reader.S.VisibleChildCount(entry.h) > 0 {
				tc.stack = append(tc.stack, entry)
				return treeCursorStepHidden
			}
		}
	}
	tc.stack = tc.stack[:initialSize]
	return treeCursorStepNone
}

// gotoParent is C ts_tree_cursor_goto_parent (C/tree_cursor.c:415-424).
func (tc *ccoreTreeCursor) gotoParent() bool {
	for i := len(tc.stack) - 2; i >= 0; i-- {
		if tc.isEntryVisible(i) {
			tc.stack = tc.stack[:i+1]
			return true
		}
	}
	return false
}

// currentNode is C ts_tree_cursor_current_node (C/tree_cursor.c:483-502).
func (tc *ccoreTreeCursor) currentNode() ccore.Node {
	last := &tc.stack[len(tc.stack)-1]
	isExtra := tc.reader.S.Extra(last.h)
	var alias ccore.Symbol
	if !isExtra {
		if len(tc.stack) > 1 {
			parent := &tc.stack[len(tc.stack)-2]
			prod := tc.reader.S.ProductionID(parent.h)
			alias = ccore.Symbol(tc.lang.aliasAt(prod, last.structuralChildIndex))
		} else {
			alias = tc.rootAlias
		}
	}
	return ccore.Node{
		H:     last.h,
		List:  last.list,
		Slot:  last.slot,
		Start: last.pos,
		Alias: alias,
	}
}

// parentNode is C ts_tree_cursor_parent_node (C/tree_cursor.c:637-662).
func (tc *ccoreTreeCursor) parentNode() ccore.Node {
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
			return ccore.Node{
				H:     entry.h,
				List:  entry.list,
				Slot:  entry.slot,
				Start: entry.pos,
				Alias: alias,
			}
		}
	}
	return ccore.Node{}
}

// currentSubtreeIsRepetition is C ts_subtree_is_repetition on
// ts_tree_cursor_current_subtree (C/subtree.h:315-319, C/query.c:3985-3986).
func (tc *ccoreTreeCursor) currentSubtreeIsRepetition() (uint16, bool) {
	h := tc.stack[len(tc.stack)-1].h
	s := tc.reader.S
	if !s.Named(h) && !s.Visible(h) && s.ChildCount(h) != 0 {
		return uint16(s.Symbol(h)), true
	}
	return 0, false
}

// currentStatus is C ts_tree_cursor_current_status (C/tree_cursor.c:506-624).
func (tc *ccoreTreeCursor) currentStatus() nodeStatus {
	var status nodeStatus
	s := tc.reader.S
	lang := tc.lang

	for i := len(tc.stack) - 1; i > 0; i-- {
		entry := &tc.stack[i]
		parent := &tc.stack[i-1]
		parentProd := s.ProductionID(parent.h)

		subtreeSymbol := func(h ccore.Handle, structIdx uint32) uint16 {
			if !s.Extra(h) {
				if alias := lang.aliasAt(parentProd, structIdx); alias != 0 {
					return alias
				}
			}
			return uint16(s.Symbol(h))
		}

		entrySym := subtreeSymbol(entry.h, entry.structuralChildIndex)
		entryMeta := lang.symbolMetadata(entrySym)
		if i != len(tc.stack)-1 && entryMeta.Visible {
			break
		}

		if entryMeta.Supertype && int(status.supertypeCount) < len(status.supertypes) {
			status.supertypes[status.supertypeCount] = entrySym
			status.supertypeCount++
		}

		if !status.hasLaterNamedSiblings {
			list, sibCount := s.ChildSlots(parent.h)
			structIdx := entry.structuralChildIndex
			if !s.Extra(entry.h) {
				structIdx++
			}
			for j := entry.childIndex + 1; j < sibCount; j++ {
				sib := s.ChildHandle(list, sibCount, j)
				sibMeta := lang.symbolMetadata(subtreeSymbol(sib, structIdx))
				if sibMeta.Visible {
					status.hasLaterSiblings = true
					if sibMeta.Named {
						status.hasLaterNamedSiblings = true
						break
					}
				} else if s.VisibleChildCount(sib) > 0 {
					status.hasLaterSiblings = true
					if s.NamedChildCount(sib) > 0 {
						status.hasLaterNamedSiblings = true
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
			if status.fieldID == 0 {
				for _, m := range fmap {
					if !m.Inherited && uint32(m.ChildIndex) == entry.structuralChildIndex {
						status.fieldID = m.FieldID
						break
					}
				}
			}
			if status.fieldID != 0 {
				for _, m := range fmap {
					if m.FieldID == status.fieldID && uint32(m.ChildIndex) > entry.structuralChildIndex {
						status.canHaveLaterSiblingsWithThisField = true
						break
					}
				}
			}
		}
	}
	return status
}

// nodeSymbol is C ts_node_symbol (C/node.c:457-461): alias if present else
// record symbol, mapped through ts_language_public_symbol.
func (tc *ccoreTreeCursor) nodeSymbol(n ccore.Node) uint16 {
	sym := uint16(n.Alias)
	if sym == 0 {
		sym = uint16(tc.reader.S.Symbol(n.H))
	}
	return tc.lang.publicSymbol(sym)
}

// nodeType is C ts_node_type (C/node.c:463-467).
func (tc *ccoreTreeCursor) nodeType(n ccore.Node) string {
	sym := uint16(n.Alias)
	if sym == 0 {
		sym = uint16(tc.reader.S.Symbol(n.H))
	}
	return tc.lang.symbolName(sym)
}

// nodeIsNamed is C ts_node_is_named (C/node.c:505-510).
func (tc *ccoreTreeCursor) nodeIsNamed(n ccore.Node) bool {
	if n.Alias != 0 {
		return tc.lang.symbolMetadata(uint16(n.Alias)).Named
	}
	return tc.reader.S.Named(n.H)
}

// nodeIsMissing is C ts_node_is_missing (C/node.c:512-514).
func (tc *ccoreTreeCursor) nodeIsMissing(n ccore.Node) bool {
	return tc.reader.S.Missing(n.H)
}

// nodeStartByte is C ts_node_start_byte (C/node.c:39).
func (tc *ccoreTreeCursor) nodeStartByte(n ccore.Node) uint32 {
	return n.Start.Bytes()
}

// nodeEndByte is C ts_node_end_byte (C/node.c:449).
func (tc *ccoreTreeCursor) nodeEndByte(n ccore.Node) uint32 {
	return n.Start.Bytes() + tc.reader.S.Size(n.H).Bytes()
}

// nodeStartPoint is C ts_node_start_point (C/node.c:43).
func (tc *ccoreTreeCursor) nodeStartPoint(n ccore.Node) Point {
	return Point{Row: n.Start.Row(), Column: n.Start.Col()}
}

// nodeEndPoint is C ts_node_end_point (C/node.c:453).
func (tc *ccoreTreeCursor) nodeEndPoint(n ccore.Node) Point {
	end := n.Start.Add(tc.reader.S.Size(n.H))
	return Point{Row: end.Row(), Column: end.Col()}
}

// hasChildWithField reports whether C ts_node_child_by_field_id(n, fieldID)
// returns a non-null node (C/node.c:601-671, called at C/query.c:4312).
// It allocates nothing.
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
	lo := 0
	for lo < len(fmap) && fmap[lo].FieldID < fieldID {
		lo++
	}
	if lo == len(fmap) {
		return false
	}
	hi := len(fmap)
	for hi > lo && fmap[hi-1].FieldID > fieldID {
		hi--
	}
	if lo == hi {
		return false
	}
	sub := fmap[lo:hi]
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

// sameNode reports whether a and b refer to the exact same node occurrence in
// the tree (mirroring C `left.id == right.id` in query.c:3671, :3708).
func sameNode(a, b ccore.Node) bool {
	return a.H == b.H && a.List == b.List && a.Slot == b.Slot && a.Start == b.Start && a.Alias == b.Alias
}
