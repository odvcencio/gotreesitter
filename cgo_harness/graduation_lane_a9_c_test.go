//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	g "github.com/odvcencio/gotreesitter"
)

// TestGraduationSiteCoverage is the A9-08 regression: short committed samples
// still yield 16 independent sites per edit class, duplicates do not count,
// and incomplete coverage cannot pass.
func TestGraduationSiteCoverage(t *testing.T) {
	gradRun(t)
	long := []byte(strings.Repeat("package p\nfunc f() { _ = 1 }\n", 40))
	cases := []struct {
		name string
		src  []byte
		want int // sites after extension; 0 for empty input
	}{
		{"twig", mustRouteSample(t, "twig"), 48},
		{"corn", mustRouteSample(t, "corn"), 48},
		{"gitignore", mustRouteSample(t, "gitignore"), 48},
		{"empty", nil, 0},
		{"long", long, 48},
	}
	for _, tc := range cases {
		base, sites := gradSitesWithBase(tc.src)
		if len(sites) != tc.want {
			t.Fatalf("%s: got %d sites, want %d (base %d bytes)", tc.name, len(sites), tc.want, len(base))
		}
		counts := gradSiteClassCounts(sites)
		if tc.want == 0 {
			if !gradSiteCoverageIncomplete(counts) {
				t.Fatalf("%s: empty coverage reported complete: %v", tc.name, counts)
			}
			continue
		}
		if gradSiteCoverageIncomplete(counts) {
			t.Fatalf("%s: coverage incomplete: %v", tc.name, counts)
		}
		seen := map[string]bool{}
		for _, st := range sites {
			class, atStr, ok := strings.Cut(st.id, "@")
			if !ok {
				// Extended sites carry an "extend/" prefix on the class.
				class, atStr, ok = strings.Cut(st.id, "@")
			}
			_ = atStr
			key := st.id
			if seen[key] {
				t.Fatalf("%s: duplicate site %q", tc.name, st.id)
			}
			seen[key] = true
			off := st.edit.StartByte
			if int(off) < 0 || int(off) >= len(base) {
				t.Fatalf("%s %s: offset %d out of bounds for base %d", tc.name, st.id, off, len(base))
			}
			if st.edit.StartPoint != gradPoint(base, int(off)) {
				t.Fatalf("%s %s: start point %v, want %v", tc.name, st.id, st.edit.StartPoint, gradPoint(base, int(off)))
			}
			switch {
			case strings.HasSuffix(class, "insert"):
				if len(st.src) != len(base)+1 {
					t.Fatalf("%s %s: insert result %d bytes, want %d", tc.name, st.id, len(st.src), len(base)+1)
				}
			case strings.HasSuffix(class, "delete"):
				if len(st.src) != len(base)-1 {
					t.Fatalf("%s %s: delete result %d bytes, want %d", tc.name, st.id, len(st.src), len(base)-1)
				}
			case strings.HasSuffix(class, "replace"):
				if len(st.src) != len(base) {
					t.Fatalf("%s %s: replace result %d bytes, want %d", tc.name, st.id, len(st.src), len(base))
				}
			default:
				t.Fatalf("%s: unknown site class in %q", tc.name, st.id)
			}
			if st.edit.OldEndPoint != gradPoint(base, int(st.edit.OldEndByte)) {
				t.Fatalf("%s %s: old end point mismatch", tc.name, st.id)
			}
			if st.edit.NewEndPoint != gradPoint(st.src, int(st.edit.NewEndByte)) {
				t.Fatalf("%s %s: new end point mismatch", tc.name, st.id)
			}
		}
		// A deliberately removed site makes coverage incomplete.
		trimmed := append([]gradStep(nil), sites[:len(sites)-1]...)
		if !gradSiteCoverageIncomplete(gradSiteClassCounts(trimmed)) {
			t.Fatalf("%s: removed site still reported complete", tc.name)
		}
		// A duplicated site does not count as an independent site.
		dup := append([]gradStep(nil), trimmed...)
		dup = append(dup, trimmed[0])
		if !gradSiteCoverageIncomplete(gradSiteClassCounts(dup)) {
			t.Fatalf("%s: duplicated site counted as independent", tc.name)
		}
	}
}

func mustRouteSample(t *testing.T, name string) []byte {
	t.Helper()
	src, _ := ccoreRouteSource(t, name)
	return src
}

