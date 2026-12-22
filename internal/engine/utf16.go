package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"unicode/utf16"
	"unicode/utf8"
)

// InputEncoding identifies the source encoding used to build a Tree.
type InputEncoding uint8

const (
	InputEncodingUTF8 InputEncoding = iota
	InputEncodingUTF16
)

// String returns "utf8" or "utf16", or "unknown" for any other value.
func (e InputEncoding) String() string {
	switch e {
	case InputEncodingUTF8:
		return "utf8"
	case InputEncodingUTF16:
		return "utf16"
	default:
		return "unknown"
	}
}

// UTF16ByteOrder identifies the byte order used by a UTF-16 byte source.
type UTF16ByteOrder uint8

const (
	UTF16LittleEndian UTF16ByteOrder = iota
	UTF16BigEndian
)

func (o UTF16ByteOrder) String() string {
	switch o {
	case UTF16LittleEndian:
		return "utf16le"
	case UTF16BigEndian:
		return "utf16be"
	default:
		return "unknown"
	}
}

var (
	// ErrInvalidUTF16ByteLength is returned when a UTF-16 byte source has a
	// dangling trailing byte.
	ErrInvalidUTF16ByteLength = errors.New("utf16: byte source length must be even")

	// ErrInvalidUTF16ByteOrder is returned for an unknown UTF-16ByteOrder.
	ErrInvalidUTF16ByteOrder = errors.New("utf16: invalid byte order")

	// ErrInvalidUTF16Range is returned when a UTF-16 range does not align to
	// valid code-point boundaries or has an inverted span.
	ErrInvalidUTF16Range = errors.New("utf16: invalid range")
)

// DecodeUTF16Bytes decodes an endian-specific UTF-16 byte source into Go
// UTF-16 code units.
func DecodeUTF16Bytes(source []byte, order UTF16ByteOrder) ([]uint16, error) {
	if len(source)%2 != 0 {
		return nil, ErrInvalidUTF16ByteLength
	}

	var byteOrder binary.ByteOrder
	switch order {
	case UTF16LittleEndian:
		byteOrder = binary.LittleEndian
	case UTF16BigEndian:
		byteOrder = binary.BigEndian
	default:
		return nil, ErrInvalidUTF16ByteOrder
	}

	out := make([]uint16, len(source)/2)
	for i := range out {
		out[i] = byteOrder.Uint16(source[i*2:])
	}
	return out, nil
}

// IncludedRangesForUTF16 converts UTF-16 included ranges into the parser's
// internal UTF-8 byte ranges. The returned Range points use UTF-8 columns.
func IncludedRangesForUTF16(source []uint16, ranges []UTF16Range) ([]Range, bool) {
	_, sourceMap, err := encodeUTF16ToUTF8WithMapChecked(source)
	if err != nil {
		return nil, false
	}
	out, ok := sourceMap.includedRangesForUTF16(ranges)
	if !ok {
		return nil, false
	}
	return out, true
}

// IncludedRangesForUTF16Bytes converts endian-specific UTF-16 byte ranges into
// the parser's internal UTF-8 byte ranges. The returned Range points use UTF-8
// columns.
func IncludedRangesForUTF16Bytes(source []byte, order UTF16ByteOrder, ranges []UTF16Range) ([]Range, error) {
	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	out, ok := IncludedRangesForUTF16(units, ranges)
	if !ok {
		return nil, ErrInvalidUTF16Range
	}
	return out, nil
}

// UTF16Range is a source range in UTF-16 code units.
//
// StartPoint and EndPoint use UTF-16 code-unit columns, matching the coordinate
// system used by many editors and LSP clients.
type UTF16Range struct {
	StartCodeUnit uint32
	EndCodeUnit   uint32
	StartPoint    Point
	EndPoint      Point
}

// UTF16Edit describes a source edit in UTF-16 code-unit offsets.
type UTF16Edit struct {
	StartCodeUnit  uint32
	OldEndCodeUnit uint32
	NewEndCodeUnit uint32
}

