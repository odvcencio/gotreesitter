package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Lanes of race_packages that packages_no_race leaves out, because
// draft-correctness runs their packages in full, and the package filter each
// one must keep for that to hold.
var lanesCoveredByCorrectness = map[string]string{
	"grammars-a-c":   "/grammars($|/runtime$)",
	"grammars-d-j":   "/grammars($|/runtime$)",
	"grammars-k-p":   "/grammars($|/runtime$)",
	"grammars-q-z":   "/grammars($|/runtime$)",
	"grammars-other": "/grammars($|/runtime$)",
	"parse":          "/roottest/parse$",
	"admission":      "/roottest/admission$",
}

// A light run tests every non-root package: each race_packages lane runs in
// exactly one packages_no_race shard, or draft-correctness runs its packages.
// grammargen runs as the stable subset of grammargen_stable.
func TestPackagesNoRaceCoversEveryRaceLane(t *testing.T) {
	raw := readRawWorkflow(t)
	jobs, _ := raw["jobs"].(map[string]any)
	job, _ := jobs["packages_no_race"].(map[string]any)
	strategy, _ := job["strategy"].(map[string]any)
	matrix, _ := strategy["matrix"].(map[string]any)
	include, _ := matrix["include"].([]any)
	if len(include) < 2 || len(include) > 4 {
		t.Fatalf("packages_no_race needs 2 to 4 shards, has %d", len(include))
	}
	if strategy["fail-fast"] != false {
		t.Error("every shard must finish: fail-fast must be false")
	}
	seen := map[string]int{}
	for _, entry := range include {
		leg, _ := entry.(map[string]any)
		for _, lane := range strings.Fields(fmt.Sprint(leg["lanes"])) {
			seen[lane]++
			if lane == "grammargen" && leg["go_version_file"] != "cgo_harness/go.mod" {
				t.Errorf("the grammargen shard needs cgo_harness's toolchain floor: %v", leg["go_version_file"])
			}
		}
	}
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	raceLanes := map[string]bool{}
	for _, lane := range wf.Jobs["race_packages"].Strategy.Matrix.Include {
		raceLanes[lane.Name] = true
		if filter, ok := lanesCoveredByCorrectness[lane.Name]; ok {
			if seen[lane.Name] != 0 {
				t.Errorf("lane %s is covered by draft-correctness and must not run in a shard too", lane.Name)
			}
			if lane.PackageFilter != filter || lane.TestFilter == "" && lane.Name != "parse" && lane.Name != "admission" {
				// The grammars lanes only split one package set by test name.
				t.Errorf("lane %s changed (filter %q, test filter %q): recheck its coverage by draft-correctness", lane.Name, lane.PackageFilter, lane.TestFilter)
			}
			continue
		}
		if seen[lane.Name] != 1 {
			t.Errorf("race lane %s runs in %d packages_no_race shards, want 1", lane.Name, seen[lane.Name])
		}
	}
	for lane := range lanesCoveredByCorrectness {
		if !raceLanes[lane] {
			t.Errorf("lanesCoveredByCorrectness names %s, which race_packages no longer has", lane)
		}
	}
	for lane, n := range seen {
		if lane != "grammargen" && !raceLanes[lane] {
			t.Errorf("shard lane %s is not a race_packages lane", lane)
		}
		if lane == "grammargen" && n != 1 {
			t.Errorf("grammargen runs in %d shards, want 1", n)
		}
	}
	if seen["grammargen"] != 1 {
		t.Error("no shard runs grammargen")
	}

	gate := readGateWorkflow(t)
	var correctness string
	for _, step := range gate.Jobs["draft-correctness"].Steps {
		if strings.Contains(step.Run, "go test ") {
			correctness = step.Run
		}
	}
	if !regexp.MustCompile(`(?m)^go test \. \./internal/engine \./grammars \./grammars/runtime \./roottest/admission \./roottest/bench \./roottest/parse -count=1 `).MatchString(correctness) {
		t.Fatalf("draft-correctness must run ./internal/engine ./grammars ./grammars/runtime ./roottest/admission ./roottest/parse in full:\n%s", correctness)
	}

	var stableSkip, step gateWorkflowStep
	for _, s := range gate.Jobs["grammargen_stable"].Steps {
		if strings.Contains(s.Run, "go test ./grammargen -race") {
			stableSkip = s
		}
	}
	for _, s := range gate.Jobs["packages_no_race"].Steps {
		if strings.Contains(s.Run, "go run ./cmd/citestplan -lane") {
			step = s
		}
	}
	if step.Run == "" {
		t.Fatal("packages_no_race does not take its packages from cmd/citestplan -lane")
	}
	if strings.Contains(step.Run, "-race") {
		t.Error("packages_no_race must run without the race detector")
	}
	if want := "-skip '" + step.Env["GRAMMARGEN_SKIP"] + "'"; step.Env["GRAMMARGEN_SKIP"] == "" || !strings.Contains(stableSkip.Run, want) {
		t.Errorf("GRAMMARGEN_SKIP must equal grammargen_stable's -skip list: %q", step.Env["GRAMMARGEN_SKIP"])
	}
	if step.Env["LANES"] != "${{ matrix.lanes }}" {
		t.Errorf("the step must read its lanes from the matrix: %q", step.Env["LANES"])
	}

	// Run the step with a stub go: every lane runs, and one failed lane fails the step.
	for _, failLane := range []string{"", "b"} {
		dir := t.TempDir()
		calls := filepath.Join(dir, "calls")
		stub := "#!/bin/bash\nprintf '%s\\n' \"$*\" >> \"$CALLS\"\n" +
			"if [ \"$1\" = run ]; then echo \"example.org/p/$4\"; exit 0; fi\n" +
			"if [ -n \"$FAIL_LANE\" ] && [[ \" $* \" == *\" example.org/p/$FAIL_LANE \"* ]]; then exit 1; fi\nexit 0\n"
		if err := os.WriteFile(filepath.Join(dir, "go"), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", step.Run)
		cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "CALLS=" + calls, "FAIL_LANE=" + failLane,
			"LANES=a b grammargen c", "GRAMMARGEN_SKIP=" + step.Env["GRAMMARGEN_SKIP"]}
		out, err := cmd.CombinedOutput()
		if (err != nil) != (failLane != "") {
			t.Fatalf("fail lane %q: err=%v\n%s", failLane, err, out)
		}
		if failLane != "" && !strings.Contains(string(out), "lanes failed: b") {
			t.Errorf("the failed lane must be named: %s", out)
		}
		log, _ := os.ReadFile(calls)
		for _, want := range []string{
			"run ./cmd/citestplan -lane a\n", "test example.org/p/a -count=1 -timeout 12m -p 1\n",
			"test example.org/p/b -count=1", "test example.org/p/c -count=1",
			"test ./grammargen -count=1 -timeout 15m -skip " + step.Env["GRAMMARGEN_SKIP"] + "\n",
		} {
			if !strings.Contains(string(log), want) {
				t.Errorf("fail lane %q: missing call %q in:\n%s", failLane, want, log)
			}
		}
	}
}

