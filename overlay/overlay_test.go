package overlay_test

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/overlay"
)

// readFixture reads a file from ../testdata/incremental_gate.
func readFixture(tb testing.TB, file string) []byte {
	tb.Helper()
	data, err := os.ReadFile("../testdata/incremental_gate/" + file)
	if err != nil {
		tb.Fatalf("read fixture %s: %v", file, err)
	}
	return data
}

// freshSExpr parses source with a new parser and returns the root
// S-expression and whether the root has errors.
func freshSExpr(tb testing.TB, lang *gotreesitter.Language, source []byte) (string, bool) {
	tb.Helper()
	sexpr, hasError, err := freshSExprErr(lang, source)
	if err != nil {
		tb.Fatalf("fresh parse: %v", err)
	}
	return sexpr, hasError
}

func freshSExprErr(lang *gotreesitter.Language, source []byte) (string, bool, error) {
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(source)
	if err != nil {
		return "", false, err
	}
	if tree == nil {
		return "", false, fmt.Errorf("fresh parse returned a nil tree")
	}
	defer tree.Release()
	root := tree.RootNode()
	if root == nil {
		return "", false, fmt.Errorf("fresh parse returned a nil root")
	}
	return root.SExpr(lang), root.HasError(), nil
}

func insertAt(source []byte, pos int, text string) []byte {
	out := make([]byte, 0, len(source)+len(text))
	out = append(out, source[:pos]...)
	out = append(out, text...)
	out = append(out, source[pos:]...)
	return out
}

func lineStarts(source []byte) []int {
	starts := []int{0}
	for i, b := range source {
		if b == '\n' && i+1 < len(source) {
			starts = append(starts, i+1)
		}
	}
	return starts
}

type namedEdit struct {
	name string
	src  []byte
}

type fixture struct {
	name    string
	file    string
	lang    *gotreesitter.Language
	comment string
	isJSON  bool
}

func allFixtures() []fixture {
	return []fixture{
		{name: "go_print.go", file: "go_print.go", lang: grammars.GoLanguage(), comment: "// overlay edit\n"},
		{name: "python_setup.py", file: "python_setup.py", lang: grammars.PythonLanguage(), comment: "# overlay edit\n"},
		{name: "json_contract.json", file: "json_contract.json", lang: grammars.JsonLanguage(), isJSON: true},
		{name: "javascript_grammar.js", file: "javascript_grammar.js", lang: grammars.JavascriptLanguage(), comment: "// overlay edit\n"},
	}
}

// editsFor builds deterministic edits that keep the fixture valid.
func editsFor(f fixture, source []byte) []namedEdit {
	var edits []namedEdit
	add := func(name string, src []byte) {
		edits = append(edits, namedEdit{name: name, src: src})
	}

	if f.isJSON {
		var commas []int
		for i, b := range source {
			if b == ',' {
				commas = append(commas, i)
			}
		}
		if len(commas) == 0 {
			return edits
		}
		for k := 0; k < 12; k++ {
			pos := commas[k*(len(commas)-1)/11]
			add(fmt.Sprintf("space after comma %d", k), insertAt(source, pos+1, " "))
		}
		add("two spaces after first comma", insertAt(source, commas[0]+1, "  "))
		add("prepend newline", insertAt(source, 0, "\n"))
		add("append newline", append(append([]byte{}, source...), '\n'))
		return edits
	}

	starts := lineStarts(source)
	for k := 0; k < 8; k++ {
		line := k * (len(starts) - 1) / 7
		add(fmt.Sprintf("comment at line %d", line), insertAt(source, starts[line], f.comment))
	}
	if len(starts) > 1 {
		add("comment after first line", insertAt(source, starts[1], f.comment))
	}
	add("prepend newline", insertAt(source, 0, "\n"))
	add("append newline", append(append([]byte{}, source...), '\n'))
	add("append comment", append(append([]byte{}, source...), f.comment...))
	if idx := bytes.Index(source, []byte("\n\n")); idx >= 0 {
		edited := make([]byte, 0, len(source)-1)
		edited = append(edited, source[:idx+1]...)
		edited = append(edited, source[idx+2:]...)
		add("delete blank line", edited)
	}
	return edits
}

func countNodes(node *gotreesitter.Node) int {
	if node == nil {
		return 0
	}
	total := 1
	for i := 0; i < node.ChildCount(); i++ {
		total += countNodes(node.Child(i))
	}
	return total
}

func TestDerivedTreeEqualsFreshParse(t *testing.T) {
	for _, f := range allFixtures() {
		f := f
		t.Run(f.file, func(t *testing.T) {
			source := readFixture(t, f.file)
			edits := editsFor(f, source)
			if len(edits) < 12 {
				t.Fatalf("fixture %s: built %d edits, want at least 12", f.file, len(edits))
			}

			base := overlay.New()
			defer base.Close()
			if err := base.Put(f.name, overlay.Document{Language: f.lang, Source: source}); err != nil {
				t.Fatalf("base Put: %v", err)
			}
			before := base.Stats()
			comparisons := 0
			for _, edit := range edits {
				view, err := base.Fork()
				if err != nil {
					t.Fatalf("edit %s: Fork: %v", edit.name, err)
				}
				if err := view.Put(f.name, overlay.Document{Language: f.lang, Source: edit.src}); err != nil {
					view.Close()
					t.Fatalf("edit %s: Put: %v", edit.name, err)
				}
				tree, err := view.Tree(f.name)
				if err != nil {
					view.Close()
					t.Fatalf("edit %s: Tree: %v", edit.name, err)
				}
				derived := tree.RootNode().SExpr(f.lang)
				fresh, freshHasError := freshSExpr(t, f.lang, edit.src)
				if !freshHasError {
					comparisons++
					if derived != fresh {
						view.Close()
						t.Fatalf("fixture %s edit %s: derived tree differs from fresh parse\nfirst difference at byte %d of %d/%d\nderived around: %q\nfresh around: %q\ninput:\n%s",
							f.file, edit.name, firstDiff(derived, fresh), len(derived), len(fresh),
							snippet(derived, firstDiff(derived, fresh)), snippet(fresh, firstDiff(derived, fresh)), edit.src)
					}
				} else {
					t.Logf("edit %s: fresh parse has errors, skipping comparison", edit.name)
				}
				view.Close()
			}
			if comparisons == 0 {
				t.Fatalf("fixture %s: no comparisons ran", f.file)
			}
			after := base.Stats()
			if after.Incremental <= before.Incremental {
				t.Fatalf("fixture %s: Stats.Incremental did not grow: before %+v after %+v", f.file, before, after)
			}
		})
	}
}

func firstDiff(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func snippet(s string, around int) string {
	lo := around - 80
	if lo < 0 {
		lo = 0
	}
	hi := around + 80
	if hi > len(s) {
		hi = len(s)
	}
	return s[lo:hi]
}

func TestBaseUntouched(t *testing.T) {
	lang := grammars.GoLanguage()
	source := readFixture(t, "go_print.go")
	name := "go_print.go"

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	baseTree, err := base.Tree(name)
	if err != nil {
		t.Fatalf("base Tree: %v", err)
	}
	wantSExpr := baseTree.RootNode().SExpr(lang)
	wantSource := append([]byte{}, baseTree.Source()...)

	for _, edit := range editsFor(fixture{name: name, file: name, lang: lang, comment: "// overlay edit\n"}, source) {
		view, err := base.Fork()
		if err != nil {
			t.Fatalf("edit %s: Fork: %v", edit.name, err)
		}
		if err := view.Put(name, overlay.Document{Language: lang, Source: edit.src}); err != nil {
			view.Close()
			t.Fatalf("edit %s: Put: %v", edit.name, err)
		}
		if _, err := view.Tree(name); err != nil {
			view.Close()
			t.Fatalf("edit %s: Tree: %v", edit.name, err)
		}
		view.Close()
	}

	again, err := base.Tree(name)
	if err != nil {
		t.Fatalf("base Tree after forks: %v", err)
	}
	if again != baseTree {
		t.Fatalf("base tree pointer changed: before %p after %p", baseTree, again)
	}
	if got := again.RootNode().SExpr(lang); got != wantSExpr {
		t.Fatalf("base SExpr changed after forks")
	}
	if !bytes.Equal(again.Source(), wantSource) {
		t.Fatalf("base tree source bytes changed after forks")
	}
	if got, ok := base.Source(name); !ok || !bytes.Equal(got, source) {
		t.Fatalf("base Source changed after forks (ok=%v)", ok)
	}
}

func TestViewsAreIndependent(t *testing.T) {
	lang := grammars.PythonLanguage()
	source := readFixture(t, "python_setup.py")
	name := "python_setup.py"
	editedA := insertAt(source, 0, "# worker a\n")
	editedB := insertAt(source, 0, "# worker b\n")

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	baseTree, err := base.Tree(name)
	if err != nil {
		t.Fatalf("base Tree: %v", err)
	}

	viewA, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork A: %v", err)
	}
	defer viewA.Close()
	if err := viewA.Put(name, overlay.Document{Language: lang, Source: editedA}); err != nil {
		t.Fatalf("view A Put: %v", err)
	}
	viewB, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork B: %v", err)
	}
	defer viewB.Close()
	if err := viewB.Put(name, overlay.Document{Language: lang, Source: editedB}); err != nil {
		t.Fatalf("view B Put: %v", err)
	}
	viewC, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork C: %v", err)
	}
	defer viewC.Close()

	comparisons := 0
	check := func(layer *overlay.Layer, want []byte, label string) *gotreesitter.Tree {
		t.Helper()
		got, ok := layer.Source(name)
		if !ok || !bytes.Equal(got, want) {
			t.Fatalf("%s: Source mismatch (ok=%v)", label, ok)
		}
		tree, err := layer.Tree(name)
		if err != nil {
			t.Fatalf("%s: Tree: %v", label, err)
		}
		fresh, hasError := freshSExpr(t, lang, want)
		if hasError {
			t.Fatalf("%s: fresh parse has errors, so no comparison ran", label)
		}
		comparisons++
		if tree.RootNode().SExpr(lang) != fresh {
			t.Fatalf("%s: Tree SExpr differs from fresh parse", label)
		}
		return tree
	}

	treeA := check(viewA, editedA, "view A")
	treeB := check(viewB, editedB, "view B")
	treeC := check(viewC, source, "view C")
	if comparisons == 0 {
		t.Fatalf("view checks ran no comparison against a fresh parse")
	}
	if treeC != baseTree {
		t.Fatalf("unchanged view C tree = %p, want base tree %p", treeC, baseTree)
	}
	if treeA == baseTree || treeB == baseTree || treeA == treeB {
		t.Fatalf("edited views must have distinct trees (base %p, A %p, B %p)", baseTree, treeA, treeB)
	}
}

