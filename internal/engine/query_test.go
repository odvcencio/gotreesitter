package engine

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// queryTestLanguage returns a language with symbols and fields suitable for
// testing the query engine. It models a simplified Go-like grammar.
//
// Symbol table:
//
//	0: ""            (unnamed, hidden - error/sentinel)
//	1: "identifier"  (named, visible)
//	2: "number"      (named, visible)
//	3: "true"        (named, visible)
//	4: "false"       (named, visible)
//	5: "function_declaration" (named, visible)
//	6: "call_expression"      (named, visible)
//	7: "program"     (named, visible)
//	8: "func"        (unnamed, visible - keyword)
//	9: "return"      (unnamed, visible - keyword)
//	10: "if"         (unnamed, visible - keyword)
//	11: "("          (unnamed, visible - punctuation)
//	12: ")"          (unnamed, visible - punctuation)
//	13: "parameter_list" (named, visible)
//	14: "block"      (named, visible)
//	15: "string"     (named, visible)
//
// Field table:
//
//	0: ""     (sentinel)
//	1: "name"
//	2: "body"
//	3: "function"
//	4: "arguments"
//	5: "parameters"
func queryTestLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName: "test_query",
		SymbolNames: []string{
			"",                     // 0
			"identifier",           // 1
			"number",               // 2
			"true",                 // 3
			"false",                // 4
			"function_declaration", // 5
			"call_expression",      // 6
			"program",              // 7
			"func",                 // 8
			"return",               // 9
			"if",                   // 10
			"(",                    // 11
			")",                    // 12
			"parameter_list",       // 13
			"block",                // 14
			"string",               // 15
		},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "", Visible: false, Named: false},                   // 0
			{SymbolName: "identifier", Visible: true, Named: true},           // 1
			{SymbolName: "number", Visible: true, Named: true},               // 2
			{SymbolName: "true", Visible: true, Named: true},                 // 3
			{SymbolName: "false", Visible: true, Named: true},                // 4
			{SymbolName: "function_declaration", Visible: true, Named: true}, // 5
			{SymbolName: "call_expression", Visible: true, Named: true},      // 6
			{SymbolName: "program", Visible: true, Named: true},              // 7
			{SymbolName: "func", Visible: true, Named: false},                // 8 - keyword
			{SymbolName: "return", Visible: true, Named: false},              // 9 - keyword
			{SymbolName: "if", Visible: true, Named: false},                  // 10 - keyword
			{SymbolName: "(", Visible: true, Named: false},                   // 11
			{SymbolName: ")", Visible: true, Named: false},                   // 12
			{SymbolName: "parameter_list", Visible: true, Named: true},       // 13
			{SymbolName: "block", Visible: true, Named: true},                // 14
			{SymbolName: "string", Visible: true, Named: true},               // 15
		},
		FieldNames: []string{
			"",           // 0
			"name",       // 1
			"body",       // 2
			"function",   // 3
			"arguments",  // 4
			"parameters", // 5
		},
		FieldCount: 5,
	})
}

func queryTestLanguageWithSupertypes() *Language {
	lang := queryTestLanguage()
	lang.StandaloneFields().SymbolNames = append(lang.symbolNames(), "declaration")
	lang.StandaloneFields().SymbolMetadata = append(lang.symbolMetadata(), SymbolMetadata{
		SymbolName: "declaration",
		Visible:    true,
		Named:      true,
		Supertype:  true,
	})
	lang.StandaloneFields().SupertypeSymbols = []Symbol{16}
	lang.StandaloneFields().SupertypeMapSlices = make([][2]uint16, 17)
	lang.supertypeMapSlices()[16] = [2]uint16{0, 1}
	lang.StandaloneFields().SupertypeMapEntries = []Symbol{5}
	return lang
}

func TestQueryBufferedSuccessorFieldAfterHiddenSibling(t *testing.T) {
	lang := queryTestLanguage()
	source := []byte("a 1")
	identifier := leaf(1, true, 0, 1)
	number := leaf(2, true, 2, 3)
	root := parent(14, true, []*Node{identifier, number}, []FieldID{1, 1})
	// The flattened children came from separate hidden wrappers. A field
	// step active at child zero cannot carry its state across that boundary.
	root.owner.synthetic.queryStops = []uint32{0}
	q, err := NewQuery(`(block (identifier) name: (number) @hit)`, lang)
	if err != nil {
		t.Fatal(err)
	}
	cursor := q.Exec(root, lang, source)
	match, ok := cursor.NextMatch()
	if !ok || len(match.Captures) != 1 || match.Captures[0].Node != number {
		t.Fatalf("cursor match = %+v, want @hit on the number", match)
	}
	var buffer queryExecBuffer
	matches := q.executeNodeIntoBuffer(root, lang, source, &buffer)
	if len(matches) != 1 || !slices.EqualFunc(matches[0].Captures, match.Captures, func(got, want QueryCapture) bool {
		return got.CaptureName == want.CaptureName && got.Node == want.Node
	}) {
		t.Fatalf("buffered matches = %+v, want the same match as the cursor", matches)
	}
}

// Helper to make leaf nodes quickly.
func leaf(sym Symbol, named bool, start, end uint32) *Node {
	return newTestLeafNode(sym, named, start, end,
		Point{Row: 0, Column: start}, Point{Row: 0, Column: end})
}

// Helper to make parent nodes quickly.
func parent(sym Symbol, named bool, children []*Node, fields []FieldID) *Node {
	return newTestParentNode(sym, named, children, fields, 0)
}

func requireStepCapture(t *testing.T, q *Query, step QueryStep, want string) {
	t.Helper()
	if len(step.captureIDs) == 0 {
		t.Fatal("captureIDs: expected at least one capture")
	}
	got := q.captures[step.captureIDs[0]]
	if got != want {
		t.Errorf("capture name: got %q, want %q", got, want)
	}
}

func requireStepHasCapture(t *testing.T, step QueryStep) {
	t.Helper()
	if len(step.captureIDs) == 0 {
		t.Fatal("captureIDs: expected at least one capture")
	}
}

func requireAltHasCapture(t *testing.T, alt alternativeSymbol) {
	t.Helper()
	if len(alt.captureIDs) == 0 {
		t.Fatal("captureIDs: expected at least one alternation branch capture")
	}
}

// --------------------------------------------------------------------------
// S-expression parser tests
// --------------------------------------------------------------------------

func TestParseSimpleNodeType(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @ident`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	if len(q.patterns[0].steps) != 1 {
		t.Fatalf("steps: got %d, want 1", len(q.patterns[0].steps))
	}
	step := q.patterns[0].steps[0]
	if step.symbol != Symbol(1) {
		t.Errorf("symbol: got %d, want 1", step.symbol)
	}
	if !step.isNamed {
		t.Error("isNamed: got false, want true")
	}
	requireStepCapture(t, q, step, "ident")
}

func TestParseWildcard(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`( _ ) @any`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	if step.symbol != 0 {
		t.Fatalf("symbol: got %d, want 0 for wildcard", step.symbol)
	}
	if !step.isNamed {
		t.Fatalf("isNamed: got false, want true for parenthesized named wildcard")
	}
	requireStepCapture(t, q, step, "any")
}

func TestParseNestedPattern(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(function_declaration name: (identifier) @func.name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 2 {
		t.Fatalf("steps: got %d, want 2", len(steps))
	}

	// Step 0: function_declaration at depth 0.
	if steps[0].symbol != Symbol(5) {
		t.Errorf("step[0] symbol: got %d, want 5", steps[0].symbol)
	}
	if steps[0].depth != 0 {
		t.Errorf("step[0] depth: got %d, want 0", steps[0].depth)
	}
	if len(steps[0].captureIDs) != 0 {
		t.Errorf("step[0] captureIDs: got %d, want 0", len(steps[0].captureIDs))
	}

	// Step 1: identifier at depth 1 with field "name".
	if steps[1].symbol != Symbol(1) {
		t.Errorf("step[1] symbol: got %d, want 1", steps[1].symbol)
	}
	if steps[1].depth != 1 {
		t.Errorf("step[1] depth: got %d, want 1", steps[1].depth)
	}
	if steps[1].field != FieldID(1) {
		t.Errorf("step[1] field: got %d, want 1 (name)", steps[1].field)
	}
	requireStepCapture(t, q, steps[1], "func.name")
}

func TestParseAlternation(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`[(true) (false)] @bool`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 1 {
		t.Fatalf("steps: got %d, want 1", len(steps))
	}
	step := steps[0]
	if len(step.alternatives) != 2 {
		t.Fatalf("alternatives: got %d, want 2", len(step.alternatives))
	}
	if step.alternatives[0].symbol != Symbol(3) {
		t.Errorf("alt[0] symbol: got %d, want 3 (true)", step.alternatives[0].symbol)
	}
	if step.alternatives[1].symbol != Symbol(4) {
		t.Errorf("alt[1] symbol: got %d, want 4 (false)", step.alternatives[1].symbol)
	}
	requireStepCapture(t, q, step, "bool")
}

func TestParseStringMatch(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`"func" @keyword`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	if step.textMatch != "func" {
		t.Errorf("textMatch: got %q, want %q", step.textMatch, "func")
	}
	requireStepCapture(t, q, step, "keyword")
}

func TestParseQuantifiers(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(program (identifier)? @maybe (number)* @nums (true)+ @truthy)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 4 {
		t.Fatalf("steps: got %d, want 4", len(steps))
	}
	if steps[1].quantifier != queryQuantifierZeroOrOne {
		t.Fatalf("step[1] quantifier: got %d, want %d", steps[1].quantifier, queryQuantifierZeroOrOne)
	}
	if steps[2].quantifier != queryQuantifierZeroOrMore {
		t.Fatalf("step[2] quantifier: got %d, want %d", steps[2].quantifier, queryQuantifierZeroOrMore)
	}
	if steps[3].quantifier != queryQuantifierOneOrMore {
		t.Fatalf("step[3] quantifier: got %d, want %d", steps[3].quantifier, queryQuantifierOneOrMore)
	}
}

func TestParseStringAlternation(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`["func" "return" "if"] @keyword`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	if len(step.alternatives) != 3 {
		t.Fatalf("alternatives: got %d, want 3", len(step.alternatives))
	}
	if step.alternatives[0].textMatch != "func" {
		t.Errorf("alt[0] textMatch: got %q, want %q", step.alternatives[0].textMatch, "func")
	}
	if step.alternatives[1].textMatch != "return" {
		t.Errorf("alt[1] textMatch: got %q, want %q", step.alternatives[1].textMatch, "return")
	}
	if step.alternatives[2].textMatch != "if" {
		t.Errorf("alt[2] textMatch: got %q, want %q", step.alternatives[2].textMatch, "if")
	}
}

func TestParseMixedAlternation(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`[(true) "func"] @mixed`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	step := q.patterns[0].steps[0]
	if len(step.alternatives) != 2 {
		t.Fatalf("alternatives: got %d, want 2", len(step.alternatives))
	}
	if step.alternatives[0].symbol != Symbol(3) {
		t.Errorf("alt[0] symbol: got %d, want 3", step.alternatives[0].symbol)
	}
	if step.alternatives[1].textMatch != "func" {
		t.Errorf("alt[1] textMatch: got %q, want %q", step.alternatives[1].textMatch, "func")
	}
}

func TestParseAlternationWildcard(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`[(true) ( _ )] @mixed`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	step := q.patterns[0].steps[0]
	if len(step.alternatives) != 2 {
		t.Fatalf("alternatives: got %d, want 2", len(step.alternatives))
	}
	if step.alternatives[0].symbol != Symbol(3) {
		t.Errorf("alt[0] symbol: got %d, want 3", step.alternatives[0].symbol)
	}
	if step.alternatives[1].symbol != 0 {
		t.Errorf("alt[1] symbol: got %d, want 0 (wildcard)", step.alternatives[1].symbol)
	}
}

func TestParseMultiplePatterns(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`
; Match identifiers
(identifier) @ident

; Match function declarations
(function_declaration
  name: (identifier) @func.name)

; Match keywords
["func" "return"] @keyword
`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 3 {
		t.Fatalf("PatternCount: got %d, want 3", q.PatternCount())
	}
}

func TestParseComments(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`
; This is a comment
(identifier) @ident
; Another comment
`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
}

func TestParseErrorUnknownNodeType(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(nonexistent_type) @x`, lang)
	if err == nil {
		t.Fatal("expected error for unknown node type")
	}
}

func TestParseErrorUnknownField(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(function_declaration nonexistent_field: (identifier))`, lang)
	if err == nil {
		t.Fatal("expected error for unknown field")
	}
}

func TestParseErrorUnterminatedString(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`"unterminated`, lang)
	if err == nil {
		t.Fatal("expected error for unterminated string")
	}
}

func TestReadStringDecodesTreeSitterEscapes(t *testing.T) {
	cases := map[string]string{
		`"\n"`:    "\n",
		`"\t\r"`:  "\t\r",
		`"a\\b"`:  "a\\b",
		`"q\"q"`:  "q\"q",
		`"\0"`:    "\x00",
		`"plain"`: "plain",
	}
	for input, want := range cases {
		p := &queryParser{input: input, q: &Query{}}
		got, err := p.readString()
		if err != nil {
			t.Fatalf("readString(%q): %v", input, err)
		}
		if got != want {
			t.Errorf("readString(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestQueryStringRejectsUnescapedNewline(t *testing.T) {
	lang := queryTestLanguage()
	if _, err := NewQuery("(identifier) @value (#eq? @value \"a\nb\")", lang); err == nil {
		t.Fatal("NewQuery accepted an unescaped newline in a string literal")
	}
}

func TestQueryEscapesSurviveCompilationAndExecution(t *testing.T) {
	lang := queryTestLanguage()
	cases := []struct {
		name   string
		source string
		query  string
	}{
		{name: "newline", source: "a\nb", query: `(identifier) @value (#eq? @value "a\nb")`},
		{name: "quote", source: `q"q`, query: `(identifier) @value (#eq? @value "q\"q")`},
		{name: "backslash", source: `a\b`, query: `(identifier) @value (#eq? @value "a\\b")`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := []byte(tc.source)
			identifier := leaf(Symbol(1), true, 0, uint32(len(source)))
			program := parent(Symbol(7), true, []*Node{identifier}, []FieldID{0})
			tree := NewTree(program, source, lang)
			query, err := NewQuery(tc.query, lang)
			if err != nil {
				t.Fatalf("NewQuery: %v", err)
			}
			matches := query.Execute(tree)
			if len(matches) != 1 || len(matches[0].Captures) != 1 {
				t.Fatalf("matches = %+v, want one capture", matches)
			}
			if got := matches[0].Captures[0].Text(source); got != tc.source {
				t.Fatalf("capture text = %q, want %q", got, tc.source)
			}
		})
	}
}

func TestParseErrorEmptyAlternation(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`[] @empty`, lang)
	if err == nil {
		t.Fatal("expected error for empty alternation")
	}
}

func TestParseErrorUnmatchedParen(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(identifier`, lang)
	if err == nil {
		t.Fatal("expected error for unmatched paren")
	}
}

func TestParsePatternWithCaptureInsideParen(t *testing.T) {
	// Capture can also appear inside the parens before closing:
	// (identifier @ident)
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier @ident)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	requireStepCapture(t, q, step, "ident")
}

func TestParsePredicateEq(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#eq? @name "main")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateEq {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateEq)
	}
	if pred.leftCapture != "name" {
		t.Fatalf("left capture: got %q, want %q", pred.leftCapture, "name")
	}
	if pred.literal != "main" {
		t.Fatalf("literal: got %q, want %q", pred.literal, "main")
	}
}

func TestParsePredicateMatch(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#match? @name "^ma")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateMatch {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateMatch)
	}
	if pred.regex == nil {
		t.Fatal("expected compiled regex")
	}
}

func TestParsePredicateNotEq(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#not-eq? @name "main")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateNotEq {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateNotEq)
	}
	if pred.leftCapture != "name" {
		t.Fatalf("left capture: got %q, want %q", pred.leftCapture, "name")
	}
	if pred.literal != "main" {
		t.Fatalf("literal: got %q, want %q", pred.literal, "main")
	}
}

func TestParsePredicateAnyOf(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#any-of? @name "main" "root")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateAnyOf {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateAnyOf)
	}
	if pred.leftCapture != "name" {
		t.Fatalf("left capture: got %q, want %q", pred.leftCapture, "name")
	}
	if len(pred.values) != 2 || pred.values[0] != "main" || pred.values[1] != "root" {
		t.Fatalf("values: got %#v, want [main root]", pred.values)
	}
}

// TestParsePredicateUnknownCapture verifies that a predicate naming a
// capture the pattern never binds fails to compile, matching upstream's
// TSQueryErrorCapture, instead of silently compiling into a predicate that
// can never be satisfied.
func TestParsePredicateUnknownCapture(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(identifier) @name (#eq? @missing "main")`, lang)
	if err == nil {
		t.Fatal("expected a compile error for a predicate referencing an undefined capture")
	}
}

func TestQuantifiedChildPredicateAllowsMissingCaptureWhenSkipped(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(function_declaration
  (parameter_list
    (identifier) @constant
    (#any-of? @constant "X"))*
  (block) @body)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	tree := buildSimpleTree(lang)
	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	got := make([]string, 0, len(matches[0].Captures))
	for _, capture := range matches[0].Captures {
		got = append(got, capture.CaptureName+":"+capture.Node.Text(tree.Source()))
	}
	want := []string{"body:42"}
	if !slices.Equal(got, want) {
		t.Fatalf("captures: got %v, want %v", got, want)
	}
}

func TestParsePredicateInvalidRegex(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(identifier) @name (#match? @name "[")`, lang)
	if err == nil {
		t.Fatal("expected error for invalid regex")
	}
}

func TestParsePredicateAnyOfRejectsCaptureArg(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(identifier) @a (identifier) @b (#any-of? @a @b)`, lang)
	if err == nil {
		t.Fatal("expected error for capture argument in #any-of?")
	}
}

func TestParsePredicateNotMatch(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#not-match? @name "^z")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	if q.patterns[0].predicates[0].kind != predicateNotMatch {
		t.Fatalf("predicate kind: got %d, want %d", q.patterns[0].predicates[0].kind, predicateNotMatch)
	}
}

func TestParsePredicateNotAnyOf(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#not-any-of? @name "foo" "bar")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	if q.patterns[0].predicates[0].kind != predicateNotAnyOf {
		t.Fatalf("predicate kind: got %d, want %d", q.patterns[0].predicates[0].kind, predicateNotAnyOf)
	}
}

func TestParsePredicateLuaMatch(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#lua-match? @name "^[%l]+$")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	if q.patterns[0].predicates[0].kind != predicateLuaMatch {
		t.Fatalf("predicate kind: got %d, want %d", q.patterns[0].predicates[0].kind, predicateLuaMatch)
	}
}

func TestParsePredicateAncestorPredicates(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#has-ancestor? @name function_declaration)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	if q.patterns[0].predicates[0].kind != predicateHasAncestor {
		t.Fatalf("predicate kind: got %d, want %d", q.patterns[0].predicates[0].kind, predicateHasAncestor)
	}
}

func TestParsePredicateHasParent(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#has-parent? @name function_declaration)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	if q.patterns[0].predicates[0].kind != predicateHasParent {
		t.Fatalf("predicate kind: got %d, want %d", q.patterns[0].predicates[0].kind, predicateHasParent)
	}
}

func TestParsePredicateUnsupportedErrors(t *testing.T) {
	lang := queryTestLanguage()
	if _, err := NewQuery(`(identifier) @name (#does-not-exist? @name)`, lang); err == nil {
		t.Fatal("expected error for unsupported predicate")
	}
	// A group that starts with a predicate may hold only predicates in
	// this engine, even though C accepts a following node pattern; the
	// message must say so rather than ask for a predicate.
	_, err := NewQuery(`((#is? local) (number) @a)`, lang)
	if err == nil || !strings.Contains(err.Error(), "a group that starts with a predicate may hold only predicates") {
		t.Fatalf("((#is? local) (number) @a): err = %v, want group-starts-with-predicate message", err)
	}
}

