package ccore

import "testing"

func TestSubtreeEquivalentAndEquivAndNoteLinks(t *testing.T) {
	p := newTestParser(t)
	p.ext.active = true

	inlA := p.newLeaf(2, Length{bytes: 1, col: 1}, Length{bytes: 3, col: 3}, 0, 1, false, false, false)
	inlB := p.newLeaf(2, Length{bytes: 1, col: 1}, Length{bytes: 3, col: 3}, 0, 2, false, false, false)
	inlExtra := inlA | Handle(inlExtra)
	inlDiffSym := p.newLeaf(3, Length{bytes: 1, col: 1}, Length{bytes: 3, col: 3}, 0, 1, false, false, false)
	inlDiffPad := p.newLeaf(2, Length{bytes: 2, col: 2}, Length{bytes: 3, col: 3}, 0, 1, false, false, false)
	inlDiffSize := p.newLeaf(2, Length{bytes: 1, col: 1}, Length{bytes: 4, col: 4}, 0, 1, false, false, false)
	inlMissing := inlA | Handle(inlMissing)

	// Heap leaf matching inlA's symbol/padding/size.
	heapSame := p.claim()
	p.fill(heapSame, rec{symbol: 2, padding: Length{bytes: 1, col: 1}, size: Length{bytes: 3, col: 3}})
	hMissing := p.claim()
	p.fill(hMissing, rec{symbol: 2, padding: Length{bytes: 1, col: 1}, size: Length{bytes: 3, col: 3}, flags: heapMissing})
	heapErr := p.claim()
	p.fill(heapErr, rec{symbol: 2, padding: Length{bytes: 9, col: 9}, size: Length{bytes: 9, col: 9}, errorCost: 1})

	// External-token heap leaves with equal vs unequal state bytes.
	extA1 := p.newLeaf(4, Length{}, Length{bytes: 300, col: 300}, 0, 1, false, true, false)
	testAttachExtState(p, extA1, []byte{1, 2})
	extA2 := p.newLeaf(4, Length{}, Length{bytes: 300, col: 300}, 0, 1, false, true, false)
	testAttachExtState(p, extA2, []byte{1, 2})
	extB := p.newLeaf(4, Length{}, Length{bytes: 300, col: 300}, 0, 1, false, true, false)
	testAttachExtState(p, extB, []byte{1, 3})

	// Heap internal nodes with different child counts.
	k1 := p.newLeaf(1, Length{}, Length{bytes: 2, col: 2}, 0, 1, false, false, false)
	k2 := p.newLeaf(1, Length{}, Length{bytes: 3, col: 3}, 0, 1, false, false, false)
	k12 := p.newLeaf(1, Length{}, Length{bytes: 5, col: 5}, 0, 1, false, false, false)
	nodeTwo := p.newNode(5, []Handle{k1, k2}, 0)
	nodeOne := p.newNode(5, []Handle{k12}, 0)
	nodeTwoSame := p.newNode(5, []Handle{k1, k2}, 0)

	cases := []struct {
		name string
		a, b Handle
		want bool
	}{
		{"identical-zero", 0, 0, true},
		{"one-zero", inlA, 0, false},
		{"other-zero", 0, inlA, false},
		{"identical-inline", inlA, inlA, true},
		{"inline-inline-same", inlA, inlB, true},
		{"inline-diff-sym", inlA, inlDiffSym, false},
		{"inline-diff-pad", inlA, inlDiffPad, false},
		{"inline-diff-size", inlA, inlDiffSize, false},
		{"inline-diff-extra", inlA, inlExtra, false},
		{"inline-heap-same", inlA, heapSame, true},
		{"both-error-missing-inline-heap", inlMissing, hMissing, true},
		{"both-error-cost", hMissing, heapErr, true},
		{"one-error-one-clean", heapErr, heapSame, false},
		{"ext-equal", extA1, extA2, true},
		{"ext-unequal", extA1, extB, false},
		{"heap-same-childcount", nodeTwo, nodeTwoSame, true},
		{"heap-diff-childcount", nodeTwo, nodeOne, false},
	}
	for _, tc := range cases {
		if got := p.subtreeEquivalent(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: subtreeEquivalent = %v, want %v", tc.name, got, tc.want)
		}
		if got := p.equivAndNoteLinks(tc.a, tc.b, 10); got != tc.want {
			t.Errorf("%s: equivAndNoteLinks = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Verify notes.on records the expected extraPlaces span when two same-symbol,
	// same-total-byte internal nodes with different child counts meet.
	p.notes = noteTaker{on: true, left: 1000}
	if p.equivAndNoteLinks(nodeTwo, nodeOne, 10) {
		t.Fatalf("nodeTwo and nodeOne reported equivalent")
	}
	// firstApart sees k1 (end=12) vs k12 (end=15) -> placeAt(12);
	// lastDifference sees total end 15 -> placeAt(15)+1.
	want := []placeSpan{{placeAt(12), placeAt(15) + 1}}
	got := p.notes.now[extraPlaces]
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("extraPlaces = %+v, want %+v", got, want)
	}
}
