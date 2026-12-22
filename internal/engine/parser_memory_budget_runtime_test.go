package engine

import (
	"runtime"
	"testing"
)

// noGrowth as the start value of a heapWatch: the process cannot have more.
const noGrowth = ^uint64(0)

// TestOnlyHeapAboveTheCeilingStopsParse pins the rule of issue #454: the state
// of the process stops a parse only at the hard ceiling. HeapAlloc and Sys
// depend on the garbage collector and on all other goroutines, so a stop at the
// budget would make the tree depend on them too. A C# corpus of 137 KiB once
// stopped because the process had taken 512 MiB from the operating system, and
// returned a different tree in every run.
func TestOnlyHeapAboveTheCeilingStopsParse(t *testing.T) {
	for _, tt := range []struct {
		name   string
		watch  heapWatch
		limits ccoreLimits
		want   ParseStopReason
	}{
		{"heap above the budget", heapWatch{ceiling: 1 << 60}, ccoreLimits{budget: 1, ceiling: 1 << 60}, ParseStopNone},
		{"system memory above the ceiling", heapWatch{ceiling: 1, heap: noGrowth}, ccoreLimits{budget: 1, ceiling: 1}, ParseStopNone},
		{"heap above the ceiling", heapWatch{ceiling: 1}, ccoreLimits{ceiling: 1}, ParseStopMemoryBudget},
		{"heap above the ceiling, below the budget", heapWatch{ceiling: 1}, ccoreLimits{budget: 1 << 30, ceiling: 1}, ParseStopMemoryBudget},
	} {
		for _, now := range []bool{false, true} { // mask 0: every poll looks
			parser := &Parser{heap: tt.watch}
			if got := parser.ccorePoll(tt.limits, 0, now); got != tt.want {
				t.Errorf("%s: ccorePoll(now %v) = %q, want %q", tt.name, now, got, tt.want)
			}
			stop := memoryStop{}
			if tt.want != ParseStopNone {
				stop = parser.memoryStop
				if stop.source != parseMemoryBudgetStopSourceHardCeiling || stop.heapGrowth == 0 || stop.sysGrowth == 0 {
					t.Errorf("%s: recorded %+v, want the hard ceiling and the growth", tt.name, stop)
				}
			}
			if parser.memoryStop != stop {
				t.Errorf("%s: recorded %+v, want nothing", tt.name, parser.memoryStop)
			}
		}
	}
}

func TestRuntimeMemoryPollMaskKeepsTightBudgetsResponsive(t *testing.T) {
	for _, tt := range []struct {
		name   string
		budget int64
		want   uint64
	}{
		{name: "tight", budget: parseRuntimeMemoryTightBudget - 1, want: parseRuntimeMemoryTightPollMask},
		{name: "tight-boundary", budget: parseRuntimeMemoryTightBudget, want: parseRuntimeMemoryTightPollMask},
		{name: "default-sized", budget: parseRuntimeMemoryTightBudget + 1, want: parseRuntimeMemoryPollMask},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := runtimeMemoryPollMask(tt.budget); got != tt.want {
				t.Fatalf("runtimeMemoryPollMask(%d) = %d, want %d", tt.budget, got, tt.want)
			}
			if tt.want&(tt.want+1) != 0 {
				t.Fatalf("poll mask %d is not a power-of-two interval minus one", tt.want)
			}
		})
	}
}

func TestFirstMemoryStopIsKept(t *testing.T) {
	parser := &Parser{}
	first := memoryStop{source: parseMemoryBudgetStopSourceArena}
	for _, stop := range []memoryStop{first, {parseMemoryBudgetStopSourceHardCeiling, 123, 456}} {
		if got := parser.noteMemoryStop(stop); got != ParseStopMemoryBudget {
			t.Fatalf("noteMemoryStop = %q, want %q", got, ParseStopMemoryBudget)
		}
	}
	if parser.memoryStop != first {
		t.Fatalf("memory stop = %+v, want the first one, %+v", parser.memoryStop, first)
	}
}

func TestHeapWatchNeedsLargeSourceAndCeiling(t *testing.T) {
	limits := ccoreLimits{budget: 1, ceiling: 2}
	if w := startHeapWatch(limits, parseRuntimeMemoryMinSourceBytes-1); w != (heapWatch{}) {
		t.Errorf("small source: watch %+v, want none", w)
	}
	if w := startHeapWatch(ccoreLimits{budget: 1}, parseRuntimeMemoryMinSourceBytes); w != (heapWatch{}) {
		t.Errorf("no ceiling: watch %+v, want none", w)
	}
	w := startHeapWatch(limits, parseRuntimeMemoryMinSourceBytes)
	if w.ceiling != 2 || w.mask != parseRuntimeMemoryTightPollMask || w.heap == 0 || w.sys == 0 {
		t.Errorf("large source: watch %+v, want ceiling 2, the tight mask and the state of the heap", w)
	}
}

