// The plain C baseline of the runtime comparison (../runtime_comparison_test.go).
//
// It runs tree-sitter as a C program does: an optimized build of the runtime, the
// C library's allocator, one thread, and no Go code in the process. The runtime
// sources and the grammar library are the ones that the CGo binding uses.
//
// Usage: plain_c <grammar library> <grammar function>
//
// It reads commands from standard input and answers each with one line, "ok" and
// numbers, or "error" and a message. Times are in nanoseconds and cover only the
// tree-sitter calls.
//
//   texts <a> <b>    two texts of a and b bytes follow this line
//   parse <count>    parse the first text and delete the tree, count times: ok <time>
//   query <bytes>    a query of that many bytes follows this line
//   open             parse the first text and keep the tree
//   keystrokes <count> <start byte> <old end byte> <new end byte>
//        <start row> <start column> <old end row> <old end column> <new end row> <new end column>
//                    count times: edit the kept tree, reparse the other text and
//                    delete the old tree, then run the query over the new tree.
//                    The edit turns the first text into the second. Every second
//                    keystroke reverses it. The answer is
//                    ok <time of the edits> <time of the queries> <matches> <captures>
//                    with the counts of the last query.
//   tree             ok <digest of every node in the kept tree>
//   matches          ok <digest of every match in the kept tree>
//
// A digest is the FNV-1a hash of a text that bindingNodes and bindingMatches in
// ../runtime_comparison_test.go also write.

#include <dlfcn.h>
#include <inttypes.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <tree_sitter/api.h>

static void fail(const char *message) {
  printf("error %s\n", message);
  exit(1);
}

static int64_t now(void) {
  struct timespec time;
  clock_gettime(CLOCK_MONOTONIC, &time);
  return (int64_t)time.tv_sec * 1000000000 + time.tv_nsec;
}

static uint32_t read_number(void) {
  uint32_t number;
  if (scanf("%" SCNu32, &number) != 1) fail("expected a number");
  return number;
}

static char *read_bytes(uint32_t length) {
  char *bytes = malloc((size_t)length + 1);
  if (!bytes || fread(bytes, 1, length, stdin) != length) fail("the input ended early");
  bytes[length] = 0;
  return bytes;
}

static TSPoint read_point(void) {
  TSPoint point;
  point.row = read_number();
  point.column = read_number();
  return point;
}

static void count_matches(const TSQuery *query, const TSTree *tree, uint32_t *matches, uint32_t *captures) {
  *matches = *captures = 0;
  TSQueryCursor *cursor = ts_query_cursor_new();
  ts_query_cursor_exec(cursor, query, ts_tree_root_node(tree));
  for (TSQueryMatch match; ts_query_cursor_next_match(cursor, &match);) {
    ++*matches;
    *captures += match.capture_count;
  }
  ts_query_cursor_delete(cursor);
}

// Adds formatted text to an FNV-1a hash.
static void hash_text(uint64_t *hash, const char *format, ...) {
  char text[4096];
  va_list arguments;
  va_start(arguments, format);
  int length = vsnprintf(text, sizeof text, format, arguments);
  va_end(arguments);
  if (length < 0 || (size_t)length >= sizeof text) fail("a node type or a capture name is too long");
  for (int i = 0; i < length; i++) *hash = (*hash ^ (uint8_t)text[i]) * UINT64_C(1099511628211);
}

static const uint64_t empty_hash = UINT64_C(14695981039346656037);

static uint64_t hash_nodes(const TSTree *tree) {
  uint64_t hash = empty_hash;
  int depth = 0;
  TSTreeCursor cursor = ts_tree_cursor_new(ts_tree_root_node(tree));
  for (;;) {
    TSNode node = ts_tree_cursor_current_node(&cursor);
    hash_text(&hash, "%d %s %" PRIu32 " %" PRIu32 "\n", depth, ts_node_type(node), ts_node_start_byte(node), ts_node_end_byte(node));
    if (ts_tree_cursor_goto_first_child(&cursor)) {
      depth++;
      continue;
    }
    while (!ts_tree_cursor_goto_next_sibling(&cursor)) {
      if (!ts_tree_cursor_goto_parent(&cursor)) {
        ts_tree_cursor_delete(&cursor);
        return hash;
      }
      depth--;
    }
  }
}

