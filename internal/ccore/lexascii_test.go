package ccore

import (
	"strings"
	"testing"
	"unsafe"
)

// Check the integrated dispatch against the complete scanner. A fast case
// must actually finish in the kernel, not pass by always restarting in Go.
func TestScanASCIILine(t *testing.T) {
	states := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{
			{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
			{Lo: '\n', Hi: '\n', Next: 0, Skip: true},
			{Lo: 'a', Hi: 'z', Next: 1},
			{Lo: '0', Hi: '9', Next: 2},
		}},
		{Default: -1, EOF: -1, AcceptToken: 1, Trans: []LexTrans{
			{Lo: 'a', Hi: 'z', Next: 1},
			{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
			{Lo: '0', Hi: '9', Next: 2},
		}},
		{Default: -1, EOF: -1, AcceptToken: 2, AcceptPriority: 1},
		{Default: 1, EOF: -1, AcceptToken: 3},
	}
	tbl := &Tables{LexStates: states}
	tbl.Prepare()
	for _, tc := range []struct {
		input string
		state uint32
		fast  bool
	}{
		{"", 0, false}, {"  abc!", 0, true}, {"foo bar!", 0, true},
		{"foo 7!", 0, false}, {"a7!", 0, false}, {"abc", 0, false},
		{"\na!", 0, false}, {"abc\n", 0, true}, {"a\xff", 0, false},
		{"aé", 0, false}, {"!?", 3, false}, {"!", 4, false},
		{strings.Repeat("a", 255) + "!", 0, true},
		{strings.Repeat("a", 256) + "!", 0, false},
	} {
		rows := unsafe.Slice(&tbl.LexAscii16[0][0], len(tbl.LexAscii16)*128)
		src := []byte(tc.input[:min(len(tc.input), 256)])
		if ScanAsciiLine(src, rows, tc.state) != PureGoScanAsciiLine(src, rows, tc.state) {
			t.Fatalf("%q: line scanner differs from MIR", tc.input)
		}
		for _, immediate := range [][]bool{nil, {false, true}} {
			tbl.ImmediateTokens = immediate
			p := Parser{t: tbl, src: []byte("prefix" + tc.input)}
			var got, want Token
			var fail [2]Length
			if fast := p.scanLine(tc.state, 6, 2, 3, &got); fast != (tc.fast && immediate == nil) {
				t.Fatalf("%q immediate %v: fast = %t", tc.input, immediate, fast)
			}
			ok := p.scanWithImmediate(tc.state, 6, 2, 3, true, &got)
			ref := scanDFA16WithImmediate(tbl.lexStates, states, tbl.LexAscii16, p.src, tc.state, 6, 2, 3, immediate, true, &want, &fail)
			if ok != ref || got != want || p.fail != fail {
				t.Fatalf("%q immediate %v: got %t %+v %v, want %t %+v %v", tc.input, immediate, ok, got, p.fail, ref, want, fail)
			}
		}
	}
}

func TestKudaSIMDHelpers(t *testing.T) {
	cases := []string{
		"", "\n", "abc", "a\nb\nc\n",
		strings.Repeat("x", 31) + "\n" + strings.Repeat("y", 33) + "\n\n",
		" \t\n\r  abc",
		strings.Repeat(" \t\r\n", 40) + "tok",
		strings.Repeat("abcXYZ_0123", 20) + "!",
		strings.Repeat("a", 256) + "é",
	}
	for _, s := range cases {
		b := []byte(s)
		if g, w := ScanNewlines(b), PureGoScanNewlines(b); g != w {
			t.Fatalf("ScanNewlines len=%d: got %d want %d", len(b), g, w)
		}
		if g, w := ScanSpacesAscii(b), PureGoScanSpacesAscii(b); g != w {
			t.Fatalf("ScanSpacesAscii len=%d: got %d want %d", len(b), g, w)
		}
		if g, w := ScanIdentAscii(b), PureGoScanIdentAscii(b); g != w {
			t.Fatalf("ScanIdentAscii len=%d: got %d want %d", len(b), g, w)
		}
	}
	// Multiline leading whitespace skip in scanLine.
	states := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{
			{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
			{Lo: '\t', Hi: '\t', Next: 0, Skip: true},
			{Lo: '\n', Hi: '\n', Next: 0, Skip: true},
			{Lo: '\r', Hi: '\r', Next: 0, Skip: true},
			{Lo: 'a', Hi: 'z', Next: 1},
		}},
		{Default: -1, EOF: -1, AcceptToken: 1, Trans: []LexTrans{
			{Lo: 'a', Hi: 'z', Next: 1},
		}},
	}
	tbl := &Tables{LexStates: states}
	tbl.Prepare()
	src := []byte("prefix \n\n\t  hello!")
	p := Parser{t: tbl, src: src}
	var got, want Token
	var fail [2]Length
	if !p.scanLine(0, 6, 1, 2, &got) {
		t.Fatal("expected multiline scanLine fast path to succeed")
	}
	if !scanDFA16WithImmediate(tbl.lexStates, states, tbl.LexAscii16, src, 0, 6, 1, 2, nil, true, &want, &fail) {
		t.Fatal("reference scanDFA16 failed")
	}
	if got != want {
		t.Fatalf("multiline scanLine mismatch: got %+v want %+v", got, want)
	}
}