// TestGraduationNoEditProbeOwnership is the A9-28 regression: every successful
// no-edit return is released exactly once, and (nil,nil) cannot pass.
func TestGraduationNoEditProbeOwnership(t *testing.T) {
	gradRun(t)
	sentinel := &struct{}{}
	releases := 0
	op := func() (any, error) { return sentinel, nil }
	rel := func(any) { releases++ }
	_, err := gradNoEditProbe(op, rel)
	calls := releases
	if err != nil {
		t.Fatalf("same-pointer returns failed: %v", err)
	}
	if calls < 4 {
		t.Fatalf("warm-up plus measured calls = %d releases, want at least 4", calls)
	}
	// (nil, nil) must fail and release nothing.
	releases = 0
	_, err = gradNoEditProbe(func() (any, error) { return nil, nil }, rel)
	if err == nil {
		t.Fatal("(nil, nil) passed the no-edit probe")
	}
	if releases != 0 {
		t.Fatalf("(nil, nil) released %d handles, want 0", releases)
	}
	// A typed nil *g.Tree from the real adapter shape must also fail
	// (2033-3): gradNoEditOp checks the concrete tree before boxing, so
	// (nil, nil) becomes a missing result and releases nothing.
	releases = 0
	_, err = gradNoEditProbe(gradNoEditOp(func() (*g.Tree, error) { return nil, nil }), rel)
	if err == nil {
		t.Fatal("typed nil tree passed the no-edit probe")
	}
	if releases != 0 {
		t.Fatalf("typed nil tree released %d handles, want 0", releases)
	}
	// A typed nil tree with an error surfaces that error, releasing nothing.
	releases = 0
	typedBoom := errors.New("typed boom")
	_, err = gradNoEditProbe(gradNoEditOp(func() (*g.Tree, error) { return nil, typedBoom }), rel)
	if !errors.Is(err, typedBoom) {
		t.Fatalf("typed nil tree with error: err=%v, want typed boom", err)
	}
	if releases != 0 {
		t.Fatalf("typed nil tree with error released %d handles, want 0", releases)
	}
	// A non-nil tree through the adapter is released normally.
	releases = 0
	_, err = gradNoEditProbe(gradNoEditOp(func() (*g.Tree, error) { return &g.Tree{}, nil }), rel)
	if err != nil {
		t.Fatalf("non-nil tree through adapter failed: %v", err)
	}
	if releases == 0 {
		t.Fatal("non-nil tree through adapter was not released")
	}
	// A non-nil error with a handle must fail and still release the handle.
	releases = 0
	boom := errors.New("boom")
	_, err = gradNoEditProbe(func() (any, error) { return sentinel, boom }, rel)
	if !errors.Is(err, boom) {
		t.Fatalf("non-nil error probe err=%v, want boom", err)
	}
	if releases == 0 {
		t.Fatal("error return handle was not released")
	}
	// A real no-edit public parse allocates nothing and balances handles.
	if os.Getenv("GRAD_LANG") != "" {
		c := gradLoad(t)
		src, _ := gradSample(t, c.name)
		p := gradRoute(c.lang)
		tree, err := p.Parse(src)
		if err != nil || tree == nil {
			t.Fatalf("parse: %v", err)
		}
		defer tree.Release()
		allocs, perr := gradNoEditAllocs(p, src, tree)
		if perr != nil {
			t.Fatalf("real no-edit probe: %v", perr)
		}
		if allocs != 0 {
			t.Fatalf("real no-edit probe allocs=%g, want 0", allocs)
		}
	}
}

