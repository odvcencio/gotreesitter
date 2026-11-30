//go:build !grammar_subset || grammar_subset_just

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// TestJustScannerCParityReproducers pins behavior from tree-sitter-just
// 60df3d5b src/scanner.c in the C-faithful mode.
func TestJustScannerCParityReproducers(t *testing.T) {
	sc := JustExternalScanner{}
	allValid := []bool{true, true, true, true, false}

	t.Run("eight-byte-struct-serialization", func(t *testing.T) {
		// C/src/scanner.c:79-83, 107-113: sizeof(Scanner) == 8 bytes.
		p := cFaithfulPayload(sc)
		got := portScan(sc, p, "  echo", []bool{true, false, false, false, false})
		portWantScan(t, "indent", got, true, justDefaultSymTable[justTokIndent], 2)
		var buf [16]byte
		n := sc.Serialize(p, buf[:])
		want := []byte{2, 0, 0, 0, 0, 0, 0, 0}
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("state = %x, want %x", buf[:n], want)
		}
	})

	t.Run("nul-byte-is-not-eof", func(t *testing.T) {
		// C/src/scanner.c:166, 252: lexer->eof(lexer) does not trigger on an interior NUL byte.
		p := cFaithfulPayload(sc)
		got := portScan(sc, p, "\x00a\n", []bool{false, false, false, true, false})
		portWantScan(t, "nul-text", got, true, justDefaultSymTable[justTokText], 2)
	})

	t.Run("empty-and-no-final-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			p := cFaithfulPayload(sc)
			got := portScan(sc, p, "", []bool{false, false, true, false, false})
			portWantScan(t, "empty-eof-newline", got, true, justDefaultSymTable[justTokNewline], 0)
			if got2 := portScan(sc, p, "", []bool{false, false, true, false, false}); got2.ok {
				t.Errorf("second EOF newline unexpectedly matched %+v", got2)
			}

			p2 := cFaithfulPayload(sc)
			got3 := portScan(sc, p2, "echo hi", allValid)
			portWantScan(t, "no-newline-text", got3, true, justDefaultSymTable[justTokText], 7)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("just scanner timed out on empty or no-newline input")
		}
	})
}
