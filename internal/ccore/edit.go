package ccore

// C/tree.c ts_tree_edit and C/subtree.c ts_subtree_edit.
//
// An edit has two halves. planEdit walks the nodes that the edit reaches, as C
// does, and notes for each what the edit is in its coordinates. It writes
// nothing. The plan is then applied in one of two ways:
//
//   - In place (Tree.EditInPlace, writePlan), when this tree is the only owner
//     of every node in the plan.
//   - By copying (Tree.edit, copyPlan) otherwise. Every node in the plan gets
//     a new record, with a fresh copy of its child list and its scanner-state
//     bytes, so other owners keep the tree that they have. Untouched subtrees
//     are shared by handle and retained (Tree.edit queues the retains).
//
// C makes that choice for each node (C/subtree.c:285 ts_subtree_make_mut). Here
// one node with a second owner sends the whole edit to the copy, so that an
// edit is either made in full or has written nothing when it is refused.

type editRange struct{ start, oldEnd, newEnd Length } // C Edit

// touches reports whether the edit changes a node that ends, with its
// lookahead, at byte end. Edit and end are in the coordinates of the node.
func (e *editRange) touches(end uint32) bool {
	noop := e.oldEnd.bytes == e.start.bytes && e.newEnd.bytes == e.start.bytes
	return e.start.bytes < end || e.start.bytes == end && !noop
}

// apply returns the padding and the size of a node after the edit.
func (e *editRange) apply(padding, size Length) (Length, Length) {
	total := lenAdd(padding, size)
	switch {
	case e.oldEnd.bytes <= padding.bytes: // in the space before the node: the node moves
		padding = lenAdd(e.newEnd, lenSub(padding, e.oldEnd))
	case e.start.bytes < padding.bytes: // from that space into the node: the node shrinks
		size = lenSaturatingSub(size, lenSub(e.oldEnd, padding))
		padding = e.newEnd
	case e.start.bytes < total.bytes || e.start.bytes == total.bytes && e.oldEnd.bytes == e.start.bytes: // in the node
		size = lenAdd(lenSub(e.newEnd, padding), lenSaturatingSub(total, e.oldEnd))
	}
	return padding, size
}

// editStep is one node that an edit changes.
type editStep struct {
	h            Handle    // a leaf that stays in its handle: the new handle
	parent, slot uint32    // the step of its parent and its place in the child list
	edit         editRange // in the coordinates of the node
	grows        bool      // a leaf that no longer fits its handle and needs a record
}

// editStepsOnStack is the length of the plans that need no memory from the heap.
// One key typed into a file of 2 to 145 KB changes 3 to 44 nodes (36 files in 25
// languages).
const editStepsOnStack = 64

