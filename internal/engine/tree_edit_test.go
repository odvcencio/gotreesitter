package engine_test

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestTreeEditThatCannotBe: an edit that ends before it starts, or that makes the text
// longer than a tree can hold, leaves the nodes where they are. The next parse does not
// use the tree.
func TestTreeEditThatCannotBe(t *testing.T) {
	lang := grammars.JsonLanguage()
	for _, edit := range []gts.InputEdit{
		{StartByte: 5, OldEndByte: 4, NewEndByte: 5},
		{StartByte: 5, OldEndByte: 5, NewEndByte: 4},
		{StartByte: 1, OldEndByte: 1, NewEndByte: math.MaxUint32},
	} {
		t.Run(fmt.Sprint(edit.StartByte, edit.OldEndByte, edit.NewEndByte), func(t *testing.T) {
			parser := gts.NewParser(lang)
			tree, err := parser.Parse([]byte("[1, 2, 3]"))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			held := tree.RootNode().Child(0).Child(3)
			before := placesOf(tree.RootNode())
			tree.Edit(edit)
			if after := placesOf(tree.RootNode()); after != before {
				t.Errorf("the nodes moved:\nbefore %s\nafter  %s", before, after)
			}
			if held != tree.RootNode().Child(0).Child(3) || held.StartByte() != 4 {
				t.Errorf("a held node is at %d, want 4", held.StartByte())
			}
			if len(tree.Edits()) != 1 {
				t.Errorf("Edits() has %d edits, want 1", len(tree.Edits()))
			}

			// A right edit after it moves the nodes again.
			tree.Edit(gts.InputEdit{NewEndByte: 1, NewEndPoint: gts.Point{Column: 1}})
			if held.StartByte() != 5 {
				t.Errorf("after an insertion at 0 the held node is at %d, want 5", held.StartByte())
			}

			src := []byte(" [1, 2, true]")
			next, profile, err := parser.ParseIncrementalProfiled(src, tree)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			fresh, err := gts.NewParser(lang).Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			defer fresh.Release()
			if got, want := placesOf(next.RootNode()), placesOf(fresh.RootNode()); got != want {
				t.Errorf("the next parse gave %s, want %s", got, want)
			}
			if profile.ReusedBytes != 0 {
				t.Errorf("the next parse took %d bytes from the tree", profile.ReusedBytes)
			}
		})
	}
}

