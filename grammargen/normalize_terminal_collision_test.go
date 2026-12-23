package grammargen

import (
	"strings"
	"testing"
)

// TestGeneratedLanguageHasTrueSymbolNames checks that the spelling \? of the
// generator does not reach a finished Language, nor the C identifiers.
func TestGeneratedLanguageHasTrueSymbolNames(t *testing.T) {
	g := NewGrammar("question_marks")
	g.Define("source_file", Seq(Str("?"), Str("a??b"), Str(`\?`), Alias(Sym("word"), "?>", false)))
	g.Define("word", Pat(`[a-z]+`))
	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"?", "a??b", `\?`, "?>"} {
		sym, ok := lang.SymbolByName(name)
		if !ok || lang.SymbolNames[sym] != name || lang.SymbolMetadata[sym].Name != name {
			t.Errorf("SymbolByName(%q) = %d, %v in %q", name, sym, ok, lang.SymbolNames)
		}
	}
	code, err := EmitC(g.Name, lang)
	if err != nil {
		t.Fatalf("EmitC: %v", err)
	}
	for _, want := range []string{`[anon_sym_QMARK] = "\?",`, `= "a\?\?b",`, `= "\\\?",`} {
		if !strings.Contains(code, want) {
			t.Errorf("the C code has no line %s", want)
		}
	}
}
