package ccore

import (
	"testing"
	"unsafe"
)

func TestLexStateCompactSize(t *testing.T) {
	if got := unsafe.Sizeof(lexState{}); got != 24 {
		t.Fatalf("unsafe.Sizeof(lexState{}) = %d, want 24", got)
	}
}

func TestBuildLexAscii16ParityAndFallback(t *testing.T) {
	tb := linTables(t)
	a32 := BuildLexAscii(tb.LexStates)
	a16 := BuildLexAscii16(tb.LexStates)
	if len(a16) != len(a32) {
		t.Fatalf("len(a16)=%d != len(a32)=%d", len(a16), len(a32))
	}
	for s := range a32 {
		for c := 0; c < 128; c++ {
			v32 := a32[s][c]
			v16 := a16[s][c]
			if v32 == LexAsciiNoMatch {
				if v16 != lexAscii16NoMatch {
					t.Fatalf("state %d char %d: a16=%#x, want no-match", s, c, uint16(v16))
				}
				continue
			}
			wantNext := v32 &^ LexAsciiSkipBit
			wantSkip := v32&LexAsciiSkipBit != 0
			gotNext := int32(uint16(v16) & 0x7fff)
			gotSkip := v16 < 0
			if gotNext != wantNext || gotSkip != wantSkip {
				t.Fatalf("state %d char %d: a16=(next=%d, skip=%v), want (%d, %v)", s, c, gotNext, gotSkip, wantNext, wantSkip)
			}
		}
	}

	// Out-of-range target state must fail closed to nil (int32 fallback).
	overflow := []LexDFAState{{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: lexAscii16MaxStates}}}}
	if got := BuildLexAscii16(overflow); got != nil {
		t.Fatalf("BuildLexAscii16 accepted target %d, want nil", lexAscii16MaxStates)
	}
	negTarget := []LexDFAState{{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: -1}}}}
	if got := BuildLexAscii16(negTarget); got != nil {
		t.Fatalf("BuildLexAscii16 accepted negative target, want nil")
	}
}

func TestScanDFA16EdgeCases(t *testing.T) {
	// Exercises empty input, no trailing newline, BOM, SKIP keeping accept, and invalid UTF-8.
	states := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{
			{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
			{Lo: 'a', Hi: 'z', Next: 1},
			{Lo: 1, Hi: 0x10FFFF, Next: 2},
		}},
		{AcceptToken: 5, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'z', Next: 1}}},
		{AcceptToken: 6, Default: -1, EOF: -1},
	}
	a32 := BuildLexAscii(states)
	a16 := BuildLexAscii16(states)
	flat, trans := flattenLexStates(states)

	inputs := []string{"", "abc", "   hello", "\xef\xbb\xbfabc", "\xff", "a\nb"}
	for _, in := range inputs {
		var t32, t16 Token
		var f32, f16 [2]Length
		ok32 := scanDFA(states, a32, []byte(in), 0, 0, 0, 0, &t32, &f32)
		ok16 := scanDFA16(flat, trans, a16, []byte(in), 0, 0, 0, 0, &t16, &f16)
		if ok16 != ok32 || t16 != t32 || f16 != f32 {
			t.Fatalf("input %q: scanDFA16=(%v, %+v, %+v) != scanDFA=(%v, %+v, %+v)", in, ok16, t16, f16, ok32, t32, f32)
		}
	}
}

func TestTablesPrepareParity(t *testing.T) {
	unflat := linTables(t)
	flat := linTables(t)
	flat.Prepare()
	if len(flat.rowTable) == 0 {
		t.Fatalf("Prepare did not build rowTable")
	}
	if len(flat.LexAscii16) != len(flat.LexStates) || flat.LexAscii != nil {
		t.Fatalf("Prepare did not switch to LexAscii16: len16=%d len32=%d", len(flat.LexAscii16), len(flat.LexAscii))
	}
	for s := uint32(0); s < unflat.StateCount; s++ {
		for sym := Symbol(0); int(sym) < len(unflat.Meta)+2; sym++ {
			if got, want := flat.ActionIndex(s, sym), unflat.ActionIndex(s, sym); got != want {
				t.Fatalf("ActionIndex(%d, %d) = %d, want %d", s, sym, got, want)
			}
			if got, want := flat.Goto(s, sym), unflat.Goto(s, sym); got != want {
				t.Fatalf("Goto(%d, %d) = %d, want %d", s, sym, got, want)
			}
		}
	}
}