// TestLargeAllocationMakesALookDue: with the loose mask 255 of 256 polls do not
// look at the heap. A parse that allocates much between two polls gets its look
// anyway.
func TestLargeAllocationMakesALookDue(t *testing.T) {
	const counted = 1000
	w := heapWatch{mask: parseRuntimeMemoryPollMask, counted: counted}
	if w.due(counted + parseRuntimeMemoryVolumePollThresholdBytes - 1) {
		t.Fatal("a look is due below the threshold")
	}
	if !w.due(counted + parseRuntimeMemoryVolumePollThresholdBytes) {
		t.Fatal("no look is due at the threshold")
	}
	if w.due(counted + parseRuntimeMemoryVolumePollThresholdBytes) {
		t.Fatal("a look is due again although nothing was allocated since the last one")
	}
	looks := 0
	for range 4 * (parseRuntimeMemoryPollMask + 1) {
		if w.due(0) {
			looks++
		}
	}
	if looks != 4 {
		t.Fatalf("%d looks in %d polls, want 4", looks, 4*(parseRuntimeMemoryPollMask+1))
	}
}

// TestParseMemoryHardCeilingDefaultClearsPopplerMargin: the default ceiling
// stays well above the heap growth of a large parse that must finish, the
// Poppler JavaScript witness (about 1.67 GiB). Whoever changes this test must
// run the Poppler Docker lane again before the merge.
func TestParseMemoryHardCeilingDefaultClearsPopplerMargin(t *testing.T) {
	const popplerWitnessGrowthBytes = int64(1793147207) // 1.67 GiB, rounded down
	const minMargin = 256 << 20
	_, ceiling := (&Parser{}).memoryLimits(10)
	if margin := ceiling - popplerWitnessGrowthBytes; margin < minMargin {
		t.Fatalf("the default hard ceiling of %d bytes is %d above the Poppler witness, want at least %d", ceiling, margin, minMargin)
	}
}

// TestParseMemoryHardCeilingEnvOverride confirms GOT_PARSE_MEMORY_HARD_CEILING_MB
// is honored, including the documented 0=off escape hatch.
func TestParseMemoryHardCeilingEnvOverride(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  int64
	}{{"5", 5 << 20}, {"0", 0}} {
		t.Setenv("GOT_PARSE_MEMORY_HARD_CEILING_MB", tt.value)
		if _, got := (&Parser{}).memoryLimits(10); got != tt.want {
			t.Errorf("GOT_PARSE_MEMORY_HARD_CEILING_MB=%s: ceiling %d, want %d", tt.value, got, tt.want)
		}
	}
}

func TestCcoreRuntimeHeapBackstopMetricsAndPureDFACeiling(t *testing.T) {
	// Verify runtime/metrics sampling allocates nothing and tracks MemStats.
	if allocs := testing.AllocsPerRun(50, func() {
		_, _ = ccoreReadRuntimeHeapAndSys()
	}); allocs != 0 {
		t.Fatalf("ccoreReadRuntimeHeapAndSys allocated %.1f objects, want 0", allocs)
	}
	heapAlloc, sys := ccoreReadRuntimeHeapAndSys()
	if heapAlloc == 0 || sys == 0 {
		t.Fatalf("ccoreReadRuntimeHeapAndSys = (%d, %d), want non-zero", heapAlloc, sys)
	}
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	if ratio := float64(sys) / float64(stats.Sys); ratio < 0.5 || ratio > 2 {
		t.Fatalf("ccoreReadRuntimeHeapAndSys read %d bytes from the system, MemStats.Sys %d", sys, stats.Sys)
	}

	// Without a watch the count of the core is compared with the ceiling.
	p := &Parser{}
	lim := ccoreLimits{budget: 0, ceiling: 1024}
	if got := p.ccorePoll(lim, 1023, true); got != ParseStopNone {
		t.Fatalf("ccorePoll below ceiling = %q, want %q", got, ParseStopNone)
	}
	if got := p.ccorePoll(lim, 1024, false); got != ParseStopMemoryBudget {
		t.Fatalf("ccorePoll at ceiling = %q, want %q", got, ParseStopMemoryBudget)
	}
	if want := (memoryStop{source: parseMemoryBudgetStopSourceHardCeiling, heapGrowth: 1024}); p.memoryStop != want {
		t.Fatalf("recorded %+v, want %+v", p.memoryStop, want)
	}
}
