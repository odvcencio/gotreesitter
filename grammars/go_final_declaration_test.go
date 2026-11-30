//go:build !grammar_subset || grammar_subset_go

package grammars

import (
	"context"
	"testing"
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
		{"const (a = 1\n)", false},
		{"var a = 1 // last declaration", false},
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
