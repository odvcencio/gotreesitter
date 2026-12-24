package grammargen

import (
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
	// fold here. É (U+00C9) can.
	g, err := ImportGrammarJSON([]byte(`{"name":"pattern_flags_test","rules":{"source_file":{"type":"PATTERN","value":"[a-zé]+","flags":"i"}}}`))
	if err != nil {
		t.Fatalf("ImportGrammarJSON: %v", err)
	}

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
