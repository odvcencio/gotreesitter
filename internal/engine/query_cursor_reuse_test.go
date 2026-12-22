package engine_test

import (
	"fmt"
	"runtime"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func cursorReuseFixture(t *testing.T) (*gts.Query, *gts.Tree) {
	t.Helper()
	lang := grammars.GoLanguage()
	tree, err := gts.NewParser(lang).Parse([]byte("package p\n\nfunc f(a int) int { return a + 1 }\n\nvar b, c = f(2), 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Release)
	q, err := gts.NewQuery(`(identifier) @name (int_literal) @number (call_expression function: (_) @call)`, lang)
	if err != nil {
		t.Fatal(err)
	}
	return q, tree
}

func execOn(q *gts.Query, tree *gts.Tree) *gts.QueryCursor {
	return q.Exec(tree.RootNode(), tree.Language(), tree.Source())
}

func remainingMatches(c *gts.QueryCursor) (matches []gts.QueryMatch) {
	for m, ok := c.NextMatch(); ok; m, ok = c.NextMatch() {
		matches = append(matches, m)
	}
	return matches
}

func matchesText(matches []gts.QueryMatch) (text string) {
	for _, m := range matches {
		text += fmt.Sprint(m.PatternIndex)
		for _, c := range m.Captures {
			text += fmt.Sprint(" ", c.Name, c.Node.Range())
		}
		text += "\n"
	}
	return text
}

// A query that went to its end leaves its buffers to the next one, so a query of a small
// tree does not pay for buffers of its own.
func TestFinishedQueryCursorLeavesItsBuffers(t *testing.T) {
	if raceEnabled {
		t.Skip("under the race detector, sync.Pool drops a part of what it is given")
	}
	q, tree := cursorReuseFixture(t)
	for name, next := range map[string]func(*gts.QueryCursor) bool{
		"NextMatch":   func(c *gts.QueryCursor) bool { _, ok := c.NextMatch(); return ok },
		"NextCapture": func(c *gts.QueryCursor) bool { _, ok := c.NextCapture(); return ok },
	} {
		const runs = 200
		var before, after runtime.MemStats
		for i := range runs + 1 {
			if i == 1 {
				runtime.ReadMemStats(&before) // the first run also makes the nodes
			}
			for c := execOn(q, tree); next(c); {
			}
		}
		runtime.ReadMemStats(&after)
		if got := (after.TotalAlloc - before.TotalAlloc) / runs; got > 8<<10 {
			t.Errorf("%s: a query of %d bytes of source allocates %d bytes, want at most %d", name, len(tree.Source()), got, 8<<10)
		}
	}
}

// A finished cursor must not reach the query that uses its buffers now, and its matches
// must stay as they were.
func TestFinishedQueryCursorIsCutOff(t *testing.T) {
	q, tree := cursorReuseFixture(t)
	want := matchesText(remainingMatches(execOn(q, tree)))
	if want == "" {
		t.Fatal("the query has no matches")
	}
	for name, use := range map[string]func(*gts.QueryCursor){
		"SetByteRange":       func(c *gts.QueryCursor) { c.SetByteRange(0, 1) },
		"SetPointRange":      func(c *gts.QueryCursor) { c.SetPointRange(gts.Point{}, gts.Point{Column: 1}) },
		"SetMaxStartDepth":   func(c *gts.QueryCursor) { c.SetMaxStartDepth(0) },
		"SetMatchWorkBudget": func(c *gts.QueryCursor) { c.SetMatchWorkBudget(1) },
		"SetMatchLimit":      func(c *gts.QueryCursor) { c.SetMatchLimit(1) },
		"NextMatch":          func(c *gts.QueryCursor) { c.NextMatch() },
		"NextCapture":        func(c *gts.QueryCursor) { c.NextCapture() },
	} {
		finished := execOn(q, tree)
		before := remainingMatches(finished)
		running := execOn(q, tree)
		first, _ := running.NextMatch()
		use(finished)
		if got := matchesText(append([]gts.QueryMatch{first}, remainingMatches(running)...)); got != want {
			t.Errorf("%s on a finished cursor changed the next query:\n%swant\n%s", name, got, want)
		}
		if got := matchesText(before); got != want {
			t.Errorf("%s: the matches of the finished cursor changed:\n%swant\n%s", name, got, want)
		}
	}
}

// What limits one query must not limit the next one, which can get its buffers.
func TestLimitedQueryDoesNotLimitTheNext(t *testing.T) {
	q, tree := cursorReuseFixture(t)
	want := matchesText(remainingMatches(execOn(q, tree)))
	for name, limit := range map[string]func(*gts.QueryCursor){
		"SetByteRange":       func(c *gts.QueryCursor) { c.SetByteRange(0, 12) },
		"SetPointRange":      func(c *gts.QueryCursor) { c.SetPointRange(gts.Point{}, gts.Point{Row: 1}) },
		"SetMaxStartDepth":   func(c *gts.QueryCursor) { c.SetMaxStartDepth(0) },
		"SetMatchWorkBudget": func(c *gts.QueryCursor) { c.SetMatchWorkBudget(1) },
		"SetMatchLimit":      func(c *gts.QueryCursor) { c.SetMatchLimit(1) },
	} {
		limited := execOn(q, tree)
		limit(limited)
		if got := matchesText(remainingMatches(limited)); got == want {
			t.Errorf("%s: the limited query has every match, so it proves nothing", name)
		}
		if got := matchesText(remainingMatches(execOn(q, tree))); got != want {
			t.Errorf("after %s, the next query has other matches:\n%swant\n%s", name, got, want)
		}
	}
}
