package ccore

import "testing"

// Unit tests for the lex automaton walk on small hand-made tables. Each pins
// one rule of lexdfa.go that the goldens (JSON only) cannot reach.

func scanOne(states []LexDFAState, src string) (Token, bool, [2]Length) {
	var tok Token
	var fail [2]Length
	ok := scanDFA(states, BuildLexAscii(states), []byte(src), 0, 0, 0, 0, &tok, &fail)
	return tok, ok, fail
}

// C's SKIP does not reset the accepted token; ts_lexer_finish moves the token
// start to the token end (C/lexer.c:455-457), so the token is empty.
func TestScanSkipKeepsAccept(t *testing.T) {
	states := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 1}}},
		{AcceptToken: 5, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: ' ', Hi: ' ', Next: 2, Skip: true}}},
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'b', Hi: 'b', Next: 3}}},
		{AcceptToken: 6, Default: -1, EOF: -1},
	}
	tok, ok, _ := scanOne(states, "a x")
	if !ok || tok.Symbol != 5 || tok.StartByte != 1 || tok.EndByte != 1 || tok.StartCol != 1 || tok.EndCol != 1 {
		t.Errorf("accept before a skip: ok=%v token=%+v, want symbol 5 over bytes 1..1", ok, tok)
	}
	tok, ok, _ = scanOne(states, "a b")
	if !ok || tok.Symbol != 6 || tok.StartByte != 2 || tok.EndByte != 3 {
		t.Errorf("accept after a skip: ok=%v token=%+v, want symbol 6 over bytes 2..3", ok, tok)
	}
}

// TestScanAcceptRules: which of the accepting states on a path gives the token.
func TestScanAcceptRules(t *testing.T) {
	to := func(c rune, next int) []LexTrans { return []LexTrans{{Lo: c, Hi: c, Next: next}} }
	// "a" is token 1, and at the end of the text a step leads to the state end.
	atEnd := func(end LexDFAState) []LexDFAState {
		end.Default, end.EOF = -1, -1
		return []LexDFAState{
			{Default: -1, EOF: -1, Trans: to('a', 1)},
			{AcceptToken: 1, Default: -1, EOF: 2},
			end,
		}
	}
	word := []LexDFAState{ // token 1 is "if", token 2 every other word
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'h', Next: 3}, {Lo: 'i', Hi: 'i', Next: 1}, {Lo: 'j', Hi: 'z', Next: 3}}},
		{AcceptToken: 2, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'e', Next: 3}, {Lo: 'f', Hi: 'f', Next: 2}, {Lo: 'g', Hi: 'z', Next: 3}}},
		{AcceptToken: 1, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'z', Next: 3}}},
		{AcceptToken: 2, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'z', Next: 3}}},
	}
	ranked := func(short, long int16) []LexDFAState { // token 1 is "a", token 2 "ab"
		return []LexDFAState{
			{Default: -1, EOF: -1, Trans: to('a', 1)},
			{AcceptToken: 1, AcceptPriority: short, Default: -1, EOF: -1, Trans: to('b', 2)},
			{AcceptToken: 2, AcceptPriority: long, Default: -1, EOF: -1},
		}
	}
	for _, tc := range []struct {
		name   string
		states []LexDFAState
		src    string
		symbol Symbol
		end    uint32
	}{
		{"the shorter word", word, "if", 1, 2},
		{"the longer word", word, "iffy", 2, 4},
		{"longest at equal priority", ranked(3, 3), "ab", 2, 2},
		{"a better priority beats length", ranked(1, 2), "ab", 1, 1},
		{"length and priority", ranked(2, 1), "ab", 2, 2},
		{"a character without a range takes the default step", []LexDFAState{
			{Default: 1, EOF: -1, Trans: to('a', 2)}, {AcceptToken: 1, Default: -1, EOF: -1}, {AcceptToken: 2, Default: -1, EOF: -1},
		}, "x", 1, 1},
		{"one with a range does not", []LexDFAState{
			{Default: 1, EOF: -1, Trans: to('a', 2)}, {AcceptToken: 1, Default: -1, EOF: -1}, {AcceptToken: 2, Default: -1, EOF: -1},
		}, "a", 2, 1},
		{"no end step before the end", atEnd(LexDFAState{AcceptEOF: true}), "ab", 1, 1},
		{"the end replaces a token", atEnd(LexDFAState{AcceptEOF: true}), "a", 0, 1},
		{"another token replaces it", atEnd(LexDFAState{AcceptToken: 2}), "a", 2, 1},
		{"a token of a worse priority does not", atEnd(LexDFAState{AcceptToken: 2, AcceptPriority: 1}), "a", 1, 1},
		// Old grammar files do not say that the state accepts the end.
		{"the end without its mark", atEnd(LexDFAState{}), "a", 0, 1},
	} {
		ascii := BuildLexAscii(tc.states)
		flat, ascii16 := flattenLexStates(tc.states), BuildLexAscii16(tc.states)
		for form, scan := range map[string]func(tok *Token, fail *[2]Length) bool{
			"scanDFA": func(tok *Token, fail *[2]Length) bool {
				return scanDFA(tc.states, ascii, []byte(tc.src), 0, 0, 0, 0, tok, fail)
			},
			"scanDFA16": func(tok *Token, fail *[2]Length) bool {
				return scanDFA16(flat, tc.states, ascii16, []byte(tc.src), 0, 0, 0, 0, tok, fail)
			},
		} {
			var tok Token
			var fail [2]Length
			if !scan(&tok, &fail) || tok.Symbol != tc.symbol || tok.StartByte != 0 || tok.EndByte != tc.end {
				t.Errorf("%s, %s: %q gives %+v, want symbol %d over bytes 0..%d", form, tc.name, tc.src, tok, tc.symbol, tc.end)
			}
		}
	}
}

