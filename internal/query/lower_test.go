package query

import (
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

type synthNode struct {
	id         int
	sym        uint16
	named      bool
	missing    bool
	startByte  uint32
	endByte    uint32
	field      uint16
	supertypes []uint16
	children   []*synthNode
}

type synthCursor struct {
	lang  *Language
	stack []struct {
		node     *synthNode
		childIdx int
	}
}

func newSynthCursor(lang *Language, root *synthNode) *synthCursor {
	tc := &synthCursor{lang: lang}
	if root != nil {
		tc.stack = append(tc.stack, struct {
			node     *synthNode
			childIdx int
		}{node: root, childIdx: -1})
	}
	return tc
}

func (tc *synthCursor) node() *synthNode { return tc.stack[len(tc.stack)-1].node }

func (tc *synthCursor) parent() *synthNode {
	if tc.AtStart() {
		return nil
	}
	return tc.stack[len(tc.stack)-2].node
}

func (tc *synthCursor) Start(v *NodeView) {
	n := tc.node()
	*v = NodeView{
		StartByte: n.startByte, EndByte: n.endByte, Symbol: ccore.Symbol(tc.lang.PublicSymbol(n.sym)),
		Named: n.named, Missing: n.missing, Children: len(n.children) != 0,
	}
}

func (tc *synthCursor) Down(v *NodeView, _ bool) TreeStep {
	top := tc.node()
	if len(top.children) == 0 {
		return TreeStepNone
	}
	tc.stack = append(tc.stack, struct {
		node     *synthNode
		childIdx int
	}{node: top.children[0], childIdx: 0})
	tc.Start(v)
	return TreeStepVisible
}

func (tc *synthCursor) Next(v *NodeView, _ bool) TreeStep {
	if tc.AtStart() {
		return TreeStepNone
	}
	cur, parent := &tc.stack[len(tc.stack)-1], tc.parent()
	if cur.childIdx+1 >= len(parent.children) {
		tc.stack = tc.stack[:len(tc.stack)-1]
		tc.Start(v)
		return TreeStepParent
	}
	cur.childIdx++
	cur.node = parent.children[cur.childIdx]
	tc.Start(v)
	return TreeStepVisible
}

func (tc *synthCursor) AtStart() bool { return len(tc.stack) < 2 }

func (tc *synthCursor) ParentIsError() bool {
	parent := tc.parent()
	return parent != nil && parent.sym == symError
}

func (tc *synthCursor) Status(st *NodeStatus, supertypes bool) {
	*st = NodeStatus{}
	cur := tc.stack[len(tc.stack)-1]
	if supertypes {
		st.Supertypes = cur.node.supertypes
	}
	parent := tc.parent()
	if parent == nil {
		return
	}
	st.FieldID = cur.node.field
	for _, later := range parent.children[cur.childIdx+1:] {
		st.HasLaterSiblings = true
		if later.named {
			st.HasLaterNamedSiblings = true
		}
		if st.FieldID != 0 && later.field == st.FieldID {
			st.CanHaveLaterSiblingsWithThisField = true
		}
	}
}

func (tc *synthCursor) Ranges(node, parent *NodeRange) bool {
	extent := func(n *synthNode) NodeRange {
		return NodeRange{
			StartPoint: tc.NodeStartPoint(n), EndPoint: tc.NodeEndPoint(n), StartByte: n.startByte, EndByte: n.endByte,
		}
	}
	*node, *parent = extent(tc.node()), NodeRange{}
	if tc.AtStart() {
		return false
	}
	*parent = extent(tc.parent())
	return true
}

func (tc *synthCursor) HasChildWithField(fid uint16) bool {
	for _, ch := range tc.node().children {
		if ch.field == fid {
			return true
		}
	}
	return false
}

func (tc *synthCursor) Capture() *synthNode { return tc.node() }

func (tc *synthCursor) Here() *synthNode { return tc.node() }
func (tc *synthCursor) CaptureParent() (*synthNode, uint32, uint32) {
	parent := tc.parent()
	return parent, parent.startByte, parent.endByte
}
func (tc *synthCursor) Forget([][]GenericCapture[*synthNode]) int { return 0 }

func (tc *synthCursor) SameNode(a, b *synthNode) bool     { return a == b }
func (tc *synthCursor) NodeStartPoint(n *synthNode) Point { return Point{Column: n.startByte} }
func (tc *synthCursor) NodeEndPoint(n *synthNode) Point   { return Point{Column: n.endByte} }
func (tc *synthCursor) NodeType(n *synthNode) string      { return tc.lang.symbolName(n.sym) }
func (tc *synthCursor) NodeIsNamed(n *synthNode) bool     { return n.named }

// synthCapture is a capture of n as the cursor makes it.
func synthCapture(n *synthNode, index uint16) GenericCapture[*synthNode] {
	return GenericCapture[*synthNode]{Node: n, StartByte: n.startByte, EndByte: n.endByte, Index: index}
}

func TestBuildFromASTStepCaptureLimitAndNegatedFields(t *testing.T) {
	lang := &Language{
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

	captures := []string{"c1", "c2", "c3", "c4", "c5"}
	patterns := []LowerPattern{
		{
			Steps: []LowerStep{
				{
					Symbol:       2, // pair
					IsNamed:      true,
					Depth:        0,
					CaptureIDs:   []uint16{0, 1, 2, 3, 4},
					AbsentFields: []uint16{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
				},
			},
		},
	}

	q := BuildFromAST(lang, captures, patterns)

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
		if !slices.Equal(names, captures[:3]) {
			t.Fatalf("captures: got %v, want %v (C keeps at most MAX_STEP_CAPTURE_COUNT=3 captures per step)", names, captures[:3])
		}
	}
}

func TestBuildFromASTArmPredicatePreventsPrematureMerge(t *testing.T) {
	lang := minimalTestLanguage()
	// (array [((number) @x [armPred=1]) ((number) @x [armPred=2])] (string) @s)
	captures := []string{"x", "s"}
	patterns := []LowerPattern{
		{
			Steps: []LowerStep{
				{Symbol: 7, IsNamed: true, Depth: 0}, // array
				{
					Depth: 1,
					Alternatives: []LowerAlternative{
						{
							ArmPredID: 1,
							Steps: []LowerStep{
								{Symbol: 1, IsNamed: true, Depth: 1, CaptureIDs: []uint16{0}},
							},
						},
						{
							ArmPredID: 2,
							Steps: []LowerStep{
								{Symbol: 1, IsNamed: true, Depth: 1, CaptureIDs: []uint16{0}},
							},
						},
					},
				},
				{Symbol: 2, IsNamed: true, Depth: 1, CaptureIDs: []uint16{1}}, // string
			},
		},
	}

	q := BuildFromAST(lang, captures, patterns)

	num1 := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
	num2 := &synthNode{id: 2, sym: 1, named: true, startByte: 2, endByte: 3}
	str := &synthNode{id: 3, sym: 2, named: true, startByte: 4, endByte: 5}
	arr := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 5, children: []*synthNode{num1, num2, str}}

	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, arr), false)
	// Arm 1 accepts only num1; Arm 2 accepts only num2. Without branch provenance
	// before merging, Arm 1 and Arm 2 would collapse at (string) and drop num2.
	cur.SetArmPredicateFilter(func(armID uint16, caps []GenericCapture[*synthNode]) bool {
		if len(caps) != 1 {
			return false
		}
		if armID == 1 {
			return caps[0].Node == num1
		}
		if armID == 2 {
			return caps[0].Node == num2
		}
		return false
	})

	var gotIDs [][2]int
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		if len(m.Captures) != 2 {
			t.Fatalf("captures len = %d, want 2", len(m.Captures))
		}
		gotIDs = append(gotIDs, [2]int{m.Captures[0].Node.id, m.Captures[1].Node.id})
	}
	want := [][2]int{{1, 3}, {2, 3}}
	if !slices.Equal(gotIDs, want) {
		t.Fatalf("matches = %v, want %v", gotIDs, want)
	}
}

