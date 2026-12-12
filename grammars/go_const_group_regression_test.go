//go:build !grammar_subset

package grammars

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestGoConstGroupTerminators(t *testing.T) {
	lang := GoLanguage()
	parser := gts.NewParser(lang)
	for _, tc := range []struct {
		name  string
		group string
		specs []string
	}{
		{"single", "const ( F = 1 )", []string{"F = 1"}},
		{"multiple", "const ( G = 1; H = 2 )", []string{"G = 1", "H = 2"}},
		{"trailing_semicolon", "const ( I int = 1; J; )", []string{"I int = 1", "J"}},
		{"empty", "const ( )", nil},
		{"multiline", "const (\n\tA = iota\n\tB\n)", []string{"A = iota", "B"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("package main\n\n" + tc.group + "\n")
			tree, err := parser.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasError() || root.NamedChildCount() != 2 {
				t.Fatalf("expected package and clean declaration: %s", root.SExpr(lang))
			}
			decl := root.NamedChild(1)
			if decl.Type(lang) != "const_declaration" || decl.NamedChildCount() != len(tc.specs) {
				t.Fatalf("expected %d const specs: %s", len(tc.specs), decl.SExpr(lang))
			}
			for i, want := range tc.specs {
				spec := decl.NamedChild(i)
				if spec.Type(lang) != "const_spec" || spec.Text(src) != want {
					t.Errorf("spec %d: got %s %q, want const_spec %q", i, spec.Type(lang), spec.Text(src), want)
				}
			}
		})
	}

	t.Run("missing_inner_separator", func(t *testing.T) {
		tree, err := parser.Parse([]byte("package main\n\nconst ( G = 1 H = 2 )\n"))
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if !tree.RootNode().HasError() {
			t.Fatalf("accepted adjacent specs without a separator: %s", tree.RootNode().SExpr(lang))
		}
	})
}
