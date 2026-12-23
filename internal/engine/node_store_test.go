package engine_test

import (
	"fmt"
	"math/rand"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// TestOnlyTheNodesAskedFor: a query, a lookup by position and a cursor make the nodes that
// they return, and none of those above or next to them.
func TestOnlyTheNodesAskedFor(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(300)
	captures := func(source string) func(*gts.Tree) []*gts.Node {
		q, err := gts.NewQuery(source, lang)
		if err != nil {
			t.Fatal(err)
		}
		return func(tree *gts.Tree) (nodes []*gts.Node) {
			for _, m := range q.ExecuteNode(tree.RootNode(), lang, src) {
				for _, c := range m.Captures {
					nodes = append(nodes, c.Node)
				}
			}
			return nodes
		}
	}
	at := uint32(len(src) / 2)
	for _, c := range []struct {
		name string
		ask  func(*gts.Tree) []*gts.Node
	}{
		{"a query for one node", captures("(pair) @pair")},
		{"a query for a node and its children", captures("(pair key: (_) @key value: (_) @value)")},
		{"a lookup by byte", func(tree *gts.Tree) []*gts.Node {
			return []*gts.Node{tree.RootNode().DescendantForByteRange(at, at+1)}
		}},
		{"a cursor", func(tree *gts.Tree) []*gts.Node {
			cursor := gts.NewTreeCursorFromTree(tree)
			for cursor.GotoFirstChildForByte(at) >= 0 {
			}
			return []*gts.Node{cursor.CurrentNode()}
		}},
	} {
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		asked := map[*gts.Node]bool{}
		for _, n := range c.ask(tree) {
			asked[n] = true
			if n.Parent() == nil {
				t.Fatalf("%s: a node without a parent: the test needs one far from the root", c.name)
			}
		}
		tree.Release()
		// Again without the calls of Parent.
		if tree, err = ccoreRouteParser(lang).Parse(src); err != nil {
			t.Fatal(err)
		}
		c.ask(tree)
		if made, _ := CcoreTestViewHeaders(tree); made != int64(1+len(asked)) {
			t.Errorf("%s: %d nodes besides the root, want %d", c.name, made-1, len(asked))
		}
		tree.Release()
	}
}

// TestParentOfCapturedNodes: Parent finds the node above one that was made without it. In
// every grammar that is the Node that the way down from the root gives, whichever of them is
// asked for first, and also after an edit.
func TestParentOfCapturedNodes(t *testing.T) {
	nodes := 0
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
		q, err := gts.NewQuery("_ @node", lang)
		if err != nil {
			t.Fatalf("%s: %v", entry.Name, err)
		}
		for round, src := range [][]byte{sample, damaged(sample), sample, damaged(sample)} {
			tree, err := ccoreRouteParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("%s: parse: %v", entry.Name, err)
			}
			var captured []*gts.Node
			for _, m := range q.ExecuteNode(tree.RootNode(), lang, src) {
				captured = append(captured, m.Captures[0].Node)
			}
			rng := rand.New(rand.NewSource(int64(i)))
			rng.Shuffle(len(captured), func(a, b int) { captured[a], captured[b] = captured[b], captured[a] })
			captured = captured[:len(captured)/3+1] // Parent makes the others
			if round >= 2 {
				_, edit := ccoreInsert(src, len(src)/2, ' ')
				tree.Edit(edit)
			}
			parents := map[*gts.Node]*gts.Node{}
			for _, n := range captured {
				for up := n.Parent(); parents[n] == nil && up != nil; n, up = up, up.Parent() {
					parents[n] = up
				}
			}
			found := 0
			for _, n := range ccoreSparseAll(tree) {
				for i, child := range n.Children() {
					if child.Parent() != n || n.Child(i) != child {
						t.Fatalf("%s: child %d of a %s: its parent is %v, and Child gives %v", entry.Name, i, n.Type(lang), child.Parent(), n.Child(i))
					}
					if up, ok := parents[child]; ok {
						found++
						if up != n {
							t.Fatalf("%s: the parent of a captured %s is another Node than the way down gives", entry.Name, child.Type(lang))
						}
					}
				}
			}
			if found != len(parents) {
				t.Fatalf("%s: %d of %d captured nodes and nodes above them are among the children", entry.Name, found, len(parents))
			}
			if _, diff := CcoreTestNodeValues(tree); diff != "" {
				t.Fatalf("%s: %s", entry.Name, diff)
			}
			nodes += found
			tree.Release()
		}
	}
	if nodes < 4000 && !raceEnabled {
		t.Fatalf("%d nodes: the test compares too little", nodes)
	}
}