func TestBuildFromASTUnknownAnonymousLiteralAndEmptyQuery(t *testing.T) {
	lang := minimalTestLanguage()

	emptyQ := BuildFromAST(lang, nil, nil)
	if emptyQ.PatternCount() != 0 {
		t.Fatalf("empty PatternCount = %d, want 0", emptyQ.PatternCount())
	}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	root := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 3, children: []*synthNode{
		{id: 1, sym: 3, named: false, startByte: 0, endByte: 1}, // ","
		{id: 2, sym: 1, named: true, startByte: 2, endByte: 3},  // number
	}}
	cur.Exec(emptyQ, newSynthCursor(lang, root), false)
	if _, ok := cur.NextMatch(); ok {
		t.Fatal("empty query returned unexpected match")
	}

	// Alternation containing an unknown literal plus real "," token.
	altQ := BuildFromAST(lang, []string{"tok"}, []LowerPattern{
		{
			Steps: []LowerStep{
				{
					Depth:      0,
					CaptureIDs: []uint16{0},
					Alternatives: []LowerAlternative{
						{TextMatch: "does_not_exist"},
						{TextMatch: ","},
					},
				},
			},
		},
	})
	cur.Exec(altQ, newSynthCursor(lang, root), false)
	m, ok := cur.NextMatch()
	if !ok || len(m.Captures) != 1 || m.Captures[0].Node.id != 1 {
		t.Fatalf("unknown+real alternation match = (%+v, %v), want comma node id=1", m, ok)
	}
	if _, ok := cur.NextMatch(); ok {
		t.Fatal("unexpected second match")
	}
}

