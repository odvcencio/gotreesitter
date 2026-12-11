package grammargen

import (
	"reflect"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

const patternFlagsTestGrammarJSON = `{"name":"pattern_flags_test","rules":{"source_file":{"type":"PATTERN","value":"[a-z]+","flags":"i"}}}`

func importPatternFlagsTestGrammar(t *testing.T) *Grammar {
	t.Helper()
	g, err := ImportGrammarJSON([]byte(patternFlagsTestGrammarJSON))
	if err != nil {
		t.Fatalf("ImportGrammarJSON: %v", err)
	}
	return g
}

func TestImportGrammarJSONKeepsPatternFlags(t *testing.T) {
	g := importPatternFlagsTestGrammar(t)

	rule := g.Rules["source_file"]
	if rule == nil || rule.Kind != RulePattern {
		t.Fatalf("source_file = %#v, want a pattern", rule)
	}
	if rule.Value != "[a-z]+" {
		t.Fatalf("source_file.Value = %q, want %q", rule.Value, "[a-z]+")
	}
	if rule.Flags != "i" {
		t.Fatalf("source_file.Flags = %q, want %q", rule.Flags, "i")
	}

	out, err := ExportGrammarJSON(g)
	if err != nil {
		t.Fatalf("ExportGrammarJSON: %v", err)
	}
	if !strings.Contains(string(out), `"flags": "i"`) {
		t.Fatalf("ExportGrammarJSON output does not contain \"flags\": \"i\":\n%s", out)
	}
}

func TestTableBuilderFoldsCaseLikeGenerator(t *testing.T) {
	// The generator's Unicode folding (lexbuild foldASCIISafe) never adds
	// U+017F or U+212A to an ASCII class, so those two cannot witness the
	// fold here. É (U+00C9) can: the old ASCII-only import fold left "é"
	// unfolded, so É did not match before the flags were preserved, while
	// the faithful builder folds it.
	g, err := ImportGrammarJSON([]byte(`{"name":"pattern_flags_test","rules":{"source_file":{"type":"PATTERN","value":"[a-zé]+","flags":"i"}}}`))
	if err != nil {
		t.Fatalf("ImportGrammarJSON: %v", err)
	}
	g.TableBuilder = TableBuilderTreeSitter

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}

	for _, input := range []string{"abc", "ABC", "\u00e9", "\u00c9"} {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
		if err != nil {
			t.Fatalf("Parse(%q): %v", input, err)
		}
		root := tree.RootNode()
		if root == nil || root.HasError() {
			sexp := ""
			if root != nil {
				sexp = root.SExpr(lang)
			}
			tree.Release()
			t.Fatalf("Parse(%q) has an error node: %s", input, sexp)
		}
		tree.Release()
	}
}

func TestLegacyBuilderCaseInsensitiveUnchanged(t *testing.T) {
	imported := importPatternFlagsTestGrammar(t)

	blob, err := Generate(imported)
	if err != nil {
		t.Fatalf("Generate(imported): %v", err)
	}
	got, err := decodeLanguageBlob(blob)
	if err != nil {
		t.Fatalf("decodeLanguageBlob(imported): %v", err)
	}

	// The caller's grammar must keep its unfolded value and flags.
	if rule := imported.Rules["source_file"]; rule == nil || rule.Value != "[a-z]+" || rule.Flags != "i" {
		t.Fatalf("legacy build mutated imported grammar: source_file = %#v, want PatFlags(%q, %q)", rule, "[a-z]+", "i")
	}

	prefolded := NewGrammar("pattern_flags_test")
	prefolded.Define("source_file", Pat(makeCaseInsensitivePattern("[a-z]+")))

	blob, err = Generate(prefolded)
	if err != nil {
		t.Fatalf("Generate(prefolded): %v", err)
	}
	want, err := decodeLanguageBlob(blob)
	if err != nil {
		t.Fatalf("decodeLanguageBlob(prefolded): %v", err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy build of imported grammar differs from legacy build of pre-folded grammar")
	}
}

func TestEmitGrammarGoWritesPatFlags(t *testing.T) {
	g := NewGrammar("pattern_flags_test")
	g.Define("source_file", PatFlags("[a-z]+", "i"))

	src, err := EmitGrammarGo(g, "grammargen", "PatternFlagsGrammar")
	if err != nil {
		t.Fatalf("EmitGrammarGo: %v", err)
	}
	if !strings.Contains(string(src), "PatFlags(") {
		t.Fatalf("EmitGrammarGo output does not contain PatFlags(:\n%s", src)
	}
	if !strings.Contains(string(src), "PatFlags(`[a-z]+`, \"i\")") {
		t.Fatalf("EmitGrammarGo output does not contain PatFlags(`[a-z]+`, \"i\"):\n%s", src)
	}
}
