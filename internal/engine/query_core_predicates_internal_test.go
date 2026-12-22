package engine

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/query"
)

// TestCoreNodePredicatesMatchPublic compares the two evaluators of the node predicates,
// the one on the nodes that the query cursor kept and the one on public nodes, for
// every capture of a query. The query starts at the root and at each node below it,
// because the nodes above the start node count as ancestors too. It is an internal test
// because the core evaluator and the captures it reads are not exported.
func TestCoreNodePredicatesMatchPublic(t *testing.T) {
	lang := buildArithmeticLanguage()
	src := []byte("1+2+3")
	tree, err := NewParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	o := tree.RootNode().owner

	var starts []*Node
	types := map[string]bool{"nonexistent_type": true}
	Walk(tree.RootNode(), func(n *Node, _ int) WalkAction {
		starts = append(starts, n)
		types[n.Type(lang)] = true
		return WalkContinue
	})

	results := map[bool]int{}
	for _, kind := range []string{"has-parent?", "not-has-parent?", "has-ancestor?", "not-has-ancestor?"} {
		for typ := range types {
			q, err := NewQuery(`((_) @n (#`+kind+` @n "`+typ+`"))`, lang)
			if err != nil {
				t.Fatal(err)
			}
			cq, meta, _, ok := q.ensureCorePlan(lang)
			if !ok {
				t.Fatal("no core plan")
			}
			preds, ids := q.patterns[0].predicates, meta[0].predCaptureIDs
			for i, start := range starts {
				cur := query.NewCursor()
				cur.Exec(cq, o.rd, *start.core())
				nodes := captureNodes{o: o, cur: cur, start: start}
				for {
					m, ok := cur.NextMatch()
					if !ok {
						break
					}
					core := q.coreMatchesNodePredicatesList(preds, ids, m.Captures, cur, o.rd, start, lang)
					public := q.matchesPredicates(preds, nodes.appendTo(nil, cq, m.Captures), lang, src)
					if core != public {
						t.Errorf("#%s %q from node %d, capture %+v: core = %t, public = %t", kind, typ, i, m.Captures[0], core, public)
					}
					results[core]++
				}
			}
		}
	}
	if results[true] == 0 || results[false] == 0 {
		t.Fatalf("%d predicates hold and %d do not: the test compares nothing", results[true], results[false])
	}
}