func TestForkSealsParent(t *testing.T) {
	lang := grammars.PythonLanguage()
	base := overlay.New()
	defer base.Close()
	if err := base.Put("a.py", overlay.Document{Language: lang, Source: []byte("x = 1\n")}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := base.Put("a.py", overlay.Document{Language: lang, Source: []byte("x = 2\n")}); !errors.Is(err, overlay.ErrSealed) {
		t.Fatalf("sealed parent Put: got %v, want ErrSealed", err)
	}
	if err := base.Delete("a.py"); !errors.Is(err, overlay.ErrSealed) {
		t.Fatalf("sealed parent Delete: got %v, want ErrSealed", err)
	}
	if err := child.Put("a.py", overlay.Document{Language: lang, Source: []byte("x = 3\n")}); err != nil {
		t.Fatalf("child Put before its own fork: %v", err)
	}
	// A second fork of the sealed parent still works.
	sibling, err := base.Fork()
	if err != nil {
		t.Fatalf("second Fork of sealed parent: %v", err)
	}
	defer sibling.Close()
	grandchild, err := child.Fork()
	if err != nil {
		t.Fatalf("Fork of child: %v", err)
	}
	defer grandchild.Close()
}

func TestPutNilLanguage(t *testing.T) {
	layer := overlay.New()
	defer layer.Close()
	if err := layer.Put("a.py", overlay.Document{Source: []byte("x = 1\n")}); !errors.Is(err, overlay.ErrNoLanguage) {
		t.Fatalf("Put with nil language: got %v, want ErrNoLanguage", err)
	}
	if _, ok := layer.Source("a.py"); ok {
		t.Fatalf("nil-language Put must not store the document")
	}
}

func TestDeleteHidesName(t *testing.T) {
	lang := grammars.PythonLanguage()
	source := []byte("x = 1\n")
	base := overlay.New()
	defer base.Close()
	if err := base.Put("a.py", overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put a.py: %v", err)
	}
	if err := base.Put("b.py", overlay.Document{Language: lang, Source: []byte("y = 2\n")}); err != nil {
		t.Fatalf("base Put b.py: %v", err)
	}

	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork child: %v", err)
	}
	defer child.Close()
	if err := child.Delete("a.py"); err != nil {
		t.Fatalf("child Delete: %v", err)
	}
	if _, ok := child.Source("a.py"); ok {
		t.Fatalf("child still sees deleted name")
	}
	if _, err := child.Tree("a.py"); !errors.Is(err, overlay.ErrNotFound) {
		t.Fatalf("child Tree deleted: got %v, want ErrNotFound", err)
	}
	if names := child.Names(); len(names) != 1 || names[0] != "b.py" {
		t.Fatalf("child Names = %v, want [b.py]", names)
	}

	grandchild, err := child.Fork()
	if err != nil {
		t.Fatalf("Fork grandchild: %v", err)
	}
	defer grandchild.Close()
	if _, ok := grandchild.Source("a.py"); ok {
		t.Fatalf("grandchild still sees deleted name")
	}
	if _, err := grandchild.Tree("a.py"); !errors.Is(err, overlay.ErrNotFound) {
		t.Fatalf("grandchild Tree deleted: got %v, want ErrNotFound", err)
	}
	if names := grandchild.Names(); len(names) != 1 || names[0] != "b.py" {
		t.Fatalf("grandchild Names = %v, want [b.py]", names)
	}

	// A later Put in the grandchild makes the name visible again and
	// parses fresh (the deleted ancestor entry is no usable base).
	if err := grandchild.Put("a.py", overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("grandchild Put: %v", err)
	}
	before := grandchild.Stats()
	tree, err := grandchild.Tree("a.py")
	if err != nil {
		t.Fatalf("grandchild Tree after Put: %v", err)
	}
	after := grandchild.Stats()
	if after.Fresh <= before.Fresh {
		t.Fatalf("grandchild re-Put did not parse fresh: before %+v after %+v", before, after)
	}
	fresh, hasError := freshSExpr(t, lang, source)
	if hasError {
		t.Fatalf("fresh parse has errors, so no comparison ran")
	}
	if tree.RootNode().SExpr(lang) != fresh {
		t.Fatalf("grandchild tree differs from fresh parse")
	}
	if _, ok := child.Source("a.py"); ok {
		t.Fatalf("child sees grandchild's re-Put; views are not independent")
	}
}

func TestIdenticalPutSharesTree(t *testing.T) {
	lang := grammars.PythonLanguage()
	source := readFixture(t, "python_setup.py")
	name := "python_setup.py"

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	baseTree, err := base.Tree(name)
	if err != nil {
		t.Fatalf("base Tree: %v", err)
	}

	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	before := base.Stats()
	if err := child.Put(name, overlay.Document{Language: lang, Source: append([]byte{}, source...)}); err != nil {
		t.Fatalf("child Put identical: %v", err)
	}
	tree, err := child.Tree(name)
	if err != nil {
		t.Fatalf("child Tree: %v", err)
	}
	if tree != baseTree {
		t.Fatalf("identical Put tree = %p, want shared base tree %p", tree, baseTree)
	}
	after := base.Stats()
	if after.Shared <= before.Shared {
		t.Fatalf("Stats.Shared did not grow: before %+v after %+v", before, after)
	}
	if after.Fresh != before.Fresh || after.Incremental != before.Incremental {
		t.Fatalf("identical Put parsed: before %+v after %+v", before, after)
	}
	ranges, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("child ChangedRanges: %v", err)
	}
	if ranges != nil {
		t.Fatalf("identical Put ChangedRanges = %v, want nil", ranges)
	}
}

func TestChangedRanges(t *testing.T) {
	lang := grammars.GoLanguage()
	source := readFixture(t, "go_print.go")
	name := "go_print.go"

	oldIdent := []byte("FormatString")
	idx := bytes.Index(source, []byte("func FormatString"))
	if idx < 0 {
		t.Fatalf("fixture %s does not contain a FormatString function definition", name)
	}
	idx += len("func ")
	newIdent := "FormatStringLongerOverlayName"
	edited := make([]byte, 0, len(source)+len(newIdent))
	edited = append(edited, source[:idx]...)
	edited = append(edited, newIdent...)
	edited = append(edited, source[idx+len(oldIdent):]...)
	newStart := uint32(idx)
	newEnd := uint32(idx + len(newIdent))

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put(name, overlay.Document{Language: lang, Source: edited}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	ranges, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("child ChangedRanges: %v", err)
	}
	if len(ranges) == 0 {
		t.Fatalf("renamed identifier: ChangedRanges is empty")
	}
	contains := false
	for _, r := range ranges {
		if r.StartByte <= newStart && newEnd <= r.EndByte {
			contains = true
		}
	}
	if !contains {
		t.Fatalf("no changed range contains the renamed identifier span [%d,%d): %v", newStart, newEnd, ranges)
	}
	// Asking again returns the cached ranges.
	again, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("child ChangedRanges again: %v", err)
	}
	if len(again) != len(ranges) {
		t.Fatalf("cached ChangedRanges changed length: %d then %d", len(ranges), len(again))
	}

	// A layer that did not change the name reports no ranges.
	unchanged, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork unchanged: %v", err)
	}
	defer unchanged.Close()
	if ranges, err := unchanged.ChangedRanges(name); err != nil || ranges != nil {
		t.Fatalf("unchanged ChangedRanges = (%v, %v), want (nil, nil)", ranges, err)
	}

	// A whitespace-only edit is reported like any other change (nil
	// now means equal bytes only), covering the inserted space.
	whitespace, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork whitespace: %v", err)
	}
	defer whitespace.Close()
	wsPos := idx
	wsSource := insertAt(source, wsPos, " ")
	if err := whitespace.Put(name, overlay.Document{Language: lang, Source: wsSource}); err != nil {
		t.Fatalf("whitespace Put: %v", err)
	}
	wsRanges, err := whitespace.ChangedRanges(name)
	if err != nil {
		t.Fatalf("whitespace ChangedRanges: %v", err)
	}
	if rangeContaining(wsRanges, uint32(wsPos), uint32(wsPos+1)) < 0 {
		t.Fatalf("whitespace-only ChangedRanges = %v, want a range covering the inserted space at %d", wsRanges, wsPos)
	}
	assertRangesSortedDisjoint(t, wsRanges)

	// A name new in this layer covers the whole document.
	pyLang := grammars.PythonLanguage()
	pySource := readFixture(t, "python_setup.py")
	freshLayer, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork fresh layer: %v", err)
	}
	defer freshLayer.Close()
	if err := freshLayer.Put("new.py", overlay.Document{Language: pyLang, Source: pySource}); err != nil {
		t.Fatalf("fresh layer Put: %v", err)
	}
	ranges, err = freshLayer.ChangedRanges("new.py")
	if err != nil {
		t.Fatalf("new name ChangedRanges: %v", err)
	}
	if len(ranges) != 1 {
		t.Fatalf("new name ChangedRanges = %v, want exactly one range", ranges)
	}
	r := ranges[0]
	if r.StartByte != 0 || r.EndByte != uint32(len(pySource)) || r.StartPoint != (gotreesitter.Point{}) {
		t.Fatalf("new name range header = %+v, want start 0 end %d startpoint {0 0}", r, len(pySource))
	}
	wantEnd := expectedEndPoint(pySource)
	if r.EndPoint != wantEnd {
		t.Fatalf("new name range EndPoint = %+v, want %+v", r.EndPoint, wantEnd)
	}
}

func expectedEndPoint(source []byte) gotreesitter.Point {
	var pt gotreesitter.Point
	for _, b := range source {
		if b == '\n' {
			pt.Row++
			pt.Column = 0
		} else {
			pt.Column++
		}
	}
	return pt
}

func TestNestedForkDerivesFromNearest(t *testing.T) {
	lang := grammars.PythonLanguage()
	source := readFixture(t, "python_setup.py")
	name := "python_setup.py"
	childSource := insertAt(source, 0, "# child edit\n")
	grandchildSource := insertAt(childSource, 0, "# grandchild edit\n")

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork child: %v", err)
	}
	defer child.Close()
	if err := child.Put(name, overlay.Document{Language: lang, Source: childSource}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	grandchild, err := child.Fork()
	if err != nil {
		t.Fatalf("Fork grandchild: %v", err)
	}
	defer grandchild.Close()
	if err := grandchild.Put(name, overlay.Document{Language: lang, Source: grandchildSource}); err != nil {
		t.Fatalf("grandchild Put: %v", err)
	}

	before := base.Stats()
	tree, err := grandchild.Tree(name)
	if err != nil {
		t.Fatalf("grandchild Tree: %v", err)
	}
	after := base.Stats()
	if after.Incremental <= before.Incremental {
		t.Fatalf("grandchild did not derive incrementally: before %+v after %+v", before, after)
	}
	fresh, hasError := freshSExpr(t, lang, grandchildSource)
	if hasError {
		t.Fatalf("fresh parse has errors, so no comparison ran")
	}
	if tree.RootNode().SExpr(lang) != fresh {
		t.Fatalf("grandchild tree differs from fresh parse of grandchild bytes")
	}
	if got, ok := child.Source(name); !ok || !bytes.Equal(got, childSource) {
		t.Fatalf("child Source changed after grandchild edit")
	}
}

func TestCloseOrder(t *testing.T) {
	lang := grammars.PythonLanguage()
	source := readFixture(t, "python_setup.py")
	name := "python_setup.py"
	edited := insertAt(source, 0, "# child edit\n")

	base := overlay.New()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	if err := child.Put(name, overlay.Document{Language: lang, Source: edited}); err != nil {
		t.Fatalf("child Put: %v", err)
	}

	base.Close()
	base.Close() // double Close must not panic

	// The child still works after its parent was closed.
	tree, err := child.Tree(name)
	if err != nil {
		t.Fatalf("child Tree after parent Close: %v", err)
	}
	fresh, hasError := freshSExpr(t, lang, edited)
	if hasError {
		t.Fatalf("fresh parse has errors, so no comparison ran")
	}
	if tree.RootNode().SExpr(lang) != fresh {
		t.Fatalf("child tree after parent Close differs from fresh parse")
	}
	if got, ok := child.Source(name); !ok || !bytes.Equal(got, edited) {
		t.Fatalf("child Source after parent Close mismatch (ok=%v)", ok)
	}

	// Methods on the closed parent report ErrClosed / empty results.
	if _, err := base.Tree(name); !errors.Is(err, overlay.ErrClosed) {
		t.Fatalf("closed parent Tree: got %v, want ErrClosed", err)
	}
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); !errors.Is(err, overlay.ErrClosed) {
		t.Fatalf("closed parent Put: got %v, want ErrClosed", err)
	}
	if err := base.Delete(name); !errors.Is(err, overlay.ErrClosed) {
		t.Fatalf("closed parent Delete: got %v, want ErrClosed", err)
	}
	if _, err := base.Fork(); !errors.Is(err, overlay.ErrClosed) {
		t.Fatalf("closed parent Fork: got %v, want ErrClosed", err)
	}
	if _, err := base.ChangedRanges(name); !errors.Is(err, overlay.ErrClosed) {
		t.Fatalf("closed parent ChangedRanges: got %v, want ErrClosed", err)
	}
	if got, ok := base.Source(name); ok || got != nil {
		t.Fatalf("closed parent Source = (%v, %v), want (nil, false)", got, ok)
	}
	if got := base.Names(); got != nil {
		t.Fatalf("closed parent Names = %v, want nil", got)
	}
	if got := base.Changed(); got != nil {
		t.Fatalf("closed parent Changed = %v, want nil", got)
	}

	child.Close()
	child.Close() // double Close must not panic
	if _, err := child.Tree(name); !errors.Is(err, overlay.ErrClosed) {
		t.Fatalf("closed child Tree: got %v, want ErrClosed", err)
	}
}

