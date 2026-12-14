package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// stateSerialRecord is one match returned by NextCapture, copied out of the
// cursor-owned capture slice before the next call can overwrite it.
type stateSerialRecord struct {
	id            uint32
	serial        uint64
	returnedIndex uint32
	captures      []GenericCapture[*synthNode]
}

// drainNextCaptures drains NextCapture from cur and records every returned
// match. It fails the test if draining takes more than 30 seconds.
func drainNextCaptures(t *testing.T, cur *GenericCursor[*synthNode, *synthCursor]) []stateSerialRecord {
	t.Helper()
	done := make(chan []stateSerialRecord, 1)
	go func() {
		var records []stateSerialRecord
		for {
			m, idx, ok := cur.NextCapture()
			if !ok {
				break
			}
			records = append(records, stateSerialRecord{
				id:            m.ID,
				serial:        m.StateSerial,
				returnedIndex: idx,
				captures:      slices.Clone(m.Captures),
			})
		}
		done <- records
	}()
	select {
	case records := <-done:
		return records
	case <-time.After(30 * time.Second):
		t.Fatal("draining NextCapture did not finish within 30s")
		return nil
	}
}

func formatStateSerialRecords(records []stateSerialRecord) string {
	var b strings.Builder
	for i, r := range records {
		fmt.Fprintf(&b, "\n  %d: id=%d serial=%d returnedIndex=%d captureCount=%d captures=[", i, r.id, r.serial, r.returnedIndex, len(r.captures))
		for j, c := range r.captures {
			if j > 0 {
				b.WriteString(" ")
			}
			nodeID := -1
			if c.Node != nil {
				nodeID = c.Node.id
			}
			fmt.Fprintf(&b, "(index=%d node=%d)", c.Index, nodeID)
		}
		b.WriteString("]")
	}
	return b.String()
}

// checkStateSerialRecords checks the StateSerial contract over drained
// NextCapture records: a match holding captures never has serial 0, two
// matches that share an id and a capture count but hold different captures
// have different serials, and two matches that share an id, a serial and a
// capture count hold equal captures (the last two are the same condition
// read in both directions). When requireSplit is set it also requires at
// least one pair of differing matches to exist, so the checks cannot pass
// while examining nothing.
func checkStateSerialRecords(t *testing.T, records []stateSerialRecord, requireSplit, wantNoRecords bool) {
	t.Helper()
	if wantNoRecords {
		if len(records) != 0 {
			t.Fatalf("empty input returned %d matches, want none:%s", len(records), formatStateSerialRecords(records))
		}
		return
	}
	if len(records) == 0 {
		t.Fatal("draining NextCapture returned no matches")
	}
	for i, r := range records {
		if len(r.captures) > 0 && r.serial == 0 {
			t.Fatalf("record %d (id=%d, %d captures) has StateSerial 0:%s", i, r.id, len(r.captures), formatStateSerialRecords(records))
		}
	}
	foundSplit := false
	for i := 0; i < len(records); i++ {
		for j := i + 1; j < len(records); j++ {
			a := records[i]
			b := records[j]
			if a.id != b.id || len(a.captures) != len(b.captures) {
				continue
			}
			if slices.Equal(a.captures, b.captures) {
				continue
			}
			foundSplit = true
			if a.serial == b.serial {
				t.Fatalf("records %d and %d share id=%d, StateSerial %d and capture count %d but hold different captures:%s",
					i, j, a.id, a.serial, len(a.captures), formatStateSerialRecords(records))
			}
		}
	}
	if requireSplit && !foundSplit {
		t.Fatalf("no two returned matches share a match id and capture count while holding different captures; the StateSerial checks would examine nothing:%s",
			formatStateSerialRecords(records))
	}
}

