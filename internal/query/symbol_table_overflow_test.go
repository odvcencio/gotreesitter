package query

import (
	"math"
	"testing"
)

func TestSymbolTableRejectsMaxUint16Sentinel(t *testing.T) {
	st := newSymbolTable()
	st.names = make([]string, math.MaxUint16)
	id := st.insertName("overflow")
	if !st.overflow || id != math.MaxUint16 {
		t.Fatalf("insertName at MaxUint16: id=%d overflow=%v, want (%d, true)", id, st.overflow, math.MaxUint16)
	}
	if got := len(st.names); got != math.MaxUint16 {
		t.Fatalf("len(names) = %d, want %d", got, math.MaxUint16)
	}
}

func TestIsPatternGuaranteedAtStepNoMatchOn32Bit(t *testing.T) {
	q := &Query{
		steps:       []queryStep{{rootPatternGuaranteed: true}},
		stepOffsets: []stepOffset{{stepIndex: 0, byteOffset: 10}},
	}
	if q.IsPatternGuaranteedAtStep(5) {
		t.Fatal("expected false when no stepOffset <= byteOffset")
	}
}