// TestSiblingsAndChildrenInAnyOrder: in every grammar, Child, NamedChild, NextSibling,
// PrevSibling and Parent agree with Children, whichever of them is asked for first.
func TestSiblingsAndChildrenInAnyOrder(t *testing.T) {
	type place struct{ parent, i int }
	calls := 0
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
		for round, src := range [][]byte{sample, damaged(sample), sample, damaged(sample)} {
			tree, err := ccoreRouteParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("%s: parse: %v", entry.Name, err)
			}
			_, edit := ccoreInsert(src, len(src)/3, ' ')
			if round == 2 {
				tree.Edit(edit)
			}
			// What Children gives in another tree says where each node is.
			twin := tree.Copy()
			all, places := []*gts.Node{twin.RootNode()}, []place{{-1, 0}}
			var kids [][]int
			for i := 0; i < len(all); i++ {
				kids = append(kids, nil)
				for j, child := range all[i].Children() {
					kids[i] = append(kids[i], len(all))
					all, places = append(all, child), append(places, place{i, j})
				}
			}
			same := func(what string, got *gts.Node, want int) *gts.Node {
				t.Helper()
				calls++
				if want < 0 {
					if got != nil {
						t.Fatalf("%s, round %d: %s gives a %s; there is none", entry.Name, round, what, got.Type(lang))
					}
					return nil
				}
				if w := all[want]; got == nil || got.Range() != w.Range() || got.Symbol() != w.Symbol() || got.ChildCount() != w.ChildCount() {
					t.Fatalf("%s, round %d: %s gives %v, want a %s at %v", entry.Name, round, what, got, w.Type(lang), w.Range())
				}
				return got
			}
			rng := rand.New(rand.NewSource(int64(i + round)))
			nodes := make([]*gts.Node, len(all)) // those of tree
			nodes[0] = tree.RootNode()
			know := []int{0}
			learn := func(what string, got *gts.Node, want int) {
				t.Helper()
				if same(what, got, want); want < 0 {
					return
				}
				if nodes[want] == nil {
					nodes[want] = got
					know = append(know, want)
				} else if nodes[want] != got {
					t.Fatalf("%s, round %d: %s gives another Node than an earlier call for the same place", entry.Name, round, what)
				}
			}
			for step := 0; step < 12*len(all); step++ {
				if round == 3 && step == 6*len(all) {
					tree.Edit(edit)
					twin.Edit(edit)
				}
				at := know[rng.Intn(len(know))]
				n, p := nodes[at], places[at]
				sibling := func(d int) int {
					if p.parent < 0 || p.i+d < 0 || p.i+d >= len(kids[p.parent]) {
						return -1
					}
					return kids[p.parent][p.i+d]
				}
				switch rng.Intn(6) {
				case 0:
					learn("Parent", n.Parent(), p.parent)
				case 1:
					learn("NextSibling", n.NextSibling(), sibling(1))
				case 2:
					learn("PrevSibling", n.PrevSibling(), sibling(-1))
				case 3:
					i, want := rng.Intn(len(kids[at])+1), -1
					if i < len(kids[at]) {
						want = kids[at][i]
					}
					learn("Child", n.Child(i), want)
				case 4:
					for i, want := range kids[at] {
						learn("Child in a loop", n.Child(i), want)
					}
				case 5:
					named := 0
					for _, want := range kids[at] {
						if all[want].IsNamed() {
							learn("NamedChild", n.NamedChild(named), want)
							named++
						}
					}
				}
			}
			if _, diff := CcoreTestNodeValues(tree); diff != "" {
				t.Fatalf("%s, round %d: %s", entry.Name, round, diff)
			}
			twin.Release()
			tree.Release()
		}
	}
	if calls < 100_000 && !raceEnabled {
		t.Fatalf("%d calls: the test compares too little", calls)
	}
}

