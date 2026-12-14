package grammargen

import (
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

type inlinePatternAliasParseResult struct {
	root *gotreesitter.Node
	lang *gotreesitter.Language
	src  string
}

func inlinePatternAliasParse(t *testing.T, g *Grammar, src string) inlinePatternAliasParseResult {
	t.Helper()
	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	type outcome struct {
		tree *gotreesitter.Tree
		err  error
	}
	ch := make(chan outcome, 1)
	go func() {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
		ch <- outcome{tree, err}
	}()
	select {
	case out := <-ch:
		if out.err != nil {
			t.Fatalf("parse %q: %v", src, out.err)
		}
		return inlinePatternAliasParseResult{root: out.tree.RootNode(), lang: lang, src: src}
	case <-time.After(30 * time.Second):
		t.Fatalf("parse %q timed out", src)
	}
	return inlinePatternAliasParseResult{}
}

func inlinePatternAliasNodeCounts(res inlinePatternAliasParseResult) map[string]int {
	counts := make(map[string]int)
	var walk func(n *gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		counts[n.Type(res.lang)]++
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(res.root)
	return counts
}

func inlinePatternAliasTextForType(res inlinePatternAliasParseResult, typ string) []string {
	var texts []string
	var walk func(n *gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		if n.Type(res.lang) == typ {
			texts = append(texts, n.Text([]byte(res.src)))
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(res.root)
	return texts
}

func TestInlinePatternAliasDoesNotLeak(t *testing.T) {
	t.Run("mixed aliased and bare", func(t *testing.T) {
		g := NewGrammar("inline_pattern_alias_mixed")
		g.Define("root", Seq(
			Alias(Pat("[0-9]"), "left", true),
			Str(":"),
			Pat("[0-9]"),
		))

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		// Base pattern symbol must stay invisible/anonymous; the alias
		// lives only at child position 0.
		var rootProd *Production
		for i := range ng.Productions {
			if ng.Symbols[ng.Productions[i].LHS].Name == "root" && len(ng.Productions[i].RHS) == 3 {
				rootProd = &ng.Productions[i]
				break
			}
		}
		if rootProd == nil {
			t.Fatalf("root production with 3 RHS symbols not found: %+v", ng.Productions)
		}
		base := ng.Symbols[rootProd.RHS[0]]
		if base.Visible || base.Named {
			t.Fatalf("pattern base symbol = %+v, want invisible anonymous", base)
		}
		if len(rootProd.Aliases) != 1 || rootProd.Aliases[0].ChildIndex != 0 || rootProd.Aliases[0].Name != "left" || !rootProd.Aliases[0].Named {
			t.Fatalf("root production aliases = %+v, want single left alias at child 0", rootProd.Aliases)
		}
		if ng.Symbols[rootProd.RHS[2]] != base {
			t.Fatalf("second pattern occurrence should share invisible base symbol, got %+v vs %+v", ng.Symbols[rootProd.RHS[2]], base)
		}

		res := inlinePatternAliasParse(t, g, "1:2")
		if res.root.HasError() {
			t.Fatalf("parse 1:2 produced ERROR: %s", res.root.SExpr(res.lang))
		}
		counts := inlinePatternAliasNodeCounts(res)
		if counts["left"] != 1 {
			t.Fatalf("left count = %d, want 1; sexpr=%s counts=%v", counts["left"], res.root.SExpr(res.lang), counts)
		}
		if texts := inlinePatternAliasTextForType(res, "left"); len(texts) != 1 || texts[0] != "1" {
			t.Fatalf("left texts = %v, want [1]", texts)
		}
		if counts[":"] != 1 {
			t.Fatalf("delimiter : count = %d, want 1; sexpr=%s", counts[":"], res.root.SExpr(res.lang))
		}

		empty := inlinePatternAliasParse(t, g, "")
		if !empty.root.HasError() {
			t.Fatalf("empty input should produce ERROR, got %s", empty.root.SExpr(empty.lang))
		}
	})

	t.Run("two different aliases", func(t *testing.T) {
		g := NewGrammar("inline_pattern_alias_two")
		g.Define("root", Seq(
			Alias(Pat("[0-9]"), "left", true),
			Str(":"),
			Alias(Pat("[0-9]"), "right", true),
		))
		res := inlinePatternAliasParse(t, g, "1:2")
		if res.root.HasError() {
			t.Fatalf("parse 1:2 produced ERROR: %s", res.root.SExpr(res.lang))
		}
		counts := inlinePatternAliasNodeCounts(res)
		if counts["left"] != 1 || counts["right"] != 1 {
			t.Fatalf("left/right counts = %d/%d, want 1/1; sexpr=%s", counts["left"], counts["right"], res.root.SExpr(res.lang))
		}
		if texts := inlinePatternAliasTextForType(res, "left"); len(texts) != 1 || texts[0] != "1" {
			t.Fatalf("left texts = %v, want [1]", texts)
		}
		if texts := inlinePatternAliasTextForType(res, "right"); len(texts) != 1 || texts[0] != "2" {
			t.Fatalf("right texts = %v, want [2]", texts)
		}
	})

	t.Run("identical aliases promote", func(t *testing.T) {
		g := NewGrammar("inline_pattern_alias_identical")
		g.Define("root", Seq(
			Alias(Pat("[0-9]"), "left", true),
			Str(":"),
			Alias(Pat("[0-9]"), "left", true),
		))
		res := inlinePatternAliasParse(t, g, "1:2")
		if res.root.HasError() {
			t.Fatalf("parse 1:2 produced ERROR: %s", res.root.SExpr(res.lang))
		}
		counts := inlinePatternAliasNodeCounts(res)
		if counts["left"] != 2 {
			t.Fatalf("left count = %d, want 2 for uniform alias; sexpr=%s", counts["left"], res.root.SExpr(res.lang))
		}
	})

	t.Run("ordinary unaliased control", func(t *testing.T) {
		g := NewGrammar("inline_pattern_alias_control")
		g.Define("root", Seq(
			Pat("[0-9]"),
			Str(":"),
			Pat("[0-9]"),
		))
		res := inlinePatternAliasParse(t, g, "1:2")
		if res.root.HasError() {
			t.Fatalf("parse 1:2 produced ERROR: %s", res.root.SExpr(res.lang))
		}
		counts := inlinePatternAliasNodeCounts(res)
		if counts["left"] != 0 {
			t.Fatalf("unaliased control leaked left count %d; sexpr=%s", counts["left"], res.root.SExpr(res.lang))
		}
		if counts[":"] != 1 {
			t.Fatalf("delimiter : count = %d, want 1; sexpr=%s", counts[":"], res.root.SExpr(res.lang))
		}
	})
}
