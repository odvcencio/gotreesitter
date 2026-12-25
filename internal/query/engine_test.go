package query

import (
	"math"
	"sync"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// minimalTestLanguage builds a small valid Language with symbols, fields,
// supertypes, and minimal parse tables for unit-testing compiler edge cases,
// quantifier algebra, error offsets, and cursor controls without external
// grammar blobs.
func minimalTestLanguage() *Language {
	// Symbols:
	// 0: end (hidden)
	// 1: number (visible, named)
	// 2: string (visible, named)
	// 3: "," (visible, anon)
	// 4: "(" (visible, anon)
	// 5: ")" (visible, anon)
	// 6: document (visible, named)
	// 7: array (visible, named)
	// 8: pair (visible, named)
	// 9: value (hidden, named, supertype -> subtypes {1, 2, 7})
	return &Language{
		ABIVersion:  15,
		SymbolCount: 10,
		TokenCount:  6,
		StateCount:  0, // no parse tables -> analysis marks children fallible
		FieldCount:  2,
		SymbolNames: []string{
			"end", "number", "string", ",", "(", ")", "document", "array", "pair", "value",
		},
		SymbolMetadata: []SymbolMetadata{
			{Visible: false, Named: false},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: false},
			{Visible: true, Named: false},
			{Visible: true, Named: false},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: false, Named: true, Supertype: true},
		},
		FieldNames: []string{"", "key", "val"},
		SupertypeMapSlices: [][2]uint16{
			9: {0, 3},
		},
		SupertypeMapEntries: []uint16{1, 2, 7},
	}
}

func TestCompileErrorsAndOffsets(t *testing.T) {
	lang := minimalTestLanguage()

	cases := []struct {
		name       string
		source     string
		wantKind   ErrorKind
		wantOffset uint32
	}{
		{name: "bad_node_type", source: "(nope)", wantKind: ErrorNodeType, wantOffset: 1},
		{name: "bad_anon_node", source: `"nope"`, wantKind: ErrorNodeType, wantOffset: 1},
		{name: "bad_field", source: "(pair badfield: (number))", wantKind: ErrorField, wantOffset: 6},
		{name: "bad_negated_field", source: "(pair !badfield)", wantKind: ErrorField, wantOffset: 7},
		{name: "bad_predicate_capture", source: `((number) @n (#eq? @missing "1"))`, wantKind: ErrorCapture, wantOffset: 20},
		{name: "unterminated_string", source: `"abc`, wantKind: ErrorSyntax, wantOffset: 0},
		{name: "newline_in_string", source: "\"a\nb\"", wantKind: ErrorSyntax, wantOffset: 0},
		{name: "empty_alternation", source: "[]", wantKind: ErrorSyntax, wantOffset: 1},
		{name: "trailing_anchor_in_group", source: "((number) .)", wantKind: ErrorSyntax, wantOffset: 10},
		{name: "dangling_anchor_in_node", source: "(array .)", wantKind: ErrorSyntax, wantOffset: 8},
		{name: "non_supertype_slash", source: "(array/number)", wantKind: ErrorStructure, wantOffset: 0},
		{name: "invalid_subtype_slash", source: "(value/pair)", wantKind: ErrorStructure, wantOffset: 0},
		{name: "invalid_subtype_child", source: "(value (pair))", wantKind: ErrorStructure, wantOffset: 7},
		{name: "bad_predicate_op", source: `((number) @n (#eq @n "1"))`, wantKind: ErrorSyntax, wantOffset: 17},
		{name: "missing_field_colon", source: "(pair key (number))", wantKind: ErrorSyntax, wantOffset: 6},
		{name: "missing_missing_arg", source: "(MISSING !)", wantKind: ErrorSyntax, wantOffset: 9},
		{name: "missing_bad_named", source: "(MISSING bogus)", wantKind: ErrorNodeType, wantOffset: 9},
		{name: "missing_bad_anon", source: `(MISSING "bogus")`, wantKind: ErrorNodeType, wantOffset: 10},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := Compile(lang, tc.source)
			if err == nil {
				t.Fatalf("Compile(%q) unexpectedly succeeded with %d patterns", tc.source, q.PatternCount())
			}
			if err.Kind != tc.wantKind || err.Offset != tc.wantOffset {
				t.Fatalf("Compile(%q) = (%s, %d), want (%s, %d)", tc.source, err.Kind, err.Offset, tc.wantKind, tc.wantOffset)
			}
		})
	}

	// Incompatible ABI version
	badLang := &Language{ABIVersion: 99}
	if _, err := Compile(badLang, "(number)"); err == nil || err.Kind != ErrorLanguage {
		t.Fatalf("bad ABI = %v, want ErrorLanguage", err)
	}

	// Empty query and comment-only query compile cleanly with 0 patterns.
	for _, src := range []string{"", "   \n; just a comment\n\t"} {
		q, err := Compile(lang, src)
		if err != nil {
			t.Fatalf("Compile(%q) failed: %v", src, err)
		}
		if q.PatternCount() != 0 {
			t.Fatalf("Compile(%q) pattern count = %d, want 0", src, q.PatternCount())
		}
	}

	// AllowImpossiblePatterns accepts supertype mismatch under option.
	q, err := CompileWithOptions(lang, "(value (pair))", CompileOptions{AllowImpossiblePatterns: true})
	if err != nil || q == nil {
		t.Fatalf("AllowImpossiblePatterns failed: %v", err)
	}
	if _, err := CompileWithOptions(lang, "(value (pair))", CompileOptions{AllowImpossiblePatterns: true, CheckSupertypeSubtypes: true}); err == nil || err.Kind != ErrorStructure {
		t.Fatalf("CheckSupertypeSubtypes = %v, want ErrorStructure", err)
	}
}

