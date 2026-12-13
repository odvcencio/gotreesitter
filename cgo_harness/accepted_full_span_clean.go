package cgoharness

import (
	"bytes"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// IsAcceptedFullSpanCleanGoTree reports whether a successful Go parse produced
// the corpus-policy clean result shared by perf_scan and parse_gap_report: the
// parse accepted without stopping early, its root covers from the first
// non-padding byte to len(source), and neither the root nor any descendant is
// an ERROR node. Pinned C starts the root after leading padding
// (C/tree.c:55-56), so a nonzero root start is accepted only when the bytes
// before it are nothing but whitespace or a leading UTF-8 BOM. Parse-call
// errors are handled by callers before this tree-only predicate.
func IsAcceptedFullSpanCleanGoTree(tree *gotreesitter.Tree, source []byte) bool {
	if tree == nil || uint64(len(source)) > uint64(^uint32(0)) || tree.ParseStoppedEarly() {
		return false
	}
	root := tree.RootNode()
	if root == nil {
		return false
	}
	start := root.StartByte()
	if uint64(start) > uint64(len(source)) {
		return false
	}
	if !isLeadingPadding(source[:start]) {
		return false
	}
	return root.EndByte() == uint32(len(source)) &&
		!root.HasError() &&
		!root.IsError()
}

func isLeadingPadding(prefix []byte) bool {
	prefix = bytes.TrimPrefix(prefix, []byte{0xef, 0xbb, 0xbf})
	for _, b := range prefix {
		switch b {
		case ' ', '\t', '\n', '\r', '\v', '\f':
			continue
		default:
			return false
		}
	}
	return true
}
