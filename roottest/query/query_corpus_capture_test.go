package query_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// TestQueryCorpusPublicNextCapture parses each usable corpus input with Go,
// runs the corpus query through QueryCursor.NextCapture on the direct root
// and on the offset root, and compares each capture stream with pinned C's
// L4 records (ts_query_cursor_next_capture after the binding's text
// predicates). A public capture has no pattern or capture index, so the test
// compares each record without its "p<n> #<i> " prefix. On the offset root
// the byte and point positions shift by the offset, so that path compares
// what is invariant under the shift: capture names and node text. Cases that
// pinned C rejects have no L4 records; TestQueryCorpusCurrentMatcher covers
// them.
func TestQueryCorpusPublicNextCapture(t *testing.T) {
	cases, err := query.ReadCorpus(queryCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := query.Validate(cases); err != nil {
		t.Fatal(err)
	}
	compared := 0
	var problems []string
	for i := range cases {
		c := &cases[i]
		if !c.Usable || !c.Accepted() {
			continue
		}
		got, err := publicCaptureStream(c, false)
		if err != nil {
			t.Errorf("%s: %v", c.ID(), err)
			continue
		}
		want := make([]string, len(c.L4))
		for j, rec := range c.L4 {
			parts := strings.SplitN(rec, " ", 3)
			if len(parts) != 3 {
				t.Fatalf("%s: L4 record %q has no pattern and index prefix", c.ID(), rec)
			}
			want[j] = parts[2]
		}
		compared++
		if d, ok := query.FirstDifference(query.LayerCaptures, want, got); ok {
			problems = append(problems, c.ID()+" direct: "+d.String())
		}
		gotOffset, err := publicCaptureStream(c, true)
		if err != nil {
			t.Errorf("%s offset: %v", c.ID(), err)
			continue
		}
		wantOffset := make([]string, len(c.L4))
		for j, rec := range c.L4 {
			wantOffset[j], err = corpusCaptureInvariant(rec, []byte(c.Input))
			if err != nil {
				t.Fatalf("%s: %v", c.ID(), err)
			}
		}
		if d, ok := query.FirstDifference(query.LayerCaptures, wantOffset, gotOffset); ok {
			problems = append(problems, c.ID()+" offset: "+d.String())
		}
	}
	if compared == 0 {
		t.Fatal("compared no corpus cases")
	}
	t.Logf("public NextCapture compared on %d corpus cases", compared)
	for _, p := range problems {
		t.Error(p)
	}
}

// publicCaptureStream returns the case's public NextCapture stream. On the
// direct root it returns L4 capture records; on the offset root it returns
// name:text records, because positions shift by the offset there. It checks
// that the Go tree still has pinned C's digest.
func publicCaptureStream(c *query.Case, offset bool) ([]string, error) {
	src := []byte(c.Input)
	tree, lang, err := parseCorpusInput(c.Language, src)
	if err != nil {
		return nil, err
	}
	defer tree.Release()
	if digest := goTreeDigest(tree.RootNode(), lang); digest != c.Tree {
		return nil, fmt.Errorf("the Go tree (%s) no longer equals pinned C's tree (%s)", digest, c.Tree)
	}
	q, err := gotreesitter.NewQuery(c.Query, lang)
	if err != nil {
		return nil, fmt.Errorf("Go rejects the query: %v", err)
	}
	root, execSrc := tree.RootNode(), src
	if offset {
		root = tree.RootNodeWithOffset(1, gotreesitter.Point{Column: 1})
		execSrc = append([]byte(" "), src...)
	}
	cursor := q.Exec(root, lang, execSrc)
	var out []string
	for {
		cp, ok := cursor.NextCapture()
		if !ok {
			return out, nil
		}
		if cp.Node == nil {
			return nil, fmt.Errorf("capture %s has no node", cp.Name)
		}
		if offset {
			out = append(out, cp.Name+":"+cp.Text(execSrc))
			continue
		}
		out = append(out, query.Capture{Name: cp.Name, Type: cp.Node.Type(lang), Named: cp.Node.IsNamed(),
			StartByte: cp.Node.StartByte(), EndByte: cp.Node.EndByte()}.String())
	}
}

// corpusCaptureInvariant reduces one L4 record (without its pattern and
// index prefix, or with them) to name:text, where the text is the slice of
// src the record's byte range names. That form does not change when an
// offset root shifts every position by one.
func corpusCaptureInvariant(rec string, src []byte) (string, error) {
	parts := strings.SplitN(rec, " ", 3)
	if len(parts) != 3 {
		return "", fmt.Errorf("L4 record %q has no pattern and index prefix", rec)
	}
	fields := strings.Fields(parts[2])
	if len(fields) < 2 {
		return "", fmt.Errorf("L4 record %q has no capture", rec)
	}
	name := strings.TrimPrefix(fields[0], "@")
	rangeField := fields[len(fields)-1]
	dash := strings.IndexByte(rangeField, '-')
	if dash < 0 {
		return "", fmt.Errorf("L4 record %q has no byte range", rec)
	}
	start, err := strconv.Atoi(rangeField[:dash])
	if err != nil {
		return "", fmt.Errorf("L4 record %q: %v", rec, err)
	}
	end, err := strconv.Atoi(rangeField[dash+1:])
	if err != nil {
		return "", fmt.Errorf("L4 record %q: %v", rec, err)
	}
	if start < 0 || end < start || end > len(src) {
		return "", fmt.Errorf("L4 record %q: byte range %d-%d is outside the input", rec, start, end)
	}
	return name + ":" + string(src[start:end]), nil
}
