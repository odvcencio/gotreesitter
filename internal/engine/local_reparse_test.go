package engine_test

import (
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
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

// localEdit replaces src[start:end] by text.
func localEdit(src string, start, end int, text string) (string, gts.InputEdit) {
	next := src[:start] + text + src[end:]
	return next, gts.InputEdit{
		StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + len(text)),
		StartPoint: ccorePoint([]byte(src), start), OldEndPoint: ccorePoint([]byte(src), end), NewEndPoint: ccorePoint([]byte(next), start+len(text)),
	}
}

var localWord = regexp.MustCompile(`[\pL_][\pL\pN_]*|\pN+|[ \t]+|\n[ \t]*|[^\pL\pN\s]`)

// TestLocalReparseAcrossGrammars types into the sample of every grammar. Whenever the old
// tree was right, a local reparse must give the tree of a fresh parse.
func TestLocalReparseAcrossGrammars(t *testing.T) {
	defer CcoreTestLocal(true)()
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
			got, local := lt.reparse(next, tree)
			fresh := lt.parse(next)
			same := lt.text(got) == lt.text(fresh)
			if local {
				here++
				if !same {
					t.Errorf("%s step %d: %q -> %q: the local reparse gives\n%s\nwant\n%s", entry.Name, step, src, next, lt.text(got), lt.text(fresh))
				}
			}
			tree.Release()
			if fresh.RootNode().HasError() || len(next) > limit {
				got.Release()
				fresh.Release()
				tree = lt.parse(src)
				continue
			}
			// Go on from a right tree: a reparse through the whole text can be wrong, as in C.
			if tree, src = got, next; !same {
				got.Release()
				tree = fresh
			} else {
				fresh.Release()
			}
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
