//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
)

// emitcOracleLang is a small caller-supplied Language for direct-DFA and
// hand-table fixtures (mirrors the grammargen package test helper).
func emitcOracleLang(names []string, tokenCount uint32, states []engine.LexState) *gotreesitter.Language {
	meta := make([]engine.SymbolMetadata, len(names))
	for i := range meta {
		meta[i] = engine.SymbolMetadata{Visible: true, Named: i > 0}
	}
	return langtables.New(&engine.LanguageFields{
		LanguageVersion:    14,
		SymbolCount:        uint32(len(names)),
		TokenCount:         tokenCount,
		StateCount:         2,
		LargeStateCount:    1,
		InitialState:       1,
		SymbolNames:        names,
		SymbolMetadata:     meta,
		FieldNames:         []string{""},
		ParseTable:         [][]uint16{make([]uint16, len(names))},
		SmallParseTable:    []uint16{0},
		SmallParseTableMap: []uint32{0},
		ParseActions:       []engine.ParseActionEntry{{}},
		LexStates:          states,
		LexModes:           make([]engine.LexMode, 2), // both start in lexer state 0
		ProductionIDCount:  0,
		ExternalTokenCount: 0,
	})
}

func emitcCoracleDir(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("internal", "coracle"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(abs, "src", "parser.h")); err != nil {
		t.Fatalf("vendored coracle missing: %v", err)
	}
	return abs
}

// emitcOracleCompile compiles emitted parser C against the vendored pinned
// (0.27.1) coracle runtime. When includeParser is true the emitted source is
// NOT compiled separately; the main program must #include "parser.c" (used
// to reach the static ts_lex for direct-DFA fixtures).
func emitcOracleCompile(t *testing.T, code, mainC string, extraFiles map[string]string, includeParser bool) string {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Fatalf("C compiler required for pinned EmitC test: %v", err)
	}
	coracle := emitcCoracleDir(t)
	tmp := t.TempDir()
	includeDir := filepath.Join(tmp, "include", "tree_sitter")
	if err := os.MkdirAll(includeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	header, err := os.ReadFile(filepath.Join(coracle, "src", "parser.h"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(includeDir, "parser.h"), header, 0o644); err != nil {
		t.Fatal(err)
	}
	parserPath := filepath.Join(tmp, "parser.c")
	if err := os.WriteFile(parserPath, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(tmp, "main.c")
	if err := os.WriteFile(mainPath, []byte(mainC), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"-std=c11", "-O0", "-D_DEFAULT_SOURCE",
		"-I" + filepath.Join(tmp, "include"),
		"-I" + tmp,
		"-I" + filepath.Join(coracle, "include"),
		"-I" + filepath.Join(coracle, "src"),
		"-ffunction-sections", "-fdata-sections",
	}
	if !includeParser {
		args = append(args, parserPath)
	}
	args = append(args, mainPath)
	for name, content := range extraFiles {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, p)
	}
	args = append(args, filepath.Join(coracle, "src", "lib.c"),
		"-Wl,--gc-sections", "-pthread", "-o", filepath.Join(tmp, "probe"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, cc, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("compile emitted C failed: %v\n%s", err, out)
	}
	return filepath.Join(tmp, "probe")
}

func emitcOracleRun(t *testing.T, artifact string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, artifact, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run probe %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func emitcWriteInput(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const emitcWalkerAllMainC = `#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <tree_sitter/api.h>
const TSLanguage *LANG_FN(void);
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
  if (!ts_parser_set_language(p, LANG_FN())) return 3;
  TSTree *t = ts_parser_parse_string(p, NULL, buf, (uint32_t)got);
  TSNode root = ts_tree_root_node(t);
  walk(root, stdout); fputc('\n', stdout);
  printf("has_error=%d start=%u end=%u\n", ts_node_has_error(root),
         ts_node_start_byte(root), ts_node_end_byte(root));
  ts_tree_delete(t); ts_parser_delete(p); free(buf); return 0;
}
`

func emitcWalkerNamedMainCFor(fn string) string {
	return strings.ReplaceAll(`#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <tree_sitter/api.h>
const TSLanguage *LANG_FN(void);
static void walk(TSNode n, FILE *out) {
  if (!ts_node_is_named(n)) return;
  fputc('(', out); fputs(ts_node_type(n), out);
  uint32_t c = ts_node_named_child_count(n);
  for (uint32_t i = 0; i < c; i++) { fputc(' ', out); walk(ts_node_named_child(n, i), out); }
  fputc(')', out);
}
int main(int argc, char **argv) {
  if (argc < 2) return 2;
  FILE *f = fopen(argv[1], "rb"); if (!f) return 2;
  fseek(f, 0, SEEK_END); long sz = ftell(f); fseek(f, 0, SEEK_SET);
  char *buf = malloc(sz > 0 ? sz : 1); size_t got = fread(buf, 1, sz, f); fclose(f);
  TSParser *p = ts_parser_new();
  if (!ts_parser_set_language(p, LANG_FN())) return 3;
  TSTree *t = ts_parser_parse_string(p, NULL, buf, (uint32_t)got);
  TSNode root = ts_tree_root_node(t);
  walk(root, stdout); fputc('\n', stdout);
  printf("has_error=%d\n", ts_node_has_error(root));
  ts_tree_delete(t); ts_parser_delete(p); free(buf); return 0;
}
`, "LANG_FN", fn)
}
