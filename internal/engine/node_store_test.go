package engine_test

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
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
	for _, m := range publicMethods(reflect.TypeFor[*gts.Node](), "Parent") {
		want := text(call(t, m, &gts.Node{}, lang, src))
		for i, n := range all {
			if got := text(call(t, m, n, lang, src)); got != want {
				t.Errorf("%s of node %d answers %q after Release, want %q", m.Name, i, got, want)
				break
			}
		}
	}
}
