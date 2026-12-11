// Package editsession holds the shared edit-session helpers used by the
// grammar-receipt producer and the mismatch replay tool, so a replayed step
// has the same text in both.
package editsession

import (
	"unicode/utf8"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// InvariantSteps is the total number of steps in one edit session: three
// edit classes at StepsPerEditClass steps each.
const InvariantSteps = 72

const (
	StepsPerEditClass = 24
	SitesPerEditClass = 16
)

// SelectEdit returns the single-character edit for editClass ("insert",
// "replace", or "delete") at site within a source of the given length.
func SelectEdit(source []byte, editClass string, site int) (start, oldEnd int, replacement []byte) {
	length := len(source)
	if editClass == "insert" {
		start = site * (length + 1) / (SitesPerEditClass - 1)
		if start > length {
			start = length
		}
		for start < length && !utf8.RuneStart(source[start]) {
			start++
		}
		return start, start, []byte{'x'}
	}
	if length == 0 {
		return 0, 0, []byte{'x'}
	}
	start = site * length / SitesPerEditClass
	if start >= length {
		start = length - 1
	}
	for start > 0 && !utf8.RuneStart(source[start]) {
		start--
	}
	_, runeSize := utf8.DecodeRune(source[start:])
	if runeSize <= 0 {
		runeSize = 1
	}
	oldEnd = start + runeSize
	if editClass == "replace" {
		value := byte('x')
		if runeSize == 1 && source[start] == value {
			value = 'y'
		}
		return start, oldEnd, []byte{value}
	}
	return start, oldEnd, nil
}

// ApplyEdit returns source with the range [start, oldEnd) replaced by
// replacement.
func ApplyEdit(source []byte, start, oldEnd int, replacement []byte) []byte {
	out := make([]byte, 0, len(source)-(oldEnd-start)+len(replacement))
	out = append(out, source[:start]...)
	out = append(out, replacement...)
	out = append(out, source[oldEnd:]...)
	return out
}

// PointAt returns the row/column point of offset within source.
func PointAt(source []byte, offset int) gotreesitter.Point {
	var point gotreesitter.Point
	if offset > len(source) {
		offset = len(source)
	}
	for _, value := range source[:offset] {
		if value == '\n' {
			point.Row++
			point.Column = 0
		} else {
			point.Column++
		}
	}
	return point
}
