package overlay

import (
	"bytes"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// Independent checker for structuralChangedRanges (contract item 1).
// Nothing below calls helpers from structdiff.go: records are
// collected with a plain full walk of both trees and the item-1
// statement is asserted directly on those records.

type sdRecord struct {
	symbol     gotreesitter.Symbol
	named      bool
	missing    bool
	extra      bool
	isError    bool
	childCount int
	start      uint32
	end        uint32
	parentFrom uint32
	parentTo   uint32
	parentIdx  int
	hasParent  bool
	childIndex int
}

func sdPointAt(b []byte) gotreesitter.Point {
	pt := gotreesitter.Point{}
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

func sdCollect(root *gotreesitter.Node) []sdRecord {
	var out []sdRecord
	if root == nil {
		return out
	}
	type item struct {
		node                 *gotreesitter.Node
		parentFrom, parentTo uint32
		parentIdx            int
		hasParent            bool
		childIndex           int
	}
	stack := []item{{node: root, parentIdx: -1}}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := it.node
		idx := len(out)
		out = append(out, sdRecord{
			symbol:     n.Symbol(),
			named:      n.IsNamed(),
			missing:    n.IsMissing(),
			extra:      n.IsExtra(),
			isError:    n.IsError(),
			childCount: n.ChildCount(),
			start:      n.StartByte(),
			end:        n.EndByte(),
			parentFrom: it.parentFrom,
			parentTo:   it.parentTo,
			parentIdx:  it.parentIdx,
			hasParent:  it.hasParent,
			childIndex: it.childIndex,
		})
		for i := n.ChildCount() - 1; i >= 0; i-- {
			child := n.Child(i)
			if child == nil {
				continue
			}
			stack = append(stack, item{
				node:       child,
				parentFrom: n.StartByte(),
				parentTo:   n.EndByte(),
				parentIdx:  idx,
				hasParent:  true,
				childIndex: i,
			})
		}
	}
	return out
}

// sdMapBackStart moves a new start-edge position back to the old
// source: subtract the size change of every hunk ending at or
// before it; a position inside a hunk maps linearly from its
// start, clamped to the hunk's old span (a growing hunk's linear
// image would otherwise overshoot past the old end and coincide
// with a post-hunk old edge).
func sdMapBackStart(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p < h.newStart {
			return p - shift
		}
		if h.newEnd <= p {
			shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
			continue
		}
		v := h.start + (p - h.newStart)
		if v > h.oldEnd {
			v = h.oldEnd
		}
		return v
	}
	return p - shift
}

// sdMapBackEnd moves a new end-edge position back to the old
// source: a position at a hunk's new start stays before the hunk,
// a position at or inside its new end maps to the hunk's old end;
// a position strictly inside maps linearly, clamped to the old
// span as in sdMapBackStart.
func sdMapBackEnd(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p <= h.newStart {
			return p - shift
		}
		if p <= h.newEnd {
			if p == h.newEnd {
				return h.oldEnd
			}
			v := h.start + (p - h.newStart)
			if v > h.oldEnd {
				v = h.oldEnd
			}
			return v
		}
		shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
	}
	return p - shift
}

// sdMapFwdStart moves an old start-edge position forward into the
// new source: add the size change of every hunk before it; a
// position at a pure insertion point is the first position after
// the inserted text; a position at a hunk's old end is its new end.
func sdMapFwdStart(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p < h.start {
			return p + shift
		}
		if p == h.oldEnd {
			return h.newEnd
		}
		if p < h.oldEnd {
			v := h.newStart + (p - h.start)
			if v > h.newEnd {
				v = h.newEnd
			}
			return v
		}
		shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
	}
	return p + shift
}

// sdMapFwdEnd moves an old end-edge position forward into the new
// source: a position at a hunk's old start stays before the hunk,
// a position at or inside its old end maps to the hunk's new end
// (or linearly inside it).
func sdMapFwdEnd(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p < h.start {
			return p + shift
		}
		if p == h.start {
			return h.newStart
		}
		if p == h.oldEnd {
			return h.newEnd
		}
		if p < h.oldEnd {
			v := h.newStart + (p - h.start)
			if v > h.newEnd {
				v = h.newEnd
			}
			return v
		}
		shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
	}
	return p + shift
}

// sdOutside reports whether [start,end] (closed, so a zero-width
// node at a range edge touches it) touches no returned range.
func sdOutside(start, end uint32, ranges []gotreesitter.Range) bool {
	for _, r := range ranges {
		if start <= r.EndByte && r.StartByte <= end {
			return false
		}
	}
	return true
}

func sdAssertWellFormed(t *testing.T, ranges []gotreesitter.Range, newSource []byte) {
	t.Helper()
	for i, r := range ranges {
		if r.StartByte > r.EndByte || int(r.EndByte) > len(newSource) {
			t.Fatalf("range %d %v is outside the new source (%d bytes)", i, r, len(newSource))
		}
		if want := sdPointAt(newSource[:r.StartByte]); r.StartPoint != want {
			t.Fatalf("range %d %v has StartPoint %v, want %v for byte %d", i, r, r.StartPoint, want, r.StartByte)
		}
		if want := sdPointAt(newSource[:r.EndByte]); r.EndPoint != want {
			t.Fatalf("range %d %v has EndPoint %v, want %v for byte %d", i, r, r.EndPoint, want, r.EndByte)
		}
		if i > 0 && r.StartByte <= ranges[i-1].EndByte {
			t.Fatalf("ranges not sorted/merged at %d: %v", i, ranges)
		}
	}
}

func sdAssertHunksCovered(t *testing.T, ranges []gotreesitter.Range, hunks []hunk) {
	t.Helper()
	coversByte := func(pos int) bool {
		for _, r := range ranges {
			if int(r.StartByte) <= pos && pos < int(r.EndByte) {
				return true
			}
		}
		return false
	}
	coversPoint := func(pos int) bool {
		for _, r := range ranges {
			if int(r.StartByte) <= pos && pos <= int(r.EndByte) {
				return true
			}
		}
		return false
	}
	for _, h := range hunks {
		if h.newStart == h.newEnd {
			if !coversPoint(h.newStart) {
				t.Fatalf("pure deletion at %d is in no range: %v", h.newStart, ranges)
			}
			continue
		}
		for pos := h.newStart; pos < h.newEnd; pos++ {
			if !coversByte(pos) {
				t.Fatalf("changed byte %d is in no range: ranges %v", pos, ranges)
			}
		}
	}
}

// sdAssertSound asserts contract items 1, 2 and 4 for one pair,
// using only the collected records. The signature is kept for the
// callers in lineage_sound_test.go; sdAssertSoundCounted also
// returns how many new-tree and old-tree nodes were examined
// (lay wholly outside the returned ranges) out of each tree's
// total node count.
func sdAssertSound(t *testing.T, ranges []gotreesitter.Range, oldTree, newTree *gotreesitter.Tree, hunks []hunk, newSource []byte) {
	t.Helper()
	_, _, _, _ = sdAssertSoundCounted(t, ranges, oldTree, newTree, hunks, newSource)
}

// sdAssertSoundCounted is the independent contract checker. It
// follows the path from the root: the two roots are counterparts,
// and a node's counterpart must be a child of its parent's
// counterpart. Children of a paired parent are aligned by
// forward-mapped start position (computed here, not by
// structdiff.go): an old child whose mapped start equals a new
// child's start pairs with it when their mapped ranges agree, or
// when they have the same symbol and flags (an edge-differing
// pair); a one-child lookahead pairs an exact match past an
// inserted or removed sibling at the same start. A new child with
// no paired old child must be covered by the ranges. Every new
// node wholly outside the ranges is examined and must match its
// paired old node exactly: same symbol, flags and child count,
// and a byte range equal to its range moved back through the
// hunks. Symmetrically, every old node whose forward image
// (clamped mapping, sdMapFwdStart/sdMapFwdEnd) touches no range
// is examined and must have a counterpart under its parent's
// counterpart with the same symbol, flags and child count and a
// range equal to that forward image; an old node with no
// counterpart (an edge-differing pair fails the exact "mapped
// range" test above) must have its forward image touching a
// returned range. A leaf check applies the same rule to leaves:
// a leaf with no counterpart must lie in or touch a range.
// There is no child-index requirement. A whole-document result
// examines almost nothing, which the generated-pair test rejects
// by counting.
//
// sdCheckBothSides is the same checker without t.Fatalf: it
// returns the counts and the first failure as a string (empty on
// success), so a probe can report many failing pairs at once.
func sdAssertSoundCounted(t *testing.T, ranges []gotreesitter.Range, oldTree, newTree *gotreesitter.Tree, hunks []hunk, newSource []byte) (int, int, int, int) {
	t.Helper()
	sdAssertWellFormed(t, ranges, newSource)
	sdAssertHunksCovered(t, ranges, hunks)
	newExamined, newTotal, oldExamined, oldTotal, fail := sdCheckBothSides(ranges, oldTree, newTree, hunks, newSource)
	if fail != "" {
		t.Fatalf("%s", fail)
	}
	return newExamined, newTotal, oldExamined, oldTotal
}

