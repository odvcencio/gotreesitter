//go:build !grammar_subset

package grammarruntime

import "testing"

// Reproducers from the pinned C scanner, tree-sitter-properties
// (6310671b24d4e04b803577b1c675d765cbd5773b) src/scanner.c:13-24.
// These pin:
//   - Deserialize sets reached_eof = (length != 0), even when buf[0] == 0 (:22-24).
//   - Serialize returns 0 when reached_eof is false and 1 (zero byte) when true (:18-20).
//   - Scan tests lexer->eof (not lookahead == 0, so a NUL byte does not emit FAKE_EOL)
//     and unconditionally assigns reached_eof = matched (:13-16).
func TestPropertiesScannerCParityReproducers(t *testing.T) {
	sc := PropertiesExternalScanner{}

	t.Run("nul-byte-is-not-eof", func(t *testing.T) {
		checkScannerGroup1(t, sc, scannerGroup1Case{
			name: "nul", src: "\x00", off: 0, mask: "1", state: "",
			found: false, frontier: 1,
		})
	})

	t.Run("eof-emits-once-and-serializes-one-zero-byte", func(t *testing.T) {
		p := sc.Create()
		defer sc.Destroy(p)
		var buf [16]byte
		if n := sc.Serialize(p, buf[:]); n != 0 {
			t.Fatalf("initial serialize len = %d, want 0", n)
		}
		lexer := newPortParityLexer([]byte("a=1"), 3, 0, 3)
		portInstallObserver(lexer)
		ok := sc.Scan(p, lexer, []bool{true})
		res := portObserve(lexer, ok)
		if !res.ok || res.sym != propertiesDefaultSymTable[propertiesTokEof] || res.start != 3 || res.end != 3 {
			t.Fatalf("first EOF scan = %+v, want found sym=%d [3,3)", res, propertiesDefaultSymTable[propertiesTokEof])
		}
		buf[0] = 0xff
		n := sc.Serialize(p, buf[:])
		if n != 1 || buf[0] != 0 {
			t.Fatalf("post-EOF serialize = (%d, %x), want (1, 00)", n, buf[:n])
		}
		// Any non-empty snapshot sets reached_eof=true, even if buf[0] == 0 (:22-24).
		p2 := sc.Create()
		defer sc.Destroy(p2)
		sc.Deserialize(p2, []byte{0})
		lexer2 := newPortParityLexer([]byte("a=1"), 3, 0, 3)
		if sc.Scan(p2, lexer2, []bool{true}) {
			t.Fatal("expected second EOF scan after Deserialize([0]) to return false")
		}
		// Failed scan clears reached_eof (:15).
		if n := sc.Serialize(p2, buf[:]); n != 0 {
			t.Fatalf("post-failed-scan serialize len = %d, want 0", n)
		}
	})

	t.Run("invalid-mask-clears-reached-eof", func(t *testing.T) {
		p := sc.Create()
		defer sc.Destroy(p)
		sc.Deserialize(p, []byte{0})
		lexer := newPortParityLexer([]byte("a=1"), 3, 0, 3)
		if sc.Scan(p, lexer, []bool{false}) {
			t.Fatal("expected false when FAKE_EOL is invalid")
		}
		var buf [16]byte
		if n := sc.Serialize(p, buf[:]); n != 0 {
			t.Fatalf("serialize len after invalid-mask scan = %d, want 0", n)
		}
	})
}