const maxUTF16MapDepth = 32

type utf16SourceMap struct {
	source []uint16

	// utf8 contains the canonical UTF-8 source used by the parser core.
	utf8 []byte

	// wide lists the non-ASCII characters in order; neighbours of the same width are
	// one run. Outside of the runs a code unit is a byte, so an ASCII source has none
	// and its offsets are the same in both.
	wide []utf16WideRun

	// lineStartUnits stores the UTF-16 code-unit offset at each line start. It is
	// lineStartBytes itself when there are no wide characters.
	lineStartUnits []uint32

	// lineStartBytes stores the UTF-8 byte offset at each line start.
	lineStartBytes []uint32

	// current maps the document produced by the latest EditUTF16 on the
	// tree holding this map (nil before any such edit, meaning this map
	// itself applies). It is only meaningful on the original-document
	// map stored in Tree.utf16Map; maps it points to are plain read-only
	// coordinate maps. currentStale rejects UTF-16 conversion after a
	// raw byte edit.
	current      *utf16SourceMap
	currentStale bool
	// currentPrivate reports that this holder is owned by a single Tree,
	// so current/currentStale may be updated in place. Shared holders
	// (for example one map attached to several injection trees) are
	// cloned before mutation; see Tree.privatizeUTF16Map.
	currentPrivate bool

	// Layered current-document maps: a map with base != nil describes the
	// document produced by one EditUTF16 from base's document. It keeps
	// only the inserted segment's small map instead of re-encoding the
	// whole document, and translates offsets through the edit (start and
	// old-end in base coordinates, new-end in this map's coordinates).
	depth    uint8
	base     *utf16SourceMap
	inserted *utf16SourceMap

	editStartUnit   uint32
	editOldEndUnit  uint32
	editNewEndUnit  uint32
	editStartByte   uint32
	editOldEndByte  uint32
	editNewEndByte  uint32
	editStartPoint  Point // UTF-8 byte point at editStartByte
	editOldEndPoint Point // UTF-8 byte point at editOldEndByte
	editNewEndPoint Point // UTF-8 byte point at editNewEndByte
	// The same three points in UTF-16 code-unit columns.
	editStartUnitPoint  Point
	editOldEndUnitPoint Point
	editNewEndUnitPoint Point
}

// utf16WideRun is a run of characters that take width bytes each: 2, 3 or 4.
type utf16WideRun struct {
	unit, byte uint32 // where it starts
	count      uint32 // characters
	width      uint32
}

// units is the number of code units of one character. Four bytes are a surrogate pair.
func (r *utf16WideRun) units() uint32 {
	if r.width == utf8.UTFMax {
		return 2
	}
	return 1
}

// layeredUTF16SourceMap builds the current-document map for one
// EditUTF16 without re-encoding the whole document: it encodes only the
// inserted segment (copied so the layer does not pin the caller's whole
// newSource slice) and records the edit against base, the previous
// current-document map. Offsets translate through base, the segment
// map, or base shifted by the edit's byte/unit deltas.
func layeredUTF16SourceMap(base *utf16SourceMap, edit UTF16Edit, input InputEdit, segment []uint16) (*utf16SourceMap, error) {
	if base == nil {
		return nil, ErrInvalidUTF16Range
	}
	segCopy := append([]uint16(nil), segment...)
	_, inserted, err := encodeUTF16ToUTF8WithMapChecked(segCopy)
	if err != nil {
		return nil, err
	}
	startUnitPoint, ok := base.pointForUnit(edit.StartCodeUnit)
	if !ok {
		return nil, ErrInvalidUTF16Range
	}
	oldEndUnitPoint, ok := base.pointForUnit(edit.OldEndCodeUnit)
	if !ok {
		return nil, ErrInvalidUTF16Range
	}
	segEndPoint, ok := inserted.pointForUnit(uint32(len(segCopy)))
	if !ok {
		return nil, ErrInvalidUTF16Range
	}
	newEndUnitPoint, ok := addPointDeltaChecked(startUnitPoint, segEndPoint)
	if !ok {
		return nil, ErrInvalidUTF16Range
	}
	return &utf16SourceMap{
		base:                base,
		depth:               base.depth + 1,
		inserted:            inserted,
		editStartUnit:       edit.StartCodeUnit,
		editOldEndUnit:      edit.OldEndCodeUnit,
		editNewEndUnit:      edit.NewEndCodeUnit,
		editStartByte:       input.StartByte,
		editOldEndByte:      input.OldEndByte,
		editNewEndByte:      input.NewEndByte,
		editStartPoint:      input.StartPoint,
		editOldEndPoint:     input.OldEndPoint,
		editNewEndPoint:     input.NewEndPoint,
		editStartUnitPoint:  startUnitPoint,
		editOldEndUnitPoint: oldEndUnitPoint,
		editNewEndUnitPoint: newEndUnitPoint,
	}, nil
}

