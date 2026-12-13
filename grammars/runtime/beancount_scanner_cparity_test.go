//go:build !grammar_subset || grammar_subset_beancount

package grammarruntime

import (
	"testing"
	"time"
)

// TestBeancountScannerCParityNonASCIISpace pins that the headline check
// uses iswspace in the C locale (C/src/scanner.c:359), which is
// ASCII-only: a U+00A0 after "*" does not make a section header.
func TestBeancountScannerCParityNonASCIISpace(t *testing.T) {
	sc := BeancountExternalScanner{}
	valid := make([]bool, beancountTokenCount)
	valid[beancountTokStars] = true

	cases := []struct {
		src  string
		want bool
	}{
		{"*\u00a0H\n", false},
		{"* H\n", true},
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
		t.Fatal("beancount scanner timed out on headline inputs")
	}

	for i, tc := range cases {
		if got[i].ok != tc.want {
			t.Errorf("scan %q: got ok=%v, want %v", tc.src, got[i].ok, tc.want)
			continue
		}
		if tc.want && (!got[i].hasTok || got[i].sym != beancountDefaultSymTable[beancountTokStars]) {
			t.Errorf("scan %q: token = {has:%v sym:%d}, want sym %d",
				tc.src, got[i].hasTok, got[i].sym, beancountDefaultSymTable[beancountTokStars])
		}
	}
}
