package engine

import (
	"bytes"
	"strings"
	"testing"
	"time"

	extscanner "github.com/odvcencio/gotreesitter/internal/scanner"
)

// buildContainerLanguage constructs a hand-built grammar for a simple container
// language that wraps content between '[' and ']' markers, used for injection tests.
//
// Grammar:
//
//	document -> LBRACKET content RBRACKET
//	content  -> TEXT*
//
// Symbols:
//
//	0: EOF
//	1: LBRACKET "[" (terminal, anonymous)
//	2: RBRACKET "]" (terminal, anonymous)
//	3: TEXT (terminal, named) — any non-bracket character sequence
//	4: document (nonterminal, named)
//	5: content (nonterminal, named)
//
// LR States:
//
//	State 0 (start):        LBRACKET -> shift 1, document -> goto 5
//	State 1 (saw [):        TEXT -> shift 2, RBRACKET -> shift 4, content -> goto 3
//	State 2 (saw text):     any -> reduce content -> TEXT (1 child)
//	State 3 (saw content):  RBRACKET -> shift 4
//	State 4 (saw ]):        any -> reduce document -> LBRACKET content RBRACKET (3 children)
//	State 5 (saw document): EOF -> accept
func buildContainerLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:       "container",
		SymbolCount:        6,
		TokenCount:         4,
		ExternalTokenCount: 0,
		StateCount:         7,
		LargeStateCount:    7,
		InitialState:       1,
		FieldCount:         1,
		ProductionIDCount:  2,

		SymbolNames: []string{"EOF", "[", "]", "TEXT", "document", "content"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "[", Visible: true, Named: false},
			{SymbolName: "]", Visible: true, Named: false},
			{SymbolName: "TEXT", Visible: true, Named: true},
			{SymbolName: "document", Visible: true, Named: true},
			{SymbolName: "content", Visible: true, Named: true},
		},
		FieldNames: []string{"", "body"},

		FieldMapSlices: [][2]uint16{
			{0, 0}, // production 0 (content -> TEXT): no fields
			{0, 1}, // production 1 (document -> [ content ]): 1 field entry
		},
		FieldMapEntries: []FieldMapEntry{
			{FieldID: 1, ChildIndex: 1}, // field "body" at child index 1 (the content node)
		},

		ParseActions: []ParseActionEntry{
			{Actions: nil}, // 0: error
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},                                   // 1: shift to 2
			{Actions: []ParseAction{{Type: ParseActionShift, State: 3}}},                                   // 2: shift to 3
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 5, ChildCount: 1, ProductionID: 0}}}, // 3: reduce content
			{Actions: []ParseAction{{Type: ParseActionShift, State: 5}}},                                   // 4: shift to 5
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 4, ChildCount: 3, ProductionID: 1}}}, // 5: reduce document
			{Actions: []ParseAction{{Type: ParseActionAccept}}},                                            // 6: accept
		},

		// Columns: EOF(0), LBRACKET(1), RBRACKET(2), TEXT(3), document(4), content(5)
		ParseTable: [][]uint16{
			{0, 0, 0, 0, 0, 0}, // state 0 (error)
			{0, 1, 0, 0, 6, 0}, // state 1 (start): shift '['->2, goto document->6
			{0, 0, 4, 2, 0, 4}, // state 2: shift ']'->5, shift TEXT->3, goto content->4
			{3, 3, 3, 3, 0, 0}, // state 3: reduce content
			{0, 0, 4, 0, 0, 0}, // state 4: shift ']'->5
			{5, 5, 5, 5, 0, 0}, // state 5: reduce document
			{6, 0, 0, 0, 0, 0}, // state 6: accept on EOF
		},

		LexModes: []LexMode{
			{LexState: 0}, {LexState: 0}, {LexState: 0},
			{LexState: 0}, {LexState: 0}, {LexState: 0}, {LexState: 0},
		},

		LexStates: []LexState{
			// State 0: start
			{
				AcceptToken: 0, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '[', Hi: '[', NextState: 1},
					{Lo: ']', Hi: ']', NextState: 2},
					{Lo: '!', Hi: 'Z', NextState: 3}, // anything except [ ] in ASCII
					{Lo: '^', Hi: '~', NextState: 3},
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
			// State 1: saw '['
			{AcceptToken: 1, Skip: false, Default: -1, EOF: -1},
			// State 2: saw ']'
			{AcceptToken: 2, Skip: false, Default: -1, EOF: -1},
			// State 3: text (non-bracket chars)
			{
				AcceptToken: 3, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '!', Hi: 'Z', NextState: 3},
					{Lo: '^', Hi: '~', NextState: 3},
				},
			},
			// State 4: whitespace (skip)
			{
				AcceptToken: 0, Skip: true, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
		},
	})
}

func TestInjectionParserBasic(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)

	// Injection query: content nodes contain arithmetic.
	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	source := []byte("[1+2]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}

	if result.Tree == nil {
		t.Fatal("parent tree is nil")
	}
	if result.Tree.RootNode() == nil {
		t.Fatal("parent tree root is nil")
	}

	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}

	inj := result.Injections[0]
	if inj.Language != "arithmetic" {
		t.Errorf("injection language = %q, want %q", inj.Language, "arithmetic")
	}
	if inj.Tree == nil {
		t.Fatal("injection tree is nil")
	}
}

