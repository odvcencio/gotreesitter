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
	"unsafe"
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

	// runs converts offsets between source and utf8.
	runs utf16Runs

	// lineStartUnits stores the UTF-16 code-unit offset at each line start. It is
	// lineStartBytes itself when the source has no non-ASCII characters.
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

// utf16Runs splits a text into runs of characters that take the same number of bytes in
// UTF-8. It lists where each run starts. An ASCII text has no runs: there an offset is the
// same in both encodings.
type utf16Runs struct {
	bytes, units []uint32
	widths       []uint8 // bytes of one character
}

// add tells that the characters from a place on have a width.
func (r *utf16Runs) add(b, unit uint32, width uint8) {
	switch n := len(r.widths); {
	case n == 0 && width == 1:
		return // ASCII so far
	case n == 0 && b > 0:
		r.bytes, r.units, r.widths = append(r.bytes, 0), append(r.units, 0), append(r.widths, 1)
	case n > 0 && r.widths[n-1] == width:
		return
	}
	r.bytes, r.units, r.widths = append(r.bytes, b), append(r.units, unit), append(r.widths, width)
}

// width returns the width of the characters in run n, counted from 1; see startsUpTo.
func (r *utf16Runs) width(n int) uint8 {
	if n == 0 {
		return 1
	}
	return r.widths[n-1]
}

// unit converts a byte offset in run n. It reports false for an offset inside a character.
func (r *utf16Runs) unit(offset uint32, n int) (uint32, bool) {
	if n == 0 {
		return offset, true
	}
	in, unit := offset-r.bytes[n-1], r.units[n-1]
	switch width := uint32(r.widths[n-1]); {
	case width == 1:
		return unit + in, true
	case in%width != 0:
		return 0, false
	case width == utf8.UTFMax: // a surrogate pair
		return unit + in/width*2, true
	default:
		return unit + in/width, true
	}
}

// byte converts a code-unit offset in run n. It reports false for an offset inside a
// surrogate pair.
func (r *utf16Runs) byte(offset uint32, n int) (uint32, bool) {
	if n == 0 {
		return offset, true
	}
	in, b := offset-r.units[n-1], r.bytes[n-1]
	switch width := uint32(r.widths[n-1]); {
	case width != utf8.UTFMax:
		return b + in*width, true
	case in%2 != 0:
		return 0, false
	default:
		return b + in/2*width, true
	}
}

// startsUpTo returns how many of the sorted starts are at most offset. last is the result
// for the offset before: if this one is a little further on, that saves the search.
func startsUpTo(starts []uint32, offset uint32, last int) int {
	if last > 0 && starts[last-1] <= offset {
		for near := min(last+8, len(starts)); last < near; last++ {
			if starts[last] > offset {
				return last
			}
		}
	} else {
		last = 0
	}
	return last + sort.Search(len(starts)-last, func(i int) bool { return starts[last+i] > offset })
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
	m.lineStartBytes = make([]uint32, 1, len(source)/32+2)
	// An ASCII source, which most editor buffers are, has as many bytes as code
	// units. Grow makes room for a source with non-ASCII characters.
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
				m.lineStartBytes = append(m.lineStartBytes, uint32(len(out)+n))
			}
		}
		if n > 0 {
			m.runs.add(uint32(len(out)), uint32(unit), 1)
		}
		out, unit = out[:len(out)+n], unit+n
		for unit < len(source) && source[unit] >= utf8.RuneSelf {
			r, units := decodeUTF16Rune(source, unit)
			start := len(out)
			out = utf8.AppendRune(out, r)
			m.runs.add(uint32(start), uint32(unit), uint8(len(out)-start))
			unit += units
		}
		if err := checkUTF16ByteOffsets(uint64(unit), uint64(len(out))); err != nil {
			return nil, nil, err
		}
	}
	m.utf8 = out
	m.lineStartUnits = m.lineStartBytes
	if len(m.runs.widths) != 0 {
		m.lineStartUnits = make([]uint32, len(m.lineStartBytes))
		run := 0
		for i, start := range m.lineStartBytes {
			run = startsUpTo(m.runs.bytes, start, run)
			m.lineStartUnits[i], _ = m.runs.unit(start, run)
		}
	}
	return out, m, nil
}

// encodeUTF16Edited is encodeUTF16ToUTF8WithMapChecked for the text of a tree after its edits.
func encodeUTF16Edited(source []uint16, oldTree *Tree) ([]byte, *utf16SourceMap, error) {
	if oldTree != nil {
		if m := spliceUTF16Map(source, oldTree.utf16Map, oldTree.edits); m != nil {
			return m.utf8, m, nil
		}
	}
	return encodeUTF16ToUTF8WithMapChecked(source)
}

