package grammargen

import (
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

func standaloneReservedGrammarJSON(t *testing.T) *Grammar {
	t.Helper()
	data := []byte(`{
		"name": "standalone_reserved",
		"rules": {
			"source_file": {"type": "SEQ", "members": [
				{"type": "SYMBOL", "name": "identifier"},
				{"type": "STRING", "value": ";"}
			]},
			"identifier": {"type": "PATTERN", "value": "[a-z]+"}
		},
		"extras": [],
		"conflicts": [],
		"externals": [],
		"inline": [],
		"supertypes": [],
		"word": "identifier",
		"reserved": {
			"global": [
				{"type": "STRING", "value": "if"}
			]
		},
		"precedences": []
	}`)
	g, err := ImportGrammarJSON(data)
	if err != nil {
		t.Fatalf("ImportGrammarJSON: %v", err)
	}
	return g
}

func standaloneReservedParse(t *testing.T, lang *gotreesitter.Language, src string) *gotreesitter.Node {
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

func TestStandaloneGlobalReservedWord(t *testing.T) {
	t.Run("standalone global string if", func(t *testing.T) {
		g := standaloneReservedGrammarJSON(t)

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		ifID, ok := inlineRegressionSymbolID(ng, "if")
		if !ok {
			t.Fatalf("no symbol for standalone reserved literal %q: %v", "if", ng.Symbols)
		}
		foundKeyword := false
		for _, id := range ng.KeywordSymbols {
			if id == ifID {
				foundKeyword = true
			}
		}
		if !foundKeyword {
			t.Fatalf("keyword symbols %v do not contain if (%d)", ng.KeywordSymbols, ifID)
		}
		foundEntry := false
		for _, e := range ng.KeywordEntries {
			if e.SymbolID == ifID {
				foundEntry = true
			}
		}
		if !foundEntry {
			t.Fatalf("keyword entries %v do not contain if (%d)", ng.KeywordEntries, ifID)
		}
		if len(ng.ReservedWordSets) == 0 || len(ng.ReservedWordSets[0]) == 0 {
			t.Fatalf("first reserved set is empty: %v", ng.ReservedWordSets)
		}
		foundReserved := false
		for _, id := range ng.ReservedWordSets[0] {
			if id == ifID {
				foundReserved = true
			}
		}
		if !foundReserved {
			t.Fatalf("first reserved set %v does not contain if (%d)", ng.ReservedWordSets[0], ifID)
		}

		lang, blob, err := GenerateLanguageAndBlob(g)
		if err != nil {
			t.Fatalf("GenerateLanguageAndBlob: %v", err)
		}
		ifSym, ok := lang.SymbolByName("if")
		if !ok {
			t.Fatalf("generated language missing if symbol")
		}
		wordSym, ok := lang.SymbolByName("identifier")
		if !ok {
			t.Fatalf("generated language missing identifier symbol")
		}
		// A state where identifier is valid must carry a nonempty
		// reservation for if, and if must have no shift action there.
		foundState := false
		for state := gotreesitter.StateID(1); int(state) < len(lang.LexModes); state++ {
			if lookupActionIndexForLanguage(lang, state, wordSym) != 0 && lookupActionIndexForLanguage(lang, state, ifSym) == 0 {
				if reservedSetContains(lang, state, ifSym) {
					foundState = true
					break
				}
			}
		}
		if !foundState {
			t.Fatalf("no identifier state carries a reserved if entry")
		}

		if root := standaloneReservedParse(t, lang, "name;"); root.HasError() {
			t.Fatalf("name; should parse cleanly, got %s", root.SExpr(lang))
		}
		if root := standaloneReservedParse(t, lang, "if;"); !root.HasError() {
			t.Fatalf("if; should be erroneous as a reserved word, got %s", root.SExpr(lang))
		}
		if root := standaloneReservedParse(t, lang, ""); !root.HasError() {
			t.Fatalf("empty input should be erroneous, got %s", root.SExpr(lang))
		}

		loaded, err := gotreesitter.LoadLanguage(blob)
		if err != nil {
			t.Fatalf("LoadLanguage: %v", err)
		}
		if root := standaloneReservedParse(t, loaded, "name;"); root.HasError() {
			t.Fatalf("loaded name; should parse cleanly, got %s", root.SExpr(loaded))
		}
		if root := standaloneReservedParse(t, loaded, "if;"); !root.HasError() {
			t.Fatalf("loaded if; should be erroneous, got %s", root.SExpr(loaded))
		}
	})

	t.Run("explicit if production still works", func(t *testing.T) {
		g := NewGrammar("standalone_reserved_explicit")
		g.Define("source_file", Choice(
			Seq(Sym("identifier"), Str(";")),
			Seq(Str("if"), Str(";")),
		))
		g.Define("identifier", Pat("[a-z]+"))
		g.Word = "identifier"
		g.ReservedWordSets = []ReservedWordSet{{Name: "global", Rules: []*Rule{Str("if")}}}

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		ifID, ok := inlineRegressionSymbolID(ng, "if")
		if !ok {
			t.Fatalf("missing if symbol")
		}
		found := false
		for _, id := range ng.KeywordSymbols {
			if id == ifID {
				found = true
			}
		}
		if !found {
			t.Fatalf("explicit if not a keyword: %v", ng.KeywordSymbols)
		}
		lang := mustGenerate(t, g)
		if root := standaloneReservedParse(t, lang, "if;"); root.HasError() {
			t.Fatalf("explicit if; should parse cleanly, got %s", root.SExpr(lang))
		}
		if root := standaloneReservedParse(t, lang, "name;"); root.HasError() {
			t.Fatalf("name; should parse cleanly, got %s", root.SExpr(lang))
		}
	})

	t.Run("missing word token does not invent keyword", func(t *testing.T) {
		g := NewGrammar("standalone_reserved_noword")
		g.Define("source_file", Seq(Sym("identifier"), Str(";")))
		g.Define("identifier", Pat("[a-z]+"))
		// No Word set.
		g.ReservedWordSets = []ReservedWordSet{{Name: "global", Rules: []*Rule{Str("if")}}}
		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize without word token: %v", err)
		}
		if len(ng.KeywordSymbols) != 0 {
			t.Fatalf("keyword symbols invented without a word token: %v", ng.KeywordSymbols)
		}
		if _, err := GenerateLanguage(g); err != nil {
			t.Fatalf("GenerateLanguage without word token: %v", err)
		}
	})

	t.Run("unsupported standalone pattern falls back", func(t *testing.T) {
		g := NewGrammar("standalone_reserved_pattern_fallback")
		g.Define("source_file", Seq(Sym("identifier"), Str(";")))
		g.Define("identifier", Pat("[a-z]+"))
		g.Word = "identifier"
		g.ReservedWordSets = []ReservedWordSet{{Name: "global", Rules: []*Rule{PatFlags("[iI][fF]", "i")}}}
		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize with unsupported standalone pattern reservation: %v", err)
		}
		// The unsupported pattern entry is skipped, leaving an empty
		// first reserved row rather than failing generation.
		if len(ng.ReservedWordSets) != 1 {
			t.Fatalf("reserved sets = %v, want one row", ng.ReservedWordSets)
		}
		if len(ng.ReservedWordSets[0]) != 0 {
			t.Fatalf("unsupported pattern reservation resolved to %v, want skipped", ng.ReservedWordSets[0])
		}
	})
}
