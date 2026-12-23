package engine

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// utf16Place is the start or the end of a character, or the end of the text.
type utf16Place struct {
	unit, byte           uint32
	unitPoint, bytePoint Point
}

// utf16Places walks a text character by character. It is the definition that the maps are
// checked against.
func utf16Places(text []uint16) []utf16Place {
	at := utf16Place{}
	places := []utf16Place{at}
	for i := 0; i < len(text); {
		r, units := rune(text[i]), uint32(1)
		if utf16.IsSurrogate(r) {
			r = utf8.RuneError
			if i+1 < len(text) && isUTF16LeadSurrogate(text[i]) && isUTF16TrailSurrogate(text[i+1]) {
				r, units = utf16.DecodeRune(rune(text[i]), rune(text[i+1])), 2
			}
		}
		i += int(units)
		width := uint32(utf8.RuneLen(r))
		at.unit, at.byte = at.unit+units, at.byte+width
		at.unitPoint.Column, at.bytePoint.Column = at.unitPoint.Column+units, at.bytePoint.Column+width
		if r == '\n' {
			at.unitPoint = Point{Row: at.unitPoint.Row + 1}
			at.bytePoint = at.unitPoint
		}
		places = append(places, at)
	}
	return places
}

func checkUTF16Map(t *testing.T, text []uint16, m *utf16SourceMap) {
	t.Helper()
	places := utf16Places(text)
	byUnit, byByte := map[uint32]utf16Place{}, map[uint32]utf16Place{}
	for _, p := range places {
		byUnit[p.unit], byByte[p.byte] = p, p
	}
	end := places[len(places)-1]
	for unit := uint32(0); unit <= end.unit+2; unit++ {
		want, ok := byUnit[unit]
		if got, gotOK := m.utf16UnitToByte(unit); gotOK != ok || got != want.byte {
			t.Fatalf("%x: unit %d is byte %d, %t; want %d, %t", text, unit, got, gotOK, want.byte, ok)
		}
		if got, gotOK := m.pointForUnit(unit); ok && (!gotOK || got != want.unitPoint) || unit > end.unit && gotOK {
			t.Fatalf("%x: unit %d is at %v, %t; want %v, %t", text, unit, got, gotOK, want.unitPoint, ok)
		}
	}
	for b := uint32(0); b <= end.byte+2; b++ {
		want, ok := byByte[b]
		if got, gotOK := m.byteToUTF16Unit(b); gotOK != ok || got != want.unit {
			t.Fatalf("%x: byte %d is unit %d, %t; want %d, %t", text, b, got, gotOK, want.unit, ok)
		}
		if got, gotOK := m.pointForUTF8Byte(b); ok && (!gotOK || got != want.bytePoint) || b > end.byte && gotOK {
			t.Fatalf("%x: byte %d is at %v, %t; want %v, %t", text, b, got, gotOK, want.bytePoint, ok)
		}
	}
}

// TestUTF16MapOfRandomTexts mixes characters of every width, halves of surrogate pairs and
// line ends, and then edits the text up to three times.
func TestUTF16MapOfRandomTexts(t *testing.T) {
	pieces := [][]uint16{{'a'}, {'a'}, {'\n'}, {'é'}, {0x07ff}, {0x0800}, {'漢'}, {'漢'}, {0xffff}, {0xd83d, 0xde00}, {0xd83d, 0xde00}, {0xd83d}, {0xde00}}
	rng := rand.New(rand.NewSource(1))
	random := func(most int) (text []uint16) {
		for n := rng.Intn(most + 1); n > 0; n-- {
			text = append(text, pieces[rng.Intn(len(pieces))]...)
		}
		return text
	}
	edits := 0
	for i := 0; i < 2000; i++ {
		text := random(12)
		encoded, m, err := encodeUTF16ToUTF8WithMapChecked(text)
		if err != nil || string(encoded) != string(utf16.Decode(text)) {
			t.Fatalf("%x: encoded as %q, %v", text, encoded, err)
		}
		checkUTF16Map(t, text, m)
		tree := &Tree{sourceEncoding: InputEncodingUTF16, utf16Map: m}
		for range 3 {
			start := rng.Intn(len(text) + 1)
			end := start + rng.Intn(len(text)-start+1)
			insert := random(3)
			next := append(append(append([]uint16(nil), text[:start]...), insert...), text[end:]...)
			if !tree.EditUTF16(UTF16Edit{uint32(start), uint32(end), uint32(start + len(insert))}, next) {
				continue // it cuts a surrogate pair, or makes one
			}
			edits++
			text = next
			checkUTF16Map(t, text, tree.utf16CurrentMap())
			m = checkUTF16Edited(t, text, m)
		}
	}
	if edits < 3000 {
		t.Errorf("only %d edits", edits)
	}
}

