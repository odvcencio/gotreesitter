//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"math"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/query"
	"github.com/odvcencio/gotreesitter/internal/querylangtest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func runInternalQueryOverCcore(
	t *testing.T,
	langName string,
	querySrc string,
	src []byte,
	opts query.CompileOptions,
	configure func(cur *query.Cursor),
	edits ...ccore.Edit, // of the tree, before the query
) (q *query.Query, matches []string, captures []string, exceeded bool, compileErr *query.CompileError) {
	t.Helper()
	entry := grammars.DetectLanguageByName(langName)
	if entry == nil {
		t.Fatalf("no registry entry for %q", langName)
	}
	goLang := entry.Language()
	cfg, err := bind.Config(goLang)
	if err != nil {
		t.Fatalf("ccore does not serve %s: %v", langName, err)
	}
	qLang := querylangtest.ForLanguage(goLang, cfg.Tables)
	q, compileErr = query.CompileWithOptions(qLang, querySrc, opts)
	if compileErr != nil {
		return nil, nil, nil, false, compileErr
	}

	p, err := bind.New(goLang)
	if err != nil {
		t.Fatalf("bind.New(%s): %v", langName, err)
	}
	tree, stop := p.Parse(src)
	if stop != "" || tree == nil {
		t.Fatalf("ccore parse %s stopped: %q", langName, stop)
	}
	defer tree.Release()
	for _, e := range edits {
		tree.Edit(e)
	}

	reader := ccore.NewNodeReader(tree.Reader(), cfg.Nodes)
	root := reader.RootNode(tree.Root())

	cur := query.NewCursor()
	if configure != nil {
		configure(cur)
	}
	cur.Exec(q, reader, root)
	for {
		m, ok := cur.NextMatchWithText(src)
		if !ok {
			break
		}
		matches = append(matches, cur.MatchRecord(m).String())
	}
	exceeded = cur.DidExceedMatchLimit()

	cur2 := query.NewCursor()
	if configure != nil {
		configure(cur2)
	}
	cur2.Exec(q, reader, root)
	for {
		m, idx, ok := cur2.NextCaptureWithText(src)
		if !ok {
			break
		}
		captures = append(captures, query.StreamCapture{
			Pattern: int(m.PatternIndex),
			Index:   int(idx),
			Capture: cur2.CaptureRecord(m.Captures[idx]),
		}.String())
	}
	return q, matches, captures, exceeded, nil
}

func runPinnedCQueryRecords(
	t *testing.T,
	langName string,
	querySrc string,
	src []byte,
	configure func(cur *sitter.QueryCursor),
	edits ...ccore.Edit, // of the tree, before the query
) (cLang *sitter.Language, cQuery *sitter.Query, matches []string, captures []string, exceeded bool, qErr *sitter.QueryError) {
	t.Helper()
	var err error
	cLang, err = ParityCLanguage(langName)
	if err != nil {
		t.Fatalf("load C language %s: %v", langName, err)
	}
	cQuery, qErr = sitter.NewQuery(cLang, querySrc)
	if qErr != nil {
		return cLang, nil, nil, nil, false, qErr
	}

	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		cQuery.Close()
		t.Fatalf("C SetLanguage(%s): %v", langName, err)
	}
	cTree := cParser.Parse(src, nil)
	if cTree == nil || cTree.RootNode() == nil {
		cQuery.Close()
		t.Fatalf("C parse %s returned nil tree", langName)
	}
	defer cTree.Close()
	for _, e := range edits {
		cTree.Edit(&sitter.InputEdit{
			StartByte: uint(e.StartByte), OldEndByte: uint(e.OldEndByte), NewEndByte: uint(e.NewEndByte),
			StartPosition:  sitter.Point{Row: uint(e.StartRow), Column: uint(e.StartCol)},
			OldEndPosition: sitter.Point{Row: uint(e.OldEndRow), Column: uint(e.OldEndCol)},
			NewEndPosition: sitter.Point{Row: uint(e.NewEndRow), Column: uint(e.NewEndCol)},
		})
	}

	names := cQuery.CaptureNames()

	cur := sitter.NewQueryCursor()
	defer cur.Close()
	if configure != nil {
		configure(cur)
	}
	it := cur.Matches(cQuery, cTree.RootNode(), src)
	for {
		m := it.Next()
		if m == nil {
			break
		}
		rec := query.Match{Pattern: int(m.PatternIndex)}
		for _, cap := range m.Captures {
			name := ""
			if int(cap.Index) < len(names) {
				name = names[cap.Index]
			}
			rec.Captures = append(rec.Captures, query.Capture{
				Name:      name,
				Type:      cap.Node.Kind(),
				Named:     cap.Node.IsNamed(),
				StartByte: uint32(cap.Node.StartByte()),
				EndByte:   uint32(cap.Node.EndByte()),
			})
		}
		matches = append(matches, rec.String())
	}
	exceeded = cur.DidExceedMatchLimit()

	cur2 := sitter.NewQueryCursor()
	defer cur2.Close()
	if configure != nil {
		configure(cur2)
	}
	cit := cur2.Captures(cQuery, cTree.RootNode(), src)
	for {
		m, idx := cit.Next()
		if m == nil {
			break
		}
		cap := m.Captures[idx]
		name := ""
		if int(cap.Index) < len(names) {
			name = names[cap.Index]
		}
		captures = append(captures, query.StreamCapture{
			Pattern: int(m.PatternIndex),
			Index:   int(idx),
			Capture: query.Capture{
				Name:      name,
				Type:      cap.Node.Kind(),
				Named:     cap.Node.IsNamed(),
				StartByte: uint32(cap.Node.StartByte()),
				EndByte:   uint32(cap.Node.EndByte()),
			},
		}.String())
	}
	return cLang, cQuery, matches, captures, exceeded, nil
}

