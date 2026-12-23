package grammargen

import (
	"context"
	"reflect"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestGeneratedErrorModeRecognizesNonInitialPunctuation(t *testing.T) {
	g := NewGrammar("error_mode_punctuation")
	g.SeparateErrorLexMode = true
	g.Define("source_file", Seq(Str("start"), Str("="), Sym("identifier"), Str(";")))
	g.Define("identifier", Pat("[a-z]+"))
	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatal(err)
	}
	tok := gotreesitter.NewLexer(lang.LexStates, []byte("=")).Next(lang.LexModes[0].LexStateIndex())
	if tok.Symbol == 0 || lang.SymbolNames[tok.Symbol] != "=" || tok.StartByte != 0 || tok.EndByte != 1 {
		t.Fatalf("error mode lost a non-initial terminal: %+v", tok)
	}
	initial := gotreesitter.NewLexer(lang.LexStates, []byte("=")).Next(lang.LexModes[1].LexStateIndex())
	if initial.Symbol != 0 {
		t.Fatalf("recovery punctuation widened the initial mode: %+v", initial)
	}
}

func TestErrorRecoveryLexModeExcludesContextualPatterns(t *testing.T) {
	initial := lexModeSpec{validSymbols: map[int]bool{1: true}}
	terminals := []TerminalPattern{
		{SymbolID: 1, Rule: Pat("[a-z]+")},
		{SymbolID: 2, Rule: Str("=")},
		{SymbolID: 3, Rule: Pat("[^`]*")},
		{SymbolID: 4, Rule: Str("\""), Immediate: true},
		{SymbolID: 5, Rule: Str("")},
	}
	mode := errorRecoveryLexMode(initial, terminals)
	if want := map[int]bool{1: true, 2: true}; !reflect.DeepEqual(mode.validSymbols, want) {
		t.Fatalf("recovery symbols=%v, want %v", mode.validSymbols, want)
	}
	if len(initial.validSymbols) != 1 {
		t.Fatal("recovery construction mutated the initial mode")
	}
	if mode.skipWhitespace {
		t.Fatal("recovery introduced whitespace skipping into a grammar without extras")
	}
}

func TestMissingRecoveryLexModeRetainsColon(t *testing.T) {
	const identifier, colon, equal, tokenCount = 1, 2, 3, 4
	tables := &LRTables{
		StateCount: 3,
		ActionTable: map[int]map[int][]lrAction{
			0: {identifier: {{kind: lrShift, state: 1}}},
			1: {colon: {{kind: lrShift, state: 2}}, equal: {{kind: lrShift, state: 2}}},
		},
	}
	ng := &NormalizedGrammar{Symbols: []SymbolInfo{{Name: "end"}, {Name: "identifier"}, {Name: ":"}, {Name: "="}}}
	lookaheads := buildLexModeMissingRecoveryTokensFunc(context.Background(), tables, tokenCount, nil, nil, ng, nil, ":")
	if got, want := lookaheads(0), []int{colon}; !reflect.DeepEqual(got, want) {
		t.Fatalf("recovery lookaheads=%v, want %v", got, want)
	}
}

func TestDefaultErrorRecoveryLexModePreservesFollowingDirective(t *testing.T) {
	// Models tree-sitter-zeek #2132: after `@if ( 7 + -`, `)` is only shifted
	// after reducing `expr -> - expr` (2 children) and `expr -> expr + expr`
	// (3 children), which pops past the unary `-` state. Without non-initial
	// fixed terminals in error-recovery mode (LexModes[0]), lexing `)` fails in
	// both the current state and LexModes[0], so missing-token recovery receives
	// ERROR instead of `)` and swallows the following `@load` directive into expr.
	g := NewGrammar("preproc_if_recovery")
	g.SetExtras(Pat(`[ \t]+`), Sym("nl"))
	g.Define("source_file", Repeat(Sym("decl")))
	g.Define("decl", Sym("preproc_directive"))
	g.Define("preproc_directive", Choice(
		Seq(Str("@if"), Str("("), Sym("expr"), Str(")")),
		Seq(Str("@load"), Sym("file")),
		Str("@endif"),
	))
	g.Define("expr", Choice(
		PrecLeft(1, Seq(Sym("expr"), Str("+"), Sym("expr"))),
		PrecLeft(2, Seq(Sym("expr"), Str("/"), Sym("expr"))),
		PrecRight(3, Seq(Str("-"), Sym("expr"))),
		Sym("integer"),
		Sym("id"),
	))
	g.Define("file", Pat(`[^ \t\r\n]+`))
	g.Define("id", Pat(`[A-Za-z_][A-Za-z_0-9]*`))
	g.Define("integer", Pat(`[0-9]+`))
	g.Define("nl", Pat(`\r?\n`))

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatal(err)
	}
	if tok := gotreesitter.NewLexer(lang.LexStates, []byte(")")).Next(lang.LexModes[1].LexStateIndex()); tok.Symbol != 0 {
		t.Fatalf("error-recovery punctuation widened the initial parse state: %+v", tok)
	}

	src := []byte("@if ( 7 + - )\n@load packages/dep\n@endif\n")
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	root := tree.RootNode()
	if !root.HasError() {
		t.Fatalf("expected error tree for malformed @if, got %s", root.SExpr(lang))
	}

	// Compare against the tree-sitter table builder on the same grammar.
	ref := NewGrammar("preproc_if_recovery")
	*ref = *g
	ref.TableBuilder = TableBuilderTreeSitter
	refLang, err := GenerateLanguage(ref)
	if err != nil {
		t.Fatal(err)
	}
	refTree, err := gotreesitter.NewParser(refLang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := root.SExpr(lang), refTree.RootNode().SExpr(refLang); got != want {
		t.Fatalf("default recovery tree = %s, want %s", got, want)
	}

	var decls []*gotreesitter.Node
	for i := 0; i < root.NamedChildCount(); i++ {
		if ch := root.NamedChild(i); ch.Type(lang) == "decl" {
			decls = append(decls, ch)
		}
	}
	if len(decls) != 3 {
		t.Fatalf("got %d decls, want 3 (full tree: %s)", len(decls), root.SExpr(lang))
	}
	if got := string(src[decls[1].StartByte():decls[1].EndByte()]); got != "@load packages/dep" {
		t.Fatalf("second decl = %q, want %q (full tree: %s)", got, "@load packages/dep", root.SExpr(lang))
	}
	if got := decls[1].SExpr(lang); got != "(decl (preproc_directive (file)))" {
		t.Fatalf("second decl sexpr = %s, want (decl (preproc_directive (file)))", got)
	}
}
