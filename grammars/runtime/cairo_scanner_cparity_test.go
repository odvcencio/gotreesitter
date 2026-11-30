//go:build !grammar_subset

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// C references are src/scanner.c of the pinned tree-sitter-cairo commit
// (6238f609bea233040fe927858156dee5515a0745).

func cairoValidMask(toks ...int) []bool {
	v := make([]bool, cairoTokenCount)
	for _, tok := range toks {
		v[tok] = true
	}
	return v
}

func cairoWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("cairo scan did not finish within 10s")
	}
}

// TestCairoScannerIsRegisteredAndBindsThroughTheCore pins the scanmode registration.
func TestCairoScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "cairo", CairoExternalScanner{}, true, func(payload any) bool {
		return payload.(*cairoState).On()
	})
}

// TestCairoCFaithfulSerializeAndDeserializeMatchC: C/src/scanner.c:220-235 copies
// sizeof(Scanner) == 8 bytes including trailing alignment padding; length 0 leaves
// the state unchanged. Note: upstream C asserts sizeof(Scanner) == length at
// C/src/scanner.c:232 (SIGABRT on any non-empty buffer with length != 8), whereas
// the Go port ignores malformed lengths safely.
func TestCairoCFaithfulSerializeAndDeserializeMatchC(t *testing.T) {
	sc := CairoExternalScanner{}
	st := cFaithfulPayload(sc).(*cairoState)
	in := []byte{4, 0, 0, 0, cairoCtxPythonString, cairoPst3DqString, 0xaa, 0xbb}
	sc.Deserialize(st, in)

	// Deserialize with empty slice must leave state unchanged in C-faithful mode.
	sc.Deserialize(st, nil)

	buf := make([]byte, 16)
	n := sc.Serialize(st, buf)
	if n != 8 || !bytes.Equal(buf[:n], in) {
		t.Fatalf("Serialize = %x (len %d), want %x (len 8)", buf[:n], n, in)
	}

	// Non-8 malformed buffer (upstream C aborts at assert(sizeof(Scanner) == length))
	// must not panic in Go.
	sc.Deserialize(st, []byte{1, 2, 3})
}

// TestCairoStringCloseWithZeroPstRequiresTripleQuoteLikeC: C/src/scanner.c:111 uses
// (pst == PST_1_DQ_STRING || pst == PST_1_SQ_STRING) ? 0 : 2, so pst == 0 expects
// two additional matching quotes (triple-quoted close): a single quote followed by
// non-quote resets context to PYTHON_CODE and returns false (the old port used iter=0
// and returned true).
func TestCairoStringCloseWithZeroPstRequiresTripleQuoteLikeC(t *testing.T) {
	sc := CairoExternalScanner{}
	st := cFaithfulPayload(sc).(*cairoState)
	st.context = cairoCtxPythonString
	st.pst = cairoPstNone

	got := portScan(sc, st, "\"x\n", cairoValidMask(cairoTokPythonCodeLine))
	portWantScan(t, "pst-none-single-quote", got, false, 0, 0)
	if st.context != cairoCtxPythonCode {
		t.Fatalf("context after failed triple-quote close: got %d, want %d", st.context, cairoCtxPythonCode)
	}
}

// TestCairoNulAndNBSPInPythonCodeLineMatchC: C/src/scanner.c:79-202 checks !eof and
// iswspace (ASCII whitespace), so embedded NUL and U+00A0 are scanned as line content.
func TestCairoNulAndNBSPInPythonCodeLineMatchC(t *testing.T) {
	sc := CairoExternalScanner{}
	st := cFaithfulPayload(sc)
	src := "\u00a0a\x00b\n"
	got := portScan(sc, st, src, cairoValidMask(cairoTokPythonCodeLine))
	portWantScan(t, "nul-and-nbsp-line", got, true, cairoDefaultSymTable[cairoTokPythonCodeLine], uint32(len(src)))
}

// TestCairoEmptyInputAndNoFinalNewlineTerminate ensures Scan terminates on empty
// input and input without a trailing newline.
func TestCairoEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := CairoExternalScanner{}
	valid := cairoValidMask(cairoTokPythonCodeLine)
	for _, src := range []string{"", "   ", "x = 1", "x = 'unterminated", "# comment without newline", "%}"} {
		cairoWithTimeout(t, func() {
			st := cFaithfulPayload(sc)
			_ = portScan(sc, st, src, valid)
		})
	}
}
