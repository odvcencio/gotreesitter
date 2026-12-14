package query_test

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// TestQueryCursorNextCaptureAllocsDoNotGrowWithCaptures checks that the public
// NextCapture path allocates nothing per capture. Both queries visit the same
// nodes of one 4000-number array; one returns 4000 captures, the other 1
// (#eq? keeps only "0"), so any difference in heap allocations comes from
// returning captures. It runs on the direct core cursor and, through
// RootNodeWithOffset, on the *Node root cursor. The collector is stopped
// during the measurement, after forcing one collection, so a collection
// cannot empty and refill pools mid-measurement; the minimum of 3
// measurements per query is compared, with the same zero tolerance.
func TestQueryCursorNextCaptureAllocsDoNotGrowWithCaptures(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	runtime.GC()
	bundle, err := loadQueryLangBundle("json")
	if err != nil {
		t.Fatal(err)
	}
	src := makeLargeJSONArraySource(4000)
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	ran := 0
	for _, offset := range []bool{false, true} {
		root, execSrc := tree.RootNode(), src
		if offset {
			root = tree.RootNodeWithOffset(1, gotreesitter.Point{Column: 1})
			execSrc = append([]byte(" "), src...)
		}
		var counts [2]uint64
		for i, tc := range []struct {
			query string
			want  int
		}{
			{`((array (number) @x) (#eq? @x "0"))`, 1},
			{`((array (number) @x) (#not-eq? @x "x"))`, 4000},
		} {
			ran++
			q, err := gotreesitter.NewQuery(tc.query, bundle.goLang)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for trial := 0; trial < 3; trial++ {
				n := totalMallocs(5, func() {
					c := q.Exec(root, bundle.goLang, execSrc)
					got = 0
					for {
						if _, ok := c.NextCapture(); !ok {
							break
						}
						got++
					}
				})
				if trial == 0 || n < counts[i] {
					counts[i] = n
				}
			}
			if got != tc.want {
				t.Fatalf("offset=%v %s: %d captures, want %d", offset, tc.query, got, tc.want)
			}
		}
		t.Logf("offset=%v: min of 3 measurements, mallocs in 5 runs: 1 capture=%d, 4000 captures=%d", offset, counts[0], counts[1])
		if counts[1] > counts[0] {
			t.Errorf("offset=%v: 4000 captures made %d mallocs in 5 runs, 1 capture made %d; NextCapture allocates per capture", offset, counts[1], counts[0])
		}
	}
	if ran == 0 {
		t.Fatal("ran no cases")
	}
}

