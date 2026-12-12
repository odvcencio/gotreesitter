//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestMergeGrammargenCGOFloorsPreservesRatchetDirection(t *testing.T) {
	existing := map[string]grammargenCGOFloorEntry{
		"c": {
			Eligible:    10,
			NoError:     7,
			TreeParity:  6,
			Divergences: 11,
		},
		"scala": {
			Eligible:    10,
			NoError:     0,
			TreeParity:  0,
			Divergences: 25,
		},
		"javascript": {
			Eligible:    10,
			NoError:     10,
			TreeParity:  10,
			Divergences: 5,
		},
	}
	observed := map[string]grammargenCGOFloorEntry{
		"c": {
			Eligible:    9,
			NoError:     8,
			TreeParity:  5,
			Divergences: 14,
		},
		"json": {
			Eligible:    10,
			NoError:     10,
			TreeParity:  10,
			Divergences: 0,
		},
		"javascript": {
			Eligible:    10,
			NoError:     10,
			TreeParity:  10,
			Divergences: 0,
		},
	}

	merged := mergeGrammargenCGOFloors(existing, observed)

	if got, want := merged["c"].Eligible, 10; got != want {
		t.Fatalf("c eligible = %d, want %d", got, want)
	}
	if got, want := merged["c"].NoError, 8; got != want {
		t.Fatalf("c no_error = %d, want %d", got, want)
	}
	if got, want := merged["c"].TreeParity, 6; got != want {
		t.Fatalf("c tree_parity = %d, want %d", got, want)
	}
	if got, want := merged["c"].Divergences, 11; got != want {
		t.Fatalf("c divergences = %d, want %d", got, want)
	}
	if got, want := merged["javascript"].Divergences, 0; got != want {
		t.Fatalf("javascript divergences = %d, want %d", got, want)
	}
	if got, want := merged["scala"], existing["scala"]; got != want {
		t.Fatalf("scala entry = %+v, want %+v", got, want)
	}
	if got, want := merged["json"], observed["json"]; got != want {
		t.Fatalf("json entry = %+v, want %+v", got, want)
	}
}

func TestGrammargenCGORatchetRegressionsIncludesDivergences(t *testing.T) {
	msgs := grammargenCGORatchetRegressions("c",
		grammargenCGOFloorEntry{
			Eligible:    10,
			NoError:     7,
			TreeParity:  6,
			Divergences: 11,
		},
		grammargenCGOFloorEntry{
			Eligible:    10,
			NoError:     7,
			TreeParity:  6,
			Divergences: 12,
		},
	)

	if len(msgs) != 1 {
		t.Fatalf("regressions = %v, want one divergence regression", msgs)
	}
	if !strings.Contains(msgs[0], "divergences") {
		t.Fatalf("regression message %q does not mention divergences", msgs[0])
	}

	msgs = grammargenCGORatchetRegressions("json",
		grammargenCGOFloorEntry{
			Eligible:    10,
			NoError:     10,
			TreeParity:  10,
			Divergences: 0,
		},
		grammargenCGOFloorEntry{
			Eligible:    10,
			NoError:     10,
			TreeParity:  10,
			Divergences: 1,
		},
	)
	if len(msgs) != 1 {
		t.Fatalf("zero-floor regressions = %v, want one divergence regression", msgs)
	}
}

