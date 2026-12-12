//go:build !grammar_subset

package grammarruntime

import (
	"context"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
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

// TestElmNestedCommentBoundedStack pins C/src/scanner.c:123-154,340-355: a
// deeply nested block comment must not grow the Go stack with nesting depth.
// The deep case runs in a child process capped at a 256 KiB stack so a fatal
// stack overflow cannot take down this process.
func TestElmNestedCommentBoundedStack(t *testing.T) {
	if os.Getenv("GOTREESITTER_ELM_BOUNDED_STACK_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestElmNestedCommentBoundedStack$", "-test.count=1", "-test.timeout=60s", "-test.v")
		cmd.Env = append(os.Environ(), "GOTREESITTER_ELM_BOUNDED_STACK_CHILD=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bounded-stack child: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "--- PASS: TestElmNestedCommentBoundedStack") {
			t.Fatalf("bounded-stack child did not pass:\n%s", out)
		}
		return
	}
	debug.SetMaxStack(256 << 10)

	sc := ElmExternalScanner{}
	valid := make([]bool, elmTokenCount)
	valid[elmTokBlockCommentBody] = true
	wantSym := elmDefaultSymTable[elmTokBlockCommentBody]
	cases := []struct {
		name      string
		input     string
		wantStart uint32
		wantEnd   uint32
		wantPos   int
	}{
		{"empty_input", "", 0, 0, 0},
		{"unterminated_without_final_newline", "{- tail", 0, uint32(len("{- tail")), len("{- tail")},
		{"closed_comment", "{- x -}", 0, uint32(len("{- x -}")), len("{- x -}")},
		{"closed_nested_comment", "{- {- x -} y -}", 0, uint32(len("{- {- x -} y -}")), len("{- {- x -} y -}")},
		{"unclosed_outer_after_nested_close", "{- {- x -}", 0, uint32(len("{- {- x -}")), len("{- {- x -}")},
		{"solitary_brace_inside_comment", "{- {x -}", 0, uint32(len("{- {x -}")), len("{- {x -}")},
		{"malformed_opening_without_dash", "{x", 0, 0, len("{x")},
		{"opening_at_eof", "{-", 0, uint32(len("{-")), len("{-")},
	}
	for _, tc := range cases {
		got := portScan(sc, sc.Create(), tc.input, valid)
		if !got.ok || got.pos != tc.wantPos {
			t.Fatalf("%s: got ok=%v pos=%d, want ok=true pos=%d", tc.name, got.ok, got.pos, tc.wantPos)
		}
		if !got.hasTok || got.sym != wantSym || got.start != tc.wantStart || got.end != tc.wantEnd {
			t.Fatalf("%s: got hasTok=%v sym=%d [%d,%d), want sym=%d [%d,%d)", tc.name, got.hasTok, got.sym, got.start, got.end, wantSym, tc.wantStart, tc.wantEnd)
		}
	}

	deep := strings.Repeat("{-", 32768)
	got := portScan(sc, sc.Create(), deep, valid)
	if !got.ok || !got.hasTok || got.sym != wantSym || got.start != 0 || got.end != uint32(len(deep)) || got.pos != len(deep) {
		t.Fatalf("deep nested comment: got ok=%v hasTok=%v sym=%d [%d,%d) pos=%d, want ok=true sym=%d [0,%d) pos=%d", got.ok, got.hasTok, got.sym, got.start, got.end, got.pos, wantSym, len(deep), len(deep))
	}
}
