package tablebuild

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter/internal/lexbuild"
)

// Measurement probe for the size budgets of this package and of
// internal/lexbuild (lane P5): for each real grammar in a reference set it
// raises every budget limit (tablebuild to the maximum int64, lexbuild to
// 1<<62: cells and cells2 in lexbuild/budget.go saturate at int(limit)+1,
// which wraps at the maximum int64), builds the grammar through newL5Build,
// and logs each budget's peak next to its shipped limit (the limit the
// peak is compared against to decide a raise) and the wall time. A summary
// logs, per budget, the largest peak over the grammars built and the grammar
// that reached it. It changes no budget in the shipped code.
//
// Skipped unless TABLEBUILD_BUDGET_PROBE names a reference folder: either a
// folder holding one grammar as src/grammar.json plus a MANIFEST with an
// "abi <N>" line, or a folder whose subfolders do. The measured peaks are
// capped at the raised limits, so a peak at the limit means the real value
// is unknown, not that it equals the limit.
// TABLEBUILD_BUDGET_PROBE_GRAMMARS optionally restricts the run to the named
// grammars (comma-separated).
const (
	budgetProbeEnv           = "TABLEBUILD_BUDGET_PROBE"
	budgetProbeGrammarsEnv   = "TABLEBUILD_BUDGET_PROBE_GRAMMARS"
	budgetProbeLexbuildLimit = int64(1) << 62
)

type budgetProbeMax struct {
	peak    int64
	grammar string
}

func probeGrammarDirs(t *testing.T, root string) (names []string, dirs map[string]string) {
	t.Helper()
	dirs = map[string]string{}
	if _, err := os.Stat(filepath.Join(root, "src", "grammar.json")); err == nil {
		name := filepath.Base(root)
		return []string{name}, map[string]string{name: root}
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("probe folder: %v", err)
	}
	for _, e := range ents {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(root, e.Name(), "src", "grammar.json")); err == nil {
				names = append(names, e.Name())
				dirs[e.Name()] = filepath.Join(root, e.Name())
			}
		}
	}
	sort.Strings(names)
	if env := os.Getenv(budgetProbeGrammarsEnv); env != "" {
		var keep []string
		for _, name := range strings.Split(env, ",") {
			if name = strings.TrimSpace(name); name != "" {
				if _, ok := dirs[name]; !ok {
					t.Fatalf("probe grammar %q has no src/grammar.json under %s", name, root)
				}
				keep = append(keep, name)
			}
		}
		names = keep
	}
	return names, dirs
}

// probeABI reads the ABI from the "abi <N>" line of a reference folder's
// MANIFEST, defaulting to 14 when it cannot be read.
func probeABI(dir string) int {
	data, err := os.ReadFile(filepath.Join(dir, "MANIFEST"))
	if err != nil {
		return 14
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "abi" {
			if n, err := strconv.Atoi(f[1]); err == nil {
				return n
			}
		}
	}
	return 14
}

func TestBudgetProbe_RealGrammars(t *testing.T) {
	root := os.Getenv(budgetProbeEnv)
	if root == "" {
		t.Skipf("set %s to a reference folder to measure the budget peaks of its grammars", budgetProbeEnv)
	}
	names, dirs := probeGrammarDirs(t, root)
	if len(names) == 0 {
		t.Fatalf("no grammar with src/grammar.json under %s", root)
	}

	saved := make([]int64, len(allBudgets))
	for i, b := range allBudgets {
		saved[i] = b.limit
		b.limit = math.MaxInt64
	}
	defer func() {
		for i, b := range allBudgets {
			b.limit = saved[i]
		}
	}()
	lexBefore := lexbuild.BudgetSnapshots()
	lexSaved := make([]int64, len(lexBefore))
	for i, s := range lexBefore {
		lexSaved[i] = s.Limit
	}
	restoreLexbuild := lexbuild.RaiseAllBudgetLimitsForTest(budgetProbeLexbuildLimit)
	defer restoreLexbuild()

	maxima := map[string]*budgetProbeMax{}
	record := func(key, grammar string, peak int64) {
		m, ok := maxima[key]
		if !ok {
			m = &budgetProbeMax{}
			maxima[key] = m
		}
		if peak > m.peak {
			m.peak, m.grammar = peak, grammar
		}
	}

	for _, name := range names {
		name, dir := name, dirs[name]
		t.Run(name, func(t *testing.T) {
			grammarJSON, err := os.ReadFile(filepath.Join(dir, "src", "grammar.json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range allBudgets {
				b.peak.Store(0)
			}
			lexbuild.ResetBudgetPeaksForTest()
			runtime.GC()
			start := time.Now()
			// Deferred so the peaks are logged even when newL5Build stops
			// the subtest with t.Fatalf.
			defer func() {
				t.Logf("PROBE %s wall=%s", name, time.Since(start))
				for i, b := range allBudgets {
					peak := b.peak.Load()
					t.Logf("PROBE tablebuild %s peak=%d limit=%d", b.what, peak, saved[i])
					record("tablebuild\x00"+b.what, name, peak)
				}
				for i, s := range lexbuild.BudgetSnapshots() {
					t.Logf("PROBE lexbuild %s peak=%d limit=%d", s.What, s.Peak, lexSaved[i])
					record("lexbuild\x00"+s.What, name, s.Peak)
				}
			}()
			_ = newL5Build(t, name, grammarJSON, probeABI(dir))
		})
	}

	for _, b := range allBudgets {
		m := maxima["tablebuild\x00"+b.what]
		t.Logf("PROBEMAX tablebuild %s peak=%d grammar=%s", b.what, m.peak, m.grammar)
	}
	for _, s := range lexbuild.BudgetSnapshots() {
		m := maxima["lexbuild\x00"+s.What]
		if m == nil {
			t.Logf("PROBEMAX lexbuild %s peak=0 grammar=", s.What)
			continue
		}
		t.Logf("PROBEMAX lexbuild %s peak=%d grammar=%s", s.What, m.peak, m.grammar)
	}
}

// TestBudgetLimits_AdmitMeasuredRealPeaks pins the limits raised for ada
// and nim to the next power of two at least twice the peaks measured by
// TestBudgetProbe_RealGrammars: 325,970,969 merge-work steps on ada and
// 14,799,182 table entries on nim. It fails on the limits that refused
// those grammars (1<<28 merge-work steps and 1<<23 table entries).
func TestBudgetLimits_AdmitMeasuredRealPeaks(t *testing.T) {
	for _, c := range []struct {
		b    *budget
		peak int64
		want int64
	}{
		{bMergeWork, 325970969, 1 << 30},
		{bTableEntries, 14799182, 1 << 25},
	} {
		if c.b.limit != c.want {
			t.Errorf("%s: limit = %d, want %d (the next power of two at least twice the measured peak %d)", c.b.what, c.b.limit, c.want, c.peak)
		}
		if c.b.limit < 2*c.peak {
			t.Errorf("%s: limit %d is below twice the measured peak %d", c.b.what, c.b.limit, c.peak)
		}
	}
}
