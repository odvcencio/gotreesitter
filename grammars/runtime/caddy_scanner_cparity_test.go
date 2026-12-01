//go:build !grammar_subset && !gotreesitter_no_copyleft

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// C references are src/scanner.c of the pinned tree-sitter-caddy commit.

func caddyValidMask(toks ...int) []bool {
	v := make([]bool, caddyTokenCount)
	for _, tok := range toks {
		v[tok] = true
	}
	return v
}

func caddyWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("caddy scan did not finish within 10s")
	}
}

// TestCaddyIndentAndDedentAreZeroWidthLikeC: C/src/scanner.c:119-147 calls
// lexer->mark_end(lexer) before skipping leading spaces/tabs, so INDENT and DEDENT
// are zero-width tokens at column 0 and do not consume the indentation whitespace.
func TestCaddyIndentAndDedentAreZeroWidthLikeC(t *testing.T) {
	sc := CaddyExternalScanner{}
	st := sc.Create()

	gotIndent := portScan(sc, st, "    root * /srv", caddyValidMask(caddyTokIndent, caddyTokDedent))
	portWantScan(t, "indent-zero-width", gotIndent, true, caddyDefaultSymTable[caddyTokIndent], 0)
	if gotIndent.start != 0 || gotIndent.end != 0 {
		t.Fatalf("indent span = [%d,%d), want [0,0)", gotIndent.start, gotIndent.end)
	}

	gotDedent := portScan(sc, st, "  file_server", caddyValidMask(caddyTokIndent, caddyTokDedent))
	portWantScan(t, "dedent-zero-width", gotDedent, true, caddyDefaultSymTable[caddyTokDedent], 0)
	if gotDedent.start != 0 || gotDedent.end != 0 {
		t.Fatalf("dedent span = [%d,%d), want [0,0)", gotDedent.start, gotDedent.end)
	}
}

// TestCaddyNewlineSkipsLikeC: C/src/scanner.c:107-114 skips '\n' without calling
// mark_end, matching C's zero-width skipped NEWLINE token.
func TestCaddyNewlineSkipsLikeC(t *testing.T) {
	sc := CaddyExternalScanner{}
	st := sc.Create()
	got := portScan(sc, st, "\nfoo", caddyValidMask(caddyTokNewline))
	portWantScan(t, "newline-skip", got, true, caddyDefaultSymTable[caddyTokNewline], 1)
	if got.start != 1 || got.end != 1 {
		t.Fatalf("newline span = [%d,%d), want [1,1)", got.start, got.end)
	}
}

// TestCaddySerializeRoundTripMatchesC: C/src/scanner.c:63-95 serializes each pushed
// indent as one byte capped at 1024 bytes.
func TestCaddySerializeRoundTripMatchesC(t *testing.T) {
	sc := CaddyExternalScanner{}
	st := sc.Create().(*caddyScannerState)
	st.indents = []uint16{0, 2, 8}
	buf := make([]byte, 16)
	n := sc.Serialize(st, buf)
	if !bytes.Equal(buf[:n], []byte{2, 8}) {
		t.Fatalf("Serialize = %v, want [2 8]", buf[:n])
	}
	st2 := sc.Create().(*caddyScannerState)
	sc.Deserialize(st2, buf[:n])
	if len(st2.indents) != 3 || st2.indents[0] != 0 || st2.indents[1] != 2 || st2.indents[2] != 8 {
		t.Fatalf("Deserialize indents = %v, want [0 2 8]", st2.indents)
	}
}

// TestCaddyEmptyInputAndNoFinalNewlineTerminate ensures Scan terminates on empty
// input and input without a trailing newline.
func TestCaddyEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := CaddyExternalScanner{}
	masks := [][]bool{
		caddyValidMask(caddyTokNewline),
		caddyValidMask(caddyTokIndent, caddyTokDedent),
		caddyValidMask(caddyTokNewline, caddyTokIndent, caddyTokDedent),
	}
	inputs := []string{"", "   ", "\t\t", "example.com", "  respond 200"}
	for _, src := range inputs {
		for _, mask := range masks {
			caddyWithTimeout(t, func() {
				st := sc.Create()
				_ = portScan(sc, st, src, mask)
			})
		}
	}
}
