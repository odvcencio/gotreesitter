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

// maxNestedErrorDepth returns the length of the longest chain of ERROR nodes
// with children that are direct children of each other (1 = no such ERROR
// inside another). Childless ERROR leaves (skipped bytes) do not count; C
// keeps those as children of the recovery ERROR too.
func maxNestedErrorDepth(n *gotreesitter.Node, lang *gotreesitter.Language) int {
	best := 0
	var walk func(n *gotreesitter.Node, run int)
	walk = func(n *gotreesitter.Node, run int) {
		if n.Type(lang) == "ERROR" && n.ChildCount() > 0 {
			run++
			if run > best {
				best = run
			}
		} else {
			run = 0
		}
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c != nil {
				walk(c, run)
			}
		}
	}
	walk(n, 0)
	return best
}

// TestWolframResyncRetryKeepsOneFlatError checks that the legacy parser's
// top-level resync splices a leading recovery ERROR's children into the new
// ERROR, as C's ts_parser__recover_to_state does (C/parser.c,
// ts_stack_pop_error splice), instead of nesting one ERROR per retry, and that
// the default certified core route matches pinned C on the same fixtures.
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
		name      string
		src       []byte
		wantCDig  string
	}{
		{"medium", medium, "ba8e1803d5dc2f1ab722053029293532f3d2f179a3747046e05cf7def0190e75"},
		{"medium-no-final-newline", bytes.TrimRight(medium, "\r\n"), ""},
		{"large", large, "44bd3aae9d0f0134a0728842d5a163e6fb1313baed36f6909667e44653a60346"},
		{"large-x4", bytes.Repeat(large, 4), ""},
		{"empty", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan int, 1)
			go func() {
				// Legacy resync-retry route keeps ERROR depth <= 1.
				p := gotreesitter.NewParser(lang)
				p.SetAdmissionCandidateRoute(false)
				tree, err := p.Parse(tc.src)
				if err != nil {
					t.Errorf("legacy parse: %v", err)
					done <- -1
					return
				}
				depth := maxNestedErrorDepth(tree.RootNode(), lang)
				tree.Release()

				// Default certified core route matches pinned C (which returns
				// an ERROR root containing ERROR children on medium/large).
				coreTree, err := gotreesitter.NewParser(lang).Parse(tc.src)
				if err != nil {
					t.Errorf("default parse: %v", err)
					done <- -1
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
				done <- depth
			}()
			select {
			case depth := <-done:
				if depth > 1 {
					t.Fatalf("deepest ERROR-inside-ERROR chain = %d, want <= 1", depth)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("parse timed out")
			}
		})
	}
}