func TestGrammargenExplicitTargetCompletion(t *testing.T) {
	selected, requested, explicit, err := selectGrammargenCGOTargets(parseLangFilter("cobol,c"))
	if err != nil {
		t.Fatalf("select cobol,c: %v", err)
	}
	if !explicit {
		t.Fatal("cobol,c selection not marked explicit")
	}
	if len(selected) != 2 || len(requested) != 2 {
		t.Fatalf("selected=%v requested=%v, want 2 each", len(selected), requested)
	}
	if requested[0] != "c" || requested[1] != "cobol" {
		t.Fatalf("requested = %v, want [c cobol]", requested)
	}
	if _, _, _, err := selectGrammargenCGOTargets(parseLangFilter("fortran")); err == nil {
		t.Fatal("unknown explicit target fortran accepted, want error")
	} else if !strings.Contains(err.Error(), "fortran") {
		t.Fatalf("unknown target error %q does not name fortran", err)
	}
	all, allReq, explicit2, err := selectGrammargenCGOTargets(nil)
	if err != nil || explicit2 || len(all) == 0 || len(allReq) != len(all) {
		t.Fatalf("default selection: n=%d req=%v explicit=%v err=%v", len(all), allReq, explicit2, err)
	}
	cases := []struct {
		name    string
		req     []string
		done    []string
		require bool
		wantErr bool
	}{
		{name: "one of two completed", req: []string{"c", "cobol"}, done: []string{"c"}, require: true, wantErr: true},
		{name: "duplicate completion", req: []string{"c"}, done: []string{"c", "c"}, require: true, wantErr: true},
		{name: "extra completion", req: []string{"c"}, done: []string{"c", "go"}, require: true, wantErr: true},
		{name: "none completed explicit", req: []string{"c"}, done: nil, require: true, wantErr: true},
		{name: "valid single", req: []string{"c"}, done: []string{"c"}, require: true, wantErr: false},
		{name: "valid pair", req: []string{"c", "cobol"}, done: []string{"cobol", "c"}, require: true, wantErr: false},
		{name: "non-required partial allowed", req: []string{"c", "cobol"}, done: []string{"c"}, require: false, wantErr: false},
		{name: "non-required duplicate rejected", req: []string{"c", "cobol"}, done: []string{"c", "c"}, require: false, wantErr: true},
	}
	for _, tc := range cases {
		err := validateGrammargenCGOCompletion(tc.req, tc.done, tc.require)
		if tc.wantErr && err == nil {
			t.Errorf("%s: validateCompletion(%v,%v,require=%v) = nil, want error", tc.name, tc.req, tc.done, tc.require)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("%s: validateCompletion = %v, want nil", tc.name, err)
		}
	}
	stageErr := errors.New("boom")
	for _, stage := range []string{"import unavailable", "generate failed", "no corpus samples found", "no clean C-reference samples in corpus", "C reference unavailable", "grammar root unavailable", "nil C tree", "generate timed out"} {
		if err := grammargenCGOExplicitFailure(true, stage, stageErr); err == nil {
			t.Errorf("explicit %s: got nil, want failure", stage)
		}
		if err := grammargenCGOExplicitFailure(false, stage, stageErr); err != nil {
			t.Errorf("non-explicit %s: got %v, want nil (skip)", stage, err)
		}
	}
}

func TestGrammargenRequiredFloorCoverage(t *testing.T) {
	valid := grammargenCGOFloorEntry{Eligible: 20, NoError: 20, TreeParity: 20, Divergences: 0}
	if _, err := requireGrammargenCGOFloor(grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": valid}}, false, "c"); err == nil {
		t.Fatal("missing floor file accepted, want error")
	}
	if _, err := requireGrammargenCGOFloor(grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{}}, true, "c"); err == nil {
		t.Fatal("empty floor map accepted, want error")
	}
	if _, err := requireGrammargenCGOFloor(grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"go": valid}}, true, "c"); err == nil {
		t.Fatal("missing target entry accepted, want error")
	}
	for name, entry := range map[string]grammargenCGOFloorEntry{
		"zero eligible":           {Eligible: 0},
		"negative no_error":       {Eligible: 10, NoError: -1},
		"parity above no_error":   {Eligible: 10, NoError: 5, TreeParity: 9},
		"no_error above eligible": {Eligible: 5, NoError: 9},
		"negative divergences":    {Eligible: 10, NoError: 10, TreeParity: 10, Divergences: -1},
		"negative max_cases":      {Eligible: 10, NoError: 10, TreeParity: 10, MaxCases: -2},
		"max below eligible":      {Eligible: 40, NoError: 40, TreeParity: 40, MaxCases: 20},
	} {
		if _, err := requireGrammargenCGOFloor(grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": entry}}, true, "c"); err == nil {
			t.Errorf("invalid floor %s (%+v) accepted, want error", name, entry)
		}
	}
	floors := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": valid}}
	floor, err := requireGrammargenCGOFloor(floors, true, "c")
	if err != nil {
		t.Fatalf("valid floor: %v", err)
	}
	if msgs := grammargenCGORatchetRegressions("c", floor, valid); len(msgs) != 0 {
		t.Fatalf("equal observation regressions = %v, want none", msgs)
	}
	allDiv := grammargenCGOFloorEntry{Eligible: 20, NoError: 20, TreeParity: 0, Divergences: 20}
	if msgs := grammargenCGORatchetRegressions("c", floor, allDiv); len(msgs) == 0 {
		t.Fatal("all-divergent observation produced no ratchet regression")
	}
	for _, tc := range []struct {
		label string
		name  string
	}{
		{label: "direct", name: "c"},
		{label: "ladder", name: "javascript"},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "floors.json")
		content := grammargenCGOFloorFile{Version: 1, Metrics: map[string]grammargenCGOFloorEntry{tc.name: valid}}
		data, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		loaded, found, err := loadGrammargenCGOFloors(path)
		if err != nil || !found {
			t.Fatalf("%s: load temp floors found=%v err=%v", tc.label, found, err)
		}
		if _, err := requireGrammargenCGOFloor(loaded, found, tc.name); err != nil {
			t.Fatalf("%s: required floor from temp file: %v", tc.label, err)
		}
		if _, err := requireGrammargenCGOFloor(loaded, found, "missing_lang"); err == nil {
			t.Fatalf("%s: missing target in temp file accepted", tc.label)
		}
		loaded2, found2, err := loadGrammargenCGOFloors(filepath.Join(dir, "absent.json"))
		if err != nil {
			t.Fatalf("%s: load absent: %v", tc.label, err)
		}
		if _, err := requireGrammargenCGOFloor(loaded2, found2, tc.name); err == nil {
			t.Fatalf("%s: absent floor file accepted in gate mode", tc.label)
		}
	}
}

