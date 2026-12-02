package gotreesitter

import "testing"

type stubTokenSource struct {
	tokens     []Token
	i          int
	state      StateID
	nextCalls  int
	skipCalls  int
	relexTok   Token
	relexOK    bool
	canRelex   bool
	relexSeen  Token
	relexCalls int
}

type nextOnlyTokenSource struct {
	tokens []Token
	i      int
}

func (s *nextOnlyTokenSource) Next() Token {
	if s.i >= len(s.tokens) {
		return Token{}
	}
	tok := s.tokens[s.i]
	s.i++
	return tok
}

func (s *stubTokenSource) Next() Token {
	s.nextCalls++
	if s.i >= len(s.tokens) {
		return Token{}
	}
	t := s.tokens[s.i]
	s.i++
	return t
}

func (s *stubTokenSource) SkipToByte(offset uint32) Token {
	s.skipCalls++
	for {
		t := s.Next()
		if t.Symbol == 0 || t.StartByte >= offset {
			return t
		}
	}
}

func (s *stubTokenSource) SkipToByteWithPoint(offset uint32, _ Point) Token {
	return s.SkipToByte(offset)
}

func (s *stubTokenSource) SetParserState(state StateID) {
	s.state = state
}

func (s *stubTokenSource) SetGLRStates(states []StateID) {
	// stub: no-op
}

func (s *stubTokenSource) CanRelexFromTokenStart(tok Token) bool {
	return s.canRelex
}

func (s *stubTokenSource) RelexFromTokenStart(tok Token) (Token, bool) {
	s.relexCalls++
	s.relexSeen = tok
	if !s.relexOK {
		return Token{}, false
	}
	return s.relexTok, true
}

func TestNormalizeIncludedRanges(t *testing.T) {
	in := []Range{
		{StartByte: 20, EndByte: 30},
		{StartByte: 10, EndByte: 15},
		{StartByte: 15, EndByte: 18},
		{StartByte: 18, EndByte: 18}, // empty, dropped
		{StartByte: 28, EndByte: 35}, // merge with 20-30
	}
	out := normalizeIncludedRanges(in)
	if len(out) != 2 {
		t.Fatalf("normalize len: got %d, want 2", len(out))
	}
	if out[0].StartByte != 10 || out[0].EndByte != 18 {
		t.Fatalf("range0: got %d-%d, want 10-18", out[0].StartByte, out[0].EndByte)
	}
	if out[1].StartByte != 20 || out[1].EndByte != 35 {
		t.Fatalf("range1: got %d-%d, want 20-35", out[1].StartByte, out[1].EndByte)
	}
}

func TestIncludedRangeTokenSourceDropsAllEmptyRanges(t *testing.T) {
	base := &nextOnlyTokenSource{tokens: []Token{{Symbol: 1, StartByte: 0, EndByte: 1}}}
	ts := newIncludedRangeTokenSource(base, []Range{
		{StartByte: 3, EndByte: 3},
		{StartByte: 8, EndByte: 4},
	})
	if ts != base {
		t.Fatalf("empty ranges returned %T, want the original token source", ts)
	}
}

func TestParserIncludedRangesUseInternalDFACursor(t *testing.T) {
	lang := buildArithmeticLanguage()
	p := NewParser(lang)
	p.SetIncludedRanges([]Range{{
		StartByte:  1,
		EndByte:    4,
		StartPoint: Point{Column: 1},
		EndPoint:   Point{Column: 4},
	}})

	tree := mustParse(t, p, []byte("x1+2y"))
	root := tree.RootNode()
	if root == nil || root.Type(lang) != "expression" || root.HasError() {
		t.Fatalf("included-range root = %v, want a clean expression", root)
	}
	if root.StartByte() != 1 || root.EndByte() != 4 {
		t.Fatalf("included-range root bytes = [%d,%d), want [1,4)", root.StartByte(), root.EndByte())
	}
}

