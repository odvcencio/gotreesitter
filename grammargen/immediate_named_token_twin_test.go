package grammargen

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// immediateTwinGrammar mirrors the Swift shape that regressed: a named
// token.immediate() terminal whose body is one exact string, plus an anonymous
// string literal with the same text. Both terminals are valid in the parser
// state after `identifier`, so the lexer must decide which one the DFA accepts
// for a byte-adjacent `?`.
//
// The C lexer enters the immediate lex state when no layout precedes the
// token, so it accepts `_immediate_quest` there. grammargen must reach the
// same decision.
func immediateTwinGrammar() *Grammar {
	g := NewGrammar("immediate_named_token_twin")
	g.Define("source_file", Repeat1(Sym("_item")))
	g.Define("_item",
		Choice(
			Sym("optional_type"),
			Sym("ternary"),
		))
	g.Define("optional_type",
		Seq(
			Sym("identifier"),
			Repeat1(
				Alias(Sym("_immediate_quest"), "?", false),
			),
		))
	g.Define("ternary",
		Seq(
			Sym("identifier"),
			Str("?"),
			Sym("identifier"),
			Str(":"),
			Sym("identifier"),
		))
	g.Define("_immediate_quest", ImmToken(Str("?")))
	g.Define("identifier", Pat("[a-z]+"))
	g.SetExtras(Pat(`\s+`))
	return g
}

// TestNamedImmediateStringTokenWinsOverPlainTwin pins the lexical decision for
// a named string-bodied token.immediate() terminal that shares its text with an
// anonymous string literal. Without the specificity bonus the anonymous literal
// wins the same-span DFA tie, the parser has no action for it, and a bare
// optional such as Swift's `var opt: Int?` parses with an ERROR.
func TestNamedImmediateStringTokenWinsOverPlainTwin(t *testing.T) {
	lang, err := GenerateLanguage(immediateTwinGrammar())
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse([]byte("a?"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()

	root := tree.RootNode()
	got := root.SExpr(lang)
	if root.HasError() {
		t.Fatalf("byte-adjacent optional parsed with an error: %s", got)
	}
	want := "(source_file (optional_type (identifier)))"
	if got != want {
		t.Fatalf("SExpr = %s, want %s", got, want)
	}
}

// TestNamedImmediateStringTokenKeepsTernaryReachable verifies that the
// specificity bonus does not steal the anonymous literal from the state where
// the parser really wants it.
func TestNamedImmediateStringTokenKeepsTernaryReachable(t *testing.T) {
	lang, err := GenerateLanguage(immediateTwinGrammar())
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse([]byte("a ? b : c"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()

	root := tree.RootNode()
	got := root.SExpr(lang)
	if root.HasError() {
		t.Fatalf("spaced ternary parsed with an error: %s", got)
	}
	want := "(source_file (ternary (identifier) (identifier) (identifier)))"
	if got != want {
		t.Fatalf("SExpr = %s, want %s", got, want)
	}
}
