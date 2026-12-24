package engine_test

import (
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// A local reparse (internal/ccore/local.go) starts at the change and stops soon after it.
// Its tree must be the one of a fresh parse.

// localTester reparses texts of one language.
type localTester struct {
	t      *testing.T
	name   string
	lang   *gts.Language
	parser *gts.Parser
}

func newLocalTester(t *testing.T, name string) *localTester {
	t.Helper()
	entry := grammars.DetectLanguageByName(name)
	if entry == nil || entry.Language() == nil {
		t.Fatalf("no language %q", name)
	}
	return &localTester{t: t, name: name, lang: entry.Language(), parser: ccoreRouteParser(entry.Language())}
}

func (lt *localTester) parse(src string) *gts.Tree {
	lt.t.Helper()
	tree, err := lt.parser.Parse([]byte(src))
	if err != nil || tree == nil {
		lt.t.Fatalf("%s: parse of %q: %v", lt.name, src, err)
	}
	return tree
}

// reparse parses src after the edits of old, and reports whether it did so locally.
func (lt *localTester) reparse(src string, old *gts.Tree) (tree *gts.Tree, local bool) {
	lt.t.Helper()
	before := CcoreTestQuickReparses()
	tree, err := lt.parser.ParseIncremental([]byte(src), old)
	if err != nil || tree == nil {
		lt.t.Fatalf("%s: reparse of %q: %v", lt.name, src, err)
	}
	return tree, CcoreTestQuickReparses() > before
}

// step reparses text after the edits that made it of from, and releases the tree of from. A
// local reparse must give the tree of a fresh parse, with all hidden nodes. One through the
// whole text can give another tree, as in C: the test goes on from the fresh one then, unless
// both have an error.
func (lt *localTester) step(from, text string, tree *gts.Tree) (now *gts.Tree, local bool) {
	lt.t.Helper()
	got, local := lt.reparse(text, tree)
	tree.Release()
	fresh := lt.parse(text)
	broken := got.RootNode().HasError()
	g, w := lt.text(got), lt.text(fresh)
	if g == w && !broken {
		g, w = lt.hidden(got), lt.hidden(fresh)
	}
	if local && g != w {
		lt.t.Errorf("%s: %q -> %q: the local reparse gives\n%s\nwant\n%s", lt.name, from, text, g, w)
	}
	if nodes, bytes, _ := CcoreTestReuse(got); local && nodes == 0 && bytes != 0 {
		lt.t.Errorf("%s: %q -> %q: %d bytes of the old tree in no node", lt.name, from, text, bytes)
	}
	if g == w || broken && fresh.RootNode().HasError() {
		fresh.Release()
		return got, local
	}
	got.Release()
	return fresh, local
}

// back goes back from the text now, which has the tree now, to the text src.
func (lt *localTester) back(now, src string, tree *gts.Tree) *gts.Tree {
	lt.t.Helper()
	start, end, short := 0, 0, min(len(now), len(src))
	for start < short && now[start] == src[start] {
		start++
	}
	for end < short-start && now[len(now)-1-end] == src[len(src)-1-end] {
		end++
	}
	_, e := localEdit(now, start, len(now)-end, src[start:len(src)-end])
	tree.Edit(e)
	tree, _ = lt.step(now, src, tree)
	return tree
}

// text is every node of a tree with all that a caller can see.
func (lt *localTester) text(tree *gts.Tree) string {
	var b strings.Builder
	var visit func(n *gts.Node, field string, depth int)
	visit = func(n *gts.Node, field string, depth int) {
		s, e := n.StartPoint(), n.EndPoint()
		fmt.Fprintf(&b, "%*s%s: %s %d-%d %d:%d-%d:%d named %v extra %v error %v missing %v changed %v\n", depth, "", field, n.Type(lt.lang),
			n.StartByte(), n.EndByte(), s.Row, s.Column, e.Row, e.Column, n.IsNamed(), n.IsExtra(), n.HasError(), n.IsMissing(), n.HasChanges())
		for i := 0; i < n.ChildCount(); i++ {
			visit(n.Child(i), n.FieldNameForChild(i, lt.lang), depth+1)
		}
	}
	visit(tree.RootNode(), "", 0)
	return b.String()
}

var onTheWay = regexp.MustCompile(` (chg|kw|fl|fr|st|la|n|rd|fls|flst)=\S+`)

// hidden is every node of a tree, the hidden ones too, but not those of lists, which have no
// name: a local reparse can join their parts in another order. It leaves out what can depend on
// the way to the tree, such as the state in which a token was read.
func (lt *localTester) hidden(tree *gts.Tree) string {
	var records, nodes strings.Builder
	bind.CompactRecords(tree, &records)
	for _, line := range strings.Split(records.String(), "\n") {
		_, node, _ := strings.Cut(line, " sym=")
		if list := strings.Contains(node, " vis=0 named=0 ") && strings.Contains(node, " vc="); !list {
			nodes.WriteString(onTheWay.ReplaceAllString(node, "") + "\n")
		}
	}
	return nodes.String()
}

// localEdit replaces src[start:end] by text.
func localEdit(src string, start, end int, text string) (string, gts.InputEdit) {
	next := src[:start] + text + src[end:]
	return next, gts.InputEdit{
		StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + len(text)),
		StartPoint: ccorePoint([]byte(src), start), OldEndPoint: ccorePoint([]byte(src), end), NewEndPoint: ccorePoint([]byte(next), start+len(text)),
	}
}

