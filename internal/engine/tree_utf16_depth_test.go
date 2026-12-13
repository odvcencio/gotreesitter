package engine

import "testing"

func TestUTF16AppendMapDepth(t *testing.T) {
	src := []uint16{'a', 0xd83d, 0xde00}
	_, original := encodeUTF16ToUTF8WithMap(src)
	tree := &Tree{sourceEncoding: InputEncodingUTF16, utf16Map: original}
	for i := 0; i < 1000; i++ {
		at := uint32(len(src))
		src = append(src, []uint16{'é', '\n', 'x'}[i%3])
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: at, OldEndCodeUnit: at, NewEndCodeUnit: at + 1}, src) {
			t.Fatalf("append %d rejected", i+1)
		}
		depth := 0
		for m := tree.utf16EditSourceMap(); m.base != nil; m = m.base {
			depth++
			if depth > 32 {
				t.Fatalf("append %d exceeds 32 layers", i+1)
			}
		}
	}
	// Conversion methods read the original map of their receiver.
	current := &Tree{utf16Map: tree.utf16EditSourceMap()}
	encoded, flat := encodeUTF16ToUTF8WithMap(src)
	fresh := &Tree{utf16Map: flat}
	for b := uint32(0); b <= uint32(len(encoded)); b++ {
		want, valid := fresh.UTF16OffsetForByte(b)
		if got, ok := current.UTF16OffsetForByte(b); ok != valid || got != want {
			t.Fatalf("byte %d: got %d,%t want %d,%t", b, got, ok, want, valid)
		}
	}
	for u := uint32(0); u <= uint32(len(src)); u++ {
		want, valid := fresh.UTF8ByteForUTF16Offset(u)
		if got, ok := current.UTF8ByteForUTF16Offset(u); ok != valid || got != want {
			t.Fatalf("unit %d: got %d,%t want %d,%t", u, got, ok, want, valid)
		}
	}
}
