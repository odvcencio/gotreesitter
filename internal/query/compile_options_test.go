package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// With AllowUnknownNames a query may name node types and fields that the language does not
// have. Such a step matches nothing; the rest of the query works.
func TestAllowUnknownNames(t *testing.T) {
	lang := minimalTestLanguage()
	comma := &synthNode{id: 1, sym: 3, startByte: 0, endByte: 1}
	number := &synthNode{id: 2, sym: 1, named: true, startByte: 1, endByte: 2, field: 1, supertypes: []uint16{9}}
	missing := &synthNode{id: 3, sym: 2, named: true, missing: true, startByte: 2, endByte: 2}
	odd := &synthNode{id: 4, sym: SymNeverMatch, startByte: 2, endByte: 3} // no tree has such a node
	root := &synthNode{sym: 7, named: true, endByte: 3, children: []*synthNode{comma, number, missing, odd}}
	for _, tc := range []struct {
		source string
		kind   ErrorKind // without the option
		want   []int     // the captured nodes
	}{
		{`["none" ","] @x`, ErrorNodeType, []int{1}},
		{`[(none) (number)] @x`, ErrorNodeType, []int{2}},
		{`(none) @x (number) @x`, ErrorNodeType, []int{2}},
		{`(array "none" @x) "," @x`, ErrorNodeType, []int{1}},
		{`(array (none)? (number) @x)`, ErrorNodeType, []int{2}},
		{`(MISSING none) @x (MISSING string) @x`, ErrorNodeType, []int{3}},
		{`(MISSING "none") @x (MISSING) @x`, ErrorNodeType, []int{3}},
		{`(none/number) @x (value/number) @x`, ErrorNodeType, []int{2}},
		{`(value/none) @x`, ErrorNodeType, nil},
		{`(array/number) @x (value) @x`, ErrorStructure, []int{2}},
		{`(value/pair) @x (value) @x`, ErrorStructure, []int{2}},
		{`(array none: (number) @x) (array key: (number) @x)`, ErrorField, []int{2}},
		{`(array none: (_) @x)`, ErrorField, nil},
		{`none: (_) @x`, ErrorField, nil},
		{`(number !none) @x`, ErrorField, []int{2}},
	} {
		if _, err := Compile(lang, tc.source); err == nil || err.Kind != tc.kind {
			t.Errorf("Compile(%s) = %v, want a %s error", tc.source, err, tc.kind)
		}
		q, err := CompileWithOptions(lang, tc.source, CompileOptions{AllowUnknownNames: true})
		if err != nil {
			t.Errorf("%s: %v", tc.source, err)
			continue
		}
		cur := NewGenericCursor[*synthNode, *synthCursor]()
		cur.Exec(q, newSynthCursor(lang, root), false)
		var got []int
		for m, ok := cur.NextMatch(); ok; m, ok = cur.NextMatch() {
			for _, c := range m.Captures {
				got = append(got, c.Node.id)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s captures nodes %v, want %v", tc.source, got, tc.want)
		}
	}
	for _, source := range []string{`(number`, `(number (#eq? @x "a"))`, `[]`} {
		if _, err := CompileWithOptions(lang, source, CompileOptions{AllowUnknownNames: true}); err == nil {
			t.Errorf("%s compiles, want an error", source)
		}
	}
}

// C forgets all but the first branch of an alternation at the start of a branch of another
// one, unless that branch is the last. KeepNestedBranches keeps them.
func TestKeepNestedBranches(t *testing.T) {
	lang := minimalTestLanguage()
	var nodes []*synthNode
	for i, sym := range []uint16{1, 2, 8, 7, 2, 1} { // number string pair array string number
		nodes = append(nodes, &synthNode{id: i + 1, sym: sym, named: true, field: 1, startByte: uint32(i), endByte: uint32(i + 1)})
	}
	root := &synthNode{sym: 6, named: true, endByte: 6, children: nodes}
	matches := func(source string, opts CompileOptions) (rows []string) {
		q, err := CompileWithOptions(lang, source, opts)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		cur := NewGenericCursor[*synthNode, *synthCursor]()
		cur.Exec(q, newSynthCursor(lang, root), false)
		for m, ok := cur.NextMatch(); ok; m, ok = cur.NextMatch() {
			row := ""
			for _, c := range m.Captures {
				row += fmt.Sprint(q.CaptureNameForID(uint32(c.Index)), c.Node.id)
			}
			rows = append(rows, row)
		}
		return rows
	}
	for _, tc := range []struct{ source, c, all string }{
		{`[[(number) (string)] (pair)] @x`, "x1 x3 x6", "x1 x2 x3 x5 x6"},
		{`[([(number) (string)]) (pair)] @x`, "x1 x3 x6", "x1 x2 x3 x5 x6"},
		{`[[(number) @a (string) @b] (pair) @c]`, "a1 c3 a6", "a1 b2 c3 b5 a6"},
		{`[[[(number) (string)] (array)] (pair)] @x`, "x1 x3 x6", "x1 x2 x3 x4 x5 x6"},
		{`[(array) [(number) (string)] (pair)] @x`, "x1 x3 x4 x6", "x1 x2 x3 x4 x5 x6"},
		{`[(pair) [(number) (string)]] @x`, "x1 x2 x3 x5 x6", "x1 x2 x3 x5 x6"},
		{`(document key: [[(number) (string)] (pair)] @x)`, "x1 x3 x6", "x1 x2 x3 x5 x6"},
		{`(document [[(number) (string)]? (pair)] @x)`, "x1 x3 x6", "x1 x2 x3 x5 x6"},
		{`(document [[(number) (string)]+ (pair)] @x)`, "x1 x3 x6", "x1x2 x3 x5x6"},
		{`(document [[(number) (string)]* (pair)] @x)`, "x1 x3 x6", "x1x2 x3 x5x6"},
		{`(document [(pair) [(number) (string)]+] @x)`, "x1 x2 x3 x5x6", "x1x2 x3 x5x6"},
		{`(document [[(number) (string)]+ (pair)]+ @x)`, "x1 x3 x6", "x1x2x3 x5x6"},
		{`(document [[((number) @a . (string) @b) (string) @c] (pair) @d])`, "a1b2 d3", "a1b2 c2 d3 c5"},
	} {
		if got := strings.Join(matches(tc.source, CompileOptions{}), " "); got != tc.c {
			t.Errorf("%s as in C: %s, want %s", tc.source, got, tc.c)
		}
		if got := strings.Join(matches(tc.source, CompileOptions{KeepNestedBranches: true}), " "); got != tc.all {
			t.Errorf("%s: %s, want %s", tc.source, got, tc.all)
		}
	}
}

// C accepts these predicates and applies them to other matches than the query suggests.
func TestRefuseMisplacedPredicates(t *testing.T) {
	lang := minimalTestLanguage()
	compile := func(source string) (*Query, *CompileError) {
		return CompileWithOptions(lang, source, CompileOptions{RefuseMisplacedPredicates: true})
	}
	after := `#eq? must be inside the parentheses of its pattern: ((pattern) (#eq? ...))`
	outside := `#eq? in this branch would also apply to the @x outside it; write one pattern for each branch, or use another capture name`
	for _, tc := range []struct{ source, at, message string }{
		{`(number) @x (#eq? @x "1")`, `(#eq?`, after},
		{`(number) @x ((#eq? @x "1"))`, `((#eq?`, after},
		{`[(number) (string)] @x (#eq? @x "1")`, `(#eq?`, after},
		{`(#is? local) (number) @x (#eq? @x "1")`, `(#eq?`, after},
		{`[((number) @x (#eq? @x "1")) ((string) @x (#eq? @x "2"))]`, `((number)`, outside},
		{`[(number) @x ((string) @x (#eq? @x "2"))]`, `((string)`, outside},
		{`[((number) @x (#eq? @x "1")) (string)] @x`, `((number)`, outside},
		{`(array (number) @x [((string) @y (#eq? @y @x)) (pair)])`, `((string)`, outside},
		{`(array [((string) @y (#eq? @y "1")) (pair)] (number) @y)`, `((string)`, strings.ReplaceAll(outside, "@x", "@y")},
		{`(array [(pair [((string) @x (#eq? @x "1")) (number) @x]) (number)])`, `((string)`, outside},
		{`(array [((string) @y (#is? local) (#eq? @y "1")) (pair)] (number) @y)`, `((string)`, strings.ReplaceAll(outside, "@x", "@y")},
	} {
		q, err := compile(tc.source)
		want := CompileError{ErrorPredicate, uint32(strings.Index(tc.source, tc.at)), tc.message}
		if q != nil || err == nil || *err != want {
			t.Errorf("%s: %v, want %v", tc.source, err, &want)
		}
		if _, err := Compile(lang, tc.source); err != nil {
			t.Errorf("Compile(%s) = %v; C accepts it", tc.source, err)
		}
	}
	for _, source := range []string{
		`((number) @x (#eq? @x "1"))`,
		`(array (number) @x (#eq? @x "1"))`,
		`(#is? local)`,
		`(#is? local) (#is-not? local)`,
		`((#is? local)) (number) @x`,
		`[((number) @x (#eq? @x "1")) (string)]`,
		`[((number) @x (#eq? @x "1")) ((string) @y (#eq? @y "2"))]`,
		`[(array (number) @x (string) @y (#eq? @x @y)) (pair)]`,
		`((array [(number) @x (string) @x]) (#eq? @x "1"))`,
		`(number) @x [((string) @x (#eq? @x "1")) (pair)]`, // @x of another pattern
		`[((number) (#set! kind "a")) ((string) (#set! kind "b"))]`,
		`(array [((number) @x (#eq? @x "1")) (string)]+)`,
	} {
		if _, err := compile(source); err != nil {
			t.Errorf("%s: %v", source, err)
		}
	}
}

// Errors that C does not report say what is wrong.
func TestCompileErrorMessage(t *testing.T) {
	lang := minimalTestLanguage()
	for _, tc := range []struct {
		source string
		want   CompileError
	}{
		{`((number)?)+`, CompileError{ErrorStructure, 11, repeatsNothing}},
		{`((#is? local)) @x`, CompileError{ErrorSyntax, 0, "a predicate cannot be captured or repeated"}},
		{`[(number) (#is? local)]`, CompileError{ErrorSyntax, 10, "a predicate cannot be a branch of an alternation"}},
		{`(nope)`, CompileError{ErrorNodeType, 1, ""}},
		{`(number`, CompileError{ErrorSyntax, 7, ""}},
	} {
		if _, err := Compile(lang, tc.source); err == nil || *err != tc.want {
			t.Errorf("Compile(%s) = %v, want %v", tc.source, err, &tc.want)
		}
	}
	// An unknown name is given in full, also if it is a string with spaces or quotes.
	for source, want := range map[string]string{
		`(nope_1)`:      `query: unknown node type "nope_1"`,
		`("a b")`:       `query: unknown node type "a b"`,
		`("a \"b\" c")`: `query: unknown node type "a \"b\" c"`,
	} {
		if _, err := Compile(lang, source); err == nil || err.Describe(source).Error() != want {
			t.Errorf("%s: got %v, want %s", source, err, want)
		}
	}
	err := &CompileError{ErrorStructure, 11, repeatsNothing}
	if got, want := err.Error(), "query compile error (structure) at byte 11: repetition of a pattern that can match nothing"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}
