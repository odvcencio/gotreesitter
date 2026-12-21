package engine

import (
	"encoding/binary"
	"errors"
	"testing"
	"unicode/utf16"
)

func utf16Units(s string) []uint16 {
	return utf16.Encode([]rune(s))
}

func utf16BytesForTest(t *testing.T, s string, order UTF16ByteOrder) []byte {
	t.Helper()

	var byteOrder binary.ByteOrder
	switch order {
	case UTF16LittleEndian:
		byteOrder = binary.LittleEndian
	case UTF16BigEndian:
		byteOrder = binary.BigEndian
	default:
		t.Fatalf("unsupported test byte order %v", order)
	}

	units := utf16Units(s)
	out := make([]byte, len(units)*2)
	for i, unit := range units {
		byteOrder.PutUint16(out[i*2:], unit)
	}
	return out
}

func assertUTF16UnitsEqual(t *testing.T, got, want []uint16) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("UTF-16 unit length = %d, want %d: got %v want %v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("UTF-16 unit %d = %#04x, want %#04x: got %v want %v", i, got[i], want[i], got, want)
		}
	}
}

type testLexerTokenSource struct {
	lexer *Lexer
}

func (s *testLexerTokenSource) Next() Token {
	return s.lexer.Next(0)
}

func dfaTokenSourceFactoryForTest(t *testing.T, parser *Parser) TokenSourceFactory {
	t.Helper()
	if parser == nil || parser.language == nil {
		t.Fatal("parser language is nil")
	}
	lang := parser.language
	return func(source []byte) (TokenSource, error) {
		return &testLexerTokenSource{lexer: NewLexer(lang.lexStates(), source)}, nil
	}
}

func TestDecodeUTF16BytesLittleAndBigEndian(t *testing.T) {
	want := utf16Units("a😀\nb")
	tests := []struct {
		name  string
		order UTF16ByteOrder
	}{
		{name: "little", order: UTF16LittleEndian},
		{name: "big", order: UTF16BigEndian},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeUTF16Bytes(utf16BytesForTest(t, "a😀\nb", tc.order), tc.order)
			if err != nil {
				t.Fatalf("DecodeUTF16Bytes failed: %v", err)
			}
			assertUTF16UnitsEqual(t, got, want)
		})
	}
}

func TestDecodeUTF16BytesRejectsInvalidInputs(t *testing.T) {
	if _, err := DecodeUTF16Bytes([]byte{0x31}, UTF16LittleEndian); !errors.Is(err, ErrInvalidUTF16ByteLength) {
		t.Fatalf("odd-length DecodeUTF16Bytes error = %v, want ErrInvalidUTF16ByteLength", err)
	}
	if _, err := DecodeUTF16Bytes([]byte{0x31, 0x00}, UTF16ByteOrder(255)); !errors.Is(err, ErrInvalidUTF16ByteOrder) {
		t.Fatalf("invalid-order DecodeUTF16Bytes error = %v, want ErrInvalidUTF16ByteOrder", err)
	}
}

func TestEncodeUTF16ToUTF8WithMapSurrogatePair(t *testing.T) {
	source := utf16Units("a😀\nb")
	utf8Source, sourceMap := encodeUTF16ToUTF8WithMap(source)

	if got, want := string(utf8Source), "a😀\nb"; got != want {
		t.Fatalf("UTF-8 source = %q, want %q", got, want)
	}

	tests := []struct {
		byteOffset uint32
		unitOffset uint32
		point      Point
	}{
		{byteOffset: 0, unitOffset: 0, point: Point{Row: 0, Column: 0}},
		{byteOffset: 1, unitOffset: 1, point: Point{Row: 0, Column: 1}},
		{byteOffset: 5, unitOffset: 3, point: Point{Row: 0, Column: 3}},
		{byteOffset: 6, unitOffset: 4, point: Point{Row: 1, Column: 0}},
		{byteOffset: 7, unitOffset: 5, point: Point{Row: 1, Column: 1}},
	}
	for _, tc := range tests {
		unitOffset, ok := sourceMap.byteToUTF16Unit(tc.byteOffset)
		if !ok {
			t.Fatalf("byteToUTF16Unit(%d) returned !ok", tc.byteOffset)
		}
		if unitOffset != tc.unitOffset {
			t.Fatalf("byteToUTF16Unit(%d) = %d, want %d", tc.byteOffset, unitOffset, tc.unitOffset)
		}
		point, ok := sourceMap.pointForByte(tc.byteOffset)
		if !ok {
			t.Fatalf("pointForByte(%d) returned !ok", tc.byteOffset)
		}
		if point != tc.point {
			t.Fatalf("pointForByte(%d) = %+v, want %+v", tc.byteOffset, point, tc.point)
		}
	}

	utf8PointTests := []struct {
		byteOffset uint32
		point      Point
	}{
		{byteOffset: 0, point: Point{Row: 0, Column: 0}},
		{byteOffset: 1, point: Point{Row: 0, Column: 1}},
		{byteOffset: 5, point: Point{Row: 0, Column: 5}},
		{byteOffset: 6, point: Point{Row: 1, Column: 0}},
		{byteOffset: 7, point: Point{Row: 1, Column: 1}},
	}
	for _, tc := range utf8PointTests {
		point, ok := sourceMap.pointForUTF8Byte(tc.byteOffset)
		if !ok {
			t.Fatalf("pointForUTF8Byte(%d) returned !ok", tc.byteOffset)
		}
		if point != tc.point {
			t.Fatalf("pointForUTF8Byte(%d) = %+v, want %+v", tc.byteOffset, point, tc.point)
		}
	}

	for _, unitOffset := range []uint32{0, 1, 3, 4, 5} {
		byteOffset, ok := sourceMap.utf16UnitToByte(unitOffset)
		if !ok {
			t.Fatalf("utf16UnitToByte(%d) returned !ok", unitOffset)
		}
		roundTrip, ok := sourceMap.byteToUTF16Unit(byteOffset)
		if !ok {
			t.Fatalf("byteToUTF16Unit(%d) returned !ok", byteOffset)
		}
		if roundTrip < unitOffset {
			t.Fatalf("round trip for unit %d went backwards to %d via byte %d", unitOffset, roundTrip, byteOffset)
		}
	}
	if _, ok := sourceMap.utf16UnitToByte(2); ok {
		t.Fatal("utf16UnitToByte(2) returned ok for the middle of a surrogate pair")
	}
	for _, byteOffset := range []uint32{2, 3, 4} {
		if _, ok := sourceMap.byteToUTF16Unit(byteOffset); ok {
			t.Fatalf("byteToUTF16Unit(%d) returned ok for the middle of a UTF-8 rune", byteOffset)
		}
	}
}

