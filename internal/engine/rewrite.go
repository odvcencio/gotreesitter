package engine

import (
	"fmt"
	"math"
	"sort"
)

// Rewriter collects source-text edits and applies them atomically.
// Edits target byte ranges (usually from Node.StartByte/EndByte).
// Apply returns new source bytes and InputEdit records for incremental reparsing.
// Rewriter is not safe for concurrent use.
type Rewriter struct {
	source []byte
	edits  []rewriteEdit
	err    error // the first edit whose node has no position
}

type rewriteEdit struct {
	startByte uint32
	endByte   uint32
	newText   []byte
}

// NewRewriter creates a Rewriter for the given source text.
func NewRewriter(source []byte) *Rewriter {
	return &Rewriter{source: source}
}

// Replace replaces the source text covered by node with newText.
func (r *Rewriter) Replace(node *Node, newText []byte) {
	if start, end, ok := r.nodeRange("Replace", node); ok {
		r.ReplaceRange(start, end, newText)
	}
}

// ReplaceRange replaces bytes in [startByte, endByte) with newText.
func (r *Rewriter) ReplaceRange(startByte, endByte uint32, newText []byte) {
	r.edits = append(r.edits, rewriteEdit{
		startByte: startByte,
		endByte:   endByte,
		newText:   newText,
	})
}

// InsertBefore inserts text immediately before node.
func (r *Rewriter) InsertBefore(node *Node, text []byte) {
	if start, _, ok := r.nodeRange("InsertBefore", node); ok {
		r.ReplaceRange(start, start, text)
	}
}

// InsertAfter inserts text immediately after node.
func (r *Rewriter) InsertAfter(node *Node, text []byte) {
	if _, end, ok := r.nodeRange("InsertAfter", node); ok {
		r.ReplaceRange(end, end, text)
	}
}

// Delete removes the source text covered by node.
func (r *Rewriter) Delete(node *Node) {
	if start, end, ok := r.nodeRange("Delete", node); ok {
		r.ReplaceRange(start, end, nil)
	}
}

// nodeRange returns the bytes that node covers, for the edit that method makes.
// A nil node, such as the result of a lookup that found nothing, and a node of
// a released tree cover none; their edit must not land at byte 0, so Apply
// reports it.
func (r *Rewriter) nodeRange(method string, node *Node) (start, end uint32, ok bool) {
	if node == nil || node.owner == nil ||
		node.owner.synthetic == nil && (!node.owner.isLiveCore() || node.core().H == 0) {
		if r.err == nil {
			r.err = fmt.Errorf("rewrite: %s got a node without a position: it is nil or its tree was released", method)
		}
		return 0, 0, false
	}
	return node.StartByte(), node.EndByte(), true
}

