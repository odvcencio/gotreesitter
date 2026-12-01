//go:build !grammar_subset || grammar_subset_jsonnet

package grammarruntime

import (
	"sync"
	"testing"
)

func TestJsonnetScannerCParityReproducers(t *testing.T) {
	sc := JsonnetExternalScanner{}

	t.Run("deserialize-empty-resets-all-fields", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		sc.Deserialize(payload, []byte{1, '"', 7})
		st := payload.(*jsonnetState)
		if !st.insideString || st.endingChar != '"' || st.levelCount != 7 {
			t.Fatalf("unexpected state after Deserialize: %+v", *st)
		}

		// Empty buffer MUST reset all fields (upstream C returned early leaving stale globals).
		sc.Deserialize(payload, nil)
		if st.insideString || st.endingChar != 0 || st.levelCount != 0 {
			t.Fatalf("empty Deserialize left stale state: %+v", *st)
		}

		// Partial 1-byte buffer resets endingChar and levelCount.
		sc.Deserialize(payload, []byte{1, '"', 7})
		sc.Deserialize(payload, []byte{2})
		if !st.insideString || st.endingChar != 0 || st.levelCount != 0 {
			t.Fatalf("1-byte Deserialize left stale fields: %+v", *st)
		}
		var buf [8]byte
		if n := sc.Serialize(payload, buf[:]); n != 3 || buf[0] != 1 || buf[1] != 0 || buf[2] != 0 {
			t.Fatalf("Serialize = len %d %v, want 3 [1 0 0]", n, buf[:n])
		}
		if n := sc.Serialize(payload, buf[:2]); n != 0 {
			t.Fatalf("short Serialize buffer returned %d, want 0", n)
		}
	})

	t.Run("escaped-quote-backslash-and-no-newline", func(t *testing.T) {
		payload := sc.Create()
		defer sc.Destroy(payload)

		// Start double-quoted string.
		lexer := newPortParityLexer([]byte(`"a\"b\\c\z"`), 0, 0, 0)
		if !sc.Scan(payload, lexer, []bool{true, false, false}) {
			t.Fatal("expected string start")
		}
		// Scan content up to closing unescaped quote (must not swallow closing quote after \z).
		lexer = newPortParityLexer([]byte(`a\"b\\c\z"`), 0, 0, 0)
		if !sc.Scan(payload, lexer, []bool{false, true, true}) {
			t.Fatal("expected string content")
		}
		tok, ok := portParityLexerToken(lexer)
		if !ok || tok.Symbol != jsonnetDefaultSymTable[jsonnetTokStringContent] || tok.EndByte != 9 {
			t.Fatalf("got content tok=%+v ok=%v, want end=9", tok, ok)
		}
		// Scan closing quote.
		lexer = newPortParityLexer([]byte(`"`), 0, 0, 0)
		if !sc.Scan(payload, lexer, []bool{false, true, true}) {
			t.Fatal("expected string end")
		}
		st := payload.(*jsonnetState)
		if st.insideString || st.endingChar != 0 {
			t.Fatalf("string end did not reset state: %+v", *st)
		}

		// Empty input returns false cleanly.
		lexer = newPortParityLexer(nil, 0, 0, 0)
		if sc.Scan(payload, lexer, []bool{true, true, true}) {
			t.Fatal("empty input must return false")
		}
	})

	t.Run("concurrent-instances-are-race-free", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				quote := `"`
				if id%2 == 1 {
					quote = `'`
				}
				for i := 0; i < 100; i++ {
					p := sc.Create()
					l1 := newPortParityLexer([]byte(quote+"hello"+quote), 0, 0, 0)
					_ = sc.Scan(p, l1, []bool{true, false, false})
					var buf [3]byte
					n := sc.Serialize(p, buf[:])
					sc.Deserialize(p, buf[:n])
					l2 := newPortParityLexer([]byte("hello"+quote), 0, 0, 0)
					_ = sc.Scan(p, l2, []bool{false, true, true})
					sc.Deserialize(p, nil)
					sc.Destroy(p)
				}
			}(g)
		}
		wg.Wait()
	})
}
