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

// parityCSetupProbeMarker is the unique marker carried by every fault the
// probe child injects, next to the "undefined symbol" wording the
// diagnostic classification recognises. The parent requires this exact
// marker for the runner and stage it requested (FU-093): an organic
// undefined-symbol load failure reaches --- FAIL/--- SKIP with the same
// wording but without the marker, and a fault fired at an earlier stage
// carries only that stage's marker.
func parityCSetupProbeMarker(runner, stage string) string {
	return fmt.Sprintf("injected-probe-fault runner=%s stage=%s", runner, stage)
}

func parityCSetupProbeOutputHasMarker(out, runner, stage string) bool {
	return strings.Contains(out, parityCSetupProbeMarker(runner, stage))
}

// probeLegVerdict is the parent-side verdict for one probe leg: the
// child must carry the exact injected marker for runner+stage (FU-093),
// in a --- FAIL (required) or --- SKIP (diagnostic) report. An organic
// undefined-symbol failure carries the wording but not the marker and is
// rejected, as is a fault fired at a different stage or by another runner.
func probeLegVerdict(out string, err error, runner, stage, mode string) error {
	switch mode {
	case "required":
		if err == nil {
			return fmt.Errorf("required %s/%s: probe child succeeded, want --- FAIL\n%s", runner, stage, out)
		}
		if !strings.Contains(out, "--- FAIL") || strings.Contains(out, "--- SKIP") {
			return fmt.Errorf("required %s/%s: probe child output must contain --- FAIL and no --- SKIP, err=%v\n%s", runner, stage, err, out)
		}
		if !parityCSetupProbeOutputHasMarker(out, runner, stage) {
			return fmt.Errorf("required %s/%s: probe child output must mention the injected marker %q, err=%v\n%s", runner, stage, parityCSetupProbeMarker(runner, stage), err, out)
		}
		return nil
	case "diagnostic":
		if err != nil {
			return fmt.Errorf("diagnostic %s/%s: probe child failed (%v), want --- SKIP\n%s", runner, stage, err, out)
		}
		if !strings.Contains(out, "--- SKIP") || strings.Contains(out, "--- FAIL") {
			return fmt.Errorf("diagnostic %s/%s: probe child output must contain --- SKIP and no --- FAIL, err=%v\n%s", runner, stage, err, out)
		}
		if !parityCSetupProbeOutputHasMarker(out, runner, stage) {
			return fmt.Errorf("diagnostic %s/%s: probe child output must mention the injected marker %q, err=%v\n%s", runner, stage, parityCSetupProbeMarker(runner, stage), err, out)
		}
		return nil
	default:
		return fmt.Errorf("unknown probe mode %q (runner=%s stage=%s)", mode, runner, stage)
	}
}

