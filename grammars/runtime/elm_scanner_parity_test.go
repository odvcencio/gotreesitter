//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// TestElmScannerParityWithC pins C/src/scanner.c semantics for Create, Serialize,
// Deserialize, EOF vs embedded NUL handling, found_in with an empty indent stack,
// ASCII-only whitespace after block comments, empty input, and inputs without a
// trailing newline.
func TestElmScannerParityWithC(t *testing.T) {
	sc := ElmExternalScanner{}

	t.Run("create_initializes_base_indent", func(t *testing.T) {
		p := sc.Create().(*elmState)
		defer sc.Destroy(p)
		if len(p.indents) != 1 || p.indents[0] != 0 || len(p.runback) != 0 || p.indentLength != 0 {
			t.Fatalf("got indents=%v runback=%v indentLength=%d; want [0], [], 0", p.indents, p.runback, p.indentLength)
		}
	})

	t.Run("deserialize_empty_preserves_indent_length", func(t *testing.T) {
		p := sc.Create().(*elmState)
		defer sc.Destroy(p)
		p.indentLength = 7
		p.indents = []uint8{0, 2, 4}
		p.runback = []uint8{1}
		sc.Deserialize(p, nil)
		if p.indentLength != 7 {
			t.Fatalf("indentLength=%d, want 7 (C/src/scanner.c:621-631)", p.indentLength)
		}
		if len(p.runback) != 0 || len(p.indents) != 1 || p.indents[0] != 0 {
			t.Fatalf("got indents=%v runback=%v; want [0], []", p.indents, p.runback)
		}
	})

	t.Run("serialize_respects_1024_byte_cap", func(t *testing.T) {
		p := sc.Create().(*elmState)
		defer sc.Destroy(p)
		p.indents = make([]uint8, 1021)
		buf := make([]byte, 4096)
		if n := sc.Serialize(p, buf); n != 0 {
			t.Fatalf("Serialize=%d, want 0 when 3+len(indents)+len(runback) >= 1024 (C/src/scanner.c:583-586)", n)
		}
	})

	cases := []struct {
		name      string
		input     string
		valid     []bool
		setup     func(*elmState)
		wantFound bool
		wantSym   gotreesitter.Symbol
	}{
		{
			name:      "empty_input_virtual_end_section",
			input:     "",
			valid:     []bool{false, false, true, false, false, false, false},
			wantFound: true,
			wantSym:   elmDefaultSymTable[elmTokVirtualEndSect],
		},
		{
			name:      "empty_input_virtual_open_section",
			input:     "",
			valid:     []bool{false, true, false, false, false, false, false},
			wantFound: false,
		},
		{
			name:      "embedded_nul_allows_virtual_open_section",
			input:     "\x00",
			valid:     []bool{false, true, false, false, false, false, false},
			wantFound: true,
			wantSym:   elmDefaultSymTable[elmTokVirtualOpenSect],
		},
		{
			name:  "found_in_with_empty_indents_does_not_push_runback",
			input: "\nin ",
			valid: []bool{false, false, true, false, false, false, false},
			setup: func(s *elmState) {
				s.indents = nil
			},
			wantFound: false,
		},
		{
			name:      "minus_before_invalid_utf8_is_not_negation",
			input:     "-\xf0",
			valid:     []bool{true, false, false, true, false, false, false},
			wantFound: false,
		},
		{
			name:      "minus_before_valid_utf8_non_ascii_is_negation",
			input:     "-\xef\xbf\xbd",
			valid:     []bool{true, false, false, true, false, false, false},
			wantFound: true,
			wantSym:   elmDefaultSymTable[elmTokOperatorIdent],
		},
		{
			name:      "no_final_newline_virtual_open_section",
			input:     "x = 1",
			valid:     []bool{false, true, false, false, false, false, false},
			wantFound: true,
			wantSym:   elmDefaultSymTable[elmTokVirtualOpenSect],
		},
		{
			name:  "block_comment_followed_by_vertical_tab_stops_remeasure",
			input: "\n{- c -}\v\n    x",
			valid: []bool{true, false, true, false, false, false, false},
			setup: func(s *elmState) {
				s.indents = []uint8{0, 4}
			},
			wantFound: true,
			wantSym:   elmDefaultSymTable[elmTokVirtualEndSect],
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			var obs portScanResult
			go func() {
				defer close(done)
				p := sc.Create().(*elmState)
				defer sc.Destroy(p)
				if tc.setup != nil {
					tc.setup(p)
				}
				lexer := newPortParityLexer([]byte(tc.input), 0, 0, 0)
				portInstallObserver(lexer)
				ok := sc.Scan(p, lexer, tc.valid)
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
			if tc.wantFound && (!obs.hasTok || obs.sym != tc.wantSym) {
				t.Fatalf("got hasTok=%v sym=%d, want sym=%d", obs.hasTok, obs.sym, tc.wantSym)
			}
		})
	}
}
