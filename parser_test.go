package gotreesitter_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

type contractScanner struct {
	created   int
	destroyed int
	scanned   int
	gotCol    uint32
	prevRune  rune
}

func (s *contractScanner) Create() any                           { s.created++; return s }
func (s *contractScanner) Destroy(payload any)                   { s.destroyed++ }
func (s *contractScanner) Serialize(payload any, buf []byte) int { return 0 }
func (s *contractScanner) Deserialize(payload any, buf []byte)   {}
func (s *contractScanner) Scan(payload any, lexer *gts.ExternalLexer, valid []bool) bool {
	s.scanned++
	if len(valid) == 0 || !valid[0] {
		return false
	}
	if lexer.EOF() || lexer.Lookahead() != '#' {
		return false
	}
	s.gotCol = lexer.GetColumn()
	_ = lexer.Column()
	lexer.Advance(false)
	s.prevRune = lexer.Previous()
	if !lexer.HasPreviousBytes("#") {
		return false
	}
	lexer.MarkEnd()
	lexer.SetResultSymbol(gts.Symbol(2))
	return true
}

func buildContractLanguage(sc gts.ExternalScanner) *gts.Language {
	return &gts.Language{
		Name:               "contract_expr",
		SymbolCount:        4,
		TokenCount:         3,
		ExternalTokenCount: 1,
		StateCount:         6,
		LargeStateCount:    6,
		InitialState:       1,
		ProductionIDCount:  2,
		SymbolNames:        []string{"EOF", "number", "plus", "expression"},
		SymbolMetadata: []gts.SymbolMetadata{
			{Name: "EOF", Visible: false, Named: false},
			{Name: "number", Visible: true, Named: true},
			{Name: "plus", Visible: true, Named: false},
			{Name: "expression", Visible: true, Named: true},
		},
		FieldNames: []string{""},
		ParseTable: [][]uint16{
			{0, 0, 0, 0}, // state 0: error
			{0, 1, 0, 3}, // state 1: shift number -> 2, goto expr -> 3
			{2, 2, 2, 0}, // state 2: reduce expr -> number
			{4, 0, 3, 0}, // state 3: accept on EOF, shift plus -> 4
			{0, 5, 0, 0}, // state 4: shift number -> 5
			{6, 6, 6, 0}, // state 5: reduce expr -> expr plus number
		},
		ParseActions: []gts.ParseActionEntry{
			{},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 3, ChildCount: 1, ProductionID: 0}}},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 4}}},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 5}}},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 3, ChildCount: 3, ProductionID: 1}}},
		},
		LexModes: []gts.LexMode{
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 1},
		},
		LexStates: []gts.LexState{
			{
				Default: -1,
				EOF:     -1,
				Transitions: []gts.LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 1, Skip: true},
					{Lo: '0', Hi: '9', NextState: 2},
				},
			},
			{AcceptToken: 0, Skip: true, Default: -1, EOF: -1},
			{
				AcceptToken: 1,
				Default:     -1,
				EOF:         -1,
				Transitions: []gts.LexTransition{
					{Lo: '0', Hi: '9', NextState: 2},
				},
			},
		},
		ExternalScanner: sc,
		ExternalSymbols: []gts.Symbol{2},
		ExternalLexStates: [][]bool{
			{false},
			{true},
		},
	}
}

