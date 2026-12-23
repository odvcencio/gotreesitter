//go:build !grammar_subset || grammar_subset_djot

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// TestDjotScannerCParityReproducers pins behavior from tree-sitter-djot 74fac1f5
// src/scanner.c that differed in the earlier Go port.
func TestDjotScannerCParityReproducers(t *testing.T) {
	sc := djotExternalScanner{}

	t.Run("nul-byte-is-not-eof", func(t *testing.T) {
		// C/src/scanner.c:3133: EOF_OR_NEWLINE requires lexer->eof(lexer),
		// not a NUL byte inside the input.
		p := sc.Create()
		valid := make([]bool, djotTokenCount)
		valid[djotTokEOFOrNewline] = true
		got := portScanAt(sc, p, "\xff\x00", 1, valid)
		if got.ok {
			t.Fatalf("NUL byte matched %+v, want false", got)
		}
	})

	t.Run("square-bracket-fallback-emits-mark-begin", func(t *testing.T) {
		// C/src/scanner.c:2778-2829: in fallback mode, SQUARE_BRACKET_SPAN
		// updates lookahead flags and still emits SQUARE_BRACKET_SPAN_MARK_BEGIN.
		p := sc.Create()
		valid := make([]bool, djotTokenCount)
		valid[djotTokSquareBracketSpanMarkBegin] = true
		valid[djotTokInFallback] = true
		got := portScanAt(sc, p, "\n", 1, valid)
		portWantScan(t, "sq-fallback", got, true, djotDefaultSymTable[djotTokSquareBracketSpanMarkBegin], 1)
	})

	t.Run("empty-and-no-final-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			valid := make([]bool, djotTokenCount)
			valid[djotTokEOFOrNewline] = true
			p := sc.Create()
			got := portScan(sc, p, "", valid)
			portWantScan(t, "empty", got, true, djotDefaultSymTable[djotTokEOFOrNewline], 0)

			p2 := sc.Create()
			got2 := portScanAt(sc, p2, "hello", 5, valid)
			portWantScan(t, "no-newline-eof", got2, true, djotDefaultSymTable[djotTokEOFOrNewline], 5)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("djot scanner timed out on empty or no-newline input")
		}
	})

	t.Run("short-deserialize-buffer-safe", func(t *testing.T) {
		p := sc.Create()
		sc.Deserialize(p, []byte{1, 2})
		var buf [64]byte
		if n := sc.Serialize(p, buf[:]); n != 5 {
			t.Fatalf("serialize len after short deserialize = %d, want 5", n)
		}
	})
}

// TestDjotScannerCParityDefinitionColon pins parse_colon: C scans the
// ':' and marks the end without consuming the following space
// (C/src/scanner.c:1738-1742), so the definition marker ends at byte 1.
func TestDjotScannerCParityDefinitionColon(t *testing.T) {
	sc := djotExternalScanner{}
	valid := make([]bool, djotTokenCount)
	valid[djotTokListMarkerDefinition] = true

	cases := []struct {
		name string
		src  string
		want bool
		end  uint32
	}{
		{"definition-colon", ": term\n", true, 1},
		// Empty input: parse_colon is only entered on ':'
		// (C/src/scanner.c:2977) and EOF is not one, so false.
		{"empty", "", false, 0},
		// Ends at EOF without a final newline: after ':' the lookahead
		// is ' ', so C marks the end at byte 1 without consuming the
		// space (C/src/scanner.c:1736-1744), so true with end 1.
		{"eof-no-final-newline", ": ", true, 1},
	}

	done := make(chan []portScanResult, 1)
	go func() {
		out := make([]portScanResult, 0, len(cases))
		for _, tc := range cases {
			out = append(out, portScan(sc, sc.Create(), tc.src, valid))
		}
		done <- out
	}()

	var got []portScanResult
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("djot scanner timed out on definition colon input")
	}

	for i, tc := range cases {
		if got[i].ok != tc.want {
			t.Errorf("case %s: got ok=%v, want %v", tc.name, got[i].ok, tc.want)
			continue
		}
		if tc.want {
			portWantScan(t, tc.name, got[i], true, djotDefaultSymTable[djotTokListMarkerDefinition], tc.end)
		}
	}
}