// TestQueryCursorNextCaptureDirectiveCostIsLinear checks that draining
// NextCapture for a tags-style query with #strip! and #select-adjacent!
// directives costs mallocs that grow linearly with the number of doc
// comments, not quadratically. It measures the full query and a strip-only
// variant (the same pattern without #select-adjacent!). With // line
// comments the full query keeps only the function captures: a line comment
// ends before the newline, so no @doc touches another comment or the
// function, and #select-adjacent! drops them all. The strip-only variant
// keeps every @doc, stripped, in one large match, so a wrong keep, drop or
// missing strip on @doc shows up in the text comparisons below as well as
// in the counts. For each variant and size the full NextCapture stream is
// compared with the captures of NextMatch for the same query as sorted
// lists of name:text, using QueryCapture.Text, which honours #strip!. On
// this pattern the two streams agree as sorted lists (NextCapture does not
// repeat a node here), so no set comparison is needed. Both streams are
// also compared with the exact expected list for the variant, so the
// allocation check cannot pass by both paths dropping or keeping wrongly.
// The collector is stopped during the measurements, after forcing one
// collection, and the minimum of 3 measurements per query and size is used.
func TestQueryCursorNextCaptureDirectiveCostIsLinear(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	runtime.GC()
	bundle, err := loadQueryLangBundle("go")
	if err != nil {
		t.Fatal(err)
	}
	const directiveQuery = `((comment)* @doc . (function_declaration name: (identifier) @name) @definition.function (#strip! @doc "^//\\s*") (#select-adjacent! @doc @definition.function))`
	const stripOnlyQuery = `((comment)* @doc . (function_declaration name: (identifier) @name) @definition.function (#strip! @doc "^//\\s*"))`
	variants := []struct {
		name      string
		query     string
		stripOnly bool
	}{
		{name: "strip+select-adjacent", query: directiveQuery},
		{name: "strip-only", query: stripOnlyQuery, stripOnly: true},
	}
	allocs := map[string]map[int]uint64{}
	capturesAt1000 := map[string]int{}
	wantCapturesAt1000 := map[string]int{}
	for _, variant := range variants {
		allocs[variant.name] = map[int]uint64{}
		for _, n := range []int{500, 1000} {
			var sb strings.Builder
			sb.WriteString("package p\n\n")
			for i := 0; i < n; i++ {
				fmt.Fprintf(&sb, "// c%d\n", i)
			}
			sb.WriteString("func F() {}\n")
			src := []byte(sb.String())
			tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			q, err := gotreesitter.NewQuery(variant.query, bundle.goLang)
			if err != nil {
				tree.Release()
				t.Fatal(err)
			}
			wantTexts := nextMatchCaptureTexts(q, tree.RootNode(), bundle.goLang, src)
			gotTexts := nextCaptureTexts(q, tree.RootNode(), bundle.goLang, src)
			sortedGot := sortedCaptureTexts(gotTexts)
			sortedWant := sortedCaptureTexts(wantTexts)
			if !slices.Equal(sortedGot, sortedWant) {
				t.Errorf("variant=%s comments=%d: sorted NextCapture texts differ from NextMatch: got %d captures, want %d captures%s", variant.name, n, len(sortedGot), len(sortedWant), captureTextDifference(sortedGot, sortedWant))
			}
			expectedTexts := []string{"definition.function:func F() {}", "name:F"}
			if variant.stripOnly {
				for i := 0; i < n; i++ {
					expectedTexts = append(expectedTexts, fmt.Sprintf("doc:c%d", i))
				}
			}
			sortedExpected := sortedCaptureTexts(expectedTexts)
			if !slices.Equal(sortedGot, sortedExpected) {
				t.Errorf("variant=%s comments=%d: sorted NextCapture texts differ from the exact expected list: got %d captures, want %d captures%s", variant.name, n, len(sortedGot), len(sortedExpected), captureTextDifference(sortedGot, sortedExpected))
			}
			if !slices.Equal(sortedWant, sortedExpected) {
				t.Errorf("variant=%s comments=%d: sorted NextMatch texts differ from the exact expected list: got %d captures, want %d captures%s", variant.name, n, len(sortedWant), len(sortedExpected), captureTextDifference(sortedWant, sortedExpected))
			}
			gotCaptures := 0
			for trial := 0; trial < 3; trial++ {
				m := totalMallocs(1, func() {
					c := q.Exec(tree.RootNode(), bundle.goLang, src)
					gotCaptures = 0
					for {
						if _, ok := c.NextCapture(); !ok {
							break
						}
						gotCaptures++
					}
				})
				if trial == 0 || m < allocs[variant.name][n] {
					allocs[variant.name][n] = m
				}
			}
			t.Logf("variant=%s comments=%d: NextCapture mallocs=%d (min of 3 measurements, 1 run each) captures=%d, NextMatch captures=%d", variant.name, n, allocs[variant.name][n], gotCaptures, len(wantTexts))
			if n == 1000 {
				capturesAt1000[variant.name] = gotCaptures
				wantCapturesAt1000[variant.name] = len(wantTexts)
			}
			tree.Release()
		}
	}
	for _, variant := range variants {
		if wantCapturesAt1000[variant.name] == 0 {
			t.Fatalf("variant=%s: NextMatch returned no captures at N=1000; cannot check the NextCapture count", variant.name)
		}
		if capturesAt1000[variant.name] != wantCapturesAt1000[variant.name] {
			t.Errorf("variant=%s: NextCapture at N=1000 returned %d captures, NextMatch returned %d", variant.name, capturesAt1000[variant.name], wantCapturesAt1000[variant.name])
		}
	}
	if limit := uint64(2.5*float64(allocs["strip+select-adjacent"][500])) + 200; allocs["strip+select-adjacent"][1000] > limit {
		t.Errorf("variant=strip+select-adjacent: NextCapture mallocs at N=1000 are %d, want at most 2.5 * %d + 200 = %d; directive cost is not linear", allocs["strip+select-adjacent"][1000], allocs["strip+select-adjacent"][500], limit)
	}
	// Bound for the strip-only variant: the same 2.5 * allocs at N=500 + 200
	// linear allowance as the full query, plus 1000. The extra 1000 allows
	// one malloc for the string #strip! allocates for each of the 1000 @doc
	// captures at N=1000. A quadratic cost would grow about fourfold from
	// N=500 to N=1000, well above this bound.
	if limit := uint64(2.5*float64(allocs["strip-only"][500])) + 200 + 1000; allocs["strip-only"][1000] > limit {
		t.Errorf("variant=strip-only: NextCapture mallocs at N=1000 are %d, want at most 2.5 * %d + 200 + 1000 = %d; directive cost is not linear", allocs["strip-only"][1000], allocs["strip-only"][500], limit)
	}
}

// nextCaptureTexts drains NextCapture and formats each capture as
// name:text, using QueryCapture.Text so #strip! is honoured.
func nextCaptureTexts(q *gotreesitter.Query, root *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	c := q.Exec(root, lang, src)
	var out []string
	for {
		cp, ok := c.NextCapture()
		if !ok {
			break
		}
		out = append(out, cp.Name+":"+cp.Text(src))
	}
	return out
}

// nextMatchCaptureTexts drains NextMatch and formats every capture of
// every match as name:text, using QueryCapture.Text so #strip! is honoured.
func nextMatchCaptureTexts(q *gotreesitter.Query, root *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	c := q.Exec(root, lang, src)
	var out []string
	for {
		m, ok := c.NextMatch()
		if !ok {
			break
		}
		for _, cp := range m.Captures {
			out = append(out, cp.Name+":"+cp.Text(src))
		}
	}
	return out
}

