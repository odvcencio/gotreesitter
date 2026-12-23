package main

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"unicode/utf16"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func units(value string) []uint16 {
	return utf16.Encode([]rune(value))
}

func TestUTF16EditBetween(t *testing.T) {
	tests := []struct {
		name                  string
		oldSource             string
		newSource             string
		start, oldEnd, newEnd uint32
		changed               bool
	}{
		{name: "same", oldSource: "hello", newSource: "hello", start: 5, oldEnd: 5, newEnd: 5},
		{name: "insert", oldSource: "ab", newSource: "aXb", start: 1, oldEnd: 1, newEnd: 2, changed: true},
		{name: "replace", oldSource: "hello", newSource: "hullo", start: 1, oldEnd: 2, newEnd: 2, changed: true},
		{name: "delete", oldSource: "abc", newSource: "ac", start: 1, oldEnd: 2, newEnd: 1, changed: true},
		{name: "emoji", oldSource: "a😀z", newSource: "a😁z", start: 1, oldEnd: 3, newEnd: 3, changed: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			edit, changed := utf16EditBetween(units(test.oldSource), units(test.newSource))
			if changed != test.changed || edit.StartCodeUnit != test.start || edit.OldEndCodeUnit != test.oldEnd || edit.NewEndCodeUnit != test.newEnd {
				t.Fatalf("edit = %+v, changed = %v", edit, changed)
			}
		})
	}
}

// TestDocumentStopDoesNotAdvanceRevision proves a parser safety stop during
// a document update is reported with its exact stop reason, does not
// advance the revision, does not publish the edited tree under the previous
// source, and does not bypass the configured budget with a fresh unlimited
// parse. The document either keeps a valid tree for the previous source or
// is explicitly closed.
func TestDocumentStopDoesNotAdvanceRevision(t *testing.T) {
	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("Go is not included in this grammar subset")
	}
	lang := entry.Language()
	loaded := runtimeLanguage{language: lang}
	oldSource := units("package p\nvar x = 1\n")

	newDocument := func() *runtimeDocument {
		document := &runtimeDocument{
			runtime:  loaded,
			source:   oldSource,
			parser:   gotreesitter.NewParser(lang),
			revision: 1,
		}
		tree, err := loaded.parseUTF16Units(document.parser, document.source, nil)
		if err != nil {
			t.Fatalf("open document: %v", err)
		}
		document.tree = tree
		t.Cleanup(document.release)
		return document
	}

	// A stopped update: inject the iteration limit on the document parser.
	document := newDocument()
	document.parser.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 1})
	_, changed, closed, err := document.updateSource(units("package p\nvar y = 2\n"))
	if !changed {
		t.Fatal("stopped update reported no source change")
	}
	var stoppedErr *gotreesitter.ParseStoppedEarlyError
	if !errors.As(err, &stoppedErr) {
		t.Fatalf("stopped update error = %v, want iteration_limit stop", err)
	}
	if stoppedErr.Reason != gotreesitter.ParseStopIterationLimit {
		t.Fatalf("stopped update reason = %q, want %q", stoppedErr.Reason, gotreesitter.ParseStopIterationLimit)
	}
	if document.revision != 1 {
		t.Fatalf("stopped update advanced revision to %d, want 1", document.revision)
	}
	if !reflect.DeepEqual(document.source, oldSource) {
		t.Fatal("stopped update replaced the retained source")
	}
	// IterationLimit: 1 also stops the restore parse of the previous
	// source, so this case must close the document rather than preserve it.
	// The restore-success branch is covered by
	// TestDocumentStopRestoresPreviousSource.
	if !closed {
		t.Fatal("IterationLimit: 1 update closed = false, want true (restore also stops)")
	}
	if document.tree != nil {
		t.Fatal("closed document retains a tree")
	}

	// A normal update still advances the revision exactly once.
	okDocument := newDocument()
	_, changed, closed, err = okDocument.updateSource(units("package p\nvar y = 2\n"))
	if err != nil || closed || !changed {
		t.Fatalf("valid update: changed=%v closed=%v err=%v", changed, closed, err)
	}
	if okDocument.revision != 2 {
		t.Fatalf("valid update revision = %d, want 2", okDocument.revision)
	}
	if okDocument.tree == nil || okDocument.tree.RootNode() == nil || okDocument.tree.RootNode().HasError() {
		t.Fatalf("valid update tree = %v, want a clean tree", okDocument.tree)
	}
}