var localWord = regexp.MustCompile(`[\pL_][\pL\pN_]*|\pN+|[ \t]+|\n[ \t]*|[^\pL\pN\s]`)

// TestLocalReparseAcrossGrammars types into the sample of every grammar. It takes an edit that
// makes an error back again.
func TestLocalReparseAcrossGrammars(t *testing.T) {
	languages, quiet, answered := 0, []string(nil), 0
	for i, entry := range grammars.AllLanguages() {
		if raceEnabled && i%8 != 0 {
			continue
		}
		languages++
		lt := newLocalTester(t, entry.Name)
		src := grammars.ParseSmokeSample(entry.Name)
		limit := 2*len(src) + 100
		words := localWord.FindAllStringIndex(src, -1)
		tree := lt.parse(src)
		if len(words) == 0 || tree.RootNode().HasError() {
			t.Errorf("%s: the sample is empty or has an error: the test would compare nothing", entry.Name)
			continue
		}
		rng := rand.New(rand.NewSource(int64(i)))
		here := 0
		for step := 0; step < 60; step++ {
			next := src
			for edits := 1 + rng.Intn(4)/3; edits > 0; edits-- {
				words = localWord.FindAllStringIndex(next, -1)
				if len(words) == 0 {
					break
				}
				at, from := words[rng.Intn(len(words))], words[rng.Intn(len(words))]
				start, end, text := at[0], at[1], next[from[0]:from[1]]
				switch rng.Intn(6) {
				case 0: // the word goes
					text = ""
				case 1: // a new word before it
					end = start
				case 2: // a letter more
					start, text = end, "x"
				case 3: // a digit more
					start, text = end, "1"
				case 4: // the word twice
					start, text = end, next[at[0]:at[1]]
				}
				var e gts.InputEdit
				next, e = localEdit(next, start, end, text)
				tree.Edit(e)
			}
			var local bool
			if tree, local = lt.step(src, next, tree); local {
				here++
			}
			if tree.RootNode().HasError() || len(next) > limit {
				tree = lt.back(next, src, tree)
				continue
			}
			src = next
		}
		tree.Release()
		if answered += here; here == 0 {
			quiet = append(quiet, entry.Name)
		}
	}
	if len(quiet) != 0 || answered < 20*languages {
		t.Errorf("%d local reparses in %d languages, none in %v: the test compares too little", answered, languages, quiet)
	}
	t.Logf("%d languages, %d local reparses", languages, answered)
}