func (m *utf16SourceMap) isLayered() bool {
	return m != nil && m.base != nil
}

func encodeUTF16ToUTF8WithMap(source []uint16) ([]byte, *utf16SourceMap) {
	out, m, _ := encodeUTF16ToUTF8WithMapChecked(source)
	return out, m
}

func encodeUTF16ToUTF8WithMapChecked(source []uint16) ([]byte, *utf16SourceMap, error) {
	m := &utf16SourceMap{source: source}
	lines := make([]uint32, 1, len(source)/32+2)
	// An ASCII source, which most editor buffers are, has as many bytes as code
	// units. Grow makes room for a source that has not.
	var out []byte
	for unit := 0; unit < len(source); {
		rest := source[unit:]
		out = slices.Grow(out, len(rest))
		ascii := out[len(out) : len(out)+len(rest)]
		n := 0
		for n < len(rest) && rest[n] < utf8.RuneSelf {
			ascii[n] = byte(rest[n])
			n++
			if rest[n-1] == '\n' {
				lines = append(lines, uint32(len(out)+n))
			}
		}
		out, unit = out[:len(out)+n], unit+n
		for unit < len(source) && source[unit] >= utf8.RuneSelf {
			r, units := decodeUTF16Rune(source, unit)
			start := len(out)
			out = utf8.AppendRune(out, r)
			m.addWide(uint32(unit), uint32(start), uint32(len(out)-start))
			unit += units
		}
		if err := checkUTF16ByteOffsets(uint64(unit), uint64(len(out))); err != nil {
			return nil, nil, err
		}
	}
	m.utf8 = out
	m.lineStartBytes, m.lineStartUnits = lines, lines
	if len(m.wide) != 0 {
		m.lineStartUnits = make([]uint32, len(lines))
		i, more := 0, uint32(0) // bytes before the line that are more than code units
		for n, start := range lines {
			for ; i < len(m.wide) && m.wide[i].byte < start; i++ {
				run := &m.wide[i]
				more += run.count * (run.width - run.units())
			}
			m.lineStartUnits[n] = start - more
		}
	}
	return out, m, nil
}

// addWide records a character of width bytes after all others.
func (m *utf16SourceMap) addWide(unit, start, width uint32) {
	if n := len(m.wide); n != 0 {
		if last := &m.wide[n-1]; last.width == width && last.byte+last.count*width == start {
			last.count++
			return
		}
	}
	m.wide = append(m.wide, utf16WideRun{unit: unit, byte: start, count: 1, width: width})
}

func decodeUTF16Rune(source []uint16, pos int) (rune, int) {
	r := rune(source[pos])
	if utf16.IsSurrogate(r) {
		if pos+1 < len(source) {
			r2 := rune(source[pos+1])
			decoded := utf16.DecodeRune(r, r2)
			if decoded != unicodeReplacementRune {
				return decoded, 2
			}
		}
		return unicodeReplacementRune, 1
	}
	return r, 1
}

const unicodeReplacementRune = '\uFFFD'