// C/lexer.c:438-441 ts_lexer_start: U+FEFF at byte 0 is skipped as padding.
func TestScanByteOrderMark(t *testing.T) {
	states := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 1}}},
		{AcceptToken: 5, Default: -1, EOF: -1},
	}
	tok, ok, _ := scanOne(states, "\xef\xbb\xbfa")
	if !ok || tok.Symbol != 5 || tok.StartByte != 3 || tok.EndByte != 4 || tok.StartCol != 3 || tok.EndCol != 4 {
		t.Errorf("after a byte order mark: ok=%v token=%+v, want symbol 5 over bytes 3..4, columns 3..4", ok, tok)
	}
	tok, ok, _ = scanOne(states, "a")
	if !ok || tok.StartByte != 0 || tok.EndByte != 1 {
		t.Errorf("without a mark: ok=%v token=%+v", ok, tok)
	}
	// Not at byte 0: no skip.
	var t2 Token
	var fail [2]Length
	if scanDFA(states, nil, []byte("x\xef\xbb\xbfa"), 0, 1, 0, 1, &t2, &fail) {
		t.Errorf("a mark inside the text was skipped: %+v", t2)
	}
}

func nulState(run int, skipFirst bool) []LexDFAState {
	var tr []LexTrans
	if skipFirst {
		tr = append(tr, LexTrans{Lo: ' ', Hi: ' ', Next: 0, Skip: true})
	}
	tr = append(tr, LexTrans{Lo: 0, Hi: 0, Next: 1})
	for c := rune('a'); len(tr) < run; c++ {
		tr = append(tr, LexTrans{Lo: c, Hi: c, Next: 0})
	}
	return []LexDFAState{
		{Default: -1, EOF: -1, Trans: tr},
		{AcceptToken: 9, Default: -1, EOF: -1},
	}
}

// ccNulNext: a step on character 0 at the end of input only for a [0,0] range
// in a leading run of 8 or more single-character, non-SKIP transitions.
func TestScanNulAtEnd(t *testing.T) {
	cases := []struct {
		name   string
		states []LexDFAState
		want   bool
	}{
		{"map of 8", nulState(8, false), true},
		{"map of 7", nulState(7, false), false},
		{"run broken by a skip", nulState(9, true), false},
		{"range [0,5]", []LexDFAState{{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 0, Hi: 5, Next: 1}}}, {AcceptToken: 9, Default: -1, EOF: -1}}, false},
	}
	for _, c := range cases {
		tok, ok, _ := scanOne(c.states, "")
		if ok != c.want || (ok && tok.Symbol != 9) {
			t.Errorf("%s: ok=%v token=%+v, want ok=%v", c.name, ok, tok, c.want)
		}
	}
	// An end transition comes first.
	st := nulState(8, false)
	st[0].EOF = 1
	if tok, ok, _ := scanOne(st, ""); !ok || tok.Symbol != 9 {
		t.Errorf("end transition: ok=%v token=%+v", ok, tok)
	}
}

// ccInvalidNext: the step on an ill-formed byte (lookahead -1).
func TestScanInvalidByte(t *testing.T) {
	accept := LexDFAState{AcceptToken: 4, Default: -1, EOF: -1}
	cases := []struct {
		name string
		tr   []LexTrans
		want bool
	}{
		{"starts at 1", []LexTrans{{Lo: 1, Hi: 0x10FFFF, Next: 1}}, true},
		// Known difference: a range from 0 is "(!eof && lookahead < x)" (false for
		// -1 in C only when written with a lower bound) or a bare "if (!eof)"
		// (true for -1); the blob cannot tell, and the scan finds no state with
		// the bare form, so the rule refuses it.
		{"starts at 0 (known difference)", []LexTrans{{Lo: 0, Hi: 0x10FFFF, Next: 1}}, false},
		// C takes the first condition in source order when two targets overlap
		// with equal coverage.
		{"overlap, first in source order", []LexTrans{{Lo: 1, Hi: 'a' - 1, Next: 1}, {Lo: 'a' + 1, Hi: 0x10FFFF, Next: 1}, {Lo: 1, Hi: 'b' - 1, Next: 2}, {Lo: 'b' + 1, Hi: 0x10FFFF, Next: 2}}, true},
		{"lone [0,0] ignored", []LexTrans{{Lo: 0, Hi: 0, Next: 2}, {Lo: 1, Hi: 0x10FFFF, Next: 1}}, true},
		{"holes of 300 code points", []LexTrans{{Lo: 1, Hi: 100, Next: 1}, {Lo: 401, Hi: 0x10FFFF, Next: 1}}, false},
		{"lower bound", []LexTrans{{Lo: 5, Hi: 0x10FFFF, Next: 1}}, false},
		{"two targets", []LexTrans{{Lo: 1, Hi: 9, Next: 2}, {Lo: 10, Hi: 0x10FFFF, Next: 1}}, false},
	}
	for _, c := range cases {
		states := []LexDFAState{{Default: -1, EOF: -1, Trans: c.tr}, accept, {AcceptToken: 8, Default: -1, EOF: -1}}
		tok, ok, _ := scanOne(states, "\xff")
		if ok != c.want {
			t.Errorf("%s: ok=%v token=%+v, want ok=%v", c.name, ok, tok, c.want)
		}
		if ok && (tok.Symbol != 4 || tok.EndByte != 1) {
			t.Errorf("%s: token %+v, want symbol 4 ending at byte 1", c.name, tok)
		}
	}
}

