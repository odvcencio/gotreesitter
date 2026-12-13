//go:build !grammar_subset || grammar_subset_elixir

package grammarruntime

import (
	"testing"
	"time"
)

// TestElixirScannerCParityPartialBinaryOperator pins the C scanner's
// handling of a partial "<|" or ">>" after a newline:
// C/src/scanner.c:348-376 falls through to the final return false at
// C/src/scanner.c:526, instead of checking the operator end.
func TestElixirScannerCParityPartialBinaryOperator(t *testing.T) {
	sc := ElixirExternalScanner{}
	valid := make([]bool, elixirTokenCount)
	valid[elixirTokNewlineBeforeBinaryOperator] = true

	cases := []struct {
		src  string
		want bool
	}{
		{"\n>> x", false},
		{"\n<| x", false},
		{"\n<|<< x", false},
		{"\n>>> x", true},
		{"\n<|> x", true},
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
		t.Fatal("elixir scanner timed out on partial binary operator inputs")
	}

	for i, tc := range cases {
		if got[i].ok != tc.want {
			t.Errorf("scan %q: got ok=%v, want %v", tc.src, got[i].ok, tc.want)
			continue
		}
		if tc.want && (!got[i].hasTok || got[i].sym != elixirDefaultSymTable[elixirTokNewlineBeforeBinaryOperator]) {
			t.Errorf("scan %q: token = {has:%v sym:%d}, want sym %d",
				tc.src, got[i].hasTok, got[i].sym, elixirDefaultSymTable[elixirTokNewlineBeforeBinaryOperator])
		}
	}
}