func TestDisablePatternMultipleWildcardRoots(t *testing.T) {
	lang := minimalTestLanguage()
	// Pattern 0 is [(_) _] @x: two wildcard entries in patternMap for pattern 0.
	q := BuildFromAST(lang, []string{"x"}, []LowerPattern{
		{
			Steps: []LowerStep{
				{
					Depth:      0,
					CaptureIDs: []uint16{0},
					Alternatives: []LowerAlternative{
						{Symbol: 0, IsNamed: true},
						{Symbol: 0, IsNamed: false},
					},
				},
			},
		},
	})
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

func TestBuildFromASTWildcardRootSkipWithMaxStartDepthZero(t *testing.T) {
	lang := minimalTestLanguage()
	// (_ (number) @n)
	q := BuildFromAST(lang, []string{"n"}, []LowerPattern{
		{
			Steps: []LowerStep{
				{Symbol: 0, IsNamed: true, Depth: 0},
				{Symbol: 1, IsNamed: true, Depth: 1, CaptureIDs: []uint16{0}},
			},
		},
	})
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
	q := BuildFromAST(lang, []string{"s9", "s10"}, []LowerPattern{
		{Steps: []LowerStep{{Symbol: 1, Supertype: 10, IsNamed: true, Depth: 0, CaptureIDs: []uint16{0}}}},
		{Steps: []LowerStep{{Symbol: 1, Supertype: 11, IsNamed: true, Depth: 0, CaptureIDs: []uint16{1}}}},
	})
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

func TestSymNeverMatchNeverMatchesSymNeverMatch(t *testing.T) {
	lang := minimalTestLanguage()
	q := BuildFromAST(lang, []string{"root", "child"}, []LowerPattern{
		{Steps: []LowerStep{{TextMatch: "does_not_exist", Depth: 0, CaptureIDs: []uint16{0}}}},
		{Steps: []LowerStep{
			{Symbol: 7, IsNamed: true, Depth: 0},
			{TextMatch: "does_not_exist", Depth: 1, CaptureIDs: []uint16{1}},
		}},
	})
	badChild := &synthNode{id: 1, sym: SymNeverMatch, named: false, startByte: 0, endByte: 1}
	root := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 1, children: []*synthNode{badChild}}

	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	if m, ok := cur.NextMatch(); ok {
		t.Fatalf("SymNeverMatch matched SymNeverMatch node: %+v", m)
	}
}

func TestAttemptWorkBudgetDoesNotTruncateLargeOrdinaryQuery(t *testing.T) {
	lang := minimalTestLanguage()
	q := BuildFromAST(lang, []string{"n"}, []LowerPattern{
		{Steps: []LowerStep{{Symbol: 1, IsNamed: true, Depth: 0, CaptureIDs: []uint16{0}}}},
	})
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
	qMulti := BuildFromAST(lang, []string{"a", "b"}, []LowerPattern{
		{Steps: []LowerStep{
			{Symbol: 7, IsNamed: true, Depth: 0},
			{Symbol: 2, IsNamed: true, Depth: 1, CaptureIDs: []uint16{0}},
		}},
		{Steps: []LowerStep{
			{Symbol: 7, IsNamed: true, Depth: 0},
			{Symbol: 2, IsNamed: true, Depth: 1, CaptureIDs: []uint16{1}},
		}},
	})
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
	capNames16 := make([]string, 16)
	pats16 := make([]LowerPattern, 16)
	for i := 0; i < 16; i++ {
		capNames16[i] = "p" + string(rune('a'+i))
		pats16[i] = LowerPattern{
			Steps: []LowerStep{
				{Symbol: 7, IsNamed: true, Depth: 0},
				{Symbol: 2, IsNamed: true, Depth: 1, CaptureIDs: []uint16{uint16(i)}},
			},
		}
	}
	q16 := BuildFromAST(lang, capNames16, pats16)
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

// TestBuildFromASTEmptyStepsPatternMatchesPerNode covers Finding 12's
// lowering half: a zero-step pattern's DONE step must enter the pattern
// map (C/query.c:3094-3145) so the cursor yields one capture-less match
// per node, mirroring Compile's zero-step handling
// (TestZeroStepPatternCursorMatchesPerNode in termination_test.go).
func TestBuildFromASTEmptyStepsPatternMatchesPerNode(t *testing.T) {
	lang := minimalTestLanguage()
	q := BuildFromAST(lang, nil, []LowerPattern{{}})
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount = %d, want 1", q.PatternCount())
	}
	root := terminationTree(6, 1, 2)
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	matches := 0
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		matches++
		if matches > 3 {
			t.Fatalf("cursor yielded more than 3 matches on a 3-node tree")
		}
		if m.PatternIndex != 0 {
			t.Fatalf("match pattern index = %d, want 0", m.PatternIndex)
		}
		if len(m.Captures) != 0 {
			t.Fatalf("match captures = %d, want 0", len(m.Captures))
		}
	}
	if matches != 3 {
		t.Fatalf("cursor matches = %d, want 3 (one per node: root + 2 children)", matches)
	}
}