// TestNextCaptureStateSerialTellsCopiesApart covers matches read from split
// states: copying a state shares the match id, so the id and the capture
// count alone do not tell the copies apart, but StateSerial must.
//
// The Python and JSON grammars are not available to tests in this package
// (the loaders for them live in packages that import this one), so the
// cases below use the synthetic language and tree cursor from the other
// tests in this package, shaped like the original inputs:
//
//   - a required capture followed by an optional capture inside a nested
//     node, over two candidate nodes (the shape of a Python function
//     definition whose parameters node holds two parameters);
//   - a repeated alternation with a capture over a JSON-style array of
//     three numbers separated by commas;
//   - empty input, which must return nothing.
func TestNextCaptureStateSerialTellsCopiesApart(t *testing.T) {
	lang := minimalTestLanguage()

	// Shape of "def f(a, b):" with the function definition as the document:
	// a name number, then an array (parameters) holding "(" a "," b ")".
	nameNode := &synthNode{id: 1, sym: 1, named: true, startByte: 3, endByte: 4}
	params := &synthNode{id: 2, sym: 7, named: true, startByte: 5, endByte: 11, children: []*synthNode{
		{id: 3, sym: 4, named: false, startByte: 5, endByte: 6},
		{id: 4, sym: 1, named: true, startByte: 6, endByte: 7},
		{id: 5, sym: 3, named: false, startByte: 7, endByte: 8},
		{id: 6, sym: 1, named: true, startByte: 9, endByte: 10},
		{id: 7, sym: 5, named: false, startByte: 10, endByte: 11},
	}}
	functionLike := &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: 11, children: []*synthNode{nameNode, params}}

	// Shape of "[1,2,3]": three numbers separated by commas inside an array.
	arrayLike := &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: 6, children: []*synthNode{
		{id: 1, sym: 1, named: true, startByte: 1, endByte: 2},
		{id: 2, sym: 3, named: false, startByte: 2, endByte: 3},
		{id: 3, sym: 1, named: true, startByte: 3, endByte: 4},
		{id: 4, sym: 3, named: false, startByte: 4, endByte: 5},
		{id: 5, sym: 1, named: true, startByte: 5, endByte: 6},
	}}

	cases := []struct {
		name          string
		query         string
		root          *synthNode
		empty         bool
		requireSplit  bool
		wantNoRecords bool
	}{
		{
			name:         "optional_capture_in_nested_node",
			query:        `(document (number) @n (array (number)? @p))`,
			root:         functionLike,
			requireSplit: true,
		},
		{
			name:  "repeated_alternation_capture",
			query: `(array ["," (number)]* @x)`,
			root:  arrayLike,
		},
		{
			name:          "empty_input",
			query:         `(array ["," (number)]* @x)`,
			root:          nil,
			empty:         true,
			wantNoRecords: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := Compile(lang, tc.query)
			if err != nil {
				t.Fatalf("Compile(%q) error = %v, want success", tc.query, err)
			}
			// The synthetic language has no parse tables, so analysis
			// marks child steps fallible and NextCapture never pauses
			// on a definite capture before a state is copied; each
			// copy would then get its own match id when read. With
			// tables from a real grammar the required steps are
			// guaranteed, the first capture is returned and its id
			// assigned before the copies diverge. Set the guaranteed
			// flag on the steps that are neither repeat pass-throughs
			// nor skippable alternatives to reproduce that pause; the
			// cursor still decides all matching and captures.
			for i := range q.steps {
				if !q.steps[i].isPassThrough && !q.steps[i].alternativeIsSkip {
					q.steps[i].rootPatternGuaranteed = true
				}
			}
			cur := NewGenericCursor[*synthNode, *synthCursor]()
			cur.Exec(q, newSynthCursor(lang, tc.root), tc.empty)
			records := drainNextCaptures(t, cur)
			t.Logf("drained %d NextCapture records:%s", len(records), formatStateSerialRecords(records))
			checkStateSerialRecords(t, records, tc.requireSplit, tc.wantNoRecords)
		})
	}
}