func TestEncodeUTF16ToUTF8WithMapUnpairedSurrogates(t *testing.T) {
	source := []uint16{'a', 0xD83D, 'b', 0xDE00, 'c'}
	utf8Source, sourceMap := encodeUTF16ToUTF8WithMap(source)

	if got, want := string(utf8Source), "a�b�c"; got != want {
		t.Fatalf("UTF-8 source = %q, want %q", got, want)
	}
	for unitOffset := uint32(0); unitOffset <= uint32(len(source)); unitOffset++ {
		byteOffset, ok := sourceMap.utf16UnitToByte(unitOffset)
		if !ok {
			t.Fatalf("utf16UnitToByte(%d) returned !ok", unitOffset)
		}
		roundTrip, ok := sourceMap.byteToUTF16Unit(byteOffset)
		if !ok {
			t.Fatalf("byteToUTF16Unit(%d) returned !ok", byteOffset)
		}
		if roundTrip != unitOffset {
			t.Fatalf("round trip for unit %d = %d via byte %d", unitOffset, roundTrip, byteOffset)
		}
	}
}

func TestUTF16PointsAcrossSurrogateNewline(t *testing.T) {
	source := utf16Units("😀\nβ")
	_, sourceMap := encodeUTF16ToUTF8WithMap(source)

	tests := []struct {
		unit  uint32
		point Point
	}{
		{unit: 0, point: Point{Row: 0, Column: 0}},
		{unit: 2, point: Point{Row: 0, Column: 2}},
		{unit: 3, point: Point{Row: 1, Column: 0}},
		{unit: 4, point: Point{Row: 1, Column: 1}},
	}
	for _, tc := range tests {
		point, ok := sourceMap.pointForUnit(tc.unit)
		if !ok {
			t.Fatalf("pointForUnit(%d) returned !ok", tc.unit)
		}
		if point != tc.point {
			t.Fatalf("pointForUnit(%d) = %+v, want %+v", tc.unit, point, tc.point)
		}
	}
}

func TestIncludedRangesForUTF16ConvertsAndNormalizes(t *testing.T) {
	source := utf16Units("a😀\nbc")
	ranges, ok := IncludedRangesForUTF16(source, []UTF16Range{
		{StartCodeUnit: 5, EndCodeUnit: 6},
		{StartCodeUnit: 0, EndCodeUnit: 1},
		{StartCodeUnit: 4, EndCodeUnit: 5},
	})
	if !ok {
		t.Fatal("IncludedRangesForUTF16 returned !ok")
	}
	// Adjacent ranges [6,7) and [7,8) stay separate so the byte-7
	// boundary remains scanner-visible.
	want := []Range{
		{StartByte: 0, EndByte: 1, StartPoint: Point{Row: 0, Column: 0}, EndPoint: Point{Row: 0, Column: 1}},
		{StartByte: 6, EndByte: 7, StartPoint: Point{Row: 1, Column: 0}, EndPoint: Point{Row: 1, Column: 1}},
		{StartByte: 7, EndByte: 8, StartPoint: Point{Row: 1, Column: 1}, EndPoint: Point{Row: 1, Column: 2}},
	}
	if len(ranges) != len(want) {
		t.Fatalf("range len = %d, want %d: got %+v", len(ranges), len(want), ranges)
	}
	for i := range want {
		if ranges[i] != want[i] {
			t.Fatalf("range[%d] = %+v, want %+v", i, ranges[i], want[i])
		}
	}
}

func TestIncludedRangesForUTF16RejectsInvalidBoundaries(t *testing.T) {
	source := utf16Units("a😀b")
	if _, ok := IncludedRangesForUTF16(source, []UTF16Range{{StartCodeUnit: 2, EndCodeUnit: 3}}); ok {
		t.Fatal("IncludedRangesForUTF16 accepted a range starting inside a surrogate pair")
	}
	if _, ok := IncludedRangesForUTF16(source, []UTF16Range{{StartCodeUnit: 3, EndCodeUnit: 1}}); ok {
		t.Fatal("IncludedRangesForUTF16 accepted an inverted range")
	}
	if _, err := IncludedRangesForUTF16Bytes([]byte{0x31}, UTF16LittleEndian, nil); !errors.Is(err, ErrInvalidUTF16ByteLength) {
		t.Fatalf("IncludedRangesForUTF16Bytes odd-length error = %v, want ErrInvalidUTF16ByteLength", err)
	}
	if _, err := IncludedRangesForUTF16Bytes(utf16BytesForTest(t, "a😀b", UTF16LittleEndian), UTF16LittleEndian, []UTF16Range{{StartCodeUnit: 2, EndCodeUnit: 3}}); !errors.Is(err, ErrInvalidUTF16Range) {
		t.Fatalf("IncludedRangesForUTF16Bytes invalid range error = %v, want ErrInvalidUTF16Range", err)
	}
}

func TestParserSetIncludedUTF16Ranges(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	source := utf16Units("1+2\n3+4")
	if ok := parser.SetIncludedUTF16Ranges(source, []UTF16Range{{StartCodeUnit: 0, EndCodeUnit: 3}}); !ok {
		t.Fatal("SetIncludedUTF16Ranges returned false")
	}
	gotRanges := parser.IncludedRanges()
	if len(gotRanges) != 1 {
		t.Fatalf("IncludedRanges len = %d, want 1: %+v", len(gotRanges), gotRanges)
	}
	if got, want := gotRanges[0], (Range{StartByte: 0, EndByte: 3, StartPoint: Point{Row: 0, Column: 0}, EndPoint: Point{Row: 0, Column: 3}}); got != want {
		t.Fatalf("IncludedRanges[0] = %+v, want %+v", got, want)
	}
	tree, err := parser.ParseUTF16(source)
	if err != nil {
		t.Fatalf("ParseUTF16 failed: %v", err)
	}
	if got, want := tree.RootNode().Text(tree.Source()), "1+2"; got != want {
		t.Fatalf("included UTF16 parse text = %q, want %q", got, want)
	}
	if err := parser.SetIncludedUTF16ByteRanges(utf16BytesForTest(t, "1+2", UTF16BigEndian), UTF16BigEndian, []UTF16Range{{StartCodeUnit: 0, EndCodeUnit: 3}}); err != nil {
		t.Fatalf("SetIncludedUTF16ByteRanges failed: %v", err)
	}
	if ok := parser.SetIncludedUTF16Ranges(utf16Units("a😀b"), []UTF16Range{{StartCodeUnit: 2, EndCodeUnit: 3}}); ok {
		t.Fatal("SetIncludedUTF16Ranges accepted an invalid surrogate boundary")
	}
}