// TestDjotScannerCParityTableCellWrap pins parse_table_cell_end: C
// decrements the TABLE_ROW block's uint8 data unconditionally
// (C/src/scanner.c:2090, --top->data), so ending a cell in a row that
// began with data 0 wraps the data byte to 0xFF.
func TestDjotScannerCParityTableCellWrap(t *testing.T) {
	sc := djotExternalScanner{}
	src := "| a | b |\n"

	type outcome struct {
		row            portScanResult
		cell           portScanResult
		state          []byte
		stateOK        bool
		emptyRowOK     bool
		noNewlineRowOK bool
		eofCell        portScanResult
		eofState       []byte
		eofStateOK     bool
	}
	done := make(chan outcome, 1)
	go func() {
		validRow := make([]bool, djotTokenCount)
		validRow[djotTokTableRowBegin] = true
		validCell := make([]bool, djotTokenCount)
		validCell[djotTokTableCellEnd] = true

		p := sc.Create()
		row := portScan(sc, p, src, validRow)

		// Byte 4 is the '|' ending the first cell in "| a | b |\n".
		cell := portScanAt(sc, p, src, 4, validCell)

		var buf [64]byte
		n := sc.Serialize(p, buf[:])
		state := append([]byte(nil), buf[:n]...)

		// Empty input: parse_table_begin requires '|' as the first
		// byte (C/src/scanner.c:2037-2039); EOF is not '|', so false.
		emptyRowOK := portScan(sc, sc.Create(), "", validRow).ok

		// No final newline: scan_table_row requires a newline after
		// the row's cells (C/src/scanner.c:2008-2011), so a row ending
		// at EOF without '\n' is not a row begin: false. The wrap
		// itself therefore cannot be reached from such a row begin.
		noNewlineRowOK := portScan(sc, sc.Create(), "| a | b |", validRow).ok

		// Cell end at EOF: begin a row as above, then scan the cell
		// end at the last byte of "| a |" (the cell-ending '|' is the
		// final byte, no following content or newline).
		// parse_table_cell_end only needs that '|' and decrements the
		// data byte unconditionally (C/src/scanner.c:2076-2092), so
		// it returns true and the data wraps 0 -> 0xFF at EOF too.
		p2 := sc.Create()
		_ = portScan(sc, p2, src, validRow)
		eofCell := portScanAt(sc, p2, "| a |", 4, validCell)
		var buf2 [64]byte
		n2 := sc.Serialize(p2, buf2[:])
		eofState := append([]byte(nil), buf2[:n2]...)

		done <- outcome{
			row: row, cell: cell, state: state, stateOK: n > 0,
			emptyRowOK: emptyRowOK, noNewlineRowOK: noNewlineRowOK,
			eofCell: eofCell, eofState: eofState, eofStateOK: n2 > 0,
		}
	}()

	var got outcome
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("djot scanner timed out on table cell input")
	}

	if got.emptyRowOK {
		t.Fatalf("empty input: table row begin got ok=true, want false")
	}
	if got.noNewlineRowOK {
		t.Fatalf("row without final newline ending at EOF: table row begin got ok=true, want false")
	}
	if !got.row.ok {
		t.Fatalf("table row begin: got ok=%v, want true", got.row.ok)
	}
	if !got.cell.ok {
		t.Fatalf("table cell end: got ok=%v, want true", got.cell.ok)
	}
	if !got.eofCell.ok {
		t.Fatalf("table cell end at EOF: got ok=%v, want true", got.eofCell.ok)
	}
	if !got.stateOK || len(got.state) < 5 {
		t.Fatalf("serialized state = %v, want a non-empty state", got.state)
	}
	if !got.eofStateOK || len(got.eofState) < 5 {
		t.Fatalf("serialized state after cell end at EOF = %v, want a non-empty state", got.eofState)
	}
	// Serialize layout: 4 scalar bytes, open-block count, then
	// (type, data) per block (djot_scanner.go Serialize).
	checkWrap := func(label string, state []byte) {
		count := int(state[4])
		for i := 0; i < count; i++ {
			typIdx := 5 + 2*i
			if typIdx+1 >= len(state) {
				t.Fatalf("%s: serialized state %v too short for %d blocks", label, state, count)
			}
			if state[typIdx] != byte(djotTableRow) {
				continue
			}
			if data := state[typIdx+1]; data != 0xFF {
				t.Fatalf("%s: serialized TABLE_ROW data = %#x, want 0xff", label, data)
			}
			return
		}
		t.Fatalf("%s: serialized state %v has no TABLE_ROW block", label, state)
	}
	checkWrap("table cell end", got.state)
	checkWrap("table cell end at EOF", got.eofState)
}