func TestQuantifierAlgebraAndCaptureQuantifiers(t *testing.T) {
	// Exhaustive sanity checks on mul, join, add identities.
	all := []rawQuantifier{
		rawQuantifierZero,
		rawQuantifierZeroOrOne,
		rawQuantifierZeroOrMore,
		rawQuantifierOne,
		rawQuantifierOneOrMore,
	}
	for _, q := range all {
		if quantifierMul(rawQuantifierZero, q) != rawQuantifierZero {
			t.Fatalf("0 * %v != 0", q)
		}
		if quantifierMul(rawQuantifierOne, q) != q {
			t.Fatalf("1 * %v != %v", q, q)
		}
		if quantifierAdd(rawQuantifierZero, q) != q {
			t.Fatalf("0 + %v != %v", q, q)
		}
		if quantifierJoin(q, q) != q {
			t.Fatalf("join(%v, %v) != %v", q, q, q)
		}
	}

	lang := minimalTestLanguage()
	q, err := Compile(lang, `
(array
  (number) @one
  (string)? @opt
  (number)* @star
  (string)+ @plus
  [(number) @alt (string) @alt]
  [(number) @half (string)])
`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Quantifier{
		"one":  QuantifierOne,
		"opt":  QuantifierZeroOrOne,
		"star": QuantifierZeroOrMore,
		"plus": QuantifierOneOrMore,
		"alt":  QuantifierOne,
		"half": QuantifierZeroOrOne,
	}
	for i := uint32(0); i < q.CaptureCount(); i++ {
		name := q.CaptureNameForID(i)
		got := q.CaptureQuantifierForID(0, i)
		if got != want[name] {
			t.Errorf("capture @%s quantifier = %s, want %s", name, got, want[name])
		}
	}
}

func TestDisableCaptureDisablePatternAndMetadata(t *testing.T) {
	lang := minimalTestLanguage()
	src := `(number) @a @b @c
(string) @s
((number) @x (string) @y)`
	q, err := Compile(lang, src)
	if err != nil {
		t.Fatal(err)
	}
	if q.PatternCount() != 3 {
		t.Fatalf("PatternCount = %d, want 3", q.PatternCount())
	}
	if !q.IsPatternRooted(0) || !q.IsPatternRooted(1) || q.IsPatternRooted(2) {
		t.Fatalf("rooted flags = (%v, %v, %v), want (true, true, false)",
			q.IsPatternRooted(0), q.IsPatternRooted(1), q.IsPatternRooted(2))
	}
	if q.PatternStartByte(0) != 0 || q.PatternEndByte(0) <= q.PatternStartByte(0) {
		t.Fatalf("pattern 0 byte range = %d-%d", q.PatternStartByte(0), q.PatternEndByte(0))
	}
	q.DisableCapture("b")
	for _, id := range q.steps[0].captureIDs {
		if id != NoStep && q.CaptureNameForID(uint32(id)) == "b" {
			t.Fatal("DisableCapture did not remove @b")
		}
	}
	q.DisablePattern(1)
	for _, entry := range q.patternMap {
		if entry.patternIndex == 1 {
			t.Fatal("DisablePattern did not remove pattern 1 from patternMap")
		}
	}
}

func TestCursorRangesAndLimitsValidation(t *testing.T) {
	cur := NewCursor()
	if cur.SetByteRange(10, 5) {
		t.Fatal("SetByteRange(10, 5) should fail")
	}
	if !cur.SetByteRange(5, 0) || cur.includedRange.EndByte != math.MaxUint32 {
		t.Fatal("SetByteRange(5, 0) should set endByte=MaxUint32")
	}
	if !cur.SetByteRangeExact(0, 0) || cur.includedRange.StartByte != 0 || cur.includedRange.EndByte != 0 {
		t.Fatal("SetByteRangeExact(0, 0) should preserve exact empty range [0,0)")
	}
	if cur.SetByteRangeExact(5, 4) {
		t.Fatal("SetByteRangeExact(5, 4) should fail")
	}
	cur.SetWorkBudget(42)
	if cur.workBudget != 42 {
		t.Fatalf("workBudget = %d, want 42", cur.workBudget)
	}
	if cur.SetPointRange(Point{2, 0}, Point{1, 5}) {
		t.Fatal("SetPointRange(2:0, 1:5) should fail")
	}
	if !cur.SetPointRange(Point{1, 0}, Point{0, 0}) || cur.includedRange.EndPoint != pointMax {
		t.Fatal("SetPointRange(1:0, 0:0) should set endPoint=pointMax")
	}
	if cur.SetContainingByteRange(8, 3) {
		t.Fatal("SetContainingByteRange(8, 3) should fail")
	}
	if cur.SetContainingPointRange(Point{3, 0}, Point{2, 0}) {
		t.Fatal("SetContainingPointRange(3:0, 2:0) should fail")
	}
	cur.SetMatchLimit(7)
	if cur.MatchLimit() != 7 {
		t.Fatalf("MatchLimit = %d, want 7", cur.MatchLimit())
	}
	cur.SetMaxStartDepth(2)
	if cur.maxStartDepth != 2 {
		t.Fatalf("maxStartDepth = %d, want 2", cur.maxStartDepth)
	}
	// Null Exec returns false cleanly.
	cur.Exec(nil, ccore.NodeReader{}, ccore.Node{})
	if _, ok := cur.NextMatch(); ok {
		t.Fatal("NextMatch on nil query should return false")
	}
	if _, _, ok := cur.NextCapture(); ok {
		t.Fatal("NextCapture on nil query should return false")
	}
}

func TestConcurrentCompileAndQueryMetadataRace(t *testing.T) {
	lang := minimalTestLanguage()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				q, err := Compile(lang, `
(array (number)+ @n (string)? @s)
(pair !key val: (value/number) @v (#eq? @v "1"))
(MISSING ")") @m
(ERROR) @e
`)
				if err != nil {
					t.Errorf("Compile failed: %v", err)
					return
				}
				_ = q.StepRecords()
				_ = q.AnalysisRecords()
				_ = q.IsPatternGuaranteedAtStep(0)
			}
		}()
	}
	wg.Wait()
}

