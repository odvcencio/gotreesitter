package query

import (
	"math"
	"sync"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// minimalTestLanguage builds a small valid Language with symbols, fields,
// supertypes, and minimal parse tables for unit-testing compiler edge cases,
// quantifier algebra, error offsets, and cursor controls without external
// grammar blobs.
func minimalTestLanguage() *Language {
	// Symbols:
	// 0: end (hidden)
	// 1: number (visible, named)
	// 2: string (visible, named)
	// 3: "," (visible, anon)
	// 4: "(" (visible, anon)
	// 5: ")" (visible, anon)
	// 6: document (visible, named)
	// 7: array (visible, named)
	// 8: pair (visible, named)
	// 9: value (hidden, named, supertype -> subtypes {1, 2, 7})
	return &Language{
		ABIVersion:  15,
		SymbolCount: 10,
		TokenCount:  6,
		StateCount:  0, // no parse tables -> analysis marks children fallible
		FieldCount:  2,
		SymbolNames: []string{
			"end", "number", "string", ",", "(", ")", "document", "array", "pair", "value",
		},
		SymbolMetadata: []SymbolMetadata{
			{Visible: false, Named: false},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: false},
			{Visible: true, Named: false},
			{Visible: true, Named: false},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: false, Named: true, Supertype: true},
		},
		FieldNames: []string{"", "key", "val"},
		SupertypeMapSlices: [][2]uint16{
			9: {0, 3},
		},
		SupertypeMapEntries: []uint16{1, 2, 7},
	}
}

func TestCompileErrorsAndOffsets(t *testing.T) {
	lang := minimalTestLanguage()

	cases := []struct {
		name       string
		source     string
		wantKind   ErrorKind
		wantOffset uint32
	}{
		{name: "bad_node_type", source: "(nope)", wantKind: ErrorNodeType, wantOffset: 1},
		{name: "bad_anon_node", source: `"nope"`, wantKind: ErrorNodeType, wantOffset: 1},
		{name: "bad_field", source: "(pair badfield: (number))", wantKind: ErrorField, wantOffset: 6},
		{name: "bad_negated_field", source: "(pair !badfield)", wantKind: ErrorField, wantOffset: 7},
		{name: "bad_predicate_capture", source: `((number) @n (#eq? @missing "1"))`, wantKind: ErrorCapture, wantOffset: 20},
		{name: "unterminated_string", source: `"abc`, wantKind: ErrorSyntax, wantOffset: 0},
		{name: "newline_in_string", source: "\"a\nb\"", wantKind: ErrorSyntax, wantOffset: 0},
		{name: "empty_alternation", source: "[]", wantKind: ErrorSyntax, wantOffset: 1},
		{name: "trailing_anchor_in_group", source: "((number) .)", wantKind: ErrorSyntax, wantOffset: 10},
		{name: "dangling_anchor_in_node", source: "(array .)", wantKind: ErrorSyntax, wantOffset: 8},
		{name: "non_supertype_slash", source: "(array/number)", wantKind: ErrorStructure, wantOffset: 0},
		{name: "invalid_subtype_slash", source: "(value/pair)", wantKind: ErrorStructure, wantOffset: 0},
		{name: "invalid_subtype_child", source: "(value (pair))", wantKind: ErrorStructure, wantOffset: 7},
		{name: "bad_predicate_op", source: `((number) @n (#eq @n "1"))`, wantKind: ErrorSyntax, wantOffset: 17},
		{name: "missing_field_colon", source: "(pair key (number))", wantKind: ErrorSyntax, wantOffset: 6},
		{name: "missing_missing_arg", source: "(MISSING !)", wantKind: ErrorSyntax, wantOffset: 9},
		{name: "missing_bad_named", source: "(MISSING bogus)", wantKind: ErrorNodeType, wantOffset: 9},
		{name: "missing_bad_anon", source: `(MISSING "bogus")`, wantKind: ErrorNodeType, wantOffset: 10},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := Compile(lang, tc.source)
			if err == nil {
				t.Fatalf("Compile(%q) unexpectedly succeeded with %d patterns", tc.source, q.PatternCount())
			}
			if err.Kind != tc.wantKind || err.Offset != tc.wantOffset {
				t.Fatalf("Compile(%q) = (%s, %d), want (%s, %d)", tc.source, err.Kind, err.Offset, tc.wantKind, tc.wantOffset)
			}
		})
	}

	// Incompatible ABI version
	badLang := &Language{ABIVersion: 99}
	if _, err := Compile(badLang, "(number)"); err == nil || err.Kind != ErrorLanguage {
		t.Fatalf("bad ABI = %v, want ErrorLanguage", err)
	}

	// Empty query and comment-only query compile cleanly with 0 patterns.
	for _, src := range []string{"", "   \n; just a comment\n\t"} {
		q, err := Compile(lang, src)
		if err != nil {
			t.Fatalf("Compile(%q) failed: %v", src, err)
		}
		if q.PatternCount() != 0 {
			t.Fatalf("Compile(%q) pattern count = %d, want 0", src, q.PatternCount())
		}
	}

	// AllowImpossiblePatterns accepts supertype mismatch under option.
	q, err := CompileWithOptions(lang, "(value (pair))", CompileOptions{AllowImpossiblePatterns: true})
	if err != nil || q == nil {
		t.Fatalf("AllowImpossiblePatterns failed: %v", err)
	}
}

