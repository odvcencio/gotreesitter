//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestCuratedHighlightCompletionRejectsZeroSelected pins the curated
// highlight completion gate: a run must fail when it selected no cases
// (for example an unmatched -run subtest filter), when a selection is
// incomplete, and must pass for a successful focused selection.
func TestCuratedHighlightCompletionRejectsZeroSelected(t *testing.T) {
	cases := []struct {
		name      string
		selected  int
		completed int
		wantSub   string
	}{
		{
			name:      "zero selected",
			selected:  0,
			completed: 0,
			wantSub:   "no cases selected",
		},
		{
			name:      "incomplete selection",
			selected:  3,
			completed: 2,
			wantSub:   "completed 2 of 3 selected cases",
		},
		{
			name:      "focused selection incomplete",
			selected:  1,
			completed: 0,
			wantSub:   "completed 0 of 1 selected cases",
		},
		{
			name:      "successful focused selection",
			selected:  1,
			completed: 1,
			wantSub:   "",
		},
		{
			name:      "successful full selection",
			selected:  4,
			completed: 4,
			wantSub:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := curatedHighlightCompletionFailure(tc.selected, tc.completed)
			if tc.wantSub == "" {
				if got != "" {
					t.Fatalf("curatedHighlightCompletionFailure(%d, %d) = %q, want no failure", tc.selected, tc.completed, got)
				}
				return
			}
			if got == "" {
				t.Fatalf("curatedHighlightCompletionFailure(%d, %d) = %q, want failure mentioning %q", tc.selected, tc.completed, got, tc.wantSub)
			}
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("curatedHighlightCompletionFailure(%d, %d) = %q, want mention of %q", tc.selected, tc.completed, got, tc.wantSub)
			}
		})
	}
}

// TestParityCompletionFailureSharedHelper pins the shared completion gate
// used by TestParityFreshParse and TestParityIncrementalParse: (0,0) and
// (3,2) fail, (1,1) passes, and the gate name appears in the message.
func TestParityCompletionFailureSharedHelper(t *testing.T) {
	cases := []struct {
		name      string
		gate      string
		selected  int
		completed int
		wantSub   string
	}{
		{name: "zero selected fresh", gate: "TestParityFreshParse", selected: 0, completed: 0, wantSub: "TestParityFreshParse completion: completed 0 of 0 selected cases: no cases selected"},
		{name: "incomplete incremental", gate: "TestParityIncrementalParse", selected: 3, completed: 2, wantSub: "TestParityIncrementalParse completion: completed 2 of 3 selected cases"},
		{name: "focused selection passes", gate: "TestParityFreshParse", selected: 1, completed: 1, wantSub: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parityCompletionFailure(tc.gate, tc.selected, tc.completed)
			if tc.wantSub == "" {
				if got != "" {
					t.Fatalf("parityCompletionFailure(%q, %d, %d) = %q, want no failure", tc.gate, tc.selected, tc.completed, got)
				}
				return
			}
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("parityCompletionFailure(%q, %d, %d) = %q, want mention of %q", tc.gate, tc.selected, tc.completed, got, tc.wantSub)
			}
		})
	}
}

// TestParityHighlightCompletionGateWiring runs the real TestParityHighlight
// gate in a child binary with a subtest filter that selects nothing and
// requires the curated highlight completion check wired into that gate to
// fail the child with "no cases selected" (FU-033). Deleting or bypassing
// that check in TestParityHighlight makes the child pass and this test fail,
// whereas the helper-only tests above would still pass.
func TestParityHighlightCompletionGateWiring(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestParityHighlight$/^nosuch$", "-test.v", "-test.count=1")
	cmd.Env = os.Environ()
	outBytes, err := cmd.CombinedOutput()
	out := string(outBytes)
	if ctx.Err() != nil {
		t.Fatalf("highlight completion wiring child timed out: %v\n%s", ctx.Err(), out)
	}
	if err == nil {
		t.Fatalf("child succeeded, want --- FAIL with no cases selected\n%s", out)
	}
	if !strings.Contains(out, "--- FAIL") || !strings.Contains(out, "no cases selected") {
		t.Fatalf("child output must contain --- FAIL and 'no cases selected', err=%v\n%s", err, out)
	}
	if !strings.Contains(out, "curated highlight completion") {
		t.Fatalf("child output must mention the curated highlight completion gate, err=%v\n%s", err, out)
	}
}
