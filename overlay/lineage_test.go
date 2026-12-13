package overlay

// Tests for OV-3A lineage: Parent, ChangedSince, ChangedRangesSince
// and Flatten. The generated-edit tables reuse crsMutateOneLine from
// changed_ranges_sound_test.go (deterministic single-line mutations
// of the Go and JSON sources below). The existing soundness helpers
// there cannot be called with two trees plus an arbitrary ancestor:
// crsRanges builds its own two-layer stack and checks hunks against
// ChangedRanges, and crsAssertHunksCovered knows only hunks and
// ranges. linAssertLeafSound below is the two-tree leaf checker for
// ChangedRangesSince, built on fullWalkLeaves.

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

const linGoSource = "package p\n\n// greeting\nfunc hello(name string) string {\n\tif name == \"\" {\n\t\treturn \"hello\"\n\t}\n\treturn \"hello \" + name\n}\n\nvar answer = 42\n"

const linJSONSource = "{\n  \"name\": \"world\",\n  \"count\": 42,\n  \"items\": [\n    1,\n    2,\n    3\n  ],\n  \"nested\": {\n    \"flag\": true,\n    \"text\": \"hello\"\n  }\n}\n"

func linCheckDeadline(t *testing.T, deadline time.Time, what string) {
	t.Helper()
	if time.Now().After(deadline) {
		t.Fatalf("%s: deadline exceeded before %s", t.Name(), what)
	}
}

// linAllGoroutineStacks returns a snapshot of every goroutine's
// stack, growing the buffer until it fits.
func linAllGoroutineStacks() []byte {
	for size := 1 << 20; ; size *= 2 {
		buf := make([]byte, size)
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return buf[:n]
		}
		if size >= 64<<20 {
			return buf[:n]
		}
	}
}

// linRunWithDeadline runs body in a goroutine and fails the test if
// body has not returned within timeout. linCheckDeadline only fires
// between steps, so a hang inside a single call (Tree, Flatten,
// ChangedRangesSince, ...) would otherwise never be caught; here the
// timeout itself reports, with all goroutine stacks
// (runtime.Stack(buf, true)) so the stuck call is visible. A panic
// in body is recovered and reported the same way rather than
// crashing the test binary without stacks. On timeout the test is
// failed from this goroutine with the stacks above; the body
// goroutine may still be stuck, which is exactly the hang being
// reported.
func linRunWithDeadline(t *testing.T, timeout time.Duration, body func(t *testing.T)) {
	t.Helper()
	done := make(chan struct{})
	var panicValue any
	var panicStack []byte
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				panicValue = r
				panicStack = linAllGoroutineStacks()
			}
		}()
		body(t)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		if panicValue != nil {
			t.Fatalf("%s: test body panicked: %v\n%s", t.Name(), panicValue, panicStack)
		}
	case <-timer.C:
		t.Fatalf("%s: test body did not return within %s (possible hang inside a call); goroutine stacks:\n%s", t.Name(), timeout, linAllGoroutineStacks())
	}
}

func linMustPut(t *testing.T, l *Layer, name string, doc Document) {
	t.Helper()
	if err := l.Put(name, doc); err != nil {
		t.Fatalf("Put %q: %v", name, err)
	}
}

func linMustFork(t *testing.T, l *Layer) *Layer {
	t.Helper()
	child, err := l.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	return child
}

func linTreeSExpr(t *testing.T, lang *gotreesitter.Language, tree *gotreesitter.Tree) string {
	t.Helper()
	if tree == nil || tree.RootNode() == nil {
		t.Fatalf("tree or root is nil")
	}
	return tree.RootNode().SExpr(lang)
}

func linRangesEqual(a, b []gotreesitter.Range) bool {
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

func linAssertRangesEqual(t *testing.T, what string, got, want []gotreesitter.Range) {
	t.Helper()
	if !linRangesEqual(got, want) {
		t.Fatalf("%s:\n got %v\nwant %v", what, got, want)
	}
}

func linAssertChanged(t *testing.T, what string, got []string, want []string) {
	t.Helper()
	sorted := append([]string(nil), want...)
	sort.Strings(sorted)
	if !reflect.DeepEqual(got, sorted) {
		t.Fatalf("%s: got %v, want %v", what, got, sorted)
	}
}

// linAssertLeafSound checks that every leaf of topTree whose kind or
// bytes differ from the leaf at the mapped position in baseTree lies
// inside a returned range. Leaves touching a hunk contain changed
// bytes, so each must be covered; leaves wholly outside every hunk
// are compared with the base leaf at the span mapped back through
// the hunks, and only a mismatch (different span, symbol or text)
// requires coverage.
func linAssertLeafSound(t *testing.T, ranges []gotreesitter.Range, baseTree, topTree *gotreesitter.Tree, baseSource, topSource []byte) {
	t.Helper()
	hunks, gaveUp := spanEditsChecked(baseSource, topSource)
	if gaveUp {
		if len(ranges) != 1 || ranges[0] != wholeDocumentRange(topSource) {
			t.Fatalf("line diff gave up but ranges are %v, want the whole document", ranges)
		}
		return
	}
	if len(hunks) == 0 {
		if len(ranges) != 0 {
			t.Fatalf("equal sources but ranges %v", ranges)
		}
		return
	}
	oldLeaves := fullWalkLeaves(baseTree, 0, len(baseSource))
	newLeaves := fullWalkLeaves(topTree, 0, len(topSource))
	covers := func(leaf leafInfo) bool {
		for _, r := range ranges {
			if leaf.startByte == leaf.endByte {
				if r.StartByte <= leaf.startByte && leaf.startByte <= r.EndByte {
					return true
				}
			} else if r.StartByte <= leaf.startByte && leaf.endByte <= r.EndByte {
				return true
			}
		}
		return false
	}
	for _, nl := range newLeaves {
		touches := false
		for _, h := range hunks {
			if nl.startByte == nl.endByte {
				if p := int(nl.startByte); h.newStart <= p && p <= h.newEnd {
					touches = true
					break
				}
			} else if int(nl.startByte) < h.newEnd && h.newStart < int(nl.endByte) {
				touches = true
				break
			}
		}
		if touches {
			if !covers(nl) {
				t.Fatalf("leaf %+v text %q touches hunks %+v but lies in no range %v", nl, leafBytes(topSource, nl), hunks, ranges)
			}
			continue
		}
		// Exact mapping for a leaf outside every hunk: a hunk ending
		// at the leaf's start is before it, a hunk ending at its end
		// is after it. (newToOldStart/End are deliberately wider at
		// hunk boundaries, which is sound for widening ranges but
		// too coarse to identify a leaf here.)
		mappedStart := int(nl.startByte)
		for _, h := range hunks {
			if h.newEnd <= int(nl.startByte) {
				mappedStart += (h.oldEnd - h.start) - (h.newEnd - h.newStart)
			}
		}
		mappedEnd := int(nl.endByte)
		for _, h := range hunks {
			if h.newEnd < int(nl.endByte) {
				mappedEnd += (h.oldEnd - h.start) - (h.newEnd - h.newStart)
			}
		}
		oldStart := mappedStart
		oldEnd := mappedEnd
		equal := false
		for _, ol := range oldLeaves {
			if int(ol.startByte) == oldStart && int(ol.endByte) == oldEnd &&
				ol.symbol == nl.symbol && bytes.Equal(leafBytes(baseSource, ol), leafBytes(topSource, nl)) {
				equal = true
				break
			}
		}
		if !equal && !covers(nl) {
			t.Fatalf("changed leaf %+v text %q (mapped old [%d,%d]) lies in no range %v (hunks %+v)", nl, leafBytes(topSource, nl), oldStart, oldEnd, ranges, hunks)
		}
	}
}

func TestLineageParent(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linParentBody)
}

func linParentBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	goLang := grammars.GoLanguage()
	jsonLang := grammars.JsonLanguage()
	if goLang == nil || jsonLang == nil {
		t.Fatalf("go/json grammar is not available")
	}

	var nilLayer *Layer
	if nilLayer.Parent() != nil {
		t.Fatalf("nil receiver Parent() = %v, want nil", nilLayer.Parent())
	}

	root := New()
	defer root.Close()
	if root.Parent() != nil {
		t.Fatalf("root Parent() = %v, want nil", root.Parent())
	}
	optRoot := NewWithOptions(Options{FreshParse: true})
	defer optRoot.Close()
	if optRoot.Parent() != nil {
		t.Fatalf("NewWithOptions root Parent() = %v, want nil", optRoot.Parent())
	}

	// Table documents: an empty document and one with no final
	// newline ride along every fork below.
	linMustPut(t, root, "empty.json", Document{Language: jsonLang, Source: []byte{}})
	linMustPut(t, root, "nonewline.go", Document{Language: goLang, Source: []byte("package p\n\nvar x = 1")})
	linMustPut(t, root, "doc.go", Document{Language: goLang, Source: []byte(linGoSource)})

	linCheckDeadline(t, deadline, "fork")
	child := linMustFork(t, root)
	if child.Parent() != root {
		t.Fatalf("child Parent() = %p, want %p (root)", child.Parent(), root)
	}
	grand := linMustFork(t, child)
	if grand.Parent() != child {
		t.Fatalf("grandchild Parent() = %p, want %p (child)", grand.Parent(), child)
	}
	if src, ok := grand.Source("empty.json"); !ok || len(src) != 0 {
		t.Fatalf("grandchild Source(empty.json) = %q, %v; want empty, true", src, ok)
	}
	if src, ok := grand.Source("nonewline.go"); !ok || string(src) != "package p\n\nvar x = 1" {
		t.Fatalf("grandchild Source(nonewline.go) = %q, %v", src, ok)
	}

	linCheckDeadline(t, deadline, "flatten parent")
	flat, err := grand.Flatten()
	if err != nil {
		t.Fatalf("grand.Flatten: %v", err)
	}
	if flat.Parent() != nil {
		t.Fatalf("Flatten result Parent() = %v, want nil", flat.Parent())
	}
	flat.Close()

	// Parent works on closed layers.
	grand.Close()
	if grand.Parent() != child {
		t.Fatalf("closed grandchild Parent() = %p, want %p (child)", grand.Parent(), child)
	}
	child.Close()
	if child.Parent() != root {
		t.Fatalf("closed child Parent() = %p, want %p (root)", child.Parent(), root)
	}
	root.Close()
	if root.Parent() != nil {
		t.Fatalf("closed root Parent() = %v, want nil", root.Parent())
	}
}

func TestLineageChangedSince(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linChangedSinceBody)
}

func linChangedSinceBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	goLang := grammars.GoLanguage()
	jsonLang := grammars.JsonLanguage()
	if goLang == nil || jsonLang == nil {
		t.Fatalf("go/json grammar is not available")
	}
	goDoc := func(src string) Document { return Document{Language: goLang, Source: []byte(src)} }
	jsonDoc := func(src string) Document { return Document{Language: jsonLang, Source: []byte(src)} }

	base := New()
	defer base.Close()
	linMustPut(t, base, "keep.json", jsonDoc("{\"keep\":1}\n"))
	linMustPut(t, base, "reverted.go", goDoc("package p\n\nvar x = 1\n"))
	linMustPut(t, base, "delPutSame.go", goDoc("package p\n\nvar y = 1\n"))
	linMustPut(t, base, "langdiff.json", jsonDoc("{\"same\":1}\n"))
	linMustPut(t, base, "deletedByTop.json", jsonDoc("{\"gone\":1}\n"))
	linMustPut(t, base, "modified.go", goDoc("package p\n\nvar m = 1\n"))
	linMustPut(t, base, "midOnly.go", goDoc("package p\n\nvar o = 1\n"))
	linMustPut(t, base, "empty.json", jsonDoc(""))
	linMustPut(t, base, "nonewline.go", goDoc("package p\n\nvar n = 1"))
	linMustPut(t, base, "nonewlineSame.go", goDoc("package p\n\nvar k = 1"))

	mid := linMustFork(t, base)
	defer mid.Close()
	linMustPut(t, mid, "reverted.go", goDoc("package p\n\nvar x = 2\n"))
	if err := mid.Delete("delPutSame.go"); err != nil {
		t.Fatalf("mid Delete delPutSame.go: %v", err)
	}
	linMustPut(t, mid, "midNewTopDeleted.json", jsonDoc("{\"mid\":1}\n"))
	linMustPut(t, mid, "midOnly.go", goDoc("package p\n\nvar o = 2\n"))
	linMustPut(t, mid, "modified.go", goDoc("package p\n\nvar m = 2\n"))

	top := linMustFork(t, mid)
	defer top.Close()
	// Changed back to the ancestor's bytes: not reported vs base.
	linMustPut(t, top, "reverted.go", goDoc("package p\n\nvar x = 1\n"))
	// Deleted in mid, put back with the base bytes: not reported vs base.
	linMustPut(t, top, "delPutSame.go", goDoc("package p\n\nvar y = 1\n"))
	// Same bytes, different language: reported.
	linMustPut(t, top, "langdiff.json", Document{Language: goLang, Source: []byte("{\"same\":1}\n")})
	// New in mid, deleted in top: not reported vs base (absent in both).
	if err := top.Delete("midNewTopDeleted.json"); err != nil {
		t.Fatalf("top Delete midNewTopDeleted.json: %v", err)
	}
	if err := top.Delete("deletedByTop.json"); err != nil {
		t.Fatalf("top Delete deletedByTop.json: %v", err)
	}
	linMustPut(t, top, "modified.go", goDoc("package p\n\nvar m = 3\n"))
	linMustPut(t, top, "newTop.json", jsonDoc("{\"new\":1}\n"))
	linMustPut(t, top, "empty.json", jsonDoc("{\"empty\":true}\n"))
	linMustPut(t, top, "nonewline.go", goDoc("package p\n\nvar n = 2"))

	linCheckDeadline(t, deadline, "ChangedSince(base)")
	before := top.Stats()
	got, err := top.ChangedSince(base)
	if err != nil {
		t.Fatalf("top.ChangedSince(base): %v", err)
	}
	linAssertChanged(t, "ChangedSince(base)", got, []string{
		"deletedByTop.json",
		"empty.json",
		"langdiff.json",
		"midOnly.go",
		"modified.go",
		"newTop.json",
		"nonewline.go",
	})
	if after := top.Stats(); after != before {
		t.Fatalf("ChangedSince parsed something: stats before %v, after %v", before, after)
	}

	linCheckDeadline(t, deadline, "ChangedSince(mid)")
	gotMid, err := top.ChangedSince(mid)
	if err != nil {
		t.Fatalf("top.ChangedSince(mid): %v", err)
	}
	linAssertChanged(t, "ChangedSince(mid)", gotMid, []string{
		"delPutSame.go",
		"deletedByTop.json",
		"empty.json",
		"langdiff.json",
		"midNewTopDeleted.json",
		"modified.go",
		"newTop.json",
		"nonewline.go",
		"reverted.go",
	})

	self, err := top.ChangedSince(top)
	if err != nil || self != nil {
		t.Fatalf("top.ChangedSince(top) = %v, %v; want nil, nil", self, err)
	}

	linCheckDeadline(t, deadline, "ChangedSince errors")
	sibling := linMustFork(t, mid)
	defer sibling.Close()
	if _, err := top.ChangedSince(sibling); !errors.Is(err, ErrNotAncestor) {
		t.Fatalf("ChangedSince(sibling) err = %v, want ErrNotAncestor", err)
	}
	childOfTop := linMustFork(t, top)
	defer childOfTop.Close()
	if _, err := top.ChangedSince(childOfTop); !errors.Is(err, ErrNotAncestor) {
		t.Fatalf("ChangedSince(child) err = %v, want ErrNotAncestor", err)
	}
	if _, err := top.ChangedSince(nil); !errors.Is(err, ErrNotAncestor) {
		t.Fatalf("ChangedSince(nil) err = %v, want ErrNotAncestor", err)
	}

	closedBase := New()
	linMustPut(t, closedBase, "empty.json", jsonDoc(""))
	linMustPut(t, closedBase, "nonewline.go", goDoc("package p\n\nvar x = 1"))
	closedChild := linMustFork(t, closedBase)
	closedChild.Close()
	if _, err := closedChild.ChangedSince(closedBase); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed.ChangedSince(base) err = %v, want ErrClosed", err)
	}
	closedBase.Close()

	ancestorBase := New()
	defer ancestorBase.Close()
	linMustPut(t, ancestorBase, "empty.json", jsonDoc(""))
	linMustPut(t, ancestorBase, "nonewline.go", goDoc("package p\n\nvar x = 1"))
	ancestorChild := linMustFork(t, ancestorBase)
	defer ancestorChild.Close()
	ancestorBase.Close()
	changedClosedAncestor, err := ancestorChild.ChangedSince(ancestorBase)
	if err != nil {
		t.Fatalf("child.ChangedSince(closedBase) err = %v, want nil", err)
	}
	linAssertChanged(t, "child.ChangedSince(closedBase)", changedClosedAncestor, nil)
}

func TestLineageChangedRangesSinceParent(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linChangedRangesSinceParentBody)
}

func linChangedRangesSinceParentBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	cases := []struct {
		name string
		lang *gotreesitter.Language
		src  string
		seed int64
	}{
		{"go", grammars.GoLanguage(), linGoSource, 731001},
		{"json", grammars.JsonLanguage(), linJSONSource, 731002},
	}
	total := 0
	for _, c := range cases {
		if c.lang == nil {
			t.Fatalf("%s grammar is not available", c.name)
		}
		rng := rand.New(rand.NewSource(c.seed))
		oldSource := []byte(c.src)
		completed := 0
		for iter := 0; completed < 25 && iter < 1000; iter++ {
			linCheckDeadline(t, deadline, c.name+" generated edits")
			newSource := crsMutateOneLine(rng, c.src)
			if bytes.Equal(oldSource, newSource) {
				continue
			}
			base := New()
			linMustPut(t, base, "f", Document{Language: c.lang, Source: oldSource})
			child := linMustFork(t, base)
			linMustPut(t, child, "f", Document{Language: c.lang, Source: newSource})
			// ChangedRanges first: it caches and clears the
			// entry's incremental state, and ChangedRangesSince
			// must still recompute the same ranges from the two
			// trees and sources.
			want, err := child.ChangedRanges("f")
			if err != nil {
				t.Fatalf("%s: ChangedRanges: %v", c.name, err)
			}
			got, err := child.ChangedRangesSince(base, "f")
			if err != nil {
				t.Fatalf("%s: ChangedRangesSince(base): %v", c.name, err)
			}
			linAssertRangesEqual(t, fmt.Sprintf("%s edit %d (%q -> %q)", c.name, completed, oldSource, newSource), got, want)
			crsAssertRangesWellFormed(t, got, newSource)
			child.Close()
			base.Close()
			completed++
			total++
		}
		if completed < 25 {
			t.Fatalf("%s: only %d generated edits completed", c.name, completed)
		}
	}
	if total < 40 {
		t.Fatalf("only %d generated single edits ran, want at least 40", total)
	}
	t.Logf("parent-equality held on %d generated single edits", total)

	// Special cases in the same table: empty documents both ways
	// and documents with no final newline.
	specials := []struct {
		name      string
		lang      *gotreesitter.Language
		oldSource string
		newSource string
	}{
		{"go no final newline", grammars.GoLanguage(), "package p\n\nvar answer = 42", "package p\n\nvar answer = 43"},
		{"json no final newline", grammars.JsonLanguage(), "{\"name\":\"world\",\"count\":42}", "{\"name\":\"world\",\"count\":43}"},
		{"json empty to object", grammars.JsonLanguage(), "", "{}\n"},
		{"json object to empty", grammars.JsonLanguage(), "{}\n", ""},
		{"go empty to package", grammars.GoLanguage(), "", "package p\n"},
		{"go package to empty", grammars.GoLanguage(), "package p\n", ""},
	}
	for _, c := range specials {
		linCheckDeadline(t, deadline, c.name)
		if c.lang == nil {
			t.Fatalf("%s grammar is not available", c.name)
		}
		base := New()
		linMustPut(t, base, "f", Document{Language: c.lang, Source: []byte(c.oldSource)})
		child := linMustFork(t, base)
		linMustPut(t, child, "f", Document{Language: c.lang, Source: []byte(c.newSource)})
		want, err := child.ChangedRanges("f")
		if err != nil {
			t.Fatalf("%s: ChangedRanges: %v", c.name, err)
		}
		got, err := child.ChangedRangesSince(base, "f")
		if err != nil {
			t.Fatalf("%s: ChangedRangesSince(base): %v", c.name, err)
		}
		linAssertRangesEqual(t, c.name, got, want)
		crsAssertRangesWellFormed(t, got, []byte(c.newSource))
		child.Close()
		base.Close()
	}
}

func TestLineageChangedRangesSinceFreshTwoStep(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linChangedRangesSinceFreshTwoStepBody)
}

func linChangedRangesSinceFreshTwoStepBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	cases := []struct {
		name string
		lang *gotreesitter.Language
		src  string
		seed int64
	}{
		{"go", grammars.GoLanguage(), linGoSource, 811001},
		{"json", grammars.JsonLanguage(), linJSONSource, 811002},
	}
	total := 0
	for _, c := range cases {
		if c.lang == nil {
			t.Fatalf("%s grammar is not available", c.name)
		}
		rng := rand.New(rand.NewSource(c.seed))
		src0 := []byte(c.src)
		completed := 0
		for iter := 0; completed < 20 && iter < 1000; iter++ {
			linCheckDeadline(t, deadline, c.name+" two-step fresh edits")
			src1 := crsMutateOneLine(rng, c.src)
			if bytes.Equal(src0, src1) {
				continue
			}
			src2 := crsMutateOneLine(rng, string(src1))
			if bytes.Equal(src1, src2) || bytes.Equal(src0, src2) {
				continue
			}
			base := NewWithOptions(Options{FreshParse: true})
			linMustPut(t, base, "f", Document{Language: c.lang, Source: src0})
			mid := linMustFork(t, base)
			linMustPut(t, mid, "f", Document{Language: c.lang, Source: src1})
			top := linMustFork(t, mid)
			linMustPut(t, top, "f", Document{Language: c.lang, Source: src2})
			direct := linMustFork(t, base)
			linMustPut(t, direct, "f", Document{Language: c.lang, Source: src2})

			got, err := top.ChangedRangesSince(base, "f")
			if err != nil {
				t.Fatalf("%s: top.ChangedRangesSince(base): %v", c.name, err)
			}
			want, err := direct.ChangedRanges("f")
			if err != nil {
				t.Fatalf("%s: direct.ChangedRanges: %v", c.name, err)
			}
			linAssertRangesEqual(t, fmt.Sprintf("%s two-step %d", c.name, completed), got, want)
			crsAssertRangesWellFormed(t, got, src2)
			direct.Close()
			top.Close()
			mid.Close()
			base.Close()
			completed++
			total++
		}
		if completed < 20 {
			t.Fatalf("%s: only %d two-step edits completed", c.name, completed)
		}
	}
	if total < 40 {
		t.Fatalf("only %d generated two-step edits ran, want at least 40", total)
	}
	t.Logf("fresh two-step equality held on %d generated cases", total)

	specials := []struct {
		name string
		lang *gotreesitter.Language
		src0 string
		src1 string
		src2 string
	}{
		{"go no final newline two-step", grammars.GoLanguage(),
			"package p\n\nvar answer = 1", "package p\n\nvar answer = 2", "package p\n\nvar answer = 3"},
		{"json empty two-step", grammars.JsonLanguage(),
			"", "{}\n", "{\"a\":1}\n"},
		{"json to empty two-step", grammars.JsonLanguage(),
			"{\"a\":1}\n", "{\"a\":2}\n", ""},
	}
	for _, c := range specials {
		linCheckDeadline(t, deadline, c.name)
		if c.lang == nil {
			t.Fatalf("%s grammar is not available", c.name)
		}
		base := NewWithOptions(Options{FreshParse: true})
		linMustPut(t, base, "f", Document{Language: c.lang, Source: []byte(c.src0)})
		mid := linMustFork(t, base)
		linMustPut(t, mid, "f", Document{Language: c.lang, Source: []byte(c.src1)})
		top := linMustFork(t, mid)
		linMustPut(t, top, "f", Document{Language: c.lang, Source: []byte(c.src2)})
		direct := linMustFork(t, base)
		linMustPut(t, direct, "f", Document{Language: c.lang, Source: []byte(c.src2)})
		got, err := top.ChangedRangesSince(base, "f")
		if err != nil {
			t.Fatalf("%s: ChangedRangesSince: %v", c.name, err)
		}
		want, err := direct.ChangedRanges("f")
		if err != nil {
			t.Fatalf("%s: direct ChangedRanges: %v", c.name, err)
		}
		linAssertRangesEqual(t, c.name, got, want)
		crsAssertRangesWellFormed(t, got, []byte(c.src2))
		direct.Close()
		top.Close()
		mid.Close()
		base.Close()
	}
}