func TestConcurrentViews(t *testing.T) {
	type concFixture struct {
		name   string
		lang   *gotreesitter.Language
		edited [][]byte // per worker
	}
	goLang := grammars.GoLanguage()
	pyLang := grammars.PythonLanguage()
	jsonLang := grammars.JsonLanguage()
	goSource := readFixture(t, "go_print.go")
	pySource := readFixture(t, "python_setup.py")
	jsonSource := readFixture(t, "json_contract.json")
	comma := bytes.IndexByte(jsonSource, ',')

	const workers = 16
	fixtures := []concFixture{
		{name: "go_print.go", lang: goLang},
		{name: "python_setup.py", lang: pyLang},
		{name: "json_contract.json", lang: jsonLang},
	}
	for i := 0; i < workers; i++ {
		fixtures[0].edited = append(fixtures[0].edited, insertAt(goSource, 0, fmt.Sprintf("// overlay worker %d\n", i)))
		fixtures[1].edited = append(fixtures[1].edited, insertAt(pySource, 0, fmt.Sprintf("# overlay worker %d\n", i)))
		fixtures[2].edited = append(fixtures[2].edited, insertAt(jsonSource, comma+1, strings.Repeat(" ", i+1)))
	}

	base := overlay.New()
	defer base.Close()
	baseSources := map[string][]byte{
		"go_print.go":        goSource,
		"python_setup.py":    pySource,
		"json_contract.json": jsonSource,
	}
	for _, cf := range fixtures {
		if err := base.Put(cf.name, overlay.Document{Language: cf.lang, Source: baseSources[cf.name]}); err != nil {
			t.Fatalf("base Put %s: %v", cf.name, err)
		}
	}
	var baseTrees []*gotreesitter.Tree
	for _, cf := range fixtures {
		tree, err := base.Tree(cf.name)
		if err != nil {
			t.Fatalf("base Tree %s: %v", cf.name, err)
		}
		baseTrees = append(baseTrees, tree)
	}

	var comparisons atomic.Uint64
	errCh := make(chan error, 128)

	stopWalkers := make(chan struct{})
	var walkerWG sync.WaitGroup
	for w := 0; w < 4; w++ {
		walkerWG.Add(1)
		go func() {
			defer walkerWG.Done()
			for {
				select {
				case <-stopWalkers:
					return
				default:
				}
				for _, tree := range baseTrees {
					if countNodes(tree.RootNode()) == 0 {
						select {
						case errCh <- fmt.Errorf("base tree walk found no nodes"):
						default:
						}
						return
					}
				}
			}
		}()
	}

	var workerWG sync.WaitGroup
	for i := 0; i < workers; i++ {
		workerWG.Add(1)
		go func(id int) {
			defer workerWG.Done()
			view, err := base.Fork()
			if err != nil {
				errCh <- fmt.Errorf("worker %d: Fork: %w", id, err)
				return
			}
			defer view.Close()
			for _, cf := range fixtures {
				edited := cf.edited[id]
				if err := view.Put(cf.name, overlay.Document{Language: cf.lang, Source: edited}); err != nil {
					errCh <- fmt.Errorf("worker %d %s: Put: %w", id, cf.name, err)
					return
				}
				tree, err := view.Tree(cf.name)
				if err != nil {
					errCh <- fmt.Errorf("worker %d %s: Tree: %w", id, cf.name, err)
					return
				}
				if countNodes(tree.RootNode()) == 0 {
					errCh <- fmt.Errorf("worker %d %s: tree walk found no nodes", id, cf.name)
					return
				}
				derived := tree.RootNode().SExpr(cf.lang)
				fresh, hasError, err := freshSExprErr(cf.lang, edited)
				if err != nil {
					errCh <- fmt.Errorf("worker %d %s: fresh parse: %w", id, cf.name, err)
					return
				}
				if hasError {
					errCh <- fmt.Errorf("worker %d %s: fresh parse has errors, so no comparison ran", id, cf.name)
					return
				}
				comparisons.Add(1)
				if derived != fresh {
					d := firstDiff(derived, fresh)
					errCh <- fmt.Errorf("worker %d %s: derived differs from fresh at byte %d (len %d vs %d)\nderived around: %q\nfresh around: %q",
						id, cf.name, d, len(derived), len(fresh), snippet(derived, d), snippet(fresh, d))
					return
				}
			}
		}(i)
	}

	workersDone := make(chan struct{})
	go func() {
		workerWG.Wait()
		close(workersDone)
	}()

	select {
	case <-workersDone:
	case <-time.After(60 * time.Second):
		// Signal the walkers to stop and wait (bounded) for every
		// goroutine before failing, so no goroutine still reads a
		// tree that the deferred base Close would release.
		close(stopWalkers)
		_ = waitGroupBounded(&walkerWG, 10*time.Second)
		select {
		case <-workersDone:
		case <-time.After(10 * time.Second):
		}
		t.Fatalf("concurrent views timed out after 60 seconds")
	}
	close(stopWalkers)
	if !waitGroupBounded(&walkerWG, 10*time.Second) {
		t.Fatalf("concurrent views: walker goroutines did not stop")
	}
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent views: %v", err)
	}
	if comparisons.Load() == 0 {
		t.Fatalf("concurrent views: no comparison against a fresh parse ran")
	}
}

// insertAtMany inserts text at each position in positions (offsets in
// the original source), which must be ascending and distinct.
func insertAtMany(source []byte, positions []int, text string) []byte {
	out := source
	for i := len(positions) - 1; i >= 0; i-- {
		out = insertAt(out, positions[i], text)
	}
	return out
}

// multiPlaceEdit returns source with text inserted at count separate,
// well-separated places: at evenly spaced line starts, or after
// evenly spaced commas for JSON.
func multiPlaceEdit(f fixture, source []byte, count int) []byte {
	if f.isJSON {
		var commas []int
		for i, b := range source {
			if b == ',' {
				commas = append(commas, i)
			}
		}
		if len(commas) < count {
			count = len(commas)
		}
		positions := make([]int, 0, count)
		for i := 0; i < count; i++ {
			idx := 0
			if count > 1 {
				idx = i * (len(commas) - 1) / (count - 1)
			}
			positions = append(positions, commas[idx]+1)
		}
		return insertAtMany(source, positions, " ")
	}
	starts := lineStarts(source)
	if len(starts) < count {
		count = len(starts)
	}
	positions := make([]int, 0, count)
	for i := 0; i < count; i++ {
		idx := 0
		if count > 1 {
			idx = i * (len(starts) - 1) / (count - 1)
		}
		positions = append(positions, starts[idx])
	}
	return insertAtMany(source, positions, f.comment)
}

func TestMultiHunkDerivedTreeEqualsFreshParse(t *testing.T) {
	check := func(t *testing.T, f fixture, source, edited []byte) {
		t.Helper()
		if bytes.Equal(source, edited) {
			t.Fatalf("fixture %s: multi-place edit did not change the source", f.file)
		}
		base := overlay.New()
		defer base.Close()
		if err := base.Put(f.name, overlay.Document{Language: f.lang, Source: source}); err != nil {
			t.Fatalf("base Put: %v", err)
		}
		view, err := base.Fork()
		if err != nil {
			t.Fatalf("Fork: %v", err)
		}
		defer view.Close()
		if err := view.Put(f.name, overlay.Document{Language: f.lang, Source: edited}); err != nil {
			t.Fatalf("view Put: %v", err)
		}
		tree, err := view.Tree(f.name)
		if err != nil {
			t.Fatalf("view Tree: %v", err)
		}
		derived := tree.RootNode().SExpr(f.lang)
		fresh, freshHasError := freshSExpr(t, f.lang, edited)
		if freshHasError {
			t.Fatalf("fixture %s: fresh parse has errors, so no comparison ran", f.file)
		}
		if derived != fresh {
			d := firstDiff(derived, fresh)
			t.Fatalf("fixture %s: derived tree differs from fresh parse at byte %d of %d/%d\nderived around: %q\nfresh around: %q\ninput:\n%s",
				f.file, d, len(derived), len(fresh), snippet(derived, d), snippet(fresh, d), edited)
		}
	}

	for _, f := range allFixtures() {
		f := f
		for _, count := range []int{2, 3, 8} {
			count := count
			t.Run(fmt.Sprintf("%s/%d places", f.file, count), func(t *testing.T) {
				check(t, f, readFixture(t, f.file), multiPlaceEdit(f, readFixture(t, f.file), count))
			})
		}
	}
	// More than 40 separate places still derives the fresh tree (the
	// edit list is capped and merged, not dropped).
	t.Run("go_print.go/45 places", func(t *testing.T) {
		f := allFixtures()[0]
		source := readFixture(t, f.file)
		check(t, f, source, multiPlaceEdit(f, source, 45))
	})
}

func replaceSpan(source []byte, start, end int, text string) []byte {
	out := make([]byte, 0, len(source)-(end-start)+len(text))
	out = append(out, source[:start]...)
	out = append(out, text...)
	out = append(out, source[end:]...)
	return out
}

func assertRangesSortedDisjoint(t *testing.T, ranges []gotreesitter.Range) {
	t.Helper()
	for i := 1; i < len(ranges); i++ {
		if ranges[i].StartByte < ranges[i-1].StartByte {
			t.Fatalf("ranges not sorted by StartByte: %v", ranges)
		}
		if ranges[i].StartByte < ranges[i-1].EndByte {
			t.Fatalf("ranges overlap: %v", ranges)
		}
	}
}

func rangeContaining(ranges []gotreesitter.Range, start, end uint32) int {
	for i, r := range ranges {
		if r.StartByte <= start && end <= r.EndByte {
			return i
		}
	}
	return -1
}

// renamedIdent returns the byte span of the identifier that follows
// prefix+ident in source, for tests that rename a declaration.
func renamedIdent(t *testing.T, source []byte, prefix, ident string) (start, end int) {
	t.Helper()
	idx := bytes.Index(source, []byte(prefix+ident))
	if idx < 0 {
		t.Fatalf("source does not contain %q", prefix+ident)
	}
	start = idx + len(prefix)
	return start, start + len(ident)
}

