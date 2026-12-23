package overlay

// Tests for the rev-ov4 review findings in overlay lineage:
// ChangedRangesSince across two or more derivations (BLOCKER 1),
// error views (MAJOR 3), a closed ancestor (MAJOR 1), FreshParse cost
// (MINOR 1) and TokenSource agreement between ChangedSince and
// ChangedRangesSince (MINOR 2). Each test body runs under a deadline
// (lsRun): the body runs in a goroutine and the test fails if it does
// not finish in time, instead of hanging the package. Bodies report
// failures as errors; the sdAssertSound checker is run afterwards on
// the main test goroutine (it calls t.Fatalf), while the layers are
// still open so the trees it reads stay alive.
//
// Every table includes an empty document and a document without a
// final newline.

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

const lsMakeBase = "CC := gcc\nall: a.o b.o\n\t]CC) -o $@ $^\n%.o: \\\n%.c\n\t$(CC) -c $< \\\n\t  -O2\nifeq ($(X),1)\nY = 2\nendif\n.PHONY: all\n"
const lsMakeFinal = "CC := gcc\nall: a.o b.o\n\t]CC) -o $@ $^)\n%.o: \\\n%.c\n\t$(CC) -c $< \\\n\t  -O2\nifeq ($(X),1)\nY = 2\nendif\n.PHONY: all\n"

// lsRun runs fn in a goroutine under a deadline and returns its
// cleanup function. fn must report failures as errors, not t.Fatal.
// The layers fn built stay open until the caller runs the returned
// cleanup, so trees captured by fn remain valid for assertions on
// the main goroutine.
func lsRun(t *testing.T, timeout time.Duration, fn func() (func(), error)) func() {
	t.Helper()
	type lsOutcome struct {
		cleanup func()
		err     error
	}
	done := make(chan lsOutcome, 1)
	go func() {
		cleanup, err := fn()
		done <- lsOutcome{cleanup: cleanup, err: err}
	}()
	select {
	case out := <-done:
		if out.err != nil {
			if out.cleanup != nil {
				out.cleanup()
			}
			t.Fatalf("%s: %v", t.Name(), out.err)
		}
		if out.cleanup == nil {
			return func() {}
		}
		return out.cleanup
	case <-time.After(timeout):
		t.Fatalf("%s: exceeded %s deadline", t.Name(), timeout)
	}
	return func() {}
}

func lsCloseAll(layers []*Layer) {
	for i := len(layers) - 1; i >= 0; i-- {
		if layers[i] != nil {
			layers[i].Close()
		}
	}
}

func lsWithoutFinalNewline(s string) string {
	return strings.TrimSuffix(s, "\n")
}

type lsStep struct {
	src string
	del bool
}

// lsChain builds base(first) -> steps... in one stack, calling Tree
// at every step (as the rev-ov4 probes do, so each derivation is the
// incremental result of the previous step). The caller owns the
// layers and must close them.
func lsChain(opts Options, lang *gotreesitter.Language, first string, steps []lsStep) ([]*Layer, error) {
	base := NewWithOptions(opts)
	if err := base.Put("f", Document{Language: lang, Source: []byte(first)}); err != nil {
		return nil, fmt.Errorf("put base: %w", err)
	}
	if _, err := base.Tree("f"); err != nil {
		base.Close()
		return nil, fmt.Errorf("tree base: %w", err)
	}
	layers := []*Layer{base}
	cur := base
	for i, s := range steps {
		next, err := cur.Fork()
		if err != nil {
			lsCloseAll(layers)
			return nil, fmt.Errorf("fork %d: %w", i, err)
		}
		layers = append(layers, next)
		if s.del {
			if err := next.Delete("f"); err != nil {
				lsCloseAll(layers)
				return nil, fmt.Errorf("delete %d: %w", i, err)
			}
		} else {
			if err := next.Put("f", Document{Language: lang, Source: []byte(s.src)}); err != nil {
				lsCloseAll(layers)
				return nil, fmt.Errorf("put %d: %w", i, err)
			}
			if _, err := next.Tree("f"); err != nil {
				lsCloseAll(layers)
				return nil, fmt.Errorf("tree %d: %w", i, err)
			}
		}
		cur = next
	}
	return layers, nil
}

type lsSinceCase struct {
	name         string
	baseTree     *gotreesitter.Tree
	topTree      *gotreesitter.Tree
	ranges       []gotreesitter.Range
	oldSrc       []byte
	newSrc       []byte
	wantNonEmpty bool
}