func TestQuantifiedSiblingBeforeAnchorCompilation(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, `((array (number)+ @member . (number)))`)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if got := q.PatternCount(); got != 1 {
		t.Fatalf("PatternCount = %d, want 1", got)
	}
	if got := q.CaptureQuantifierForID(0, 0); got != QuantifierOneOrMore {
		t.Fatalf("capture @member quantifier = %s, want +", got)
	}
	hasRepeat := false
	hasImmediate := false
	for _, s := range q.steps {
		if s.alternativeIndex != NoStep {
			hasRepeat = true
		}
		if s.isImmediate {
			hasImmediate = true
		}
	}
	if !hasRepeat || !hasImmediate {
		t.Fatalf("expected repeat and immediate-anchor steps, got hasRepeat=%v hasImmediate=%v steps=%+v", hasRepeat, hasImmediate, q.StepRecords())
	}
}

func TestCursorClearTreeDropsOversizedScratchAndRetainsNormal(t *testing.T) {
	cur := NewCursor()

	// Normal-sized scratch capacities must stay retained across ClearTree.
	cur.states = make([]queryState, 4, 32)
	cur.finishedStates = make([]queryState, 2, 16)
	cur.finishedStatesHeapSize = 2
	cur.patternAttemptWork = make([]uint64, 8, 32)
	cur.patternLiveStates = make([]uint32, 8, 32)
	cur.pool.lists = make([][]NodeCapture, 4, 8)
	cur.pool.lists[0] = make([]NodeCapture, 3, 16)
	wantCap := NodeCapture{Node: 42, StartByte: 7, EndByte: 9, Index: 1}
	cur.pool.lists[0][0] = wantCap
	savedCap := cur.pool.lists[0][:1]
	cur.pool.slots = make([]captureListSlot, 4, 8)
	cur.pool.slots[0].active = true
	cur.pool.freeIDStack = make([]uint32, 0, 8)

	cur.ClearTree()

	if savedCap[0] != wantCap {
		t.Fatalf("ClearTree zeroed caller-held normal capture: got %+v, want %+v", savedCap[0], wantCap)
	}

	if len(cur.states) != 0 || cap(cur.states) != 32 {
		t.Fatalf("normal states = len %d cap %d, want 0/32", len(cur.states), cap(cur.states))
	}
	if len(cur.finishedStates) != 0 || cap(cur.finishedStates) != 16 || cur.finishedStatesHeapSize != 0 {
		t.Fatalf("normal finishedStates = len %d cap %d heap %d, want 0/16/0", len(cur.finishedStates), cap(cur.finishedStates), cur.finishedStatesHeapSize)
	}
	if len(cur.patternAttemptWork) != 0 || cap(cur.patternAttemptWork) != 32 {
		t.Fatalf("normal patternAttemptWork = len %d cap %d, want 0/32", len(cur.patternAttemptWork), cap(cur.patternAttemptWork))
	}
	if len(cur.patternLiveStates) != 0 || cap(cur.patternLiveStates) != 32 {
		t.Fatalf("normal patternLiveStates = len %d cap %d, want 0/32", len(cur.patternLiveStates), cap(cur.patternLiveStates))
	}
	if len(cur.pool.lists) != 4 || cap(cur.pool.lists[0]) != 16 || len(cur.pool.lists[0]) != 0 {
		t.Fatalf("normal pool = lists %d list0 len/cap %d/%d, want 4 and 0/16", len(cur.pool.lists), len(cur.pool.lists[0]), cap(cur.pool.lists[0]))
	}
	if cur.pool.slots[0].active || len(cur.pool.freeIDStack) != 4 {
		t.Fatalf("normal pool active/free = (%v, %d), want (false, 4)", cur.pool.slots[0].active, len(cur.pool.freeIDStack))
	}

	// Single oversized inner capture list must be dropped while keeping a normal-sized outer pool.
	cur.pool.lists[0] = make([]NodeCapture, 4, cursorMaxRetainedCaptureListCap+1)
	cur.ClearTree()
	if len(cur.pool.lists) != 4 || cur.pool.lists[0] != nil || cap(cur.pool.lists[0]) != 0 {
		t.Fatalf("oversized inner capture list not dropped: lists=%d list0 cap=%d", len(cur.pool.lists), cap(cur.pool.lists[0]))
	}

	// Oversized cursor scratch buffers must all be dropped on ClearTree.
	cur.states = make([]queryState, 1, cursorMaxRetainedStates+1)
	cur.finishedStates = make([]queryState, 1, cursorMaxRetainedStates+1)
	cur.patternAttemptWork = make([]uint64, 1, cursorMaxRetainedPatterns+1)
	cur.patternLiveStates = make([]uint32, 1, cursorMaxRetainedPatterns+1)
	cur.pool.lists = make([][]NodeCapture, cursorMaxRetainedCaptureLists+1)
	cur.pool.slots = make([]captureListSlot, cursorMaxRetainedCaptureLists+1)
	cur.pool.freeIDStack = make([]uint32, cursorMaxRetainedCaptureLists+1)

	cur.ClearTree()

	if cap(cur.states) != 0 || cap(cur.finishedStates) != 0 {
		t.Fatalf("oversized states retained caps=%d/%d", cap(cur.states), cap(cur.finishedStates))
	}
	if cap(cur.patternAttemptWork) != 0 || cap(cur.patternLiveStates) != 0 {
		t.Fatalf("oversized pattern work buffers retained caps=%d/%d", cap(cur.patternAttemptWork), cap(cur.patternLiveStates))
	}
	if cap(cur.pool.lists) != 0 || cap(cur.pool.slots) != 0 || cap(cur.pool.freeIDStack) != 0 {
		t.Fatalf("oversized pool retained caps=%d/%d/%d", cap(cur.pool.lists), cap(cur.pool.slots), cap(cur.pool.freeIDStack))
	}

	// Cursor remains usable after dropping oversized buffers.
	id := cur.pool.acquire()
	if id != 0 || len(cur.pool.lists) != 1 {
		t.Fatalf("post-trim acquire = %d of %d lists, want 0 of 1", id, len(cur.pool.lists))
	}
	cur.pool.release(id)
	cur.Exec(nil, ccore.NodeReader{}, ccore.Node{})
	if _, ok := cur.NextMatch(); ok {
		t.Fatal("NextMatch on nil query after trim should return false")
	}
}

