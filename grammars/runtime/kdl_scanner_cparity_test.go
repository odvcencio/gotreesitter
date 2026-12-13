//go:build !grammar_subset || grammar_subset_kdl

package grammarruntime

import (
	"testing"
	"time"
)

// TestKdlScannerCParityRawStringNUL pins the C raw-string loop, which
// checks lexer->eof(lexer) (C/src/scanner.c:40-44) rather than treating
// a NUL byte as end of input: a NUL inside r#"..."# is content, while a
// truly unterminated raw string fails.
func TestKdlScannerCParityRawStringNUL(t *testing.T) {
	sc := KdlExternalScanner{}
	valid := make([]bool, kdlTokenCount)
	valid[kdlTokRawString] = true

	cases := []struct {
		src  string
		want bool
		end  uint32
	}{
		{"r#\"a\x00b\"#", true, 8},
		{"r#\"ab", false, 0},
		// Empty input: the raw-string branch requires lookahead 'r'
		// (C/src/scanner.c:25), which EOF is not, so false.
		{"", false, 0},
		// Ends at EOF without a final newline: the closing '"#' is the
		// last bytes, the matching-hashes path succeeds before the
		// eof check in the loop (C/src/scanner.c:41-57), so true, end 7.
		{"r#\"ab\"#", true, 7},
	}

	done := make(chan []portScanResult, 1)
	go func() {
		out := make([]portScanResult, 0, len(cases))
		for _, tc := range cases {
			out = append(out, portScan(sc, sc.Create(), tc.src, valid))
		}
		done <- out
	}()

	var got []portScanResult
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("kdl scanner timed out on raw string inputs")
	}

	for i, tc := range cases {
		if got[i].ok != tc.want {
			t.Errorf("scan %q: got ok=%v, want %v", tc.src, got[i].ok, tc.want)
			continue
		}
		if tc.want && (!got[i].hasTok || got[i].sym != kdlDefaultSymTable[kdlTokRawString] || got[i].end != tc.end) {
			t.Errorf("scan %q: token = {has:%v sym:%d end:%d}, want {sym:%d end:%d}",
				tc.src, got[i].hasTok, got[i].sym, got[i].end, kdlDefaultSymTable[kdlTokRawString], tc.end)
		}
	}
}
