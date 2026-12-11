package query_test

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// CLI matrix recorded with tree-sitter CLI v0.27.1
// (/opt/tree-sitter-cli/0.27.1/bin/tree-sitter in the parity container):
//
//	tree-sitter query --grammar-path <tree-sitter-json@254c42a6476413b776221e03982ac8ae159eeb72> <query.scm> <input.json>
//
// One .scm per predicate capturing every number with `(number)* @n` and the
// array with @a; a cell records whether @a appears. Inputs, in order:
// [], [1], [2], [1, 2], [2, 1]. Raw CLI result: #eq?/#match?/#any-of? are
// [T T F T T], #not-eq?/#not-match?/#not-any-of? are [T F T T T], and every
// #any-* string predicate is [T T T T T]. The capture-to-capture forms use
// [[1],[1]], [[1],[2]], [[],[1]], [[1],[]], [[],[]], [[1,2],[1,2]],
// [[1,2],[2,1]], [[1,2],[1,3]], [[1,2,3],[1,2]], [[1],[1,1]] (see cliCapCases).
//
// Every route matches this raw CLI matrix in every cell: the internal/query
// route (NextMatchWithText) and the public Execute/Exec routes. The CLI's
// Rust binding (lib/binding_rust/lib.rs, satisfies_text_predicates, lines
// 3531-3595 at v0.27.1) lets an #any-* string predicate fall through to
// true when no node satisfies it, including for zero nodes, and lets every
// text predicate pass vacuously on zero bound nodes; capture-to-capture
// forms pass only when both node lists end together. The public routes
// (legacy foldQuantifiedPredicate in internal/engine/query_predicates.go
// and the ccore owner path in internal/engine/ccore_bind.go) implement
// the same semantics.
type cliPredicateCase struct {
	name  string
	query string
	// want is the raw CLI matrix result, expected on every route
	// (internal NextMatchWithText and public Execute/Exec).
	want [5]bool
}

var cliPredicateCases = []cliPredicateCase{
	{"eq", `((array (number)* @n) (#eq? @n "1")) @a`, [5]bool{true, true, false, true, true}},
	{"not-eq", `((array (number)* @n) (#not-eq? @n "1")) @a`, [5]bool{true, false, true, true, true}},
	{"any-eq", `((array (number)* @n) (#any-eq? @n "1")) @a`, [5]bool{true, true, true, true, true}},
	{"any-not-eq", `((array (number)* @n) (#any-not-eq? @n "1")) @a`, [5]bool{true, true, true, true, true}},
	{"match", `((array (number)* @n) (#match? @n "^1$")) @a`, [5]bool{true, true, false, true, true}},
	{"not-match", `((array (number)* @n) (#not-match? @n "^1$")) @a`, [5]bool{true, false, true, true, true}},
	{"any-match", `((array (number)* @n) (#any-match? @n "^1$")) @a`, [5]bool{true, true, true, true, true}},
	{"any-not-match", `((array (number)* @n) (#any-not-match? @n "^1$")) @a`, [5]bool{true, true, true, true, true}},
	{"any-of", `((array (number)* @n) (#any-of? @n "1" "3")) @a`, [5]bool{true, true, false, true, true}},
	{"not-any-of", `((array (number)* @n) (#not-any-of? @n "1" "3")) @a`, [5]bool{true, false, true, true, true}},
}

var cliPredicateInputs = []string{`[]`, `[1]`, `[2]`, `[1, 2]`, `[2, 1]`}

type cliCapCase struct {
	name  string
	query string
	want  [10]bool
}

// Capture-to-capture CLI raw matrix (see header): #eq? is
// [T F F F T T T T T T], #not-eq? is [F T F F T T T T T F], and both
// #any-eq?/#any-not-eq? in capture form are [T T F F T T T T T T]. Every
// route matches that raw matrix exactly, including [[],[]].
var cliCapCases = []cliCapCase{
	{"eq-cap", `((array (array (number)* @n) (array (number)* @m)) (#eq? @n @m)) @a`,
		[10]bool{true, false, false, false, true, true, true, true, true, true}},
	{"not-eq-cap", `((array (array (number)* @n) (array (number)* @m)) (#not-eq? @n @m)) @a`,
		[10]bool{false, true, false, false, true, true, true, true, true, false}},
	{"any-eq-cap", `((array (array (number)* @n) (array (number)* @m)) (#any-eq? @n @m)) @a`,
		[10]bool{true, true, false, false, true, true, true, true, true, true}},
	{"any-not-eq-cap", `((array (array (number)* @n) (array (number)* @m)) (#any-not-eq? @n @m)) @a`,
		[10]bool{true, true, false, false, true, true, true, true, true, true}},
}