func TestInjectionParserUTF16(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)

	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	result, err := ip.ParseUTF16(utf16Units("[1+2]"), "container")
	if err != nil {
		t.Fatal(err)
	}
	if result.Tree == nil || result.Tree.SourceEncoding() != InputEncodingUTF16 {
		t.Fatalf("parent tree encoding = %v, want UTF16", result.Tree.SourceEncoding())
	}
	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}
	inj := result.Injections[0]
	if inj.Language != "arithmetic" {
		t.Fatalf("injection language = %q, want arithmetic", inj.Language)
	}
	if inj.Tree == nil || inj.Tree.SourceEncoding() != InputEncodingUTF16 {
		t.Fatalf("injection tree encoding = %v, want UTF16", inj.Tree.SourceEncoding())
	}
	if len(inj.Ranges) != 1 {
		t.Fatalf("expected 1 UTF16 range, got %d", len(inj.Ranges))
	}
	if got, want := inj.Ranges[0].StartCodeUnit, uint32(1); got != want {
		t.Fatalf("injection start unit = %d, want %d", got, want)
	}
	if got, want := inj.Ranges[0].EndCodeUnit, uint32(4); got != want {
		t.Fatalf("injection end unit = %d, want %d", got, want)
	}
	childRange, ok := inj.Tree.UTF16RangeForNode(inj.Tree.RootNode())
	if !ok {
		t.Fatal("child tree UTF16RangeForNode returned !ok")
	}
	if childRange.StartCodeUnit != inj.Ranges[0].StartCodeUnit || childRange.EndCodeUnit != inj.Ranges[0].EndCodeUnit {
		t.Fatalf("child tree UTF16 range = [%d,%d), want [%d,%d)",
			childRange.StartCodeUnit, childRange.EndCodeUnit, inj.Ranges[0].StartCodeUnit, inj.Ranges[0].EndCodeUnit)
	}

	byteResult, err := ip.ParseUTF16Bytes(utf16BytesForTest(t, "[1+2]", UTF16LittleEndian), "container", UTF16LittleEndian)
	if err != nil {
		t.Fatalf("ParseUTF16Bytes failed: %v", err)
	}
	if len(byteResult.Injections) != 1 {
		t.Fatalf("ParseUTF16Bytes injection len = %d, want 1", len(byteResult.Injections))
	}
}

func TestInjectionParserIncrementalUTF16(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)

	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	oldSource := utf16Units("[1+2]")
	oldResult, err := ip.ParseUTF16(oldSource, "container")
	if err != nil {
		t.Fatalf("ParseUTF16 old failed: %v", err)
	}
	newSource := utf16Units("[1+3]")
	if ok := oldResult.Tree.EditUTF16(UTF16Edit{
		StartCodeUnit:  3,
		OldEndCodeUnit: 4,
		NewEndCodeUnit: 4,
	}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}

	newResult, err := ip.ParseIncrementalUTF16(newSource, "container", oldResult)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16 failed: %v", err)
	}
	if len(newResult.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(newResult.Injections))
	}
	if got, want := newResult.Injections[0].Ranges[0].StartCodeUnit, uint32(1); got != want {
		t.Fatalf("incremental injection start unit = %d, want %d", got, want)
	}
	if got, want := newResult.Injections[0].Ranges[0].EndCodeUnit, uint32(4); got != want {
		t.Fatalf("incremental injection end unit = %d, want %d", got, want)
	}
}

func TestInjectionParserIncrementalUTF16NoEditKeepsReusedTrees(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)

	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	source := utf16Units("[1+2]")
	oldResult, err := ip.ParseUTF16(source, "container")
	if err != nil {
		t.Fatalf("ParseUTF16 old failed: %v", err)
	}

	newResult, err := ip.ParseIncrementalUTF16(source, "container", oldResult)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16 no-edit failed: %v", err)
	}
	if newResult.Tree == nil || newResult.Tree.RootNode() == nil {
		t.Fatal("no-edit incremental result has nil parent tree")
	}
	if len(newResult.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(newResult.Injections))
	}
	inj := newResult.Injections[0]
	if inj.Tree == nil || inj.Tree.RootNode() == nil {
		t.Fatal("no-edit incremental result has nil child tree")
	}
	if got, want := inj.Tree.SourceEncoding(), InputEncodingUTF16; got != want {
		t.Fatalf("child tree encoding = %v, want %v", got, want)
	}
	if got := inj.Tree.RootNode().Text(inj.Tree.Source()); got != "1+2" {
		t.Fatalf("child root text = %q, want %q", got, "1+2")
	}
}

func TestInjectionParserChildTreeCoordinatesStayDocumentRelative(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)

	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	source := []byte("\n[1+2]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}

	inj := result.Injections[0]
	if inj.Tree == nil {
		t.Fatal("injection tree is nil")
	}
	if len(inj.Ranges) != 1 {
		t.Fatalf("expected 1 range, got %d", len(inj.Ranges))
	}

	root := inj.Tree.RootNode()
	if root == nil {
		t.Fatal("child root is nil")
	}
	if root.StartByte() != inj.Ranges[0].StartByte || root.EndByte() != inj.Ranges[0].EndByte {
		t.Fatalf("child root bytes = [%d,%d), want [%d,%d)",
			root.StartByte(), root.EndByte(), inj.Ranges[0].StartByte, inj.Ranges[0].EndByte)
	}
	if root.StartPoint() != inj.Ranges[0].StartPoint || root.EndPoint() != inj.Ranges[0].EndPoint {
		t.Fatalf("child root points = [%v,%v), want [%v,%v)",
			root.StartPoint(), root.EndPoint(), inj.Ranges[0].StartPoint, inj.Ranges[0].EndPoint)
	}
	if got := root.Text(source); got != "1+2" {
		t.Fatalf("child root text from document source = %q, want %q", got, "1+2")
	}
}

func TestInjectionParserUnregisteredChild(t *testing.T) {
	parentLang := buildContainerLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)

	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "unknown_lang") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	source := []byte("[hello]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}

	inj := result.Injections[0]
	if inj.Language != "unknown_lang" {
		t.Errorf("injection language = %q, want %q", inj.Language, "unknown_lang")
	}
	if inj.Tree != nil {
		t.Error("expected nil tree for unregistered language")
	}
	if len(inj.Ranges) == 0 {
		t.Error("expected non-empty ranges even for unregistered language")
	}
}

func TestInjectionParserNoQuery(t *testing.T) {
	parentLang := buildContainerLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)

	source := []byte("[hello]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Injections) != 0 {
		t.Errorf("expected 0 injections without query, got %d", len(result.Injections))
	}
}

func TestInjectionParserUnregisteredParent(t *testing.T) {
	ip := NewInjectionParser()
	_, err := ip.Parse([]byte("hello"), "nonexistent")
	if err == nil {
		t.Fatal("expected error for unregistered parent language")
	}
}

