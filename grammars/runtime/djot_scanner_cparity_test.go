//go:build !grammar_subset || grammar_subset_djot

package grammarruntime

import (
	"testing"
	"time"
)

// TestDjotScannerCParityReproducers pins behavior from tree-sitter-djot 74fac1f5
// src/scanner.c that differed in the earlier Go port.
func TestDjotScannerCParityReproducers(t *testing.T) {
	sc := DjotExternalScanner{}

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
	sc := DjotExternalScanner{}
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
	sc := DjotExternalScanner{}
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