func TestCursorClearTreePreservesReturnedMatchCaptures(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, "(number) @n")
	if err != nil {
		t.Fatal(err)
	}

	meta := make([]ccore.SymbolMeta, len(lang.SymbolMetadata))
	for i, m := range lang.SymbolMetadata {
		meta[i] = ccore.SymbolMeta{Visible: m.Visible, Named: m.Named}
	}
	dense := make([][]uint16, 4)
	for i := range dense {
		dense[i] = make([]uint16, len(lang.SymbolNames))
	}
	dense[1][1] = 1 // initial state on number -> shift 2
	dense[1][6] = 3 // initial state goto document -> 3
	dense[2][0] = 2 // state 2 on end -> reduce 1 -> document (6)
	dense[3][0] = 3 // state 3 on end -> accept

	tables := &ccore.Tables{
		TokenCount:   lang.TokenCount,
		StateCount:   4,
		InitialState: 1,
		DenseLimit:   4,
		Dense:        dense,
		Actions: []ccore.ActionEntry{
			{},
			{Reusable: true, Actions: []ccore.Action{{Type: ccore.ActionShift, State: 2}}},
			{Reusable: true, Actions: []ccore.Action{{Type: ccore.ActionReduce, Symbol: 6, ChildCount: 1}}},
			{Reusable: false, Actions: []ccore.Action{{Type: ccore.ActionAccept}}},
		},
		LexModes: []ccore.LexMode{{Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}},
		Meta:     meta,
		Names:    lang.SymbolNames,
		LexStates: []ccore.LexDFAState{
			{Default: -1, EOF: -1, AcceptEOF: true, Trans: []ccore.LexTrans{{Lo: '0', Hi: '9', Next: 1}}},
			{Default: -1, EOF: -1, AcceptToken: 1, Trans: []ccore.LexTrans{{Lo: '0', Hi: '9', Next: 1}}},
		},
	}
	tables.Prepare()

	p, perr := ccore.NewParser(ccore.Config{Tables: tables})
	if perr != nil {
		t.Fatal(perr)
	}
	tree, stop := p.Parse([]byte("42"))
	if stop != "" {
		t.Fatalf("Parse stopped: %q", stop)
	}
	defer tree.Release()

	rd := ccore.NewNodeReader(tree.Reader(), &ccore.NodeTables{
		SymbolCount: lang.SymbolCount,
		Base:        tables,
	})
	root := rd.RootNode(tree.Root())

	cur := NewCursor()
	cur.Exec(q, rd, root)
	m, ok := cur.NextMatch()
	if !ok || len(m.Captures) != 1 {
		t.Fatalf("NextMatch = (%+v, %v), want 1 capture", m, ok)
	}
	want := m.Captures[0]
	kept := cur.Kept(want.Node)
	if kept.Node.Null() || rd.Symbol(kept.Node) != 1 || kept.Parent != 0 {
		t.Fatalf("capture before ClearTree = %+v (sym=%d), want a number below the start node", kept, rd.Symbol(kept.Node))
	}
	if want.StartByte != 0 || want.EndByte != 2 {
		t.Fatalf("capture = %+v, want bytes [0,2)", want)
	}

	// Clearing the cursor drops the tree, but the captures that it returned keep their
	// bytes and index until the next NextMatch/NextCapture/RemoveMatch/Exec.
	cur.ClearTree()

	if m.Captures[0] != want {
		t.Fatalf("capture after ClearTree = %+v, want %+v", m.Captures[0], want)
	}
	if n := cur.tc.walk.KeptCount(); n != 0 || cur.tc.reader != (ccore.NodeReader{}) {
		t.Fatalf("ClearTree left %d nodes of the tree and the reader %+v", n, cur.tc.reader)
	}
}

