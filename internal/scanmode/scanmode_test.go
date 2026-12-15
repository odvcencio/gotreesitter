package scanmode

import (
	"reflect"
	"sync"
	"testing"
)

type probeFakeLexer struct{}

func (probeFakeLexer) Lookahead() rune { return 'x' }

func TestRegisterScannerNilPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("RegisterScanner(nil, ...) did not panic")
		}
	}()
	RegisterScanner(nil, nil, func(any) (any, []byte, bool) {
		return nil, nil, true
	})
}

func TestLookupNilConsistentWithBindNil(t *testing.T) {
	reg, ok := Lookup(nil)
	if ok {
		t.Fatal("Lookup(nil) ok = true, want false")
	}
	if !reflect.DeepEqual(reg, Registered{}) {
		t.Fatalf("Lookup(nil) = %#v, want Registered{}", reg)
	}

	bindReg, bindOK := Bind(nil)
	if bindOK {
		t.Fatal("Bind(nil) ok = true, want false")
	}
	if !reflect.DeepEqual(bindReg, Registered{}) {
		t.Fatalf("Bind(nil) = %#v, want Registered{}", bindReg)
	}
	if ok != bindOK || !reflect.DeepEqual(reg, bindReg) {
		t.Fatalf("Lookup(nil) = (%#v, %v), Bind(nil) = (%#v, %v); want consistent",
			reg, ok, bindReg, bindOK)
	}
}

func TestSetProbesDispatchAndClear(t *testing.T) {
	t.Cleanup(func() { SetProbes(nil, nil, nil) })

	lexer := probeFakeLexer{}
	SetProbes(
		func(any) bool { return true },
		func(any) int32 { return 42 },
		func(any) bool { return true },
	)
	if !AtEOF(lexer) {
		t.Fatal("AtEOF with installed probe = false, want true")
	}
	if got := CLookahead(lexer); got != 42 {
		t.Fatalf("CLookahead with installed probe = %d, want 42", got)
	}
	if !AtRangeStart(lexer) {
		t.Fatal("AtRangeStart with installed probe = false, want true")
	}

	SetProbes(nil, nil, nil)
	if AtEOF(lexer) {
		t.Fatal("AtEOF after clearing probes = true, want fallback false for non-EOF lookahead 'x'")
	}
	if got, want := CLookahead(lexer), int32('x'); got != want {
		t.Fatalf("CLookahead after clearing probes = %d, want fallback %d", got, want)
	}
	if AtRangeStart(lexer) {
		t.Fatal("AtRangeStart after clearing probes = true, want fallback false")
	}
}

func TestConcurrentSetProbesAndProbeReads(t *testing.T) {
	t.Cleanup(func() { SetProbes(nil, nil, nil) })

	lexer := probeFakeLexer{}
	eofProbe := func(any) bool { return true }
	lookaheadProbe := func(any) int32 { return 42 }
	rangeStartProbe := func(any) bool { return true }

	const iterations = 200

	var wg sync.WaitGroup

	// Writers toggle between installed probes and cleared probes.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				SetProbes(eofProbe, lookaheadProbe, rangeStartProbe)
				SetProbes(nil, nil, nil)
			}
		}()
	}

	// Readers exercise the probe loads concurrently with the writers.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_ = AtEOF(lexer)
				_ = CLookahead(lexer)
				_ = AtRangeStart(lexer)
			}
		}()
	}

	wg.Wait()
}
