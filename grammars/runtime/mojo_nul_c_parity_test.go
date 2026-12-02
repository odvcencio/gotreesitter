//go:build !grammar_subset || grammar_subset_mojo

package grammarruntime

import "testing"

// TestMojoNulIsNotTheEndLikeC: with indents [0,4], input
// "\x00x" and only DEDENT valid, C does not see the end of the input at the NUL
// byte and returns false (a NUL is not the end: lexer->eof is false).
func TestMojoNulIsNotTheEndLikeC(t *testing.T) {
	scanner := MojoExternalScanner{}
	valid := make([]bool, mojoTokenCount)
	valid[mojoTokDedent] = true
	st := scanner.Create().(*pythonScannerState)
	st.Indents = []uint16{0, 4}
	if got := portScan(scanner, st, "\x00x", valid); got.ok {
		t.Errorf("dedent at a NUL byte, got %+v", got)
	}
}