// planEdit is C/subtree.c:634 ts_subtree_edit without its writes. It appends a
// step for every node that the edit changes: a node after its parent, and the
// children of a node one after the other, in the order of its child list. grown
// is the step of a leaf that outgrows its handle (0: none, or the root). With
// sole set the plan gives up, and returns false, at a node that has a second
// owner and at a second leaf that outgrows its handle. All of the new text goes
// to one leaf, so the second can only come from points that do not fit the text.
//
// C stops at the first child after the edit that does not depend on its column. So it depends
// on the shape of the lists whether it changes a later one on the line that does. With line
// set, the plan has all of them. A local reparse needs that: its lists are flatter than C's.
// C also compares columns that count from the start of the node. So it does not see that a line
// moves if the line break goes that comes directly after the token before the node.
func (s *Store) planEdit(steps []editStep, root Handle, edit editRange, sole, line bool) (plan []editStep, grown int, ok bool) {
	if !edit.touches(s.totalSize(root).bytes + s.lookaheadBytes(root)) {
		return steps, 0, true
	}
	steps = append(steps, editStep{h: root, edit: edit})
	lineMoved := edit.newEnd.col != edit.oldEnd.col
	for i := 0; i < len(steps); i++ {
		st := &steps[i]
		h, edit := st.h, st.edit
		if h&1 != 0 {
			padding, size := edit.apply(s.padding(h), s.size(h))
			if st.h, st.grows = editedLeaf(h, padding, size, s.lookaheadBytes(h)); st.grows {
				if sole && grown != 0 {
					return steps, 0, false
				}
				grown = i
			}
			continue
		}
		if sole && s.refs[h>>(recShift+1)].refs[(h>>1)&recMask]&countMask != 0 {
			return steps, 0, false
		}
		r := s.rec(h)
		insertion := edit.oldEnd.bytes == edit.start.bytes
		columnShifted := edit.newEnd.col != edit.oldEnd.col || line && lineMoved
		dependsOnColumn := r.flags&heapDependsOnColumn != 0
		var padding, left, right Length
		if dependsOnColumn {
			padding, _ = edit.apply(r.padding, r.size)
		}
		for j, child := range s.kidSpan(r.childrenStart, r.childCount) {
			total, lookahead := s.totalSize(child), s.lookaheadBytes(child)
			left, right = right, lenAdd(right, total)
			if right.bytes+lookahead < edit.start.bytes { // the child ends before the edit
				continue
			}
			// Stop at a child that starts after the edit. If the node or the child
			// depends on its column, go on to the next line.
			if (left.bytes > edit.oldEnd.bytes || left.bytes == edit.oldEnd.bytes && total.bytes > 0 && j > 0) &&
				(!dependsOnColumn || left.row > padding.row) {
				if !columnShifted || left.row > edit.oldEnd.row {
					break
				}
				if !s.dependsOnColumn(child) {
					if line {
						continue
					}
					break
				}
			}
			ce := editRange{
				start:  lenSaturatingSub(edit.start, left),
				oldEnd: lenSaturatingSub(edit.oldEnd, left),
				newEnd: lenSaturatingSub(edit.newEnd, left),
			}
			if right.bytes > edit.start.bytes || right.bytes == edit.start.bytes && insertion {
				edit.newEnd = edit.start // the first child that touches the edit takes all of the new text
			} else {
				ce.oldEnd, ce.newEnd = ce.start, ce.start // a child before the edit keeps its shape
			}
			if ce.touches(total.bytes + lookahead) {
				steps = append(steps, editStep{h: child, parent: uint32(i), slot: uint32(j), edit: ce})
			}
		}
	}
	return steps, grown, true
}

// editedLeaf returns the handle of a leaf after an edit, or reports that the
// leaf no longer fits a handle (C/subtree.c:155 ts_subtree_can_inline).
func editedLeaf(h Handle, padding, size Length, lookahead uint32) (edited Handle, grows bool) {
	if padding.bytes >= 255 || padding.row >= 16 || padding.col >= 255 || size.bytes >= 255 || size.row != 0 || size.col >= 255 || lookahead >= 16 {
		return h, true
	}
	h &^= Handle(uint64(0xff)<<32 | uint64(0xf)<<40 | uint64(0xff)<<48 | uint64(0xff)<<56)
	h |= Handle(uint64(padding.col)<<32 | uint64(padding.row)<<40 | uint64(padding.bytes)<<48 | uint64(size.bytes)<<56)
	return h | Handle(inlHasChanges), false
}

// grownLeaf is the record of a leaf that outgrew its handle (C/subtree.c:698-717).
func (s *Store) grownLeaf(st *editStep) rec {
	h := st.h
	padding, size := st.edit.apply(s.padding(h), s.size(h))
	var fl uint16 = heapHasChanges
	if uint64(h)&inlVisible != 0 {
		fl |= heapVisible
	}
	if uint64(h)&inlNamed != 0 {
		fl |= heapNamed
	}
	if uint64(h)&inlExtra != 0 {
		fl |= heapExtra
	}
	if uint64(h)&inlDependsOnColumn != 0 {
		fl |= heapDependsOnColumn
	}
	if uint64(h)&inlMissing != 0 {
		fl |= heapMissing
	}
	if uint64(h)&inlKeyword != 0 {
		fl |= heapKeyword
	}
	return rec{padding: padding, size: size, lookaheadBytes: s.lookaheadBytes(h),
		symbol: s.symbol(h), parseState: s.parseState(h), flags: fl}
}

