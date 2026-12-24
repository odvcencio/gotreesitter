package engine_test

import (
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestNodeLookups compares every lookup that starts at a node with what the lists of
// children say, for each node of a sample in every grammar.
func TestNodeLookups(t *testing.T) {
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
		for _, kind := range []string{"fresh", "damaged", "edited", "offset"} {
			src := sample
			if kind == "damaged" {
				src = damaged(sample)
			}
			tree, err := ccoreRouteParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("%s: parse: %v", entry.Name, err)
			}
			root := tree.RootNode()
			switch kind {
			case "edited":
				_, edit := ccoreInsert(src, len(src)/3, ' ')
				tree.Edit(edit)
			case "offset":
				root = tree.RootNodeWithOffset(7, gts.Point{Row: 2, Column: 3})
			}
			calls += compareNodeLookups(t, entry.Name+", "+kind, lang, tree, root, rand.New(rand.NewSource(int64(i))))
			tree.Release()
		}
	}
	if calls < 500_000 && !raceEnabled {
		t.Fatalf("%d calls: the test compares too little", calls)
	}
}

// TestNodeLookupsInALongList does the same where a node has more children than the cursor
// reads at once.
func TestNodeLookupsInALongList(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	tree, err := ccoreRouteParser(lang).Parse([]byte("[" + strings.Repeat(`1, [2, "3"], {"a": 4}, `, 100) + "5]"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	compareNodeLookups(t, "a long list", lang, tree, tree.RootNode(), rand.New(rand.NewSource(1)))

	// The same in trees that no node was read from yet.
	list, number := tree.RootNode().Child(0), 0
	gts.Walk(list, func(want *gts.Node, depth int) gts.WalkAction {
		same := func(what string, got, want *gts.Node) {
			if got == nil || got.Range() != want.Range() || got.Symbol() != want.Symbol() {
				t.Fatalf("%s from node %d gives %v, want %v", what, number, got, want)
			}
		}
		fresh := tree.Copy()
		defer fresh.Release()
		c := gts.NewTreeCursor(fresh.RootNode().Child(0), fresh)
		if !c.GotoDescendant(number) || c.CurrentDescendantIndex() != number || c.Depth() != depth {
			t.Fatalf("GotoDescendant(%d) ends on number %d at depth %d, want depth %d", number, c.CurrentDescendantIndex(), c.Depth(), depth)
		}
		same("CurrentNode", c.CurrentNode(), want)
		if number++; depth == 1 {
			fresh := tree.Copy()
			defer fresh.Release()
			same("FirstChildForByte", fresh.RootNode().Child(0).FirstChildForByte(want.StartByte()), want)
		}
		return gts.WalkContinue
	})
	if number != list.DescendantCount() || number < 1000 {
		t.Fatalf("%d nodes, want %d and at least 1000", number, list.DescendantCount())
	}
}

// TestNodeLookupsAroundAnAnonymousNode: the named nodes below an anonymous child are not named
// children of its parent, and not siblings of the nodes next to it. C is not of one mind there:
// see node_lookups.go. Of the shipped grammars only Hurl has such nodes.
func TestNodeLookupsAroundAnAnonymousNode(t *testing.T) {
	lang, err := localGrammar(`
		root: $ => repeat(choice($.pair, $.id, ';')),
		pair: $ => seq('<', field('head', $.id), field('body', alias($.list, 'list')), repeat(choice(',', field('rest', $.id))), '>'),
		list: $ => seq('(', repeat(choice($.id, field('key', $.value), alias($.list, 'list'))), ')'),
		value: $ => seq('=', $.id),`, false)
	if err != nil {
		t.Fatal(err)
	}
	src := []byte("a <b (c =d #x\n (e (=f)) ()) , #y\n g>; <h () i> <j (k)>")
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := tree.RootNode()
	if root.HasError() {
		t.Fatal(root.SExpr(lang))
	}
	compareNodeLookups(t, "a small grammar", lang, tree, root, rand.New(rand.NewSource(1)))

	var got []string
	pair := root.NamedChild(1)
	for i := range pair.NamedChildCount() {
		got = append(got, pair.FieldNameForNamedChild(i, lang)+":"+pair.NamedChild(i).Text(src))
	}
	if want := "head:b :#y rest:g"; strings.Join(got, " ") != want {
		t.Errorf("the named children are %q, want %q", strings.Join(got, " "), want)
	}
	list := pair.Child(2)
	if list.Type(lang) != "list" || list.IsNamed() || list.NamedChildCount() != 3 {
		t.Fatalf("the grammar does not give an anonymous node with named children: %s", root.SExpr(lang))
	}
	if next, prev := pair.Child(1).NextNamedSibling(), pair.Child(3).PrevNamedSibling(); next.Text(src) != "#y" || prev.Text(src) != "b" {
		t.Errorf("around the anonymous node: next %q, previous %q", next.Text(src), prev.Text(src))
	}
	if first := pair.FirstNamedChildForByte(list.StartByte()); first.Text(src) != "#y" {
		t.Errorf("the first named child from the anonymous node on is %q", first.Text(src))
	}
}

func compareNodeLookups(t *testing.T, where string, lang *gts.Language, tree *gts.Tree, root *gts.Node, random *rand.Rand) (calls int) {
	t.Helper()
	// All nodes in document order, and for each the number of its parent, its place among the
	// children of it, its depth and the number of nodes from it down.
	var all []*gts.Node
	var up, index, depth, size []int
	number := map[*gts.Node]int{}
	var read func(n *gts.Node, parent, place, level int)
	read = func(n *gts.Node, parent, place, level int) {
		at := len(all)
		number[n] = at
		all, up, index, depth, size = append(all, n), append(up, parent), append(index, place), append(depth, level), append(size, 0)
		for i, child := range n.Children() {
			read(child, at, i, level+1)
		}
		size[at] = len(all) - at
	}
	read(root, -1, 0, 0)

	twin := tree.Copy()
	defer twin.Release()

	for at, n := range all {
		same := func(what string, got, want any) {
			t.Helper()
			if calls++; got != want {
				t.Fatalf("%s: %s of node %d, a %s at %v, gives %v, want %v", where, what, at, n.Type(lang), n.Range(), got, want)
			}
		}
		none := (*gts.Node)(nil)
		firstOf := func(nodes []*gts.Node, ok func(*gts.Node) bool) *gts.Node {
			for _, n := range nodes {
				if ok(n) {
					return n
				}
			}
			return nil
		}
		same("DescendantCount", n.DescendantCount(), size[at])

		kids := n.Children()
		var named []*gts.Node
		for i, child := range kids {
			if child.IsNamed() {
				same("NamedChild", n.NamedChild(len(named)), child)
				same("FieldNameForNamedChild", n.FieldNameForNamedChild(len(named), lang), n.FieldNameForChild(i, lang))
				named = append(named, child)
			}
		}
		same("FieldNameForNamedChild before the first", n.FieldNameForNamedChild(-1, lang), "")
		same("FieldNameForNamedChild after the last", n.FieldNameForNamedChild(len(named), lang), "")

		next, prev := none, none
		if up[at] >= 0 {
			siblings := all[up[at]].Children()
			next = firstOf(siblings[index[at]+1:], (*gts.Node).IsNamed)
			before := slices.Clone(siblings[:index[at]])
			slices.Reverse(before)
			prev = firstOf(before, (*gts.Node).IsNamed)
		}
		same("NextNamedSibling", n.NextNamedSibling(), next)
		same("PrevNamedSibling", n.PrevNamedSibling(), prev)

		for id := 0; id <= int(lang.FieldCount)+1; id++ {
			name := "" // of a field that does not exist
			if id < len(lang.FieldNames) {
				name = lang.FieldNames[id]
			}
			same("ChildByFieldID", n.ChildByFieldID(gts.FieldID(id)), n.ChildByFieldName(name, lang))
		}

		places := []uint32{0, n.StartByte(), n.EndByte(), root.EndByte() + 1, uint32(random.Intn(int(root.EndByte()) + 2))}
		if len(kids) > 0 {
			end := kids[random.Intn(len(kids))].EndByte()
			places = append(places, end, end-1)
		}
		for _, place := range places {
			behind := func(child *gts.Node) bool { return child.EndByte() > place }
			same("FirstChildForByte", n.FirstChildForByte(place), firstOf(kids, behind))
			same("FirstNamedChildForByte", n.FirstNamedChildForByte(place), firstOf(named, behind))
		}

		// From each node above this one the way down to it, and no way to a node elsewhere.
		for child, parent := at, up[at]; parent >= 0; child, parent = parent, up[parent] {
			same("ChildWithDescendant", all[parent].ChildWithDescendant(n), all[child])
		}
		for range 3 {
			if other := random.Intn(len(all)); other <= at || other >= at+size[at] {
				same("ChildWithDescendant of a node elsewhere", n.ChildWithDescendant(all[other]), none)
			}
		}
		if len(kids) > 0 {
			same("ChildWithDescendant of a node in another tree", twin.RootNode().ChildWithDescendant(kids[0]), none)
		}

		c := gts.NewTreeCursor(n, tree)
		stand := func(what string, want int) {
			t.Helper()
			same(what, c.CurrentNode(), all[want])
			same(what+", index", c.CurrentDescendantIndex(), want-at)
			same(what+", depth", c.Depth(), depth[want]-depth[at])
		}
		for step, here := 0, at; step < 12; step++ {
			if goal := random.Intn(size[at]+3) - 1; random.Intn(2) == 0 {
				inside := goal >= 0 && goal < size[at]
				same("GotoDescendant", c.GotoDescendant(goal), inside)
				if inside {
					here = at + goal
				}
				stand("GotoDescendant", here)
				continue
			}
			moves := []func() bool{c.GotoFirstChild, c.GotoNextSibling, c.GotoPrevSibling, c.GotoParent, c.GotoLastChild}
			moves[random.Intn(len(moves))]()
			here = number[c.CurrentNode()]
			stand("another move", here)
		}
	}
	return calls
}

// TestTreeIncludedRanges: a tree says which parts of the text it was parsed from, also after
// an edit, and hands out a copy.
func TestTreeIncludedRanges(t *testing.T) {
	src := []byte("[1]\nno JSON\n[22]\n")
	parser := ccoreRouteParser(ccoreRouteLang(t, "json"))
	whole, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer whole.Release()
	if got := whole.IncludedRanges(); got != nil {
		t.Errorf("a tree of the whole text has the ranges %v, want none", got)
	}
	ranges := []gts.Range{
		{StartByte: 0, EndByte: 3, EndPoint: gts.Point{Column: 3}},
		{StartByte: 12, EndByte: 16, StartPoint: gts.Point{Row: 2}, EndPoint: gts.Point{Row: 2, Column: 4}},
	}
	parser.SetIncludedRanges(ranges)
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := tree.IncludedRanges(); !reflect.DeepEqual(got, ranges) {
		t.Errorf("got the ranges %v, want %v", got, ranges)
	}
	parser.SetIncludedRanges(nil)
	tree.IncludedRanges()[0].EndByte = 1 // a copy
	at := gts.Point{Row: 1, Column: 2}
	tree.Edit(gts.InputEdit{StartByte: 6, OldEndByte: 6, NewEndByte: 7, StartPoint: at, OldEndPoint: at, NewEndPoint: gts.Point{Row: 1, Column: 3}})
	ranges[1].StartByte, ranges[1].EndByte = 13, 17
	if got := tree.IncludedRanges(); !reflect.DeepEqual(got, ranges) {
		t.Errorf("after an edit between the ranges: %v, want %v", got, ranges)
	}
	tree.Release()
	if got := tree.IncludedRanges(); got != nil {
		t.Errorf("a released tree has the ranges %v, want none", got)
	}
}

// TestQueryContainingRange: with SetContainingByteRange and SetContainingPointRange a query
// returns the matches that lie inside the range as a whole.
func TestQueryContainingRange(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := []byte("[1, [2, 3],\n 4, [5]]")
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	type cursor struct {
		*gts.QueryCursor
		bytes func(start, end uint32) bool // SetContainingByteRange
		lines func(startRow, startColumn, endRow, endColumn uint32) bool
	}
	number, numberInList := `(number) @n`, `(array (number) @n)`
	tests := []struct {
		name, query string
		set         func(c cursor) bool
		ok          bool
		want        string
	}{
		{"no range", number, func(c cursor) bool { return true }, true, "1 2 3 4 5"},
		{"bytes", number, func(c cursor) bool { return c.bytes(4, 14) }, true, "2 3 4"},
		{"bytes to the end", number, func(c cursor) bool { return c.bytes(8, 0) }, true, "3 4 5"},
		{"points", number, func(c cursor) bool { return c.lines(0, 5, 1, 2) }, true, "2 3 4"},
		{"points to the end", number, func(c cursor) bool { return c.lines(1, 0, 0, 0) }, true, "4 5"},
		{"bytes that end before they start", number, func(c cursor) bool { return c.bytes(9, 8) }, false, "1 2 3 4 5"},
		{"points that end before they start", number, func(c cursor) bool { return c.lines(1, 5, 1, 4) }, false, "1 2 3 4 5"},
		{"both", number, func(c cursor) bool { return c.bytes(5, 0) && c.lines(0, 0, 1, 0) }, true, "2 3"},
		{"the last one counts", number, func(c cursor) bool { return c.bytes(5, 6) && c.bytes(0, 0) }, true, "1 2 3 4 5"},
		// The outer list touches the range and does not lie in it. So its numbers do not match a
		// pattern that begins with the list.
		{"a parent outside", numberInList, func(c cursor) bool { return c.bytes(3, 15) }, true, "2 3"},
	}

	// A tree with an offset has a query cursor of its own kind.
	for _, by := range []gts.Point{{}, {Row: 3}} {
		root := tree.RootNodeWithOffset(100*by.Row, by)
		run := func(q *gts.Query) cursor {
			c := q.Exec(root, lang, src)
			return cursor{c, func(start, end uint32) bool {
				if end != 0 {
					end += 100 * by.Row
				}
				return c.SetContainingByteRange(start+100*by.Row, end)
			}, func(startRow, startColumn, endRow, endColumn uint32) bool {
				if endRow != 0 || endColumn != 0 {
					endRow += by.Row
				}
				return c.SetContainingPointRange(gts.Point{Row: startRow + by.Row, Column: startColumn}, gts.Point{Row: endRow, Column: endColumn})
			}}
		}
		text := func(c gts.QueryCapture) string {
			return string(src[c.Node.StartByte()-100*by.Row : c.Node.EndByte()-100*by.Row])
		}
		for _, tc := range tests {
			q, err := gts.NewQuery(tc.query, lang)
			if err != nil {
				t.Fatal(err)
			}
			c := run(q)
			if got := tc.set(c); got != tc.ok {
				t.Errorf("%s: the range is accepted: %t, want %t", tc.name, got, tc.ok)
			}
			var matches, captures []string
			for m, ok := c.NextMatch(); ok; m, ok = c.NextMatch() {
				for _, capture := range m.Captures {
					matches = append(matches, text(capture))
				}
			}
			c = run(q)
			tc.set(c)
			for capture, ok := c.NextCapture(); ok; capture, ok = c.NextCapture() {
				captures = append(captures, text(capture))
			}
			if got := strings.Join(matches, " "); got != tc.want {
				t.Errorf("%s, in row %d: NextMatch finds %q, want %q", tc.name, by.Row, got, tc.want)
			}
			if got := strings.Join(captures, " "); got != tc.want {
				t.Errorf("%s, in row %d: NextCapture finds %q, want %q", tc.name, by.Row, got, tc.want)
			}
		}

		// A range that is set while the query runs holds from there on.
		q, err := gts.NewQuery(number, lang)
		if err != nil {
			t.Fatal(err)
		}
		for name, set := range map[string]func(c cursor) bool{
			"bytes":  func(c cursor) bool { return c.bytes(13, 14) },
			"points": func(c cursor) bool { return c.lines(1, 1, 1, 2) },
		} {
			c, got := run(q), ""
			for m, ok := c.NextMatch(); ok; m, ok = c.NextMatch() {
				if got += text(m.Captures[0]); got == "1" {
					set(c)
				}
			}
			if got != "14" {
				t.Errorf("%s set after the first match, in row %d: found %q, want 1 and 4", name, by.Row, got)
			}
		}
	}

	var none *gts.QueryCursor
	if none.SetContainingByteRange(0, 1) || none.SetContainingPointRange(gts.Point{}, gts.Point{Column: 1}) {
		t.Error("a nil cursor accepts a range")
	}
}