func TestIncludedRangeTokenSourceFiltersTokens(t *testing.T) {
	base := &stubTokenSource{
		tokens: []Token{
			{Symbol: 1, StartByte: 0, EndByte: 5},
			{Symbol: 2, StartByte: 12, EndByte: 15},
			{Symbol: 3, StartByte: 21, EndByte: 22},
			{},
		},
	}
	ts := newIncludedRangeTokenSource(base, []Range{{StartByte: 10, EndByte: 20}}).(*includedRangeTokenSource)

	tok := ts.Next()
	if tok.Symbol != 2 {
		t.Fatalf("first token: got %d, want 2", tok.Symbol)
	}
	tok = ts.Next()
	if tok.Symbol != 0 {
		t.Fatalf("second token should be EOF-like, got %d", tok.Symbol)
	}
}

func TestIncludedRangeTokenSourceReseeksOverlappingTokenAtRangeStart(t *testing.T) {
	base := &stubTokenSource{
		tokens: []Token{
			{Symbol: 1, StartByte: 0, EndByte: 5},
			{Symbol: 2, StartByte: 3, EndByte: 5},
			{Symbol: 3, StartByte: 12, EndByte: 15},
			{},
		},
	}
	ts := newIncludedRangeTokenSource(base, []Range{{StartByte: 3, EndByte: 20}}).(*includedRangeTokenSource)

	tok := ts.Next()
	if tok.Symbol != 2 {
		t.Fatalf("overlapping token: got %d, want 2", tok.Symbol)
	}
}

func TestIncludedRangeTokenSourcePreservesOverlapWithoutReseek(t *testing.T) {
	base := &nextOnlyTokenSource{tokens: []Token{
		{Symbol: 1, StartByte: 0, EndByte: 5},
		{Symbol: 2, StartByte: 8, EndByte: 10},
		{},
	}}
	ts := newIncludedRangeTokenSource(base, []Range{{StartByte: 3, EndByte: 12}}).(*includedRangeTokenSource)

	tok := ts.Next()
	if tok.Symbol != 1 || tok.StartByte != 0 || tok.EndByte != 5 {
		t.Fatalf("overlapping token without seek: got %+v, want the original token", tok)
	}
}

func TestIncludedRangeTokenSourceSkipsExcludedTokenWithoutReseek(t *testing.T) {
	base := &nextOnlyTokenSource{tokens: []Token{
		{Symbol: 1, StartByte: 0, EndByte: 2},
		{Symbol: 2, StartByte: 1, EndByte: 5},
		{Symbol: 3, StartByte: 8, EndByte: 10},
		{},
	}}
	ts := newIncludedRangeTokenSource(base, []Range{{StartByte: 3, EndByte: 12}}).(*includedRangeTokenSource)

	tok := ts.Next()
	if tok.Symbol != 2 || tok.StartByte != 1 || tok.EndByte != 5 {
		t.Fatalf("first selected token = %+v, want the preserved overlap", tok)
	}
	if base.i != 2 {
		t.Fatalf("base token index = %d, want 2 after skipping one excluded token", base.i)
	}
}

func TestIncludedRangeTokenSourceDelegatesParserState(t *testing.T) {
	base := &stubTokenSource{
		tokens: []Token{{}},
	}
	ts := newIncludedRangeTokenSource(base, []Range{{StartByte: 0, EndByte: 1}}).(*includedRangeTokenSource)
	ts.SetParserState(42)
	if base.state != 42 {
		t.Fatalf("delegated parser state: got %d, want 42", base.state)
	}
}

func TestParserSetIncludedRangesRoundTrip(t *testing.T) {
	p := NewParser(nil)
	p.SetIncludedRanges([]Range{
		{StartByte: 5, EndByte: 8},
		{StartByte: 1, EndByte: 3},
	})
	got := p.IncludedRanges()
	if len(got) != 2 {
		t.Fatalf("IncludedRanges len: got %d, want 2", len(got))
	}
	if got[0].StartByte != 1 || got[1].StartByte != 5 {
		t.Fatalf("IncludedRanges not sorted: got %v", got)
	}
}