// TestDocumentUpdateAcceptsYAMLAcceptedPrefix proves updating a document
// to ordinary incomplete YAML (an accepted_prefix completed parse) advances
// the revision and publishes the C-parity error tree instead of failing
// and restoring the previous source.
func TestDocumentUpdateAcceptsYAMLAcceptedPrefix(t *testing.T) {
	entry := grammars.DetectLanguageByName("yaml")
	if entry == nil {
		t.Skip("YAML is not included in this grammar subset")
	}
	loaded := runtimeLanguage{language: entry.Language()}
	document := &runtimeDocument{
		runtime:  loaded,
		source:   units("x: 1\n"),
		parser:   gotreesitter.NewParser(entry.Language()),
		revision: 1,
	}
	tree, err := loaded.parseUTF16Units(document.parser, document.source, nil)
	if err != nil {
		t.Fatalf("open document: %v", err)
	}
	document.tree = tree
	t.Cleanup(document.release)

	_, changed, closed, err := document.updateSource(units("name: [\n"))
	if err != nil || closed || !changed {
		t.Fatalf("accepted_prefix update: changed=%v closed=%v err=%v, want revision 2 published", changed, closed, err)
	}
	if document.revision != 2 {
		t.Fatalf("accepted_prefix update revision = %d, want 2", document.revision)
	}
	if document.tree == nil || document.tree.RootNode() == nil || !document.tree.RootNode().HasError() {
		t.Fatalf("accepted_prefix update tree = %v, want a completed error tree", document.tree)
	}
}

// TestDocumentStopRestoresPreviousSource covers the restore-success path
// in updateSource: with an iteration limit calibrated strictly between
// the fresh iteration counts of the old and the longer new source, the
// update stops early, the restore parse of the old source succeeds under
// that same limit, and the document is preserved (not closed) on the old
// source with revision unchanged. Deleting the restore block, or setting
// document.source = newSource inside it, fails this test.
func TestDocumentStopRestoresPreviousSource(t *testing.T) {
	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("Go is not included in this grammar subset")
	}
	lang := entry.Language()
	loaded := runtimeLanguage{language: lang}

	oldText := "package p\nvar x = 1\n"
	newText := oldText
	for i := 0; i < 40; i++ {
		newText += fmt.Sprintf("var y%d = %d\n", i, i)
	}
	oldSource := units(oldText)
	newSource := units(newText)

	freshIterations := func(source []uint16) int {
		t.Helper()
		tree, err := gotreesitter.NewParser(lang).ParseUTF16(source)
		if err != nil {
			t.Fatalf("fresh calibration parse: %v", err)
		}
		defer tree.Release()
		return tree.ParseRuntime().Iterations
	}
	oldIter := freshIterations(oldSource)
	newIter := freshIterations(newSource)
	if newIter <= oldIter+1 {
		t.Fatalf("fresh iterations old=%d new=%d, want new strictly greater than old with room between", oldIter, newIter)
	}
	limit := (oldIter + newIter) / 2
	if limit <= oldIter || limit >= newIter {
		t.Fatalf("calibrated limit %d not strictly between old=%d and new=%d", limit, oldIter, newIter)
	}

	document := &runtimeDocument{
		runtime:  loaded,
		source:   oldSource,
		parser:   gotreesitter.NewParser(lang),
		revision: 1,
	}
	tree, err := loaded.parseUTF16Units(document.parser, document.source, nil)
	if err != nil {
		t.Fatalf("open document: %v", err)
	}
	document.tree = tree
	t.Cleanup(document.release)

	document.parser.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: limit})
	_, changed, closed, err := document.updateSource(newSource)
	if !changed {
		t.Fatal("calibrated stopped update reported no source change")
	}
	var stoppedErr *gotreesitter.ParseStoppedEarlyError
	if !errors.As(err, &stoppedErr) {
		t.Fatalf("calibrated update error = %v, want iteration_limit stop", err)
	}
	if stoppedErr.Reason != gotreesitter.ParseStopIterationLimit {
		t.Fatalf("calibrated update reason = %q, want %q", stoppedErr.Reason, gotreesitter.ParseStopIterationLimit)
	}
	if closed {
		t.Fatal("calibrated update closed = true, want false (restore of old source succeeds)")
	}
	if document.revision != 1 {
		t.Fatalf("calibrated update revision = %d, want 1", document.revision)
	}
	if !reflect.DeepEqual(document.source, oldSource) {
		t.Fatal("calibrated update replaced the retained source with the new source")
	}
	if document.tree == nil {
		t.Fatal("calibrated update retained no tree")
	}
	if document.tree.ParseStoppedEarly() {
		t.Fatal("retained tree stopped early, want a completed previous-source tree")
	}
	root := document.tree.RootNode()
	if root == nil || root.HasError() {
		t.Fatalf("retained tree root = %v, want a clean previous-source tree", root)
	}
	if int(root.EndByte()) != len(oldSource) {
		t.Fatalf("retained root ends at byte %d, want %d (len(oldSource))", root.EndByte(), len(oldSource))
	}
}
