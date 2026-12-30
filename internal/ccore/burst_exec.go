package ccore

import "unsafe"

// init verifies the exact binary layouts that burst_exec indexes directly on
// Go's active slabs (zero copy, zero allocation). Any layout change panics
// immediately at package init instead of silently corrupting memory.
func init() {
	if unsafe.Sizeof(rec{}) != 64 {
		panic("ccore: rec size changed (expected 64)")
	}
	if unsafe.Offsetof(rec{}.padding) != 0 ||
		unsafe.Offsetof(rec{}.size) != 12 ||
		unsafe.Offsetof(rec{}.lookaheadBytes) != 24 ||
		unsafe.Offsetof(rec{}.errorCost) != 28 ||
		unsafe.Offsetof(rec{}.childCount) != 32 ||
		unsafe.Offsetof(rec{}.childrenStart) != 36 ||
		unsafe.Offsetof(rec{}.visibleChildCount) != 40 ||
		unsafe.Offsetof(rec{}.namedChildCount) != 44 ||
		unsafe.Offsetof(rec{}.visibleDescendantCount) != 48 ||
		unsafe.Offsetof(rec{}.dynamicPrecedence) != 52 ||
		unsafe.Offsetof(rec{}.symbol) != 56 ||
		unsafe.Offsetof(rec{}.parseState) != 58 ||
		unsafe.Offsetof(rec{}.flags) != 60 ||
		unsafe.Offsetof(rec{}.repeatDepth) != 62 {
		panic("ccore: rec field offsets changed")
	}
	if unsafe.Sizeof(recMeta{}) != 6 ||
		unsafe.Offsetof(recMeta{}.productionID) != 0 ||
		unsafe.Offsetof(recMeta{}.firstLeafSymbol) != 2 ||
		unsafe.Offsetof(recMeta{}.firstLeafState) != 4 {
		panic("ccore: recMeta layout changed")
	}
	if unsafe.Sizeof(stackNode{}) != 48 ||
		unsafe.Offsetof(stackNode{}.link0Sub) != 0 ||
		unsafe.Offsetof(stackNode{}.position) != 8 ||
		unsafe.Offsetof(stackNode{}.link0Node) != 20 ||
		unsafe.Offsetof(stackNode{}.refCount) != 24 ||
		unsafe.Offsetof(stackNode{}.errorCost) != 28 ||
		unsafe.Offsetof(stackNode{}.nodeCount) != 32 ||
		unsafe.Offsetof(stackNode{}.dynPrec) != 36 ||
		unsafe.Offsetof(stackNode{}.extraLinks) != 40 ||
		unsafe.Offsetof(stackNode{}.state) != 44 ||
		unsafe.Offsetof(stackNode{}.linkCount) != 46 ||
		unsafe.Offsetof(stackNode{}.link0Pend) != 47 {
		panic("ccore: stackNode layout changed")
	}
	if unsafe.Sizeof(Length{}) != 12 ||
		unsafe.Offsetof(Length{}.bytes) != 0 ||
		unsafe.Offsetof(Length{}.row) != 4 ||
		unsafe.Offsetof(Length{}.col) != 8 {
		panic("ccore: Length layout changed")
	}
	if unsafe.Sizeof(Handle(0)) != 8 {
		panic("ccore: Handle size changed")
	}
}

func (p *Parser) canBurstExec() bool {
	return len(p.t.burstTable) != 0 && len(p.t.burstActMeta) != 0 &&
		!p.ext.staleDFA &&
		!p.reuseActive && !p.logging && !p.local.on &&
		!p.stepSlow && !p.reduceCheck && !p.noLinear && !p.ambObsOn &&
		p.logf == nil && p.progress == nil && p.scanProv == nil && p.streamProv == nil &&
		p.includedRanges == nil && len(p.includedDifferences) == 0
}

var burstExecStatsHook func(ctrl [20]uint64)

