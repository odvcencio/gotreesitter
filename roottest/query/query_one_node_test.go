package query_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// TestOneNodeMatchesAllGrammars runs the queries of each grammar twice over its sample.
// The second run has a match limit that no query reaches. It makes the cursor give each
// match a state, and each pattern states of its own, as C does. Both runs must return the
// same matches in the same order.
func TestOneNodeMatchesAllGrammars(t *testing.T) {
	queries, stateless, all := 0, 0, 0
	for _, entry := range grammars.AllLanguages() {
		sources := map[string]string{"highlights": entry.HighlightQuery, "tags": entry.TagsQuery}
		t.Run(entry.Name, func(t *testing.T) {
			b, err := loadQueryLangBundle(entry.Name)
			if err != nil {
				t.Fatal(err)
			}
			sample := grammars.ParseSmokeSample(entry.Name)
			// The second text has an error, and most of the first.
			for _, src := range []string{sample, sample[len(sample)/3:] + "\n" + sample} {
				tree, reader, err := parseCcoreTree(b, []byte(src))
				if err != nil {
					t.Fatal(err)
				}
				for kind, source := range sources {
					if source == "" {
						continue
					}
					q, compErr := query.Compile(b.qLang, source)
					if compErr != nil {
						continue // the tests of the queries themselves report it
					}
					queries++
					for _, captures := range []bool{false, true} {
						got, n := cursorMatches(q, reader, reader.RootNode(tree.Root()), math.MaxUint32, captures)
						want, none := cursorMatches(q, reader, reader.RootNode(tree.Root()), math.MaxUint32-1, captures)
						if none != 0 {
							t.Fatalf("%s: %d matches have no state under a match limit", kind, none)
						}
						stateless, all = stateless+n, all+len(got)
						if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
							t.Fatalf("%s, NextCapture %v: the runs differ\nwithout states:\n%.2000s\n\nwith states:\n%.2000s", kind, captures, g, w)
						}
					}
				}
				tree.Release()
			}
		})
	}
	t.Logf("%d queries, %d matches, %d without a state", queries, all, stateless)
	if queries < 400 || stateless*5 < all {
		t.Errorf("%d queries and %d of %d matches without a state: the test compares too little", queries, stateless, all)
	}
}

// cursorMatches returns a line for each match, and how many matches had no state.
func cursorMatches(q *query.Query, reader ccore.NodeReader, root ccore.Node, limit uint32, captures bool) (out []string, stateless int) {
	cur := query.NewCursor()
	cur.SetMatchLimit(limit)
	cur.Exec(q, reader, root)
	for {
		var m query.NodeMatch
		var index uint32
		var ok bool
		if captures {
			m, index, ok = cur.NextCapture()
		} else {
			m, ok = cur.NextMatch()
		}
		if !ok {
			return out, stateless
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d of match %d pattern %d:", index, m.ID, m.PatternIndex)
		for _, c := range m.Captures {
			kept := cur.Kept(c.Node)
			fmt.Fprintf(&b, " %d=%d@%d^%d[%d:%d]", c.Index, kept.Node.H, kept.Node.Start.Bytes(), kept.Parent, c.StartByte, c.EndByte)
		}
		out = append(out, b.String())
		if len(m.Captures) != 0 && m.StateSerial == 0 {
			stateless++
		}
	}
}
