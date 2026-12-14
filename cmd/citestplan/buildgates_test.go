package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Exercise the actual workflow shell, so adding a needs edge without enforcing
// its result (or enforcing an unbound environment variable) cannot pass.
type gateWorkflowStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Env  map[string]string `yaml:"env"`
	With map[string]string `yaml:"with"`
	Run  string            `yaml:"run"`
}

type gateWorkflow struct {
	Jobs map[string]struct {
		Needs    yaml.Node         `yaml:"needs"`
		RunsOn   string            `yaml:"runs-on"`
		If       string            `yaml:"if"`
		Outputs  map[string]string `yaml:"outputs"`
		Timeout  int               `yaml:"timeout-minutes"`
		Strategy struct {
			FailFast *bool `yaml:"fail-fast"`
			Matrix   struct {
				Language []string `yaml:"language"`
			} `yaml:"matrix"`
		} `yaml:"strategy"`
		Permissions map[string]string  `yaml:"permissions"`
		Steps       []gateWorkflowStep `yaml:"steps"`
	} `yaml:"jobs"`
}

// The build job has a few steps now (checkout, language-job check, gate); the
// gate is the one named "Check Required Build Gate".
func buildGateStep(t *testing.T, wf gateWorkflow) gateWorkflowStep {
	t.Helper()
	var found []gateWorkflowStep
	for _, step := range wf.Jobs["build"].Steps {
		if step.Name == "Check Required Build Gate" {
			found = append(found, step)
		}
	}
	if len(found) != 1 {
		t.Fatalf("expected one aggregate step, got %d", len(found))
	}
	return found[0]
}