// TestParityCSetupProbeLegVerdict pins FU-093: the parent's per-leg
// verdict lives in probeLegVerdict, so reverting its marker check to a
// plain "undefined symbol" substring test fails here -- an organic load
// failure and a fault fired at the wrong stage both carry that wording
// without the exact runner/stage marker and must be rejected.
func TestParityCSetupProbeLegVerdict(t *testing.T) {
	childErr := errors.New("exit status 1")
	failOut := func(runner, stage string) string {
		return "--- FAIL: TestParityCSetupFaultProbeChild\n" +
			parityCSetupProbeMarker(runner, stage) + ": undefined symbol: tree_sitter_go_external_scanner_create\n"
	}
	skipOut := func(runner, stage string) string {
		return "--- SKIP: TestParityCSetupFaultProbeChild\n" +
			parityCSetupProbeMarker(runner, stage) + ": undefined symbol: tree_sitter_go_external_scanner_create\n"
	}
	organicFail := "--- FAIL: TestX\nload C parser: undefined symbol: tree_sitter_go_external_scanner_create\n"
	organicSkip := "--- SKIP: TestX\nload C parser: undefined symbol: tree_sitter_go_external_scanner_create\n"
	cases := []struct {
		name    string
		out     string
		err     error
		runner  string
		stage   string
		mode    string
		wantErr bool
	}{
		{name: "required exact marker passes", out: failOut("paritycase", "load"), err: childErr, runner: "paritycase", stage: "load", mode: "required"},
		{name: "required exact marker other runner passes", out: failOut("highlight", "setlanguage"), err: childErr, runner: "highlight", stage: "setlanguage", mode: "required"},
		{name: "required organic undefined symbol rejected", out: organicFail, err: childErr, runner: "paritycase", stage: "load", mode: "required", wantErr: true},
		{name: "required wrong stage rejected", out: failOut("paritycase", "load"), err: childErr, runner: "paritycase", stage: "setlanguage", mode: "required", wantErr: true},
		{name: "required wrong runner rejected", out: failOut("highlight", "load"), err: childErr, runner: "paritycase", stage: "load", mode: "required", wantErr: true},
		{name: "required child success rejected", out: "--- PASS: TestParityCSetupFaultProbeChild\n", err: nil, runner: "paritycase", stage: "load", mode: "required", wantErr: true},
		{name: "required skip verdict rejected", out: skipOut("paritycase", "load"), err: childErr, runner: "paritycase", stage: "load", mode: "required", wantErr: true},
		{name: "diagnostic exact marker passes", out: skipOut("paritycase", "load"), err: nil, runner: "paritycase", stage: "load", mode: "diagnostic"},
		{name: "diagnostic organic undefined symbol rejected", out: organicSkip, err: nil, runner: "paritycase", stage: "load", mode: "diagnostic", wantErr: true},
		{name: "diagnostic wrong stage rejected", out: skipOut("paritycase", "load"), err: nil, runner: "paritycase", stage: "setlanguage", mode: "diagnostic", wantErr: true},
		{name: "diagnostic fail verdict rejected", out: failOut("paritycase", "load"), err: childErr, runner: "paritycase", stage: "load", mode: "diagnostic", wantErr: true},
		{name: "diagnostic child error rejected", out: skipOut("paritycase", "load"), err: childErr, runner: "paritycase", stage: "load", mode: "diagnostic", wantErr: true},
		{name: "unknown mode rejected", out: failOut("paritycase", "load"), err: childErr, runner: "paritycase", stage: "load", mode: "bogus", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := probeLegVerdict(tc.out, tc.err, tc.runner, tc.stage, tc.mode)
			if tc.wantErr && err == nil {
				t.Fatalf("probeLegVerdict(mode=%q runner=%q stage=%q) = nil, want an error\n%s", tc.mode, tc.runner, tc.stage, tc.out)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("probeLegVerdict(mode=%q runner=%q stage=%q) = %v, want nil", tc.mode, tc.runner, tc.stage, err)
			}
		})
	}
}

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
	// GTS_PARITY_SETUP_PROBE_FIRE_STAGE overrides the stage at which the
	// hook actually fires (default: the requested stage). The FU-093
	// wrong-stage control uses it to inject an undefined-symbol fault at
	// load while the parent expects setlanguage.
	fireStage := os.Getenv("GTS_PARITY_SETUP_PROBE_FIRE_STAGE")
	if fireStage == "" {
		fireStage = stage
	}

	parityCSetupFault = func(lang, s string) error {
		if lang != "go" || s != fireStage {
			return nil
		}
		marker := parityCSetupProbeMarker(runner, s)
		if s == "query" {
			return &sitter.QueryError{Kind: sitter.QueryErrorStructure, Message: marker + ": undefined symbol: injected query fault"}
		}
		return errors.New(marker + ": undefined symbol: tree_sitter_go_external_scanner_create")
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
	t.Fatalf("probe runner returned without acting on injected %s fault (runner=%s required=%v)", fireStage, runner, required)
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
			if verdictErr := probeLegVerdict(out, err, tc.runner, tc.stage, "required"); verdictErr != nil {
				t.Fatalf("%v", verdictErr)
			}

			out, err = runParityCSetupProbeChild(t, tc.runner, tc.stage, "diagnostic")
			if verdictErr := probeLegVerdict(out, err, tc.runner, tc.stage, "diagnostic"); verdictErr != nil {
				t.Fatalf("%v", verdictErr)
			}
		})
	}
}

func runParityCSetupProbeChild(t *testing.T, runner, stage, mode string) (string, error) {
	t.Helper()
	return runParityCSetupProbeChildWithFireStage(t, runner, stage, stage, mode)
}