func sdCheckBothSides(ranges []gotreesitter.Range, oldTree, newTree *gotreesitter.Tree, hunks []hunk, newSource []byte) (int, int, int, int, string) {
	oldRecs := sdCollect(oldTree.RootNode())
	newRecs := sdCollect(newTree.RootNode())
	if len(newRecs) == 0 || len(oldRecs) == 0 {
		return 0, len(newRecs), 0, len(oldRecs), ""
	}
	oldChildren := make([][]int, len(oldRecs))
	for i, r := range oldRecs {
		if r.parentIdx >= 0 {
			oldChildren[r.parentIdx] = append(oldChildren[r.parentIdx], i)
		}
	}
	newChildren := make([][]int, len(newRecs))
	for i, r := range newRecs {
		if r.parentIdx >= 0 {
			newChildren[r.parentIdx] = append(newChildren[r.parentIdx], i)
		}
	}
	sameKind := func(o, n sdRecord) bool {
		return o.symbol == n.symbol && o.named == n.named && o.missing == n.missing &&
			o.extra == n.extra && o.isError == n.isError
	}
	exactRange := func(o, n sdRecord) bool {
		return sameKind(o, n) &&
			int(o.start) == sdMapBackStart(hunks, int(n.start)) &&
			int(o.end) == sdMapBackEnd(hunks, int(n.end))
	}
	examined := 0
	newPair := make(map[int]int, len(newRecs))
	oldPair := make(map[int]int, len(oldRecs))
	var oldOnlyRoots []int
	type sdCheckPair struct {
		nIdx int
		oIdx int // -1: no counterpart under the parent's counterpart
	}
	stack := []sdCheckPair{{nIdx: 0, oIdx: 0}}
	for len(stack) > 0 {
		pr := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := newRecs[pr.nIdx]
		newPair[pr.nIdx] = pr.oIdx
		if pr.oIdx >= 0 {
			oldPair[pr.oIdx] = pr.nIdx
		}
		if sdOutside(n.start, n.end, ranges) {
			examined++
			mappedStart := sdMapBackStart(hunks, int(n.start))
			mappedEnd := sdMapBackEnd(hunks, int(n.end))
			if pr.oIdx < 0 {
				return examined, len(newRecs), 0, len(oldRecs), fmt.Sprintf("structdiff soundness: new node symbol=%d flags(named=%v missing=%v extra=%v error=%v) children=%d range=[%d,%d) has no counterpart under its parent's counterpart (mapped old range [%d,%d)); ranges=%v hunks=%v",
					n.symbol, n.named, n.missing, n.extra, n.isError, n.childCount,
					n.start, n.end, mappedStart, mappedEnd, ranges, hunks)
			}
			o := oldRecs[pr.oIdx]
			if !sameKind(o, n) || o.childCount != n.childCount ||
				int(o.start) != mappedStart || int(o.end) != mappedEnd {
				return examined, len(newRecs), 0, len(oldRecs), fmt.Sprintf("structdiff soundness: new node symbol=%d flags(named=%v missing=%v extra=%v error=%v) children=%d range=[%d,%d) counterpart under its parent's counterpart is symbol=%d flags(named=%v missing=%v extra=%v error=%v) children=%d range=[%d,%d) (mapped old range [%d,%d)); ranges=%v hunks=%v",
					n.symbol, n.named, n.missing, n.extra, n.isError, n.childCount,
					n.start, n.end,
					o.symbol, o.named, o.missing, o.extra, o.isError, o.childCount,
					o.start, o.end, mappedStart, mappedEnd, ranges, hunks)
			}
		}
		var oldKids []int
		if pr.oIdx >= 0 {
			oldKids = oldChildren[pr.oIdx]
		}
		newKids := newChildren[pr.nIdx]
		i, j := 0, 0
		for i < len(oldKids) && j < len(newKids) {
			oi := oldKids[i]
			nj := newKids[j]
			o := oldRecs[oi]
			nc := newRecs[nj]
			oldFwdStart := sdMapFwdStart(hunks, int(o.start))
			if oldFwdStart < int(nc.start) {
				// Old child with no new counterpart (removed).
				oldOnlyRoots = append(oldOnlyRoots, oi)
				i++
				continue
			}
			if oldFwdStart > int(nc.start) {
				// New child with no old counterpart (inserted).
				stack = append(stack, sdCheckPair{nIdx: nj, oIdx: -1})
				j++
				continue
			}
			// Equal forward-mapped starts. A zero-width child
			// sharing its start with a non-empty sibling is not
			// that sibling's counterpart.
			if (o.start == o.end) != (nc.start == nc.end) {
				if o.start == o.end {
					oldOnlyRoots = append(oldOnlyRoots, oi)
					i++
				} else {
					stack = append(stack, sdCheckPair{nIdx: nj, oIdx: -1})
					j++
				}
				continue
			}
			if exactRange(o, nc) {
				stack = append(stack, sdCheckPair{nIdx: nj, oIdx: oi})
				i++
				j++
				continue
			}
			// Look one child ahead on each side for an exact
			// match past an inserted or removed sibling.
			if j+1 < len(newKids) && exactRange(o, newRecs[newKids[j+1]]) {
				stack = append(stack, sdCheckPair{nIdx: nj, oIdx: -1})
				j++
				continue
			}
			if i+1 < len(oldKids) && exactRange(oldRecs[oldKids[i+1]], nc) {
				oldOnlyRoots = append(oldOnlyRoots, oi)
				i++
				continue
			}
			if sameKind(o, nc) &&
				(sdMapBackStart(hunks, int(nc.start)) == int(o.start) ||
					sdMapBackEnd(hunks, int(nc.end)) == int(o.end)) {
				// Edge-differing pair: counterpart by symbol
				// and flags under the parent's counterpart, its
				// mapped range agreeing at one edge.
				stack = append(stack, sdCheckPair{nIdx: nj, oIdx: oi})
				i++
				j++
				continue
			}
			stack = append(stack, sdCheckPair{nIdx: nj, oIdx: -1})
			oldOnlyRoots = append(oldOnlyRoots, oi)
			i++
			j++
		}
		for ; i < len(oldKids); i++ {
			oldOnlyRoots = append(oldOnlyRoots, oldKids[i])
		}
		for ; j < len(newKids); j++ {
			stack = append(stack, sdCheckPair{nIdx: newKids[j], oIdx: -1})
		}
	}
	// Expand old-only roots: every descendant of an old node with
	// no counterpart also has no counterpart.
	oldStack := append([]int(nil), oldOnlyRoots...)
	for len(oldStack) > 0 {
		idx := oldStack[len(oldStack)-1]
		oldStack = oldStack[:len(oldStack)-1]
		if _, seen := oldPair[idx]; seen {
			continue
		}
		oldPair[idx] = -1
		oldStack = append(oldStack, oldChildren[idx]...)
	}
	fwdImage := func(o sdRecord) (int, int, bool) {
		fs := sdMapFwdStart(hunks, int(o.start))
		fe := sdMapFwdEnd(hunks, int(o.end))
		if fe < fs {
			// Zero-width node at a pure insertion point: start
			// edge maps past the end edge (see sdMapFwdStart).
			// byteRangeAt collapses this to the start edge.
			fe = fs
		}
		if fs < 0 || fe < fs || fe > len(newSource) {
			return fs, fe, false
		}
		return fs, fe, true
	}
	// Old-side examined check, symmetric to the new side above.
	oldExamined := 0
	for oi, o := range oldRecs {
		fs, fe, ok := fwdImage(o)
		if !ok {
			continue
		}
		if !sdOutside(uint32(fs), uint32(fe), ranges) {
			continue
		}
		oldExamined++
		ni, paired := oldPair[oi]
		if !paired || ni < 0 {
			return examined, len(newRecs), oldExamined, len(oldRecs), fmt.Sprintf("structdiff soundness (old side): old node symbol=%d flags(named=%v missing=%v extra=%v error=%v) children=%d range=[%d,%d) forward image [%d,%d) has no counterpart under its parent's counterpart; ranges=%v hunks=%v",
				o.symbol, o.named, o.missing, o.extra, o.isError, o.childCount,
				o.start, o.end, fs, fe, ranges, hunks)
		}
		n := newRecs[ni]
		if !sameKind(o, n) || o.childCount != n.childCount ||
			int(n.start) != fs || int(n.end) != fe {
			return examined, len(newRecs), oldExamined, len(oldRecs), fmt.Sprintf("structdiff soundness (old side): old node symbol=%d flags(named=%v missing=%v extra=%v error=%v) children=%d range=[%d,%d) forward image [%d,%d) counterpart under its parent's counterpart is symbol=%d flags(named=%v missing=%v extra=%v error=%v) children=%d range=[%d,%d); ranges=%v hunks=%v",
				o.symbol, o.named, o.missing, o.extra, o.isError, o.childCount,
				o.start, o.end, fs, fe,
				n.symbol, n.named, n.missing, n.extra, n.isError, n.childCount,
				n.start, n.end, ranges, hunks)
		}
	}
	// Leaf check: a leaf with no counterpart must lie in or touch
	// a returned range (new leaf: its own range; old leaf: its
	// forward image).
	for ni, n := range newRecs {
		if n.childCount != 0 {
			continue
		}
		if oi, paired := newPair[ni]; paired && oi >= 0 {
			continue
		}
		if sdOutside(n.start, n.end, ranges) {
			return examined, len(newRecs), oldExamined, len(oldRecs), fmt.Sprintf("structdiff soundness (leaf check): new leaf symbol=%d flags(named=%v missing=%v extra=%v error=%v) range=[%d,%d) has no counterpart and lies outside the ranges; ranges=%v hunks=%v",
				n.symbol, n.named, n.missing, n.extra, n.isError,
				n.start, n.end, ranges, hunks)
		}
	}
	for oi, o := range oldRecs {
		if o.childCount != 0 {
			continue
		}
		if ni, paired := oldPair[oi]; paired && ni >= 0 {
			continue
		}
		fs, fe, ok := fwdImage(o)
		if !ok {
			continue
		}
		if sdOutside(uint32(fs), uint32(fe), ranges) {
			return examined, len(newRecs), oldExamined, len(oldRecs), fmt.Sprintf("structdiff soundness (leaf check): old leaf symbol=%d flags(named=%v missing=%v extra=%v error=%v) range=[%d,%d) forward image [%d,%d) has no counterpart and lies outside the ranges; ranges=%v hunks=%v",
				o.symbol, o.named, o.missing, o.extra, o.isError,
				o.start, o.end, fs, fe, ranges, hunks)
		}
	}
	return examined, len(newRecs), oldExamined, len(oldRecs), ""
}