// The focused_tests job and the other duplicate runs are gone: the tests
// they ran are covered by draft-correctness, and a pass-event step right
// after it fails unless each moved test reported a top-level pass.
func TestDraftCorrectnessPassEventGateCoversMovedTests(t *testing.T) {
	wf := readGateWorkflow(t)
	if _, ok := wf.Jobs["draft_focused_tests"]; ok {
		t.Error("draft_focused_tests job must be removed; draft-correctness covers its tests")
	}
	if containsGate(wf.Jobs["build"].Needs, "draft_focused_tests") {
		t.Error("build.needs must not contain draft_focused_tests")
	}
	gate := buildGateStep(t, wf)
	for key, value := range gate.Env {
		if key == "DRAFT_FOCUSED_RESULT" || value == "${{ needs.draft_focused_tests.result }}" {
			t.Errorf("build gate must not bind draft_focused_tests: %s=%s", key, value)
		}
	}
	if strings.Contains(gate.Run, "draft_focused_tests") || strings.Contains(gate.Run, "DRAFT_FOCUSED_RESULT") {
		t.Error("build gate must not require draft_focused_tests")
	}
	steps := wf.Jobs["draft-correctness"].Steps
	var correctness, passGate *gateWorkflowStep
	for i := range steps {
		step := &steps[i]
		if strings.Contains(step.Run, "go test ") {
			if correctness != nil {
				t.Fatal("draft-correctness must have exactly one step that runs go test")
			}
			correctness = step
		}
		if strings.Contains(step.Run, "require_test_passes.py --json") {
			if passGate != nil {
				t.Fatal("draft-correctness must have exactly one pass-event step")
			}
			passGate = step
		}
	}
	if correctness == nil {
		t.Fatal("draft-correctness has no go test step")
	}
	if passGate == nil {
		t.Fatal("draft-correctness has no require_test_passes.py --json step")
	}
	for _, want := range []string{
		"set -euo pipefail",
		`go test . ./internal/engine ./grammars ./grammars/runtime ./roottest/admission ./roottest/bench ./roottest/parse -count=1 -json `,
		`tee "$json"`,
		"$RUNNER_TEMP",
		`"Output"`,
	} {
		if !strings.Contains(correctness.Run, want) {
			t.Errorf("correctness step must contain %q:\n%s", want, correctness.Run)
		}
	}
	if passGate.If != "${{ !cancelled() }}" {
		t.Errorf("pass-event step must run even when the correctness step fails: %s", passGate.If)
	}
	if strings.Contains(passGate.Run, "go test ") {
		t.Errorf("pass-event step must not contain 'go test ' (light coverage reads the last such step):\n%s", passGate.Run)
	}
	if !strings.Contains(passGate.Run, `--json "$json"`) {
		t.Errorf("pass-event step must read the correctness JSON file:\n%s", passGate.Run)
	}
	for _, want := range []string{
		"github.com/odvcencio/gotreesitter/roottest/parse:TestIssue454ReconstructedSessionMatrix",
		"github.com/odvcencio/gotreesitter/roottest/parse:TestIncrementalInvariantProbeLedger",
		"github.com/odvcencio/gotreesitter/roottest/parse:TestIncrementalNoEditAllocations",
		"github.com/odvcencio/gotreesitter/roottest/admission:TestRouteReachabilityTable",
		"github.com/odvcencio/gotreesitter/roottest/admission:FuzzAdmissionRouteEquality",
		"github.com/odvcencio/gotreesitter/internal/engine:TestLookupActionIndexSmallUsesDenseTokenRows",
		"github.com/odvcencio/gotreesitter/internal/engine:TestLookupActionIndexSmallUsesFullTokenRowsForOtherLanguages",
		"github.com/odvcencio/gotreesitter/internal/engine:TestLookupActionIndexSmallUsesFullSymbolRowsForGo",
	} {
		if !strings.Contains(passGate.Run, want) {
			t.Errorf("pass-event step must require %s", want)
		}
	}
	raw := readRawWorkflow(t)
	jobs, _ := raw["jobs"].(map[string]any)
	job, _ := jobs["draft-correctness"].(map[string]any)
	rawSteps, _ := job["steps"].([]any)
	shell := ""
	for _, entry := range rawSteps {
		step, _ := entry.(map[string]any)
		if run, _ := step["run"].(string); strings.Contains(run, "go test ") {
			shell, _ = step["shell"].(string)
		}
	}
	if shell != "bash" {
		t.Errorf("correctness step must use shell: bash so pipefail applies, got %q", shell)
	}
}

