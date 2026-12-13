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

// --- Two-edit sequences -------------------------------------------------
//
// The single-edit comparison above exercises the overlay's raw replay
// (overlayRawChainReaches) in its exact step-0 form. editHitsPadding in
// internal/engine/tree.go documents that the replay is exact for the
// first edit on a tree (syncedEdits == 0) and that later edits fall
// back to the visible rule on padStartByte, visibleFirstChild and zero
// total size. That fallback is a known limit for a second edit: it is
// expected to over-mark (the overlay route says changed where the core
// route, replaying C/subtree.c, says unchanged), which only costs
// reuse. Under-marks (overlay unchanged, core changed) and range
// differences (different start or end) on the second edit are real
// divergences, so the two-edit test fails on those.

type ocRouteTwoSummary struct {
	langsCompared      int
	sequences          int
	differingSequences int
	overMarks          int
	underMarks         int
	rangeDiffs         int
	examples           []string
	seriousExamples    []string
	failure            string
}

// ocRouteApplySpec returns src with sp spliced in, i.e. the intermediate
// text a second edit's coordinates refer to.
func ocRouteApplySpec(src []byte, sp ocRouteEditSpec) []byte {
	out := make([]byte, 0, len(src)-(sp.oldEnd-sp.start)+len(sp.repl))
	out = append(out, src[:sp.start]...)
	out = append(out, sp.repl...)
	out = append(out, src[sp.oldEnd:]...)
	return out
}

// ocRouteAdjustedBoundary maps a boundary of the original text into the
// intermediate text after sp1: boundaries at or before the edit keep
// their offset, boundaries at or after its old end shift by the length
// delta, and boundaries inside the replaced region (which have no
// counterpart) land just after the replacement text.
func ocRouteAdjustedBoundary(b int, sp1 ocRouteEditSpec, src1 []byte) int {
	delta := len(sp1.repl) - (sp1.oldEnd - sp1.start)
	b1 := b
	switch {
	case b <= sp1.start:
		b1 = b
	case b >= sp1.oldEnd:
		b1 = b + delta
	default:
		b1 = sp1.start + len(sp1.repl)
	}
	if b1 < 0 {
		b1 = 0
	}
	if b1 > len(src1) {
		b1 = len(src1)
	}
	return b1
}

// ocRouteSecondSpecs generates second-edit candidates for the text
// after sp1 with the existing generator, at the original boundaries bs
// adjusted into intermediate-text coordinates, deduplicated in
// generation order.
func ocRouteSecondSpecs(src1 []byte, bs []int, sp1 ocRouteEditSpec) []ocRouteEditSpec {
	seen := map[ocRouteEditSpec]bool{}
	var out []ocRouteEditSpec
	for _, b := range bs {
		b1 := ocRouteAdjustedBoundary(b, sp1, src1)
		for _, sp2 := range ocRouteSpecs(src1, b1) {
			if seen[sp2] {
				continue
			}
			seen[sp2] = true
			out = append(out, sp2)
		}
	}
	return out
}

// ocRouteMaxSecondPerFirst bounds the second edits taken per first edit
// so the two-edit comparison stays within its deadline: at most four,
// the candidates nearest and farthest from the first edit (the nearest
// interacts with the region the first edit synced) and the candidates
// a third and two-thirds through the candidate list.
const ocRouteMaxSecondPerFirst = 4

