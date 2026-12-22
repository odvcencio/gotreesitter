package engine_test

import (
	"fmt"
	"math/rand"
	"sync"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// queryAllNodes runs source on tree with the public cursor and returns the
// number of captures.
func queryAllNodes(t testing.TB, tree *gts.Tree, lang *gts.Language, source string) int {
	t.Helper()
	q, err := gts.NewQuery(source, lang)
	if err != nil {
		t.Fatal(err)
	}
	cursor := q.Exec(tree.RootNode(), lang, tree.Source())
	captures := 0
	for {
		m, ok := cursor.NextMatch()
		if !ok {
			return captures
		}
		captures += len(m.Captures)
	}
}

// damaged returns src with a tenth of its bytes gone from the middle.
func damaged(src []byte) []byte {
	from := len(src) / 2
	to := min(len(src), from+len(src)/10+1)
	return append(append([]byte(nil), src[:from]...), src[to:]...)
}

// TestQueryNodesEqualCoreChildren: a query makes nodes from what its cursor
// recorded, without looking the captures up in the tree. In every grammar each
// of them must be what the core gives for that place in the tree: record, start,
// alias, fields and supertypes.
func TestQueryNodesEqualCoreChildren(t *testing.T) {
	languages, nodes := 0, 0
	for i, entry := range grammars.AllLanguages() {
		if raceEnabled && i%8 != 0 {
			continue
		}
		lang := entry.Language()
		sample := []byte(grammars.ParseSmokeSample(entry.Name))
		if lang == nil || len(sample) == 0 {
			t.Errorf("%s: no language or no sample: the test would compare nothing", entry.Name)
			continue
		}
		queries := []string{"(_) @node"}
		if entry.HighlightQuery != "" {
			queries = append(queries, entry.HighlightQuery)
		}
		compared := 0
		for _, src := range [][]byte{sample, damaged(sample)} {
			for _, source := range queries {
				tree, err := ccoreRouteParser(lang).Parse(src)
				if err != nil || tree == nil {
					t.Fatalf("%s: parse: %v", entry.Name, err)
				}
				queryAllNodes(t, tree, lang, source)
				n, diff := CcoreTestNodeValues(tree)
				if diff != "" {
					t.Errorf("%s: %s", entry.Name, diff)
				}
				compared += n
				tree.Release()
			}
		}
		if compared > 0 {
			languages++
		}
		nodes += compared
	}
	t.Logf("%d nodes in %d languages", nodes, languages)
	if want := len(grammars.AllLanguages()); !raceEnabled && languages < want*9/10 {
		t.Fatalf("queries made nodes in %d of %d languages", languages, want)
	}
}

// TestQueryNodesShareBlocks: the nodes of a tree come from blocks, so a query
// does not allocate for each node it returns.
func TestQueryNodesShareBlocks(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector allocates")
	}
	lang := ccoreRouteLang(t, "json")
	q, err := gts.NewQuery("(_) @node", lang)
	if err != nil {
		t.Fatal(err)
	}
	parser, src := ccoreRouteParser(lang), ccoreJSONSource(500)
	run := func(query bool) (captures int) {
		tree, err := parser.Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if !query {
			return 0
		}
		cursor := q.Exec(tree.RootNode(), lang, src)
		for {
			m, ok := cursor.NextMatch()
			if !ok {
				return captures
			}
			captures += len(m.Captures)
		}
	}
	captures := run(true)
	if captures < 3000 {
		t.Fatalf("%d captures: the test needs a few thousand nodes", captures)
	}
	parse := testing.AllocsPerRun(5, func() { run(false) })
	both := testing.AllocsPerRun(5, func() { run(true) })
	if perNode := (both - parse) / float64(captures); perNode > 0.1 {
		t.Fatalf("a query that returns %d nodes makes %.0f allocations, %.2f for each node; want at most 0.10", captures, both-parse, perNode)
	}
}

