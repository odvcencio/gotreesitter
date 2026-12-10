package main

import (
	"strings"
	"testing"
)

func TestExtractParseTable_UnknownStateRecordsGap(t *testing.T) {
	source := `
static const uint16_t ts_parse_table[2][6] = {
  [0] = {
    [1] = 3,
  },
  [mystery_state] = {
    [1] = 9,
    [3] = 8,
  },
  [1] = {
    [0] = 1,
  },
};
`
	g := miniGrammar()
	g.LargeStateCount = 2
	g.SymbolCount = 6
	if err := extractParseTable(source, g); err != nil {
		t.Fatal(err)
	}
	if len(g.ParseTable) != 2 {
		t.Fatalf("len(ParseTable) = %d, want 2 (ParseTable=%v)", len(g.ParseTable), g.ParseTable)
	}
	// Row 0 must keep its own value (3), not the unknown state's (9).
	if g.ParseTable[0][1] != 3 {
		t.Errorf("ParseTable[0][1] = %d, want 3 (row 0 unchanged by the unresolved state)", g.ParseTable[0][1])
	}
	if g.ParseTable[0][3] != 0 {
		t.Errorf("ParseTable[0][3] = %d, want 0 (unknown state's row must not be written into row 0)", g.ParseTable[0][3])
	}
	if g.ParseTable[1][0] != 1 {
		t.Errorf("ParseTable[1][0] = %d, want 1", g.ParseTable[1][0])
	}
	found := false
	for _, gap := range g.readerGaps {
		if strings.Contains(gap, "mystery_state") {
			found = true
		}
	}
	if !found {
		t.Fatalf("readerGaps = %v, want a gap naming mystery_state", g.readerGaps)
	}
}
