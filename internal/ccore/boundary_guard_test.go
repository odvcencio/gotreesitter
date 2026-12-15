package ccore

import "testing"

// TestScannerCursorZeroValueAtSelectedEnd: a zero-value ScannerCursor has no
// ranges, so AtSelectedEnd must not index ranges[-1]; it reports the end
// (true) for any position. The non-empty case keeps the usual boundary
// behaviour against the final range's EndByte.
//
// Note: the >4GiB source-length guard in ParseWithScan is not exercised here
// (allocating >4GiB in a test would be slow and memory-heavy); it is a plain
// len check at entry.
func TestScannerCursorZeroValueAtSelectedEnd(t *testing.T) {
	zero := ScannerCursor{}
	if !zero.AtSelectedEnd(0) {
		t.Fatal("zero-value ScannerCursor.AtSelectedEnd(0) = false, want true")
	}
	if !zero.AtSelectedEnd(42) {
		t.Fatal("zero-value ScannerCursor.AtSelectedEnd(42) = false, want true")
	}

	cur := ScannerCursor{includedCursor{
		src:    []byte("hello"),
		ranges: []Range{{StartByte: 0, EndByte: 3}, {StartByte: 3, EndByte: 5}},
	}}
	if cur.AtSelectedEnd(4) {
		t.Fatal("AtSelectedEnd(4) before final EndByte 5 = true, want false")
	}
	if !cur.AtSelectedEnd(5) {
		t.Fatal("AtSelectedEnd(5) at final EndByte 5 = false, want true")
	}
	if !cur.AtSelectedEnd(6) {
		t.Fatal("AtSelectedEnd(6) past final EndByte 5 = false, want true")
	}
}
