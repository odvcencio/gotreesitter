//go:build !grammar_subset

package grammarruntime

import (
	"bytes"
	"testing"
)

// Reproducers from the pinned C scanner, tree-sitter-rescript
// (43c2f1f35024918d415dc933d4cc534d6419fedf) src/scanner.c:20-77, 161-424.
func TestRescriptScannerCParityReproducers(t *testing.T) {
	sc := RescriptExternalScanner{}

	t.Run("c-faithful-8-byte-struct-and-partial-deserialize", func(t *testing.T) {
		p := sc.Create().(*rescriptState)
		defer sc.Destroy(p)
		p.SetCFaithful(true)

		// :41-48 sizeof(ScannerState)==8 (int32 + 3 bools + 1 padding byte).
		in := []byte{0x02, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x5a}
		sc.Deserialize(p, in)
		var out [16]byte
		n := sc.Serialize(p, out[:])
		if n != 8 || !bytes.Equal(out[:n], in) {
			t.Fatalf("c-faithful roundtrip = (%d, %x), want (8, %x)", n, out[:n], in)
		}
		// Empty deserialize leaves state untouched in C-faithful mode (:46-48 memcpy(state, buf, 0)).
		sc.Deserialize(p, nil)
		n = sc.Serialize(p, out[:])
		if n != 8 || !bytes.Equal(out[:n], in) {
			t.Fatalf("c-faithful empty deserialize = (%d, %x), want unchanged (8, %x)", n, out[:n], in)
		}
		// Partial deserialize overwrites only prefix bytes.
		sc.Deserialize(p, []byte{0x05})
		n = sc.Serialize(p, out[:])
		want := []byte{0x05, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x5a}
		if n != 8 || !bytes.Equal(out[:n], want) {
			t.Fatalf("c-faithful partial deserialize = (%d, %x), want (8, %x)", n, out[:n], want)
		}
	})

	t.Run("legacy-mode-7-byte-and-reset-on-empty", func(t *testing.T) {
		p := sc.Create().(*rescriptState)
		defer sc.Destroy(p)
		in := []byte{0x02, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01}
		sc.Deserialize(p, in)
		var out [16]byte
		if n := sc.Serialize(p, out[:]); n != 7 || !bytes.Equal(out[:n], in) {
			t.Fatalf("legacy serialize = (%d, %x), want (7, %x)", n, out[:n], in)
		}
		sc.Deserialize(p, nil)
		if n := sc.Serialize(p, out[:]); n != 7 || !bytes.Equal(out[:n], make([]byte, 7)) {
			t.Fatalf("legacy reset = (%d, %x), want 7 zero bytes", n, out[:n])
		}
	})

	t.Run("nul-byte-is-not-eof-for-newline", func(t *testing.T) {
		// :192 tests lexer->eof(lexer), so a NUL byte does not emit EOF NEWLINE.
		checkScannerGroup1(t, sc, scannerGroup1Case{
			name: "nul-not-eof", src: "\x00x", off: 0, mask: "100000000000", state: "",
			found: false, frontier: 2,
		})
	})

	t.Run("nbsp-is-not-c-locale-whitespace", func(t *testing.T) {
		// :73-77 scan_whitespace uses C-locale iswspace; U+00A0 is not skipped.
		checkScannerGroup1(t, sc, scannerGroup1Case{
			name: "nbsp-before-comment", src: "\xc2\xa0// hi\n", off: 0, mask: "010000000000", state: "",
			found: false, frontier: 3,
		})
	})
}
