package overlay

import (
	"bytes"
	"unicode/utf8"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// commonTrim returns the length of the common prefix and the common
// suffix of oldSource and newSource, adjusted so neither cut falls in
// the middle of a multi-byte rune in either source and the two never
// overlap in either source.
func commonTrim(oldSource, newSource []byte) (int, int) {
	p := 0
	for p < len(oldSource) && p < len(newSource) && oldSource[p] == newSource[p] {
		p++
	}
	for p > 0 && !(isRuneStartAt(oldSource, p) && isRuneStartAt(newSource, p)) {
		p--
	}

	s := 0
	for s < len(oldSource)-p && s < len(newSource)-p &&
		oldSource[len(oldSource)-1-s] == newSource[len(newSource)-1-s] {
		s++
	}
	for s > 0 && !(isRuneStartAt(oldSource, len(oldSource)-s) && isRuneStartAt(newSource, len(newSource)-s)) {
		s--
	}
	for s > 0 && (p+s > len(oldSource) || p+s > len(newSource)) {
		s--
	}
	return p, s
}

// hunk is one separated piece of the difference between an old and a
// new source: the bytes old[start:oldEnd] are replaced by the bytes
// new[newStart:newEnd]. Hunks produced by spanEdits are ordered by
// position, non-overlapping, and separated by at least one unchanged
// byte in both sources.
type hunk struct {
	start    int
	oldEnd   int
	newStart int
	newEnd   int
}

// spanEdits returns the edits that turn old into new as a list of separate hunks, ordered by position.
//
// Two caps apply: the line window is limited to 2000 lines in each
// source, and the Myers line edit distance is limited to 256 (the
// trace is quadratic in the distance). When either cap is exceeded,
// or any internal check fails, the whole window falls back to a
// single hunk; that is still correct, and the window is then derived
// as one region.
func spanEdits(old, new []byte) []hunk {
	hunks, _ := spanEditsChecked(old, new)
	return hunks
}

// spanEditsChecked is spanEdits plus a report of whether the line
// diff gave up and fell back to a single hunk (a size cap was
// exceeded or an internal check failed). ChangedRanges uses the
// report to fall back to the whole document in that case, where
// one wide hunk would be the only evidence available.
func spanEditsChecked(old, new []byte) ([]hunk, bool) {
	p, suf := commonTrim(old, new)
	oldMidEnd := len(old) - suf
	newMidEnd := len(new) - suf
	if p == oldMidEnd && p == newMidEnd {
		return nil, false
	}

	// Widen the middle to whole lines in both files. The prefix before
	// p is identical in both sources, so the widened start is a line
	// start in both; the suffix after the middle is likewise identical
	// (or the middle runs to the end of both files), so extending each
	// end to just after its next newline keeps the two tails equal.
	start := p
	for start > 0 && old[start-1] != '\n' {
		start--
	}
	oldEnd := oldMidEnd
	for oldEnd < len(old) {
		c := old[oldEnd]
		oldEnd++
		if c == '\n' {
			break
		}
	}
	newEnd := newMidEnd
	for newEnd < len(new) {
		c := new[newEnd]
		newEnd++
		if c == '\n' {
			break
		}
	}

	single := func() []hunk {
		return tightenHunks(old, new, []hunk{{
			start: start, oldEnd: oldEnd, newStart: start, newEnd: newEnd,
		}})
	}
	// Count lines first, with an early exit at the cap, so a window
	// over the cap never allocates line spans for it. The counts
	// size the one line-span slice taken per side below.
	oldCount := countLinesCapped(old, start, oldEnd, 2000)
	newCount := countLinesCapped(new, start, newEnd, 2000)
	if oldCount > 2000 || newCount > 2000 {
		return single(), true
	}
	oldLines := splitLines(old, start, oldEnd, oldCount)
	newLines := splitLines(new, start, newEnd, newCount)

	n, m := len(oldLines), len(newLines)
	ops, ok := diffLines(old, new, oldLines, newLines)
	if !ok {
		return single(), true
	}

	// Group runs of unmatched lines between matched lines into hunks.
	type lineHunk struct {
		oldStart, oldEnd int
		newStart, newEnd int
	}
	var lhs []lineHunk
	i, j := 0, 0
	runOld, runNew := 0, 0
	inRun := false
	closeRun := func() {
		if inRun && (i > runOld || j > runNew) {
			lhs = append(lhs, lineHunk{oldStart: runOld, oldEnd: i, newStart: runNew, newEnd: j})
		}
		inRun = false
	}
	for _, op := range ops {
		switch op.kind {
		case opMatch:
			if op.oldIdx != i || op.newIdx != j {
				return single(), true
			}
			closeRun()
			i++
			j++
		case opDelete:
			if op.oldIdx != i {
				return single(), true
			}
			if !inRun {
				inRun = true
				runOld, runNew = i, j
			}
			i++
		case opInsert:
			if op.newIdx != j {
				return single(), true
			}
			if !inRun {
				inRun = true
				runOld, runNew = i, j
			}
			j++
		default:
			return single(), true
		}
	}
	if i != n || j != m {
		return single(), true
	}
	closeRun()

	// Merge hunks separated by fewer than 2 matched lines.
	var merged []lineHunk
	for _, lh := range lhs {
		if len(merged) > 0 {
			prev := &merged[len(merged)-1]
			if lh.oldStart-prev.oldEnd < 2 {
				prev.oldEnd = lh.oldEnd
				prev.newEnd = lh.newEnd
				continue
			}
		}
		merged = append(merged, lh)
	}
	lhs = merged

	// Cap the list at 32 hunks (the runtime describes at most 64) by
	// repeatedly merging the closest neighbours.
	lineByte := func(lines []lineSpan, idx, midEnd int) int {
		if idx < len(lines) {
			return lines[idx].start
		}
		return midEnd
	}
	for len(lhs) > 32 {
		best := 0
		bestGap := lineByte(oldLines, lhs[1].oldStart, oldEnd) - lineByte(oldLines, lhs[0].oldEnd, oldEnd)
		for k := 1; k+1 < len(lhs); k++ {
			gap := lineByte(oldLines, lhs[k+1].oldStart, oldEnd) - lineByte(oldLines, lhs[k].oldEnd, oldEnd)
			if gap < bestGap {
				best, bestGap = k, gap
			}
		}
		lhs[best].oldEnd = lhs[best+1].oldEnd
		lhs[best].newEnd = lhs[best+1].newEnd
		lhs = append(lhs[:best+1], lhs[best+2:]...)
	}

	hunks := make([]hunk, 0, len(lhs))
	for _, lh := range lhs {
		hunks = append(hunks, hunk{
			start:    lineByte(oldLines, lh.oldStart, oldEnd),
			oldEnd:   lineByte(oldLines, lh.oldEnd, oldEnd),
			newStart: lineByte(newLines, lh.newStart, newEnd),
			newEnd:   lineByte(newLines, lh.newEnd, newEnd),
		})
	}
	return tightenHunks(old, new, hunks), false
}

// lineOpKind says what one step of a line diff does.
type lineOpKind int

const (
	opMatch lineOpKind = iota
	opDelete
	opInsert
)

// lineOp is one step of a line diff: a matched pair of lines, a
// deleted old line, or an inserted new line. Unused indices are -1.
type lineOp struct {
	kind           lineOpKind
	oldIdx, newIdx int
}

// diffLines returns a shortest sequence of line operations turning
// oldLines into newLines (compared by content), using the Myers
// O(ND) algorithm. The second result is false when the edit distance
// exceeds 256; the caller then falls back to a single hunk.
func diffLines(old, new []byte, oldLines, newLines []lineSpan) ([]lineOp, bool) {
	n, m := len(oldLines), len(newLines)
	if n == 0 && m == 0 {
		return nil, true
	}
	maxD := n + m
	// The search stops at distance 256 (see the d loop), so size
	// the Myers buffer by that cap, not by the whole window: k
	// only ranges over [-(capD+1), capD+1].
	capD := maxD
	if capD > 256 {
		capD = 256
	}
	offset := capD + 1
	v := make([]int, 2*capD+3)
	v[offset+1] = 0
	trace := make([][]int, 0, capD+1)
	foundD := -1
outer:
	for d := 0; d <= maxD; d++ {
		if d > 256 {
			return nil, false
		}
		// Snapshot the part of v the backtrack may read at this d:
		// k in [-(d+1), d+1].
		snap := make([]int, 2*d+3)
		for k := -(d + 1); k <= d+1; k++ {
			if idx := k + offset; idx >= 0 && idx < len(v) {
				snap[k+d+1] = v[idx]
			}
		}
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[k-1+offset] < v[k+1+offset]) {
				x = v[k+1+offset] // down: insert a new line
			} else {
				x = v[k-1+offset] + 1 // right: delete an old line
			}
			y := x - k
			// Compare FNV-1a hashes first: lines that differ are
			// rejected without rescanning their bytes, and only
			// equal hashes (a certain match, or a rare collision)
			// fall back to a byte compare, so long lines are not
			// rescanned throughout the Myers loop.
			for x < n && y < m && oldLines[x].hash == newLines[y].hash &&
				bytes.Equal(old[oldLines[x].start:oldLines[x].end], new[newLines[y].start:newLines[y].end]) {
				x++
				y++
			}
			v[k+offset] = x
			if x >= n && y >= m {
				foundD = d
				break outer
			}
		}
	}
	if foundD < 0 {
		return nil, false
	}

	snapAt := func(d, k int) int {
		snap := trace[d]
		if idx := k + d + 1; idx >= 0 && idx < len(snap) {
			return snap[idx]
		}
		return 0
	}
	// At most n+m operations turn oldLines into newLines (each
	// consumes an old or a new line), so size the backtrack slice
	// exactly and reverse it in place below instead of copying.
	rev := make([]lineOp, 0, n+m)
	x, y := n, m
	for d := foundD; d > 0; d-- {
		k := x - y
		prevK := k - 1
		if k == -d || (k != d && snapAt(d, k-1) < snapAt(d, k+1)) {
			prevK = k + 1
		}
		prevX := snapAt(d, prevK)
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, lineOp{kind: opMatch, oldIdx: x - 1, newIdx: y - 1})
			x--
			y--
		}
		if x == prevX {
			rev = append(rev, lineOp{kind: opInsert, oldIdx: -1, newIdx: y - 1})
			y--
		} else {
			rev = append(rev, lineOp{kind: opDelete, oldIdx: x - 1, newIdx: -1})
			x--
		}
	}
	for x > 0 && y > 0 {
		rev = append(rev, lineOp{kind: opMatch, oldIdx: x - 1, newIdx: y - 1})
		x--
		y--
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, true
}

