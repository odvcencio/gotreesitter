package ccore

import "testing"

func TestNewIncludedCursorEmptyRanges(t *testing.T) {
	c := newIncludedCursor([]byte("abc"), nil, NewLength(0, 0, 0))
	if !c.eof() {
		t.Fatal("expected empty-range cursor to start at EOF")
	}
	if r, w := c.lookahead(); r != 0 || w != 0 {
		t.Fatalf("lookahead() = (%q, %d), want (0, 0)", r, w)
	}
}