// TestGraduationIndependentCoreRecords is the A9-12 regression: every
// independent core edit, including one after a public fresh fallback, has
// exactly one record comparison.
func TestGraduationIndependentCoreRecords(t *testing.T) {
	gradRun(t)
	var tally gradCoreRecordTally
	// Fresh fallback on the public route: the independent core still records.
	tally.record(true)
	// Ordinary incremental step.
	tally.record(true)
	if tally.edits != 2 || tally.compared != 2 || tally.equal != 2 {
		t.Fatalf("tally after two good records = %+v", tally)
	}
	// One injected record difference in only the independent core result.
	tally.record(false)
	counts := gradIncrementalCounts{steps: 3, edits: 3, recordSteps: 2, equalTrees: 3, equalRecords: 2,
		coreEdits: tally.edits, coreRecordSteps: tally.compared, coreEqualRecords: tally.equal}
	if status, first := gradIncrementalVerdict(counts); status != "fail" || !strings.Contains(first, "independent core") {
		t.Fatalf("injected core record diff: status=%s first=%q, want fail independent core", status, first)
	}
	// Missing comparison.
	missing := gradIncrementalCounts{steps: 2, edits: 2, recordSteps: 2, equalTrees: 2, equalRecords: 2,
		coreEdits: 2, coreRecordSteps: 1, coreEqualRecords: 1}
	if status, _ := gradIncrementalVerdict(missing); status != "fail" {
		t.Fatalf("missing core comparison: status=%s, want fail", status)
	}
	// Duplicate comparison.
	dup := gradIncrementalCounts{steps: 2, edits: 2, recordSteps: 2, equalTrees: 2, equalRecords: 2,
		coreEdits: 2, coreRecordSteps: 3, coreEqualRecords: 3}
	if status, _ := gradIncrementalVerdict(dup); status != "fail" {
		t.Fatalf("duplicate core comparison: status=%s, want fail", status)
	}
	// Complete independent records pass with the public counts.
	good := gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, equalRecords: 1,
		coreEdits: 1, coreRecordSteps: 1, coreEqualRecords: 1}
	if status, first := gradIncrementalVerdict(good); status != "pass" {
		t.Fatalf("complete core records: status=%s first=%q, want pass", status, first)
	}
}

// TestCcoreBenchmarkConfigurationIdentity is the A9-39 regression: no two
// engine labels share the same configuration and operation, while different
// operations on the same implementation remain distinct positive cases.
func TestCcoreBenchmarkConfigurationIdentity(t *testing.T) {
	arms := ccoreBenchmarkArmDefinitions()
	if len(arms) == 0 {
		t.Fatal("no benchmark arm definitions")
	}
	seen := map[string]string{}
	for _, arm := range arms {
		if arm.Label == "legacy" || arm.Label == "compact" || arm.Label == "present" {
			t.Fatalf("false engine label %q retained", arm.Label)
		}
		key := arm.Configuration + "|" + arm.Operation
		if prev, ok := seen[key]; ok {
			t.Fatalf("arms %q and %q share configuration and operation %q", prev, arm.Label, key)
		}
		seen[key] = arm.Label
	}
	// Positive control: direct-core fresh and fresh+walk differ by operation.
	var fresh, walk bool
	for _, arm := range arms {
		if arm.Label == "spike" && arm.Configuration == "direct-core" && arm.Operation == "fresh" {
			fresh = true
		}
		if arm.Label == "spikewalk" && arm.Configuration == "direct-core" && arm.Operation == "fresh+walk" {
			walk = true
		}
	}
	if !fresh || !walk {
		t.Fatalf("spike/spikewalk positive controls missing: fresh=%t walk=%t arms=%v", fresh, walk, arms)
	}
}

// TestCcoreJSONFixtureGrowth is the A9-49 regression: whitespace-only seeds
// error instead of stalling, valid seeds keep their size behavior.
func TestCcoreJSONFixtureGrowth(t *testing.T) {
	for _, seed := range [][]byte{nil, {}, []byte("   "), []byte("\n"), []byte(" \t\r\n ")} {
		done := make(chan error, 1)
		go func(s []byte) {
			_, err := ccoreJSONArray(s, 64)
			done <- err
		}(seed)
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("seed %q: got no error", seed)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("seed %q: JSON builder did not terminate", seed)
		}
	}
	for _, seed := range [][]byte{[]byte("1"), []byte(`{"a":1}`), []byte(" 2 \n")} {
		out, err := ccoreJSONArray(seed, 64)
		if err != nil {
			t.Fatalf("seed %q: %v", seed, err)
		}
		if len(out) < 64 {
			t.Fatalf("seed %q: grown length %d, want at least 64", seed, len(out))
		}
		if !json.Valid(out) {
			t.Fatalf("seed %q: grown output is not valid JSON: %q", seed, out[:min(40, len(out))])
		}
	}
	sample := ccoreManifestSample(t, "json")
	big, err := ccoreJSON1M(sample)
	if err != nil {
		t.Fatalf("ccoreJSON1M valid sample: %v", err)
	}
	if len(big) < 1<<20 {
		t.Fatalf("ccoreJSON1M length %d, want at least %d", len(big), 1<<20)
	}
	if _, err := ccoreJSON1M([]byte("  \n")); err == nil {
		t.Fatal("ccoreJSON1M whitespace-only seed passed")
	}
}