func djotL7ValidMask(toks ...int) []bool {
	v := make([]bool, djotTokenCount)
	for _, tok := range toks {
		v[tok] = true
	}
	return v
}

func djotL7ScanAt(t *testing.T, sc djotExternalScanner, payload any, src string, pos int, valid []bool) portScanResult {
	t.Helper()
	done := make(chan portScanResult, 1)
	go func() { done <- portScanAt(sc, payload, src, pos, valid) }()
	select {
	case got := <-done:
		return got
	case <-time.After(10 * time.Second):
		t.Fatalf("djot scan of %q at %d did not finish within 10s", src, pos)
		return portScanResult{}
	}
}

func djotL7State(t *testing.T, payload any) *djotScannerState {
	t.Helper()
	st, ok := payload.(*djotScannerState)
	if !ok {
		t.Fatalf("payload is %T, want *djotScannerState", payload)
	}
	return st
}

func djotL7Serialize(t *testing.T, sc djotExternalScanner, payload any) []byte {
	t.Helper()
	buf := make([]byte, 64)
	n := sc.Serialize(payload, buf)
	return append([]byte(nil), buf[:n]...)
}

// TestDjotDefinitionMarkerSpan: C/src/scanner.c:1734-1745 marks the
// definition marker at the colon, leaving the following space unconsumed.
func TestDjotDefinitionMarkerSpan(t *testing.T) {
	sc := djotExternalScanner{}
	valid := djotL7ValidMask(djotTokListMarkerDefinition)

	if got := djotL7ScanAt(t, sc, sc.Create(), "", 0, valid); got.ok {
		t.Errorf("empty input: Scan returned true, want false")
	}

	for _, src := range []string{": x", ": ", ":  x"} {
		payload := sc.Create()
		got := djotL7ScanAt(t, sc, payload, src, 0, valid)
		portWantScan(t, src, got, true, djotDefaultSymTable[djotTokListMarkerDefinition], 1)
		if got.start != 0 || got.end != 1 || got.pos != 1 {
			t.Errorf("%q span start/end/cursor = %d/%d/%d, want 0/1/1", src, got.start, got.end, got.pos)
		}
		st := djotL7State(t, payload)
		if len(st.openBlocks) != 1 || st.openBlocks[0].blockType != djotListDefinition || st.openBlocks[0].data != 1 {
			t.Errorf("%q openBlocks = %+v, want one djotListDefinition with data 1", src, st.openBlocks)
		}
	}

	payload := sc.Create()
	if got := djotL7ScanAt(t, sc, payload, ":x", 0, valid); got.ok {
		t.Errorf("%q: Scan returned %v (%+v), want false", ":x", got.ok, got)
	}
}

