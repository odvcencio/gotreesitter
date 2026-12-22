package parse_test

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/d8replay"
)

type invariantLedgerEntry struct {
	Steps      int `json:"steps"`
	Production int `json:"production"`
	Compact    int `json:"compact"`
	// The design's independent probe used different inputs. Keep its count for context.
	ReportedBaseline int `json:"reported_baseline,omitempty"`
}

type invariantLedger struct {
	Version  int                             `json:"version"`
	Sessions map[string]invariantLedgerEntry `json:"sessions"`
	Probes   map[string]invariantLedgerEntry `json:"probes"`
}

func readInvariantLedger(t *testing.T) invariantLedger {
	t.Helper()
	data, err := os.ReadFile(repoRootPath("testdata", "incremental_invariant_ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ledger invariantLedger
	if err := json.Unmarshal(data, &ledger); err != nil {
		t.Fatal(err)
	}
	if ledger.Version != 1 {
		t.Fatalf("invariant ledger version = %d, want 1", ledger.Version)
	}
	return ledger
}

// checkInvariantLedger enforces both historical ledger limits (production
// and compact) against the one measured route: the sessions and probes run
// a single parser per fixture now, so both ratchets are checked against
// the same mismatch count until an authorized ledger migration replaces
// them. No ratchet is silently discarded.
func checkInvariantLedger(t *testing.T, section map[string]invariantLedgerEntry, name string, steps, mismatches int) {
	t.Helper()
	entry, ok := section[name]
	if !ok || entry.Steps != steps {
		t.Fatalf("ledger entry %q: found=%t steps=%d, want %d", name, ok, entry.Steps, steps)
	}
	for _, limit := range []struct {
		label string
		value int
	}{{"production", entry.Production}, {"compact", entry.Compact}} {
		if limit.value < 0 || mismatches > limit.value {
			t.Fatalf("invariant mismatches = %d, %s ledger limit = %d", mismatches, limit.label, limit.value)
		}
		if mismatches < limit.value {
			t.Logf("lower the %s invariant ledger for %s: %d -> %d", limit.label, name, limit.value, mismatches)
		}
	}
	t.Logf("invariant mismatches: %d/%d", mismatches, steps)
}

func invariantLedgerStep(t *testing.T, parser *gts.Parser, lang *gts.Language, old *gts.Tree, before, after []byte, witness *d8replay.Request) (*gts.Tree, bool) {
	t.Helper()
	oldErr := false
	if old != nil && old.RootNode() != nil {
		oe, om := incrGateTreeStats(old.RootNode())
		oldErr = old.RootNode().HasError() || oe > 0 || om > 0
	}
	edit := issue454InputEdit(before, after)
	witness.Steps = append(witness.Steps, benchfixtures.EditStep{Source: after, Edit: edit})
	old.Edit(edit)
	next, err := parser.ParseIncremental(after, old)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := parser.Parse(after)
	if err != nil {
		next.Release()
		t.Fatal(err)
	}
	defer fresh.Release()
	root := next.RootNode()
	if root == nil {
		next.Release()
		t.Fatal("incremental parse returned no root")
	}
	if root.IsError() && !root.HasError() {
		t.Error("ERROR root reports HasError false")
	}
	// Full span is judged against the edited length and the fresh root's
	// start (its padding), never StartByte()==0: C's root starts at its
	// padding (C/tree.c:55).
	freshRoot := fresh.RootNode()
	fullSpan := int(root.EndByte()) == len(after) && (freshRoot == nil || root.StartByte() == freshRoot.StartByte())
	if !fullSpan {
		if next.ParseStopReason() == gts.ParseStopAccepted || next.ParseStopReason() == gts.ParseStopNone {
			t.Errorf("root covers %d..%d of %d bytes with stop reason %s; fresh end=%d", root.StartByte(), root.EndByte(), len(after), next.ParseStopReason(), fresh.RootNode().EndByte())
		}
	}
	difference := issue454FirstDivergence(lang, fresh.RootNode(), root)
	if difference != nil {
		fe, fm := incrGateTreeStats(fresh.RootNode())
		freshErr := fresh.RootNode() != nil && (fresh.RootNode().HasError() || fe > 0 || fm > 0)
		ie, im := incrGateTreeStats(root)
		incrHasError := root.HasError()
		incrErrRootNoFlag := (root.IsError() || root.Type(lang) == "ERROR") && !incrHasError
		if incrGateAllowD8ErrorSplit(
			incrGateErrReuseActive(lang, next),
			oldErr, freshErr, ie > 0 || im > 0, incrHasError,
			fullSpan, incrErrRootNoFlag,
		) {
			if err := witness.AddSplit(lang, fresh, next); err != nil {
				t.Fatal(err)
			}
			return next, false
		}
		t.Logf("mismatch at %d: %v; incremental error=%t fresh error=%t", issue454InputEdit(before, after).StartByte, difference, root.HasError(), fresh.RootNode().HasError())
	}
	return next, difference != nil
}

func TestIncrementalInvariantProbeLedger(t *testing.T) {
	ledger := readInvariantLedger(t)
	fixtures := []struct {
		name   string
		lang   *gts.Language
		source []byte
		steps  int
	}{
		{"javascript", grammars.JavascriptLanguage(), issue454JS(), 96},
		{"toml", grammars.TomlLanguage(), issue454Toml(), 73},
		{"python", grammars.PythonLanguage(), invariantProbeSource("python"), 108},
		{"go", grammars.GoLanguage(), invariantProbeSource("go"), 136},
		{"typescript", grammars.TypescriptLanguage(), invariantProbeSource("typescript"), 96},
	}
	if len(ledger.Probes) != len(fixtures) {
		t.Fatalf("probe ledger has %d entries, want %d", len(ledger.Probes), len(fixtures))
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			parser := gts.NewParser(fixture.lang)
			old, err := parser.Parse(fixture.source)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { old.Release() }()
			source := fixture.source
			witness := d8replay.Request{Language: fixture.name, Initial: source}
			seed := uint32(1)
			mismatches := 0
			for step := 0; step < fixture.steps; step++ {
				seed = seed*1664525 + 1013904223
				at := int(seed % uint32(len(source)))
				nextSource := append([]byte{}, source...)
				switch step % 3 {
				case 0:
					nextSource = append(nextSource[:at], append([]byte{'"'}, nextSource[at:]...)...)
				case 1:
					nextSource = append(nextSource[:at], nextSource[at+1:]...)
				case 2:
					nextSource[at] = '/'
				}
				next, mismatch := invariantLedgerStep(t, parser, fixture.lang, old, source, nextSource, &witness)
				if mismatch {
					t.Logf("step=%d oldError=%t", step, old.RootNode().HasError())
					mismatches++
				}
				old.Release()
				old, source = next, nextSource
			}
			if len(witness.Checks) != 0 {
				if err := witness.CheckFixture(); err != nil {
					t.Fatal(err)
				}
			}
			checkInvariantLedger(t, ledger.Probes, fixture.name, fixture.steps, mismatches)
		})
	}
}

