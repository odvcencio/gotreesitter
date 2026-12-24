package grammargen

import (
	"os"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

func TestPythonGeneratedSoftKeywordCallParsesAsCall(t *testing.T) {
	gram := loadPythonGrammarJSONForTest(t)
	lang, err := GenerateLanguage(gram)
	if err != nil {
		t.Fatalf("GenerateLanguage failed: %v", err)
	}
	adaptExternalScanner(grammars.PythonLanguage(), lang)

	source := []byte("match(r1, r2, r3)\n")
	tree, err := gotreesitter.NewParser(lang).Parse(source)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer tree.Release()

	root := tree.RootNode()
	sexpr := root.SExpr(lang)
	if root.HasError() {
		t.Fatalf("parse has error: %s", sexpr)
	}
	if !strings.Contains(sexpr, "(call ") {
		t.Fatalf("parse did not produce a call: %s", sexpr)
	}
}

func TestPythonGenerateLanguageEmitsReservedWords(t *testing.T) {
	gram := loadPythonGrammarJSONForTest(t)
	if len(gram.ReservedWordSets) == 0 {
		t.Fatal("the imported Python grammar has no reserved words")
	}

	lang, err := GenerateLanguage(gram)
	if err != nil {
		t.Fatalf("GenerateLanguage failed: %v", err)
	}
	if lang.LanguageVersion < 15 {
		t.Fatalf("LanguageVersion = %d, want >= 15", lang.LanguageVersion)
	}
	if langtables.Fields(lang).MaxReservedWordSetSize == 0 || len(langtables.Fields(lang).ReservedWords) == 0 {
		t.Fatalf("reserved words missing from generated language: stride=%d len=%d", langtables.Fields(lang).MaxReservedWordSetSize, len(langtables.Fields(lang).ReservedWords))
	}

	nonZeroSetIDs := 0
	for _, mode := range langtables.Fields(lang).LexModes {
		if mode.ReservedWordSetID > 0 {
			nonZeroSetIDs++
		}
	}
	if nonZeroSetIDs == 0 {
		t.Fatal("generated language has no lex modes with reserved word sets")
	}
}

func TestPythonGeneratedBooleanKeywordsAreLeafTokens(t *testing.T) {
	gram := loadPythonGrammarJSONForTest(t)
	lang, err := GenerateLanguage(gram)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	adaptExternalScanner(grammars.PythonLanguage(), lang)
	tree, err := gotreesitter.NewParser(lang).Parse([]byte("True\nFalse\nNone\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer tree.Release()
	root := tree.RootNode()
	if root.HasError() || root.ChildCount() != 3 {
		t.Fatalf("tree = %s, want three clean children", root.SExpr(lang))
	}
	for i := 0; i < root.ChildCount(); i++ {
		child := root.Child(i)
		if got := child.ChildCount(); got != 0 {
			t.Fatalf("child %d (%s) has %d children, want leaf; tree=%s", i, child.Type(lang), got, root.SExpr(lang))
		}
	}
}

func TestPythonGeneratedLanguageMarksImportedRepeatAux(t *testing.T) {
	gram := loadPythonGrammarJSONForTest(t)

	lang, err := GenerateLanguage(gram)
	if err != nil {
		t.Fatalf("GenerateLanguage failed: %v", err)
	}
	sym, ok := lang.SymbolByName("module_repeat1")
	if !ok {
		t.Fatal("generated Python language missing module_repeat1")
	}
	if int(sym) >= len(lang.SymbolMetadata) {
		t.Fatalf("module_repeat1 symbol %d outside metadata len %d", sym, len(lang.SymbolMetadata))
	}
	if !lang.SymbolMetadata[sym].GeneratedRepeatAux {
		t.Fatal("module_repeat1 GeneratedRepeatAux = false, want true")
	}
	if !hasGeneratedRepeatBoundaryConflictForTest(lang) {
		t.Fatal("generated Python language has no generated repeat boundary conflict")
	}
}

func hasGeneratedRepeatBoundaryConflictForTest(lang *gotreesitter.Language) bool {
	if lang == nil {
		return false
	}
	for _, entry := range langtables.Fields(lang).ParseActions {
		shiftFound := false
		reduceFound := false
		ok := len(entry.Actions) >= 2
		for _, act := range entry.Actions {
			switch act.Type {
			case engine.ParseActionShift:
				if !act.Repetition || act.Extra || shiftFound {
					ok = false
				}
				shiftFound = true
			case engine.ParseActionReduce:
				if int(act.Symbol) >= len(lang.SymbolMetadata) || !lang.SymbolMetadata[act.Symbol].GeneratedRepeatAux {
					ok = false
				}
				reduceFound = true
			default:
				ok = false
			}
		}
		if ok && shiftFound && reduceFound {
			return true
		}
	}
	return false
}

func loadPythonGrammarJSONForTest(t *testing.T) *Grammar {
	t.Helper()

	candidates := []string{
		"/tmp/python-locked-26855ea/src/grammar.json",
		"/tmp/grammar_parity/python/src/grammar.json",
		".parity_seed/python/src/grammar.json",
		"../.parity_seed/python/src/grammar.json",
	}
	jsonPath := ""
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			jsonPath = candidate
			break
		}
	}
	if jsonPath == "" {
		t.Skip("Python grammar.json not available")
	}

	source, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Skipf("Python grammar.json not available: %v", err)
	}

	gram, err := ImportGrammarJSON(source)
	if err != nil {
		t.Fatalf("import Python grammar.json: %v", err)
	}
	return gram
}
