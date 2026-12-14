//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
)

// Direct-DFA main: includes the emitted parser.c so it can call the static
// ts_lex with a fake TSLexer. argv: <start-state> <input>
const emitcDirectLexMainC = `#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "parser.c"
typedef struct { const char *src; size_t len, pos, end, start; } Fake;
static Fake *cur;
static void fake_advance(TSLexer *lx, bool skip) {
  (void)lx;
  if (cur->pos < cur->len) {
    unsigned char c = (unsigned char)cur->src[cur->pos];
    cur->pos += (c < 0x80) ? 1 : 2;
    if (cur->pos > cur->len) cur->pos = cur->len;
    if (skip) cur->start = cur->pos;
  }
  lx->lookahead = cur->pos < cur->len ? (unsigned char)cur->src[cur->pos] : 0;
}
static void fake_mark_end(TSLexer *lx) { (void)lx; cur->end = cur->pos; }
static bool fake_eof(const TSLexer *lx) { (void)lx; return cur->pos >= cur->len; }
static uint32_t fake_column(const TSLexer *lx) {
  (void)lx; uint32_t col = 0;
  for (size_t i = 0; i < cur->pos; i++) col = cur->src[i] == '\n' ? 0 : col + 1;
  return col;
}
static bool fake_range_start(const TSLexer *lx) { (void)lx; return false; }
int main(int argc, char **argv) {
  if (argc < 3) return 2;
  int state = atoi(argv[1]);
  Fake f; memset(&f, 0, sizeof(f));
  f.src = argv[2]; f.len = strlen(argv[2]); cur = &f;
  TSLexer lx; memset(&lx, 0, sizeof(lx));
  lx.advance = fake_advance; lx.mark_end = fake_mark_end; lx.eof = fake_eof;
  lx.get_column = fake_column; lx.is_at_included_range_start = fake_range_start;
  lx.lookahead = f.len ? (unsigned char)f.src[0] : 0;
  bool ok = ts_lex(&lx, (TSStateId)state);
  printf("result=%d sym=%u end=%zu start=%zu\n", ok ? 1 : 0, lx.result_symbol, f.end, f.start);
  return 0;
}
`

func emitcDirectLex(t *testing.T, code string, state int, inputs ...string) map[string]string {
	t.Helper()
	artifact := emitcOracleCompile(t, code, emitcDirectLexMainC, nil, true)
	out := map[string]string{}
	for _, in := range inputs {
		got := strings.TrimSpace(emitcOracleRun(t, artifact, fmt.Sprint(state), in))
		out[in] = got
		t.Logf("lex(%d, %q) = %s", state, in, got)
	}
	return out
}

func TestEmitCConditionalAcceptTokenPinned(t *testing.T) {
	names := []string{"", "a_tok", "ab_tok", "root"}
	lang := emitcOracleLang(names, 3, []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{AcceptToken: 1, Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'b', Hi: 'b', NextState: 2}}},
		{AcceptEOF: true, Default: -1, EOF: -1},
	})
	code, err := grammargen.EmitC("cond_test", lang)
	if err != nil {
		t.Fatalf("EmitC: %v", err)
	}
	got := emitcDirectLex(t, code, 0, "", "a", "ab", "abx")
	want := map[string]string{
		"":    "result=0",
		"a":   "result=1 sym=1 end=1",
		"ab":  "result=1 sym=0 end=2",
		"abx": "result=1 sym=1 end=1", // A7-36: original a acceptance, not EOF overwrite
	}
	for in, w := range want {
		if !strings.Contains(got[in], w) {
			t.Errorf("input %q: got %q, want substring %q", in, got[in], w)
		}
	}
}

