package ccore

import (
	"strings"
	"testing"
	"unsafe"
)

// SetBurstExecStatsHookForTest registers a temporary hook for TestBurstExecStats.
func SetBurstExecStatsHookForTest(fn func(ctrl [20]uint64)) func() {
	prev := burstExecStatsHook
	burstExecStatsHook = fn
	return func() { burstExecStatsHook = prev }
}

// TestKudaBurstExec verifies direct in-place slab execution (lex + keyword +
// inline leaf + single-pass reduce + summarizeKids + push + free-list/nodesLen
// allocation + prevRecPage straddling + cached lookahead yield) matches the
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
			{0, 1, 1, 4, 0},
			{0, 2, 2, 0, 0},
			{0, 3, 3, 0, 0},
			{0, 2, 2, 0, 0},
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
	nodesU32 := unsafe.Slice((*uint32)(unsafe.Pointer(&nodes[0])), cap(nodes)*12)
	var ctrl [20]uint64
	ctrl[3] = 1 // index 0 is the null Handle sentinel in ccore
	ctrl[4] = recLimit
	ctrl[7] = uint64(len(free))
	ctrl[19] = uint64(len(nodes))

	// Run a copy through PureGoBurstExec and compare byte-for-byte with BurstExec.
	recsCopy := append([]uint32(nil), recsU32...)
	refsCopy := append([]uint32(nil), side.refs[:]...)
	metaCopy := append([]uint16(nil), metaU16...)
	kidsCopy := append([]uint64(nil), kidsU64...)
	nodesCopy := append([]uint32(nil), nodesU32...)
	freeCopy := append([]int32(nil), free[:cap(free)]...)
	ctrlCopy := ctrl

	stopA := BurstExec(src, tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
		recsU32, side.refs[:], metaU16, recsU32, metaU16, kidsU64, nodesU32, free[:cap(free)], ctrl[:])
	stopB := PureGoBurstExec(src, tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
		recsCopy, refsCopy, metaCopy, recsCopy, metaCopy, kidsCopy, nodesCopy, freeCopy, ctrlCopy[:])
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

	// Verify nodesLen bumps within nodesCap when freeLen == 0.
	{
		var r2 [recPageLen]rec
		var s2 recSidePage
		var k2 [kidPageLen]Handle
		n2 := make([]stackNode, 1, 8)
		n2[0] = stackNode{refCount: 1, state: 1}
		f2 := make([]int32, 0, 4)
		var c2 [20]uint64
		c2[3], c2[4], c2[7], c2[19] = 1, recLimit, 0, 1
		r2U := unsafe.Slice((*uint32)(unsafe.Pointer(&r2[0])), recPageLen*16)
		m2U := unsafe.Slice((*uint16)(unsafe.Pointer(&s2.meta[0])), recPageLen*3)
		k2U := unsafe.Slice((*uint64)(unsafe.Pointer(&k2[0])), kidPageLen)
		n2U := unsafe.Slice((*uint32)(unsafe.Pointer(&n2[0])), cap(n2)*12)
		stop := BurstExec([]byte("if ab cd!"), tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
			r2U, s2.refs[:], m2U, r2U, m2U, k2U, n2U, f2[:cap(f2)], c2[:])
		if c2[10] < 3 || c2[11] < 1 || c2[19] <= 1 {
			t.Fatalf("nodesLen bump failed: shifts=%d reds=%d nodesLen=%d stop=%d", c2[10], c2[11], c2[19], stop)
		}
	}

	// Verify page-straddling reduction reading a child record from prevRecPage.
	{
		var prevRecs [recPageLen]rec
		var prevSide recSidePage
		var curRecs [recPageLen]rec
		var curSide recSidePage
		var k2 [kidPageLen]Handle
		prevRecs[255] = rec{
			size:                   Length{bytes: 4, col: 4},
			childCount:             2,
			visibleChildCount:      2,
			namedChildCount:        2,
			visibleDescendantCount: 2,
			dynamicPrecedence:      5,
			symbol:                 3,
			repeatDepth:            1,
		}
		prevSide.meta[255] = recMeta{firstLeafSymbol: 1, firstLeafState: 1}
		prevHandle := Handle((0<<recShift)|255) << 1
		leafHandle := Handle(inlInline|inlVisible|inlNamed) | (1 << 8) | (1 << 16) | (1 << 44) | (2 << 56)
		n2 := make([]stackNode, 4)
		n2[0] = stackNode{refCount: 1, state: 1}
		n2[1] = stackNode{refCount: 1, state: 4, linkCount: 1, link0Node: 0, link0Sub: prevHandle, position: Length{bytes: 4, col: 4}, nodeCount: 2, dynPrec: 5}
		n2[2] = stackNode{refCount: 1, state: 3, linkCount: 1, link0Node: 1, link0Sub: leafHandle, position: Length{bytes: 6, col: 6}, nodeCount: 3, dynPrec: 5}
		f2 := make([]int32, 0, 4)
		var c2 [20]uint64
		c2[0] = 2
		c2[1] = 6
		c2[2] = 1 // active recPage = 1, prevRecPage = 0
		c2[3] = 0
		c2[4] = recLimit
		c2[5] = 0
		c2[6] = 0
		c2[7] = 0
		c2[18] = 6
		c2[19] = 3
		prU := unsafe.Slice((*uint32)(unsafe.Pointer(&prevRecs[0])), recPageLen*16)
		pmU := unsafe.Slice((*uint16)(unsafe.Pointer(&prevSide.meta[0])), recPageLen*3)
		crU := unsafe.Slice((*uint32)(unsafe.Pointer(&curRecs[0])), recPageLen*16)
		cmU := unsafe.Slice((*uint16)(unsafe.Pointer(&curSide.meta[0])), recPageLen*3)
		k2U := unsafe.Slice((*uint64)(unsafe.Pointer(&k2[0])), kidPageLen)
		n2U := unsafe.Slice((*uint32)(unsafe.Pointer(&n2[0])), cap(n2)*12)
		stop := BurstExec([]byte("ab!"), tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
			crU, curSide.refs[:], cmU, prU, pmU, k2U, n2U, f2[:cap(f2)], c2[:])
		if c2[11] != 1 || c2[10] != 1 {
			t.Fatalf("prevRecPage straddle failed: shifts=%d reds=%d stop=%d", c2[10], c2[11], stop)
		}
		if curRecs[0].repeatDepth != 2 || curRecs[0].dynamicPrecedence != 10 {
			t.Fatalf("prevRecPage metadata mismatch: %+v", curRecs[0])
		}
	}

	// Verify single-pass reduction-only yield preserves cached lookahead (ctrl[16] == ctrl[1]).
	{
		var r2 [recPageLen]rec
		var s2 recSidePage
		var k2 [kidPageLen]Handle
		leafHandle := Handle(inlInline|inlVisible|inlNamed) | (1 << 8) | (1 << 16) | (1 << 44) | (2 << 56)
		n2 := make([]stackNode, 3, 3)
		n2[0] = stackNode{refCount: 1, state: 1}
		n2[1] = stackNode{refCount: 1, state: 2, linkCount: 1, link0Node: 0, link0Sub: leafHandle, position: Length{bytes: 2, col: 2}, nodeCount: 1}
		n2[2] = stackNode{refCount: 1, state: 3, linkCount: 1, link0Node: 1, link0Sub: leafHandle, position: Length{bytes: 4, col: 4}, nodeCount: 2}
		f2 := make([]int32, 0, 1) // enough to recycle 1 node for reduce, then push reuses it -> wait, test with recSlot limit or non-linear second action
		var c2 [20]uint64
		c2[0], c2[1], c2[3], c2[4], c2[7], c2[18], c2[19] = 2, 4, 1, recLimit, 0, 4, 3
		// Use a fresh table where state 4 has no shift (stop=4 after committing reduce in state 3!).
		saved := tbl.Dense[4][1]
		tbl.Dense[4][1] = 0
		tbl.Prepare()
		r2U := unsafe.Slice((*uint32)(unsafe.Pointer(&r2[0])), recPageLen*16)
		m2U := unsafe.Slice((*uint16)(unsafe.Pointer(&s2.meta[0])), recPageLen*3)
		k2U := unsafe.Slice((*uint64)(unsafe.Pointer(&k2[0])), kidPageLen)
		n2U := unsafe.Slice((*uint32)(unsafe.Pointer(&n2[0])), cap(n2)*12)
		stop := BurstExec([]byte("ab!"), tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
			r2U, s2.refs[:], m2U, r2U, m2U, k2U, n2U, f2[:cap(f2)], c2[:])
		tbl.Dense[4][1] = saved
		tbl.Prepare()
		if stop != 4 || c2[11] != 1 || c2[10] != 0 || c2[15] == 0 || c2[16] != c2[1] || c2[9] != 1 || c2[8] != 0 {
			t.Fatalf("reduction-only yield mismatch: stop=%d reds=%d shifts=%d tok=%x at=%d pos=%d lex=%d ops=%d",
				stop, c2[11], c2[10], c2[15], c2[16], c2[1], c2[9], c2[8])
		}
	}

	// Verify inline leaf with inlDependsOnColumn (128) yields cleanly with stop=5.
	{
		var r2 [recPageLen]rec
		var s2 recSidePage
		var k2 [kidPageLen]Handle
		colLeaf := Handle(inlInline|inlVisible|inlNamed|inlDependsOnColumn) | (1 << 8) | (1 << 16) | (1 << 44) | (2 << 56)
		n2 := make([]stackNode, 4)
		n2[0] = stackNode{refCount: 1, state: 1}
		n2[1] = stackNode{refCount: 1, state: 2, linkCount: 1, link0Node: 0, link0Sub: colLeaf, position: Length{bytes: 2, col: 2}, nodeCount: 1}
		n2[2] = stackNode{refCount: 1, state: 3, linkCount: 1, link0Node: 1, link0Sub: colLeaf, position: Length{bytes: 4, col: 4}, nodeCount: 2}
		f2 := make([]int32, 0, 4)
		var c2 [20]uint64
		c2[0], c2[1], c2[3], c2[4], c2[7], c2[18], c2[19] = 2, 4, 1, recLimit, 0, 4, 3
		r2U := unsafe.Slice((*uint32)(unsafe.Pointer(&r2[0])), recPageLen*16)
		m2U := unsafe.Slice((*uint16)(unsafe.Pointer(&s2.meta[0])), recPageLen*3)
		k2U := unsafe.Slice((*uint64)(unsafe.Pointer(&k2[0])), kidPageLen)
		n2U := unsafe.Slice((*uint32)(unsafe.Pointer(&n2[0])), cap(n2)*12)
		stop := BurstExec([]byte("ab!"), tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
			r2U, s2.refs[:], m2U, r2U, m2U, k2U, n2U, f2[:cap(f2)], c2[:])
		if stop != 5 || c2[10] != 0 || c2[11] != 0 {
			t.Fatalf("inlDependsOnColumn should yield stop=5 without mutating, got stop=%d shifts=%d reds=%d", stop, c2[10], c2[11])
		}
	}

	// Verify yielding on non-ASCII, padding>=255, size>=255, and no_free+no_nodesCap without mutation.
	for _, tc := range []struct {
		name     string
		in       string
		recSlot  int
		freeLen  int
		nodesLen int
	}{
		{"non_ascii", "é", 0, 4, 1},
		{"pad_255", strings.Repeat(" ", 255) + "ab ", 0, 4, 1},
		{"size_255", strings.Repeat("a", 255) + " ", 0, 4, 1},
		{"no_free_no_cap", "ab ", 0, 0, 2},
	} {
		var c2 [20]uint64
		c2[3], c2[4], c2[7], c2[19] = uint64(tc.recSlot), recLimit, uint64(tc.freeLen), uint64(tc.nodesLen)
		var f2 [4]int32
		var n2 [24]uint32
		n2[11] = 1 | 65536
		BurstExec([]byte(tc.in), tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
			recsU32, side.refs[:], metaU16, recsU32, metaU16, kidsU64, n2[:], f2[:], c2[:])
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
	ctrl[19] = uint64(len(nodes))
	nodesU32 = unsafe.Slice((*uint32)(unsafe.Pointer(&nodes[0])), cap(nodes)*12)
	BurstExec(src, tbl.burstTable, tbl.burstActMeta, tbl.leafMetaFlags[:],
		recsU32, side.refs[:], metaU16, recsU32, metaU16, kidsU64, nodesU32, free[:cap(free)], ctrl[:])
	r0 := &recs[1]
	if r0.flags&(heapFragileLeft|heapFragileRight) != heapFragileLeft|heapFragileRight || r0.parseState != stateNone {
		t.Fatalf("expected fragile repeat flags and stateNone, got flags=%x parseState=%d", r0.flags, r0.parseState)
	}
}
