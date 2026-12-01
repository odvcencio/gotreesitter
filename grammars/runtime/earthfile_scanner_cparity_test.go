//go:build !grammar_subset || grammar_subset_earthfile

package grammarruntime

import "testing"

func TestEarthfileScannerCParityReproducers(t *testing.T) {
	sc := EarthfileExternalScanner{}

	t.Run("vertical-tab-never-infinite-loops", func(t *testing.T) {
		for _, src := range []string{"\v", "\v  RUN echo hi", "\n\v\vRUN echo hi", "  \v\n"} {
			payload := sc.Create()
			lexer := newPortParityLexer([]byte(src), 0, 0, 0)
			valid := []bool{true, true}
			_ = sc.Scan(payload, lexer, valid)
			sc.Destroy(payload)
		}
	})

	t.Run("empty-and-no-newline-eof-dedent", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// Empty input at indent 0 returns false.
		lexer := newPortParityLexer(nil, 0, 0, 0)
		if sc.Scan(payload, lexer, []bool{true, true}) {
			t.Fatal("expected empty input at indent 0 to return false")
		}

		// Indented state at EOF emits DEDENT once, then false.
		sc.Deserialize(payload, []byte{4, 0, 0, 0, 0})
		lexer = newPortParityLexer(nil, 0, 0, 0)
		if !sc.Scan(payload, lexer, []bool{false, true}) {
			t.Fatal("expected DEDENT at EOF from indent=4")
		}
		tok, ok := portParityLexerToken(lexer)
		if !ok || tok.Symbol != earthfileDefaultSymTable[earthfileTokDedent] {
			t.Fatalf("got tok=%+v ok=%v, want DEDENT", tok, ok)
		}
		lexer = newPortParityLexer(nil, 0, 0, 0)
		if sc.Scan(payload, lexer, []bool{false, true}) {
			t.Fatal("expected second EOF call after hasSeenEof=true to return false")
		}
	})

	t.Run("canonical-bool-and-short-buffer-deserialize", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// Non-zero bool byte (0x7f) canonicalizes to 1 on serialize.
		sc.Deserialize(payload, []byte{2, 0, 0, 0, 0x7f})
		var buf [16]byte
		n := sc.Serialize(payload, buf[:])
		if n != 5 || buf[0] != 2 || buf[1] != 0 || buf[2] != 0 || buf[3] != 0 || buf[4] != 1 {
			t.Fatalf("Serialize = len %d bytes %v, want 5 bytes [2 0 0 0 1]", n, buf[:n])
		}

		// Short buffer (<5) resets cleanly instead of retaining stale state.
		sc.Deserialize(payload, []byte{9, 9, 9})
		n = sc.Serialize(payload, buf[:])
		if n != 5 || buf[0] != 0 || buf[4] != 0 {
			t.Fatalf("short Deserialize left stale state: %v", buf[:n])
		}

		// Embedded NUL byte is not treated as EOF.
		sc.Deserialize(payload, []byte{4, 0, 0, 0, 0})
		lexer := newPortParityLexer([]byte("\x00"), 0, 0, 0)
		if !sc.Scan(payload, lexer, []bool{false, true}) {
			t.Fatal("expected DEDENT at col 0 on non-EOF NUL byte from indent=4")
		}
		s := payload.(*earthfileState)
		if s.hasSeenEof {
			t.Fatal("embedded NUL byte must not set hasSeenEof")
		}
	})
}
