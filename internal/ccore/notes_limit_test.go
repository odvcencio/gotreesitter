package ccore_test

import (
	"math/rand"
	"os"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// notesParser has a parser that makes local reparses, and one that never gets an old tree.
type notesParser struct {
	*ccore.Parser
	t     *testing.T
	fresh *ccore.Parser
}

func newNotesParser(t *testing.T, language string) notesParser {
	p := notesParser{t: t}
	for _, to := range []**ccore.Parser{&p.Parser, &p.fresh} {
		q, err := bind.New(grammars.DetectLanguageByName(language).Language())
		if err != nil {
			t.Fatal(err)
		}
		q.SetLocal(true)
		*to = q
	}
	return p
}

// parse checks that the tree is the same as without an old one, and whether it has notes.
func (p notesParser) parse(what, text string, old *ccore.Tree, notes bool) *ccore.Tree {
	p.t.Helper()
	tree, stop := p.ParseWith([]byte(text), old)
	want, freshStop := p.fresh.ParseWith([]byte(text), nil)
	if stop != "" || freshStop != "" {
		p.t.Fatalf("%s: stopped: %s %s", what, stop, freshStop)
	}
	defer want.Release()
	// The parser finishes what it is doing when it has used up its steps.
	if took, limit := ccore.NoteSteps(p.Parser, len(text)); took < 0 || took > limit+limit/10 {
		p.t.Errorf("%s: the notes took %d steps, and the limit is %d", what, took, limit)
	}
	if ccore.HasNotes(tree) != notes {
		p.t.Errorf("%s: the tree has notes: %v, want %v", what, !notes, notes)
	} else if done, _ := p.LocalReparse(); done && notes && ccore.UnsurePlaces(tree) != ccore.UnsurePlaces(want) {
		p.t.Errorf("%s: the tree has the unsure places %s, a fresh one %s", what, ccore.UnsurePlaces(tree), ccore.UnsurePlaces(want))
	}
	if got, want := p.DigestOf(tree, false), p.fresh.DigestOf(want, false); got != want {
		p.t.Errorf("%s: the tree has the digest %s, a fresh one %s", what, got, want)
	}
	return tree
}

// TestNotesHaveALimit: in these texts, the parser goes on in several ways for a long time, and
// goes back over the text again and again. The notes for a local reparse took four fifths of
// the time for 4,096 lines of the first one.
func TestNotesHaveALimit(t *testing.T) {
	for _, c := range []struct{ language, line, most string }{
		{"http", "# note x\n", "many notes"},
		{"gleam", "  let a = 3\n", "two trees to compare at each line"},
	} {
		p := newNotesParser(t, c.language)
		p.parse(c.language+", a short text", strings.Repeat(c.line, 10), nil, true).Release()
		p.parse(c.language+", "+c.most, strings.Repeat(c.line, 1000), nil, false).Release()
	}
}

// TestNotesWithoutExtras: inline Markdown has no extras, so the parser need not note where one
// could change the order of its versions. Those notes took more than the parser may use for
// all, in a text with a few links.
func TestNotesWithoutExtras(t *testing.T) {
	const lines = "The parser keeps a tree for each file, and `Tree.Edit` moves its nodes.\n" +
		"Read the [guide](docs/guide.md) first, then the [notes](docs/notes.md \"Notes\").\n" +
		"The page <https://example.com> has an &amp; entity and a \\* star in this line.\n"
	p := newNotesParser(t, "markdown_inline")
	p.parse("links", strings.Repeat(lines, 20), nil, true).Release()
	if took, limit := ccore.NoteSteps(p.Parser, 20*len(lines)); took > limit/4 {
		t.Errorf("the notes took %d steps of %d", took, limit)
	}
}

// TestEditsWithoutNotes: no local reparse starts from a tree that has given up its notes, nor
// from the trees after it.
func TestEditsWithoutNotes(t *testing.T) {
	const line = "# note x\n"
	p := newNotesParser(t, "http")
	src := strings.Repeat(line, 10)
	tree := p.parse("a short text", src, nil, true)
	for _, c := range []struct {
		what, text   string
		notes, local bool
	}{
		{"an edit", "y", true, true},
		{"an edit that makes the text long", "x\n" + strings.Repeat(line, 1000) + "# note x", false, true},
		{"an edit after that", "z", false, false},
		{"one more", "y", false, false},
	} {
		// The edit replaces the last letter.
		at := uint32(len(src) - 2)
		row, end := uint32(strings.Count(src, "\n")-1), uint32(strings.Count(c.text, "\n"))
		const col = uint32(len(line) - 2)
		tree.Edit(ccore.Edit{
			StartByte: at, OldEndByte: at + 1, NewEndByte: at + uint32(len(c.text)),
			StartRow: row, StartCol: col, OldEndRow: row, OldEndCol: col + 1, NewEndRow: row + end, NewEndCol: col + 1,
		})
		src = src[:at] + c.text + src[at+1:]
		next := p.parse(c.what, src, tree, c.notes)
		if done, why := p.LocalReparse(); done != c.local {
			t.Errorf("%s: local reparse: %v (%s), want %v", c.what, done, why, c.local)
		}
		tree.Release()
		tree = next
	}
	tree.Release()
}

// edit replaces the text from byte at to byte to and returns the new text.
func edit(tree *ccore.Tree, src string, at, to int, text string) string {
	next := src[:at] + text + src[to:]
	point := func(s string, i int) (row, col uint32) {
		return uint32(strings.Count(s[:i], "\n")), uint32(i - 1 - strings.LastIndexByte(s[:i], '\n'))
	}
	e := ccore.Edit{StartByte: uint32(at), OldEndByte: uint32(to), NewEndByte: uint32(at + len(text))}
	e.StartRow, e.StartCol = point(src, at)
	e.OldEndRow, e.OldEndCol = point(src, to)
	e.NewEndRow, e.NewEndCol = point(next, at+len(text))
	tree.Edit(e)
	return next
}

// TestLaterEditsTakeNoMoreSteps types at one place. The array could still be a pattern, so the
// parser goes on in two ways up to the name after it, and a reparse of that name starts before
// the array. After the first function there are two ways again. The old node that comes next
// has the whole second function in it, but the parser has read only its comma then.
func TestLaterEditsTakeNoMoreSteps(t *testing.T) {
	src := `f({
    kinds: [a.b],
    first: function (x) { return x; },
    second: function (y) {
        for (const c of b) { y += c * b.length; }
        return y;
    },
});
`
	p := newNotesParser(t, "javascript")
	tree := p.parse("the text", src, nil, true)
	at, steps := strings.Index(src, "first"), 0
	for i, letter := range []string{"F", "f", "F", "f"} {
		src = edit(tree, src, at, at+1, letter)
		next := p.parse("edit", src, tree, true)
		if done, why := p.LocalReparse(); !done {
			t.Errorf("edit %d is no local reparse: %s", i+1, why)
		}
		if i == 0 {
			steps = int(p.Operations())
		} else if got := int(p.Operations()); got != steps {
			t.Errorf("edit %d took %d steps, the first one took %d", i+1, got, steps)
		}
		tree.Release()
		tree = next
	}
	tree.Release()
}

// TestReparseStopsAfterAComment adds a comment to the first function. Next to the tree of the
// text, the parser finishes one with an error, whose root has other children. That tree costs
// more, so no comment has a say in which of the two the parser takes: it can stop.
func TestReparseStopsAfterAComment(t *testing.T) {
	const more = "  def g(y: Int) = {\n    val z = f(y)\n    z * 2\n  }\n"
	p := newNotesParser(t, "scala")
	steps := 0
	for _, functions := range []int{1, 20} {
		src := "object A {\n  def f(x: Int) = x + 1\n" + strings.Repeat(more, functions) + "}\n"
		tree := p.parse("the text", src, nil, true)
		at := strings.Index(src, "\n  def g")
		src = edit(tree, src, at, at, " // one more")
		p.parse("a comment", src, tree, true).Release()
		tree.Release()
		if done, why := p.LocalReparse(); !done {
			t.Errorf("no local reparse: %s", why)
		}
		if got := int(p.Operations()); steps == 0 {
			steps = got
		} else if got != steps {
			t.Errorf("%d steps with %d functions after the comment, %d with one", got, functions, steps)
		}
	}
}

// TestNotesAfterRandomEdits compares the notes after local reparses with those of a fresh parse.
func TestNotesAfterRandomEdits(t *testing.T) {
	words := []string{"x", "1", " ", "\n", ".", "(x)", ";"}
	for _, language := range []string{"c", "gleam", "meson", "solidity", "swift"} {
		file, err := os.ReadFile("../benchfixtures/testdata/real/" + language)
		if err != nil {
			t.Fatal(err)
		}
		p := newNotesParser(t, language)
		rng := rand.New(rand.NewSource(1))
		local := 0
		for round := 0; round < 60; round++ {
			src, at := string(file), rng.Intn(len(file))
			tree := p.parse(language, src, nil, true)
			for i, done := 0, true; done && i < 4 && at < len(src); i++ {
				src = edit(tree, src, at, at+rng.Intn(2), words[rng.Intn(len(words))])
				next, _ := p.ParseWith([]byte(src), tree)
				if done, _ = p.LocalReparse(); done {
					local++
					fresh, _ := p.fresh.ParseWith([]byte(src), nil)
					if got, want := ccore.UnsurePlaces(next), ccore.UnsurePlaces(fresh); got != want {
						t.Errorf("%s: after an edit at byte %d the tree has the unsure places %s, a fresh one %s", language, at, got, want)
					}
					fresh.Release()
				}
				tree.Release()
				tree, at = next, at+rng.Intn(20)
			}
			tree.Release()
		}
		if t.Logf("%s: %d local reparses", language, local); local < 20 {
			t.Errorf("%s: only %d local reparses", language, local)
		}
	}
}
