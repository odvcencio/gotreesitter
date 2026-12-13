package engine

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// TestSourceSliceBoundsUse64BitComparison pins the out-of-range behaviour of
// the source-slicing helpers whose uint32 offsets must be compared against
// len(source) in uint64 first: on a 32-bit platform int(x) of a large uint32
// is negative and would pass an int(x) > len(source) check, after which the
// slice would panic. The >= 1<<31 cases are the ones that distinguish the
// uint64 comparison there; on a 64-bit platform they still pin that a large
// offset yields "" rather than a panic, and the valid/reversed cases fail
// regardless of word size if the guard is removed. All three helpers are
// callable here without building a parser: the override helpers read only
// the capture's override offsets, and coreNodeText over an inline leaf node
// needs no store (see below).
func TestSourceSliceBoundsUse64BitComparison(t *testing.T) {
	source := []byte("abcdef")
	cases := []struct {
		name  string
		start uint32
		end   uint32
		want  string
	}{
		{name: "valid", start: 1, end: 4, want: "bcd"},
		{name: "empty at end", start: 6, end: 6, want: ""},
		{name: "end past source", start: 0, end: 7, want: ""},
		{name: "start past source", start: 7, end: 7, want: ""},
		{name: "reversed", start: 4, end: 2, want: ""},
		{name: "large end", start: 0, end: 1 << 31, want: ""},
		{name: "large start and end", start: 1 << 31, end: (1 << 31) + 2, want: ""},
		{name: "max end", start: 0, end: ^uint32(0), want: ""},
		{name: "large start reversed end", start: ^uint32(0), end: 1, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/QueryCaptureText", func(t *testing.T) {
			c := QueryCapture{
				hasRangeOverride:  true,
				startByteOverride: tc.start,
				endByteOverride:   tc.end,
			}
			if got := c.Text(source); got != tc.want {
				t.Fatalf("QueryCapture.Text() = %q, want %q", got, tc.want)
			}
		})
		t.Run(tc.name+"/queryValueCaptureText", func(t *testing.T) {
			c := queryValueCapture[ccore.Node]{
				HasRangeOverride:  true,
				StartByteOverride: tc.start,
				EndByteOverride:   tc.end,
			}
			if got := queryValueCaptureText(c, ccore.NodeReader{}, source); got != tc.want {
				t.Fatalf("queryValueCaptureText() = %q, want %q", got, tc.want)
			}
		})
	}

	// coreNodeText derives the end offset from the node's size, so its
	// cases are given as (start, size). The node is an inline leaf:
	// internal/ccore's Store.size reads an odd handle's size byte from
	// bits 56..63 (internal/ccore/subtree.go) without touching the store,
	// so a zero NodeReader suffices and no parser or tree is built. The
	// precondition check fails loudly if that encoding ever changes.
	coreCases := []struct {
		name  string
		start uint32
		size  uint32
		want  string
	}{
		{name: "valid", start: 1, size: 3, want: "bcd"},
		{name: "end past source", start: 4, size: 3, want: ""},
		{name: "large start", start: 1 << 31, size: 2, want: ""},
		{name: "max end", start: ^uint32(0) - 1, size: 1, want: ""},
	}
	for _, tc := range coreCases {
		t.Run(tc.name+"/coreNodeText", func(t *testing.T) {
			node := ccore.Node{
				H:     ccore.Handle(uint64(tc.size)<<56 | 1),
				Start: ccore.NewLength(tc.start, 0, 0),
			}
			rd := ccore.NodeReader{}
			if got, want := rd.EndByte(node), tc.start+tc.size; got != want {
				t.Fatalf("precondition: EndByte() = %d, want %d", got, want)
			}
			if got := coreNodeText(rd, node, source); got != tc.want {
				t.Fatalf("coreNodeText() = %q, want %q", got, tc.want)
			}
		})
	}
}
