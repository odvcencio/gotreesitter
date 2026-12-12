package main

import (
	"errors"
	"fmt"

	"github.com/odvcencio/gotreesitter"
)

// utf16EditBetween returns the smallest replacement that transforms oldSource
// into newSource. Boundaries are widened when necessary so an edit never
// splits a UTF-16 surrogate pair.
func utf16EditBetween(oldSource, newSource []uint16) (gotreesitter.UTF16Edit, bool) {
	prefix := 0
	for prefix < len(oldSource) && prefix < len(newSource) && oldSource[prefix] == newSource[prefix] {
		prefix++
	}
	if prefix == len(oldSource) && prefix == len(newSource) {
		return gotreesitter.UTF16Edit{
			StartCodeUnit:  uint32(prefix),
			OldEndCodeUnit: uint32(prefix),
			NewEndCodeUnit: uint32(prefix),
		}, false
	}
	for prefix > 0 && (!utf16Boundary(oldSource, prefix) || !utf16Boundary(newSource, prefix)) {
		prefix--
	}

	oldEnd := len(oldSource)
	newEnd := len(newSource)
	for oldEnd > prefix && newEnd > prefix && oldSource[oldEnd-1] == newSource[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for oldEnd < len(oldSource) && newEnd < len(newSource) &&
		(!utf16Boundary(oldSource, oldEnd) || !utf16Boundary(newSource, newEnd)) {
		oldEnd++
		newEnd++
	}

	return gotreesitter.UTF16Edit{
		StartCodeUnit:  uint32(prefix),
		OldEndCodeUnit: uint32(oldEnd),
		NewEndCodeUnit: uint32(newEnd),
	}, true
}

func utf16Boundary(source []uint16, offset int) bool {
	if offset <= 0 || offset >= len(source) {
		return true
	}
	return !isLeadSurrogate(source[offset-1]) || !isTrailSurrogate(source[offset])
}

func isLeadSurrogate(unit uint16) bool {
	return unit >= 0xd800 && unit <= 0xdbff
}

func isTrailSurrogate(unit uint16) bool {
	return unit >= 0xdc00 && unit <= 0xdfff
}

// runtimeDocument is a retained UTF-16 document: its current source, the
// tree parsed from that source, and the parser that produced it. It lives
// in this host-buildable file so document update logic can be tested
// outside js/wasm; the JavaScript entry points in main.go wrap it.
type runtimeDocument struct {
	runtime  runtimeLanguage
	source   []uint16
	parser   *gotreesitter.Parser
	tree     *gotreesitter.Tree
	revision uint64
}

func (document *runtimeDocument) release() {
	if document != nil && document.tree != nil {
		document.tree.Release()
		document.tree = nil
	}
}

// updateSource applies newSource to the document and returns the UTF-16
// edit, whether the source changed, whether the document was closed
// because recovery failed, and any failure. On success the revision
// advances by one; on failure it does not.
//
// EditUTF16 mutates the retained tree before the incremental parse, so a
// failed parse can never keep publishing that tree under the previous
// source. A safety stop is reported as-is and is never bypassed by a fresh
// parse of the new source under default limits: recovery rebuilds the
// previous source (under the document parser's configured limits) and, if
// that also fails, closes the document. An ordinary incremental failure
// may fall back to a fresh parse of the new source, but only with a parser
// carrying the same configured limits.
func (document *runtimeDocument) updateSource(newSource []uint16) (gotreesitter.UTF16Edit, bool, bool, error) {
	edit, changed := utf16EditBetween(document.source, newSource)
	if !changed {
		return edit, false, false, nil
	}
	if document.parser == nil {
		document.parser = gotreesitter.NewParser(document.runtime.language)
	}
	limits := document.parser.ParseWorkLimits()
	previousSource := document.source

	if document.tree == nil {
		newTree, parseErr := document.runtime.parseUTF16Units(document.parser, newSource, nil)
		if parseErr != nil {
			return edit, true, true, fmt.Errorf("update failed and the document was closed: %w", parseErr)
		}
		document.tree = newTree
		document.source = newSource
		document.revision++
		return edit, true, false, nil
	}

	if !document.tree.EditUTF16(edit, newSource) {
		return edit, true, false, errors.New("edit does not align to a UTF-16 boundary")
	}
	oldTree := document.tree
	newTree, parseErr := document.runtime.parseUTF16Units(document.parser, newSource, oldTree)
	if parseErr == nil && newTree != nil {
		document.tree = newTree
		document.source = newSource
		document.revision++
		if oldTree != newTree {
			oldTree.Release()
		}
		return edit, true, false, nil
	}
	// parseUTF16Units consumed any rejected tree except an oldTree alias,
	// which this document still owns as oldTree.
	if newTree != nil && newTree != oldTree {
		newTree.Release()
	}
	failureErr := parseErr
	if failureErr == nil {
		failureErr = errors.New("parse returned no tree")
	}

	if !isParseStopped(failureErr) {
		// Ordinary incremental failure: retry fresh, with the same limits.
		freshParser := gotreesitter.NewParser(document.runtime.language)
		freshParser.SetParseWorkLimits(limits)
		freshTree, freshErr := document.runtime.parseUTF16Units(freshParser, newSource, nil)
		if freshErr == nil && freshTree != nil {
			document.parser = freshParser
			document.tree = freshTree
			document.source = newSource
			document.revision++
			oldTree.Release()
			return edit, true, false, nil
		}
		if freshTree != nil {
			freshTree.Release()
		}
		if freshErr != nil {
			failureErr = freshErr
		}
	}

	// Restore the previous source instead of publishing the mutated tree.
	restoreParser := gotreesitter.NewParser(document.runtime.language)
	restoreParser.SetParseWorkLimits(limits)
	restoredTree, restoreErr := document.runtime.parseUTF16Units(restoreParser, previousSource, nil)
	if restoreErr == nil && restoredTree != nil {
		document.parser = restoreParser
		document.tree = restoredTree
		oldTree.Release()
		return edit, true, false, failureErr
	}
	if restoredTree != nil {
		restoredTree.Release()
	}
	oldTree.Release()
	document.tree = nil
	return edit, true, true, fmt.Errorf("update failed and the document was closed: %w", failureErr)
}

func isParseStopped(err error) bool {
	var stopped *gotreesitter.ParseStoppedEarlyError
	return errors.As(err, &stopped) || errors.Is(err, gotreesitter.ErrParseStoppedEarly)
}