// ccInvalidNext with many targets. A target qualifies if its ranges start at
// code point 1 and cover all but 256 code points; among those the one whose
// first range comes first wins. Half-size targets around a qualifying one must
// not hide it, and the two-pass rule must agree with the one-pass-per-target
// rule on every state.
func TestInvalidNextManyTargets(t *testing.T) {
	const full = 0x110000 - 256
	half := func(next int) LexTrans { return LexTrans{Lo: 1, Hi: full / 2, Next: next} }
	// One qualifying target first, then sixteen targets of half the size.
	trans := []LexTrans{{Lo: 1, Hi: full, Next: 1}}
	for next := 2; next <= 17; next++ {
		trans = append(trans, half(next))
	}
	st := LexDFAState{Default: -1, EOF: -1, Trans: trans}
	if next, _ := ccInvalidNext(&st); next != 1 {
		t.Fatalf("sixteen half-size targets hid the qualifying one: got %d, want 1", next)
	}
	// A second qualifying target at the end must not win over the first.
	st.Trans = append(st.Trans, LexTrans{Lo: 1, Hi: full, Next: 18})
	if next, _ := ccInvalidNext(&st); next != 1 {
		t.Fatalf("a later qualifying target won: got %d, want 1", next)
	}
	// Two targets qualify. The rule's tie-break is the target whose first
	// range starting at code point 1 comes first: target 2's, at index 1.
	// Target 3's first range starts at 9.
	st.Trans = []LexTrans{{Lo: 9, Hi: full, Next: 3, Skip: true}, {Lo: 1, Hi: full, Next: 2}, {Lo: 1, Hi: 8, Next: 3}}
	if next, skip := ccInvalidNext(&st); next != 2 || skip {
		t.Fatalf("got %d skip=%v, want 2 without skip", next, skip)
	}
	// The SKIP flag is that of the range that starts at 1.
	st.Trans = []LexTrans{{Lo: 9, Hi: full, Next: 3}, {Lo: 1, Hi: 8, Next: 3, Skip: true}}
	if next, skip := ccInvalidNext(&st); next != 3 || !skip {
		t.Fatalf("got %d skip=%v, want 3 with the skip flag of its range from 1", next, skip)
	}
	// A range from 0 that is not a lone [0,0] disqualifies its target, also
	// when the blob has merged [0,0] with [1,8] (http, a known difference).
	st.Trans = []LexTrans{{Lo: 0, Hi: 8, Next: 4}, {Lo: 9, Hi: full + 8, Next: 4}}
	if next, _ := ccInvalidNext(&st); next != -1 {
		t.Fatalf("a target with a range from 0 was taken: %d", next)
	}
	st.Trans = []LexTrans{{Lo: 1, Hi: full, Next: 4}, {Lo: 0, Hi: 5, Next: 4}}
	if next, _ := ccInvalidNext(&st); next != -1 {
		t.Fatalf("a target with ranges from 1 and from 0 was taken: %d", next)
	}
	if next, _ := ccInvalidNextAll(&st); next != -1 {
		t.Fatalf("per-target rule: a target with ranges from 1 and from 0 was taken: %d", next)
	}
	// Nine targets with a range starting at 1: the rule goes on to
	// ccInvalidNextAll and still finds the only qualifying one, the last.
	st.Trans = nil
	for next := 1; next <= 8; next++ {
		st.Trans = append(st.Trans, LexTrans{Lo: 1, Hi: 100, Next: next})
	}
	st.Trans = append(st.Trans, LexTrans{Lo: 1, Hi: full, Next: 9})
	if next, _ := ccInvalidNext(&st); next != 9 {
		t.Fatalf("more targets than slots: got %d, want 9", next)
	}
}

// The coverage a target needs is every code point but 256, in both forms of
// the rule. The number is written out here, so that a changed constant fails.
func TestInvalidNextThreshold(t *testing.T) {
	const need = 0x110000 - 256
	for _, c := range []struct {
		hi   rune
		want int32
	}{{need, 1}, {need - 1, -1}} {
		st := LexDFAState{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 1, Hi: c.hi, Next: 1}}}
		if next, _ := ccInvalidNext(&st); next != c.want {
			t.Errorf("two-pass rule, range [1,%d]: got %d, want %d", c.hi, next, c.want)
		}
		if next, _ := ccInvalidNextAll(&st); next != c.want {
			t.Errorf("per-target rule, range [1,%d]: got %d, want %d", c.hi, next, c.want)
		}
	}
}

