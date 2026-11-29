//go:build !grammar_subset || grammar_subset_matlab

package grammarruntime

import (
	"testing"
	"time"
)

func matAllValid() []bool {
	v := make([]bool, matTokenCount)
	for i := range v {
		v[i] = true
	}
	return v
}

// Reproducers from the pinned C scanner (acristoffers/tree-sitter-matlab 574dde56,
// src/scanner.c). The expected results follow the C code and the scandiff runs.
func TestMatlabScannerCParityReproducers(t *testing.T) {
	sc := MatlabExternalScanner{}

	t.Run("non-ascii-space-is-not-white-space", func(t *testing.T) {
		// scanner.c:145 iswspace: false for U+00A0 in the oracle. The entry
		// delimiter is found at byte 2 (after the newline's following byte
		// is not skipped), not after the no-break space at byte 4.
		r := portScanAt(sc, sc.Create(), "\n  ", 1, matAllValid())
		if !r.ok || r.end != 2 {
			t.Fatalf("found=%v end=%d, want found with end 2", r.ok, r.end)
		}
	})

	t.Run("deserialize-other-length-keeps-state", func(t *testing.T) {
		// scanner.c:198: only a length of exactly 5 is read.
		p := &matlabState{isInsideCommand: true, stringDelimiter: '"'}
		sc.Deserialize(p, []byte{1, 2, 3})
		if !p.isInsideCommand || p.stringDelimiter != '"' {
			t.Fatalf("state = %+v, want it unchanged", *p)
		}
		sc.Deserialize(p, []byte{0, 0, 0, 0xFF, 1})
		if p.isInsideCommand || p.stringDelimiter != -1 || !p.generateEntryDelimiter {
			t.Fatalf("state = %+v, want char delimiter -1 and entry delimiter set", *p)
		}
	})

	t.Run("state-round-trip", func(t *testing.T) {
		p := &matlabState{isInsideCommand: true, lineContinuation: true, isShellEscape: true, stringDelimiter: '\'', generateEntryDelimiter: true}
		buf := make([]byte, 8)
		if n := sc.Serialize(p, buf); n != 5 {
			t.Fatalf("Serialize length = %d, want 5", n)
		}
		q := &matlabState{}
		sc.Deserialize(q, buf[:5])
		if *q != *p {
			t.Fatalf("round trip = %+v, want %+v", *q, *p)
		}
	})

	t.Run("empty-and-unterminated-input", func(t *testing.T) {
		for _, src := range []string{"", "%", "%{", "'abc", "\"abc", "cmd arg", "x = [1 2", "...", "! ls"} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				for _, st := range []matlabState{{}, {isInsideCommand: true}, {stringDelimiter: '\''}, {stringDelimiter: '"'}, {isInsideCommand: true, isShellEscape: true}} {
					st := st
					portScan(sc, &st, src, matAllValid())
				}
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("scan of %q did not finish", src)
			}
		}
	})
}
