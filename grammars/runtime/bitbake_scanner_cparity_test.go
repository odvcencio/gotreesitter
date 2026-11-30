//go:build !grammar_subset

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// C references are src/scanner.c of the pinned tree-sitter-bitbake commit.

func bitbakeValidMask(toks ...int) []bool {
	v := make([]bool, bbTokenCount)
	for _, tok := range toks {
		v[tok] = true
	}
	return v
}

func bitbakeWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("bitbake scan did not finish within 10s")
	}
}

// TestBitbakeScannerIsRegisteredAndBindsThroughTheCore pins the scanmode registration.
func TestBitbakeScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "bitbake", BitbakeExternalScanner{}, true, func(payload any) bool {
		return payload.(*pythonScannerState).IsCFaithful()
	})
}

// TestBitbakeConcatUsesCIsSpaceLikeC: C/src/scanner.c:175-181 uses C iswspace
// (ASCII whitespace), so U+00A0 (NBSP) is NOT treated as whitespace and emits CONCAT.
func TestBitbakeConcatUsesCIsSpaceLikeC(t *testing.T) {
	sc := BitbakeExternalScanner{}
	st := cFaithfulPayload(sc)
	got := portScan(sc, st, "\u00a0x", bitbakeValidMask(bbTokConcat))
	portWantScan(t, "concat-nbsp", got, true, bbDefaultSymTable[bbTokConcat], 0)
}

// TestBitbakeCFaithfulSerializeMatchesCByteLayout: C/src/scanner.c:515-565
// serializes the f-string flag, delimiter count, delimiters, and 1-byte indents.
func TestBitbakeCFaithfulSerializeMatchesCByteLayout(t *testing.T) {
	sc := BitbakeExternalScanner{}
	st := cFaithfulPayload(sc).(*pythonScannerState)
	st.Indents = []uint16{0, 4, 8}
	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	want := []byte{0, 0, 4, 8}
	if !bytes.Equal(buf[:n], want) {
		t.Fatalf("Serialize = %v, want %v", buf[:n], want)
	}
	st2 := cFaithfulPayload(sc).(*pythonScannerState)
	sc.Deserialize(st2, buf[:n])
	if len(st2.Indents) != 3 || st2.Indents[0] != 0 || st2.Indents[1] != 4 || st2.Indents[2] != 8 {
		t.Fatalf("Deserialize indents = %v, want [0 4 8]", st2.Indents)
	}
}

// TestBitbakeShellContentNulIsNotEOF: C/src/scanner.c:455-513 checks lexer->eof(lexer),
// so an embedded NUL byte inside shell content is consumed as content rather than EOF.
func TestBitbakeShellContentNulIsNotEOF(t *testing.T) {
	sc := BitbakeExternalScanner{}
	st := cFaithfulPayload(sc)
	src := "echo a\x00b\n}"
	got := portScan(sc, st, src, bitbakeValidMask(bbTokShellContent))
	portWantScan(t, "shell-content-nul", got, true, bbDefaultSymTable[bbTokShellContent], 8)
}

// TestBitbakeEmptyInputAndNoFinalNewlineTerminate ensures Scan terminates on empty
// input and input without a trailing newline across valid-symbol masks.
func TestBitbakeEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := BitbakeExternalScanner{}
	masks := [][]bool{
		bitbakeValidMask(bbTokNewline, bbTokIndent, bbTokDedent),
		bitbakeValidMask(bbTokConcat),
		bitbakeValidMask(bbTokStringStart),
		bitbakeValidMask(bbTokStringContent, bbTokStringEnd),
		bitbakeValidMask(bbTokShellContent),
	}
	inputs := []string{"", "   ", "foo", "  bar", "echo hi", "# comment"}
	for _, src := range inputs {
		for _, mask := range masks {
			bitbakeWithTimeout(t, func() {
				st := cFaithfulPayload(sc)
				_ = portScan(sc, st, src, mask)
			})
		}
	}
}
