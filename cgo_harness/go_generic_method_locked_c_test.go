//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestGoGenericMethodLockedCParity verifies Go 1.27 generic method declarations
// parse identically between grammars.GoLanguage() and patched C tree-sitter
// (tree-sitter-go-method-type-parameters.patch), both fresh and incremental.
func TestGoGenericMethodLockedCParity(t *testing.T) {
	cLang, err := COracleLanguage("go")
	if err != nil {
		t.Fatal(err)
	}
	goLang := grammars.GoLanguage()

	cases := []struct {
		name   string
		source string
	}{
		{
			name: "single_type_parameter",
			source: `package main

import "cmp"

type S struct{}

func (s *S) Sort[K cmp.Ordered](f func(K, K) bool) {}
`,
		},
		{
			name: "multiple_params_union_constraint_and_tuple_result",
			source: `package main

type Map[K comparable, V any] struct{}

func (m *Map[K, V]) Transform[U any, W ~int | ~string](fn func(V) U) (W, error) {
	var z W
	return z, nil
}
`,
		},
		{
			name: "bodyless_and_non_generic_methods",
			source: `package main

type S struct{}

func (s *S) Extern[T any](x T) T
func (s *S) Len() int { return 0 }
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := []byte(tc.source)
			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatal(err)
			}
			cTree := cParser.Parse(source, nil)
			if cTree == nil || cTree.RootNode() == nil {
				t.Fatal("locked C parse returned no root")
			}
			defer cTree.Close()
			cRoot := cTree.RootNode()
			if cRoot.HasError() || cRoot.EndByte() != uint(len(source)) {
				t.Fatalf("locked C parse failed: %s", dumpCTree(cRoot, 0))
			}

			goTree, err := gotreesitter.NewParser(goLang).Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			defer goTree.Release()
			goRoot := goTree.RootNode()
			if goRoot == nil || goRoot.HasError() || goRoot.EndByte() != uint32(len(source)) {
				t.Fatalf("Go parse failed: %v", goRoot)
			}

			var mismatches []string
			compareNodes(goRoot, goLang, cRoot, "root", &mismatches)
			if len(mismatches) != 0 {
				t.Fatalf("Go and locked C trees differ:\n%s", strings.Join(mismatches, "\n"))
			}
		})
	}

	t.Run("incremental_edit", func(t *testing.T) {
		before := []byte("package main\n\ntype S struct{}\n\nfunc (s *S) Sort[K comparable](x K) K { return x }\n")
		after := []byte("package main\n\ntype S struct{}\n\nfunc (s *S) Sort[K ~int | ~string](x K) K { return x }\n")

		cParser := sitter.NewParser()
		defer cParser.Close()
		if err := cParser.SetLanguage(cLang); err != nil {
			t.Fatal(err)
		}
		cTree := cParser.Parse(before, nil)
		defer cTree.Close()
		edit := ccoreDiffEdit(before, after)
		cTree.Edit(ccoreSitterEdit(edit))
		cNext := cParser.Parse(after, cTree)
		defer cNext.Close()
		if cNext.RootNode().HasError() {
			t.Fatalf("locked C incremental parse failed: %s", dumpCTree(cNext.RootNode(), 0))
		}

		goParser := gotreesitter.NewParser(goLang)
		goTree, err := goParser.Parse(before)
		if err != nil {
			t.Fatal(err)
		}
		defer goTree.Release()
		goTree.Edit(gotreesitter.InputEdit{
			StartByte:   edit.StartByte,
			OldEndByte:  edit.OldEndByte,
			NewEndByte:  edit.NewEndByte,
			StartPoint:  gotreesitter.Point{Row: edit.StartRow, Column: edit.StartCol},
			OldEndPoint: gotreesitter.Point{Row: edit.OldEndRow, Column: edit.OldEndCol},
			NewEndPoint: gotreesitter.Point{Row: edit.NewEndRow, Column: edit.NewEndCol},
		})
		goNext, err := goParser.ParseIncremental(after, goTree)
		if err != nil {
			t.Fatal(err)
		}
		defer goNext.Release()
		if goNext.RootNode().HasError() {
			t.Fatalf("Go incremental parse failed: %s", goNext.RootNode().SExpr(goLang))
		}

		var mismatches []string
		compareNodes(goNext.RootNode(), goLang, cNext.RootNode(), "root", &mismatches)
		if len(mismatches) != 0 {
			t.Fatalf("incremental Go and locked C trees differ:\n%s", strings.Join(mismatches, "\n"))
		}
	})
}