var cliCapInputs = []string{
	`[[1],[1]]`, `[[1],[2]]`, `[[],[1]]`, `[[1],[]]`, `[[],[]]`,
	`[[1, 2],[1, 2]]`, `[[1, 2],[2, 1]]`, `[[1, 2],[1, 3]]`, `[[1, 2, 3],[1, 2]]`, `[[1],[1, 1]]`,
}

func cliPublicHasA(lang *gotreesitter.Language, q *gotreesitter.Query, input string) (readerGot, cursorGot bool) {
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse([]byte(input))
	if err != nil {
		return false, false
	}
	defer tree.Release()
	for _, m := range q.Execute(tree) {
		for _, c := range m.Captures {
			if c.Name == "a" {
				readerGot = true
			}
		}
	}
	cursor := q.Exec(tree.RootNode(), lang, []byte(input))
	for {
		m, ok := cursor.NextMatch()
		if !ok {
			break
		}
		for _, c := range m.Captures {
			if c.Name == "a" {
				cursorGot = true
			}
		}
	}
	return readerGot, cursorGot
}

func TestQueryPredicateCLIMatrix_SingleCapture(t *testing.T) {
	lang := grammars.JsonLanguage()
	for _, tc := range cliPredicateCases {
		q, err := gotreesitter.NewQuery(tc.query, lang)
		if err != nil {
			t.Fatalf("%s: compile query: %v", tc.name, err)
		}
		for i, input := range cliPredicateInputs {
			readerGot, cursorGot := cliPublicHasA(lang, q, input)
			if readerGot != tc.want[i] {
				t.Errorf("%s input=%s reader(Execute): @a present=%v, want %v", tc.name, input, readerGot, tc.want[i])
			}
			if cursorGot != tc.want[i] {
				t.Errorf("%s input=%s cursor(Exec): @a present=%v, want %v", tc.name, input, cursorGot, tc.want[i])
			}
		}
	}
}

func TestQueryPredicateCLIMatrix_CaptureToCapture(t *testing.T) {
	lang := grammars.JsonLanguage()
	for _, tc := range cliCapCases {
		q, err := gotreesitter.NewQuery(tc.query, lang)
		if err != nil {
			t.Fatalf("%s: compile query: %v", tc.name, err)
		}
		for i, input := range cliCapInputs {
			readerGot, cursorGot := cliPublicHasA(lang, q, input)
			if readerGot != tc.want[i] {
				t.Errorf("%s input=%s reader(Execute): @a present=%v, want %v", tc.name, input, readerGot, tc.want[i])
			}
			if cursorGot != tc.want[i] {
				t.Errorf("%s input=%s cursor(Exec): @a present=%v, want %v", tc.name, input, cursorGot, tc.want[i])
			}
		}
	}
}

// cliInternalHasA runs one query on the internal/query route
// (Cursor.NextMatchWithText, which evaluates predicates.go) over a ccore
// JSON tree. It fails the test on compile/parse errors via the caller's t.
func cliInternalHasA(t *testing.T, b *queryLangBundle, qsrc, input string) bool {
	t.Helper()
	q, err := query.Compile(b.qLang, qsrc)
	if err != nil {
		t.Fatalf("internal compile %q: %v", qsrc, err)
	}
	src := []byte(input)
	tree, reader, perr := parseCcoreTree(b, src)
	if perr != nil {
		t.Fatalf("internal parse %s: %v", input, perr)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())
	cur := query.NewCursor()
	cur.Exec(q, reader, root)
	got := false
	for {
		m, ok := cur.NextMatchWithText(src)
		if !ok {
			break
		}
		for _, c := range m.Captures {
			if q.CaptureNameForID(uint32(c.Index)) == "a" {
				got = true
			}
		}
	}
	return got
}

func TestQueryPredicateCLIMatrix_InternalRoute_SingleCapture(t *testing.T) {
	b, err := loadQueryLangBundle("json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cliPredicateCases {
		for i, input := range cliPredicateInputs {
			got := cliInternalHasA(t, b, tc.query, input)
			if got != tc.want[i] {
				t.Errorf("%s input=%s internal(NextMatchWithText): @a present=%v, want %v", tc.name, input, got, tc.want[i])
			}
		}
	}
}

func TestQueryPredicateCLIMatrix_InternalRoute_CaptureToCapture(t *testing.T) {
	b, err := loadQueryLangBundle("json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cliCapCases {
		for i, input := range cliCapInputs {
			got := cliInternalHasA(t, b, tc.query, input)
			if got != tc.want[i] {
				t.Errorf("%s input=%s internal(NextMatchWithText): @a present=%v, want %v", tc.name, input, got, tc.want[i])
			}
		}
	}
}
