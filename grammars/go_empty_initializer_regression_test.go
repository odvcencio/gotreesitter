//go:build !grammar_subset

package grammars

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestGoEmptyInitializers(t *testing.T) {
	lang := GoLanguage()
	parser := gts.NewParser(lang)
	for _, tc := range []struct {
		name, header, kind, initializer, condition, value, alias string
	}{
		{"if", "if ; x", "if_statement", "", "x", "", ""},
		{"switch", "switch ;", "expression_switch_statement", "", "", "", ""},
		{"expression", "switch ; x", "expression_switch_statement", "", "", "x", ""},
		{"type", "switch ; v.(type)", "type_switch_statement", "", "", "v", ""},
		{"alias", "switch ; y := v.(type)", "type_switch_statement", "", "", "v", "y"},
		{"nonempty", "if y := x; y", "if_statement", "y := x", "y", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("package main\n\nfunc f(x bool, v interface{}) {\n\t" + tc.header + " {\n\t}\n}\n")
			tree, err := parser.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasError() || root.NamedChildCount() != 2 {
				t.Fatalf("expected a clean function: %s", root.SExpr(lang))
			}
			body := root.NamedChild(1).ChildByFieldName("body", lang)
			stmt := body.NamedChild(0).NamedChild(0)
			if stmt.Type(lang) != tc.kind {
				t.Fatalf("expected %s: %s", tc.kind, body.SExpr(lang))
			}
			for _, field := range []struct{ name, want string }{
				{"initializer", tc.initializer}, {"condition", tc.condition}, {"value", tc.value}, {"alias", tc.alias},
			} {
				node := stmt.ChildByFieldName(field.name, lang)
				if field.want == "" && node != nil || field.want != "" && (node == nil || node.Text(src) != field.want) {
					t.Errorf("expected %s %q: %s", field.name, field.want, stmt.SExpr(lang))
				}
			}
		})
	}

	t.Run("missing_condition", func(t *testing.T) {
		tree, err := parser.Parse([]byte("package main\nfunc f() { if ; {} }\n"))
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if !tree.RootNode().HasError() {
			t.Fatal("accepted if without a condition")
		}
	})
}
