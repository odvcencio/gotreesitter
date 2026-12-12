//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestParitySetupVerdict pins the pure skip-or-fail decision shared by the
// C-setup call sites: required mode fails on a classified undefined-symbol
// error and on a *sitter.QueryError of kind Structure; diagnostic mode
// skips the classified error (and a query-stage error).
func TestParitySetupVerdict(t *testing.T) {
	undefinedSymbol := errors.New("load C language: undefined symbol: tree_sitter_go_external_scanner_create")
	structureErr := &sitter.QueryError{Kind: sitter.QueryErrorStructure, Message: "(a (b))"}
	cases := []struct {
		name       string
		required   bool
		stage      string
		err        error
		wantSkip   bool
		wantFail   bool
		wantSubstr string
	}{
		{name: "required undefined symbol fails", required: true, stage: "load", err: undefinedSymbol, wantFail: true},
		{name: "required query structure fails", required: true, stage: "query", err: structureErr, wantFail: true},
		{name: "diagnostic undefined symbol skips", required: false, stage: "load", err: undefinedSymbol, wantSkip: true, wantSubstr: "undefined symbol"},
		{name: "diagnostic query structure skips at query stage", required: false, stage: "query", err: structureErr, wantSkip: true},
		{name: "diagnostic unclassified load error fails", required: false, stage: "load", err: errors.New("boom"), wantFail: true},
		{name: "nil error neither skips nor fails", required: true, stage: "load", err: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			skipReason, fail := paritySetupVerdict(tc.required, tc.stage, tc.err)
			if tc.wantSkip && skipReason == "" {
				t.Fatalf("paritySetupVerdict(required=%v, %q, %v) skipReason = %q, want a skip", tc.required, tc.stage, tc.err, skipReason)
			}
			if !tc.wantSkip && skipReason != "" {
				t.Fatalf("paritySetupVerdict(required=%v, %q, %v) skipReason = %q, want no skip", tc.required, tc.stage, tc.err, skipReason)
			}
			if fail != tc.wantFail {
				t.Fatalf("paritySetupVerdict(required=%v, %q, %v) fail = %v, want %v", tc.required, tc.stage, tc.err, fail, tc.wantFail)
			}
			if tc.wantSubstr != "" && !strings.Contains(skipReason, tc.wantSubstr) {
				t.Fatalf("paritySetupVerdict skipReason = %q, want mention of %q", skipReason, tc.wantSubstr)
			}
		})
	}
}

// TestParityCSetupFaultProbeChild is the subprocess half of
// TestParityCSetupFaultProbe. It only does work when the parent test sets
// the GTS_PARITY_SETUP_PROBE_* environment variables; it installs the
// fault hook and calls the real runner for the named stage and mode. A
// runner that ignores the hook returns normally and this child fails, so
// neither verdict can be faked by a call site that stops consulting it.
func TestParityCSetupFaultProbeChild(t *testing.T) {
	stage := os.Getenv("GTS_PARITY_SETUP_PROBE_STAGE")
	if stage == "" {
		t.Skip("probe child: GTS_PARITY_SETUP_PROBE_STAGE not set")
	}
	runner := os.Getenv("GTS_PARITY_SETUP_PROBE_RUNNER")
	required := os.Getenv("GTS_PARITY_SETUP_PROBE_MODE") == "required"

	parityCSetupFault = func(lang, s string) error {
		if lang != "go" || s != stage {
			return nil
		}
		if s == "query" {
			return &sitter.QueryError{Kind: sitter.QueryErrorStructure, Message: "undefined symbol: injected query fault"}
		}
		return errors.New("injected fault: undefined symbol: tree_sitter_go_external_scanner_create")
	}
	defer func() { parityCSetupFault = nil }()

	src := []byte("package main\nfunc main() {}\n")
	for _, c := range parityCases {
		if c.name == "go" && c.source != "" {
			src = []byte(c.source)
			break
		}
	}
	tc := parityCase{name: "go", source: string(src)}
	switch runner {
	case "highlight":
		runHighlightParityForSourceMode(t, tc, src, required)
	case "paritycase":
		runParityCaseMode(t, tc, "setup-probe", src, required)
	default:
		t.Fatalf("unknown probe runner %q", runner)
	}
	t.Fatalf("probe runner returned without acting on injected %s fault (runner=%s required=%v)", stage, runner, required)
}

// TestParityCSetupFaultProbe re-executes the test binary once per C-setup
// stage and mode and asserts the real runners fail in required mode and
// skip in diagnostic mode. Reverting any single call site to a skip (or
// to ignoring the stage) fails the corresponding leg.
func TestParityCSetupFaultProbe(t *testing.T) {
	if os.Getenv("GTS_PARITY_SETUP_PROBE_STAGE") != "" {
		t.Skip("probe child process: parent probe logic runs only in the outer test binary")
	}
	cases := []struct {
		runner string
		stage  string
	}{
		{runner: "highlight", stage: "load"},
		{runner: "highlight", stage: "setlanguage"},
		{runner: "highlight", stage: "parse"},
		{runner: "highlight", stage: "query"},
		{runner: "paritycase", stage: "load"},
		{runner: "paritycase", stage: "setlanguage"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.runner+"/"+tc.stage, func(t *testing.T) {
			out, err := runParityCSetupProbeChild(t, tc.runner, tc.stage, "required")
			if err == nil {
				t.Fatalf("required %s/%s: probe child succeeded, want --- FAIL\n%s", tc.runner, tc.stage, out)
			}
			if !strings.Contains(out, "--- FAIL") || strings.Contains(out, "--- SKIP") {
				t.Fatalf("required %s/%s: probe child output must contain --- FAIL and no --- SKIP, err=%v\n%s", tc.runner, tc.stage, err, out)
			}
			if !strings.Contains(out, "undefined symbol") {
				t.Fatalf("required %s/%s: probe child output must mention the injected fault, err=%v\n%s", tc.runner, tc.stage, err, out)
			}

			out, err = runParityCSetupProbeChild(t, tc.runner, tc.stage, "diagnostic")
			if err != nil {
				t.Fatalf("diagnostic %s/%s: probe child failed (%v), want --- SKIP\n%s", tc.runner, tc.stage, err, out)
			}
			if !strings.Contains(out, "--- SKIP") || strings.Contains(out, "--- FAIL") {
				t.Fatalf("diagnostic %s/%s: probe child output must contain --- SKIP and no --- FAIL, err=%v\n%s", tc.runner, tc.stage, err, out)
			}
			if !strings.Contains(out, "undefined symbol") {
				t.Fatalf("diagnostic %s/%s: probe child output must mention the injected fault, err=%v\n%s", tc.runner, tc.stage, err, out)
			}
		})
	}
}

func runParityCSetupProbeChild(t *testing.T, runner, stage, mode string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestParityCSetupFaultProbeChild$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"GTS_PARITY_SETUP_PROBE_RUNNER="+runner,
		"GTS_PARITY_SETUP_PROBE_STAGE="+stage,
		"GTS_PARITY_SETUP_PROBE_MODE="+mode,
	)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("probe child timed out: %w", ctx.Err())
	}
	return string(out), err
}
