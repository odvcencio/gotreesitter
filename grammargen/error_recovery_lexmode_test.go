package grammargen

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestGeneratedErrorModeRecognizesNonInitialPunctuation(t *testing.T) {
	g := NewGrammar("error_mode_punctuation")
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
	src := []byte("@if ( 7 + - )\n@load packages/dep\n@endif\n")
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	root := tree.RootNode()
	if !root.HasError() {
		t.Fatalf("expected error tree for malformed @if, got %s", root.SExpr(lang))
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
