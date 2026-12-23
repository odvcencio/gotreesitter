package main

import (
	"slices"
	"testing"
	"unicode/utf16"
)

func TestToUTF16(t *testing.T) {
	for _, text := range []string{"", "a", "a = 1\n", "é", "漢字", "😀", "a\U0010ffff\uffff\ue000\ud7ffé😀b", "\xff\xf0\x9f a"} {
		if got, want := toUTF16(text), utf16.Encode([]rune(text)); !slices.Equal(got, want) {
			t.Errorf("%q: %x, want %x", text, got, want)
		}
	}
}
