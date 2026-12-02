package gotreesitter

import "testing"

func TestNodeHasErrorOrMissingFindsDescendantMissingNode(t *testing.T) {
	missing := newTestLeafNode(0, false, 0, 0, Point{}, Point{})
	missing.setMissing(true)
	root := newTestParentNode(0, false, []*Node{missing}, nil, 0)

	if root.HasError() {
		t.Fatal("HasError reports a missing child")
	}
	if !root.HasErrorOrMissing() {
		t.Fatal("HasErrorOrMissing missed a descendant missing node")
	}
}

func TestNodeHasErrorOrMissingLeavesHealthyTreeClean(t *testing.T) {
	leaf0 := newTestLeafNode(0, false, 0, 0, Point{}, Point{})
	leaf1 := newTestLeafNode(0, false, 0, 0, Point{}, Point{})
	mid := newTestParentNode(0, false, []*Node{leaf1}, nil, 0)
	root := newTestParentNode(0, false, []*Node{leaf0, mid}, nil, 0)
	if root.HasErrorOrMissing() {
		t.Fatal("HasErrorOrMissing reports a healthy tree")
	}
}