// A tiny LR table that shifts identifiers and keywords and reduces each
// preceding word. Check the generated MIR even when the host runs assembly.
func TestKudaBurst(t *testing.T) {
	letter := LexTrans{Lo: 'a', Hi: 'z', Next: 1}
	tbl := Tables{
		InitialState: 1, StateCount: 4, TokenCount: 3, DenseLimit: 4,
		Meta: make([]SymbolMeta, 4), LexModes: make([]LexMode, 4),
		Dense:   [][]uint16{nil, {0, 1, 1, 3}, {0, 2, 2, 0}, {0, 1, 1, 3}},
		Actions: []ActionEntry{{}, {Actions: []Action{{Type: ActionShift, State: 2}}}, {Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 1}}}},
		LexStates: []LexDFAState{
			{Default: -1, EOF: -1, Trans: []LexTrans{letter, {Lo: ' ', Hi: ' ', Next: 0, Skip: true}, {Lo: '\n', Hi: '\n', Next: 0, Skip: true}}},
			{Default: -1, EOF: -1, AcceptToken: 1, Trans: []LexTrans{letter}},
		},
		KeywordCapture: 1, KeywordLexStates: []LexDFAState{
			{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'i', Hi: 'i', Next: 1}}},
			{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'f', Hi: 'f', Next: 2}}},
			{Default: -1, EOF: -1, AcceptToken: 2},
		},
	}
	tbl.Prepare()
	if len(tbl.burstTable) == 0 {
		t.Fatal("missing burst table")
	}
	check := func(input string) (uint32, []uint32) {
		t.Helper()
		var a [burstWords]uint32
		a[0], a[1] = 1, 1
		b := a
		x := LrBurst([]byte(input), tbl.burstTable, a[:])
		y := PureGoLrBurst([]byte(input), tbl.burstTable, b[:])
		if x != y || a != b {
			t.Fatalf("%q: asm and MIR disagree, stops %d and %d", input, x, y)
		}
		return x, a[burstOutput:burstCommitted(a[:])]
	}
	code, cmd := check("if x!")
	if code != 2 || len(cmd) != 5 || cmd[0] != 2<<20|256|2 || cmd[1] != 2 || cmd[2] != 4<<20|3<<9|1 || cmd[3] != 1<<31|3<<16|2 || cmd[4] != 2 {
		t.Fatalf("stop %d commands %x", code, cmd)
	}
	for _, s := range []string{"", "if", "ifx ", "\xff", "\xef\xbb\xbfif ", "xé"} {
		if _, cmd = check(s); len(cmd) != 0 {
			t.Fatalf("%q committed %x", s, cmd)
		}
	}
	for i := 1; i <= 280; i++ {
		code, cmd = check(strings.Repeat("x ", i))
		if len(cmd) != min(i, 254)*3-1 || i > 254 && code != 5 {
			t.Fatalf("%d words: stop %d, %d output words", i, code, len(cmd))
		}
	}
	// Each word including the last one has a lookahead byte. Cross both
	// the old byte limit and the old command limit in one call.
	code, cmd = check(strings.Repeat("  \n\nif ", 140))
	if code != 1 || len(cmd) != 419 || cmd[416] != 979<<20|1<<19|977<<9|256|2 {
		t.Fatalf("multiline burst: stop %d, %d words", code, len(cmd))
	}
	if n := burstLength([]byte(" \n\n  ")); n != (Length{bytes: 5, row: 2, col: 2}) {
		t.Fatalf("padding %+v", n)
	}
	// A scanner mode is a boundary even when both neighboring states
	// have ordinary deterministic shifts.
	tbl.ExternalSymbols = []Symbol{1}
	tbl.LexModes[2].ExternalLexState = 1
	tbl.Prepare()
	if code, cmd = check("x if!"); code != 2 || len(cmd) != 2 || tbl.burstTable[4] != 0 {
		t.Fatalf("scanner: stop %d, commands %x", code, cmd)
	}
	tbl.LexModes[2].ExternalLexState = 0
	tbl.ExternalSymbols = nil
	// Empty reductions push without popping. Cycles exhaust the bounded
	// stack and must never commit a partial lookahead.
	tbl.Actions[2].Actions[0].ChildCount = 0
	tbl.Dense[2][3] = 3
	tbl.Prepare()
	if code, cmd = check("x if!"); code != 2 || len(cmd) != 5 || cmd[3] != 1<<31|3<<16|2 {
		t.Fatalf("empty: stop %d, commands %x", code, cmd)
	}
	tbl.Dense[2][3] = 2
	tbl.Prepare()
	if code, cmd = check("x if!"); code != 6 || len(cmd) != 2 {
		t.Fatalf("cycle: stop %d, commands %x", code, cmd)
	}
	tbl.Actions[2].Actions[0].ChildCount = 1
	tbl.Dense[2][3] = 0
	// A unary cycle can fill the command buffer without growing the stack.
	tbl.Dense[1][3] = 2
	tbl.Prepare()
	if code, cmd = check("x if!"); code != 3 || len(cmd) != 2 {
		t.Fatalf("full output: stop %d, commands %x", code, cmd)
	}
	tbl.Dense[1][3] = 3
	// An uncommitted reduction before a conflict cannot escape the kernel.
	tbl.Actions[1].Actions = append(tbl.Actions[1].Actions, Action{Type: ActionShift, State: 1})
	tbl.Dense[1][1] = 3
	tbl.Actions = append(tbl.Actions, ActionEntry{Actions: []Action{{Type: ActionShift, State: 2}}})
	tbl.Prepare()
	if code, cmd = check("x if!"); code != 4 || len(cmd) != 2 {
		t.Fatalf("conflict: stop %d, commands %x", code, cmd)
	}
	// A flat parse table can fit while a second set of DFA rows would
	// exceed its binding budget. In that case keep the original rows.
	large := tbl
	large.Meta = make([]SymbolMeta, 256)
	large.StateCount = flatTableMaxEntries / 256
	large.Prepare()
	if large.burstTable != nil || len(large.flatTable) != flatTableMaxEntries {
		t.Fatal("burst extended the flat table budget")
	}
	tbl.ImmediateTokens = []bool{false, true}
	tbl.Prepare()
	if tbl.burstTable != nil {
		t.Fatal("immediate tokens enabled a burst")
	}
}