// TestGraduationSeedSchedule is the A9-19 regression.
func TestGraduationSeedSchedule(t *testing.T) {
	labels := []string{"fresh", "edit", "typed", "deleted", "same_length"}
	seeds := make([]int64, 20)
	for i := range seeds {
		seeds[i] = int64(i + 1)
	}
	schedules := gradSeedSchedules(seeds, labels)
	if problem := gradValidateSeedSchedules(schedules, labels, seeds); problem != "" {
		t.Fatalf("valid schedules rejected: %s", problem)
	}
	// Deterministic for the same seed.
	a := gradSeedOrder(labels, 7)
	b := gradSeedOrder(labels, 7)
	if strings.Join(a, ",") != strings.Join(b, ",") {
		t.Fatalf("same seed orders differ: %v vs %v", a, b)
	}
	// Different permutations across the fixed seed set.
	orders := map[string]bool{}
	for _, seed := range seeds {
		orders[strings.Join(gradSeedOrder(labels, seed), ",")] = true
	}
	if len(orders) < 2 {
		t.Fatalf("20 seeds produced %d distinct orders, want at least 2", len(orders))
	}
	// Candidate and baseline orders for a seed are identical, roles alternate.
	for i, sch := range schedules {
		if strings.Join(sch.Labels, ",") != strings.Join(sch.BaselineLabels, ",") {
			t.Fatalf("seed %d candidate/baseline orders differ", sch.Seed)
		}
		wantFirst := i%2 == 0
		if sch.CandidateFirst != wantFirst {
			t.Fatalf("schedule %d candidate-first=%t, want %t", i, sch.CandidateFirst, wantFirst)
		}
	}
	// Twenty identical unseeded repetitions are rejected.
	var unseeded []gradSeedSchedule
	for i := 0; i < 20; i++ {
		unseeded = append(unseeded, gradSeedSchedule{Seed: 0, Labels: append([]string(nil), labels...), BaselineLabels: append([]string(nil), labels...), CandidateFirst: i%2 == 0})
	}
	if problem := gradValidateSeedSchedules(unseeded, labels, seeds); problem == "" {
		t.Fatal("20 identical unseeded repetitions accepted")
	}
	// Duplicate seed numbers are rejected.
	dupSeeds := append([]int64(nil), seeds...)
	dupSeeds[1] = dupSeeds[0]
	if problem := gradValidateSeedSchedules(gradSeedSchedules(dupSeeds, labels), labels, dupSeeds); problem == "" {
		t.Fatal("duplicate seed numbers accepted")
	}
	// A mismatched workload order between builds is rejected.
	bad := gradSeedSchedules(seeds, labels)
	bad[0].BaselineLabels = append([]string(nil), bad[0].Labels...)
	bad[0].BaselineLabels[0], bad[0].BaselineLabels[1] = bad[0].BaselineLabels[1], bad[0].BaselineLabels[0]
	if problem := gradValidateSeedSchedules(bad, labels, seeds); problem == "" {
		t.Fatal("mismatched candidate/baseline order accepted")
	}
}

