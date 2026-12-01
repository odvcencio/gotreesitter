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
		p := cFaithfulPayload(sc)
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
		p := cFaithfulPayload(sc)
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
			p := cFaithfulPayload(sc)
			got := portScan(sc, p, "", valid)
			portWantScan(t, "empty", got, true, djotDefaultSymTable[djotTokEOFOrNewline], 0)

			p2 := cFaithfulPayload(sc)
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
		p := cFaithfulPayload(sc)
		sc.Deserialize(p, []byte{1, 2})
		var buf [64]byte
		if n := sc.Serialize(p, buf[:]); n != 5 {
			t.Fatalf("serialize len after short deserialize = %d, want 5", n)
		}
	})
}
