//go:build cgo

package corecords

/*
#cgo CFLAGS: -I${SRCDIR}/../coracle/include -I${SRCDIR}/../coracle/src -std=c11 -D_POSIX_C_SOURCE=200112L -D_DEFAULT_SOURCE
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include "tree_sitter/api.h"

static bool ccore_tree_clean(const TSTree *tree, uint32_t len) {
  if (!tree) return false;
  TSNode root = ts_tree_root_node(tree);
  if (ts_node_is_null(root) ||
      ts_node_end_byte(root) != len ||
      ts_node_has_error(root) ||
      ts_node_is_error(root) ||
      ts_node_is_missing(root)) {
    return false;
  }
  // Allow leading hidden extras (such as fixed-format COBOL columns 0-5
  // skipped before the first token) while rejecting empty/whitespace-only
  // parses on non-empty inputs.
  if (len > 0 && ts_node_start_byte(root) > 0 &&
      (ts_node_start_byte(root) >= ts_node_end_byte(root) || ts_node_child_count(root) == 0)) {
    return false;
  }
  TSTreeCursor cursor = ts_tree_cursor_new(root);
  bool clean = true;
  bool descending = true;
  for (;;) {
    if (descending) {
      TSNode n = ts_tree_cursor_current_node(&cursor);
      if (ts_node_is_error(n) || ts_node_is_missing(n)) {
        clean = false;
        break;
      }
      if (ts_tree_cursor_goto_first_child(&cursor)) {
        continue;
      }
    }
    if (ts_tree_cursor_goto_next_sibling(&cursor)) {
      descending = true;
      continue;
    }
    if (!ts_tree_cursor_goto_parent(&cursor)) {
      break;
    }
    descending = false;
  }
  ts_tree_cursor_delete(&cursor);
  return clean;
}

static bool ccore_parse_clean(const TSLanguage *lang, const char *src, uint32_t len) {
  TSParser *parser = ts_parser_new();
  if (!parser) return false;
  if (!ts_parser_set_language(parser, lang)) {
    ts_parser_delete(parser);
    return false;
  }
  TSTree *tree = ts_parser_parse_string(parser, NULL, src, len);
  bool clean = ccore_tree_clean(tree, len);
  if (tree) ts_tree_delete(tree);
  ts_parser_delete(parser);
  return clean;
}

typedef struct {
  TSParser *parser;
  TSTree *tree;
} ccore_clean_session;

static ccore_clean_session *ccore_clean_session_new(const TSLanguage *lang, const char *src, uint32_t len) {
  TSParser *parser = ts_parser_new();
  if (!parser) return NULL;
  if (!ts_parser_set_language(parser, lang)) {
    ts_parser_delete(parser);
    return NULL;
  }
  TSTree *tree = ts_parser_parse_string(parser, NULL, src, len);
  if (!ccore_tree_clean(tree, len)) {
    if (tree) ts_tree_delete(tree);
    ts_parser_delete(parser);
    return NULL;
  }
  ccore_clean_session *s = (ccore_clean_session *)malloc(sizeof(ccore_clean_session));
  if (!s) {
    ts_tree_delete(tree);
    ts_parser_delete(parser);
    return NULL;
  }
  s->parser = parser;
  s->tree = tree;
  return s;
}

static bool ccore_clean_session_try_edit(
  ccore_clean_session *s,
  uint32_t start_byte, uint32_t old_end_byte, uint32_t new_end_byte,
  uint32_t start_row, uint32_t start_col,
  uint32_t old_end_row, uint32_t old_end_col,
  uint32_t new_end_row, uint32_t new_end_col,
  const char *src, uint32_t len
) {
  if (!s || !s->parser || !s->tree) return false;
  TSTree *edited = ts_tree_copy(s->tree);
  if (!edited) return false;
  TSInputEdit edit = {
    .start_byte = start_byte,
    .old_end_byte = old_end_byte,
    .new_end_byte = new_end_byte,
    .start_point = {start_row, start_col},
    .old_end_point = {old_end_row, old_end_col},
    .new_end_point = {new_end_row, new_end_col},
  };
  ts_tree_edit(edited, &edit);
  TSTree *next = ts_parser_parse_string(s->parser, edited, src, len);
  ts_tree_delete(edited);
  if (!ccore_tree_clean(next, len)) {
    if (next) ts_tree_delete(next);
    return false;
  }
  ts_tree_delete(s->tree);
  s->tree = next;
  return true;
}

static void ccore_clean_session_close(ccore_clean_session *s) {
  if (!s) return;
  if (s->tree) ts_tree_delete(s->tree);
  if (s->parser) ts_parser_delete(s->parser);
  free(s);
}
*/
import "C"

