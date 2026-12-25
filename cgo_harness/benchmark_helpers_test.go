//go:build cgo && (treesitter_c_parity || treesitter_c_bench)

package cgoharness

import (
	"bytes"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// pointAtOffset gives the row and the column of a byte. Columns count bytes, as in C.
func pointAtOffset(src []byte, offset int) gotreesitter.Point {
	before := src[:min(offset, len(src))]
	return gotreesitter.Point{
		Row:    uint32(bytes.Count(before, []byte("\n"))),
		Column: uint32(len(before) - 1 - bytes.LastIndexByte(before, '\n')),
	}
}

type benchmarkEditSite struct {
	offset int
	start  gotreesitter.Point
	end    gotreesitter.Point
}