// TestLocalReparseTakesOldTokensAtOnePlace has a dedent and a newline without text at the same
// byte. Agda's scanner finds both in one scan and keeps the newline to itself: as in C, no tree
// has that. So the parser must take the old newline after the old dedent, not ask for a new one.
func TestLocalReparseTakesOldTokensAtOnePlace(t *testing.T) {
	lt := newLocalTester(t, "agda")
	src := "module A where\n\n  open X\n  module B where\n    x = y\n\n  -- c\n  module C where\n    z = w\n"
	at := strings.Index(src, "  module C")
	next, e := localEdit(src, at, at, "e")
	tree := lt.parse(src)
	tree.Edit(e)
	tree, local := lt.step(src, next, tree)
	defer tree.Release()
	if !local || tree.RootNode().HasError() {
		t.Errorf("local %v, error %v: the test compares nothing", local, tree.RootNode().HasError())
	}
}

// TestLocalReparseLeavesBrokenCodeAlone has a syntax error from the start, so there never is a
// local reparse. Then every tree must be the one that C makes, with its hidden nodes and parse
// states. The scanner of F# reads the column, and Tree.Edit marks what depends on it.
func TestLocalReparseLeavesBrokenCodeAlone(t *testing.T) {
	src := "type]\nr(0:"
	lt := newLocalTester(t, "fsharp")
	reparse := func(at int, off bool) (hash, rows uint64) {
		defer bind.ShortcutOff(bind.ShortcutOff(off))
		tree := lt.parse(src)
		if !tree.RootNode().HasError() {
			t.Fatal("the text has no syntax error")
		}
		next, e := localEdit(src, at, at, "x")
		tree.Edit(e)
		now, local := lt.reparse(next, tree)
		tree.Release()
		if local {
			t.Errorf("byte %d: a local reparse of broken code", at)
		}
		hash, rows = bind.CompactRecords(now, nil)
		now.Release()
		return hash, rows
	}
	for at := range len(src) {
		hash, rows := reparse(at, false)
		if h, n := reparse(at, true); h != hash || n != rows {
			t.Errorf("an x at byte %d: records %x (%d), on C's way %x (%d)", at, hash, rows, h, n)
		}
	}
}

// TestLocalReparseAfterARepair breaks a text and repairs it. A local reparse needs a tree
// without an error, so both go through the whole text. But then typing far below must be
// local again: what the parser did because of the error must not stay in the notes.
func TestLocalReparseAfterARepair(t *testing.T) {
	for name, part := range map[string]string{
		"typescript": "function f(a: number, b: number): number {\n  const c = a + b;\n  return c;\n}\n\n",
		"ruby":       "def f(a, b)\n  c = a + b\n  c\nend\n\n",
	} {
		lt := newLocalTester(t, name)
		src := strings.Repeat(part, 40)
		far := strings.LastIndex(src[:len(src)-3*len(part)], "c") + 1
		broken := 0
		for at := 0; at < len(part); at += 2 {
			for _, text := range []string{"{", "(", "`", "\"", "x"} {
				tree := lt.parse(src)
				next, e := localEdit(src, at, at, text)
				tree.Edit(e)
				step, _ := lt.reparse(next, tree)
				tree.Release()
				if step.RootNode().HasError() {
					broken++
				}
				_, e = localEdit(next, at, at+len(text), "")
				step.Edit(e)
				tree, _ = lt.reparse(src, step)
				step.Release()
				next, e = localEdit(src, far, far, "x")
				tree.Edit(e)
				step, local := lt.reparse(next, tree)
				tree.Release()
				fresh := lt.parse(next)
				if !local {
					t.Errorf("%s: %q at byte %d and out again: typing at byte %d is not local", name, text, at, far)
				}
				if g, w := lt.text(step), lt.text(fresh); g != w {
					t.Errorf("%s: %q at byte %d and out again: typing at byte %d gives\n%s\nwant\n%s", name, text, at, far, g, w)
				}
				step.Release()
				fresh.Release()
			}
		}
		if broken < len(part) {
			t.Errorf("%s: only %d texts with an error: the test compares too little", name, broken)
		}
	}
}