var parityDupSymIDRe = regexp.MustCompile(`symbol=\d+:"`)

func normalizeParityDupSymIDs(records []string, lang *gotreesitter.Language) []string {
	type k struct {
		name  string
		named bool
	}
	counts := map[k]int{}
	for i, name := range lang.SymbolNames {
		if i < len(lang.SymbolMetadata) && (lang.SymbolMetadata[i].Visible || lang.SymbolMetadata[i].Supertype) && name != "" {
			counts[k{name, lang.SymbolMetadata[i].Named}]++
		}
	}
	dup := map[string]bool{}
	for key, n := range counts {
		if n > 1 {
			dup[key.name] = true
		}
	}
	if len(dup) == 0 {
		return records
	}
	out := make([]string, len(records))
	for i, r := range records {
		out[i] = parityDupSymIDRe.ReplaceAllStringFunc(r, func(m string) string {
			idx := strings.Index(r, m)
			if idx < 0 {
				return m
			}
			rest := r[idx+len(m):]
			end := strings.IndexByte(rest, '"')
			if end < 0 {
				return m
			}
			if dup[rest[:end]] {
				return `symbol=*:"`
			}
			return m
		})
	}
	return out
}

// TestQueryEngineParityCorpus1 verifies internal/query over ccore.NodeReader
// live against pinned C 0.27.1 across every case in corpus 1
// (including all 133 review cases) at L1, L2, L3, and L4.
func TestQueryEngineParityCorpus1(t *testing.T) {
	cases, err := query.ReadCorpus(queryCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	reviewTotal, reviewEqual := 0, 0
	allChecked, allEqual := 0, 0

	for i := range cases {
		c := &cases[i]
		src := []byte(c.Input)

		cLang, cQuery, wantL3, wantL4, _, cErr := runPinnedCQueryRecords(t, c.Language, c.Query, src, nil)
		var wantL1, wantL2 []string
		if cErr != nil {
			wantL2 = []string{query.Verdict{ErrorKind: queryErrorKindName(cErr.Kind), ErrorOffset: uint32(cErr.Offset)}.String()}
		} else {
			wantL1 = pinnedStepRecords(cQuery, cLang)
			wantL2 = append([]string{query.Verdict{Accepted: true}.String()}, pinnedAnalysisRecords(cQuery, cLang)...)
			cQuery.Close()
		}

		q, gotL3, gotL4, _, goErr := runInternalQueryOverCcore(t, c.Language, c.Query, src, query.CompileOptions{}, nil)
		allChecked++
		isReview := false
		for _, id := range c.IDs {
			if query.IDSource(id) == "review" {
				isReview = true
				reviewTotal++
			}
		}

		caseOK := true
		if cErr != nil {
			if goErr == nil {
				t.Errorf("%s (%s): C rejected (%v) but internal/query accepted", c.ID(), c.Language, cErr)
				caseOK = false
			} else if d, ok := query.FirstDifference(query.LayerAnalysis, wantL2, []string{goErr.Verdict().String()}); ok {
				t.Errorf("%s (%s): %s", c.ID(), c.Language, d)
				caseOK = false
			}
		} else if goErr != nil {
			t.Errorf("%s (%s): C accepted but internal/query rejected: %v", c.ID(), c.Language, goErr)
			caseOK = false
		} else {
			goLang := grammars.DetectLanguageByName(c.Language).Language()
			if d, ok := query.FirstDifference(query.LayerSteps,
				normalizeParityDupSymIDs(wantL1, goLang),
				normalizeParityDupSymIDs(q.StepRecords(), goLang)); ok {
				t.Errorf("%s (%s): %s", c.ID(), c.Language, d)
				caseOK = false
			}
			if d, ok := query.FirstDifference(query.LayerAnalysis, wantL2, q.AnalysisRecords()); ok {
				t.Errorf("%s (%s): %s", c.ID(), c.Language, d)
				caseOK = false
			}
			if d, ok := query.FirstDifference(query.LayerMatches, wantL3, gotL3); ok {
				t.Errorf("%s (%s): %s", c.ID(), c.Language, d)
				caseOK = false
			}
			if d, ok := query.FirstDifference(query.LayerCaptures, wantL4, gotL4); ok {
				t.Errorf("%s (%s): %s", c.ID(), c.Language, d)
				caseOK = false
			}
		}

		if caseOK {
			allEqual++
			if isReview {
				for _, id := range c.IDs {
					if query.IDSource(id) == "review" {
						reviewEqual++
					}
				}
			}
		}
	}
	t.Logf("live pinned-C parity: all=%d/%d equal, review=%d/%d equal", allEqual, allChecked, reviewEqual, reviewTotal)
	if reviewTotal != 133 || reviewEqual != 133 {
		t.Fatalf("review parity = %d/%d, want 133/133", reviewEqual, reviewTotal)
	}
}

// TestQueryEngineParityKnownDifferences verifies internal/query over
// ccore.NodeReader against live pinned C 0.27.1 on all 11 known-difference
// query entries defined in this test: the three JavaScript cases below and
// the adjacent-sibling-run cases generated for sql, haskell, objc and json5.
func TestQueryEngineParityKnownDifferences(t *testing.T) {
	jsCases := []exactQueryCase{
		{
			name: "javascript/anchor_after_zero_or_more_comments",
			lang: "javascript",
			source: `const one = require("one");
const two = require(
  // keep this with the dependency
  "two"
);
const three = require(
  /* leading block */
  // leading line
  "three"
);
`,
			query: `
(call_expression
  function: (identifier) @fn
  arguments: (arguments . (comment)* . (string (string_fragment) @from))
  (#eq? @fn "require"))
`,
		},
		{
			name: "javascript/parent_repetition_uses_first_contiguous_comment_run",
			lang: "javascript",
			source: `// a
// b
// c

call();

// d
`,
			query: `(program (comment)+ @doc)`,
		},
		{
			name: "javascript/parent_star_repetition_uses_first_contiguous_comment_run",
			lang: "javascript",
			source: `// a
// b
// c

call();

// d
`,
			query: `(program (comment)* @doc)`,
		},
	}

	var allCases []exactQueryCase
	allCases = append(allCases, jsCases...)

	for _, langName := range []string{"sql", "haskell", "objc", "json5"} {
		tc := parityCase{name: langName, source: grammars.ParseSmokeSample(langName)}
		generated := generatedExactQueriesForTop50Smoke(t, tc)
		found := 0
		for _, gq := range generated {
			if gq.name == "adjacent_sibling_run_plus" || gq.name == "adjacent_sibling_run_star" {
				allCases = append(allCases, exactQueryCase{
					name:   langName + "/" + gq.name,
					lang:   langName,
					source: string(normalizedSource(langName, tc.source)),
					query:  gq.query,
				})
				found++
			}
		}
		if found != 2 {
			t.Fatalf("%s: expected 2 adjacent_sibling_run queries, got %d", langName, found)
		}
	}
	if len(allCases) != 11 {
		t.Fatalf("expected 11 known-difference query cases, got %d", len(allCases))
	}

	passed := 0
	for _, tc := range allCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.source)
			cLang, cQuery, wantL3, wantL4, _, cErr := runPinnedCQueryRecords(t, tc.lang, tc.query, src, nil)
			if cErr != nil {
				t.Fatalf("C rejected %s: %v", tc.name, cErr)
			}
			wantL1 := pinnedStepRecords(cQuery, cLang)
			wantL2 := append([]string{query.Verdict{Accepted: true}.String()}, pinnedAnalysisRecords(cQuery, cLang)...)
			cQuery.Close()

			q, gotL3, gotL4, _, goErr := runInternalQueryOverCcore(t, tc.lang, tc.query, src, query.CompileOptions{}, nil)
			if goErr != nil {
				t.Fatalf("internal/query rejected %s: %v", tc.name, goErr)
			}
			goLang := grammars.DetectLanguageByName(tc.lang).Language()
			if d, ok := query.FirstDifference(query.LayerSteps,
				normalizeParityDupSymIDs(wantL1, goLang),
				normalizeParityDupSymIDs(q.StepRecords(), goLang)); ok {
				t.Errorf("L1 diff on %s: %s", tc.name, d)
			}
			if d, ok := query.FirstDifference(query.LayerAnalysis, wantL2, q.AnalysisRecords()); ok {
				cABI := uint32(0)
				if raw, err := cOracleRawLanguage(tc.lang); err == nil {
					cABI = cOracleABIVersion(raw)
				}
				// Older shipped .bin blobs omit LanguageVersion (0). When the
				// pinned C grammar is ABI 13 (no ts_primary_state_ids), verify
				// that supplying ABIVersion=13 matches C's L2 analysis exactly.
				if goLang.LanguageVersion == 0 && cABI > 0 && cABI < 14 {
					cfg, err := bind.Config(goLang)
					if err != nil {
						t.Fatalf("bind.Config(%s): %v", tc.lang, err)
					}
					qLang13 := querylangtest.ForLanguage(goLang, cfg.Tables)
					qLang13.ABIVersion = cABI
					q13, err13 := query.Compile(qLang13, tc.query)
					if err13 != nil {
						t.Fatalf("compile %s with ABI %d: %v", tc.name, cABI, err13)
					}
					if d13, ok13 := query.FirstDifference(query.LayerAnalysis, wantL2, q13.AnalysisRecords()); ok13 {
						t.Errorf("L2 diff on %s even with ABI=%d: %s", tc.name, cABI, d13)
					} else {
						t.Logf("%s: L2 matches pinned C exactly when ABIVersion=%d is supplied (.bin omits LanguageVersion); L1/L3/L4 match on shipped .bin", tc.name, cABI)
					}
				} else {
					t.Errorf("L2 diff on %s (C ABI=%d, Go ABI=%d): %s\nwant L2:\n%s\ngot L2:\n%s",
						tc.name, cABI, goLang.LanguageVersion, d,
						strings.Join(wantL2, "\n"), strings.Join(q.AnalysisRecords(), "\n"))
				}
			}
			if d, ok := query.FirstDifference(query.LayerMatches, wantL3, gotL3); ok {
				t.Fatalf("L3 diff on %s: %s", tc.name, d)
			}
			if d, ok := query.FirstDifference(query.LayerCaptures, wantL4, gotL4); ok {
				t.Fatalf("L4 diff on %s: %s", tc.name, d)
			}
			passed++
			t.Logf("%s: L3=%d matches, L4=%d captures — exact match with pinned C", tc.name, len(gotL3), len(gotL4))
		})
	}
	t.Logf("known-difference query cases: passed=%d total=%d", passed, len(allCases))
}

