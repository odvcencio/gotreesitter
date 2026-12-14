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
		"abx": "result=1 sym=1 end=1", // original a acceptance, not EOF overwrite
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
	// Empty-span clause (internal/ccore/lexdfa.go:420): the start state
	// accepts a zero-width token at priority 0, then 'a' reaches a token
	// at the worse priority 1. The consumed token replaces the empty
	// acceptance, exactly as Go's scanDFA resolves it.
	emptySpan := emitcOracleLang(names, 3, []gotreesitter.LexState{
		{AcceptToken: 1, AcceptPriority: 0, Default: -1, EOF: -1,
			Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{AcceptToken: 2, AcceptPriority: 1, Default: -1, EOF: -1},
	})
	code, err := grammargen.EmitC("prio_test", emptySpan)
	if err != nil {
		t.Fatalf("EmitC empty-span: %v", err)
	}
	gotEmpty := emitcDirectLex(t, code, 0, "a")
	if !strings.Contains(gotEmpty["a"], "result=1 sym=2 end=1") {
		t.Errorf("empty-span: got %q, want sym=2 (consumed token replaces zero-width prio-0 accept)", gotEmpty["a"])
	}
	// Skip reset (internal/ccore/lexdfa.go:571-580): 'a' accepts at
	// priority 0, a space is skipped, then 'b' accepts at the worse
	// priority 1. After the skip reset the earlier acceptance is empty,
	// so the token after the skip wins, with its start after the space.
	afterSkip := emitcOracleLang(names, 3, []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{AcceptToken: 1, AcceptPriority: 0, Default: -1, EOF: -1,
			Transitions: []gotreesitter.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}},
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'b', Hi: 'b', NextState: 3}}},
		{AcceptToken: 2, AcceptPriority: 1, Default: -1, EOF: -1},
	})
	code, err = grammargen.EmitC("prio_test", afterSkip)
	if err != nil {
		t.Fatalf("EmitC skip-reset: %v", err)
	}
	gotSkip := emitcDirectLex(t, code, 0, "a b")
	if !strings.Contains(gotSkip["a b"], "result=1 sym=2 end=3 start=2") {
		t.Errorf("skip-reset: got %q, want sym=2 end=3 start=2 (token after skip replaces pre-skip accept)", gotSkip["a b"])
	}
	// Skip-then-empty: 'a' accepts tok1 at priority 0, a space is
	// skipped, then the post-skip state accepts tok2 at priority 1 with
	// no further input. The empty post-skip acceptance must not replace
	// the pre-skip token. Pin only sym/end: the harness prints the token
	// start before the C runtime clamps it (C/lexer.c:447-457 sets start
	// to end when end < start). Dropping the + 1 in
	// emitc_token_start_pos = emitc_pos + 1 would give sym=2 end=2.
	skipThenEmpty := emitcOracleLang(names, 3, []gotreesitter.LexState{
		{Default: -1, EOF: -1, Transitions: []gotreesitter.LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{AcceptToken: 1, AcceptPriority: 0, Default: -1, EOF: -1,
			Transitions: []gotreesitter.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}},
		{AcceptToken: 2, AcceptPriority: 1, Default: -1, EOF: -1},
	})
	code, err = grammargen.EmitC("prio_test", skipThenEmpty)
	if err != nil {
		t.Fatalf("EmitC skip-then-empty: %v", err)
	}
	gotSkipEmpty := emitcDirectLex(t, code, 0, "a ")
	if !strings.Contains(gotSkipEmpty["a "], "result=1 sym=1 end=1") {
		t.Errorf("skip-then-empty: got %q, want sym=1 end=1 (pre-skip accept survives empty post-skip accept)", gotSkipEmpty["a "])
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