func TestInjectionParserQueryCompileError(t *testing.T) {
	parentLang := buildContainerLanguage()
	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)

	err := ip.RegisterInjectionQuery("container", `(nonexistent_node_type) @cap`)
	if err == nil {
		t.Fatal("expected error for invalid query")
	}
}

func TestInjectionParserEmptySource(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)

	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	// Empty source — the parser returns an empty ERROR root, no injections.
	result, err := ip.Parse([]byte(""), "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Injections) != 0 {
		t.Errorf("expected 0 injections for empty source, got %d", len(result.Injections))
	}
}

func TestProbeInjectionParserParseIncrementalNilOldResult(t *testing.T) {
	parentLang := buildContainerLanguage()
	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)

	result, err := ip.ParseIncremental([]byte("[value]"), "container", nil)
	if err != nil {
		t.Fatalf("ParseIncremental with nil old result: %v", err)
	}
	if result == nil || result.Tree == nil {
		t.Fatal("ParseIncremental with nil old result returned no tree")
	}
	if result.Tree.RootNode() == nil {
		t.Fatal("ParseIncremental with nil old result returned no root node")
	}
	root := result.Tree.RootNode()
	if got := string(root.Text([]byte("[value]"))); got != "[value]" {
		t.Errorf("root text = %q, want %q", got, "[value]")
	}
}

func TestInjectionResultRanges(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)

	err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`)
	if err != nil {
		t.Fatal(err)
	}

	source := []byte("[1+2]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}

	inj := result.Injections[0]
	if len(inj.Ranges) != 1 {
		t.Fatalf("expected 1 range, got %d", len(inj.Ranges))
	}

	r := inj.Ranges[0]
	// The content node "1+2" should be within the brackets.
	if r.StartByte < 1 || r.EndByte > 4 {
		t.Errorf("injection range [%d, %d) unexpected for source %q", r.StartByte, r.EndByte, source)
	}
}

func TestSetValues(t *testing.T) {
	lang := buildContainerLanguage()
	q, err := NewQuery(`(content) @cap (#set! injection.language "arithmetic")`, lang)
	if err != nil {
		t.Fatal(err)
	}

	parser := NewParser(lang)
	source := []byte("[hello]")
	tree := mustParse(t, parser, source)

	matches := q.Execute(tree)
	if len(matches) == 0 {
		t.Fatal("expected at least 1 match")
	}

	vals := matches[0].SetValues(q, "injection.language")
	if len(vals) != 1 || vals[0] != "arithmetic" {
		t.Errorf("SetValues = %v, want [\"arithmetic\"]", vals)
	}

	// Non-existent key.
	vals = matches[0].SetValues(q, "nonexistent")
	if vals != nil {
		t.Errorf("SetValues for nonexistent key = %v, want nil", vals)
	}
}

func TestSetValuesLastDirectiveForKeyWins(t *testing.T) {
	lang := buildContainerLanguage()
	q, err := NewQuery(`(content) @cap (#set! injection.language "first") (#set! other "x") (#set! injection.language "second")`, lang)
	if err != nil {
		t.Fatal(err)
	}
	tree := mustParse(t, NewParser(lang), []byte("[hello]"))
	matches := q.Execute(tree)
	if len(matches) == 0 {
		t.Fatal("expected at least 1 match")
	}
	if vals := matches[0].SetValues(q, "injection.language"); len(vals) != 1 || vals[0] != "second" {
		t.Errorf("SetValues = %v, want [\"second\"]", vals)
	}
	if vals := matches[0].SetValues(q, "other"); len(vals) != 1 || vals[0] != "x" {
		t.Errorf("SetValues(other) = %v, want [\"x\"]", vals)
	}
}

// slowByteScanner emits one 1-byte external token per Scan call after sleeping
// delay, allowing injection timeout tests to deterministically time out the
// child parse on a tiny input while the parent container parses in < 1ms.
type slowByteScanner struct {
	delay time.Duration
}

func (slowByteScanner) Create() any               { return nil }
func (slowByteScanner) Destroy(any)               {}
func (slowByteScanner) Serialize(any, []byte) int { return 0 }
func (slowByteScanner) Deserialize(any, []byte)   {}
func (s slowByteScanner) Scan(_ any, lexer *extscanner.Lexer, valid []bool) bool {
	if len(valid) == 0 || !valid[0] || lexer.Lookahead() == 0 {
		return false
	}
	time.Sleep(s.delay)
	lexer.Advance(false)
	lexer.MarkEnd()
	lexer.SetResultSymbol(1)
	return true
}

func buildSlowChildLanguage(stepDelay time.Duration) *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:       "slow_child",
		SymbolCount:        3,
		TokenCount:         2,
		ExternalTokenCount: 1,
		StateCount:         5,
		LargeStateCount:    5,
		InitialState:       1,
		SymbolNames:        []string{"EOF", "item", "program"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "item", Visible: true, Named: true},
			{SymbolName: "program", Visible: true, Named: true},
		},
		ExternalSymbols: []Symbol{1},
		ExternalLexStates: [][]bool{
			{false},
			{true},
		},
		ParseActions: []ParseActionEntry{
			{Actions: nil}, // 0: error
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},                  // 1: shift first item -> 2
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 2, ChildCount: 1}}}, // 2: reduce program -> item
			{Actions: []ParseAction{{Type: ParseActionAccept}}},                           // 3: accept
			{Actions: []ParseAction{{Type: ParseActionShift, State: 4}}},                  // 4: shift next item -> 4
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 2, ChildCount: 2}}}, // 5: reduce program -> program item
		},
		// Columns: EOF(0), item(1), program(2)
		ParseTable: [][]uint16{
			{0, 0, 0}, // state 0 (error)
			{0, 1, 3}, // state 1 (start): shift item->2, goto program->3
			{2, 2, 0}, // state 2 (saw first item): reduce program -> item
			{3, 4, 0}, // state 3 (saw program): EOF->accept, shift item->4
			{5, 5, 0}, // state 4 (saw program item): reduce program -> program item
		},
		LexModes: []LexMode{
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 1},
		},
		LexStates: []LexState{
			{AcceptToken: 0, Skip: false, Default: -1, EOF: -1},
		},
		ExternalScanner: slowByteScanner{delay: stepDelay},
	})
}

