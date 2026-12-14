package cgoharness

import (
	"unicode"
	"unicode/utf8"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// IsAcceptedFullSpanCleanGoTree reports whether a successful Go parse produced
// the corpus-policy clean result shared by perf_scan and parse_gap_report: the
// parse accepted without stopping early, its root starts at or before the
// first non-padding byte (the first rune that is neither Unicode whitespace nor
// U+FEFF) and ends at len(source), and neither the root nor any descendant is
// an ERROR node. Pinned C starts the root after the bytes its grammar's lexer
// skipped (C/tree.c:55-56: ts_tree_root_node uses ts_subtree_padding(root)),
// and that padding is grammar-dependent: a grammar that lexes a leading
// newline or indentation as a token starts its root at byte 0, before the
// first non-padding byte. So the root start must be at or before that offset
// (every byte before the root is padding), not exactly at it. Parse-call
// errors are handled by callers before this tree-only predicate.
func IsAcceptedFullSpanCleanGoTree(tree *gotreesitter.Tree, source []byte) bool {
	if tree == nil || uint64(len(source)) > uint64(^uint32(0)) || tree.ParseStoppedEarly() {
		return false
	}
	root := tree.RootNode()
	if root == nil {
		return false
	}
	return goRootSpansSource(root, source) &&
		!root.HasError() &&
		!root.IsError()
}

// goRootSpansSource reports whether root starts at or before the first
// non-padding byte of source and ends at len(source). It is shared by
// IsAcceptedFullSpanCleanGoTree and perfScanClassifyGoFull; see the comment
// on IsAcceptedFullSpanCleanGoTree for the reason.
func goRootSpansSource(root *gotreesitter.Node, source []byte) bool {
	if root == nil || uint64(len(source)) > uint64(^uint32(0)) {
		return false
	}
	return uint64(root.StartByte()) <= uint64(leadingPaddingEnd(source)) &&
		uint64(root.EndByte()) == uint64(len(source))
}

// leadingPaddingEnd returns the byte offset of the first rune in source that
// is neither Unicode whitespace nor U+FEFF (BOM). Invalid UTF-8 decodes to
// utf8.RuneError, which is neither, so the scan stops there.
func leadingPaddingEnd(source []byte) int {
	end := 0
	for end < len(source) {
		r, size := utf8.DecodeRune(source[end:])
		if r == 0xFEFF || unicode.IsSpace(r) {
			end += size
			continue
		}
		break
	}
	return end
}