// spliceUTF16Map makes the map of source from the map of the text before the edits: it encodes
// what changed and copies the rest. It returns nil when the whole source must be encoded.
//
// old.source is the slice of the caller, who may have changed it since, as an editor does that
// has one buffer. So a comparison with it need not show every change. What the edits touched
// counts as changed too, and without edits, or in the same memory, there is no comparison.
func spliceUTF16Map(source []uint16, old *utf16SourceMap, edits []InputEdit) *utf16SourceMap {
	if old == nil || old.isLayered() || len(edits) == 0 || sharesMemory(old.source, source) {
		return nil
	}
	size := uint32(len(old.utf8))
	head, tail := size, size // the bytes at both ends that no edit touched
	for _, e := range edits {
		if e.StartByte > e.OldEndByte || e.StartByte > e.NewEndByte || e.OldEndByte > size {
			return nil
		}
		nextSize := uint64(size) - uint64(e.OldEndByte) + uint64(e.NewEndByte)
		if nextSize > math.MaxUint32 {
			return nil
		}
		head, tail = min(head, e.StartByte), min(tail, size-e.OldEndByte)
		size = uint32(nextSize)
	}
	return spliceUTF16MapBounds(source, old, head, tail)
}

func spliceUTF16MapBounds(source []uint16, old *utf16SourceMap, head, tail uint32) *utf16SourceMap {
	if old == nil || old.isLayered() || sharesMemory(old.source, source) ||
		head > uint32(len(old.utf8)) || tail > uint32(len(old.utf8)) {
		return nil
	}
	headUnit, headOK := old.byteToUTF16Unit(head)
	tailUnit, tailOK := old.byteToUTF16Unit(uint32(len(old.utf8)) - tail)
	if !headOK || !tailOK {
		return nil
	}
	before, behind := commonUTF16(old.source, source, int(headUnit), len(old.source)-int(tailUnit))
	_, mid, err := encodeUTF16ToUTF8WithMapChecked(source[before : len(source)-behind])
	if err != nil {
		return nil
	}
	// The part before ends at start, in both texts. The part behind begins at oldEnd in
	// the old text and at end in the new one.
	startUnit, oldEndUnit, endUnit := uint32(before), uint32(len(old.source)-behind), uint32(len(source)-behind)
	start, startOK := old.utf16UnitToByte(startUnit)
	oldEnd, oldEndOK := old.utf16UnitToByte(oldEndUnit)
	bytes := uint64(start) + uint64(len(mid.utf8)) + uint64(len(old.utf8)) - uint64(oldEnd)
	if !startOK || !oldEndOK || checkUTF16ByteOffsets(uint64(len(source)), bytes) != nil {
		return nil
	}
	end := start + uint32(len(mid.utf8))
	m := &utf16SourceMap{source: source, utf8: slices.Concat(old.utf8[:start], mid.utf8, old.utf8[oldEnd:])}

	runs := startsUpTo(old.runs.bytes, start, 0)
	if runs > 0 && old.runs.bytes[runs-1] == start {
		runs--
	}
	m.runs.bytes = append(m.runs.bytes, old.runs.bytes[:runs]...)
	m.runs.units = append(m.runs.units, old.runs.units[:runs]...)
	m.runs.widths = append(m.runs.widths, old.runs.widths[:runs]...)
	if end > start {
		m.runs.add(start, startUnit, mid.runs.width(min(1, len(mid.runs.widths))))
		for i := range mid.runs.widths {
			m.runs.add(start+mid.runs.bytes[i], startUnit+mid.runs.units[i], mid.runs.widths[i])
		}
	}
	if behind > 0 {
		runs = startsUpTo(old.runs.bytes, oldEnd, runs)
		m.runs.add(end, endUnit, old.runs.width(runs))
		for i := runs; i < len(old.runs.widths); i++ {
			m.runs.add(old.runs.bytes[i]-oldEnd+end, old.runs.units[i]-oldEndUnit+endUnit, old.runs.widths[i])
		}
	}

	lines := startsUpTo(old.lineStartBytes, start, 0)
	linesBehind := startsUpTo(old.lineStartBytes, oldEnd, lines)
	splice := func(old, mid []uint32, start, oldEnd, end uint32) []uint32 {
		out := make([]uint32, 0, lines+len(mid)-1+len(old)-linesBehind)
		out = append(out, old[:lines]...)
		for _, at := range mid[1:] {
			out = append(out, start+at)
		}
		for _, at := range old[linesBehind:] {
			out = append(out, at-oldEnd+end)
		}
		return out
	}
	m.lineStartBytes = splice(old.lineStartBytes, mid.lineStartBytes, start, oldEnd, end)
	if len(m.runs.widths) == 1 && m.runs.widths[0] == 1 {
		m.runs = utf16Runs{} // the last non-ASCII character is gone
	}
	if m.lineStartUnits = m.lineStartBytes; len(m.runs.widths) != 0 {
		m.lineStartUnits = splice(old.lineStartUnits, mid.lineStartUnits, startUnit, oldEndUnit, endUnit)
	}
	return m
}

