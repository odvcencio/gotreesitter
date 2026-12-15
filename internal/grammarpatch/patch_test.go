package grammarpatch

import (
	"slices"
	"testing"
)

func TestLookup(t *testing.T) {
	tests := []struct {
		name           string
		wantFile       string
		wantExtra      string
		wantRegenerate bool
		wantGenerator  string
		wantOK         bool
	}{
		{name: "cobol", wantFile: "tree-sitter-cobol-scanner-eof.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "disassembly", wantFile: "tree-sitter-disassembly-scanner-state.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "earthfile", wantFile: "tree-sitter-earthfile-scanner-fixes.patch", wantOK: true},
		{name: "fish", wantFile: "tree-sitter-fish-no-word-token.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "javascript", wantFile: "tree-sitter-javascript-jsx-text-ampersand.patch", wantExtra: "tree-sitter-javascript-tagged-template-escapes.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "jsonnet", wantFile: "tree-sitter-jsonnet-scanner-state.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "make", wantFile: "tree-sitter-make-function-variables.patch", wantRegenerate: true, wantGenerator: "0.24.7", wantOK: true},
		{name: "nickel", wantFile: "tree-sitter-nickel-scanner-safety.patch", wantOK: true},
		{name: "python", wantFile: "tree-sitter-python-pep696-type-parameters.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "rst", wantFile: "tree-sitter-rst-scanner-serialization.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "typescript", wantFile: "tree-sitter-typescript-import-type.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "TSX", wantFile: "tree-sitter-typescript-import-type.patch", wantExtra: "tree-sitter-tsx-jsx-text-ampersand.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: " yaml ", wantFile: "tree-sitter-yaml-multiline-quoted-scalars.patch", wantOK: true},
		{name: "go", wantFile: "tree-sitter-go-method-type-parameters.patch", wantExtra: "tree-sitter-go-syntax.patch", wantRegenerate: true, wantGenerator: "0.27.1", wantOK: true},
		{name: "json"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := Lookup(test.name)
			if ok != test.wantOK {
				t.Fatalf("Lookup(%q) found = %t, want %t", test.name, ok, test.wantOK)
			}
			if !ok {
				return
			}
			want := []string{test.wantFile}
			if test.wantExtra != "" {
				want = append(want, test.wantExtra)
			}
			if !slices.Equal(got.PatchFiles(), want) || got.RegenerateParser != test.wantRegenerate || got.GeneratorVersion != test.wantGenerator {
				t.Fatalf("Lookup(%q) = %+v", test.name, got)
			}
		})
	}
}
