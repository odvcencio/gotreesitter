//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
)

func TestEmitCNativeExternalScanner(t *testing.T) {
	g := grammargen.ExtScannerGrammar()
	lang, err := grammargen.GenerateLanguageForC(g)
	if err != nil {
		t.Fatalf("GenerateLanguageForC: %v", err)
	}
	idxOf := func(name string) int {
		for i, sym := range lang.ExternalSymbols {
			if lang.SymbolNames[sym] == name {
				return i
			}
		}
		t.Fatalf("external symbol %q not found in %v", name, lang.ExternalSymbols)
		return -1
	}
	indent, dedent, newline := idxOf("indent"), idxOf("dedent"), idxOf("newline")
	t.Logf("external indices indent=%d dedent=%d newline=%d", indent, dedent, newline)
	code, err := grammargen.GenerateC(g)
	if err != nil {
		t.Fatalf("GenerateC: %v", err)
	}
	for _, want := range []string{
		"tree_sitter_ext_test_external_scanner_create",
		"tree_sitter_ext_test_external_scanner_scan",
		".scan = tree_sitter_ext_test_external_scanner_scan,",
		".deserialize = tree_sitter_ext_test_external_scanner_deserialize,",
		".states = &ts_external_scanner_states[0][0],",
	} {
		if !strings.Contains(code, want) {
			t.Fatalf("emitted C lacks %q", want)
		}
	}
	stub := fmt.Sprintf(`
#include <stdlib.h>
#include <string.h>
#include <tree_sitter/parser.h>
#define EXT_INDENT %d
#define EXT_DEDENT %d
#define EXT_NEWLINE %d
int emitc_scanner_create_calls, emitc_scanner_destroy_calls;
int emitc_scanner_scan_calls, emitc_scanner_serialize_calls, emitc_scanner_deserialize_calls;
typedef struct { int indent; int need; } Payload;
void *tree_sitter_ext_test_external_scanner_create(void) {
  emitc_scanner_create_calls++;
  Payload *p = (Payload*)calloc(1, sizeof(Payload)); return p;
}
void tree_sitter_ext_test_external_scanner_destroy(void *payload) {
  emitc_scanner_destroy_calls++; free(payload);
}
unsigned tree_sitter_ext_test_external_scanner_serialize(void *payload, char *buf) {
  emitc_scanner_serialize_calls++;
  Payload *p = (Payload*)payload;
  memcpy(buf, &p->indent, sizeof(int)); memcpy(buf+sizeof(int), &p->need, sizeof(int));
  return 2*sizeof(int);
}
void tree_sitter_ext_test_external_scanner_deserialize(void *payload, const char *buf, unsigned len) {
  emitc_scanner_deserialize_calls++;
  if (len < 2*sizeof(int)) return;
  Payload *p = (Payload*)payload;
  memcpy(&p->indent, buf, sizeof(int)); memcpy(&p->need, buf+sizeof(int), sizeof(int));
}
bool tree_sitter_ext_test_external_scanner_scan(void *payload, TSLexer *lexer, const bool *valid) {
  emitc_scanner_scan_calls++;
  Payload *p = (Payload*)payload;
  if (lexer->eof(lexer)) {
    if (p->indent > 0 && valid[EXT_DEDENT]) {
      p->indent = 0; p->need = 0; lexer->result_symbol = EXT_DEDENT; return true;
    }
    return false;
  }
  if (valid[EXT_NEWLINE] && lexer->lookahead == '\n') {
    lexer->advance(lexer, false); p->need = 1; lexer->result_symbol = EXT_NEWLINE; return true;
  }
  if (valid[EXT_INDENT] && p->need) {
    int n = 0;
    while (lexer->lookahead == ' ' || lexer->lookahead == '\t') { lexer->advance(lexer, false); n++; }
    p->need = 0;
    if (n > p->indent) { p->indent = n; lexer->result_symbol = EXT_INDENT; return true; }
    return false;
  }
  if (valid[EXT_DEDENT] && p->indent > 0) {
    if (lexer->lookahead == '\n') lexer->advance(lexer, false);
    p->indent = 0; lexer->result_symbol = EXT_DEDENT; return true;
  }
  return false;
}
`, indent, dedent, newline)
	main := strings.ReplaceAll(`
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <tree_sitter/api.h>
const TSLanguage *tree_sitter_ext_test(void);
extern int emitc_scanner_create_calls, emitc_scanner_destroy_calls;
extern int emitc_scanner_scan_calls, emitc_scanner_serialize_calls, emitc_scanner_deserialize_calls;
static void walk(TSNode n, FILE *out) {
  uint32_t c = ts_node_child_count(n);
  if (c == 0) { fputs(ts_node_type(n), out); return; }
  fputc('(', out); fputs(ts_node_type(n), out);
  for (uint32_t i = 0; i < c; i++) { fputc(' ', out); walk(ts_node_child(n, i), out); }
  fputc(')', out);
}
int main(int argc, char **argv) {
  if (argc < 2) return 2;
  FILE *f = fopen(argv[1], "rb"); if (!f) return 2;
  fseek(f, 0, SEEK_END); long sz = ftell(f); fseek(f, 0, SEEK_SET);
  char *buf = malloc(sz > 0 ? sz : 1); size_t got = fread(buf, 1, sz, f); fclose(f);
  TSParser *p = ts_parser_new();
  if (!ts_parser_set_language(p, tree_sitter_ext_test())) return 3;
  TSTree *t = ts_parser_parse_string(p, NULL, buf, (uint32_t)got);
  TSNode root = ts_tree_root_node(t);
  walk(root, stdout); fputc('\n', stdout);
  printf("has_error=%d\ncreate=%d destroy=%d scan=%d serialize=%d deserialize=%d\n",
         ts_node_has_error(root), emitc_scanner_create_calls, emitc_scanner_destroy_calls,
         emitc_scanner_scan_calls, emitc_scanner_serialize_calls, emitc_scanner_deserialize_calls);
  ts_tree_delete(t); ts_parser_delete(p); free(buf); return 0;
}
`, "PLACEHOLDER", "")
	artifact := emitcOracleCompile(t, code, main, map[string]string{"scanner.c": stub}, false)
	cases := []struct {
		input   string
		wantSub []string
	}{
		{"", []string{"program", "has_error=0"}},
		{"x;", []string{"simple_statement", "identifier", "has_error=0"}},
		{"x:\n  y;", []string{"block", "has_error=0", "scan="}},
		{"x:\n  y;\n", []string{"block", "has_error=0"}},
	}
	for _, tc := range cases {
		out := emitcOracleRun(t, artifact, emitcWriteInput(t, tc.input))
		t.Logf("input %q -> %s", tc.input, out)
		for _, w := range tc.wantSub {
			if !strings.Contains(out, w) {
				t.Errorf("input %q: output lacks %q: %s", tc.input, w, out)
			}
		}
		if strings.Contains(out, "ERROR") {
			t.Errorf("input %q produced ERROR node: %s", tc.input, out)
		}
		if strings.Contains(tc.input, "\n") && !strings.Contains(out, "create=") {
			t.Errorf("missing scanner counters: %s", out)
		}
	}
	// Block inputs must actually invoke the native scanner.
	out := emitcOracleRun(t, artifact, emitcWriteInput(t, "x:\n  y;"))
	var create, destroy, scan, ser, deser int
	if _, err := fmt.Sscanf(out[strings.Index(out, "create="):], "create=%d destroy=%d scan=%d serialize=%d deserialize=%d", &create, &destroy, &scan, &ser, &deser); err != nil {
		t.Fatalf("parse counters from %q: %v", out, err)
	}
	if create < 1 || scan < 1 {
		t.Errorf("native scanner not invoked: create=%d scan=%d (%s)", create, scan, out)
	}
}
