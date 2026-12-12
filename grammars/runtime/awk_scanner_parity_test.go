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

// TestAwkCommentChainBoundedStack pins C/src/scanner.c:94-132: a chain of
// consecutive comments before else must not grow the Go stack with the
// number of comments. The deep case runs in a child process capped at a
// 256 KiB stack so a fatal stack overflow cannot take down this process.
func TestAwkCommentChainBoundedStack(t *testing.T) {
	if os.Getenv("GOTREESITTER_AWK_BOUNDED_STACK_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAwkCommentChainBoundedStack$", "-test.count=1", "-test.timeout=60s", "-test.v")
		cmd.Env = append(os.Environ(), "GOTREESITTER_AWK_BOUNDED_STACK_CHILD=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bounded-stack child: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "--- PASS: TestAwkCommentChainBoundedStack") {
			t.Fatalf("bounded-stack child did not pass:\n%s", out)
		}
		return
	}
	debug.SetMaxStack(256 << 10)

	sc := AwkExternalScanner{}
	valid := make([]bool, awkTokenCount)
	valid[awkTokIfElseSeparator] = true
	wantSym := awkDefaultSymTable[awkTokIfElseSeparator]
	cases := []struct {
		name      string
		input     string
		wantOK    bool
		wantStart uint32
		wantEnd   uint32
		wantPos   int
	}{
		{"empty_input", "", false, 0, 0, 0},
		{"comment_without_final_newline", "# tail", false, 0, 0, len("# tail")},
		{"single_comment_then_else", "#\nelse", true, 0, 0, len("#\nelse")},
		{"two_comments_then_else", "#a\n#b\nelse", true, 0, 0, len("#a\n#b\nelse")},
		{"else_without_comment", "else", true, 0, 0, len("else")},
		{"malformed_partial_else", "#\nels", false, 0, 0, len("#\nels")},
	}
	for _, tc := range cases {
		got := portScan(sc, nil, tc.input, valid)
		if got.ok != tc.wantOK || got.pos != tc.wantPos {
			t.Fatalf("%s: got ok=%v pos=%d, want ok=%v pos=%d", tc.name, got.ok, got.pos, tc.wantOK, tc.wantPos)
		}
		if tc.wantOK && (!got.hasTok || got.sym != wantSym || got.start != tc.wantStart || got.end != tc.wantEnd) {
			t.Fatalf("%s: got hasTok=%v sym=%d [%d,%d), want sym=%d [%d,%d)", tc.name, got.hasTok, got.sym, got.start, got.end, wantSym, tc.wantStart, tc.wantEnd)
		}
	}

	deep := strings.Repeat("#\n", 32768) + "else"
	got := portScan(sc, nil, deep, valid)
	if !got.ok || !got.hasTok || got.sym != wantSym || got.start != 0 || got.end != 0 || got.pos != len(deep) {
		t.Fatalf("deep comment chain: got ok=%v hasTok=%v sym=%d [%d,%d) pos=%d, want ok=true sym=%d [0,0) pos=%d", got.ok, got.hasTok, got.sym, got.start, got.end, got.pos, wantSym, len(deep))
	}
}