func TestCursorExecClearsBackWalk(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, "(document (number) @n)")
	if err != nil {
		t.Fatal(err)
	}

	meta := make([]ccore.SymbolMeta, len(lang.SymbolMetadata))
	for i, m := range lang.SymbolMetadata {
		meta[i] = ccore.SymbolMeta{Visible: m.Visible, Named: m.Named}
	}
	dense := make([][]uint16, 4)
	for i := range dense {
		dense[i] = make([]uint16, len(lang.SymbolNames))
	}
	dense[1][1] = 1 // initial state on number -> shift 2
	dense[1][6] = 3 // initial state goto document -> 3
	dense[2][0] = 2 // state 2 on end -> reduce 1 -> document (6)
	dense[3][0] = 3 // state 3 on end -> accept

	tables := &ccore.Tables{
		TokenCount:   lang.TokenCount,
		StateCount:   4,
		InitialState: 1,
		DenseLimit:   4,
		Dense:        dense,
		Actions: []ccore.ActionEntry{
			{},
			{Reusable: true, Actions: []ccore.Action{{Type: ccore.ActionShift, State: 2}}},
			{Reusable: true, Actions: []ccore.Action{{Type: ccore.ActionReduce, Symbol: 6, ChildCount: 1}}},
			{Reusable: false, Actions: []ccore.Action{{Type: ccore.ActionAccept}}},
		},
		LexModes: []ccore.LexMode{{Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}},
		Meta:     meta,
		Names:    lang.SymbolNames,
		LexStates: []ccore.LexDFAState{
			{Default: -1, EOF: -1, AcceptEOF: true, Trans: []ccore.LexTrans{{Lo: '0', Hi: '9', Next: 1}}},
			{Default: -1, EOF: -1, AcceptToken: 1, Trans: []ccore.LexTrans{{Lo: '0', Hi: '9', Next: 1}}},
		},
	}
	tables.Prepare()

	p, perr := ccore.NewParser(ccore.Config{Tables: tables})
	if perr != nil {
		t.Fatal(perr)
	}
	tree1, stop := p.Parse([]byte("42"))
	if stop != "" {
		t.Fatalf("Parse tree1 stopped: %q", stop)
	}
	defer tree1.Release()
	tree2, stop := p.Parse([]byte("7"))
	if stop != "" {
		t.Fatalf("Parse tree2 stopped: %q", stop)
	}
	defer tree2.Release()

	nt := &ccore.NodeTables{SymbolCount: lang.SymbolCount, Base: tables}
	rd1 := ccore.NewNodeReader(tree1.Reader(), nt)
	rd2 := ccore.NewNodeReader(tree2.Reader(), nt)

	cur := NewCursor()
	cur.Exec(q, rd1, rd1.RootNode(tree1.Root()))
	m1, ok := cur.NextMatch()
	if !ok || len(m1.Captures) != 1 || m1.Captures[0].Node == 0 || m1.Captures[0].Node == Here {
		t.Fatalf("tree1 NextMatch = (%+v, %v), want 1 kept non-Here capture", m1, ok)
	}
	_ = cur.At(m1.Captures[0].Node)
	if !cur.tc.backOn || cur.tc.back.KeptCount() != 1 {
		t.Fatalf("after At(tree1): backOn=%v kept=%d, want true and 1", cur.tc.backOn, cur.tc.back.KeptCount())
	}

	// Reusing the cursor without ClearTree must clear the back-walk so it cannot pin tree1.
	cur.Exec(q, rd2, rd2.RootNode(tree2.Root()))
	if cur.tc.backOn || cur.tc.back.KeptCount() != 0 || cur.tc.back.Goto(1) {
		t.Fatalf("after Exec(tree2): backOn=%v kept=%d, back-walk still active on previous tree", cur.tc.backOn, cur.tc.back.KeptCount())
	}

	m2, ok := cur.NextMatch()
	if !ok || len(m2.Captures) != 1 || m2.Captures[0].Node == 0 || m2.Captures[0].Node == Here {
		t.Fatalf("tree2 NextMatch = (%+v, %v), want 1 kept non-Here capture", m2, ok)
	}
	walk := cur.At(m2.Captures[0].Node)
	if walk.Level() != 1 || walk.Index() != 1 {
		t.Fatalf("after At(tree2): level=%d index=%d, want 1 and 1", walk.Level(), walk.Index())
	}
}