func TestRemovedDuplicateStepsAndCompileParts(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "testcompile") {
		t.Error("ci.yml must not mention the removed testcompile part")
	}
	if !strings.Contains(text, "part: [build, guards, vet]") {
		t.Error("compile matrix must be [build, guards, vet]")
	}
	wf := readGateWorkflow(t)
	stepNames := func(job string) map[string]gateWorkflowStep {
		out := map[string]gateWorkflowStep{}
		for _, step := range wf.Jobs[job].Steps {
			out[step.Name] = step
		}
		return out
	}
	compile := stepNames("compile")
	for _, removed := range []string{
		"Test Compile",
		"Test route reachability table",
		"Incremental invariant sessions and no-edit allocation gate",
	} {
		if _, ok := compile[removed]; ok {
			t.Errorf("compile step %q is a duplicate run and must be removed", removed)
		}
	}
	for _, kept := range []string{
		"Incremental invariant ledger does not increase",
		"Test immediate token precedence",
		"Test generated repeat associativity",
		"Test generated supertype aliases",
	} {
		if _, ok := compile[kept]; !ok {
			t.Errorf("compile step %q must be kept", kept)
		}
	}
	selfTest, ok := compile["Require-test-passes script contracts"]
	if !ok {
		t.Error("guards must run the require_test_passes.py self-test as its own step")
	} else {
		if selfTest.If != "matrix.part == 'guards'" {
			t.Errorf("self-test step must run only in guards: %s", selfTest.If)
		}
		if !strings.Contains(selfTest.Run, "python3 .github/scripts/require_test_passes_test.py") {
			t.Errorf("self-test step must run require_test_passes_test.py:\n%s", selfTest.Run)
		}
	}
	for _, want := range []string{"Build", "Build without copyleft-licensed grammars", "Vet"} {
		step, ok := compile[want]
		if !ok {
			t.Errorf("compile step %q must exist", want)
			continue
		}
		if !strings.Contains(step.Run, `-p="$(nproc)"`) {
			t.Errorf("hosted compile step %q must use -p=\"$(nproc)\":\n%s", want, step.Run)
		}
		if step.Env["RUNNER_ENVIRONMENT"] != "${{ runner.environment }}" || !strings.Contains(step.Run, "self-hosted") {
			t.Errorf("compile step %q must keep self-hosted runners at the workflow limits: %+v\n%s", want, step.Env, step.Run)
		}
	}
	if step, ok := compile["Staticcheck (real-bug checks only)"]; !ok {
		t.Error("staticcheck step must exist")
	} else if !strings.Contains(step.Run, `GOMAXPROCS="$(nproc)"`) || !strings.Contains(step.Run, "self-hosted") {
		t.Errorf("staticcheck must set GOMAXPROCS from nproc on hosted runners only:\n%s", step.Run)
	}
	reported := false
	for _, step := range compile {
		if strings.Contains(step.Run, "nproc") && strings.Contains(step.Run, "free -m") {
			reported = true
		}
	}
	if !reported {
		t.Error("compile job must print nproc and free -m once")
	}
	fuzz := stepNames("admission_route_equality_fuzz")
	if _, ok := fuzz["Route-equality seed corpus regression (required)"]; ok {
		t.Error("seed corpus regression step must be removed; draft-correctness runs the seeds")
	}
	if _, ok := fuzz["Route-equality bounded live fuzzing, 45s (advisory)"]; !ok {
		t.Error("advisory live-fuzzing step must be kept")
	}
}