// TestDjotTableCellStateUnderflow: C/src/scanner.c:2055,2076-2094,3184
// decrements the uint8 table-row data unconditionally, wrapping 0 to 255.
func TestDjotTableCellStateUnderflow(t *testing.T) {
	sc := djotExternalScanner{}
	src := "|x|y|\n"

	if got := djotL7ScanAt(t, sc, sc.Create(), "", 0, djotL7ValidMask(djotTokTableRowBegin)); got.ok {
		t.Errorf("empty input: Scan returned true, want false")
	}

	payload := sc.Create()
	got := djotL7ScanAt(t, sc, payload, src, 0, djotL7ValidMask(djotTokTableRowBegin))
	portWantScan(t, "row-begin", got, true, djotDefaultSymTable[djotTokTableRowBegin], 1)

	cases := []struct {
		name string
		pos  int
		end  uint32
		data byte
	}{
		{"first-cell-end", 2, 3, 0xff},
		{"second-cell-end", 4, 5, 0xfe},
	}
	for _, tc := range cases {
		got := djotL7ScanAt(t, sc, payload, src, tc.pos, djotL7ValidMask(djotTokTableCellEnd))
		portWantScan(t, tc.name, got, true, djotDefaultSymTable[djotTokTableCellEnd], tc.end)
		if got.pos != int(tc.end) {
			t.Errorf("%s: cursor = %d, want %d", tc.name, got.pos, tc.end)
		}
		want := []byte{0, 0, 0, 0, 1, byte(djotTableRow), tc.data}
		if state := djotL7Serialize(t, sc, payload); !bytes.Equal(state, want) {
			t.Errorf("%s: serialized state = %v, want %v", tc.name, state, want)
		}
	}

	got = djotL7ScanAt(t, sc, payload, src, 5, djotL7ValidMask(djotTokTableRowEndNewline))
	portWantScan(t, "row-end-newline", got, true, djotDefaultSymTable[djotTokTableRowEndNewline], 6)
	if st := djotL7State(t, payload); len(st.openBlocks) != 0 {
		t.Errorf("after row-end-newline: openBlocks = %+v, want none", st.openBlocks)
	}
	if state := djotL7Serialize(t, sc, payload); !bytes.Equal(state, []byte{0, 0, 0, 0, 0}) {
		t.Errorf("after row-end-newline: serialized state = %v, want [0 0 0 0 0]", state)
	}
}

// TestDjotMissingQuoteLevelCloseState: C/src/scanner.c:445-453,490-515,
// 903-917,2951-2956. With no block at the requested level, close_blocks
// still does blocks_to_close += count-1, i.e. 0+0-1 wraps to 255.
func TestDjotMissingQuoteLevelCloseState(t *testing.T) {
	sc := djotExternalScanner{}
	valid := djotL7ValidMask(djotTokBlockClose)

	if got := djotL7ScanAt(t, sc, sc.Create(), "", 0, valid); got.ok {
		t.Errorf("empty input: Scan returned true, want false")
	}

	payload := sc.Create()
	sc.Deserialize(payload, []byte{0, 0, 0, 0, 1, 0, 2})
	st := djotL7State(t, payload)
	if len(st.openBlocks) != 1 || st.openBlocks[0].blockType != djotBlockQuote || st.openBlocks[0].data != 2 {
		t.Fatalf("restored openBlocks = %+v, want one djotBlockQuote with data 2", st.openBlocks)
	}

	got := djotL7ScanAt(t, sc, payload, "x", 0, valid)
	portWantScan(t, "missing-level-close", got, true, djotDefaultSymTable[djotTokBlockClose], 0)
	if got.start != 0 || got.pos != 0 {
		t.Errorf("missing-level-close span start/cursor = %d/%d, want 0/0", got.start, got.pos)
	}
	if state := djotL7Serialize(t, sc, payload); !bytes.Equal(state, []byte{0xff, 0, 0, 0, 0}) {
		t.Errorf("after missing-level-close: serialized state = %v, want [255 0 0 0 0]", state)
	}

	// The next scan sees a nonzero pending count with an empty block stack
	// and returns the ignored token, matching the C fallback branch.
	got = djotL7ScanAt(t, sc, payload, "x", 0, valid)
	portWantScan(t, "following-scan", got, true, djotDefaultSymTable[djotTokIgnored], 0)

	// Matching one-block control: count 1 leaves the pending count at 0.
	onePayload := sc.Create()
	sc.Deserialize(onePayload, []byte{0, 0, 0, 0, 1, byte(djotBlockQuote), 1})
	got = djotL7ScanAt(t, sc, onePayload, "x", 0, valid)
	portWantScan(t, "one-block-close", got, true, djotDefaultSymTable[djotTokBlockClose], 0)
	if state := djotL7Serialize(t, sc, onePayload); !bytes.Equal(state, []byte{0, 0, 0, 0, 0}) {
		t.Errorf("one-block-close: serialized state = %v, want [0 0 0 0 0]", state)
	}
	if got := djotL7ScanAt(t, sc, onePayload, "x", 0, valid); got.ok {
		t.Errorf("one-block-close following scan: Scan returned true, want false")
	}

	// Multiple-block control: count 2 sets the pending count to 1.
	multiPayload := sc.Create()
	sc.Deserialize(multiPayload, []byte{0, 0, 0, 0, 2, byte(djotBlockQuote), 1, byte(djotBlockQuote), 2})
	got = djotL7ScanAt(t, sc, multiPayload, "x", 0, valid)
	portWantScan(t, "multi-block-close", got, true, djotDefaultSymTable[djotTokBlockClose], 0)
	want := []byte{1, 0, 0, 0, 1, byte(djotBlockQuote), 1}
	if state := djotL7Serialize(t, sc, multiPayload); !bytes.Equal(state, want) {
		t.Errorf("multi-block-close: serialized state = %v, want %v", state, want)
	}
}

