package engine

import "testing"

// TestOverlayRootEditMarksAtEndPlusLookahead pins the root case of
// C/subtree.c:706,715-716,777 at the overlay root. ts_subtree_edit drops
// an edit (and does not mark the node changed) only when
// edit.start.bytes > end_byte, or when the edit is a no-op
// (old_end == new_end == start, C/subtree.c:706) and
// edit.start.bytes == end_byte, where end_byte is
// total_size.bytes + lookahead_bytes (C/subtree.c:715); every node it
// does not drop is marked at C/subtree.c:777. So at the root, whose
// incoming edit is the edit itself, a real edit starting exactly at
// end+lookahead must still mark, while a no-op edit there must not.
// Children before an edit are different: C hands them a no-op child
// edit (C/subtree.c:826-827), so they keep the strict < rule.
//
// The edits are applied by calling applyOverlayOpToRoot directly on a
// fresh root state, because public Tree.Edit may take the correct core
// route and never reach the overlay. begin is derived from the state
// (endByte + lookaheadBytes) rather than assumed, so the cases hold
// whatever lookahead the parsed root carries.
func TestOverlayRootEditMarksAtEndPlusLookahead(t *testing.T) {
	lang := buildArithmeticLanguage()
	src := []byte("1+2")

	at := func(col uint32) Point { return Point{Row: 0, Column: col} }
	cases := []struct {
		name      string
		edit      func(begin uint32) InputEdit
		wantDirty bool
	}{
		{
			// C/subtree.c:716: start < end+lookahead is never dropped.
			name: "start_before_end_plus_lookahead_real_edit",
			edit: func(begin uint32) InputEdit {
				return InputEdit{
					StartByte:   begin - 1,
					OldEndByte:  begin,
					NewEndByte:  begin,
					StartPoint:  at(begin - 1),
					OldEndPoint: at(begin),
					NewEndPoint: at(begin),
				}
			},
			wantDirty: true,
		},
		{
			// C/subtree.c:716: start == end+lookahead with a real
			// (non-no-op) edit is not dropped and marks at
			// C/subtree.c:777. This is the single-byte branch of
			// applyOverlayOpToRoot.
			name: "start_at_end_plus_lookahead_single_byte_replacement",
			edit: func(begin uint32) InputEdit {
				return InputEdit{
					StartByte:   begin,
					OldEndByte:  begin + 1,
					NewEndByte:  begin + 1,
					StartPoint:  at(begin),
					OldEndPoint: at(begin + 1),
					NewEndPoint: at(begin + 1),
				}
			},
			wantDirty: true,
		},
		{
			// Same C/subtree.c:716 equality case through the
			// non-single-byte overlap branch.
			name: "start_at_end_plus_lookahead_two_byte_replacement",
			edit: func(begin uint32) InputEdit {
				return InputEdit{
					StartByte:   begin,
					OldEndByte:  begin + 2,
					NewEndByte:  begin + 2,
					StartPoint:  at(begin),
					OldEndPoint: at(begin + 2),
					NewEndPoint: at(begin + 2),
				}
			},
			wantDirty: true,
		},
		{
			// C/subtree.c:716: start == end+lookahead with a no-op
			// edit (old_end == new_end == start, C/subtree.c:706)
			// is dropped and does not mark.
			name: "start_at_end_plus_lookahead_noop_edit",
			edit: func(begin uint32) InputEdit {
				return InputEdit{
					StartByte:   begin,
					OldEndByte:  begin,
					NewEndByte:  begin,
					StartPoint:  at(begin),
					OldEndPoint: at(begin),
					NewEndPoint: at(begin),
				}
			},
			wantDirty: false,
		},
		{
			// C/subtree.c:716: start > end+lookahead is dropped
			// and does not mark, even for a real edit.
			name: "start_after_end_plus_lookahead_real_edit",
			edit: func(begin uint32) InputEdit {
				return InputEdit{
					StartByte:   begin + 1,
					OldEndByte:  begin + 2,
					NewEndByte:  begin + 2,
					StartPoint:  at(begin + 1),
					OldEndPoint: at(begin + 2),
					NewEndPoint: at(begin + 2),
				}
			},
			wantDirty: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := NewParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("setup: parse %q: %v", src, err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root == nil || root.owner == nil || root.owner.root == nil {
				t.Fatal("setup: parsed tree has no root owner")
			}
			owner := root.owner
			st := owner.baseOverlayNodeState(owner.root.value, true)
			if st == nil {
				t.Fatal("setup: baseOverlayNodeState returned nil")
			}
			if st.dirty {
				t.Fatal("setup: fresh root state is already dirty")
			}
			begin := st.endByte + st.lookaheadBytes()
			if begin == 0 {
				t.Fatal("setup: root end+lookahead is 0, want a positive bound")
			}
			edit := tc.edit(begin)
			// Production always passes extendAtEndBoundary=true for the
			// root: ensureOverlay sets it and applyOverlayOp forwards
			// ov.extendAtEndBoundary (see tree.go).
			applyOverlayOpToRoot(st, overlayOp{edit: edit, includePadding: true}, true)
			if st.dirty != tc.wantDirty {
				t.Errorf("edit start=%d oldEnd=%d newEnd=%d (endByte=%d lookahead=%d): root dirty=%t, want %t",
					edit.StartByte, edit.OldEndByte, edit.NewEndByte,
					st.endByte, st.lookaheadBytes(), st.dirty, tc.wantDirty)
			}
		})
	}
}

