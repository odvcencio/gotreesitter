package gotreesitter

import (
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

var parseMemoryBudgetFloorOverride atomic.Int64 // 0=default(512), >0=mb, -1=0

func resetParseEnvConfigCacheForTests() {}

func parseMemoryBudgetEnv() (int, bool) {
	if ov := parseMemoryBudgetFloorOverride.Load(); ov != 0 {
		if ov < 0 {
			return 0, false
		}
		return int(ov), false
	}
	raw := strings.TrimSpace(os.Getenv("GOT_PARSE_MEMORY_BUDGET_MB"))
	if raw == "" {
		return 512, false
	}
	if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
		return n, true
	}
	return 512, false
}

func parseMemoryHardCeilingEnv() (int, bool) {
	raw := strings.TrimSpace(os.Getenv("GOT_PARSE_MEMORY_HARD_CEILING_MB"))
	if raw == "" {
		return 2048, false
	}
	if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
		return n, true
	}
	return 2048, false
}
