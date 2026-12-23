package ccore

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// randomLexList returns a list with one range in each transition, of the kinds
// that grammars have and with a few that no generator writes.
func randomLexList(r *rand.Rand, states int) []LexTrans {
	var ts []LexTrans
	add := func(lo, hi rune, next, skipOneIn int) {
		ts = append(ts, LexTrans{Lo: lo, Hi: hi, Next: next, Skip: r.IntN(skipOneIn) == 0})
	}
	switch r.IntN(5) {
	case 0: // the letters of an identifier, with ranges of other targets between them
		at := rune(r.IntN(120))
		for n := r.IntN(60); n > 0; n-- {
			lo := at + rune(r.IntN(3)) // often no gap
			at = lo + rune(r.IntN(2)*r.IntN(200)) + 1
			next := 1 % states
			if r.IntN(8) == 0 {
				next = r.IntN(states)
			}
			add(lo, at-1, next, 40)
		}
	case 1: // the pairs of an ADVANCE_MAP, then ranges
		for n := r.IntN(16); n > 0; n-- {
			lo := rune(r.IntN(2) * r.IntN(128))
			add(lo, lo+rune(r.IntN(2)), r.IntN(min(states, 4)), 30)
		}
		for n := r.IntN(4); n > 0; n-- {
			lo := rune(r.IntN(300))
			add(lo, lo+rune(r.IntN(300)), r.IntN(states), 8)
		}
	case 2: // everything but a few characters
		at, next := rune(r.IntN(2)), r.IntN(states)
		switch r.IntN(4) {
		case 0:
			add(-1, -1, r.IntN(states), 4)
		case 1:
			add(0, 0, next, 40)
			at = 1
		case 2: // a map with a character 0, which C reads at the end of input
			add(0, 0, r.IntN(states), 40)
			for ch := 'a'; ch < 'a'+2*ccNulMapRanges; ch += 2 {
				add(ch, ch, next, 200)
			}
			at = 1
		}
		for n := r.IntN(6); n > 0; n-- {
			stop := at + 1 + rune(r.IntN(60))
			add(at, stop-1, next, 40)
			if r.IntN(2) == 0 {
				add(stop, stop, r.IntN(states), 10)
			}
			at = stop + 1
		}
		add(at, 0x10FFFF, next, 40)
	case 3: // empty and overlapping ranges, and characters outside Unicode
		for n := r.IntN(10); n > 0; n-- {
			lo := rune(r.IntN(400) - 100)
			add(lo, lo+rune(r.IntN(300)-60), r.IntN(states+1)-1, 4)
		}
	}
	return ts
}

func plainLexList(ts []LexTrans) []LexTrans {
	var plain []LexTrans
	for i := range ts {
		for _, r := range ts[i].Ranges() {
			plain = append(plain, LexTrans{Lo: r.Lo, Hi: r.Hi, Next: ts[i].Next, Skip: ts[i].Skip})
		}
	}
	return plain
}

// lexListBorders returns the characters at which a list can change its answer.
func lexListBorders(ts []LexTrans) []rune {
	chars := []rune{-1, 0, 1, '\n', 0x7f, 0x80, 0x2028, 0xFFFD, 0x10FFFF}
	for i := range ts {
		chars = append(chars, ts[i].Lo-1, ts[i].Lo, ts[i].Hi, ts[i].Hi+1)
	}
	return chars
}

// nulNextOfRanges is the rule of ccNulNext on a list with one range in each
// transition, as its comment states it.
func nulNextOfRanges(ts []LexTrans) int32 {
	run := 0
	for run < len(ts) && !ts[run].Skip && ts[run].Hi-ts[run].Lo <= 1 && ts[run].Hi <= 0xFFFF {
		run++
	}
	if run < len(ts) && !ts[run].Skip {
		for lo := ts[run].Lo; run > 0 && ts[run-1].Next == ts[run].Next && ts[run-1].Hi+1 < lo; {
			next := ts[run].Next
			run--
			lo = ts[run].Lo
			if ts[run].Next != next {
				break
			}
		}
	}
	if run >= ccNulMapRanges {
		for _, t := range ts[:run] {
			if t.Lo == 0 {
				return int32(t.Next)
			}
		}
	}
	return -1
}

