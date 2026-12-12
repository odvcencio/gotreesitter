package grammargen

import (
	"strings"
	"testing"
)

func TestInlineStartRule(t *testing.T) {
	t.Run("one rule narrow", func(t *testing.T) {
		g := NewGrammar("inline_start_one")
		g.Define("root", Seq(Str("x")))
		g.SetInline("root")
		_, err := Normalize(g)
		if err == nil {
			t.Fatalf("Normalize accepted inline start rule; want named error")
		}
		if !strings.Contains(err.Error(), "root") {
			t.Fatalf("error %q does not identify start rule %q", err, "root")
		}
		if len(g.RuleOrder) != 1 || g.RuleOrder[0] != "root" || g.Rules["root"] == nil {
			t.Fatalf("Normalize mutated caller grammar: order=%v rules=%v", g.RuleOrder, g.Rules)
		}
	})

	t.Run("two rules narrow", func(t *testing.T) {
		g := NewGrammar("inline_start_two")
		g.Define("root", Seq(Sym("other")))
		g.Define("other", Seq(Str("x")))
		g.SetInline("root")
		_, err := Normalize(g)
		if err == nil {
			t.Fatalf("Normalize accepted inline start rule with a second rule; want named error")
		}
		if !strings.Contains(err.Error(), "root") {
			t.Fatalf("error %q does not identify start rule %q", err, "root")
		}
		if g.Rules["root"] == nil || g.Rules["other"] == nil {
			t.Fatalf("Normalize mutated caller grammar: rules=%v", g.Rules)
		}
	})

	t.Run("two rules wide choice", func(t *testing.T) {
		alts := make([]*Rule, 0, 20)
		for i := 0; i < 20; i++ {
			alts = append(alts, Str(string(rune('a'+i))))
		}
		g := NewGrammar("inline_start_wide")
		g.Define("root", Choice(alts...))
		g.Define("other", Seq(Str("x")))
		g.SetInline("root")
		_, err := Normalize(g)
		if err == nil {
			t.Fatalf("Normalize accepted wide inline start rule; want named error")
		}
		if !strings.Contains(err.Error(), "root") {
			t.Fatalf("error %q does not identify start rule %q", err, "root")
		}
	})

	t.Run("non-start inline succeeds", func(t *testing.T) {
		g := NewGrammar("inline_nonstart")
		g.Define("root", Seq(Sym("inner"), Str(";")))
		g.Define("inner", Seq(Str("x")))
		g.SetInline("inner")
		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize rejected non-start inline rule: %v", err)
		}
		if ng == nil || len(ng.Productions) == 0 {
			t.Fatalf("Normalize returned no productions for non-start inline grammar")
		}
		// The original start must still be the augmented production's RHS.
		startID, ok := inlineRegressionSymbolID(ng, "root")
		if !ok {
			t.Fatalf("start symbol root missing after non-start inlining: symbols=%v", ng.Symbols)
		}
		if len(ng.Productions[0].RHS) != 1 || ng.Productions[0].RHS[0] != startID {
			t.Fatalf("augmented production RHS = %v, want [%d] (root)", ng.Productions[0].RHS, startID)
		}
	})
}

func inlineRegressionSymbolID(ng *NormalizedGrammar, name string) (int, bool) {
	for i, s := range ng.Symbols {
		if s.Name == name {
			return i, true
		}
	}
	return 0, false
}