func TestQuantifierAlgebraAndCaptureQuantifiers(t *testing.T) {
	// Exhaustive sanity checks on mul, join, add identities.
	all := []rawQuantifier{
		rawQuantifierZero,
		rawQuantifierZeroOrOne,
		rawQuantifierZeroOrMore,
		rawQuantifierOne,
		rawQuantifierOneOrMore,
	}
	for _, q := range all {
		if quantifierMul(rawQuantifierZero, q) != rawQuantifierZero {
			t.Fatalf("0 * %v != 0", q)
		}
		if quantifierMul(rawQuantifierOne, q) != q {
			t.Fatalf("1 * %v != %v", q, q)
		}
		if quantifierAdd(rawQuantifierZero, q) != q {
			t.Fatalf("0 + %v != %v", q, q)
		}
		if quantifierJoin(q, q) != q {
			t.Fatalf("join(%v, %v) != %v", q, q, q)
		}
	}

	lang := minimalTestLanguage()
	q, err := Compile(lang, `
(array
  (number) @one
  (string)? @opt
  (number)* @star
  (string)+ @plus
  [(number) @alt (string) @alt]
  [(number) @half (string)])
`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Quantifier{
		"one":  QuantifierOne,
		"opt":  QuantifierZeroOrOne,
		"star": QuantifierZeroOrMore,
		"plus": QuantifierOneOrMore,
		"alt":  QuantifierOne,
		"half": QuantifierZeroOrOne,
	}
	for i := uint32(0); i < q.CaptureCount(); i++ {
		name := q.CaptureNameForID(i)
		got := q.CaptureQuantifierForID(0, i)
		if got != want[name] {
			t.Errorf("capture @%s quantifier = %s, want %s", name, got, want[name])
		}
	}
}

func TestDisableCaptureDisablePatternAndMetadata(t *testing.T) {
	lang := minimalTestLanguage()
	src := `(number) @a @b @c
(string) @s
((number) @x (string) @y)`
	q, err := Compile(lang, src)
	if err != nil {
		t.Fatal(err)
	}
	if q.PatternCount() != 3 {
		t.Fatalf("PatternCount = %d, want 3", q.PatternCount())
	}
	if !q.IsPatternRooted(0) || !q.IsPatternRooted(1) || q.IsPatternRooted(2) {
		t.Fatalf("rooted flags = (%v, %v, %v), want (true, true, false)",
			q.IsPatternRooted(0), q.IsPatternRooted(1), q.IsPatternRooted(2))
	}
	if q.PatternStartByte(0) != 0 || q.PatternEndByte(0) <= q.PatternStartByte(0) {
		t.Fatalf("pattern 0 byte range = %d-%d", q.PatternStartByte(0), q.PatternEndByte(0))
	}
	q.DisableCapture("b")
	for _, id := range q.steps[0].captureIDs {
		if id != NoStep && q.CaptureNameForID(uint32(id)) == "b" {
			t.Fatal("DisableCapture did not remove @b")
		}
	}
	q.DisablePattern(1)
	for _, entry := range q.patternMap {
		if entry.patternIndex == 1 {
			t.Fatal("DisablePattern did not remove pattern 1 from patternMap")
		}
	}
}

func TestCursorRangesAndLimitsValidation(t *testing.T) {
	cur := NewCursor()
	if cur.SetByteRange(10, 5) {
		t.Fatal("SetByteRange(10, 5) should fail")
	}
	if !cur.SetByteRange(5, 0) || cur.includedRange.endByte != math.MaxUint32 {
		t.Fatal("SetByteRange(5, 0) should set endByte=MaxUint32")
	}
	if !cur.SetByteRangeExact(0, 0) || cur.includedRange.startByte != 0 || cur.includedRange.endByte != 0 {
		t.Fatal("SetByteRangeExact(0, 0) should preserve exact empty range [0,0)")
	}
	if cur.SetByteRangeExact(5, 4) {
		t.Fatal("SetByteRangeExact(5, 4) should fail")
	}
	cur.SetWorkBudget(42)
	if cur.workBudget != 42 {
		t.Fatalf("workBudget = %d, want 42", cur.workBudget)
	}
	if cur.SetPointRange(Point{2, 0}, Point{1, 5}) {
		t.Fatal("SetPointRange(2:0, 1:5) should fail")
	}
	if !cur.SetPointRange(Point{1, 0}, Point{0, 0}) || cur.includedRange.endPoint != pointMax {
		t.Fatal("SetPointRange(1:0, 0:0) should set endPoint=pointMax")
	}
	if cur.SetContainingByteRange(8, 3) {
		t.Fatal("SetContainingByteRange(8, 3) should fail")
	}
	if cur.SetContainingPointRange(Point{3, 0}, Point{2, 0}) {
		t.Fatal("SetContainingPointRange(3:0, 2:0) should fail")
	}
	cur.SetMatchLimit(7)
	if cur.MatchLimit() != 7 {
		t.Fatalf("MatchLimit = %d, want 7", cur.MatchLimit())
	}
	cur.SetMaxStartDepth(2)
	if cur.maxStartDepth != 2 {
		t.Fatalf("maxStartDepth = %d, want 2", cur.maxStartDepth)
	}
	// Null Exec returns false cleanly.
	cur.Exec(nil, ccore.NodeReader{}, ccore.Node{})
	if _, ok := cur.NextMatch(); ok {
		t.Fatal("NextMatch on nil query should return false")
	}
	if _, _, ok := cur.NextCapture(); ok {
		t.Fatal("NextCapture on nil query should return false")
	}
}

func TestConcurrentCompileAndQueryMetadataRace(t *testing.T) {
	lang := minimalTestLanguage()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				q, err := Compile(lang, `
(array (number)+ @n (string)? @s)
(pair !key val: (value/number) @v (#eq? @v "1"))
(MISSING ")") @m
(ERROR) @e
`)
				if err != nil {
					t.Errorf("Compile failed: %v", err)
					return
				}
				_ = q.StepRecords()
				_ = q.AnalysisRecords()
				_ = q.IsPatternGuaranteedAtStep(0)
			}
		}()
	}
	wg.Wait()
}

func TestQuantifiedSiblingBeforeAnchorCompilation(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, `((array (number)+ @member . (number)))`)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if got := q.PatternCount(); got != 1 {
		t.Fatalf("PatternCount = %d, want 1", got)
	}
	if got := q.CaptureQuantifierForID(0, 0); got != QuantifierOneOrMore {
		t.Fatalf("capture @member quantifier = %s, want +", got)
	}
	hasRepeat := false
	hasImmediate := false
	for _, s := range q.steps {
		if s.alternativeIndex != NoStep {
			hasRepeat = true
		}
		if s.isImmediate {
			hasImmediate = true
		}
	}
	if !hasRepeat || !hasImmediate {
		t.Fatalf("expected repeat and immediate-anchor steps, got hasRepeat=%v hasImmediate=%v steps=%+v", hasRepeat, hasImmediate, q.StepRecords())
	}
}
