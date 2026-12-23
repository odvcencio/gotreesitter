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
	sc := matlabExternalScanner{}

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

// C src/scanner.c:258,270-272: is_digit is computed from the lookahead before
// advancing past '.', so it is false for '.' itself even when the following
// byte (here '5') is a digit.
func TestMatlabScannerCParityLineContinuationDotDigit(t *testing.T) {
	sc := matlabExternalScanner{}
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"dot-digit", "...\n.5", true},
		// Empty input: the main scan skips nothing, entry-delimiter
		// scanning needs skipped != 0 or an identifier, and EOF is
		// neither, so it returns false (C/src/scanner.c:1047-1055).
		{"empty", "", false},
		// Ends at EOF without a final newline, with '.' as the last
		// byte: is_digit is computed from '.' itself, so it is false
		// (C/src/scanner.c:258), and generate_entry_delimiter is set
		// to that false value (C/src/scanner.c:270-272).
		{"eof-dot-no-final-newline", "...\n.", true},
	}

	type outcome struct {
		result   portScanResult
		generate bool
		byte4    byte
		n        int
	}
	done := make(chan []outcome, 1)
	go func() {
		out := make([]outcome, 0, len(cases))
		for _, tc := range cases {
			payload := sc.Create()
			result := portScan(sc, payload, tc.src, matAllValid())
			state := payload.(*matlabState)
			buf := make([]byte, 5)
			n := sc.Serialize(payload, buf)
			out = append(out, outcome{result: result, generate: state.generateEntryDelimiter, byte4: buf[4], n: n})
			sc.Destroy(payload)
		}
		done <- out
	}()

	var got []outcome
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("matlab scanner timed out on line continuation inputs")
	}

	for i, tc := range cases {
		if got[i].result.ok != tc.want {
			t.Errorf("case %s: scan ok = %v, want %v (%+v)", tc.name, got[i].result.ok, tc.want, got[i].result)
			continue
		}
		if !tc.want {
			continue
		}
		if got[i].generate {
			t.Errorf("case %s: generateEntryDelimiter = true, want false after '.'", tc.name)
		}
		if got[i].n != 5 || got[i].byte4 != 0 {
			t.Errorf("case %s: serialized state byte 4 = %d (n=%d), want 0 (n=5)", tc.name, got[i].byte4, got[i].n)
		}
	}
}