func TestQueryUTF16RangeHelpers(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	source := utf16Units("1+2")
	tree, err := parser.ParseUTF16(source)
	if err != nil {
		t.Fatalf("ParseUTF16 failed: %v", err)
	}
	q, err := NewQuery(`(NUMBER) @number`, lang)
	if err != nil {
		t.Fatalf("NewQuery failed: %v", err)
	}

	cursor := q.Exec(tree.RootNode(), lang, tree.Source())
	if ok := cursor.SetUTF16Range(tree, 2, 3); !ok {
		t.Fatal("SetUTF16Range returned false")
	}
	match, ok := cursor.NextMatch()
	if !ok {
		t.Fatal("NextMatch returned !ok")
	}
	if got, want := match.Captures[0].Node.Text(tree.Source()), "2"; got != want {
		t.Fatalf("captured text = %q, want %q", got, want)
	}
	rng, ok := match.Captures[0].UTF16Range(tree)
	if !ok {
		t.Fatal("capture UTF16Range returned !ok")
	}
	if got, want := rng.StartCodeUnit, uint32(2); got != want {
		t.Fatalf("capture UTF16 start = %d, want %d", got, want)
	}
	if got, want := rng.EndCodeUnit, uint32(3); got != want {
		t.Fatalf("capture UTF16 end = %d, want %d", got, want)
	}
	if _, ok := cursor.NextMatch(); ok {
		t.Fatal("SetUTF16Range matched more than the right-hand number")
	}

	if ok := q.Exec(tree.RootNode(), lang, tree.Source()).SetUTF16Range(tree, 3, 2); ok {
		t.Fatal("SetUTF16Range accepted inverted range")
	}
}

func TestHighlighterUTF16(t *testing.T) {
	lang := buildArithmeticLanguage()
	hl, err := NewHighlighter(lang, `(NUMBER) @number`)
	if err != nil {
		t.Fatalf("NewHighlighter failed: %v", err)
	}

	ranges := hl.HighlightUTF16(utf16Units("1+2"))
	if len(ranges) != 2 {
		t.Fatalf("HighlightUTF16 len = %d, want 2: %+v", len(ranges), ranges)
	}
	if got, want := ranges[1].StartCodeUnit, uint32(2); got != want {
		t.Fatalf("right range start = %d, want %d", got, want)
	}
	if got, want := ranges[1].EndCodeUnit, uint32(3); got != want {
		t.Fatalf("right range end = %d, want %d", got, want)
	}

	byteRanges, err := hl.HighlightUTF16Bytes(utf16BytesForTest(t, "1+2", UTF16BigEndian), UTF16BigEndian)
	if err != nil {
		t.Fatalf("HighlightUTF16Bytes failed: %v", err)
	}
	if len(byteRanges) != len(ranges) {
		t.Fatalf("HighlightUTF16Bytes len = %d, want %d", len(byteRanges), len(ranges))
	}
}

func TestHighlighterHighlightTreeUTF16(t *testing.T) {
	lang := buildArithmeticLanguage()
	highlighter, err := NewHighlighter(lang, `(NUMBER) @number`)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := NewParser(lang).ParseUTF16(utf16Units("1+2"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()

	ranges := highlighter.HighlightTreeUTF16(tree)
	if len(ranges) != 2 {
		t.Fatalf("HighlightTreeUTF16 len = %d, want 2: %+v", len(ranges), ranges)
	}
}

func TestHighlighterIncrementalUTF16(t *testing.T) {
	lang := buildArithmeticLanguage()
	hl, err := NewHighlighter(lang, `(NUMBER) @number`)
	if err != nil {
		t.Fatalf("NewHighlighter failed: %v", err)
	}

	oldSource := utf16Units("1+2")
	_, oldTree := hl.HighlightIncrementalUTF16(oldSource, nil)
	newSource := utf16Units("1+3")
	if ok := oldTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}
	ranges, newTree := hl.HighlightIncrementalUTF16(newSource, oldTree)
	if newTree == nil {
		t.Fatal("HighlightIncrementalUTF16 returned nil tree")
	}
	if len(ranges) != 2 {
		t.Fatalf("HighlightIncrementalUTF16 len = %d, want 2: %+v", len(ranges), ranges)
	}
	if got, want := ranges[1].StartCodeUnit, uint32(2); got != want {
		t.Fatalf("incremental right range start = %d, want %d", got, want)
	}
}

func TestTaggerUTF16(t *testing.T) {
	lang := buildArithmeticLanguage()
	tagger, err := NewTagger(lang, `(NUMBER) @name @definition.number`)
	if err != nil {
		t.Fatalf("NewTagger failed: %v", err)
	}

	tags := tagger.TagUTF16(utf16Units("1+2"))
	if len(tags) != 2 {
		t.Fatalf("TagUTF16 len = %d, want 2: %+v", len(tags), tags)
	}
	if got, want := tags[1].Name, "2"; got != want {
		t.Fatalf("right tag name = %q, want %q", got, want)
	}
	if got, want := tags[1].NameRange.StartCodeUnit, uint32(2); got != want {
		t.Fatalf("right tag name start = %d, want %d", got, want)
	}

	byteTags, err := tagger.TagUTF16Bytes(utf16BytesForTest(t, "1+2", UTF16LittleEndian), UTF16LittleEndian)
	if err != nil {
		t.Fatalf("TagUTF16Bytes failed: %v", err)
	}
	if len(byteTags) != len(tags) {
		t.Fatalf("TagUTF16Bytes len = %d, want %d", len(byteTags), len(tags))
	}
}

func TestTaggerIncrementalUTF16(t *testing.T) {
	lang := buildArithmeticLanguage()
	tagger, err := NewTagger(lang, `(NUMBER) @name @definition.number`)
	if err != nil {
		t.Fatalf("NewTagger failed: %v", err)
	}

	oldSource := utf16Units("1+2")
	_, oldTree := tagger.TagIncrementalUTF16(oldSource, nil)
	newSource := utf16Units("1+4")
	if ok := oldTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}
	tags, newTree := tagger.TagIncrementalUTF16(newSource, oldTree)
	if newTree == nil {
		t.Fatal("TagIncrementalUTF16 returned nil tree")
	}
	if len(tags) != 2 {
		t.Fatalf("TagIncrementalUTF16 len = %d, want 2: %+v", len(tags), tags)
	}
	if got, want := tags[1].Name, "4"; got != want {
		t.Fatalf("incremental right tag name = %q, want %q", got, want)
	}
}