// TestLineageSoundMakeWitnessChain is BLOCKER 1 input 1: a Make chain
// base=makeFinal, mid=makeBase, top=makeFinal with a far edit at the
// end. The rev-ov4 probes (probe_witness2/3) show the base and top
// trees differ at automatic_variable around byte 35, far from every
// byte hunk; the returned ranges must cover that node, which the
// independent checker sdAssertSound asserts for every node outside
// the ranges.
//
// The trees differ only if the parser goes through the whole text on each edit, as C does. A
// local reparse gives the tree of a fresh parse here, so this test switches it off.
func TestLineageSoundMakeWitnessChain(t *testing.T) {
	defer bind.ShortcutOff(bind.ShortcutOff(true))
	mk := grammars.MakeLanguage()
	farEdit := lsMakeFinal[:len(lsMakeFinal)-len(".PHONY: all\n")] + ".PHONY: allx\n"
	cases := []struct {
		name string
		srcs [3]string // base, mid, top
	}{
		{"witness far edit", [3]string{lsMakeFinal, lsMakeBase, farEdit}},
		{"witness revert to base bytes", [3]string{lsMakeFinal, lsMakeBase, lsMakeFinal}},
		{"witness no final newline", [3]string{lsWithoutFinalNewline(lsMakeFinal), lsWithoutFinalNewline(lsMakeBase), lsWithoutFinalNewline(farEdit)}},
		{"empty base document", [3]string{"", "x: y\n\tcmd\n", "x: z\n\tcmd"}},
		{"empty top document", [3]string{"x: y\n\tcmd\n", "", ""}},
	}
	var got []lsSinceCase
	cleanup := lsRun(t, 60*time.Second, func() (func(), error) {
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		for _, c := range cases {
			layers, err := lsChain(Options{}, mk, c.srcs[0], []lsStep{{src: c.srcs[1]}, {src: c.srcs[2]}})
			if err != nil {
				flat = append(flat, layers...)
				return closeAll, fmt.Errorf("%s: %w", c.name, err)
			}
			flat = append(flat, layers...)
			base, top := layers[0], layers[2]
			bt, err := base.Tree("f")
			if err != nil {
				return closeAll, fmt.Errorf("%s: base tree: %w", c.name, err)
			}
			tt, err := top.Tree("f")
			if err != nil {
				return closeAll, fmt.Errorf("%s: top tree: %w", c.name, err)
			}
			ranges, err := top.ChangedRangesSince(base, "f")
			if err != nil {
				return closeAll, fmt.Errorf("%s: ChangedRangesSince: %w", c.name, err)
			}
			got = append(got, lsSinceCase{
				name: c.name, baseTree: bt, topTree: tt, ranges: ranges,
				oldSrc: []byte(c.srcs[0]), newSrc: []byte(c.srcs[2]),
				wantNonEmpty: true,
			})
		}
		return closeAll, nil
	})
	defer cleanup()
	for _, g := range got {
		hunks, _ := spanEditsChecked(g.oldSrc, g.newSrc)
		sdAssertSound(t, g.ranges, g.baseTree, g.topTree, hunks, g.newSrc)
		if g.wantNonEmpty && len(g.ranges) == 0 {
			t.Errorf("%s: ChangedRangesSince = nil, want ranges covering the differing node", g.name)
		}
	}
}

// TestLineageSoundJSEqualBytesChain is BLOCKER 1 input 2: the
// JavaScript equal-bytes chain (probe_witness_test.go "js revert to
// grand via delete"). In the default mode the two trees differ even
// though the bytes are equal, so ChangedRangesSince must return
// non-nil ranges covering the difference; with FreshParse a tree
// depends only on bytes and language, so it returns nil. As in the
// test above, the trees are equal with local reparses.
func TestLineageSoundJSEqualBytesChain(t *testing.T) {
	defer bind.ShortcutOff(bind.ShortcutOff(true))
	js := grammars.JavascriptLanguage()
	cases := []struct {
		name         string
		first        string
		steps        []lsStep
		wantNonEmpty bool
	}{
		{"js revert to grand via delete", fpJSGrand, []lsStep{{del: true}, {src: fpJSRoot}, {src: fpJSChild}, {src: fpJSGrand}}, true},
		{"js revert no final newline", lsWithoutFinalNewline(fpJSGrand), []lsStep{{del: true}, {src: lsWithoutFinalNewline(fpJSRoot)}, {src: lsWithoutFinalNewline(fpJSChild)}, {src: lsWithoutFinalNewline(fpJSGrand)}}, false},
		{"empty document revert", "", []lsStep{{src: "let a = 1;\n"}, {src: ""}}, false},
		{"no final newline revert", "let a = 1;", []lsStep{{src: "let a = 2;\n"}, {src: "let a = 1;"}}, false},
	}
	type lsJSResult struct {
		name         string
		baseDef      *gotreesitter.Tree
		topDef       *gotreesitter.Tree
		rangesDef    []gotreesitter.Range
		baseFresh    *gotreesitter.Tree
		topFresh     *gotreesitter.Tree
		rangesFresh  []gotreesitter.Range
		oldSrc       []byte
		newSrc       []byte
		wantNonEmpty bool
	}
	var got []lsJSResult
	cleanup := lsRun(t, 60*time.Second, func() (func(), error) {
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		for _, c := range cases {
			topSrc := c.steps[len(c.steps)-1].src
			res := lsJSResult{name: c.name, oldSrc: []byte(c.first), newSrc: []byte(topSrc), wantNonEmpty: c.wantNonEmpty}
			for _, mode := range []struct {
				fresh bool
				set   func(trees [2]*gotreesitter.Tree, ranges []gotreesitter.Range)
			}{
				{false, func(trees [2]*gotreesitter.Tree, ranges []gotreesitter.Range) {
					res.baseDef, res.topDef, res.rangesDef = trees[0], trees[1], ranges
				}},
				{true, func(trees [2]*gotreesitter.Tree, ranges []gotreesitter.Range) {
					res.baseFresh, res.topFresh, res.rangesFresh = trees[0], trees[1], ranges
				}},
			} {
				layers, err := lsChain(Options{FreshParse: mode.fresh}, js, c.first, c.steps)
				if err != nil {
					flat = append(flat, layers...)
					return closeAll, fmt.Errorf("%s fresh=%v: %w", c.name, mode.fresh, err)
				}
				flat = append(flat, layers...)
				base, top := layers[0], layers[len(layers)-1]
				bt, err := base.Tree("f")
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: base tree: %w", c.name, mode.fresh, err)
				}
				tt, err := top.Tree("f")
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: top tree: %w", c.name, mode.fresh, err)
				}
				ranges, err := top.ChangedRangesSince(base, "f")
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: ChangedRangesSince: %w", c.name, mode.fresh, err)
				}
				mode.set([2]*gotreesitter.Tree{bt, tt}, ranges)
			}
			got = append(got, res)
		}
		return closeAll, nil
	})
	defer cleanup()
	for _, g := range got {
		hunks, _ := spanEditsChecked(g.oldSrc, g.newSrc)
		sdAssertSound(t, g.rangesDef, g.baseDef, g.topDef, hunks, g.newSrc)
		if g.wantNonEmpty && len(g.rangesDef) == 0 {
			t.Errorf("%s: default-mode ChangedRangesSince = nil, want ranges covering the tree difference", g.name)
		}
		sdAssertSound(t, g.rangesFresh, g.baseFresh, g.topFresh, hunks, g.newSrc)
		if len(g.rangesFresh) != 0 {
			t.Errorf("%s: FreshParse ChangedRangesSince = %v, want nil for equal bytes", g.name, g.rangesFresh)
		}
	}
}

