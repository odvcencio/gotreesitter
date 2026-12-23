package grammargen

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestParseExplicitZeroOptionalBlankStillShiftsConcreteBranch(t *testing.T) {
	g := NewGrammar("explicit_zero_optional_blank")
	g.Rules["program"] = Seq(Sym("wrapped"), Str("!"))
	g.Rules["wrapped"] = PrecRight(0, Seq(Str("a"), Choice(Sym("block"), Blank())))
	g.Rules["block"] = Seq(Str("{"), Str("}"))
	g.RuleOrder = []string{"program", "wrapped", "block"}

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse([]byte("a{}!"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if tree.RootNode().HasError() {
		t.Fatalf("parse has error: %s", tree.ParseRuntime().Summary())
	}
}

// TestHiddenRuleKeepsItsPrecedence checks that a hidden rule with one child keeps
// its precedence. _app and compound compete with precedence 7 and left
// associativity; tree-sitter reduces _app before "&", so no compound appears.
func TestHiddenRuleKeepsItsPrecedence(t *testing.T) {
	g := NewGrammar("hidden_passthrough_precedence")
	g.Define("source_file", Sym("_apps"))
	g.Define("_apps", PrecLeft(0, Choice(
		Seq(Sym("_app"), Repeat(Seq(Str(","), Sym("_app")))),
		Seq(Sym("_app"), Repeat(Seq(Str("&"), Sym("_app")))),
	)))
	g.Define("_app", PrecLeft(7, Choice(
		Sym("_atom"), Sym("compound"), Seq(Sym("_atom"), Str("("), Str(")")),
	)))
	g.Define("_atom", Sym("identifier"))
	g.Define("compound", PrecLeft(7, Seq(Sym("_atom"), Repeat1(Seq(Str("&"), Sym("_atom"))))))
	g.Define("identifier", Pat(`[A-Z]`))
	lang := mustGenerate(t, g)
	for src, want := range map[string]string{
		"A":     "(source_file (identifier))",
		"A&B":   "(source_file (identifier) (identifier))",
		"A,B":   "(source_file (identifier) (identifier))",
		"A&B&C": "(source_file (identifier) (identifier) (identifier))",
	} {
		root := mustParseClean(t, lang, src)
		if got := root.SExpr(lang); got != want || root.ChildCount() != len(src) {
			t.Errorf("%q: %s with %d children, want %s with %d", src, got, root.ChildCount(), want, len(src))
		}
	}
}
