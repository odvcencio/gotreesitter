//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"
)

// TestParityD8InnerHasErrorDetailNamesPath pins FU-035 option B: the D8
// digest hashes every node's HasError (not only the root), and when the
// digests differ only in one inner node's HasError the detail walk -- run
// with compareHasError=true regardless of GTS_PARITY_COMPARE_HAS_ERROR --
// names that node's path instead of returning an empty detail list.
func TestParityD8InnerHasErrorDetailNamesPath(t *testing.T) {
	snap := func(typ string, hasError bool, children ...*paritySnapshotNode) *paritySnapshotNode {
		return &paritySnapshotNode{
			Snapshot: nodeSnapshot{
				Type:       typ,
				StartByte:  0,
				EndByte:    10,
				IsNamed:    true,
				HasError:   hasError,
				ChildCount: len(children),
			},
			Children: children,
		}
	}
	build := func(innerHasError bool) *paritySnapshotNode {
		return snap("source_file", false,
			snap("function_declaration", false,
				snap("identifier", false),
				snap("call_expression", innerHasError),
			),
		)
	}
	goRoot := build(false)
	cRoot := build(true)

	if parityD8SnapshotDigest(goRoot) == parityD8SnapshotDigest(cRoot) {
		t.Fatalf("digests must differ when an inner node's HasError differs (digest hashes every node's HasError)")
	}

	var errs []string
	parityD8SnapshotDifferences(goRoot, cRoot, "root", &errs)
	if len(errs) == 0 {
		t.Fatalf("detail walk returned no differences for an inner HasError mismatch; want a named path")
	}
	want := "root[0][1]: HasError"
	found := false
	for _, e := range errs {
		if strings.Contains(e, want) {
			found = true
		}
	}
	if !found {
		t.Fatalf("detail walk errs = %v, want one naming %q", errs, want)
	}
}