func TestLineageChangedRangesSinceSoundTwoStep(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linChangedRangesSinceSoundTwoStepBody)
}

func linChangedRangesSinceSoundTwoStepBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	cases := []struct {
		name string
		lang *gotreesitter.Language
		src  string
		seed int64
	}{
		{"go", grammars.GoLanguage(), linGoSource, 911001},
		{"json", grammars.JsonLanguage(), linJSONSource, 911002},
	}
	total := 0
	for _, c := range cases {
		if c.lang == nil {
			t.Fatalf("%s grammar is not available", c.name)
		}
		rng := rand.New(rand.NewSource(c.seed))
		src0 := []byte(c.src)
		completed := 0
		for iter := 0; completed < 20 && iter < 1000; iter++ {
			linCheckDeadline(t, deadline, c.name+" two-step soundness edits")
			src1 := crsMutateOneLine(rng, c.src)
			if bytes.Equal(src0, src1) {
				continue
			}
			src2 := crsMutateOneLine(rng, string(src1))
			if bytes.Equal(src1, src2) || bytes.Equal(src0, src2) {
				continue
			}
			base := New()
			linMustPut(t, base, "f", Document{Language: c.lang, Source: src0})
			mid := linMustFork(t, base)
			linMustPut(t, mid, "f", Document{Language: c.lang, Source: src1})
			top := linMustFork(t, mid)
			linMustPut(t, top, "f", Document{Language: c.lang, Source: src2})

			got, err := top.ChangedRangesSince(base, "f")
			if err != nil {
				t.Fatalf("%s: ChangedRangesSince: %v", c.name, err)
			}
			if len(got) == 0 {
				t.Fatalf("%s two-step %d: ranges nil for differing sources %q -> %q", c.name, completed, src0, src2)
			}
			crsAssertRangesWellFormed(t, got, src2)
			baseTree, err := base.Tree("f")
			if err != nil {
				t.Fatalf("%s: base Tree: %v", c.name, err)
			}
			topTree, err := top.Tree("f")
			if err != nil {
				t.Fatalf("%s: top Tree: %v", c.name, err)
			}
			linAssertLeafSound(t, got, baseTree, topTree, src0, src2)
			top.Close()
			mid.Close()
			base.Close()
			completed++
			total++
		}
		if completed < 20 {
			t.Fatalf("%s: only %d two-step edits completed", c.name, completed)
		}
	}
	if total < 40 {
		t.Fatalf("only %d generated two-step soundness cases ran, want at least 40", total)
	}
	t.Logf("two-step leaf soundness held on %d generated cases", total)

	specials := []struct {
		name string
		lang *gotreesitter.Language
		src0 string
		src1 string
		src2 string
	}{
		{"go no final newline two-step", grammars.GoLanguage(),
			"package p\n\nvar answer = 1", "package p\n\nvar answer = 2", "package p\n\nvar answer = 3"},
		{"json empty two-step", grammars.JsonLanguage(),
			"", "{}\n", "{\"a\":1}\n"},
		{"json to empty two-step", grammars.JsonLanguage(),
			"{\"a\":1}\n", "{\"a\":2}\n", ""},
	}
	for _, c := range specials {
		linCheckDeadline(t, deadline, c.name)
		if c.lang == nil {
			t.Fatalf("%s grammar is not available", c.name)
		}
		base := New()
		linMustPut(t, base, "f", Document{Language: c.lang, Source: []byte(c.src0)})
		mid := linMustFork(t, base)
		linMustPut(t, mid, "f", Document{Language: c.lang, Source: []byte(c.src1)})
		top := linMustFork(t, mid)
		linMustPut(t, top, "f", Document{Language: c.lang, Source: []byte(c.src2)})
		got, err := top.ChangedRangesSince(base, "f")
		if err != nil {
			t.Fatalf("%s: ChangedRangesSince: %v", c.name, err)
		}
		crsAssertRangesWellFormed(t, got, []byte(c.src2))
		baseTree, err := base.Tree("f")
		if err != nil {
			t.Fatalf("%s: base Tree: %v", c.name, err)
		}
		topTree, err := top.Tree("f")
		if err != nil {
			t.Fatalf("%s: top Tree: %v", c.name, err)
		}
		linAssertLeafSound(t, got, baseTree, topTree, []byte(c.src0), []byte(c.src2))
		top.Close()
		mid.Close()
		base.Close()
	}
}

func TestLineageChangedRangesSinceEqualNewAndErrors(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linChangedRangesSinceEqualNewAndErrorsBody)
}

