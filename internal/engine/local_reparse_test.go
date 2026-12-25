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
	random bool // the grammar is a random one
	missed int  // see step

	// ranges makes the included ranges of the next text of those that the edits have moved, if the
	// texts have parts that the parser does not read.
	ranges func(moved []gts.Range) []gts.Range
}

func sameRanges(moved []gts.Range) []gts.Range { return moved }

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

// step reparses text after the edits that made it of from, and releases the tree of from. If the
// text has no error, the new tree must be the one of a fresh parse, with all hidden nodes. If it
// has one, both trees are those of C, and they can differ.
//
// After an edit that repairs a text, C's parser can still find an error, because it takes tokens
// from the tree with the error. So does ours if it cannot tell with a local reparse that there is
// none. That is rare enough to be allowed in random grammars only, where it is counted.
func (lt *localTester) step(from, text string, tree *gts.Tree) (now *gts.Tree, local bool) {
	lt.t.Helper()
	if lt.ranges != nil {
		lt.parser.SetIncludedRanges(lt.ranges(tree.IncludedRanges()))
	}
	now, local = lt.reparse(text, tree)
	tree.Release()
	fresh := lt.parse(text)
	defer fresh.Release()
	switch broken := now.RootNode().HasError(); {
	case broken && lt.random && !local && !fresh.RootNode().HasError():
		lt.missed++
	case !broken || !fresh.RootNode().HasError():
		g, w := lt.text(now), lt.text(fresh)
		if g == w {
			g, w = lt.hidden(now), lt.hidden(fresh)
		}
		if g != w {
			lt.t.Errorf("%s: %q -> %q: the reparse (local: %t) gives\n%s\nwant\n%s", lt.name, from, text, local, g, w)
		}
	}
	if nodes, bytes, _ := CcoreTestReuse(now); local && nodes == 0 && bytes != 0 {
		lt.t.Errorf("%s: %q -> %q: %d bytes of the old tree in no node", lt.name, from, text, bytes)
	}
	return now, local
}

