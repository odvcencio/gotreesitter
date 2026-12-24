package ccore

import "testing"

// TestEditIncludedRanges checks that an edit gives new ranges in an array of their own, because
// a copy of the tree shares the old one, and no new array if it changes no range.
func TestEditIncludedRanges(t *testing.T) {
	snapshot := &rangeArray{
		{StartByte: 0, EndByte: 5, StartRow: 0, StartCol: 0, EndRow: 0, EndCol: 5},
		{StartByte: 10, EndByte: 15, StartRow: 0, StartCol: 10, EndRow: 0, EndCol: 15},
		{StartByte: 20, EndByte: 25, StartRow: 1, StartCol: 0, EndRow: 1, EndCol: 5},
	}
	before := append(rangeArray(nil), *snapshot...)
	insertion := func(at uint32) editRange {
		return editRange{start: NewLength(at, 0, at), oldEnd: NewLength(at, 0, at), newEnd: NewLength(at+3, 0, at+3)}
	}

	got := editIncludedRanges(snapshot, insertion(8))
	want := rangeArray{
		before[0],
		{StartByte: 13, EndByte: 18, StartRow: 0, StartCol: 13, EndRow: 0, EndCol: 18},
		{StartByte: 23, EndByte: 28, StartRow: 1, StartCol: 0, EndRow: 1, EndCol: 5},
	}
	for i := range want {
		if (*got)[i] != want[i] {
			t.Errorf("range %d is %+v, want %+v", i, (*got)[i], want[i])
		}
		if (*snapshot)[i] != before[i] {
			t.Errorf("the edit wrote %+v into the old range %d", (*snapshot)[i], i)
		}
	}
	if got := editIncludedRanges(snapshot, insertion(100)); got != snapshot {
		t.Error("an edit after all ranges made a new array")
	}
}