// TestInjectionParserTimeoutBoundsInjectedParse verifies that
// InjectionParser.SetTimeoutMicros bounds every injected parse, not just the
// root parse. Before InjectionParser had a timeout API, a large injected
// region ignored the caller's time budget entirely and could run unbounded.
func TestInjectionParserTimeoutBoundsInjectedParse(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildSlowChildLanguage(2 * time.Millisecond)

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("slow_child", childLang)
	if err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "slow_child") (#set! injection.include-children)`); err != nil {
		t.Fatal(err)
	}
	// A 66-byte container document parses in <1ms even under -race, while the
	// 64-byte slow child (2ms/token = ~128ms) deterministically hits the 15ms
	// timeout after ~8 tokens.
	ip.SetTimeoutMicros(15_000)

	source := append(append([]byte{'['}, bytes.Repeat([]byte{'a'}, 64)...), ']')

	start := time.Now()
	result, err := ip.Parse(source, "container")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Parse took %v, want < 2s", elapsed)
	}
	if got := result.Tree.ParseStopReason(); got != ParseStopAccepted {
		t.Fatalf("root ParseStopReason = %v, want %v", got, ParseStopAccepted)
	}

	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}
	inj := result.Injections[0]
	if inj.Tree == nil {
		t.Fatal("injection tree is nil")
	}
	if got := inj.Tree.ParseStopReason(); got != ParseStopTimeout {
		t.Fatalf("injection ParseStopReason = %v, want %v", got, ParseStopTimeout)
	}
}

// TestInjectionParserSetTimeoutMicrosAppliesToCachedParser verifies that
// SetTimeoutMicros applies retroactively to a parser InjectionParser has
// already cached, not just to parsers created afterward.
func TestInjectionParserSetTimeoutMicrosAppliesToCachedParser(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildSlowChildLanguage(2 * time.Millisecond)

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("slow_child", childLang)
	if err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "slow_child") (#set! injection.include-children)`); err != nil {
		t.Fatal(err)
	}

	// Warm the child parser cache with a tiny parse before configuring timeout.
	if _, err := ip.Parse([]byte("[a]"), "container"); err != nil {
		t.Fatalf("warm-up Parse: %v", err)
	}

	ip.SetTimeoutMicros(15_000)

	source := append(append([]byte{'['}, bytes.Repeat([]byte{'a'}, 64)...), ']')

	start := time.Now()
	result, err := ip.Parse(source, "container")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Parse took %v, want < 2s", elapsed)
	}
	if got := result.Tree.ParseStopReason(); got != ParseStopAccepted {
		t.Fatalf("root ParseStopReason = %v, want %v", got, ParseStopAccepted)
	}
	if len(result.Injections) != 1 || result.Injections[0].Tree == nil {
		t.Fatalf("expected 1 injection with a tree, got %+v", result.Injections)
	}
	if got := result.Injections[0].Tree.ParseStopReason(); got != ParseStopTimeout {
		t.Fatalf("injection ParseStopReason = %v, want %v", got, ParseStopTimeout)
	}
}

func TestSetValuesNilQuery(t *testing.T) {
	m := QueryMatch{PatternIndex: 0}
	vals := m.SetValues(nil, "key")
	if vals != nil {
		t.Errorf("SetValues with nil query = %v, want nil", vals)
	}
}

// TestInjectionShiftNodePointsFollowsPointAdd checks the point shift for an
// injected range that starts on row 0 at a column above 0 and spans several
// rows: points on later rows must keep their column (C point_add).
func TestInjectionShiftNodePointsFollowsPointAdd(t *testing.T) {
	build := func() *Node {
		a := newTestLeafNode(Symbol(1), true, 0, 3, Point{Row: 0, Column: 0}, Point{Row: 0, Column: 3})
		b := newTestLeafNode(Symbol(2), true, 4, 6, Point{Row: 1, Column: 2}, Point{Row: 1, Column: 4})
		c := newTestLeafNode(Symbol(1), true, 8, 10, Point{Row: 2, Column: 1}, Point{Row: 2, Column: 3})
		return newTestParentNode(Symbol(3), true, []*Node{a, b, c}, nil, 0)
	}
	for _, offset := range []Point{{Row: 0, Column: 5}, {Row: 2, Column: 5}} {
		tree := NewTree(build(), nil, nil)
		root := tree.RootNodeWithOffset(0, offset)
		want := []Point{
			{Row: offset.Row, Column: 5}, {Row: offset.Row, Column: 8},
			{Row: offset.Row + 1, Column: 2}, {Row: offset.Row + 1, Column: 4},
			{Row: offset.Row + 2, Column: 1}, {Row: offset.Row + 2, Column: 3},
		}
		for i := 0; i < 3; i++ {
			n := root.Child(i)
			if n.StartPoint() != want[2*i] || n.EndPoint() != want[2*i+1] {
				t.Errorf("offset %+v child %d: got %+v-%+v want %+v-%+v", offset, i,
					n.StartPoint(), n.EndPoint(), want[2*i], want[2*i+1])
			}
		}
	}
}

// TestInjectionRebasedTreeKeepsIncludedRange checks that an injected tree
// records the span that was parsed. A plain parser given that tree and the
// document source must parse the document again, not return the injected tree.
func TestInjectionRebasedTreeKeepsIncludedRange(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()

	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)
	if err := ip.RegisterInjectionQuery("container",
		`(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`); err != nil {
		t.Fatal(err)
	}
	source := []byte("\n[1+2]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}
	inj := result.Injections[0]
	if got := inj.Tree.includedRanges; len(got) != 1 || got[0] != inj.Ranges[0] {
		t.Fatalf("injected tree included ranges = %+v, want %+v", got, inj.Ranges)
	}

	p := NewParser(childLang)
	again, err := p.ParseIncremental(inj.Tree.Source(), inj.Tree)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := NewParser(childLang).Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	if again.RootNode() == inj.Tree.RootNode() {
		t.Fatal("ParseIncremental returned the injected tree unchanged")
	}
	if a, f := again.RootNode(), fresh.RootNode(); a.StartByte() != f.StartByte() || a.EndByte() != f.EndByte() {
		t.Fatalf("ParseIncremental root [%d,%d), fresh parse root [%d,%d)", a.StartByte(), a.EndByte(), f.StartByte(), f.EndByte())
	}
}

