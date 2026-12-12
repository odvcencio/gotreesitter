//go:build !grammar_subset || grammar_subset_kdl

package grammarruntime

import (
	"testing"
	"time"
)

// TestKDLRawStringEmbeddedNUL pins the raw-string body loop in
// C/src/scanner.c:25-72: it checks lexer->eof(lexer), so an embedded NUL
// byte inside a closed raw string is ordinary content, while genuine EOF
// before the closing delimiter rejects the scan.
func TestKDLRawStringEmbeddedNUL(t *testing.T) {
	type result struct {
		src string
		got portScanResult
	}
	accepts := []string{
		"r\"a\x00b\"",
		"r#\"a\x00b\"#",
		"r##\"a\x00b\"##",
		"r\"a\x00\"",
		"r#\"a\x00\"b\"#",
		"r##\"a\x00\"#b\"##",
	}
	rejects := []string{
		"r#\"a\x00b\"",
		"r##\"a\x00b\"#",
		"r\"a\x00b",
		"r\"a\x00",
		"",
		"r",
		"r#",
	}

	sc := KdlExternalScanner{}
	valid := make([]bool, kdlTokenCount)
	valid[kdlTokRawString] = true

	done := make(chan []result, 1)
	go func() {
		var out []result
		for _, src := range accepts {
			out = append(out, result{src, portScan(sc, sc.Create(), src, valid)})
		}
		for _, src := range rejects {
			out = append(out, result{src, portScan(sc, sc.Create(), src, valid)})
		}
		done <- out
	}()

	var results []result
	select {
	case results = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("kdl scan did not finish within 10s")
	}

	wantSym := kdlDefaultSymTable[kdlTokRawString]
	for i, src := range accepts {
		got := results[i].got
		portWantScan(t, src, got, true, wantSym, uint32(len(src)))
		if got.pos != len(src) {
			t.Errorf("%q: cursor after scan = %d, want %d", src, got.pos, len(src))
		}
	}
	for _, r := range results[len(accepts):] {
		if r.got.ok {
			t.Errorf("%q: Scan returned true (pos %d end %d), want false", r.src, r.got.pos, r.got.end)
		}
	}
}