func TestLexerLockedCRegressionStepRequiresPasses(t *testing.T) {
	wf := readGateWorkflow(t)
	var step *gateWorkflowStep
	for i := range wf.Jobs["parity-cgo"].Steps {
		if wf.Jobs["parity-cgo"].Steps[i].Name == "Lexer and grammar locked-C regressions" {
			step = &wf.Jobs["parity-cgo"].Steps[i]
		}
	}
	if step == nil {
		t.Fatal("parity-cgo has no Lexer and grammar locked-C regressions step")
	}
	for _, dead := range []string{
		"TestAWKDispatchBlockerRoutes",
		"TestAWKDispatchBlockerReceiptDocument",
		"TestYAMLOneBytePrintableEOFAdmissionMatchesLockedC",
		"TestOCamlCommentEOFLockedCParity",
	} {
		if strings.Contains(step.Run, dead) {
			t.Errorf("dead test name %s must be removed from the locked-C loop", dead)
		}
	}
	for _, want := range []string{
		"for grammar in c yaml commonlisp gleam haskell ocaml org teal; do",
		"TestTokenSourceRecoveryFrontierMatchesFreshC TestTokenSourceRecoveryVerificationFailure",
		"TestYAMLRecoveredMappingQuotesLockedC TestYAMLResultCompatibilityErrorsLockedC",
		"TestCommonLispReadTimeFieldLockedCParity",
		"TestGleamIntegerSelfConflictLockedCParity",
		"TestHaskellLayoutEndLockedCParity",
		"TestOCamlCommentEOFErrorVerdictMatchesLockedC TestOCamlCommentCharLiteralInnerCloseIsCExact TestOCamlCommentUnterminatedAtEOFIsCExact",
		"TestOrgExpressionAliasLockedCParity",
		"TestTealStringAliasLockedCParity",
		`tr ' ' '|'`,
		`tee "$log"`,
		`python3 .github/scripts/require_test_passes.py --text "$log"`,
	} {
		if !strings.Contains(step.Run, want) {
			t.Errorf("locked-C step must contain %q:\n%s", want, step.Run)
		}
	}
}