// TestNewQueryAcceptsBarePredicateOnlyPattern covers Finding 12: pinned C
// accepts a top-level pattern holding only a predicate (the predicate
// branch returns from ts_query__parse_pattern with no step emitted,
// C/query.c:2537-2540; the grouped form recurses the same way,
// C/query.c:2491-2529), as does internal/query. #is? is used because it
// is a supported no-capture engine predicate; unknown predicate names
// stay rejected everywhere (TestParsePredicateUnsupportedErrors).
func TestNewQueryAcceptsBarePredicateOnlyPattern(t *testing.T) {
	lang := queryTestLanguage()
	for _, source := range []string{`(#is? local)`, `((#is? local))`} {
		q, err := NewQuery(source, lang)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", source, err)
		}
		if q.PatternCount() != 1 {
			t.Fatalf("NewQuery(%q) PatternCount: got %d, want 1", source, q.PatternCount())
		}
		if len(q.patterns[0].steps) != 0 {
			t.Fatalf("NewQuery(%q) steps: got %d, want 0", source, len(q.patterns[0].steps))
		}
		if len(q.patterns[0].predicates) != 1 || q.patterns[0].predicates[0].kind != predicateIs {
			t.Fatalf("NewQuery(%q) predicates: got %+v, want one predicateIs", source, q.patterns[0].predicates)
		}
	}
	// Consecutive bare predicates each start their own zero-step
	// pattern, as in C's ts_query_new loop (C/query.c:3061-3075);
	// the grouped form does the same.
	for _, source := range []string{
		`(#is? local) (#is? local)`,
		`(#is? local) (#is-not? local)`,
		`((#is? local)) ((#is? local))`,
	} {
		q, err := NewQuery(source, lang)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", source, err)
		}
		if q.PatternCount() != 2 {
			t.Fatalf("NewQuery(%q) PatternCount: got %d, want 2", source, q.PatternCount())
		}
		for i := range q.patterns {
			if len(q.patterns[i].steps) != 0 || len(q.patterns[i].predicates) != 1 {
				t.Fatalf("NewQuery(%q) patterns[%d]: steps=%d predicates=%d, want 0 steps and 1 predicate",
					source, i, len(q.patterns[i].steps), len(q.patterns[i].predicates))
			}
		}
	}

	// Executing two predicate-only patterns on a small JSON tree gives
	// twice the matches of the single-predicate query (the review
	// measured 42 against 21 on this source).
	blob, err := os.ReadFile("../../grammars/grammar_blobs/json.bin")
	if err != nil {
		t.Fatal(err)
	}
	jsonLang, err := LoadLanguage(blob)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := NewParser(jsonLang).Parse([]byte(`[1, "x", {"a": 2}]`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	countMatches := func(source string) int {
		q, err := NewQuery(source, jsonLang)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", source, err)
		}
		cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())
		count := 0
		for {
			if _, ok := cursor.NextMatch(); !ok {
				break
			}
			count++
		}
		return count
	}
	single := countMatches(`(#is? local)`)
	if single == 0 {
		t.Fatal("single predicate-only query produced no matches")
	}
	for _, source := range []string{`(#is? local) (#is? local)`, `(#is? local) (#is-not? local)`, `((#is? local)) ((#is? local))`} {
		if got := countMatches(source); got != 2*single {
			t.Errorf("matches for %q: got %d, want %d (2x single %d)", source, got, 2*single, single)
		}
	}

	// Regression guard: an ungrouped (or grouped) predicate after a
	// pattern WITH steps still attaches to that pattern.
	for _, source := range []string{`(identifier) @a (#eq? @a "x")`, `((identifier) @a (#eq? @a "x"))`} {
		q, err := NewQuery(source, lang)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", source, err)
		}
		if q.PatternCount() != 1 || len(q.patterns[0].predicates) != 1 || q.patterns[0].predicates[0].kind != predicateEq {
			t.Fatalf("NewQuery(%q): patterns=%d predicates=%+v, want 1 pattern with the predicate attached",
				source, q.PatternCount(), q.patterns[0].predicates)
		}
	}

	// Pinned divergence from C: C gives 3 patterns for this query
	// (every top-level item is its own pattern), but here the older
	// attach rule gives 2, because the ungrouped trailing predicate
	// attaches to the preceding pattern when that pattern has steps.
	q, err := NewQuery(`(#is? local) (number) @a (#eq? @a "1")`, lang)
	if err != nil {
		t.Fatalf("NewQuery pin: %v", err)
	}
	if q.PatternCount() != 2 {
		t.Fatalf("pin: PatternCount: got %d, want 2 (C gives 3; trailing predicate attaches to the (number) pattern)", q.PatternCount())
	}

	// A quantifier or capture suffix would have no step to attach to.
	for _, source := range []string{`((#is? local)) @c`, `((#is? local))+`, `(#is? local)?`} {
		if _, err := NewQuery(source, lang); err == nil {
			t.Errorf("NewQuery(%q): expected error for suffix on predicate-only pattern", source)
		}
	}
}

func TestParseParenthesizedStringPattern(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`("(") @punctuation.bracket`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	if step.textMatch != "(" {
		t.Fatalf("textMatch: got %q, want %q", step.textMatch, "(")
	}
}

func TestParseGroupWrapperWithDirectivePredicate(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`((identifier) @name (#set! "priority" 100))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	if q.patterns[0].predicates[0].kind != predicateSet {
		t.Fatalf("predicate kind: got %d, want %d", q.patterns[0].predicates[0].kind, predicateSet)
	}
}

func TestParseTopLevelFieldShorthand(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`name: (identifier) @name`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 2 {
		t.Fatalf("steps: got %d, want 2", len(steps))
	}
	if steps[1].field != FieldID(1) {
		t.Fatalf("field: got %d, want 1", steps[1].field)
	}
}

func TestParseFieldWildcardShorthand(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(call_expression function: _ @fn)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 2 {
		t.Fatalf("steps: got %d, want 2", len(steps))
	}
	if steps[1].symbol != 0 {
		t.Fatalf("symbol: got %d, want wildcard 0", steps[1].symbol)
	}
	requireStepHasCapture(t, steps[1])
}

func TestParseAlternationBranchCaptures(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`[(identifier) @name (number) @name]`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	if len(step.alternatives) != 2 {
		t.Fatalf("alternatives: got %d, want 2", len(step.alternatives))
	}
	requireAltHasCapture(t, step.alternatives[0])
	requireAltHasCapture(t, step.alternatives[1])
}

func TestParseAlternationComplexBranchPreserved(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`[(function_declaration name: (identifier) @fname) (number) @num]`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	if len(step.alternatives) != 2 {
		t.Fatalf("alternatives: got %d, want 2", len(step.alternatives))
	}
	if len(step.alternatives[0].steps) == 0 {
		t.Fatal("expected first alternation branch to preserve nested steps")
	}
	if len(step.alternatives[0].steps) != 2 {
		t.Fatalf("branch steps: got %d, want 2", len(step.alternatives[0].steps))
	}
	requireAltHasCapture(t, step.alternatives[1])
}

func TestParseAlternationFieldShorthandPreserved(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(function_declaration [name: (_) @x body: (_) @x])`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 2 {
		t.Fatalf("steps: got %d, want 2", len(steps))
	}
	step := steps[1]
	if len(step.alternatives) != 2 {
		t.Fatalf("alternatives: got %d, want 2", len(step.alternatives))
	}
	if step.alternatives[0].field == 0 {
		t.Fatal("first alternation branch lost field constraint")
	}
	if step.alternatives[1].field == 0 {
		t.Fatal("second alternation branch lost field constraint")
	}
}

func TestParseErrorPseudoNodeAllowed(t *testing.T) {
	lang := queryTestLanguage()
	if _, err := NewQuery(`(ERROR) @error`, lang); err != nil {
		t.Fatalf("parse error: %v", err)
	}
}

func TestParseUnknownIdentifierErrors(t *testing.T) {
	lang := queryTestLanguage()
	if _, err := NewQuery(`(m) @keyword`, lang); err == nil {
		t.Fatal("expected parse error for unknown node type")
	}
}

func TestParseTopLevelAnchorErrors(t *testing.T) {
	lang := queryTestLanguage()
	if _, err := NewQuery(`. (identifier) @id`, lang); err == nil {
		t.Fatal("expected parse error for top-level anchor")
	}
}

func TestParseFieldFallbackParentPrefixedName(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "test_field_fallback",
		SymbolNames: []string{
			"",
			"option",
		},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "", Visible: false, Named: false},
			{SymbolName: "option", Visible: true, Named: true},
		},
		FieldNames: []string{
			"",
			"option_key",
		},
		FieldCount: 1,
	})

	q, err := NewQuery(`(option (_ key: _ @k))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 3 {
		t.Fatalf("steps: got %d, want 3", len(steps))
	}
	if steps[2].field != FieldID(1) {
		t.Fatalf("field: got %d, want %d", steps[2].field, FieldID(1))
	}
}

func TestParseNestedWithMultipleChildren(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(function_declaration
  name: (identifier) @func.name
  parameters: (parameter_list) @func.params
  body: (block) @func.body)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	// Should have 4 steps: function_declaration + 3 children.
	if len(steps) != 4 {
		t.Fatalf("steps: got %d, want 4", len(steps))
	}
	// Verify fields.
	if steps[1].field != FieldID(1) { // name
		t.Errorf("step[1] field: got %d, want 1", steps[1].field)
	}
	if steps[2].field != FieldID(5) { // parameters
		t.Errorf("step[2] field: got %d, want 5", steps[2].field)
	}
	if steps[3].field != FieldID(2) { // body
		t.Errorf("step[3] field: got %d, want 2", steps[3].field)
	}
}

func TestParseAnchorBeforeFirstChild(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(program . (identifier) @first)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	steps := q.patterns[0].steps
	if len(steps) != 2 {
		t.Fatalf("steps: got %d, want 2", len(steps))
	}
	if !steps[1].anchorBefore {
		t.Fatal("expected anchorBefore on first child step")
	}
}

func TestParseAnchorAfterChild(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(program (number) @num .)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	steps := q.patterns[0].steps
	if len(steps) != 2 {
		t.Fatalf("steps: got %d, want 2", len(steps))
	}
	if !steps[1].anchorAfter {
		t.Fatal("expected anchorAfter on child step")
	}
}

func TestParseAnchorBetweenChildren(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(program (identifier) @a . (number) @b)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	steps := q.patterns[0].steps
	if len(steps) != 3 {
		t.Fatalf("steps: got %d, want 3", len(steps))
	}
	if !steps[2].anchorBefore {
		t.Fatal("expected anchorBefore on second sibling")
	}
	if steps[1].anchorAfter {
		t.Fatal("did not expect anchorAfter on first sibling for between-child anchor")
	}
}

func TestParseFieldNegationConstraint(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(function_declaration !parameters name: (identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	steps := q.patterns[0].steps
	if len(steps) != 2 {
		t.Fatalf("steps: got %d, want 2", len(steps))
	}
	if len(steps[0].absentFields) != 1 {
		t.Fatalf("absentFields: got %d, want 1", len(steps[0].absentFields))
	}
	if steps[0].absentFields[0] != FieldID(5) {
		t.Fatalf("absentFields[0]: got %d, want 5 (parameters)", steps[0].absentFields[0])
	}
}

func TestParseFieldNegationUnknownFieldErrors(t *testing.T) {
	lang := queryTestLanguage()
	if _, err := NewQuery(`(function_declaration !does_not_exist)`, lang); err == nil {
		t.Fatal("expected parse error for unknown negated field")
	}
}

func TestParseCaptureOutsideParen(t *testing.T) {
	// Capture after closing paren: (identifier) @name
	lang := queryTestLanguage()
	q, err := NewQuery(`(function_declaration) @func`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	step := q.patterns[0].steps[0]
	requireStepCapture(t, q, step, "func")
}

func TestParseMultipleCapturesOnSingleStep(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @symbol @spell`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	step := q.patterns[0].steps[0]
	if len(step.captureIDs) != 2 {
		t.Fatalf("captureIDs: got %d, want 2", len(step.captureIDs))
	}
	if q.captures[step.captureIDs[0]] != "symbol" {
		t.Fatalf("capture[0]: got %q, want %q", q.captures[step.captureIDs[0]], "symbol")
	}
	if q.captures[step.captureIDs[1]] != "spell" {
		t.Fatalf("capture[1]: got %q, want %q", q.captures[step.captureIDs[1]], "spell")
	}
}

func TestCaptureNames(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`
(identifier) @ident
(number) @number
(true) @bool
`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	names := q.CaptureNames()
	if len(names) != 3 {
		t.Fatalf("CaptureNames: got %d, want 3", len(names))
	}
	expected := []string{"ident", "number", "bool"}
	for i, name := range expected {
		if names[i] != name {
			t.Errorf("CaptureNames[%d]: got %q, want %q", i, names[i], name)
		}
	}
}

func TestProbeCaptureNamesCallerMutationDoesNotAffectQuery(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @ident`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	names := q.CaptureNames()
	if len(names) != 1 || names[0] != "ident" {
		t.Fatalf("CaptureNames: got %v, want [ident]", names)
	}

	names[0] = "corrupted"

	if got := q.CaptureNames(); len(got) != 1 || got[0] != "ident" {
		t.Errorf("CaptureNames after caller mutation: got %q want %q", got[0], "ident")
	}
	if got, ok := q.CaptureNameForID(0); !ok || got != "ident" {
		t.Errorf("CaptureNameForID(0) after caller mutation: got %q want %q", got, "ident")
	}

	tree := buildSimpleTree(lang)
	matches := q.Execute(tree)
	found := false
	for _, m := range matches {
		for _, c := range m.Captures {
			if c.CaptureName == "ident" {
				found = true
			}
			if c.CaptureName == "corrupted" {
				t.Errorf("query execution returned corrupted capture name")
			}
		}
	}
	if !found {
		t.Errorf("expected match with capture name %q", "ident")
	}
}

func TestCaptureDeduplicated(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`
(identifier) @name
(number) @name
`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	names := q.CaptureNames()
	// "name" appears twice in patterns but should be stored once.
	if len(names) != 1 {
		t.Fatalf("CaptureNames: got %d, want 1 (deduplication)", len(names))
	}
	if names[0] != "name" {
		t.Errorf("CaptureNames[0]: got %q, want %q", names[0], "name")
	}
}

func TestQueryMetadataAccessors(t *testing.T) {
	lang := queryTestLanguage()
	src := `(identifier) @id
(#eq? @id "main")
`
	q, err := NewQuery(src, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if got, want := q.CaptureCount(), uint32(1); got != want {
		t.Fatalf("CaptureCount: got %d want %d", got, want)
	}
	if name, ok := q.CaptureNameForID(0); !ok || name != "id" {
		t.Fatalf("CaptureNameForID(0): got (%q,%v), want (%q,true)", name, ok, "id")
	}
	if _, ok := q.CaptureNameForID(99); ok {
		t.Fatal("CaptureNameForID(99): ok=true, want false")
	}

	if got, want := q.StringCount(), uint32(1); got != want {
		t.Fatalf("StringCount: got %d want %d", got, want)
	}
	if s, ok := q.StringValueForID(0); !ok || s != "main" {
		t.Fatalf("StringValueForID(0): got (%q,%v), want (%q,true)", s, ok, "main")
	}
	if _, ok := q.StringValueForID(99); ok {
		t.Fatal("StringValueForID(99): ok=true, want false")
	}

	start, ok := q.StartByteForPattern(0)
	if !ok {
		t.Fatal("StartByteForPattern(0): ok=false")
	}
	end, ok := q.EndByteForPattern(0)
	if !ok {
		t.Fatal("EndByteForPattern(0): ok=false")
	}
	if end <= start {
		t.Fatalf("pattern byte range invalid: start=%d end=%d", start, end)
	}
	preds, ok := q.PredicatesForPattern(0)
	if !ok {
		t.Fatal("PredicatesForPattern(0): ok=false")
	}
	if len(preds) != 1 {
		t.Fatalf("PredicatesForPattern len: got %d want 1", len(preds))
	}
}

func TestQueryPatternMetadata(t *testing.T) {
	lang := queryTestLanguage()

	q, err := NewQuery(`(identifier) @id`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if !q.IsPatternRooted(0) {
		t.Fatal("IsPatternRooted(0) = false, want true")
	}
	if q.IsPatternNonLocal(0) {
		t.Fatal("IsPatternNonLocal(0) = true, want false")
	}
	if !q.StepIsDefinite(0, 0) {
		t.Fatal("StepIsDefinite(0,0) = false, want true")
	}
	if !q.IsPatternGuaranteedAtStep(0, 0) {
		t.Fatal("IsPatternGuaranteedAtStep(0,0) = false, want true")
	}

	wild, err := NewQuery(`(_) @any`, lang)
	if err != nil {
		t.Fatalf("wildcard parse error: %v", err)
	}
	if wild.StepIsDefinite(0, 0) {
		t.Fatal("wildcard StepIsDefinite(0,0) = true, want false")
	}
	if wild.IsPatternGuaranteedAtStep(0, 0) {
		t.Fatal("wildcard IsPatternGuaranteedAtStep(0,0) = true, want false")
	}
}

// --------------------------------------------------------------------------
// Matching engine tests
// --------------------------------------------------------------------------

// buildSimpleTree builds a tree representing: `func main() { 42 }`
//
//	program (7)
//	  function_declaration (5) [name: identifier(1), parameters: parameter_list(13), body: block(14)]
//	    "func" (8, anonymous)
//	    identifier (1, named) "main"
//	    parameter_list (13, named) "()"
//	      "(" (11, anonymous)
//	      ")" (12, anonymous)
//	    block (14, named)
//	      number (2, named) "42"
func buildSimpleTree(lang *Language) *Tree {
	source := []byte("func main() { 42 }")

	funcKw := leaf(Symbol(8), false, 0, 4)    // "func"
	ident := leaf(Symbol(1), true, 5, 9)      // "main"
	lparen := leaf(Symbol(11), false, 9, 10)  // "("
	rparen := leaf(Symbol(12), false, 10, 11) // ")"
	paramList := parent(Symbol(13), true,
		[]*Node{lparen, rparen},
		[]FieldID{0, 0})
	num := leaf(Symbol(2), true, 14, 16) // "42"
	block := parent(Symbol(14), true,
		[]*Node{num},
		[]FieldID{0})
	funcDecl := parent(Symbol(5), true,
		[]*Node{funcKw, ident, paramList, block},
		[]FieldID{0, FieldID(1), FieldID(5), FieldID(2)}) // fields: _, name, parameters, body
	program := parent(Symbol(7), true,
		[]*Node{funcDecl},
		[]FieldID{0})

	return NewTree(program, source, lang)
}

func TestMatchSimpleNodeType(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(identifier) @ident`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	m := matches[0]
	if m.PatternIndex != 0 {
		t.Errorf("PatternIndex: got %d, want 0", m.PatternIndex)
	}
	if len(m.Captures) != 1 {
		t.Fatalf("Captures: got %d, want 1", len(m.Captures))
	}
	if m.Captures[0].CaptureName != "ident" {
		t.Errorf("Capture name: got %q, want %q", m.Captures[0].CaptureName, "ident")
	}
	if m.Captures[0].Node.Text(tree.Source()) != "main" {
		t.Errorf("Capture text: got %q, want %q", m.Captures[0].Node.Text(tree.Source()), "main")
	}
}

func TestMatchAlternationFieldShorthandRespectsField(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration [name: (_) @x body: (_) @x])`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 2 {
		t.Fatalf("matches: got %d, want 2", len(matches))
	}

	got := map[string]bool{}
	for _, m := range matches {
		if len(m.Captures) != 1 {
			t.Fatalf("captures per match: got %d, want 1", len(m.Captures))
		}
		c := m.Captures[0]
		got[c.Node.Text(tree.Source())] = true
	}

	if !got["main"] {
		t.Fatalf("missing name capture 'main'; captures=%v", matches[0].Captures)
	}
	if !got["42"] {
		t.Fatalf("missing body capture '42'; captures=%v", matches[0].Captures)
	}
}

func TestMatchRootAlternationFieldShorthandRespectsParentField(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`[name: (_) body: (_)] @x`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 2 {
		t.Fatalf("matches: got %d, want 2", len(matches))
	}

	got := map[string]bool{}
	for _, m := range matches {
		if len(m.Captures) != 1 {
			t.Fatalf("captures per match: got %d, want 1", len(m.Captures))
		}
		got[m.Captures[0].Node.Text(tree.Source())] = true
	}

	if !got["main"] {
		t.Fatalf("missing field capture 'main'; matches=%v", matches)
	}
	if !got["42"] {
		t.Fatalf("missing field capture '42'; matches=%v", matches)
	}
}

func TestMatchMultipleCapturesOnSingleNode(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(identifier) @symbol @spell`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 2 {
		t.Fatalf("captures: got %d, want 2", len(matches[0].Captures))
	}
	if matches[0].Captures[0].CaptureName != "symbol" {
		t.Fatalf("capture[0] name: got %q, want %q", matches[0].Captures[0].CaptureName, "symbol")
	}
	if matches[0].Captures[1].CaptureName != "spell" {
		t.Fatalf("capture[1] name: got %q, want %q", matches[0].Captures[1].CaptureName, "spell")
	}
	if matches[0].Captures[0].Node != matches[0].Captures[1].Node {
		t.Fatal("captures should point to the same node")
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "main" {
		t.Fatalf("capture node text: got %q, want %q", got, "main")
	}
}

func TestMatchNumber(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(number) @num`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if matches[0].Captures[0].Node.Text(tree.Source()) != "42" {
		t.Errorf("Capture text: got %q, want %q", matches[0].Captures[0].Node.Text(tree.Source()), "42")
	}
}

func TestMatchPredicate(t *testing.T) {
	tests := []struct {
		name            string
		supertypes      bool // build the language with supertype declarations
		query           string
		wantMatches     int
		wantCaptureText string // checked on the first capture when non-empty
	}{
		{name: "Eq", query: `(identifier) @name (#eq? @name "main")`, wantMatches: 1, wantCaptureText: "main"},
		{name: "EqNoMatch", query: `(identifier) @name (#eq? @name "other")`, wantMatches: 0},
		{name: "Match", query: `(identifier) @name (#match? @name "^ma")`, wantMatches: 1},
		{name: "NotEq", query: `(identifier) @name (#not-eq? @name "other")`, wantMatches: 1, wantCaptureText: "main"},
		{name: "NotEqNoMatch", query: `(identifier) @name (#not-eq? @name "main")`, wantMatches: 0},
		{name: "AnyOf", query: `(identifier) @name (#any-of? @name "root" "main" "entry")`, wantMatches: 1, wantCaptureText: "main"},
		{name: "AnyOfNoMatch", query: `(identifier) @name (#any-of? @name "root" "entry")`, wantMatches: 0},
		{name: "NotMatch", query: `(identifier) @name (#not-match? @name "^zz")`, wantMatches: 1},
		{name: "NotAnyOf", query: `(identifier) @name (#not-any-of? @name "root" "entry")`, wantMatches: 1},
		{name: "LuaMatch", query: `(identifier) @name (#lua-match? @name "^[%l]+$")`, wantMatches: 1},
		{name: "NotLuaMatch", query: `(identifier) @name (#not-lua-match? @name "^%d")`, wantMatches: 1},
		{name: "NotLuaMatchNoMatch", query: `(identifier) @name (#not-lua-match? @name "^[%l]+$")`, wantMatches: 0},
		{name: "Contains", query: `(identifier) @name (#contains? @name "ai")`, wantMatches: 1},
		{name: "ContainsTakesPlainText", query: `(identifier) @name (#contains? @name "m.in")`, wantMatches: 0},
		{name: "NotContains", query: `(identifier) @name (#not-contains? @name "m.in")`, wantMatches: 1},
		{name: "NotContainsNoMatch", query: `(identifier) @name (#not-contains? @name "ai")`, wantMatches: 0},
		{name: "HasAncestor", query: `(identifier) @name (#has-ancestor? @name function_declaration)`, wantMatches: 1},
		{name: "HasAncestorViaSupertype", supertypes: true, query: `(identifier) @name (#has-ancestor? @name declaration)`, wantMatches: 1},
		{name: "NotHasAncestor", query: `(identifier) @name (#not-has-ancestor? @name function_declaration)`, wantMatches: 0},
		{name: "HasParent", query: `(identifier) @name (#has-parent? @name function_declaration)`, wantMatches: 1},
		{name: "HasParentDoesNotMatchAncestor", query: `(identifier) @name (#has-parent? @name program)`, wantMatches: 0},
		{name: "NotHasParent", query: `(identifier) @name (#not-has-parent? @name parameter_list)`, wantMatches: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lang := queryTestLanguage()
			if tt.supertypes {
				lang = queryTestLanguageWithSupertypes()
			}
			tree := buildSimpleTree(lang)

			q, err := NewQuery(tt.query, lang)
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}

			matches := q.Execute(tree)
			if len(matches) != tt.wantMatches {
				t.Fatalf("matches: got %d, want %d", len(matches), tt.wantMatches)
			}
			if tt.wantCaptureText != "" {
				if got := matches[0].Captures[0].Node.Text(tree.Source()); got != tt.wantCaptureText {
					t.Fatalf("capture text: got %q, want %q", got, tt.wantCaptureText)
				}
			}
		})
	}
}

