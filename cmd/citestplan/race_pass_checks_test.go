package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// raceStepRun returns the script of the one step of job whose name starts
// with prefix.
func raceStepRun(t *testing.T, wf gateWorkflow, job, prefix string) string {
	t.Helper()
	var run string
	found := 0
	for _, step := range wf.Jobs[job].Steps {
		if strings.HasPrefix(step.Name, prefix) {
			run = step.Run
			found++
		}
	}
	if found != 1 {
		t.Fatalf("job %s has %d steps whose name starts with %q, want 1", job, found, prefix)
	}
	return run
}

// TestRaceStepsRequirePasses pins the pass checks of the heavy-tier race
// steps and the empty-lane failure of both tiers. The race jobs do not run on
// a pull request, so nothing else fails when one of these lines is dropped.
func TestRaceStepsRequirePasses(t *testing.T) {
	wf := readGateWorkflow(t)
	for _, tc := range []struct {
		job, step string
		want      []string
	}{
		{"race_root_shards", "Root Package Race Tests, Examples, and Fuzz Targets", []string{
			"set -euo pipefail",
			`require_test_passes.py --json "harness_out/root-race/root.json" --min-passes 1`,
			`require_test_passes.py --json "harness_out/root-race/shard-${{ matrix.shard }}.json" --min-passes 1`,
		}},
		{"race_root_isolated", "Root Package Isolated Race Gate", []string{
			"set -euo pipefail",
			`require_test_passes.py --json "harness_out/root-race/isolated-${{ matrix.target }}.json"`,
			`"github.com/odvcencio/gotreesitter/internal/engine:${{ matrix.target }}"`,
		}},
		{"race_packages", "Non-root Race Tests", []string{
			"set -euo pipefail",
			`echo "::error::lane ${{ matrix.name }} has no packages"`,
			`-run "$test_filter" -v 2>&1 | tee "$log"`,
			`require_test_passes.py --text "$log" --min-passes 1`,
		}},
		{"packages_no_race", "Package tests without the race detector", []string{
			`echo "::error::lane ${lane} has no packages"`,
			`failed+=("${lane} (no packages)")`,
		}},
	} {
		run := raceStepRun(t, wf, tc.job, tc.step)
		for _, want := range tc.want {
			if !hasActiveLine(run, want) {
				t.Errorf("job %s, step %q: no line outside a comment, and without ||, holds %q", tc.job, tc.step, want)
			}
		}
	}
}