func ocRoutePickSecondSpecs(cands []ocRouteEditSpec, sp1 ocRouteEditSpec) []ocRouteEditSpec {
	if len(cands) == 0 {
		return nil
	}
	lo := sp1.start
	hi := sp1.start + len(sp1.repl)
	dist := func(sp ocRouteEditSpec) int {
		if sp.start >= lo && sp.start <= hi {
			return 0
		}
		dLo := sp.start - lo
		if dLo < 0 {
			dLo = -dLo
		}
		dHi := sp.start - hi
		if dHi < 0 {
			dHi = -dHi
		}
		if dLo < dHi {
			return dLo
		}
		return dHi
	}
	near, far := 0, 0
	for i := range cands {
		if dist(cands[i]) < dist(cands[near]) {
			near = i
		}
		if dist(cands[i]) > dist(cands[far]) {
			far = i
		}
	}
	var picked []ocRouteEditSpec
	seenIdx := map[int]bool{}
	for _, idx := range []int{near, far, len(cands) / 3, 2 * len(cands) / 3} {
		if seenIdx[idx] || len(picked) >= ocRouteMaxSecondPerFirst {
			continue
		}
		seenIdx[idx] = true
		picked = append(picked, cands[idx])
	}
	return picked
}

// ocRouteRunTwo applies edit1 and then edit2 through one route and walks
// the result; edit2 is in coordinates of the text after edit1. ok is
// false when the parse itself failed. A panic is returned in panicMsg
// (naming the route) instead of being hidden.
func ocRouteRunTwo(lang *gts.Language, src []byte, edit1, edit2 gts.InputEdit, overlay bool) (recs []ocRouteRec, ok bool, panicMsg string) {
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
		w.Edit(edit1)
		w.Edit(edit2)
		ocRouteWalk(w.RootNode(), lang, "r", &recs)
	} else {
		_ = tr.RootNode()
		tr.Edit(edit1)
		tr.Edit(edit2)
		ocRouteWalk(tr.RootNode(), lang, "r", &recs)
	}
	return recs, true, ""
}

func ocRouteCompareAllTwoEdits() ocRouteTwoSummary {
	var sum ocRouteTwoSummary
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
		// Boundaries: visible node starts and ends, as in the
		// single-edit comparison.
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
		for _, b := range bs {
			for _, sp1 := range ocRouteSpecs(src, b) {
				src1 := ocRouteApplySpec(src, sp1)
				edit1 := ocRouteEdit(src, sp1.start, sp1.oldEnd, sp1.repl)
				seconds := ocRoutePickSecondSpecs(ocRouteSecondSpecs(src1, bs, sp1), sp1)
				for _, sp2 := range seconds {
					edit2 := ocRouteEdit(src1, sp2.start, sp2.oldEnd, sp2.repl)
					a, okA, panicA := ocRouteRunTwo(lang, src, edit1, edit2, false)
					if panicA != "" {
						sum.failure = fmt.Sprintf("language %s edits %s [%d,%d)->%q then %s [%d,%d)->%q: %s", entry.Name, sp1.kind, sp1.start, sp1.oldEnd, sp1.repl, sp2.kind, sp2.start, sp2.oldEnd, sp2.repl, panicA)
						return sum
					}
					o, okO, panicO := ocRouteRunTwo(lang, src, edit1, edit2, true)
					if panicO != "" {
						sum.failure = fmt.Sprintf("language %s edits %s [%d,%d)->%q then %s [%d,%d)->%q: %s", entry.Name, sp1.kind, sp1.start, sp1.oldEnd, sp1.repl, sp2.kind, sp2.start, sp2.oldEnd, sp2.repl, panicO)
						return sum
					}
					if !okA || !okO {
						continue
					}
					sum.sequences++
					seqOver, seqUnder, seqRange := 0, 0, 0
					differing := false
					firstDiff := ""
					if len(a) != len(o) {
						differing = true
						d := len(a) - len(o)
						if d < 0 {
							d = -d
						}
						seqRange += d
						firstDiff = fmt.Sprintf("node count core=%d overlay=%d", len(a), len(o))
					} else {
						for i := range a {
							if a[i] == o[i] {
								continue
							}
							differing = true
							if firstDiff == "" {
								firstDiff = fmt.Sprintf("node %s %q core[%d,%d) ch=%t overlay[%d,%d) ch=%t", a[i].path, a[i].typ, a[i].start, a[i].end, a[i].changes, o[i].start, o[i].end, o[i].changes)
							}
							// A range difference takes precedence
							// over a mark difference; a type or
							// path difference at the same index is
							// structural and is counted with the
							// range differences so it fails
							// instead of passing as a mark diff.
							switch {
							case a[i].start != o[i].start || a[i].end != o[i].end || a[i].typ != o[i].typ || a[i].path != o[i].path:
								seqRange++
							case o[i].changes && !a[i].changes:
								seqOver++
							case a[i].changes && !o[i].changes:
								seqUnder++
							default:
								seqRange++
							}
						}
					}
					sum.overMarks += seqOver
					sum.underMarks += seqUnder
					sum.rangeDiffs += seqRange
					if differing {
						sum.differingSequences++
						serious := seqUnder+seqRange > 0
						if len(sum.examples) < 5 || (serious && len(sum.seriousExamples) < 5) {
							ex := fmt.Sprintf("language %s text %q edit1 %s [%d,%d)->%q edit2 %s [%d,%d)->%q %s (over %d, under %d, range %d)", entry.Name, string(src), sp1.kind, sp1.start, sp1.oldEnd, sp1.repl, sp2.kind, sp2.start, sp2.oldEnd, sp2.repl, firstDiff, seqOver, seqUnder, seqRange)
							if len(sum.examples) < 5 {
								sum.examples = append(sum.examples, ex)
							}
							if serious && len(sum.seriousExamples) < 5 {
								sum.seriousExamples = append(sum.seriousExamples, ex)
							}
						}
					}
				}
			}
		}
	}
	return sum
}

