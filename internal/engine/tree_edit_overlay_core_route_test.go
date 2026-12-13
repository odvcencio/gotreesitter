//lint:file-ignore SA1019 the test needs the deprecated gotreesitter.NewTree wrapper to reach the overlay route of Tree.Edit

package engine_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestTreeEditOverlayRouteMatchesCoreRouteAcrossGrammars compares the two
// Tree.Edit routes on the smoke sample of every grammar: the core route
// (a tree parsed by the core engine, edited in place) and the overlay route
// (the same root wrapped with NewTree, so Edit falls back to the overlay in
// internal/engine/tree.go). Four kinds of edit are applied at visible node
// boundaries through both routes and every visible node's byte range and
// HasChanges flag must agree. Panics in either route fail the test, naming
// the language and the edit; they are never swallowed.

type ocRouteRec struct {
	path    string
	typ     string
	start   uint32
	end     uint32
	changes bool
}

type ocRouteEditSpec struct {
	kind   string
	start  int
	oldEnd int
	repl   string
}

func ocRouteWalk(n *gts.Node, lang *gts.Language, path string, out *[]ocRouteRec) {
	if n == nil {
		return
	}
	*out = append(*out, ocRouteRec{path, n.Type(lang), n.StartByte(), n.EndByte(), n.HasChanges()})
	for i := 0; i < n.ChildCount(); i++ {
		ocRouteWalk(n.Child(i), lang, fmt.Sprintf("%s/%d", path, i), out)
	}
}

func ocRoutePoint(src []byte, off int) gts.Point {
	p := gts.Point{}
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			p.Row++
			p.Column = 0
		} else {
			p.Column++
		}
	}
	return p
}

func ocRouteEdit(src []byte, start, oldEnd int, repl string) gts.InputEdit {
	newSrc := append(append(append([]byte{}, src[:start]...), repl...), src[oldEnd:]...)
	return gts.InputEdit{
		StartByte:   uint32(start),
		OldEndByte:  uint32(oldEnd),
		NewEndByte:  uint32(start + len(repl)),
		StartPoint:  ocRoutePoint(src, start),
		OldEndPoint: ocRoutePoint(src, oldEnd),
		NewEndPoint: ocRoutePoint(newSrc, start+len(repl)),
	}
}

func ocRouteSpecs(src []byte, b int) []ocRouteEditSpec {
	var out []ocRouteEditSpec
	if b >= 1 && src[b-1] != '\n' {
		out = append(out, ocRouteEditSpec{"repl1", b - 1, b, string(src[b-1 : b])})
		out = append(out, ocRouteEditSpec{"del1", b - 1, b, ""})
	}
	out = append(out, ocRouteEditSpec{"ins", b, b, " "})
	if b >= 2 && src[b-1] != '\n' && src[b-2] != '\n' {
		out = append(out, ocRouteEditSpec{"grow", b - 2, b, "xyz"})
	}
	return out
}

// ocRouteRun applies edit through one route and walks the result. ok is
// false when the parse itself failed. A panic in the route is returned in
// panicMsg (naming the route) instead of being hidden.
func ocRouteRun(lang *gts.Language, src []byte, edit gts.InputEdit, overlay bool) (recs []ocRouteRec, ok bool, panicMsg string) {
	defer func() {
		if r := recover(); r != nil {
			route := "core"
			if overlay {
				route = "overlay"
			}
			recs, ok, panicMsg = nil, false, fmt.Sprintf("%s route panicked: %v", route, r)
		}
	}()
	p := gts.NewParser(lang)
	tr, err := p.Parse(src)
	if err != nil || tr == nil {
		return nil, false, ""
	}
	defer tr.Release()
	if overlay {
		w := gts.NewTree(tr.RootNode(), src, lang)
		defer w.Release()
		w.Edit(edit)
		ocRouteWalk(w.RootNode(), lang, "r", &recs)
	} else {
		_ = tr.RootNode()
		tr.Edit(edit)
		ocRouteWalk(tr.RootNode(), lang, "r", &recs)
	}
	return recs, true, ""
}

type ocRouteLangResult struct {
	name        string
	edits       int
	mismatching int
	examples    []string
}

type ocRouteSummary struct {
	langsCompared int
	editsCompared int
	diffEdits     int
	results       []ocRouteLangResult
	failure       string
}