// invalidNextOfRanges is the rule of ccInvalidNext on a list with one range in
// each transition: the first target with a range that starts at 1, if its
// ranges hold all but a few characters. A range [0,0] does not count, and a
// target with a wider range from 0 cannot be the answer.
func invalidNextOfRanges(ts []LexTrans) (int32, bool) {
	for _, first := range ts {
		if first.Lo != 1 {
			continue
		}
		covered := int64(0)
		for _, t := range ts {
			switch {
			case t.Next != first.Next || t.Lo == 0 && t.Hi == 0:
			case t.Lo == 0:
				covered -= 1 << 40
			default:
				covered += int64(t.Hi) - int64(t.Lo) + 1
			}
		}
		if covered >= ccInvalidCover {
			// The skip flag is the one of the target's first range from 1.
			for _, t := range ts {
				if t.Lo == 1 && t.Next == first.Next {
					return int32(t.Next), t.Skip
				}
			}
		}
	}
	return -1, false
}

func TestFoldKeepsTheRangesInOrder(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var f LexFolder
	joined := 0
	for round := 0; round < 20000; round++ {
		plain := randomLexList(r, 6)
		folded := f.Fold(nil, plain)
		if got := plainLexList(folded); !slices.Equal(got, plain) {
			t.Fatalf("the folded list has the ranges %+v, want %+v", got, plain)
		}
		for i := range folded {
			rs := folded[i].Ranges()
			if folded[i].Lo != rs[0].Lo || folded[i].Hi != rs[len(rs)-1].Hi || (folded[i].Set != nil) != (len(rs) > 1) {
				t.Fatalf("transition %+v does not describe its ranges %v", folded[i], rs)
			}
			for k := 1; k < len(rs); k++ {
				if rs[k-1].Lo > rs[k-1].Hi || rs[k-1].Hi >= rs[k].Lo || rs[k].Lo > rs[k].Hi || rs[k-1].Lo < 0x80 && rs[k].Lo >= 0x80 {
					t.Fatalf("a set has the neighbours %v and %v", rs[k-1], rs[k])
				}
			}
			joined += len(rs) - 1
		}
		if again := f.Fold(nil, folded); !slices.Equal(again, folded) {
			t.Fatalf("a folded list folds again: %+v, then %+v", folded, again)
		}
		if f2 := f.Fold(nil, slices.Clone(plain)); !slices.Equal(f2, folded) {
			t.Fatal("equal lists do not share their sets")
		}
		// A caller can append to the list of a loaded language.
		more := randomLexList(r, 2)
		if got := plainLexList(f.Fold(nil, slices.Concat(folded, more))); !slices.Equal(got, slices.Concat(plain, more)) {
			t.Fatalf("a folded list with %+v behind it has the ranges %+v", more, got)
		}
	}
	if joined < 50000 {
		t.Fatalf("only %d ranges joined others", joined)
	}
	dst := f.Fold([]LexTrans{{Lo: 'x', Hi: 'x', Next: 9}}, []LexTrans{{Lo: 'a', Hi: 'b', Next: 1}, {Lo: 'd', Hi: 'd', Next: 1}})
	if len(dst) != 2 || dst[0].Lo != 'x' || dst[1].Set == nil {
		t.Fatalf("Fold did not append to dst: %+v", dst)
	}
}

