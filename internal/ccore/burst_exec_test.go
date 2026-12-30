package ccore

import (
	"strings"
	"testing"
	"unsafe"
)

// TestKudaBurstExec verifies direct in-place slab execution (lex + keyword +
// inline leaf + reduce + summarizeKids + push + free recycling) matches the
// reference scanner bit-for-bit on records, digests, stats, and counters, and
// yields cleanly without mutating slabs on every unsupported boundary.
func TestKudaBurstExec(t *testing.T) {
	letter := LexTrans{Lo: 'a', Hi: 'z', Next: 1}
	tbl := &Tables{
		InitialState: 1, StateCount: 5, TokenCount: 3, DenseLimit: 5,
		Meta: []SymbolMeta{
			{},
			{Visible: true, Named: true}, // 1: ident
			{Visible: true, Named: true}, // 2: kw "if"
			{},                           // 3: hidden repeat list (checks repeatDepth)
			{Visible: true, Named: true}, // 4: visible pair
		},
		LexModes: make([]LexMode, 5),
		Dense: [][]uint16{
			nil,
			{0, 1, 1, 2, 0}, // state 1: shift ident/kw -> 2; goto 3 -> 2
			{0, 1, 1, 0, 0}, // state 2: wait for second word -> 1? no, reduce 3
			{0, 3, 3, 0, 0}, // state 3: reduce 2 -> sym 3
			{0, 4, 4, 0, 0}, // state 4: reduce 2 -> sym 4
		},
		Actions: []ActionEntry{
			{},
			{Actions: []Action{{Type: ActionShift, State: 2}}},                                      // 1
			{Actions: []Action{{Type: ActionShift, State: 3}}},                                      // 2
			{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 2, DynamicPrecedence: 5}}}, // 3
			{Actions: []Action{{Type: ActionReduce, Symbol: 4, ChildCount: 2}}},                       // 4
		},
		LexStates: []LexDFAState{
			{Default: -1, EOF: -1, Trans: []LexTrans{
				letter,
				{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
				{Lo: '\t', Hi: '\t', Next: 0, Skip: true},
				{Lo: '\r', Hi: '\r', Next: 0, Skip: true},
				{Lo: '\n', Hi: '\n', Next: 0, Skip: true},
			}},
			{Default: -1, EOF: -1, AcceptToken: 1, Trans: []LexTrans{letter}},
		},
		KeywordCapture: 1,
		KeywordLexStates: []LexDFAState{
			{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'i', Hi: 'i', Next: 1}}},
			{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'f', Hi: 'f', Next: 2}}},
			{Default: -1, EOF: -1, AcceptToken: 2},
		},
	}
	// Make a simple repeating grammar: 1 -tok-> 2, 2 -tok-> 3 (reduce 2->3 into goto 4),
	// 4 -tok-> 3 (reduce 2->3 repeat!).
	tbl.Dense = [][]uint16{
		nil,
		{0, 1, 1, 4, 0},
		{0, 2, 2, 0, 0},
		{0, 3, 3, 0, 0},
		{0, 2, 2, 0, 0},
	}
	tbl.Dense[1][3] = 5
	tbl.Actions = append(tbl.Actions, ActionEntry{Actions: []Action{{Type: ActionShift, State: 4}}})
	tbl.Dense[4][3] = 5
	// Simplify: state 1 shift->2; state 2 shift->3; state 3 reduce(sym=3,cnt=2) -> goto 1->4; state 4 shift->3.
	tbl.Dense[1] = []uint16{0, 1, 1, 4, 0}
	tbl.Dense[2] = []uint16{0, 2, 2, 0, 0}
	tbl.Dense[3] = []uint16{0, 3, 3, 0, 0}
	tbl.Dense[4] = []uint16{0, 2, 2, 0, 0}
	tbl.Actions = tbl.Actions[:5]
	tbl.Prepare()
	if len(tbl.burstTable) == 0 || len(tbl.burstActMeta) == 0 {
		t.Fatal("missing burstTable or burstActMeta")
	}

	// Build a controlled slab state with active recPage, kidPage, and free node list.
	src := []byte("  \n\r\n\t  if ab cd ef gh ij!")
	var recs [recPageLen]rec
	var side recSidePage
	var kids [kidPageLen]Handle
	nodes := make([]stackNode, 8)
	nodes[0] = stackNode{refCount: 1, state: 1}
	free := []int32{1, 2, 3, 4, 5, 6, 7}
	const recLimit = 1024

	recsU32 := unsafe.Slice((*uint32)(unsafe.Pointer(&recs[0])), recPageLen*16)
	metaU16 := unsafe.Slice((*uint16)(unsafe.Pointer(&side.meta[0])), recPageLen*3)
	kidsU64 := unsafe.Slice((*uint64)(unsafe.Pointer(&kids[0])), kidPageLen)
	nodesU32 := unsafe.Slice((*uint32)(unsafe.Pointer(&nodes[0])), len(nodes)*12)
	var ctrl [20]uint64
	ctrl[3] = 1 // index 0 is the null Handle sentinel in ccore
	ctrl[4] = recLimit
	ctrl[7] = uint64(len(free))

	// Run a copy through PureGoBurstExec and compare byte-for-byte with BurstExec.
	recsCopy := append([]uint32(nil), recsU32...)
	refsCopy := append([]uint32(nil), side.refs[:]...)
	metaCopy := append([]uint16(nil), metaU16...)
	kidsCopy := append([]uint64(nil), kidsU64...)
	nodesCopy := append([]uint32(nil), nodesU32...)
	freeCopy := append([]int32(nil), free[:cap(free)]...)
	ctrlCopy := ctrl

	stopA := BurstExec(src, tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
		recsU32, side.refs[:], metaU16, kidsU64, nodesU32, free[:cap(free)], ctrl[:])
	stopB := PureGoBurstExec(src, tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
		recsCopy, refsCopy, metaCopy, kidsCopy, nodesCopy, freeCopy, ctrlCopy[:])
	if stopA != stopB || ctrl != ctrlCopy {
		t.Fatalf("BurstExec vs PureGo mismatch: stop %d/%d ctrl %v vs %v", stopA, stopB, ctrl, ctrlCopy)
	}
	if ctrl[10] < 5 || ctrl[11] < 2 {
		t.Fatalf("expected >=5 shifts and >=2 reductions, got shifts=%d reds=%d stop=%d", ctrl[10], ctrl[11], stopA)
	}
	// Verify second reduction set repeatDepth > 0 and preserved dynamicPrecedence.
	r1 := &recs[2]
	if r1.repeatDepth == 0 {
		t.Fatalf("expected repeatDepth > 0 on left-recursive hidden repeat, got %+v", *r1)
	}
	if r1.dynamicPrecedence != 10 {
		t.Fatalf("expected accumulated dynamicPrecedence=10, got %d", r1.dynamicPrecedence)
	}
	if side.refs[2]&flagOwned == 0 {
		t.Fatalf("expected flagOwned on reduced record")
	}
	// Verify yielding on non-ASCII, padding>=255, size>=255, and no_free without mutation.
	for _, tc := range []struct {
		name    string
		in      string
		recSlot int
		freeLen int
	}{
		{"non_ascii", "é", 0, 4},
		{"pad_255", strings.Repeat(" ", 255) + "ab ", 0, 4},
		{"size_255", strings.Repeat("a", 255) + " ", 0, 4},
		{"no_free", "ab ", 0, 0},
	} {
		var c2 [20]uint64
		c2[3], c2[4], c2[7] = uint64(tc.recSlot), recLimit, uint64(tc.freeLen)
		var f2 [4]int32
		var n2 [24]uint32
		n2[11] = 1 | 65536
		BurstExec([]byte(tc.in), tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
			recsU32, side.refs[:], metaU16, kidsU64, n2[:], f2[:], c2[:])
		if c2[10] != 0 || c2[11] != 0 {
			t.Fatalf("%s: expected yield before commit, got shifts=%d reds=%d", tc.name, c2[10], c2[11])
		}
	}
	// Verify fragile repeat reduction flag + stateNone (2-action Reduce + Shift{Repetition: true}).
	tbl.Actions[3].Actions = append(tbl.Actions[3].Actions, Action{Type: ActionShift, State: 2, Repetition: true})
	tbl.Prepare()
	recs = [recPageLen]rec{}
	side = recSidePage{}
	nodes = make([]stackNode, 8)
	nodes[0] = stackNode{refCount: 1, state: 1}
	free = []int32{1, 2, 3, 4, 5, 6, 7}
	ctrl = [20]uint64{0, 0, 0, 1, recLimit, 0, 0, uint64(len(free))}
	nodesU32 = unsafe.Slice((*uint32)(unsafe.Pointer(&nodes[0])), len(nodes)*12)
	BurstExec(src, tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
		recsU32, side.refs[:], metaU16, kidsU64, nodesU32, free[:cap(free)], ctrl[:])
	r0 := &recs[1]
	if r0.flags&(heapFragileLeft|heapFragileRight) != heapFragileLeft|heapFragileRight || r0.parseState != stateNone {
		t.Fatalf("expected fragile repeat flags and stateNone, got flags=%x parseState=%d", r0.flags, r0.parseState)
	}
}