func invariantProbeSource(name string) []byte {
	var out strings.Builder
	switch name {
	case "go":
		out.WriteString("package session\n\n")
		for i := 0; i < 30; i++ {
			fmt.Fprintf(&out, "func f%d(a int) int { return a + %d }\n", i, i)
		}
	case "python":
		for i := 0; i < 30; i++ {
			fmt.Fprintf(&out, "def f%d(a):\n    return a + %d\n\n", i, i)
		}
	case "typescript":
		for i := 0; i < 30; i++ {
			fmt.Fprintf(&out, "function f%d(a: number): number { return a + %d; }\n", i, i)
		}
	}
	return []byte(out.String())
}

// noEditAllocMu serializes the process-wide MemStats measurements below so
// concurrent tests in this package cannot pollute each other's counts.
var noEditAllocMu sync.Mutex

// noEditAllocSink is a package-level sink so an escaping allocation in a
// measured closure cannot be optimized away.
var noEditAllocSink []byte

var noEditAllocCalls int

// totalNoEditMallocs measures runs calls to f per window across three
// windows (3*runs calls in all, or twice that when a repeat runs)
// and returns the total malloc count across the whole measurement.
// The counted variants also return the actual measured calls.
// Ten warmup calls absorb what only the first calls do. A stray allocation
// of the process, for example of a finalizer, is tolerated only when a
// repeat of the full measurement reads zero; taking the
// minimum window instead would hide a periodic allocation whose
// period is longer than one window (for example every 150 calls in
// 3 windows of 100). GOMAXPROCS is pinned to 1 as in
// testing.AllocsPerRun. The invariant this backs is that a reparse
// without edits allocates nothing (AGENTS.md; docs/v1-design.md).
func totalNoEditMallocs(runs int, f func()) uint64 {
	return totalNoEditMallocsWindows(10, 3, runs, f)
}