// TestInjectionRebasedEmptySpanDoesNotReuseTree checks an injection whose span
// is empty. The tree covers no bytes of the document, so a plain parser given
// that tree and the document source must parse the document, as a fresh parse
// does, and not return the empty tree unchanged.
func TestInjectionRebasedEmptySpanDoesNotReuseTree(t *testing.T) {
	childLang := buildArithmeticLanguage()
	source := []byte("\n[1+2]")
	span := Range{StartByte: 2, EndByte: 2, StartPoint: Point{Row: 1, Column: 1}, EndPoint: Point{Row: 1, Column: 1}}

	injected, err := NewParser(childLang).ParseIncremental(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rebaseInjectionTree(injected, source, span)
	if got := injected.includedRanges; len(got) != 1 || got[0] != span {
		t.Fatalf("injected tree included ranges = %+v, want [%+v]", got, span)
	}

	again, err := NewParser(childLang).ParseIncremental(injected.Source(), injected)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := NewParser(childLang).Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	if again.RootNode() == injected.RootNode() {
		t.Fatal("ParseIncremental returned the empty injected tree unchanged")
	}
	if a, f := again.RootNode(), fresh.RootNode(); a.StartByte() != f.StartByte() || a.EndByte() != f.EndByte() || a.Type(childLang) != f.Type(childLang) {
		t.Fatalf("ParseIncremental root %s [%d,%d), fresh parse root %s [%d,%d)",
			a.Type(childLang), a.StartByte(), a.EndByte(), f.Type(childLang), f.StartByte(), f.EndByte())
	}
}

// TestIncludedRangesMatchTreeEmptyStored checks the comparison used by reuse:
// stored ranges that are all empty differ from a parser with no ranges.
func TestIncludedRangesMatchTreeEmptyStored(t *testing.T) {
	empty := &Tree{includedRanges: []Range{{StartByte: 5, EndByte: 5}}}
	if includedRangesMatchTree(empty, nil) {
		t.Fatal("empty stored range must differ from unrestricted parsing")
	}
	if !includedRangesMatchTree(empty, []Range{{StartByte: 3, EndByte: 3}}) {
		t.Fatal("empty stored range must match an empty parser range")
	}
	if !includedRangesMatchTree(&Tree{}, nil) {
		t.Fatal("no ranges on either side must match")
	}
}

func a2InjectionParser(t *testing.T, parentLang, childLang *Language) *InjectionParser {
	t.Helper()
	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)
	if err := ip.RegisterInjectionQuery("container", `(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`); err != nil {
		t.Fatal(err)
	}
	return ip
}

func a2FreshChild(t *testing.T, parentLang, childLang *Language, source []byte) Injection {
	t.Helper()
	ip := a2InjectionParser(t, parentLang, childLang)
	res, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Injections) != 1 {
		t.Fatalf("fresh parse injections = %d, want 1", len(res.Injections))
	}
	return res.Injections[0]
}

func a2AssertChildMatchesFresh(t *testing.T, parentLang, childLang *Language, source []byte, inj Injection) {
	t.Helper()
	fresh := a2FreshChild(t, parentLang, childLang, source)
	if inj.Tree == nil {
		t.Fatal("injection tree is nil")
	}
	if fresh.Tree == nil {
		t.Fatal("fresh injection tree is nil")
	}
	gotRoot, wantRoot := inj.Tree.RootNode(), fresh.Tree.RootNode()
	if got, want := gotRoot.SExpr(childLang), wantRoot.SExpr(childLang); got != want {
		t.Fatalf("child SExpr = %s, want %s", got, want)
	}
	if gotRoot.StartByte() != wantRoot.StartByte() || gotRoot.EndByte() != wantRoot.EndByte() {
		t.Fatalf("child root bytes = [%d,%d), want [%d,%d)", gotRoot.StartByte(), gotRoot.EndByte(), wantRoot.StartByte(), wantRoot.EndByte())
	}
	if gotRoot.StartPoint() != wantRoot.StartPoint() || gotRoot.EndPoint() != wantRoot.EndPoint() {
		t.Fatalf("child root points = [%v,%v), want [%v,%v)", gotRoot.StartPoint(), gotRoot.EndPoint(), wantRoot.StartPoint(), wantRoot.EndPoint())
	}
	if !bytes.Equal(inj.Tree.Source(), fresh.Tree.Source()) {
		t.Fatalf("child source = %q, want %q", inj.Tree.Source(), fresh.Tree.Source())
	}
	if len(inj.Ranges) != len(fresh.Ranges) {
		t.Fatalf("child ranges = %v, want %v", inj.Ranges, fresh.Ranges)
	}
	for i := range inj.Ranges {
		if inj.Ranges[i] != fresh.Ranges[i] {
			t.Fatalf("child range %d = %+v, want %+v", i, inj.Ranges[i], fresh.Ranges[i])
		}
	}
}

