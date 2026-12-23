package grammargen

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// TestHiddenStringTokenAliasPreservesTerminalAliasSequence checks that a
// hidden immediate token shows under its alias, also when another token of the
// grammar has the same text.
func TestHiddenStringTokenAliasPreservesTerminalAliasSequence(t *testing.T) {
	g := NewGrammar("test_hidden_string_token_alias")
	g.Define("source_file", Choice(
		Seq(Str("a"), Alias(Sym("_immediate_quest"), "?", false)),
		Seq(Str("b"), Sym("_quest")),
	))
	g.Define("_quest", Str("?"))
	g.Define("_immediate_quest", ImmToken(Str("?")))
	g.SetExtras(Pat(`\s`))

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	for _, src := range []string{"a?", "b ?"} {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		root := tree.RootNode()
		if root.HasError() || root.ChildCount() != 2 {
			t.Fatalf("%q: %s with %d children, want two and no error", src, root.SExpr(lang), root.ChildCount())
		}
		if quest := root.Child(1); quest.Type(lang) != "?" || quest.IsNamed() {
			t.Errorf("%q: the second child is %q (named %v), want an anonymous ?", src, quest.Type(lang), quest.IsNamed())
		}
	}
	// The immediate token does not match after a space.
	tree, err := gotreesitter.NewParser(lang).Parse([]byte("a ?"))
	if err != nil {
		t.Fatal(err)
	}
	if !tree.RootNode().HasError() {
		t.Errorf("a space before the immediate token gives no error: %s", tree.RootNode().SExpr(lang))
	}
}