func TestChangedRangesTwoDistantRenames(t *testing.T) {
	lang := grammars.GoLanguage()
	source := readFixture(t, "go_print.go")
	name := "go_print.go"

	// Rename the first function near the top and a method near the
	// bottom; a function declaration between them is untouched.
	firstOld := "FormatString"
	firstNew := "FormatStringLongerOverlayName"
	secondOld := "doPrintln"
	secondNew := "doPrintlnLongerOverlayName"
	firstStart, firstEnd := renamedIdent(t, source, "func ", firstOld)
	secondStart, secondEnd := renamedIdent(t, source, ") ", secondOld)

	midStart := bytes.Index(source, []byte("func Fprintf("))
	if midStart < 0 {
		t.Fatalf("fixture does not contain Fprintf")
	}
	midEnd := midStart + bytes.IndexByte(source[midStart:], '\n')

	// Apply the bottom rename first so the top offsets do not move.
	edited := replaceSpan(source, secondStart, secondEnd, secondNew)
	secondNewStart := uint32(secondStart)
	secondNewEnd := uint32(secondStart + len(secondNew))
	edited = replaceSpan(edited, firstStart, firstEnd, firstNew)
	// The top rename is before the bottom identifier, so it shifts
	// the bottom identifier's span in the edited file.
	secondNewStart += uint32(len(firstNew) - len(firstOld))
	secondNewEnd += uint32(len(firstNew) - len(firstOld))
	firstNewStart := uint32(firstStart)
	firstNewEnd := uint32(firstStart + len(firstNew))

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put(name, overlay.Document{Language: lang, Source: edited}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	ranges, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("ChangedRanges: %v", err)
	}
	assertRangesSortedDisjoint(t, ranges)
	firstRange := rangeContaining(ranges, firstNewStart, firstNewEnd)
	if firstRange < 0 {
		t.Fatalf("no range contains the first renamed identifier [%d,%d): %v", firstNewStart, firstNewEnd, ranges)
	}
	secondRange := rangeContaining(ranges, secondNewStart, secondNewEnd)
	if secondRange < 0 {
		t.Fatalf("no range contains the second renamed identifier [%d,%d): %v", secondNewStart, secondNewEnd, ranges)
	}
	if firstRange == secondRange {
		t.Fatalf("both renames are in the single range %d: %v", firstRange, ranges)
	}
	if len(ranges) != 2 {
		t.Fatalf("two distant renames: got %d ranges %v, want 2", len(ranges), ranges)
	}
	for i, r := range ranges {
		if r.StartByte < uint32(midEnd) && uint32(midStart) < r.EndByte {
			t.Fatalf("range %d %v intersects the untouched Fprintf declaration [%d,%d)", i, r, midStart, midEnd)
		}
	}
}

func TestChangedRangesStructuralAndTokenChanges(t *testing.T) {
	lang := grammars.GoLanguage()
	source := readFixture(t, "go_print.go")
	name := "go_print.go"

	oldIdent := "FormatString"
	newIdent := "FormatStringLongerOverlayName"
	firstStart, firstEnd := renamedIdent(t, source, "func ", oldIdent)

	// Add a statement at the bottom of doPrintln (a structural
	// change) and rename the identifier at the top (a token change
	// with no structural change).
	stmt := "\tp.buf.writeByte(0)\n"
	anchor := "\tp.buf.writeByte('\\n')\n"
	idx := bytes.Index(source, []byte(anchor))
	if idx < 0 {
		t.Fatalf("fixture does not contain the doPrintln writeByte line")
	}
	stmtPos := idx + len(anchor)

	edited := insertAt(source, stmtPos, stmt)
	// The inserted statement is after the rename, so in the edited
	// file it starts stmtPos shifted by the rename's length change.
	stmtNewStart := uint32(stmtPos + len(newIdent) - len(oldIdent))
	stmtNewEnd := uint32(stmtPos + len(newIdent) - len(oldIdent) + len(stmt))
	edited = replaceSpan(edited, firstStart, firstEnd, newIdent)
	firstNewStart := uint32(firstStart)
	firstNewEnd := uint32(firstStart + len(newIdent))

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put(name, overlay.Document{Language: lang, Source: edited}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	ranges, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("ChangedRanges: %v", err)
	}
	assertRangesSortedDisjoint(t, ranges)
	renameRange := rangeContaining(ranges, firstNewStart, firstNewEnd)
	if renameRange < 0 {
		t.Fatalf("no range contains the renamed identifier [%d,%d): %v", firstNewStart, firstNewEnd, ranges)
	}
	stmtRange := -1
	for i, r := range ranges {
		if r.StartByte < stmtNewEnd && stmtNewStart < r.EndByte {
			stmtRange = i
			break
		}
	}
	if stmtRange < 0 {
		t.Fatalf("no range intersects the added statement [%d,%d): %v", stmtNewStart, stmtNewEnd, ranges)
	}
	if stmtRange == renameRange {
		t.Fatalf("rename and added statement are in the single range %d: %v", renameRange, ranges)
	}
}

func TestChangedRangesPureDeletionInsideToken(t *testing.T) {
	lang := grammars.GoLanguage()
	source := readFixture(t, "go_print.go")
	name := "go_print.go"

	// Delete one byte from inside an identifier. The hunk is a pure
	// deletion whose point in the new file lies strictly inside the
	// (shortened) identifier leaf, so that leaf is reported.
	identStart, identEnd := renamedIdent(t, source, "func ", "FormatString")
	delPos := identStart + 2
	edited := make([]byte, 0, len(source)-1)
	edited = append(edited, source[:delPos]...)
	edited = append(edited, source[delPos+1:]...)
	newStart := uint32(identStart)
	newEnd := uint32(identEnd - 1)

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put(name, overlay.Document{Language: lang, Source: edited}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	ranges, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("ChangedRanges: %v", err)
	}
	assertRangesSortedDisjoint(t, ranges)
	if rangeContaining(ranges, newStart, newEnd) < 0 {
		t.Fatalf("no range contains the shortened identifier [%d,%d): %v", newStart, newEnd, ranges)
	}
}

// TestChangedRangesPureDeletionsAtTokenEdges covers pure deletions whose
// point in the new file lies at a token edge rather than strictly inside
// a token: the end of a shortened identifier, its start, the end of a
// comment, the gap left by a removed argument, and the place where a
// whole declaration was removed. Each must report at least one range
// containing or touching the deletion point.
func TestChangedRangesPureDeletionsAtTokenEdges(t *testing.T) {
	lang := grammars.GoLanguage()
	tests := []struct {
		name       string
		oldSource  string
		newSource  string
		marker     string
		pointAfter int
	}{
		{
			name:       "shortened identifier at its end",
			oldSource:  "package p\n\nfunc counter() int {\n\treturn 1\n}\n",
			newSource:  "package p\n\nfunc count() int {\n\treturn 1\n}\n",
			marker:     "count()",
			pointAfter: len("count"),
		},
		{
			name:       "identifier with first character dropped",
			oldSource:  "package p\n\nfunc counter() int {\n\treturn 1\n}\n",
			newSource:  "package p\n\nfunc ounter() int {\n\treturn 1\n}\n",
			marker:     "ounter()",
			pointAfter: 0,
		},
		{
			name:       "shortened comment at its end",
			oldSource:  "package p\n\n// hello world\nfunc f() {}\n",
			newSource:  "package p\n\n// hello worl\nfunc f() {}\n",
			marker:     "// hello worl\n",
			pointAfter: len("// hello worl"),
		},
		{
			name:       "removed call argument",
			oldSource:  "package p\n\nfunc f() {\n\tg(a, b)\n}\n",
			newSource:  "package p\n\nfunc f() {\n\tg(a)\n}\n",
			marker:     "g(a)",
			pointAfter: len("g(a"),
		},
		{
			name:       "whole function deleted",
			oldSource:  "package p\n\nfunc f() {}\n\nfunc g() {}\n",
			newSource:  "package p\n\nfunc g() {}\n",
			marker:     "func g()",
			pointAfter: len("func"),
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			oldSource := []byte(tc.oldSource)
			newSource := []byte(tc.newSource)
			point := bytes.Index(newSource, []byte(tc.marker))
			if point < 0 {
				t.Fatalf("new source does not contain marker %q", tc.marker)
			}
			point += tc.pointAfter

			base := overlay.New()
			defer base.Close()
			if err := base.Put("main.go", overlay.Document{Language: lang, Source: oldSource}); err != nil {
				t.Fatalf("base Put: %v", err)
			}
			child, err := base.Fork()
			if err != nil {
				t.Fatalf("Fork: %v", err)
			}
			defer child.Close()
			if err := child.Put("main.go", overlay.Document{Language: lang, Source: newSource}); err != nil {
				t.Fatalf("child Put: %v", err)
			}
			ranges, err := child.ChangedRanges("main.go")
			if err != nil {
				t.Fatalf("ChangedRanges: %v", err)
			}
			if len(ranges) == 0 {
				t.Fatalf("pure deletion at a token edge: ChangedRanges is empty, want a range containing or touching deletion point %d in %q", point, newSource)
			}
			assertRangesSortedDisjoint(t, ranges)
			touches := false
			for _, r := range ranges {
				if r.StartByte <= uint32(point) && uint32(point) <= r.EndByte {
					touches = true
				}
			}
			if !touches {
				t.Fatalf("no range contains or touches deletion point %d: %v", point, ranges)
			}
		})
	}

	// Removing one of two spaces between tokens touches no token on
	// either side, so it is reported as a zero-width range at the
	// deletion point (nil now means equal bytes only).
	t.Run("whitespace-only deletion between tokens", func(t *testing.T) {
		oldSource := []byte("package p\n\nfunc f()  int {\n\treturn 1\n}\n")
		newSource := []byte("package p\n\nfunc f() int {\n\treturn 1\n}\n")
		base := overlay.New()
		defer base.Close()
		if err := base.Put("main.go", overlay.Document{Language: lang, Source: oldSource}); err != nil {
			t.Fatalf("base Put: %v", err)
		}
		child, err := base.Fork()
		if err != nil {
			t.Fatalf("Fork: %v", err)
		}
		defer child.Close()
		if err := child.Put("main.go", overlay.Document{Language: lang, Source: newSource}); err != nil {
			t.Fatalf("child Put: %v", err)
		}
		ranges, err := child.ChangedRanges("main.go")
		if err != nil {
			t.Fatalf("ChangedRanges: %v", err)
		}
		// The deletion point in the new source is where "int" starts.
		point := bytes.Index(newSource, []byte(" int")) + 1
		if point <= 0 {
			t.Fatalf("test setup: deletion point not found in %q", newSource)
		}
		if len(ranges) != 1 || ranges[0].StartByte != uint32(point) || ranges[0].EndByte != uint32(point) {
			t.Fatalf("whitespace-only deletion between tokens: ChangedRanges = %v, want one zero-width range at %d", ranges, point)
		}
	})

	// An indentation-only change that moves a statement into a block
	// changes the structure, so it must report a non-empty result even
	// though the hunk itself is whitespace.
	t.Run("python indentation moves statement into block", func(t *testing.T) {
		pyLang := grammars.PythonLanguage()
		oldSource := []byte("if True:\n    x = 1\ny = 2\nz = 3\n")
		newSource := []byte("if True:\n    x = 1\n    y = 2\nz = 3\n")
		base := overlay.New()
		defer base.Close()
		if err := base.Put("main.py", overlay.Document{Language: pyLang, Source: oldSource}); err != nil {
			t.Fatalf("base Put: %v", err)
		}
		child, err := base.Fork()
		if err != nil {
			t.Fatalf("Fork: %v", err)
		}
		defer child.Close()
		if err := child.Put("main.py", overlay.Document{Language: pyLang, Source: newSource}); err != nil {
			t.Fatalf("child Put: %v", err)
		}
		ranges, err := child.ChangedRanges("main.py")
		if err != nil {
			t.Fatalf("ChangedRanges: %v", err)
		}
		if len(ranges) == 0 {
			t.Fatalf("python indentation change that moves a statement into a block: ChangedRanges is empty, want a structural range")
		}
		assertRangesSortedDisjoint(t, ranges)
	})
}