import (
	"unsafe"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// CleanEdit mirrors TSInputEdit for CleanSession.TryEdit.
type CleanEdit struct {
	StartByte   uint32
	OldEndByte  uint32
	NewEndByte  uint32
	StartRow    uint32
	StartCol    uint32
	OldEndRow   uint32
	OldEndCol   uint32
	NewEndRow   uint32
	NewEndCol   uint32
}

// ParseClean parses text directly with C's ts_parser_parse_string and reports
// whether the resulting tree covers text with no error or missing nodes.
// Calling ts_parser_parse_string avoids the Go binding's readUTF8 callback,
// which retains every read chunk until parse completion and can exhaust memory
// on grammars with heavy external-scanner backtracking.
func ParseClean(lang *sitter.Language, text []byte) bool {
	if lang == nil || lang.Inner == nil {
		return false
	}
	var ptr *C.char
	if len(text) > 0 {
		ptr = (*C.char)(C.CBytes(text))
		defer C.free(unsafe.Pointer(ptr))
	} else {
		var empty C.char
		ptr = &empty
	}
	return bool(C.ccore_parse_clean((*C.TSLanguage)(unsafe.Pointer(lang.Inner)), ptr, C.uint32_t(len(text))))
}

// CleanSession checks a chain of edits incrementally against pinned C using
// ts_parser_parse_string, avoiding O(N) full-file reparses during 1,000-edit
// workload preparation (and avoiding repeated leaks in upstream C scanners such
// as tree-sitter-djot's deserialize path).
type CleanSession struct {
	inner *C.ccore_clean_session
}

// NewCleanSession parses initial with pinned C and returns a session if the
// resulting tree covers initial cleanly with no error or missing nodes.
func NewCleanSession(lang *sitter.Language, initial []byte) *CleanSession {
	if lang == nil || lang.Inner == nil {
		return nil
	}
	var ptr *C.char
	if len(initial) > 0 {
		ptr = (*C.char)(C.CBytes(initial))
		defer C.free(unsafe.Pointer(ptr))
	} else {
		var empty C.char
		ptr = &empty
	}
	inner := C.ccore_clean_session_new((*C.TSLanguage)(unsafe.Pointer(lang.Inner)), ptr, C.uint32_t(len(initial)))
	if inner == nil {
		return nil
	}
	return &CleanSession{inner: inner}
}

// TryEdit applies edit incrementally to a copy of the current tree and parses
// next. If the resulting tree is clean, it becomes the session's current tree
// and TryEdit returns true; otherwise the previous tree is kept unchanged.
func (s *CleanSession) TryEdit(e CleanEdit, next []byte) bool {
	if s == nil || s.inner == nil {
		return false
	}
	var ptr *C.char
	if len(next) > 0 {
		ptr = (*C.char)(C.CBytes(next))
		defer C.free(unsafe.Pointer(ptr))
	} else {
		var empty C.char
		ptr = &empty
	}
	return bool(C.ccore_clean_session_try_edit(
		s.inner,
		C.uint32_t(e.StartByte), C.uint32_t(e.OldEndByte), C.uint32_t(e.NewEndByte),
		C.uint32_t(e.StartRow), C.uint32_t(e.StartCol),
		C.uint32_t(e.OldEndRow), C.uint32_t(e.OldEndCol),
		C.uint32_t(e.NewEndRow), C.uint32_t(e.NewEndCol),
		ptr, C.uint32_t(len(next)),
	))
}

// Close releases the underlying C parser and tree.
func (s *CleanSession) Close() {
	if s == nil || s.inner == nil {
		return
	}
	C.ccore_clean_session_close(s.inner)
	s.inner = nil
}