// writePlan applies a plan in place. Every node of the plan has one owner, the
// root is a record, and the step of a leaf that grew holds its new record.
func (s *Store) writePlan(steps []editStep) {
	for i := range steps {
		st := &steps[i]
		if st.h&1 != 0 || st.grows { // a leaf with a new handle
			s.children(steps[st.parent].h)[st.slot] = st.h
			continue
		}
		r := s.rec(st.h)
		r.padding, r.size = st.edit.apply(r.padding, r.size)
		r.flags |= heapHasChanges
	}
}

// addWithoutPage stores a record in a slot of the parse's allocator, if one is
// free in a page that the store has. It returns 0 if there is none. The caller
// holds the lease and the short mutex.
func (s *Store) addWithoutPage(r rec) Handle {
	c := s.core
	s.syncLocked() // the slot can be in a page that is newer than this view
	var idx uint32
	free := len(c.freeRec)
	switch {
	case free > 0:
		idx = c.freeRec[free-1]
	case c.pc.recPage >= 0 && c.pc.recSlot < recPageLen:
		idx = uint32(c.pc.recPage)<<recShift | uint32(c.pc.recSlot)
	default:
		return 0
	}
	if idx > s.recLimit {
		return 0
	}
	if free > 0 {
		c.freeRec = c.freeRec[:free-1]
		s.refs[idx>>recShift].refs[idx&recMask] = 0
	} else {
		c.pc.recSlot++
	}
	*s.recAt(idx) = r
	*s.recMetaAt(idx) = recMeta{}
	return Handle(idx) << 1
}

// copyPlan applies a plan to new records of the edit allocator. It leaves the
// new handle of each node in its step and returns the number of records.
func (s *Store) copyPlan(steps []editStep) (made int) {
	for i := range steps {
		st := &steps[i]
		h := st.h
		switch {
		case st.grows:
			st.h = s.addEdit(s.grownLeaf(st))
		case h&1 == 0:
			// The slot is claimed before the storage that the record will own.
			st.h = s.claimEdit()
			r := *s.rec(h)
			r.padding, r.size = st.edit.apply(r.padding, r.size)
			r.flags |= heapHasChanges
			if n := r.childCount; n > 0 {
				at := s.allocKidsEdit(n)
				copy(s.kidSpan(at, n), s.kidSpan(r.childrenStart, n))
				r.childrenStart = at
			} else {
				s.cloneState(&r, &s.core.ec)
			}
			s.fillEdit(st.h, r)
			*s.recMeta(st.h) = *s.recMeta(h)
		}
		if i > 0 {
			s.children(steps[st.parent].h)[st.slot] = st.h
		}
		if st.h&1 == 0 {
			made++
			s.core.fire("edit-record") // test hook: after an edited record exists
		}
	}
	return made
}

// retainShared queues a retain for every child that a copied node shares with
// the node it was copied from: the children that the edit did not reach
// (lifetime.go, step 6).
func (s *Store) retainShared(steps []editStep, gen uint64, ops []op) []op {
	next := 1 // the steps of children stand in the order of this loop
	for i := range steps {
		if steps[i].h&1 != 0 {
			continue
		}
		for j, k := range s.children(steps[i].h) {
			if next < len(steps) && steps[next].parent == uint32(i) && steps[next].slot == uint32(j) {
				next++
			} else if k != 0 && k&1 == 0 {
				ops = append(ops, op{kind: opRetain, h: k, gen: gen})
			}
		}
	}
	return ops
}
