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

	done := make(chan portScanResult, 1)
	go func() {
		done <- portScan(sc, sc.Create(), ": term\n", valid)
	}()

	var got portScanResult
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("djot scanner timed out on definition colon input")
	}

	portWantScan(t, "definition-colon", got, true, djotDefaultSymTable[djotTokListMarkerDefinition], 1)
}

// TestDjotScannerCParityTableCellWrap pins parse_table_cell_end: C
// decrements the TABLE_ROW block's uint8 data unconditionally
// (C/src/scanner.c:2090, --top->data), so ending a cell in a row that
// began with data 0 wraps the data byte to 0xFF.
func TestDjotScannerCParityTableCellWrap(t *testing.T) {
	sc := DjotExternalScanner{}
	src := "| a | b |\n"

	type outcome struct {
		row     portScanResult
		cell    portScanResult
		state   []byte
		stateOK bool
	}
	done := make(chan outcome, 1)
	go func() {
		p := sc.Create()
		validRow := make([]bool, djotTokenCount)
		validRow[djotTokTableRowBegin] = true
		row := portScan(sc, p, src, validRow)

		validCell := make([]bool, djotTokenCount)
		validCell[djotTokTableCellEnd] = true
		// Byte 4 is the '|' ending the first cell in "| a | b |\n".
		cell := portScanAt(sc, p, src, 4, validCell)

		var buf [64]byte
		n := sc.Serialize(p, buf[:])
		state := append([]byte(nil), buf[:n]...)
		done <- outcome{row: row, cell: cell, state: state, stateOK: n > 0}
	}()

	var got outcome
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("djot scanner timed out on table cell input")
	}

	if !got.row.ok {
		t.Fatalf("table row begin: got ok=%v, want true", got.row.ok)
	}
	if !got.cell.ok {
		t.Fatalf("table cell end: got ok=%v, want true", got.cell.ok)
	}
	if !got.stateOK || len(got.state) < 5 {
		t.Fatalf("serialized state = %v, want a non-empty state", got.state)
	}
	// Serialize layout: 4 scalar bytes, open-block count, then
	// (type, data) per block (djot_scanner.go Serialize).
	count := int(got.state[4])
	for i := 0; i < count; i++ {
		typIdx := 5 + 2*i
		if typIdx+1 >= len(got.state) {
			t.Fatalf("serialized state %v too short for %d blocks", got.state, count)
		}
		if got.state[typIdx] != byte(djotTableRow) {
			continue
		}
		if data := got.state[typIdx+1]; data != 0xFF {
			t.Fatalf("serialized TABLE_ROW data = %#x, want 0xff", data)
		}
		return
	}
	t.Fatalf("serialized state %v has no TABLE_ROW block", got.state)
}