// TestTreeEditOverlayRouteMatchesCoreRouteTwoEdits extends the
// single-edit route comparison to sequences of two edits: for each
// grammar and each first edit the single-edit test generates, the
// first edit is applied to both routes and then a bounded number of
// second edits (generated on the intermediate text) are applied and
// compared. Over-marks on the second edit are the documented fallback
// limit and do not fail; under-marks and range differences do. Edit2
// offsets in the examples are in intermediate-text coordinates.
func TestTreeEditOverlayRouteMatchesCoreRouteTwoEdits(t *testing.T) {
	done := make(chan ocRouteTwoSummary, 1)
	go func() {
		done <- ocRouteCompareAllTwoEdits()
	}()
	var sum ocRouteTwoSummary
	select {
	case sum = <-done:
	case <-time.After(120 * time.Second):
		t.Fatalf("deadline exceeded after 120s comparing the overlay and core Tree.Edit routes over two edits")
	}
	t.Logf("two-edit sequences: %d differing of %d across %d languages (over-marks %d, under-marks %d, range differences %d)", sum.differingSequences, sum.sequences, sum.langsCompared, sum.overMarks, sum.underMarks, sum.rangeDiffs)
	for _, ex := range sum.examples {
		t.Logf("two-edit differing sequence: %s", ex)
	}
	if sum.failure != "" {
		t.Fatalf("%s (after %d languages, %d sequences compared)", sum.failure, sum.langsCompared, sum.sequences)
	}
	if sum.langsCompared < 150 {
		t.Fatalf("compared only %d languages, want at least 150 (sequences compared: %d)", sum.langsCompared, sum.sequences)
	}
	if sum.sequences < 6000 {
		t.Fatalf("compared only %d two-edit sequences across %d languages, want at least 6000", sum.sequences, sum.langsCompared)
	}
	if sum.underMarks > 0 || sum.rangeDiffs > 0 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "overlay and core Tree.Edit routes differ on two-edit sequences with %d under-marks and %d range differences (%d differing sequences of %d compared across %d languages, %d over-marks):\n", sum.underMarks, sum.rangeDiffs, sum.differingSequences, sum.sequences, sum.langsCompared, sum.overMarks)
		for _, ex := range sum.seriousExamples {
			fmt.Fprintf(&sb, "  %s\n", ex)
		}
		t.Fatalf("%s", sb.String())
	}
}