// C/parser.c:937. Reduce an empty prefix before shifting the identifier.
// Compare the replay, including the record for the empty node, with
// advance using the complete table scanner.
func TestKudaEmptyReduction(t *testing.T) {
	tbl := &Tables{
		InitialState: 1, StateCount: 5, TokenCount: 2, DenseLimit: 5,
		Meta: []SymbolMeta{{}, {Visible: true}, {Visible: true}, {Visible: true}}, LexModes: make([]LexMode, 5),
		Dense: [][]uint16{nil, {0, 1, 2, 4}, {0, 2}, {3}, {4}},
		Actions: []ActionEntry{{},
			{Actions: []Action{{Type: ActionReduce, Symbol: 2}}},
			{Actions: []Action{{Type: ActionShift, State: 3}}},
			{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 2}}},
			{Actions: []Action{{Type: ActionAccept}}},
		},
		LexStates: []LexDFAState{
			{Default: -1, EOF: -1, AcceptEnd: true, Trans: []LexTrans{{Lo: 'x', Hi: 'x', Next: 1}, {Lo: '\n', Hi: '\n', Next: 0, Skip: true}, {Lo: ' ', Hi: ' ', Next: 0, Skip: true}}},
			{Default: -1, EOF: -1, AcceptToken: 1},
		},
	}
	tbl.Prepare()
	for _, input := range []string{"\n\n  x ", "x\n", "x ", strings.Repeat("\n", 16) + "x "} {
		src := []byte(input)
		p, err := NewParser(Config{Tables: tbl})
		if err != nil {
			t.Fatal(err)
		}
		ref, err := NewParser(Config{Tables: tbl})
		if err != nil {
			t.Fatal(err)
		}
		var w [burstWords]uint32
		w[0], w[1] = 1, 1
		LrBurst(src, tbl.burstTable, w[:])
		if burstCommitted(w[:]) != burstOutput+3 {
			t.Fatalf("no empty reduction: %x", w[burstOutput:w[0]])
		}
		got, stop := p.Parse(src)
		want, why := ref.ParseWithScan(src, nil, NewTableScan(tbl, src))
		if got == nil || want == nil || stop != "" || why != "" {
			t.Fatalf("%q stopped: %q, %q", input, stop, why)
		}
		var records strings.Builder
		h, n := p.Records(got, &records)
		other, m := ref.Records(want, nil)
		// The accepted root contains the empty node, identifier and EOF.
		if h != other || n != m || n != 4 || p.Stats() != ref.Stats() || p.ArenaDigest(got) != ref.ArenaDigest(want) || p.FastReductions() != ref.FastReductions() {
			t.Log(records.String())
			t.Fatalf("%q: records %x/%d, %x/%d, stats %+v, %+v", input, h, n, other, m, p.Stats(), ref.Stats())
		}
		got.Release()
		want.Release()
	}
}