func TestParseUTF16ArithmeticPreservesUTF16Metadata(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	source := utf16Units("1+2")

	tree, err := parser.ParseUTF16(source)
	if err != nil {
		t.Fatalf("ParseUTF16 failed: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("ParseUTF16 returned nil root")
	}
	if tree.SourceEncoding() != InputEncodingUTF16 {
		t.Fatalf("SourceEncoding = %s, want utf16", tree.SourceEncoding())
	}
	if got := string(tree.Source()); got != "1+2" {
		t.Fatalf("Source = %q, want %q", got, "1+2")
	}
	assertUTF16UnitsEqual(t, tree.SourceUTF16(), source)

	rng, ok := tree.UTF16RangeForNode(root)
	if !ok {
		t.Fatal("UTF16RangeForNode(root) returned !ok")
	}
	if got, want := rng.StartCodeUnit, uint32(0); got != want {
		t.Fatalf("root UTF16 start = %d, want %d", got, want)
	}
	if got, want := rng.EndCodeUnit, uint32(3); got != want {
		t.Fatalf("root UTF16 end = %d, want %d", got, want)
	}
	if got, want := rng.EndPoint, (Point{Row: 0, Column: 3}); got != want {
		t.Fatalf("root UTF16 end point = %+v, want %+v", got, want)
	}

	num := root.Child(2)
	if num == nil || num.Text(tree.Source()) != "2" {
		t.Fatalf("right child text = %q, want %q", num.Text(tree.Source()), "2")
	}
	numRange, ok := tree.UTF16RangeForNode(num)
	if !ok {
		t.Fatal("UTF16RangeForNode(num) returned !ok")
	}
	if got, want := numRange.StartCodeUnit, uint32(2); got != want {
		t.Fatalf("num UTF16 start = %d, want %d", got, want)
	}
	if got, want := numRange.EndCodeUnit, uint32(3); got != want {
		t.Fatalf("num UTF16 end = %d, want %d", got, want)
	}

	numSource, ok := tree.UTF16SourceForNode(num)
	if !ok {
		t.Fatal("UTF16SourceForNode(num) returned !ok")
	}
	assertUTF16UnitsEqual(t, numSource, utf16Units("2"))
}

func TestParseUTF16Bytes(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	for _, order := range []UTF16ByteOrder{UTF16LittleEndian, UTF16BigEndian} {
		t.Run(order.String(), func(t *testing.T) {
			tree, err := parser.ParseUTF16Bytes(utf16BytesForTest(t, "1+2", order), order)
			if err != nil {
				t.Fatalf("ParseUTF16Bytes failed: %v", err)
			}
			if got, want := tree.SourceEncoding(), InputEncodingUTF16; got != want {
				t.Fatalf("SourceEncoding = %s, want %s", got, want)
			}
			if got, want := string(tree.Source()), "1+2"; got != want {
				t.Fatalf("Source = %q, want %q", got, want)
			}
			assertUTF16UnitsEqual(t, tree.SourceUTF16(), utf16Units("1+2"))
			freshTree, err := parser.ParseUTF16(utf16Units("1+2"))
			if err != nil {
				t.Fatalf("fresh ParseUTF16 failed: %v", err)
			}
			if got, want := tree.RootNode().SExpr(lang), freshTree.RootNode().SExpr(lang); got != want {
				t.Fatalf("ParseUTF16Bytes SExpr = %q, want %q", got, want)
			}
		})
	}
}

func TestParseUTF16WithTokenSourceFactory(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	baseFactory := dfaTokenSourceFactoryForTest(t, parser)
	var factoryInputs []string
	factory := func(source []byte) (TokenSource, error) {
		factoryInputs = append(factoryInputs, string(source))
		return baseFactory(source)
	}

	source := utf16Units("1+2")
	tree, err := parser.ParseUTF16WithTokenSourceFactory(source, factory)
	if err != nil {
		t.Fatalf("ParseUTF16WithTokenSourceFactory failed: %v", err)
	}
	freshTree, err := parser.ParseUTF16(source)
	if err != nil {
		t.Fatalf("fresh ParseUTF16 failed: %v", err)
	}
	if len(factoryInputs) == 0 || factoryInputs[0] != "1+2" {
		t.Fatalf("factory inputs = %v, want first input %q", factoryInputs, "1+2")
	}
	if got, want := tree.RootNode().SExpr(lang), freshTree.RootNode().SExpr(lang); got != want {
		t.Fatalf("ParseUTF16WithTokenSourceFactory SExpr = %q, want %q", got, want)
	}
	assertUTF16UnitsEqual(t, tree.SourceUTF16(), source)
}

func TestParseUTF16BytesWithTokenSourceFactory(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	factory := dfaTokenSourceFactoryForTest(t, parser)

	tree, err := parser.ParseUTF16BytesWithTokenSourceFactory(utf16BytesForTest(t, "1+2", UTF16LittleEndian), UTF16LittleEndian, factory)
	if err != nil {
		t.Fatalf("ParseUTF16BytesWithTokenSourceFactory failed: %v", err)
	}
	if got, want := tree.RootNode().Text(tree.Source()), "1+2"; got != want {
		t.Fatalf("UTF16 byte factory root text = %q, want %q", got, want)
	}
	assertUTF16UnitsEqual(t, tree.SourceUTF16(), utf16Units("1+2"))
}

func TestParseIncrementalUTF16WithEdit(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	oldSource := utf16Units("1+2")
	oldTree, err := parser.ParseUTF16(oldSource)
	if err != nil {
		t.Fatalf("ParseUTF16 old failed: %v", err)
	}

	newSource := utf16Units("1+3")
	if ok := oldTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}

	incrTree, err := parser.ParseIncrementalUTF16(newSource, oldTree)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16 failed: %v", err)
	}
	freshTree, err := parser.ParseUTF16(newSource)
	if err != nil {
		t.Fatalf("fresh ParseUTF16 failed: %v", err)
	}

	if got, want := incrTree.RootNode().SExpr(lang), freshTree.RootNode().SExpr(lang); got != want {
		t.Fatalf("incremental UTF16 SExpr mismatch:\n  got:  %s\n  want: %s", got, want)
	}
	if got, want := incrTree.RootNode().Text(incrTree.Source()), "1+3"; got != want {
		t.Fatalf("incremental UTF16 root text = %q, want %q", got, want)
	}
}

