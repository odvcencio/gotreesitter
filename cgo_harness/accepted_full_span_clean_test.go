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
	if !IsAcceptedFullSpanCleanGoTree(cleanTree, cleanSrc) {
		t.Fatalf("expected accepted full-span clean tree")
	}

	// Prefix start: root starts at byte 1 instead of 0.
	objChild := cleanTree.RootNode().Child(0)
	pairChild := objChild.NamedChild(0)
	prefixTree := gotreesitter.NewTree(pairChild, cleanSrc, lang)
	defer prefixTree.Release()
	if IsAcceptedFullSpanCleanGoTree(prefixTree, cleanSrc) {
		t.Fatalf("expected prefix-start tree to be rejected")
	}

	// Truncated end: source longer than root's EndByte.
	if IsAcceptedFullSpanCleanGoTree(cleanTree, append(append([]byte(nil), cleanSrc...), ' ', ' ')) {
		t.Fatalf("expected truncated-end tree to be rejected")
	}

	// Error root: invalid JSON.
	errSrc := []byte(`{{{`)
	errTree, err := parser.Parse(errSrc)
	if err != nil {
		t.Fatal(err)
	}
	defer errTree.Release()
	if IsAcceptedFullSpanCleanGoTree(errTree, errSrc) {
		t.Fatalf("expected error tree to be rejected")
	}
}

func TestIsAcceptedFullSpanCleanGoTreeAcceptsLeadingPadding(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gotreesitter.NewParser(lang)
	for _, src := range [][]byte{[]byte("\n{\"a\":1}"), []byte("\xef\xbb\xbf{}")} {
		tree, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		if !IsAcceptedFullSpanCleanGoTree(tree, src) {
			t.Fatalf("expected leading-padding tree for %q (root start %d) to be accepted", src, tree.RootNode().StartByte())
		}
		tree.Release()
	}
}
