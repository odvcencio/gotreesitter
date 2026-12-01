//go:build !grammar_subset || grammar_subset_arduino

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// TestArduinoScannerCParityReproducers pins behavior from tree-sitter-arduino
// 11dd46c9 src/scanner.c in the C-faithful mode.
func TestArduinoScannerCParityReproducers(t *testing.T) {
	sc := ArduinoExternalScanner{}
	delim := []bool{true, false}
	content := []bool{false, true}

	le := func(cs ...rune) []byte {
		var b []byte
		for _, c := range cs {
			b = append(b, byte(c), byte(c>>8), byte(c>>16), byte(c>>24))
		}
		return b
	}

	t.Run("delimiter-and-nul-and-c-locale-space", func(t *testing.T) {
		// C/src/scanner.c:43-55, 125-133: 4-byte LE wchar_t layout, NUL is allowed
		// in delimiter, U+00A0 is not C-locale iswspace, \v ends delimiter with partial state kept.
		p := cFaithfulPayload(sc)
		got := portScan(sc, p, "a\x00\u00a0(", delim)
		portWantScan(t, "delim", got, true, arduinoDefaultSymTable[arduinoTokRawStringDelimiter], 4)
		var buf [64]byte
		n := sc.Serialize(p, buf[:])
		if want := le('a', 0, 0xa0); !bytes.Equal(buf[:n], want) {
			t.Fatalf("state = %x, want %x", buf[:n], want)
		}

		p2 := cFaithfulPayload(sc)
		got2 := portScan(sc, p2, "a\v(", delim)
		if got2.ok {
			t.Fatalf("vertical tab delimiter unexpectedly matched %+v", got2)
		}
		n2 := sc.Serialize(p2, buf[:])
		if want := le('a'); !bytes.Equal(buf[:n2], want) {
			t.Fatalf("partial state = %x, want %x", buf[:n2], want)
		}
	})

	t.Run("content-nul-and-empty-and-no-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			p := cFaithfulPayload(sc)
			sc.Deserialize(p, le('x'))
			got := portScan(sc, p, "a\x00b)x\"", content)
			portWantScan(t, "nul-in-content", got, true, arduinoDefaultSymTable[arduinoTokRawStringContent], 3)

			p2 := cFaithfulPayload(sc)
			if r := portScan(sc, p2, "", delim); r.ok {
				t.Errorf("empty delim unexpectedly matched %+v", r)
			}
			gotEOF := portScan(sc, p2, "", content)
			portWantScan(t, "empty-content", gotEOF, true, arduinoDefaultSymTable[arduinoTokRawStringContent], 0)

			p3 := cFaithfulPayload(sc)
			sc.Deserialize(p3, le('x'))
			gotNoNL := portScan(sc, p3, "abc", content)
			portWantScan(t, "no-newline-content", gotNoNL, true, arduinoDefaultSymTable[arduinoTokRawStringContent], 3)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("arduino scanner timed out on empty or no-newline input")
		}
	})
}