// TestGrammargenCGOGateFloor is the FU-042 regression: the direct gate's
// mandatory-floor check is exercised through grammargenCGOGateFloor, so
// reverting to enforce-only-if-present (no error on a missing floor)
// fails here.
func TestGrammargenCGOGateFloor(t *testing.T) {
	valid := grammargenCGOFloorEntry{Eligible: 20, NoError: 20, TreeParity: 20}
	withValid := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": valid}}
	empty := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{}}
	invalid := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"c": {Eligible: 0}}}

	// Gate mode: missing file, missing entry, invalid entry each error.
	for name, tc := range map[string]struct {
		floors grammargenCGOFloorFile
		found  bool
	}{
		"missing file":  {floors: withValid, found: false},
		"missing entry": {floors: empty, found: true},
		"invalid entry": {floors: invalid, found: true},
	} {
		floor, enforce, err := grammargenCGOGateFloor(false, tc.floors, tc.found, "c")
		if err == nil {
			t.Errorf("%s: gate err=nil floor=%+v enforce=%v, want error", name, floor, enforce)
		}
		if enforce {
			t.Errorf("%s: gate enforce=true on error, want false", name)
		}
	}
	// Gate mode: valid entry enforces with that entry.
	floor, enforce, err := grammargenCGOGateFloor(false, withValid, true, "c")
	if err != nil || !enforce || floor != valid {
		t.Fatalf("gate valid: floor=%+v enforce=%v err=%v, want %+v/true/nil", floor, enforce, err, valid)
	}
	// Update mode: never enforces, never errors on a missing floor.
	for name, tc := range map[string]struct {
		floors grammargenCGOFloorFile
		found  bool
	}{
		"missing file":  {floors: empty, found: false},
		"missing entry": {floors: empty, found: true},
		"valid entry":   {floors: withValid, found: true},
	} {
		if _, enforce, err := grammargenCGOGateFloor(true, tc.floors, tc.found, "c"); err != nil || enforce {
			t.Errorf("update %s: enforce=%v err=%v, want false/nil", name, enforce, err)
		}
	}
}

func sortedGrammargenKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestGrammargenRootRelocatesImportAndCorpus(t *testing.T) {
	altRoot := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(altRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("c/src/grammar.json", `{"name":"alt_c_root","rules":{"source_file":{"type":"BLANK"},"alt_c_marker":{"type":"STRING","value":"ALT_C_MARKER"}}}`)
	write("typescript/tsx/src/grammar.json", `{"name":"alt_tsx_root","rules":{"source_file":{"type":"BLANK"},"alt_tsx_marker":{"type":"STRING","value":"ALT_TSX_MARKER"}}}`)
	write("c/test/corpus/corpus.txt", "==================\nalt c sample\n==================\nALT_C_SAMPLE\n")
	write("c/examples/sample.c", "ALT_C_EXAMPLE\n")
	write("typescript/test/corpus/corpus.txt", "==================\nalttsx sample\n==================\nALT_TSX_SAMPLE\n")
	find := func(name string) grammargenCGOGrammar {
		for _, g := range grammargenCGOGrammars {
			if g.name == name {
				return g
			}
		}
		t.Fatalf("missing grammargen entry %s", name)
		return grammargenCGOGrammar{}
	}
	cEntry := find("c")
	tsxEntry := find("tsx")
	for _, e := range []grammargenCGOGrammar{cEntry, tsxEntry} {
		if filepath.IsAbs(e.jsonPath) {
			t.Fatalf("%s jsonPath %q is absolute, want root-relative", e.name, e.jsonPath)
		}
	}
	gram, err := importGrammargenSourceAtRoot(cEntry, altRoot)
	if err != nil {
		t.Fatalf("import c from alt root: %v", err)
	}
	if gram.Name != "alt_c_root" {
		t.Fatalf("c gram name = %q, want alt_c_root (stale default-root import?)", gram.Name)
	}
	if _, ok := gram.Rules["alt_c_marker"]; !ok {
		t.Fatalf("alt_c_marker rule missing; rules=%v", sortedGrammargenKeys(gram.Rules))
	}
	gramTSX, err := importGrammargenSourceAtRoot(tsxEntry, altRoot)
	if err != nil {
		t.Fatalf("import tsx from alt root: %v", err)
	}
	if gramTSX.Name != "alt_tsx_root" {
		t.Fatalf("tsx gram name = %q, want alt_tsx_root", gramTSX.Name)
	}
	samples, err := collectGrammargenCorpusSamplesWithDeps(cEntry, altRoot, 100, 256*1024, defaultGrammargenCorpusDeps())
	if err != nil {
		t.Fatalf("collect c corpus from alt root: %v", err)
	}
	foundAlt := false
	for _, s := range samples {
		if strings.Contains(s.Text, "ALT_C_SAMPLE") || strings.Contains(s.Text, "ALT_C_EXAMPLE") {
			foundAlt = true
		}
		if !strings.HasPrefix(filepath.ToSlash(s.Path), filepath.ToSlash(altRoot)+"/") {
			t.Fatalf("corpus sample path %q outside alt root %q", s.Path, altRoot)
		}
	}
	if !foundAlt {
		t.Fatalf("alt-root c samples not found in %+v", samples)
	}
	repoRoot, err := grammargenRepoRoot(tsxEntry, altRoot)
	if err != nil {
		t.Fatalf("tsx repo root: %v", err)
	}
	if repoRoot != filepath.Join(altRoot, "typescript") {
		t.Fatalf("tsx repo root = %q, want %q", repoRoot, filepath.Join(altRoot, "typescript"))
	}
	if _, err := importGrammargenSourceAtRoot(cEntry, filepath.Join(altRoot, "does-not-exist")); err == nil {
		t.Fatal("import from missing root accepted, want error")
	}
	if _, err := resolveGrammargenPath(altRoot, "../outside.json"); err == nil {
		t.Fatal("escaping relative path accepted, want error")
	}
	if _, err := resolveGrammargenPath(altRoot, "../../etc/passwd"); err == nil {
		t.Fatal("deep escaping path accepted, want error")
	}
	if _, err := resolveGrammargenPath(altRoot, "/tmp/grammar_parity/c/src/grammar.json"); err == nil {
		t.Fatal("absolute path accepted by resolver, want error")
	}
	bad := grammargenCGOGrammar{name: "c", jsonPath: "../outside/src/grammar.json"}
	if _, err := importGrammargenSourceAtRoot(bad, altRoot); err == nil {
		t.Fatal("traversal grammar path import accepted, want error")
	}
	absBad := grammargenCGOGrammar{name: "c", jsonPath: "/tmp/grammar_parity/c/src/grammar.json"}
	if _, err := importGrammargenSourceAtRoot(absBad, altRoot); err == nil {
		t.Fatal("absolute grammar path outside alt root accepted, want error (stale fallback)")
	}
	resolved, err := resolveGrammargenPath(altRoot, "c/src/grammar.json")
	if err != nil {
		t.Fatalf("resolve valid relative: %v", err)
	}
	if resolved != filepath.Join(altRoot, "c", "src", "grammar.json") {
		t.Fatalf("resolved = %q", resolved)
	}
}

func TestGrammargenFloorSampleDepth(t *testing.T) {
	cobolFloor := grammargenCGOFloorEntry{Eligible: 40, NoError: 40, TreeParity: 40, MaxCases: 40}
	plainFloor := grammargenCGOFloorEntry{Eligible: 20, NoError: 20, TreeParity: 20}
	cases := []struct {
		name     string
		explicit bool
		value    int
		floor    grammargenCGOFloorEntry
		hasFloor bool
		want     int
		wantErr  bool
	}{
		{name: "default cobol 40", floor: cobolFloor, hasFloor: true, want: 40},
		{name: "ordinary default 20 no floor", want: 20},
		{name: "ordinary default 20 floor without max", floor: plainFloor, hasFloor: true, want: 20},
		{name: "explicit cobol 40", explicit: true, value: 40, floor: cobolFloor, hasFloor: true, want: 40},
		{name: "explicit cobol 20 rejected", explicit: true, value: 20, floor: cobolFloor, hasFloor: true, wantErr: true},
		{name: "explicit low without floor allowed", explicit: true, value: 5, want: 5},
		{name: "explicit zero rejected", explicit: true, value: 0, floor: cobolFloor, hasFloor: true, wantErr: true},
		{name: "floor max below eligible rejected", floor: grammargenCGOFloorEntry{Eligible: 40, MaxCases: 20}, hasFloor: true, wantErr: true},
	}
	for _, tc := range cases {
		got, err := selectGrammargenCGOMaxCases("cobol", tc.explicit, tc.value, tc.floor, tc.hasFloor)
		if tc.wantErr && err == nil {
			t.Errorf("%s: got %d nil, want error", tc.name, got)
		}
		if !tc.wantErr && (err != nil || got != tc.want) {
			t.Errorf("%s: got %d err=%v, want %d", tc.name, got, err, tc.want)
		}
	}
	for _, raw := range []string{"", "abc", "0", "-3", "1.5", "  "} {
		if _, _, err := parseGrammargenCGOMaxCases(raw, true); err == nil {
			t.Errorf("parse present %q accepted, want error", raw)
		}
	}
	if v, explicit, err := parseGrammargenCGOMaxCases("", false); err != nil || explicit || v != 0 {
		t.Errorf("parse absent = %d explicit=%v err=%v, want 0/false/nil", v, explicit, err)
	}
	if v, explicit, err := parseGrammargenCGOMaxCases("40", true); err != nil || !explicit || v != 40 {
		t.Errorf("parse 40 = %d explicit=%v err=%v", v, explicit, err)
	}
	existing := map[string]grammargenCGOFloorEntry{"cobol": cobolFloor}
	observed := map[string]grammargenCGOFloorEntry{"cobol": {Eligible: 20, NoError: 20, TreeParity: 20, MaxCases: 20}}
	merged := mergeGrammargenCGOFloors(existing, observed)
	if err := validateGrammargenCGOFloorMap(merged); err == nil {
		t.Fatalf("merged floor %+v accepted, want max_cases/eligible inconsistency error", merged["cobol"])
	}
	if floors, found, err := loadGrammargenCGOFloors(defaultGrammargenCGOFloorsPath()); err == nil && found {
		if cf, ok := floors.Metrics["cobol"]; ok {
			got, err := selectGrammargenCGOMaxCases("cobol", false, 0, cf, true)
			if err != nil || got != 40 {
				t.Fatalf("checked-in cobol default depth = %d err=%v, want 40 (floor=%+v)", got, err, cf)
			}
		}
	}
}

func TestGrammargenFloorUpdateIsTransactional(t *testing.T) {
	baseline := grammargenCGOFloorFile{
		Version: 1,
		Metrics: map[string]grammargenCGOFloorEntry{
			"c":     {Eligible: 20, NoError: 20, TreeParity: 20, Divergences: 0},
			"cobol": {Eligible: 40, NoError: 40, TreeParity: 40, Divergences: 0, MaxCases: 40},
			"go":    {Eligible: 10, NoError: 10, TreeParity: 10, Divergences: 0},
		},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "floors.json")
	orig, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	orig = append(orig, '\n')
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	assertUnchanged := func(label string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: read back: %v", label, err)
		}
		if string(data) != string(orig) {
			t.Fatalf("%s: floor file changed after failed update", label)
		}
	}
	goodObserved := map[string]grammargenCGOFloorEntry{
		"c":     {Eligible: 20, NoError: 20, TreeParity: 20, MaxCases: 20},
		"cobol": {Eligible: 40, NoError: 40, TreeParity: 40, MaxCases: 40},
	}
	req := func() grammargenCGOFloorUpdateRequest {
		return grammargenCGOFloorUpdateRequest{
			Path:      path,
			Existing:  baseline,
			Observed:  goodObserved,
			Requested: []string{"c", "cobol"},
			Completed: []string{"c", "cobol"},
			Root:      "/tmp/grammar_parity",
			MaxCases:  20,
			MaxBytes:  262144,
		}
	}
	r := req()
	r.Completed = []string{"c"}
	if err := publishGrammargenCGOFloorUpdate(r); err == nil {
		t.Fatal("partial completion (1 of 2) published, want error")
	}
	assertUnchanged("partial completion")
	r = req()
	r.Completed = nil
	if err := publishGrammargenCGOFloorUpdate(r); err == nil {
		t.Fatal("skipped required targets published, want error")
	}
	assertUnchanged("skipped required")
	r = req()
	r.Failed = true
	if err := publishGrammargenCGOFloorUpdate(r); err == nil {
		t.Fatal("failed update published, want error")
	}
	assertUnchanged("failed flag")
	r = req()
	r.Observed = map[string]grammargenCGOFloorEntry{
		"c":     {Eligible: 20, NoError: 20, TreeParity: 20, MaxCases: 20},
		"cobol": {Eligible: 20, NoError: 20, TreeParity: 20, MaxCases: 20},
	}
	if err := publishGrammargenCGOFloorUpdate(r); err == nil {
		t.Fatal("insufficient depth update published, want error")
	}
	assertUnchanged("insufficient depth")
	r = req()
	r.Observed = map[string]grammargenCGOFloorEntry{
		"c":     {Eligible: 0, MaxCases: 20},
		"cobol": {Eligible: 40, NoError: 40, TreeParity: 40, MaxCases: 40},
	}
	if err := publishGrammargenCGOFloorUpdate(r); err == nil {
		t.Fatal("zero-eligible update published, want error")
	}
	assertUnchanged("zero eligible")
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = req()
	r.Path = filepath.Join(blocker, "floors.json")
	if err := publishGrammargenCGOFloorUpdate(r); err == nil {
		t.Fatal("write to blocked path published, want error")
	}
	assertUnchanged("write failure")
	r = req()
	if err := publishGrammargenCGOFloorUpdate(r); err != nil {
		t.Fatalf("complete update: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var updated grammargenCGOFloorFile
	if err := json.Unmarshal(data, &updated); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if _, ok := updated.Metrics["go"]; !ok {
		t.Fatal("unrelated go entry lost in update")
	}
	if updated.Metrics["cobol"].Eligible != 40 || updated.Metrics["cobol"].MaxCases != 40 {
		t.Fatalf("cobol after update = %+v, want eligible/max 40", updated.Metrics["cobol"])
	}
	if err := validateGrammargenCGOFloorMap(updated.Metrics); err != nil {
		t.Fatalf("updated floors invalid: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
	_ = fmt.Sprintf("%v", entries)
}

func TestGrammargenCorpusDiscoveryRejectsPartialInput(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("c/src/grammar.json", `{}`)
	corpusPath := write("c/test/corpus/a.txt", "==================\nsample a\n==================\nSAMPLE_A\n")
	write("c/examples/b.txt", "SAMPLE_B\n")
	write("c/examples/c.txt", "SAMPLE_C\n")
	g := grammargenCGOGrammar{name: "c", jsonPath: "c/src/grammar.json"}
	samples, err := collectGrammargenCorpusSamplesWithDeps(g, root, 100, 256*1024, defaultGrammargenCorpusDeps())
	if err != nil {
		t.Fatalf("valid discovery: %v", err)
	}
	for _, want := range []string{"SAMPLE_A", "SAMPLE_B", "SAMPLE_C"} {
		found := false
		for _, s := range samples {
			if strings.Contains(s.Text, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("valid discovery missing %s in %+v", want, samples)
		}
	}
	deps := defaultGrammargenCorpusDeps()
	realRead := deps.readFile
	deps.readFile = func(path string) ([]byte, error) {
		if path == corpusPath {
			return nil, fmt.Errorf("injected read failure for %s", path)
		}
		return realRead(path)
	}
	if _, err := collectGrammargenCorpusSamplesWithDeps(g, root, 100, 256*1024, deps); err == nil {
		t.Fatal("unreadable corpus file silently omitted, want error")
	} else if !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("read error %q lacks path context", err)
	}
	deps2 := defaultGrammargenCorpusDeps()
	realWalk := deps2.walkFiles
	deps2.walkFiles = func(dir string) ([]string, error) {
		paths, err := realWalk(dir)
		if err != nil {
			return paths, err
		}
		if strings.Contains(filepath.ToSlash(dir), "test/corpus") {
			if len(paths) > 0 {
				return paths[:1], errors.New("injected walk failure")
			}
			return paths, errors.New("injected walk failure")
		}
		return paths, nil
	}
	if _, err := collectGrammargenCorpusSamplesWithDeps(g, root, 100, 256*1024, deps2); err == nil {
		t.Fatal("walk error after valid sample silently accepted, want error")
	}
	root2 := t.TempDir()
	p2 := filepath.Join(root2, "c/src")
	if err := os.MkdirAll(p2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p2, "grammar.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	exDir := filepath.Join(root2, "c/examples")
	if err := os.MkdirAll(exDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exDir, "only.txt"), []byte("ONLY_SAMPLE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	samples2, err := collectGrammargenCorpusSamplesWithDeps(g, root2, 100, 256*1024, defaultGrammargenCorpusDeps())
	if err != nil {
		t.Fatalf("absent optional dirs: %v", err)
	}
	if len(samples2) == 0 {
		t.Fatal("absent optional dirs: no samples collected")
	}
	repoWithFile := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoWithFile, "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoWithFile, "test/corpus"), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := existingSubdirs(repoWithFile, []string{"test/corpus"}); err == nil {
		t.Fatal("existingSubdirs accepted file-as-corpus-dir, want error")
	}
	if dirs, err := existingSubdirs(repoWithFile, []string{"no/such/dir"}); err != nil || len(dirs) != 0 {
		t.Fatalf("existingSubdirs absent = %v err=%v, want empty/nil", dirs, err)
	}
	// 2032-2: the cap check needs more files than the cap, otherwise it
	// passes whether or not the cap is enforced.
	capRoot := t.TempDir()
	capDir := filepath.Join(capRoot, "examples")
	if err := os.MkdirAll(capDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(capDir, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldCap := grammargenCGOMaxWalkFiles
	grammargenCGOMaxWalkFiles = 2
	defer func() { grammargenCGOMaxWalkFiles = oldCap }()
	files, err := walkFiles(capDir)
	if err != nil {
		t.Fatalf("walkFiles with cap: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("walkFiles cap ignored: got %d files %v, want exactly 2 from a 3-file dir", len(files), files)
	}
}

func TestGrammargenFloorUpdateRejectsUndersampledObservation(t *testing.T) {
	baseline := grammargenCGOFloorFile{
		Version: 1,
		Metrics: map[string]grammargenCGOFloorEntry{
			"cobol": {Eligible: 40, NoError: 40, TreeParity: 40, Divergences: 0, MaxCases: 40},
		},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "floors.json")
	orig, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	orig = append(orig, '\n')
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	req := grammargenCGOFloorUpdateRequest{
		Path:      path,
		Existing:  baseline,
		Requested: []string{"cobol"},
		Completed: []string{"cobol"},
		Root:      "/tmp/grammar_parity",
		MaxCases:  40,
		MaxBytes:  262144,
	}
	// FINDING-002: 20 eligible samples under a configured cap of 40 must
	// not publish, even though the merged entry would restore 40.
	req.Observed = map[string]grammargenCGOFloorEntry{
		"cobol": {Eligible: 20, NoError: 20, TreeParity: 20, Divergences: 0, MaxCases: 40},
	}
	if err := publishGrammargenCGOFloorUpdate(req); err == nil {
		t.Fatal("undersampled cobol observation (20 eligible, cap 40) published, want error")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(orig) {
		t.Fatalf("floor file changed after undersampled update:\n%s", data)
	}
	req.Observed = map[string]grammargenCGOFloorEntry{
		"cobol": {Eligible: 40, NoError: 40, TreeParity: 40, Divergences: 0, MaxCases: 40},
	}
	if err := publishGrammargenCGOFloorUpdate(req); err != nil {
		t.Fatalf("full-depth cobol observation: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var updated grammargenCGOFloorFile
	if err := json.Unmarshal(data, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Metrics["cobol"].Eligible != 40 {
		t.Fatalf("cobol eligible after full-depth update = %d, want 40", updated.Metrics["cobol"].Eligible)
	}
}