// TestTreeEditLeavesNodesUntilRead: Tree.Edit does not touch the nodes that
// exist. Reading one brings it up to date, and with it only its ancestors and
// their children.
func TestTreeEditLeavesNodesUntilRead(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(400)
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	all := ccoreSparseAll(tree)
	last := all[len(all)-1]
	end := last.EndByte()
	refreshed := func() int64 {
		_, _, counters := CcoreTestViewCounters()
		return counters["sparse_refreshed"]
	}
	before := refreshed()
	for at := range 3 {
		var edit gts.InputEdit
		src, edit = ccoreInsert(src, at, ' ')
		tree.Edit(edit)
	}
	if n := refreshed() - before; n != 0 {
		t.Fatalf("three edits updated %d of %d nodes; want 0", n, len(all))
	}
	if got := last.EndByte(); got != end+3 {
		t.Fatalf("the last node ends at byte %d after three inserts, want %d", got, end+3)
	}
	if n := refreshed() - before; n == 0 || n > int64(len(all)/4) {
		t.Fatalf("reading one node updated %d of %d nodes", n, len(all))
	}
	if _, diff := CcoreTestNodeValues(tree); diff != "" {
		t.Fatal(diff)
	}
	for i, n := range ccoreSparseAll(tree) {
		if n != all[i] {
			t.Fatalf("node %d is another *Node after the edits", i)
		}
	}
}

// TestTreeEditThenConcurrentReads reads an edited tree from many goroutines at
// once: some bring the same nodes up to date, some make new ones. Every one must
// see the values of a tree that one goroutine reads. The race detector checks
// the rest.
func TestTreeEditThenConcurrentReads(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(150)
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	q, err := gts.NewQuery("(pair key: (_) @key value: (_) @value)", lang)
	if err != nil {
		t.Fatal(err)
	}
	queryAllNodes(t, tree, lang, "(object) @object")
	for round := range 4 {
		var edit gts.InputEdit
		src, edit = ccoreInsert(src, 1+round, ' ')
		tree.Edit(edit)
		twin := tree.Copy()
		want := make([]string, 0, 1024)
		for _, n := range ccoreSparseAll(twin) {
			want = append(want, fmt.Sprint(n.Range(), n.Symbol(), n.ChildCount(), n.HasChanges()))
		}
		var wg sync.WaitGroup
		for reader := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if reader%4 == 3 {
					cursor := q.Exec(tree.RootNode(), lang, src)
					for m, ok := cursor.NextMatch(); ok; m, ok = cursor.NextMatch() {
						for _, c := range m.Captures {
							if c.Node.Parent().Type(lang) != "pair" {
								t.Errorf("round %d: the parent of @%s is a %s", round, c.Name, c.Node.Parent().Type(lang))
								return
							}
						}
					}
					return
				}
				all := ccoreSparseAll(tree)
				order := rand.New(rand.NewSource(int64(reader))).Perm(len(all))
				for _, i := range order {
					n := all[i]
					if got := fmt.Sprint(n.Range(), n.Symbol(), n.ChildCount(), n.HasChanges()); got != want[i] {
						t.Errorf("round %d, reader %d, node %d: have %s, want %s", round, reader, i, got, want[i])
						return
					}
				}
			}()
		}
		wg.Wait()
		twin.Release()
	}
}

// TestNodesAfterRelease: a node that the caller kept too long answers with zero
// values, also when an edit left it out of date.
func TestNodesAfterRelease(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(20)
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	all := ccoreSparseAll(tree)
	_, edit := ccoreInsert(src, 1, ' ')
	tree.Edit(edit)
	all[1].StartByte() // up to date; the nodes below it are not
	tree.Release()
	for i, n := range all {
		if n.StartByte() != 0 || n.EndByte() != 0 || n.ChildCount() != 0 || n.Child(0) != nil || n.Children() != nil ||
			n.NextSibling() != nil || n.IsNamed() || n.HasChanges() || n.FieldNameForChild(0, lang) != "" {
			t.Fatalf("node %d answers after Release", i)
		}
	}
}