func sdParse(t testing.TB, lang *gotreesitter.Language, source []byte) *gotreesitter.Tree {
	t.Helper()
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatalf("parse returned a nil tree or root")
	}
	return tree
}

// sdRunPair parses both sources fresh, calls structuralChangedRanges
// with spanEdits hunks, and asserts soundness. It returns the ranges.
func sdRunPair(t *testing.T, lang *gotreesitter.Language, oldSource, newSource []byte) []gotreesitter.Range {
	t.Helper()
	ranges, _, _, _, _ := sdRunPairCounted(t, lang, oldSource, newSource)
	return ranges
}

// sdRunPairCounted is sdRunPair plus the checker's examined-node
// counts (new side, then old side) and each tree's total node
// count.
func sdRunPairCounted(t *testing.T, lang *gotreesitter.Language, oldSource, newSource []byte) ([]gotreesitter.Range, int, int, int, int) {
	t.Helper()
	oldTree := sdParse(t, lang, oldSource)
	defer oldTree.Release()
	newTree := sdParse(t, lang, newSource)
	defer newTree.Release()
	hunks, _ := spanEditsChecked(oldSource, newSource)
	ranges := structuralChangedRanges(oldTree, newTree, oldSource, newSource, hunks)
	newExamined, newTotal, oldExamined, oldTotal := sdAssertSoundCounted(t, ranges, oldTree, newTree, hunks, newSource)
	return ranges, newExamined, newTotal, oldExamined, oldTotal
}

func sdCheckDeadline(t *testing.T, deadline time.Time, what string) {
	t.Helper()
	if time.Now().After(deadline) {
		t.Fatalf("%s: deadline exceeded before %s", t.Name(), what)
	}
}

type sdExplicitCfg struct {
	name      string
	lang      *gotreesitter.Language
	small     string
	topInsert string
	eofInsert string
	wsOld     string
	wsNew     string
	utfOld    string
	utfNew    string
	errText   string
}

func sdTrimNL(s string) string { return strings.TrimSuffix(s, "\n") }

func sdCRLF(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func sdExplicitCfgs() []sdExplicitCfg {
	return []sdExplicitCfg{
		{
			name:      "go",
			lang:      grammars.GoLanguage(),
			small:     "package p\n\nvar answer = 42\n\nfunc hello(name string) string {\n\treturn \"hello \" + name\n}\n",
			topInsert: "// generated at top\n",
			eofInsert: "\n// tail\n",
			wsOld:     "package p\n\nvar x = 1\n",
			wsNew:     "package p\n\nvar x=1\n",
			utfOld:    "package p\n\nvar s = \"café\"\n",
			utfNew:    "package p\n\nvar s = \"caf☃é\"\n",
			errText:   "func broken( {\n",
		},
		{
			name:      "json",
			lang:      grammars.JsonLanguage(),
			small:     "{\n  \"answer\": 42,\n  \"hello\": \"world\"\n}\n",
			topInsert: " ",
			eofInsert: "\n",
			wsOld:     "{\"answer\": 42}\n",
			wsNew:     "{\"answer\":42}\n",
			utfOld:    "{\"s\": \"café\"}\n",
			utfNew:    "{\"s\": \"caf☃é\"}\n",
			errText:   "{\n",
		},
		{
			name:      "python",
			lang:      grammars.PythonLanguage(),
			small:     "answer = 42\n\ndef hello(name):\n    return \"hello \" + name\n",
			topInsert: "# generated at top\n",
			eofInsert: "\n# tail\n",
			wsOld:     "x = 1\n",
			wsNew:     "x=1\n",
			utfOld:    "s = \"café\"\n",
			utfNew:    "s = \"caf☃é\"\n",
			errText:   "def broken(:\n",
		},
		{
			name:      "javascript",
			lang:      grammars.JavascriptLanguage(),
			small:     "const answer = 42;\nfunction hello(name) {\n  return \"hello \" + name;\n}\n",
			topInsert: "// generated at top\n",
			eofInsert: "\n// tail\n",
			wsOld:     "let x = 1;\n",
			wsNew:     "let x=1;\n",
			utfOld:    "let s = \"café\";\n",
			utfNew:    "let s = \"caf☃é\";\n",
			errText:   "function broken( {\n",
		},
		{
			name:      "bash",
			lang:      grammars.BashLanguage(),
			small:     "answer=42\nhello() {\n  echo \"hello $1\"\n}\n",
			topInsert: "# generated at top\n",
			eofInsert: "\necho tail\n",
			wsOld:     "echo hi\n",
			wsNew:     "echohi\n",
			utfOld:    "echo café\n",
			utfNew:    "echo caf☃é\n",
			errText:   "if true; then\n",
		},
		{
			name:      "make",
			lang:      grammars.MakeLanguage(),
			small:     "CC := gcc\napp: main.o\n\t$(CC) -c main.c -o main.o\n\nanswer = 42\n",
			topInsert: "# generated at top\n",
			eofInsert: "\n# tail\n",
			wsOld:     "answer = 42\n",
			wsNew:     "answer=42\n",
			utfOld:    "label = café\n",
			utfNew:    "label = caf☃é\n",
			errText:   "]broken(\n",
		},
		{
			name:      "c",
			lang:      grammars.CLanguage(),
			small:     "static int answer = 42;\n\nint main(void) {\n\treturn answer;\n}\n",
			topInsert: "// generated at top\n",
			eofInsert: "\n// tail\n",
			wsOld:     "int x = 1;\n",
			wsNew:     "int x=1;\n",
			utfOld:    "static const char *s = \"café\";\n",
			utfNew:    "static const char *s = \"caf☃é\";\n",
			errText:   "int broken( {\n",
		},
		{
			name:      "rust",
			lang:      grammars.RustLanguage(),
			small:     "fn main() {\n\tlet answer = 42;\n\tlet doubled = answer + answer;\n}\n",
			topInsert: "// generated at top\n",
			eofInsert: "\n// tail\n",
			wsOld:     "const X: i32 = 1;\n",
			wsNew:     "const X:i32=1;\n",
			utfOld:    "const S: &str = \"café\";\n",
			utfNew:    "const S: &str = \"caf☃é\";\n",
			errText:   "fn broken( {\n",
		},
		{
			name:      "yaml",
			lang:      grammars.YamlLanguage(),
			small:     "answer: 42\nname: world\nitems:\n  - 1\n  - 2\n",
			topInsert: "# generated at top\n",
			eofInsert: "\n# tail\n",
			wsOld:     "answer: 42\n",
			wsNew:     "answer:42\n",
			utfOld:    "label: café\n",
			utfNew:    "label: caf☃é\n",
			errText:   "key: [unclosed\n",
		},
		{
			name:      "html",
			lang:      grammars.HtmlLanguage(),
			small:     "<!DOCTYPE html>\n<html>\n<head>\n<title>answer</title>\n</head>\n<body>\n<p>answer 42</p>\n</body>\n</html>\n",
			topInsert: "<!-- generated at top -->\n",
			eofInsert: "<!-- tail -->\n",
			wsOld:     "<p class = \"x\">hi</p>\n",
			wsNew:     "<p class=\"x\">hi</p>\n",
			utfOld:    "<p>café</p>\n",
			utfNew:    "<p>caf☃é</p>\n",
			errText:   "<div><span\n",
		},
	}
}

type sdCase struct {
	name string
	old  string
	new  string
}

func sdExplicitPairs(cfg sdExplicitCfg) []sdCase {
	small := cfg.small
	noNL := sdTrimNL(small)
	return []sdCase{
		{"empty-identical", "", ""},
		{"empty-to-small", "", small},
		{"small-to-empty", small, ""},
		{"no-final-newline-identical", noNL, noNL},
		{"no-final-newline-added", noNL, small},
		{"no-final-newline-edit", noNL, strings.Replace(noNL, "42", "43", 1)},
		{"byte0-insert", small, cfg.topInsert + small},
		{"byte0-delete-first-byte", small, small[1:]},
		{"eof-append", small, small + cfg.eofInsert},
		{"eof-delete-final-newline", small, noNL},
		{"whitespace-between-tokens-deleted", cfg.wsOld, cfg.wsNew},
		{"crlf-same-content", small, sdCRLF(small)},
		{"crlf-modified", sdCRLF(small), sdCRLF(cfg.topInsert + small)},
		{"utf8-edit", cfg.utfOld, cfg.utfNew},
		{"error-introduced", small, small + cfg.errText},
		{"error-removed", small + cfg.errText, small},
	}
}

// TestStructuralChangedRangesSoundExplicit runs the independent
// checker over a deterministic table (including an empty document
// and a document without a final newline for every language).
func TestStructuralChangedRangesSoundExplicit(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		sdSoundExplicitBody(t)
	})
}

