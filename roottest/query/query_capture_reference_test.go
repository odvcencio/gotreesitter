package query_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// captureReferenceInternalStream runs the internal/query cursor, a port
// of the C cursor whose NextCaptureWithText applies the text-predicate
// rule of the C bindings, and returns its capture stream as name:text
// strings. The second result is false when the internal compiler rejects
// the query.
func captureReferenceInternalStream(bundle *queryLangBundle, src, queryText string) ([]string, bool, error) {
	q, compErr := query.Compile(bundle.qLang, queryText)
	if compErr != nil {
		return nil, false, nil
	}
	tree, reader, err := parseCcoreTree(bundle, []byte(src))
	if err != nil {
		return nil, true, err
	}
	defer tree.Release()
	cur := query.NewCursor()
	cur.Exec(q, reader, reader.RootNode(tree.Root()))
	var out []string
	srcBytes := []byte(src)
	for {
		m, idx, ok := cur.NextCaptureWithText(srcBytes)
		if !ok {
			break
		}
		if idx >= uint32(len(m.Captures)) {
			return nil, true, fmt.Errorf("capture index %d out of range for %d captures", idx, len(m.Captures))
		}
		rec := cur.CaptureRecord(m.Captures[idx])
		if rec.StartByte > rec.EndByte || int(rec.EndByte) > len(srcBytes) {
			return nil, true, fmt.Errorf("capture %s has byte range %d-%d outside the input", rec.Name, rec.StartByte, rec.EndByte)
		}
		out = append(out, rec.Name+":"+string(srcBytes[rec.StartByte:rec.EndByte]))
	}
	return out, true, nil
}

// captureReferencePublicStream runs the public QueryCursor.NextCapture on
// the direct root, or on the offset root over " "+src when offset is true,
// and returns its capture stream as name:text strings.
func captureReferencePublicStream(bundle *queryLangBundle, src, queryText string, offset bool) ([]string, error) {
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse([]byte(src))
	if err != nil {
		return nil, err
	}
	defer tree.Release()
	q, err := gotreesitter.NewQuery(queryText, bundle.goLang)
	if err != nil {
		return nil, fmt.Errorf("NewQuery: %v", err)
	}
	root, execSrc := tree.RootNode(), []byte(src)
	if offset {
		root = tree.RootNodeWithOffset(1, gotreesitter.Point{Column: 1})
		execSrc = append([]byte(" "), execSrc...)
	}
	c := q.Exec(root, bundle.goLang, execSrc)
	var out []string
	for {
		cp, ok := c.NextCapture()
		if !ok {
			break
		}
		if cp.Node == nil {
			return nil, fmt.Errorf("capture %s has no node", cp.Name)
		}
		out = append(out, cp.Name+":"+cp.Text(execSrc))
	}
	return out, nil
}

