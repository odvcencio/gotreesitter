package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRepositoryWorkflowAssignsSupportRaceLane(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	const module = "github.com/odvcencio/gotreesitter"
	wantLanes := map[string]string{
		"/internal/benchorder":     "support",
		"/internal/diag":           "support",
		"/internal/lexbuild":       "lexbuild",
		"/internal/tablebuild":     "tablebuild",
		"/internal/tablebuild/ref": "tablebuild",
		"/overlay":                 "support",
	}
	for path, wantLane := range wantLanes {
		plan, err := buildPlan(module, []packageInfo{{ImportPath: module + path}}, wf)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(plan[wantLane], " "); got != module+path {
			t.Fatalf("%s %s race lane=%q", path, wantLane, got)
		}
	}
}

func testWorkflow(t *testing.T) workflow {
	t.Helper()
	var wf workflow
	if err := yaml.Unmarshal([]byte(`jobs:
  race_packages:
    strategy:
      matrix:
        include:
          - name: cmd
            package_filter: '/cmd/'
          - name: query
            package_filter: '/roottest/query$'
          - name: wasm
            package_filter: '/wasm/runtime$'
  race_root_shards:
    steps:
      - run: |
          go test . -race -count=1
          go test ./internal/engine -race -run "$pattern"
  grammargen_stable:
    steps:
      - run: go test ./grammargen -race -count=1 -timeout 15m -skip '^(TestLexMinimizeParityAcrossGrammars)$'
`), &wf); err != nil {
		t.Fatal(err)
	}
	return wf
}

func TestPlanRejectsUnassignedAndRemovedPackages(t *testing.T) {
	const module = "example.org/parser"
	packages := []packageInfo{{ImportPath: module + "/roottest/query"}, {ImportPath: module + "/wasm/runtime"}}
	wf := testWorkflow(t)
	plan, err := buildPlan(module, packages, wf)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan["query"], " "); got != packages[0].ImportPath {
		t.Fatalf("query selection = %q", got)
	}
	if got := strings.Join(plan["wasm"], " "); got != packages[1].ImportPath {
		t.Fatalf("wasm selection = %q", got)
	}
	packages = append(packages, packageInfo{ImportPath: module + "/newtests"})
	if _, err := buildPlan(module, packages, wf); err == nil || !strings.Contains(err.Error(), module+"/newtests") {
		t.Fatalf("unassigned package error = %v", err)
	}
	packages = packages[:2]
	job := wf.Jobs["race_packages"]
	job.Strategy.Matrix.Include = job.Strategy.Matrix.Include[:2]
	wf.Jobs["race_packages"] = job
	if _, err := buildPlan(module, packages, wf); err == nil || !strings.Contains(err.Error(), module+"/wasm/runtime") {
		t.Fatalf("removed lane error = %v", err)
	}
}

func TestDedicatedPackagesRequireTheirCommands(t *testing.T) {
	const module = "example.org/parser"
	for _, tc := range []struct{ path, job string }{
		{module, "race_root_shards"},
		{module + "/internal/engine", "race_root_shards"},
		{module + "/grammargen", "grammargen_stable"},
	} {
		t.Run(tc.job, func(t *testing.T) {
			wf := testWorkflow(t)
			packages := []packageInfo{{ImportPath: tc.path}}
			if _, err := buildPlan(module, packages, wf); err != nil {
				t.Fatal(err)
			}
			delete(wf.Jobs, tc.job)
			if _, err := buildPlan(module, packages, wf); err == nil {
				t.Fatal("missing dedicated job passed")
			}
		})
	}
}

// A race lane may skip the light tier, but every heavy-tier run must run it.
func TestRaceLanesRunInEveryHeavyTierRun(t *testing.T) {
	const module = "example.org/parser"
	packages := []packageInfo{{ImportPath: module + "/cmd/x"}, {ImportPath: module}}
	for _, tc := range []struct {
		job, cond string
		pass      bool
	}{
		{"race_packages", "needs.exhaustive_parity_scope.outputs.run_code_ci == 'true' && needs.exhaustive_parity_scope.outputs.tier == 'heavy'", true},
		{"race_root_shards", "needs.exhaustive_parity_scope.outputs.run_code_ci == 'true'", true},
		{"race_packages", "needs.exhaustive_parity_scope.outputs.tier == 'light'", false},
		{"race_packages", "needs.exhaustive_parity_scope.outputs.tier != 'heavy'", false},
		{"race_root_shards", "needs.exhaustive_parity_scope.outputs.tier == 'heavy' && github.event_name == 'pull_request'", false},
		{"race_root_shards", "github.event.pull_request.draft == false", false},
	} {
		wf := testWorkflow(t)
		j := wf.Jobs[tc.job]
		j.If = tc.cond
		wf.Jobs[tc.job] = j
		_, err := buildPlan(module, packages, wf)
		if (err == nil) != tc.pass {
			t.Errorf("%s if %q: err=%v, want pass=%v", tc.job, tc.cond, err, tc.pass)
		}
	}
	// The repository's own race lanes.
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"race_packages", "race_root_shards", "race_root_isolated", "root_race_plan", "race_root", "grammargen_stable"} {
		if err := checkHeavyTier(name, wf.Jobs[name]); err != nil {
			t.Error(err)
		}
	}
}

func TestPlanRejectsMalformedLanes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lanes []lane
	}{
		{"empty", nil},
		{"missing name", []lane{{PackageFilter: "/cmd/"}}},
		{"empty filter", []lane{{Name: "all"}}},
		{"bad package filter", []lane{{Name: "cmd", PackageFilter: "["}}},
		{"bad test filter", []lane{{Name: "cmd", PackageFilter: "/cmd/", TestFilter: "["}}},
		{"duplicate name", []lane{{Name: "cmd", PackageFilter: "/cmd/"}, {Name: "cmd", PackageFilter: "/wasm/"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wf := testWorkflow(t)
			job := wf.Jobs["race_packages"]
			job.Strategy.Matrix.Include = tc.lanes
			wf.Jobs["race_packages"] = job
			if _, err := buildPlan("example.org/parser", nil, wf); err == nil {
				t.Fatal("invalid lane plan passed")
			}
		})
	}
}

func TestDecodePackagesIncludesExternalTestsAndRejectsTruncation(t *testing.T) {
	input := `{"ImportPath":"p/a","TestGoFiles":["a_test.go"]}
{"ImportPath":"p/b","XTestGoFiles":["b_test.go"]}
{"ImportPath":"p/c"}`
	packages, err := decodePackages(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) != 2 || packages[0].ImportPath != "p/a" || packages[1].ImportPath != "p/b" {
		t.Fatalf("test packages = %+v", packages)
	}
	if _, err := decodePackages(strings.NewReader(input + `{"ImportPath":`)); err == nil {
		t.Fatal("truncated package list passed")
	}
}

func TestPackageListPatternsSkipsLocalScratchAndNestedModules(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("root.go", "package root\n")
	write("internal/pkg/a.go", "package pkg\n")
	write("newtests/untracked_test.go", "package newtests\n")
	write("harness_out/scratch/bad.go", "package bad\n")
	write("tmp/scratch.go", "package tmp\n")
	write("cgo_harness/go.mod", "module example.org/cgo_harness\n")
	write("cgo_harness/oracle.go", "package oracle\n")
	write(".git/config", "")
	write("_ignored/x.go", "package x\n")
	write("docs/README.md", "# docs\n")

	got, err := packageListPatterns(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".", "./internal/...", "./newtests/..."}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("packageListPatterns = %v, want %v", got, want)
	}
}