func (m *utf16SourceMap) byteToUTF16Unit(offset uint32) (uint32, bool) {
	if m.isLayered() {
		if offset < m.editStartByte {
			return m.base.byteToUTF16Unit(offset)
		}
		if offset < m.editNewEndByte {
			unit, ok := m.inserted.byteToUTF16Unit(offset - m.editStartByte)
			if !ok {
				return 0, false
			}
			return m.editStartUnit + unit, true
		}
		prev := int64(offset) - (int64(m.editNewEndByte) - int64(m.editOldEndByte))
		if prev < 0 || prev > math.MaxUint32 {
			return 0, false
		}
		unit, ok := m.base.byteToUTF16Unit(uint32(prev))
		if !ok {
			return 0, false
		}
		return uint32(int64(unit) + (int64(m.editNewEndUnit) - int64(m.editOldEndUnit))), true
	}
	if m == nil || uint64(offset) > uint64(len(m.utf8)) {
		return 0, false
	}
	i := sort.Search(len(m.wide), func(i int) bool { return m.wide[i].byte > offset })
	if i == 0 {
		return offset, true
	}
	run := &m.wide[i-1]
	return convertUTF16Offset(offset-run.byte, run.count, run.width, run.units(), run.unit)
}

// convertUTF16Offset converts an offset from the start of a run of count characters, which
// take from places each in this encoding and to places in the other, where the run starts at
// start. Behind the run every character takes one place in both. It reports false for an
// offset inside a character.
func convertUTF16Offset(offset, count, from, to, start uint32) (uint32, bool) {
	switch n := offset / from; {
	case n >= count:
		return start + count*to + offset - count*from, true
	case offset%from != 0:
		return 0, false
	default:
		return start + n*to, true
	}
}

func (m *utf16SourceMap) utf16UnitToByte(offset uint32) (uint32, bool) {
	if m.isLayered() {
		if offset < m.editStartUnit {
			return m.base.utf16UnitToByte(offset)
		}
		if offset < m.editNewEndUnit {
			b, ok := m.inserted.utf16UnitToByte(offset - m.editStartUnit)
			if !ok {
				return 0, false
			}
			return m.editStartByte + b, true
		}
		prev := int64(offset) - (int64(m.editNewEndUnit) - int64(m.editOldEndUnit))
		if prev < 0 || prev > math.MaxUint32 {
			return 0, false
		}
		b, ok := m.base.utf16UnitToByte(uint32(prev))
		if !ok {
			return 0, false
		}
		out := uint64(b) + uint64(int64(m.editNewEndByte)-int64(m.editOldEndByte))
		if out > math.MaxUint32 {
			return 0, false
		}
		return uint32(out), true
	}
	if m == nil || uint64(offset) > uint64(len(m.source)) {
		return 0, false
	}
	i := sort.Search(len(m.wide), func(i int) bool { return m.wide[i].unit > offset })
	if i == 0 {
		return offset, true
	}
	run := &m.wide[i-1]
	return convertUTF16Offset(offset-run.unit, run.count, run.units(), run.width, run.byte)
}

func (m *utf16SourceMap) pointForUnit(offset uint32) (Point, bool) {
	if m.isLayered() {
		if offset < m.editStartUnit {
			return m.base.pointForUnit(offset)
		}
		if offset < m.editNewEndUnit {
			segPoint, ok := m.inserted.pointForUnit(offset - m.editStartUnit)
			if !ok {
				return Point{}, false
			}
			return addPointDeltaChecked(m.editStartUnitPoint, segPoint)
		}
		prev := int64(offset) - (int64(m.editNewEndUnit) - int64(m.editOldEndUnit))
		if prev < 0 || prev > math.MaxUint32 {
			return Point{}, false
		}
		prevPoint, ok := m.base.pointForUnit(uint32(prev))
		if !ok {
			return Point{}, false
		}
		rowDelta := int64(m.editNewEndUnitPoint.Row) - int64(m.editOldEndUnitPoint.Row)
		shifted := shiftPointAfterEdit(prevPoint, InputEdit{OldEndPoint: m.editOldEndUnitPoint, NewEndPoint: m.editNewEndUnitPoint}, rowDelta)
		return shifted, true
	}
	if m == nil || offset > uint32(len(m.source)) {
		return Point{}, false
	}
	row := sort.Search(len(m.lineStartUnits), func(i int) bool {
		return m.lineStartUnits[i] > offset
	}) - 1
	if row < 0 {
		row = 0
	}
	lineStart := m.lineStartUnits[row]
	return Point{Row: uint32(row), Column: offset - lineStart}, true
}

