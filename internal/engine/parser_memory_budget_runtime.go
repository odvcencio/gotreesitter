package engine

import (
	"runtime/metrics"
	"sync"
)

const (
	parseMemoryBudgetBytesPerSourceByte = 512
	maxScaledParseMemoryBudget          = int64(1) << 60

	// parseMemoryHardCeilingBudgetMultiple sets the out-of-memory backstop
	// relative to the per-parse budget. Heap growth includes garbage that the
	// collector has not freed yet, so the backstop stays well above the budget.
	parseMemoryHardCeilingBudgetMultiple = 2
)

// memoryLimits returns the memory budget and the hard ceiling of a parse in
// bytes. Zero means no limit.
//
// The default budget grows with the source, and the default ceiling grows with
// the budget, so that a large source does not meet the ceiling first. The
// variables GOT_PARSE_MEMORY_BUDGET_MB and GOT_PARSE_MEMORY_HARD_CEILING_MB set
// fixed values, and SetMemoryBudgetBytes takes precedence over the first one.
// Each variable is read at most once: os.Getenv takes a lock that all parses of
// the process share.
func (p *Parser) memoryLimits(sourceLen int) (budget, ceiling int64) {
	budget = p.MemoryBudgetBytes()
	if budget == 0 {
		mb, fixed := parseMemoryBudgetEnv()
		budget = int64(mb) << 20
		if budget > 0 && !fixed {
			sourceBytes := min(int64(sourceLen), maxScaledParseMemoryBudget/parseMemoryBudgetBytesPerSourceByte)
			budget = max(budget, sourceBytes*parseMemoryBudgetBytesPerSourceByte)
		}
	}
	budget = max(budget, 0)
	mb, fixed := parseMemoryHardCeilingEnv()
	ceiling = max(int64(mb)<<20, 0)
	if ceiling > 0 && !fixed {
		ceiling = max(ceiling, parseMemoryHardCeilingBudgetMultiple*min(budget, maxScaledParseMemoryBudget))
	}
	return budget, ceiling
}

const (
	// heapWatch looks at the heap once in this many polls plus one. A small
	// budget asks for closer looks.
	parseRuntimeMemoryPollMask      = 255
	parseRuntimeMemoryTightPollMask = 15
	parseRuntimeMemoryTightBudget   = 64 << 20

	// parseRuntimeMemoryVolumePollThresholdBytes makes the next look due as soon
	// as the parse has allocated this much since the last one. A parse that
	// allocates gigabytes between a few polls would otherwise pass the ceiling
	// many times over before the count of polls asks for a look.
	parseRuntimeMemoryVolumePollThresholdBytes = 64 << 20

	// parseRuntimeMemoryMinSourceBytes is the shortest source with a heapWatch.
	// A shorter one is too small to grow to gigabytes, and a watch has a price: a
	// look takes time, and what it sees depends on the rest of the process. A
	// version without this floor made small Go parses 3.6 to 9 times slower and
	// cut the tree of the same 500-byte file at seven different places while
	// other goroutines allocated (#641).
	parseRuntimeMemoryMinSourceBytes = 64 * 1024
)

func runtimeMemoryPollMask(budgetBytes int64) uint64 {
	if budgetBytes <= parseRuntimeMemoryTightBudget {
		return parseRuntimeMemoryTightPollMask
	}
	return parseRuntimeMemoryPollMask
}

// heapWatch is the out-of-memory backstop of a parse that can allocate memory
// the core does not count, for example in an external scanner. It compares the
// growth of the process heap with the hard ceiling. The zero value does not
// watch: a parse whose memory the core counts in full compares that count with
// the ceiling.
//
// Only the hard ceiling may stop a parse because of the state of the process,
// never the budget (issue #454). The heap in use shrinks whenever the collector
// runs, and the memory taken from the operating system grows with the
// allocations of all goroutines. A limit on either cuts the same source at a
// different token in every run: five parses of one C# file of 137 KiB returned
// five trees, each cut short and without an error. The budget is compared with
// the memory that the core counts, which is deterministic. The ceiling is the
// last resort for a parse that has gone wrong already.
type heapWatch struct {
	ceiling int64  // the growth that stops the parse
	mask    uint64 // see parseRuntimeMemoryPollMask
	heap    uint64 // bytes in use when the parse started
	sys     uint64 // bytes taken from the operating system when the parse started
	polls   uint64
	counted uint64 // what the core had counted at the last look
}

// startHeapWatch returns the watch of a parse that starts now.
func startHeapWatch(l ccoreLimits, sourceLen int) heapWatch {
	if l.ceiling <= 0 || sourceLen < parseRuntimeMemoryMinSourceBytes {
		return heapWatch{}
	}
	w := heapWatch{ceiling: l.ceiling, mask: runtimeMemoryPollMask(l.budget)}
	w.heap, w.sys = ccoreReadRuntimeHeapAndSys()
	return w
}

// due reports whether this poll should look at the heap; counted is the memory
// that the core has counted so far.
func (w *heapWatch) due(counted uint64) bool {
	w.polls++
	if w.polls&w.mask != 0 && counted < w.counted+parseRuntimeMemoryVolumePollThresholdBytes {
		return false
	}
	w.counted = counted
	return true
}

// growth looks at the heap: how much more is in use, and how much more the
// process has taken from the operating system, than when the parse started.
func (w *heapWatch) growth() (heap, sys uint64) {
	heap, sys = ccoreReadRuntimeHeapAndSys()
	return heap - min(heap, w.heap), sys - min(sys, w.sys)
}

var ccoreMetricSamplesPool = sync.Pool{
	New: func() any {
		return &[2]metrics.Sample{
			{Name: "/memory/classes/heap/objects:bytes"},
			{Name: "/memory/classes/total:bytes"},
		}
	},
}

// ccoreReadRuntimeHeapAndSys reads live Go heap object bytes and mapped runtime
// bytes via runtime/metrics (the same counters as MemStats.HeapAlloc and
// MemStats.Sys) without runtime.ReadMemStats's stop-the-world pause.
func ccoreReadRuntimeHeapAndSys() (heapAlloc, sys uint64) {
	samples := ccoreMetricSamplesPool.Get().(*[2]metrics.Sample)
	metrics.Read(samples[:])
	if samples[0].Value.Kind() == metrics.KindUint64 {
		heapAlloc = samples[0].Value.Uint64()
	}
	if samples[1].Value.Kind() == metrics.KindUint64 {
		sys = samples[1].Value.Uint64()
	}
	ccoreMetricSamplesPool.Put(samples)
	return heapAlloc, sys
}

// The values of ParseRuntime.MemoryBudgetStopSource.
const (
	parseMemoryBudgetStopSourceArena       = "arena"        // the budget
	parseMemoryBudgetStopSourceHardCeiling = "hard_ceiling" // the hard ceiling
)

// memoryStop tells which memory limit stopped a parse, and what the hard
// ceiling was compared with.
type memoryStop struct {
	source                string
	heapGrowth, sysGrowth uint64
}

// noteMemoryStop keeps the first memory limit that stopped the running parse.
func (p *Parser) noteMemoryStop(s memoryStop) ParseStopReason {
	if p.memoryStop.source == "" {
		p.memoryStop = s
	}
	return ParseStopMemoryBudget
}