// TestLongListsInOneWalk: a loop with Child, NamedChild or NextSibling takes time in
// proportion to the number of children, also in a list that has no hidden nodes in it.
func TestLongListsInOneWalk(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector takes other times")
	}
	lang := ccoreRouteLang(t, "json")
	open := func(count int) *gts.Tree { // nothing but opened arrays: an error node has them all as children
		tree, err := ccoreRouteParser(lang).Parse([]byte(strings.Repeat("[1 ", count)))
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		if n := tree.RootNode().ChildCount(); n < count {
			t.Fatalf("setup: the root has %d children, want at least %d", n, count)
		}
		return tree
	}
	small, large := open(500), open(8000)
	defer small.Release()
	defer large.Release()
	for name, loop := range map[string]func(root *gts.Node) (n, want int){
		"Child": func(root *gts.Node) (n, want int) {
			for i := 0; root.Child(i) != nil; i++ {
				n++
			}
			return n, root.ChildCount()
		},
		"Child reverse": func(root *gts.Node) (n, want int) {
			for i := root.ChildCount() - 1; i >= 0; i-- {
				if root.Child(i) != nil {
					n++
				}
			}
			return n, root.ChildCount()
		},
		"NamedChild": func(root *gts.Node) (n, want int) {
			for i := 0; root.NamedChild(i) != nil; i++ {
				n++
			}
			return n, root.NamedChildCount()
		},
		"NamedChild reverse": func(root *gts.Node) (n, want int) {
			for i := root.NamedChildCount() - 1; i >= 0; i-- {
				if root.NamedChild(i) != nil {
					n++
				}
			}
			return n, root.NamedChildCount()
		},
		"NextSibling": func(root *gts.Node) (n, want int) {
			for c := root.Child(0); c != nil; c = c.NextSibling() {
				n++
			}
			return n, root.ChildCount()
		},
		"Children": func(root *gts.Node) (n, want int) {
			return len(root.Children()), root.ChildCount()
		},
	} {
		best := func(tree *gts.Tree) time.Duration {
			least := time.Duration(1 << 62)
			for try := 0; try < 5; try++ {
				cp := tree.Copy()
				start := time.Now()
				n, want := loop(cp.RootNode())
				if d := time.Since(start); d < least {
					least = d
				}
				if n != want {
					t.Fatalf("%s: %d children, want %d", name, n, want)
				}
				cp.Release()
			}
			return least
		}
		// 16 times the length: 16 times as long, or 256 times if each call starts anew. The
		// long list then takes about a second. Less than 0.1 s says nothing: on Windows the
		// clock can stand still for some milliseconds.
		if a, b := best(small), best(large); b > 64*a && b > 100*time.Millisecond {
			t.Errorf("%s: %v for 500 opened arrays and %v for 8,000", name, a, b)
		}
	}
}

// TestNodesAreCountedOnDemand: all trees share the count of Nodes, so a program that reads
// trees on many processors must not change it. It starts when a test asks for it.
func TestNodesAreCountedOnDemand(t *testing.T) {
	restore := CcoreTestCountNodes(false)
	defer restore()
	lang := ccoreRouteLang(t, "json")
	tree, err := ccoreRouteParser(lang).Parse(ccoreJSONSource(20))
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	read := func(tree *gts.Tree) int64 { // what this makes and brings up to date
		all := ccoreSparseAll(tree)
		tree.Edit(gts.InputEdit{NewEndByte: 1, NewEndPoint: gts.Point{Column: 1}})
		for _, n := range all {
			n.StartByte()
		}
		return int64(len(all))
	}
	before, refreshed := CcoreTestNodeCounts()
	read(tree)
	if made, now := CcoreTestNodeCounts(); made != before || now != refreshed {
		t.Fatalf("counted %d nodes made and %d brought up to date before anybody asked", made-before, now-refreshed)
	}
	_, before, counters := CcoreTestViewCounters() // from here on they count
	refreshed = counters["sparse_refreshed"]
	other := tree.Copy()
	defer other.Release()
	want := read(other)
	_, made, counters := CcoreTestViewCounters()
	if made -= before; made != want {
		t.Errorf("counted %d nodes, want the %d of the copy, its root included", made, want)
	}
	if now := counters["sparse_refreshed"] - refreshed; now != want-1 {
		t.Errorf("counted %d nodes brought up to date, want the %d below the root", now, want-1)
	}
}