func totalNoEditMallocsCounted(runs int, f func()) (uint64, int) {
	return totalNoEditMallocsWindowsCounted(10, 3, runs, f)
}

// totalNoEditMallocsWindows is totalNoEditMallocs with explicit warmup,
// window count and window size so tests can place a one-time allocation
// deterministically inside the measured calls. The windows parameter
// only fixes the total number of measured calls (windows*runsPerWindow);
// no window is singled out.
func totalNoEditMallocsWindows(warmup, windows, runsPerWindow int, f func()) uint64 {
	mallocs, _ := totalNoEditMallocsWindowsCounted(warmup, windows, runsPerWindow, f)
	return mallocs
}

func totalNoEditMallocsWindowsCounted(warmup, windows, runsPerWindow int, f func()) (uint64, int) {
	if windows <= 0 || runsPerWindow <= 0 {
		return 0, 0
	}
	noEditAllocMu.Lock()
	defer noEditAllocMu.Unlock()
	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)
	for i := 0; i < warmup; i++ {
		f()
	}
	total := windows * runsPerWindow
	measure := func() uint64 {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := 0; i < total; i++ {
			f()
		}
		runtime.ReadMemStats(&after)
		return after.Mallocs - before.Mallocs
	}
	first := measure()
	measuredCalls := total
	if first == 0 {
		return 0, measuredCalls
	}
	// Tolerate non-recurring runtime/finalizer/GC strays when a full repeat
	// of the measurement reads zero (#2094 Option 1); any recurring allocation
	// (at any period <= total) lands in the repeat too and fails.
	repeat := measure()
	measuredCalls += total
	if repeat != 0 {
		return first + repeat, measuredCalls
	}
	return 0, measuredCalls
}

