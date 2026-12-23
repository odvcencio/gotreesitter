package grammargen

import (
	"slices"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

// After "- &a !t", an implicit key may continue with a colon. Same-indent
// property and mapping-key starts belong to other scanner contexts.
func TestYAMLAnchorThenTagLookaheads(t *testing.T) {
	grammar := YAMLGrammar()
	lang, err := GenerateLanguage(grammar)
	if err != nil {
		t.Fatal(err)
	}
	external := func(name string) int {
		t.Helper()
		for i, r := range grammar.Externals {
			if r.Value == name {
				return i
			}
		}
		t.Fatalf("unknown external %q", name)
		return 0
	}
	shift := func(state gts.StateID, name string) gts.StateID {
		t.Helper()
		token := lang.ExternalSymbols[external(name)]
		actions := lang.ParseActions[lookupActionIndexForLanguage(lang, state, token)].Actions
		if len(actions) != 1 || actions[0].Type != gts.ParseActionShift {
			t.Fatalf("expected a single shift on %s, got %+v", name, actions)
		}
		return actions[0].State
	}
	start := shift(lang.InitialState, "_r_blk_seq_bgn")
	// The symbols of these rules have the name of their only alias, "anchor".
	// They follow each other in the order of the rules.
	first := slices.Index(lang.SymbolNames, "anchor")
	if first < 0 {
		t.Fatal(`unknown symbol "anchor"`)
	}
	for i, anchor := range []string{"_r_acr", "_br_acr"} {
		t.Run(anchor, func(t *testing.T) {
			if name := lang.SymbolNames[first+i]; name != "anchor" {
				t.Fatalf("symbol %d is %q, want the anchor of %s", first+i, name, anchor)
			}
			gotoState := lookupActionIndexForLanguage(lang, start, gts.Symbol(first+i))
			if gotoState == 0 {
				t.Fatalf("missing goto on %s", anchor)
			}
			afterTag := shift(gts.StateID(gotoState), "_r_tag")
			mask := lang.ExternalLexStates[lang.LexModes[afterTag].ExternalLexState]
			for _, name := range []string{"_r_blk_imp_bgn", "_b_blk_seq_bgn", "_br_tag", "comment"} {
				if !mask[external(name)] {
					t.Errorf("missing required %s", name)
				}
			}
			for _, name := range []string{"_b_tag", "_b_blk_key_bgn", "_b_sgl_pln_str_blk"} {
				if mask[external(name)] {
					t.Errorf("unexpected %s", name)
				}
			}
		})
	}
}
