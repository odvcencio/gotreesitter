package grammargen

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ratchetTestPrev is a three-language floor whose totals describe the map.
func ratchetTestPrev() realCorpusFloorFile {
	return realCorpusFloorFile{
		Version:       realCorpusFloorsFileVersion,
		Profile:       "balanced",
		MaxCases:      30,
		MaxSampleB:    100000,
		GrammarCount:  3,
		TotalEligible: 60,
		TotalNoError:  50,
		TotalSExpr:    40,
		TotalDeep:     30,
		Metrics: map[string]realCorpusMetrics{
			"alpha": {Eligible: 30, NoError: 30, SExprParity: 20, DeepParity: 10},
			"beta":  {Eligible: 20, NoError: 15, SExprParity: 15, DeepParity: 15},
			"gamma": {Eligible: 10, NoError: 5, SExprParity: 5, DeepParity: 5},
		},
	}
}

func ratchetTestConfig() realCorpusRatchetConfig {
	return realCorpusRatchetConfig{
		Profile:        "balanced",
		MaxCases:       30,
		MaxSampleBytes: 100000,
	}
}

// attemptRatchetUpdate mirrors the production flow: compute the update from
// the loaded floor, and only write (atomically) on success.
func attemptRatchetUpdate(t *testing.T, path string, cfg realCorpusRatchetConfig, selected, completed []string, observed map[string]realCorpusMetrics) error {
	t.Helper()
	prev, found, err := loadRealCorpusFloorFile(path)
	if err != nil {
		t.Fatalf("load prev floors: %v", err)
	}
	if !found {
		t.Fatal("prev floors not found")
	}
	next, err := computeRealCorpusRatchetUpdate(prev, cfg, selected, completed, observed, "/tmp/grammar_parity", "2026-01-01T00:00:00Z", "testsha")
	if err != nil {
		return err
	}
	return writeRealCorpusFloorFile(path, next)
}

func writeRatchetTestPrev(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "floors.json")
	if err := writeRealCorpusFloorFile(path, ratchetTestPrev()); err != nil {
		t.Fatalf("write prev floors: %v", err)
	}
	return path
}

func readFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func assertTotalsMatchMap(t *testing.T, f realCorpusFloorFile) {
	t.Helper()
	if f.GrammarCount != len(f.Metrics) {
		t.Errorf("GrammarCount = %d, want %d (map size)", f.GrammarCount, len(f.Metrics))
	}
	var el, ne, se, de int
	for _, m := range f.Metrics {
		el += m.Eligible
		ne += m.NoError
		se += m.SExprParity
		de += m.DeepParity
	}
	if f.TotalEligible != el || f.TotalNoError != ne || f.TotalSExpr != se || f.TotalDeep != de {
		t.Errorf("totals = (%d,%d,%d,%d), want map sums (%d,%d,%d,%d)",
			f.TotalEligible, f.TotalNoError, f.TotalSExpr, f.TotalDeep, el, ne, se, de)
	}
}