// waitGroupBounded reports whether wg finished within timeout.
func waitGroupBounded(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// TestPutCloseTreeRace races Tree, Put and Close on the same layer (and
// closes the root right after the child). A Tree call that is building
// an entry which a concurrent Put swaps out, while the close chain
// releases the ancestor's trees, must never copy or read a released
// tree. The Tree goroutine deliberately does not read the tree it gets
// back: a concurrent Put or Close ends the returned tree's validity by
// contract, so reading it would race with a legitimate release. Every
// error any goroutine gets back must be nil, ErrClosed or ErrNotFound.
func TestPutCloseTreeRace(t *testing.T) {
	lang := grammars.GoLanguage()
	name := "main.go"
	variants := [][]byte{
		[]byte("package p\n\nfunc f() {}\n"),
		[]byte("// one\npackage p\n\nfunc f() {}\n"),
		[]byte("package p\n\nfunc longerName() {}\n"),
		[]byte("// two two\npackage p\n\nfunc f() {\n\tprintln(1)\n}\n"),
	}
	deadline := time.After(60 * time.Second)
	const iterations = 40
	const rounds = 25
	for iter := 0; iter < iterations; iter++ {
		root := overlay.New()
		if err := root.Put(name, overlay.Document{Language: lang, Source: variants[0]}); err != nil {
			t.Fatalf("iteration %d: root Put: %v", iter, err)
		}
		child, err := root.Fork()
		if err != nil {
			root.Close()
			t.Fatalf("iteration %d: Fork: %v", iter, err)
		}
		if err := child.Put(name, overlay.Document{Language: lang, Source: variants[1]}); err != nil {
			child.Close()
			root.Close()
			t.Fatalf("iteration %d: child Put: %v", iter, err)
		}

		start := make(chan struct{})
		stop := make(chan struct{})
		errCh := make(chan error, 64)
		report := func(err error) {
			select {
			case errCh <- err:
			default:
			}
		}
		stopped := func() bool {
			select {
			case <-stop:
				return true
			default:
				return false
			}
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < rounds; i++ {
				if stopped() {
					return
				}
				tree, err := child.Tree(name)
				if err != nil && !errors.Is(err, overlay.ErrClosed) && !errors.Is(err, overlay.ErrNotFound) {
					report(fmt.Errorf("iter %d round %d: Tree: %w", iter, i, err))
					return
				}
				if err == nil && tree == nil {
					report(fmt.Errorf("iter %d round %d: Tree returned (nil, nil)", iter, i))
					return
				}
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < rounds; i++ {
				if stopped() {
					return
				}
				src := variants[i%len(variants)]
				if err := child.Put(name, overlay.Document{Language: lang, Source: src}); err != nil &&
					!errors.Is(err, overlay.ErrClosed) && !errors.Is(err, overlay.ErrNotFound) {
					report(fmt.Errorf("iter %d round %d: Put: %w", iter, i, err))
					return
				}
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			child.Close()
			root.Close()
		}()
		close(start)

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-deadline:
			// Signal the goroutines to stop and wait (bounded) for
			// them before failing, so no goroutine still touches a
			// tree a deferred Close would release.
			close(stop)
			select {
			case <-done:
			case <-time.After(10 * time.Second):
			}
			child.Close()
			root.Close()
			t.Fatalf("iteration %d: Put/Close/Tree race timed out after 60 seconds", iter)
		}
		close(errCh)
		for err := range errCh {
			child.Close()
			root.Close()
			t.Fatalf("iteration %d: %v", iter, err)
		}
		child.Close()
		root.Close()
	}
}

// TestDerivedTreePositionsEqualFreshParse walks a derived tree and a
// fresh parse in parallel and compares every node's StartByte,
// EndByte, StartPoint and EndPoint. The shapes are already asserted
// equal via SExpr, so a position mismatch is a pure coordinate bug in
// the edited copy the derivation started from.
func TestDerivedTreePositionsEqualFreshParse(t *testing.T) {
	check := func(t *testing.T, f fixture, source, edited []byte) {
		t.Helper()
		if bytes.Equal(source, edited) {
			t.Fatalf("fixture %s: edit did not change the source", f.file)
		}
		base := overlay.New()
		defer base.Close()
		if err := base.Put(f.name, overlay.Document{Language: f.lang, Source: source}); err != nil {
			t.Fatalf("base Put: %v", err)
		}
		view, err := base.Fork()
		if err != nil {
			t.Fatalf("Fork: %v", err)
		}
		defer view.Close()
		if err := view.Put(f.name, overlay.Document{Language: f.lang, Source: edited}); err != nil {
			t.Fatalf("view Put: %v", err)
		}
		tree, err := view.Tree(f.name)
		if err != nil {
			t.Fatalf("view Tree: %v", err)
		}
		derivedRoot := tree.RootNode()
		if derivedRoot == nil {
			t.Fatalf("derived tree has a nil root")
		}

		parser := gotreesitter.NewParser(f.lang)
		freshTree, err := parser.Parse(edited)
		if err != nil {
			t.Fatalf("fresh parse: %v", err)
		}
		defer freshTree.Release()
		freshRoot := freshTree.RootNode()
		if freshRoot == nil {
			t.Fatalf("fresh tree has a nil root")
		}
		if freshRoot.HasError() {
			t.Fatalf("fixture %s: fresh parse has errors, so no position comparison ran\ninput:\n%s", f.file, edited)
		}
		if derived, fresh := derivedRoot.SExpr(f.lang), freshRoot.SExpr(f.lang); derived != fresh {
			d := firstDiff(derived, fresh)
			t.Fatalf("fixture %s: derived tree shape differs from fresh parse at byte %d of %d/%d\nderived around: %q\nfresh around: %q",
				f.file, d, len(derived), len(fresh), snippet(derived, d), snippet(fresh, d))
		}

		comparisons := 0
		var walk func(path string, derived, fresh *gotreesitter.Node)
		walk = func(path string, derived, fresh *gotreesitter.Node) {
			comparisons++
			if derived.StartByte() != fresh.StartByte() ||
				derived.EndByte() != fresh.EndByte() ||
				derived.StartPoint() != fresh.StartPoint() ||
				derived.EndPoint() != fresh.EndPoint() {
				t.Fatalf("fixture %s: node %q positions differ: derived [%d,%d) %+v..%+v, fresh [%d,%d) %+v..%+v",
					f.file, path,
					derived.StartByte(), derived.EndByte(), derived.StartPoint(), derived.EndPoint(),
					fresh.StartByte(), fresh.EndByte(), fresh.StartPoint(), fresh.EndPoint())
			}
			derivedChildren, freshChildren := derived.ChildCount(), fresh.ChildCount()
			if derivedChildren != freshChildren {
				t.Fatalf("fixture %s: node %q child count differs: derived %d, fresh %d",
					f.file, path, derivedChildren, freshChildren)
			}
			for i := 0; i < derivedChildren; i++ {
				walk(fmt.Sprintf("%s/%d", path, i), derived.Child(i), fresh.Child(i))
			}
		}
		walk("", derivedRoot, freshRoot)
		if comparisons == 0 {
			t.Fatalf("fixture %s: no node position comparisons ran", f.file)
		}
	}

	for _, f := range allFixtures() {
		if f.isJSON {
			continue
		}
		f := f
		source := readFixture(t, f.file)
		for _, count := range []int{1, 5, 40} {
			count := count
			t.Run(fmt.Sprintf("%s/%d places", f.file, count), func(t *testing.T) {
				check(t, f, source, multiPlaceEdit(f, source, count))
			})
		}
	}

	// A CRLF variant of the Go fixture: every line ending gains a
	// '\r' byte, in both the base and the edited source.
	t.Run("go_print.go CRLF/5 places", func(t *testing.T) {
		f := allFixtures()[0]
		source := readFixture(t, f.file)
		edited := multiPlaceEdit(f, source, 5)
		crlf := func(b []byte) []byte {
			return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
		}
		check(t, f, crlf(source), crlf(edited))
	})

	// Multi-byte text inserted at five places in the Python fixture.
	// The comment holds a two-byte and a three-byte rune, so byte
	// columns after each insertion shift by more than the rune count.
	t.Run("python_setup.py multi-byte/5 places", func(t *testing.T) {
		f := allFixtures()[1]
		f.comment = "# caf\u00e9 \u2014 overlay edit\n"
		source := readFixture(t, f.file)
		check(t, f, source, multiPlaceEdit(f, source, 5))
	})
}

// TestConcurrentLazyBaseBuild races 16 views to build the ancestor's
// trees lazily: the base trees are not built before the workers
// start, so the workers race on them. Each base document must still
// be parsed exactly once.
func TestConcurrentLazyBaseBuild(t *testing.T) {
	goLang := grammars.GoLanguage()
	pyLang := grammars.PythonLanguage()
	jsonLang := grammars.JsonLanguage()
	goSource := readFixture(t, "go_print.go")
	pySource := readFixture(t, "python_setup.py")
	jsonSource := readFixture(t, "json_contract.json")
	comma := bytes.IndexByte(jsonSource, ',')

	type lazyFixture struct {
		name   string
		lang   *gotreesitter.Language
		source []byte
		edited [][]byte
	}
	const workers = 16
	fixtures := []lazyFixture{
		{name: "go_print.go", lang: goLang, source: goSource},
		{name: "python_setup.py", lang: pyLang, source: pySource},
		{name: "json_contract.json", lang: jsonLang, source: jsonSource},
	}
	for i := 0; i < workers; i++ {
		fixtures[0].edited = append(fixtures[0].edited, insertAt(goSource, 0, fmt.Sprintf("// overlay worker %d\n", i)))
		fixtures[1].edited = append(fixtures[1].edited, insertAt(pySource, 0, fmt.Sprintf("# overlay worker %d\n", i)))
		fixtures[2].edited = append(fixtures[2].edited, insertAt(jsonSource, comma+1, strings.Repeat(" ", i+1)))
	}

	base := overlay.New()
	defer base.Close()
	for _, cf := range fixtures {
		if err := base.Put(cf.name, overlay.Document{Language: cf.lang, Source: cf.source}); err != nil {
			t.Fatalf("base Put %s: %v", cf.name, err)
		}
	}
	// Deliberately no base.Tree calls here: the workers build the
	// base trees lazily, racing each other.

	var comparisons atomic.Uint64
	errCh := make(chan error, 256)
	stop := make(chan struct{})
	var workerWG sync.WaitGroup
	for i := 0; i < workers; i++ {
		workerWG.Add(1)
		go func(id int) {
			defer workerWG.Done()
			view, err := base.Fork()
			if err != nil {
				errCh <- fmt.Errorf("worker %d: Fork: %w", id, err)
				return
			}
			defer view.Close()
			for _, cf := range fixtures {
				select {
				case <-stop:
					return
				default:
				}
				edited := cf.edited[id]
				if err := view.Put(cf.name, overlay.Document{Language: cf.lang, Source: edited}); err != nil {
					errCh <- fmt.Errorf("worker %d %s: Put: %w", id, cf.name, err)
					return
				}
				tree, err := view.Tree(cf.name)
				if err != nil {
					errCh <- fmt.Errorf("worker %d %s: Tree: %w", id, cf.name, err)
					return
				}
				if countNodes(tree.RootNode()) == 0 {
					errCh <- fmt.Errorf("worker %d %s: tree walk found no nodes", id, cf.name)
					return
				}
				derived := tree.RootNode().SExpr(cf.lang)
				fresh, hasError, err := freshSExprErr(cf.lang, edited)
				if err != nil {
					errCh <- fmt.Errorf("worker %d %s: fresh parse: %w", id, cf.name, err)
					return
				}
				if hasError {
					errCh <- fmt.Errorf("worker %d %s: fresh parse has errors, so no comparison ran", id, cf.name)
					return
				}
				comparisons.Add(1)
				if derived != fresh {
					d := firstDiff(derived, fresh)
					errCh <- fmt.Errorf("worker %d %s: derived differs from fresh at byte %d (len %d vs %d)",
						id, cf.name, d, len(derived), len(fresh))
					return
				}
			}
		}(i)
	}

	workersDone := make(chan struct{})
	go func() {
		workerWG.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-time.After(60 * time.Second):
		close(stop)
		select {
		case <-workersDone:
		case <-time.After(10 * time.Second):
		}
		t.Fatalf("concurrent lazy base build timed out after 60 seconds")
	}
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent lazy base build: %v", err)
	}
	if comparisons.Load() == 0 {
		t.Fatalf("concurrent lazy base build: no comparison against a fresh parse ran")
	}
	if got, want := base.Stats().Fresh, uint64(len(fixtures)); got != want {
		t.Fatalf("concurrent lazy base build: Stats().Fresh = %d, want %d (each base document parsed exactly once)", got, want)
	}
}

// TestGrandchildCloseChain closes root and child while the grandchild
// is still open: reading through the grandchild keeps working, and
// the tree obtained from the root earlier is released only when the
// grandchild closes too.
func TestGrandchildCloseChain(t *testing.T) {
	lang := grammars.GoLanguage()
	source := []byte("package p\n\nfunc f() {}\n")
	name := "main.go"

	root := overlay.New()
	if err := root.Put(name, overlay.Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("root Put: %v", err)
	}
	rootTree, err := root.Tree(name)
	if err != nil {
		t.Fatalf("root Tree: %v", err)
	}
	if rootTree.RootNode() == nil {
		t.Fatalf("root tree has a nil root before any Close")
	}

	child, err := root.Fork()
	if err != nil {
		t.Fatalf("Fork child: %v", err)
	}
	grandchild, err := child.Fork()
	if err != nil {
		child.Close()
		root.Close()
		t.Fatalf("Fork grandchild: %v", err)
	}

	root.Close()
	child.Close()

	// The grandchild still works: the close chain has not released
	// the root's tree while a descendant is open.
	tree, err := grandchild.Tree(name)
	if err != nil {
		t.Fatalf("grandchild Tree after root and child Close: %v", err)
	}
	if tree.RootNode() == nil {
		t.Fatalf("grandchild tree has a nil root while grandchild is open")
	}
	fresh, hasError := freshSExpr(t, lang, source)
	if hasError {
		t.Fatalf("fresh parse has errors, so no comparison ran")
	}
	if tree.RootNode().SExpr(lang) != fresh {
		t.Fatalf("grandchild tree after root and child Close differs from fresh parse")
	}
	if rootTree.RootNode() == nil {
		t.Fatalf("root tree released before the grandchild closed")
	}

	grandchild.Close()
	// The chain has now run to the root and released its tree: a
	// released tree's RootNode reports nil.
	if rootTree.RootNode() != nil {
		t.Fatalf("root tree still reports a root after the grandchild closed and released it")
	}
}

// TestLanguageChangeParsesFresh puts the same name in a child with a
// different language than the ancestor's version: the tree parses
// fresh (never shared or derived) and ChangedRanges covers the whole
// document.
func TestLanguageChangeParsesFresh(t *testing.T) {
	goLang := grammars.GoLanguage()
	pyLang := grammars.PythonLanguage()
	goSource := []byte("package p\n\nfunc f() {}\n")
	pySource := []byte("x = 1\n")
	name := "code"

	base := overlay.New()
	defer base.Close()
	if err := base.Put(name, overlay.Document{Language: goLang, Source: goSource}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put(name, overlay.Document{Language: pyLang, Source: pySource}); err != nil {
		t.Fatalf("child Put with a different language: %v", err)
	}

	before := child.Stats()
	tree, err := child.Tree(name)
	if err != nil {
		t.Fatalf("child Tree: %v", err)
	}
	after := child.Stats()
	if after.Fresh != before.Fresh+1 {
		t.Fatalf("language change did not parse fresh exactly once: before %+v after %+v", before, after)
	}
	if after.Incremental != before.Incremental {
		t.Fatalf("language change derived incrementally: before %+v after %+v", before, after)
	}
	fresh, hasError := freshSExpr(t, pyLang, pySource)
	if hasError {
		t.Fatalf("fresh parse has errors, so no comparison ran")
	}
	if tree.RootNode().SExpr(pyLang) != fresh {
		t.Fatalf("language-changed tree differs from a fresh parse in the new language")
	}

	ranges, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("child ChangedRanges: %v", err)
	}
	if len(ranges) != 1 {
		t.Fatalf("language change ChangedRanges = %v, want exactly one whole-document range", ranges)
	}
	r := ranges[0]
	if r.StartByte != 0 || r.EndByte != uint32(len(pySource)) || r.StartPoint != (gotreesitter.Point{}) {
		t.Fatalf("language change range header = %+v, want start 0 end %d startpoint {0 0}", r, len(pySource))
	}
	if want := expectedEndPoint(pySource); r.EndPoint != want {
		t.Fatalf("language change range EndPoint = %+v, want %+v", r.EndPoint, want)
	}
}

// ---- Second-review regression tests (OVERLAY-4) ----

// reviewLeafKey is the (symbol, text) identity of one leaf node.
type reviewLeafKey struct {
	symbol gotreesitter.Symbol
	text   string
}

// reviewLeafSeq collects the leaves of tree in document order as
// (symbol, text) keys, taking text bytes from src.
func reviewLeafSeq(tree *gotreesitter.Tree, src []byte) []reviewLeafKey {
	if tree == nil || tree.RootNode() == nil {
		return nil
	}
	var out []reviewLeafKey
	stack := []*gotreesitter.Node{tree.RootNode()}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node == nil {
			continue
		}
		if node.ChildCount() == 0 {
			text := ""
			if int(node.EndByte()) <= len(src) && node.StartByte() <= node.EndByte() {
				text = string(src[node.StartByte():node.EndByte()])
			}
			out = append(out, reviewLeafKey{symbol: node.Symbol(), text: text})
			continue
		}
		for i := node.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, node.Child(i))
		}
	}
	return out
}

