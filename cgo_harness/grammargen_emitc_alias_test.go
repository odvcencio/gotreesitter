//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

const emitcQueryMainC = `#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <tree_sitter/api.h>
const TSLanguage *LANG_FN(void);
static char *slurp(const char *path, uint32_t *len) {
  FILE *f = fopen(path, "rb"); if (!f) exit(2);
  fseek(f, 0, SEEK_END); long sz = ftell(f); fseek(f, 0, SEEK_SET);
  char *b = malloc(sz > 0 ? sz : 1); *len = (uint32_t)fread(b, 1, sz, f); fclose(f); return b;
}
int main(int argc, char **argv) {
  if (argc < 3) return 2;
  const TSLanguage *lang = LANG_FN();
  uint32_t qlen; char *qsrc = slurp(argv[2], &qlen);
  uint32_t err_off = 0; TSQueryError err = TSQueryErrorNone;
  TSQuery *q = ts_query_new(lang, qsrc, qlen, &err_off, &err);
  if (!q) { printf("QUERY_ERROR type=%d offset=%u\n", err, err_off); return 3; }
  uint32_t slen; char *src = slurp(argv[1], &slen);
  TSParser *p = ts_parser_new(); ts_parser_set_language(p, lang);
  TSTree *t = ts_parser_parse_string(p, NULL, src, slen);
  TSQueryCursor *cur = ts_query_cursor_new();
  ts_query_cursor_exec(cur, q, ts_tree_root_node(t));
  TSQueryMatch m;
  while (ts_query_cursor_next_match(cur, &m)) {
    for (uint32_t i = 0; i < m.capture_count; i++) {
      TSQueryCapture c = m.captures[i];
      uint32_t nlen = 0; const char *name = ts_query_capture_name_for_id(q, c.index, &nlen);
      TSNode n = c.node;
      printf("capture %s text=%.*s\n", name,
             (int)(ts_node_end_byte(n) - ts_node_start_byte(n)),
             src + ts_node_start_byte(n));
    }
  }
  ts_query_cursor_delete(cur); ts_query_delete(q); ts_tree_delete(t); ts_parser_delete(p);
  free(src); free(qsrc); return 0;
}
`

func emitcSingletonGrammar(t *testing.T, twoHidden bool) *grammargen.Grammar {
	t.Helper()
	g := grammargen.NewGrammar("singleton_alias_test")
	if twoHidden {
		g.Define("root", grammargen.Choice(
			grammargen.Alias(grammargen.Sym("_a"), "box", true),
			grammargen.Alias(grammargen.Sym("_b"), "box", true),
		))
	} else {
		g.Define("root", grammargen.Alias(grammargen.Sym("_a"), "box", true))
	}
	g.Define("_a", grammargen.Seq(grammargen.Str("("), grammargen.Sym("id"), grammargen.Str(")")))
	g.Define("_b", grammargen.Seq(grammargen.Str("["), grammargen.Sym("id"), grammargen.Str("]")))
	g.Define("id", grammargen.Pat(`[a-z]+`))
	return g
}

func TestEmitCSingletonAliasQueryPinned(t *testing.T) {
	const query = "(box (id) @child) @parent\n"
	run := func(twoHidden bool, input, wantParent, wantChild string) {
		t.Helper()
		g := emitcSingletonGrammar(t, twoHidden)
		lang, err := grammargen.GenerateLanguageForC(g)
		if err != nil {
			t.Fatalf("GenerateLanguageForC: %v", err)
		}
		// Record the suspected shape.
		for _, wn := range []string{"_a", "_b", "box"} {
			found := false
			for _, n := range lang.SymbolNames {
				if n == wn {
					found = true
				}
			}
			t.Logf("twoHidden=%v symbol %q present=%v", twoHidden, wn, found)
		}
		code, err := grammargen.EmitC("singleton_alias_test", lang)
		if err != nil {
			t.Fatalf("EmitC: %v", err)
		}
		t.Logf("alias sequences=%v nonterm alias map=%v", langtables.Fields(lang).AliasSequences, langtables.Fields(lang).NonTerminalAliasMap)
		main := strings.ReplaceAll(emitcQueryMainC, "LANG_FN", "tree_sitter_singleton_alias_test")
		artifact := emitcOracleCompile(t, code, main, nil, false)
		qpath := emitcWriteInput(t, query)
		out := emitcOracleRun(t, artifact, emitcWriteInput(t, input), qpath)
		t.Logf("input=%q out=%s", input, out)
		if !strings.Contains(out, "capture parent text="+wantParent) {
			t.Errorf("input %q: missing parent capture %q in %s", input, wantParent, out)
		}
		if !strings.Contains(out, "capture child text="+wantChild) {
			t.Errorf("input %q: missing child capture %q in %s", input, wantChild, out)
		}
	}
	run(true, "(x)", "(x)", "x")
	run(true, "[y]", "[y]", "y")
	// Uniform single-hidden-rule control.
	run(false, "(x)", "(x)", "x")
}
