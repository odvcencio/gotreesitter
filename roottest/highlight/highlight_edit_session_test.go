package highlight_test

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// TestHighlightEditSessionWithInjections edits a Markdown file at random places. After
// each edit the highlighter that has seen the whole session must return what a new one
// returns, for the whole file and for a part of it.
func TestHighlightEditSessionWithInjections(t *testing.T) {
	const fence = "```"
	source := []byte("# One\n\n" + fence + "go\nx := f(1) // a\n" + fence + "\n\nText\n\n" +
		fence + "json\n{\"a\": [1, true]}\n" + fence + "\n\n- two\n\n  " + fence + "python\n  def g(): return 2\n  " + fence + "\n\n" +
		fence + "json\n{\"a\": [1, true]}\n" + fence + "\n")
	insert := []string{"x", "\n", " ", "\"", "1", fence, "\n" + fence + "\n", "# ", "}", "go", "json"}
	h, _ := highlighterForEntry(t, "markdown")
	ranges, tree := h.HighlightIncremental(source, nil)
	rng := rand.New(rand.NewSource(1))
	for step := 0; step < 400; step++ {
		start := rng.Intn(len(source))
		end, text := start, insert[rng.Intn(len(insert))]
		if len(source) > 160 {
			end, text = min(len(source), start+1+rng.Intn(3)), ""
		}
		next := slices.Concat(source[:start], []byte(text), source[end:])
		tree.Edit(gotreesitter.InputEdit{
			StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + len(text)),
			StartPoint: pointAt(source, start), OldEndPoint: pointAt(source, end), NewEndPoint: pointAt(next, start+len(text)),
		})
		old := tree
		ranges, tree = h.HighlightIncremental(next, old)
		old.Release()
		source = next

		fresh, _ := highlighterForEntry(t, "markdown")
		if want := fresh.HighlightTreeRange(tree, 0, uint32(len(source))); !slices.Equal(ranges, want) {
			t.Fatalf("step %d: got%s\nwant%s", step, describeRanges(source, ranges), describeRanges(source, want))
		}
		if step%3 == 0 {
			from := uint32(rng.Intn(len(source)))
			got, want := h.HighlightTreeRange(tree, from, from+60), cutRanges(ranges, from, from+60)
			if !slices.Equal(got, want) {
				t.Fatalf("step %d, bytes from %d: got%s\nwant%s", step, from, describeRanges(source, got), describeRanges(source, want))
			}
		}
	}
}