// TestQueryEngineParitySchemeHighlight verifies scheme's highlight pattern
// `(quote (_ _* @constant))` (and full scheme highlight query) against pinned C
// 0.27.1 over ccore.NodeReader.
func TestQueryEngineParitySchemeHighlight(t *testing.T) {
	entry := grammars.DetectLanguageByName("scheme")
	if entry == nil {
		t.Fatal("scheme language not found")
	}
	sources := []struct {
		name string
		src  string
	}{
		{name: "quotes", src: "'atom '() '(a b c) '(1 (2 3) ((4 5))) #;(a b c)\n"},
		{name: "smoke", src: grammars.ParseSmokeSample("scheme")},
	}
	queries := []struct {
		name  string
		query string
	}{
		{name: "quote_level_1", query: `(quote (_ _* @constant))`},
		{name: "quote_all_levels", query: `
(quote _ @constant)
(quote (_ _* @constant))
(quote (_ (_ _* @constant)))
(quote (_ (_ (_ _* @constant))))
`},
		{name: "full_highlight", query: entry.HighlightQuery},
	}

	for _, sc := range sources {
		for _, qc := range queries {
			t.Run(sc.name+"/"+qc.name, func(t *testing.T) {
				src := []byte(sc.src)
				_, cQuery, wantL3, wantL4, _, cErr := runPinnedCQueryRecords(t, "scheme", qc.query, src, nil)
				if cErr != nil {
					t.Fatalf("C rejected scheme query %s: %v", qc.name, cErr)
				}
				cQuery.Close()

				_, gotL3, gotL4, _, goErr := runInternalQueryOverCcore(t, "scheme", qc.query, src, query.CompileOptions{}, nil)
				if goErr != nil {
					t.Fatalf("internal/query rejected scheme query %s: %v", qc.name, goErr)
				}
				if d, ok := query.FirstDifference(query.LayerMatches, wantL3, gotL3); ok {
					t.Fatalf("L3 diff: %s", d)
				}
				if d, ok := query.FirstDifference(query.LayerCaptures, wantL4, gotL4); ok {
					t.Fatalf("L4 diff: %s", d)
				}
				t.Logf("scheme %s/%s: L3=%d matches, L4=%d captures — exact match with pinned C",
					sc.name, qc.name, len(gotL3), len(gotL4))
			})
		}
	}
}

