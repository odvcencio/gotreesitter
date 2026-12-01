//go:build !grammar_subset || grammar_subset_tlaplus

package grammarruntime

import (
	"testing"
	"time"
)

// Reproducers for the pinned C scanner (tree-sitter-tlaplus src/scanner.c):
// - :115 has_next uses !lexer->eof(lexer), so embedded NUL bytes are content, not EOF
// - :203,:415,:1131 uses C-locale iswspace (ASCII whitespace only)
// - :127,:468,:750,:767 uses C-locale iswdigit/iswalnum (ASCII only)
// - :1888-1934 deserialize bounds-checks truncated/hostile inputs cleanly in Go
func TestTlaplusScannerCParityReproducers(t *testing.T) {
	sc := TlaplusExternalScanner{}
	trailingSym := tlaDefaultSymTable[tlaTokTrailingExtramodularText]
	cases := []scannerGroup1Case{
		{"empty-input", "", 0, "010000000000000000", "", false, 0, 0, 0, 1},
		{"extramodular-no-trailing-nl", "hello", 0, "010000000000000000", "", true, trailingSym, 0, 5, 6},
		{"extramodular-embedded-nul-is-content", " \x00", 1, "010000000000000000", "", true, trailingSym, 1, 2, 3},
		{"extramodular-dash-nul-nl", "--\x00\n", 1, "010000000000100000", "", true, trailingSym, 1, 4, 5},
		{"extramodular-nbsp-not-c-iswspace", "\xc2\xa0", 0, "010000000000000000", "", true, trailingSym, 0, 2, 3},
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
			{0x00},
			{0x00, 0x00},
			{0xff, 0xff, 0xff},
			{0x01, 0x00, 0xff, 0xff, 0xff, 0xff},
			{0x01, 0x00, 0x02, 0x00, 0x00, 0x00, 0x05, 0x00},
		} {
			sc.Deserialize(p, bad)
		}
	})
}