func linChangedRangesSinceEqualNewAndErrorsBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	goLang := grammars.GoLanguage()
	jsonLang := grammars.JsonLanguage()
	if goLang == nil || jsonLang == nil {
		t.Fatalf("go/json grammar is not available")
	}
	goDoc := func(src string) Document { return Document{Language: goLang, Source: []byte(src)} }
	jsonDoc := func(src string) Document { return Document{Language: jsonLang, Source: []byte(src)} }

	base := New()
	defer base.Close()
	linMustPut(t, base, "same.json", jsonDoc("{\"v\":1}\n"))
	linMustPut(t, base, "sameNoNewline.go", goDoc("package p\n\nvar x = 1"))
	linMustPut(t, base, "empty.json", jsonDoc(""))
	linMustPut(t, base, "inherited.json", jsonDoc("{\"inherited\":1}\n"))
	linMustPut(t, base, "langdiff.json", jsonDoc("{\"a\":1}\n"))
	linMustPut(t, base, "gone.json", jsonDoc("{\"gone\":1}\n"))

	mid := linMustFork(t, base)
	defer mid.Close()
	linMustPut(t, mid, "same.json", jsonDoc("{\"v\":2}\n"))
	linMustPut(t, mid, "sameNoNewline.go", goDoc("package p\n\nvar x = 2"))
	linMustPut(t, mid, "empty.json", jsonDoc("{\"a\":1}\n"))

	top := linMustFork(t, mid)
	defer top.Close()
	// All three are back to the base bytes (and language): nil.
	linMustPut(t, top, "same.json", jsonDoc("{\"v\":1}\n"))
	linMustPut(t, top, "sameNoNewline.go", goDoc("package p\n\nvar x = 1"))
	linMustPut(t, top, "empty.json", jsonDoc(""))
	linMustPut(t, top, "new.json", jsonDoc("{\"new\":1}\n"))
	linMustPut(t, top, "newEmpty.json", jsonDoc(""))
	linMustPut(t, top, "newNoNewline.go", goDoc("package p\n\nvar n = 1"))
	linMustPut(t, top, "langdiff.json", Document{Language: goLang, Source: []byte("{\"a\":1}\n")})
	if err := top.Delete("gone.json"); err != nil {
		t.Fatalf("top Delete gone.json: %v", err)
	}

	linCheckDeadline(t, deadline, "equal bytes")
	for _, name := range []string{"same.json", "sameNoNewline.go", "empty.json", "inherited.json"} {
		got, err := top.ChangedRangesSince(base, name)
		if err != nil {
			t.Fatalf("ChangedRangesSince(base, %q): %v", name, err)
		}
		if got != nil {
			t.Fatalf("ChangedRangesSince(base, %q) = %v, want nil for documents equal to base", name, got)
		}
	}
	self, err := top.ChangedRangesSince(top, "same.json")
	if err != nil || self != nil {
		t.Fatalf("ChangedRangesSince(top, same.json) = %v, %v; want nil, nil", self, err)
	}
	// The result is not cached on the entry: Since(base) was nil
	// above, but ChangedRanges still compares against mid (where
	// same.json is v2), and Since(mid) must give that result, and
	// Since(base) must still give nil afterwards.
	own, err := top.ChangedRanges("same.json")
	if err != nil {
		t.Fatalf("ChangedRanges(same.json): %v", err)
	}
	if len(own) == 0 {
		t.Fatalf("ChangedRanges(same.json) is nil, want ranges against mid")
	}
	viaMid, err := top.ChangedRangesSince(mid, "same.json")
	if err != nil {
		t.Fatalf("ChangedRangesSince(mid, same.json): %v", err)
	}
	linAssertRangesEqual(t, "ChangedRangesSince(mid) after ChangedRanges", viaMid, own)
	againBase, err := top.ChangedRangesSince(base, "same.json")
	if err != nil || againBase != nil {
		t.Fatalf("ChangedRangesSince(base, same.json) after ChangedRanges = %v, %v; want nil, nil", againBase, err)
	}

	linCheckDeadline(t, deadline, "new names")
	wholeCases := []struct {
		name string
		src  []byte
	}{
		{"new.json", []byte("{\"new\":1}\n")},
		{"newEmpty.json", []byte{}},
		{"newNoNewline.go", []byte("package p\n\nvar n = 1")},
		{"langdiff.json", []byte("{\"a\":1}\n")},
	}
	for _, c := range wholeCases {
		got, err := top.ChangedRangesSince(base, c.name)
		if err != nil {
			t.Fatalf("ChangedRangesSince(base, %q): %v", c.name, err)
		}
		want := []gotreesitter.Range{wholeDocumentRange(c.src)}
		linAssertRangesEqual(t, "whole document for "+c.name, got, want)
		// The new-name convention is exactly what ChangedRanges
		// returns for a document that is new in a layer.
		if c.name != "langdiff.json" {
			own, err := top.ChangedRanges(c.name)
			if err != nil {
				t.Fatalf("ChangedRanges(%q): %v", c.name, err)
			}
			linAssertRangesEqual(t, "ChangedRanges convention for "+c.name, got, own)
		}
	}

	linCheckDeadline(t, deadline, "errors")
	if _, err := top.ChangedRangesSince(base, "missing.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing name err = %v, want ErrNotFound", err)
	}
	if _, err := top.ChangedRangesSince(base, "gone.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted name err = %v, want ErrNotFound", err)
	}
	if _, err := top.ChangedRangesSince(top, "missing.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("self missing name err = %v, want ErrNotFound", err)
	}
	sibling := linMustFork(t, mid)
	defer sibling.Close()
	if _, err := top.ChangedRangesSince(sibling, "same.json"); !errors.Is(err, ErrNotAncestor) {
		t.Fatalf("sibling ancestor err = %v, want ErrNotAncestor", err)
	}
	childOfTop := linMustFork(t, top)
	defer childOfTop.Close()
	if _, err := top.ChangedRangesSince(childOfTop, "same.json"); !errors.Is(err, ErrNotAncestor) {
		t.Fatalf("child ancestor err = %v, want ErrNotAncestor", err)
	}
	if _, err := top.ChangedRangesSince(nil, "same.json"); !errors.Is(err, ErrNotAncestor) {
		t.Fatalf("nil ancestor err = %v, want ErrNotAncestor", err)
	}

	closedBase := New()
	linMustPut(t, closedBase, "empty.json", jsonDoc(""))
	linMustPut(t, closedBase, "nonewline.go", goDoc("package p\n\nvar x = 1"))
	closedChild := linMustFork(t, closedBase)
	linMustPut(t, closedChild, "empty.json", jsonDoc("{}\n"))
	closedChild.Close()
	if _, err := closedChild.ChangedRangesSince(closedBase, "empty.json"); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed layer err = %v, want ErrClosed", err)
	}
	closedBase.Close()

	ancestorBase := New()
	defer ancestorBase.Close()
	linMustPut(t, ancestorBase, "empty.json", jsonDoc(""))
	linMustPut(t, ancestorBase, "nonewline.go", goDoc("package p\n\nvar x = 1"))
	ancestorChild := linMustFork(t, ancestorBase)
	defer ancestorChild.Close()
	linMustPut(t, ancestorChild, "nonewline.go", goDoc("package p\n\nvar x = 2"))
	ancestorBase.Close()
	rangesClosedAncestor, err := ancestorChild.ChangedRangesSince(ancestorBase, "nonewline.go")
	if err != nil {
		t.Fatalf("closed ancestor err = %v, want nil", err)
	}
	if len(rangesClosedAncestor) == 0 {
		t.Fatalf("closed ancestor ranges = %v, want non-empty ranges inside the document", rangesClosedAncestor)
	}
	crsAssertRangesWellFormed(t, rangesClosedAncestor, []byte("package p\n\nvar x = 2"))
}

