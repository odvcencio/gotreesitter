//go:build !grammar_subset || grammar_subset_typst

package grammarruntime

import (
	"encoding/binary"
	"testing"
	"time"
	"unsafe"
)

// Reproducers for the pinned C scanner (tree-sitter-typst src/scanner.c):
// - :179-205,:345-385 vec_u32_serialize/deserialize encodes vec lengths as native size_t (8 bytes on 64-bit)
// - :247,:489,:519,:613,:737,:854,:1031 checks !lexer->eof(lexer), so embedded NUL is content, not EOF
// - :135-149 uses exact UCD range tables from src/unicode.h
func TestTypstScannerCParityReproducers(t *testing.T) {
	sc := TypstExternalScanner{}

	t.Run("serialize-size_t-layout", func(t *testing.T) {
		p := sc.Create()
		defer sc.Destroy(p)
		sc.Deserialize(p, nil)
		buf := make([]byte, 1024)
		n := sc.Serialize(p, buf)
		szT := int(unsafe.Sizeof(uintptr(0)))
		// After Deserialize(nil): indentation=[0] (szT+4), containers=[] (szT), 4 scalar bytes.
		want := 2*szT + 4 + 4
		if n != want {
			t.Fatalf("Serialize len = %d, want %d (native size_t=%d)", n, want, szT)
		}
		if szT == 8 {
			if got := binary.NativeEndian.Uint64(buf[:8]); got != 1 {
				t.Fatalf("indent len = %d, want 1", got)
			}
		}
	})

	// Build a valid C serialized state with indentation=[0], containers=[], immediate=1.
	makeState := func(immediate byte) string {
		szT := int(unsafe.Sizeof(uintptr(0)))
		b := make([]byte, 2*szT+8)
		if szT == 8 {
			binary.NativeEndian.PutUint64(b[0:8], 1)
		} else {
			binary.NativeEndian.PutUint32(b[0:4], 1)
		}
		b[2*szT+4] = immediate
		return string(b)
	}

	rawSpanSym := typstDefaultSymTable[typstTokRawSpanBlob]
	unitSym := typstDefaultSymTable[typstTokUnit]
	cases := []scannerGroup1Case{
		{"empty-input", "", 0, "0000000000000000000000000000000000000000000000000", "", false, 0, 0, 0, 1},
		{"raw-span-embedded-nul-is-content", " \x00", 1, "0110000001010100110111110011111110111011000010110", makeState(0), true, rawSpanSym, 1, 2, 3},
		{"immediate-unit-from-c-state-no-trailing-nl", "ve", 1, "0000000000010000000100000000000000000011011000000", makeState(1), true, unitSym, 1, 2, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			go func() {
				checkScannerGroup1(t, sc, tc)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("scan timed out")
			}
		})
	}

	t.Run("deserialize-malformed-no-panic", func(t *testing.T) {
		p := sc.Create()
		defer sc.Destroy(p)
		for _, bad := range [][]byte{
			{0x01},
			{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
			{0x10, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01, 0x02},
		} {
			sc.Deserialize(p, bad)
		}
	})
}