func TestSymbolForNameParityAndFirstMatch(t *testing.T) {
	lang := &Language{
		ABIVersion: 15,
		SymbolNames: []string{
			"end",    // 0 hidden, anon
			"dup",    // 1 visible, named (first duplicate)
			"dup",    // 2 visible, named (duplicate)
			"thing",  // 3 hidden, named, supertype
			"secret", // 4 hidden, named
			"vis",    // 5 visible, named
			",",      // 6 visible, anon
			"ERROR",  // 7 visible, anon
		},
		SymbolMetadata: []SymbolMetadata{
			{Visible: false, Named: false},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: false, Named: true, Supertype: true},
			{Visible: false, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: false},
			{Visible: true, Named: false},
		},
	}
	cases := []struct {
		name  string
		named bool
		want  uint16
	}{
		{"vis", true, 5},
		{"thing", true, 3},
		{"secret", true, 0},
		{"end", false, 0},
		{"ERROR", true, symError},
		{"ERROR", false, 7},
		{"dup", true, 1},
		{"dup", false, 0},
		{",", false, 6},
		{",", true, 0},
		{"missing", true, 0},
	}
	for _, tc := range cases {
		if got := lang.symbolForName(tc.name, tc.named); got != tc.want {
			t.Errorf("symbolForName(%q, %v) = %d, want %d", tc.name, tc.named, got, tc.want)
		}
	}
	if got := lang.symbolForName("dup", true); got != lang.publicSymbol(2) {
		t.Errorf("duplicate lookup = %d, want public symbol of second dup %d", got, lang.publicSymbol(2))
	}
	lang.ensureInit()
	if got := lang.symbolByName[publicSymKey{name: "dup", named: true}]; got != 1 {
		t.Errorf("symbolByName[dup] = %d, want lowest 1", got)
	}
	if _, ok := lang.symbolByName[publicSymKey{name: "secret", named: true}]; ok {
		t.Error("hidden symbol should not be in symbolByName")
	}
}
