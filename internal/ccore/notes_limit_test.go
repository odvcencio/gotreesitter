package ccore_test

import (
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