func TestParserSetIncludedRangesRepeated(t *testing.T) {
	p := NewParser(buildArithmeticLanguage())
	ranges := []Range{
		{StartByte: 2, EndByte: 4, StartPoint: Point{Column: 2}, EndPoint: Point{Column: 4}},
		{StartByte: 8, EndByte: 9, StartPoint: Point{Row: 1, Column: 3}, EndPoint: Point{Row: 1, Column: 4}},
	}
	p.SetIncludedRanges(ranges)
	if allocations := testing.AllocsPerRun(100, func() { p.SetIncludedRanges(ranges) }); allocations != 0 {
		t.Errorf("setting identical included ranges allocated %.1f objects", allocations)
	}

	previous := p.IncludedRanges()
	ranges[0].StartPoint.Column++
	if got := p.IncludedRanges()[0]; got != previous[0] {
		t.Fatalf("config changed after caller mutated input: got %+v, want %+v", got, previous[0])
	}
	p.SetIncludedRanges(ranges)
	if got := p.IncludedRanges()[0]; got != ranges[0] {
		t.Fatalf("equal byte offsets hid an updated point: got %+v, want %+v", got, ranges[0])
	}
	if core := p.ccoreIncludedRanges(); len(core) != len(ranges) || core[0].StartCol != ranges[0].StartPoint.Column {
		t.Fatalf("core range metadata did not update: %+v", core)
	}
	p.SetIncludedRanges(nil)
	if len(p.IncludedRanges()) != 0 || len(p.ccoreIncludedRanges()) != 0 {
		t.Fatal("clearing ranges left configured ranges behind")
	}
}

func TestParserSetIncludedRangesContiguousPreservedForCcore(t *testing.T) {
	p := NewParser(buildArithmeticLanguage())
	contiguous := []Range{
		{StartByte: 0, EndByte: 4, StartPoint: Point{Row: 0, Column: 0}, EndPoint: Point{Row: 0, Column: 4}},
		{StartByte: 4, EndByte: 8, StartPoint: Point{Row: 0, Column: 4}, EndPoint: Point{Row: 0, Column: 8}},
	}
	p.SetIncludedRanges(contiguous)
	// Legacy IncludedRanges stays merged.
	if got := p.IncludedRanges(); len(got) != 1 || got[0].StartByte != 0 || got[0].EndByte != 8 {
		t.Fatalf("legacy IncludedRanges = %+v, want 1 merged range [0,8)", got)
	}
	// Core ranges preserve contiguous boundaries for C ts_lexer_is_at_included_range_start parity.
	if core := p.ccoreIncludedRanges(); len(core) != 2 || core[0].EndByte != 4 || core[1].StartByte != 4 || core[1].EndByte != 8 {
		t.Fatalf("ccoreIncludedRanges = %+v, want 2 unmerged contiguous ranges [0,4) and [4,8)", core)
	}
	if allocations := testing.AllocsPerRun(100, func() { p.SetIncludedRanges(contiguous) }); allocations != 0 {
		t.Errorf("repeating contiguous included ranges allocated %.1f objects", allocations)
	}
	// Switching from two contiguous ranges to one merged range with the same byte span must update ccore.
	merged := []Range{{StartByte: 0, EndByte: 8, StartPoint: Point{Row: 0, Column: 0}, EndPoint: Point{Row: 0, Column: 8}}}
	p.SetIncludedRanges(merged)
	if core := p.ccoreIncludedRanges(); len(core) != 1 || core[0].StartByte != 0 || core[0].EndByte != 8 {
		t.Fatalf("after switching to merged range, ccoreIncludedRanges = %+v, want 1 range [0,8)", core)
	}
	// Unsorted/overlapping ranges merge strict overlaps while preserving contiguous boundaries.
	mixed := []Range{
		{StartByte: 6, EndByte: 10, StartPoint: Point{Column: 6}, EndPoint: Point{Column: 10}},
		{StartByte: 0, EndByte: 4, StartPoint: Point{Column: 0}, EndPoint: Point{Column: 4}},
		{StartByte: 2, EndByte: 6, StartPoint: Point{Column: 2}, EndPoint: Point{Column: 6}},
	}
	p.SetIncludedRanges(mixed)
	if core := p.ccoreIncludedRanges(); len(core) != 2 || core[0].StartByte != 0 || core[0].EndByte != 6 || core[1].StartByte != 6 || core[1].EndByte != 10 {
		t.Fatalf("mixed overlapping+contiguous ccoreIncludedRanges = %+v, want [0,6) and [6,10)", core)
	}
}