func TestFoldedListTakesTheSameSteps(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	var f LexFolder
	nul, invalid := 0, 0
	for round := 0; round < 20000; round++ {
		plain := randomLexList(r, 6)
		folded := f.Fold(nil, plain)
		for _, ch := range lexListBorders(plain) {
			i := slices.IndexFunc(plain, func(t LexTrans) bool { return t.Lo <= ch && ch <= t.Hi })
			k := slices.IndexFunc(folded, func(t LexTrans) bool { return t.Has(ch) })
			if (i < 0) != (k < 0) || i >= 0 && (plain[i].Next != folded[k].Next || plain[i].Skip != folded[k].Skip) {
				t.Fatalf("character %#x takes transition %d of the plain list and %d of the folded one\n%+v\n%+v", ch, i, k, plain, folded)
			}
		}
		if got, want := ccNulNextTrans(folded), nulNextOfRanges(plain); got != want {
			t.Fatalf("step on 0 at the end of input %d, want %d, for %+v", got, want, plain)
		} else if want >= 0 {
			nul++
		}
		wantNext, wantSkip := invalidNextOfRanges(plain)
		if next, skip := ccInvalidNextTrans(folded); next != wantNext || skip != wantSkip {
			t.Fatalf("step on -1 %d %v, want %d %v, for %+v", next, skip, wantNext, wantSkip, plain)
		}
		if next, skip := ccInvalidNextAllTrans(folded); next != wantNext || skip != wantSkip {
			t.Fatalf("step on -1 with one pass per target %d %v, want %d %v, for %+v", next, skip, wantNext, wantSkip, plain)
		}
		if wantNext >= 0 {
			invalid++
		}
	}
	if nul < 500 || invalid < 500 {
		t.Fatalf("only %d lists have a step on 0 and %d a step on -1", nul, invalid)
	}
}

func TestFoldedAutomatonLexesTheSame(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	accepted, wide := 0, 0
	for round := 0; round < 3000; round++ {
		var f LexFolder
		plain := make([]LexDFAState, 1+r.IntN(6))
		chars := []rune{'\n', 'a', 0xe9, 0x4e2d}
		for i := range plain {
			st := &plain[i]
			*st = LexDFAState{AcceptPriority: int16(r.IntN(3)), Default: -1, EOF: -1, Trans: randomLexList(r, len(plain))}
			for k := range st.Trans {
				st.Trans[k].Next = max(st.Trans[k].Next, 0) // the tables have no transition without a target
			}
			switch r.IntN(6) {
			case 0, 1, 2:
				st.AcceptToken = Symbol(1 + r.IntN(3))
			case 3:
				st.Skip = r.IntN(3) == 0
			case 4:
				st.AcceptEOF = true
			}
			if r.IntN(12) == 0 {
				st.Default = int32(r.IntN(len(plain)))
			}
			if r.IntN(12) == 0 {
				st.EOF = int32(r.IntN(len(plain)))
			}
			for _, ch := range lexListBorders(st.Trans) {
				if utf8.ValidRune(ch) {
					chars = append(chars, ch)
				}
			}
		}
		folded := slices.Clone(plain)
		for i := range folded {
			folded[i].Trans = f.Fold(nil, plain[i].Trans)
		}
		ascii, ascii16, flat := BuildLexAscii(folded), BuildLexAscii16(folded), flattenLexStates(folded)
		if !slices.Equal(ascii, BuildLexAscii(plain)) || !slices.Equal(ascii16, BuildLexAscii16(plain)) {
			t.Fatalf("the ASCII tables differ for %+v", plain)
		}
		if want := flattenLexStates(plain); !slices.Equal(flat, want) {
			t.Fatalf("the compact states are %+v, want %+v, for %+v", flat, want, plain)
		}
		for i := range flat {
			if flat[i].wideFlags&lexWideValid != 0 {
				wide++
			}
		}
		for n := 0; n < 12; n++ {
			var src []byte
			for k := r.IntN(12); k > 0; k-- {
				if r.IntN(12) == 0 {
					src = append(src, 0xff)
				} else {
					src = utf8.AppendRune(src, chars[r.IntN(len(chars))])
				}
			}
			start := uint32(r.IntN(len(plain)))
			var want, got Token
			var wantFail, gotFail [2]Length
			wantOK := scanDFA(plain, nil, src, start, 0, 0, 0, &want, &wantFail)
			check := func(name string, ok bool) {
				if ok != wantOK || got != want || !ok && gotFail != wantFail {
					t.Fatalf("%s of %q from state %d: %v %+v %v, want %v %+v %v, for %+v", name, src, start, ok, got, gotFail, wantOK, want, wantFail, plain)
				}
				got, gotFail = Token{}, [2]Length{}
			}
			check("walk", scanDFA(folded, nil, src, start, 0, 0, 0, &got, &gotFail))
			check("walk with the ASCII table", scanDFA(folded, ascii, src, start, 0, 0, 0, &got, &gotFail))
			if ascii16 != nil {
				check("compact walk", scanDFA16(flat, folded, ascii16, src, start, 0, 0, 0, &got, &gotFail))
			}
			if wantOK {
				accepted++
			}
		}
	}
	if accepted < 5000 || wide < 100 {
		t.Fatalf("only %d scans accept a token and %d states are wide loops", accepted, wide)
	}
}