// (#set! @capture key value) belongs to one capture, so it is no property of the
// match and no priority of the pattern.
func TestSetDirectiveOfOneCapture(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`((identifier) @name (#set! kind "a") (#set! @name kind "b") (#set! @name priority 200) (#set! @name url @name))`, lang)
	if err != nil {
		t.Fatal(err)
	}
	matches := q.Execute(buildSimpleTree(lang))
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if got := matches[0].SetValues(q, "kind"); len(got) != 1 || got[0] != "a" {
		t.Errorf("SetValues(kind) = %q, want a", got)
	}
	if got := matches[0].SetValues(q, "url"); got != nil {
		t.Errorf("SetValues(url) = %q, want none", got)
	}
	if got := highlightPatternPriorities(q); got != nil {
		t.Errorf("priorities = %v, want none", got)
	}
	for _, bad := range []string{`(#set! @name)`, `(#set! @name @name "b")`} {
		if _, err := NewQuery(`((identifier) @name `+bad+`)`, lang); err == nil {
			t.Errorf("%s compiles", bad)
		}
	}
}

func TestMatchPredicateIsAndIsNot(t *testing.T) {
	// #is?/#is-not? are property predicates: upstream tree-sitter treats
	// them as inert metadata for the host application (e.g. locals.scm
	// tracking) and they never filter the match set. See D8 parity fix.
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q1, err := NewQuery(`(identifier) @variable.parameter (#is? @variable.parameter parameter)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if got := len(q1.Execute(tree)); got != 1 {
		t.Fatalf("matches (#is?): got %d, want 1", got)
	}

	q2, err := NewQuery(`(identifier) @variable.parameter (#is-not? local)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if got := len(q2.Execute(tree)); got != 1 {
		t.Fatalf("matches (#is-not?): got %d, want 1 (is-not? must not filter matches)", got)
	}
}

func TestMatchFieldConstrained(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration name: (identifier) @func.name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	m := matches[0]
	if len(m.Captures) != 1 {
		t.Fatalf("Captures: got %d, want 1", len(m.Captures))
	}
	if m.Captures[0].CaptureName != "func.name" {
		t.Errorf("Capture name: got %q, want %q", m.Captures[0].CaptureName, "func.name")
	}
	if m.Captures[0].Node.Text(tree.Source()) != "main" {
		t.Errorf("Capture text: got %q, want %q", m.Captures[0].Node.Text(tree.Source()), "main")
	}
}

func TestMatchStringLiteral(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`"func" @keyword`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	cap := matches[0].Captures[0]
	if cap.CaptureName != "keyword" {
		t.Errorf("Capture name: got %q, want %q", cap.CaptureName, "keyword")
	}
	if cap.Node.Text(tree.Source()) != "func" {
		t.Errorf("Capture text: got %q, want %q", cap.Node.Text(tree.Source()), "func")
	}
}

func TestMatchAlternation(t *testing.T) {
	lang := queryTestLanguage()

	// Build a tree with both true and false nodes.
	trueNode := leaf(Symbol(3), true, 0, 4)   // true
	falseNode := leaf(Symbol(4), true, 5, 10) // false
	numNode := leaf(Symbol(2), true, 11, 13)  // 42
	program := parent(Symbol(7), true,
		[]*Node{trueNode, falseNode, numNode},
		[]FieldID{0, 0, 0})
	tree := NewTree(program, []byte("true false 42"), lang)

	q, err := NewQuery(`[(true) (false)] @bool`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 2 {
		t.Fatalf("matches: got %d, want 2", len(matches))
	}

	texts := make(map[string]bool)
	for _, m := range matches {
		if len(m.Captures) != 1 {
			t.Fatalf("Captures: got %d, want 1", len(m.Captures))
		}
		texts[m.Captures[0].Node.Text(tree.Source())] = true
	}
	if !texts["true"] {
		t.Error("missing match for 'true'")
	}
	if !texts["false"] {
		t.Error("missing match for 'false'")
	}
}

func TestMatchAlternationComplexBranch(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`[(function_declaration name: (identifier) @fname) (number) @num]`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 2 {
		t.Fatalf("matches: got %d, want 2", len(matches))
	}

	captureMap := make(map[string]string)
	for _, m := range matches {
		for _, c := range m.Captures {
			captureMap[c.CaptureName] = c.Node.Text(tree.Source())
		}
	}
	if captureMap["fname"] != "main" {
		t.Fatalf("fname: got %q, want %q", captureMap["fname"], "main")
	}
	if captureMap["num"] != "42" {
		t.Fatalf("num: got %q, want %q", captureMap["num"], "42")
	}
}

func TestMatchAnchorBeforeFirstNamedChild(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration . (identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d, want 1", len(matches[0].Captures))
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "main" {
		t.Fatalf("capture text: got %q, want %q", got, "main")
	}
}

func TestMatchAnchorAfterLastNamedChild(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildProgramTreeWithIdentifiers(lang)

	q, err := NewQuery(`(program (number) @last .)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d, want 1", len(matches[0].Captures))
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "1" {
		t.Fatalf("capture text: got %q, want %q", got, "1")
	}
}

func TestMatchAnchorBetweenSiblingsBacktracks(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildProgramTreeWithIdentifiers(lang)

	// First identifier ("a") is not adjacent to number; the matcher should
	// backtrack to "b" so . constraint can match "1".
	q, err := NewQuery(`(program (identifier) @left . (number) @right)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 2 {
		t.Fatalf("captures: got %d, want 2", len(matches[0].Captures))
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "b" {
		t.Fatalf("left capture: got %q, want %q", got, "b")
	}
	if got := matches[0].Captures[1].Node.Text(tree.Source()); got != "1" {
		t.Fatalf("right capture: got %q, want %q", got, "1")
	}
}

func TestMatchAnchorBetweenSiblingsNoMatch(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildProgramTreeWithIdentifiers(lang)

	q, err := NewQuery(`(program (number) @num . (identifier) @id)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0", len(matches))
	}
}

func TestMatchFieldNegationRejectsPresentField(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration !parameters name: (identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0", len(matches))
	}
}

func TestMatchFieldNegationAllowsAbsentField(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration !function name: (identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d, want 1", len(matches[0].Captures))
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "main" {
		t.Fatalf("capture text: got %q, want %q", got, "main")
	}
}

func TestMatchStringAlternation(t *testing.T) {
	lang := queryTestLanguage()

	// Build a tree with keyword nodes.
	funcKw := leaf(Symbol(8), false, 0, 4)    // "func"
	returnKw := leaf(Symbol(9), false, 5, 11) // "return"
	ident := leaf(Symbol(1), true, 12, 15)    // "foo"
	program := parent(Symbol(7), true,
		[]*Node{funcKw, returnKw, ident},
		[]FieldID{0, 0, 0})
	tree := NewTree(program, []byte("func return foo"), lang)

	q, err := NewQuery(`["func" "return"] @keyword`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 2 {
		t.Fatalf("matches: got %d, want 2", len(matches))
	}

	texts := make(map[string]bool)
	for _, m := range matches {
		texts[m.Captures[0].Node.Text(tree.Source())] = true
	}
	if !texts["func"] {
		t.Error("missing match for 'func'")
	}
	if !texts["return"] {
		t.Error("missing match for 'return'")
	}
}

func TestMatchNoMatch(t *testing.T) {
	lang := queryTestLanguage()

	// Tree with only numbers, query for strings.
	num := leaf(Symbol(2), true, 0, 2)
	program := parent(Symbol(7), true, []*Node{num}, []FieldID{0})
	tree := NewTree(program, []byte("42"), lang)

	q, err := NewQuery(`(string) @str`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0", len(matches))
	}
}

func TestMatchNoMatchField(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	// Look for a function_declaration with a "function" field (which doesn't exist).
	q, err := NewQuery(`(function_declaration function: (identifier) @x)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0 (field doesn't match)", len(matches))
	}
}

func TestMatchFieldScansAllSiblingsWithSameFieldName(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildRepeatedFieldTree(lang)

	q, err := NewQuery(`(program name: (identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d, want 1", len(matches[0].Captures))
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "a" {
		t.Fatalf("capture text: got %q, want %q", got, "a")
	}
}

func TestMatchWildcard(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`( _ ) @any`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) == 0 {
		t.Fatal("matches: got 0, want >0")
	}

	// The wildcard should match the top-level program node at minimum.
	foundProgram := false
	for _, m := range matches {
		for _, c := range m.Captures {
			if c.Node.Type(lang) == "program" {
				foundProgram = true
			}
		}
	}
	if !foundProgram {
		t.Fatal("expected a match for program node using wildcard")
	}
}

func TestMatchAnchorAfterAnonymousSibling(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration "func" . (identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 || len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d matches / %d captures, want 1/1", len(matches), func() int {
			if len(matches) == 0 {
				return 0
			}
			return len(matches[0].Captures)
		}())
	}
	if got, want := matches[0].Captures[0].Node.Text(tree.Source()), "main"; got != want {
		t.Fatalf("anchor-after-anonymous capture = %q, want %q", got, want)
	}
}

func TestMatchNamedWildcardSkipsAnonymousNodes(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration (_) @child)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 3 {
		t.Fatalf("matches: got %d, want 3", len(matches))
	}
	foundMain := false
	for _, m := range matches {
		if len(m.Captures) != 1 {
			t.Fatalf("captures per match: got %d, want 1", len(m.Captures))
		}
		c := m.Captures[0]
		if got := c.Node.Text(tree.Source()); got == "func" {
			t.Fatalf("named wildcard matched anonymous token %q", got)
		}
		if c.Node.Text(tree.Source()) == "main" {
			foundMain = true
		}
	}
	if !foundMain {
		t.Fatalf("named wildcard captures missing %q", "main")
	}
}

func TestParseBareWildcardChildRemainsUnnamed(t *testing.T) {
	lang := queryTestLanguage()

	q, err := NewQuery(`(function_declaration _ @child)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if got := len(q.patterns); got != 1 {
		t.Fatalf("patterns: got %d, want 1", got)
	}
	steps := q.patterns[0].steps
	if got := len(steps); got != 2 {
		t.Fatalf("steps: got %d, want 2", got)
	}
	child := steps[1]
	if child.symbol != 0 {
		t.Fatalf("child symbol: got %d, want 0", child.symbol)
	}
	if child.isNamed {
		t.Fatalf("child isNamed: got true, want false for bare wildcard")
	}
}

func TestMatchMultiplePatterns(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`
(identifier) @ident
(number) @num
"func" @keyword
`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	// Should find: 1 identifier ("main"), 1 number ("42"), 1 keyword ("func").
	if len(matches) != 3 {
		t.Fatalf("matches: got %d, want 3", len(matches))
	}

	captureMap := make(map[string]string)
	for _, m := range matches {
		for _, c := range m.Captures {
			captureMap[c.CaptureName] = c.Node.Text(tree.Source())
		}
	}
	if captureMap["ident"] != "main" {
		t.Errorf("ident: got %q, want %q", captureMap["ident"], "main")
	}
	if captureMap["num"] != "42" {
		t.Errorf("num: got %q, want %q", captureMap["num"], "42")
	}
	if captureMap["keyword"] != "func" {
		t.Errorf("keyword: got %q, want %q", captureMap["keyword"], "func")
	}
}

func TestMatchPatternWithParentCapture(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	// Capture both the function_declaration and its name.
	q, err := NewQuery(`(function_declaration name: (identifier) @name) @func`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	m := matches[0]
	if len(m.Captures) != 2 {
		t.Fatalf("Captures: got %d, want 2", len(m.Captures))
	}

	// Find captures by name.
	capMap := make(map[string]*Node)
	for _, c := range m.Captures {
		capMap[c.CaptureName] = c.Node
	}
	if capMap["func"] == nil {
		t.Fatal("missing capture @func")
	}
	if capMap["name"] == nil {
		t.Fatal("missing capture @name")
	}
	if capMap["func"].Symbol() != Symbol(5) {
		t.Errorf("@func symbol: got %d, want 5", capMap["func"].Symbol())
	}
	if capMap["name"].Text(tree.Source()) != "main" {
		t.Errorf("@name text: got %q, want %q", capMap["name"].Text(tree.Source()), "main")
	}
}

func buildProgramTreeWithIdentifiers(lang *Language) *Tree {
	source := []byte("a b 1")
	id0 := leaf(Symbol(1), true, 0, 1)
	id1 := leaf(Symbol(1), true, 2, 3)
	num := leaf(Symbol(2), true, 4, 5)
	program := parent(Symbol(7), true, []*Node{id0, id1, num}, []FieldID{0, 0, 0})
	return NewTree(program, source, lang)
}

func TestMatchQuantifierOptionalAllowsMissingChild(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildProgramTreeWithIdentifiers(lang)

	q, err := NewQuery(`(program (string)? @str)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 0 {
		t.Fatalf("captures: got %d, want 0", len(matches[0].Captures))
	}
}

func TestMatchQuantifierStarCapturesAllMatches(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildProgramTreeWithIdentifiers(lang)

	q, err := NewQuery(`(program (identifier)* @id)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 2 {
		t.Fatalf("captures: got %d, want 2", len(matches[0].Captures))
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "a" {
		t.Fatalf("capture[0]: got %q, want %q", got, "a")
	}
	if got := matches[0].Captures[1].Node.Text(tree.Source()); got != "b" {
		t.Fatalf("capture[1]: got %q, want %q", got, "b")
	}
}

func TestMatchQuantifierPlusRequiresAtLeastOne(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildProgramTreeWithIdentifiers(lang)

	q, err := NewQuery(`(program (string)+ @str)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0", len(matches))
	}
}

func TestMatchRootQuantifierGroupsAdjacentSiblings(t *testing.T) {
	lang := queryTestLanguage()
	source := []byte("a b 1 c")
	id0 := leaf(Symbol(1), true, 0, 1)
	id1 := leaf(Symbol(1), true, 2, 3)
	num := leaf(Symbol(2), true, 4, 5)
	id2 := leaf(Symbol(1), true, 6, 7)
	program := parent(Symbol(7), true, []*Node{id0, id1, num, id2}, []FieldID{0, 0, 0, 0})
	tree := NewTree(program, source, lang)

	q, err := NewQuery(`(identifier)+ @id`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	assertRootQuantifierGroups := func(t *testing.T, matches []QueryMatch) {
		t.Helper()
		if len(matches) != 2 {
			t.Fatalf("matches: got %d, want 2", len(matches))
		}
		if len(matches[0].Captures) != 2 {
			t.Fatalf("match[0] captures: got %d, want 2", len(matches[0].Captures))
		}
		if got := matches[0].Captures[0].Node.Text(source); got != "a" {
			t.Fatalf("match[0] capture[0]: got %q, want %q", got, "a")
		}
		if got := matches[0].Captures[1].Node.Text(source); got != "b" {
			t.Fatalf("match[0] capture[1]: got %q, want %q", got, "b")
		}
		if len(matches[1].Captures) != 1 {
			t.Fatalf("match[1] captures: got %d, want 1", len(matches[1].Captures))
		}
		if got := matches[1].Captures[0].Node.Text(source); got != "c" {
			t.Fatalf("match[1] capture[0]: got %q, want %q", got, "c")
		}
	}

	assertRootQuantifierGroups(t, q.Execute(tree))
	assertRootQuantifierGroups(t, q.executeNodeIntoBuffer(tree.RootNode(), lang, source, &queryExecBuffer{}))
}

func TestQueryCursorRootQuantifierGroupsWithoutParentLinks(t *testing.T) {
	lang := queryTestLanguage()
	source := []byte("a b 1 c")
	id0 := leaf(Symbol(1), true, 0, 1)
	id1 := leaf(Symbol(1), true, 2, 3)
	num := leaf(Symbol(2), true, 4, 5)
	id2 := leaf(Symbol(1), true, 6, 7)
	program := parent(Symbol(7), true, []*Node{id0, id1, num, id2}, []FieldID{0, 0, 0, 0})
	for _, child := range []*Node{id0, id1, num, id2} {
		child.owner.synthetic.parent = nil
		child.owner.synthetic.childIndex = -1
	}
	tree := NewTree(program, source, lang)

	q, err := NewQuery(`(identifier)+ @id`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())

	var got [][]string
	for {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}
		var captures []string
		for _, capture := range match.Captures {
			captures = append(captures, capture.Node.Text(source))
		}
		got = append(got, captures)
	}
	want := [][]string{{"a", "b"}, {"c"}}
	if !slices.EqualFunc(got, want, func(a, b []string) bool {
		return slices.Equal(a, b)
	}) {
		t.Fatalf("matches: got %v, want %v", got, want)
	}
}

func TestMatchRootStarEmitsEmptyMatchesBeforeRunEnd(t *testing.T) {
	lang := queryTestLanguage()
	source := []byte("a b 1 c")
	id0 := leaf(Symbol(1), true, 0, 1)
	id1 := leaf(Symbol(1), true, 2, 3)
	num := leaf(Symbol(2), true, 4, 5)
	id2 := leaf(Symbol(1), true, 6, 7)
	program := parent(Symbol(7), true, []*Node{id0, id1, num, id2}, []FieldID{0, 0, 0, 0})
	tree := NewTree(program, source, lang)

	q, err := NewQuery(`(identifier)* @id`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	assertRootStarMatches := func(t *testing.T, matches []QueryMatch) {
		t.Helper()
		want := [][]string{
			nil,
			nil,
			nil,
			{"a", "b"},
			nil,
			nil,
			{"c"},
		}
		if len(matches) != len(want) {
			t.Fatalf("matches: got %d, want %d", len(matches), len(want))
		}
		for i, wantCaptures := range want {
			if len(matches[i].Captures) != len(wantCaptures) {
				t.Fatalf("match[%d] captures: got %d, want %d", i, len(matches[i].Captures), len(wantCaptures))
			}
			for j, wantText := range wantCaptures {
				if got := matches[i].Captures[j].Node.Text(source); got != wantText {
					t.Fatalf("match[%d] capture[%d]: got %q, want %q", i, j, got, wantText)
				}
			}
		}
	}

	assertRootStarMatches(t, q.Execute(tree))
	assertRootStarMatches(t, q.executeNodeIntoBuffer(tree.RootNode(), lang, source, &queryExecBuffer{}))
}

func TestMatchNamedNodeDoesNotMatchAnonymousTokenWithSameName(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "test_query_name_collision",
		TokenCount:   2,
		SymbolNames: []string{
			"",
			"module",
			"module",
			"module_id",
			"source",
		},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "", Visible: false, Named: false},
			{SymbolName: "module", Visible: true, Named: false},
			{SymbolName: "module", Visible: true, Named: true},
			{SymbolName: "module_id", Visible: true, Named: true},
			{SymbolName: "source", Visible: true, Named: true},
		},
	})
	source := []byte("module Main")
	keyword := leaf(Symbol(1), false, 0, 6)
	moduleID := leaf(Symbol(3), true, 7, 11)
	moduleNode := parent(Symbol(2), true, []*Node{moduleID}, []FieldID{0})
	root := parent(Symbol(4), true, []*Node{keyword, moduleNode}, []FieldID{0, 0})
	tree := NewTree(root, source, lang)

	nodeQuery, err := NewQuery(`(module (module_id) @id)`, lang)
	if err != nil {
		t.Fatalf("node query parse error: %v", err)
	}
	nodeMatches := nodeQuery.Execute(tree)
	if len(nodeMatches) != 1 {
		t.Fatalf("node matches: got %d, want 1", len(nodeMatches))
	}
	if got := nodeMatches[0].Captures[0].Node.Text(source); got != "Main" {
		t.Fatalf("node capture text: got %q, want %q", got, "Main")
	}

	tokenQuery, err := NewQuery(`"module" @kw`, lang)
	if err != nil {
		t.Fatalf("token query parse error: %v", err)
	}
	tokenMatches := tokenQuery.Execute(tree)
	if len(tokenMatches) != 1 {
		t.Fatalf("token matches: got %d, want 1", len(tokenMatches))
	}
	if got := tokenMatches[0].Captures[0].Node.Text(source); got != "module" {
		t.Fatalf("token capture text: got %q, want %q", got, "module")
	}
}

func TestMatchChildQuantifierUsesFirstContiguousNamedRun(t *testing.T) {
	lang := queryTestLanguage()
	source := []byte("a b 1 c")
	id0 := leaf(Symbol(1), true, 0, 1)
	id1 := leaf(Symbol(1), true, 2, 3)
	num := leaf(Symbol(2), true, 4, 5)
	id2 := leaf(Symbol(1), true, 6, 7)
	program := parent(Symbol(7), true, []*Node{id0, id1, num, id2}, []FieldID{0, 0, 0, 0})
	tree := NewTree(program, source, lang)

	q, err := NewQuery(`(program (identifier)+ @id)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	// Pinned C 0.27.1 (C/query.c:4345-4357, 4478-4480) emits one match per
	// contiguous sibling run: ["a", "b"] before the intervening number, then ["c"].
	matches := q.Execute(tree)
	if len(matches) != 2 {
		t.Fatalf("matches: got %d, want 2", len(matches))
	}
	if len(matches[0].Captures) != 2 {
		t.Fatalf("match[0] captures: got %d, want 2", len(matches[0].Captures))
	}
	if got := matches[0].Captures[0].Node.Text(source); got != "a" {
		t.Fatalf("match[0] capture[0]: got %q, want %q", got, "a")
	}
	if got := matches[0].Captures[1].Node.Text(source); got != "b" {
		t.Fatalf("match[0] capture[1]: got %q, want %q", got, "b")
	}
	if len(matches[1].Captures) != 1 || matches[1].Captures[0].Node.Text(source) != "c" {
		t.Fatalf("match[1] captures: got %v, want [c]", matches[1].Captures)
	}
}

func TestMatchChildQuantifierStopsAtAnonymousSiblingAfterRunStarts(t *testing.T) {
	lang := queryTestLanguage()
	source := []byte("a,b,c")
	id0 := leaf(Symbol(1), true, 0, 1)
	comma0 := leaf(Symbol(11), false, 1, 2)
	id1 := leaf(Symbol(1), true, 2, 3)
	comma1 := leaf(Symbol(11), false, 3, 4)
	id2 := leaf(Symbol(1), true, 4, 5)
	program := parent(Symbol(7), true, []*Node{id0, comma0, id1, comma1, id2}, []FieldID{0, 0, 0, 0, 0})
	tree := NewTree(program, source, lang)

	q, err := NewQuery(`(program (identifier)+ @id)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	// Pinned C 0.27.1 (C/query.c:4323-4338, 4345-4357) terminates each run at
	// the anonymous "," sibling and emits one single-capture match per run.
	matches := q.Execute(tree)
	want := []string{"a", "b", "c"}
	if len(matches) != len(want) {
		t.Fatalf("matches: got %d, want %d", len(matches), len(want))
	}
	for i, w := range want {
		if len(matches[i].Captures) != 1 {
			t.Fatalf("match[%d] captures: got %d, want 1", i, len(matches[i].Captures))
		}
		if got := matches[i].Captures[0].Node.Text(source); got != w {
			t.Fatalf("match[%d] capture[0]: got %q, want %q", i, got, w)
		}
	}
}

func TestMatchQuantifierFailedBranchRollsBackCaptures(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildProgramTreeWithIdentifiers(lang)

	q, err := NewQuery(`(program (identifier @bad (number))? (number) @num)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d, want 1", len(matches[0].Captures))
	}
	if matches[0].Captures[0].CaptureName != "num" {
		t.Fatalf("capture name: got %q, want %q", matches[0].Captures[0].CaptureName, "num")
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "1" {
		t.Fatalf("capture text: got %q, want %q", got, "1")
	}
}

func TestMatchNestedWithMultipleFields(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration
  name: (identifier) @name
  body: (block) @body)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	m := matches[0]
	if len(m.Captures) != 2 {
		t.Fatalf("Captures: got %d, want 2", len(m.Captures))
	}

	capMap := make(map[string]*Node)
	for _, c := range m.Captures {
		capMap[c.CaptureName] = c.Node
	}
	if capMap["name"].Text(tree.Source()) != "main" {
		t.Errorf("@name text: got %q, want %q", capMap["name"].Text(tree.Source()), "main")
	}
	if capMap["body"].Symbol() != Symbol(14) {
		t.Errorf("@body symbol: got %d, want 14 (block)", capMap["body"].Symbol())
	}
}

func TestMatchMultipleIdentifiers(t *testing.T) {
	lang := queryTestLanguage()

	// Tree with multiple identifiers at different positions.
	id1 := leaf(Symbol(1), true, 0, 3)  // "foo"
	id2 := leaf(Symbol(1), true, 4, 7)  // "bar"
	id3 := leaf(Symbol(1), true, 8, 11) // "baz"
	program := parent(Symbol(7), true,
		[]*Node{id1, id2, id3},
		[]FieldID{0, 0, 0})
	tree := NewTree(program, []byte("foo bar baz"), lang)

	q, err := NewQuery(`(identifier) @ident`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 3 {
		t.Fatalf("matches: got %d, want 3", len(matches))
	}

	texts := make([]string, len(matches))
	for i, m := range matches {
		texts[i] = m.Captures[0].Node.Text(tree.Source())
	}
	expected := []string{"foo", "bar", "baz"}
	for i, want := range expected {
		if texts[i] != want {
			t.Errorf("match[%d]: got %q, want %q", i, texts[i], want)
		}
	}
}

func TestMatchNilTree(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @x`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	tree := NewTree(nil, nil, lang)
	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches on nil root: got %d, want 0", len(matches))
	}
}

func TestMatchStringDoesNotMatchNamed(t *testing.T) {
	lang := queryTestLanguage()

	// "true" is a named node (symbol 3), not an anonymous keyword.
	// String matching should NOT match it since it's named.
	trueNode := leaf(Symbol(3), true, 0, 4)
	program := parent(Symbol(7), true, []*Node{trueNode}, []FieldID{0})
	tree := NewTree(program, []byte("true"), lang)

	q, err := NewQuery(`"true" @keyword`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0 (string match should not match named nodes)", len(matches))
	}
}

func TestMatchAlternationDoesNotMatchWrongType(t *testing.T) {
	lang := queryTestLanguage()

	numNode := leaf(Symbol(2), true, 0, 2) // number, not true/false
	program := parent(Symbol(7), true, []*Node{numNode}, []FieldID{0})
	tree := NewTree(program, []byte("42"), lang)

	q, err := NewQuery(`[(true) (false)] @bool`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0", len(matches))
	}
}

func TestMatchFieldWrongChildType(t *testing.T) {
	lang := queryTestLanguage()

	// Build a function_declaration where the name field points to a number
	// instead of an identifier. The query asks for identifier.
	funcKw := leaf(Symbol(8), false, 0, 4)
	numAsName := leaf(Symbol(2), true, 5, 7) // number in the name field
	funcDecl := parent(Symbol(5), true,
		[]*Node{funcKw, numAsName},
		[]FieldID{0, FieldID(1)}) // name field -> number
	program := parent(Symbol(7), true, []*Node{funcDecl}, []FieldID{0})
	tree := NewTree(program, []byte("func 42"), lang)

	q, err := NewQuery(`(function_declaration name: (identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0 (wrong child type in field)", len(matches))
	}
}

func TestExecuteNode(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(number) @num`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	// Execute starting from the function_declaration node (skip program).
	funcDecl := tree.RootNode().Child(0)
	matches := q.ExecuteNode(funcDecl, lang, tree.Source())
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if matches[0].Captures[0].Node.Text(tree.Source()) != "42" {
		t.Errorf("text: got %q, want %q", matches[0].Captures[0].Node.Text(tree.Source()), "42")
	}
}

func TestExecuteNodePredicateUsesSource(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(identifier) @name (#eq? @name "main")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	funcDecl := tree.RootNode().Child(0)

	matches := q.ExecuteNode(funcDecl, lang, tree.Source())
	if len(matches) != 1 {
		t.Fatalf("source-backed matches: got %d, want 1", len(matches))
	}
	if got := matches[0].Captures[0].Node.Text(tree.Source()); got != "main" {
		t.Fatalf("capture text: got %q, want %q", got, "main")
	}

	// Explicitly passing nil source opts out of text predicates.
	noSource := q.ExecuteNode(funcDecl, lang, nil)
	if len(noSource) != 0 {
		t.Fatalf("nil-source matches: got %d, want 0", len(noSource))
	}
}

func TestQueryCursorNextMatch(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`[(identifier) (number)] @x`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())
	var got []string
	for {
		m, ok := cursor.NextMatch()
		if !ok {
			break
		}
		if len(m.Captures) != 1 {
			t.Fatalf("captures: got %d, want 1", len(m.Captures))
		}
		got = append(got, m.Captures[0].Node.Text(tree.Source()))
	}

	if len(got) != 2 {
		t.Fatalf("cursor matches: got %d, want 2", len(got))
	}
	if got[0] != "main" || got[1] != "42" {
		t.Fatalf("cursor capture texts: got %v, want [main 42]", got)
	}
}

func TestQueryCursorNextCapture(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`[(identifier) (number)] @x`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())
	var got []string
	for {
		cap, ok := cursor.NextCapture()
		if !ok {
			break
		}
		got = append(got, cap.Node.Text(tree.Source()))
	}

	if len(got) != 2 {
		t.Fatalf("cursor captures: got %d, want 2", len(got))
	}
	if got[0] != "main" || got[1] != "42" {
		t.Fatalf("cursor capture texts: got %v, want [main 42]", got)
	}
}

func TestQueryChildRepetitionMatchesPostorder(t *testing.T) {
	lang := queryTestLanguage()
	source := []byte("a b c")
	outerA := leaf(Symbol(1), true, 0, 1)
	outerB := leaf(Symbol(1), true, 2, 3)
	innerC := leaf(Symbol(1), true, 4, 5)
	innerBlock := parent(Symbol(14), true, []*Node{innerC}, []FieldID{0})
	outerBlock := parent(Symbol(14), true, []*Node{outerA, outerB, innerBlock}, []FieldID{0, 0, 0})
	program := parent(Symbol(7), true, []*Node{outerBlock}, []FieldID{0})
	tree := NewTree(program, source, lang)

	q, err := NewQuery(`(block (identifier)+ @id)`, lang)
	if err != nil {
		t.Fatalf("parse query: %v", err)
	}
	matches := q.Execute(tree)
	if len(matches) != 2 {
		t.Fatalf("matches: got %d, want 2", len(matches))
	}

	got := make([][]string, len(matches))
	for i, match := range matches {
		for _, capture := range match.Captures {
			got[i] = append(got[i], capture.Node.Text(source))
		}
	}
	// In C tree-sitter finish order (C/query.c:4323-4338, 4607-4629), entering
	// the non-matching innerBlock ends the outer adjacent (identifier)+ run
	// before descending into innerBlock, so [a b] finishes before [c].
	if len(got[0]) != 2 || got[0][0] != "a" || got[0][1] != "b" {
		t.Fatalf("first match captures = %v, want outer [a b] first", got)
	}
	if len(got[1]) != 1 || got[1][0] != "c" {
		t.Fatalf("second match captures = %v, want nested [c] second", got)
	}
}

func TestQueryCursorNextCaptureThenNextMatchSkipsStartedMatch(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration (identifier) @id (block (number) @num))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())

	firstCap, ok := cursor.NextCapture()
	if !ok {
		t.Fatal("expected first capture")
	}
	if got := firstCap.Node.Text(tree.Source()); got != "main" {
		t.Fatalf("first capture text: got %q, want %q", got, "main")
	}

	// NextMatch skips a match that NextCapture has started.
	if _, ok := cursor.NextMatch(); ok {
		t.Fatal("expected no next match after mixed NextCapture/NextMatch on single-match query")
	}
}

func TestQueryCursorSetByteRange(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`[(identifier) (number)] @x`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())
	cursor.SetByteRange(0, 10) // includes "main", excludes "42"

	var got []string
	for {
		cap, ok := cursor.NextCapture()
		if !ok {
			break
		}
		got = append(got, cap.Node.Text(tree.Source()))
	}
	if len(got) != 1 || got[0] != "main" {
		t.Fatalf("captures in byte range: got %v, want [main]", got)
	}
}

func TestQueryCursorSetPointRange(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	q, err := NewQuery(`[(identifier) (number)] @x`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())
	cursor.SetPointRange(Point{Row: 0, Column: 5}, Point{Row: 0, Column: 10}) // includes "main", excludes "42"

	var got []string
	for {
		cap, ok := cursor.NextCapture()
		if !ok {
			break
		}
		got = append(got, cap.Node.Text(tree.Source()))
	}
	if len(got) != 1 || got[0] != "main" {
		t.Fatalf("captures in point range: got %v, want [main]", got)
	}
}

func TestQueryCursorZeroRangeEndsUseLockedCUnboundedSentinel(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	query, err := NewQuery(`[(identifier) (number)] @value`, lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}

	byteCursor := query.Exec(tree.RootNode(), lang, tree.Source())
	byteCursor.SetByteRange(5, 0)
	if byteCursor.endByte != ^uint32(0) {
		t.Fatalf("byte end sentinel = %d, want max uint32", byteCursor.endByte)
	}
	if _, ok := byteCursor.NextMatch(); !ok {
		t.Fatal("zero byte end should be unbounded, not an empty/reversed range")
	}

	pointCursor := query.Exec(tree.RootNode(), lang, tree.Source())
	pointCursor.SetPointRange(Point{Column: 5}, Point{})
	if pointCursor.endPoint != (Point{Row: ^uint32(0), Column: ^uint32(0)}) {
		t.Fatalf("point end sentinel = %+v, want max point", pointCursor.endPoint)
	}
	if _, ok := pointCursor.NextMatch(); !ok {
		t.Fatal("zero point end should be unbounded, not an empty/reversed range")
	}
}

func TestQueryCursorPointRangeUsesLockedCEmptyNodeBoundaries(t *testing.T) {
	lang := queryTestLanguage()
	zero := leaf(Symbol(1), true, 5, 5)
	nonEmpty := leaf(Symbol(2), true, 1, 5)
	tail := leaf(Symbol(15), true, 5, 6)
	program := parent(Symbol(7), true, []*Node{nonEmpty, zero, tail}, []FieldID{0, 0, 0})
	tree := NewTree(program, []byte("12345x"), lang)
	query, err := NewQuery(`[(identifier) (number)] @value`, lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}

	// NextMatch returns a match whose node intersects the range
	// (C/query.c:4004-4018), so an empty node at the range start matches.
	// NextCapture also skips a capture whose node ends at or before the
	// range start or starts at or after its end (C/query.c:4787-4801,
	// 3635-3642), so it skips that empty node.
	tests := []struct {
		name                     string
		start, end               Point
		wantZero, wantNumber     bool
		wantCapZero, wantCapNumb bool
	}{
		{name: "zero_at_start", start: Point{Column: 5}, end: Point{Column: 6}, wantZero: true},
		{name: "zero_at_end", start: Point{Column: 4}, end: Point{Column: 5}, wantNumber: true, wantCapNumb: true},
		{name: "strictly_after", start: Point{Column: 6}, end: Point{Column: 7}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cursor := query.Exec(tree.RootNode(), lang, tree.Source())
			cursor.SetPointRange(tc.start, tc.end)
			gotZero, gotNumber := false, false
			for {
				match, ok := cursor.NextMatch()
				if !ok {
					break
				}
				for _, capture := range match.Captures {
					gotZero = gotZero || capture.Node == zero
					gotNumber = gotNumber || capture.Node == nonEmpty
				}
			}
			if gotZero != tc.wantZero || gotNumber != tc.wantNumber {
				t.Fatalf("matches zero=%t number=%t, want zero=%t number=%t", gotZero, gotNumber, tc.wantZero, tc.wantNumber)
			}
			cursor = query.Exec(tree.RootNode(), lang, tree.Source())
			cursor.SetPointRange(tc.start, tc.end)
			gotZero, gotNumber = false, false
			for {
				capture, ok := cursor.NextCapture()
				if !ok {
					break
				}
				gotZero = gotZero || capture.Node == zero
				gotNumber = gotNumber || capture.Node == nonEmpty
			}
			if gotZero != tc.wantCapZero || gotNumber != tc.wantCapNumb {
				t.Fatalf("captures zero=%t number=%t, want zero=%t number=%t", gotZero, gotNumber, tc.wantCapZero, tc.wantCapNumb)
			}
		})
	}

	reversed := query.Exec(tree.RootNode(), lang, tree.Source())
	reversed.SetPointRange(Point{Column: 7}, Point{Column: 6})
	if _, ok := reversed.NextMatch(); !ok {
		t.Fatal("reversed SetPointRange should be ignored like locked C")
	}
}

func TestQueryCursorSetMaxMatches(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`[(identifier) (number)] @x`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())
	cursor.SetMaxMatches(1)

	if _, ok := cursor.NextMatch(); !ok {
		t.Fatal("expected first match")
	}
	if _, ok := cursor.NextMatch(); ok {
		t.Fatal("expected second call to stop at match limit")
	}
	if !cursor.DidExceedMatchLimit() {
		t.Fatal("expected DidExceedMatchLimit() to be true")
	}
}

func TestQueryCursorSetMaxStartDepth(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(identifier) @id`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	// identifier is below depth 1 in buildSimpleTree, so depth 1 should yield none.
	cursor := q.Exec(tree.RootNode(), tree.Language(), tree.Source())
	cursor.SetMaxStartDepth(1)
	if _, ok := cursor.NextMatch(); ok {
		t.Fatal("expected no matches at max start depth 1")
	}

	cursor = q.Exec(tree.RootNode(), tree.Language(), tree.Source())
	cursor.SetMaxStartDepth(2)
	match, ok := cursor.NextMatch()
	if !ok {
		t.Fatal("expected match at max start depth 2")
	}
	if got, want := match.Captures[0].Node.Text(tree.Source()), "main"; got != want {
		t.Fatalf("capture text: got %q want %q", got, want)
	}
}

func TestQueryDisableCapture(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery(`(function_declaration name: (identifier) @id body: (block (number) @num))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	q.DisableCapture("num")

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d want 1", len(matches))
	}
	if len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d want 1", len(matches[0].Captures))
	}
	if got, want := matches[0].Captures[0].CaptureName, "id"; got != want {
		t.Fatalf("capture name: got %q want %q", got, want)
	}
}

func TestQueryDisablePattern(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	q, err := NewQuery("(identifier) @x\n(number) @x", lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	q.DisablePattern(0)

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d want 1", len(matches))
	}
	if len(matches[0].Captures) != 1 {
		t.Fatalf("captures: got %d want 1", len(matches[0].Captures))
	}
	if got, want := matches[0].Captures[0].Node.Text(tree.Source()), "42"; got != want {
		t.Fatalf("capture text: got %q want %q", got, want)
	}
}

func TestMatchDeeplyNested(t *testing.T) {
	lang := queryTestLanguage()

	// Build: program > block > block > identifier
	ident := leaf(Symbol(1), true, 0, 3)
	innerBlock := parent(Symbol(14), true, []*Node{ident}, []FieldID{0})
	outerBlock := parent(Symbol(14), true, []*Node{innerBlock}, []FieldID{0})
	program := parent(Symbol(7), true, []*Node{outerBlock}, []FieldID{0})
	tree := NewTree(program, []byte("foo"), lang)

	q, err := NewQuery(`(identifier) @ident`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if matches[0].Captures[0].Node.Text(tree.Source()) != "foo" {
		t.Errorf("text: got %q, want %q", matches[0].Captures[0].Node.Text(tree.Source()), "foo")
	}
}

func TestMatchUnnamedChildWithoutField(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	// Match parentheses (anonymous nodes) inside parameter_list without field constraints.
	q, err := NewQuery(`(parameter_list) @params`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if matches[0].Captures[0].Node.Symbol() != Symbol(13) {
		t.Errorf("symbol: got %d, want 13", matches[0].Captures[0].Node.Symbol())
	}
}

func TestMatchPatternWithNoCaptureStillMatches(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	// A pattern without captures should still produce a match (with empty Captures).
	q, err := NewQuery(`(function_declaration name: (identifier))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	if len(matches[0].Captures) != 0 {
		t.Errorf("Captures: got %d, want 0", len(matches[0].Captures))
	}
}

func TestParseEscapedString(t *testing.T) {
	lang := queryTestLanguage()
	// Test that escaped quotes in strings work.
	q, err := NewQuery(`"func" @kw`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.patterns[0].steps[0].textMatch != "func" {
		t.Errorf("textMatch: got %q, want %q", q.patterns[0].steps[0].textMatch, "func")
	}
}

func TestMatchEmptyQuery(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`; just a comment`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 0 {
		t.Fatalf("PatternCount: got %d, want 0", q.PatternCount())
	}

	tree := buildSimpleTree(lang)
	matches := q.Execute(tree)
	if len(matches) != 0 {
		t.Fatalf("matches: got %d, want 0", len(matches))
	}
}

func TestMatchRealisticHighlightQuery(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	// A realistic-ish highlight query with multiple patterns.
	q, err := NewQuery(`
; Keywords
"func" @keyword

; Function names
(function_declaration
  name: (identifier) @function)

; Numbers
(number) @number

; Punctuation
["(" ")"] @punctuation.bracket
`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	matches := q.Execute(tree)

	// Collect all captures.
	capturesByName := make(map[string][]string)
	for _, m := range matches {
		for _, c := range m.Captures {
			capturesByName[c.CaptureName] = append(capturesByName[c.CaptureName], c.Node.Text(tree.Source()))
		}
	}

	// Verify expected captures.
	if texts := capturesByName["keyword"]; len(texts) != 1 || texts[0] != "func" {
		t.Errorf("@keyword: got %v, want [\"func\"]", texts)
	}
	if texts := capturesByName["function"]; len(texts) != 1 || texts[0] != "main" {
		t.Errorf("@function: got %v, want [\"main\"]", texts)
	}
	if texts := capturesByName["number"]; len(texts) != 1 || texts[0] != "42" {
		t.Errorf("@number: got %v, want [\"42\"]", texts)
	}
	if texts := capturesByName["punctuation.bracket"]; len(texts) != 2 {
		t.Errorf("@punctuation.bracket: got %d matches, want 2", len(texts))
	}
}

// buildFieldedTree creates a tree with field annotations:
// program > function_declaration(name: identifier)
func buildFieldedTree(lang *Language) *Tree {
	source := []byte("func main 42")
	ident := leaf(Symbol(1), true, 5, 9)
	funcDecl := parent(Symbol(3), true,
		[]*Node{ident},
		[]FieldID{1}) // fieldID 1 = "name"
	program := parent(Symbol(7), true,
		[]*Node{funcDecl},
		[]FieldID{0})
	return NewTree(program, source, lang)
}

// buildRepeatedFieldTree creates a parent with two children using the same
// field ID, where only the second child is an identifier.
func buildRepeatedFieldTree(lang *Language) *Tree {
	source := []byte("1 a")
	num := leaf(Symbol(2), true, 0, 1)
	id := leaf(Symbol(1), true, 2, 3)
	program := parent(Symbol(7), true,
		[]*Node{num, id},
		[]FieldID{1, 1}) // both children are fieldID 1 = "name"
	return NewTree(program, source, lang)
}

// ---------------------------------------------------------------------------
// Quantified query predicates: #any-eq?, #any-not-eq?, #any-match?, #any-not-match?
// ---------------------------------------------------------------------------

// --- Parse tests ---

func TestParsePredicateAnyEq(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#any-eq? @name "main")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateAnyEq {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateAnyEq)
	}
	if pred.leftCapture != "name" {
		t.Fatalf("leftCapture: got %q, want %q", pred.leftCapture, "name")
	}
	if pred.literal != "main" {
		t.Fatalf("literal: got %q, want %q", pred.literal, "main")
	}
}

func TestParsePredicateAnyEqCapture(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(block (identifier) @a (identifier) @b (#any-eq? @a @b))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateAnyEq {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateAnyEq)
	}
	if pred.rightCapture != "b" {
		t.Fatalf("rightCapture: got %q, want %q", pred.rightCapture, "b")
	}
}

func TestParsePredicateAnyNotEq(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#any-not-eq? @name "main")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateAnyNotEq {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateAnyNotEq)
	}
}

func TestParsePredicateAnyMatch(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#any-match? @name "^ma")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateAnyMatch {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateAnyMatch)
	}
	if pred.regex == nil {
		t.Fatal("regex should not be nil")
	}
}

func TestParsePredicateAnyNotMatch(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#any-not-match? @name "^z")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	pred := q.patterns[0].predicates[0]
	if pred.kind != predicateAnyNotMatch {
		t.Fatalf("predicate kind: got %d, want %d", pred.kind, predicateAnyNotMatch)
	}
	if pred.regex == nil {
		t.Fatal("regex should not be nil")
	}
}

func TestParsePredicateAnyMatchRejectsCapture(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(block (identifier) @a (identifier) @b (#any-match? @a @b))`, lang)
	if err == nil {
		t.Fatal("expected error: #any-match? second argument must be a string literal")
	}
}

func TestParsePredicateAnyNotMatchRejectsCapture(t *testing.T) {
	lang := queryTestLanguage()
	_, err := NewQuery(`(block (identifier) @a (identifier) @b (#any-not-match? @a @b))`, lang)
	if err == nil {
		t.Fatal("expected error: #any-not-match? second argument must be a string literal")
	}
}

// --- Evaluation tests using matchesPredicates directly ---

func TestAnyEqMatchesPredicates(t *testing.T) {
	source := []byte("foo bar baz")
	n1 := leaf(Symbol(1), true, 0, 3)  // "foo"
	n2 := leaf(Symbol(1), true, 4, 7)  // "bar"
	n3 := leaf(Symbol(1), true, 8, 11) // "baz"

	captures := []QueryCapture{
		{CaptureName: "items", Node: n1},
		{CaptureName: "items", Node: n2},
		{CaptureName: "items", Node: n3},
	}

	q := &Query{}

	// Should match: "bar" is among the captured nodes.
	preds := []QueryPredicate{{
		kind:        predicateAnyEq,
		leftCapture: "items",
		literal:     "bar",
	}}
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-eq? should match when one node equals 'bar'")
	}

	// CLI v0.27.1 (lib/binding_rust/lib.rs, satisfies_text_predicates):
	// #any-eq? returns true as soon as one node satisfies, and falls
	// through to true when none does, so it matches even though "xyz" is
	// not among the captured nodes.
	preds[0].literal = "xyz"
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-eq? should match (CLI fallthrough) when no node equals 'xyz'")
	}
}

// TestAnyEqCaptureVsCapture locks in the tree-sitter CLI v0.27.1 Rust
// binding semantics (lib/binding_rust/lib.rs, satisfies_text_predicates)
// for a capture-vs-capture #any-eq?: the two captures' nodes are
// compared pairwise, in declaration order, not "any node on the left against
// the first node on the right". A satisfying pair anywhere in the compared
// prefix matches immediately. Otherwise the two sides must exhaust at the
// same time (equal node counts) to match at all -- an equal-count pairwise
// scan that finds no satisfying pair still matches, because it runs out on
// both sides together, exactly as query.go's SatisfiesTextPredicate
// implements it upstream; only an unequal count with no satisfying pair in
// the shorter prefix fails.
func TestAnyEqCaptureVsCapture(t *testing.T) {
	source := []byte("foo bar baz qux zzz")
	foo := leaf(Symbol(1), true, 0, 3)   // "foo"
	bar := leaf(Symbol(1), true, 4, 7)   // "bar"
	baz := leaf(Symbol(1), true, 8, 11)  // "baz"
	qux := leaf(Symbol(1), true, 12, 15) // "qux"
	zzz := leaf(Symbol(1), true, 16, 19) // "zzz"

	q := &Query{}
	preds := []QueryPredicate{{
		kind:         predicateAnyEq,
		leftCapture:  "items",
		rightCapture: "ref",
	}}

	// A satisfying pair at position 1 ("bar" == "bar") matches immediately,
	// regardless of the mismatched pair at position 0 or 2.
	matching := []QueryCapture{
		{CaptureName: "items", Node: foo}, {CaptureName: "items", Node: bar}, {CaptureName: "items", Node: baz},
		{CaptureName: "ref", Node: qux}, {CaptureName: "ref", Node: bar}, {CaptureName: "ref", Node: zzz},
	}
	if !q.matchesPredicates(preds, matching, nil, source) {
		t.Fatal("any-eq? capture-vs-capture should match when a pairwise position matches")
	}

	// Equal counts (3 and 3) with no satisfying pair anywhere still match,
	// because the pairwise scan exhausts both sides at the same time.
	equalCountNoPair := []QueryCapture{
		{CaptureName: "items", Node: foo}, {CaptureName: "items", Node: bar}, {CaptureName: "items", Node: baz},
		{CaptureName: "ref", Node: bar}, {CaptureName: "ref", Node: qux}, {CaptureName: "ref", Node: zzz},
	}
	if !q.matchesPredicates(preds, equalCountNoPair, nil, source) {
		t.Fatal("any-eq? capture-vs-capture should match on an equal node count even without a pairwise hit")
	}

	// A mismatched node count with no satisfying pair in the compared prefix
	// must not match: items has 3 nodes, ref has 1, and "foo" != "bar".
	mismatchedCount := []QueryCapture{
		{CaptureName: "items", Node: foo}, {CaptureName: "items", Node: bar}, {CaptureName: "items", Node: baz},
		{CaptureName: "ref", Node: bar},
	}
	if q.matchesPredicates(preds, mismatchedCount, nil, source) {
		t.Fatal("any-eq? capture-vs-capture should not match on an unequal node count with no satisfying pair")
	}
}

func TestAnyNotEqMatchesPredicates(t *testing.T) {
	source := []byte("bar bar bar")
	n1 := leaf(Symbol(1), true, 0, 3)  // "bar"
	n2 := leaf(Symbol(1), true, 4, 7)  // "bar"
	n3 := leaf(Symbol(1), true, 8, 11) // "bar"

	captures := []QueryCapture{
		{CaptureName: "items", Node: n1},
		{CaptureName: "items", Node: n2},
		{CaptureName: "items", Node: n3},
	}

	q := &Query{}

	// All nodes are "bar", so no node satisfies any-not-eq? "bar" under the
	// documented reading. CLI v0.27.1 (lib/binding_rust/lib.rs,
	// satisfies_text_predicates) falls through to true when none does, so
	// #any-not-eq? matches anyway (the #any-* string forms always pass).
	preds := []QueryPredicate{{
		kind:        predicateAnyNotEq,
		leftCapture: "items",
		literal:     "bar",
	}}
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-not-eq? should match (CLI fallthrough) when all nodes equal 'bar'")
	}

	// any-not-eq? "xyz" should match (all nodes != "xyz").
	preds[0].literal = "xyz"
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-not-eq? should match when some node does not equal 'xyz'")
	}
}

func TestAnyMatchMatchesPredicates(t *testing.T) {
	source := []byte("foo bar baz")
	n1 := leaf(Symbol(1), true, 0, 3)  // "foo"
	n2 := leaf(Symbol(1), true, 4, 7)  // "bar"
	n3 := leaf(Symbol(1), true, 8, 11) // "baz"

	captures := []QueryCapture{
		{CaptureName: "items", Node: n1},
		{CaptureName: "items", Node: n2},
		{CaptureName: "items", Node: n3},
	}

	q := &Query{}
	rx := mustCompileTestRegex(t, "^ba")

	// Should match: "bar" and "baz" both match ^ba.
	preds := []QueryPredicate{{
		kind:        predicateAnyMatch,
		leftCapture: "items",
		regex:       rx,
	}}
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-match? should match when at least one node matches ^ba")
	}

	// Nothing matches ^xyz. CLI v0.27.1 (lib/binding_rust/lib.rs,
	// satisfies_text_predicates) falls through to true for #any-match?
	// when no node satisfies it, so it matches anyway.
	rx2 := mustCompileTestRegex(t, "^xyz")
	preds[0].regex = rx2
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-match? should match (CLI fallthrough) when no node matches ^xyz")
	}
}

func TestAnyNotMatchMatchesPredicates(t *testing.T) {
	source := []byte("bar baz")
	n1 := leaf(Symbol(1), true, 0, 3) // "bar"
	n2 := leaf(Symbol(1), true, 4, 7) // "baz"

	captures := []QueryCapture{
		{CaptureName: "items", Node: n1},
		{CaptureName: "items", Node: n2},
	}

	q := &Query{}

	// ^ba matches both "bar" and "baz", so no node satisfies
	// any-not-match? ^ba under the documented reading. CLI v0.27.1
	// (lib/binding_rust/lib.rs, satisfies_text_predicates) falls through
	// to true when none does, so #any-not-match? matches anyway.
	rx := mustCompileTestRegex(t, "^ba")
	preds := []QueryPredicate{{
		kind:        predicateAnyNotMatch,
		leftCapture: "items",
		regex:       rx,
	}}
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-not-match? should match (CLI fallthrough) when all nodes match ^ba")
	}

	// ^bar matches "bar" but not "baz", so any-not-match? ^bar should match.
	rx2 := mustCompileTestRegex(t, "^bar$")
	preds[0].regex = rx2
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-not-match? should match when at least one node does not match ^bar$")
	}
}

func TestAnyEqEmptyCaptures(t *testing.T) {
	source := []byte("foo")
	q := &Query{}

	preds := []QueryPredicate{{
		kind:        predicateAnyEq,
		leftCapture: "missing",
		literal:     "foo",
	}}
	// CLI v0.27.1 (lib/binding_rust/lib.rs, satisfies_text_predicates):
	// zero bound nodes satisfy #any-eq? (and every other text predicate).
	if !q.matchesPredicates(preds, nil, nil, source) {
		t.Fatal("any-eq? should return true for empty captures (CLI v0.27.1)")
	}
}

func TestAnyMatchNilRegex(t *testing.T) {
	source := []byte("foo")
	n := leaf(Symbol(1), true, 0, 3)
	captures := []QueryCapture{{CaptureName: "x", Node: n}}
	q := &Query{}

	preds := []QueryPredicate{{
		kind:        predicateAnyMatch,
		leftCapture: "x",
		regex:       nil,
	}}
	// A nil regex never matches, so no node satisfies #any-match?. CLI
	// v0.27.1 (lib/binding_rust/lib.rs, satisfies_text_predicates) falls
	// through to true for #any-* string predicates in that case.
	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("any-match? with nil regex should return true (CLI fallthrough)")
	}
}

func mustCompileTestRegex(t *testing.T, pattern string) *regexp.Regexp {
	t.Helper()
	rx, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("bad test regex %q: %v", pattern, err)
	}
	return rx
}

// --------------------------------------------------------------------------
// #select-adjacent! directive tests
// --------------------------------------------------------------------------

func TestSelectAdjacentParse(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(block (identifier) @items (identifier) @anchor (#select-adjacent! @items @anchor))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns) != 1 {
		t.Fatalf("expected 1 pattern, got %d", len(q.patterns))
	}
	preds := q.patterns[0].predicates
	if len(preds) != 1 {
		t.Fatalf("expected 1 predicate, got %d", len(preds))
	}
	if preds[0].kind != predicateSelectAdjacent {
		t.Errorf("kind: got %d, want predicateSelectAdjacent", preds[0].kind)
	}
	if preds[0].leftCapture != "items" {
		t.Errorf("leftCapture: got %q, want %q", preds[0].leftCapture, "items")
	}
	if preds[0].rightCapture != "anchor" {
		t.Errorf("rightCapture: got %q, want %q", preds[0].rightCapture, "anchor")
	}
}

func TestSelectAdjacentParseErrors(t *testing.T) {
	lang := queryTestLanguage()
	// First argument must be a capture
	_, err := NewQuery(`(identifier) @x (#select-adjacent! "foo" @y)`, lang)
	if err == nil {
		t.Fatal("expected error for non-capture first argument")
	}
	// Second argument must be a capture
	_, err = NewQuery(`(identifier) @x (#select-adjacent! @x "bar")`, lang)
	if err == nil {
		t.Fatal("expected error for non-capture second argument")
	}
}

func TestSelectAdjacentFiltering(t *testing.T) {
	// Source: "abcdef"
	//   node A: bytes [0,3)  "abc"
	//   node B: bytes [3,6)  "def"  -- adjacent to A (A.end == B.start)
	//   node C: bytes [7,10) "ghi"  -- NOT adjacent to A
	source := []byte("abcdef ghi")
	nodeA := leaf(Symbol(1), true, 0, 3)  // "abc"
	nodeB := leaf(Symbol(1), true, 3, 6)  // "def"
	nodeC := leaf(Symbol(1), true, 7, 10) // "ghi"

	captures := []QueryCapture{
		{CaptureName: "items", Node: nodeA},
		{CaptureName: "items", Node: nodeB},
		{CaptureName: "items", Node: nodeC},
		{CaptureName: "anchor", Node: nodeA},
	}

	pred := QueryPredicate{
		kind:         predicateSelectAdjacent,
		leftCapture:  "items",
		rightCapture: "anchor",
	}

	result := applySelectAdjacent(pred, captures)

	// Should keep nodeB (adjacent: A.end==3 == B.start==3)
	// Should NOT keep nodeA (A.end==3 != A.start==0 from anchor, A.start==0 != A.end==3 from anchor ... wait)
	// Actually nodeA IS the anchor, so: nodeA.end==3 == anchor.start==0? No. nodeA.start==0 == anchor.end==3? No.
	// So nodeA should NOT be adjacent (it is the anchor itself, but the adjacency check only looks at
	// whether end==start or start==end between items and anchors).
	// nodeB: B.start==3 == anchor.end==3 → YES
	// nodeC: C.start==7 != 3, C.end==10 != 0 → NO

	var itemNames []string
	for _, c := range result {
		if c.CaptureName == "items" {
			itemNames = append(itemNames, c.Node.Text(source))
		}
	}

	if len(itemNames) != 1 || itemNames[0] != "def" {
		t.Fatalf("expected items=[def], got %v", itemNames)
	}

	// Anchor should still be present in the result.
	hasAnchor := false
	for _, c := range result {
		if c.CaptureName == "anchor" {
			hasAnchor = true
		}
	}
	if !hasAnchor {
		t.Fatal("anchor capture should still be in the result")
	}
}

func TestSelectAdjacentBothDirections(t *testing.T) {
	// Test adjacency in both directions:
	// anchor at [5,8), item at [3,5) → item.end==5 == anchor.start==5 → adjacent
	// anchor at [5,8), item at [8,11) → item.start==8 == anchor.end==8 → adjacent
	itemBefore := leaf(Symbol(1), true, 3, 5) // "ab"
	anchor := leaf(Symbol(1), true, 5, 8)     // "anc" (conceptually)
	itemAfter := leaf(Symbol(1), true, 8, 11) // "hor" (conceptually)
	itemFar := leaf(Symbol(1), true, 12, 14)  // far away

	captures := []QueryCapture{
		{CaptureName: "items", Node: itemBefore},
		{CaptureName: "items", Node: itemAfter},
		{CaptureName: "items", Node: itemFar},
		{CaptureName: "anchor", Node: anchor},
	}

	pred := QueryPredicate{
		kind:         predicateSelectAdjacent,
		leftCapture:  "items",
		rightCapture: "anchor",
	}

	result := applySelectAdjacent(pred, captures)

	var kept []*Node
	for _, c := range result {
		if c.CaptureName == "items" {
			kept = append(kept, c.Node)
		}
	}

	if len(kept) != 2 {
		t.Fatalf("expected 2 adjacent items, got %d", len(kept))
	}
	if kept[0] != itemBefore {
		t.Errorf("first kept item should be itemBefore")
	}
	if kept[1] != itemAfter {
		t.Errorf("second kept item should be itemAfter")
	}
}

func TestSelectAdjacentNoAnchors(t *testing.T) {
	// When there are no anchor captures, all items should be removed.
	source := []byte("abc")
	n := leaf(Symbol(1), true, 0, 3)
	_ = source

	captures := []QueryCapture{
		{CaptureName: "items", Node: n},
	}

	pred := QueryPredicate{
		kind:         predicateSelectAdjacent,
		leftCapture:  "items",
		rightCapture: "anchor",
	}

	result := applySelectAdjacent(pred, captures)
	for _, c := range result {
		if c.CaptureName == "items" {
			t.Fatal("no items should remain when there are no anchors")
		}
	}
}

func TestSelectAdjacentMultipleAnchors(t *testing.T) {
	// Multiple anchors: item is adjacent if adjacent to ANY anchor.
	// anchor1 at [0,3), anchor2 at [6,9)
	// item at [3,6) → adjacent to anchor1 (item.start==3==anchor1.end) AND anchor2 (item.end==6==anchor2.start)
	// item at [10,13) → not adjacent to either
	n1 := leaf(Symbol(1), true, 3, 6)
	n2 := leaf(Symbol(1), true, 10, 13)
	anchor1 := leaf(Symbol(1), true, 0, 3)
	anchor2 := leaf(Symbol(1), true, 6, 9)

	captures := []QueryCapture{
		{CaptureName: "items", Node: n1},
		{CaptureName: "items", Node: n2},
		{CaptureName: "anchor", Node: anchor1},
		{CaptureName: "anchor", Node: anchor2},
	}

	pred := QueryPredicate{
		kind:         predicateSelectAdjacent,
		leftCapture:  "items",
		rightCapture: "anchor",
	}

	result := applySelectAdjacent(pred, captures)

	var kept []*Node
	for _, c := range result {
		if c.CaptureName == "items" {
			kept = append(kept, c.Node)
		}
	}
	if len(kept) != 1 {
		t.Fatalf("expected 1 adjacent item, got %d", len(kept))
	}
	if kept[0] != n1 {
		t.Error("expected n1 to be kept (adjacent to both anchors)")
	}
}

// --------------------------------------------------------------------------
// #strip! directive tests
// --------------------------------------------------------------------------

func TestStripParse(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`(identifier) @name (#strip! @name "^_+")`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(q.patterns) != 1 {
		t.Fatalf("expected 1 pattern, got %d", len(q.patterns))
	}
	preds := q.patterns[0].predicates
	if len(preds) != 1 {
		t.Fatalf("expected 1 predicate, got %d", len(preds))
	}
	if preds[0].kind != predicateStrip {
		t.Errorf("kind: got %d, want predicateStrip", preds[0].kind)
	}
	if preds[0].leftCapture != "name" {
		t.Errorf("leftCapture: got %q, want %q", preds[0].leftCapture, "name")
	}
	if preds[0].literal != "^_+" {
		t.Errorf("literal: got %q, want %q", preds[0].literal, "^_+")
	}
	if preds[0].regex == nil {
		t.Fatal("regex should be compiled")
	}
}

func TestStripParseErrors(t *testing.T) {
	lang := queryTestLanguage()
	// First argument must be a capture
	_, err := NewQuery(`(identifier) @x (#strip! "foo" "bar")`, lang)
	if err == nil {
		t.Fatal("expected error for non-capture first argument")
	}
	// Second argument must be a string, not a capture
	_, err = NewQuery(`(identifier) @x (#strip! @x @y)`, lang)
	if err == nil {
		t.Fatal("expected error for capture second argument")
	}
	// Invalid regex
	_, err = NewQuery(`(identifier) @x (#strip! @x "[invalid")`, lang)
	if err == nil {
		t.Fatal("expected error for invalid regex")
	}
}

// overrideText returns the text that #strip! gave a capture, or "".
func overrideText(c QueryCapture) string { return publicQueryReader{}.CaptureTextOverride(c) }

func TestStripApply(t *testing.T) {
	source := []byte("__hello__world")
	n := leaf(Symbol(1), true, 0, 14)

	captures := []QueryCapture{
		{CaptureName: "name", Node: n},
	}

	rx := mustCompileTestRegex(t, "_+")
	pred := QueryPredicate{
		kind:        predicateStrip,
		leftCapture: "name",
		regex:       rx,
	}

	result := applyStrip(pred, captures, source)

	if len(result) != 1 {
		t.Fatalf("expected 1 capture, got %d", len(result))
	}
	if overrideText(result[0]) != "helloworld" {
		t.Errorf("text override: got %q, want %q", overrideText(result[0]), "helloworld")
	}
}

func TestStripNoChange(t *testing.T) {
	// When the regex doesn't match, the text override should remain empty.
	source := []byte("hello")
	n := leaf(Symbol(1), true, 0, 5)

	captures := []QueryCapture{
		{CaptureName: "name", Node: n},
	}

	rx := mustCompileTestRegex(t, "_+")
	pred := QueryPredicate{
		kind:        predicateStrip,
		leftCapture: "name",
		regex:       rx,
	}

	result := applyStrip(pred, captures, source)

	if overrideText(result[0]) != "" {
		t.Errorf("text override should be empty when regex doesn't match, got %q", overrideText(result[0]))
	}
}

func TestStripOnlyAffectsNamedCapture(t *testing.T) {
	source := []byte("__foo__bar")
	n1 := leaf(Symbol(1), true, 0, 5)  // "__foo"
	n2 := leaf(Symbol(1), true, 5, 10) // "__bar"

	captures := []QueryCapture{
		{CaptureName: "target", Node: n1},
		{CaptureName: "other", Node: n2},
	}

	rx := mustCompileTestRegex(t, "^_+")
	pred := QueryPredicate{
		kind:        predicateStrip,
		leftCapture: "target",
		regex:       rx,
	}

	result := applyStrip(pred, captures, source)

	if overrideText(result[0]) != "foo" {
		t.Errorf("target text override: got %q, want %q", overrideText(result[0]), "foo")
	}
	if overrideText(result[1]) != "" {
		t.Errorf("other text override should be empty, got %q", overrideText(result[1]))
	}
}

func TestStripNilRegex(t *testing.T) {
	source := []byte("hello")
	n := leaf(Symbol(1), true, 0, 5)

	captures := []QueryCapture{
		{CaptureName: "name", Node: n},
	}

	pred := QueryPredicate{
		kind:        predicateStrip,
		leftCapture: "name",
		regex:       nil,
	}

	result := applyStrip(pred, captures, source)
	if overrideText(result[0]) != "" {
		t.Errorf("nil regex should not set a text override, got %q", overrideText(result[0]))
	}
}

func TestQueryCaptureText(t *testing.T) {
	source := []byte("hello world")
	n := leaf(Symbol(1), true, 0, 5) // "hello"

	// Without a text override, Text() returns node text.
	c := QueryCapture{CaptureName: "x", Node: n}
	if got := c.Text(source); got != "hello" {
		t.Errorf("Text() without override: got %q, want %q", got, "hello")
	}

	// With a text override, Text() returns the override.
	publicQueryReader{}.SetCaptureTextOverride(&c, "stripped")
	if got := c.Text(source); got != "stripped" {
		t.Errorf("Text() with override: got %q, want %q", got, "stripped")
	}

	// Nil node with no override returns empty.
	c2 := QueryCapture{CaptureName: "y", Node: nil}
	if got := c2.Text(source); got != "" {
		t.Errorf("Text() nil node: got %q, want %q", got, "")
	}
}

func TestStripDoesNotFilterMatch(t *testing.T) {
	// #strip! is a directive — it should not cause the match to be rejected.
	// Verify that matchesPredicates returns true when #strip! is present.
	q := &Query{}
	source := []byte("__hello")
	n := leaf(Symbol(1), true, 0, 7)

	captures := []QueryCapture{
		{CaptureName: "name", Node: n},
	}

	rx := mustCompileTestRegex(t, "^_+")
	preds := []QueryPredicate{{
		kind:        predicateStrip,
		leftCapture: "name",
		regex:       rx,
	}}

	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("#strip! should not cause match rejection")
	}
}

func TestSelectAdjacentDoesNotFilterMatch(t *testing.T) {
	// #select-adjacent! is a directive — it should not cause the match to be rejected.
	q := &Query{}
	source := []byte("abc")
	n := leaf(Symbol(1), true, 0, 3)

	captures := []QueryCapture{
		{CaptureName: "items", Node: n},
	}

	preds := []QueryPredicate{{
		kind:         predicateSelectAdjacent,
		leftCapture:  "items",
		rightCapture: "anchor",
	}}

	if !q.matchesPredicates(preds, captures, nil, source) {
		t.Fatal("#select-adjacent! should not cause match rejection")
	}
}

// --------------------------------------------------------------------------
// Multi-sibling grouping pattern tests
// --------------------------------------------------------------------------

func TestGroupingSingleElementUnchanged(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`((identifier) @name)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	// Single-element group should NOT insert wildcard root.
	if len(steps) != 1 {
		t.Fatalf("steps: got %d, want 1 (no wildcard root for single element)", len(steps))
	}
	if steps[0].symbol != Symbol(1) {
		t.Fatalf("symbol: got %d, want 1 (identifier)", steps[0].symbol)
	}
	if steps[0].depth != 0 {
		t.Fatalf("depth: got %d, want 0", steps[0].depth)
	}
}

func TestGroupingMultiSiblingInsertsWildcard(t *testing.T) {
	lang := queryTestLanguage()
	// Two siblings in a group — should insert wildcard root.
	q, err := NewQuery(`((identifier) (number))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 3 {
		t.Fatalf("steps: got %d, want 3 (wildcard + identifier + number)", len(steps))
	}
	// Step 0: wildcard root at depth 0.
	if steps[0].symbol != 0 || steps[0].isNamed {
		t.Fatalf("step 0: got symbol=%d isNamed=%v, want wildcard (0, false)", steps[0].symbol, steps[0].isNamed)
	}
	if steps[0].depth != 0 {
		t.Fatalf("step 0 depth: got %d, want 0", steps[0].depth)
	}
	// Step 1: identifier at depth 1.
	if steps[1].symbol != Symbol(1) {
		t.Fatalf("step 1 symbol: got %d, want 1 (identifier)", steps[1].symbol)
	}
	if steps[1].depth != 1 {
		t.Fatalf("step 1 depth: got %d, want 1", steps[1].depth)
	}
	// Step 2: number at depth 1.
	if steps[2].symbol != Symbol(2) {
		t.Fatalf("step 2 symbol: got %d, want 2 (number)", steps[2].symbol)
	}
	if steps[2].depth != 1 {
		t.Fatalf("step 2 depth: got %d, want 1", steps[2].depth)
	}
}

func TestGroupingMultiSiblingWithCaptures(t *testing.T) {
	lang := queryTestLanguage()
	q, err := NewQuery(`((identifier) @id (number) @num)`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	steps := q.patterns[0].steps
	if len(steps) != 3 {
		t.Fatalf("steps: got %d, want 3", len(steps))
	}
	// Verify wildcard root.
	if steps[0].symbol != 0 {
		t.Fatalf("step 0 symbol: got %d, want 0 (wildcard)", steps[0].symbol)
	}
	// Verify captures.
	requireStepHasCapture(t, steps[1])
	requireStepHasCapture(t, steps[2])
}

func TestGroupingMultiSiblingOuterCaptureDoesNotEmitSyntheticRoot(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	q, err := NewQuery(`(((identifier) @id) . (parameter_list)) @pair`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	steps := q.patterns[0].steps
	if len(steps) != 3 {
		t.Fatalf("steps: got %d, want 3", len(steps))
	}
	if !steps[0].synthetic {
		t.Fatal("expected grouped sibling pattern to use a synthetic root step")
	}
	if len(steps[0].captureIDs) != 0 {
		t.Fatalf("synthetic root captureIDs: got %d, want 0", len(steps[0].captureIDs))
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	got := make([]string, 0, len(matches[0].Captures))
	for _, capture := range matches[0].Captures {
		got = append(got, capture.CaptureName+":"+capture.Node.Text(tree.Source()))
	}
	// Pinned C 0.27.1 (C/query.c:2957-2970) attaches an outer group capture to
	// the group's starting step (identifier) without emitting a synthetic root.
	want := []string{"id:main", "pair:main"}
	if !slices.Equal(got, want) {
		t.Fatalf("captures: got %v, want %v", got, want)
	}
}

func TestGroupingMultiSiblingNestedUnderParentMatchesSiblings(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	q, err := NewQuery(`(function_declaration (identifier) ((parameter_list) @params . (block) @body))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	steps := q.patterns[0].steps
	if len(steps) != 4 {
		t.Fatalf("steps: got %d, want 4", len(steps))
	}
	if steps[2].synthetic {
		t.Fatal("nested grouped siblings should be inlined under their parent")
	}
	if steps[2].depth != 1 || steps[3].depth != 1 {
		t.Fatalf("grouped sibling depths: got %d/%d, want 1/1", steps[2].depth, steps[3].depth)
	}
	if !steps[3].anchorBefore {
		t.Fatal("expected internal group anchor before second sibling")
	}

	matches := q.Execute(tree)
	if len(matches) != 1 {
		t.Fatalf("matches: got %d, want 1", len(matches))
	}
	got := make([]string, 0, len(matches[0].Captures))
	for _, capture := range matches[0].Captures {
		got = append(got, capture.CaptureName+":"+capture.Node.Text(tree.Source()))
	}
	want := []string{"params:()", "body:42"}
	if !slices.Equal(got, want) {
		t.Fatalf("captures: got %v, want %v", got, want)
	}
}

func TestGroupingTripleParens(t *testing.T) {
	lang := queryTestLanguage()
	// Triple parens like git_rebase uses: (((a) @cap (b) @cap2) (#set! ...))
	q, err := NewQuery(`(((identifier) @id (number) @num) (#set! "priority" 100))`, lang)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if q.PatternCount() != 1 {
		t.Fatalf("PatternCount: got %d, want 1", q.PatternCount())
	}
	steps := q.patterns[0].steps
	if len(steps) != 3 {
		t.Fatalf("steps: got %d, want 3", len(steps))
	}
	// Wildcard root at depth 0.
	if steps[0].symbol != 0 {
		t.Fatalf("step 0 symbol: got %d, want 0 (wildcard)", steps[0].symbol)
	}
	if steps[0].depth != 0 {
		t.Fatalf("step 0 depth: got %d, want 0", steps[0].depth)
	}
	// Captures present.
	requireStepHasCapture(t, steps[1])
	requireStepHasCapture(t, steps[2])
	// Predicate present.
	if len(q.patterns[0].predicates) != 1 {
		t.Fatalf("predicates: got %d, want 1", len(q.patterns[0].predicates))
	}
}

func TestQuantifiedRootMetadata(t *testing.T) {
	lang := queryTestLanguage()
	for _, source := range []string{"(identifier)+ @id", "(identifier)* @id", "(identifier)? @id"} {
		q, err := NewQuery(source, lang)
		if err != nil {
			t.Fatal(err)
		}
		if q.IsPatternRooted(0) || !q.IsPatternNonLocal(0) {
			t.Fatalf("quantified root %q reported local", source)
		}
	}
}

func TestAnchoredRunWithoutSuccessor(t *testing.T) {
	lang := queryTestLanguage()
	const count = 755
	children := make([]*Node, count)
	fields := make([]FieldID, count)
	source := make([]byte, count*2)
	for i := range children {
		children[i] = leaf(Symbol(1), true, uint32(i*2), uint32(i*2+1))
		source[i*2] = 'a'
		source[i*2+1] = ' '
	}
	tree := NewTree(parent(Symbol(7), true, children, fields), source, lang)
	q, err := NewQuery(`(program (identifier)+ @id . (number) @num)`, lang)
	if err != nil {
		t.Fatal(err)
	}
	if matches := q.Execute(tree); len(matches) != 0 {
		t.Fatalf("unexpected matches: %d", len(matches))
	}
}

func BenchmarkAnchoredRunWithoutSuccessor(b *testing.B) {
	lang := queryTestLanguage()
	children := make([]*Node, 755)
	fields := make([]FieldID, len(children))
	source := make([]byte, len(children)*2)
	for i := range children {
		children[i] = leaf(Symbol(1), true, uint32(i*2), uint32(i*2+1))
		source[i*2] = 'a'
		source[i*2+1] = ' '
	}
	tree := NewTree(parent(Symbol(7), true, children, fields), source, lang)
	q, err := NewQuery(`(program (identifier)+ @id . (number) @num)`, lang)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(q.Execute(tree)) != 0 {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkQuantifiedRootMetadata(b *testing.B) {
	q, err := NewQuery(`(identifier)+ @id`, queryTestLanguage())
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < b.N; i++ {
		if q.IsPatternRooted(0) {
			b.Fatal("quantified root reported local")
		}
	}
}

// Alternation results and quote-led groups (C query.c: every completion of a
// structured alternation arm, and grouped sibling sequences led by a string).
// Symbols of the language used by the alternation-result and quote-led-group
// tests. Each shape reduces one real highlight pattern to a few nodes.
//
// The SQL, Julia, Thrift and Vue tests run on hand-built trees, so their
// expected orders pin this repository's ordering rule, not C output. The
// cgo_harness tests TestParityQueryExactAlternationResults,
// TestParityQueryQuoteLedSiblings and TestParityQueryMatchOrderGuard compare
// the real grammars with pinned C.
const (
	arIdentifier Symbol = iota + 1
	arStatement
	arParameters
	arParameter
	arType
	arWhere
	arCurly
	arOpenBrace
	arCloseBrace
	arComma
	arColon
	arDirectiveValue
	arElement
	arNamespaceDecl
	arNamespaceScope
	arNamespace
	arProgram
	arBlock
	arFunction
	arCall
	arOther
	arArray
	arNumber
	arString
	arTrue
	arFalse
	arOpenBracket
	arCloseBracket
	arNull
)

func alternationResultsLanguage() *Language {
	names := []struct {
		name  string
		named bool
	}{
		{"", false},
		{"identifier", true},
		{"statement", true},
		{"parameters", true},
		{"parameter", true},
		{"type", true},
		{"where_expression", true},
		{"curly_expression", true},
		{"{", false},
		{"}", false},
		{",", false},
		{":", false},
		{"directive_value", true},
		{"element", true},
		{"namespace_declaration", true},
		{"namespace_scope", true},
		{"namespace", true},
		{"program", true},
		{"block", true},
		{"function_declaration", true},
		{"call_expression", true},
		{"other", true},
		{"array", true},
		{"number", true},
		{"string", true},
		{"true", true},
		{"false", true},
		{"[", false},
		{"]", false},
		{"null", true},
	}
	lang := NewLanguage(&LanguageFields{LanguageName: "test_alternation_results", FieldNames: []string{""}})
	for _, n := range names {
		lang.StandaloneFields().SymbolNames = append(lang.symbolNames(), n.name)
		lang.StandaloneFields().SymbolMetadata = append(lang.symbolMetadata(), SymbolMetadata{SymbolName: n.name, Visible: true, Named: n.named})
	}
	return lang
}

// arNode describes a node of a hand-built tree: a leaf carries text, any other
// node carries children.
type arNode struct {
	sym  Symbol
	text string
	kids []arNode
}

func arLeaf(sym Symbol, text string) arNode    { return arNode{sym: sym, text: text} }
func arTree(sym Symbol, kids ...arNode) arNode { return arNode{sym: sym, kids: kids} }

func buildAlternationResultsTree(lang *Language, root arNode) *Tree {
	var src []byte
	var build func(n arNode) *Node
	build = func(n arNode) *Node {
		named := lang.symbolMetadata()[n.sym].Named
		if len(n.kids) == 0 {
			start := uint32(len(src))
			src = append(src, n.text...)
			end := uint32(len(src))
			src = append(src, ' ')
			return leaf(n.sym, named, start, end)
		}
		children := make([]*Node, len(n.kids))
		for i, k := range n.kids {
			children[i] = build(k)
		}
		return parent(n.sym, named, children, make([]FieldID, len(children)))
	}
	rootNode := build(root)
	return NewTree(rootNode, src, lang)
}

func formatAlternationMatch(m QueryMatch, src []byte) string {
	parts := make([]string, len(m.Captures))
	for i, c := range m.Captures {
		parts[i] = fmt.Sprintf("%s=%s@%d", c.CaptureName, c.Node.Text(src), c.Node.StartByte())
	}
	return fmt.Sprintf("p%d[%s]", m.PatternIndex, strings.Join(parts, " "))
}

// alternationResults runs a query through Execute and through a drained
// Exec(...).NextMatch(), requires both to agree, and returns the formatted
// ordered match vector.
func alternationResults(t *testing.T, pattern string, root arNode) []string {
	t.Helper()
	lang := alternationResultsLanguage()
	tree := buildAlternationResultsTree(lang, root)
	q, err := NewQuery(pattern, lang)
	if err != nil {
		t.Fatalf("NewQuery(%q): %v", pattern, err)
	}
	var bulk []string
	for _, m := range q.Execute(tree) {
		bulk = append(bulk, formatAlternationMatch(m, tree.Source()))
	}
	var streamed []string
	cursor := q.Exec(tree.RootNode(), lang, tree.Source())
	for {
		m, ok := cursor.NextMatch()
		if !ok {
			break
		}
		streamed = append(streamed, formatAlternationMatch(m, tree.Source()))
	}
	if !slices.Equal(bulk, streamed) {
		t.Fatalf("Execute and Exec.NextMatch disagree\n  Execute: %q\n  NextMatch: %q", bulk, streamed)
	}
	return bulk
}

func requireAlternationResults(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("matches\n  got:  %q\n  want: %q", got, want)
	}
}

func arSQLParameter(text string) arNode {
	return arTree(arParameter, arTree(arType, arLeaf(arIdentifier, text)))
}

const arSQLQuery = `([
  (statement (type (identifier) @type.builtin))
  (statement (parameters (parameter (type (identifier) @type.builtin))))
] (#match? @type.builtin "^text$"))`

// A structured arm delivers every child match, in the pre-order position of
// the node each finished on; a failed predicate on
// a middle sibling neither ends the arm nor hides the later sibling.
func TestAlternationStructuredArmDeliversEveryCompletionSQL(t *testing.T) {
	stmt := arTree(arStatement,
		arTree(arParameters, arSQLParameter("text"), arSQLParameter("other"), arSQLParameter("text")),
		arTree(arType, arLeaf(arIdentifier, "text")),
	)
	got := alternationResults(t, arSQLQuery, stmt)
	// Source: "text other text text ": the parameters read at 0, 5, 11 and the
	// direct return type at 16.
	requireAlternationResults(t, got, []string{
		"p0[type.builtin=text@0]",
		"p0[type.builtin=text@11]",
		"p0[type.builtin=text@16]",
	})
}

func TestAlternationStructuredArmAdjacentPassingSiblingsSQL(t *testing.T) {
	stmt := arTree(arStatement,
		arTree(arParameters, arSQLParameter("text"), arSQLParameter("text")),
	)
	got := alternationResults(t, arSQLQuery, stmt)
	requireAlternationResults(t, got, []string{
		"p0[type.builtin=text@0]",
		"p0[type.builtin=text@5]",
	})
}

const arJuliaQuery = `(where_expression [(curly_expression (_) @type) (_) @type] .)`

func TestAlternationStructuredArmDeliversEveryCompletionJulia(t *testing.T) {
	where := arTree(arWhere,
		arLeaf(arIdentifier, "x"),
		arTree(arCurly, arLeaf(arOpenBrace, "{"), arLeaf(arIdentifier, "A"), arLeaf(arComma, ","), arLeaf(arIdentifier, "B"), arLeaf(arCloseBrace, "}")),
	)
	got := alternationResults(t, arJuliaQuery, where)
	// "x { A , B } ": the curly node starts at 2, A at 4, B at 8.
	requireAlternationResults(t, got, []string{
		"p0[type={ A , B }@2]",
		"p0[type=A@4]",
		"p0[type=B@8]",
	})
}

func TestAlternationStructuredArmTrailingAnchorJulia(t *testing.T) {
	curly := arTree(arCurly, arLeaf(arOpenBrace, "{"), arLeaf(arIdentifier, "A"), arLeaf(arCloseBrace, "}"))
	// A later named operand ends the curly node's claim on the trailing anchor.
	later := arTree(arWhere, arLeaf(arIdentifier, "x"), curly, arLeaf(arIdentifier, "y"))
	got := alternationResults(t, arJuliaQuery, later)
	requireAlternationResults(t, got, []string{"p0[type=y@8]"})

	// A trailing anonymous token does not take the anchor from the last named child.
	token := arTree(arWhere, arLeaf(arIdentifier, "x"), curly, arLeaf(arComma, ","))
	got = alternationResults(t, arJuliaQuery, token)
	requireAlternationResults(t, got, []string{
		"p0[type={ A }@2]",
		"p0[type=A@4]",
	})
}

const arThriftQuery = `(namespace_declaration
  (namespace_scope) @tag
  [(namespace) @namespace (_ (identifier) @namespace)])`

// The capture made before the alternation appears in every result.
func TestAlternationStructuredArmKeepsPrefixCapturesThrift(t *testing.T) {
	decl := arTree(arNamespaceDecl,
		arLeaf(arNamespaceScope, "s"),
		arTree(arNamespace, arLeaf(arIdentifier, "a"), arLeaf(arIdentifier, "b")),
	)
	got := alternationResults(t, arThriftQuery, decl)
	// "s a b ": scope at 0, namespace at 2, a at 2, b at 4.
	requireAlternationResults(t, got, []string{
		"p0[tag=s@0 namespace=a b@2]",
		"p0[tag=s@0 namespace=a@2]",
		"p0[tag=s@0 namespace=b@4]",
	})
}

func TestAlternationStructuredArmOnlyWildcardParentThrift(t *testing.T) {
	decl := arTree(arNamespaceDecl,
		arLeaf(arNamespaceScope, "s"),
		arTree(arBlock, arLeaf(arIdentifier, "a"), arLeaf(arIdentifier, "b")),
	)
	got := alternationResults(t, arThriftQuery, decl)
	requireAlternationResults(t, got, []string{
		"p0[tag=s@0 namespace=a@2]",
		"p0[tag=s@0 namespace=b@4]",
	})
}

// Two arms that finish with the same captures give one match.
func TestAlternationIdenticalStructuredArmsGiveOneMatch(t *testing.T) {
	stmt := arTree(arStatement, arTree(arType, arLeaf(arIdentifier, "text")))
	got := alternationResults(t, `[(statement (type (identifier) @v)) (statement (type (identifier) @v))]`, stmt)
	requireAlternationResults(t, got, []string{"p0[v=text@0]"})
}

// Different capture names on the same node are different results.
// Pinned C 0.27.1 (C/query.c:1293-1305) inserts root alternation arms sharing
// a symbol and pattern index with strict entry->pattern_index < new_entry.pattern_index,
// so later arms are prepended ahead of earlier arms and emit in reverse arm order.
func TestAlternationStructuredArmsWithDifferentCapturesStaySeparate(t *testing.T) {
	stmt := arTree(arStatement, arTree(arType, arLeaf(arIdentifier, "text")))
	got := alternationResults(t, `[(statement (type (identifier) @a)) (statement (type (identifier) @b))]`, stmt)
	requireAlternationResults(t, got, []string{"p0[b=text@0]", "p0[a=text@0]"})
}

func TestQuoteLedGroupIsSiblingSequenceVue(t *testing.T) {
	const pattern = `(":" . (directive_value) @variable.member)`
	cases := []struct {
		name string
		tree arNode
		want []string
	}{
		{"direct neighbour", arTree(arElement, arLeaf(arColon, ":"), arLeaf(arDirectiveValue, "key")), []string{"p0[variable.member=key@2]"}},
		{"anonymous token between", arTree(arElement, arLeaf(arColon, ":"), arLeaf(arComma, ","), arLeaf(arDirectiveValue, "key")), []string{"p0[variable.member=key@4]"}},
		{"named node between", arTree(arElement, arLeaf(arColon, ":"), arLeaf(arOther, "x"), arLeaf(arDirectiveValue, "key")), nil},
		{"colon last", arTree(arElement, arLeaf(arDirectiveValue, "key"), arLeaf(arColon, ":")), nil},
		{
			"first colon matches, second does not",
			arTree(arElement, arLeaf(arColon, ":"), arLeaf(arDirectiveValue, "key"), arLeaf(arColon, ":"), arLeaf(arOther, "x"), arLeaf(arDirectiveValue, "late")),
			[]string{"p0[variable.member=key@2]"},
		},
		{
			"value in another parent",
			arTree(arProgram, arTree(arElement, arLeaf(arColon, ":")), arTree(arElement, arLeaf(arDirectiveValue, "key"))),
			nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireAlternationResults(t, alternationResults(t, pattern, tc.tree), tc.want)
		})
	}
}

func TestQuoteLedGroupInsideOuterPatternVue(t *testing.T) {
	tree := arTree(arProgram, arTree(arElement, arLeaf(arColon, ":"), arLeaf(arDirectiveValue, "key")))
	got := alternationResults(t, `(element (":" . (directive_value) @v))`, tree)
	requireAlternationResults(t, got, []string{"p0[v=key@2]"})
}

func TestQuoteLedGroupCompiledShape(t *testing.T) {
	lang := alternationResultsLanguage()
	q, err := NewQuery(`(":" . (directive_value) @v)`, lang)
	if err != nil {
		t.Fatal(err)
	}
	steps := q.patterns[0].steps
	if len(steps) != 3 {
		t.Fatalf("steps: got %d, want 3 (group root, colon, value)", len(steps))
	}
	if !steps[0].synthetic || steps[0].depth != 0 {
		t.Errorf("step 0: got synthetic=%v depth=%d, want the synthetic group root at depth 0", steps[0].synthetic, steps[0].depth)
	}
	if steps[1].textMatch != ":" || steps[1].depth != 1 {
		t.Errorf("step 1: got %q at depth %d, want the colon at depth 1", steps[1].textMatch, steps[1].depth)
	}
	if steps[2].depth != 1 || !steps[2].anchorBefore {
		t.Errorf("step 2: got depth %d anchorBefore=%v, want a sibling of the colon with an anchor before it", steps[2].depth, steps[2].anchorBefore)
	}
}

// A string with nothing after it, a capture or a predicate stays one literal.
func TestQuoteLedSingleLiteralStaysOneNode(t *testing.T) {
	lang := alternationResultsLanguage()
	for _, pattern := range []string{`(":")`, `(":" @c)`, `(":" @c (#eq? @c ":"))`} {
		q, err := NewQuery(pattern, lang)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", pattern, err)
		}
		steps := q.patterns[0].steps
		if len(steps) != 1 || steps[0].synthetic || steps[0].textMatch != ":" || steps[0].depth != 0 {
			t.Errorf("%s: got %+v, want one literal step at depth 0", pattern, steps)
		}
	}
	tree := arTree(arElement, arLeaf(arColon, ":"), arLeaf(arDirectiveValue, "key"))
	got := alternationResults(t, `(":" @c (#eq? @c ":"))`, tree)
	requireAlternationResults(t, got, []string{"p0[c=:@0]"})
}

// A structured arm spends the caller's work budget, not a fresh default one.
func TestAlternationStructuredArmSharesCallerBudget(t *testing.T) {
	lang := alternationResultsLanguage()
	var kids []arNode
	for i := 0; i < 18; i++ {
		kids = append(kids, arLeaf(arIdentifier, "x"))
	}
	kids = append(kids, arLeaf(arFunction, "f"))
	tree := buildAlternationResultsTree(lang, arTree(arBlock, kids...))
	q, err := NewQuery(`[(block (identifier) @a (identifier) @b (identifier) @c (function_declaration) @r) (call_expression)]`, lang)
	if err != nil {
		t.Fatal(err)
	}

	full := q.Exec(tree.RootNode(), lang, tree.Source())
	fullCount := 0
	for {
		if _, ok := full.NextMatch(); !ok {
			break
		}
		fullCount++
	}
	if fullCount != 816 {
		t.Fatalf("matches with the default budget: got %d, want 816 (choose 3 of 18)", fullCount)
	}
	if full.DidExceedMatchLimit() {
		t.Fatal("default budget: DidExceedMatchLimit is true")
	}

	limited := q.Exec(tree.RootNode(), lang, tree.Source())
	limited.SetMatchWorkBudget(100)
	limitedCount := 0
	for {
		if _, ok := limited.NextMatch(); !ok {
			break
		}
		limitedCount++
	}
	if !limited.DidExceedMatchLimit() {
		t.Fatal("budget 100: DidExceedMatchLimit is false, the arm did not use the caller's budget")
	}
	if limitedCount >= fullCount {
		t.Fatalf("budget 100: got %d matches, want fewer than %d", limitedCount, fullCount)
	}

	// Verify that a progressive structured-arm query with budget 100 returns
	// genuine bounded partial results (0 < count < full) rather than halting at 0.
	qProg, err := NewQuery(`[(block (identifier) @a (identifier) @b (identifier) @c) (call_expression)]`, lang)
	if err != nil {
		t.Fatal(err)
	}
	progFull := qProg.Exec(tree.RootNode(), lang, tree.Source())
	progFullCount := 0
	for {
		if _, ok := progFull.NextMatch(); !ok {
			break
		}
		progFullCount++
	}
	if progFullCount != 816 {
		t.Fatalf("progressive full matches: got %d, want 816", progFullCount)
	}
	progLimited := qProg.Exec(tree.RootNode(), lang, tree.Source())
	progLimited.SetMatchWorkBudget(100)
	progLimitedCount := 0
	for {
		if _, ok := progLimited.NextMatch(); !ok {
			break
		}
		progLimitedCount++
	}
	if !progLimited.DidExceedMatchLimit() {
		t.Fatal("progressive budget 100: DidExceedMatchLimit is false, want true")
	}
	if progLimitedCount <= 0 || progLimitedCount >= progFullCount {
		t.Fatalf("progressive budget 100: got %d matches, want 0 < count < %d", progLimitedCount, progFullCount)
	}
}

// The tests below hard-code the match order that the pinned C query cursor
// (ts_query_cursor_next_match in lib/src/query.c) returns for the real
// grammar shape each tree reduces; the comment on each test names that shape,
// and TestParityQueryMatchOrderGuard in cgo_harness checks it against C. C
// finishes a match on the node where its last step matched, captured or not,
// or later while a trailing quantifier keeps a waiting state. Matches that
// finish on the same node keep C's state order. Matches with equal captures
// are one match unless the captures are zero-width.

func arJSONArray(items ...arNode) arNode {
	kids := []arNode{arLeaf(arOpenBracket, "[")}
	for i, item := range items {
		if i > 0 {
			kids = append(kids, arLeaf(arComma, ","))
		}
		kids = append(kids, item)
	}
	kids = append(kids, arLeaf(arCloseBracket, "]"))
	return arTree(arArray, kids...)
}

func arJSONWitnessInner() arNode {
	return arJSONArray(arLeaf(arNumber, "1"), arLeaf(arString, `"x"`), arLeaf(arTrue, "true"))
}

// [1,"x",true]: the first arm finishes on the uncaptured (true), after the
// second arm finished on the string.
func TestQueryAlternationOrderFollowsUncapturedTerminal(t *testing.T) {
	got := alternationResults(t, `[(array (number) @n (true)) (array (string) @s)]`, arJSONWitnessInner())
	requireAlternationResults(t, got, []string{
		`p0[s="x"@6]`,
		`p0[n=1@2]`,
	})
}

// [[1,"x",true],false,false]: both arms finish on each (false), so C
// interleaves the arms at each suffix match.
func TestQueryAlternationOrderInterleavesArmsAtSuffix(t *testing.T) {
	tree := arJSONArray(arJSONWitnessInner(), arLeaf(arFalse, "false"), arLeaf(arFalse, "false"))
	got := alternationResults(t, `(array [(array (number) @n (true)) (array (string) @s)] (false) @tail)`, tree)
	requireAlternationResults(t, got, []string{
		`p0[n=1@4 tail=false@23]`,
		`p0[s="x"@8 tail=false@23]`,
		`p0[n=1@4 tail=false@31]`,
		`p0[s="x"@8 tail=false@31]`,
	})
}

// [[1,"x",true],false,false] with an uncaptured suffix: each arm gives one
// match, finished on the last (false).
func TestQueryAlternationEqualCapturesAreOneMatch(t *testing.T) {
	tree := arJSONArray(arJSONWitnessInner(), arLeaf(arFalse, "false"), arLeaf(arFalse, "false"))
	got := alternationResults(t, `(array [(array (number) @n (true)) (array (string) @s)] (false))`, tree)
	requireAlternationResults(t, got, []string{
		`p0[n=1@4]`,
		`p0[s="x"@8]`,
	})
}

// [1,2,"x","y"]: without an alternation, C still orders matches by the node
// each finished on.
func TestQueryMatchOrderFollowsFinishNode(t *testing.T) {
	tree := arJSONArray(arLeaf(arNumber, "1"), arLeaf(arNumber, "2"), arLeaf(arString, `"x"`), arLeaf(arString, `"y"`))
	got := alternationResults(t, `(array (number) @a (string) @b)`, tree)
	requireAlternationResults(t, got, []string{
		`p0[a=1@2 b="x"@10]`,
		`p0[a=2@6 b="x"@10]`,
		`p0[a=1@2 b="y"@16]`,
		`p0[a=2@6 b="y"@16]`,
	})
}

// [1,2,"x"]: two ways to match the uncaptured (number) give the same
// captures, so C returns one match.
func TestQueryUncapturedChoicesGiveOneMatch(t *testing.T) {
	tree := arJSONArray(arLeaf(arNumber, "1"), arLeaf(arNumber, "2"), arLeaf(arString, `"x"`))
	got := alternationResults(t, `(array (number) (string) @b)`, tree)
	requireAlternationResults(t, got, []string{`p0[b="x"@10]`})
}

// [1,2,"x","y"] with a trailing (true)?: the state waiting on (true) keeps
// every match open until the array's last child, so the matches come out by
// first capture, as in guard case R03.
func TestQueryTrailingOptionalOrdersByFirstCapture(t *testing.T) {
	tree := arJSONArray(arLeaf(arNumber, "1"), arLeaf(arNumber, "2"), arLeaf(arString, `"x"`), arLeaf(arString, `"y"`))
	want := []string{
		`p0[a=1@2 b="x"@10]`,
		`p0[a=1@2 b="y"@16]`,
		`p0[a=2@6 b="x"@10]`,
		`p0[a=2@6 b="y"@16]`,
	}
	for _, quantifier := range []string{"?", "*"} {
		got := alternationResults(t, `(array (number) @a (string) @b (true)`+quantifier+`)`, tree)
		requireAlternationResults(t, got, want)
	}
}

// [1,true]: the arm with a skipped (string)? finishes on the array's last
// child, after the other arm finished on (true), as in guard case Q02.
func TestQuerySkippedOptionalFinishesOnLastChild(t *testing.T) {
	tree := arJSONArray(arLeaf(arNumber, "1"), arLeaf(arTrue, "true"))
	got := alternationResults(t, `[(array (number) @a (string)? @b) (array (true) @t)]`, tree)
	requireAlternationResults(t, got, []string{`p0[t=true@6]`, `p0[a=1@2]`})
}

// Equal zero-width captures stay two matches: C skips the duplicate check
// when the first capture starts at or after the last capture ends, as in
// guard cases Z01 and Z02. A capture with width still merges.
func TestQueryEqualZeroWidthCapturesStayTwoMatches(t *testing.T) {
	zero := arJSONArray(arLeaf(arNumber, ""))
	got := alternationResults(t, `[(number) @m (number) @m]`, zero)
	requireAlternationResults(t, got, []string{`p0[m=@2]`, `p0[m=@2]`})

	wide := arJSONArray(arLeaf(arNumber, "1"))
	got = alternationResults(t, `[(number) @m (number) @m]`, wide)
	requireAlternationResults(t, got, []string{`p0[m=1@2]`})
}

// A statement and the call it wraps share a span. C enters the statement
// first, so the match that finishes on it comes first, as in guard case E01.
func TestQueryEqualSpanFinishParentFirst(t *testing.T) {
	tree := arTree(arBlock, arTree(arStatement, arLeaf(arCall, "f()")))
	got := alternationResults(t, `(block [(statement (call_expression) @c) (statement) @s])`, tree)
	requireAlternationResults(t, got, []string{`p0[s=f()@0]`, `p0[c=f()@0]`})
}

// With equal first-capture starts, the match whose first capture is later in
// pre-order comes first: its state had no captures when the other captured,
// so C sorted it first. Guard cases T01 and T02 show both shapes.
func TestQueryEqualFirstCaptureStartLaterCaptureFirst(t *testing.T) {
	// The identifier starts where its statement starts and ends earlier.
	pair := func(name, value string) arNode {
		return arTree(arStatement, arLeaf(arIdentifier, name), arLeaf(arNumber, value))
	}
	tree := arTree(arBlock, pair("a", "1"), pair("b", "2"))
	got := alternationResults(t, `(block [(statement) @p (statement (identifier) @k)] (statement))`, tree)
	requireAlternationResults(t, got, []string{`p0[k=a@0]`, `p0[p=a 1@0]`})

	// The call has the same span as its statement.
	calls := arTree(arBlock, arTree(arStatement, arLeaf(arCall, "f()")), arTree(arStatement, arLeaf(arCall, "h()")))
	got = alternationResults(t, `(block [(statement) @s (statement (call_expression) @c)] (statement))`, calls)
	requireAlternationResults(t, got, []string{`p0[c=f()@0]`, `p0[s=f()@0]`})
}

// [1,2,"x",null,"y"]: the skipped (true)? keeps a waiting state with the
// match's captures, so every match is held until the array's last child,
// also when the later (null)? matched. Guard case A02 shows the same shape.
func TestQuerySkippedOptionalBeforeLastStepHoldsMatch(t *testing.T) {
	tree := arJSONArray(arLeaf(arNumber, "1"), arLeaf(arNumber, "2"), arLeaf(arString, `"x"`), arLeaf(arNull, "null"), arLeaf(arString, `"y"`))
	want := []string{
		`p0[a=1@2 b="x"@10]`,
		`p0[a=1@2 b="y"@23]`,
		`p0[a=2@6 b="x"@10]`,
		`p0[a=2@6 b="y"@23]`,
	}
	for _, quantifier := range []string{"?", "*"} {
		got := alternationResults(t, `(array (number) @a (string) @b (true)`+quantifier+` (null)?)`, tree)
		requireAlternationResults(t, got, want)
	}
}

// Three quantified steps in a row hold the match like one. Guard case M01.
func TestQueryThreeQuantifiedStepsHoldMatch(t *testing.T) {
	tree := arJSONArray(arLeaf(arNumber, "1"), arLeaf(arNumber, "2"), arLeaf(arString, `"x"`), arLeaf(arNull, "null"), arLeaf(arString, `"y"`), arLeaf(arFalse, "false"))
	got := alternationResults(t, `(array (number) @a (string) @b (true)? (null)? (false)?)`, tree)
	requireAlternationResults(t, got, []string{
		`p0[a=1@2 b="x"@10]`,
		`p0[a=1@2 b="y"@23]`,
		`p0[a=2@6 b="x"@10]`,
		`p0[a=2@6 b="y"@23]`,
	})
}

// A captured step after the quantified step ends the hold: the waiting state
// then has fewer captures than the match, so C finishes each match on its
// last node. Guard case B01.
func TestQueryCapturedStepAfterOptionalEndsHold(t *testing.T) {
	tree := arJSONArray(arLeaf(arNumber, "1"), arLeaf(arNumber, "2"), arLeaf(arString, `"x"`), arLeaf(arString, `"y"`))
	got := alternationResults(t, `(array (number) @a (true)? (string) @b)`, tree)
	requireAlternationResults(t, got, []string{
		`p0[a=1@2 b="x"@10]`,
		`p0[a=2@6 b="x"@10]`,
		`p0[a=1@2 b="y"@16]`,
		`p0[a=2@6 b="y"@16]`,
	})
}

func TestQueryPerStepLimitsMatchC(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "test_overflow",
		SymbolNames: []string{
			"", "identifier", "item", "program",
		},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "", Visible: false, Named: false},
			{SymbolName: "identifier", Visible: true, Named: true},
			{SymbolName: "item", Visible: true, Named: true},
			{SymbolName: "program", Visible: true, Named: true},
		},
		FieldNames: []string{"", "f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10"},
		FieldCount: 10,
	})
	src := []byte("ok bad9 bad10")
	idOK := leaf(1, true, 0, 2)
	idBad9 := leaf(1, true, 3, 7)
	idBad10 := leaf(1, true, 8, 13)
	itemOK := parent(2, true, []*Node{idOK}, []FieldID{0})
	itemBad9 := parent(2, true, []*Node{idBad9}, []FieldID{9})
	itemBad10 := parent(2, true, []*Node{idBad10}, []FieldID{10})
	prog := parent(3, true, []*Node{itemOK, itemBad9, itemBad10}, []FieldID{0, 0, 0})
	tree := NewTree(prog, src, lang)

	// 5 captures on one step + 10 negated fields + a predicate on the 5th
	// capture. C drops captures past the third on a step
	// (MAX_STEP_CAPTURE_COUNT 3, C/query.c:27; query_step__add_capture
	// :987-994 silently does nothing when all three slots are taken), so
	// only @c1..@c3 are kept. C likewise keeps only the first eight
	// negated fields (MAX_NEGATED_FIELD_COUNT 8, :28; the parse loop
	// :2732-2735 stores a field id only while count < 8, and the cursor
	// :4306-4319 checks only the stored list), so !f9/!f10 are not
	// checked and both bad9 and bad10 items match. With @c5 dropped,
	// (#eq? @c5 "ok") has no @c5 nodes and passes vacuously, as in
	// go-tree-sitter's EqString fallthrough.
	q, err := NewQuery(`((item !f1 !f2 !f3 !f4 !f5 !f6 !f7 !f8 !f9 !f10) @c1 @c2 @c3 @c4 @c5 (#eq? @c5 "ok"))`, lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}
	matches := q.Execute(tree)
	if len(matches) != 3 {
		t.Fatalf("matches: got %d, want 3", len(matches))
	}
	wantNames := [][]string{
		{"c1=ok", "c2=ok", "c3=ok"},
		{"c1=bad9", "c2=bad9", "c3=bad9"},
		{"c1=bad10", "c2=bad10", "c3=bad10"},
	}
	for i, m := range matches {
		gotNames := make([]string, len(m.Captures))
		for j, c := range m.Captures {
			gotNames[j] = c.CaptureName + "=" + c.Node.Text(src)
		}
		if !slices.Equal(gotNames, wantNames[i]) {
			t.Fatalf("match %d captures: got %v, want %v", i, gotNames, wantNames[i])
		}
	}

	// DisableCapture("c5") removes @c5 from every step
	// (ts_query_disable_capture, C/query.c:3391-3405); @c5 was already
	// dropped by the capture cap, so this changes nothing: the same
	// three matches with @c1..@c3, and (#eq? @c5 ...) still passes
	// vacuously on zero @c5 nodes.
	q.DisableCapture("c5")
	afterDisable := q.Execute(tree)
	if len(afterDisable) != 3 {
		t.Fatalf("after DisableCapture(c5): got %d matches, want 3", len(afterDisable))
	}
	for i, m := range afterDisable {
		if len(m.Captures) != 3 {
			t.Fatalf("after DisableCapture(c5) match %d: got %d captures, want 3", i, len(m.Captures))
		}
		for _, c := range m.Captures {
			if c.CaptureName == "c5" {
				t.Fatalf("after DisableCapture(c5) match %d: got unexpected @c5 capture", i)
			}
		}
	}

	// Four captures on a wildcard root step: C keeps @p1..@p3 only
	// (same :987-994 cap applying to the root step's capture_ids), so
	// @p4 is dropped and the match carries @p1..@p3 plus the child @id.
	qWild, err := NewQuery(`(_ (identifier) @id) @p1 @p2 @p3 @p4`, lang)
	if err != nil {
		t.Fatalf("NewQuery wildcard overflow: %v", err)
	}
	wMatches := qWild.Execute(NewTree(itemOK, src, lang))
	if len(wMatches) != 1 || len(wMatches[0].Captures) != 4 {
		t.Fatalf("wildcard overflow matches: got %+v, want 1 match with 4 captures", wMatches)
	}
	for i, name := range []string{"p1", "p2", "p3"} {
		if wMatches[0].Captures[i].CaptureName != name || wMatches[0].Captures[i].Node != itemOK {
			t.Fatalf("wildcard overflow captures[%d]: got %+v, want %s on itemOK", i, wMatches[0].Captures[i], name)
		}
	}
	if wMatches[0].Captures[3].CaptureName != "id" || wMatches[0].Captures[3].Node != idOK {
		t.Fatalf("wildcard overflow captures[3]: got %+v, want id on idOK", wMatches[0].Captures[3])
	}
}

func TestQueryFieldFallbackExecutionAndOptionalArmPredicate(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName: "test_field_fallback_exec",
		SymbolNames: []string{
			"", "option", "identifier", "string", "block", "call_expression",
		},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "", Visible: false, Named: false},
			{SymbolName: "option", Visible: true, Named: true},
			{SymbolName: "identifier", Visible: true, Named: true},
			{SymbolName: "string", Visible: true, Named: true},
			{SymbolName: "block", Visible: true, Named: true},
			{SymbolName: "call_expression", Visible: true, Named: true},
		},
		FieldNames: []string{"", "option_key"},
		FieldCount: 1,
	})

	src := []byte("alpha")
	id := leaf(2, true, 0, 5)
	opt := parent(1, true, []*Node{id}, []FieldID{1})
	qField, err := NewQuery(`(option key: (identifier) @k)`, lang)
	if err != nil {
		t.Fatalf("NewQuery field fallback: %v", err)
	}
	ms := qField.Execute(NewTree(opt, src, lang))
	if len(ms) != 1 || len(ms[0].Captures) != 1 || ms[0].Captures[0].Node.Text(src) != "alpha" {
		t.Fatalf("field fallback matches = %+v, want alpha", ms)
	}

	// Optional child predicate inside alternation arm allows missing capture when child is absent.
	qOpt, err := NewQuery(`[(block (identifier) @a ((string) @b (#eq? @b "hi"))?) (call_expression) @a]`, lang)
	if err != nil {
		t.Fatalf("NewQuery optional arm pred: %v", err)
	}
	srcNoStr := []byte("x")
	blkNoStr := parent(4, true, []*Node{leaf(2, true, 0, 1)}, []FieldID{0})
	msNoStr := qOpt.Execute(NewTree(blkNoStr, srcNoStr, lang))
	if len(msNoStr) != 1 || len(msNoStr[0].Captures) != 1 || msNoStr[0].Captures[0].Node.Text(srcNoStr) != "x" {
		t.Fatalf("optional absent matches = %+v, want [a=x]", msNoStr)
	}

	srcWithStr := []byte("x hi")
	blkWithStr := parent(4, true, []*Node{leaf(2, true, 0, 1), leaf(3, true, 2, 4)}, []FieldID{0, 0})
	msWithStr := qOpt.Execute(NewTree(blkWithStr, srcWithStr, lang))
	if len(msWithStr) != 1 || len(msWithStr[0].Captures) != 2 || msWithStr[0].Captures[1].Node.Text(srcWithStr) != "hi" {
		t.Fatalf("optional present matches = %+v, want [a=x b=hi]", msWithStr)
	}
}

func TestQuerySubnodeSupertypeAndClonedLanguageAndNestedGroupCapture(t *testing.T) {
	lang := queryTestLanguageWithSupertypes()
	src := []byte("func main() 42")
	id := leaf(1, true, 5, 9)
	params := leaf(13, true, 9, 11)
	blk := leaf(14, true, 12, 14)
	fn := parent(5, true, []*Node{id, params, blk}, []FieldID{1, 5, 2})
	fn.owner.synthetic.supertype |= lang.supertypeBit(16)
	prog := parent(7, true, []*Node{fn}, []FieldID{0})
	tree := NewTree(prog, src, lang)

	// Subnode Exec starting directly on fn must still see fn's hidden supertype (declaration).
	qSuper, err := NewQuery(`(declaration/function_declaration) @decl`, lang)
	if err != nil {
		t.Fatalf("NewQuery supertype: %v", err)
	}
	subMatches := qSuper.ExecuteNode(fn, lang, src)
	if len(subMatches) != 1 || subMatches[0].Captures[0].Node != fn {
		t.Fatalf("subnode supertype matches = %+v, want fn", subMatches)
	}

	// Cloned *Language passed to ExecuteNode / Exec must work without panicking.
	langCopy := queryTestLanguageWithSupertypes()
	clonedMatches := qSuper.ExecuteNode(tree.RootNode(), langCopy, src)
	if len(clonedMatches) != 1 || clonedMatches[0].Captures[0].Node != fn {
		t.Fatalf("cloned lang matches = %+v, want fn", clonedMatches)
	}

	// Nested grouped child with outer capture attaches outer capture to group's first step
	// without shifting public step indices (StepIsDefinite(0, 1) stays true).
	qGrp, err := NewQuery(`(function_declaration ((identifier) @id (parameter_list) @params) @grp)`, lang)
	if err != nil {
		t.Fatalf("NewQuery nested group capture: %v", err)
	}
	if len(qGrp.patterns[0].steps) != 3 {
		t.Fatalf("nested group step count = %d, want 3 (inlined)", len(qGrp.patterns[0].steps))
	}
	if !qGrp.StepIsDefinite(0, 1) {
		t.Fatal("StepIsDefinite(0, 1) = false, want true (identifier step must not shift behind synthetic wildcard)")
	}
	if !qGrp.IsPatternGuaranteedAtStep(0, 1) {
		t.Fatal("IsPatternGuaranteedAtStep(0, 1) = false, want true")
	}
	grpMatches := qGrp.Execute(tree)
	if len(grpMatches) != 1 {
		t.Fatalf("nested group matches = %d, want 1", len(grpMatches))
	}
	var got []string
	for _, c := range grpMatches[0].Captures {
		got = append(got, c.CaptureName+":"+c.Node.Text(src))
	}
	want := []string{"id:main", "grp:main", "params:()"}
	if !slices.Equal(got, want) {
		t.Fatalf("nested group captures = %v, want %v", got, want)
	}
}

func TestQueryNestedAlternativesQuantifiedAndNegatedFieldArms(t *testing.T) {
	lang := queryTestLanguage()

	// 1. Nested alternatives [[(identifier) (number)] (string)] @x must NOT collapse to wildcard.
	src := []byte("foo 123 \"hi\" true false")
	blk := parent(14, true, []*Node{
		leaf(1, true, 0, 3),   // identifier "foo"
		leaf(2, true, 4, 7),   // number "123"
		leaf(15, true, 8, 12), // string "\"hi\""
		leaf(3, true, 13, 17), // true
		leaf(4, true, 18, 23), // false
	}, []FieldID{0, 0, 0, 0, 0})
	tree := NewTree(blk, src, lang)

	qNested, err := NewQuery(`[[(identifier) (number)] (string)] @x`, lang)
	if err != nil {
		t.Fatalf("NewQuery nested alt: %v", err)
	}
	var gotNested []string
	for _, m := range qNested.Execute(tree) {
		for _, c := range m.Captures {
			gotNested = append(gotNested, c.Node.Text(src))
		}
	}
	wantNested := []string{"foo", "123", `"hi"`}
	if !slices.Equal(gotNested, wantNested) {
		t.Fatalf("nested alternatives = %v, want %v (must not match true/false/block)", gotNested, wantNested)
	}

	// 2. Quantified single-step arm [(identifier)+ (string)] @x inside a parent.
	srcQuant := []byte("a b \"s\" true")
	blkQuant := parent(14, true, []*Node{
		leaf(1, true, 0, 1),  // a
		leaf(1, true, 2, 3),  // b
		leaf(15, true, 4, 7), // "s"
		leaf(3, true, 8, 12), // true
	}, []FieldID{0, 0, 0, 0})
	treeQuant := NewTree(blkQuant, srcQuant, lang)

	qQuant, err := NewQuery(`(block [(identifier)+ (string)] @x)`, lang)
	if err != nil {
		t.Fatalf("NewQuery quantified arm: %v", err)
	}
	var gotQuant [][]string
	for _, m := range qQuant.Execute(treeQuant) {
		var row []string
		for _, c := range m.Captures {
			row = append(row, c.Node.Text(srcQuant))
		}
		gotQuant = append(gotQuant, row)
	}
	foundRun := false
	foundStr := false
	for _, row := range gotQuant {
		if slices.Equal(row, []string{"a", "b"}) {
			foundRun = true
		}
		if slices.Equal(row, []string{`"s"`}) {
			foundStr = true
		}
		for _, tok := range row {
			if tok == "true" {
				t.Fatalf("quantified arm matched unrelated node %q in %v", tok, gotQuant)
			}
		}
	}
	if !foundRun || !foundStr {
		t.Fatalf("quantified arm matches = %v, want run [a b] and [\"s\"]", gotQuant)
	}

	// 3. Negated-field single-step arm [(function_declaration !body) (number)] @x.
	srcNeg := []byte("f1{} f2 99")
	fnWithBody := parent(5, true, []*Node{
		leaf(1, true, 0, 2),
		leaf(14, true, 2, 4),
	}, []FieldID{1, 2}) // field 2 = body
	fnNoBody := parent(5, true, []*Node{
		leaf(1, true, 5, 7),
	}, []FieldID{1})
	numLeaf := leaf(2, true, 8, 10)
	progNeg := parent(7, true, []*Node{fnWithBody, fnNoBody, numLeaf}, []FieldID{0, 0, 0})
	treeNeg := NewTree(progNeg, srcNeg, lang)

	qNeg, err := NewQuery(`[(function_declaration !body) (number)] @x`, lang)
	if err != nil {
		t.Fatalf("NewQuery negated-field arm: %v", err)
	}
	var gotNeg []string
	for _, m := range qNeg.Execute(treeNeg) {
		gotNeg = append(gotNeg, m.Captures[0].Node.Text(srcNeg))
	}
	wantNeg := []string{"f2", "99"}
	if !slices.Equal(gotNeg, wantNeg) {
		t.Fatalf("negated-field arm = %v, want %v", gotNeg, wantNeg)
	}
}

func TestQueryDefaultWorkBudgetAndLimitProbePreservesExhaustion(t *testing.T) {
	lang := alternationResultsLanguage()

	// 1. Default Exec (no explicit SetMatchWorkBudget) must enforce the 1M default bound.
	var kids []arNode
	for i := 0; i < 30; i++ {
		kids = append(kids, arLeaf(arIdentifier, "x"))
	}
	kids = append(kids, arLeaf(arFunction, "f"))
	bigTree := buildAlternationResultsTree(lang, arTree(arBlock, kids...))
	qCombo, err := NewQuery(`(block (identifier) @a (identifier) @b (identifier) @c (identifier) @d (identifier) @e (function_declaration) @r)`, lang)
	if err != nil {
		t.Fatalf("NewQuery combo: %v", err)
	}
	defCur := qCombo.Exec(bigTree.RootNode(), lang, bigTree.Source())
	for {
		if _, ok := defCur.NextMatch(); !ok {
			break
		}
	}
	if !defCur.DidExceedMatchLimit() {
		t.Fatal("default Exec work budget did not trigger DidExceedMatchLimit on combinatorial query")
	}

	// 2. When SetMaxMatches(n) hits work-budget exhaustion during the +1 probe
	// (nextMatchRaw returns ok=false while setting didExceedMatchLim=true),
	// DidExceedMatchLimit must remain true rather than being cleared to false.
	var secondBlockKids []arNode
	for i := 0; i < 18; i++ {
		secondBlockKids = append(secondBlockKids, arLeaf(arIdentifier, "x"))
	}
	probeTree := buildAlternationResultsTree(lang, arTree(arProgram,
		arTree(arBlock, arLeaf(arIdentifier, "hit")),
		arTree(arBlock, secondBlockKids...),
	))
	qProbe, err := NewQuery(`
		(block (identifier) @hit (#eq? @hit "hit"))
		(block (identifier) @a (identifier) @b (identifier) @c (function_declaration) @r)
	`, lang)
	if err != nil {
		t.Fatalf("NewQuery probe: %v", err)
	}
	probeCur := qProbe.Exec(probeTree.RootNode(), lang, probeTree.Source())
	probeCur.SetMaxMatches(1)
	probeCur.SetMatchWorkBudget(80)
	gotCount := 0
	for {
		if _, ok := probeCur.NextMatch(); !ok {
			break
		}
		gotCount++
	}
	if gotCount != 1 {
		t.Fatalf("probe test got %d matches, want 1", gotCount)
	}
	if !probeCur.DidExceedMatchLimit() {
		t.Fatal("DidExceedMatchLimit cleared to false when +1 probe hit work-budget exhaustion")
	}

	// 3. Traversing many unrelated nodes before a simple match must not exhaust
	// a small work budget when no combinatorial blowup occurs.
	var unrelatedKids []arNode
	for i := 0; i < 500; i++ {
		unrelatedKids = append(unrelatedKids, arLeaf(arNumber, "1"))
	}
	unrelatedKids = append(unrelatedKids, arLeaf(arIdentifier, "target"))
	wideSimpleTree := buildAlternationResultsTree(lang, arTree(arBlock, unrelatedKids...))
	qSimple, err := NewQuery(`(identifier) @id`, lang)
	if err != nil {
		t.Fatalf("NewQuery simple: %v", err)
	}
	simpleCur := qSimple.Exec(wideSimpleTree.RootNode(), lang, wideSimpleTree.Source())
	simpleCur.SetMatchWorkBudget(5)
	var simpleGot []string
	for {
		m, ok := simpleCur.NextMatch()
		if !ok {
			break
		}
		simpleGot = append(simpleGot, m.Captures[0].Node.Text(wideSimpleTree.Source()))
	}
	if !slices.Equal(simpleGot, []string{"target"}) {
		t.Fatalf("simple query after 500 unrelated nodes with budget=5 got %v, want [target]", simpleGot)
	}
	if simpleCur.DidExceedMatchLimit() {
		t.Fatal("simple query after 500 unrelated nodes set DidExceedMatchLimit=true, want false")
	}
}

func TestQueryNineSupertypesAndMismatchedLanguageNamedness(t *testing.T) {
	// 1. Subnode Exec with >=9 active supertype bits must not truncate the 9th/10th bit.
	superLang := NewLanguage(&LanguageFields{
		LanguageName:        "many_supers",
		SymbolNames:         make([]string, 13),
		SymbolMetadata:      make([]SymbolMetadata, 13),
		SupertypeMapSlices:  make([][2]uint16, 13),
		SupertypeMapEntries: []Symbol{2},
	})
	superLang.symbolNames()[1] = "program"
	superLang.symbolMetadata()[1] = SymbolMetadata{SymbolName: "program", Visible: true, Named: true}
	superLang.symbolNames()[2] = "identifier"
	superLang.symbolMetadata()[2] = SymbolMetadata{SymbolName: "identifier", Visible: true, Named: true}
	for i := 3; i <= 12; i++ {
		name := fmt.Sprintf("super_%d", i-2)
		superLang.symbolNames()[i] = name
		superLang.symbolMetadata()[i] = SymbolMetadata{SymbolName: name, Visible: false, Named: true, Supertype: true}
		superLang.StandaloneFields().SupertypeSymbols = append(superLang.supertypeSymbols(), Symbol(i))
		superLang.supertypeMapSlices()[i] = [2]uint16{0, 1}
	}
	idNode := leaf(2, true, 0, 1)
	for i := 3; i <= 12; i++ {
		idNode.owner.synthetic.supertype |= superLang.supertypeBit(Symbol(i))
	}
	src := []byte("x")
	for _, pat := range []string{"(super_9/identifier) @s", "(super_10/identifier) @s"} {
		qSup, err := NewQuery(pat, superLang)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", pat, err)
		}
		ms := qSup.ExecuteNode(idNode, superLang, src)
		if len(ms) != 1 || ms[0].Captures[0].Node != idNode {
			t.Fatalf("subnode ExecuteNode(%q) = %+v, want 1 match on idNode", pat, ms)
		}
	}

	// 2. Mismatched *Language: named identifier at ID 1 in langA must NOT match
	// anonymous "+" at ID 1 in langB, and must remap to langB's named identifier at ID 3.
	langA := NewLanguage(&LanguageFields{
		LanguageName: "lang_a",
		SymbolNames:  []string{"", "identifier", "program"},
		SymbolMetadata: []SymbolMetadata{
			{},
			{SymbolName: "identifier", Visible: true, Named: true},
			{SymbolName: "program", Visible: true, Named: true},
		},
	})
	langB := NewLanguage(&LanguageFields{
		LanguageName: "lang_b",
		SymbolNames:  []string{"", "+", "program", "identifier"},
		SymbolMetadata: []SymbolMetadata{
			{},
			{SymbolName: "+", Visible: true, Named: false},
			{SymbolName: "program", Visible: true, Named: true},
			{SymbolName: "identifier", Visible: true, Named: true},
		},
	})
	langC := NewLanguage(&LanguageFields{
		LanguageName: "lang_c",
		SymbolNames:  []string{"", "+", "program"},
		SymbolMetadata: []SymbolMetadata{
			{},
			{SymbolName: "+", Visible: true, Named: false},
			{SymbolName: "program", Visible: true, Named: true},
		},
	})

	qA, err := NewQuery(`(identifier) @id`, langA)
	if err != nil {
		t.Fatalf("NewQuery langA: %v", err)
	}

	srcB := []byte("+ x")
	plusB := leaf(1, false, 0, 1)
	identB := leaf(3, true, 2, 3)
	rootB := parent(2, true, []*Node{plusB, identB}, []FieldID{0, 0})
	msB := qA.ExecuteNode(rootB, langB, srcB)
	if len(msB) != 1 || msB[0].Captures[0].Node != identB {
		t.Fatalf("mismatched langB matches = %+v, want only identB (must not match anonymous + at ID 1)", msB)
	}

	srcC := []byte("+")
	rootC := parent(2, true, []*Node{leaf(1, false, 0, 1)}, []FieldID{0})
	if msC := qA.ExecuteNode(rootC, langC, srcC); len(msC) != 0 {
		t.Fatalf("mismatched langC matches = %+v, want 0", msC)
	}

	// Synthetic node with contradictory isNamed=false on langA's named symbol 1.
	badAnon := parent(2, true, []*Node{leaf(1, false, 0, 1)}, []FieldID{0})
	if msBad := qA.ExecuteNode(badAnon, langA, []byte("x")); len(msBad) != 0 {
		t.Fatalf("anonymous synthetic node carrying named symbol ID matched (identifier): %+v", msBad)
	}

	// Unknown anonymous literals lower to SymNeverMatch and must NEVER match
	// a contradictory-namedness node (sentinel must not equal sentinel).
	for _, pat := range []string{`"nonexistent_literal" @x`, `(program "nonexistent_literal" @x)`} {
		qUnk, err := NewQuery(pat, langA)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", pat, err)
		}
		if ms := qUnk.ExecuteNode(badAnon, langA, []byte("x")); len(ms) != 0 {
			t.Fatalf("unknown literal %q matched contradictory-namedness node: %+v", pat, ms)
		}
	}
}
