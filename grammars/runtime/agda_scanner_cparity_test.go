//go:build !grammar_subset || grammar_subset_agda

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// TestAgdaScannerCParityReproducers pins behavior from tree-sitter-agda
// e8d47a69 src/scanner.c (144-294) in the C-faithful mode.
func TestAgdaScannerCParityReproducers(t *testing.T) {
	sc := AgdaExternalScanner{}
	allValid := []bool{true, true, true}

	t.Run("indent-and-serialize-layout", func(t *testing.T) {
		// C/src/scanner.c:177-188, 232-250: 1 byte queued_dedent_count +
		// little-endian uint16 per indent entry (starting with 0).
		p := cFaithfulPayload(sc)
		got := portScan(sc, p, "\n  x", allValid)
		portWantScan(t, "indent", got, true, agdaDefaultSymTable[agdaTokIndent], 3)
		var buf [32]byte
		n := sc.Serialize(p, buf[:])
		want := []byte{0, 0, 0, 2, 0}
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("state = %x, want %x", buf[:n], want)
		}
	})

	t.Run("dedent-queues-newline-and-multi-dedent", func(t *testing.T) {
		// C/src/scanner.c:204-229: non-newline dedent pops inner indents,
		// queues DEDENT+NEWLINE, and increments queued_dedent_count for extra pops.
		p := cFaithfulPayload(sc)
		// Initial state: queued=0, indents=[0, 2, 4]
		sc.Deserialize(p, []byte{0, 0, 0, 2, 0, 4, 0})

		// Column 0 without skipped newline: pops 4, pops 2 (queued=1), enqueues DEDENT, NEWLINE.
		got1 := portScan(sc, p, "x", allValid)
		portWantScan(t, "dedent-1", got1, true, agdaDefaultSymTable[agdaTokDedent], 0)

		// Next scan pops queued NEWLINE without consulting input or valid_symbols.
		got2 := portScan(sc, p, "x", []bool{false, false, false})
		portWantScan(t, "queued-newline", got2, true, agdaDefaultSymTable[agdaTokNewline], 0)

		// Next scan consumes queued_dedent_count -> DEDENT.
		got3 := portScan(sc, p, "x", allValid)
		portWantScan(t, "dedent-2", got3, true, agdaDefaultSymTable[agdaTokDedent], 0)
	})

	t.Run("eof-vs-nul-byte", func(t *testing.T) {
		// C/src/scanner.c:166: only lexer->eof(lexer) takes the EOF branch;
		// a NUL byte inside input takes the non-EOF column branch.
		p := cFaithfulPayload(sc)
		valid := []bool{true, false, false}
		gotNul := portScan(sc, p, "\x00", valid)
		if gotNul.ok {
			t.Fatalf("NUL byte at col 0 unexpectedly matched %+v", gotNul)
		}
		gotEOF := portScan(sc, p, "", valid)
		portWantScan(t, "empty-eof", gotEOF, true, agdaDefaultSymTable[agdaTokNewline], 0)
	})

	t.Run("empty-and-no-final-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			p := cFaithfulPayload(sc)
			got := portScan(sc, p, "", allValid)
			portWantScan(t, "empty", got, true, agdaDefaultSymTable[agdaTokNewline], 0)

			p2 := cFaithfulPayload(sc)
			got2 := portScanAt(sc, p2, "foo", 3, allValid)
			portWantScan(t, "no-newline-eof", got2, true, agdaDefaultSymTable[agdaTokNewline], 3)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("agda scanner timed out on empty or no-newline input")
		}
	})
}