func readGateWorkflow(t *testing.T) gateWorkflow {
	t.Helper()
	path := os.Getenv("GTS_TEST_GATE_WORKFLOW")
	if path == "" {
		path = "../../.github/workflows/ci.yml"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var wf gateWorkflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	return wf
}

func TestO1BuildAggregateRequiresGateResults(t *testing.T) {
	wf := readGateWorkflow(t)
	build := wf.Jobs["build"]
	step := buildGateStep(t, wf)
	base := map[string]string{
		"IS_PULL_REQUEST": "true", "IS_MANUAL_RUN": "false",
		"RUN_CODE_CI": "true", "EXHAUSTIVE_PARITY_SCOPE": "false",
		"RUN_EDITOR_LATENCY": "true", "TIER": "heavy", "RUN_CCORE_EQUALITY": "true",
	}
	for key := range step.Env {
		if strings.HasSuffix(key, "_RESULT") {
			base[key] = "success"
		}
	}
	// A heavy run skips the light-only package tests.
	base["PACKAGES_NO_RACE_RESULT"] = "skipped"
	run := func(overrides map[string]string) ([]byte, error) {
		cmd := exec.Command("bash", "-c", step.Run)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		for key, value := range base {
			if v, ok := overrides[key]; ok {
				value = v
			}
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		return cmd.CombinedOutput()
	}
	// The heavy tier requires every gate below.
	if out, err := run(nil); err != nil {
		t.Fatalf("successful code gates rejected: %v\n%s", err, out)
	}
	for _, gate := range []string{"exhaustive_parity_scope", "parity-cgo", "apidiff", "editor_latency", "wasm_cross_build", "ccore-equality-cgo"} {
		t.Run(gate, func(t *testing.T) {
			if !containsGate(build.Needs, gate) {
				t.Fatalf("build.needs omits %s", gate)
			}
			key := ""
			for name, value := range step.Env {
				if value == "${{ needs."+gate+".result }}" {
					key = name
				}
			}
			if key == "" {
				t.Fatalf("aggregate does not bind %s.result", gate)
			}
			for _, result := range []string{"failure", "cancelled", "skipped"} {
				out, err := run(map[string]string{key: result})
				if err == nil || !strings.Contains(string(out), gate+" finished with result="+result) {
					t.Errorf("%s must block build: err=%v output=%s", result, err, out)
				}
			}
		})
	}
	// A cancelled scope job emits no outputs. Its dependent jobs never run,
	// so neither the missing flag nor their cancellation can mean docs-only.
	for _, result := range []string{"failure", "cancelled", "skipped"} {
		t.Run("missing scope outputs/"+result, func(t *testing.T) {
			out, err := run(map[string]string{
				"EXHAUSTIVE_PARITY_SCOPE_RESULT": result,
				"RUN_CODE_CI":                    "",
				"EXHAUSTIVE_PARITY_SCOPE":        "",
			})
			if err == nil || !strings.Contains(string(out), "exhaustive_parity_scope finished with result="+result) ||
				!strings.Contains(string(out), "exhaustive_parity_scope emitted invalid run_code_ci=") {
				t.Fatalf("missing scope outputs must block build: err=%v output=%s", err, out)
			}
		})
	}
	if _, exists := wf.Jobs["grammargen_visibility"]; exists {
		t.Error("obsolete grammargen_visibility job still exists")
	}
}

// In the heavy tier the scope rule may skip editor_latency, but the gate must
// then see exactly "skipped"; a skip that the rule did not request still
// blocks the build. TestBuildGateTiers covers the light tier.
func TestBuildGateEditorLatencyScope(t *testing.T) {
	wf := readGateWorkflow(t)
	step := buildGateStep(t, wf)
	if step.Env["RUN_EDITOR_LATENCY"] != "${{ needs.exhaustive_parity_scope.outputs.run_editor_latency }}" {
		t.Fatalf("build must bind the scope output: %q", step.Env["RUN_EDITOR_LATENCY"])
	}
	if got := wf.Jobs["exhaustive_parity_scope"].Outputs["run_editor_latency"]; got != "${{ steps.scope.outputs.run_editor_latency }}" {
		t.Fatalf("scope job must declare run_editor_latency: %q", got)
	}
	if !strings.Contains(wf.Jobs["editor_latency"].If, "needs.exhaustive_parity_scope.outputs.run_editor_latency == 'true'") {
		t.Fatalf("editor_latency condition omits the scope output: %s", wf.Jobs["editor_latency"].If)
	}
	// editor_latency is a matrix; needs.editor_latency.result is success only if
	// every leg succeeds. The gate sees that one aggregate: any leg that failed
	// or was cancelled shows as failure or cancelled and blocks the build.
	if got := wf.Jobs["editor_latency"].Strategy.Matrix.Language; len(got) != 10 {
		t.Fatalf("editor_latency must be a matrix of ten languages: %v", got)
	}
	run := func(event, value, result string) ([]byte, error) {
		env := map[string]string{
			"IS_PULL_REQUEST": fmt.Sprint(event == "pull_request"),
			"IS_MANUAL_RUN":   fmt.Sprint(event == "workflow_dispatch"),
			"RUN_CODE_CI":     "true", "EXHAUSTIVE_PARITY_SCOPE": "false",
			"RUN_EDITOR_LATENCY": value, "TIER": "heavy", "RUN_CCORE_EQUALITY": "true",
		}
		for key := range step.Env {
			if strings.HasSuffix(key, "_RESULT") {
				env[key] = "success"
			}
		}
		env["PACKAGES_NO_RACE_RESULT"] = "skipped"
		env["EDITOR_LATENCY_RESULT"] = result
		cmd := exec.Command("bash", "-c", step.Run)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		for key, value := range env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		return cmd.CombinedOutput()
	}
	for _, event := range []string{"pull_request", "workflow_dispatch"} {
		for _, tc := range []struct {
			value, result string
			pass          bool
			msg           string
		}{
			{"true", "success", true, ""},
			{"true", "skipped", false, "editor_latency finished with result=skipped"},
			{"true", "failure", false, "editor_latency finished with result=failure"},
			{"true", "cancelled", false, "editor_latency finished with result=cancelled"},
			{"false", "skipped", true, ""},
			{"false", "success", false, "requires skipped"},
			{"false", "failure", false, "requires skipped"},
			{"false", "cancelled", false, "requires skipped"},
			{"", "skipped", false, "invalid run_editor_latency="},
			{"maybe", "success", false, "invalid run_editor_latency=maybe"},
		} {
			out, err := run(event, tc.value, tc.result)
			if tc.pass && err != nil {
				t.Errorf("%s value=%q result=%s must pass: %v\n%s", event, tc.value, tc.result, err, out)
			}
			if !tc.pass && (err == nil || !strings.Contains(string(out), tc.msg)) {
				t.Errorf("%s value=%q result=%s must fail with %q: err=%v\n%s", event, tc.value, tc.result, tc.msg, err, out)
			}
		}
	}
	// A push is neither: the job does not run there and the gate ignores it.
	if out, err := run("push", "true", "skipped"); err != nil {
		t.Errorf("push must not require editor_latency: %v\n%s", err, out)
	}
}

func containsGate(names yaml.Node, target string) bool {
	for _, name := range names.Content {
		if name.Value == target {
			return true
		}
	}
	return false
}

func TestSharedSkippedGapParityGateRunsEachGrammar(t *testing.T) {
	wf := readGateWorkflow(t)
	var script string
	for _, step := range wf.Jobs["parity-cgo"].Steps {
		if strings.Contains(step.Run, "TestSharedSkippedGapLockedC") {
			if script != "" {
				t.Fatal("shared skipped-gap tests have duplicate parity steps")
			}
			script = step.Run
		}
	}
	if script == "" || !containsGate(wf.Jobs["build"].Needs, "parity-cgo") {
		t.Fatal("shared skipped-gap tests must run in the required parity gate")
	}
	for _, tool := range []string{"python3", "tee"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is required to run the shared skipped-gap step: %v", tool, err)
		}
	}
	witness, err := os.ReadFile("../../.github/scripts/require_test_passes.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		failGrammar  string
		omitPass     string
		omitSubtests bool
		wantFail     bool
		wantOutput   string
	}{
		{name: "pass", wantOutput: "--- PASS: TestSharedSkippedGapLockedC (0.00s)"},
		{name: "fail=javascript", failGrammar: "javascript", wantFail: true},
		{name: "missing pass for one test", omitPass: "TestSharedSkippedGapLockedC", wantFail: true, wantOutput: "::error::no top-level PASS line for TestSharedSkippedGapLockedC"},
		{name: "missing subtest pass lines", omitSubtests: true, wantFail: true, wantOutput: "::error::no PASS line for TestSharedSkippedGapLockedC/javascript"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "cgo_harness", "docker"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, ".github", "scripts"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".github", "scripts", "require_test_passes.py"), witness, 0o644); err != nil {
				t.Fatal(err)
			}
			seedLog, runnerLog := filepath.Join(root, "seed.log"), filepath.Join(root, "runner.log")
			stubs := map[string]string{
				"cgo_harness/seed_parity_repos.sh": `printf '%s\n' "$*" >> "$GTS_TEST_SEED_LOG"`,
				"cgo_harness/docker/run_parity_in_docker.sh": `
printf '%s %s\n' "$GOMAXPROCS" "$*" >> "$GTS_TEST_RUNNER_LOG"
if [[ -n "${GTS_TEST_FAIL_GRAMMAR:-}" && "$*" == *"/$GTS_TEST_FAIL_GRAMMAR"* ]]; then
  exit 1
fi
grammar=javascript
case "$*" in *"/typescript"*) grammar=typescript ;; esac
for name in TestSharedSkippedGapLockedC TestSharedSkippedGapInvalidPrefixLockedC TestSharedSkippedGapEditSession TestSharedSkippedGapEditSessionProfiled; do
  if [[ -n "${GTS_TEST_OMIT_PASS:-}" && "$name" == "$GTS_TEST_OMIT_PASS" ]]; then
    continue
  fi
  printf '=== RUN %s/%s\n' "$name" "$grammar"
  printf -- '--- PASS: %s (0.00s)\n' "$name"
  if [[ -z "${GTS_TEST_OMIT_SUBTESTS:-}" ]]; then
    printf '    --- PASS: %s/%s (0.00s)\n' "$name" "$grammar"
  fi
done`,
			}
			for path, stub := range stubs {
				if err := os.WriteFile(filepath.Join(root, path), []byte(stub), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			omitSubtests := ""
			if tc.omitSubtests {
				omitSubtests = "1"
			}
			cmd := exec.Command("bash", "-c", script)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "RUNNER_TEMP="+root, "GTS_TEST_SEED_LOG="+seedLog,
				"GTS_TEST_RUNNER_LOG="+runnerLog, "GTS_TEST_FAIL_GRAMMAR="+tc.failGrammar,
				"GTS_TEST_OMIT_PASS="+tc.omitPass, "GTS_TEST_OMIT_SUBTESTS="+omitSubtests)
			output, err := cmd.CombinedOutput()
			if (err != nil) != tc.wantFail {
				t.Fatalf("parity gate %s: err=%v output=%s", tc.name, err, output)
			}
			if tc.wantOutput != "" && !strings.Contains(string(output), tc.wantOutput) {
				t.Fatalf("parity gate %s output omits %q: %s", tc.name, tc.wantOutput, output)
			}
			grams := []string{"javascript", "typescript"}
			if tc.wantFail {
				grams = grams[:1]
			}
			for path, runner := range map[string]bool{seedLog: false, runnerLog: true} {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				lines := strings.Split(strings.TrimSpace(string(data)), "\n")
				if len(lines) != len(grams) {
					t.Fatalf("calls=%d, want %d: %s", len(lines), len(grams), data)
				}
				for i, grammar := range grams {
					if !runner {
						if !strings.HasSuffix(lines[i], "--langs "+grammar) {
							t.Fatalf("seed must select one grammar: %s", lines[i])
						}
						continue
					}
					pattern := "-run '^(TestSharedSkippedGapLockedC|TestSharedSkippedGapInvalidPrefixLockedC|TestSharedSkippedGapEditSession(Profiled)?)/" + grammar + "$'"
					if !strings.HasPrefix(lines[i], "1 ") || !strings.Contains(lines[i], "--no-build") ||
						!strings.Contains(lines[i], "-tags treesitter_c_parity") || !strings.Contains(lines[i], pattern) {
						t.Fatalf("all four regressions must run in one Docker process per grammar: %s", lines[i])
					}
				}
			}
		})
	}
}

