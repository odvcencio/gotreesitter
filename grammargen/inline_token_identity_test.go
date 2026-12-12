package grammargen

import (
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

func inlineTokenIdentityParse(t *testing.T, lang *gotreesitter.Language, src string) *gotreesitter.Node {
	t.Helper()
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
		return out.tree.RootNode()
	case <-time.After(30 * time.Second):
		t.Fatalf("parse %q timed out", src)
		return nil
	}
}

func inlineTokenIdentityRootProduction(t *testing.T, ng *NormalizedGrammar, lhs string, rhsLen int) *Production {
	t.Helper()
	for i := range ng.Productions {
		p := &ng.Productions[i]
		if ng.Symbols[p.LHS].Name == lhs && len(p.RHS) == rhsLen {
			return p
		}
	}
	t.Fatalf("production %s with %d RHS symbols not found in %+v", lhs, rhsLen, ng.Productions)
	return nil
}

func inlineTokenIdentityMustClean(t *testing.T, lang *gotreesitter.Language, src string) {
	t.Helper()
	if root := inlineTokenIdentityParse(t, lang, src); root.HasError() {
		t.Fatalf("parse %q should be clean, got %s", src, root.SExpr(lang))
	}
}

func inlineTokenIdentityMustError(t *testing.T, lang *gotreesitter.Language, src string) {
	t.Helper()
	if root := inlineTokenIdentityParse(t, lang, src); !root.HasError() {
		t.Fatalf("parse %q should have ERROR, got %s", src, root.SExpr(lang))
	}
}

func TestInlineTokenNameDoesNotCaptureUserSymbol(t *testing.T) {
	t.Run("authored string literal collision", func(t *testing.T) {
		g := NewGrammar("inline_name_collision")
		g.Define("root", Seq(
			Str("_root_token1"),
			Str(":"),
			Token(Pat("[0-9]+")),
		))

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		prod := inlineTokenIdentityRootProduction(t, ng, "root", 3)
		if prod.RHS[0] == prod.RHS[2] {
			t.Fatalf("literal and inline token share symbol %d; symbols=%v production=%+v", prod.RHS[0], ng.Symbols, prod)
		}
		if ng.Symbols[prod.RHS[0]].Name != "_root_token1" {
			t.Fatalf("first RHS symbol name = %q, want _root_token1 literal", ng.Symbols[prod.RHS[0]].Name)
		}
		if ng.Symbols[prod.RHS[2]].Name == "_root_token1" {
			t.Fatalf("inline token captured literal name _root_token1; symbols=%v", ng.Symbols)
		}

		lang := mustGenerate(t, g)
		inlineTokenIdentityMustClean(t, lang, "_root_token1:123")
		inlineTokenIdentityMustError(t, lang, "_root_token1:_root_token1")
		inlineTokenIdentityMustError(t, lang, "")
	})

	t.Run("authored nonterminal collision", func(t *testing.T) {
		g := NewGrammar("inline_name_nonterm_collision")
		g.Define("root", Seq(
			Sym("_root_token1"),
			Str(":"),
			Token(Pat("[0-9]+")),
		))
		g.Define("_root_token1", Seq(Str("a"), Str("b")))

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		prod := inlineTokenIdentityRootProduction(t, ng, "root", 3)
		if prod.RHS[0] == prod.RHS[2] {
			t.Fatalf("authored nonterminal and inline token share symbol %d; symbols=%v", prod.RHS[0], ng.Symbols)
		}
		if ng.Symbols[prod.RHS[0]].Name != "_root_token1" || ng.Symbols[prod.RHS[0]].Kind != SymbolNonterminal {
			t.Fatalf("first RHS symbol = %+v, want authored _root_token1 nonterminal", ng.Symbols[prod.RHS[0]])
		}
		if ng.Symbols[prod.RHS[2]].Name == "_root_token1" {
			t.Fatalf("inline token captured authored nonterminal name; symbols=%v", ng.Symbols)
		}

		lang := mustGenerate(t, g)
		inlineTokenIdentityMustClean(t, lang, "ab:123")
		inlineTokenIdentityMustError(t, lang, "ab:ab")
	})

	t.Run("authored named token collision", func(t *testing.T) {
		g := NewGrammar("inline_name_named_token_collision")
		g.Define("root", Seq(
			Sym("_root_token1"),
			Str(":"),
			Token(Pat("[0-9]+")),
		))
		g.Define("_root_token1", Pat("[a-z]+"))

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		prod := inlineTokenIdentityRootProduction(t, ng, "root", 3)
		if prod.RHS[0] == prod.RHS[2] {
			t.Fatalf("authored named token and inline token share symbol %d; symbols=%v", prod.RHS[0], ng.Symbols)
		}

		lang := mustGenerate(t, g)
		inlineTokenIdentityMustClean(t, lang, "abc:123")
		inlineTokenIdentityMustError(t, lang, "abc:abc")
	})

	t.Run("chained suffix collision", func(t *testing.T) {
		g := NewGrammar("inline_name_chained_collision")
		g.Define("root", Seq(
			Str("_root_token1"),
			Str("_root_token1_1"),
			Str(":"),
			Token(Pat("[0-9]+")),
		))

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		prod := inlineTokenIdentityRootProduction(t, ng, "root", 4)
		tokenID := prod.RHS[3]
		if tokenID == prod.RHS[0] || tokenID == prod.RHS[1] {
			t.Fatalf("inline token %d captured a literal symbol (%d/%d); symbols=%v", tokenID, prod.RHS[0], prod.RHS[1], ng.Symbols)
		}
		if ng.Symbols[tokenID].Name == "_root_token1" || ng.Symbols[tokenID].Name == "_root_token1_1" {
			t.Fatalf("inline token name %q collides with authored literal", ng.Symbols[tokenID].Name)
		}

		lang := mustGenerate(t, g)
		inlineTokenIdentityMustClean(t, lang, "_root_token1_root_token1_1:123")
		inlineTokenIdentityMustError(t, lang, "_root_token1_root_token1_1:_root_token1")
	})

	t.Run("genuine duplicate inline tokens still share", func(t *testing.T) {
		g := NewGrammar("inline_name_genuine_duplicate")
		g.Define("root", Seq(
			Token(Pat("[0-9]+")),
			Str(":"),
			Token(Pat("[0-9]+")),
		))

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		prod := inlineTokenIdentityRootProduction(t, ng, "root", 3)
		if prod.RHS[0] != prod.RHS[2] {
			t.Fatalf("identical inline tokens should share symbol, got %d and %d; symbols=%v", prod.RHS[0], prod.RHS[2], ng.Symbols)
		}

		lang := mustGenerate(t, g)
		inlineTokenIdentityMustClean(t, lang, "12:34")
	})
}