func sdSoundExplicitBody(t *testing.T) {
	deadline := time.Now().Add(60 * time.Second)
	totalExamined, totalNodes := 0, 0
	totalOldExamined, totalOldNodes := 0, 0
	for _, cfg := range sdExplicitCfgs() {
		if cfg.lang == nil {
			t.Fatalf("%s grammar is not available", cfg.name)
		}
		pairs := 0
		nonempty := 0
		examinedLang, totalLang := 0, 0
		oldExaminedLang, oldTotalLang := 0, 0
		for _, c := range sdExplicitPairs(cfg) {
			sdCheckDeadline(t, deadline, c.name)
			ranges, examined, total, oldExamined, oldTotal := sdRunPairCounted(t, cfg.lang, []byte(c.old), []byte(c.new))
			examinedLang += examined
			totalLang += total
			oldExaminedLang += oldExamined
			oldTotalLang += oldTotal
			pairs++
			if len(ranges) > 0 {
				nonempty++
			}
			if c.old == c.new && ranges != nil {
				t.Fatalf("%s/%s: identical bytes and fresh trees gave %v, want nil", cfg.name, c.name, ranges)
			}
		}
		pct := 0.0
		if totalLang > 0 {
			pct = float64(examinedLang) * 100 / float64(totalLang)
		}
		oldPct := 0.0
		if oldTotalLang > 0 {
			oldPct = float64(oldExaminedLang) * 100 / float64(oldTotalLang)
		}
		t.Logf("structdiff explicit %s: pairs=%d nonempty=%d examined=%d/%d (%.1f%%) old-examined=%d/%d (%.1f%%)", cfg.name, pairs, nonempty, examinedLang, totalLang, pct, oldExaminedLang, oldTotalLang, oldPct)
		// Same examined-node floor as the generated test: at
		// least 30 percent of examined nodes per language, on
		// each side, and 30 percent in total across the table.
		if totalLang == 0 || examinedLang*100 < 30*totalLang {
			t.Fatalf("structdiff explicit %s: examined only %d of %d new-tree nodes (< 30 percent); ranges cover too much", cfg.name, examinedLang, totalLang)
		}
		if oldTotalLang == 0 || oldExaminedLang*100 < 30*oldTotalLang {
			t.Fatalf("structdiff explicit %s: examined only %d of %d old-tree nodes (< 30 percent); ranges cover too much", cfg.name, oldExaminedLang, oldTotalLang)
		}
		totalExamined += examinedLang
		totalNodes += totalLang
		totalOldExamined += oldExaminedLang
		totalOldNodes += oldTotalLang
	}
	if tot := totalNodes + totalOldNodes; tot == 0 || (totalExamined+totalOldExamined)*100 < 30*tot {
		t.Fatalf("structdiff explicit: examined only %d of %d nodes in total (< 30 percent); ranges cover too much", totalExamined+totalOldExamined, tot)
	}
	t.Logf("structdiff explicit total: examined=%d/%d old-examined=%d/%d", totalExamined, totalNodes, totalOldExamined, totalOldNodes)
}

type sdGenCfg struct {
	name      string
	lang      *gotreesitter.Language
	base      string
	topInsert string
	errorLine string
}

func sdGenCfgs() []sdGenCfg {
	return []sdGenCfg{
		{
			name:      "go",
			lang:      grammars.GoLanguage(),
			base:      "package p\n\nvar answer = 42\n\n// greeting\nfunc hello(name string) string {\n\tif name == \"\" {\n\t\treturn \"hello\"\n\t}\n\treturn \"hello \" + name\n}\n\nfunc add(a int, b int) int {\n\treturn a + b\n}\n",
			topInsert: "// generated at top\n",
			errorLine: "func broken( {\n",
		},
		{
			name:      "json",
			lang:      grammars.JsonLanguage(),
			base:      "{\n  \"name\": \"world\",\n  \"count\": 42,\n  \"items\": [\n    1,\n    2,\n    3\n  ],\n  \"nested\": {\n    \"flag\": true,\n    \"text\": \"hello\"\n  }\n}\n",
			topInsert: " ",
			errorLine: "{\n",
		},
		{
			name:      "python",
			lang:      grammars.PythonLanguage(),
			base:      "# greeting\ndef hello(name):\n    if name == \"\":\n        return \"hello\"\n    return \"hello \" + name\n\nanswer = 42\n\nclass Greeter:\n    def greet(self):\n        return hello(\"world\")\n",
			topInsert: "# generated at top\n",
			errorLine: "def broken(:\n",
		},
		{
			name:      "javascript",
			lang:      grammars.JavascriptLanguage(),
			base:      "const answer = 42;\nfunction hello(name) {\n  if (name === \"\") {\n    return \"hello\";\n  }\n  return \"hello \" + name;\n}\nclass Greeter {\n  greet() { return hello(\"world\"); }\n}\n",
			topInsert: "// generated at top\n",
			errorLine: "function broken( {\n",
		},
		{
			name:      "bash",
			lang:      grammars.BashLanguage(),
			base:      "#!/bin/sh\n# greeting\nanswer=42\nhello() {\n  name=$1\n  if [ -z \"$name\" ]; then\n    echo hello\n  else\n    echo \"hello $name\"\n  fi\n}\nhello world\n",
			topInsert: "# generated at top\n",
			errorLine: "if true; then\n",
		},
		{
			name:      "make",
			lang:      grammars.MakeLanguage(),
			base:      "CC := gcc\nCFLAGS := -O2 -Wall\n\napp: main.o util.o\n\t$(CC) main.o util.o -o app\n\nmain.o: main.c\n\t$(CC) $(CFLAGS) -c main.c\n\nutil.o: util.c\n\t$(CC) $(CFLAGS) -c util.c\n\nclean:\n\trm -f app main.o util.o\n",
			topInsert: "# generated at top\n",
			errorLine: "]broken(\n",
		},
		{
			name:      "c",
			lang:      grammars.CLanguage(),
			base:      "#include <stdio.h>\n\nstatic int answer = 42;\n\nstatic int hello(const char *name) {\n\tif (name == 0) {\n\t\treturn 1;\n\t}\n\tprintf(\"hello %s\\n\", name);\n\treturn 0;\n}\n\nint main(void) {\n\treturn hello(\"world\");\n}\n",
			topInsert: "// generated at top\n",
			errorLine: "int broken( {\n",
		},
		{
			name:      "rust",
			lang:      grammars.RustLanguage(),
			base:      "const ANSWER: i32 = 42;\n\nstruct Greeter;\n\nimpl Greeter {\n\tfn greet(&self, name: &str) {\n\t\tif name.is_empty() {\n\t\t\treturn;\n\t\t}\n\t\tprintln!(\"hello {}\", name);\n\t}\n}\n\nfn main() {\n\tlet greeter = Greeter;\n\tgreeter.greet(\"world\");\n}\n",
			topInsert: "// generated at top\n",
			errorLine: "fn broken( {\n",
		},
		{
			name:      "yaml",
			lang:      grammars.YamlLanguage(),
			base:      "name: world\ncount: 42\nitems:\n  - one\n  - two\n  - three\nnested:\n  flag: true\n  text: hello\n  values:\n    - 1\n    - 2\n",
			topInsert: "# generated at top\n",
			errorLine: "broken: [unclosed\n",
		},
		{
			name:      "html",
			lang:      grammars.HtmlLanguage(),
			base:      "<!DOCTYPE html>\n<html>\n<head>\n<title>greeting</title>\n</head>\n<body>\n<h1>hello</h1>\n<p class=\"intro\">answer 42</p>\n<ul>\n<li>one</li>\n<li>two</li>\n</ul>\n</body>\n</html>\n",
			topInsert: "<!-- generated at top -->\n",
			errorLine: "<div><span\n",
		},
	}
}