func TestInjectionIncrementalRequiresIdenticalChildInput(t *testing.T) {
	t.Run("same symbol leaf replacement inside child", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		oldSource := []byte("[1+2]")
		oldResult, err := ip.Parse(oldSource, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		oldSExpr := oldChild.RootNode().SExpr(childLang)
		oldResult.Tree.Edit(InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 3, StartPoint: Point{0, 2}, OldEndPoint: Point{0, 3}, NewEndPoint: Point{0, 3}})
		newSource := []byte("[112]")
		newResult, err := ip.ParseIncremental(newSource, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		if len(newResult.Injections) != 1 {
			t.Fatalf("injections = %d, want 1", len(newResult.Injections))
		}
		inj := newResult.Injections[0]
		if inj.Tree == oldChild {
			t.Fatalf("stale child tree reused for changed child input; SExpr = %s (old %s)", inj.Tree.RootNode().SExpr(childLang), oldSExpr)
		}
		a2AssertChildMatchesFresh(t, parentLang, childLang, newSource, inj)
		if got := inj.Tree.RootNode().Text(newSource); got != "112" {
			t.Fatalf("child text = %q, want %q", got, "112")
		}
	})
	t.Run("unchanged input reuses child", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		source := []byte("[1+2]")
		oldResult, err := ip.Parse(source, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		newResult, err := ip.ParseIncremental(source, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		if newResult.Injections[0].Tree != oldChild {
			t.Fatal("unchanged child was not reused")
		}
		a2AssertChildMatchesFresh(t, parentLang, childLang, source, newResult.Injections[0])
	})
	t.Run("change outside child", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		oldResult, err := ip.Parse([]byte("[1+2]"), "container")
		if err != nil {
			t.Fatal(err)
		}
		oldResult.Tree.Edit(InputEdit{StartByte: 0, OldEndByte: 0, NewEndByte: 1, StartPoint: Point{0, 0}, OldEndPoint: Point{0, 0}, NewEndPoint: Point{1, 0}})
		newSource := []byte("\n[1+2]")
		newResult, err := ip.ParseIncremental(newSource, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		a2AssertChildMatchesFresh(t, parentLang, childLang, newSource, newResult.Injections[0])
	})
	t.Run("stopped child is reconsidered", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		source := []byte("[1+2]")
		oldResult, err := ip.Parse(source, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		oldChild.setParseStopReason(ParseStopTimeout)
		if !oldChild.ParseStoppedEarly() {
			t.Fatal("setup: stopped child does not report early stop")
		}
		newResult, err := ip.ParseIncremental(source, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		inj := newResult.Injections[0]
		if inj.Tree == oldChild {
			t.Fatal("previously stopped child was reused")
		}
		if inj.Tree.ParseStoppedEarly() {
			t.Fatalf("reparsed child stop reason = %v, want not stopped early", inj.Tree.ParseStopReason())
		}
		a2AssertChildMatchesFresh(t, parentLang, childLang, source, inj)
	})
	t.Run("child with pending edits is not reused", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		source := []byte("[1+2]")
		oldResult, err := ip.Parse(source, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		oldChild.Edit(InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 1, StartPoint: Point{0, 1}, OldEndPoint: Point{0, 1}, NewEndPoint: Point{0, 1}})
		newResult, err := ip.ParseIncremental(source, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		if newResult.Injections[0].Tree == oldChild {
			t.Fatal("child with pending edits was reused")
		}
		a2AssertChildMatchesFresh(t, parentLang, childLang, source, newResult.Injections[0])
	})
	t.Run("utf16 edit inside child", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		oldResult, err := ip.ParseUTF16(utf16Units("[1+2]"), "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		newUnits := utf16Units("[112]")
		if !oldResult.Tree.EditUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 3, NewEndCodeUnit: 3}, newUnits) {
			t.Fatal("EditUTF16 returned false")
		}
		newResult, err := ip.ParseIncrementalUTF16(newUnits, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		inj := newResult.Injections[0]
		if inj.Tree == oldChild {
			t.Fatal("utf16: stale child reused for changed child input")
		}
		if inj.Tree.SourceEncoding() != InputEncodingUTF16 {
			t.Fatalf("utf16 child encoding = %v, want UTF16", inj.Tree.SourceEncoding())
		}
		if got := inj.Tree.RootNode().Text(inj.Tree.Source()); got != "112" {
			t.Fatalf("utf16 child text = %q, want %q", got, "112")
		}
		if got, want := inj.Ranges[0].StartCodeUnit, uint32(1); got != want {
			t.Fatalf("utf16 range start = %d, want %d", got, want)
		}
		if got, want := inj.Ranges[0].EndCodeUnit, uint32(4); got != want {
			t.Fatalf("utf16 range end = %d, want %d", got, want)
		}
	})
	t.Run("utf16 unchanged reuses child", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		units := utf16Units("[1+2]")
		oldResult, err := ip.ParseUTF16(units, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		newResult, err := ip.ParseIncrementalUTF16(units, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		if newResult.Injections[0].Tree != oldChild {
			t.Fatal("utf16 unchanged child was not reused")
		}
	})
}

func TestInjectionTreeReusableIgnoresChangesOutsideRanges(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()
	inj := a2FreshChild(t, parentLang, childLang, []byte("[1+2]"))
	if !injectionTreeReusable(inj.Tree, inj.Ranges, []byte("{1+2}"), childLang, inj.Tree.SourceEncoding()) {
		t.Fatal("child was not reusable for a change outside its ranges")
	}
	if injectionTreeReusable(inj.Tree, inj.Ranges, []byte("[112]"), childLang, inj.Tree.SourceEncoding()) {
		t.Fatal("child was reusable for changed bytes inside its ranges")
	}
}

func TestInjectionUnchangedParentHandleBalance(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()
	ip := a2InjectionParser(t, parentLang, childLang)
	source := []byte("[1+2]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}
	parent := result.Tree
	child := result.Injections[0].Tree
	if parent.extraHandles != 0 {
		t.Fatalf("initial parent extraHandles = %d, want 0", parent.extraHandles)
	}
	for i := 0; i < 100; i++ {
		result, err = ip.ParseIncremental(source, "container", result)
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		if result.Tree.extraHandles != 0 {
			t.Fatalf("iteration %d: parent extraHandles = %d, want 0", i, result.Tree.extraHandles)
		}
		inj := result.Injections[0]
		if inj.Tree == nil || inj.Tree.RootNode() == nil {
			t.Fatalf("iteration %d: nil child tree", i)
		}
		if inj.Tree.extraHandles != 0 {
			t.Fatalf("iteration %d: child extraHandles = %d, want 0", i, inj.Tree.extraHandles)
		}
		if got := inj.Tree.RootNode().Text(source); got != "1+2" {
			t.Fatalf("iteration %d: child text = %q, want %q", i, got, "1+2")
		}
	}
	if _, err := ip.Parse([]byte("[3+4]"), "container"); err != nil {
		t.Fatal(err)
	}
	if !parent.released {
		t.Fatalf("displaced parent still live after fresh parse: extraHandles = %d, want released", parent.extraHandles)
	}
	if !child.released {
		t.Fatalf("displaced child still live after fresh parse: extraHandles = %d, want released", child.extraHandles)
	}

	// Repeat through UTF-16.
	ip16 := a2InjectionParser(t, parentLang, childLang)
	units := utf16Units("[1+2]")
	result16, err := ip16.ParseUTF16(units, "container")
	if err != nil {
		t.Fatal(err)
	}
	parent16 := result16.Tree
	child16 := result16.Injections[0].Tree
	for i := 0; i < 100; i++ {
		result16, err = ip16.ParseIncrementalUTF16(units, "container", result16)
		if err != nil {
			t.Fatalf("utf16 iteration %d: %v", i, err)
		}
		if result16.Tree.extraHandles != 0 {
			t.Fatalf("utf16 iteration %d: parent extraHandles = %d, want 0", i, result16.Tree.extraHandles)
		}
		inj := result16.Injections[0]
		if inj.Tree == nil || inj.Tree.RootNode().Text(inj.Tree.Source()) != "1+2" {
			t.Fatalf("utf16 iteration %d: invalid child tree", i)
		}
		if inj.Tree.SourceEncoding() != InputEncodingUTF16 {
			t.Fatalf("utf16 iteration %d: child encoding = %v, want UTF16", i, inj.Tree.SourceEncoding())
		}
	}
	if _, err := ip16.ParseUTF16(utf16Units("[3+4]"), "container"); err != nil {
		t.Fatal(err)
	}
	if !parent16.released {
		t.Fatalf("utf16 displaced parent still live: extraHandles = %d, want released", parent16.extraHandles)
	}
	if !child16.released {
		t.Fatalf("utf16 displaced child still live: extraHandles = %d, want released", child16.extraHandles)
	}
}

func TestInjectionLanguageReplacementInvalidatesCaches(t *testing.T) {
	cont1 := buildContainerLanguage()
	arith1 := buildArithmeticLanguage()
	ip := a2InjectionParser(t, cont1, arith1)

	result1, err := ip.Parse([]byte("[1+2]"), "container")
	if err != nil {
		t.Fatal(err)
	}
	if result1.Injections[0].Tree.Language() != arith1 {
		t.Fatalf("initial child language = %p, want %p", result1.Injections[0].Tree.Language(), arith1)
	}

	// Re-registering identical pointers preserves caches and the query.
	ip.RegisterLanguage("container", cont1)
	ip.RegisterLanguage("arithmetic", arith1)
	resultSame, err := ip.Parse([]byte("[1+2]"), "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(resultSame.Injections) != 1 || resultSame.Injections[0].Tree == nil {
		t.Fatal("identical re-registration lost the injection query")
	}
	oldChild := resultSame.Injections[0].Tree

	// Replace the child language: the cached arithmetic parser and any
	// reusable child must not survive.
	childReplacement := buildContainerLanguage()
	resultSame.Tree.Edit(InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 3, StartPoint: Point{0, 2}, OldEndPoint: Point{0, 3}, NewEndPoint: Point{0, 3}})
	ip.RegisterLanguage("arithmetic", childReplacement)
	if resultSame.Tree.RootNode() == nil {
		t.Fatal("registration released the previous result tree")
	}
	resultIncr, err := ip.ParseIncremental([]byte("[112]"), "container", resultSame)
	if err != nil {
		t.Fatal(err)
	}
	if resultIncr.Injections[0].Tree == oldChild {
		t.Fatal("child from obsolete registration was reused")
	}
	if got := resultIncr.Injections[0].Tree.Language(); got != childReplacement {
		t.Fatalf("incremental child language = %p, want replacement %p", got, childReplacement)
	}
	resultFresh, err := ip.Parse([]byte("[1+2]"), "container")
	if err != nil {
		t.Fatal(err)
	}
	if got := resultFresh.Injections[0].Tree.Language(); got != childReplacement {
		t.Fatalf("fresh child language = %p, want replacement %p", got, childReplacement)
	}
	// The replacement (container) grammar cannot parse bare "1+2" as a
	// document, unlike the arithmetic grammar it replaced.
	if got := resultFresh.Injections[0].Tree.RootNode().Type(childReplacement); got != "ERROR" {
		t.Fatalf("fresh child root type = %q, want %q", got, "ERROR")
	}

	// Replace the parent language: its parser cache and compiled query
	// (bound to the old language) must be invalidated until the query is
	// explicitly registered again.
	cont2 := buildContainerLanguage()
	ip.RegisterLanguage("container", cont2)
	if resultFresh.Tree.RootNode() == nil {
		t.Fatal("parent registration released the previous result tree")
	}
	resultParent, err := ip.Parse([]byte("[1+2]"), "container")
	if err != nil {
		t.Fatal(err)
	}
	if got := resultParent.Tree.Language(); got != cont2 {
		t.Fatalf("parent language = %p, want replacement %p", got, cont2)
	}
	if len(resultParent.Injections) != 0 {
		t.Fatalf("obsolete parent query still active after replacement: %d injections, want 0", len(resultParent.Injections))
	}
	if err := ip.RegisterInjectionQuery("container", `(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`); err != nil {
		t.Fatal(err)
	}
	resultParent2, err := ip.Parse([]byte("[1+2]"), "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(resultParent2.Injections) != 1 || resultParent2.Injections[0].Tree.Language() != childReplacement {
		t.Fatalf("re-registered query injections = %+v, want one child with replacement language", resultParent2.Injections)
	}
}

func a2BadChildNoDFA() *Language {
	lang := buildArithmeticLanguage()
	lang.StandaloneFields().LexStates = nil
	return lang
}

func a2BadChildVersion() *Language {
	lang := buildArithmeticLanguage()
	lang.StandaloneFields().LanguageVersion = MinCompatibleLanguageVersion - 1
	return lang
}

func TestInjectionRegisteredChildErrorsPropagate(t *testing.T) {
	t.Run("fresh registered child errors", func(t *testing.T) {
		cases := []struct {
			name string
			lang *Language
			want string
		}{
			{"no DFA", a2BadChildNoDFA(), "no DFA"},
			{"incompatible version", a2BadChildVersion(), "incompatible"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				parentLang := buildContainerLanguage()
				ip := NewInjectionParser()
				ip.RegisterLanguage("container", parentLang)
				ip.RegisterLanguage("badlang", tc.lang)
				if err := ip.RegisterInjectionQuery("container", `(content) @injection.content (#set! injection.language "badlang") (#set! injection.include-children)`); err != nil {
					t.Fatal(err)
				}
				result, err := ip.Parse([]byte("[1+2]"), "container")
				if err == nil {
					t.Fatalf("Parse succeeded with result %+v, want registered-child error", result)
				}
				if result != nil {
					t.Fatalf("Parse result = %+v, want nil on error", result)
				}
				if !strings.Contains(err.Error(), "badlang") {
					t.Fatalf("error %q does not identify language %q", err, "badlang")
				}
				if !strings.Contains(err.Error(), "1-4") {
					t.Fatalf("error %q does not identify range 1-4", err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error %q does not contain %q", err, tc.want)
				}
				if ip.prevResult != nil {
					t.Fatal("prevResult retained after failed parse")
				}
				// The same parser recovers once a valid language is registered.
				ip.RegisterLanguage("badlang", buildArithmeticLanguage())
				recovered, err := ip.Parse([]byte("[1+2]"), "container")
				if err != nil {
					t.Fatalf("recovery parse: %v", err)
				}
				if len(recovered.Injections) != 1 || recovered.Injections[0].Tree == nil {
					t.Fatalf("recovery injections = %+v, want one parsed child", recovered.Injections)
				}
			})
		}
	})
	t.Run("incremental registered child error", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		good := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, good)
		oldResult, err := ip.Parse([]byte("[1+2]"), "container")
		if err != nil {
			t.Fatal(err)
		}
		oldResult.Tree.Edit(InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 3, StartPoint: Point{0, 2}, OldEndPoint: Point{0, 3}, NewEndPoint: Point{0, 3}})
		ip.RegisterLanguage("arithmetic", a2BadChildNoDFA())
		result, err := ip.ParseIncremental([]byte("[1+3]"), "container", oldResult)
		if err == nil {
			t.Fatalf("ParseIncremental succeeded with %+v, want registered-child error", result)
		}
		if !strings.Contains(err.Error(), "arithmetic") || !strings.Contains(err.Error(), "no DFA") {
			t.Fatalf("error %q does not identify language and cause", err)
		}
		if ip.prevResult != nil {
			t.Fatal("prevResult retained after failed incremental parse")
		}
	})
	t.Run("nested registered child error", func(t *testing.T) {
		outer := buildContainerLanguage()
		arith := buildArithmeticLanguage()
		bad := a2BadChildNoDFA()
		ip := NewInjectionParser()
		ip.RegisterLanguage("container", outer)
		ip.RegisterLanguage("arithmetic", arith)
		ip.RegisterLanguage("badlang", bad)
		if err := ip.RegisterInjectionQuery("container", `(content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children)`); err != nil {
			t.Fatal(err)
		}
		if err := ip.RegisterInjectionQuery("arithmetic", `(NUMBER) @injection.content (#set! injection.language "badlang")`); err != nil {
			t.Fatal(err)
		}
		result, err := ip.Parse([]byte("[1+2]"), "container")
		if err == nil {
			t.Fatalf("Parse succeeded with %+v, want nested registered-child error", result)
		}
		if !strings.Contains(err.Error(), "badlang") || !strings.Contains(err.Error(), "no DFA") {
			t.Fatalf("error %q does not identify nested language and cause", err)
		}
		if ip.prevResult != nil {
			t.Fatal("prevResult retained after failed nested parse")
		}
	})
	t.Run("unregistered child remains nil-tree detection", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		ip := NewInjectionParser()
		ip.RegisterLanguage("container", parentLang)
		if err := ip.RegisterInjectionQuery("container", `(content) @injection.content (#set! injection.language "unknown_lang") (#set! injection.include-children)`); err != nil {
			t.Fatal(err)
		}
		result, err := ip.Parse([]byte("[hello]"), "container")
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Injections) != 1 || result.Injections[0].Tree != nil {
			t.Fatalf("injections = %+v, want one nil-tree detection", result.Injections)
		}
	})
}

