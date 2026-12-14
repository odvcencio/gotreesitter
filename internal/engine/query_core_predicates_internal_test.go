package engine

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/query"
)

// TestCoreNodePredicatesUnresolvedCaptureMatchesPublic checks that a
// capture whose node path does not resolve from the start node fails
// every node predicate in the core evaluator, as it does in the public
// evaluator on the capture materializeCaptures would build. A negated
// predicate must not pass on an unresolved capture. It is an internal
// test because the core evaluator and the capture types it reads are
// not exported.
func TestCoreNodePredicatesUnresolvedCaptureMatchesPublic(t *testing.T) {
	lang := buildArithmeticLanguage()
	src := []byte("1+2")
	tree, err := NewParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := tree.RootNode()
	if root.ChildCount() < 3 {
		t.Fatalf("root has %d children", root.ChildCount())
	}
	start := root.Child(0)
	outside := root.Child(2)
	o := root.owner
	for _, kind := range []string{"not-has-parent?", "not-has-ancestor?", "has-parent?", "has-ancestor?"} {
		q, err := NewQuery(`((_) @n (#`+kind+` @n "nonexistent_type"))`, lang)
		if err != nil {
			t.Fatal(err)
		}
		preds := q.patterns[0].predicates
		ids := make([][2]uint16, len(preds))
		for i := range ids {
			ids[i] = [2]uint16{0, 0xffff}
		}
		caps := []query.NodeCapture{{Index: 0, Node: outside.value}}
		cur := query.NewCursor()
		core := q.coreMatchesNodePredicatesList(preds, ids, caps, cur, o.rd, start, start.value, lang)
		resolved := o.resolveNode(cur, start, start.value, outside.value, nil)
		pub := q.matchesPredicates(preds, []QueryCapture{{CaptureName: "n", Node: resolved}}, lang, src)
		if core != pub {
			t.Errorf("#%s on an unresolved capture: core = %t, public = %t", kind, core, pub)
		}
		if core {
			t.Errorf("#%s on an unresolved capture: core = true, want false", kind)
		}
	}
}
