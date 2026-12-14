//go:build !grammar_subset || grammar_subset_go

package grammars

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestGoNewExpressionArguments(t *testing.T) {
	lang := GoLanguage()
	parser := gts.NewParser(lang)
	parser.SetTimeoutMicros(2_000_000)
	for _, tc := range []struct{ call, first string }{
		{"new(42)", "int_literal"},
		{`new("x")`, "interpreted_string_literal"},
		{"new(x + 1)", "binary_expression"},
		{"new(f())", "call_expression"},
		{"new(S{X: 1})", "composite_literal"},
		{"new(int)", "type_identifier"},
		{"new(pkg.T)", "qualified_type"},
		{"new([]int)", "slice_type"},
		{"new(*T)", "pointer_type"},
		{"new(x)", "type_identifier"},
		{"new(&S{})", "unary_expression"},
		{"make(map[string]int, 4)", "map_type"},
	} {
		for _, noFinalNewline := range []bool{false, true} {
			name := tc.call
			suffix := "\n"
			if noFinalNewline {
				name += "/no_final_newline"
				suffix = ""
			}
			t.Run(name, func(t *testing.T) {
				src := []byte("package p\nvar ptr = " + tc.call + suffix)
				tree, err := parser.Parse(src)
				if err != nil {
					t.Fatal(err)
				}
				defer tree.Release()
				root := tree.RootNode()
				if root.HasErrorOrMissing() || root.EndByte() != uint32(len(src)) {
					t.Fatalf("expected a clean tree covering the input: %s", root.SExpr(lang))
				}
				decl := root.NamedChild(1).NamedChild(0)
				call := decl.ChildByFieldName("value", lang).NamedChild(0)
				args := call.ChildByFieldName("arguments", lang)
				if call.Type(lang) != "call_expression" || args == nil || args.Type(lang) != "argument_list" || args.NamedChildCount() == 0 || args.NamedChild(0).Type(lang) != tc.first {
					t.Fatalf("want first argument %s: %s", tc.first, root.SExpr(lang))
				}
			})
		}
	}
}