func sdInsertLine(cfg sdGenCfg, i int) string {
	switch cfg.name {
	case "go":
		return fmt.Sprintf("var generated%d = %d", i, i)
	case "json":
		return ""
	case "python":
		return fmt.Sprintf("generated%d = %d", i, i)
	case "javascript":
		return fmt.Sprintf("const generated%d = %d;", i, i)
	case "bash":
		return fmt.Sprintf("generated%d=%d", i, i)
	case "make":
		return fmt.Sprintf("generated%d = %d", i, i)
	case "c":
		return fmt.Sprintf("static int generated%d = %d;", i, i)
	case "rust":
		return fmt.Sprintf("const GENERATED%d: i32 = %d;", i, i)
	case "yaml":
		return fmt.Sprintf("generated%d: %d", i, i)
	case "html":
		return fmt.Sprintf("<p>generated%d</p>", i)
	}
	return ""
}

func sdJoinLines(lines []string, sep string, trailing bool) string {
	s := strings.Join(lines, sep)
	if trailing {
		s += sep
	}
	return s
}

// sdGeneratedPair builds one generated old/new pair. op covers line
// insert (0), delete (1), replace (2), duplicate (3), whitespace
// deletion between tokens (4), edit at byte 0 (5), edit at EOF (6),
// CRLF line ends (7), multi-byte UTF-8 (8), syntax error introduced
// (9) and removed (10).
func sdGeneratedPair(rng *rand.Rand, cfg sdGenCfg, i, op int) (string, string) {
	noNL := i%5 == 4
	lines := strings.Split(sdTrimNL(cfg.base), "\n")
	joined := sdJoinLines(lines, "\n", !noNL)
	insertLine := sdInsertLine(cfg, i)
	clone := func(in []string) []string { return append([]string(nil), in...) }
	switch op {
	case 0: // line insert
		idx := rng.Intn(len(lines) + 1)
		nl := clone(lines)
		nl = append(nl, "")
		copy(nl[idx+1:], nl[idx:])
		nl[idx] = insertLine
		return joined, sdJoinLines(nl, "\n", !noNL)
	case 1: // line delete
		if len(lines) <= 1 {
			return joined, joined
		}
		idx := rng.Intn(len(lines))
		nl := append(clone(lines)[:idx], lines[idx+1:]...)
		return joined, sdJoinLines(nl, "\n", !noNL)
	case 2: // line replace
		idx := rng.Intn(len(lines))
		nl := clone(lines)
		nl[idx] = insertLine
		return joined, sdJoinLines(nl, "\n", !noNL)
	case 3: // line duplicate
		idx := rng.Intn(len(lines))
		nl := clone(lines)
		nl = append(nl, "")
		copy(nl[idx+2:], nl[idx+1:])
		nl[idx+1] = lines[idx]
		return joined, sdJoinLines(nl, "\n", !noNL)
	case 4: // delete one whitespace byte between tokens
		var cand []int
		for li, line := range lines {
			if strings.Contains(line, " ") {
				cand = append(cand, li)
			}
		}
		if len(cand) == 0 {
			return joined, joined
		}
		li := cand[rng.Intn(len(cand))]
		line := lines[li]
		var spaces []int
		for pos := 0; pos < len(line); pos++ {
			if line[pos] == ' ' {
				spaces = append(spaces, pos)
			}
		}
		pos := spaces[rng.Intn(len(spaces))]
		nl := clone(lines)
		nl[li] = line[:pos] + line[pos+1:]
		return joined, sdJoinLines(nl, "\n", !noNL)
	case 5: // edit at byte 0
		return joined, cfg.topInsert + joined
	case 6: // edit at end of file
		sep := ""
		if !strings.HasSuffix(joined, "\n") {
			sep = "\n"
		}
		return joined, joined + sep + insertLine + "\n"
	case 7: // CRLF line ends, plus one replaced line
		idx := rng.Intn(len(lines))
		nl := clone(lines)
		nl[idx] = insertLine
		old := strings.ReplaceAll(joined, "\n", "\r\n")
		newText := strings.ReplaceAll(sdJoinLines(nl, "\n", !noNL), "\n", "\r\n")
		return old, newText
	case 8: // multi-byte UTF-8
		var cand []int
		for li, line := range lines {
			if strings.Contains(line, "\"") {
				cand = append(cand, li)
			}
		}
		nl := clone(lines)
		if len(cand) > 0 {
			li := cand[rng.Intn(len(cand))]
			pos := strings.Index(nl[li], "\"") + 1
			nl[li] = nl[li][:pos] + "é☃" + nl[li][pos:]
		} else {
			li := rng.Intn(len(nl))
			nl[li] += " é☃"
		}
		return joined, sdJoinLines(nl, "\n", !noNL)
	case 9: // introduce a syntax error
		idx := rng.Intn(len(lines) + 1)
		nl := clone(lines)
		nl = append(nl, "")
		copy(nl[idx+1:], nl[idx:])
		nl[idx] = sdTrimNL(cfg.errorLine)
		return joined, sdJoinLines(nl, "\n", !noNL)
	case 10: // remove a syntax error (error text is the old version)
		old := joined
		if !strings.HasSuffix(old, "\n") {
			old += "\n"
		}
		old += cfg.errorLine
		return old, joined
	}
	return joined, joined
}

// TestStructuralChangedRangesSoundGenerated runs the independent
// checker (new side, old side and leaf check) on generated
// fresh-parse pairs across ten languages (80 pairs per language
// per seed set, three seed sets, 2400 in total). Per language it
// asserts that at least 30 percent of each tree's nodes were
// examined (lay wholly outside the returned ranges), so a result
// that covers everything cannot pass.
func TestStructuralChangedRangesSoundGenerated(t *testing.T) {
	linRunWithDeadline(t, 300*time.Second, func(t *testing.T) {
		sdSoundGeneratedBody(t)
	})
}

func sdSoundGeneratedBody(t *testing.T) {
	deadline := time.Now().Add(240 * time.Second)
	const perLang = 80
	// Three seed sets per language (9100, 9200, 9300 + language index).
	seedBases := []int64{9100, 9200, 9300}
	totalPairs, totalNonempty := 0, 0
	for ci, cfg := range sdGenCfgs() {
		if cfg.lang == nil {
			t.Fatalf("%s grammar is not available", cfg.name)
		}
		pairs, nonempty := 0, 0
		examinedLang, totalLang := 0, 0
		oldExaminedLang, oldTotalLang := 0, 0
		for _, seedBase := range seedBases {
			rng := rand.New(rand.NewSource(seedBase + int64(ci)))
			for i := 0; i < perLang; i++ {
				sdCheckDeadline(t, deadline, fmt.Sprintf("%s seed %d pair %d", cfg.name, seedBase+int64(ci), i))
				op := rng.Intn(11)
				oldStr, newStr := sdGeneratedPair(rng, cfg, i, op)
				if i%19 == 7 {
					newStr = oldStr
				}
				ranges, examined, total, oldExamined, oldTotal := sdRunPairCounted(t, cfg.lang, []byte(oldStr), []byte(newStr))
				examinedLang += examined
				totalLang += total
				oldExaminedLang += oldExamined
				oldTotalLang += oldTotal
				pairs++
				if len(ranges) > 0 {
					nonempty++
				}
				if bytes.Equal([]byte(oldStr), []byte(newStr)) && ranges != nil {
					t.Fatalf("%s seed %d pair %d: identical bytes gave %v, want nil", cfg.name, seedBase+int64(ci), i, ranges)
				}
			}
		}
		pct := 0.0
		if totalLang > 0 {
			pct = float64(examinedLang) * 100 / float64(totalLang)
		}
		oldPct := 0.0
		if oldTotalLang > 0 {
			oldPct = float64(oldExaminedLang) * 100 / float64(oldTotalLang)
		}
		t.Logf("structdiff generated %s: pairs=%d nonempty=%d examined=%d/%d (%.1f%%) old-examined=%d/%d (%.1f%%)", cfg.name, pairs, nonempty, examinedLang, totalLang, pct, oldExaminedLang, oldTotalLang, oldPct)
		if totalLang == 0 || examinedLang*100 < 30*totalLang {
			t.Fatalf("structdiff generated %s: examined only %d of %d new-tree nodes (< 30 percent); ranges cover too much", cfg.name, examinedLang, totalLang)
		}
		if oldTotalLang == 0 || oldExaminedLang*100 < 30*oldTotalLang {
			t.Fatalf("structdiff generated %s: examined only %d of %d old-tree nodes (< 30 percent); ranges cover too much", cfg.name, oldExaminedLang, oldTotalLang)
		}
		totalPairs += pairs
		totalNonempty += nonempty
	}
	t.Logf("structdiff generated total: pairs=%d nonempty=%d", totalPairs, totalNonempty)
	if totalPairs < 300 {
		t.Fatalf("only %d generated pairs checked, want at least 300", totalPairs)
	}
}

