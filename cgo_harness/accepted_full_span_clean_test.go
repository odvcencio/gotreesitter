package cgoharness

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestIsAcceptedFullSpanCleanGoTreeRejectsIncompleteAndErrorRoots(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gotreesitter.NewParser(lang)

	cleanSrc := []byte(`{"a":1}`)
	cleanTree, err := parser.Parse(cleanSrc)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanTree.Release()
	if !IsAcceptedFullSpanCleanGoTree(cleanTree, len(cleanSrc)) {
		t.Fatalf("expected accepted full-span clean tree")
	}

	// Prefix start: root starts at byte 1 instead of 0.
	objChild := cleanTree.RootNode().Child(0)
	pairChild := objChild.NamedChild(0)
	prefixTree := gotreesitter.NewTree(pairChild, cleanSrc, lang)
	defer prefixTree.Release()
	if IsAcceptedFullSpanCleanGoTree(prefixTree, len(cleanSrc)) {
		t.Fatalf("expected prefix-start tree to be rejected")
	}

	// Truncated end: source longer than root's EndByte.
	if IsAcceptedFullSpanCleanGoTree(cleanTree, len(cleanSrc)+2) {
		t.Fatalf("expected truncated-end tree to be rejected")
	}

	// Error root: invalid JSON.
	errSrc := []byte(`{{{`)
	errTree, err := parser.Parse(errSrc)
	if err != nil {
		t.Fatal(err)
	}
	defer errTree.Release()
	if IsAcceptedFullSpanCleanGoTree(errTree, len(errSrc)) {
		t.Fatalf("expected error tree to be rejected")
	}
}