// TestQueryCursorNextCaptureMatchesReferenceCursor compares the public
// QueryCursor.NextCapture stream, on the direct root and on the offset
// root, with the stream of the internal/query cursor's
// NextCaptureWithText. The comparison is unsorted, as name:text strings.
// The Python cases also run on empty input and on input without a final
// newline. Each case has a 30 second deadline.
func TestQueryCursorNextCaptureMatchesReferenceCursor(t *testing.T) {
	type referenceCase struct {
		name, lang, src, query string
	}
	cases := []referenceCase{
		{name: "python_eq_a_optional", lang: "python", src: "def f(a, b):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#eq? @p "a"))`},
		{name: "python_eq_a_star", lang: "python", src: "def f(a, b):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)* @p)) (#eq? @p "a"))`},
		{name: "python_match_ac_optional", lang: "python", src: "def f(a, b, c):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#match? @p "^[ac]$"))`},
		{name: "python_not_eq_b_optional", lang: "python", src: "def f(a, b, c):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#not-eq? @p "b"))`},
		{name: "python_any_of_ac_optional", lang: "python", src: "def f(a, b, c):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#any-of? @p "a" "c"))`},
		{name: "python_eq_name_param_abc", lang: "python", src: "def f(a, b, c):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#eq? @n @p))`},
		{name: "python_eq_name_param_fbf", lang: "python", src: "def f(f, b, f):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#eq? @n @p))`},
		{name: "python_eq_b_two_functions", lang: "python", src: "def f(a, b):\n  pass\ndef g(b):\n  pass\n", query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#eq? @p "b"))`},
		{name: "python_no_predicate_block", lang: "python", src: "def f(a, b):\n  pass\n", query: `(function_definition name: (identifier) @n parameters: (parameters (identifier) @p) body: (block)? )`},
		{name: "python_assignment_eq_y", lang: "python", src: "x = 1\ny = 2\n", query: `((assignment left: (identifier) @l right: (_) @r) (#eq? @l "y"))`},
		{name: "python_empty_eq_a", lang: "python", src: "", query: `((identifier) @x (#eq? @x "a"))`},
		{name: "python_a_eq_a", lang: "python", src: "a", query: `((identifier) @x (#eq? @x "a"))`},
		{name: "javascript_call_order", lang: "javascript", src: "f(x)", query: "(call_expression function: (identifier) @fn arguments: (arguments (identifier) @arg))\n(identifier) @id\n"},
		{name: "javascript_not_eq_capture", lang: "javascript", src: "a + b;", query: `((binary_expression left: (_) right: [(identifier) @r (_)]) @x (#not-eq? @x @r))`},
		{name: "javascript_eq_b_optional", lang: "javascript", src: "f(a, b, c);", query: `((call_expression function: (identifier) @fn arguments: (arguments (identifier)? @a)) (#eq? @a "b"))`},
		{name: "javascript_match_ab_star", lang: "javascript", src: "f(a, b, c);", query: `((call_expression function: (identifier) @fn arguments: (arguments (identifier)* @a)) (#match? @a "^[ab]$"))`},
		{name: "json_array_number_true_string", lang: "json", src: `[1,"x",true]`, query: `[(array (number) @n (true)) (array (string) @s)]`},
		{name: "json_pair_eq_2", lang: "json", src: `{"a": 1, "b": 2, "c": 3}`, query: `((pair key: (string) @k value: (number) @v) (#eq? @v "2"))`},
		{name: "json_object_match_key_b", lang: "json", src: `{"a": 1, "b": 2, "c": 3}`, query: `((object (pair key: (string) @k)? @p) (#match? @k "b"))`},
		{name: "go_parameter_eq_b", lang: "go", src: "package p\nfunc f(a int, b int) {}\n", query: `((function_declaration name: (identifier) @n parameters: (parameter_list (parameter_declaration name: (identifier) @p)?)) (#eq? @p "b"))`},
		{name: "go_parameter_match_a", lang: "go", src: "package p\nfunc f(a int, b int) {}\n", query: `((function_declaration name: (identifier) @n parameters: (parameter_list (parameter_declaration)? @p)) (#match? @p "^a"))`},
	}
	extra := make([]referenceCase, 0, 2*len(cases))
	for _, tc := range cases {
		if tc.lang != "python" {
			continue
		}
		if tc.src != "" {
			extra = append(extra, referenceCase{name: tc.name + "_empty_input", lang: tc.lang, src: "", query: tc.query})
		}
		if trimmed := strings.TrimSuffix(tc.src, "\n"); trimmed != tc.src {
			extra = append(extra, referenceCase{name: tc.name + "_no_final_newline", lang: tc.lang, src: trimmed, query: tc.query})
		}
	}
	cases = append(cases, extra...)

	type referenceResult struct {
		want, direct, offset []string
		compiled             bool
		err                  error
	}
	ran := 0
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			done := make(chan referenceResult, 1)
			go func(tc referenceCase) {
				bundle, err := loadQueryLangBundle(tc.lang)
				if err != nil {
					done <- referenceResult{err: err}
					return
				}
				want, compiled, err := captureReferenceInternalStream(bundle, tc.src, tc.query)
				if err != nil || !compiled {
					done <- referenceResult{compiled: compiled, err: err}
					return
				}
				direct, err := captureReferencePublicStream(bundle, tc.src, tc.query, false)
				if err != nil {
					done <- referenceResult{compiled: true, err: err}
					return
				}
				offset, err := captureReferencePublicStream(bundle, tc.src, tc.query, true)
				if err != nil {
					done <- referenceResult{compiled: true, err: err}
					return
				}
				done <- referenceResult{want: want, direct: direct, offset: offset, compiled: true}
			}(tc)
			var res referenceResult
			select {
			case res = <-done:
			case <-ctx.Done():
				t.Fatalf("case timed out after 30s: lang=%s src=%q query=%q", tc.lang, tc.src, tc.query)
			}
			if res.err != nil {
				t.Fatalf("lang=%s src=%q query=%q: %v", tc.lang, tc.src, tc.query, res.err)
			}
			if !res.compiled {
				t.Skipf("internal/query rejects query %q", tc.query)
			}
			ran++
			if !slices.Equal(res.direct, res.want) {
				t.Errorf("direct: got %q, want %q", res.direct, res.want)
			}
			if !slices.Equal(res.offset, res.want) {
				t.Errorf("offset: got %q, want %q", res.offset, res.want)
			}
		})
	}
	if ran == 0 {
		t.Fatal("ran no cases")
	}
}