// checkUTF16Edited requires that the map made from the map of an earlier text equals the
// map made from the text alone.
func checkUTF16Edited(t *testing.T, text []uint16, old *utf16SourceMap) *utf16SourceMap {
	t.Helper()
	text = slices.Clone(text) // the same memory is not compared
	_, want, err := encodeUTF16ToUTF8WithMapChecked(text)
	if err != nil {
		t.Fatal(err)
	}
	// Compare the whole text across unchanged bounds.
	got := spliceUTF16MapBounds(text, old, uint32(len(old.utf8)), uint32(len(old.utf8)))
	if got == nil {
		t.Fatalf("%x -> %x: no map", old.source, text)
	}
	if string(got.utf8) != string(want.utf8) || !slices.Equal(got.source, text) ||
		!slices.Equal(got.runs.bytes, want.runs.bytes) || !slices.Equal(got.runs.units, want.runs.units) || !slices.Equal(got.runs.widths, want.runs.widths) ||
		!slices.Equal(got.lineStartBytes, want.lineStartBytes) || !slices.Equal(got.lineStartUnits, want.lineStartUnits) {
		t.Fatalf("%x -> %x: %+v, want %+v", old.source, text, got, want)
	}
	return got
}

// TestUTF16MapOfEditedTexts changes long texts, where the comparison takes many units at a
// time, at every kind of place.
func TestUTF16MapOfEditedTexts(t *testing.T) {
	long := utf16.Encode([]rune(strings.Repeat("a = 1; // é 漢字 😀\nb = 2\n", 60)))
	for _, text := range [][]uint16{nil, {0xd83d}, {0xde00}, {'a'}, long, long[1:], long[:len(long)-1], utf16.Encode([]rune(strings.Repeat("x = 1\n", 300)))} {
		_, m, err := encodeUTF16ToUTF8WithMapChecked(text)
		if err != nil {
			t.Fatal(err)
		}
		checkUTF16Edited(t, text, m)
		checkUTF16Edited(t, nil, m)
		checkUTF16Edited(t, append(slices.Clone(text), text...), m)
		for at := 0; at <= len(text); at += 1 + len(text)/400 {
			for _, insert := range [][]uint16{nil, {'a'}, {'\n'}, {'é'}, {0xd83d}, {0xde00}, {0xd83d, 0xde00}, {0xd83d, 0xde01}} {
				for _, remove := range []int{0, 1, 2, 300} {
					end := min(at+remove, len(text))
					checkUTF16Edited(t, append(append(slices.Clone(text[:at]), insert...), text[end:]...), m)
				}
			}
		}
	}
}

// The caller has changed the old text, so it has equal parts that the map does not have.
func TestUTF16MapOfChangedOldText(t *testing.T) {
	_, m, err := encodeUTF16ToUTF8WithMapChecked([]uint16{0xd83d, 0xde00, 'x'})
	if err != nil {
		t.Fatal(err)
	}
	m.source[0], m.source[1] = 'a', 'b' // the first unit is half a character in the map
	for _, text := range [][]uint16{{'a', 'c', 'x'}, {'c', 'b', 'x'}} {
		if got := spliceUTF16MapBounds(text, m, uint32(len(m.utf8)), uint32(len(m.utf8))); got != nil {
			t.Errorf("%x: the map has the text %q", text, got.utf8)
		}
	}
}

