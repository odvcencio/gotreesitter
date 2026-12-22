package engine

import (
	"math/rand"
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
		}
	}
	if edits < 3000 {
		t.Errorf("only %d edits", edits)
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
	if len(m.wide) != 0 || &m.lineStartUnits[0] != &m.lineStartBytes[0] {
		t.Errorf("%d runs of wide characters, two tables of line starts: %t", len(m.wide), &m.lineStartUnits[0] != &m.lineStartBytes[0])
	}
}