func TestExternalLexerMethodSetAndScannerBridge(t *testing.T) {
	typ := reflect.TypeOf((*gts.ExternalLexer)(nil))
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	want := []string{
		"Advance",
		"AdvanceLineContent",
		"AdvanceSpaces",
		"AdvanceUntilNewline",
		"Column",
		"EOF",
		"GetColumn",
		"HasPreviousBytes",
		"Lookahead",
		"MarkEnd",
		"Previous",
		"SetResultSymbol",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("*ExternalLexer exported methods = %v, want %v", got, want)
	}

	sc := &contractScanner{}
	lang := buildContractLanguage(nil)
	p := gts.NewParser(lang)

	// Caller-owned live mutation: attach ExternalScanner after NewParser.
	lang.ExternalScanner = sc
	tree, err := p.Parse([]byte("1#2"))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	defer tree.Release()

	if sc.created == 0 || sc.scanned == 0 {
		t.Fatalf("external scanner not invoked through facade: created=%d scanned=%d", sc.created, sc.scanned)
	}
	if sc.prevRune != '#' || sc.gotCol != 1 {
		t.Fatalf("external lexer state mismatch: prev=%q col=%d", sc.prevRune, sc.gotCol)
	}
	if root := tree.RootNode(); root == nil || root.HasError() || root.ChildCount() != 3 {
		t.Fatalf("unexpected tree: root=%v hasError=%v children=%d", root, root != nil && root.HasError(), func() int {
			if root == nil {
				return -1
			}
			return root.ChildCount()
		}())
	}

	// Verify scanmode sees the exact concrete scanner type unwrapped through the facade.
	if _, ok := scanmode.Lookup(sc); ok {
		t.Fatalf("unregistered contractScanner unexpectedly matched scanmode.Lookup")
	}
}

func TestLanguageExportedMapFieldAndBlobRoundTrip(t *testing.T) {
	lt := reflect.TypeOf(gts.Language{})
	var mapFields []string
	for i := 0; i < lt.NumField(); i++ {
		f := lt.Field(i)
		if f.IsExported() && f.Type.Kind() == reflect.Map {
			mapFields = append(mapFields, f.Name)
		}
	}
	if !slices.Equal(mapFields, []string{"LargeStateGotos"}) {
		t.Fatalf("Language exported map fields = %v, want [LargeStateGotos]", mapFields)
	}

	lang := buildContractLanguage(nil)
	lang.LargeStateGotos = map[uint64]gts.StateID{
		(uint64(1) << 32) | 3: 4,
	}
	blob, err := gts.EncodeLanguageBlob(lang)
	if err != nil {
		t.Fatalf("EncodeLanguageBlob: %v", err)
	}

	// MaxDecompressedBlobSize must be forwarded dynamically at point of use.
	origMax := gts.MaxDecompressedBlobSize
	defer func() { gts.MaxDecompressedBlobSize = origMax }()
	gts.MaxDecompressedBlobSize = 16
	if _, err := gts.LoadLanguage(blob); !errors.Is(err, gts.ErrDecompressedBlobTooLarge) {
		t.Fatalf("LoadLanguage with tiny MaxDecompressedBlobSize: err=%v, want ErrDecompressedBlobTooLarge", err)
	}
	gts.MaxDecompressedBlobSize = origMax

	decoded, err := gts.LoadLanguage(blob)
	if err != nil {
		t.Fatalf("LoadLanguage: %v", err)
	}
	if decoded.Name != lang.Name || !slices.Equal(decoded.SymbolNames, lang.SymbolNames) {
		t.Fatalf("decoded mismatch: name=%q symbols=%v", decoded.Name, decoded.SymbolNames)
	}
	if got := decoded.LargeStateGotos[(uint64(1)<<32)|3]; got != 4 {
		t.Fatalf("decoded LargeStateGotos = %d, want 4", got)
	}
}

type contractTokenSource struct {
	tokens   []gts.Token
	idx      int
	closed   int
	resetCnt int
	states   []gts.StateID
	glrCalls int
	rebuilt  int
}

func (s *contractTokenSource) Next() gts.Token {
	if s.idx >= len(s.tokens) {
		return gts.Token{Symbol: 0}
	}
	tok := s.tokens[s.idx]
	s.idx++
	return tok
}
func (s *contractTokenSource) Close()                         { s.closed++ }
func (s *contractTokenSource) Reset(source []byte)            { s.resetCnt++; s.idx = 0 }
func (s *contractTokenSource) SetParserState(st gts.StateID)  { s.states = append(s.states, st) }
func (s *contractTokenSource) SetGLRStates(st []gts.StateID)  { s.glrCalls++ }
func (s *contractTokenSource) SupportsIncrementalReuse() bool { return true }
func (s *contractTokenSource) SkipToByte(offset uint32) gts.Token {
	for s.idx < len(s.tokens) && s.tokens[s.idx].StartByte < offset {
		s.idx++
	}
	return s.Next()
}
func (s *contractTokenSource) SkipToByteWithPoint(offset uint32, pt gts.Point) gts.Token {
	return s.SkipToByte(offset)
}
func (s *contractTokenSource) RebuildTokenSource(source []byte, lang *gts.Language) (gts.TokenSource, error) {
	s.rebuilt++
	return &contractTokenSource{tokens: s.tokens}, nil
}