// TestHeldNodeKeepsOneBlock: a node that the caller holds after Release keeps the few nodes
// in memory that share a block with it, and not the rest of the tree.
func TestHeldNodeKeepsOneBlock(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(500)
	var freed atomic.Int64
	held, blocks := func() (*gts.Node, int) {
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		defer tree.Release()
		all := ccoreSparseAll(tree)
		first := CcoreTestNodeBlocks(tree)
		for _, n := range first {
			runtime.SetFinalizer(n, func(*gts.Node) { freed.Add(1) })
		}
		return all[len(all)-1], len(first)
	}()
	if blocks < 10 {
		t.Fatalf("%d blocks: the test needs a larger tree", blocks)
	}
	for try := 0; try < 200 && freed.Load() < int64(blocks-1); try++ {
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	if n := freed.Load(); n != int64(blocks-1) {
		t.Errorf("a node keeps %d of %d blocks in memory after Release, want its own", int64(blocks)-n, blocks)
	}
	runtime.KeepAlive(held)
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

// TestQueryTakesOnlyThePlacesItNeeds: a query takes places for nodes ahead of time. At its end
// it gives back those it did not use, and if the caller stops before the end, at most as many
// are lost as it used.
func TestQueryTakesOnlyThePlacesItNeeds(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(300)
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	made := 0
	for _, source := range []string{"(pair) @a", "(object) @a", "(pair key: (_) @a)", "(_) @a"} {
		before := CcoreTestViewTable(tree)
		queryAllNodes(t, tree, lang, source)
		made = CcoreTestViewTable(tree)
		if places := CcoreTestNodePlaces(tree); made == before || places != made {
			t.Errorf("%s: %d new nodes, and %d places for %d nodes; want new ones and a place for each", source, made-before, places, made)
		}
	}
	q, err := gts.NewQuery("(pair) @a", lang)
	if err != nil {
		t.Fatal(err)
	}
	for _, stop := range []int{1, 2, 3, 10, 100, 299} {
		twin := tree.Copy()
		cursor := q.Exec(twin.RootNode(), lang, src)
		for range stop {
			if _, ok := cursor.NextMatch(); !ok {
				t.Fatalf("fewer than %d matches", stop)
			}
		}
		if places, made := CcoreTestNodePlaces(twin), CcoreTestViewTable(twin); made != stop || places > 2*made {
			t.Errorf("stopped after %d matches: %d places for %d nodes, want at most twice as many", stop, places, made)
		}
		twin.Release()
	}
}

// TestQueriesInTurnKeepTheirNodes: when a query ends and another one has taken places behind
// its own, the places that it did not use must stay unused. Otherwise the next query would
// write its nodes over those of the other one.
func TestQueriesInTurnKeepTheirNodes(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	for _, items := range []int{3, 10, 50, 300} {
		src := ccoreJSONSource(items)
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		var cursors []*gts.QueryCursor
		for _, source := range []string{"(pair key: (_) @a)", "(pair value: (_) @a)"} {
			q, err := gts.NewQuery(source, lang)
			if err != nil {
				t.Fatal(err)
			}
			cursors = append(cursors, q.Exec(tree.RootNode(), lang, src))
		}
		for more := true; more; {
			for _, cursor := range cursors {
				_, more = cursor.NextMatch()
			}
		}
		pairs := CcoreTestViewTable(tree)
		if places := CcoreTestNodePlaces(tree); pairs == 0 || places == pairs {
			t.Fatalf("%d items: %d places for %d nodes: the test needs a query that left some unused", items, places, pairs)
		}
		queryAllNodes(t, tree, lang, "(_) @a")
		if n, diff := CcoreTestNodeValues(tree); diff != "" || n <= pairs {
			t.Errorf("%d items: %d nodes after %d: %s", items, n, pairs, diff)
		}
		tree.Release()
	}
}

// TestConcurrentQueriesMakeEachNodeOnce: queries make nodes without the lock of the tree. When
// several of them, and other readers, want the same nodes of a new tree at the same time, all
// of them must get the same *Node.
func TestConcurrentQueriesMakeEachNodeOnce(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(400)
	q, err := gts.NewQuery("(_) @node", lang)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		const queries = 6
		found := make([][]*gts.Node, queries)
		var others [2][]*gts.Node
		start := make(chan struct{})
		var wg sync.WaitGroup
		run := func(f func()) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				f()
			}()
		}
		for i := range found {
			run(func() {
				cursor := q.Exec(tree.RootNode(), lang, src)
				for m, ok := cursor.NextMatch(); ok; m, ok = cursor.NextMatch() {
					found[i] = append(found[i], m.Captures[0].Node)
				}
			})
		}
		run(func() { others[0] = ccoreSparseAll(tree) })
		run(func() {
			for cursor, ok := gts.NewTreeCursorFromTree(tree), true; ok; ok = cursor.GotoFirstChild() || cursor.GotoNextSibling() {
				others[1] = append(others[1], cursor.CurrentNode())
			}
		})
		close(start)
		wg.Wait()
		known := map[*gts.Node]bool{}
		for _, n := range ccoreSparseAll(tree) {
			known[n] = true
		}
		if len(found[0]) < 1000 || len(others[1]) < 2 {
			t.Fatalf("a query found %d nodes and a cursor %d: the test needs more", len(found[0]), len(others[1]))
		}
		for i, nodes := range append(found, others[:]...) {
			for j, n := range nodes {
				if !known[n] || i < queries && n != found[0][j] {
					t.Fatalf("reader %d has another *Node for its node %d, %s at %d", i, j, n.Type(lang), n.StartByte())
				}
			}
		}
		if diff := func() string { _, diff := CcoreTestNodeValues(tree); return diff }(); diff != "" {
			t.Fatal(diff)
		}
		tree.Release()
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

// publicMethods returns the exported methods of typ but the ones in skip. The
// tests below go through all of them, so a new method is covered from the start.
func publicMethods(typ reflect.Type, skip ...string) []reflect.Method {
	var out []reflect.Method
next:
	for i := range typ.NumMethod() {
		for _, name := range skip {
			if typ.Method(i).Name == name {
				continue next
			}
		}
		out = append(out, typ.Method(i))
	}
	return out
}

// call calls method m of on, with arguments that fit the start of a small JSON file.
func call(t testing.TB, m reflect.Method, on any, lang *gts.Language, src []byte) []reflect.Value {
	args := []reflect.Value{reflect.ValueOf(on)}
	for i := 1; i < m.Type.NumIn(); i++ {
		var arg any
		switch in := m.Type.In(i); in {
		case reflect.TypeFor[int]():
			arg = 0
		case reflect.TypeFor[uint32]():
			arg = uint32(5)
		case reflect.TypeFor[gts.Point]():
			arg = gts.Point{Row: 1, Column: 3}
		case reflect.TypeFor[gts.FieldID]():
			arg = gts.FieldID(1)
		case reflect.TypeFor[string]():
			arg = "key"
		case reflect.TypeFor[[]byte]():
			arg = src
		case reflect.TypeFor[*gts.Language]():
			arg = lang
		case reflect.TypeFor[gts.InputEdit](), reflect.TypeFor[*gts.Node](), reflect.TypeFor[*gts.Tree]():
			arg = reflect.Zero(in).Interface()
		default:
			t.Errorf("%s takes a %s: add a value for it here", m.Name, in)
			return nil
		}
		args = append(args, reflect.ValueOf(arg))
	}
	return m.Func.Call(args)
}

// text writes the answers of a call, and for a node its symbol and range.
func text(answers []reflect.Value) string {
	var out strings.Builder
	node := func(n *gts.Node) {
		if n == nil {
			out.WriteString("no node ")
			return
		}
		fmt.Fprint(&out, n.Symbol(), n.Range(), " ")
	}
	for _, v := range answers {
		switch v := v.Interface().(type) {
		case *gts.Node:
			node(v)
		case []*gts.Node:
			for _, n := range v {
				node(n)
			}
		case *gts.TreeCursor:
			node(v.CurrentNode())
		default:
			fmt.Fprintf(&out, "%v ", v)
		}
	}
	return out.String()
}

// TestEveryReaderOfAnOutOfDateNode calls each public method of a node that an
// edit left out of date while another goroutine brings its siblings, and so the
// node itself, up to date. Nothing else orders the two goroutines, so -race
// reports a method that reads the node without asking for the update first, on
// every run and whichever goroutine comes first.
func TestEveryReaderOfAnOutOfDateNode(t *testing.T) {
	type reader struct {
		reflect.Method
		on func(n *gts.Node, tree *gts.Tree) any
	}
	var readers []reader
	for _, m := range publicMethods(reflect.TypeFor[*gts.Node](), "Edit") {
		readers = append(readers, reader{m, func(n *gts.Node, _ *gts.Tree) any { return n }})
	}
	for _, m := range publicMethods(reflect.TypeFor[*gts.TreeCursor]()) {
		readers = append(readers, reader{m, func(n *gts.Node, tree *gts.Tree) any { return gts.NewTreeCursor(n, tree) }})
	}
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(len(readers)) // one object for each reader
	after, edit := ccoreInsert(src, 1, ' ')
	for _, state := range []struct {
		name string
		edit func(tree *gts.Tree)
	}{
		{"Tree.Edit", func(tree *gts.Tree) { tree.Edit(edit) }},
		{"Tree.Edit and Node.Edit", func(tree *gts.Tree) { tree.Edit(edit); tree.RootNode().Edit(edit) }},
	} {
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		array := tree.RootNode().Child(0)
		var objects [][]*gts.Node // the children of each object
		for _, n := range array.Children() {
			if n.Type(lang) == "object" {
				objects = append(objects, n.Children())
			}
		}
		if len(objects) != len(readers) {
			t.Fatalf("%d objects for %d readers", len(objects), len(readers))
		}
		state.edit(tree) // leaves all these nodes out of date
		twin := tree.Copy()
		array.Child(0).StartByte() // brings the objects up to date, and not their children
		for i, r := range readers {
			brace, pair := objects[i][0], objects[i][1]
			if !NodeOutOfDate(brace) || !NodeOutOfDate(pair) {
				t.Fatalf("%s: the children of object %d are up to date before the first read", state.name, i)
			}
			var answers []reflect.Value
			var both sync.WaitGroup
			both.Add(2)
			go func() { defer both.Done(); answers = call(t, r.Method, r.on(pair, tree), lang, after) }()
			go func() { defer both.Done(); brace.StartByte() }()
			both.Wait()
			same := twin.RootNode().Child(0).Child(2*i + 1).Child(1)
			if got, want := text(answers), text(call(t, r.Method, r.on(same, twin), lang, after)); got != want {
				t.Errorf("%s: %s answers %q, want %q", state.name, r.Name, got, want)
			}
		}
		twin.Release()
		tree.Release()
	}
}

// TestZeroNode: a Node that no tree made, and a cursor on it, answer without a panic.
func TestZeroNode(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	try := func(m reflect.Method, on func() any) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%v.%s: %v", m.Type.In(0), m.Name, r)
			}
		}()
		text(call(t, m, on(), lang, []byte("[1]")))
	}
	for _, m := range publicMethods(reflect.TypeFor[*gts.Node]()) {
		try(m, func() any { return &gts.Node{} })
	}
	for _, m := range publicMethods(reflect.TypeFor[*gts.TreeCursor]()) {
		try(m, func() any { return gts.NewTreeCursor(&gts.Node{}, nil) })
	}
}

// TestNodesAfterRelease: a node that the caller kept too long answers like one
// that no tree made, also when an edit left it out of date.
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
	for _, m := range publicMethods(reflect.TypeFor[*gts.Node]()) {
		want := text(call(t, m, &gts.Node{}, lang, src))
		for i, n := range all {
			if got := text(call(t, m, n, lang, src)); got != want {
				t.Errorf("%s of node %d answers %q after Release, want %q", m.Name, i, got, want)
				break
			}
		}
	}
}