// Equal-bytes witnesses from
// cgo_harness/ccore_incremental_fresh_witness_c_test.go. The texts
// are copied as constants; the Make text is built in segments so the
// backslash line-continuations stay unambiguous.
const sdMakeBase = "CC := gcc\nall: a.o b.o\n\t]CC) -o $@ $^\n%.o: " + "\\" +
	"\n%.c\n\t$(CC) -c $< " + "\\" +
	"\n\t  -O2\nifeq ($(X),1)\nY = 2\nendif\n.PHONY: all\n"

const sdMakeFinal = "CC := gcc\nall: a.o b.o\n\t]CC) -o $@ $^)\n%.o: " + "\\" +
	"\n%.c\n\t$(CC) -c $< " + "\\" +
	"\n\t  -O2\nifeq ($(X),1)\nY = 2\nendif\n.PHONY: all\n"

const sdJSRoot = "const a = `x${b + `y${c}`}z`;\n" +
	"let r = /ab+c" + "\\" + "/[/]/gi.test(s)\n" +
	"let d = a / b / c\n" +
	"function f(x) {\n  return\n  x\n}\n" +
	"class K extends B {\n  #p = 1;\n" +
	"  static async *g() { yield* this.#p; }\n" +
	"  get v() { return this?.#p ?? 0 }\n}\n" +
	"const o = { a, b: [1, 2], ...c, [d]: () => ({}) };\n" +
	"label: for (const k of o) { if (k) continue label; }\n" +
	"const el = <div className=\"x\">{a}<br/></div>;\n" +
	"// comment\n/* block */\nexport default o\n"

const sdJSChild = "const a = `x${b + `y${c}`}z`;\n" +
	"let r = /ab+c" + "\\" + "/[/]/gi.test(s)\n" +
	"let d = a //* b / c\n" +
	"function f(x) {\n  return\n  x\n}\n" +
	"class K extends B {\n  #p = 1;\n  #p = 1;\n" +
	"  static async *g() { yield* this.#p; }\n" +
	"  get v() { return this?.#p ?? 0 }\n}\n" +
	"const o = { a, b: [1, 2], ...c, [d]: () => ({}) };\n" +
	"label: for (const k of o) { if (k) continue label; }\n" +
	"const el = <div className=\"x\">{a}<br/></div>;\n" +
	"// comment\n/* block */\nexport default o\n"

const sdJSGrand = "const a = `x${b + `y${c}`}z`;\n" +
	"let r = /ab+c" + "\\" + "/[/]/gi.test(s)\n" +
	"let d = a //* b / c\n" +
	"function f(x) {\n  return\n  x\n}\n" +
	"class K extends B {\n  #p = 1;\n  #p = 1;\n" +
	"  static async *g() { yield* this.#p; }\n" +
	"  get v() { return this?.#p ?? 0 }\n}\n" +
	"const o = { a, b:[1, 2], ...c, [d]: () => ({}) };\n" +
	"label: for (const k of o) { if (k) continue label; }\n" +
	"const el = <div className=\"x\">{a}<br/></div>;\n" +
	"// comment\n/* block */\nexport default o\n"

func sdSplice(src []byte, start, oldEnd int, repl string) []byte {
	out := make([]byte, 0, len(src)-(oldEnd-start)+len(repl))
	out = append(out, src[:start]...)
	out = append(out, repl...)
	out = append(out, src[oldEnd:]...)
	return out
}

func sdRecordsEqual(a, b []sdRecord) bool {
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

// sdReplayIncremental fresh-parses versions[0], applies each
// step's edits to the tree in listed order, and reparses
// incrementally to each next version, exactly as the witness test
// in cgo_harness does for Go.
func sdReplayIncremental(t *testing.T, lang *gotreesitter.Language, versions []string, steps [][]gotreesitter.InputEdit, replacements [][]string) *gotreesitter.Tree {
	t.Helper()
	// Check the edits against the texts before parsing.
	for stepIdx, edits := range steps {
		cur := []byte(versions[stepIdx])
		for k, e := range edits {
			if int(e.OldEndByte) > len(cur) || e.StartByte > e.OldEndByte {
				t.Fatalf("step %d edit %d: bad span [%d,%d) for %d-byte text", stepIdx, k, e.StartByte, e.OldEndByte, len(cur))
			}
			cur = sdSplice(cur, int(e.StartByte), int(e.OldEndByte), replacements[stepIdx][k])
		}
		if string(cur) != versions[stepIdx+1] {
			t.Fatalf("step %d edits give %q, want %q", stepIdx, cur, versions[stepIdx+1])
		}
	}
	parser := gotreesitter.NewParser(lang)
	tree := sdParse(t, lang, []byte(versions[0]))
	for stepIdx, edits := range steps {
		for _, e := range edits {
			tree.Edit(e)
		}
		next, err := parser.ParseIncremental([]byte(versions[stepIdx+1]), tree)
		if err != nil || next == nil {
			tree.Release()
			t.Fatalf("incremental step %d: %v (nil=%v)", stepIdx, err, next == nil)
		}
		if next != tree {
			tree.Release()
		}
		tree = next
	}
	return tree
}

// TestStructuralChangedRangesEqualBytesDifferentTrees covers pairs
// with equal bytes and different trees: the incremental result and
// a fresh parse of the same new bytes, for the Make and JavaScript
// witness texts.
func TestStructuralChangedRangesEqualBytesDifferentTrees(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		sdEqualBytesBody(t)
	})
}

func sdEqualBytesBody(t *testing.T) {
	deadline := time.Now().Add(60 * time.Second)
	pt := func(row, col uint32) gotreesitter.Point { return gotreesitter.Point{Row: row, Column: col} }
	type witness struct {
		name         string
		lang         *gotreesitter.Language
		versions     []string
		steps        [][]gotreesitter.InputEdit
		replacements [][]string
	}
	witnesses := []witness{
		{
			name:     "make",
			lang:     grammars.MakeLanguage(),
			versions: []string{sdMakeBase, sdMakeFinal},
			steps: [][]gotreesitter.InputEdit{
				{{StartByte: 37, OldEndByte: 37, NewEndByte: 38,
					StartPoint: pt(2, 14), OldEndPoint: pt(2, 14), NewEndPoint: pt(2, 15)}},
			},
			replacements: [][]string{{")"}},
		},
		{
			name:     "javascript-grand",
			lang:     grammars.JavascriptLanguage(),
			versions: []string{sdJSRoot, sdJSChild, sdJSGrand},
			steps: [][]gotreesitter.InputEdit{
				{
					{StartByte: 129, OldEndByte: 129, NewEndByte: 139,
						StartPoint: pt(8, 0), OldEndPoint: pt(8, 0), NewEndPoint: pt(9, 0)},
					{StartByte: 71, OldEndByte: 71, NewEndByte: 73,
						StartPoint: pt(2, 11), OldEndPoint: pt(2, 11), NewEndPoint: pt(2, 13)},
				},
				{
					{StartByte: 245, OldEndByte: 246, NewEndByte: 245,
						StartPoint: pt(13, 17), OldEndPoint: pt(13, 18), NewEndPoint: pt(13, 17)},
				},
			},
			replacements: [][]string{{"  #p = 1;\n", "/*"}, {""}},
		},
		{
			name:     "javascript-child",
			lang:     grammars.JavascriptLanguage(),
			versions: []string{sdJSRoot, sdJSChild},
			steps: [][]gotreesitter.InputEdit{
				{
					{StartByte: 129, OldEndByte: 129, NewEndByte: 139,
						StartPoint: pt(8, 0), OldEndPoint: pt(8, 0), NewEndPoint: pt(9, 0)},
					{StartByte: 71, OldEndByte: 71, NewEndByte: 73,
						StartPoint: pt(2, 11), OldEndPoint: pt(2, 11), NewEndPoint: pt(2, 13)},
				},
			},
			replacements: [][]string{{"  #p = 1;\n", "/*"}},
		},
	}
	for _, w := range witnesses {
		sdCheckDeadline(t, deadline, w.name)
		if w.lang == nil {
			t.Fatalf("%s grammar is not available", w.name)
		}
		final := []byte(w.versions[len(w.versions)-1])
		incTree := sdReplayIncremental(t, w.lang, w.versions, w.steps, w.replacements)
		freshTree := sdParse(t, w.lang, final)
		differ := !sdRecordsEqual(sdCollect(incTree.RootNode()), sdCollect(freshTree.RootNode()))
		hunks, _ := spanEditsChecked(final, final)
		ranges := structuralChangedRanges(incTree, freshTree, final, final, hunks)
		sdAssertSound(t, ranges, incTree, freshTree, hunks, final)
		if !differ {
			t.Logf("%s: incremental and fresh trees do not differ on this host; ranges=%v", w.name, ranges)
		} else {
			t.Logf("%s: incremental and fresh trees differ; ranges=%v", w.name, ranges)
			if len(ranges) == 0 {
				t.Fatalf("%s: trees differ over equal bytes but structuralChangedRanges returned nil", w.name)
			}
		}
		incTree.Release()
		freshTree.Release()
	}
}

