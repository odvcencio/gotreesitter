package engine

import "testing"

// utf16AfterEditLanguage returns the arithmetic test language extended so
// that 'é' (one UTF-16 unit, two UTF-8 bytes) and '😀' (a surrogate pair:
// two UTF-16 units, four UTF-8 bytes) lex as skipped whitespace like
// spaces do. LexState 0 is the start state and LexState 3 is the
// whitespace-skip state in buildArithmeticLanguage. This keeps the
// NUMBER nodes well defined while the document still contains a
// multi-byte character and a non-BMP character.
func utf16AfterEditLanguage(t *testing.T) *Language {
	t.Helper()
	lang := buildArithmeticLanguage()
	if lang == nil || lang.standalone == nil || len(lang.standalone.LexStates) <= 3 {
		t.Fatalf("arithmetic test language has no mutable lex states")
	}
	extra := []LexTransition{
		{Lo: 'é', Hi: 'é', NextState: 3},
		{Lo: '😀', Hi: '😀', NextState: 3},
	}
	lang.standalone.LexStates[0].Transitions = append(lang.standalone.LexStates[0].Transitions, extra...)
	lang.standalone.LexStates[3].Transitions = append(lang.standalone.LexStates[3].Transitions, extra...)
	return lang
}

// TestUTF16AccessorsAfterEditUTF16 checks that the UTF-16 accessors map
// post-edit node offsets through the map for the current (post-edit)
// document, not the pre-edit map.
//
// Old document "1+é😀2": UTF-16 units 1(0) +(1) é(2) 😀(3-4) 2(5);
// UTF-8 bytes 1(0) +(1) é(2-3) 😀(4-7) 2(8). The trailing NUMBER '2'
// spans bytes [8,9), units [5,6).
//
// EditUTF16 inserts "é " (2 UTF-16 units, 3 UTF-8 bytes) at unit 2,
// before the original 'é' and '😀'. New document "1+é é😀2": units
// 1(0) +(1) é(2) space(3) é(4) 😀(5-6) 2(7); bytes 1(0) +(1) é(2-3)
// space(4) é(5-6) 😀(7-10) 2(11). The same NUMBER node now spans
// bytes [11,12), units [7,8). Through the pre-edit map byte 11 and
// unit 7 are out of range, so every assertion below fails without
// the fix. The inserted text is whitespace, so a fresh parse of the
// new document has the same NUMBER node as its third root child.
func TestUTF16AccessorsAfterEditUTF16(t *testing.T) {
	lang := utf16AfterEditLanguage(t)
	parser := NewParser(lang)

	const oldText = "1+é😀2"
	const newText = "1+é é😀2"

	tree, err := parser.ParseUTF16(utf16Units(oldText))
	if err != nil || tree == nil {
		t.Fatalf("ParseUTF16(%q): tree=%v err=%v", oldText, tree, err)
	}
	defer tree.Release()

	root := tree.RootNode()
	if root == nil || root.ChildCount() < 3 {
		t.Fatalf("root = %v, want expression with at least 3 children", root)
	}
	target := root.Child(2)
	if target == nil || target.Type(lang) != "NUMBER" || target.Text(tree.Source()) != "2" {
		t.Fatalf("target before edit = %v, want NUMBER %q", target, "2")
	}
	if target.StartByte() != 8 || target.EndByte() != 9 {
		t.Fatalf("target bytes before edit = %d-%d, want 8-9", target.StartByte(), target.EndByte())
	}
	beforeRange, ok := tree.UTF16RangeForNode(target)
	if !ok || beforeRange.StartCodeUnit != 5 || beforeRange.EndCodeUnit != 6 {
		t.Fatalf("target UTF16 range before edit = %+v, %t; want units [5,6)", beforeRange, ok)
	}
	if got := tree.DescendantForUTF16Range(5, 6); got != target {
		t.Fatalf("DescendantForUTF16Range(5,6) before edit = %v, want the NUMBER node %v", got, target)
	}

	if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 2, NewEndCodeUnit: 4}, utf16Units(newText)) {
		t.Fatal("EditUTF16 inserting \"é \" before é/😀 returned false")
	}

	// The range computed from the NEW document: a fresh parse of
	// newText gives the corresponding NUMBER node at units [7,8).
	freshTree, err := parser.ParseUTF16(utf16Units(newText))
	if err != nil || freshTree == nil {
		t.Fatalf("ParseUTF16(%q): tree=%v err=%v", newText, freshTree, err)
	}
	defer freshTree.Release()
	freshTarget := freshTree.RootNode().Child(2)
	if freshTarget == nil || freshTarget.Type(lang) != "NUMBER" || freshTarget.Text(freshTree.Source()) != "2" {
		t.Fatalf("fresh target = %v, want NUMBER %q", freshTarget, "2")
	}
	wantRange, ok := freshTree.UTF16RangeForNode(freshTarget)
	if !ok {
		t.Fatal("UTF16RangeForNode on fresh parse of new document returned !ok")
	}
	if wantRange.StartCodeUnit != 7 || wantRange.EndCodeUnit != 8 {
		t.Fatalf("fresh target UTF16 range = %+v, want units [7,8)", wantRange)
	}

	if target.StartByte() != 11 || target.EndByte() != 12 {
		t.Fatalf("target bytes after edit = %d-%d, want 11-12 (shifted by inserted \"é \")", target.StartByte(), target.EndByte())
	}
	gotRange, ok := tree.UTF16RangeForNode(target)
	if !ok {
		t.Fatalf("UTF16RangeForNode(target) after EditUTF16 returned !ok, want %+v", wantRange)
	}
	if gotRange != wantRange {
		t.Fatalf("UTF16RangeForNode(target) after EditUTF16 = %+v, want fresh/new-document range %+v", gotRange, wantRange)
	}

	// Byte <-> unit round-trip on the new document at every rune
	// boundary: (byte, unit) pairs for "1+é é😀2".
	boundaries := []struct{ byteOff, unitOff uint32 }{
		{0, 0}, {1, 1}, {2, 2}, {4, 3}, {5, 4}, {7, 5}, {11, 7}, {12, 8},
	}
	for _, tc := range boundaries {
		if got, ok := tree.UTF16OffsetForByte(tc.byteOff); !ok || got != tc.unitOff {
			t.Errorf("UTF16OffsetForByte(%d) after EditUTF16 = %d, %t; want %d, true", tc.byteOff, got, ok, tc.unitOff)
		}
		if got, ok := tree.UTF8ByteForUTF16Offset(tc.unitOff); !ok || got != tc.byteOff {
			t.Errorf("UTF8ByteForUTF16Offset(%d) after EditUTF16 = %d, %t; want %d, true", tc.unitOff, got, ok, tc.byteOff)
		}
	}
	if point, ok := tree.UTF16PointForByte(11); !ok || point != (Point{Row: 0, Column: 7}) {
		t.Errorf("UTF16PointForByte(11) after EditUTF16 = %+v, %t; want {0 7}, true", point, ok)
	}
	if rng, ok := tree.UTF16RangeForByteRange(11, 12); !ok || rng != wantRange {
		t.Errorf("UTF16RangeForByteRange(11,12) after EditUTF16 = %+v, %t; want %+v, true", rng, ok, wantRange)
	}

	// The same node, found by its new range.
	if got := tree.DescendantForUTF16Range(wantRange.StartCodeUnit, wantRange.EndCodeUnit); got != target {
		t.Fatalf("DescendantForUTF16Range(%d,%d) after EditUTF16 = %v, want the same NUMBER node %v", wantRange.StartCodeUnit, wantRange.EndCodeUnit, got, target)
	}
	if got := tree.NamedDescendantForUTF16Range(wantRange.StartCodeUnit, wantRange.EndCodeUnit); got != target {
		t.Fatalf("NamedDescendantForUTF16Range(%d,%d) after EditUTF16 = %v, want the same NUMBER node %v", wantRange.StartCodeUnit, wantRange.EndCodeUnit, got, target)
	}

	// EditUTF16 publishes a layered current map, which retains no
	// flat source to slice, so UTF16SourceForNode must fail closed
	// rather than slice the pre-edit source with post-edit units.
	if got, ok := tree.UTF16SourceForNode(target); ok || got != nil {
		t.Fatalf("UTF16SourceForNode(target) after EditUTF16 = %v, %t; want nil, false", got, ok)
	}
}