func sortedCaptureTexts(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// captureTextDifference describes the first position where the sorted
// got and want lists differ. It returns an empty string if they are equal.
func captureTextDifference(got, want []string) string {
	n := min(len(got), len(want))
	for i := 0; i < n; i++ {
		if got[i] != want[i] {
			return fmt.Sprintf("; first difference at %d: got %q, want %q", i, got[i], want[i])
		}
	}
	if len(got) != len(want) {
		return fmt.Sprintf("; first difference at %d: got %d captures, want %d captures", n, len(got), len(want))
	}
	return ""
}

// TestQueryCursorNextCaptureSelectAdjacentKeepsTouchingDoc checks the
// tags-style query on two touching block comments in front of a function.
// Only the second comment touches the function, so #select-adjacent!
// @doc @definition.function keeps that @doc and drops the first. The
// #strip! pattern for block comments removes the opening /* and the
// following space, leaving b */ as the surviving doc text. NextCapture
// and NextMatch must both return exactly the captures listed below. It
// runs on the direct core cursor and, through RootNodeWithOffset, on the
// *Node root cursor, with the same expected capture texts.
func TestQueryCursorNextCaptureSelectAdjacentKeepsTouchingDoc(t *testing.T) {
	bundle, err := loadQueryLangBundle("go")
	if err != nil {
		t.Fatal(err)
	}
	src := []byte("package p\n/* a *//* b */func F() {}\n")
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	const query = `((comment)* @doc . (function_declaration name: (identifier) @name) @definition.function (#strip! @doc "^/\\*\\s*") (#select-adjacent! @doc @definition.function))`
	q, err := gotreesitter.NewQuery(query, bundle.goLang)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"doc:b */", "definition.function:func F() {}", "name:F"}
	ran := 0
	for _, offset := range []bool{false, true} {
		ran++
		root, execSrc := tree.RootNode(), src
		if offset {
			root = tree.RootNodeWithOffset(1, gotreesitter.Point{Column: 1})
			execSrc = append([]byte(" "), src...)
		}
		if got := nextCaptureTexts(q, root, bundle.goLang, execSrc); !slices.Equal(got, want) {
			t.Errorf("offset=%v NextCapture = %q, want %q", offset, got, want)
		}
		if got := nextMatchCaptureTexts(q, root, bundle.goLang, execSrc); !slices.Equal(got, want) {
			t.Errorf("offset=%v NextMatch = %q, want %q", offset, got, want)
		}
	}
	if ran == 0 {
		t.Fatal("ran no cases")
	}
}

// TestQueryCursorNextMatchAllocsMatchBaseline checks that draining
// NextMatch does not allocate more than draining NextCapture on the
// same query, plus 2: a NextMatch caller must not pay for bookkeeping
// that only NextCapture needs. It uses one small Go input and one query
// with a single capture. Each run makes a new cursor with Exec, as
// callers do, and drains it fully. The collector is stopped during the
// measurements, after forcing one collection, and the minimum of 3
// measurements per path is used, with 1 run per measurement so each
// number is allocations per run.
func TestQueryCursorNextMatchAllocsMatchBaseline(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	runtime.GC()
	bundle, err := loadQueryLangBundle("go")
	if err != nil {
		t.Fatal(err)
	}
	src := []byte("package p\n\nfunc f(a int) int { return a }\n")
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	q, err := gotreesitter.NewQuery(`(identifier) @id`, bundle.goLang)
	if err != nil {
		t.Fatal(err)
	}
	root := tree.RootNode()
	var matchAllocs, captureAllocs uint64
	matches := 0
	for trial := 0; trial < 3; trial++ {
		n := totalMallocs(1, func() {
			c := q.Exec(root, bundle.goLang, src)
			matches = 0
			for {
				if _, ok := c.NextMatch(); !ok {
					break
				}
				matches++
			}
		})
		if trial == 0 || n < matchAllocs {
			matchAllocs = n
		}
	}
	captures := 0
	for trial := 0; trial < 3; trial++ {
		n := totalMallocs(1, func() {
			c := q.Exec(root, bundle.goLang, src)
			captures = 0
			for {
				if _, ok := c.NextCapture(); !ok {
					break
				}
				captures++
			}
		})
		if trial == 0 || n < captureAllocs {
			captureAllocs = n
		}
	}
	t.Logf("NextMatch mallocs=%d per run (min of 3 measurements, 1 run each) matches=%d, NextCapture mallocs=%d per run (min of 3 measurements, 1 run each) captures=%d", matchAllocs, matches, captureAllocs, captures)
	if matches == 0 {
		t.Fatal("NextMatch drained no matches; cannot compare allocations")
	}
	if captures == 0 {
		t.Fatal("NextCapture drained no captures; cannot compare allocations")
	}
	if matchAllocs > captureAllocs+2 {
		t.Errorf("draining NextMatch allocated %d mallocs per run, draining NextCapture allocated %d; NextMatch must allocate no more than NextCapture plus 2", matchAllocs, captureAllocs)
	}
}
