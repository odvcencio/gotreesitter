package ccore

import "testing"

func TestEditIncludedRanges_LedgerChargedOnce(t *testing.T) {
	makeSnapshot := func() *rangeArray {
		return &rangeArray{
			{StartByte: 0, EndByte: 5, StartRow: 0, StartCol: 0, EndRow: 0, EndCol: 5},
			{StartByte: 10, EndByte: 15, StartRow: 0, StartCol: 10, EndRow: 0, EndCol: 15},
			{StartByte: 20, EndByte: 25, StartRow: 1, StartCol: 0, EndRow: 1, EndCol: 5},
		}
	}
	payload, ok := sliceBytes[Range](3)
	if !ok {
		t.Fatal("sliceBytes[Range](3) not representable")
	}
	want := sizeOf[rangeArray]() + payload

	newLedger := func() *Ledger {
		led := &Ledger{}
		led.SetPoll(func(int64, bool) bool { return true })
		if !led.Begin(0) {
			t.Fatal("ledger Begin(0) refused")
		}
		return led
	}

	t.Run("changed edit charged once", func(t *testing.T) {
		led := newLedger()
		before := led.Alloc
		snapshot := makeSnapshot()
		// Inserting 3 bytes at byte 8 moves the second range.
		edit := editRange{
			start:  NewLength(8, 0, 8),
			oldEnd: NewLength(8, 0, 8),
			newEnd: NewLength(11, 0, 11),
		}
		got := editIncludedRanges(snapshot, edit, led)
		if grew := led.Alloc - before; grew != want {
			t.Fatalf("led.Alloc grew by %d, want exactly %d (rangeArray header %d + payload %d)",
				grew, want, sizeOf[rangeArray](), payload)
		}
		if got == snapshot {
			t.Fatal("editIncludedRanges returned the original snapshot, want a new array")
		}
		wantSecond := Range{StartByte: 13, EndByte: 18, StartRow: 0, StartCol: 13, EndRow: 0, EndCol: 18}
		if (*got)[1] != wantSecond {
			t.Fatalf("edited second range = %+v, want %+v", (*got)[1], wantSecond)
		}
	})

	t.Run("unchanged edit charged up front only", func(t *testing.T) {
		led := newLedger()
		before := led.Alloc
		snapshot := makeSnapshot()
		// An edit after every range changes no range.
		edit := editRange{
			start:  NewLength(100, 0, 100),
			oldEnd: NewLength(100, 0, 100),
			newEnd: NewLength(103, 0, 103),
		}
		got := editIncludedRanges(snapshot, edit, led)
		if grew := led.Alloc - before; grew != want {
			t.Fatalf("led.Alloc grew by %d, want exactly %d (rangeArray header %d + payload %d)",
				grew, want, sizeOf[rangeArray](), payload)
		}
		if got != snapshot {
			t.Fatal("editIncludedRanges returned a new array, want the original snapshot")
		}
	})
}
