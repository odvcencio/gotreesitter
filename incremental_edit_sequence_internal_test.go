package gotreesitter

import "testing"

func TestIncludedRangesMatchTree(t *testing.T) {
	r := func(start, end uint32) Range { return Range{StartByte: start, EndByte: end} }
	tree := &Tree{includedRanges: []Range{r(0, 7), r(9, 9)}}
	if !includedRangesMatchTree(tree, []Range{r(0, 7)}) {
		t.Fatal("empty old range must not count as a difference")
	}
	if includedRangesMatchTree(tree, []Range{r(0, 14)}) {
		t.Fatal("a wider parser range must count as a difference")
	}
	if includedRangesMatchTree(&Tree{}, []Range{r(0, 7)}) {
		t.Fatal("new parser ranges on a tree without ranges must count as a difference")
	}
	if !includedRangesMatchTree(nil, nil) {
		t.Fatal("no ranges on either side must match")
	}
}
