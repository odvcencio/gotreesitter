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

func TestIsAcceptedFullSpanCleanGoTreeUnicodePaddingAndExactRootStart(t *testing.T) {
	lang := grammars.JsonLanguage()
	parser := gotreesitter.NewParser(lang)
	parsePadded := func(src []byte, wantStart, wantEnd uint32) *gotreesitter.Tree {
		tree, err := parser.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		root := tree.RootNode()
		if root == nil || root.StartByte() != wantStart || root.EndByte() != wantEnd || root.HasError() || root.IsError() || tree.ParseStoppedEarly() {
			tree.Release()
			t.Fatalf("parsed root for %q = [%d,%d) hasError=%v isError=%v stoppedEarly=%v, want clean [%d,%d)", src, root.StartByte(), root.EndByte(), root.HasError(), root.IsError(), tree.ParseStoppedEarly(), wantStart, wantEnd)
		}
		return tree
	}

	// NBSP (U+00A0, 2 bytes) padding: tree parsed with two ASCII spaces
	// (root [2,9)) must be accepted against the NBSP-padded source.
	nbspTree := parsePadded([]byte("  {\"a\":1}"), 2, 9)
	defer nbspTree.Release()
	if !IsAcceptedFullSpanCleanGoTree(nbspTree, []byte("\u00a0{\"a\":1}")) {
		t.Fatalf("expected NBSP-padded source to be accepted")
	}

	// BOM after a space: tree parsed with four ASCII spaces (root [4,11))
	// must be accepted against space+BOM padding (1+3 bytes).
	bomTree := parsePadded([]byte("    {\"a\":1}"), 4, 11)
	defer bomTree.Release()
	if !IsAcceptedFullSpanCleanGoTree(bomTree, []byte(" \uFEFF{\"a\":1}")) {
		t.Fatalf("expected space+BOM-padded source to be accepted")
	}

	// Exact start: a clean tree rooted at 0 must be rejected against a
	// 7-byte source whose first non-padding byte is at 1 (newline),
	// even though its end matches len(source).
	cleanTree := parsePadded([]byte(`{"a":1}`), 0, 7)
	defer cleanTree.Release()
	if IsAcceptedFullSpanCleanGoTree(cleanTree, []byte("\n{\"a\":1")) {
		t.Fatalf("expected root starting before first non-padding byte to be rejected")
	}
}