// TestQueryEngineParityLimits verifies L5 cursor controls (byte range, point
// range, containing ranges, max start depth, match limit + DidExceedMatchLimit)
// against pinned C.
func TestQueryEngineParityLimits(t *testing.T) {
	type limitCase struct {
		name       string
		lang       string
		source     string
		query      string
		byteRange  *[2]uint32
		pointRange *[2]query.Point
		maxDepth   *uint32
		matchLimit uint32
		edits      []ccore.Edit
		want       int // matches, if not 0

		// The ranges that a match must lie in as a whole.
		containingBytes  *[2]uint32
		containingPoints *[2]query.Point
	}
	u32 := func(v uint32) *uint32 { return &v }

	cases := []limitCase{
		{
			name:      "json_byte_range",
			lang:      "json",
			source:    `{"a": [1, 2, 3], "b": [4, 5, 6]}`,
			query:     `(number) @n`,
			byteRange: &[2]uint32{7, 16},
		},
		{
			name:       "python_point_range",
			lang:       "python",
			source:     "def f(a):\n    return a + 1\ndef g(b):\n    return b + 2\n",
			query:      `(identifier) @id`,
			pointRange: &[2]query.Point{{Row: 1, Column: 0}, {Row: 3, Column: 0}},
		},
		{
			name:     "json_max_start_depth_1",
			lang:     "json",
			source:   `[[1, [2]], [3]]`,
			query:    `(array (number) @n)`,
			maxDepth: u32(2),
		},
		{
			name:       "json_match_limit_exceeded",
			lang:       "json",
			source:     `[1, 2, 3, 4, 5, 6, 7, 8]`,
			query:      `(array (number) @a (number) @b)`,
			matchLimit: 3,
		},
		{
			name:      "go_rootless_byte_range",
			lang:      "go",
			source:    "package p\n\nfunc f() {\n\ta()\n\tb()\n\tc()\n\td()\n}\n",
			query:     `(expression_statement) @a (expression_statement) @b`,
			byteRange: &[2]uint32{25, 36},
		},
		// An edit without points gives a hidden node of the list an end in row 0 and column 0.
		// To C such a node is in no range, so the numbers below it are not found.
		{
			name:   "json_edit_without_points",
			lang:   "json",
			source: `1 2 3 4 5 6 7 8`,
			query:  `(number) @n`,
			edits:  []ccore.Edit{{StartByte: 2, OldEndByte: 3, NewEndByte: 4}},
			want:   6,
		},
		// The outer list touches the range and does not lie in it, so it is no match, and nor is
		// a pattern that begins with it.
		{
			name:            "json_containing_byte_range",
			lang:            "json",
			source:          `[1, [2, 3], 4, [5]]`,
			query:           `(array (number) @n) (number) @m`,
			containingBytes: &[2]uint32{3, 14},
			want:            5, // [2 and [3, and 2, 3 and 4
		},
		{
			name:             "python_containing_point_range",
			lang:             "python",
			source:           "def f(a):\n    return a + 1\ndef g(b):\n    return b + 2\n",
			query:            `(identifier) @id (function_definition) @f`,
			containingPoints: &[2]query.Point{{Row: 1, Column: 0}, {Row: 3, Column: 12}},
			want:             4, // a, g, b and b
		},
		{
			name:            "json_containing_reversed",
			lang:            "json",
			source:          `[1, 2, 3]`,
			query:           `(number) @n`,
			containingBytes: &[2]uint32{5, 4},
			want:            3,
		},
	}

	check := func(t *testing.T, tc limitCase) {
		src := []byte(tc.source)
		var accepted, cAccepted []bool // whether the cursor takes a containing range
		_, cQuery, wantL3, wantL4, wantExceeded, cErr := runPinnedCQueryRecords(t, tc.lang, tc.query, src, func(cur *sitter.QueryCursor) {
			if tc.byteRange != nil {
				cur.SetByteRange(uint(tc.byteRange[0]), uint(tc.byteRange[1]))
			}
			if tc.pointRange != nil {
				cur.SetPointRange(
					sitter.Point{Row: uint(tc.pointRange[0].Row), Column: uint(tc.pointRange[0].Column)},
					sitter.Point{Row: uint(tc.pointRange[1].Row), Column: uint(tc.pointRange[1].Column)},
				)
			}
			if tc.maxDepth != nil {
				d := uint(*tc.maxDepth)
				cur.SetMaxStartDepth(&d)
			}
			if tc.matchLimit != 0 {
				cur.SetMatchLimit(uint(tc.matchLimit))
			}
			if r := tc.containingBytes; r != nil {
				cAccepted = append(cAccepted, cur.SetContainingByteRange(uint(r[0]), uint(r[1])))
			}
			if r := tc.containingPoints; r != nil {
				cAccepted = append(cAccepted, cur.SetContainingPointRange(
					sitter.Point{Row: uint(r[0].Row), Column: uint(r[0].Column)}, sitter.Point{Row: uint(r[1].Row), Column: uint(r[1].Column)}))
			}
		}, tc.edits...)
		if cErr != nil {
			t.Fatalf("C rejected: %v", cErr)
		}
		cQuery.Close()

		_, gotL3, gotL4, gotExceeded, goErr := runInternalQueryOverCcore(t, tc.lang, tc.query, src, query.CompileOptions{}, func(cur *query.Cursor) {
			if tc.byteRange != nil {
				cur.SetByteRange(tc.byteRange[0], tc.byteRange[1])
			}
			if tc.pointRange != nil {
				cur.SetPointRange(tc.pointRange[0], tc.pointRange[1])
			}
			if tc.maxDepth != nil {
				cur.SetMaxStartDepth(*tc.maxDepth)
			} else {
				cur.SetMaxStartDepth(math.MaxUint32)
			}
			if tc.matchLimit != 0 {
				cur.SetMatchLimit(tc.matchLimit)
			}
			if r := tc.containingBytes; r != nil {
				accepted = append(accepted, cur.SetContainingByteRange(r[0], r[1]))
			}
			if r := tc.containingPoints; r != nil {
				accepted = append(accepted, cur.SetContainingPointRange(r[0], r[1]))
			}
		}, tc.edits...)
		if goErr != nil {
			t.Fatalf("internal/query rejected: %v", goErr)
		}
		if tc.want != 0 && len(wantL3) != tc.want {
			t.Errorf("C has %d matches, want %d: the case does not test what it says", len(wantL3), tc.want)
		}
		if gotExceeded != wantExceeded {
			t.Fatalf("DidExceedMatchLimit: got %v, want %v", gotExceeded, wantExceeded)
		}
		if !slices.Equal(accepted, cAccepted) {
			t.Fatalf("%s: containing ranges accepted: %v, by C: %v", tc.name, accepted, cAccepted)
		}
		if d, ok := query.FirstDifference(query.LayerMatches, wantL3, gotL3); ok {
			t.Fatalf("%s: L3 diff: %s", tc.name, d)
		}
		if d, ok := query.FirstDifference(query.LayerCaptures, wantL4, gotL4); ok {
			t.Fatalf("%s: L4 diff: %s", tc.name, d)
		}
		t.Logf("%s: L3=%d L4=%d exceeded=%v — exact match with pinned C", tc.name, len(gotL3), len(gotL4), gotExceeded)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { check(t, tc) })
	}

	// Random ranges of all four kinds, alone and together. Some end before they start.
	for _, lang := range descendantLookupLanguages {
		t.Run("random_ranges_"+lang, func(t *testing.T) {
			random := rand.New(rand.NewSource(1))
			src := grammars.ParseSmokeSample(lang)
			place := func() int { return max(0, random.Intn(len(src)+len(src)/4+2)-len(src)/4) }
			bytes := func() *[2]uint32 {
				if random.Intn(2) == 0 {
					return nil
				}
				return &[2]uint32{uint32(place()), uint32(place())}
			}
			points := func() *[2]query.Point {
				if random.Intn(2) == 0 {
					return nil
				}
				from, to := pointAt([]byte(src), place()), pointAt([]byte(src), place())
				return &[2]query.Point{{Row: from.Row, Column: from.Column}, {Row: to.Row, Column: to.Column}}
			}
			for range 40 {
				tc := limitCase{lang: lang, source: src, query: "(_) @n (_ (_) @child) @parent",
					byteRange: bytes(), pointRange: points(), containingBytes: bytes(), containingPoints: points()}
				tc.name = fmt.Sprintf("bytes %v, points %v, containing bytes %v, containing points %v",
					tc.byteRange, tc.pointRange, tc.containingBytes, tc.containingPoints)
				check(t, tc)
			}
		})
	}
}