func TestWasmCrossBuildTargetsHaveSeparateBudgets(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Timeout  int `yaml:"timeout-minutes"`
			Strategy struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct {
					GOOS []string `yaml:"goos"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
			Steps []struct {
				Run string            `yaml:"run"`
				Env map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	job := wf.Jobs["wasm_cross_build"]
	if job.Timeout != 10 || job.Strategy.FailFast == nil || *job.Strategy.FailFast || strings.Join(job.Strategy.Matrix.GOOS, ",") != "js,wasip1" {
		t.Fatalf("Wasm targets must each retain a 10-minute budget without fail-fast: %+v", job)
	}
	builds := 0
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "go build") {
			builds++
			if step.Run != "go build ./..." || step.Env["GOOS"] != "${{ matrix.goos }}" || step.Env["GOARCH"] != "wasm" {
				t.Errorf("Wasm step must build the full module for its matrix target: %+v", step)
			}
		}
	}
	if builds != 1 {
		t.Fatalf("build steps per Wasm target = %d, want 1", builds)
	}
	wfGate := readGateWorkflow(t)
	if !containsGate(wfGate.Jobs["build"].Needs, "wasm_cross_build") {
		t.Fatal("aggregate build gate must require both Wasm targets")
	}
}

func TestO1APIDiffUsesLatestStableTag(t *testing.T) {
	wf := readGateWorkflow(t)
	var script string
	for _, step := range wf.Jobs["apidiff"].Steps {
		if strings.Contains(step.Run, "APIDIFF_BASELINE_TAG=") {
			script = step.Run
		}
	}
	// Execute the production selector and its empty-tag guard, stopping before
	// API export (which needs Go dependencies and is tested by the apidiff job).
	start := strings.Index(script, "APIDIFF_BASELINE_TAG=")
	end := strings.Index(script, "OLD_DIR=")
	if start < 0 || end <= start {
		t.Fatal("apidiff does not derive and validate its tag baseline")
	}
	selector := "set -euo pipefail\n" + script[start:end]
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("-c", "user.name=CI test", "-c", "user.email=ci@example.org", "commit", "--allow-empty", "-qm", "fixture")
	run := func() ([]byte, error) {
		cmd := exec.Command("bash", "-c", selector)
		cmd.Dir = dir
		return cmd.CombinedOutput()
	}
	if out, err := run(); err == nil || !strings.Contains(string(out), "no stable version tag") {
		t.Fatalf("missing baseline must fail: %v\n%s", err, out)
	}
	for _, tag := range []string{"v0.9.0", "v0.49.0", "v0.55.0", "v1.0.0-rc.1", "v9.0.0-beta.1", "v3-not-a-release"} {
		git("tag", tag)
	}
	for _, want := range []string{"v0.55.0", "v0.55.1", "v0.100.0", "v1.0.0"} {
		if want != "v0.55.0" {
			git("tag", want)
		}
		out, err := run()
		if err != nil || strings.TrimSpace(string(out)) != fmt.Sprintf("Using public API baseline %s", want) {
			t.Fatalf("latest stable tag = %s: %v\n%s", want, err, out)
		}
	}
}