func (m *utf16SourceMap) pointForByte(offset uint32) (Point, bool) {
	unit, ok := m.byteToUTF16Unit(offset)
	if !ok {
		return Point{}, false
	}
	return m.pointForUnit(unit)
}

func (m *utf16SourceMap) pointForUTF8Byte(offset uint32) (Point, bool) {
	if m.isLayered() {
		if offset < m.editStartByte {
			return m.base.pointForUTF8Byte(offset)
		}
		if offset < m.editNewEndByte {
			segPoint, ok := m.inserted.pointForUTF8Byte(offset - m.editStartByte)
			if !ok {
				return Point{}, false
			}
			return addPointDeltaChecked(m.editStartPoint, segPoint)
		}
		prev := int64(offset) - (int64(m.editNewEndByte) - int64(m.editOldEndByte))
		if prev < 0 || prev > math.MaxUint32 {
			return Point{}, false
		}
		prevPoint, ok := m.base.pointForUTF8Byte(uint32(prev))
		if !ok {
			return Point{}, false
		}
		rowDelta := int64(m.editNewEndPoint.Row) - int64(m.editOldEndPoint.Row)
		shifted := shiftPointAfterEdit(prevPoint, InputEdit{OldEndPoint: m.editOldEndPoint, NewEndPoint: m.editNewEndPoint}, rowDelta)
		return shifted, true
	}
	if m == nil || offset > uint32(len(m.utf8)) {
		return Point{}, false
	}
	row := sort.Search(len(m.lineStartBytes), func(i int) bool {
		return m.lineStartBytes[i] > offset
	}) - 1
	if row < 0 {
		row = 0
	}
	lineStart := m.lineStartBytes[row]
	return Point{Row: uint32(row), Column: offset - lineStart}, true
}

func (m *utf16SourceMap) rangeForNode(n *Node) (UTF16Range, bool) {
	if m == nil || n == nil {
		return UTF16Range{}, false
	}
	return m.rangeForByteRange(n.StartByte(), n.EndByte())
}

func (m *utf16SourceMap) rangeForByteRange(startByte, endByte uint32) (UTF16Range, bool) {
	if m == nil || endByte < startByte {
		return UTF16Range{}, false
	}
	startUnit, ok := m.byteToUTF16Unit(startByte)
	if !ok {
		return UTF16Range{}, false
	}
	endUnit, ok := m.byteToUTF16Unit(endByte)
	if !ok {
		return UTF16Range{}, false
	}
	startPoint, ok := m.pointForUnit(startUnit)
	if !ok {
		return UTF16Range{}, false
	}
	endPoint, ok := m.pointForUnit(endUnit)
	if !ok {
		return UTF16Range{}, false
	}
	return UTF16Range{
		StartCodeUnit: startUnit,
		EndCodeUnit:   endUnit,
		StartPoint:    startPoint,
		EndPoint:      endPoint,
	}, true
}