// TestEditOfInjectedTree edits the tree of a piece of JSON in a Markdown file. Its nodes must
// be where those of a parse of the whole file with the ranges of that piece are, which is how C
// parses such a piece.
func TestEditOfInjectedTree(t *testing.T) {
	const text = "# é\n\n- list\n\n  ```json\n  [1, {\"a\": 22},\n  [], \"b\"]\n  ```\n\nend\n"
	lang := grammars.JsonLanguage()
	injections := gts.NewInjectionParser()
	injections.RegisterLanguage("markdown", grammars.MarkdownLanguage())
	injections.RegisterLanguage("json", lang)
	if err := injections.RegisterInjectionQuery("markdown", `((code_fence_content) @injection.content (#set! injection.language "json"))`); err != nil {
		t.Fatal(err)
	}
	random := rand.New(rand.NewSource(1))
	before, inside, across := 0, 0, 0
	for round := 0; round < 3000; round++ {
		result, err := injections.Parse([]byte(text), "markdown")
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Injections) != 1 || result.Injections[0].Ranges[0].StartPoint != (gts.Point{Row: 5, Column: 2}) {
			t.Fatalf("the injections are %+v", result.Injections)
		}
		region := result.Injections[0].Ranges[0]
		parser := gts.NewParser(lang)
		parser.SetIncludedRanges(result.Injections[0].Ranges)
		want, err := parser.Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		trees := []*gts.Tree{result.Injections[0].Tree, result.Injections[0].Tree.Copy()}
		held := trees[0].RootNode().Child(0).Child(3)
		src, start := []byte(text), region.StartByte
		var edits []gts.InputEdit
		for i := 0; i <= random.Intn(3); i++ {
			from := random.Intn(len(src) + 1)
			if random.Intn(3) == 0 {
				from = max(int(start)-3+random.Intn(8), 0)
			}
			to := min(from+random.Intn(8)*random.Intn(2), len(src))
			added := []string{"", "x", "\n", "ab\ncd", "é"}[random.Intn(5)]
			next := string(src[:from]) + added + string(src[to:])
			edit := gts.InputEdit{StartByte: uint32(from), OldEndByte: uint32(to), NewEndByte: uint32(from + len(added)),
				StartPoint: pointIn(string(src), from), OldEndPoint: pointIn(string(src), to), NewEndPoint: pointIn(next, from+len(added))}
			switch {
			case edit.OldEndByte <= start:
				before++
				start += edit.NewEndByte - edit.OldEndByte
			case edit.StartByte < start:
				across++
				start = edit.NewEndByte
			default:
				inside++
			}
			src, edits = []byte(next), append(edits, edit)
			want.Edit(edit)
			for _, tree := range trees {
				tree.Edit(edit)
				if got, want := placesOf(tree.RootNode()), placesOf(want.RootNode()); got != want {
					t.Fatalf("round %d, after the edits %+v\ngot  %s\nwant %s", round, edits, got, want)
				}
				moved := gts.Point{Row: uint32(random.Intn(2)), Column: 4}
				if got, want := placesOf(tree.RootNodeWithOffset(9, moved)), placesOf(want.RootNodeWithOffset(9, moved)); got != want {
					t.Fatalf("round %d, after the edits %+v and moved by %+v\ngot  %s\nwant %s", round, edits, moved, got, want)
				}
			}
			if now := want.RootNode().Child(0).Child(3); held.Range() != now.Range() {
				t.Fatalf("round %d, after the edits %+v a held node is at %+v, want %+v", round, edits, held.Range(), now.Range())
			}
		}
		for _, tree := range append(trees, want) {
			tree.Release()
		}
		result.Tree.Release()
	}
	if before < 500 || inside < 500 || across < 100 {
		t.Errorf("%d edits in front of the piece, %d in it, %d across its start", before, inside, across)
	}
}

// TestInjectedTreeIsNoOldTree parses a whole text with the tree of a piece of it as the old
// tree. That tree knows nothing of the rest of the text, so the parse must not use it.
func TestInjectedTreeIsNoOldTree(t *testing.T) {
	lang := grammars.JsonLanguage()
	for _, text := range []string{"[1,\n2]\n\n[3]", "[0]\n\n[1,\n2]\n\n[3]"} {
		injections := gts.NewInjectionParser()
		injections.RegisterLanguage("markdown", grammars.MarkdownLanguage())
		injections.RegisterLanguage("json", lang)
		if err := injections.RegisterInjectionQuery("markdown", `((inline) @injection.content (#set! injection.language "json"))`); err != nil {
			t.Fatal(err)
		}
		result, err := injections.Parse([]byte(text), "markdown")
		if err != nil {
			t.Fatal(err)
		}
		fresh, err := gts.NewParser(lang).Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		for i, injection := range result.Injections {
			next, err := gts.NewParser(lang).ParseIncremental([]byte(text), injection.Tree)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := placesOf(next.RootNode()), placesOf(fresh.RootNode()); got != want {
				t.Errorf("%q with the tree of piece %d\ngot  %s\nwant %s", text, i, got, want)
			}
		}
	}
}

// pointIn is the row and column of a byte.
func pointIn(text string, at int) gts.Point {
	line := strings.LastIndexByte(text[:at], '\n') + 1
	return gts.Point{Row: uint32(strings.Count(text[:at], "\n")), Column: uint32(at - line)}
}

// placesOf is every node of a tree with its place and whether it has changes.
func placesOf(root *gts.Node) string {
	var out strings.Builder
	var walk func(n *gts.Node)
	walk = func(n *gts.Node) {
		fmt.Fprintf(&out, "(%d %d-%d %v-%v %t", n.Symbol(), n.StartByte(), n.EndByte(), n.StartPoint(), n.EndPoint(), n.HasChanges())
		for _, c := range n.Children() {
			walk(c)
		}
		out.WriteByte(')')
	}
	walk(root)
	return out.String()
}
