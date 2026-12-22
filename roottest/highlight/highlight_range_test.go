package highlight_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// cutRanges returns the parts of sorted ranges between start and end.
func cutRanges(ranges []gotreesitter.HighlightRange, start, end uint32) []gotreesitter.HighlightRange {
	var out []gotreesitter.HighlightRange
	for _, r := range ranges {
		r.StartByte, r.EndByte = max(r.StartByte, start), min(r.EndByte, end)
		if r.StartByte < r.EndByte {
			out = append(out, r)
		}
	}
	return out
}

// highlightRangeSamples returns the sources that the range tests highlight in a language:
// its smoke sample three times over, and the first two thirds of that, which mostly end
// in an error.
func highlightRangeSamples(name string) [][]byte {
	sample := grammars.ParseSmokeSample(name)
	if len(sample) > 1500 {
		sample = sample[:1500]
	}
	long := strings.Repeat(sample+"\n", 3)
	return [][]byte{[]byte(long), []byte(long[:len(long)*2/3])}
}

// TestHighlightTreeRangeIsPartOfTheWhole wants the highlights of a range to be those of
// the whole document, cut at the ends of the range, for each shipped highlight query.
func TestHighlightTreeRangeIsPartOfTheWhole(t *testing.T) {
	t.Cleanup(func() { grammars.PurgeEmbeddedLanguageCache() })
	compared, colored := 0, 0
	for _, entry := range grammars.AllLanguages() {
		if strings.TrimSpace(entry.HighlightQuery) == "" {
			continue
		}
		h, _ := highlighterForEntry(t, entry.Name)
		for _, source := range highlightRangeSamples(entry.Name) {
			whole, tree := h.HighlightIncremental(source, nil)
			n := uint32(len(source))
			for _, span := range [][2]uint32{
				{0, n}, {0, n / 2}, {n / 2, n}, {n / 3, n/3 + 1}, {n / 3, n * 2 / 3}, {n - 1, n + 100}, {n / 5, n/5 + 40},
			} {
				got, want := h.HighlightTreeRange(tree, span[0], span[1]), cutRanges(whole, span[0], span[1])
				if !slices.Equal(got, want) {
					t.Errorf("%s bytes %d to %d of %d: got%s\nwant%s", entry.Name, span[0], span[1], n,
						describeRanges(source, got), describeRanges(source, want))
				}
				compared++
				if len(want) > 0 {
					colored++
				}
			}
			if again := h.HighlightTreeRange(tree, 0, n); !slices.Equal(again, whole) {
				t.Errorf("%s: a range left its mark on the highlighter", entry.Name)
			}
			tree.Release()
		}
		grammars.UnloadEmbeddedLanguage(entry.Name + ".bin")
	}
	t.Logf("%d ranges compared, %d with a color", compared, colored)
	if compared < 2800 || colored < 2000 {
		t.Fatalf("only %d ranges were compared, %d of them with a color", compared, colored)
	}
}

// TestHighlightTreeRangeEdges covers ranges without a highlight.
func TestHighlightTreeRangeEdges(t *testing.T) {
	h, _ := highlighterForEntry(t, "json")
	source := []byte(`{"key": [1, true]}`)
	_, tree := h.HighlightIncremental(source, nil)
	defer tree.Release()
	for _, span := range [][2]uint32{{0, 0}, {5, 5}, {9, 3}, {18, 40}, {^uint32(0), ^uint32(0)}} {
		if got := h.HighlightTreeRange(tree, span[0], span[1]); got != nil {
			t.Errorf("bytes %d to %d: %v, want nothing", span[0], span[1], got)
		}
	}
	if got := h.HighlightTreeRange(nil, 0, 10); got != nil {
		t.Errorf("no tree: %v, want nothing", got)
	}
	// Half a string keeps the color of the string.
	if got := h.HighlightTreeRange(tree, 2, 4); len(got) != 1 || got[0].StartByte != 2 || got[0].EndByte != 4 {
		t.Errorf("bytes 2 to 4: %v, want one range of both bytes", got)
	}
}

// TestHighlightTreeRangeInjections wants each fence that the range touches to be
// highlighted, and no other to be parsed.
func TestHighlightTreeRangeInjections(t *testing.T) {
	h, _ := highlighterForEntry(t, "markdown")
	fence := "Text.\n\n```go\npackage p\n\nfunc name() int { return 1 }\n```\n\n```json\n{\"key\": [1, true]}\n```\n\n"
	source := []byte("# Title\n\n" + strings.Repeat(fence, 40))
	whole, tree := h.HighlightIncremental(source, nil)
	defer tree.Release()
	check := func(start, end uint32) {
		t.Helper()
		if got, want := h.HighlightTreeRange(tree, start, end), cutRanges(whole, start, end); !slices.Equal(got, want) {
			t.Fatalf("bytes %d to %d: got%s\nwant%s", start, end, describeRanges(source, got), describeRanges(source, want))
		}
	}
	for start := uint32(0); start < uint32(len(source)); start += 61 {
		check(start, start+90)
	}
	// A short range can touch no highlight of a fence that has some, such as the p of
	// "package p". The fence must not be wrapped then.
	for start := uint32(0); start < uint32(len(fence)); start++ {
		check(start, start+1)
		check(start, start+3)
	}
	all := testing.AllocsPerRun(5, func() { h.HighlightTreeRange(tree, 0, uint32(len(source))) })
	one := testing.AllocsPerRun(5, func() { h.HighlightTreeRange(tree, 0, 60) })
	if one > all/8 {
		t.Errorf("one fence of 80 makes %.0f allocations, all of them %.0f", one, all)
	}
}

// TestHighlightTreeRangeUTF16 wants the same for a range in UTF-16 code units.
func TestHighlightTreeRangeUTF16(t *testing.T) {
	h, _ := highlighterForEntry(t, "json")
	source := utf16.Encode([]rune(`{"ключ": ["😀", 12, true], "key": 1}`))
	whole, tree := h.HighlightIncrementalUTF16(source, nil)
	defer tree.Release()
	n := uint32(len(source))
	pair := uint32(slices.Index(source, 0xD83D)) // the first half of the emoji
	for start := uint32(0); start <= n; start++ {
		for end := start + 1; end <= n+2; end++ {
			from, to := start, min(end, n)
			if from == pair+1 {
				from--
			}
			if to == pair+1 {
				to++
			}
			var want []gotreesitter.UTF16HighlightRange
			for _, r := range whole {
				r.StartCodeUnit, r.EndCodeUnit = max(r.StartCodeUnit, from), min(r.EndCodeUnit, to)
				if r.StartCodeUnit < r.EndCodeUnit {
					want = append(want, r)
				}
			}
			got := h.HighlightTreeRangeUTF16(tree, start, end)
			for i := range got {
				got[i].StartPoint, got[i].EndPoint = gotreesitter.Point{}, gotreesitter.Point{}
			}
			for i := range want {
				want[i].StartPoint, want[i].EndPoint = gotreesitter.Point{}, gotreesitter.Point{}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("code units %d to %d: got %+v\nwant %+v", start, end, got, want)
			}
		}
	}
	if got := h.HighlightTreeRangeUTF16(tree, 4, 4); got != nil {
		t.Errorf("an empty range has highlights: %v", got)
	}
}
