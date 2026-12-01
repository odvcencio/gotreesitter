//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// TestAwkScannerParityNULAndEOF pins C/src/scanner.c:101 and C/src/scanner.c:176:
// embedded NUL bytes are not EOF in tsawk_skip_comment and tsawk_is_concatenating_space,
// and scans terminate on empty input and inputs without a trailing newline.
func TestAwkScannerParityNULAndEOF(t *testing.T) {
	sc := AwkExternalScanner{}
	cases := []struct {
		name      string
		input     string
		valid     []bool
		wantFound bool
		wantSym   gotreesitter.Symbol
		wantStart uint32
		wantEnd   uint32
	}{
		{
			name:      "comment_with_embedded_nul_then_else",
			input:     "# a\x00b\nelse",
			valid:     []bool{false, true, false, false}, // IF_ELSE_SEPARATOR
			wantFound: true,
			wantSym:   awkDefaultSymTable[awkTokIfElseSeparator],
			wantStart: 0,
			wantEnd:   0,
		},
		{
			name:      "concatenating_space_before_embedded_nul",
			input:     " \x00",
			valid:     []bool{true, false, false, false}, // CONCATENATING_SPACE
			wantFound: true,
			wantSym:   awkDefaultSymTable[awkTokConcatenatingSpace],
			wantStart: 0,
			wantEnd:   1,
		},
		{
			name:      "concatenating_space_before_i_then_embedded_nul",
			input:     " i\x00",
			valid:     []bool{true, false, false, false}, // CONCATENATING_SPACE
			wantFound: true,
			wantSym:   awkDefaultSymTable[awkTokConcatenatingSpace],
			wantStart: 1, // lexer.Advance(true) after MarkEnd clamps start to marked end, matching C/src/scanner.c:168
			wantEnd:   1,
		},
		{
			name:      "concatenating_space_before_i_at_eof",
			input:     " i",
			valid:     []bool{true, false, false, false}, // CONCATENATING_SPACE
			wantFound: false,
		},
		{
			name:      "empty_input_concatenating_space",
			input:     "",
			valid:     []bool{true, false, false, false},
			wantFound: false,
		},
		{
			name:      "empty_input_no_space",
			input:     "",
			valid:     []bool{false, false, true, false},
			wantFound: true,
			wantSym:   awkDefaultSymTable[awkTokNoSpace],
			wantStart: 0,
			wantEnd:   0,
		},
		{
			name:      "comment_without_final_newline",
			input:     "# eof without newline",
			valid:     []bool{true, true, false, false},
			wantFound: false,
		},
		{
			name:      "concatenating_space_without_final_newline",
			input:     " foo",
			valid:     []bool{true, false, false, false},
			wantFound: true,
			wantSym:   awkDefaultSymTable[awkTokConcatenatingSpace],
			wantStart: 0,
			wantEnd:   1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			var obs portScanResult
			go func() {
				defer close(done)
				lexer := newPortParityLexer([]byte(tc.input), 0, 0, 0)
				portInstallObserver(lexer)
				ok := sc.Scan(nil, lexer, tc.valid)
				obs = portObserve(lexer, ok)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("scan timed out on %q", tc.input)
			}
			if obs.ok != tc.wantFound {
				t.Fatalf("found=%v, want %v", obs.ok, tc.wantFound)
			}
			if tc.wantFound {
				if !obs.hasTok || obs.sym != tc.wantSym || obs.start != tc.wantStart || obs.end != tc.wantEnd {
					t.Fatalf("got hasTok=%v sym=%d [%d,%d), want sym=%d [%d,%d)",
						obs.hasTok, obs.sym, obs.start, obs.end, tc.wantSym, tc.wantStart, tc.wantEnd)
				}
			}
		})
	}
}
