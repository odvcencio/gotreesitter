package grammargen

import (
	"strings"
	"testing"
)

func TestImportGoBuiltinArgumentTypes(t *testing.T) {
	g, err := ImportGrammarJSON(goCoreExport(t))
	if err != nil {
		t.Fatal(err)
	}
	lang := mustGenerate(t, g)
	for _, tc := range []struct{ expr, args string }{
		{"new(T)", "(argument_list (type_identifier))"},
		{"make(T, n)", "(argument_list (type_identifier) (identifier))"},
		{"f(T)", "(argument_list (identifier))"},
	} {
		root := mustParseClean(t, lang, "package p\nvar x = "+tc.expr+"\n")
		if tree := root.SExpr(lang); !strings.Contains(tree, tc.args) {
			t.Errorf("%s: want %s, got %s", tc.expr, tc.args, tree)
		}
	}
}

// TestImportedGoNewRuleKeepsBuiltinArgumentTypes imports the Go grammar that
// carries the rule of tree-sitter/tree-sitter-go#202. The rule's dynamic
// precedence must stay on the productions whose first argument is _type; when the
// _expression productions carried it too, new(T) gave identifier.
func TestImportedGoNewRuleKeepsBuiltinArgumentTypes(t *testing.T) {
	text, err := ExportGrammarJSON(GoCoreGrammar())
	if err != nil {
		t.Fatal(err)
	}
	g, err := ImportGrammarJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	lang := mustGenerate(t, g)
	for _, tc := range []struct{ expr, args string }{
		{"new(T)", "(argument_list (type_identifier))"},
		{"new(*T)", "(argument_list (pointer_type (type_identifier)))"},
		{"make(T, n)", "(argument_list (type_identifier) (identifier))"},
		{"new(42)", "(argument_list (int_literal))"},
		{"f(T)", "(argument_list (identifier))"},
	} {
		for _, tail := range []string{"\n", ""} {
			root := mustParseClean(t, lang, "package p\nvar x = "+tc.expr+tail)
			if tree := root.SExpr(lang); !strings.Contains(tree, tc.args) {
				t.Errorf("%s (final newline %t): want %s, got %s", tc.expr, tail != "", tc.args, tree)
			}
		}
	}
}
