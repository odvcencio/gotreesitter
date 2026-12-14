//go:build !grammar_subset || grammar_subset_go

package grammars

import (
	"context"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
)

func TestGoEmptyInitializers(t *testing.T) {
	lang := GoLanguage()
	parser := gts.NewParser(lang)
	parser.SetTimeoutMicros(2_000_000)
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

	// Parse through the Go language entry, which handles a final
	// declaration without a newline.
	t.Run("no_final_newline", func(t *testing.T) {
		src := []byte("package main\nfunc f(x bool) { if ; x {} }")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		tree, err := DetectLanguage("input.go").ParseStrict(ctx, src)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		root := tree.RootNode()
		if root.HasErrorOrMissing() || root.EndByte() != uint32(len(src)) || root.NamedChildCount() != 2 {
			t.Fatalf("expected a clean tree covering the input: %s", root.SExpr(lang))
		}
		body := root.NamedChild(1).ChildByFieldName("body", lang)
		if body == nil || body.NamedChildCount() != 1 {
			t.Fatalf("expected one statement in the function body: %s", root.SExpr(lang))
		}
		stmt := body.NamedChild(0).NamedChild(0)
		if stmt == nil || stmt.Type(lang) != "if_statement" {
			t.Fatalf("expected one if_statement in the function body: %s", body.SExpr(lang))
		}
		if stmt.ChildByFieldName("initializer", lang) != nil {
			t.Errorf("expected no initializer field: %s", stmt.SExpr(lang))
		}
		if condition := stmt.ChildByFieldName("condition", lang); condition == nil || condition.Text(src) != "x" {
			t.Errorf("expected condition %q: %s", "x", stmt.SExpr(lang))
		}
	})

	t.Run("empty_input", func(t *testing.T) {
		tree, err := parser.Parse(nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if root := tree.RootNode(); root == nil || root.HasError() || root.Type(lang) != "source_file" || root.NamedChildCount() != 0 {
			t.Fatalf("expected an empty clean source_file, got %v", root)
		}
	})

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