// Apply sorts edits, validates no overlaps, applies them, and returns the
// new source bytes plus InputEdit records for incremental reparsing.
// Returns an error if edits overlap, use reversed ranges, or extend beyond
// the source, and if a node given for an edit was nil or belongs to a released
// tree.
func (r *Rewriter) Apply() (newSource []byte, edits []InputEdit, err error) {
	if r.err != nil {
		return nil, nil, r.err
	}
	offsets := make([]uint64, 0, len(r.edits)*2)
	for _, e := range r.edits {
		offsets = append(offsets, uint64(e.startByte), uint64(e.endByte))
	}
	if err := checkRewriteBounds(uint64(len(r.source)), offsets...); err != nil {
		return nil, nil, err
	}
	if len(r.edits) == 0 {
		out := make([]byte, len(r.source))
		copy(out, r.source)
		return out, nil, nil
	}

	// Sort by startByte, then by endByte for stability.
	sorted := make([]rewriteEdit, len(r.edits))
	copy(sorted, r.edits)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].startByte != sorted[j].startByte {
			return sorted[i].startByte < sorted[j].startByte
		}
		return sorted[i].endByte < sorted[j].endByte
	})
	for _, edit := range sorted {
		if edit.startByte > edit.endByte || uint64(edit.endByte) > uint64(len(r.source)) {
			return nil, nil, fmt.Errorf("rewrite: invalid edit range [%d,%d) for source length %d",
				edit.startByte, edit.endByte, len(r.source))
		}
	}

	// Validate no overlaps: edit N's endByte <= edit N+1's startByte.
	// A zero-width insertion may share its point with a ranged edit, but
	// two zero-width insertions at the same point are rejected below.
	for i := 1; i < len(sorted); i++ {
		prev := sorted[i-1]
		cur := sorted[i]
		if prev.endByte > cur.startByte {
			return nil, nil, fmt.Errorf("rewrite: overlapping edits at bytes [%d,%d) and [%d,%d)",
				prev.startByte, prev.endByte, cur.startByte, cur.endByte)
		}
		// Two zero-width insertions at the same point overlap.
		if prev.startByte == prev.endByte && cur.startByte == cur.endByte &&
			prev.startByte == cur.startByte {
			return nil, nil, fmt.Errorf("rewrite: overlapping insertions at byte %d", prev.startByte)
		}
	}

	spans := make([]rewriteSpan, len(sorted))
	for i, e := range sorted {
		spans[i] = rewriteSpan{start: uint64(e.startByte), end: uint64(e.endByte), newLen: uint64(len(e.newText))}
	}
	if err := checkRewriteOutputBounds(uint64(len(r.source)), spans); err != nil {
		return nil, nil, err
	}

	// Build new source and InputEdit records.
	edits = make([]InputEdit, 0, len(sorted))
	var buf []byte
	pos := uint32(0)
	currentPoint := Point{}

	for _, e := range sorted {
		// Copy unchanged bytes before this edit.
		if e.startByte > pos {
			unchanged := r.source[pos:e.startByte]
			buf = append(buf, unchanged...)
			currentPoint = computeNewEndPoint(currentPoint, unchanged)
		}

		// Compute InputEdit.
		startByte := uint32(len(buf))
		startPoint := currentPoint
		oldSpan := r.source[e.startByte:e.endByte]
		oldEndPoint := computeNewEndPoint(startPoint, oldSpan)
		newEndPoint := computeNewEndPoint(startPoint, e.newText)
		oldEndByte := startByte + uint32(len(oldSpan))
		newEndByte := startByte + uint32(len(e.newText))

		edits = append(edits, InputEdit{
			StartByte:   startByte,
			OldEndByte:  oldEndByte,
			NewEndByte:  newEndByte,
			StartPoint:  startPoint,
			OldEndPoint: oldEndPoint,
			NewEndPoint: newEndPoint,
		})

		// Apply the edit.
		buf = append(buf, e.newText...)
		currentPoint = newEndPoint
		pos = e.endByte
	}

	// Copy remaining bytes after last edit.
	if pos < uint32(len(r.source)) {
		remaining := r.source[pos:]
		buf = append(buf, remaining...)
	}

	return buf, edits, nil
}

// ApplyToTree is a convenience that calls Apply(), then tree.Edit() for each
// edit, returning the new source ready for ParseIncremental.
func (r *Rewriter) ApplyToTree(tree *Tree) ([]byte, error) {
	newSource, edits, err := r.Apply()
	if err != nil {
		return nil, err
	}
	for _, e := range edits {
		tree.Edit(e)
	}
	return newSource, nil
}

// computeNewEndPoint computes the endpoint after inserting newText starting at startPoint.
func computeNewEndPoint(startPoint Point, newText []byte) Point {
	row := startPoint.Row
	col := startPoint.Column
	for _, b := range newText {
		if b == '\n' {
			row++
			col = 0
		} else {
			col++
		}
	}
	return Point{Row: row, Column: col}
}

// checkRewriteBounds reports whether sourceLen and every edit offset fit in
// a uint32, so Apply never narrows a larger value and drops the source tail.
func checkRewriteBounds(sourceLen uint64, editOffsets ...uint64) error {
	if sourceLen > math.MaxUint32 {
		return fmt.Errorf("rewrite: source length %d exceeds maximum %d", sourceLen, uint64(math.MaxUint32))
	}
	for _, off := range editOffsets {
		if off > math.MaxUint32 {
			return fmt.Errorf("rewrite: edit offset %d exceeds maximum %d", off, uint64(math.MaxUint32))
		}
	}
	return nil
}

// rewriteSpan is an edit's source range and replacement length.
type rewriteSpan struct {
	start, end, newLen uint64
}

// checkRewriteOutputBounds reports whether every edit's new end offset and the
// total output length fit in a uint32. spans must be sorted and must not
// overlap. The offsets are computed in uint64 so they cannot wrap.
func checkRewriteOutputBounds(sourceLen uint64, spans []rewriteSpan) error {
	var out, pos uint64
	for _, s := range spans {
		if s.start < pos || s.end < s.start || s.end > sourceLen {
			return fmt.Errorf("rewrite: invalid edit range [%d,%d) for source length %d", s.start, s.end, sourceLen)
		}
		out += s.start - pos
		out += s.newLen
		if out > math.MaxUint32 {
			return fmt.Errorf("rewrite: edit new end offset %d exceeds maximum %d", out, uint64(math.MaxUint32))
		}
		pos = s.end
	}
	out += sourceLen - pos
	if out > math.MaxUint32 {
		return fmt.Errorf("rewrite: output length %d exceeds maximum %d", out, uint64(math.MaxUint32))
	}
	return nil
}