func TestEmitCLexicalPrecedencePinned(t *testing.T) {
	names := []string{"", "a_tok", "ab_tok", "root"}
	build := func(prioA, prioAB int16) string {
		lang := emitcOracleLang(names, 3, []gotreesitter.LexState{
			{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
			{AcceptToken: 1, AcceptPriority: prioA, Default: -1, EOF: -1,
				Transitions: []gotreesitter.LexTransition{{Lo: 'b', Hi: 'b', NextState: 2}}},
			{AcceptToken: 2, AcceptPriority: prioAB, Default: -1, EOF: -1},
		})
		code, err := grammargen.EmitC("prio_test", lang)
		if err != nil {
			t.Fatalf("EmitC: %v", err)
		}
		return code
	}
	cases := []struct {
		name       string
		prioA      int16
		prioAB     int16
		input      string
		wantSubstr string
	}{
		{"higher prio short", 0, 1, "ab", "result=1 sym=1 end=1"},
		{"higher prio short at eof", 0, 1, "a", "result=1 sym=1 end=1"},
		{"higher prio long", 1, 0, "ab", "result=1 sym=2 end=2"},
		{"higher prio long then junk", 1, 0, "abx", "result=1 sym=2 end=2"},
		{"equal prio longest", 1, 1, "ab", "result=1 sym=2 end=2"},
		{"negative prio short", -5, 0, "ab", "result=1 sym=1 end=1"},
		{"empty", 0, 0, "", "result=1 sym=0 end=0"}, // start-state EOF synthesis
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := emitcDirectLex(t, build(tc.prioA, tc.prioAB), 0, tc.input)
			if !strings.Contains(got[tc.input], tc.wantSubstr) {
				t.Errorf("got %q want %q", got[tc.input], tc.wantSubstr)
			}
		})
	}
}

func TestEmitCImmediateAndSkipPrefixesPinned(t *testing.T) {
	names := []string{"", "x_tok", "y_tok", "root"}
	// Ordinary block 0-3 (x immediate-capable in ordinary mode, CRLF skip
	// into sink state 3); after-whitespace block 4-5 (y only).
	states := []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{
			{Lo: ' ', Hi: ' ', NextState: 0, Skip: true},
			{Lo: 'x', Hi: 'x', NextState: 1},
			{Lo: '\r', Hi: '\r', NextState: 2},
		}},
		{AcceptToken: 1, Default: -1, EOF: -1},
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: '\n', Hi: '\n', NextState: 3}}},
		{Skip: true, Default: -1, EOF: -1},
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{
			{Lo: ' ', Hi: ' ', NextState: 4, Skip: true},
			{Lo: 'y', Hi: 'y', NextState: 5},
		}},
		{AcceptToken: 2, Default: -1, EOF: -1},
	}
	lang := emitcOracleLang(names, 3, states)
	lang.LexModes[0].SetLexStateIndex(0)
	lang.LexModes[0].SetAfterWhitespaceLexStateIndex(4)
	lang.LexModes[1].SetLexStateIndex(0)
	lang.LexModes[1].SetAfterWhitespaceLexStateIndex(4)
	code, err := grammargen.EmitC("imm_test", lang)
	if err != nil {
		t.Fatalf("EmitC: %v", err)
	}
	got := emitcDirectLex(t, code, 0, "x", " x", " y", "\r\ny", "")
	want := map[string]string{
		"x":     "result=1 sym=1 end=1",
		" x":    "result=0", // immediate x must not become eligible after layout
		" y":    "result=1 sym=2 end=2",
		"\r\ny": "result=1 sym=2 end=3",
		"":      "result=1 sym=0 end=0", // start-state EOF synthesis
	}
	for in, w := range want {
		if !strings.Contains(got[in], w) {
			t.Errorf("input %q: got %q want %q", in, got[in], w)
		}
	}

	// Ambiguous skip prefix (trivia a vs token ab) is rejected at EmitC.
	amb := emitcOracleLang(names, 3, []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{Skip: true, Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'b', Hi: 'b', NextState: 2}}},
		{AcceptToken: 2, Default: -1, EOF: -1},
	})
	if _, err := grammargen.EmitC("imm_test", amb); err == nil {
		t.Fatal("EmitC accepted ambiguous skip prefix (trivia a vs token ab)")
	} else {
		t.Logf("ambiguous prefix rejected: %v", err)
	}
	// Backslash-newline style terminal skip (sink) emits fine.
	bs := emitcOracleLang(names, 3, []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: '\\', Hi: '\\', NextState: 1}}},
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: '\n', Hi: '\n', NextState: 2}}},
		{Skip: true, Default: -1, EOF: -1},
	})
	if _, err := grammargen.EmitC("imm_test", bs); err != nil {
		t.Fatalf("EmitC backslash-newline skip: %v", err)
	}
}
