//go:build !grammar_subset

package grammars

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// TestWolframResyncRetryKeepsOneFlatError checks that the default certified
// core route matches pinned C on the Wolfram recovery fixtures and completes
// within the timeout on empty, no-final-newline, and large repeated inputs.
func TestWolframResyncRetryKeepsOneFlatError(t *testing.T) {
	lang := WolframLanguage()
	read := func(name string) []byte {
		src, err := os.ReadFile(filepath.Join("../testdata/retired_dispatch_arms/wolfram", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return src
	}
	large := read("large__EvaluationUtilities.wl")
	medium := read("medium__OutputHandlingUtilities.wl")
	cases := []struct {
		name     string
		src      []byte
		wantCDig string
	}{
		{"medium", medium, "ba8e1803d5dc2f1ab722053029293532f3d2f179a3747046e05cf7def0190e75"},
		{"medium-no-final-newline", bytes.TrimRight(medium, "\r\n"), ""},
		{"large", large, "44bd3aae9d0f0134a0728842d5a163e6fb1313baed36f6909667e44653a60346"},
		{"large-x4", bytes.Repeat(large, 4), ""},
		{"empty", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{}, 1)
			go func() {
				defer func() { done <- struct{}{} }()
				coreTree, err := gotreesitter.NewParser(lang).Parse(tc.src)
				if err != nil {
					t.Errorf("default parse: %v", err)
					return
				}
				defer coreTree.Release()
				if got, want := coreTree.RootNode().EndByte(), uint32(len(tc.src)); got != want {
					t.Errorf("default root end = %d, want %d", got, want)
				}
				if tc.wantCDig != "" {
					insp, err := benchfixtures.InspectGoTree(coreTree.RootNode(), lang)
					if err != nil {
						t.Errorf("inspect default tree: %v", err)
					} else if insp.SHA256 != tc.wantCDig {
						t.Errorf("default digest = %s, want pinned C %s", insp.SHA256, tc.wantCDig)
					}
				}
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("parse timed out")
			}
		})
	}
}