// lineSpan is one line (including its trailing '\n' when present) of a
// source, as absolute byte offsets, with the FNV-1a hash of its bytes.
type lineSpan struct {
	start, end int
	hash       uint64
}

// countLinesCapped counts the lines splitLines would produce for
// src[start:end], stopping as soon as the count exceeds limit. It
// allocates nothing, so the caller can reject an over-limit window
// before allocating any line spans.
func countLinesCapped(src []byte, start, end, limit int) int {
	count := 0
	for pos := start; pos < end; {
		count++
		if count > limit {
			return count
		}
		for pos < end && src[pos] != '\n' {
			pos++
		}
		if pos < end {
			pos++
		}
	}
	return count
}

// splitLines returns the lines of src[start:end] (each including
// its trailing '\n' when present) as absolute byte offsets with
// the FNV-1a hash of their bytes, in the one slice sized by count
// (the exact line count for the window, from countLinesCapped).
// Hashing is done inline, so splitting allocates no per-line
// []byte, string, or hasher.
func splitLines(src []byte, start, end, count int) []lineSpan {
	if start >= end {
		return nil
	}
	lines := make([]lineSpan, 0, count)
	for pos := start; pos < end; {
		next := pos
		for next < end && src[next] != '\n' {
			next++
		}
		if next < end {
			next++
		}
		hash := uint64(14695981039346656037)
		for _, c := range src[pos:next] {
			hash ^= uint64(c)
			hash *= 1099511628211
		}
		lines = append(lines, lineSpan{start: pos, end: next, hash: hash})
		pos = next
	}
	return lines
}