func reviewLeafSeqEqual(a, b []reviewLeafKey) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// reviewFirstLeafDiff returns the index of the first differing leaf
// key, or -1 when the sequences are equal.
func reviewFirstLeafDiff(a, b []reviewLeafKey) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) != len(b) {
		return n
	}
	return -1
}

func leafAt(seq []reviewLeafKey, i int) reviewLeafKey {
	if i < 0 || i >= len(seq) {
		return reviewLeafKey{symbol: 0, text: "<absent>"}
	}
	return seq[i]
}

func reviewFreshTree(t *testing.T, lang *gotreesitter.Language, src []byte) *gotreesitter.Tree {
	t.Helper()
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatalf("fresh parse: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatalf("fresh parse returned no root")
	}
	return tree
}

// reviewAssertTreeEqual compares two trees node by node: type, start
// and end byte, start and end point, child count, HasError and
// IsMissing.
func reviewAssertTreeEqual(t *testing.T, ctx string, lang *gotreesitter.Language, got, want *gotreesitter.Tree) {
	t.Helper()
	if got == nil || got.RootNode() == nil {
		t.Fatalf("%s: derived tree has no root", ctx)
	}
	if want == nil || want.RootNode() == nil {
		t.Fatalf("%s: fresh tree has no root", ctx)
	}
	var walk func(path string, g, w *gotreesitter.Node)
	walk = func(path string, g, w *gotreesitter.Node) {
		if g.Type(lang) != w.Type(lang) ||
			g.StartByte() != w.StartByte() || g.EndByte() != w.EndByte() ||
			g.StartPoint() != w.StartPoint() || g.EndPoint() != w.EndPoint() ||
			g.ChildCount() != w.ChildCount() ||
			g.HasError() != w.HasError() || g.IsMissing() != w.IsMissing() {
			t.Fatalf("%s: node %q differs: derived (type %q [%d,%d) %+v..%+v children %d err %v missing %v), fresh (type %q [%d,%d) %+v..%+v children %d err %v missing %v)",
				ctx, path,
				g.Type(lang), g.StartByte(), g.EndByte(), g.StartPoint(), g.EndPoint(), g.ChildCount(), g.HasError(), g.IsMissing(),
				w.Type(lang), w.StartByte(), w.EndByte(), w.StartPoint(), w.EndPoint(), w.ChildCount(), w.HasError(), w.IsMissing())
		}
		for i := 0; i < g.ChildCount(); i++ {
			walk(path+"/"+g.Type(lang), g.Child(i), w.Child(i))
		}
	}
	walk("", got.RootNode(), want.RootNode())
}

var reviewTokenRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*|[0-9]+`)

// reviewLineSpans returns [start,end) spans of each line of src,
// including the trailing newline when present.
func reviewLineSpans(src []byte) [][2]int {
	var spans [][2]int
	for start := 0; start < len(src); {
		end := bytes.IndexByte(src[start:], '\n')
		if end < 0 {
			spans = append(spans, [2]int{start, len(src)})
			break
		}
		end += start + 1
		spans = append(spans, [2]int{start, end})
		if end >= len(src) {
			break
		}
		start = end
	}
	if len(spans) == 0 {
		spans = append(spans, [2]int{0, 0})
	}
	return spans
}

func reviewRuneStarts(src []byte) []int {
	starts := make([]int, 0, len(src)+1)
	for i := range src {
		if utf8.RuneStart(src[i]) {
			starts = append(starts, i)
		}
	}
	return append(starts, len(src))
}

const reviewPrintable = "abcXYZ019 _+-(){}[]<>=;:,.'\"/*#\t"

// reviewOneRandomEdit applies one random edit of one kind to src:
// delete a byte range within a line, insert a random printable
// string, replace a token with another, delete a whole line,
// duplicate a line, or (when bracket is set) insert an unbalanced
// bracket.
func reviewOneRandomEdit(rng *rand.Rand, src []byte, bracket bool) []byte {
	kinds := 5
	if bracket {
		kinds = 6
	}
	lines := reviewLineSpans(src)
	switch rng.Intn(kinds) {
	case 0: // delete a random byte range within a line
		line := lines[rng.Intn(len(lines))]
		contentEnd := line[1]
		if contentEnd > line[0] && src[contentEnd-1] == '\n' {
			contentEnd--
		}
		if contentEnd <= line[0] {
			return src
		}
		a := line[0] + rng.Intn(contentEnd-line[0])
		b := a + rng.Intn(contentEnd-a+1)
		out := make([]byte, 0, len(src)-(b-a))
		out = append(out, src[:a]...)
		out = append(out, src[b:]...)
		return out
	case 1: // insert a random printable string
		starts := reviewRuneStarts(src)
		pos := starts[rng.Intn(len(starts))]
		n := 1 + rng.Intn(8)
		var ins []byte
		for i := 0; i < n; i++ {
			ins = append(ins, reviewPrintable[rng.Intn(len(reviewPrintable))])
		}
		out := make([]byte, 0, len(src)+len(ins))
		out = append(out, src[:pos]...)
		out = append(out, ins...)
		out = append(out, src[pos:]...)
		return out
	case 2: // replace a token with another
		locs := reviewTokenRe.FindAllIndex(src, -1)
		if len(locs) == 0 {
			return src
		}
		loc := locs[rng.Intn(len(locs))]
		repl := []string{"zz", "foo1", "x", "42", "renamedLonger", "context"}[rng.Intn(6)]
		out := make([]byte, 0, len(src)-(loc[1]-loc[0])+len(repl))
		out = append(out, src[:loc[0]]...)
		out = append(out, repl...)
		out = append(out, src[loc[1]:]...)
		return out
	case 3: // delete a whole line
		line := lines[rng.Intn(len(lines))]
		out := make([]byte, 0, len(src)-(line[1]-line[0]))
		out = append(out, src[:line[0]]...)
		out = append(out, src[line[1]:]...)
		return out
	case 4: // duplicate a line
		line := lines[rng.Intn(len(lines))]
		out := make([]byte, 0, len(src)+(line[1]-line[0]))
		out = append(out, src[:line[1]]...)
		out = append(out, src[line[0]:line[1]]...)
		out = append(out, src[line[1]:]...)
		return out
	default: // insert an unbalanced bracket
		pos := 0
		if rng.Intn(2) == 0 {
			pos = lines[rng.Intn(len(lines))][0]
		} else {
			starts := reviewRuneStarts(src)
			pos = starts[rng.Intn(len(starts))]
		}
		ins := []byte{[]byte("({[)")[rng.Intn(4)]}
		out := make([]byte, 0, len(src)+1)
		out = append(out, src[:pos]...)
		out = append(out, ins...)
		out = append(out, src[pos:]...)
		return out
	}
}

// reviewApplyRandomEdit applies one random edit that changes src.
func reviewApplyRandomEdit(rng *rand.Rand, src []byte, bracket bool) []byte {
	for attempt := 0; attempt < 25; attempt++ {
		if out := reviewOneRandomEdit(rng, src, bracket); !bytes.Equal(out, src) {
			return out
		}
	}
	return append([]byte(nil), src...)
}

func reviewPointAt(b []byte) gotreesitter.Point {
	var pt gotreesitter.Point
	for _, c := range b {
		if c == '\n' {
			pt.Row++
			pt.Column = 0
		} else {
			pt.Column++
		}
	}
	return pt
}

// TestChangedRangesWhitespaceMergeAndSplit covers deleting the space
// between two tokens (merging them) and inserting a space that splits
// one token: both change the tokens present, so ChangedRanges must
// report ranges covering the merged or split tokens.
func TestChangedRangesWhitespaceMergeAndSplit(t *testing.T) {
	langs := map[string]*gotreesitter.Language{
		"bash":    grammars.BashLanguage(),
		"clojure": grammars.ClojureLanguage(),
		"scheme":  grammars.SchemeLanguage(),
	}
	cases := []struct {
		name       string
		langName   string
		oldSource  string
		newSource  string
		wantTokens [][2]uint32
	}{
		{"bash merge", "bash", "echo a b\n", "echo ab\n", [][2]uint32{{5, 7}}},
		{"bash split", "bash", "echo ab\n", "echo a b\n", [][2]uint32{{5, 6}, {7, 8}}},
		{"clojure merge", "clojure", "(f a b)\n", "(f ab)\n", [][2]uint32{{3, 5}}},
		{"clojure split", "clojure", "(f ab)\n", "(f a b)\n", [][2]uint32{{3, 4}, {5, 6}}},
		{"scheme merge", "scheme", "(f a b)\n", "(f ab)\n", [][2]uint32{{3, 5}}},
		{"scheme split", "scheme", "(f ab)\n", "(f a b)\n", [][2]uint32{{3, 4}, {5, 6}}},
	}
	ran := 0
	for _, tc := range cases {
		lang := langs[tc.langName]
		if lang == nil {
			t.Logf("%s: %s grammar is not embedded, skipping", tc.name, tc.langName)
			continue
		}
		ran++
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			base := overlay.New()
			defer base.Close()
			if err := base.Put("f", overlay.Document{Language: lang, Source: []byte(tc.oldSource)}); err != nil {
				t.Fatalf("base Put: %v", err)
			}
			child, err := base.Fork()
			if err != nil {
				t.Fatalf("Fork: %v", err)
			}
			defer child.Close()
			if err := child.Put("f", overlay.Document{Language: lang, Source: []byte(tc.newSource)}); err != nil {
				t.Fatalf("child Put: %v", err)
			}
			ranges, err := child.ChangedRanges("f")
			if err != nil {
				t.Fatalf("ChangedRanges: %v", err)
			}
			if len(ranges) == 0 {
				t.Fatalf("%s: %q -> %q: ChangedRanges is nil/empty, want ranges covering %v", tc.name, tc.oldSource, tc.newSource, tc.wantTokens)
			}
			for _, want := range tc.wantTokens {
				covered := false
				for _, r := range ranges {
					if r.StartByte <= want[0] && want[1] <= r.EndByte {
						covered = true
						break
					}
				}
				if !covered {
					t.Fatalf("%s: %q -> %q: no range covers token [%d,%d): ranges %v", tc.name, tc.oldSource, tc.newSource, want[0], want[1], ranges)
				}
			}
		})
	}
	if ran == 0 {
		t.Fatalf("all of bash, clojure and scheme grammars are unavailable")
	}
}

// TestChangedRangesCoverLeafDifferences is a deterministic property
// test: whenever a random single edit changes the leaf (symbol, text)
// sequence between fresh parses of the old and new text,
// ChangedRanges must be non-nil, and every returned range must lie
// inside the new source, be sorted and non-overlapping, and carry
// points matching its bytes.
func TestChangedRangesCoverLeafDifferences(t *testing.T) {
	deadline := time.Now().Add(60 * time.Second)
	rng := rand.New(rand.NewSource(424242))
	type srcCase struct {
		name string
		file string
		lang *gotreesitter.Language
	}
	cases := []srcCase{
		{"go", "go_print.go", grammars.GoLanguage()},
		{"python", "python_setup.py", grammars.PythonLanguage()},
	}
	type prepared struct {
		sc     srcCase
		src    []byte
		oldSeq []reviewLeafKey
		base   *overlay.Layer
	}
	var preps []*prepared
	for _, sc := range cases {
		src := readFixture(t, sc.file)
		freshOld := reviewFreshTree(t, sc.lang, src)
		oldSeq := reviewLeafSeq(freshOld, src)
		freshOld.Release()
		base := overlay.New()
		if err := base.Put(sc.file, overlay.Document{Language: sc.lang, Source: src}); err != nil {
			t.Fatalf("base Put %s: %v", sc.file, err)
		}
		if _, err := base.Tree(sc.file); err != nil {
			t.Fatalf("base Tree %s: %v", sc.file, err)
		}
		preps = append(preps, &prepared{sc: sc, src: src, oldSeq: oldSeq, base: base})
		defer base.Close()
	}
	completed := 0
	const planned = 320
	for i := 0; i < planned; i++ {
		if time.Now().After(deadline) {
			break
		}
		p := preps[i%len(preps)]
		edited := p.src
		for e := 0; e < 1+rng.Intn(3); e++ {
			edited = reviewApplyRandomEdit(rng, edited, false)
		}
		child, err := p.base.Fork()
		if err != nil {
			t.Fatalf("iter %d: Fork: %v", i, err)
		}
		if err := child.Put(p.sc.file, overlay.Document{Language: p.sc.lang, Source: edited}); err != nil {
			child.Close()
			t.Fatalf("iter %d: child Put: %v", i, err)
		}
		ranges, err := child.ChangedRanges(p.sc.file)
		if err != nil {
			child.Close()
			t.Fatalf("iter %d (%s): ChangedRanges: %v", i, p.sc.name, err)
		}
		freshNew := reviewFreshTree(t, p.sc.lang, edited)
		newSeq := reviewLeafSeq(freshNew, edited)
		freshNew.Release()
		if !reviewLeafSeqEqual(p.oldSeq, newSeq) && len(ranges) == 0 {
			d := reviewFirstLeafDiff(p.oldSeq, newSeq)
			child.Close()
			t.Fatalf("iter %d (%s): leaf sequences differ (first diff at leaf %d: old %+v, new %+v) but ChangedRanges is nil/empty\nnew source:\n%s",
				i, p.sc.name, d, leafAt(p.oldSeq, d), leafAt(newSeq, d), edited)
		}
		for j, r := range ranges {
			if r.StartByte > r.EndByte || int(r.EndByte) > len(edited) {
				child.Close()
				t.Fatalf("iter %d (%s): range %d %v lies outside the new source of %d bytes", i, p.sc.name, j, r, len(edited))
			}
			if want := reviewPointAt(edited[:r.StartByte]); r.StartPoint != want {
				child.Close()
				t.Fatalf("iter %d (%s): range %d StartPoint %+v, want %+v computed from bytes", i, p.sc.name, j, r.StartPoint, want)
			}
			if want := reviewPointAt(edited[:r.EndByte]); r.EndPoint != want {
				child.Close()
				t.Fatalf("iter %d (%s): range %d EndPoint %+v, want %+v computed from bytes", i, p.sc.name, j, r.EndPoint, want)
			}
			if j > 0 && ranges[j-1].EndByte >= r.StartByte {
				child.Close()
				t.Fatalf("iter %d (%s): ranges %d and %d overlap or are unsorted: %v", i, p.sc.name, j-1, j, ranges)
			}
		}
		child.Close()
		completed++
	}
	t.Logf("completed %d random edits over %s and %s", completed, cases[0].file, cases[1].file)
	if completed < 300 {
		t.Fatalf("only %d random edits completed before the 60s deadline, want at least 300", completed)
	}
}

// TestDerivedErrorTreeEqualsFresh uses the reviewer's JavaScript
// pair: a view whose text has syntax errors must equal a fresh parse
// of the same bytes node by node, even though an incremental parse
// of the same edit list can differ from a fresh parse.
func TestDerivedErrorTreeEqualsFresh(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	if lang == nil {
		t.Fatal("JavaScript grammar is not available to the package tests")
	}
	baseSrc, err := os.ReadFile("testdata/js_error_base.txt")
	if err != nil {
		t.Fatalf("read js_error_base.txt: %v", err)
	}
	viewSrc, err := os.ReadFile("testdata/js_error_view.txt")
	if err != nil {
		t.Fatalf("read js_error_view.txt: %v", err)
	}
	base := overlay.New()
	defer base.Close()
	if err := base.Put("f.js", overlay.Document{Language: lang, Source: baseSrc}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	if _, err := base.Tree("f.js"); err != nil {
		t.Fatalf("base Tree: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put("f.js", overlay.Document{Language: lang, Source: viewSrc}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	before := child.Stats()
	tree, err := child.Tree("f.js")
	if err != nil {
		t.Fatalf("child Tree: %v", err)
	}
	if after := child.Stats(); after.Reparsed != before.Reparsed+1 || after.Reparsed != 1 {
		t.Fatalf("error-tree derivation: Stats().Reparsed = %d (before %+v, after %+v), want exactly 1", after.Reparsed, before, after)
	}
	if after := child.Stats(); after.Incremental != before.Incremental {
		t.Fatalf("error-tree derivation counted as incremental: before %+v after %+v", before, after)
	}
	fresh := reviewFreshTree(t, lang, viewSrc)
	defer fresh.Release()
	t.Logf("fresh parse HasError=%v", fresh.RootNode().HasError())
	reviewAssertTreeEqual(t, "js_error_view derived vs fresh", lang, tree, fresh)
	ranges, err := child.ChangedRanges("f.js")
	if err != nil {
		t.Fatalf("child ChangedRanges: %v", err)
	}
	// An error view gets real ranges by the hunk rule, not the
	// whole document: the corrupted lines are scattered through
	// the file, so the ranges are non-empty, sorted, and leave
	// most of the unchanged text uncovered.
	if len(ranges) == 0 {
		t.Fatalf("error-tree entry ChangedRanges is empty, want ranges covering the changed lines")
	}
	assertRangesSortedDisjoint(t, ranges)
	covered := uint32(0)
	for _, r := range ranges {
		covered += r.EndByte - r.StartByte
	}
	if len(ranges) == 1 && ranges[0].StartByte == 0 && ranges[0].EndByte == uint32(len(viewSrc)) {
		t.Fatalf("error-tree entry ChangedRanges = %v, want real ranges, not the whole document [0,%d)", ranges, len(viewSrc))
	}
	if covered >= uint32(len(viewSrc)) {
		t.Fatalf("error-tree entry ChangedRanges = %v, want ranges covering less than the whole document [0,%d)", ranges, len(viewSrc))
	}
}

// TestDerivedTreesEqualFreshRandomEdits is a differential property
// test over Go, Python and JavaScript: every derived tree must equal
// a fresh parse of the same bytes node by node, whether or not the
// edited text has syntax errors.
func TestDerivedTreesEqualFreshRandomEdits(t *testing.T) {
	deadline := time.Now().Add(120 * time.Second)
	rng := rand.New(rand.NewSource(777001))
	type srcCase struct {
		name string
		file string
		lang *gotreesitter.Language
	}
	cases := []srcCase{
		{"go", "go_print.go", grammars.GoLanguage()},
		{"python", "python_setup.py", grammars.PythonLanguage()},
		{"javascript", "javascript_grammar.js", grammars.JavascriptLanguage()},
	}
	withErrors, withoutErrors := 0, 0
	for _, sc := range cases {
		if sc.lang == nil {
			t.Fatalf("%s grammar is not available", sc.name)
		}
		src := readFixture(t, sc.file)
		// The Go and JavaScript fixtures are truncated at a
		// top-level boundary of the fixture so that this property
		// test finishes within its deadline under -race; the full
		// fixtures are exercised by the other tests. The truncated
		// sources must still parse without errors.
		switch sc.name {
		case "go":
			lines := reviewLineSpans(src)
			cut := len(src)
			for i, line := range lines {
				if i >= 30 && string(src[line[0]:line[1]]) == "}\n" {
					cut = line[1]
					break
				}
			}
			src = src[:cut]
		case "javascript":
			idx := bytes.Index(src, []byte("\nconst intLiteral"))
			if idx < 0 {
				t.Fatalf("javascript fixture does not contain the intLiteral declaration")
			}
			end := idx + 1 + bytes.IndexByte(src[idx+1:], '\n') + 1
			src = src[:end]
		}
		if freshBase := reviewFreshTree(t, sc.lang, src); freshBase.RootNode().HasError() {
			freshBase.Release()
			t.Fatalf("%s: truncated source does not parse cleanly", sc.name)
		} else {
			freshBase.Release()
		}
		base := overlay.New()
		if err := base.Put(sc.file, overlay.Document{Language: sc.lang, Source: src}); err != nil {
			t.Fatalf("%s base Put: %v", sc.name, err)
		}
		if _, err := base.Tree(sc.file); err != nil {
			t.Fatalf("%s base Tree: %v", sc.name, err)
		}
		done := 0
		for i := 0; i < 300; i++ {
			if time.Now().After(deadline) {
				break
			}
			edited := src
			for e := 0; e < 1+rng.Intn(3); e++ {
				edited = reviewApplyRandomEdit(rng, edited, true)
			}
			fresh := reviewFreshTree(t, sc.lang, edited)
			freshHasError := fresh.RootNode() == nil || fresh.RootNode().HasError()
			child, err := base.Fork()
			if err != nil {
				fresh.Release()
				base.Close()
				t.Fatalf("%s iter %d: Fork: %v", sc.name, i, err)
			}
			if err := child.Put(sc.file, overlay.Document{Language: sc.lang, Source: edited}); err != nil {
				child.Close()
				fresh.Release()
				base.Close()
				t.Fatalf("%s iter %d: child Put: %v", sc.name, i, err)
			}
			tree, err := child.Tree(sc.file)
			if err != nil {
				child.Close()
				fresh.Release()
				base.Close()
				t.Fatalf("%s iter %d: child Tree: %v", sc.name, i, err)
			}
			reviewAssertTreeEqual(t, fmt.Sprintf("%s iter %d", sc.name, i), sc.lang, tree, fresh)
			child.Close()
			fresh.Release()
			done++
			if freshHasError {
				withErrors++
			} else {
				withoutErrors++
			}
		}
		base.Close()
		if done < 300 {
			t.Fatalf("%s: only %d random edits completed before the 120s deadline, want at least 300 per language", sc.name, done)
		}
	}
	t.Logf("cases with errors: %d, without errors: %d", withErrors, withoutErrors)
	if withErrors == 0 {
		t.Fatalf("no case had syntax errors; the error-tree rule was not exercised")
	}
	if withoutErrors == 0 {
		t.Fatalf("no case was error-free; the incremental path was not exercised")
	}
}

// reviewEOFTokenSource is a trivial token source that is always at
// EOF.
type reviewEOFTokenSource struct{}

func (reviewEOFTokenSource) Next() gotreesitter.Token { return gotreesitter.Token{} }

// TestTokenSourceDocumentParsedFresh: a document with a TokenSource
// is always parsed in full, is never shared with its base, and its
// ChangedRanges cover the whole document.
func TestTokenSourceDocumentParsedFresh(t *testing.T) {
	lang := grammars.GoLanguage()
	src := []byte("package p\n\nvar x = 1\n")
	base := overlay.New()
	defer base.Close()
	if err := base.Put("f.go", overlay.Document{Language: lang, Source: src}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	baseTree, err := base.Tree("f.go")
	if err != nil {
		t.Fatalf("base Tree: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	factory := func([]byte) (gotreesitter.TokenSource, error) {
		return reviewEOFTokenSource{}, nil
	}
	if err := child.Put("f.go", overlay.Document{Language: lang, Source: src, TokenSource: factory}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	before := child.Stats()
	tree, err := child.Tree("f.go")
	if err != nil {
		t.Fatalf("child Tree: %v", err)
	}
	after := child.Stats()
	if after.Fresh != before.Fresh+1 {
		t.Fatalf("TokenSource document: Fresh %d -> %d, want exactly one fresh parse", before.Fresh, after.Fresh)
	}
	if after.Incremental != before.Incremental || after.Shared != before.Shared {
		t.Fatalf("TokenSource document must not be derived or shared: before %+v after %+v", before, after)
	}
	if tree == baseTree {
		t.Fatalf("TokenSource document shares the base tree")
	}
	ranges, err := child.ChangedRanges("f.go")
	if err != nil {
		t.Fatalf("child ChangedRanges: %v", err)
	}
	if len(ranges) != 1 || ranges[0].StartByte != 0 || ranges[0].EndByte != uint32(len(src)) {
		t.Fatalf("TokenSource document ChangedRanges = %v, want the whole document [0,%d)", ranges, len(src))
	}
}

// TestPutReplacingBuiltEntryReturnsNewTree: Put on an unsealed layer
// that replaces an already-built entry makes later Tree calls return
// the new document's tree.
func TestPutReplacingBuiltEntryReturnsNewTree(t *testing.T) {
	lang := grammars.GoLanguage()
	src1 := []byte("package p\n\nfunc f() {}\n")
	src2 := []byte("package p\n\nfunc g() {}\n")
	layer := overlay.New()
	defer layer.Close()
	if err := layer.Put("f.go", overlay.Document{Language: lang, Source: src1}); err != nil {
		t.Fatalf("Put v1: %v", err)
	}
	if _, err := layer.Tree("f.go"); err != nil {
		t.Fatalf("Tree v1: %v", err)
	}
	if err := layer.Put("f.go", overlay.Document{Language: lang, Source: src2}); err != nil {
		t.Fatalf("Put v2: %v", err)
	}
	if got, ok := layer.Source("f.go"); !ok || !bytes.Equal(got, src2) {
		t.Fatalf("Source after replace = %q, %v; want the v2 source", got, ok)
	}
	tree2, err := layer.Tree("f.go")
	if err != nil {
		t.Fatalf("Tree v2: %v", err)
	}
	hasG := false
	for _, leaf := range reviewLeafSeq(tree2, src2) {
		if leaf.text == "g" {
			hasG = true
		}
	}
	if !hasG {
		t.Fatalf("Tree after replace does not contain the v2 identifier g: leaves %v", reviewLeafSeq(tree2, src2))
	}
	fresh := reviewFreshTree(t, lang, src2)
	defer fresh.Release()
	reviewAssertTreeEqual(t, "replaced entry vs fresh v2", lang, tree2, fresh)
}

// TestErrorBaseViewsEqualFresh: a base whose own text has syntax
// errors yields views that fix the errors and views that keep them;
// both must equal a fresh parse.
func TestErrorBaseViewsEqualFresh(t *testing.T) {
	lang := grammars.GoLanguage()
	baseSrc := []byte("package p\n\nfunc f() int {\n\treturn 1\n")
	fixed := append(append([]byte(nil), baseSrc...), []byte("}\n")...)
	stillBroken := []byte("package p\n\nfunc g() int {\n\treturn 1\n")
	base := overlay.New()
	defer base.Close()
	if err := base.Put("f.go", overlay.Document{Language: lang, Source: baseSrc}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	baseTree, err := base.Tree("f.go")
	if err != nil {
		t.Fatalf("base Tree: %v", err)
	}
	if !baseTree.RootNode().HasError() {
		t.Fatalf("test setup: base source %q does not have syntax errors", baseSrc)
	}
	for _, tc := range []struct {
		name string
		src  []byte
	}{
		{"view fixes errors", fixed},
		{"view keeps errors", stillBroken},
	} {
		child, err := base.Fork()
		if err != nil {
			t.Fatalf("%s: Fork: %v", tc.name, err)
		}
		if err := child.Put("f.go", overlay.Document{Language: lang, Source: tc.src}); err != nil {
			child.Close()
			t.Fatalf("%s: child Put: %v", tc.name, err)
		}
		tree, err := child.Tree("f.go")
		if err != nil {
			child.Close()
			t.Fatalf("%s: child Tree: %v", tc.name, err)
		}
		fresh := reviewFreshTree(t, lang, tc.src)
		reviewAssertTreeEqual(t, tc.name, lang, tree, fresh)
		fresh.Release()
		child.Close()
	}
}

// TestChangedOnOpenLayer: Changed lists the names this layer itself
// put or deleted while the layer is still open.
func TestChangedOnOpenLayer(t *testing.T) {
	lang := grammars.GoLanguage()
	doc := overlay.Document{Language: lang, Source: []byte("package p\n")}
	base := overlay.New()
	defer base.Close()
	if err := base.Put("b.go", doc); err != nil {
		t.Fatalf("Put b.go: %v", err)
	}
	if err := base.Put("a.go", doc); err != nil {
		t.Fatalf("Put a.go: %v", err)
	}
	if err := base.Delete("c.go"); err != nil {
		t.Fatalf("Delete c.go: %v", err)
	}
	if got := strings.Join(base.Changed(), ","); got != "a.go,b.go,c.go" {
		t.Fatalf("open layer Changed() = %q, want %q", got, "a.go,b.go,c.go")
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put("d.go", doc); err != nil {
		t.Fatalf("child Put d.go: %v", err)
	}
	if got := strings.Join(child.Changed(), ","); got != "d.go" {
		t.Fatalf("open child Changed() = %q, want %q", got, "d.go")
	}
}

// TestCloseRacingChangedRanges closes a layer while other goroutines
// are calling ChangedRanges on it: no panic, and every error is nil
// or ErrClosed.
func TestCloseRacingChangedRanges(t *testing.T) {
	lang := grammars.GoLanguage()
	src := readFixture(t, "go_print.go")
	edited := insertAt(src, 0, "// racing close\n")
	base := overlay.New()
	defer base.Close()
	if err := base.Put("f.go", overlay.Document{Language: lang, Source: src}); err != nil {
		t.Fatalf("base Put: %v", err)
	}
	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	if err := child.Put("f.go", overlay.Document{Language: lang, Source: edited}); err != nil {
		child.Close()
		t.Fatalf("child Put: %v", err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	badErr := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 100; i++ {
				if _, err := child.ChangedRanges("f.go"); err != nil && !errors.Is(err, overlay.ErrClosed) {
					select {
					case badErr <- err:
					default:
					}
					return
				}
			}
		}()
	}
	close(start)
	child.Close()
	wg.Wait()
	close(badErr)
	for err := range badErr {
		t.Fatalf("ChangedRanges racing Close returned %v, want nil or ErrClosed", err)
	}
}