// TestStateSerialSurvivesListReuseAndSteal runs the synthetic shapes above
// with the capture-list pool bounded to 1, 2 or 3 lists by the cursor match
// limit. The bound forces lists to be reused from the free stack and taken
// from other states while earlier returns may still be recorded, so a
// returned serial must never come back holding different captures at the
// same capture count. Any two returned matches with the same StateSerial
// and the same capture count must hold equal captures. At least one bounded
// run must report DidExceedMatchLimit, so the test cannot pass without
// reaching the pool bound. The larger cases keep the same shapes with more
// siblings: the nested-node case uses 8 parameters instead of 2, and the
// repeated-alternation case uses 12 numbers instead of 3.
func TestStateSerialSurvivesListReuseAndSteal(t *testing.T) {
	lang := minimalTestLanguage()

	makeFunctionLike := func(paramCount int) *synthNode {
		nextID := 3
		pos := uint32(5)
		children := []*synthNode{{id: nextID, sym: 4, named: false, startByte: pos, endByte: pos + 1}}
		nextID++
		pos++
		for i := 0; i < paramCount; i++ {
			children = append(children, &synthNode{id: nextID, sym: 1, named: true, startByte: pos, endByte: pos + 1})
			nextID++
			pos++
			if i+1 < paramCount {
				children = append(children, &synthNode{id: nextID, sym: 3, named: false, startByte: pos, endByte: pos + 1})
				nextID++
				pos++
			}
		}
		children = append(children, &synthNode{id: nextID, sym: 5, named: false, startByte: pos, endByte: pos + 1})
		pos++
		params := &synthNode{id: 2, sym: 7, named: true, startByte: 5, endByte: pos, children: children}
		nameNode := &synthNode{id: 1, sym: 1, named: true, startByte: 3, endByte: 4}
		return &synthNode{id: 0, sym: 6, named: true, startByte: 0, endByte: pos, children: []*synthNode{nameNode, params}}
	}

	makeArrayLike := func(numberCount int) *synthNode {
		var children []*synthNode
		nextID := 1
		pos := uint32(1)
		for i := 0; i < numberCount; i++ {
			children = append(children, &synthNode{id: nextID, sym: 1, named: true, startByte: pos, endByte: pos + 1})
			nextID++
			pos++
			if i+1 < numberCount {
				children = append(children, &synthNode{id: nextID, sym: 3, named: false, startByte: pos, endByte: pos + 1})
				nextID++
				pos++
			}
		}
		return &synthNode{id: 0, sym: 7, named: true, startByte: 0, endByte: pos, children: children}
	}

	cases := []struct {
		name  string
		query string
		root  *synthNode
	}{
		{name: "optional_capture_in_nested_node", query: `(document (number) @n (array (number)? @p))`, root: makeFunctionLike(2)},
		{name: "optional_capture_in_nested_node_many_params", query: `(document (number) @n (array (number)? @p))`, root: makeFunctionLike(8)},
		{name: "repeated_alternation_capture", query: `(array ["," (number)]* @x)`, root: makeArrayLike(3)},
		{name: "repeated_alternation_capture_many_numbers", query: `(array ["," (number)]* @x)`, root: makeArrayLike(12)},
	}

	exceededLimit := false
	for _, tc := range cases {
		q, err := Compile(lang, tc.query)
		if err != nil {
			t.Fatalf("Compile(%q) error = %v, want success", tc.query, err)
		}
		// Keep the same guaranteed-step setup as the test above so
		// NextCapture pauses on the definite capture before copies
		// diverge.
		for i := range q.steps {
			if !q.steps[i].isPassThrough && !q.steps[i].alternativeIsSkip {
				q.steps[i].rootPatternGuaranteed = true
			}
		}
		for _, limit := range []uint32{1, 2, 3} {
			t.Run(fmt.Sprintf("%s_limit_%d", tc.name, limit), func(t *testing.T) {
				cur := NewGenericCursor[*synthNode, *synthCursor]()
				cur.SetMatchLimit(limit)
				cur.Exec(q, newSynthCursor(lang, tc.root), false)
				records := drainNextCaptures(t, cur)
				if cur.DidExceedMatchLimit() {
					exceededLimit = true
				}
				t.Logf("limit=%d exceeded=%v drained %d NextCapture records", limit, cur.DidExceedMatchLimit(), len(records))
				checkStateSerialRecords(t, records, false, false)
				type serialKey struct {
					serial uint64
					count  int
				}
				seen := make(map[serialKey]stateSerialRecord)
				for i, r := range records {
					key := serialKey{serial: r.serial, count: len(r.captures)}
					prev, ok := seen[key]
					if !ok {
						seen[key] = r
						continue
					}
					if !slices.Equal(prev.captures, r.captures) {
						t.Fatalf("records for limit %d share StateSerial %d and capture count %d but hold different captures (first at index via id=%d, later record %d via id=%d):%s",
							limit, r.serial, len(r.captures), prev.id, i, r.id, formatStateSerialRecords(records))
					}
				}
			})
		}
	}
	if !exceededLimit {
		t.Fatal("no run under match limits 1, 2 or 3 reported DidExceedMatchLimit; the pool bound was not reached")
	}
}
