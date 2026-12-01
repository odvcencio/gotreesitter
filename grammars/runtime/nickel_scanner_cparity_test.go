//go:build !grammar_subset || grammar_subset_nickel

package grammarruntime

import "testing"

func TestNickelScannerCParityReproducers(t *testing.T) {
	sc := NickelExternalScanner{}

	t.Run("empty-stack-never-panics-or-underflows", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// MULTSTR_END on empty stack must return false cleanly.
		lexer := newPortParityLexer([]byte(`"%`), 0, 0, 0)
		valid := make([]bool, nickelTokenCount)
		valid[nickelTokMultstrEnd] = true
		if sc.Scan(payload, lexer, valid) {
			t.Fatal("MULTSTR_END on empty stack must return false")
		}

		// INTERPOLATION_START on empty stack must return false cleanly.
		lexer = newPortParityLexer([]byte(`%{`), 0, 0, 0)
		valid = make([]bool, nickelTokenCount)
		valid[nickelTokInterpStart] = true
		if sc.Scan(payload, lexer, valid) {
			t.Fatal("INTERPOLATION_START on empty stack must return false")
		}

		// STR_END on empty stack must not underflow stack length.
		lexer = newPortParityLexer([]byte(`"`), 0, 0, 0)
		valid = make([]bool, nickelTokenCount)
		valid[nickelTokStrEnd] = true
		if !sc.Scan(payload, lexer, valid) {
			t.Fatal("STR_END expected true")
		}
		st := payload.(*nickelState)
		if len(st.expectedPercentCount) != 0 {
			t.Fatalf("stack len = %d, want 0", len(st.expectedPercentCount))
		}
	})

	t.Run("malformed-deserialize-and-max-serialize", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// Declared length larger than buffer must not panic or abort.
		sc.Deserialize(payload, []byte{200, 1, 2, 3})
		st := payload.(*nickelState)
		if len(st.expectedPercentCount) != 3 || st.expectedPercentCount[0] != 1 || st.expectedPercentCount[2] != 3 {
			t.Fatalf("got stack %v, want [1 2 3]", st.expectedPercentCount)
		}

		// 255-element stack serializes to 256 bytes without uint8 overflow.
		st.expectedPercentCount = make([]uint8, 255)
		for i := range st.expectedPercentCount {
			st.expectedPercentCount[i] = uint8(i)
		}
		var buf [1024]byte
		n := sc.Serialize(payload, buf[:])
		if n != 256 || buf[0] != 255 || buf[255] != 254 {
			t.Fatalf("Serialize(255) = len %d buf[0]=%d buf[255]=%d, want 256/255/254", n, buf[0], buf[255])
		}

		// Round-trip deserialize of 256-byte buffer restores all 255 entries.
		sc.Deserialize(payload, buf[:n])
		if len(st.expectedPercentCount) != 255 || st.expectedPercentCount[254] != 254 {
			t.Fatalf("round-trip stack len=%d last=%d", len(st.expectedPercentCount), st.expectedPercentCount[len(st.expectedPercentCount)-1])
		}

		// Empty buffer resets cleanly.
		sc.Deserialize(payload, nil)
		if len(st.expectedPercentCount) != 0 {
			t.Fatalf("empty Deserialize left len=%d", len(st.expectedPercentCount))
		}
	})

	t.Run("empty-input-and-c-locale-space", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		lexer := newPortParityLexer(nil, 0, 0, 0)
		valid := make([]bool, nickelTokenCount)
		valid[nickelTokStrStart] = true
		if sc.Scan(payload, lexer, valid) {
			t.Fatal("empty input must return false")
		}

		// U+00A0 is not C-locale iswspace.
		lexer = newPortParityLexer([]byte("\xc2\xa0\"hi\""), 0, 0, 0)
		if sc.Scan(payload, lexer, valid) {
			t.Fatal("U+00A0 must not be skipped as C-locale whitespace")
		}
	})
}