// TestQueryEngineParityFieldConstraints verifies positive and negated field
// constraints across hidden wrappers and extras (ccoreQueryCases) against
// pinned C 0.27.1 over ccore.NodeReader.
func TestQueryEngineParityFieldConstraints(t *testing.T) {
	for _, c := range ccoreQueryCases {
		c := c
		t.Run(c.lang, func(t *testing.T) {
			src, _ := ccoreRouteSource(t, c.lang)
			for _, pat := range c.patterns {
				_, cQuery, wantL3, wantL4, _, cErr := runPinnedCQueryRecords(t, c.lang, pat, src, nil)
				if cErr == nil {
					cQuery.Close()
				}
				_, gotL3, gotL4, _, goErr := runInternalQueryOverCcore(t, c.lang, pat, src, query.CompileOptions{}, nil)
				if cErr != nil {
					if goErr == nil {
						t.Errorf("%s %q: C rejected (%v) but internal/query accepted", c.lang, pat, cErr)
					}
					continue
				}
				if goErr != nil {
					t.Errorf("%s %q: C accepted but internal/query rejected: %v", c.lang, pat, goErr)
					continue
				}
				if d, ok := query.FirstDifference(query.LayerMatches, wantL3, gotL3); ok {
					t.Errorf("%s %q L3 diff: %s", c.lang, pat, d)
				}
				if d, ok := query.FirstDifference(query.LayerCaptures, wantL4, gotL4); ok {
					t.Errorf("%s %q L4 diff: %s", c.lang, pat, d)
				}
			}
		})
	}
}
