package engine_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf16"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func describeUTF16Tree(tree *gts.Tree) string {
	var b strings.Builder
	gts.Walk(tree.RootNode(), func(n *gts.Node, depth int) gts.WalkAction {
		fmt.Fprintf(&b, "%d %d %d-%d %v-%v %t%t%t%t\n", depth, n.Symbol(), n.StartByte(), n.EndByte(), n.StartPoint(), n.EndPoint(),
			n.IsNamed(), n.IsExtra(), n.IsMissing(), n.HasError())
		return gts.WalkContinue
	})
	return b.String()
}

// TestIncrementalUTF16EqualsUTF8 edits one text as UTF-16 and as UTF-8. Each reparse must
// reuse the old tree in both, do the same work and give the same tree.
func TestIncrementalUTF16EqualsUTF8(t *testing.T) {
	texts := []string{"", "", " ", "\n", "x", "é", "漢字", "😀", "\"", "1", "a = 'ü'\n"}
	reused := 0
	for i, name := range []string{"bash", "c", "css", "go", "html", "java", "javascript", "json", "markdown", "python", "ruby", "rust", "typescript", "yaml"} {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil {
			t.Fatalf("no language %s", name)
		}
		parser := gts.NewParser(entry.Language())
		text := []rune(grammars.ParseSmokeSample(name))
		tree8, err8 := parser.Parse([]byte(string(text)))
		tree16, err16 := parser.ParseUTF16(utf16.Encode(text))
		if err8 != nil || err16 != nil {
			t.Fatal(name, err8, err16)
		}
		rng := rand.New(rand.NewSource(int64(i)))
		for step := range 40 {
			start := rng.Intn(len(text) + 1)
			end := min(len(text), start+rng.Intn(4))
			insert := []rune(texts[rng.Intn(len(texts))])
			next := append(append(append([]rune(nil), text[:start]...), insert...), text[end:]...)
			old, now := []byte(string(text)), []byte(string(next))
			at := func(text []rune) int { return len(string(text)) }
			units := func(text []rune) uint32 { return uint32(len(utf16.Encode(text))) }
			to := next[:start+len(insert)]
			tree8.Edit(gts.InputEdit{
				StartByte: uint32(at(text[:start])), OldEndByte: uint32(at(text[:end])), NewEndByte: uint32(at(to)),
				StartPoint: ccorePoint(old, at(text[:start])), OldEndPoint: ccorePoint(old, at(text[:end])), NewEndPoint: ccorePoint(now, at(to)),
			})
			if !tree16.EditUTF16(gts.UTF16Edit{StartCodeUnit: units(text[:start]), OldEndCodeUnit: units(text[:end]), NewEndCodeUnit: units(to)}, utf16.Encode(next)) {
				t.Fatalf("%s step %d: EditUTF16 refused the edit", name, step)
			}
			_, served := CcoreTestIncr()
			next8, err8 := parser.ParseIncremental(now, tree8)
			_, served8 := CcoreTestIncr()
			next16, err16 := parser.ParseIncrementalUTF16(utf16.Encode(next), tree16)
			_, served16 := CcoreTestIncr()
			if err8 != nil || err16 != nil {
				t.Fatal(name, step, err8, err16)
			}
			if served16-served8 != served8-served {
				t.Errorf("%s step %d: UTF-16 reuses the old tree: %t, UTF-8: %t", name, step, served16 != served8, served8 != served)
			}
			reused += int(served16 - served8)
			if got, want := next16.ParseRuntime(), next8.ParseRuntime(); got.TokensConsumed != want.TokensConsumed || got.Iterations != want.Iterations {
				t.Errorf("%s step %d: %d tokens and %d steps for UTF-16, %d and %d for UTF-8", name, step, got.TokensConsumed, got.Iterations, want.TokensConsumed, want.Iterations)
			}
			if got, want := describeUTF16Tree(next16), describeUTF16Tree(next8); got != want {
				t.Fatalf("%s step %d: %q -> %q\nUTF-16:\n%s\nUTF-8:\n%s", name, step, string(text), string(next), got, want)
			}
			if rng, ok := next16.UTF16RangeForNode(next16.RootNode()); !ok || string(utf16.Decode(next16.SourceUTF16())) != string(next) ||
				rng.EndCodeUnit != units([]rune(string(now[:next16.RootNode().EndByte()]))) {
				t.Errorf("%s step %d: the root ends at code unit %d, %t", name, step, rng.EndCodeUnit, ok)
			}
			tree8.Release()
			tree16.Release()
			tree8, tree16, text = next8, next16, next
		}
		tree8.Release()
		tree16.Release()
	}
	if reused < 14*30 {
		t.Errorf("only %d reparses reused the old tree", reused)
	}
}

// Half of a surrogate pair and U+FFFD are the same three bytes in UTF-8. The trees of the
// two texts are equal, but each must keep its own UTF-16 source.
func TestIncrementalUTF16KeepsTheOldSource(t *testing.T) {
	parser := gts.NewParser(grammars.DetectLanguageByName("json").Language())
	first, second := []uint16{'"', 0xfffd, '"'}, []uint16{'"', 0xd800, '"'}
	old, err := parser.ParseUTF16(first)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Release()
	next, err := parser.ParseIncrementalUTF16(second, old)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Release()
	if got := old.SourceUTF16()[1]; got != first[1] {
		t.Errorf("the reparse changed the source of the old tree to %x", got)
	}
	if got := next.SourceUTF16()[1]; got != second[1] {
		t.Errorf("the new tree has the source of the old one: %x", got)
	}
}