static uint64_t hash_matches(const TSQuery *query, const TSTree *tree) {
  uint64_t hash = empty_hash;
  TSQueryCursor *cursor = ts_query_cursor_new();
  ts_query_cursor_exec(cursor, query, ts_tree_root_node(tree));
  for (TSQueryMatch match; ts_query_cursor_next_match(cursor, &match);) {
    hash_text(&hash, "%d", match.pattern_index);
    for (uint16_t i = 0; i < match.capture_count; i++) {
      uint32_t length;
      TSNode node = match.captures[i].node;
      hash_text(&hash, " %s %" PRIu32 " %" PRIu32, ts_query_capture_name_for_id(query, match.captures[i].index, &length),
                ts_node_start_byte(node), ts_node_end_byte(node));
    }
    hash_text(&hash, "\n");
  }
  ts_query_cursor_delete(cursor);
  return hash;
}

int main(int argc, char **argv) {
  if (argc != 3) fail("usage: plain_c <grammar library> <grammar function>");
  void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
  if (!library) fail(dlerror());
  const TSLanguage *(*grammar)(void);
  *(void **)&grammar = dlsym(library, argv[2]);
  if (!grammar) fail(dlerror());
  const TSLanguage *language = grammar();
  TSParser *parser = ts_parser_new();
  if (!ts_parser_set_language(parser, language)) fail("the runtime does not support the grammar");

  char *texts[2] = {NULL, NULL};
  uint32_t lengths[2] = {0, 0};
  int current = 0;  // the text that the kept tree describes
  TSTree *tree = NULL;
  TSQuery *query = NULL;

  char command[16];
  while (scanf("%15s", command) == 1) {
    if (!strcmp(command, "texts")) {
      for (int i = 0; i < 2; i++) lengths[i] = read_number();
      getchar();  // the end of the command line
      for (int i = 0; i < 2; i++) {
        free(texts[i]);
        texts[i] = read_bytes(lengths[i]);
      }
      printf("ok\n");
    } else if (!strcmp(command, "parse")) {
      uint32_t count = read_number();
      int64_t start = now();
      for (uint32_t i = 0; i < count; i++) {
        TSTree *fresh = ts_parser_parse_string(parser, NULL, texts[0], lengths[0]);
        if (!fresh) fail("the parse returned no tree");
        ts_tree_delete(fresh);
      }
      printf("ok %" PRId64 "\n", now() - start);
    } else if (!strcmp(command, "open")) {
      if (tree) {
        ts_tree_delete(tree);
        tree = NULL;
      }
      current = 0;
      tree = ts_parser_parse_string(parser, NULL, texts[0], lengths[0]);
      if (!tree) fail("the parse returned no tree");
      printf("ok\n");
    } else if (!strcmp(command, "keystrokes")) {
      uint32_t count = read_number(), matches = 0, captures = 0;
      TSInputEdit edits[2];
      edits[0].start_byte = read_number();
      edits[0].old_end_byte = read_number();
      edits[0].new_end_byte = read_number();
      edits[0].start_point = read_point();
      edits[0].old_end_point = read_point();
      edits[0].new_end_point = read_point();
      edits[1] = edits[0];
      edits[1].old_end_byte = edits[0].new_end_byte;
      edits[1].new_end_byte = edits[0].old_end_byte;
      edits[1].old_end_point = edits[0].new_end_point;
      edits[1].new_end_point = edits[0].old_end_point;
      if (!tree || !query) fail("keystrokes needs an open tree and a query");
      int64_t editing = 0, querying = 0;
      for (uint32_t i = 0; i < count; i++) {
        int64_t start = now();
        ts_tree_edit(tree, &edits[current]);
        current = !current;
        TSTree *next = ts_parser_parse_string(parser, tree, texts[current], lengths[current]);
        if (!next) fail("the reparse returned no tree");
        ts_tree_delete(tree);
        tree = next;
        int64_t edited = now();
        count_matches(query, tree, &matches, &captures);
        editing += edited - start;
        querying += now() - edited;
      }
      printf("ok %" PRId64 " %" PRId64 " %" PRIu32 " %" PRIu32 "\n", editing, querying, matches, captures);
    } else if (!strcmp(command, "query")) {
      uint32_t length = read_number(), offset;
      getchar();
      char *source = read_bytes(length);
      TSQueryError problem;
      if (query) {
        ts_query_delete(query);
        query = NULL;
      }
      query = ts_query_new(language, source, length, &offset, &problem);
      free(source);
      if (!query) fail("the grammar does not accept the query");
      printf("ok\n");
    } else if (!strcmp(command, "tree")) {
      if (!tree) fail("no tree is open");
      printf("ok %" PRId64 "\n", (int64_t)hash_nodes(tree));
    } else if (!strcmp(command, "matches")) {
      if (!tree || !query) fail("matches needs an open tree and a query");
      printf("ok %" PRId64 "\n", (int64_t)hash_matches(query, tree));
    } else {
      fail("unknown command");
    }
    fflush(stdout);
  }
  return 0;
}