// ccNulNext rebuilds the generator's ADVANCE_MAP from the blob's ranges. The
// first two lists are pinned lex states as the blob holds them.
func TestNulNextFollowsTheGeneratorsMap(t *testing.T) {
	one := func(c rune, next int) LexTrans { return LexTrans{Lo: c, Hi: c, Next: next} }
	cases := []struct {
		name  string
		trans []LexTrans
		want  int32
	}{
		// http, lex state 1: "(!eof && lookahead == 0)", four single characters,
		// then a transition to 896 whose first three ranges are single
		// characters and whose fourth is wide. C takes no step at the end of
		// input; a rule that counted the three accepted an empty token for ever.
		{"http state 1: guarded test, no map", []LexTrans{
			one(0, 863), one(10, 897), one(13, 899), one(92, 891), one(123, 888),
			one(32, 896), one(160, 896), one(5760, 896), {Lo: 8192, Hi: 8202, Next: 896},
			one(8239, 896), {Lo: 48, Hi: 57, Next: 807}}, -1},
		// bitbake, lex state 239: a map of 8 ranges, one of them two code
		// points wide after the blob merged 0x0b and 0x0c. C takes the step.
		{"bitbake state 239: map with a merged pair", []LexTrans{
			one(0, 203), one(10, 197), one(13, 7), one(35, 243), one(36, 242), one(92, 240),
			one(9, 239), {Lo: 11, Hi: 12, Next: 239}, {Lo: 1, Hi: 31, Next: 244}, {Lo: 33, Hi: 0x10FFFF, Next: 244}}, 203},
		{"the same map before the merge", []LexTrans{
			one(0, 203), one(10, 197), one(13, 7), one(35, 243), one(36, 242), one(92, 240),
			one(9, 239), one(11, 239), one(12, 239), {Lo: 1, Hi: 31, Next: 244}}, 203},
		{"seven ranges are not a map", []LexTrans{
			one(0, 1), one(10, 2), one(13, 3), one(35, 4), one(36, 5), one(92, 6), one(9, 7), {Lo: 1, Hi: 31, Next: 8}}, -1},
		{"a range above 0xFFFF ends the run", []LexTrans{
			one(0, 1), one(10, 2), one(13, 3), one(35, 4), one(36, 5), one(92, 6), one(9, 7), one(0x10000, 8), one(40, 9)}, -1},
		{"a range three wide ends the run", []LexTrans{
			one(0, 1), one(10, 2), one(13, 3), one(35, 4), one(36, 5), one(92, 6), one(9, 7), {Lo: 60, Hi: 62, Next: 8}, one(40, 9)}, -1},
		{"a SKIP that ends the run takes nothing out of it", []LexTrans{
			one(0, 1), one(10, 2), one(13, 3), one(35, 4), one(36, 5), one(92, 6), one(9, 7), one(11, 7),
			{Lo: 32, Hi: 32, Next: 7, Skip: true}}, 1},
		{"the range from 0 may be two wide", []LexTrans{
			{Lo: 0, Hi: 1, Next: 9}, one(10, 2), one(13, 3), one(35, 4), one(36, 5), one(92, 6), one(9, 7), one(11, 8)}, 9},
		{"a map without character 0", []LexTrans{
			one(5, 1), one(10, 2), one(13, 3), one(35, 4), one(36, 5), one(92, 6), one(9, 7), one(11, 8)}, -1},
		// angular, lex state 14, with character 0 in place of '"' in its map:
		// the map has 13 entries and ends with six to 323, and a second
		// transition to 323 follows whose first range lies below them. Two
		// transitions: the map stays and C takes the step. A rule that rolled
		// back every range with the target left 7 and took none.
		{"angular state 14: a second transition with the same target", []LexTrans{
			one(0, 1), one('(', 234), one('*', 273), one('/', 325), one('>', 164), one('[', 279), one('\\', 324),
			one('\'', 323), one(')', 323), one('.', 323), one('<', 323), one('=', 323), one(']', 323),
			{Lo: '\t', Hi: '\r', Next: 323}, one(' ', 323), {Lo: 1, Hi: 0x10FFFF, Next: 327}}, 1},
		// A range adjacent to the next cannot share its character set (a set
		// joins adjacent ranges), so 13 -> 9 is a map entry of its own.
		{"an adjacent range stops the walk back", []LexTrans{
			one(0, 1), one(2, 2), one(4, 3), one(6, 4), one(8, 5), one(10, 6), one(12, 7), one(13, 9),
			{Lo: 14, Hi: 20, Next: 9}}, 1},
		// The shape the blob cannot tell apart: read as one transition
		// {14, 16-18} -> 8, so the map has seven entries and no step is taken.
		// If C wrote 14 -> 8 in the map and the range in an "if", C takes the
		// step (a known difference; the exact repair is at import).
		{"ambiguous: a later range above the run with its target", []LexTrans{
			one(0, 1), one(2, 2), one(4, 3), one(6, 4), one(8, 5), one(10, 6), one(12, 7), one(14, 8),
			{Lo: 16, Hi: 18, Next: 8}}, -1},
		{"no transitions", nil, -1},
	}
	for _, c := range cases {
		st := LexDFAState{Default: -1, EOF: -1, Trans: c.trans}
		if got := ccNulNext(&st); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// The two forms of the rule agree on generated states: few and many targets,
// ranges that start at 0, at 1 and above, lone [0,0] ranges, and targets split
// over several ranges.
func TestInvalidNextFormsAgree(t *testing.T) {
	const full = 0x110000 - 256
	seed := uint64(0x9e3779b97f4a7c15)
	rnd := func(n int) int {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return int(seed % uint64(n))
	}
	qualifying, none := 0, 0
	for round := 0; round < 20000; round++ {
		var st LexDFAState
		targets := 1 + rnd(12)
		for i, n := 0, 1+rnd(24); i < n; i++ {
			tr := LexTrans{Next: 1 + rnd(targets), Skip: rnd(4) == 0}
			switch rnd(6) {
			case 0:
				tr.Lo, tr.Hi = 0, 0
			case 1:
				tr.Lo, tr.Hi = 1, rune(full+rnd(300))
			case 2:
				tr.Lo, tr.Hi = 1, rune(1+rnd(full))
			case 3:
				tr.Lo = rune(2 + rnd(full/2))
				tr.Hi = tr.Lo + rune(rnd(full/2+300))
			case 4:
				tr.Lo, tr.Hi = 0, rune(rnd(full))
			default:
				tr.Lo = rune(1 + rnd(200))
				tr.Hi = tr.Lo + rune(rnd(64))
			}
			if tr.Hi > 0x10FFFF {
				tr.Hi = 0x10FFFF
			}
			st.Trans = append(st.Trans, tr)
		}
		next, skip := ccInvalidNext(&st)
		allNext, allSkip := ccInvalidNextAll(&st)
		if next != allNext || skip != allSkip {
			t.Fatalf("round %d: two-pass rule gives %d skip=%v, per-target rule gives %d skip=%v for %+v", round, next, skip, allNext, allSkip, st.Trans)
		}
		if next >= 0 {
			qualifying++
		} else {
			none++
		}
	}
	if qualifying < 1000 || none < 1000 {
		t.Fatalf("the generated states are one-sided: %d with a step, %d without", qualifying, none)
	}
}

// A failed scan from a start state outside the table still reports where it began.
func TestScanBadStartState(t *testing.T) {
	var tok Token
	var fail [2]Length
	fail[0] = NewLength(99, 9, 9)
	if scanDFA(nil, nil, []byte("abc"), 3, 1, 0, 1, &tok, &fail) {
		t.Fatal("scan from a missing state succeeded")
	}
	if fail[0].bytes != 1 || fail[1].bytes != 1 {
		t.Errorf("fail = %v, want both at byte 1", fail)
	}
}

// Multi-line ASCII self-loops (both non-skip tokens and non-accepting SKIP runs)
// must produce identical Token and fail outputs across scalar scanDFA, ascii
// scanDFA, and scanDFA16.
func TestScanMultilineASCIIFastLoopMatchesScalar(t *testing.T) {
	states := []LexDFAState{
		// state 0: SKIP whitespace including newlines, accepts EOF, starts word(1) or block(2)
		{
			Default: -1, EOF: -1, AcceptEOF: true,
			Trans: []LexTrans{
				{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
				{Lo: '\t', Hi: '\t', Next: 0, Skip: true},
				{Lo: '\r', Hi: '\r', Next: 0, Skip: true},
				{Lo: '\n', Hi: '\n', Next: 0, Skip: true},
				{Lo: 'a', Hi: 'z', Next: 1},
				{Lo: '"', Hi: '"', Next: 2},
			},
		},
		// state 1: single-line identifier
		{
			Default: -1, EOF: -1, AcceptToken: 1,
			Trans: []LexTrans{{Lo: 'a', Hi: 'z', Next: 1}},
		},
		// state 2: multi-line quoted string body (self-loops on ASCII including \n, closes on '"')
		{
			Default: -1, EOF: -1,
			Trans: []LexTrans{
				{Lo: '"', Hi: '"', Next: 3},
				{Lo: '\n', Hi: '\n', Next: 2},
				{Lo: ' ', Hi: '!', Next: 2},
				{Lo: '#', Hi: '~', Next: 2},
				{Lo: 0x80, Hi: 0x10FFFF, Next: 2},
			},
		},
		// state 3: closing quote accept
		{Default: -1, EOF: -1, AcceptToken: 2},
	}
	ascii := BuildLexAscii(states)
	ascii16 := BuildLexAscii16(states)
	flatStates := flattenLexStates(states)

	inputs := []string{
		"",
		"   \n\t  \n\n   ",
		"\n   abc",
		"   \n\t  \n  \"hello\nworld\n  foo\n\nbar\"  \n\t  xyz",
		"\"line1\nline2\n\xc3\xa9\nline4\"",
		"\"\n\n\n\"",
		"   \n   \"unterminated\nline2\n",
		"   \n   !",
	}
	for _, s := range inputs {
		src := []byte(s)
		pos, row, col := 0, uint32(0), uint32(0)
		for steps := 0; steps < 64; steps++ {
			var tokScalar, tokAscii, tok16 Token
			var failScalar, failAscii, fail16 [2]Length
			okScalar := scanDFA(states, nil, src, 0, pos, row, col, &tokScalar, &failScalar)
			okAscii := scanDFA(states, ascii, src, 0, pos, row, col, &tokAscii, &failAscii)
			ok16 := scanDFA16(flatStates, states, ascii16, src, 0, pos, row, col, &tok16, &fail16)
			if okAscii != okScalar || tokAscii != tokScalar || failAscii != failScalar {
				t.Fatalf("input %q pos=%d: ascii (%v %+v %+v) != scalar (%v %+v %+v)",
					s, pos, okAscii, tokAscii, failAscii, okScalar, tokScalar, failScalar)
			}
			if ok16 != okScalar || tok16 != tokScalar || fail16 != failScalar {
				t.Fatalf("input %q pos=%d: ascii16 (%v %+v %+v) != scalar (%v %+v %+v)",
					s, pos, ok16, tok16, fail16, okScalar, tokScalar, failScalar)
			}
			if !okScalar || tokScalar.Symbol == 0 || int(tokScalar.EndByte) <= pos {
				break
			}
			pos, row, col = int(tokScalar.EndByte), tokScalar.EndRow, tokScalar.EndCol
		}
	}
}

func TestScanDFA16WideSelfLoopMatchesScalar(t *testing.T) {
	// Build states exercising 1-stop (NUL + '\n'), 2-stop (NUL + '"' + '\\'),
	// multiline dead-EOF lookahead (NUL + ')'), non-ASCII stop rejection (0x2028),
	// and SKIP rejection.
	states := []LexDFAState{
		// 0: dispatch
		{
			Default: -1, EOF: -1, AcceptEOF: true,
			Trans: []LexTrans{
				{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
				{Lo: '\n', Hi: '\n', Next: 0, Skip: true},
				{Lo: '#', Hi: '#', Next: 1}, // 1-stop single-line comment: {0, '\n'}
				{Lo: '"', Hi: '"', Next: 2}, // 2-stop multiline string: {0, '"', '\\'}
				{Lo: '(', Hi: '(', Next: 4}, // dead-EOF lookahead with prior accept
				{Lo: '@', Hi: '@', Next: 6}, // non-ASCII stop 0x2028 (must NOT be wide)
			},
		},
		// 1: line comment body — self-loops on 1..0x10FFFF except '\n' (1-stop + NUL)
		{
			Default: -1, EOF: -1, AcceptToken: 1,
			Trans: []LexTrans{
				{Lo: 1, Hi: '\n' - 1, Next: 1},
				{Lo: '\n' + 1, Hi: 0x10FFFF, Next: 1},
			},
		},
		// 2: multiline string body — self-loops on 1..0x10FFFF except '"' and '\\' (2-stop + NUL)
		{
			Default: -1, EOF: -1,
			Trans: []LexTrans{
				{Lo: '"', Hi: '"', Next: 3},
				{Lo: '\\', Hi: '\\', Next: 3},
				{Lo: 1, Hi: '"' - 1, Next: 2},
				{Lo: '"' + 1, Hi: '\\' - 1, Next: 2},
				{Lo: '\\' + 1, Hi: 0x10FFFF, Next: 2},
			},
		},
		// 3: string close accept
		{Default: -1, EOF: -1, AcceptToken: 2},
		// 4: accepts '(' then scans into state 5 (non-accepting, dead-EOF) looking for ')'
		{
			Default: -1, EOF: -1, AcceptToken: 3,
			Trans: []LexTrans{
				{Lo: 1, Hi: ')' - 1, Next: 5},
				{Lo: ')' + 1, Hi: 0x10FFFF, Next: 5},
			},
		},
		// 5: non-accepting wide self-loop on 1..0x10FFFF except ')' (dead-EOF)
		{
			Default: -1, EOF: -1,
			Trans: []LexTrans{
				{Lo: ')', Hi: ')', Next: 3},
				{Lo: 1, Hi: ')' - 1, Next: 5},
				{Lo: ')' + 1, Hi: 0x10FFFF, Next: 5},
			},
		},
		// 6: non-ASCII stop at U+2028 (must NOT qualify as wide self-loop)
		{
			Default: -1, EOF: -1, AcceptToken: 4,
			Trans: []LexTrans{
				{Lo: 1, Hi: 0x2027, Next: 6},
				{Lo: 0x2029, Hi: 0x10FFFF, Next: 6},
			},
		},
	}

	flatStates := flattenLexStates(states)
	ascii := BuildLexAscii(states)
	ascii16 := BuildLexAscii16(states)

	if flatStates[1].wideFlags&lexWideValid == 0 || flatStates[1].wideFlags&lexWideNLSelf != 0 {
		t.Fatalf("state 1 wideFlags=%#x stop0=%q, want valid non-NL-self", flatStates[1].wideFlags, flatStates[1].wideStop0)
	}
	if flatStates[2].wideFlags&lexWideValid == 0 || flatStates[2].wideFlags&lexWideNLSelf == 0 ||
		flatStates[2].wideFlags&(lexWideStop0|lexWideStop1|lexWideNul) != (lexWideStop0|lexWideStop1|lexWideNul) {
		t.Fatalf("state 2 wideFlags=%#x stops=(%q,%q), want 2-stop+NUL+NLSelf", flatStates[2].wideFlags, flatStates[2].wideStop0, flatStates[2].wideStop1)
	}
	if flatStates[5].wideFlags&(lexWideValid|lexWideDeadEOF|lexWideNLSelf) != (lexWideValid | lexWideDeadEOF | lexWideNLSelf) {
		t.Fatalf("state 5 wideFlags=%#x, want valid+DeadEOF+NLSelf", flatStates[5].wideFlags)
	}
	if flatStates[6].wideFlags&lexWideValid != 0 {
		t.Fatalf("state 6 with U+2028 stop wrongly marked wide: %#x", flatStates[6].wideFlags)
	}

	longASCII := make([]byte, 5000)
	for i := range longASCII {
		longASCII[i] = 'a' + byte(i%26)
		if i%97 == 0 {
			longASCII[i] = '\n'
		}
	}

	inputs := []string{
		"",
		"#",
		"# comment without newline",
		"# comment with UTF-8 \xc3\xa9 \xf0\x9f\x98\x80 and invalid \x80\xc2\n",
		"# comment with embedded\x00nul\n",
		"\"hello\nworld\n\xc3\xa9\n\xff\" \"escaped\\",
		"\"\xc2\"",
		"\"unterminated\nline2\nno-newline",
		"\"unterminated\x00with-nul",
		"(unclosed\nmultiline\n" + string(longASCII),
		"(closed\nmultiline\n" + string(longASCII) + ")",
		"\"" + string(longASCII) + "\"",
		"@abc\xe2\x80\xa8def",
		"#" + string(longASCII[:300]),
	}
	for _, s := range inputs {
		src := []byte(s)
		pos, row, col := 0, uint32(0), uint32(0)
		for steps := 0; steps < 64; steps++ {
			var tokScalar, tokAscii Token
			// Pre-dirty tok16 to prove direct writes into *out leave no stale fields.
			tok16 := Token{
				Symbol: 99, BuiltinEnd: true, StartByte: 77, EndByte: 88,
				StartRow: 5, StartCol: 6, EndRow: 7, EndCol: 8, LookaheadEnd: 99,
			}
			var failScalar, failAscii, fail16 [2]Length
			okScalar := scanDFA(states, nil, src, 0, pos, row, col, &tokScalar, &failScalar)
			okAscii := scanDFA(states, ascii, src, 0, pos, row, col, &tokAscii, &failAscii)
			ok16 := scanDFA16(flatStates, states, ascii16, src, 0, pos, row, col, &tok16, &fail16)
			if okAscii != okScalar || tokAscii != tokScalar || failAscii != failScalar {
				t.Fatalf("input len=%d pos=%d: ascii (%v %+v %+v) != scalar (%v %+v %+v)",
					len(s), pos, okAscii, tokAscii, failAscii, okScalar, tokScalar, failScalar)
			}
			if ok16 != okScalar || tok16 != tokScalar || fail16 != failScalar {
				t.Fatalf("input len=%d pos=%d: ascii16 (%v %+v %+v) != scalar (%v %+v %+v)",
					len(s), pos, ok16, tok16, fail16, okScalar, tokScalar, failScalar)
			}
			if !okScalar || tokScalar.Symbol == 0 || int(tokScalar.EndByte) <= pos {
				break
			}
			pos, row, col = int(tokScalar.EndByte), tokScalar.EndRow, tokScalar.EndCol
		}
	}
}

func TestScanKeywordAscii16MatchesScanDFA16(t *testing.T) {
	// Keyword DFA recognizing:
	//   "if" -> sym 10
	//   "in" -> sym 11
	//   "for" -> sym 12
	//   "func" -> sym 13
	//   "s " (skip transition on ' ') -> exercises handled=false fallback
	//   "e" with EOF transition -> exercises handled=false fallback at EOF
	states := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{
			{Lo: 'i', Hi: 'i', Next: 1},
			{Lo: 'f', Hi: 'f', Next: 4},
			{Lo: 's', Hi: 's', Next: 10},
			{Lo: 'e', Hi: 'e', Next: 12},
		}},
		{Default: -1, EOF: -1, Trans: []LexTrans{ // 1: "i"
			{Lo: 'f', Hi: 'f', Next: 2},
			{Lo: 'n', Hi: 'n', Next: 3},
		}},
		{AcceptToken: 10, Default: -1, EOF: -1}, // 2: "if"
		{AcceptToken: 11, Default: -1, EOF: -1}, // 3: "in"
		{Default: -1, EOF: -1, Trans: []LexTrans{ // 4: "f"
			{Lo: 'o', Hi: 'o', Next: 5},
			{Lo: 'u', Hi: 'u', Next: 7},
		}},
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'r', Hi: 'r', Next: 6}}}, // 5: "fo"
		{AcceptToken: 12, Default: -1, EOF: -1},                                // 6: "for"
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'n', Hi: 'n', Next: 8}}}, // 7: "fu"
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'c', Hi: 'c', Next: 9}}}, // 8: "fun"
		{AcceptToken: 13, Default: -1, EOF: -1},                                // 9: "func"
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: ' ', Hi: ' ', Next: 11, Skip: true}}},
		{AcceptToken: 14, Default: -1, EOF: -1},
		{Default: -1, EOF: 13},
		{AcceptToken: 15, Default: -1, EOF: -1},
	}
	tbl := &Tables{KeywordLexStates: states}
	tbl.Prepare()
	if !tbl.kwAsciiStartSimple {
		t.Fatal("expected kwAsciiStartSimple=true")
	}

	cases := []struct {
		src         string
		startPos    int
		wantHandled bool
	}{
		{"if", 0, true},
		{"if ", 0, true},
		{"in", 0, true},
		{"for", 0, true},
		{"format", 0, true},
		{"func", 0, true},
		{"function", 0, true},
		{"foo", 0, true},
		{"i", 0, true}, // ends in a state with transitions
		{"xif", 1, true},
		{"for\xc3\xa9", 0, false}, // non-ASCII inside scan -> fallback
		{"s x", 0, false},         // skip transition -> fallback
		{"e", 0, false},           // EOF transition at end -> fallback
	}
	for _, tc := range cases {
		src := []byte(tc.src)
		var wantTok Token
		var wantFail [2]Length
		wantOK := scanDFA16(tbl.kwLexStates, tbl.KeywordLexStates, tbl.KeywordLexAscii16, src, 0, tc.startPos, 0, uint32(tc.startPos), &wantTok, &wantFail)

		v0 := tbl.KeywordLexAscii16[0][src[tc.startPos]]
		if v0 == lexAscii16NoMatch || v0 < 0 {
			t.Fatalf("%q: unexpected v0=%d", tc.src, v0)
		}
		gotSym, gotEnd, handled := scanKeywordAscii16(tbl.kwLexStates, tbl.KeywordLexAscii16, src, tc.startPos, int32(v0))
		if handled != tc.wantHandled {
			t.Fatalf("%q: handled=%t, want %t", tc.src, handled, tc.wantHandled)
		}
		if !handled {
			continue
		}
		wantSym := Symbol(0)
		wantEnd := uint32(0)
		if wantOK && wantTok.Symbol != 0 {
			wantSym = wantTok.Symbol
			wantEnd = wantTok.EndByte
		}
		if gotSym != wantSym || gotEnd != wantEnd {
			t.Fatalf("%q: got (%d, %d), want (%d, %d)", tc.src, gotSym, gotEnd, wantSym, wantEnd)
		}
	}

	// Non-matching start byte rejects in one lookup matching scanDFA16.
	for _, s := range []string{"alpha", "z", "0", "_"} {
		src := []byte(s)
		if v0 := tbl.KeywordLexAscii16[0][src[0]]; v0 != lexAscii16NoMatch {
			t.Fatalf("%q: v0=%d, want lexAscii16NoMatch", s, v0)
		}
		var tok Token
		var fail [2]Length
		if scanDFA16(tbl.kwLexStates, tbl.KeywordLexStates, tbl.KeywordLexAscii16, src, 0, 0, 0, 0, &tok, &fail) {
			t.Fatalf("%q: scanDFA16 matched %+v, want no match", s, tok)
		}
	}
}