// TestGraduationCounterInventory is the A9-11 regression.
func TestGraduationCounterInventory(t *testing.T) {
	edit := &g.InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 2}
	inputs := []ccoreInput{{ID: "fx/one", Src: []byte("one")}, {ID: "fx/two", Src: []byte("two")}}
	resolve := func(in ccoreInput) (string, *g.InputEdit) {
		return "step1", edit
	}
	fixtures, problem := gradBuildWorkInventory(inputs, resolve)
	if problem != "" {
		t.Fatalf("inventory rejected: %s", problem)
	}
	if len(fixtures) != 2 {
		t.Fatalf("fixtures=%d, want 2", len(fixtures))
	}
	goodRow := func(id, phase string) gradWorkRow {
		return gradWorkRow{FixtureID: id, Phase: phase, Row: gradCounterRow{name: id + "/" + phase, cLex: 50, cWidth: 2, cCreated: 100, cCountersOn: true, coreTokens: 50, coreRecords: 10, coreWidth: 2}}
	}
	rows := []gradWorkRow{goodRow("fx/one", "fresh"), goodRow("fx/one", "edit"), goodRow("fx/two", "fresh"), goodRow("fx/two", "edit")}
	if status, first, completed := gradWorkRowsVerdict(fixtures, rows); status != "pass" || completed != 4 {
		t.Fatalf("complete inventory: status=%s first=%q completed=%d, want pass/4", status, first, completed)
	}
	// Only the second fresh row exceeds the creation bound.
	rows2 := append([]gradWorkRow(nil), rows...)
	rows2[2].Row.coreRecords = 127
	if status, first, _ := gradWorkRowsVerdict(fixtures, rows2); status != "fail" || !strings.Contains(first, "fx/two") || !strings.Contains(first, "fresh") {
		t.Fatalf("second fresh overflow: status=%s first=%q", status, first)
	}
	// Only the second edit row exceeds width.
	rows3 := append([]gradWorkRow(nil), rows...)
	rows3[3].Row.coreWidth = 3
	if status, first, _ := gradWorkRowsVerdict(fixtures, rows3); status != "fail" || !strings.Contains(first, "fx/two") || !strings.Contains(first, "edit") {
		t.Fatalf("second edit width: status=%s first=%q", status, first)
	}
	// Missing edit is rejected by the builder.
	_, problem = gradBuildWorkInventory(inputs, func(in ccoreInput) (string, *g.InputEdit) { return "", nil })
	if problem == "" || !strings.Contains(problem, "fx/one") {
		t.Fatalf("missing edit problem=%q, want fixture identity", problem)
	}
	// Duplicate fixture identities are rejected.
	dupInputs := []ccoreInput{{ID: "fx/one", Src: []byte("one")}, {ID: "fx/one", Src: []byte("other")}}
	if _, problem := gradBuildWorkInventory(dupInputs, resolve); problem == "" {
		t.Fatal("duplicate fixture identity accepted")
	}
	// Incomplete instrumentation cannot pass.
	rows4 := append([]gradWorkRow(nil), rows...)
	rows4[1].Row.cCountersOn = false
	if status, first, _ := gradWorkRowsVerdict(fixtures, rows4); status == "pass" || !strings.Contains(first, "fx/one") {
		t.Fatalf("missing instrumentation: status=%s first=%q, want non-pass identifying fixture", status, first)
	}
	// A missing row cannot pass.
	if status, _, _ := gradWorkRowsVerdict(fixtures, rows[:3]); status == "pass" {
		t.Fatal("missing row passed")
	}
}

// TestCcoreBenchmarkArms enumerates the retained benchmark arms and checks
// no removed label survives in the definitions.
func TestCcoreBenchmarkArms(t *testing.T) {
	arms := ccoreBenchmarkArmDefinitions()
	labels := map[string]bool{}
	for _, arm := range arms {
		labels[arm.Label] = true
	}
	for _, want := range []string{"spike", "spikewalk", "paired", "public", "c", "core"} {
		if !labels[want] {
			t.Fatalf("retained benchmark arm %q missing from %v", want, labels)
		}
	}
	for _, gone := range []string{"legacy", "compact", "present"} {
		if labels[gone] {
			t.Fatalf("removed benchmark arm %q still defined", gone)
		}
	}
}

// TestCcoreBenchmarkDispatchUsesDefinitions is the 2033-6 regression:
// every definition label must dispatch in exactly one benchmark, and a
// duplicated configuration/operation must be rejected.
func TestCcoreBenchmarkDispatchUsesDefinitions(t *testing.T) {
	defs := ccoreBenchmarkArmDefinitions()
	table, err := ccoreBenchmarkDispatch(defs)
	if err != nil {
		t.Fatalf("definitions do not dispatch: %v", err)
	}
	for _, arm := range defs {
		n := 0
		if table.fresh[arm.Label] != nil {
			n++
		}
		if table.set[arm.Label] != nil {
			n++
		}
		if table.bigEdit[arm.Label] != nil {
			n++
		}
		if n != 1 {
			t.Fatalf("label %q dispatched in %d benchmarks, want exactly 1", arm.Label, n)
		}
	}
	for _, label := range []string{"spike", "spikewalk", "paired", "public", "c"} {
		if table.fresh[label] == nil {
			t.Fatalf("BenchmarkCcore arm %q has no fresh runner", label)
		}
	}
	if table.fresh["core"] != nil {
		t.Fatal("core is a BigEdit arm, must not also dispatch as fresh")
	}
	dup := append(append([]ccoreBenchmarkArm(nil), defs...), ccoreBenchmarkArm{Label: "public-again", Configuration: "public", Operation: "fresh"})
	if _, err := ccoreBenchmarkDispatch(dup); err == nil {
		t.Fatal("duplicate public/fresh entry accepted")
	}
	phantom := append(append([]ccoreBenchmarkArm(nil), defs...), ccoreBenchmarkArm{Label: "public-tree", Configuration: "public", Operation: "incremental-traversal"})
	if _, err := ccoreBenchmarkDispatch(phantom); err == nil {
		t.Fatal("definition without a runner accepted")
	}
}