// TestLineageSoundErrorView is MAJOR 3 (probe_errview_test.go): a
// direct child deletes the line "all: a.o b.o\n" from makeFinal, so
// the child view has syntax errors and its tree is parsed in full.
// In both modes the changed ".o" token of "%.o" (split into "%" and
// ".o" in the child) must lie inside a returned range.
func TestLineageSoundErrorView(t *testing.T) {
	mk := grammars.MakeLanguage()
	deleted := strings.Replace(lsMakeFinal, "all: a.o b.o\n", "", 1)
	cases := []struct {
		name      string
		baseSrc   string
		topSrc    string
		wantToken bool // assert the ".o" of "%.o" lies in a range
	}{
		{"delete rule line", lsMakeFinal, deleted, true},
		{"delete rule line no final newline", lsWithoutFinalNewline(lsMakeFinal), lsWithoutFinalNewline(deleted), false},
		{"delete first line minimal", "a: b\nx: y\n\tcmd\n%.o: z\n", "x: y\n\tcmd\n%.o: z\n", false},
		{"empty base document", "", "%.o: z\n", false},
		{"no final newline minimal", "a: b\nx: y\n\tcmd\n%.o: z", "x: y\n\tcmd\n%.o: z", false},
	}
	type lsErrResult struct {
		name      string
		baseSrc   []byte
		topSrc    []byte
		wantToken bool
		perMode   [2]struct {
			baseTree *gotreesitter.Tree
			topTree  *gotreesitter.Tree
			ranges   []gotreesitter.Range
			since    []gotreesitter.Range
		}
	}
	var got []lsErrResult
	cleanup := lsRun(t, 60*time.Second, func() (func(), error) {
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		for _, c := range cases {
			res := lsErrResult{name: c.name, baseSrc: []byte(c.baseSrc), topSrc: []byte(c.topSrc), wantToken: c.wantToken}
			for mi, fresh := range []bool{false, true} {
				base := NewWithOptions(Options{FreshParse: fresh})
				flat = append(flat, base)
				if err := base.Put("f", Document{Language: mk, Source: res.baseSrc}); err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: put base: %w", c.name, fresh, err)
				}
				child, err := base.Fork()
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: fork: %w", c.name, fresh, err)
				}
				flat = append(flat, child)
				if err := child.Put("f", Document{Language: mk, Source: res.topSrc}); err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: put child: %w", c.name, fresh, err)
				}
				ranges, err := child.ChangedRanges("f")
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: ChangedRanges: %w", c.name, fresh, err)
				}
				since, err := child.ChangedRangesSince(base, "f")
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: ChangedRangesSince: %w", c.name, fresh, err)
				}
				bt, err := base.Tree("f")
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: base tree: %w", c.name, fresh, err)
				}
				ct, err := child.Tree("f")
				if err != nil {
					return closeAll, fmt.Errorf("%s fresh=%v: child tree: %w", c.name, fresh, err)
				}
				res.perMode[mi].baseTree = bt
				res.perMode[mi].topTree = ct
				res.perMode[mi].ranges = ranges
				res.perMode[mi].since = since
			}
			got = append(got, res)
		}
		return closeAll, nil
	})
	defer cleanup()
	for _, g := range got {
		hunks, _ := spanEditsChecked(g.baseSrc, g.topSrc)
		tokenStart, tokenEnd := -1, -1
		if g.wantToken {
			if i := bytes.Index(g.topSrc, []byte("%.o")); i >= 0 {
				tokenStart, tokenEnd = i+1, i+3 // the ".o" after "%"
			}
		}
		for mi, fresh := range []bool{false, true} {
			m := g.perMode[mi]
			// The structural checker applies where the ranges come
			// from structuralChangedRanges: FreshParse entries and
			// views parsed in full because of syntax errors. A
			// clean default-mode child is derived incrementally
			// from the base, so its ranges come from the C diff
			// route and are checked leaf by leaf instead (a reused
			// subtree shifted to a new child index by a deleted
			// sibling is not a change under that contract).
			if fresh || m.topTree.RootNode() == nil || m.topTree.RootNode().HasError() {
				sdAssertSound(t, m.ranges, m.baseTree, m.topTree, hunks, g.topSrc)
				sdAssertSound(t, m.since, m.baseTree, m.topTree, hunks, g.topSrc)
			} else {
				linAssertLeafSound(t, m.ranges, m.baseTree, m.topTree, g.baseSrc, g.topSrc)
				linAssertLeafSound(t, m.since, m.baseTree, m.topTree, g.baseSrc, g.topSrc)
				sdAssertHunksCovered(t, m.ranges, hunks)
				sdAssertHunksCovered(t, m.since, hunks)
			}
			if g.wantToken && tokenStart >= 0 {
				inside := false
				for _, r := range m.ranges {
					if int(r.StartByte) <= tokenStart && tokenEnd <= int(r.EndByte) {
						inside = true
					}
				}
				if !inside {
					t.Errorf("%s fresh=%v: changed token \".o\" [%d,%d) lies in no ChangedRanges range %v",
						g.name, fresh, tokenStart, tokenEnd, m.ranges)
				}
				inside = false
				for _, r := range m.since {
					if int(r.StartByte) <= tokenStart && tokenEnd <= int(r.EndByte) {
						inside = true
					}
				}
				if !inside {
					t.Errorf("%s fresh=%v: changed token \".o\" [%d,%d) lies in no ChangedRangesSince range %v",
						g.name, fresh, tokenStart, tokenEnd, m.since)
				}
			}
		}
	}
}

