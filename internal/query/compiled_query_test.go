package query

import (
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func mustCompile(t *testing.T, lang *Language, source string) *Query {
	t.Helper()
	q, err := Compile(lang, source)
	if err != nil {
		t.Fatalf("Compile(%q): %v", source, err)
	}
	return q
}

func TestStepKeepsThreeCapturesAndEightNegatedFields(t *testing.T) {
	lang := &Language{
		ABIVersion:  15,
		SymbolCount: 4,
		TokenCount:  2,
		FieldCount:  10,
		SymbolNames: []string{"", "num", "pair", "root"},
		SymbolMetadata: []SymbolMetadata{
			{Visible: false, Named: false},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		FieldNames: []string{"", "f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10"},
	}

	q := mustCompile(t, lang, "(pair !f1 !f2 !f3 !f4 !f5 !f6 !f7 !f8 !f9 !f10) @c1 @c2 @c3 @c4 @c5")

	pairPass := &synthNode{id: 1, sym: 2, named: true, startByte: 0, endByte: 2}
	pairFail9 := &synthNode{
		id: 2, sym: 2, named: true, startByte: 3, endByte: 5,
		children: []*synthNode{{id: 3, sym: 1, named: true, startByte: 3, endByte: 4, field: 9}},
	}
	pairFail10 := &synthNode{
		id: 4, sym: 2, named: true, startByte: 6, endByte: 8,
		children: []*synthNode{{id: 5, sym: 1, named: true, startByte: 6, endByte: 7, field: 10}},
	}
	root := &synthNode{id: 0, sym: 3, named: true, startByte: 0, endByte: 8, children: []*synthNode{pairPass, pairFail9, pairFail10}}

	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)

	var matches [][]string
	var matchedIDs []int
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		var names []string
		for i, capItem := range m.Captures {
			names = append(names, q.CaptureNameForID(uint32(capItem.Index)))
			if i == 0 {
				matchedIDs = append(matchedIDs, capItem.Node.id)
			}
		}
		matches = append(matches, names)
	}
	// C keeps only the first 8 negated fields (C/query.c:2732), so the
	// 9th (f9) and 10th (f10) fields are not checked: all three pairs match.
	if len(matches) != 3 {
		t.Fatalf("matches: got %d, want 3", len(matches))
	}
	if !slices.Equal(matchedIDs, []int{1, 2, 4}) {
		t.Fatalf("matched nodes: got %v, want [1 2 4]", matchedIDs)
	}
	for _, names := range matches {
		if want := []string{"c1", "c2", "c3"}; !slices.Equal(names, want) {
			t.Fatalf("captures: got %v, want %v (C keeps at most MAX_STEP_CAPTURE_COUNT=3 captures per step)", names, want)
		}
	}
}

func TestEmptyQueryMatchesNothing(t *testing.T) {
	lang := minimalTestLanguage()
	q := mustCompile(t, lang, "")
	if q.PatternCount() != 0 {
		t.Fatalf("PatternCount = %d, want 0", q.PatternCount())
	}
	if n := drainSynthCursor(lang, q, terminationTree(7, 3, 1)); n != 0 {
		t.Fatalf("%d matches, want 0", n)
	}
}

func TestDisablePatternMultipleWildcardRoots(t *testing.T) {
	lang := minimalTestLanguage()
	q := mustCompile(t, lang, "[(_) _] @x") // both branches start at a wildcard
	if q.wildcardRootPatternCount != 2 {
		t.Fatalf("wildcardRootPatternCount = %d, want 2", q.wildcardRootPatternCount)
	}
	q.DisablePattern(0)
	if q.wildcardRootPatternCount != 0 {
		t.Fatalf("wildcardRootPatternCount after DisablePattern(0) = %d, want 0", q.wildcardRootPatternCount)
	}

	root := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 1}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	if m, ok := cur.NextMatch(); ok {
		t.Fatalf("expected 0 matches after disabling pattern 0, got %+v", m)
	}
}

// A pattern with a wildcard root starts at a child of the node that the wildcard stands for.
// C lets it start there too if the start depth allows the parent, but does not go to the
// child (C/query.c:3955, 4220), so it finds nothing with a start depth of 0.
func TestSkippedWildcardRootWithMaxStartDepthZero(t *testing.T) {
	lang := minimalTestLanguage()
	q := mustCompile(t, lang, "(_ (number) @n)")
	if !q.hasSkippedWildcardRoot {
		t.Fatal("expected hasSkippedWildcardRoot = true")
	}
	directNum := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
	nestedNum := &synthNode{id: 3, sym: 1, named: true, startByte: 2, endByte: 3}
	innerArr := &synthNode{id: 2, sym: 7, named: true, startByte: 2, endByte: 4, children: []*synthNode{nestedNum}}
	root := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 5, children: []*synthNode{directNum, innerArr}}

	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.SetMaxStartDepth(0)
	cur.Exec(q, newSynthCursor(lang, root), false)

	var got []int
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		got = append(got, m.Captures[0].Node.id)
	}
	// Only directNum (parent at depth 0) may match; nestedNum has parent at depth 1.
	if !slices.Equal(got, []int{1}) {
		t.Fatalf("matches at maxStartDepth=0 = %v, want [1]", got)
	}
}