func TestLineageFlatten(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linFlattenBody)
}

func linFlattenBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	goLang := grammars.GoLanguage()
	jsonLang := grammars.JsonLanguage()
	if goLang == nil || jsonLang == nil {
		t.Fatalf("go/json grammar is not available")
	}
	goDoc := func(src string) Document { return Document{Language: goLang, Source: []byte(src)} }
	jsonDoc := func(src string) Document { return Document{Language: jsonLang, Source: []byte(src)} }

	docs := map[string]Document{
		"inherited.json":  jsonDoc("{\"inherited\":1}\n"),
		"midDoc.json":     jsonDoc("{\"mid\":2}\n"),
		"topDoc.go":       goDoc("package p\n\nvar t = 2\n"),
		"newTop.json":     jsonDoc("{\"new\":1}\n"),
		"empty.json":      jsonDoc(""),
		"nonewline.go":    goDoc("package p\n\nvar n = 2"),
		"lazy.go":         goDoc("package p\n\nvar lazy = 1\n"),
		"deleted.json":    jsonDoc("{\"gone\":1}\n"),
		"afterClose.go":   goDoc("package p\n\nvar after = 1"),
		"afterFlatten.go": goDoc("package p\n\nvar flat = 1\n"),
	}

	base := New()
	linMustPut(t, base, "inherited.json", docs["inherited.json"])
	linMustPut(t, base, "midDoc.json", jsonDoc("{\"mid\":1}\n"))
	linMustPut(t, base, "topDoc.go", goDoc("package p\n\nvar t = 1\n"))
	linMustPut(t, base, "empty.json", docs["empty.json"])
	linMustPut(t, base, "nonewline.go", goDoc("package p\n\nvar n = 1"))
	linMustPut(t, base, "deleted.json", docs["deleted.json"])

	mid := linMustFork(t, base)
	linMustPut(t, mid, "midDoc.json", docs["midDoc.json"])

	top := linMustFork(t, mid)
	linMustPut(t, top, "topDoc.go", docs["topDoc.go"])
	linMustPut(t, top, "newTop.json", docs["newTop.json"])
	linMustPut(t, top, "nonewline.go", docs["nonewline.go"])
	linMustPut(t, top, "lazy.go", docs["lazy.go"])
	if err := top.Delete("deleted.json"); err != nil {
		t.Fatalf("top Delete deleted.json: %v", err)
	}

	namesBefore := top.Names()
	wantNames := []string{"empty.json", "inherited.json", "lazy.go", "midDoc.json", "newTop.json", "nonewline.go", "topDoc.go"}
	if !reflect.DeepEqual(namesBefore, wantNames) {
		t.Fatalf("top.Names() = %v, want %v", namesBefore, wantNames)
	}

	// Build every tree except lazy.go's in top's view.
	expected := make(map[string]string)
	for _, name := range namesBefore {
		if name == "lazy.go" {
			continue
		}
		linCheckDeadline(t, deadline, "building "+name)
		tree, err := top.Tree(name)
		if err != nil {
			t.Fatalf("top.Tree(%q): %v", name, err)
		}
		expected[name] = linTreeSExpr(t, docs[name].Language, tree)
	}

	linCheckDeadline(t, deadline, "Flatten")
	beforeFlat := top.Stats()
	flat, err := top.Flatten()
	if err != nil {
		t.Fatalf("top.Flatten: %v", err)
	}
	if flat.Parent() != nil {
		t.Fatalf("flattened Parent() = %v, want nil", flat.Parent())
	}
	if after := flat.Stats(); after != beforeFlat {
		t.Fatalf("Flatten parsed something: stats before %v, after %v", beforeFlat, after)
	}
	// Flatten does not seal or change l, and the flattened layer is
	// a snapshot: a later Put on top is not visible in it.
	linMustPut(t, top, "afterFlatten.go", docs["afterFlatten.go"])
	if _, ok := flat.Source("afterFlatten.go"); ok {
		t.Fatalf("flattened layer sees a document put on top after Flatten")
	}

	if got := flat.Names(); !reflect.DeepEqual(got, namesBefore) {
		t.Fatalf("flattened Names() = %v, want %v", got, namesBefore)
	}
	for _, name := range namesBefore {
		src, ok := flat.Source(name)
		if !ok || !bytes.Equal(src, docs[name].Source) {
			t.Fatalf("flattened Source(%q) = %q, %v; want %q, true", name, src, ok, docs[name].Source)
		}
	}

	// Trees that were built in top are copied into the flattened
	// layer: reading them there parses nothing.
	linCheckDeadline(t, deadline, "flattened built trees")
	beforeTrees := flat.Stats()
	for name, want := range expected {
		tree, err := flat.Tree(name)
		if err != nil {
			t.Fatalf("flattened Tree(%q): %v", name, err)
		}
		if got := linTreeSExpr(t, docs[name].Language, tree); got != want {
			t.Fatalf("flattened Tree(%q) SExpr = %s, want %s", name, got, want)
		}
	}
	if after := flat.Stats(); after != beforeTrees {
		t.Fatalf("flattened built trees were re-parsed: stats before %v, after %v", beforeTrees, after)
	}

	// The lazy document stays lazy in the flattened layer and
	// parses there on first use, to the same tree.
	lazyTree, err := top.Tree("lazy.go")
	if err != nil {
		t.Fatalf("top.Tree(lazy.go): %v", err)
	}
	expected["lazy.go"] = linTreeSExpr(t, goLang, lazyTree)
	flatLazy, err := flat.Tree("lazy.go")
	if err != nil {
		t.Fatalf("flattened Tree(lazy.go): %v", err)
	}
	if got := linTreeSExpr(t, goLang, flatLazy); got != expected["lazy.go"] {
		t.Fatalf("flattened lazy SExpr = %s, want %s", got, expected["lazy.go"])
	}

	// Closing top and every ancestor does not affect the flattened
	// layer: every tree still reads back, and it still accepts Put.
	linCheckDeadline(t, deadline, "independence after closing the chain")
	top.Close()
	mid.Close()
	base.Close()
	for _, name := range namesBefore {
		tree, err := flat.Tree(name)
		if err != nil {
			t.Fatalf("after closing chain, flattened Tree(%q): %v", name, err)
		}
		if got := linTreeSExpr(t, docs[name].Language, tree); got != expected[name] {
			t.Fatalf("after closing chain, flattened Tree(%q) SExpr = %s, want %s", name, got, expected[name])
		}
	}
	linMustPut(t, flat, "afterClose.go", docs["afterClose.go"])
	afterTree, err := flat.Tree("afterClose.go")
	if err != nil {
		t.Fatalf("flattened Tree(afterClose.go): %v", err)
	}
	if root := afterTree.RootNode(); root == nil || root.HasError() {
		t.Fatalf("flattened afterClose.go tree root = %v, want a clean root", root)
	}
	flat.Close()
	if _, err := flat.Flatten(); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed.Flatten err = %v, want ErrClosed", err)
	}
	if _, err := top.Flatten(); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed top.Flatten err = %v, want ErrClosed", err)
	}
	var nilLayer *Layer
	if _, err := nilLayer.Flatten(); !errors.Is(err, ErrClosed) {
		t.Fatalf("nil.Flatten err = %v, want ErrClosed", err)
	}
}