// TestOverlayRootNoopPointsDifferWithZeroLookahead covers a byte no-op
// whose points differ at the root end with lookahead 0. The root rule
// at C/subtree.c:706,715-716 drops such an edit: it is a no-op in
// bytes and its start is exactly end plus lookahead. The resize path
// for a pure insertion at the end must still apply to a real
// insertion at the same position.
func TestOverlayRootNoopPointsDifferWithZeroLookahead(t *testing.T) {
	lang := buildArithmeticLanguage()
	src := []byte("1+2")
	cases := []struct {
		name       string
		edit       func(endByte uint32, endPoint Point) InputEdit
		wantDirty  bool
		wantEndCol uint32
	}{
		{
			name: "noop_points_differ",
			edit: func(endByte uint32, endPoint Point) InputEdit {
				return InputEdit{
					StartByte:   endByte,
					OldEndByte:  endByte,
					NewEndByte:  endByte,
					StartPoint:  endPoint,
					OldEndPoint: endPoint,
					NewEndPoint: Point{Row: endPoint.Row, Column: endPoint.Column + 1},
				}
			},
			wantDirty:  false,
			wantEndCol: 0,
		},
		{
			name: "real_insertion_at_end",
			edit: func(endByte uint32, endPoint Point) InputEdit {
				return InputEdit{
					StartByte:   endByte,
					OldEndByte:  endByte,
					NewEndByte:  endByte + 1,
					StartPoint:  endPoint,
					OldEndPoint: endPoint,
					NewEndPoint: Point{Row: endPoint.Row, Column: endPoint.Column + 1},
				}
			},
			wantDirty:  true,
			wantEndCol: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := NewParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("setup: parse %q: %v", src, err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root == nil || root.owner == nil || root.owner.root == nil {
				t.Fatal("setup: parsed tree has no root owner")
			}
			owner := root.owner
			st := owner.baseOverlayNodeState(owner.root.value, true)
			if st == nil {
				t.Fatal("setup: baseOverlayNodeState returned nil")
			}
			if st.dirty {
				t.Fatal("setup: fresh root state is already dirty")
			}
			if !st.isRoot {
				t.Fatal("setup: root state isRoot is false")
			}
			st.handle = 0
			if got := st.lookaheadBytes(); got != 0 {
				t.Fatalf("setup: lookahead = %d, want 0", got)
			}
			endByte := st.endByte
			endPoint := st.endPoint
			if endByte == 0 {
				t.Fatal("setup: root endByte is 0, want a positive end")
			}
			edit := tc.edit(endByte, endPoint)
			applyOverlayOpToRoot(st, overlayOp{edit: edit, includePadding: true}, true)
			if st.dirty != tc.wantDirty {
				t.Errorf("root dirty = %t, want %t", st.dirty, tc.wantDirty)
			}
			wantEndPoint := endPoint
			wantEndPoint.Column += tc.wantEndCol
			if st.endPoint != wantEndPoint {
				t.Errorf("root endPoint = %+v, want %+v", st.endPoint, wantEndPoint)
			}
		})
	}
}
