//go:build !grammar_subset || grammar_subset_go

package grammars

import (
	"bytes"
	"context"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestGoFinalDeclaration(t *testing.T) {
	entry := DetectLanguage("input.go")
	for _, tc := range []struct {
		declaration string
		wantError   bool
	}{
		{"type T struct { X int }", false},
		{"type T = int", false},
		{"var a = 1", false},
		{"const (x = 1)", false},
		{"const (a = 1\n)", false},
		{"var a = 1 // last declaration", false},
		{"/* λ */ var a = 1  ", false},
		{"type T struct { X int }\n", false},
		{"type T struct { X int };", false},
		{"type T struct { X int", true},
		{"var a = 1 var b = 2", true},
	} {
		t.Run(tc.declaration, func(t *testing.T) {
			src := []byte("package p\n" + tc.declaration)
			tree, err := entry.ParseStrict(context.Background(), src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasErrorOrMissing() != tc.wantError || root.EndByte() != uint32(len(src)) {
				t.Fatalf("end=%d hasErrorOrMissing=%t tree=%s", root.EndByte(), root.HasErrorOrMissing(), root.SExpr(tree.Language()))
			}
		})
	}
}

func TestGoFinalDeclarationFileAPIs(t *testing.T) {
	src := []byte("package p\ntype T = int")
	for _, tc := range []struct {
		name  string
		parse func(string, []byte) (*gotreesitter.BoundTree, error)
	}{
		{"ParseFile", ParseFile},
		{"ParseFilePooled", ParseFilePooled},
		{"ParseFilePooledStrict", ParseFilePooledStrict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := tc.parse("p.go", src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasErrorOrMissing() || root.EndByte() != uint32(len(src)) || !bytes.Equal(src, tree.Source()) {
				t.Fatalf("unexpected tree for %q: %s", tree.Source(), root.SExpr(tree.Language()))
			}
		})
	}
}

func TestGoEOFPreservesOtherRecovery(t *testing.T) {
	entry := DetectLanguage("p.go")
	for _, sample := range []string{"fmt.Println(x)", "var x = 1", "package p\nconst (x = 1 y = 2)", "package p\nvar = 1\nvar last = 2"} {
		t.Run(sample, func(t *testing.T) {
			src := []byte(sample)
			want, err := entry.NewParser().ParseStrict(src)
			if err != nil {
				t.Fatal(err)
			}
			defer want.Release()
			got, err := entry.ParseStrict(context.Background(), src)
			if err != nil {
				t.Fatal(err)
			}
			defer got.Release()
			w, g := want.RootNode(), got.RootNode()
			if w.HasErrorOrMissing() != g.HasErrorOrMissing() || w.SExpr(want.Language()) != g.SExpr(got.Language()) {
				t.Fatalf("DFA: %s, file: %s", w.SExpr(want.Language()), g.SExpr(got.Language()))
			}
		})
	}
}