var (
	_ gts.TokenSource                 = (*contractTokenSource)(nil)
	_ gts.ByteSkippableTokenSource    = (*contractTokenSource)(nil)
	_ gts.PointSkippableTokenSource   = (*contractTokenSource)(nil)
	_ gts.IncrementalReuseTokenSource = (*contractTokenSource)(nil)
	_ gts.TokenSourceRebuilder        = (*contractTokenSource)(nil)
)

func TestFacadeTokenSourceAndOptionsContract(t *testing.T) {
	lang := buildContractLanguage(nil)
	src := []byte("42")
	ts := &contractTokenSource{
		tokens: []gts.Token{
			{Symbol: 1, Text: "42", StartByte: 0, EndByte: 2, EndPoint: gts.Point{Column: 2}},
			{Symbol: 0, StartByte: 2, EndByte: 2, StartPoint: gts.Point{Column: 2}, EndPoint: gts.Point{Column: 2}},
		},
	}

	p := gts.NewParser(lang)
	res, err := p.ParseWith(src, gts.WithTokenSource(ts), gts.WithProfiling())
	if err != nil {
		t.Fatalf("ParseWith: %v", err)
	}
	defer res.Tree.Release()
	if ts.closed == 0 || len(ts.states) == 0 {
		t.Fatalf("optional TokenSource hooks not invoked: closed=%d states=%d", ts.closed, len(ts.states))
	}

	// Verify custom option closures and ParserPoolOption compile and run cleanly.
	pool := gts.NewParserPool(lang,
		gts.WithParserPoolTimeoutMicros(5_000_000),
		gts.WithParserPoolMemoryBudgetBytes(32<<20),
		gts.WithParserPoolParseWorkLimits(gts.ParseWorkLimits{NodeLimit: 100_000}),
	)
	ptree, err := pool.Parse(src)
	if err != nil {
		t.Fatalf("ParserPool.Parse: %v", err)
	}
	ptree.Release()

	// Verify QueryOption, HighlighterOption, TaggerOption, OutlinerOption compilation.
	if _, err := gts.NewQueryWithOptions("(expression) @expr", lang, gts.WithStrictPatternValidation()); err != nil {
		t.Fatalf("NewQueryWithOptions: %v", err)
	}
	if _, err := gts.NewHighlighter(lang, "(expression) @number"); err != nil {
		t.Fatalf("NewHighlighter: %v", err)
	}
	if _, err := gts.NewTagger(lang, "(expression) @name"); err != nil {
		t.Fatalf("NewTagger: %v", err)
	}
	if _, err := gts.NewOutliner(lang, "(expression) @name"); err != nil {
		t.Fatalf("NewOutliner: %v", err)
	}
}