func ocRouteCompareAll() ocRouteSummary {
	var sum ocRouteSummary
	const maxB = 60
	for _, entry := range grammars.AllLanguages() {
		sample := grammars.ParseSmokeSample(entry.Name)
		if sample == "" || len(sample) > 4000 {
			continue
		}
		var lang *gts.Language
		func() {
			defer func() {
				if r := recover(); r != nil {
					sum.failure = fmt.Sprintf("language %s: loading the language panicked: %v", entry.Name, r)
				}
			}()
			lang = entry.Language()
		}()
		if sum.failure != "" {
			return sum
		}
		if lang == nil {
			continue
		}
		src := []byte(sample)
		if _, ok, panicMsg := ocRouteRun(lang, src, gts.InputEdit{}, false); panicMsg != "" {
			sum.failure = fmt.Sprintf("language %s edit ins [0,0): %s", entry.Name, panicMsg)
			return sum
		} else if !ok {
			continue
		}
		sum.langsCompared++
		// Boundaries: visible node starts and ends.
		bset := map[int]bool{}
		func() {
			defer func() {
				if r := recover(); r != nil {
					sum.failure = fmt.Sprintf("language %s: collecting edit boundaries panicked: %v", entry.Name, r)
				}
			}()
			tr, err := gts.NewParser(lang).Parse(src)
			if err != nil || tr == nil {
				return
			}
			defer tr.Release()
			var recs []ocRouteRec
			ocRouteWalk(tr.RootNode(), lang, "r", &recs)
			for _, r := range recs {
				if int(r.start) <= len(src) {
					bset[int(r.start)] = true
				}
				if int(r.end) <= len(src) {
					bset[int(r.end)] = true
				}
			}
		}()
		if sum.failure != "" {
			return sum
		}
		var bs []int
		for b := range bset {
			bs = append(bs, b)
		}
		sort.Ints(bs)
		if len(bs) > maxB {
			step := float64(len(bs)) / float64(maxB)
			var sel []int
			for i := 0; i < maxB; i++ {
				sel = append(sel, bs[int(float64(i)*step)])
			}
			bs = sel
		}
		res := ocRouteLangResult{name: entry.Name}
		for _, b := range bs {
			for _, sp := range ocRouteSpecs(src, b) {
				edit := ocRouteEdit(src, sp.start, sp.oldEnd, sp.repl)
				a, okA, panicA := ocRouteRun(lang, src, edit, false)
				if panicA != "" {
					sum.failure = fmt.Sprintf("language %s edit %s [%d,%d)->%q: %s", entry.Name, sp.kind, sp.start, sp.oldEnd, sp.repl, panicA)
					sum.results = append(sum.results, res)
					return sum
				}
				o, okO, panicO := ocRouteRun(lang, src, edit, true)
				if panicO != "" {
					sum.failure = fmt.Sprintf("language %s edit %s [%d,%d)->%q: %s", entry.Name, sp.kind, sp.start, sp.oldEnd, sp.repl, panicO)
					sum.results = append(sum.results, res)
					return sum
				}
				if !okA || !okO {
					continue
				}
				res.edits++
				sum.editsCompared++
				if len(a) != len(o) {
					res.mismatching++
					sum.diffEdits++
					if len(res.examples) < 3 {
						res.examples = append(res.examples, fmt.Sprintf("edit %s [%d,%d)->%q: node count core=%d overlay=%d", sp.kind, sp.start, sp.oldEnd, sp.repl, len(a), len(o)))
					}
					continue
				}
				bad := false
				for i := range a {
					if a[i] != o[i] {
						if !bad {
							res.mismatching++
							sum.diffEdits++
							bad = true
						}
						if len(res.examples) < 3 {
							res.examples = append(res.examples, fmt.Sprintf("edit %s [%d,%d)->%q node %s %q core[%d,%d) ch=%t overlay[%d,%d) ch=%t", sp.kind, sp.start, sp.oldEnd, sp.repl, a[i].path, a[i].typ, a[i].start, a[i].end, a[i].changes, o[i].start, o[i].end, o[i].changes))
						}
					}
				}
			}
		}
		sum.results = append(sum.results, res)
	}
	return sum
}

func TestTreeEditOverlayRouteMatchesCoreRouteAcrossGrammars(t *testing.T) {
	done := make(chan ocRouteSummary, 1)
	go func() {
		done <- ocRouteCompareAll()
	}()
	var sum ocRouteSummary
	select {
	case sum = <-done:
	case <-time.After(120 * time.Second):
		t.Fatalf("deadline exceeded after 120s comparing the overlay and core Tree.Edit routes")
	}
	if sum.failure != "" {
		t.Fatalf("%s (after %d languages, %d edits compared)", sum.failure, sum.langsCompared, sum.editsCompared)
	}
	if sum.langsCompared < 150 {
		t.Fatalf("compared only %d languages, want at least 150 (edits compared: %d)", sum.langsCompared, sum.editsCompared)
	}
	if sum.editsCompared < 6000 {
		t.Fatalf("compared only %d edits across %d languages, want at least 6000", sum.editsCompared, sum.langsCompared)
	}
	if sum.diffEdits > 0 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "overlay and core Tree.Edit routes differ on %d edits (%d edits compared across %d languages):\n", sum.diffEdits, sum.editsCompared, sum.langsCompared)
		for _, r := range sum.results {
			if r.mismatching == 0 {
				continue
			}
			fmt.Fprintf(&sb, "language %s: %d mismatching edits of %d compared\n", r.name, r.mismatching, r.edits)
			for _, ex := range r.examples {
				fmt.Fprintf(&sb, "  %s\n", ex)
			}
		}
		t.Fatalf("%s", sb.String())
	}
	t.Logf("compared %d edits across %d languages with no route differences", sum.editsCompared, sum.langsCompared)
}