func TestParseIncrementalUTF16NewlineAfterMultibyteText(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	oldSource := utf16Units("1+é😀2")
	oldTree, err := parser.ParseUTF16(oldSource)
	if err != nil {
		t.Fatalf("ParseUTF16 old failed: %v", err)
	}
	defer oldTree.Release()

	newSource := utf16Units("1+é\n😀2")
	if ok := oldTree.EditUTF16(UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 5, NewEndCodeUnit: 6}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}
	incrTree, err := parser.ParseIncrementalUTF16(newSource, oldTree)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16 failed: %v", err)
	}
	defer incrTree.Release()
	freshTree, err := parser.ParseUTF16(newSource)
	if err != nil {
		t.Fatalf("fresh ParseUTF16 failed: %v", err)
	}
	defer freshTree.Release()

	var compareNodes func(got, want *Node)
	compareNodes = func(got, want *Node) {
		t.Helper()
		if got.Type(lang) != want.Type(lang) || got.ChildCount() != want.ChildCount() || got.Range() != want.Range() {
			t.Fatalf("incremental %s %+v differs from fresh %s %+v", got.Type(lang), got.Range(), want.Type(lang), want.Range())
		}
		gotRange, gotOK := incrTree.UTF16RangeForNode(got)
		wantRange, wantOK := freshTree.UTF16RangeForNode(want)
		if !gotOK || !wantOK || gotRange != wantRange {
			t.Fatalf("%s UTF-16 range mismatch: incremental=%+v (%t), fresh=%+v (%t)", got.Type(lang), gotRange, gotOK, wantRange, wantOK)
		}
		for i := 0; i < got.ChildCount(); i++ {
			compareNodes(got.Child(i), want.Child(i))
		}
	}
	gotRoot, wantRoot := incrTree.RootNode(), freshTree.RootNode()
	if got, want := gotRoot.SExpr(lang), wantRoot.SExpr(lang); got != want {
		t.Fatalf("incremental SExpr = %q, want %q", got, want)
	}
	compareNodes(gotRoot, wantRoot)
	if got, want := string(incrTree.Source()), "1+é\n😀2"; got != want {
		t.Fatalf("incremental source = %q, want %q", got, want)
	}
	assertUTF16UnitsEqual(t, incrTree.SourceUTF16(), newSource)
	if got, want := string(freshTree.Source()), string(incrTree.Source()); got != want {
		t.Fatalf("fresh source = %q, incremental source %q", got, want)
	}

	digit := gotRoot.DescendantForByteRange(9, 10)
	if digit == nil || digit.Type(lang) != "NUMBER" || digit.Text(incrTree.Source()) != "2" {
		t.Fatalf("trailing digit = %v, want NUMBER %q", digit, "2")
	}
	wantBytes := Range{StartByte: 9, EndByte: 10, StartPoint: Point{Row: 1, Column: 4}, EndPoint: Point{Row: 1, Column: 5}}
	if digit.Range() != wantBytes {
		t.Fatalf("trailing digit byte range = %+v, want %+v", digit.Range(), wantBytes)
	}
	wantUnits := UTF16Range{StartCodeUnit: 6, EndCodeUnit: 7, StartPoint: Point{Row: 1, Column: 2}, EndPoint: Point{Row: 1, Column: 3}}
	if got, ok := incrTree.UTF16RangeForNode(digit); !ok || got != wantUnits {
		t.Fatalf("trailing digit UTF-16 range = %+v (%t), want %+v", got, ok, wantUnits)
	}
}

func TestInputEditForUTF16MeasuresReplacementSegment(t *testing.T) {
	parser := NewParser(buildArithmeticLanguage())
	oldTree, err := parser.ParseUTF16(utf16Units("1+2"))
	if err != nil {
		t.Fatalf("ParseUTF16 old source failed: %v", err)
	}

	inputEdit, ok := oldTree.InputEditForUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 5,
	}, utf16Units("1+3\n4"))
	if !ok {
		t.Fatal("InputEditForUTF16 returned !ok")
	}
	want := InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  5,
		StartPoint:  Point{Row: 0, Column: 2},
		OldEndPoint: Point{Row: 0, Column: 3},
		NewEndPoint: Point{Row: 1, Column: 1},
	}
	if inputEdit != want {
		t.Fatalf("InputEditForUTF16 = %+v, want %+v", inputEdit, want)
	}

	inputEdit, ok = oldTree.InputEditForUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 4,
	}, utf16Units("1+😀"))
	if !ok {
		t.Fatal("InputEditForUTF16 surrogate replacement returned !ok")
	}
	if got, want := inputEdit.NewEndByte, uint32(6); got != want {
		t.Fatalf("surrogate replacement NewEndByte = %d, want %d", got, want)
	}
	if got, want := inputEdit.NewEndPoint, (Point{Row: 0, Column: 6}); got != want {
		t.Fatalf("surrogate replacement NewEndPoint = %+v, want %+v", got, want)
	}
}

func TestDescendantForUTF16Range(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	source := utf16Units("1+2")
	tree, err := parser.ParseUTF16(source)
	if err != nil {
		t.Fatalf("ParseUTF16 failed: %v", err)
	}

	// UTF-16 code-unit offsets misused as byte offsets over-run the byte span.
	// The byte API mirrors C tree-sitter, which returns the node itself for an
	// unsatisfiable range (never nil) — so this yields the whole root, not a
	// precise descendant. Use DescendantForUTF16Range for UTF-16 coordinates.
	if got := tree.RootNode().DescendantForByteRange(0, uint32(len(source))*2); got != tree.RootNode() {
		t.Fatalf("out-of-range byte range = %v, want the root node (C semantics)", got)
	}

	root := tree.DescendantForUTF16Range(0, uint32(len(source)))
	if root == nil {
		t.Fatal("DescendantForUTF16Range returned nil for full source")
	}
	if got, want := root.Type(lang), "expression"; got != want {
		t.Fatalf("full-source descendant type = %q, want %q", got, want)
	}

	number := tree.NamedDescendantForUTF16Range(2, 3)
	if number == nil {
		t.Fatal("NamedDescendantForUTF16Range returned nil for right-hand number")
	}
	if got, want := number.Type(lang), "NUMBER"; got != want {
		t.Fatalf("named descendant type = %q, want %q", got, want)
	}
	if got, want := number.Text(tree.Source()), "2"; got != want {
		t.Fatalf("named descendant text = %q, want %q", got, want)
	}

	if got := tree.DescendantForUTF16Range(3, 2); got != nil {
		t.Fatalf("DescendantForUTF16Range accepted inverted range: %s", got.Type(lang))
	}
	if got := tree.DescendantForUTF16Range(0, uint32(len(source)+1)); got != nil {
		t.Fatalf("DescendantForUTF16Range accepted out-of-range end: %s", got.Type(lang))
	}

	utf8Tree, err := parser.Parse([]byte("1+2"))
	if err != nil {
		t.Fatalf("Parse UTF8 failed: %v", err)
	}
	if got := utf8Tree.DescendantForUTF16Range(0, 3); got != nil {
		t.Fatalf("DescendantForUTF16Range worked on UTF8 tree: %s", got.Type(lang))
	}
}

func TestEditUTF16RejectsInvalidBoundaries(t *testing.T) {
	parser := NewParser(buildArithmeticLanguage())

	surrogateSource := utf16Units("1+😀")
	surrogateTree, err := parser.ParseUTF16(surrogateSource)
	if err != nil {
		t.Fatalf("ParseUTF16 surrogate source failed: %v", err)
	}
	if ok := surrogateTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  3,
		OldEndCodeUnit: 4,
		NewEndCodeUnit: 4,
	}, surrogateSource); ok {
		t.Fatal("EditUTF16 accepted an old-source offset inside a surrogate pair")
	}

	oldSource := utf16Units("1+2")
	oldTree, err := parser.ParseUTF16(oldSource)
	if err != nil {
		t.Fatalf("ParseUTF16 old source failed: %v", err)
	}
	newSource := utf16Units("1+😀")
	if ok := oldTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, newSource); ok {
		t.Fatal("EditUTF16 accepted a new-source offset inside a surrogate pair")
	}
}