// A scan of selected ranges reads the lists through includedLexTransition.
func TestFoldedListInAnIncludedRange(t *testing.T) {
	var f LexFolder
	trans := f.Fold(nil, []LexTrans{{Lo: 'a', Hi: 'c', Next: 1}, {Lo: 'x', Hi: 'z', Next: 1}, {Lo: 0xc0, Hi: 0xd6, Next: 2, Skip: true}, {Lo: 0xd8, Hi: 0xf6, Next: 2, Skip: true}})
	if len(trans) != 2 {
		t.Fatalf("folded to %+v, want one set in ASCII and one outside", trans)
	}
	st := &LexDFAState{Default: -1, EOF: -1, Trans: trans}
	for ch, want := range map[rune]int32{'b': 1, 'm': -1, 'x': 1, 0xc5: 2, 0xd7: -1, 0xf6: 2, -1: -1} {
		if next, skip := includedLexTransition(st, nil, nil, 0, ch); next != want || skip != (want == 2) {
			t.Errorf("character %#x: %d %v, want %d", ch, next, skip, want)
		}
	}
}

// A state that reads the rest of the input as one run must not end the scan
// there when it has a step on character 0 (ccNulNext).
func TestRunToTheEndTakesTheStepOnZero(t *testing.T) {
	loop := []LexTrans{{Lo: 0, Hi: 0, Next: 3}}
	for ch := 'a'; ch < 'a'+2*ccNulMapRanges; ch += 2 {
		loop = append(loop, LexTrans{Lo: ch, Hi: ch, Next: 2})
	}
	loop = append(loop, LexTrans{Lo: 1, Hi: 0x10FFFF, Next: 2})
	states := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: '"', Hi: '"', Next: 1}}},
		{AcceptToken: 1, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 1, Hi: 0x10FFFF, Next: 2}}},
		{Default: -1, EOF: -1, Trans: new(LexFolder).Fold(nil, loop)},
		{AcceptToken: 2, Default: -1, EOF: -1},
	}
	flat := flattenLexStates(states)
	if flat[2].wideFlags&lexWideValid == 0 || flat[2].end != 3 {
		t.Fatalf("state 2 is %+v, want a run with a step to state 3 at the end of input", flat[2])
	}
	src := []byte("\"" + strings.Repeat("xyz ", 20))
	var tok Token
	var fail [2]Length
	if !scanDFA16(flat, states, BuildLexAscii16(states), src, 0, 0, 0, 0, &tok, &fail) || tok.Symbol != 2 || int(tok.EndByte) != len(src) {
		t.Fatalf("token %+v, want symbol 2 to the end", tok)
	}
}