// TestLineageSoundClosedAncestor is MAJOR 1 (probe_api_test.go
// TestProbeSwarmClosedBase): an open worker must still be compared
// with its base after the base is closed. It also pins the error
// precedence of Tree (closed receiver first) for the lineage
// methods. The table of files includes an empty document and one
// without a final newline.
func TestLineageSoundClosedAncestor(t *testing.T) {
	type lsClosedResult struct {
		changed      []string
		ranges       map[string][]gotreesitter.Range
		baseTrees    map[string]*gotreesitter.Tree
		topTrees     map[string]*gotreesitter.Tree
		sources      map[string][]byte
		closedSince  error
		closedRanges error
		nilSince     error
		nilRanges    error
	}
	var got lsClosedResult
	cleanup := lsRun(t, 60*time.Second, func() (func(), error) {
		lang := grammars.GoLanguage()
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		fail := func(format string, args ...any) (func(), error) {
			return closeAll, fmt.Errorf(format, args...)
		}
		base := New()
		flat = append(flat, base)
		baseDocs := map[string]string{
			"a.go":     "package p\n\nvar a = 1\n",
			"b.go":     "package p\n\nvar b = 1\n",
			"empty.go": "",
			"nonl.go":  "package p\n\nvar n = 1\n",
		}
		for name, src := range baseDocs {
			if err := base.Put(name, Document{Language: lang, Source: []byte(src)}); err != nil {
				return fail("put base %s: %w", name, err)
			}
		}
		w1, err := base.Fork()
		if err != nil {
			return fail("fork w1: %w", err)
		}
		flat = append(flat, w1)
		w2, err := base.Fork()
		if err != nil {
			return fail("fork w2: %w", err)
		}
		flat = append(flat, w2)
		if err := w1.Put("a.go", Document{Language: lang, Source: []byte("package p\n\nvar a = 2\n")}); err != nil {
			return fail("w1 put: %w", err)
		}
		if err := w2.Put("b.go", Document{Language: lang, Source: []byte("package p\n\nvar b = 2\n")}); err != nil {
			return fail("w2 put b.go: %w", err)
		}
		if err := w2.Put("empty.go", Document{Language: lang, Source: []byte("package p\n")}); err != nil {
			return fail("w2 put empty.go: %w", err)
		}
		if err := w2.Put("nonl.go", Document{Language: lang, Source: []byte("package p\n\nvar n = 2")}); err != nil {
			return fail("w2 put nonl.go: %w", err)
		}
		// Base trees are read before closing the base; closing it
		// must not release them while w2 is open.
		got.baseTrees = map[string]*gotreesitter.Tree{}
		for _, name := range []string{"b.go", "empty.go", "nonl.go"} {
			bt, err := base.Tree(name)
			if err != nil {
				return fail("base tree %s: %w", name, err)
			}
			got.baseTrees[name] = bt
		}
		// Coordinator merges w1, flattens, and closes the old chain.
		merged, err := base.Fork()
		if err != nil {
			return fail("fork merged: %w", err)
		}
		flat = append(flat, merged)
		promoted, err := merged.Flatten()
		if err != nil {
			return fail("flatten merged: %w", err)
		}
		flat = append(flat, promoted)
		w1.Close()
		merged.Close()
		base.Close()

		got.ranges = map[string][]gotreesitter.Range{}
		got.topTrees = map[string]*gotreesitter.Tree{}
		got.sources = map[string][]byte{}
		for _, name := range []string{"b.go", "empty.go", "nonl.go"} {
			tt, err := w2.Tree(name)
			if err != nil {
				return fail("w2 tree after base close %s: %w", name, err)
			}
			got.topTrees[name] = tt
			src, ok := w2.Source(name)
			if !ok {
				return fail("w2 source after base close %s: not visible", name)
			}
			got.sources[name] = src
			ranges, err := w2.ChangedRangesSince(base, name)
			if err != nil {
				return fail("w2 ChangedRangesSince(closed base, %s): %w", name, err)
			}
			got.ranges[name] = ranges
		}
		changed, err := w2.ChangedSince(base)
		if err != nil {
			return fail("w2 ChangedSince(closed base): %w", err)
		}
		got.changed = changed

		// Error precedence: a closed receiver reports ErrClosed even
		// with a nil ancestor, as Tree does.
		w2.Close()
		_, got.closedSince = w2.ChangedSince(nil)
		_, got.closedRanges = w2.ChangedRangesSince(nil, "b.go")
		var nilLayer *Layer
		_, got.nilSince = nilLayer.ChangedSince(base)
		_, got.nilRanges = nilLayer.ChangedRangesSince(base, "b.go")
		return closeAll, nil
	})
	defer cleanup()
	contains := func(list []string, want string) bool {
		for _, s := range list {
			if s == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"b.go", "empty.go", "nonl.go"} {
		if !contains(got.changed, want) {
			t.Errorf("ChangedSince(closed base) = %v, want it to report %s", got.changed, want)
		}
	}
	if contains(got.changed, "a.go") {
		t.Errorf("ChangedSince(closed base) = %v, want a.go (changed only in w1) absent", got.changed)
	}
	baseSrcs := map[string][]byte{
		"b.go":     []byte("package p\n\nvar b = 1\n"),
		"empty.go": {},
		"nonl.go":  []byte("package p\n\nvar n = 1\n"),
	}
	for name, ranges := range got.ranges {
		hunks, _ := spanEditsChecked(baseSrcs[name], got.sources[name])
		sdAssertSound(t, ranges, got.baseTrees[name], got.topTrees[name], hunks, got.sources[name])
	}
	if !errors.Is(got.closedSince, ErrClosed) {
		t.Errorf("closed receiver ChangedSince(nil) error = %v, want ErrClosed", got.closedSince)
	}
	if !errors.Is(got.closedRanges, ErrClosed) {
		t.Errorf("closed receiver ChangedRangesSince(nil) error = %v, want ErrClosed", got.closedRanges)
	}
	if !errors.Is(got.nilSince, ErrClosed) {
		t.Errorf("nil receiver ChangedSince error = %v, want ErrClosed", got.nilSince)
	}
	if !errors.Is(got.nilRanges, ErrClosed) {
		t.Errorf("nil receiver ChangedRangesSince error = %v, want ErrClosed", got.nilRanges)
	}
}

type lsTokenSource struct{}

func (lsTokenSource) Next() gotreesitter.Token { return gotreesitter.Token{} }

// TestLineageSoundTokenSourceAgreement is MINOR 2: when either
// document has a TokenSource and the two are not the same stored
// entry, ChangedSince reports the name (agreeing with
// ChangedRangesSince, which returns the whole document then). The
// table includes an empty document and one without a final newline.
func TestLineageSoundTokenSourceAgreement(t *testing.T) {
	lang := grammars.JsonLanguage()
	factory := func(src []byte) (gotreesitter.TokenSource, error) { return lsTokenSource{}, nil }
	cases := []struct {
		name      string
		src       string
		baseTS    bool
		topTS     bool
		topPut    bool // false: the child keeps the base entry
		want      bool // ChangedSince reports the name
		wantWhole bool
	}{
		{"token source added same bytes", "{\"a\":1}\n", false, true, true, true, true},
		{"no token source same bytes", "{\"a\":1}\n", false, false, true, false, false},
		{"same stored entry with token source", "{\"a\":1}\n", true, false, false, false, false},
		{"token source both sides reput", "{\"a\":1}\n", true, true, true, true, true},
		{"empty document token source added", "", false, true, true, true, true},
		{"no final newline token source added", "{\"a\":1}", false, true, true, true, true},
	}
	type lsTSResult struct {
		name      string
		src       []byte
		changed   []string
		ranges    []gotreesitter.Range
		want      bool
		wantWhole bool
	}
	var got []lsTSResult
	cleanup := lsRun(t, 60*time.Second, func() (func(), error) {
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		for _, c := range cases {
			base := New()
			flat = append(flat, base)
			baseDoc := Document{Language: lang, Source: []byte(c.src)}
			if c.baseTS {
				baseDoc.TokenSource = factory
			}
			if err := base.Put("x.json", baseDoc); err != nil {
				return closeAll, fmt.Errorf("%s: put base: %w", c.name, err)
			}
			child, err := base.Fork()
			if err != nil {
				return closeAll, fmt.Errorf("%s: fork: %w", c.name, err)
			}
			flat = append(flat, child)
			if c.topPut {
				topDoc := Document{Language: lang, Source: []byte(c.src)}
				if c.topTS {
					topDoc.TokenSource = factory
				}
				if err := child.Put("x.json", topDoc); err != nil {
					return closeAll, fmt.Errorf("%s: put child: %w", c.name, err)
				}
			}
			changed, err := child.ChangedSince(base)
			if err != nil {
				return closeAll, fmt.Errorf("%s: ChangedSince: %w", c.name, err)
			}
			ranges, err := child.ChangedRangesSince(base, "x.json")
			if err != nil {
				return closeAll, fmt.Errorf("%s: ChangedRangesSince: %w", c.name, err)
			}
			got = append(got, lsTSResult{name: c.name, src: []byte(c.src), changed: changed, ranges: ranges, want: c.want, wantWhole: c.wantWhole})
		}
		return closeAll, nil
	})
	defer cleanup()
	for _, g := range got {
		reported := false
		for _, n := range g.changed {
			if n == "x.json" {
				reported = true
			}
		}
		if reported != g.want {
			t.Errorf("%s: ChangedSince reports x.json = %v (%v), want %v", g.name, reported, g.changed, g.want)
		}
		if g.wantWhole {
			if len(g.ranges) != 1 || g.ranges[0].StartByte != 0 || int(g.ranges[0].EndByte) != len(g.src) {
				t.Errorf("%s: ChangedRangesSince = %v, want the whole document [0,%d)", g.name, g.ranges, len(g.src))
			}
		}
	}
}

// TestLineageSoundFreshParseCost is MINOR 1
// (probe_freshcost_test.go): with FreshParse, reading one changed
// file through Tree costs one fresh parse; the unread base is parsed
// only later, if ChangedRanges needs it. The table includes an
// empty document and one without a final newline.
func TestLineageSoundFreshParseCost(t *testing.T) {
	lang := grammars.GoLanguage()
	cases := []struct {
		name    string
		baseSrc string
		topSrc  string
	}{
		{"changed file", "package p\n\nvar a = 1\n", "package p\n\nvar a = 2\n"},
		{"empty top document", "package p\n\nvar a = 1\n", ""},
		{"empty base document", "", "package p\n"},
		{"no final newline", "package p\n\nvar a = 1\n", "package p\n\nvar a = 2"},
	}
	type lsCostResult struct {
		name       string
		afterTree  Stats
		afterRange Stats
	}
	var got []lsCostResult
	cleanup := lsRun(t, 60*time.Second, func() (func(), error) {
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		for _, c := range cases {
			base := NewWithOptions(Options{FreshParse: true})
			flat = append(flat, base)
			if err := base.Put("a.go", Document{Language: lang, Source: []byte(c.baseSrc)}); err != nil {
				return closeAll, fmt.Errorf("%s: put base: %w", c.name, err)
			}
			worker, err := base.Fork()
			if err != nil {
				return closeAll, fmt.Errorf("%s: fork: %w", c.name, err)
			}
			flat = append(flat, worker)
			if err := worker.Put("a.go", Document{Language: lang, Source: []byte(c.topSrc)}); err != nil {
				return closeAll, fmt.Errorf("%s: put worker: %w", c.name, err)
			}
			if _, err := worker.Tree("a.go"); err != nil {
				return closeAll, fmt.Errorf("%s: tree: %w", c.name, err)
			}
			res := lsCostResult{name: c.name, afterTree: worker.Stats()}
			if _, err := worker.ChangedRanges("a.go"); err != nil {
				return closeAll, fmt.Errorf("%s: ChangedRanges: %w", c.name, err)
			}
			res.afterRange = worker.Stats()
			got = append(got, res)
		}
		return closeAll, nil
	})
	defer cleanup()
	for _, g := range got {
		if g.afterTree.Fresh != 1 || g.afterTree.Incremental != 0 || g.afterTree.Shared != 0 {
			t.Errorf("%s: after Tree on changed file Stats = %+v, want Fresh=1 Incremental=0 Shared=0 (base must not be parsed yet)",
				g.name, g.afterTree)
		}
		if g.afterRange.Fresh != 2 {
			t.Errorf("%s: after ChangedRanges Stats = %+v, want Fresh=2 (base parsed then, only if needed)",
				g.name, g.afterRange)
		}
	}
}

// TestLineageSoundPromotionKeepsLanguage is MAJOR 2: a JSON
// document changed in a worker is promoted with Document+Put (the
// documented recipe) into a coordinator layer that also holds Go
// files, and must still parse as JSON. Document reports false when
// the name is absent, deleted, or the layer is closed or nil. The
// table includes an empty document and one without a final newline.
func TestLineageSoundPromotionKeepsLanguage(t *testing.T) {
	jsonLang := grammars.JsonLanguage()
	goLang := grammars.GoLanguage()
	cases := []struct {
		name      string
		baseSrc   string
		workerSrc string
	}{
		{"json changed", "{\"a\":1}\n", "{\"a\":2}\n"},
		{"json no final newline", "{\"a\":1}\n", "{\"a\":2}"},
		{"json empty document", "{}\n", ""},
		{"json array no final newline", "[1,2]\n", "[1,2,3]"},
	}
	type lsPromoResult struct {
		name        string
		docFound    bool
		docLangOK   bool
		docSrcOK    bool
		missingOK   bool // Document("missing.json") is false
		deletedOK   bool // Document after worker Delete is false
		closedOK    bool // Document on a closed layer is false
		nilOK       bool // Document on a nil layer is false
		treeClean   bool
		treeSExpr   string
		freshSExpr  string
		goTreeClean bool
	}
	var got []lsPromoResult
	cleanup := lsRun(t, 60*time.Second, func() (func(), error) {
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		for _, c := range cases {
			res := lsPromoResult{name: c.name}
			base := New()
			flat = append(flat, base)
			if err := base.Put("main.go", Document{Language: goLang, Source: []byte("package p\n\nvar a = 1\n")}); err != nil {
				return closeAll, fmt.Errorf("%s: put base go: %w", c.name, err)
			}
			if err := base.Put("cfg.json", Document{Language: jsonLang, Source: []byte(c.baseSrc)}); err != nil {
				return closeAll, fmt.Errorf("%s: put base json: %w", c.name, err)
			}
			worker, err := base.Fork()
			if err != nil {
				return closeAll, fmt.Errorf("%s: fork worker: %w", c.name, err)
			}
			flat = append(flat, worker)
			if err := worker.Put("cfg.json", Document{Language: jsonLang, Source: []byte(c.workerSrc)}); err != nil {
				return closeAll, fmt.Errorf("%s: put worker json: %w", c.name, err)
			}
			if err := worker.Put("gone.json", Document{Language: jsonLang, Source: []byte("{}\n")}); err != nil {
				return closeAll, fmt.Errorf("%s: put gone: %w", c.name, err)
			}
			if err := worker.Delete("gone.json"); err != nil {
				return closeAll, fmt.Errorf("%s: delete gone: %w", c.name, err)
			}
			doc, ok := worker.Document("cfg.json")
			res.docFound = ok
			res.docLangOK = doc.Language == jsonLang
			res.docSrcOK = bytes.Equal(doc.Source, []byte(c.workerSrc))
			_, res.missingOK = worker.Document("missing.json")
			res.missingOK = !res.missingOK
			_, deletedFound := worker.Document("gone.json")
			res.deletedOK = !deletedFound

			merged, err := base.Fork()
			if err != nil {
				return closeAll, fmt.Errorf("%s: fork merged: %w", c.name, err)
			}
			flat = append(flat, merged)
			if err := merged.Put("main.go", Document{Language: goLang, Source: []byte("package p\n\nvar a = 2\n")}); err != nil {
				return closeAll, fmt.Errorf("%s: put merged go: %w", c.name, err)
			}
			if ok {
				if err := merged.Put("cfg.json", doc); err != nil {
					return closeAll, fmt.Errorf("%s: put merged promoted: %w", c.name, err)
				}
			}
			worker.Close()
			_, closedFound := worker.Document("cfg.json")
			res.closedOK = !closedFound
			var nilLayer *Layer
			_, nilFound := nilLayer.Document("cfg.json")
			res.nilOK = !nilFound

			tree, err := merged.Tree("cfg.json")
			if err != nil {
				return closeAll, fmt.Errorf("%s: merged tree: %w", c.name, err)
			}
			root := tree.RootNode()
			if root == nil {
				return closeAll, fmt.Errorf("%s: merged tree has no root", c.name)
			}
			res.treeClean = !root.HasError()
			res.treeSExpr = root.SExpr(jsonLang)
			parser := gotreesitter.NewParser(jsonLang)
			fresh, err := parser.Parse([]byte(c.workerSrc))
			if err != nil {
				return closeAll, fmt.Errorf("%s: fresh json parse: %w", c.name, err)
			}
			if fresh == nil || fresh.RootNode() == nil {
				return closeAll, fmt.Errorf("%s: fresh json parse returned no root", c.name)
			}
			res.freshSExpr = fresh.RootNode().SExpr(jsonLang)
			fresh.Release()
			goTree, err := merged.Tree("main.go")
			if err != nil {
				return closeAll, fmt.Errorf("%s: merged go tree: %w", c.name, err)
			}
			res.goTreeClean = !goTree.RootNode().HasError()
			got = append(got, res)
		}
		return closeAll, nil
	})
	defer cleanup()
	for _, g := range got {
		if !g.docFound {
			t.Errorf("%s: worker.Document(cfg.json) not found", g.name)
		}
		if !g.docLangOK {
			t.Errorf("%s: promoted Document.Language is not the JSON language", g.name)
		}
		if !g.docSrcOK {
			t.Errorf("%s: promoted Document.Source does not equal the worker source", g.name)
		}
		if !g.missingOK {
			t.Errorf("%s: Document(missing.json) reported found", g.name)
		}
		if !g.deletedOK {
			t.Errorf("%s: Document(gone.json) after Delete reported found", g.name)
		}
		if !g.closedOK {
			t.Errorf("%s: Document on a closed layer reported found", g.name)
		}
		if !g.nilOK {
			t.Errorf("%s: Document on a nil layer reported found", g.name)
		}
		if !g.treeClean {
			t.Errorf("%s: promoted cfg.json tree has a syntax error (parsed as the wrong language?) sexpr=%s", g.name, g.treeSExpr)
		}
		if g.treeSExpr != g.freshSExpr {
			t.Errorf("%s: promoted tree differs from a fresh JSON parse: %q vs %q", g.name, g.treeSExpr, g.freshSExpr)
		}
		if !g.goTreeClean {
			t.Errorf("%s: merged main.go tree has a syntax error", g.name)
		}
	}
}

// TestLineageSoundGeneratedChains runs at least 200 generated
// three-layer chains in the default mode across Go, JSON, Python and
// JavaScript and asserts ChangedRangesSince(base) passes the
// independent node checker for every chain. The seeded generator
// also forces the JavaScript witness revert chain, an empty base
// and a top document without a final newline.
func TestLineageSoundGeneratedChains(t *testing.T) {
	langs := []struct {
		name  string
		lang  *gotreesitter.Language
		corps []string
	}{
		{"go", grammars.GoLanguage(), []string{
			"package p\n\nvar a = 1\n",
			"package p\n\nvar a = 2\n",
			"package p\n\nfunc f() int { return 1 }\n",
			"",
			"package p\n\nvar a = 1",
			"package p\n\nvar a = 1\n\nvar b = 2\n",
		}},
		{"json", grammars.JsonLanguage(), []string{
			"{\"a\":1}\n",
			"{\"a\":2}\n",
			"[1,2,3]\n",
			"",
			"{\"a\":1}",
			"{\"b\":{\"c\":true}}\n",
		}},
		{"python", grammars.PythonLanguage(), []string{
			"x = 1\n",
			"x = 2\n",
			"def f():\n    return 1\n",
			"",
			"x = 1",
			"x = 1\n\ny = 2\n",
		}},
		{"javascript", grammars.JavascriptLanguage(), []string{
			"let a = 1;\n",
			"let a = 2;\n",
			"function f() { return 1; }\n",
			"",
			"let a = 1;",
			"let a = 1;\n\nlet b = 2;\n",
			fpJSRoot,
			fpJSChild,
			fpJSGrand,
		}},
	}
	const chains = 200
	type lsGenResult struct {
		index    int
		langName string
		baseTree *gotreesitter.Tree
		topTree  *gotreesitter.Tree
		ranges   []gotreesitter.Range
		oldSrc   []byte
		newSrc   []byte
	}
	var got []lsGenResult
	cleanup := lsRun(t, 120*time.Second, func() (func(), error) {
		rng := rand.New(rand.NewSource(20240517))
		var flat []*Layer
		closeAll := func() { lsCloseAll(flat) }
		for i := 0; i < chains; i++ {
			entry := langs[i%len(langs)]
			pick := func() int { return rng.Intn(len(entry.corps)) }
			a, b, c := pick(), pick(), pick()
			// Deterministic edge cases: empty base, a top without
			// a final newline, and the JavaScript witness revert
			// (grand -> root -> grand over equal bytes).
			switch i {
			case 0:
				a = 3 // empty base document (go corpus index 3)
			case 1:
				c = 4 // top document without a final newline
			case 3:
				// First JavaScript chain: grand -> root -> grand.
				a, b, c = 8, 6, 8
			case 7:
				// Second JavaScript chain: root -> child -> grand.
				a, b, c = 6, 7, 8
			}
			srcs := [3]string{entry.corps[a], entry.corps[b], entry.corps[c]}
			layers, err := lsChain(Options{}, entry.lang, srcs[0], []lsStep{{src: srcs[1]}, {src: srcs[2]}})
			if err != nil {
				flat = append(flat, layers...)
				return closeAll, fmt.Errorf("chain %d (%s): %w", i, entry.name, err)
			}
			flat = append(flat, layers...)
			base, top := layers[0], layers[2]
			bt, err := base.Tree("f")
			if err != nil {
				return closeAll, fmt.Errorf("chain %d (%s): base tree: %w", i, entry.name, err)
			}
			tt, err := top.Tree("f")
			if err != nil {
				return closeAll, fmt.Errorf("chain %d (%s): top tree: %w", i, entry.name, err)
			}
			ranges, err := top.ChangedRangesSince(base, "f")
			if err != nil {
				return closeAll, fmt.Errorf("chain %d (%s): ChangedRangesSince: %w", i, entry.name, err)
			}
			got = append(got, lsGenResult{
				index: i, langName: entry.name, baseTree: bt, topTree: tt,
				ranges: ranges, oldSrc: []byte(srcs[0]), newSrc: []byte(srcs[2]),
			})
		}
		return closeAll, nil
	})
	defer cleanup()
	if len(got) != chains {
		t.Fatalf("generated %d chains, want %d", len(got), chains)
	}
	counts := map[string]int{}
	sawEmpty, sawNoFinalNewline := false, false
	for _, g := range got {
		counts[g.langName]++
		for _, src := range [][]byte{g.oldSrc, g.newSrc} {
			if len(src) == 0 {
				sawEmpty = true
			}
			if len(src) > 0 && src[len(src)-1] != '\n' {
				sawNoFinalNewline = true
			}
		}
		hunks, _ := spanEditsChecked(g.oldSrc, g.newSrc)
		// sdAssertSound fails the test on the first unsound chain.
		sdAssertSound(t, g.ranges, g.baseTree, g.topTree, hunks, g.newSrc)
	}
	for _, entry := range langs {
		if counts[entry.name] == 0 {
			t.Errorf("no generated chains for %s", entry.name)
		}
	}
	if !sawEmpty {
		t.Errorf("generated chains never used an empty document")
	}
	if !sawNoFinalNewline {
		t.Errorf("generated chains never used a document without a final newline")
	}
}