func TestParseIncrementalUTF16BytesWithEdit(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	oldSource := utf16Units("1+2")
	oldTree, err := parser.ParseUTF16(oldSource)
	if err != nil {
		t.Fatalf("ParseUTF16 old failed: %v", err)
	}

	newSource := utf16Units("1+4")
	if ok := oldTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}

	incrTree, err := parser.ParseIncrementalUTF16Bytes(utf16BytesForTest(t, "1+4", UTF16BigEndian), oldTree, UTF16BigEndian)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16Bytes failed: %v", err)
	}
	if got, want := incrTree.RootNode().Text(incrTree.Source()), "1+4"; got != want {
		t.Fatalf("incremental UTF16 byte root text = %q, want %q", got, want)
	}
	assertUTF16UnitsEqual(t, incrTree.SourceUTF16(), newSource)
}

func TestParseIncrementalUTF16WithTokenSourceFactory(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	factory := dfaTokenSourceFactoryForTest(t, parser)

	oldSource := utf16Units("1+2")
	oldTree, err := parser.ParseUTF16WithTokenSourceFactory(oldSource, factory)
	if err != nil {
		t.Fatalf("ParseUTF16WithTokenSourceFactory old failed: %v", err)
	}

	newSource := utf16Units("1+5")
	if ok := oldTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}

	incrTree, err := parser.ParseIncrementalUTF16WithTokenSourceFactory(newSource, oldTree, factory)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16WithTokenSourceFactory failed: %v", err)
	}
	freshTree, err := parser.ParseUTF16WithTokenSourceFactory(newSource, factory)
	if err != nil {
		t.Fatalf("fresh ParseUTF16WithTokenSourceFactory failed: %v", err)
	}
	if got, want := incrTree.RootNode().SExpr(lang), freshTree.RootNode().SExpr(lang); got != want {
		t.Fatalf("incremental UTF16 factory SExpr mismatch:\n  got:  %s\n  want: %s", got, want)
	}
	assertUTF16UnitsEqual(t, incrTree.SourceUTF16(), newSource)
}

func TestParseUTF16WithTokenSourceFactoryRejectsNilFactory(t *testing.T) {
	parser := NewParser(buildArithmeticLanguage())
	if _, err := parser.ParseUTF16WithTokenSourceFactory(utf16Units("1+2"), nil); !errors.Is(err, ErrNoTokenSourceFactory) {
		t.Fatalf("nil UTF16 token source factory error = %v, want ErrNoTokenSourceFactory", err)
	}
}

func TestParseWithTokenSourceRejectsNilTokenSource(t *testing.T) {
	parser := NewParser(buildArithmeticLanguage())
	if _, err := parser.ParseWithTokenSource([]byte("1+2"), nil); !errors.Is(err, ErrNoTokenSource) {
		t.Fatalf("nil token source error = %v, want ErrNoTokenSource", err)
	}
	if _, err := parser.ParseWithTokenSourceFactory([]byte("1+2"), func([]byte) (TokenSource, error) {
		return nil, nil
	}); !errors.Is(err, ErrNoTokenSource) {
		t.Fatalf("nil factory token source error = %v, want ErrNoTokenSource", err)
	}
}

