package engine

import (
	"math"
	"strconv"
	"testing"
)

func TestSetMemoryBudgetBytesZeroDoesNotAllocateColdState(t *testing.T) {
	p := &Parser{}
	p.SetMemoryBudgetBytes(0)
	if got := p.MemoryBudgetBytes(); got != 0 {
		t.Fatalf("MemoryBudgetBytes() = %d, want 0", got)
	}
}

func TestMemoryLimits(t *testing.T) {
	const mib = int64(1) << 20
	const large = 16 << 20 // 16 MiB of source
	const scaled = large * parseMemoryBudgetBytesPerSourceByte
	for _, tt := range []struct {
		name            string
		budgetEnv       string
		ceilingEnv      string
		configured      int64 // SetMemoryBudgetBytes
		sourceLen       int
		budget, ceiling int64
	}{
		{name: "small source", sourceLen: 10, budget: 512 * mib, ceiling: 2048 * mib},
		{name: "large source", sourceLen: large, budget: scaled, ceiling: 2 * scaled},
		{name: "longest source", sourceLen: math.MaxInt, budget: maxScaledParseMemoryBudget, ceiling: 2 * maxScaledParseMemoryBudget},
		{name: "budget of the parser", configured: 4096 * mib, sourceLen: large, budget: 4096 * mib, ceiling: 8192 * mib},
		{name: "budget of the parser, small source", configured: 4096 * mib, sourceLen: 10, budget: 4096 * mib, ceiling: 8192 * mib},
		{name: "budget off", configured: -1, sourceLen: large, budget: 0, ceiling: 2048 * mib},
		{name: "fixed by the environment", budgetEnv: "64", ceilingEnv: "100", sourceLen: large, budget: 64 * mib, ceiling: 100 * mib},
		{name: "parser before environment", budgetEnv: "64", ceilingEnv: "100", configured: 4096 * mib, sourceLen: large, budget: 4096 * mib, ceiling: 100 * mib},
		{name: "budget fixed, ceiling not", budgetEnv: "4096", sourceLen: 10, budget: 4096 * mib, ceiling: 8192 * mib},
		{name: "both off", budgetEnv: "0", ceilingEnv: "0", sourceLen: large, budget: 0, ceiling: 0},
		{name: "not a number", budgetEnv: "much", ceilingEnv: "-1", sourceLen: 10, budget: 512 * mib, ceiling: 2048 * mib},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.sourceLen == math.MaxInt && strconv.IntSize == 32 {
				t.Skip("no 32-bit length reaches the largest budget")
			}
			t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", tt.budgetEnv)
			t.Setenv("GOT_PARSE_MEMORY_HARD_CEILING_MB", tt.ceilingEnv)
			p := &Parser{}
			p.SetMemoryBudgetBytes(tt.configured)
			if budget, ceiling := p.memoryLimits(tt.sourceLen); budget != tt.budget || ceiling != tt.ceiling {
				t.Errorf("budget %d and ceiling %d, want %d and %d", budget, ceiling, tt.budget, tt.ceiling)
			}
		})
	}
}