// sharesMemory reports whether two texts are in the same memory, in part or as a whole.
func sharesMemory(a, b []uint16) bool {
	at := func(text []uint16) uintptr { return uintptr(unsafe.Pointer(unsafe.SliceData(text))) }
	return at(a) < at(b)+uintptr(2*len(b)) && at(b) < at(a)+uintptr(2*len(a))
}

// commonUTF16 returns how many code units, up to head and tail, two texts share at the start
// and at the end. The two parts do not overlap and do not cut a surrogate pair of b.
func commonUTF16(a, b []uint16, head, tail int) (before, behind int) {
	const step = 256
	n := min(len(a), len(b), head)
	for before+step <= n && *(*[step]uint16)(a[before:]) == *(*[step]uint16)(b[before:]) {
		before += step
	}
	for before < n && a[before] == b[before] {
		before++
	}
	if before > 0 && isUTF16LeadSurrogate(b[before-1]) {
		before--
	}
	a, b = a[before:], b[before:]
	n = min(len(a), len(b), tail)
	for behind+step <= n && *(*[step]uint16)(a[len(a)-behind-step:]) == *(*[step]uint16)(b[len(b)-behind-step:]) {
		behind += step
	}
	for behind < n && a[len(a)-behind-1] == b[len(b)-behind-1] {
		behind++
	}
	if behind > 0 && isUTF16TrailSurrogate(b[len(b)-behind]) {
		behind--
	}
	return before, behind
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
	return m.runs.unit(offset, startsUpTo(m.runs.bytes, offset, 0))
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
	return m.runs.byte(offset, startsUpTo(m.runs.units, offset, 0))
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
	return pointInLine(m.lineStartUnits, offset, startsUpTo(m.lineStartUnits, offset, 0)), true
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
	return pointInLine(m.lineStartBytes, offset, startsUpTo(m.lineStartBytes, offset, 0)), true
}

func (m *utf16SourceMap) rangeForNode(n *Node) (UTF16Range, bool) {
	if m == nil || n == nil {
		return UTF16Range{}, false
	}
	return m.rangeForByteRange(n.StartByte(), n.EndByte())
}

func (m *utf16SourceMap) rangeForByteRange(startByte, endByte uint32) (UTF16Range, bool) {
	c := utf16Cursor{m: m}
	return c.rangeForByteRange(startByte, endByte)
}

// utf16Cursor converts byte ranges that mostly follow one another, as those of a
// highlighter do. It remembers its place in the tables of the map.
type utf16Cursor struct {
	m         *utf16SourceMap
	run, line int // results of startsUpTo
}

func (c *utf16Cursor) rangeForByteRange(startByte, endByte uint32) (r UTF16Range, ok bool) {
	if c.m == nil || endByte < startByte {
		return UTF16Range{}, false
	}
	if r.StartCodeUnit, r.StartPoint, ok = c.place(startByte); !ok {
		return UTF16Range{}, false
	}
	if r.EndCodeUnit, r.EndPoint, ok = c.place(endByte); !ok {
		return UTF16Range{}, false
	}
	return r, true
}

func (c *utf16Cursor) place(offset uint32) (unit uint32, point Point, ok bool) {
	m := c.m
	if m.isLayered() {
		if unit, ok = m.byteToUTF16Unit(offset); ok {
			point, ok = m.pointForUnit(unit)
		}
		return unit, point, ok
	}
	if uint64(offset) > uint64(len(m.utf8)) {
		return 0, Point{}, false
	}
	c.run = startsUpTo(m.runs.bytes, offset, c.run)
	if unit, ok = m.runs.unit(offset, c.run); !ok || uint64(unit) > uint64(len(m.source)) {
		return 0, Point{}, false
	}
	c.line = startsUpTo(m.lineStartUnits, unit, c.line)
	return unit, pointInLine(m.lineStartUnits, unit, c.line), true
}

// pointInLine returns the point of offset in line n, counted from 1.
func pointInLine(lineStarts []uint32, offset uint32, n int) Point {
	return Point{Row: uint32(n - 1), Column: offset - lineStarts[n-1]}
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