// back goes back from the text now, which has the tree now, to the text src.
func (lt *localTester) back(now, src string, tree *gts.Tree) (_ *gts.Tree, local bool) {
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
	return lt.step(now, src, tree)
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

// TestLocalReparseAcrossGrammars types into the sample of every grammar. After an edit that
// makes an error it goes back to the last text without one.
func TestLocalReparseAcrossGrammars(t *testing.T) {
	languages, quiet, answered, repairs, far := 0, []string(nil), 0, 0, 0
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
			if broken := tree.RootNode().HasError(); broken || len(next) > limit {
				if tree, local = lt.back(next, src, tree); broken {
					if repairs++; !local {
						far++
					}
				}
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
	if repairs < 10*languages || far > repairs/50 {
		t.Errorf("%d of %d repairs were not local", far, repairs)
	}
	t.Logf("%d languages, %d local reparses, %d of %d repairs were not local", languages, answered, far, repairs)
}

// TestLocalReparseLeavesBrokenCodeAlone has a syntax error from the start, so there never is a
// local reparse. Then every tree must be the one that C makes, with its hidden nodes and parse
// states. The scanner of F# reads the column, and Tree.Edit marks what depends on it.
func TestLocalReparseLeavesBrokenCodeAlone(t *testing.T) {
	src := "type]\nr(0:"
	lt := newLocalTester(t, "fsharp")
	reparse := func(at int, off bool) (hash, rows uint64) {
		defer bind.WholeText(bind.WholeText(off))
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

// TestLocalReparseAfterARepair breaks a text, types far below, and repairs it. While the text
// has an error, a tree keeps the last one without an error. So the repair is a local reparse,
// also if the error had changed the whole text after it, and typing after that is one too.
func TestLocalReparseAfterARepair(t *testing.T) {
	for name, part := range map[string]string{
		"typescript": "function f(a: number, b: number): number {\n  const c = a + b;\n  return c;\n}\n\n",
		"ruby":       "def f(a, b)\n  c = a + b\n  c\nend\n\n",
	} {
		lt := newLocalTester(t, name)
		src := strings.Repeat(part, 12)
		far := strings.LastIndex(src[:len(src)-3*len(part)], "c") + 1
		broken := 0
		for at := 0; at < len(part); at += 2 {
			for _, text := range []string{"{", "(", "`", "\"", "x"} {
				tree, now := lt.parse(src), src
				edit := func(start, end int, with string) (local bool) {
					next, e := localEdit(now, start, end, with)
					tree.Edit(e)
					tree, local = lt.step(now, next, tree)
					now = next
					return local
				}
				edit(at, at, text)
				if !tree.RootNode().HasError() {
					tree.Release()
					continue
				}
				broken++
				edit(far+1, far+1, "x")
				if !edit(at, at+len(text), "") {
					t.Errorf("%s: %q at byte %d: taking it out again is not local", name, text, at)
				}
				if !edit(far+1, far+1, "y") {
					t.Errorf("%s: %q at byte %d and out again: typing at byte %d is not local", name, text, at, far)
				}
				if tree.RootNode().HasError() {
					t.Errorf("%s: %q at byte %d and out again: the tree has an error", name, text, at)
				}
				tree.Release()
			}
		}
		if broken < len(part) {
			t.Errorf("%s: only %d texts with an error: the test compares too little", name, broken)
		}
	}
}

// TestLocalReparseAfterTypingAndDeleting types something at every place of a text and deletes it
// again. The tree must be the one that the text had. In C it can be another one: after a slash in
// front of the last brace the if of the Rust text has no expression_statement any more, and after
// a quote in front of the method A is a type in the Java text.
func TestLocalReparseAfterTypingAndDeleting(t *testing.T) {
	for name, src := range map[string]string{
		"rust": "fn main() {\n    let a = 1;\n    if a > 0 { run(); }\n    // done\n}\n",
		"java": "class A {\n  void f() {\n    int x = 1;\n    Object o = List.of(A::run);\n    log(\"done\");\n  }\n}\n",
	} {
		lt := newLocalTester(t, name)
		for at := range len(src) + 1 {
			for _, text := range []string{"/", "\"", "{", ")", "x"} {
				typed, e := localEdit(src, at, at, text)
				tree := lt.parse(src)
				tree.Edit(e)
				tree, _ = lt.step(src, typed, tree)
				tree, _ = lt.back(typed, src, tree)
				tree.Release()
			}
		}
	}
}

// TestLocalReparseBeyondTheLimit puts a long sum into parentheses. The parser is in other states
// between them, so it has to read all tokens again. The new text has no error, so its tree must be
// the one of a fresh parse, and a local reparse is the fast way to it. From a text without an
// error it may take as many steps as it needs. From a text with one it gives up at first, and
// the parser tries again when it knows that the error is gone.
func TestLocalReparseBeyondTheLimit(t *testing.T) {
	lt := newLocalTester(t, "javascript")
	head, sum := "let a = 1;\nx = ", strings.Repeat("b + ", 2000)+"c"
	src := head + sum + ";\n"
	for _, closeFirst := range []bool{true, false} {
		tree, now := lt.parse(src), src
		insert := func(at int, text string) {
			next, e := localEdit(now, at, at, text)
			tree.Edit(e)
			now = next
		}
		// with one reparse for both edits, or with one after each of them
		insert(len(head)+len(sum), ")")
		if !closeFirst {
			tree, _ = lt.step(src, now, tree)
			if !tree.RootNode().HasError() {
				t.Fatal("a parenthesis alone is no error")
			}
		}
		insert(len(head), "(")
		var local bool
		if tree, local = lt.step(src, now, tree); !local || tree.RootNode().HasError() {
			t.Errorf("one reparse for both edits: %t, local: %t, error: %t", closeFirst, local, tree.RootNode().HasError())
		}
		if closeFirst {
			fresh := lt.parse(now)
			if got, all := tree.ParseRuntime().TokensConsumed, fresh.ParseRuntime().TokensConsumed; got > all {
				t.Errorf("the reparse read %d tokens, a fresh parse reads %d", got, all)
			}
			fresh.Release()
		}
		tree.Release()
	}
}

// TestLocalReparseGivesUpInBrokenText opens a parenthesis before a long sum and then types behind
// the sum. To start from the last text without an error, the parser would have to read the whole
// sum again at every letter, only to find the error once more. It gives up after 512 steps.
func TestLocalReparseGivesUpInBrokenText(t *testing.T) {
	lt := newLocalTester(t, "javascript")
	head := "let a = 1;\nx = "
	src := head + strings.Repeat("b + ", 2000) + "c;\nlet d = 2;\n"
	now, e := localEdit(src, len(head), len(head), "(")
	tree := lt.parse(src)
	tree.Edit(e)
	tree, _ = lt.step(src, now, tree)
	defer tree.Release()
	if !tree.RootNode().HasError() {
		t.Fatal("a parenthesis alone is no error")
	}
	at := strings.Index(now, "d = 2")
	next, e := localEdit(now, at, at, "e")
	tokens := func(wholeText bool) uint64 {
		defer bind.WholeText(bind.WholeText(wholeText))
		old := tree.Copy()
		defer old.Release()
		old.Edit(e)
		new, _ := lt.reparse(next, old)
		defer new.Release()
		return new.ParseRuntime().TokensConsumed
	}
	if got, c := tokens(false), tokens(true); got <= c || got > c+512 {
		t.Errorf("the reparse read %d tokens, C's way takes %d: want up to 512 more", got, c)
	}
}

// TestLocalReparseOfAmbiguousText changes a word at the start of a long paragraph. A star can be
// text too, and the parser keeps both meanings up to the end of the paragraph, so every reparse
// has to go there. The tree has far fewer nodes than the parser takes steps.
func TestLocalReparseOfAmbiguousText(t *testing.T) {
	lt := newLocalTester(t, "markdown_inline")
	const lines = "The *parser* keeps a **tree** for each file, and `Tree.Edit` moves its nodes.\n" +
		"Read the [guide](docs/guide.md) first, then the [notes](docs/notes.md \"Notes\").\n" +
		"An image ![logo](logo.png) stands next to <https://example.com> in this line.\n" +
		"A line with ~~old~~ new words, an &amp; entity and a \\* star that stands alone.\n"
	for _, times := range []int{1, 3, 15} {
		src := strings.Repeat(lines, times)
		tree, now := lt.parse(src), src
		for i, at := range []int{0, 13, 40} {
			next, e := localEdit(now, at, at, "x")
			tree.Edit(e)
			var local bool
			if tree, local = lt.step(src, next, tree); !local {
				t.Errorf("%d bytes, edit %d: the reparse was not local", len(src), i)
			}
			now = next
		}
		tree.Release()
	}
}

// TestLocalReparseAfterAnotherText has the parser read another text before each reparse. The place
// where it stopped there must not matter, whatever it is.
func TestLocalReparseAfterAnotherText(t *testing.T) {
	lt := newLocalTester(t, "javascript")
	const src = "a;%b;%c;d;"
	part := func(start, end int) gts.Range {
		return gts.Range{StartByte: uint32(start), EndByte: uint32(end), StartPoint: pointIn(src, start), EndPoint: pointIn(src, end)}
	}
	for at := range src {
		for last := range src {
			lt.parser.SetIncludedRanges([]gts.Range{part(0, 2), part(3, 5), part(6, 10)})
			tree := lt.parse(src)
			next, e := localEdit(src, at, at, "x")
			tree.Edit(e)
			ranges := tree.IncludedRanges()
			lt.parser.SetIncludedRanges([]gts.Range{part(last, last), part(last, last), part(last, last), part(last, last)})
			lt.parse(src).Release()
			lt.ranges = func([]gts.Range) []gts.Range { return ranges }
			tree, _ = lt.step(src, next, tree)
			tree.Release()
		}
	}
}

// TestLocalReparseBehindTheText: a page goes on after a script. An edit there leaves the tree of
// the script as it is, and the parser reads nothing.
func TestLocalReparseBehindTheText(t *testing.T) {
	lt := newLocalTester(t, "javascript")
	lt.ranges = sameRanges
	const src = "let a = 1; b(a);</script><p>text</p>"
	end := strings.Index(src, "</script>")
	lt.parser.SetIncludedRanges([]gts.Range{{EndByte: uint32(end), EndPoint: pointIn(src, end)}})
	tree, now := lt.parse(src), src
	for i, c := range []struct {
		at, del int // from the start, or from the end if it is below 0
		ins     string
		read    bool // the parser reads tokens
	}{
		{at: -4, ins: "x"},
		{at: -len("</p>"), del: 1},
		{at: 4, ins: "b", read: true},
		{at: -1, ins: "\n"},
		{at: 0, ins: "<p>", read: true},          // in front of the script, which is where its first token begins
		{at: len("<p>le"), ins: ")", read: true}, // an error
		{at: -2, ins: "yy", read: true},
		{at: len("<p>le"), del: 1, read: true},
		{at: -3, ins: "z"},
	} {
		if c.at < 0 {
			c.at += len(now)
		}
		next, e := localEdit(now, c.at, c.at+c.del, c.ins)
		tree.Edit(e)
		var local bool
		tree, local = lt.step(now, next, tree)
		if broken := tree.RootNode().HasError(); !local && !broken {
			t.Errorf("edit %d: the reparse was not local", i)
		}
		if n := tree.ParseRuntime().TokensConsumed; n != 0 != c.read {
			t.Errorf("edit %d: the parser read %d tokens", i, n)
		}
		now = next
	}
	tree.Release()
}

// TestLocalReparseWithALogger: the log shows what C's parser does. The tree still is the one of
// a fresh parse, and it does not take a fresh parse to make it.
func TestLocalReparseWithALogger(t *testing.T) {
	lt := newLocalTester(t, "json")
	src := `[1, {"a": [2, 3]}, 4]`
	tree := lt.parse(src)
	next, e := localEdit(src, len(`[1, {"a": [2`), len(`[1, {"a": [2`), "5")
	tree.Edit(e)
	var log strings.Builder
	lt.parser.SetLogger(func(_ gts.ParserLogType, message string) { log.WriteString(message + "\n") })
	now, local := lt.reparse(next, tree)
	lt.parser.SetLogger(nil)
	fresh := lt.parse(next)
	if g, w := lt.text(now), lt.text(fresh); !local || g != w {
		t.Errorf("local: %t, the tree is\n%s\nwant\n%s", local, g, w)
	}
	for text, want := range map[string]int{"parse_after_edit\n": 1, "new_parse\n": 0, "done\n": 1} {
		if got := strings.Count(log.String(), text); got != want {
			t.Errorf("%q is %d times in the log, want %d:\n%s", text, got, want, log.String())
		}
	}
	now.Release()
	fresh.Release()
	tree.Release()
}