func TestInjectionUsesEffectiveCaptureRanges(t *testing.T) {
	parentLang := buildContainerLanguage()
	childLang := buildArithmeticLanguage()
	ip := NewInjectionParser()
	ip.RegisterLanguage("container", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)
	query := `((content) @injection.content @injection.language (#strip! @injection.language "^[^:]+:|:.+$") (#offset! @injection.content 0 14 0 0) (#set! injection.include-children))`
	if err := ip.RegisterInjectionQuery("container", query); err != nil {
		t.Fatal(err)
	}
	source := []byte("[zz:arithmetic:1+2]")
	result, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Injections) != 1 {
		t.Fatalf("injections = %d, want 1", len(result.Injections))
	}
	inj := result.Injections[0]
	if inj.Language != "arithmetic" {
		t.Fatalf("effective language hint = %q, want %q", inj.Language, "arithmetic")
	}
	if inj.Tree == nil {
		t.Fatal("injection tree is nil for effective hint")
	}
	if len(inj.Ranges) != 1 {
		t.Fatalf("ranges = %v, want 1 range", inj.Ranges)
	}
	wantRange := Range{StartByte: 15, EndByte: 18, StartPoint: Point{0, 15}, EndPoint: Point{0, 18}}
	if inj.Ranges[0] != wantRange {
		t.Fatalf("effective range = %+v, want %+v", inj.Ranges[0], wantRange)
	}
	if got := inj.Tree.RootNode().Text(source); got != "1+2" {
		t.Fatalf("child text = %q, want %q", got, "1+2")
	}
	if got := inj.Tree.RootNode().StartByte(); got != 15 {
		t.Fatalf("child root start = %d, want 15", got)
	}
	if inj.Node == nil || inj.Node.StartByte() != 1 || inj.Node.EndByte() != 18 {
		t.Fatalf("original content node range changed: %+v", inj.Node)
	}
}