func TestLineageConcurrency(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linConcurrencyBody)
}

func linConcurrencyBody(t *testing.T) {
	goLang := grammars.GoLanguage()
	jsonLang := grammars.JsonLanguage()
	if goLang == nil || jsonLang == nil {
		t.Fatalf("go/json grammar is not available")
	}
	base := New()
	defer base.Close()
	linMustPut(t, base, "doc.go", Document{Language: goLang, Source: []byte(linGoSource)})
	linMustPut(t, base, "doc.json", Document{Language: jsonLang, Source: []byte(linJSONSource)})
	linMustPut(t, base, "empty.json", Document{Language: jsonLang, Source: []byte{}})
	linMustPut(t, base, "nonewline.go", Document{Language: goLang, Source: []byte("package p\n\nvar answer = 42")})

	const workers = 8
	const iterations = 200
	wantChanged := []string{"doc.go", "doc.json", "nonewline.go"}
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			child, err := base.Fork()
			if err != nil {
				errCh <- fmt.Errorf("Fork: %w", err)
				return
			}
			defer child.Close()
			puts := []struct {
				name string
				doc  Document
			}{
				{"doc.go", Document{Language: goLang, Source: []byte("package p\n\n// greeting\nfunc hello(name string) string {\n\treturn \"hi \" + name\n}\n\nvar answer = 43\n")}},
				{"doc.json", Document{Language: jsonLang, Source: []byte("{\n  \"name\": \"world\",\n  \"count\": 43\n}\n")}},
				{"nonewline.go", Document{Language: goLang, Source: []byte("package p\n\nvar answer = 43")}},
			}
			for _, p := range puts {
				if err := child.Put(p.name, p.doc); err != nil {
					errCh <- fmt.Errorf("Put %q: %w", p.name, err)
					return
				}
			}
			names := []string{"doc.go", "doc.json", "empty.json", "nonewline.go"}
			for i := 0; i < iterations; i++ {
				for _, name := range names {
					tree, err := child.Tree(name)
					if err != nil {
						errCh <- fmt.Errorf("iter %d Tree(%q): %w", i, name, err)
						return
					}
					if tree == nil || tree.RootNode() == nil {
						errCh <- fmt.Errorf("iter %d Tree(%q) returned no root", i, name)
						return
					}
				}
				changed, err := child.ChangedSince(base)
				if err != nil {
					errCh <- fmt.Errorf("iter %d ChangedSince: %w", i, err)
					return
				}
				if !reflect.DeepEqual(changed, wantChanged) {
					errCh <- fmt.Errorf("iter %d ChangedSince = %v, want %v", i, changed, wantChanged)
					return
				}
				ranges, err := child.ChangedRangesSince(base, "doc.go")
				if err != nil {
					errCh <- fmt.Errorf("iter %d ChangedRangesSince: %w", i, err)
					return
				}
				if len(ranges) == 0 {
					errCh <- fmt.Errorf("iter %d ChangedRangesSince(doc.go) is nil for a changed document", i)
					return
				}
				rangesJSON, err := child.ChangedRangesSince(base, "doc.json")
				if err != nil {
					errCh <- fmt.Errorf("iter %d ChangedRangesSince(doc.json): %w", i, err)
					return
				}
				if len(rangesJSON) == 0 {
					errCh <- fmt.Errorf("iter %d ChangedRangesSince(doc.json) is nil for a changed document", i)
					return
				}
				flat, err := child.Flatten()
				if err != nil {
					errCh <- fmt.Errorf("iter %d Flatten: %w", i, err)
					return
				}
				if flat.Parent() != nil {
					flat.Close()
					errCh <- fmt.Errorf("iter %d Flatten Parent() = %v, want nil", i, flat.Parent())
					return
				}
				flatTree, err := flat.Tree("doc.json")
				if err != nil {
					flat.Close()
					errCh <- fmt.Errorf("iter %d flattened Tree: %w", i, err)
					return
				}
				if flatTree == nil || flatTree.RootNode() == nil {
					flat.Close()
					errCh <- fmt.Errorf("iter %d flattened Tree returned no root", i)
					return
				}
				flat.Close()
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("concurrency test exceeded the 30s deadline")
	}
	select {
	case err := <-errCh:
		t.Fatalf("concurrent worker: %v", err)
	default:
	}
	t.Logf("concurrency: %d goroutines x %d iterations completed", workers, iterations)
}