func TestNodeStatusMoreThanEightSupertypes(t *testing.T) {
	lang := &Language{
		ABIVersion:     14, // no map from supertypes to subtypes
		SymbolCount:    20,
		SymbolNames:    make([]string, 20),
		SymbolMetadata: make([]SymbolMetadata, 20),
	}
	lang.SymbolNames[1] = "leaf"
	lang.SymbolMetadata[1] = SymbolMetadata{Visible: true, Named: true}
	var allSupers []uint16
	for i := uint16(2); i <= 11; i++ {
		lang.SymbolNames[i] = "super_" + string(rune('a'+i-2))
		lang.SymbolMetadata[i] = SymbolMetadata{Visible: false, Named: true, Supertype: true}
		allSupers = append(allSupers, i)
	}
	// Match the 9th (sym 10) and 10th (sym 11) supertypes on a node carrying all 10.
	q := mustCompile(t, lang, "(super_i/leaf) @s9 (super_j/leaf) @s10")
	root := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1, supertypes: allSupers}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	var got []uint16
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		got = append(got, m.Captures[0].Index)
	}
	if !slices.Equal(got, []uint16{0, 1}) {
		t.Fatalf("9th/10th supertype captures = %v, want [0 1]", got)
	}

	// ccoreTreeCursor.Status reports the 9th and 10th supertype of the start node too.
	tables := &ccore.NodeTables{SuperBit: make([]uint32, 12)}
	var fullMask uint32
	for i := uint32(0); i < 10; i++ {
		bit := uint32(1) << i
		tables.SuperBit[2+i] = bit
		fullMask |= bit
	}
	var tc ccoreTreeCursor
	tc.reset(ccore.NodeReader{T: tables}, lang, ccore.Node{H: 1, Mask: fullMask}) // an inline leaf
	var st NodeStatus
	tc.Status(&st, true)
	if !slices.Equal(st.Supertypes, allSupers) {
		t.Fatalf("ccoreTreeCursor supertypes = %v, want %v", st.Supertypes, allSupers)
	}
}

func TestAttemptWorkBudgetDoesNotTruncateLargeOrdinaryQuery(t *testing.T) {
	lang := minimalTestLanguage()
	q := mustCompile(t, lang, "(number) @n")
	children := make([]*synthNode, 0, 1000)
	for i := 0; i < 500; i++ {
		children = append(children, &synthNode{id: i*2 + 1, sym: 2, named: true, startByte: uint32(i * 4), endByte: uint32(i*4 + 1)})
		children = append(children, &synthNode{id: i*2 + 2, sym: 1, named: true, startByte: uint32(i*4 + 2), endByte: uint32(i*4 + 3)})
	}
	root := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 2000, children: children}

	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.SetAttemptWorkBudget(50) // far smaller than the 1000-node tree
	cur.Exec(q, newSynthCursor(lang, root), false)
	count := 0
	for {
		if _, ok := cur.NextMatch(); !ok {
			break
		}
		count++
	}
	if count != 500 {
		t.Fatalf("matches = %d, want 500 (ordinary query must not truncate under per-attempt budget)", count)
	}
	if cur.DidExceedMatchLimit() {
		t.Fatal("DidExceedMatchLimit = true, want false for ordinary query")
	}

	// Multiple independent non-branching patterns inside one wide parent
	// ((array (string) @a) and (array (string) @b)) with TWO matching string
	// siblings under SetAttemptWorkBudget(1): each pattern splits once (using
	// 1 <= 1 in its own per-pattern counter), so BOTH patterns must match BOTH
	// strings with DidExceedMatchLimit() == false.
	qMulti := mustCompile(t, lang, "(array (string) @a) (array (string) @b)")
	wideKids := make([]*synthNode, 0, 202)
	for i := 0; i < 200; i++ {
		wideKids = append(wideKids, &synthNode{id: i + 1, sym: 1, named: true, startByte: uint32(i * 2), endByte: uint32(i*2 + 1)})
	}
	str1 := &synthNode{id: 998, sym: 2, named: true, startByte: 400, endByte: 401}
	str2 := &synthNode{id: 999, sym: 2, named: true, startByte: 402, endByte: 403}
	wideKids = append(wideKids, str1, str2)
	wideRoot := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 404, children: wideKids}

	curMulti := NewGenericCursor[*synthNode, *synthCursor]()
	curMulti.SetAttemptWorkBudget(1)
	curMulti.Exec(qMulti, newSynthCursor(lang, wideRoot), false)
	var gotPairs [][2]int
	for {
		m, ok := curMulti.NextMatch()
		if !ok {
			break
		}
		gotPairs = append(gotPairs, [2]int{int(m.Captures[0].Index), m.Captures[0].Node.id})
	}
	wantPairs := [][2]int{{0, 998}, {1, 998}, {0, 999}, {1, 999}}
	if !slices.Equal(gotPairs, wantPairs) {
		t.Fatalf("multi-pattern wide parent matches = %v, want %v", gotPairs, wantPairs)
	}
	if curMulti.DidExceedMatchLimit() {
		t.Fatal("multi-pattern wide parent set DidExceedMatchLimit=true, want false")
	}

	// 16 independent patterns hitting 1 dedup comparison each under
	// SetAttemptWorkBudget(1) must not accumulate dedupChecks across patterns.
	q16 := mustCompile(t, lang, strings.Repeat("(array (string) @a)", 16))
	cur16 := NewGenericCursor[*synthNode, *synthCursor]()
	cur16.SetAttemptWorkBudget(1)
	cur16.Exec(q16, newSynthCursor(lang, wideRoot), false)
	got16 := 0
	for {
		if _, ok := cur16.NextMatch(); !ok {
			break
		}
		got16++
	}
	if got16 != 32 {
		t.Fatalf("16-pattern wide parent matches = %d, want 32 (16 patterns x 2 strings)", got16)
	}
	if cur16.DidExceedMatchLimit() {
		t.Fatal("16-pattern wide parent set DidExceedMatchLimit=true, want false")
	}
}
