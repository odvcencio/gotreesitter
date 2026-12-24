package grammargen

import (
	"strings"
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

// splatGrammar has the shape of HCL's attribute splat: in `a.*.b` the
// attribute `.b` can belong to the splat's repeat or to the term as a whole.
func splatGrammar(wrap func(int, *Rule) *Rule) *Grammar {
	g := NewGrammar("splat")
	g.Define("source_file", Sym("_term"))
	g.Define("_term", Choice(
		Sym("identifier"),
		Seq(Sym("_term"), Sym("get_attr")),
		Seq(Sym("_term"), Sym("splat")),
	))
	g.Define("get_attr", Seq(Str("."), Sym("identifier")))
	g.Define("splat", wrap(0, Seq(Str(".*"), Repeat(Sym("get_attr")))))
	g.Define("identifier", Pat(`[a-z]+`))
	return g
}

// TestRepeatAssociativity checks that the associativity of a rule that ends in
// a repeat decides who takes the next item: right keeps it in the repeat, left
// ends the rule first. Without associativity the conflict is an error. The
// trees and the error are those of tree-sitter 0.27.1.
func TestRepeatAssociativity(t *testing.T) {
	for _, tc := range []struct {
		name string
		wrap func(int, *Rule) *Rule
		want string
	}{
		{"right", PrecRight, "(source_file (identifier) (splat (get_attr (identifier)) (get_attr (identifier))))"},
		{"left", PrecLeft, "(source_file (identifier) (splat) (get_attr (identifier)) (get_attr (identifier)))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkTrees(t, func() *Grammar { return splatGrammar(tc.wrap) }, []builderTreeCase{
				{"a", "(source_file (identifier))"},
				{"a.*", "(source_file (identifier) (splat))"},
				{"a.*.b.c", tc.want},
			})
		})
	}
	_, err := GenerateLanguage(splatGrammar(Prec))
	if err == nil || !strings.Contains(err.Error(), "Unresolved conflict") {
		t.Errorf("no associativity: error %v, want an unresolved conflict", err)
	}
}
