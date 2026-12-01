//go:build !grammar_subset || grammar_subset_rst

package grammarruntime

import "testing"

func TestRstScannerCParityReproducers(t *testing.T) {
	sc := RstExternalScanner{}

	t.Run("serialize-deserialize-4byte-le-roundtrip", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)
		st := payload.(*rstScannerState)
		want := []int{2, 4, 8, 300, 1024}
		for _, v := range want {
			st.push(v)
		}

		var buf [1024]byte
		n := sc.Serialize(payload, buf[:])
		if n != len(want)*4 {
			t.Fatalf("Serialize returned %d bytes, want %d", n, len(want)*4)
		}

		// Snapshot buffer to verify Deserialize never mutates/corrupts input.
		snapshot := append([]byte(nil), buf[:n]...)

		payload2 := sc.Create()
		defer sc.Destroy(payload2)
		sc.Deserialize(payload2, buf[:n])
		st2 := payload2.(*rstScannerState)
		if len(st2.indentStack) != len(want) {
			t.Fatalf("restored len = %d, want %d", len(st2.indentStack), len(want))
		}
		for i, w := range want {
			if st2.indentStack[i] != w {
				t.Fatalf("indentStack[%d] = %d, want %d", i, st2.indentStack[i], w)
			}
		}
		for i := range snapshot {
			if buf[i] != snapshot[i] {
				t.Fatalf("Deserialize mutated input buffer at byte %d", i)
			}
		}
	})

	t.Run("deserialize-caps-at-stack-max-and-resets-on-empty", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// Oversized buffer caps cleanly at rstStackMax (99).
		big := make([]byte, (rstStackMax+20)*4)
		for i := 0; i < rstStackMax+20; i++ {
			big[i*4] = byte(i + 1)
		}
		sc.Deserialize(payload, big)
		st := payload.(*rstScannerState)
		if len(st.indentStack) != rstStackMax {
			t.Fatalf("restored len = %d, want %d", len(st.indentStack), rstStackMax)
		}

		// Short (<4 bytes) or empty buffer resets stack cleanly.
		sc.Deserialize(payload, []byte{1, 2, 3})
		if len(st.indentStack) != 0 {
			t.Fatalf("short Deserialize left len = %d, want 0", len(st.indentStack))
		}
		sc.Deserialize(payload, nil)
		if len(st.indentStack) != 0 {
			t.Fatalf("empty Deserialize left len = %d, want 0", len(st.indentStack))
		}
	})

	t.Run("empty-and-no-newline-dedent", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)
		st := payload.(*rstScannerState)
		st.push(4)

		lexer := newPortParityLexer(nil, 0, 0, 0)
		valid := make([]bool, rstTokenCount)
		valid[rstTokDedent] = true
		if !sc.Scan(payload, lexer, valid) {
			t.Fatal("expected DEDENT at EOF when indent stack is non-empty")
		}
		tok, ok := portParityLexerToken(lexer)
		if !ok || tok.Symbol != rstDefaultSymTable[rstTokDedent] {
			t.Fatalf("got tok=%+v ok=%v, want DEDENT", tok, ok)
		}
		if len(st.indentStack) != 0 {
			t.Fatalf("indent stack not popped on EOF DEDENT: %v", st.indentStack)
		}
	})

	t.Run("lone-colon-returns-false-when-literal-block-mark-valid", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)
		lexer := newPortParityLexer([]byte(": module"), 0, 0, 0)
		valid := make([]bool, rstTokenCount)
		valid[rstTokLiteralIndented] = true
		valid[rstTokLiteralQuoted] = true
		valid[rstTokText] = true
		if sc.Scan(payload, lexer, valid) {
			t.Fatal("lone ':' with literal block mark valid and no role tokens must return false")
		}
	})
}