func (m *utf16SourceMap) includedRangesForUTF16(ranges []UTF16Range) ([]Range, bool) {
	if len(ranges) == 0 {
		return nil, true
	}
	if m == nil {
		return nil, false
	}
	out := make([]Range, 0, len(ranges))
	for _, r := range ranges {
		if r.EndCodeUnit < r.StartCodeUnit {
			return nil, false
		}
		startByte, ok := m.utf16UnitToByte(r.StartCodeUnit)
		if !ok {
			return nil, false
		}
		endByte, ok := m.utf16UnitToByte(r.EndCodeUnit)
		if !ok {
			return nil, false
		}
		startPoint, ok := m.pointForUTF8Byte(startByte)
		if !ok {
			return nil, false
		}
		endPoint, ok := m.pointForUTF8Byte(endByte)
		if !ok {
			return nil, false
		}
		out = append(out, Range{
			StartByte:  startByte,
			EndByte:    endByte,
			StartPoint: startPoint,
			EndPoint:   endPoint,
		})
	}
	// Keep contiguous ranges separate so the boundary stays
	// scanner-visible: C/lexer.c:491-492 accepts a range starting
	// exactly at the previous range's end, and C/lexer.c:360 reports
	// being at a range start.
	return normalizeCcoreIncludedRanges(out), true
}

func utf16Boundary(source []uint16, offset uint32) bool {
	if offset > uint32(len(source)) {
		return false
	}
	if offset == 0 || offset == uint32(len(source)) {
		return true
	}
	prev := source[offset-1]
	next := source[offset]
	return !isUTF16LeadSurrogate(prev) || !isUTF16TrailSurrogate(next)
}

// addUTF16MeasuredWidth adds one rune's UTF-8 width to a running
// total kept in uint64, reporting false when the total no longer
// fits in a uint32 parser offset.
func addUTF16MeasuredWidth(total uint64, delta uint32) (uint64, bool) {
	total += uint64(delta)
	if total > math.MaxUint32 {
		return total, false
	}
	return total, true
}

// measureUTF16AsUTF8 returns the UTF-8 byte length and end point of a
// UTF-16 segment. The bool is false when the measured width exceeds
// math.MaxUint32, so callers reject the edit instead of wrapping.
func measureUTF16AsUTF8(source []uint16) (uint32, Point, bool) {
	var total uint64
	point := Point{}
	for unitPos := 0; unitPos < len(source); {
		r, unitSize := decodeUTF16Rune(source, unitPos)
		unitPos += unitSize
		byteSize := uint32(utf8.RuneLen(r))
		var ok bool
		total, ok = addUTF16MeasuredWidth(total, byteSize)
		if !ok {
			return 0, Point{}, false
		}
		if r == '\n' {
			point.Row++
			point.Column = 0
			continue
		}
		point.Column += byteSize
	}
	return uint32(total), point, true
}

// addPointDeltaChecked is addPointDelta with uint32 overflow
// reporting for the resulting row and column.
func addPointDeltaChecked(start, delta Point) (Point, bool) {
	if delta.Row == 0 {
		column := uint64(start.Column) + uint64(delta.Column)
		if column > math.MaxUint32 {
			return Point{}, false
		}
		return Point{Row: start.Row, Column: uint32(column)}, true
	}
	row := uint64(start.Row) + uint64(delta.Row)
	if row > math.MaxUint32 {
		return Point{}, false
	}
	return Point{Row: uint32(row), Column: delta.Column}, true
}

func addPointDelta(start, delta Point) Point {
	if delta.Row == 0 {
		return Point{Row: start.Row, Column: start.Column + delta.Column}
	}
	return Point{Row: start.Row + delta.Row, Column: delta.Column}
}

func isUTF16LeadSurrogate(u uint16) bool {
	return 0xD800 <= u && u <= 0xDBFF
}

func isUTF16TrailSurrogate(u uint16) bool {
	return 0xDC00 <= u && u <= 0xDFFF
}

// checkUTF16ByteOffsets reports whether byteStart and byteEnd fit in a
// uint32, so the source map never narrows a larger offset.
func checkUTF16ByteOffsets(byteStart, byteEnd uint64) error {
	if byteStart > math.MaxUint32 {
		return fmt.Errorf("utf16: byte offset %d exceeds maximum %d: %w", byteStart, uint64(math.MaxUint32), ErrInvalidUTF16Range)
	}
	if byteEnd > math.MaxUint32 {
		return fmt.Errorf("utf16: byte offset %d exceeds maximum %d: %w", byteEnd, uint64(math.MaxUint32), ErrInvalidUTF16Range)
	}
	return nil
}