func TestFacadeNodeIdentityNoEditZeroAllocAndErrors(t *testing.T) {
	lang := grammars.GoLanguage()
	src := []byte("package p\n\nimport \"fmt\"\n\nfunc Hello(x int) int {\n\tfmt.Println(x)\n\treturn x + 1\n}\n")
	p := gts.NewParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatalf("Parse Go: %v", err)
	}
	defer tree.Release()

	// *Node pointer identity per tree.
	r1 := tree.RootNode()
	r2 := tree.RootNode()
	if r1 == nil || r1 != r2 {
		t.Fatalf("RootNode pointer identity broken: %p != %p", r1, r2)
	}
	if r1.ChildCount() == 0 {
		t.Fatal("RootNode has no children")
	}
	if c1, c2 := r1.Child(0), r1.Child(0); c1 != c2 {
		t.Fatalf("Child(0) pointer identity broken: %p != %p", c1, c2)
	}

	// Unchanged-reparse *Tree pointer identity and zero allocations.
	reparse, err := p.ParseIncremental(src, tree)
	if err != nil {
		t.Fatalf("ParseIncremental unchanged: %v", err)
	}
	if reparse != tree {
		t.Fatalf("unchanged reparse returned distinct *Tree: %p != %p", reparse, tree)
	}
	if !raceEnabled {
		allocs := testing.AllocsPerRun(50, func() {
			same, err := p.ParseIncremental(src, tree)
			if err != nil || same != tree {
				t.Fatalf("no-edit reparse failed: same=%v err=%v", same == tree, err)
			}
		})
		if allocs != 0 {
			t.Fatalf("unchanged ParseIncremental allocated %v allocs/op, want 0", allocs)
		}
	}

	// Public understanding/imports/fact-program smoke check + nil receiver safety.
	var nilTree *gts.Tree
	if _, ok := nilTree.EnclosingDefinition(0); ok {
		t.Fatalf("nil Tree.EnclosingDefinition ok = true, want false")
	}
	if imps := gts.ExtractImports(tree); len(imps) != 2 || imps[1].Path != "fmt" {
		t.Fatalf("ExtractImports = %+v, want package + fmt", imps)
	}
	if defs := gts.ExtractDefinitionSpans(tree); len(defs) == 0 {
		t.Fatalf("ExtractDefinitionSpans returned empty slice")
	}
	if def, ok := tree.EnclosingDefinition(uint32(len(src) - 10)); !ok || def.Name != "Hello" {
		t.Fatalf("EnclosingDefinition = (%+v, %v), want Hello", def, ok)
	}
	prog, err := gts.NewFactProgram(lang, gts.FactImports|gts.FactDefinitions)
	if err != nil {
		t.Fatalf("NewFactProgram: %v", err)
	}
	facts := prog.Extract(tree)
	if len(facts.Imports) != 2 || len(facts.Definitions) == 0 {
		t.Fatalf("FactProgram.Extract incomplete: imports=%d defs=%d", len(facts.Imports), len(facts.Definitions))
	}

	// ParseStoppedEarlyError errors.Is and errors.As fidelity.
	limited := gts.NewParser(lang)
	limited.SetParseWorkLimits(gts.ParseWorkLimits{NodeLimit: 1})
	_, stopErr := limited.ParseStrict(src)
	if !errors.Is(stopErr, gts.ErrParseStoppedEarly) {
		t.Fatalf("ParseStrict with NodeLimit=1: err=%v, want ErrParseStoppedEarly", stopErr)
	}
	var stopped *gts.ParseStoppedEarlyError
	if !errors.As(stopErr, &stopped) || stopped.Reason != gts.ParseStopNodeLimit {
		t.Fatalf("errors.As ParseStoppedEarlyError failed: err=%v stopped=%+v", stopErr, stopped)
	}
}

func TestFactWalkLinearArenaPeakCap(t *testing.T) {
	const paramCount = 250
	var b strings.Builder
	b.WriteString("package p\n\nfunc Wide(")
	for i := 0; i < paramCount; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "p%d int", i)
	}
	b.WriteString(") int {\n\treturn Wide(")
	for i := 0; i < paramCount; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "p%d", i)
	}
	b.WriteString(")\n}\n")
	src := []byte(b.String())

	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Fatal("go grammar entry not found")
	}
	lang := entry.Language()
	p := gts.NewParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatalf("Parse Go: %v", err)
	}
	defer tree.Release()

	prog, err := gts.NewFactProgramWithOptions(lang, gts.FactAll|gts.FactDeclarations|gts.FactSignatures|gts.FactCallArguments,
		gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
		gts.WithSignatureRules(grammars.SignatureRules(*entry)),
		gts.WithCallArgumentRules(grammars.CallArgumentRules(*entry)),
	)
	if err != nil {
		t.Fatal(err)
	}
	peakCap, ok := gts.CcoreTestFactWalkPeakCap(tree, prog)
	if !ok {
		t.Fatal("CcoreTestFactWalkPeakCap returned ok=false")
	}
	if peakCap > 2048 {
		t.Fatalf("coreFactWalk peak vals cap = %d for %d params; expected O(k) <= 2048", peakCap, paramCount)
	}
}