// TestUTF16SuccessiveEditsUseCurrentCoordinates checks that each
// EditUTF16 is interpreted in the coordinates of the document produced
// by the previous edit, while SourceUTF16 keeps referring to the
// original source.
func TestUTF16SuccessiveEditsUseCurrentCoordinates(t *testing.T) {
	parse := func(t *testing.T, src string) (*Parser, *Tree) {
		t.Helper()
		parser := NewParser(buildArithmeticLanguage())
		tree, err := parser.ParseUTF16(utf16Units(src))
		if err != nil || tree == nil {
			t.Fatalf("ParseUTF16(%q): tree=%v err=%v", src, tree, err)
		}
		t.Cleanup(tree.Release)
		return parser, tree
	}
	assertEdits := func(t *testing.T, tree *Tree, want []InputEdit) {
		t.Helper()
		got := tree.Edits()
		if len(got) != len(want) {
			t.Fatalf("Edits() len = %d, want %d: %+v", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("Edits()[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	}

	t.Run("arithmetic successive replacements", func(t *testing.T) {
		parser, tree := parse(t, "1+2")
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 1, NewEndCodeUnit: 2}, utf16Units("11+2")) {
			t.Fatal("first EditUTF16 (insert 1) returned false")
		}
		second := UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 4}
		inputEdit, ok := tree.InputEditForUTF16(second, utf16Units("11+3"))
		if !ok {
			t.Fatal("second InputEditForUTF16 returned !ok against intermediate coordinates")
		}
		wantSecond := InputEdit{StartByte: 3, OldEndByte: 4, NewEndByte: 4,
			StartPoint: Point{Column: 3}, OldEndPoint: Point{Column: 4}, NewEndPoint: Point{Column: 4}}
		if inputEdit != wantSecond {
			t.Fatalf("second InputEditForUTF16 = %+v, want %+v", inputEdit, wantSecond)
		}
		if !tree.EditUTF16(second, utf16Units("11+3")) {
			t.Fatal("second EditUTF16 returned false")
		}
		assertEdits(t, tree, []InputEdit{
			{StartByte: 1, OldEndByte: 1, NewEndByte: 2,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 1}, NewEndPoint: Point{Column: 2}},
			wantSecond,
		})
		assertUTF16UnitsEqual(t, tree.SourceUTF16(), utf16Units("1+2"))

		lang := buildArithmeticLanguage()
		incrTree, err := parser.ParseIncrementalUTF16(utf16Units("11+3"), tree)
		if err != nil {
			t.Fatalf("ParseIncrementalUTF16: %v", err)
		}
		defer incrTree.Release()
		freshTree, err := parser.ParseUTF16(utf16Units("11+3"))
		if err != nil {
			t.Fatalf("fresh ParseUTF16: %v", err)
		}
		defer freshTree.Release()
		if got, want := incrTree.RootNode().SExpr(lang), freshTree.RootNode().SExpr(lang); got != want {
			t.Fatalf("incremental SExpr = %q, want fresh %q", got, want)
		}
		if got := incrTree.RootNode().Text(incrTree.Source()); got != "11+3" {
			t.Fatalf("incremental root text = %q, want %q", got, "11+3")
		}
	})

	t.Run("multibyte first character", func(t *testing.T) {
		_, tree := parse(t, "éab")
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 0, OldEndCodeUnit: 1, NewEndCodeUnit: 1}, utf16Units("xab")) {
			t.Fatal("first EditUTF16 (é -> x) returned false")
		}
		second := UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 2, NewEndCodeUnit: 2}
		inputEdit, ok := tree.InputEditForUTF16(second, utf16Units("xab"))
		if !ok {
			t.Fatal("second InputEditForUTF16 returned !ok")
		}
		if inputEdit.StartByte != 1 || inputEdit.OldEndByte != 2 || inputEdit.NewEndByte != 2 {
			t.Fatalf("second edit byte span = %d-%d->%d, want 1-2->2 (byte start must be 1)", inputEdit.StartByte, inputEdit.OldEndByte, inputEdit.NewEndByte)
		}
		if !tree.EditUTF16(second, utf16Units("xab")) {
			t.Fatal("second EditUTF16 returned false")
		}
		assertEdits(t, tree, []InputEdit{
			{StartByte: 0, OldEndByte: 2, NewEndByte: 1,
				StartPoint: Point{}, OldEndPoint: Point{Column: 2}, NewEndPoint: Point{Column: 1}},
			{StartByte: 1, OldEndByte: 2, NewEndByte: 2,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 2}, NewEndPoint: Point{Column: 2}},
		})
		assertUTF16UnitsEqual(t, tree.SourceUTF16(), utf16Units("éab"))
	})

	t.Run("surrogate pair insertion then edit after it", func(t *testing.T) {
		_, tree := parse(t, "ab")
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 1, NewEndCodeUnit: 3}, utf16Units("a😀b")) {
			t.Fatal("insert surrogate pair returned false")
		}
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 4}, utf16Units("a😀c")) {
			t.Fatal("edit after surrogate pair returned false")
		}
		assertEdits(t, tree, []InputEdit{
			{StartByte: 1, OldEndByte: 1, NewEndByte: 5,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 1}, NewEndPoint: Point{Column: 5}},
			{StartByte: 5, OldEndByte: 6, NewEndByte: 6,
				StartPoint: Point{Column: 5}, OldEndPoint: Point{Column: 6}, NewEndPoint: Point{Column: 6}},
		})
		assertUTF16UnitsEqual(t, tree.SourceUTF16(), utf16Units("ab"))
	})

	t.Run("newline insertion and removal", func(t *testing.T) {
		_, tree := parse(t, "1+2")
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 1, NewEndCodeUnit: 2}, utf16Units("1\n+2")) {
			t.Fatal("insert newline returned false")
		}
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 2, NewEndCodeUnit: 1}, utf16Units("1+2")) {
			t.Fatal("remove newline returned false")
		}
		assertEdits(t, tree, []InputEdit{
			{StartByte: 1, OldEndByte: 1, NewEndByte: 2,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 1}, NewEndPoint: Point{Row: 1}},
			{StartByte: 1, OldEndByte: 2, NewEndByte: 1,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Row: 1}, NewEndPoint: Point{Column: 1}},
		})
	})

	t.Run("independent edits after Copy", func(t *testing.T) {
		_, tree := parse(t, "1+2")
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 1, NewEndCodeUnit: 2}, utf16Units("11+2")) {
			t.Fatal("first EditUTF16 returned false")
		}
		cp := tree.Copy()
		if cp == nil {
			t.Fatal("Copy returned nil")
		}
		defer cp.Release()
		second := UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 4}
		if !tree.EditUTF16(second, utf16Units("11+3")) {
			t.Fatal("original second EditUTF16 returned false")
		}
		if !cp.EditUTF16(second, utf16Units("11+4")) {
			t.Fatal("copy second EditUTF16 returned false")
		}
		if len(tree.Edits()) != 2 || len(cp.Edits()) != 2 {
			t.Fatalf("Edits lens tree=%d copy=%d, want 2 and 2", len(tree.Edits()), len(cp.Edits()))
		}
		if tree.Edits()[1].StartByte != 3 || cp.Edits()[1].StartByte != 3 {
			t.Fatalf("second edit starts tree=%d copy=%d, want 3 and 3", tree.Edits()[1].StartByte, cp.Edits()[1].StartByte)
		}
		assertUTF16UnitsEqual(t, tree.SourceUTF16(), utf16Units("1+2"))
		assertUTF16UnitsEqual(t, cp.SourceUTF16(), utf16Units("1+2"))
	})

	t.Run("rejected split-surrogate edit leaves tree unchanged", func(t *testing.T) {
		_, tree := parse(t, "ab")
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 1, NewEndCodeUnit: 3}, utf16Units("a😀b")) {
			t.Fatal("insert surrogate pair returned false")
		}
		before := append([]InputEdit(nil), tree.Edits()...)
		if tree.EditUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 3, NewEndCodeUnit: 3}, utf16Units("a😀b")) {
			t.Fatal("split-surrogate EditUTF16 returned true")
		}
		if got := tree.Edits(); len(got) != len(before) {
			t.Fatalf("rejected edit changed Edits() len to %d, want %d", len(got), len(before))
		} else {
			for i := range before {
				if got[i] != before[i] {
					t.Errorf("rejected edit changed Edits()[%d] to %+v, want %+v", i, got[i], before[i])
				}
			}
		}
		// The current-coordinate map must be unchanged by the rejection.
		if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 4}, utf16Units("a😀c")) {
			t.Fatal("valid edit after rejection returned false")
		}
		if got := tree.Edits()[1].StartByte; got != 5 {
			t.Fatalf("edit after rejection StartByte = %d, want 5", got)
		}
	})

	t.Run("raw byte edit rejects later UTF-16 conversion", func(t *testing.T) {
		_, tree := parse(t, "1+2")
		tree.Edit(InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 2,
			StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 1}, NewEndPoint: Point{Column: 2}})
		// Unit 2-3 exists in the original map too, so only the stale
		// marking (not a range failure) can reject this conversion.
		if _, ok := tree.InputEditForUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 3, NewEndCodeUnit: 3}, utf16Units("11-2")); ok {
			t.Fatal("InputEditForUTF16 after a raw byte edit returned ok")
		}
		if tree.EditUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 3, NewEndCodeUnit: 3}, utf16Units("11-2")) {
			t.Fatal("EditUTF16 after a raw byte edit returned true")
		}
		if len(tree.Edits()) != 1 {
			t.Fatalf("Edits() len = %d, want 1 raw edit only", len(tree.Edits()))
		}
	})
}

