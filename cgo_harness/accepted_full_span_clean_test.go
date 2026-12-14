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

func TestIsAcceptedFullSpanCleanGoTreeUnicodePaddingAndRootStartAtOrBefore(t *testing.T) {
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

	// At-or-before start, real grammar: djot lexes a leading newline as
	// part of its root, so a newline-prefixed smoke sample has root
	// start 0, before the first non-padding byte at 1, and must be
	// accepted even though the start is not exactly at that byte.
	djotEntry := grammars.DetectLanguageByName("djot")
	if djotEntry == nil {
		t.Fatalf("DetectLanguageByName(%q) returned nil", "djot")
	}
	if djotEntry.Language == nil {
		t.Fatal("djot language entry has no language loader")
	}
	djotLang := djotEntry.Language()
	if djotLang == nil {
		t.Fatal("djot language is nil")
	}
	djotSrc := []byte("\n" + grammars.ParseSmokeSample("djot"))
	djotTree, err := gotreesitter.NewParser(djotLang).Parse(djotSrc)
	if err != nil {
		t.Fatal(err)
	}
	defer djotTree.Release()
	if got := leadingPaddingEnd(djotSrc); got != 1 {
		t.Fatalf("leadingPaddingEnd(djot source %q) = %d, want 1", djotSrc, got)
	}
	djotRoot := djotTree.RootNode()
	if djotRoot == nil {
		t.Fatalf("djot parse of %q returned a nil root", djotSrc)
	}
	if djotRoot.StartByte() != 0 || djotRoot.EndByte() != uint32(len(djotSrc)) || djotRoot.HasError() || djotRoot.IsError() || djotTree.ParseStoppedEarly() {
		t.Fatalf("djot root = [%d,%d) hasError=%v isError=%v stoppedEarly=%v, want clean [0,%d)", djotRoot.StartByte(), djotRoot.EndByte(), djotRoot.HasError(), djotRoot.IsError(), djotTree.ParseStoppedEarly(), len(djotSrc))
	}
	if !IsAcceptedFullSpanCleanGoTree(djotTree, djotSrc) {
		t.Fatalf("expected djot root starting at 0 before first non-padding byte 1 to be accepted")
	}

	// After-start rejection: a tree parsed with two leading spaces
	// (root [2,9)) checked against a same-length source with no
	// leading padding (first non-padding byte 0, end 9 == len(source))
	// starts after the first non-padding byte and must be rejected.
	afterStartTree := parsePadded([]byte("  {\"a\":1}"), 2, 9)
	defer afterStartTree.Release()
	if IsAcceptedFullSpanCleanGoTree(afterStartTree, []byte(`{"a":1}  `)) {
		t.Fatalf("expected root starting after first non-padding byte to be rejected")
	}
}