func TestFlattenParseTablesContiguousAndNonContiguous(t *testing.T) {
	pool := []SmallPair{
		{Sym: 1, Val: 10},
		{Sym: 4, Val: 20},
		{Sym: 5, Val: 30},
		{Sym: 2, Val: 40},
		{Sym: 6, Val: 50},
	}
	contig := &Tables{
		TokenCount:  3,
		StateCount:  2,
		SmallBase:   0,
		SmallMap:    []uint32{0, 0},
		SmallLookup: [][]SmallPair{pool[0:3], pool[3:5]},
	}
	contig.flattenParseTables()
	if &contig.smallPairFlat[0] != &pool[0] {
		t.Fatal("expected zero-copy contiguous smallPairFlat")
	}
	if contig.smallGotoSpan[0] != [2]uint32{1, 2} || contig.smallGotoSpan[1] != [2]uint32{4, 1} {
		t.Fatalf("unexpected goto spans: %+v", contig.smallGotoSpan)
	}
	nonContig := &Tables{
		TokenCount:  3,
		StateCount:  2,
		SmallBase:   0,
		SmallMap:    []uint32{0, 0},
		SmallLookup: [][]SmallPair{append([]SmallPair(nil), pool[0:3]...), append([]SmallPair(nil), pool[3:5]...)},
	}
	nonContig.flattenParseTables()
	if nonContig.smallGotoSpan[0] != contig.smallGotoSpan[0] || nonContig.smallGotoSpan[1] != contig.smallGotoSpan[1] {
		t.Fatalf("non-contiguous goto spans mismatch: %+v vs %+v", nonContig.smallGotoSpan, contig.smallGotoSpan)
	}
}
