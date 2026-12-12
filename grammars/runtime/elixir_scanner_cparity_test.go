//go:build !grammar_subset || grammar_subset_elixir

package grammarruntime

import (
	"testing"
	"time"
)

// TestElixirNewlineBeforeIncompleteOperators pins the newline-before-binary-
// operator branches in C/src/scanner.c:334-378,526: a newline followed by
// ">>" or "<|" is not a complete binary operator (the third character must
// be ">" in both cases), so the C scanner falls through to its final
// rejection. Single ">" and "<" remain valid one-character operators, and
// the marked token end covers only the newline and following whitespace.
func TestElixirNewlineBeforeIncompleteOperators(t *testing.T) {
	type result struct {
		src string
		got portScanResult
	}
	rejects := []string{
		"\n>>",
		"\n  >>",
		"\n>>x",
		"\n<|",
		"\n<|x",
		"\n<|<<",
		"",
		"\n",
	}
	accepts := []struct {
		src string
		end int
		pos int
	}{
		{"\n>>>", 1, 4},
		{"\n  >>>", 3, 6},
		{"\n<|>", 1, 4},
		{"\n> x", 1, 3},
		{"\n< x", 1, 3},
		{"\n<<<", 1, 4},
		{"\n<<~", 1, 4},
		{"\n>=x", 1, 3},
		{"\n<=x", 1, 3},
		{"\n<~x", 1, 3},
		{"\n<~>x", 1, 4},
	}

	sc := ElixirExternalScanner{}
	valid := make([]bool, elixirTokenCount)
	valid[elixirTokNewlineBeforeBinaryOperator] = true

	done := make(chan []result, 1)
	go func() {
		var out []result
		for _, src := range rejects {
			out = append(out, result{src, portScan(sc, sc.Create(), src, valid)})
		}
		for _, a := range accepts {
			out = append(out, result{a.src, portScan(sc, sc.Create(), a.src, valid)})
		}
		done <- out
	}()

	var results []result
	select {
	case results = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("elixir scan did not finish within 10s")
	}

	wantSym := elixirDefaultSymTable[elixirTokNewlineBeforeBinaryOperator]
	for _, r := range results[:len(rejects)] {
		if r.got.ok {
			t.Errorf("%q: Scan returned true (pos %d end %d), want false", r.src, r.got.pos, r.got.end)
		}
	}
	for i, a := range accepts {
		r := results[len(rejects)+i]
		portWantScan(t, a.src, r.got, true, wantSym, uint32(a.end))
		if r.got.pos != a.pos {
			t.Errorf("%q: cursor after scan = %d, want %d", a.src, r.got.pos, a.pos)
		}
	}
}
