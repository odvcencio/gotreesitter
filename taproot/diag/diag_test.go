package diag_test

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/taproot/diag"
)

func TestRenderQuotesLine(t *testing.T) {
	src := []byte("let x = ;\nlet y = 1;")
	d := diag.Diagnostic{
		Code:     "ELIO0003",
		Severity: diag.SeverityError,
		Line:     1,
		Col:      9,
		Message:  "unexpected ';'",
		Hint:     "provide an expression",
	}
	out := diag.Render(src, d)

	// Must contain the code.
	if !strings.Contains(out, "ELIO0003") {
		t.Errorf("Render output missing code; got:\n%s", out)
	}
	// Must contain the source line text.
	if !strings.Contains(out, "let x = ;") {
		t.Errorf("Render output missing source line; got:\n%s", out)
	}
	// Must contain a caret indicator.
	if !strings.Contains(out, "^") {
		t.Errorf("Render output missing caret; got:\n%s", out)
	}
	// Must contain the message.
	if !strings.Contains(out, "unexpected ';'") {
		t.Errorf("Render output missing message; got:\n%s", out)
	}
	// Must contain the hint.
	if !strings.Contains(out, "provide an expression") {
		t.Errorf("Render output missing hint; got:\n%s", out)
	}
}

func TestRenderNoHint(t *testing.T) {
	src := []byte("bad source")
	d := diag.Diagnostic{
		Code:     "SEL0001",
		Severity: diag.SeverityError,
		Line:     1,
		Col:      1,
		Message:  "syntax error",
	}
	out := diag.Render(src, d)
	if !strings.Contains(out, "SEL0001") {
		t.Errorf("missing code in: %s", out)
	}
	if !strings.Contains(out, "bad source") {
		t.Errorf("missing source line in: %s", out)
	}
	// No hint section expected.
	if strings.Contains(out, "hint:") {
		t.Errorf("unexpected hint section in: %s", out)
	}
}

func TestRenderOutOfRangeLineGraceful(t *testing.T) {
	src := []byte("one line")
	d := diag.Diagnostic{
		Code:    "X0001",
		Line:    99, // beyond end of src
		Col:     1,
		Message: "oob",
	}
	// Must not panic, must still include message.
	out := diag.Render(src, d)
	if !strings.Contains(out, "oob") {
		t.Errorf("missing message in: %s", out)
	}
}

// TestRenderBoundedUTF8Caret checks that Render bounds caret padding by the
// source line, keeps the original column in the header, and aligns the caret
// by display width for UTF-8: one cell per ordinary rune, zero for combining
// marks, two for wide runes, one per malformed byte, tabs preserved.
func TestRenderBoundedUTF8Caret(t *testing.T) {
	cases := []struct {
		name string
		src  string
		col  int
		want string
	}{
		{
			name: "outOfRangeColumn",
			src:  "x",
			col:  10000,
			want: "X1 error: 1:10000 bad\n  x\n   ^\n",
		},
		{
			name: "insideUTF8",
			src:  "éx",
			col:  2,
			want: "X1 error: 1:2 bad\n  éx\n  ^\n",
		},
		{
			name: "afterMultibyte",
			src:  "éx",
			col:  3,
			want: "X1 error: 1:3 bad\n  éx\n   ^\n",
		},
		{
			name: "tab",
			src:  "\tx",
			col:  2,
			want: "X1 error: 1:2 bad\n  \tx\n  \t^\n",
		},
		{
			name: "combiningAfter",
			src:  "e\u0301x",
			col:  4,
			want: "X1 error: 1:4 bad\n  e\u0301x\n   ^\n",
		},
		{
			name: "combiningInside",
			src:  "e\u0301x",
			col:  3,
			want: "X1 error: 1:3 bad\n  e\u0301x\n   ^\n",
		},
		{
			name: "wideCJK",
			src:  "中x",
			col:  4,
			want: "X1 error: 1:4 bad\n  中x\n    ^\n",
		},
		{
			name: "emoji",
			src:  "😀x",
			col:  5,
			want: "X1 error: 1:5 bad\n  😀x\n    ^\n",
		},
		{
			name: "invalidUTF8",
			src:  "\xffx",
			col:  2,
			want: "X1 error: 1:2 bad\n  \xffx\n   ^\n",
		},
		{
			name: "negativeColumn",
			src:  "x",
			col:  -5,
			want: "X1 error: 1:-5 bad\n  x\n  ^\n",
		},
		{
			name: "zeroColumn",
			src:  "x",
			col:  0,
			want: "X1 error: 1:0 bad\n  x\n  ^\n",
		},
		{
			name: "endOfLine",
			src:  "ab",
			col:  3,
			want: "X1 error: 1:3 bad\n  ab\n    ^\n",
		},
		{
			name: "beyondEnd",
			src:  "ab",
			col:  999,
			want: "X1 error: 1:999 bad\n  ab\n    ^\n",
		},
		{
			name: "largeColumnProbe",
			src:  "x",
			col:  1 << 16,
			want: "X1 error: 1:65536 bad\n  x\n   ^\n",
		},
		{
			name: "billionColumn",
			src:  "x",
			col:  1000000000,
			want: "X1 error: 1:1000000000 bad\n  x\n   ^\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := diag.Render([]byte(c.src), diag.Diagnostic{Code: "X1", Line: 1, Col: c.col, Message: "bad"})
			// Check the bound before printing or comparing the whole
			// output: an unbounded Render must fail here with a
			// short message, never a full-output dump.
			if len(out) > 200 {
				snippet := out
				if len(snippet) > 64 {
					snippet = snippet[:64]
				}
				t.Fatalf("Render(src=%q, col=%d) length = %d, want bounded by source length (<=200); output prefix %q", c.src, c.col, len(out), snippet)
			}
			if out != c.want {
				t.Errorf("Render(src=%q, col=%d) =\n%q\nwant:\n%q", c.src, c.col, out, c.want)
			}
		})
	}
}