// TestRacePackagesStepRequiresAPass runs the race_packages step with a stub
// go command. A lane with a test filter must fail unless a top-level test
// passed, and a lane without packages must fail before it runs anything.
func TestRacePackagesStepRequiresAPass(t *testing.T) {
	wf := readGateWorkflow(t)
	script := raceStepRun(t, wf, "race_packages", "Non-root Race Tests")
	for _, tool := range []string{"bash", "python3", "tee"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is required to run the race_packages step: %v", tool, err)
		}
	}
	checker, err := os.ReadFile("../../.github/scripts/require_test_passes.py")
	if err != nil {
		t.Fatal(err)
	}
	const passLog = "=== RUN   TestA\n--- PASS: TestA (0.00s)\nPASS\nok  \texample.com/pkg\t0.01s\n"
	for _, tc := range []struct {
		name       string
		filter     string
		pkgs       string
		output     string
		goExit     string
		wantFail   bool
		wantOutput string
		wantTests  int
	}{
		{name: "filter lane with a pass", filter: "^(TestA.*)$", pkgs: "example.com/pkg", output: passLog, wantTests: 1},
		{name: "filter selects nothing", filter: "^(TestZ.*)$", pkgs: "example.com/pkg",
			output:   "testing: warning: no tests to run\nPASS\nok  \texample.com/pkg\t0.01s [no tests to run]\n",
			wantFail: true, wantOutput: "::error::0 top-level passes", wantTests: 1},
		{name: "filter selects only a skipped test", filter: "^(TestA.*)$", pkgs: "example.com/pkg",
			output:   "=== RUN   TestA\n--- SKIP: TestA (0.00s)\nPASS\nok  \texample.com/pkg\t0.01s\n",
			wantFail: true, wantOutput: "::error::0 top-level passes", wantTests: 1},
		{name: "go test fails after a pass", filter: "^(TestA.*)$", pkgs: "example.com/pkg", output: passLog, goExit: "1",
			wantFail: true, wantTests: 1},
		{name: "lane without packages", filter: "^(TestA.*)$", pkgs: "",
			wantFail: true, wantOutput: "::error::lane lane-x has no packages"},
		{name: "lane without a filter is not checked", pkgs: "example.com/pkg", output: "ok  \texample.com/pkg\t0.01s\n", wantTests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			scripts := filepath.Join(root, ".github", "scripts")
			for _, dir := range []string{bin, scripts} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(scripts, "require_test_passes.py"), checker, 0o644); err != nil {
				t.Fatal(err)
			}
			goLog := filepath.Join(root, "go.log")
			stub := `#!/usr/bin/env bash
if [ "$1" = run ]; then
  printf '%s' "$GTS_TEST_PKGS"
  exit 0
fi
printf '%s\n' "$*" >> "$GTS_TEST_GO_LOG"
printf '%s' "$GTS_TEST_OUTPUT"
exit "${GTS_TEST_GO_EXIT:-0}"
`
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			step := strings.NewReplacer(
				"${{ matrix.name }}", "lane-x",
				"${{ matrix.test_filter }}", tc.filter,
			).Replace(script)
			if strings.Contains(step, "${{") {
				t.Fatalf("step still holds a workflow expression: %s", step)
			}
			cmd := exec.Command("bash", "-c", step)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"RUNNER_TEMP="+root, "GTS_TEST_PKGS="+tc.pkgs, "GTS_TEST_OUTPUT="+tc.output,
				"GTS_TEST_GO_LOG="+goLog, "GTS_TEST_GO_EXIT="+tc.goExit)
			output, err := cmd.CombinedOutput()
			if (err != nil) != tc.wantFail {
				t.Fatalf("err=%v, want failure %t; output=%s", err, tc.wantFail, output)
			}
			if tc.wantOutput != "" && !strings.Contains(string(output), tc.wantOutput) {
				t.Fatalf("output omits %q: %s", tc.wantOutput, output)
			}
			calls, err := os.ReadFile(goLog)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			var tests []string
			if text := strings.TrimSpace(string(calls)); text != "" {
				tests = strings.Split(text, "\n")
			}
			if len(tests) != tc.wantTests {
				t.Fatalf("go test ran %d times, want %d: %s", len(tests), tc.wantTests, calls)
			}
			for _, call := range tests {
				if !strings.HasPrefix(call, "test "+tc.pkgs+" -race ") {
					t.Fatalf("go test call does not start with the lane's packages and -race: %s", call)
				}
				if hasFilter := strings.Contains(call, " -run "+tc.filter+" -v"); hasFilter != (tc.filter != "") {
					t.Fatalf("go test call for filter %q: %s", tc.filter, call)
				}
			}
		})
	}
}

// hasActiveLine reports whether a line of the script holds want before any
// comment and has no ||, so a check that is commented out or followed by
// || true does not count.
func hasActiveLine(run, want string) bool {
	for _, line := range strings.Split(run, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		if strings.Contains(line, want) && !strings.Contains(line, "||") {
			return true
		}
	}
	return false
}

// TestPackagesNoRaceFailsAnEmptyLane runs the packages_no_race step with a
// stub go command that lists no package for one lane. The step must still
// run the lanes after it, then fail and name the empty lane.
func TestPackagesNoRaceFailsAnEmptyLane(t *testing.T) {
	wf := readGateWorkflow(t)
	script := raceStepRun(t, wf, "packages_no_race", "Package tests without the race detector")
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	stub := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> \"$CALLS\"\n" +
		"if [ \"$1\" = run ]; then [ \"$4\" = empty ] || echo \"example.org/p/$4\"; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), "CALLS=" + calls,
		"LANES=a empty c", "GRAMMARGEN_SKIP=x"}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("a lane without packages must fail the step:\n%s", out)
	}
	for _, want := range []string{"::error::lane empty has no packages", "::error::lanes failed: empty (no packages)"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output omits %q:\n%s", want, out)
		}
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "test example.org/p/c -count=1") {
		t.Errorf("the lane after the empty one must still run:\n%s", log)
	}
	if strings.Contains(string(log), "test -count=1") {
		t.Errorf("the empty lane must not run go test:\n%s", log)
	}
}