// TestNoEditAllocationAccounting pins the total-allocation helper used by
// the no-edit gates: testing.AllocsPerRun averages, so one allocation in
// 100 runs reads as zero. The helper must count every malloc across a
// fixed number of warmed calls.
func TestNoEditAllocationAccounting(t *testing.T) {
	noEditAllocCalls = 0
	if n := totalNoEditMallocs(20, func() { noEditAllocCalls++ }); n != 0 {
		t.Fatalf("allocation-free closure measured %d mallocs, want 0", n)
	}
	calls := 0
	if n := totalNoEditMallocs(20, func() {
		calls++
		if calls%20 == 0 {
			noEditAllocSink = make([]byte, 64)
		}
	}); n == 0 {
		t.Fatalf("totalNoEditMallocs reported 0 for a closure allocating every twentieth invocation")
	}
	// A one-time allocation inside the measured calls (for example
	// the runtime building an interface cache entry) must not decide
	// the verdict: it is the single stray allocation the helper
	// tolerates when a repeat of the full measurement reads zero.
	oneTimeCalls := 0
	if n := totalNoEditMallocsWindows(5, 3, 20, func() {
		oneTimeCalls++
		if oneTimeCalls == 6 {
			noEditAllocSink = make([]byte, 64)
		}
	}); n != 0 {
		t.Fatalf("one-time allocation in measured calls measured %d mallocs, want 0", n)
	}
	// The same holds for a one-time allocation on a helper goroutine
	// signalled during the measured calls. Signalling uses an atomic
	// flag rather than a channel: a channel wakeup itself mallocs
	// once, which would count as a second stray allocation unrelated
	// to the allocation under test.
	var goroutineFlag, goroutineDone atomic.Uint32
	go func() {
		for goroutineFlag.Load() == 0 {
			runtime.Gosched()
		}
		noEditAllocSink = make([]byte, 64)
		goroutineDone.Store(1)
	}()
	goroutineCalls := 0
	sent := false
	if n := totalNoEditMallocsWindows(5, 3, 20, func() {
		goroutineCalls++
		if goroutineCalls == 6 && !sent {
			sent = true
			goroutineFlag.Store(1)
			for spins := 0; goroutineDone.Load() == 0; spins++ {
				if spins > 10_000_000 {
					t.Fatal("timed out waiting for helper goroutine allocation")
				}
				runtime.Gosched()
			}
		}
	}); n != 0 {
		t.Fatalf("helper-goroutine allocation in measured calls measured %d mallocs, want 0", n)
	}
	// Multiple non-recurring stray allocations in the first measurement
	// also pass if the repeat is clean (#2094 Option 1).
	twoStrayCalls := 0
	if n, measured := totalNoEditMallocsWindowsCounted(5, 3, 20, func() {
		twoStrayCalls++
		if twoStrayCalls == 6 || twoStrayCalls == 7 {
			noEditAllocSink = make([]byte, 64)
		}
	}); n != 0 || measured != 120 {
		t.Fatalf("two-stray one-time path: mallocs=%d measuredCalls=%d, want mallocs=0 measuredCalls=120", n, measured)
	}
	// A period longer than one window (100) but shorter than the whole
	// measurement (300) must not hide: with a 3,000-call warm-up the
	// measured calls are 3,001-3,300, allocating at 3,150 and 3,300.
	// The old minimum-window helper read this as 0 because the first
	// window is clean.
	periodic150Calls := 0
	if n := totalNoEditMallocsWindows(3000, 3, 100, func() {
		periodic150Calls++
		if periodic150Calls%150 == 0 {
			noEditAllocSink = make([]byte, 64)
		}
	}); n == 0 {
		t.Fatalf("totalNoEditMallocsWindows reported 0 for a closure allocating every 150th invocation (period > window, < total measurement)")
	}
	// Every twentieth call must still report nonzero under the same
	// window shape.
	periodic20Calls := 0
	if n := totalNoEditMallocsWindows(3000, 3, 100, func() {
		periodic20Calls++
		if periodic20Calls%20 == 0 {
			noEditAllocSink = make([]byte, 64)
		}
	}); n == 0 {
		t.Fatalf("totalNoEditMallocsWindows reported 0 for a closure allocating every 20th invocation")
	}
	// An allocation recurring in every window still fails.
	periodicCalls := 0
	if n := totalNoEditMallocsWindows(5, 3, 20, func() {
		periodicCalls++
		if periodicCalls%20 == 0 {
			noEditAllocSink = make([]byte, 64)
		}
	}); n == 0 {
		t.Fatalf("totalNoEditMallocsWindows reported 0 for a closure allocating every twentieth invocation")
	}
}