// The light tier runs ccore-equality-cgo when a change touches the certified
// core: every file under internal/ccore/, ccore_bind.go and ccore_scanner.go,
// the scanner port files in grammars/runtime matched by the ccore_pattern
// segment below, and every package of this module that those files import.
func TestCcoreScopeCoversCoreImports(t *testing.T) {
	var scope gateWorkflowStep
	for _, step := range readGateWorkflow(t).Jobs["exhaustive_parity_scope"].Steps {
		if step.ID == "scope" {
			scope = step
		}
	}
	m := regexp.MustCompile(`(?m)^ccore_pattern='([^']+)'$`).FindStringSubmatch(scope.Run)
	if m == nil {
		t.Fatal("the scope step has no ccore_pattern")
	}
	pattern := regexp.MustCompile(m[1])
	matches := func(rel string) {
		t.Helper()
		if !pattern.MatchString(rel) {
			t.Errorf("ccore_pattern does not match %s", rel)
		}
	}
	const module = "github.com/odvcencio/gotreesitter"
	root := "../.."
	// Every non-test file in grammars/runtime matched by the CI pattern's
	// scanner segment, so a new python/typescript/tsx scanner file is
	// checked here without extending a hard-coded list.
	scannerPattern := regexp.MustCompile(`^grammars/runtime/(python|typescript|tsx)_scanner[^/]*\.go$`)
	scannerEntries, scannerErr := os.ReadDir(filepath.Join(root, "grammars/runtime"))
	if scannerErr != nil {
		t.Fatalf("read grammars/runtime: %v", scannerErr)
	}
	var scannerFiles []string
	for _, entry := range scannerEntries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		rel := "grammars/runtime/" + entry.Name()
		if scannerPattern.MatchString(rel) {
			scannerFiles = append(scannerFiles, rel)
		}
	}
	if len(scannerFiles) < 4 {
		t.Fatalf("grammars/runtime scanner pattern matched %d files (%v), want at least 4", len(scannerFiles), scannerFiles)
	}
	count := 0
	err := filepath.WalkDir(filepath.Join(root, "internal/ccore"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		matches(filepath.ToSlash(rel))
		count++
		return nil
	})
	if err != nil || count == 0 {
		t.Fatalf("walk internal/ccore: %d files, %v", count, err)
	}
	srcs := append([]string{"internal/engine/ccore_bind.go", "internal/engine/ccore_scanner.go"}, scannerFiles...)
	for _, src := range srcs {
		matches(src)
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, src), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !strings.HasPrefix(path, module+"/") {
				continue
			}
			dir := strings.TrimPrefix(path, module+"/")
			entries, err := os.ReadDir(filepath.Join(root, dir))
			if err != nil {
				t.Fatalf("%s imports %s: %v", src, path, err)
			}
			matches(dir + "/new_file.go")
			for _, e := range entries {
				if !e.IsDir() {
					matches(dir + "/" + e.Name())
				}
			}
		}
	}
	for _, rel := range []string{
		"tree.go", "external.go", "internal/scanner/external_lexer.go",
		"internal/engine/cursor.go", "internal/engine/arena.go", "internal/engine/parser_cold_state.go", "internal/engine/query_reader.go",
		"grammars/grammar_blobs/json.bin", "testdata/ccore_certificates.json",
		"cgo_harness/go.mod", "cgo_harness/internal/coracle/lib.c", "cgo_harness/internal/corecords/records.go",
		"cgo_harness/testdata/ccore/json/sample.json", "cgo_harness/docker/ccore_equality.sh",
		"scripts/graduation_gate.sh", ".github/workflows/ci.yml",
	} {
		matches(rel)
	}
	for _, rel := range scannerFiles {
		matches(rel)
	}
	for _, rel := range []string{"parser.go", "docs/ci-gate-coverage.md", "grammars/runtime/go_scanner.go", "internal/incr/reuse.go", ".github/workflows/release.yml", "ccore_bind.go.orig/x"} {
		if pattern.MatchString(rel) {
			t.Errorf("ccore_pattern matches %s, which the core does not use", rel)
		}
	}
}