// runBurstExec runs full in-place straight-LR execution (lex + keyword +
// leaf + single-pass reduce + summarizeKids + push + free-list/nodesLen
// allocation) directly over Go's active slabs (and read-only previous rec page).
// On capacity yields (stop == 3), it rolls the exhausted rec/kid/node/free
// slab via Store/stack helpers and re-enters BurstExec so runBurst does not
// reclaim the rest of the parse.
func (p *Parser) runBurstExec(last *uint32) (Handle, uint32, bool) {
	id := p.heads[0].node
	n := &p.nodes[id]
	at := n.position.bytes
	if at < *last || n.errorCost != 0 || n.state == 0 || (p.cacheTok != 0 && p.cacheAt == at) || uint64(at) >= uint64(len(p.src)) {
		return 0, 0, true
	}
	if uint32(n.state) >= p.t.flatStates || p.t.burstTable[2+int(n.state)] == 0 {
		return 0, 0, true
	}
	if len(p.nodes) == 0 {
		return 0, 0, true
	}
	cur := &p.core.pc
	if cur.recPage < 0 {
		if uint64(len(p.recs))<<recShift > uint64(p.recLimit) {
			return 0, 3, true
		}
		p.growRec(cur)
	}
	if cur.kidPage < 0 {
		if uint32(len(p.kids)) >= p.core.kidPageLimit.Load() {
			return 0, 3, true
		}
		p.growKids(cur)
	}

	for {
		if p.led.Active() && p.opCount+1 >= operationsPerCheck {
			return 0, 0, true
		}
		if cur.recPage < 0 || cur.kidPage < 0 || cur.recPage >= len(p.recs) || cur.recPage >= len(p.refs) || cur.kidPage >= len(p.kids) {
			return 0, 0, true
		}
		side := p.refs[cur.recPage]
		recsU32 := unsafe.Slice((*uint32)(unsafe.Pointer(&p.recs[cur.recPage][0])), recPageLen*16)
		refsU32 := side.refs[:]
		metaU16 := unsafe.Slice((*uint16)(unsafe.Pointer(&side.meta[0])), recPageLen*3)
		prevPage := cur.recPage
		if prevPage > 0 && p.recs[prevPage-1] != nil && p.refs[prevPage-1] != nil {
			prevPage = cur.recPage - 1
		}
		prevSide := p.refs[prevPage]
		prevRecsU32 := unsafe.Slice((*uint32)(unsafe.Pointer(&p.recs[prevPage][0])), recPageLen*16)
		prevMetaU16 := unsafe.Slice((*uint16)(unsafe.Pointer(&prevSide.meta[0])), recPageLen*3)
		kidsU64 := unsafe.Slice((*uint64)(unsafe.Pointer(&p.kids[cur.kidPage][0])), kidPageLen)
		nodesBuf := p.nodes[:cap(p.nodes)]
		nodesU32 := unsafe.Slice((*uint32)(unsafe.Pointer(&nodesBuf[0])), len(nodesBuf)*12)
		var freeBuf []int32
		if cap(p.free) > 0 {
			freeBuf = p.free[:cap(p.free)]
		}
		var ctrl [20]uint64
		ctrl[0] = uint64(id)
		ctrl[1] = uint64(at)
		ctrl[2] = uint64(cur.recPage)
		ctrl[3] = uint64(cur.recSlot)
		ctrl[4] = uint64(p.recLimit)
		ctrl[5] = uint64(cur.kidPage)
		ctrl[6] = uint64(cur.kidOff)
		ctrl[7] = uint64(len(p.free))
		ctrl[18] = uint64(at)
		ctrl[19] = uint64(len(p.nodes))

		stop := BurstExec(
			p.src[at:],
			p.t.burstTable,
			p.t.burstActMeta,
			p.t.leafMetaFlags[:],
			recsU32,
			refsU32,
			metaU16,
			prevRecsU32,
			prevMetaU16,
			kidsU64,
			nodesU32,
			freeBuf,
			ctrl[:],
		)
		if burstExecStatsHook != nil {
			burstExecStatsHook(ctrl)
		}
		var seed Handle
		if ctrl[10] != 0 || ctrl[11] != 0 {
			p.heads[0].node = int32(ctrl[0])
			if ctrl[11] > 0 {
				p.heads[0].lookaheadWhenPaused = 0
			}
			cur.recSlot = int(ctrl[3])
			cur.kidOff = int(ctrl[6])
			p.free = p.free[:int(ctrl[7])]
			p.nodes = nodesBuf[:int(ctrl[19])]
			p.maxProcessed = max(1, p.maxProcessed)
			p.ops += int(ctrl[8])
			p.lexCalls += int(ctrl[9])
			p.tokens += int(ctrl[9])
			p.shifts += int(ctrl[10])
			p.reductions += int(ctrl[11])
			p.fastReductions += int(ctrl[11])
			p.nNode += int(ctrl[11])
			p.nLeaf += int(ctrl[12] - ctrl[11])
			if p.Store.led != nil {
				p.nKids += int(ctrl[13])
			}
			p.zeroNodes += int(ctrl[14])
			p.cacheTok = Handle(ctrl[15])
			p.cacheAt = uint32(ctrl[16])
			p.ext.cacheLast = p.heads[0].lastExternal
			*last = uint32(ctrl[1])
			if ctrl[16] == ctrl[1] && ctrl[15] != 0 {
				seed = Handle(ctrl[15])
			}
			if p.led.Active() && ctrl[8] > 0 && !p.checkProgress(int(ctrl[8])) {
				return 0, stop, false
			}
		}
		if stop != 3 || seed != 0 {
			return seed, stop, true
		}
		grew := false
		if cur.recSlot >= recPageLen {
			if uint64(len(p.recs))<<recShift > uint64(p.recLimit) {
				return 0, stop, true
			}
			p.growRec(cur)
			grew = true
		}
		if cur.kidOff+8 > kidPageLen {
			if uint32(len(p.kids)) >= p.core.kidPageLimit.Load() {
				return 0, stop, true
			}
			p.growKids(cur)
			grew = true
		}
		if len(p.free) == 0 && len(p.nodes) == cap(p.nodes) {
			p.nodes = grow(&p.led, p.nodes, 1)
			grew = true
		}
		if cap(p.free)-len(p.free) < 8 {
			p.free = grow(&p.led, p.free, 8)
			grew = true
		}
		if !grew {
			return 0, stop, true
		}
		id = p.heads[0].node
		n = &p.nodes[id]
		at = n.position.bytes
		if at < *last || n.errorCost != 0 || n.state == 0 || (p.cacheTok != 0 && p.cacheAt == at) || uint64(at) >= uint64(len(p.src)) {
			return 0, stop, true
		}
		if uint32(n.state) >= p.t.flatStates || p.t.burstTable[2+int(n.state)] == 0 {
			return 0, stop, true
		}
	}
}
