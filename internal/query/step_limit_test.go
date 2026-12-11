package query

import (
	"strings"
	"testing"
	"unsafe"
)

// TestQueryStructWidthsMatchC pins the stored index widths to pinned C's:
// QueryStep.alternative_index, PatternEntry.step_index/pattern_index,
// QueryState.step_index/pattern_index and StepOffset.step_index are all
// uint16_t in C/query.c, so the Go structs keep C's sizes and C's wrap
// above 65535 steps. Locals that C declares uint32_t (pattern_index,
// start_step_index, copy_idx in the loop-back fixup) stay 32-bit.
func TestQueryStructWidthsMatchC(t *testing.T) {
	if got := unsafe.Sizeof(queryStep{}); got != 32 {
		t.Fatalf("sizeof(queryStep) = %d, want 32 (C QueryStep)", got)
	}
	if got := unsafe.Sizeof(patternEntry{}); got != 6 {
		t.Fatalf("sizeof(patternEntry) = %d, want 6 (C PatternEntry)", got)
	}
	if got := unsafe.Sizeof(queryState{}); got != 28 {
		t.Fatalf("sizeof(queryState) = %d, want 28 (C QueryState)", got)
	}
}

// TestStepLimitBeyondUint16 covers queries whose total step count exceeds
// 65535 (33000 two-step patterns = 66000 steps). Like C, the stored
// step indexes wrap modulo 65536: a late PatternEntry.step_index points
// at an early step. The steps themselves are not truncated, and capture
// attachment during lowering/compile still addresses the true step
// (C's capture loop uses a uint32_t step_index), so every root step
// carries exactly its own one capture.
func TestStepLimitBeyondUint16(t *testing.T) {
	lang := minimalTestLanguage() // symbol 1 is "number", symbol 6 is "document"
	const patterns = 33000
	lastPattern := patterns - 1
	lastStepIndex := uint16(2 * lastPattern) // wraps modulo 65536, as C's uint16_t does

	lowerPats := make([]LowerPattern, patterns)
	for i := range lowerPats {
		lowerPats[i] = LowerPattern{Steps: []LowerStep{{
			Symbol:     1,
			IsNamed:    true,
			Depth:      0,
			CaptureIDs: []uint16{0},
		}}}
	}
	q := BuildFromAST(lang, []string{"a"}, lowerPats)
	if len(q.steps) != 2*patterns {
		t.Fatalf("lowered steps = %d, want %d", len(q.steps), 2*patterns)
	}
	for i := 0; i < patterns; i++ {
		step := &q.steps[2*i]
		if step.captureIDs[0] != 0 || step.captureIDs[1] != NoStep || step.captureIDs[2] != NoStep {
			t.Fatalf("pattern %d root step captures = %v, want exactly one capture 0", i, step.captureIDs)
		}
		if step.alternativeIndex != NoStep {
			t.Fatalf("pattern %d root step alternativeIndex = %d, want NoStep", i, step.alternativeIndex)
		}
	}
	// C wraps PatternEntry.step_index (uint16_t) modulo 65536.
	byPattern := make(map[uint16]patternEntry, len(q.patternMap))
	for _, e := range q.patternMap {
		byPattern[e.patternIndex] = e
	}
	for _, tc := range []struct {
		pattern int
		step    uint16
	}{
		{0, 0},
		{32767, 65534},
		{32768, 0}, // 65536 wraps to 0
		{lastPattern, lastStepIndex},
	} {
		e, ok := byPattern[uint16(tc.pattern)]
		if !ok {
			t.Fatalf("no patternMap entry for pattern %d", tc.pattern)
		}
		if e.stepIndex != tc.step {
			t.Fatalf("pattern %d patternMap stepIndex = %d, want %d (uint16 wrap)", tc.pattern, e.stepIndex, tc.step)
		}
	}

	numberNode := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
	root := &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: 1, children: []*synthNode{numberNode}}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	for want := 0; want < patterns; want++ {
		m, ok := cur.NextMatch()
		if !ok {
			t.Fatalf("match %d missing", want)
		}
		if m.PatternIndex != uint16(want) {
			t.Fatalf("match %d patternIndex = %d", want, m.PatternIndex)
		}
		if len(m.Captures) != 1 || m.Captures[0].Node != numberNode || m.Captures[0].Index != 0 {
			t.Fatalf("match %d captures = %+v, want one capture 0 on the number node", want, m.Captures)
		}
	}
	if _, ok := cur.NextMatch(); ok {
		t.Fatalf("extra match beyond %d patterns", patterns)
	}
	cq, cerr := Compile(lang, strings.Repeat("(number) @a\n", patterns))
	if cerr != nil {
		t.Fatalf("Compile: %v", cerr)
	}
	if len(cq.steps) != 2*patterns {
		t.Fatalf("compiled steps = %d, want %d", len(cq.steps), 2*patterns)
	}
	cByPattern := make(map[uint16]patternEntry, len(cq.patternMap))
	for _, e := range cq.patternMap {
		cByPattern[e.patternIndex] = e
	}
	if e, ok := cByPattern[patterns-1]; !ok || e.stepIndex != lastStepIndex {
		t.Fatalf("compiled last patternMap entry = %+v ok=%v, want stepIndex %d (uint16 wrap)", e, ok, lastStepIndex)
	}
	if got := cq.stepOffsets[len(cq.stepOffsets)-1].stepIndex; got != lastStepIndex {
		t.Fatalf("compiled last stepOffset stepIndex = %d, want %d (uint16 wrap)", got, lastStepIndex)
	}
	// Compiled capture attachment also addresses the true step: every
	// root step has exactly capture 0, with no early-step duplicates.
	for i := 0; i < patterns; i++ {
		step := &cq.steps[2*i]
		if step.captureIDs[0] != 0 || step.captureIDs[1] != NoStep || step.captureIDs[2] != NoStep {
			t.Fatalf("compiled pattern %d root step captures = %v, want exactly one capture 0", i, step.captureIDs)
		}
	}
}
