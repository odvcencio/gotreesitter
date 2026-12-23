package highlight_test

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// patternCaptures reports whether the captures of pattern index with the name of r
// cover all bytes of r. They can be several, as for the two brackets of "()".
func patternCaptures(matches []gotreesitter.QueryMatch, index int, r gotreesitter.HighlightRange) bool {
	at := r.StartByte
	for before := at + 1; at < r.EndByte && at != before; {
		before = at
		for _, m := range matches {
			if m.PatternIndex != index {
				continue
			}
			for _, c := range m.Captures {
				if c.Name == r.Capture && c.Node.StartByte() <= at && c.Node.EndByte() > at {
					at = c.Node.EndByte()
				}
			}
		}
	}
	return at >= r.EndByte
}

// TestHighlightRangeNamesItsPattern runs each shipped highlight query twice: as a
// highlighter and as a plain query. The pattern that a highlighted range names must
// have captured those bytes under that name.
func TestHighlightRangeNamesItsPattern(t *testing.T) {
	t.Cleanup(func() { grammars.PurgeEmbeddedLanguageCache() })
	ranges, later := 0, 0
	for _, entry := range grammars.AllLanguages() {
		if strings.TrimSpace(entry.HighlightQuery) == "" {
			continue
		}
		h, _ := highlighterForEntry(t, entry.Name)
		q, err := gotreesitter.NewQuery(entry.HighlightQuery, entry.Language())
		if err != nil {
			t.Fatalf("%s: %v", entry.Name, err)
		}
		source := highlightRangeSamples(entry.Name)[0]
		got, tree := h.HighlightIncremental(source, nil)
		matches := q.Execute(tree)
		for _, r := range got {
			// A query with injections adds the ranges of other languages.
			if r.PatternIndex >= q.PatternCount() {
				continue
			}
			ranges++
			if r.PatternIndex > 0 {
				later++
			}
			if !patternCaptures(matches, r.PatternIndex, r) {
				t.Errorf("%s: pattern %d does not capture bytes %d to %d (%q) as %s", entry.Name, r.PatternIndex, r.StartByte, r.EndByte, source[r.StartByte:r.EndByte], r.Capture)
				break // one per grammar is enough
			}
		}
		tree.Release()
		grammars.UnloadEmbeddedLanguage(entry.Name + ".bin")
	}
	t.Logf("%d ranges, %d of them not from the first pattern", ranges, later)
	if later < 2000 {
		t.Fatalf("only %d of %d ranges come from a pattern after the first", later, ranges)
	}
}

// TestHighlightRangeNamesTheInjectedPattern wants the patterns of an injected language
// to count on from the patterns of the document's query.
func TestHighlightRangeNamesTheInjectedPattern(t *testing.T) {
	h, entry := highlighterForEntry(t, "markdown")
	document, err := gotreesitter.NewQuery(entry.HighlightQuery, entry.Language())
	if err != nil {
		t.Fatal(err)
	}
	child := grammars.DetectLanguageByName("json")
	injected, err := gotreesitter.NewQuery(child.HighlightQuery, child.Language())
	if err != nil {
		t.Fatal(err)
	}
	const fenced = `{"key": [1, true]}`
	source := "# Title\n\n```json\n" + fenced + "\n```\n"
	from := uint32(strings.Index(source, fenced))
	tree, err := gotreesitter.NewParser(child.Language()).Parse([]byte(fenced))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	matches := injected.Execute(tree)
	inside := 0
	for _, r := range h.Highlight([]byte(source)) {
		if r.StartByte < from || r.EndByte > from+uint32(len(fenced)) {
			if r.PatternIndex >= document.PatternCount() {
				t.Errorf("%+v lies outside the fence and names an injected pattern", r)
			}
			continue
		}
		inside++
		index := r.PatternIndex - document.PatternCount()
		r.StartByte, r.EndByte = r.StartByte-from, r.EndByte-from
		if !patternCaptures(matches, index, r) {
			t.Errorf("JSON pattern %d does not capture %+v (%q)", index, r, fenced[r.StartByte:r.EndByte])
		}
	}
	if inside < 3 {
		t.Errorf("%d highlighted ranges inside the fence, want the key, the number and the constant", inside)
	}
}