// TestRealCorpusRatchetUpdatePreservesUnobservedFloors covers A8-11.
func TestRealCorpusRatchetUpdatePreservesUnobservedFloors(t *testing.T) {
	improvedAlpha := map[string]realCorpusMetrics{
		"alpha": {Eligible: 30, NoError: 30, SExprParity: 25, DeepParity: 20},
	}
	allImproved := map[string]realCorpusMetrics{
		"alpha": {Eligible: 30, NoError: 30, SExprParity: 25, DeepParity: 20},
		"beta":  {Eligible: 20, NoError: 20, SExprParity: 20, DeepParity: 20},
		"gamma": {Eligible: 10, NoError: 10, SExprParity: 10, DeepParity: 10},
	}
	allThree := []string{"alpha", "beta", "gamma"}

	rejected := []struct {
		name      string
		mutate    func(cfg *realCorpusRatchetConfig)
		selected  []string
		completed []string
		observed  map[string]realCorpusMetrics
	}{
		{
			name:      "rebase with ONLY",
			mutate:    func(c *realCorpusRatchetConfig) { c.Rebase = true; c.Only = []string{"alpha"} },
			selected:  []string{"alpha"},
			completed: []string{"alpha"},
			observed:  improvedAlpha,
		},
		{
			name:      "rebase with SKIP",
			mutate:    func(c *realCorpusRatchetConfig) { c.Rebase = true; c.Skip = []string{"beta"} },
			selected:  []string{"alpha", "gamma"},
			completed: []string{"alpha", "gamma"},
			observed:  map[string]realCorpusMetrics{"alpha": improvedAlpha["alpha"], "gamma": {Eligible: 10, NoError: 10, SExprParity: 10, DeepParity: 10}},
		},
		{
			name:      "rebase with grammar cap",
			mutate:    func(c *realCorpusRatchetConfig) { c.Rebase = true; c.MaxGrammars = 1 },
			selected:  allThree,
			completed: allThree,
			observed:  allImproved,
		},
		{
			name:      "rebase with unobserved floor and no manifest",
			mutate:    func(c *realCorpusRatchetConfig) { c.Rebase = true; c.Profile = "aggressive" },
			selected:  []string{"alpha"},
			completed: []string{"alpha"},
			observed:  improvedAlpha,
		},
		{
			name:      "failed required subtest",
			mutate:    func(c *realCorpusRatchetConfig) { c.FailedRequired = true },
			selected:  []string{"alpha"},
			completed: []string{"alpha"},
			observed:  improvedAlpha,
		},
		{
			name:      "reduced global maximum on partial update",
			mutate:    func(c *realCorpusRatchetConfig) { c.MaxCases = 10 },
			selected:  []string{"alpha"},
			completed: []string{"alpha"},
			observed:  map[string]realCorpusMetrics{"alpha": {Eligible: 10, NoError: 10, SExprParity: 10, DeepParity: 10}},
		},
		{
			name:      "reduced global maximum with retained 30-case row",
			mutate:    func(c *realCorpusRatchetConfig) { c.MaxCases = 10 },
			selected:  allThree,
			completed: []string{"alpha", "beta"},
			observed:  map[string]realCorpusMetrics{"alpha": {Eligible: 10, NoError: 10, SExprParity: 10, DeepParity: 10}, "beta": {Eligible: 10, NoError: 10, SExprParity: 10, DeepParity: 10}},
		},
		{
			name:     "regressing ratios",
			mutate:   func(c *realCorpusRatchetConfig) {},
			selected: []string{"alpha"}, completed: []string{"alpha"},
			observed: map[string]realCorpusMetrics{"alpha": {Eligible: 30, NoError: 30, SExprParity: 20, DeepParity: 5}},
		},
		{
			name:     "decreasing eligible floor",
			mutate:   func(c *realCorpusRatchetConfig) {},
			selected: []string{"alpha"}, completed: []string{"alpha"},
			observed: map[string]realCorpusMetrics{"alpha": {Eligible: 25, NoError: 25, SExprParity: 20, DeepParity: 10}},
		},
		{
			name:     "no completed grammars",
			mutate:   func(c *realCorpusRatchetConfig) {},
			selected: []string{"alpha"}, completed: nil,
			observed: improvedAlpha,
		},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			path := writeRatchetTestPrev(t)
			before := readFileBytes(t, path)
			cfg := ratchetTestConfig()
			tc.mutate(&cfg)
			if err := attemptRatchetUpdate(t, path, cfg, tc.selected, tc.completed, tc.observed); err == nil {
				t.Fatalf("update accepted, want rejection")
			}
			if after := readFileBytes(t, path); !bytes.Equal(before, after) {
				t.Fatalf("rejected update changed floor file bytes\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}

	// Compatible partial improvement preserves unobserved rows and totals.
	t.Run("compatible partial improvement", func(t *testing.T) {
		path := writeRatchetTestPrev(t)
		cfg := ratchetTestConfig()
		if err := attemptRatchetUpdate(t, path, cfg, []string{"alpha"}, []string{"alpha"}, improvedAlpha); err != nil {
			t.Fatalf("partial improvement rejected: %v", err)
		}
		got, found, err := loadRealCorpusFloorFile(path)
		if err != nil || !found {
			t.Fatalf("reload floors: found=%v err=%v", found, err)
		}
		if got.Metrics["alpha"] != improvedAlpha["alpha"] {
			t.Errorf("alpha = %+v, want %+v", got.Metrics["alpha"], improvedAlpha["alpha"])
		}
		if got.Metrics["beta"].Eligible != 20 || got.Metrics["gamma"].Eligible != 10 {
			t.Errorf("unobserved rows not preserved: %+v", got.Metrics)
		}
		if got.MaxCases != 30 || got.Profile != "balanced" {
			t.Errorf("globals overwritten by partial run: %+v", got)
		}
		assertTotalsMatchMap(t, got)
	})

	// Full successful ordinary update.
	t.Run("full successful update", func(t *testing.T) {
		path := writeRatchetTestPrev(t)
		cfg := ratchetTestConfig()
		if err := attemptRatchetUpdate(t, path, cfg, allThree, allThree, allImproved); err != nil {
			t.Fatalf("full update rejected: %v", err)
		}
		got, _, err := loadRealCorpusFloorFile(path)
		if err != nil {
			t.Fatal(err)
		}
		assertTotalsMatchMap(t, got)
		if got.TotalEligible != 60 || got.TotalDeep != 50 {
			t.Errorf("totals = eligible %d deep %d, want 60/50", got.TotalEligible, got.TotalDeep)
		}
	})

	// Full successful rebase with a validated manifest pruning gamma.
	t.Run("full rebase prunes manifest-removed grammar", func(t *testing.T) {
		path := writeRatchetTestPrev(t)
		cfg := ratchetTestConfig()
		cfg.Rebase = true
		cfg.Profile = "aggressive"
		cfg.Manifest = map[string]bool{"alpha": true, "beta": true}
		observed := map[string]realCorpusMetrics{
			"alpha": improvedAlpha["alpha"],
			"beta":  {Eligible: 20, NoError: 20, SExprParity: 20, DeepParity: 20},
		}
		if err := attemptRatchetUpdate(t, path, cfg, []string{"alpha", "beta"}, []string{"alpha", "beta"}, observed); err != nil {
			t.Fatalf("manifest rebase rejected: %v", err)
		}
		got, _, err := loadRealCorpusFloorFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got.Metrics["gamma"]; ok {
			t.Errorf("gamma retained after manifest pruning: %+v", got.Metrics)
		}
		assertTotalsMatchMap(t, got)
	})

	// Invalid rows are rejected by the atomic writer without touching the
	// existing file.
	t.Run("invalid serialized output rejected atomically", func(t *testing.T) {
		path := writeRatchetTestPrev(t)
		before := readFileBytes(t, path)
		bad := ratchetTestPrev()
		bad.Metrics["alpha"] = realCorpusMetrics{Eligible: 31, NoError: 31, SExprParity: 31, DeepParity: 31}
		if err := writeRealCorpusFloorFile(path, bad); err == nil {
			t.Fatal("writer accepted eligible above max_cases")
		}
		if after := readFileBytes(t, path); !bytes.Equal(before, after) {
			t.Fatalf("failed write changed floor file\nbefore: %s\nafter:  %s", before, after)
		}
		// No temporary files remain in the directory.
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() != "floors.json" {
				t.Errorf("leftover temp file %s", e.Name())
			}
		}
	})
}

type realCorpusRatchetConfig struct {
	Profile        string
	MaxCases       int
	MaxSampleBytes int
	Rebase         bool
	Only           []string
	Skip           []string
	MaxGrammars    int
	FailedRequired bool
	Manifest       map[string]bool
}

func validateRealCorpusMetricsRow(name string, m realCorpusMetrics) error {
	if m.Eligible < 0 || m.NoError < 0 || m.SExprParity < 0 || m.DeepParity < 0 {
		return fmt.Errorf("grammar %q has negative metrics %+v", name, m)
	}
	if m.NoError > m.Eligible || m.SExprParity > m.Eligible || m.DeepParity > m.Eligible {
		return fmt.Errorf("grammar %q metrics exceed eligible %+v", name, m)
	}
	return nil
}

// computeRealCorpusRatchetUpdate: pure update calc (A8-11). Unobserved floors
// are retained; only a validated manifest can mark a row prunable, and only
// a complete successful run may change globals or rebase.
func computeRealCorpusRatchetUpdate(prev realCorpusFloorFile, cfg realCorpusRatchetConfig, selected, completed []string, observed map[string]realCorpusMetrics, corpusRoot, generatedAt, commitSHA string) (realCorpusFloorFile, error) {
	if cfg.FailedRequired {
		return prev, fmt.Errorf("ratchet update refused after a failed required subtest")
	}
	if len(completed) == 0 || len(observed) == 0 {
		return prev, fmt.Errorf("ratchet update requires at least one completed grammar")
	}
	completedSet := make(map[string]bool, len(completed))
	for _, n := range completed {
		completedSet[n] = true
	}
	for name := range observed {
		if !completedSet[name] {
			return prev, fmt.Errorf("observed grammar %q is not in the completed set", name)
		}
	}
	complete := true
	for _, n := range selected {
		if !completedSet[n] {
			complete = false
			break
		}
	}
	pruned := map[string]bool{}
	for name := range prev.Metrics {
		if _, ok := observed[name]; ok {
			continue
		}
		if cfg.Manifest != nil && !cfg.Manifest[name] {
			pruned[name] = true
			continue
		}
		complete = false
	}
	configChanged := prev.Profile != "" && (cfg.Profile != prev.Profile || cfg.MaxCases != prev.MaxCases || cfg.MaxSampleBytes != prev.MaxSampleB)
	stronger := false
	if prev.Profile != "" || prev.MaxCases > 0 || prev.MaxSampleB > 0 {
		stronger = profileStrength(parseRealCorpusProfile(cfg.Profile)) > profileStrength(floorProfileOrSmoke(prev.Profile)) || cfg.MaxCases > prev.MaxCases || cfg.MaxSampleBytes > prev.MaxSampleB
	}
	for name, cur := range observed {
		if err := validateRealCorpusMetricsRow(name, cur); err != nil {
			return prev, err
		}
		prevRow, ok := prev.Metrics[name]
		if !ok {
			continue
		}
		if cur.Eligible < prevRow.Eligible {
			return prev, fmt.Errorf("ratchet update would decrease eligible floor for %s: prev=%+v new=%+v", name, prevRow, cur)
		}
		if prevRow.Eligible > 0 && cur.Eligible > 0 && (cur.NoError*prevRow.Eligible < prevRow.NoError*cur.Eligible || cur.SExprParity*prevRow.Eligible < prevRow.SExprParity*cur.Eligible || cur.DeepParity*prevRow.Eligible < prevRow.DeepParity*cur.Eligible) {
			return prev, fmt.Errorf("ratchet update would regress ratios for %s: prev=%+v new=%+v", name, prevRow, cur)
		}
	}
	metrics := make(map[string]realCorpusMetrics, len(prev.Metrics)+len(observed))
	if cfg.Rebase {
		if len(cfg.Only) > 0 {
			return prev, fmt.Errorf("ratchet rebase refused with ONLY selection")
		}
		if len(cfg.Skip) > 0 {
			return prev, fmt.Errorf("ratchet rebase refused with SKIP selection")
		}
		if cfg.MaxGrammars > 0 {
			return prev, fmt.Errorf("ratchet rebase refused with a grammar cap (%d)", cfg.MaxGrammars)
		}
		if !complete {
			return prev, fmt.Errorf("ratchet rebase requires a complete successful run")
		}
		if len(prev.Metrics) > 0 && len(pruned) == 0 && !stronger && prev.MaxCases > 0 {
			return prev, fmt.Errorf("ratchet rebase requested but run is not stronger than existing floor config and has no stale floor entries to prune")
		}
		for name, cur := range observed {
			metrics[name] = cur
		}
	} else {
		if configChanged && !complete {
			return prev, fmt.Errorf("global profile/limit change requires a complete successful run")
		}
		for name, row := range prev.Metrics {
			metrics[name] = row
		}
		for name, cur := range observed {
			metrics[name] = cur
		}
	}
	out := realCorpusFloorFile{Version: realCorpusFloorsFileVersion, GeneratedAt: generatedAt, CommitSHA: commitSHA, CorpusRoot: corpusRoot, Metrics: metrics}
	if generatedAt == "" {
		out.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if complete || prev.Profile == "" || prev.MaxCases == 0 {
		out.Profile = cfg.Profile
		out.MaxCases = cfg.MaxCases
		out.MaxSampleB = cfg.MaxSampleBytes
	} else {
		out.Profile = prev.Profile
		out.MaxCases = prev.MaxCases
		out.MaxSampleB = prev.MaxSampleB
	}
	for _, row := range metrics {
		out.GrammarCount++
		out.TotalEligible += row.Eligible
		out.TotalNoError += row.NoError
		out.TotalSExpr += row.SExprParity
		out.TotalDeep += row.DeepParity
	}
	if err := validateRealCorpusFloorFile(out); err != nil {
		return prev, err
	}
	return out, nil
}