// runParityCSetupProbeChildWithFireStage runs the probe child requesting
// stage but with its hook firing at fireStage. Equal values are the real
// probe legs; differing values are the FU-093 wrong-stage control.
func runParityCSetupProbeChildWithFireStage(t *testing.T, runner, stage, fireStage, mode string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestParityCSetupFaultProbeChild$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"GTS_PARITY_SETUP_PROBE_RUNNER="+runner,
		"GTS_PARITY_SETUP_PROBE_STAGE="+stage,
		"GTS_PARITY_SETUP_PROBE_FIRE_STAGE="+fireStage,
		"GTS_PARITY_SETUP_PROBE_MODE="+mode,
	)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("probe child timed out: %w", ctx.Err())
	}
	return string(out), err
}

// TestParityCSetupFaultProbeMarkerRejectsOrganicUndefinedSymbol pins
// FU-093: the parent checks must require the unique injected marker for
// the exact runner and stage, not merely the substring "undefined
// symbol". An organic load failure (or a fault fired at the load stage
// while the parent expects setlanguage) contains "undefined symbol" but
// not the expected marker, and must be rejected.
func TestParityCSetupFaultProbeMarkerRejectsOrganicUndefinedSymbol(t *testing.T) {
	organic := "load C parser: undefined symbol: tree_sitter_go_external_scanner_create"
	if parityCSetupProbeOutputHasMarker(organic, "paritycase", "setlanguage") {
		t.Fatalf("organic undefined-symbol output must not satisfy the marker check for paritycase/setlanguage")
	}
	good := "boom " + parityCSetupProbeMarker("paritycase", "setlanguage") + ": undefined symbol: x"
	if !parityCSetupProbeOutputHasMarker(good, "paritycase", "setlanguage") {
		t.Fatalf("output containing the exact marker %q must satisfy the marker check", parityCSetupProbeMarker("paritycase", "setlanguage"))
	}
	if parityCSetupProbeOutputHasMarker(good, "paritycase", "load") {
		t.Fatalf("setlanguage marker must not satisfy a load-stage marker check")
	}
	if parityCSetupProbeOutputHasMarker(good, "highlight", "setlanguage") {
		t.Fatalf("paritycase marker must not satisfy a highlight runner marker check")
	}
}

// TestParityCSetupFaultProbeWrongStageRejected is the integration half of
// FU-093: a child whose hook fires at the load stage (returning an
// undefined-symbol error there) while the parent expects setlanguage must
// be rejected by the exact marker check, even though the child output
// contains "undefined symbol" and --- FAIL. On the pre-FU-093 parent
// check (substring "undefined symbol") this child was accepted.
func TestParityCSetupFaultProbeWrongStageRejected(t *testing.T) {
	if os.Getenv("GTS_PARITY_SETUP_PROBE_STAGE") != "" {
		t.Skip("probe child process: parent logic runs only in the outer test binary")
	}
	out, err := runParityCSetupProbeChildWithFireStage(t, "paritycase", "setlanguage", "load", "required")
	if err == nil {
		t.Fatalf("wrong-stage child succeeded, want --- FAIL at the load stage\n%s", out)
	}
	if !strings.Contains(out, "--- FAIL") || !strings.Contains(out, "undefined symbol") {
		t.Fatalf("wrong-stage child output must contain --- FAIL and 'undefined symbol' (the organic-looking fault), err=%v\n%s", err, out)
	}
	if !parityCSetupProbeOutputHasMarker(out, "paritycase", "load") {
		t.Fatalf("wrong-stage child output must carry the load-stage marker it actually fired at, err=%v\n%s", err, out)
	}
	if parityCSetupProbeOutputHasMarker(out, "paritycase", "setlanguage") {
		t.Fatalf("wrong-stage child must be rejected for the expected setlanguage stage: its output carries only the load marker\n%s", out)
	}
	if verdictErr := probeLegVerdict(out, err, "paritycase", "setlanguage", "required"); verdictErr == nil {
		t.Fatalf("probeLegVerdict must reject the wrong-stage child for the expected setlanguage stage\n%s", out)
	}
	if verdictErr := probeLegVerdict(out, err, "paritycase", "load", "required"); verdictErr != nil {
		t.Fatalf("probeLegVerdict must accept the child at the load stage it actually fired at: %v\n%s", verdictErr, out)
	}
}