func sdBigGoSource(funcs int) string {
	var b strings.Builder
	b.WriteString("package p\n\n")
	for i := 0; i < funcs; i++ {
		fmt.Fprintf(&b, "func f%d() int {\n\tvalue%d := %d\n\treturn value%d\n}\n\n", i, i, i, i)
	}
	return b.String()
}

// TestStructuralChangedRangesNotVacuous: one identifier replaced in
// a Go file of at least 200 lines covers less than 5 percent of the
// document, and identical trees give nil.
func TestStructuralChangedRangesNotVacuous(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		sdNotVacuousBody(t)
	})
}

func sdNotVacuousBody(t *testing.T) {
	deadline := time.Now().Add(60 * time.Second)
	lang := grammars.GoLanguage()
	if lang == nil {
		t.Fatalf("go grammar is not available")
	}
	oldSource := sdBigGoSource(120)
	if lines := strings.Count(oldSource, "\n"); lines < 200 {
		t.Fatalf("test setup: %d lines, want at least 200", lines)
	}
	newSource := strings.Replace(oldSource, "value60", "renamed60", 1)
	sdCheckDeadline(t, deadline, "big pair")
	ranges := sdRunPair(t, lang, []byte(oldSource), []byte(newSource))
	if len(ranges) == 0 {
		t.Fatalf("identifier replacement gave no ranges")
	}
	covered := 0
	for _, r := range ranges {
		covered += int(r.EndByte - r.StartByte)
	}
	if covered*20 >= len(newSource) {
		t.Fatalf("covered %d of %d bytes (>= 5 percent): %v", covered, len(newSource), ranges)
	}
	t.Logf("structdiff not-vacuous: covered=%d of %d bytes (%.2f%%), ranges=%v",
		covered, len(newSource), float64(covered)*100/float64(len(newSource)), ranges)

	// Identical trees over identical bytes give nil.
	small := []byte("package p\n\nvar answer = 42\n")
	treeA := sdParse(t, lang, small)
	defer treeA.Release()
	treeB := sdParse(t, lang, small)
	defer treeB.Release()
	if got := structuralChangedRanges(treeA, treeB, small, small, nil); got != nil {
		t.Fatalf("identical fresh trees gave %v, want nil", got)
	}
	if got := structuralChangedRanges(treeA, treeA, small, small, nil); got != nil {
		t.Fatalf("same tree twice gave %v, want nil", got)
	}
}

// TestStructuralChangedRangesNilTree: a nil tree gives the whole
// document range.
func TestStructuralChangedRangesNilTree(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, func(t *testing.T) {
		sdNilTreeBody(t)
	})
}

func sdNilTreeBody(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	lang := grammars.GoLanguage()
	src := []byte("package p\n\nvar answer = 42\n")
	tree := sdParse(t, lang, src)
	defer tree.Release()
	want := []gotreesitter.Range{wholeDocumentRange(src)}
	sdCheckDeadline(t, deadline, "nil cases")
	if got := structuralChangedRanges(nil, tree, src, src, nil); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("nil old tree gave %v, want %v", got, want)
	}
	if got := structuralChangedRanges(tree, nil, src, src, nil); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("nil new tree gave %v, want %v", got, want)
	}
	if got := structuralChangedRanges(nil, nil, nil, nil, nil); len(got) != 1 || got[0] != wholeDocumentRange(nil) {
		t.Fatalf("both nil trees over empty source gave %v, want %v", got, wholeDocumentRange(nil))
	}
	sdAssertWellFormed(t, want, src)

	// No hunks with differing sources (a same-length text change)
	// gives the whole document: no hunk covers the changed byte.
	changed := []byte("package p\n\nvar answer = 43\n")
	changedTree := sdParse(t, lang, changed)
	defer changedTree.Release()
	wantChanged := []gotreesitter.Range{wholeDocumentRange(changed)}
	if got := structuralChangedRanges(tree, changedTree, src, changed, nil); len(got) != 1 || got[0] != wantChanged[0] {
		t.Fatalf("no hunks with differing sources gave %v, want whole document %v", got, wantChanged)
	}
}

func sdCoveredBytes(ranges []gotreesitter.Range) int {
	covered := 0
	for _, r := range ranges {
		covered += int(r.EndByte - r.StartByte)
	}
	return covered
}

func sdAssertTight(t *testing.T, name string, ranges []gotreesitter.Range, newSource []byte, maxPct float64) {
	t.Helper()
	covered := sdCoveredBytes(ranges)
	pct := 0.0
	if len(newSource) > 0 {
		pct = float64(covered) * 100 / float64(len(newSource))
	}
	t.Logf("structdiff tight %s: covered=%d of %d bytes (%.3f%%, limit %.3f%%), ranges=%d %v", name, covered, len(newSource), pct, maxPct, len(ranges), ranges)
	if pct > maxPct {
		t.Fatalf("structdiff tight %s: covered %.3f%% of the document, limit %.3f%%: %v", name, pct, maxPct, ranges)
	}
}

func sdCheckTightPair(t *testing.T, lang *gotreesitter.Language, name, oldStr, newStr string, maxPct float64) {
	t.Helper()
	ranges := sdRunPair(t, lang, []byte(oldStr), []byte(newStr))
	sdAssertTight(t, name, ranges, []byte(newStr), maxPct)
}

// TestStructuralChangedRangesTightGo: on a generated Go file of
// about 5,000 lines, single insertions, a comment at byte 0, a
// deletion mid-file, a final-newline deletion and one identifier
// replacement each cover only a small share of the document. The
// mid-file insertion and deletion shift every later sibling's
// child index; the byte-0 and final-newline edits move the root's
// extent.
func TestStructuralChangedRangesTightGo(t *testing.T) {
	linRunWithDeadline(t, 120*time.Second, func(t *testing.T) {
		sdTightGoBody(t)
	})
}

func sdTightGoBody(t *testing.T) {
	lang := grammars.GoLanguage()
	if lang == nil {
		t.Fatalf("go grammar is not available")
	}
	old := sdBigGoSource(1000)
	if lines := strings.Count(old, "\n"); lines < 4000 {
		t.Fatalf("test setup: %d lines, want about 5000", lines)
	}
	mid := strings.Index(old, "func f500()")
	if mid < 0 {
		t.Fatalf("test setup: f500 not found")
	}
	next := strings.Index(old[mid+1:], "func f501()")
	if next < 0 {
		t.Fatalf("test setup: f501 not found")
	}
	next += mid + 1
	cases := []struct {
		name   string
		new    string
		maxPct float64
	}{
		{"insert function mid-file", old[:mid] + "func inserted() int {\n\treturn 1\n}\n\n" + old[mid:], 2},
		{"comment line at byte 0", "// top comment\n" + old, 2},
		{"delete final newline", strings.TrimSuffix(old, "\n"), 1},
		{"delete function mid-file", old[:mid] + old[next:], 2},
		{"replace one identifier", strings.Replace(old, "value500 :=", "renamed500 :=", 1), 0.5},
	}
	for _, c := range cases {
		sdCheckTightPair(t, lang, "go "+c.name, old, c.new, c.maxPct)
	}
}

func sdBigJSONArray(n int) string {
	var b strings.Builder
	b.Grow(n * 8)
	b.WriteString("[\n")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "%d", 100000+i)
	}
	b.WriteString("\n]\n")
	return b.String()
}

// TestStructuralChangedRangesTightJSON: the same five cases on a
// JSON array of 20,000 elements (insert and delete one element
// mid-array, a line added at byte 0, a final-newline deletion and
// one element replaced).
func TestStructuralChangedRangesTightJSON(t *testing.T) {
	linRunWithDeadline(t, 180*time.Second, func(t *testing.T) {
		sdTightJSONBody(t)
	})
}

