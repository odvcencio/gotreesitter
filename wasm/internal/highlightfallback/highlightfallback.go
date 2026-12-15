// Package highlightfallback shares the WASM accepted_prefix fallback helper
// between wasm/runtime and wasm/grammargen.
package highlightfallback

import (
	"errors"

	"github.com/odvcencio/gotreesitter"
)

// IsAcceptedPrefixStop reports whether err is a ParseStoppedEarlyError
// with reason accepted_prefix.
func IsAcceptedPrefixStop(err error) bool {
	var stopped *gotreesitter.ParseStoppedEarlyError
	return errors.As(err, &stopped) && stopped.Reason == gotreesitter.ParseStopAcceptedPrefix
}

// WithFallback runs strict and, only when strict stops with accepted_prefix,
// releases any partial tree and falls back. A real safety stop (or any other
// error) is returned as-is with no fallback call.
func WithFallback(strict func([]byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error), fallback func([]byte) []gotreesitter.HighlightRange, src []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
	ranges, tree, err := strict(src)
	if err == nil || !IsAcceptedPrefixStop(err) {
		return ranges, tree, err
	}
	if tree != nil {
		tree.Release()
	}
	return fallback(src), nil, nil
}

// StrictWithAcceptedPrefixFallback runs strict highlighting and falls back to
// non-strict Highlight only on accepted_prefix stops.
func StrictWithAcceptedPrefixFallback(hl *gotreesitter.Highlighter, source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
	return WithFallback(func(src []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
		return hl.HighlightIncrementalStrict(src, nil)
	}, hl.Highlight, source)
}