// tightenHunks trims the common prefix and suffix of each hunk's old
// and new text (rune-safe, never crossing into a neighbouring hunk
// because the trim stays inside the hunk) and drops hunks that become
// empty on both sides.
func tightenHunks(old, new []byte, hunks []hunk) []hunk {
	out := hunks[:0]
	for _, h := range hunks {
		p, s := commonTrim(old[h.start:h.oldEnd], new[h.newStart:h.newEnd])
		h.start += p
		h.newStart += p
		h.oldEnd -= s
		h.newEnd -= s
		if h.start == h.oldEnd && h.newStart == h.newEnd {
			continue
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// hunkInputEdits converts hunks (ordered by position) into the
// InputEdits that apply them to a copy of the old tree, plus the
// hunks' ranges in the new file.
//
// The edits are returned in hunk order but must be applied to the
// tree from the last hunk to the first: applied in that order each
// edit's StartByte, OldEndByte, StartPoint and OldEndPoint are simply
// its position in the old file, NewEndByte is StartByte plus the
// length of the new hunk text, and NewEndPoint is StartPoint advanced
// over the new hunk text. Points are computed with one forward pass
// over each source.
func hunkInputEdits(oldSource, newSource []byte, hunks []hunk) ([]gotreesitter.InputEdit, []gotreesitter.Range) {
	edits := make([]gotreesitter.InputEdit, len(hunks))
	ranges := make([]gotreesitter.Range, len(hunks))
	var oldPoint, newPoint gotreesitter.Point
	oldPos, newPos := 0, 0
	for i, h := range hunks {
		oldPoint = advancePoint(oldPoint, oldSource[oldPos:h.start])
		startPoint := oldPoint
		oldEndPoint := advancePoint(startPoint, oldSource[h.start:h.oldEnd])

		newPoint = advancePoint(newPoint, newSource[newPos:h.newStart])
		newStartPoint := newPoint
		newEndPoint := advancePoint(newStartPoint, newSource[h.newStart:h.newEnd])

		newText := newSource[h.newStart:h.newEnd]
		edits[i] = gotreesitter.InputEdit{
			StartByte:   uint32(h.start),
			OldEndByte:  uint32(h.oldEnd),
			NewEndByte:  uint32(h.start + len(newText)),
			StartPoint:  startPoint,
			OldEndPoint: oldEndPoint,
			NewEndPoint: advancePoint(startPoint, newText),
		}
		ranges[i] = gotreesitter.Range{
			StartByte:  uint32(h.newStart),
			EndByte:    uint32(h.newEnd),
			StartPoint: newStartPoint,
			EndPoint:   newEndPoint,
		}
		oldPoint, oldPos = oldEndPoint, h.oldEnd
		newPoint, newPos = newEndPoint, h.newEnd
	}
	return edits, ranges
}

// isRuneStartAt reports whether pos is a UTF-8 rune start in b. The
// start and end of b count as rune starts.
func isRuneStartAt(b []byte, pos int) bool {
	if pos <= 0 || pos >= len(b) {
		return true
	}
	return utf8.RuneStart(b[pos])
}

// pointAt returns the point at the end of b, starting from the origin.
// Column counts bytes, not runes.
func pointAt(b []byte) gotreesitter.Point {
	return advancePoint(gotreesitter.Point{}, b)
}

// advancePoint returns the point reached by scanning b from pt.
func advancePoint(pt gotreesitter.Point, b []byte) gotreesitter.Point {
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

// wholeDocumentRange returns the range covering all of source.
func wholeDocumentRange(source []byte) gotreesitter.Range {
	return gotreesitter.Range{
		StartByte:  0,
		EndByte:    uint32(len(source)),
		StartPoint: gotreesitter.Point{},
		EndPoint:   pointAt(source),
	}
}