func TestSpliceUTF16MapRejectsOutOfRangeEdit(t *testing.T) {
	oldText := utf16.Encode([]rune("alpha beta"))
	_, oldMap, err := encodeUTF16ToUTF8WithMapChecked(oldText)
	if err != nil {
		t.Fatal(err)
	}
	newText := utf16.Encode([]rune("alpha gamma"))
	wantUTF8, wantMap, err := encodeUTF16ToUTF8WithMapChecked(newText)
	if err != nil {
		t.Fatal(err)
	}
	size := uint32(len(oldMap.utf8))

	// Positive control: a valid in-range edit reuses the map.
	validEdit := []InputEdit{{StartByte: 6, OldEndByte: size, NewEndByte: uint32(len(wantUTF8))}}
	if got := spliceUTF16Map(newText, oldMap, validEdit); got == nil || string(got.utf8) != string(wantUTF8) {
		t.Fatalf("valid edit returned %v, want utf8 %q", got, wantUTF8)
	}

	cases := []struct {
		name  string
		old   *utf16SourceMap
		edits []InputEdit
	}{
		{
			name:  "old end past size",
			old:   oldMap,
			edits: []InputEdit{{StartByte: 0, OldEndByte: size + 1, NewEndByte: 1}},
		},
		{
			name:  "inverted old span",
			old:   oldMap,
			edits: []InputEdit{{StartByte: 5, OldEndByte: 4, NewEndByte: 6}},
		},
		{
			name:  "inverted new span",
			old:   oldMap,
			edits: []InputEdit{{StartByte: 5, OldEndByte: 6, NewEndByte: 4}},
		},
		{
			name:  "size overflow",
			old:   oldMap,
			edits: []InputEdit{{StartByte: 0, OldEndByte: 1, NewEndByte: math.MaxUint32}},
		},
		{
			name:  "layered old map",
			old:   &utf16SourceMap{base: oldMap, source: oldText, utf8: oldMap.utf8},
			edits: validEdit,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := spliceUTF16Map(newText, tc.old, tc.edits); got != nil {
				t.Fatalf("spliceUTF16Map(%s) = %+v, want nil", tc.name, got)
			}
			gotUTF8, gotMap, err := encodeUTF16Edited(newText, &Tree{utf16Map: tc.old, edits: tc.edits})
			if err != nil {
				t.Fatalf("encodeUTF16Edited(%s): %v", tc.name, err)
			}
			if string(gotUTF8) != string(wantUTF8) || string(gotMap.utf8) != string(wantMap.utf8) ||
				!slices.Equal(gotMap.lineStartBytes, wantMap.lineStartBytes) ||
				!slices.Equal(gotMap.lineStartUnits, wantMap.lineStartUnits) {
				t.Fatalf("encodeUTF16Edited(%s) fallback mismatch: got %q, want %q", tc.name, gotUTF8, wantUTF8)
			}
		})
	}
}

// A cursor gives what the single lookups give, whether the ranges go forward or back.
func TestUTF16CursorEqualsLookups(t *testing.T) {
	text := utf16.Encode([]rune(strings.Repeat("a = 1; // é 漢字 😀\nb = 2\n", 40)))
	_, m, err := encodeUTF16ToUTF8WithMapChecked(text)
	if err != nil {
		t.Fatal(err)
	}
	tree := &Tree{sourceEncoding: InputEncodingUTF16, utf16Map: m}
	rng := rand.New(rand.NewSource(1))
	inside := 0
	for round := range 400 {
		if round == 200 { // the second half looks things up in a layered map
			if !tree.EditUTF16(UTF16Edit{36, 37, 39}, slices.Replace(slices.Clone(text), 36, 37, 'é', 'x', '\n')) {
				t.Fatal("no edit")
			}
		}
		m := tree.utf16CurrentMap()
		cursor, start := utf16Cursor{m: m}, uint32(0)
		for range 30 {
			start += uint32(rng.Intn(60)) - uint32(rng.Intn(2)*rng.Intn(80)) // may wrap: far behind the end
			end := start + uint32(rng.Intn(40))
			got, ok := cursor.rangeForByteRange(start, end)
			startUnit, startOK := m.byteToUTF16Unit(start)
			endUnit, endOK := m.byteToUTF16Unit(end)
			if ok != (startOK && endOK && start <= end) {
				t.Fatalf("bytes %d to %d: %t, want %t and %t", start, end, ok, startOK, endOK)
			}
			if !ok {
				start = uint32(rng.Intn(len(m.utf8) + 1))
				continue
			}
			inside++
			startPoint, _ := m.pointForUnit(startUnit)
			endPoint, _ := m.pointForUnit(endUnit)
			if want := (UTF16Range{startUnit, endUnit, startPoint, endPoint}); got != want {
				t.Fatalf("bytes %d to %d: %+v, want %+v", start, end, got, want)
			}
		}
	}
	if inside < 2000 {
		t.Errorf("only %d ranges", inside)
	}
}

// An ASCII text needs no more than its UTF-8 copy and one table of line starts.
func TestUTF16MapOfASCIIText(t *testing.T) {
	text := utf16.Encode([]rune("a = 1\nb = 2\n"))
	_, m, err := encodeUTF16ToUTF8WithMapChecked(text)
	if err != nil {
		t.Fatal(err)
	}
	checkUTF16Map(t, text, m)
	m = checkUTF16Edited(t, text[2:], m)
	if len(m.runs.widths) != 0 || &m.lineStartUnits[0] != &m.lineStartBytes[0] {
		t.Errorf("%d runs, two tables of line starts: %t", len(m.runs.widths), &m.lineStartUnits[0] != &m.lineStartBytes[0])
	}
}
