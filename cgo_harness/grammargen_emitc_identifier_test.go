//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
)

func TestEmitCIdentifierValidationPinned(t *testing.T) {
	g := grammargen.NewGrammar("ident_fields")
	g.Define("root", grammargen.Seq(
		grammargen.Field("left-hand", grammargen.Sym("id")),
		grammargen.Field("aDASHb", grammargen.Sym("id")),
		grammargen.Field("x.y", grammargen.Sym("id")),
	))
	g.Define("id", grammargen.Pat(`[a-z]+`))
	g.SetExtras(grammargen.Pat(`\s`))
	code, err := grammargen.GenerateC(g)
	if err != nil {
		t.Fatalf("GenerateC: %v", err)
	}
	for _, bad := range []string{"field_left-hand", "field_x.y"} {
		if strings.Contains(code, bad) {
			t.Fatalf("emitted invalid identifier %q", bad)
		}
	}
	main := `
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <tree_sitter/api.h>
const TSLanguage *tree_sitter_ident_fields(void);
static char *slurp(const char *path, uint32_t *len) {
  FILE *f = fopen(path, "rb"); if (!f) exit(2);
  fseek(f, 0, SEEK_END); long sz = ftell(f); fseek(f, 0, SEEK_SET);
  char *b = malloc(sz > 0 ? sz : 1); *len = (uint32_t)fread(b, 1, sz, f); fclose(f); return b;
}
int main(int argc, char **argv) {
  if (argc < 2) return 2;
  uint32_t len; char *src = slurp(argv[1], &len);
  const TSLanguage *lang = tree_sitter_ident_fields();
  const char *fields[] = {"left-hand", "aDASHb", "x.y"};
  for (int i = 0; i < 3; i++) {
    TSFieldId id = ts_language_field_id_for_name(lang, fields[i], (uint32_t)strlen(fields[i]));
    printf("field %s id=%u\n", fields[i], id);
    if (id == 0) return 4;
  }
  TSParser *p = ts_parser_new(); ts_parser_set_language(p, lang);
  TSTree *t = ts_parser_parse_string(p, NULL, src, len);
  TSNode root = ts_tree_root_node(t);
  printf("has_error=%d root=%s\n", ts_node_has_error(root), ts_node_type(root));
  for (int i = 0; i < 3; i++) {
    TSNode child = ts_node_child_by_field_name(root, fields[i], (uint32_t)strlen(fields[i]));
    printf("child %s %s\n", fields[i], ts_node_is_null(child) ? "NULL" : ts_node_type(child));
    if (ts_node_is_null(child)) return 5;
  }
  ts_tree_delete(t); ts_parser_delete(p); free(src); return 0;
}
`
	artifact := emitcOracleCompile(t, code, main, nil, false)
	out := emitcOracleRun(t, artifact, emitcWriteInput(t, "aa bb cc"))
	t.Logf("out=%s", out)
	for _, want := range []string{"field left-hand id=", "field aDASHb id=", "field x.y id=", "has_error=0", "child left-hand id", "child aDASHb id", "child x.y id"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %s", want, out)
		}
	}
	// Distinct field ids.
	ids := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "field ") {
			parts := strings.Fields(line)
			ids[parts[len(parts)-1]] = true
		}
	}
	if len(ids) != 3 {
		t.Errorf("field ids not distinct: %v (%s)", ids, out)
	}
}