func sdTightJSONBody(t *testing.T) {
	lang := grammars.JsonLanguage()
	if lang == nil {
		t.Fatalf("json grammar is not available")
	}
	old := sdBigJSONArray(20000)
	cases := []struct {
		name   string
		new    string
		maxPct float64
	}{
		{"insert element mid-array", strings.Replace(old, "\n110000,\n", "\n110000,\n777777,\n", 1), 2},
		{"line at byte 0", "\n" + old, 2},
		{"delete final newline", strings.TrimSuffix(old, "\n"), 1},
		{"delete element mid-array", strings.Replace(old, "\n110000,\n", "\n", 1), 2},
		{"replace one element", strings.Replace(old, "\n110000,\n", "\n9000000,\n", 1), 0.5},
	}
	for _, c := range cases {
		sdCheckTightPair(t, lang, "json "+c.name, old, c.new, c.maxPct)
	}
}

// sdAssertBytesCovered asserts every byte in [lo,hi) lies in a
// returned range.
func sdAssertBytesCovered(t *testing.T, ranges []gotreesitter.Range, lo, hi int) {
	t.Helper()
	for pos := lo; pos < hi; pos++ {
		covered := false
		for _, r := range ranges {
			if int(r.StartByte) <= pos && pos < int(r.EndByte) {
				covered = true
				break
			}
		}
		if !covered {
			t.Fatalf("byte %d of [%d,%d) is in no range: ranges=%v", pos, lo, hi, ranges)
		}
	}
}

// TestStructuralChangedRangesYAMLBlockScalarShrink is the
// BLOCKER 1 regression (rev-ov6): a shrinking hunk at a block
// scalar's end edge. Before the clamp fix the result was
// [8,8) and [18,28), missing bytes [9,18) of the new source.
// sdRunPair checks new-side and old-side soundness.
func TestStructuralChangedRangesYAMLBlockScalarShrink(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		t.Helper()
		lang := grammars.YamlLanguage()
		if lang == nil {
			t.Fatalf("yaml grammar is not available")
		}
		oldSource := "c: |\n  text\n  more\nd: {e: f, g: [1, 2]}\n"
		newSource := "c: |\n  t: {e: f, g: [1, 2]}\n"
		ranges := sdRunPair(t, lang, []byte(oldSource), []byte(newSource))
		t.Logf("yaml block-scalar shrink: ranges=%v", ranges)
		sdAssertBytesCovered(t, ranges, 9, 19)
	})
}

// TestStructuralChangedRangesYAMLBlockScalarShrink2 is the
// second BLOCKER 1 input, with surrounding keys preserved.
func TestStructuralChangedRangesYAMLBlockScalarShrink2(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		t.Helper()
		lang := grammars.YamlLanguage()
		if lang == nil {
			t.Fatalf("yaml grammar is not available")
		}
		oldSource := "a: 1\nc: |\n  text\n  more\nd: {e: f, g: [1, 2]}\nz: 9\n"
		newSource := "a: 1\nc: |\n  t: {e: f, g: [1, 2]}\nz: 9\n"
		ranges := sdRunPair(t, lang, []byte(oldSource), []byte(newSource))
		t.Logf("yaml block-scalar shrink 2: ranges=%v", ranges)
		// Bytes of the old flow mapping now inside the block
		// scalar text (" {e: f, g:"), analogous to [9,19) above.
		sdAssertBytesCovered(t, ranges, 14, 24)
	})
}

// TestStructuralChangedRangesYAMLPartialParseTail is the
// MAJOR 1 regression (rev-ov6): the new tree is a short accepted
// prefix, so the old nodes past its end (the old tail) must be
// covered by the forward image of the old root.
func TestStructuralChangedRangesYAMLPartialParseTail(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		t.Helper()
		lang := grammars.YamlLanguage()
		if lang == nil {
			t.Fatalf("yaml grammar is not available")
		}
		oldSource := "# c\na: 1\nb:\n  - x\n  - y: 2\n    z: \"q\"\nc: |\n  text\n  more\nd: {e: f, g: [1, 2]}\n"
		newSource := "\n c\na: 1\nb:\n  - x\n  - y: 2\n    z: \"q\"\nc: |\n  text\n  more\nd: g: [1, 2]}\n"
		ranges := sdRunPair(t, lang, []byte(oldSource), []byte(newSource))
		t.Logf("yaml partial parse: ranges=%v newLen=%d", ranges, len(newSource))
		// The old tail (everything from the last hunk on) is in
		// the ranges; in fact the result is the whole document.
		sdAssertBytesCovered(t, ranges, 60, len(newSource))
		if covered := sdCoveredBytes(ranges); covered != len(newSource) {
			t.Fatalf("partial-parse result covers %d of %d bytes, want whole document: ranges=%v", covered, len(newSource), ranges)
		}
	})
}

// TestStructuralChangedRangesLuaUnterminatedTail is the
// MINOR 1 regression (rev-ov6): deleting the first four bytes
// of a Lua chunk held in one unterminated string. The byte at
// the end of the new source (old string content, before the
// old zero-width MISSING quote's image) must be covered.
func TestStructuralChangedRangesLuaUnterminatedTail(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		t.Helper()
		lang := grammars.LuaLanguage()
		if lang == nil {
			t.Fatalf("lua grammar is not available")
		}
		oldSource := "' c\nlocal function f(x)\n  if x then return {, 2} end\n  for i = 1, 10 do print(i) end\nend\nlocal t = { a = 1, [\"b\"] = 2 }\n"
		newSource := "local function f(x)\n  if x then return {, 2} end\n  for i = 1, 10 do print(i) end\nend\nlocal t = { a = 1, [\"b\"] = 2 }\n"
		ranges := sdRunPair(t, lang, []byte(oldSource), []byte(newSource))
		t.Logf("lua unterminated tail: ranges=%v newLen=%d", ranges, len(newSource))
		// Last byte (a newline that was old string content) and
		// the point at the new end (image of the old MISSING
		// node) are covered.
		sdAssertBytesCovered(t, ranges, len(newSource)-1, len(newSource))
		pointCovered := false
		for _, r := range ranges {
			if int(r.StartByte) <= len(newSource) && len(newSource) <= int(r.EndByte) {
				pointCovered = true
			}
		}
		if !pointCovered {
			t.Fatalf("new end point %d (old MISSING image) is in no range: ranges=%v", len(newSource), ranges)
		}
	})
}

// TestStructuralChangedRangesJSONGrowingHunkRootEdge is the
// class behind the rev-ov6 fuzz's remaining old-side failures:
// a line inserted at byte 0 of a JSON fragment whose root starts
// at byte 2. The new root's start (2) lies inside the inserted
// hunk; the unclamped new-to-old linear image of 2 is 2, which
// coincided with the old root's start and made the roots look
// like exact counterparts, so the edge difference [2,18) was
// never covered (result was [0,16)). Clamping the new-to-old
// in-hunk image to the hunk's old span makes the roots an
// edge-only pair and covers [2,18). sdRunPair checks both sides.
func TestStructuralChangedRangesJSONGrowingHunkRootEdge(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		t.Helper()
		lang := grammars.JsonLanguage()
		if lang == nil {
			t.Fatalf("json grammar is not available")
		}
		oldSource := "  \"a\": [1, 2, {\"b\": null}],\n  \"c\": \"str\\n\",\n}\n  \"d\": {\"e\": true, \"f\": -1.5e3}\n  \"c\": \"str\\n\",\n{\n"
		newSource := "  \"c\": \"str\\n\",\n  \"a\": [1, 2, {\"b\": null}],\n  \"c\": \"str\\n\",\n}\n  \"d\": {\"e\": true, \"f\": -1.5e3}\n  \"c\": \"str\\n\",\n{\n"
		ranges := sdRunPair(t, lang, []byte(oldSource), []byte(newSource))
		t.Logf("json growing-hunk root edge: ranges=%v", ranges)
		sdAssertBytesCovered(t, ranges, 0, 18)
	})
}

var sdBenchSink []gotreesitter.Range

// BenchmarkStructuralChangedRanges walks both trees of a Go file of
// about 5,000 lines with one changed line.
func BenchmarkStructuralChangedRanges(b *testing.B) {
	lang := grammars.GoLanguage()
	oldSource := sdBigGoSource(1000)
	newSource := strings.Replace(oldSource, "value500", "renamed500", 1)
	oldTree := sdParse(b, lang, []byte(oldSource))
	defer oldTree.Release()
	newTree := sdParse(b, lang, []byte(newSource))
	defer newTree.Release()
	hunks, _ := spanEditsChecked([]byte(oldSource), []byte(newSource))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sdBenchSink = structuralChangedRanges(oldTree, newTree, []byte(oldSource), []byte(newSource), hunks)
	}
}
