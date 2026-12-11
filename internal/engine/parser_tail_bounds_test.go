package engine

import "testing"

func TestParserTailAllowsCleanAcceptanceEndAtSourceLength(t *testing.T) {
	src := []byte("abc   ")
	if !parserTailAllowsCleanAcceptance(src, 3, uint32(len(src)), nil) {
		t.Error("padding tail ending at source length: want true")
	}
	if parserTailAllowsCleanAcceptance(src, 3, uint32(len(src))+1, nil) {
		t.Error("tail beyond source length: want false")
	}
	included := []Range{{StartByte: 3, EndByte: uint32(len(src))}}
	if !parserTailAllowsCleanAcceptance(src, 3, uint32(len(src)), included) {
		t.Error("included range ending at source length with padding: want true")
	}
	nonPadding := []byte("abcxy ")
	if parserTailAllowsCleanAcceptance(nonPadding, 3, uint32(len(nonPadding)), []Range{{StartByte: 3, EndByte: uint32(len(nonPadding))}}) {
		t.Error("included range ending at source length with non-padding: want false")
	}
	if !parserTailAllowsCleanAcceptance(src, 6, 3, nil) {
		t.Error("start after end: want true (empty tail)")
	}
}