// TestTotalNoEditMallocsWindowsCountedRepeatPath pins the counted
// accounting: when the first measurement allocates (even more than once)
// and the repeat also allocates, the summed mallocs span two full
// measurements, so measuredCalls must report both (120, not 60).
func TestTotalNoEditMallocsWindowsCountedRepeatPath(t *testing.T) {
	repeatCalls := 0
	mallocs, measuredCalls := totalNoEditMallocsWindowsCounted(5, 3, 20, func() {
		repeatCalls++
		if repeatCalls == 6 || repeatCalls == 66 {
			noEditAllocSink = make([]byte, 64)
		}
	})
	if mallocs != 2 || measuredCalls != 120 {
		t.Fatalf("repeat path: mallocs=%d measuredCalls=%d, want mallocs=2 measuredCalls=120", mallocs, measuredCalls)
	}
	twoEachCalls := 0
	mallocs, measuredCalls = totalNoEditMallocsWindowsCounted(5, 3, 20, func() {
		twoEachCalls++
		if twoEachCalls == 6 || twoEachCalls == 7 || twoEachCalls == 66 || twoEachCalls == 67 {
			noEditAllocSink = make([]byte, 64)
		}
	})
	if mallocs != 4 || measuredCalls != 120 {
		t.Fatalf("two-each repeat path: mallocs=%d measuredCalls=%d, want mallocs=4 measuredCalls=120", mallocs, measuredCalls)
	}
	mallocs, measuredCalls = totalNoEditMallocsWindowsCounted(5, 3, 20, func() {
		noEditAllocSink = make([]byte, 64)
	})
	if mallocs != 120 || measuredCalls != 120 {
		t.Fatalf("every-call path: mallocs=%d measuredCalls=%d, want mallocs=120 measuredCalls=120", mallocs, measuredCalls)
	}
}

func TestIncrementalNoEditAllocations(t *testing.T) {
	fixtures := append(issue454SessionFixtures(), issue454SessionFixture{
		name: "python", lang: grammars.PythonLanguage(), source: invariantProbeSource("python"),
	})
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			parser := gts.NewParser(fixture.lang)
			old, err := parser.Parse(fixture.source)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Release()
			allocations, measuredCalls := totalNoEditMallocsCounted(100, func() {
				next, err := parser.ParseIncremental(fixture.source, old)
				if err != nil {
					panic(err)
				}
				next.Release()
			})
			if allocations != 0 {
				t.Fatalf("no-edit reparse allocated %d times across %d measured calls, want 0", allocations, measuredCalls)
			}
		})
	}
}

// TestNoEditReparseNeverAllocates records every allocation of many reparses without an edit
// and names the code that made it. Counting a few hundred calls does not find an assertion to
// an interface type: the Go runtime builds a cache for it at about one call in a thousand, and
// anew for each type of scanner that a program uses.
func TestNoEditReparseNeverAllocates(t *testing.T) {
	noEditAllocMu.Lock()
	defer noEditAllocMu.Unlock()
	defer func(rate int) { runtime.MemProfileRate = rate }(runtime.MemProfileRate)
	for _, name := range []string{"bash", "css", "javascript", "less", "python", "ruby", "scss", "toml", "typescript", "yaml"} {
		runtime.MemProfileRate = 0
		parser := gts.NewParser(grammars.DetectLanguageByName(name).Language())
		source := []byte(grammars.ParseSmokeSample(name))
		old, err := parser.Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20000; i++ {
			next, err := parser.ParseIncremental(source, old)
			if err != nil {
				t.Fatal(err)
			}
			next.Release()
			runtime.MemProfileRate = 1 // from the second call on
		}
		runtime.MemProfileRate = 0
		old.Release()
	}

	runtime.GC()
	runtime.GC() // the profile can be two collections old
	records := make([]runtime.MemProfileRecord, 1000)
	n, ok := runtime.MemProfile(records, true)
	for !ok {
		records = make([]runtime.MemProfileRecord, n+50)
		n, ok = runtime.MemProfile(records, true)
	}
	for i := range records[:n] {
		var stack strings.Builder
		frames := runtime.CallersFrames(records[i].Stack())
		for more := true; more; {
			var frame runtime.Frame
			frame, more = frames.Next()
			fmt.Fprintf(&stack, "\n\t%s:%d", frame.Function, frame.Line)
		}
		if s := stack.String(); records[i].AllocObjects != 0 &&
			strings.Contains(s, t.Name()) && strings.Contains(s, ").ParseIncremental:") {
			t.Errorf("%d allocations at%s", records[i].AllocObjects, s)
		}
	}
}