type burstScanner struct {
	t      *testing.T
	parser *Parser
	calls  int
}

func (*burstScanner) Close() {}

func (s *burstScanner) Scan(src []byte, pos int, row, col uint32, prev []byte, valid []bool, buf []byte, out *ExtScan) bool {
	s.calls++
	if pos >= len(src) || src[pos] != '@' || len(valid) != 1 || !valid[0] {
		s.t.Fatalf("unexpected scanner call at byte %d, valid %v", pos, valid)
	}
	if s.calls == 2 {
		p := s.parser
		if pos != 6 || row != 2 || col != 2 || len(prev) != 1 || prev[0] != 1 ||
			p.ext.cacheLast == 0 || p.ext.cacheLast != p.heads[0].lastExternal || p.cacheAt != 1 {
			s.t.Fatalf("after DFA shift: byte %d (%d,%d), state %v, cache %d/%d at %d", pos, row, col, prev, p.ext.cacheLast, p.heads[0].lastExternal, p.cacheAt)
		}
	}
	buf[0] = byte(s.calls)
	out.Token = Token{Symbol: 2, StartByte: uint32(pos), EndByte: uint32(pos + 1), StartRow: row, EndRow: row, StartCol: col, EndCol: col + 1}
	out.LookaheadEnd = uint32(pos + 2)
	out.StateLen = 1
	return true
}

// C/parser.c:505. The first scanner token supplies a checkpoint for
// the second. Only the intervening identifier may use a burst.
func TestKudaScannerBoundary(t *testing.T) {
	tbl := &Tables{
		InitialState: 1, StateCount: 6, TokenCount: 3, DenseLimit: 6,
		Meta:            make([]SymbolMeta, 4),
		LexModes:        []LexMode{{}, {ExternalLexState: 1}, {}, {ExternalLexState: 1}, {}, {}},
		ExternalSymbols: []Symbol{2}, ExternalLexStates: [][]bool{{false}, {true}},
		Dense: [][]uint16{nil, {0, 0, 1, 5}, {0, 2}, {0, 0, 3}, {4}, {5}},
		Actions: []ActionEntry{{},
			{Actions: []Action{{Type: ActionShift, State: 2}}},
			{Actions: []Action{{Type: ActionShift, State: 3}}},
			{Actions: []Action{{Type: ActionShift, State: 4}}},
			{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 3}}},
			{Actions: []Action{{Type: ActionAccept}}},
		},
		LexStates: []LexDFAState{
			{Default: -1, EOF: -1, AcceptEnd: true, Trans: []LexTrans{{Lo: 'x', Hi: 'x', Next: 1}, {Lo: '\n', Hi: '\n', Next: 0, Skip: true}, {Lo: ' ', Hi: ' ', Next: 0, Skip: true}}},
			{Default: -1, EOF: -1, AcceptToken: 1},
		},
	}
	tbl.Prepare()
	src := []byte("@ \n\n x@")
	var want uint64
	for _, mode := range []string{"reference", "prepared", "replaced"} {
		// The first scanner mode is still current. A replaced mode
		// farther along the DFA path must also prevent stale shifts.
		if mode == "replaced" {
			tbl.LexModes[3].ExternalLexState = 0
			tbl.Prepare()
			tbl.LexModes[3].ExternalLexState = 1
		}
		scanner := &burstScanner{t: t}
		p, err := NewParser(Config{Tables: tbl, Scanner: scanner})
		if err != nil {
			t.Fatal(err)
		}
		scanner.parser = p
		var scan ScanProvider
		if mode == "reference" {
			scan = NewTableScan(tbl, src)
		}
		tree, stop := p.ParseWithScan(src, nil, scan)
		if tree == nil || stop != "" || scanner.calls != 2 {
			t.Fatalf("scanner calls %d, stop %q", scanner.calls, stop)
		}
		hash, n := p.Records(tree, nil)
		tree.Release()
		if mode == "reference" {
			want = hash
		} else if hash != want || n == 0 || !p.ext.active || p.canBurst() != (mode == "prepared") {
			t.Fatalf("%s: records %x/%d, want %x; active %v, burst %v", mode, hash, n, want, p.ext.active, p.canBurst())
		}
	}
}