// TestDjotOrderedListCharacterWidth: C/src/scanner.c:946-984,1018-1025,
// 1181-1192. The candidate char is narrowed to C char before classification,
// while the punctuation and space checks use the full lookahead.
func TestDjotOrderedListCharacterWidth(t *testing.T) {
	sc := djotExternalScanner{}

	if got := djotL7ScanAt(t, sc, sc.Create(), "", 0, djotL7ValidMask(djotTokListMarkerDecimalPeriod)); got.ok {
		t.Errorf("empty input: Scan returned true, want false")
	}

	cases := []struct {
		name      string
		src       string
		tok       int
		accept    bool
		end       uint32
		wantBlock djotBlockType
	}{
		{"dotless-i-decimal-period", "\u0131. x", djotTokListMarkerDecimalPeriod, true, 4, djotListDecimalPeriod},
		{"s-caron-lower-alpha-period", "\u0161. x", djotTokListMarkerLowerAlphaPeriod, true, 4, djotListLowerAlphaPeriod},
		{"u-tilde-lower-roman-period", "\u0169. x", djotTokListMarkerLowerRomanPeriod, true, 4, djotListLowerRomanPeriod},
		{"ascii-decimal-period", "1. x", djotTokListMarkerDecimalPeriod, true, 3, djotListDecimalPeriod},
		{"multibyte-period-punctuation-rejected", "1\u012e x", djotTokListMarkerDecimalPeriod, false, 0, 0},
		{"nonmatching-char", "\u00e9. x", djotTokListMarkerDecimalPeriod, false, 0, 0},
		{"unterminated-marker", "1.", djotTokListMarkerDecimalPeriod, false, 0, 0},
	}
	for _, tc := range cases {
		payload := sc.Create()
		got := djotL7ScanAt(t, sc, payload, tc.src, 0, djotL7ValidMask(tc.tok))
		if !tc.accept {
			if got.ok {
				t.Errorf("%s (%q): Scan returned true (%+v), want false", tc.name, tc.src, got)
			}
			continue
		}
		portWantScan(t, tc.name, got, true, djotDefaultSymTable[tc.tok], tc.end)
		if got.start != 0 || got.pos != int(tc.end) {
			t.Errorf("%s: start/cursor = %d/%d, want 0/%d", tc.name, got.start, got.pos, tc.end)
		}
		st := djotL7State(t, payload)
		if len(st.openBlocks) != 1 || st.openBlocks[0].blockType != tc.wantBlock || st.openBlocks[0].data != 1 {
			t.Errorf("%s: openBlocks = %+v, want one block of type %d with data 1", tc.name, st.openBlocks, tc.wantBlock)
		}
	}
}
