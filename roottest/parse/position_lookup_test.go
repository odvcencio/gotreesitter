package parse_test

import (
	"math/rand"
	"runtime"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// A lookup goes down through the hidden nodes of a repetition, as C does, so its cost is
// the depth of the tree. It once copied every sibling: 9.6 MB in a list of 100,000 items.
func TestPositionLookupInALongList(t *testing.T) {
	const items = 20000
	src := []byte("[" + strings.Repeat("1,\n", items) + "1]")
	tree, err := gotreesitter.NewParser(grammars.JsonLanguage()).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	root, array := tree.RootNode(), tree.RootNode().Child(0)
	at, point := uint32(1+3*(items/2)), gotreesitter.Point{Row: items / 2}
	want := array.Child(1 + 2*(items/2))
	for name, get := range map[string]func() *gotreesitter.Node{
		"DescendantForByteRange":       func() *gotreesitter.Node { return root.DescendantForByteRange(at, at+1) },
		"NamedDescendantForByteRange":  func() *gotreesitter.Node { return root.NamedDescendantForByteRange(at, at+1) },
		"DescendantForPointRange":      func() *gotreesitter.Node { return root.DescendantForPointRange(point, point) },
		"NamedDescendantForPointRange": func() *gotreesitter.Node { return root.NamedDescendantForPointRange(point, point) },
		"NodeAtByte":                   func() *gotreesitter.Node { return tree.NodeAtByte(at) },
		"NamedNodeAtByte":              func() *gotreesitter.Node { return tree.NamedNodeAtByte(at) },
	} {
		if got := get(); got != want {
			t.Errorf("%s gives %s, want the item that Child gives", name, got.SExpr(tree.Language()))
		}
		if allocs := testing.AllocsPerRun(5, func() { get() }); allocs != 0 {
			t.Errorf("%s allocates %v times for a node that exists, want 0", name, allocs)
		}
	}
	if got, want := tree.NodeAtByte(uint32(len(src))), array.Child(array.ChildCount()-1); got != want {
		t.Errorf("NodeAtByte at the end gives %s, want the last bracket", got.SExpr(tree.Language()))
	}
}

// A cursor that jumps into a long list and looks at a few siblings does not read the list.
func TestCursorStepsInALongList(t *testing.T) {
	const items = 20000
	src := []byte("[" + strings.Repeat("1,\n", items) + "1]")
	tree, err := gotreesitter.NewParser(grammars.JsonLanguage()).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	array := tree.RootNode().Child(0)
	middle := array.ChildCount() / 2
	cursor := gotreesitter.NewTreeCursor(tree.RootNode(), tree)
	jump := func() { // to the child in the middle
		cursor.Reset(tree.RootNode())
		cursor.GotoFirstChild()
		cursor.GotoFirstChildForByte(array.Child(middle).StartByte())
	}
	check := func(here int) {
		t.Helper()
		if got := cursor.CurrentNode(); got != array.Child(here) {
			t.Fatalf("the cursor is on %v, want child %d", got, here)
		}
	}
	jump()
	check(middle)
	for here := middle + 1; here < middle+30; here++ {
		if !cursor.GotoNextSibling() {
			t.Fatal("no next sibling")
		}
		check(here)
	}
	for here := middle + 28; here > middle-30; here-- {
		if !cursor.GotoPrevSibling() {
			t.Fatal("no previous sibling")
		}
		check(here)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < 10; i++ {
		jump()
		cursor.GotoNextSibling()
		cursor.GotoPrevSibling()
		cursor.GotoNextNamedSibling()
		cursor.GotoPrevNamedSibling()
	}
	runtime.ReadMemStats(&after)
	if perJump := (after.TotalAlloc - before.TotalAlloc) / 10; perJump > 4096 {
		t.Errorf("a jump and four steps allocate %d bytes, want no copy of the list", perJump)
	}

	// Going on, the cursor reaches every child. Every second one is an item, which is named.
	last := array.ChildCount() - 1
	for _, walk := range []struct {
		name             string
		begin, next      func() bool
		first, by, steps int
	}{
		{"next", cursor.GotoFirstChild, cursor.GotoNextSibling, 0, 1, last},
		{"previous", cursor.GotoLastChild, cursor.GotoPrevSibling, last, -1, last},
		{"next named", cursor.GotoFirstNamedChild, cursor.GotoNextNamedSibling, 1, 2, items},
		{"previous named", cursor.GotoLastNamedChild, cursor.GotoPrevNamedSibling, last - 1, -2, items},
	} {
		cursor.Reset(array)
		walk.begin()
		steps := 0
		for ; walk.next(); steps++ {
			if steps%997 == 0 {
				check(walk.first + (steps+1)*walk.by)
			}
		}
		if steps != walk.steps {
			t.Errorf("%s: %d steps, want %d", walk.name, steps, walk.steps)
		}
	}
}

// NodeAtByte is defined by the extents of the nodes alone: of those that contain the
// byte, or touch it at the end of the tree, it is the last one that a walk of the tree
// meets. The test walks every tree to find it.
func TestNodeAtByteIsTheLastNodeOfAWalk(t *testing.T) {
	checked := 0
	for name, src := range grammars.ParseSmokeSamples {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil {
			continue
		}
		tree, err := gotreesitter.NewParser(entry.Language()).Parse([]byte(src))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		root := tree.RootNode()
		starts := []*gotreesitter.Node{root}
		for r, i := rand.New(rand.NewSource(1)), 0; i < 3; i++ {
			n := root
			for n.ChildCount() > 0 && r.Intn(4) > 0 {
				n = n.Child(r.Intn(n.ChildCount()))
			}
			starts = append(starts, n)
		}
		for _, start := range starts {
			for at := start.StartByte(); at <= start.EndByte(); at++ {
				end := min(at+1, start.EndByte())
				var last, lastNamed *gotreesitter.Node
				var walk func(n *gotreesitter.Node)
				walk = func(n *gotreesitter.Node) {
					if at < n.StartByte() || end > n.EndByte() {
						return
					}
					last = n
					if n.IsNamed() {
						lastNamed = n
					}
					for i := 0; i < n.ChildCount(); i++ {
						walk(n.Child(i))
					}
				}
				walk(start)
				if got := start.NodeAtByte(at); got != last {
					t.Fatalf("%s: NodeAtByte(%d) = %v, want %v", name, at, got, last)
				}
				if got := start.NamedNodeAtByte(at); got != lastNamed {
					t.Fatalf("%s: NamedNodeAtByte(%d) = %v, want %v", name, at, got, lastNamed)
				}
				checked++
			}
		}
		if got := root.NodeAtByte(root.EndByte() + 1); got != nil {
			t.Errorf("%s: NodeAtByte after the end gives %v", name, got)
		}
		tree.Release()
	}
	if checked < 10000 {
		t.Fatalf("checked only %d bytes", checked)
	}
}
