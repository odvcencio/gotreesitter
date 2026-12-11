package query

import (
	"slices"
	"testing"
)

// A predicate on a capture dropped by C's per-step cap (MAX_STEP_CAPTURE_COUNT
// 3, C/query.c:27,987-994) has no nodes in the match. Matching go-tree-sitter
// (#eq? on a capture with no nodes passes), such a predicate passes
// vacuously, so every (number) matches with only @c1..@c3.
func TestCompilePredicateOnDroppedCapturePassesVacuously(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, `((number) @c1 @c2 @c3 @c4 @c5 (#eq? @c5 "1"))`)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	src := []byte("12")
	num1 := &synthNode{id: 1, sym: 1, named: true, startByte: 0, endByte: 1}
	num2 := &synthNode{id: 2, sym: 1, named: true, startByte: 1, endByte: 2}
	root := &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: 2, children: []*synthNode{num1, num2}}

	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, root), false)
	var matches [][]string
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		if !cur.SatisfiesTextPredicates(m, src) {
			continue
		}
		var names []string
		for _, capItem := range m.Captures {
			names = append(names, q.CaptureNameForID(uint32(capItem.Index)))
		}
		matches = append(matches, names)
	}
	if len(matches) != 2 {
		t.Fatalf("matches: got %d (%v), want 2 (predicate on dropped @c5 passes vacuously)", len(matches), matches)
	}
	for _, names := range matches {
		if !slices.Equal(names, []string{"c1", "c2", "c3"}) {
			t.Fatalf("captures: got %v, want [c1 c2 c3]", names)
		}
	}
}