// TestUTF16AccessorsStaleAfterRawEdit checks that a plain Tree.Edit
// after EditUTF16 makes the UTF-16 map stale, so every accessor fails
// closed instead of answering through a map for a different document.
func TestUTF16AccessorsStaleAfterRawEdit(t *testing.T) {
	lang := utf16AfterEditLanguage(t)
	parser := NewParser(lang)

	tree, err := parser.ParseUTF16(utf16Units("1+é😀2"))
	if err != nil || tree == nil {
		t.Fatalf("ParseUTF16: tree=%v err=%v", tree, err)
	}
	defer tree.Release()
	target := tree.RootNode().Child(2)
	if target == nil {
		t.Fatal("root has no third child (NUMBER) before edit")
	}
	if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 2, NewEndCodeUnit: 4}, utf16Units("1+é é😀2")) {
		t.Fatal("EditUTF16 returned false")
	}
	// Sanity: accessors work on the current document before the raw edit.
	if _, ok := tree.UTF16OffsetForByte(5); !ok {
		t.Fatal("UTF16OffsetForByte(5) before raw edit returned !ok")
	}

	// A raw byte edit is not reflected in any UTF-16 map: Tree.Edit
	// sets currentStale (see Tree.Edit in tree.go).
	tree.Edit(InputEdit{
		StartByte: 2, OldEndByte: 2, NewEndByte: 3,
		StartPoint: Point{Column: 2}, OldEndPoint: Point{Column: 2}, NewEndPoint: Point{Column: 3},
	})

	// Byte 5 / unit 4 are valid boundaries in the edited document
	// (the original 'é' starts there), so only the stale marking
	// can reject these conversions.
	if got, ok := tree.UTF16OffsetForByte(5); ok || got != 0 {
		t.Errorf("UTF16OffsetForByte(5) after raw Edit = %d, %t; want 0, false", got, ok)
	}
	if got, ok := tree.UTF8ByteForUTF16Offset(4); ok || got != 0 {
		t.Errorf("UTF8ByteForUTF16Offset(4) after raw Edit = %d, %t; want 0, false", got, ok)
	}
	if got, ok := tree.UTF16PointForByte(5); ok || got != (Point{}) {
		t.Errorf("UTF16PointForByte(5) after raw Edit = %+v, %t; want {}, false", got, ok)
	}
	if got, ok := tree.UTF16RangeForNode(target); ok || got != (UTF16Range{}) {
		t.Errorf("UTF16RangeForNode(target) after raw Edit = %+v, %t; want {}, false", got, ok)
	}
	if got, ok := tree.UTF16RangeForByteRange(5, 7); ok || got != (UTF16Range{}) {
		t.Errorf("UTF16RangeForByteRange(5,7) after raw Edit = %+v, %t; want {}, false", got, ok)
	}
	if got := tree.DescendantForUTF16Range(4, 5); got != nil {
		t.Errorf("DescendantForUTF16Range(4,5) after raw Edit = %v, want nil", got)
	}
	if got := tree.NamedDescendantForUTF16Range(4, 5); got != nil {
		t.Errorf("NamedDescendantForUTF16Range(4,5) after raw Edit = %v, want nil", got)
	}
	if got, ok := tree.UTF16SourceForNode(target); ok || got != nil {
		t.Errorf("UTF16SourceForNode(target) after raw Edit = %v, %t; want nil, false", got, ok)
	}
}
