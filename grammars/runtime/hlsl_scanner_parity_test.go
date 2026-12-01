//go:build !grammar_subset || grammar_subset_hlsl

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// TestHlslScannerParityReproducers pins C/src/scanner.c:26-143 behavior for
// HLSL raw string literals in C-faithful mode and verifies empty and
// no-final-newline inputs terminate promptly.
func TestHlslScannerParityReproducers(t *testing.T) {
	sc := HlslExternalScanner{}
	delim := []bool{true, false}
	content := []bool{false, true}
	le := func(cs ...rune) []byte {
		var b []byte
		for _, c := range cs {
			b = append(b, byte(c), byte(c>>8), byte(c>>16), byte(c>>24))
		}
		return b
	}
	for _, tc := range []struct {
		name, src string
		valid     []bool
		state     []byte
		found     bool
		end       uint32
		after     []byte
	}{
		{"state-layout", "ab(", delim, nil, true, 2, le('a', 'b')},
		{"nul-in-delimiter", "a\x00b(", delim, nil, true, 3, le('a', 0, 'b')},
		{"nbsp-in-delimiter", "a\u00a0(", delim, nil, true, 3, le('a', 0xa0)},
		{"vt-ends-delimiter", "a\v(", delim, nil, false, 1, le('a')},
		{"failed-opening-keeps-partial", "ab c(", delim, nil, false, 2, le('a', 'b')},
		{"failed-at-eof-keeps-partial", "ab", delim, nil, false, 2, le('a', 'b')},
		{"empty-delimiter-fails-empty", "(", delim, nil, false, 0, nil},
		{"failed-closing-keeps-state", "ax", delim, le('a', 'b'), false, 1, le('a', 'b')},
		{"closing-resets", "ab\"", delim, le('a', 'b'), true, 2, nil},
		{"nul-in-content", "a\x00b)x\"", content, le('x'), true, 3, le('x')},
		{"eof-ends-content", "ab", content, le('x'), true, 2, le('x')},
		{"error-recovery-both-valid", "ab(", []bool{true, true}, nil, false, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := cFaithfulPayload(sc)
			sc.Deserialize(p, tc.state)
			lx := newPortParityLexer([]byte(tc.src), 0, 0, 0)
			portInstallObserver(lx)
			r := portObserve(lx, sc.Scan(p, lx, tc.valid))
			if r.ok != tc.found {
				t.Fatalf("found=%v, want %v", r.ok, tc.found)
			}
			if tc.found && r.end != tc.end {
				t.Errorf("end=%d, want %d", r.end, tc.end)
			}
			if !tc.found && r.pos != int(tc.end) {
				t.Errorf("cursor=%d, want %d", r.pos, tc.end)
			}
			buf := make([]byte, 1024)
			if got := buf[:sc.Serialize(p, buf)]; !bytes.Equal(got, tc.after) {
				t.Errorf("state=%x, want %x", got, tc.after)
			}
		})
	}

	t.Run("empty-and-no-final-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, src := range []string{"", "delim", "unterminated raw content", "a\x00b"} {
				for _, valid := range [][]bool{delim, content} {
					p := cFaithfulPayload(sc)
					lx := newPortParityLexer([]byte(src), 0, 0, 0)
					portInstallObserver(lx)
					_ = sc.Scan(p, lx, valid)
				}
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("hlsl scanner timed out on empty or no-final-newline input")
		}
	})
}