// TestUTF16IncludedRangesPreserveAdjacency checks that contiguous
// UTF-16 ranges stay separate after conversion (byte 4 remains a
// scanner-visible boundary), like the direct byte-range route.
func TestUTF16IncludedRangesPreserveAdjacency(t *testing.T) {
	// "é123456": 7 UTF-16 units, 8 UTF-8 bytes (é is 2 bytes).
	source := utf16Units("é123456")
	ranges := []UTF16Range{
		{StartCodeUnit: 3, EndCodeUnit: 7},
		{StartCodeUnit: 0, EndCodeUnit: 3},
	}
	want := []Range{
		{StartByte: 0, EndByte: 4, StartPoint: Point{Row: 0, Column: 0}, EndPoint: Point{Row: 0, Column: 4}},
		{StartByte: 4, EndByte: 8, StartPoint: Point{Row: 0, Column: 4}, EndPoint: Point{Row: 0, Column: 8}},
	}
	assertRanges := func(label string, got []Range, ok bool) {
		t.Helper()
		if !ok {
			t.Fatalf("%s: conversion returned !ok", label)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: len = %d, want %d adjacent ranges: %+v", label, len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s range[%d] = %+v, want %+v", label, i, got[i], want[i])
			}
		}
	}

	converted, ok := IncludedRangesForUTF16(source, ranges)
	assertRanges("units", converted, ok)

	for _, order := range []UTF16ByteOrder{UTF16LittleEndian, UTF16BigEndian} {
		converted, err := IncludedRangesForUTF16Bytes(utf16BytesForTest(t, "é123456", order), order, ranges)
		if err != nil {
			t.Fatalf("bytes order %v: %v", order, err)
		}
		assertRanges("bytes", converted, true)
	}

	// A strict overlap still merges, and an empty range is dropped.
	overlap, ok := IncludedRangesForUTF16(source, []UTF16Range{
		{StartCodeUnit: 0, EndCodeUnit: 3},
		{StartCodeUnit: 3, EndCodeUnit: 3},
		{StartCodeUnit: 2, EndCodeUnit: 5},
	})
	if !ok {
		t.Fatal("overlapping conversion returned !ok")
	}
	wantOverlap := []Range{
		{StartByte: 0, EndByte: 6, StartPoint: Point{Row: 0, Column: 0}, EndPoint: Point{Row: 0, Column: 6}},
	}
	if len(overlap) != len(wantOverlap) || overlap[0] != wantOverlap[0] {
		t.Fatalf("overlapping conversion = %+v, want %+v", overlap, wantOverlap)
	}
}

// TestUTF16CopyKeepsIndependentCurrentCoordinates checks that a copied
// tree keeps the current-document coordinates it had at copy time: edits
// (including raw byte edits) and Release on either tree must not change
// the other tree's UTF-16 conversions, even when the two trees diverge
// to documents with different byte widths.
func TestUTF16CopyKeepsIndependentCurrentCoordinates(t *testing.T) {
	parser := NewParser(buildArithmeticLanguage())
	tree, err := parser.ParseUTF16(utf16Units("1+2"))
	if err != nil || tree == nil {
		t.Fatalf("ParseUTF16: tree=%v err=%v", tree, err)
	}
	defer tree.Release()
	if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 1, OldEndCodeUnit: 1, NewEndCodeUnit: 2}, utf16Units("11+2")) {
		t.Fatal("first EditUTF16 returned false")
	}
	cp := tree.Copy()
	if cp == nil {
		t.Fatal("Copy returned nil")
	}
	defer cp.Release()

	// Diverge: tree replaces '2' with 'é' (1 unit, 2 bytes) while the copy
	// replaces it with 'xyz' (3 units, 3 bytes). Both edits are expressed
	// in the shared intermediate document "11+2".
	if !tree.EditUTF16(UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 4}, utf16Units("11+é")) {
		t.Fatal("tree second EditUTF16 returned false")
	}
	if !cp.EditUTF16(UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 6}, utf16Units("11+xyz")) {
		t.Fatal("copy second EditUTF16 returned false")
	}
	wantTreeSecond := InputEdit{StartByte: 3, OldEndByte: 4, NewEndByte: 5,
		StartPoint: Point{Column: 3}, OldEndPoint: Point{Column: 4}, NewEndPoint: Point{Column: 5}}
	if got := tree.Edits()[1]; got != wantTreeSecond {
		t.Fatalf("tree second edit = %+v, want %+v", got, wantTreeSecond)
	}
	wantCopySecond := InputEdit{StartByte: 3, OldEndByte: 4, NewEndByte: 6,
		StartPoint: Point{Column: 3}, OldEndPoint: Point{Column: 4}, NewEndPoint: Point{Column: 6}}
	if got := cp.Edits()[1]; got != wantCopySecond {
		t.Fatalf("copy second edit = %+v, want %+v", got, wantCopySecond)
	}

	// Each tree now converts against its own divergent document.
	treeEdit, ok := tree.InputEditForUTF16(UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 4}, utf16Units("11+z"))
	if !ok {
		t.Fatal("tree InputEditForUTF16 against its own document returned !ok")
	}
	wantTreeThird := InputEdit{StartByte: 3, OldEndByte: 5, NewEndByte: 4,
		StartPoint: Point{Column: 3}, OldEndPoint: Point{Column: 5}, NewEndPoint: Point{Column: 4}}
	if treeEdit != wantTreeThird {
		t.Fatalf("tree third edit = %+v, want %+v", treeEdit, wantTreeThird)
	}
	copyEdit, ok := cp.InputEditForUTF16(UTF16Edit{StartCodeUnit: 5, OldEndCodeUnit: 6, NewEndCodeUnit: 6}, utf16Units("11+xyw"))
	if !ok {
		t.Fatal("copy InputEditForUTF16 against its own document returned !ok")
	}
	wantCopyThird := InputEdit{StartByte: 5, OldEndByte: 6, NewEndByte: 6,
		StartPoint: Point{Column: 5}, OldEndPoint: Point{Column: 6}, NewEndPoint: Point{Column: 6}}
	if copyEdit != wantCopyThird {
		t.Fatalf("copy third edit = %+v, want %+v", copyEdit, wantCopyThird)
	}

	// Releasing the copy must not disturb the original's conversions.
	cp.Release()
	if _, ok := tree.InputEditForUTF16(UTF16Edit{StartCodeUnit: 3, OldEndCodeUnit: 4, NewEndCodeUnit: 4}, utf16Units("11+z")); !ok {
		t.Fatal("tree InputEditForUTF16 after copy Release returned !ok")
	}

	// A raw byte edit on a copy marks only the copy stale.
	staleTree, err := parser.ParseUTF16(utf16Units("1+2"))
	if err != nil || staleTree == nil {
		t.Fatalf("ParseUTF16: tree=%v err=%v", staleTree, err)
	}
	defer staleTree.Release()
	staleCopy := staleTree.Copy()
	if staleCopy == nil {
		t.Fatal("Copy returned nil")
	}
	defer staleCopy.Release()
	staleCopy.Edit(InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 2,
		StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 1}, NewEndPoint: Point{Column: 2}})
	if _, ok := staleCopy.InputEditForUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 3, NewEndCodeUnit: 3}, utf16Units("11-2")); ok {
		t.Fatal("copy InputEditForUTF16 after its raw byte edit returned ok")
	}
	if _, ok := staleTree.InputEditForUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 3, NewEndCodeUnit: 3}, utf16Units("1-2")); !ok {
		t.Fatal("original InputEditForUTF16 was rejected by copy's raw byte edit")
	}
	// Releasing the original must not disturb the copy either.
	staleTree.Release()
	if _, ok := staleCopy.InputEditForUTF16(UTF16Edit{StartCodeUnit: 2, OldEndCodeUnit: 3, NewEndCodeUnit: 3}, utf16Units("11-2")); ok {
		t.Fatal("copy InputEditForUTF16 after original Release returned ok, want stale")
	}
}
