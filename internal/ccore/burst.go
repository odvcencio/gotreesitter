package ccore

import "bytes"

// canBurst excludes paths of C/parser.c:1598 that can observe or change
// the choice of lookahead or action. The ledger still polls at each
// operationsPerCheck boundary, before the next step changes the store.
func (p *Parser) canBurst() bool {
	return len(p.t.burstTable) != 0 && !p.ext.staleDFA && !p.reuseActive && !p.logging && !p.local.on &&
		!p.stepSlow && !p.reduceCheck && !p.noLinear && !p.ambObsOn &&
		p.logf == nil && p.progress == nil && p.scanProv == nil && p.streamProv == nil &&
		p.includedRanges == nil && len(p.includedDifferences) == 0
}

// runBurst implements consecutive single-head steps of C/parser.c:1598.
// Copy only states above the first extra or shared link. The kernel can
// inspect more input than it consumes. Only a shift commits the reductions
// before it. Go still owns storage, progress checks and stack growth.
func (p *Parser) runBurst(last *uint32, scratch *burstScratch) bool {
	id := p.heads[0].node
	n := &p.nodes[id]
	at := n.position.bytes
	if at < *last || n.errorCost != 0 || n.state == 0 || (p.cacheTok != 0 && p.cacheAt == at) || uint64(at) >= uint64(len(p.src)) {
		return true
	}
	if uint32(n.state) >= p.t.flatStates || p.t.burstTable[2+int(n.state)] == 0 {
		return true
	}
	// Slide the workspace so the oldest copied state is always w[1].
	// This leaves a constant stack floor in the kernel.
	j := burstHistory
	for {
		nd := &p.nodes[id]
		scratch[j] = uint32(nd.state)
		if j == 1 || nd.linkCount != 1 || nd.refCount != 1 || nd.link0Sub == 0 || p.extra(nd.link0Sub) {
			break
		}
		id = nd.link0Node
		j--
	}
	w := scratch[j-1 : j-1+burstWords]
	w[0] = uint32(burstHistory + 1 - j)
	src := p.src[at:]
	LrBurst(src[:min(len(src), burstBytes)], p.t.burstTable, w)
	committed := burstCommitted(w)
	pos := at
	for j := burstOutput; j < committed; {
		state := p.nodes[p.heads[0].node].state
		p.maxProcessed = max(1, p.maxProcessed)
		p.ops++
		if p.led.Active() && !p.checkProgress(1) {
			return false
		}
		p.lexCalls++
		p.tokens++
		cmd := w[j]
		start, end := at+((cmd>>9)&1023), at+(cmd>>20)
		padding, size := start-pos, end-start
		sym := Symbol(uint8(cmd))
		// C/subtree.c:166. Allocate a heap leaf before any reductions
		// consuming its lookahead, in the same order as nativeLex.
		var h Handle
		if cmd&(1<<19) != 0 || padding >= 255 || size >= 255 {
			h = p.newLeaf(sym, burstLength(p.src[pos:start]), burstLength(p.src[start:end]), 1, state, cmd&256 != 0, false, false)
		} else {
			flags := p.t.leafMetaFlags[uint8(cmd)]
			if cmd&256 != 0 {
				flags |= inlKeyword
			}
			h = Handle(flags | uint64(sym)<<8 | uint64(state)<<16 | uint64(padding)<<32 |
				1<<44 | uint64(padding)<<48 | uint64(size)<<56)
		}
		// A pure shift preserves the scanner state used by cachedToken.
		p.cacheTok, p.cacheAt, p.ext.cacheLast = h, pos, p.heads[0].lastExternal
		j++
		for w[j]&(1<<31) != 0 {
			p.reduceBurst(&p.t.Actions[uint16(w[j])], uint16(w[j]>>16)&0x7fff)
			j++
		}
		p.shifts++
		p.push(0, h, false, uint16(w[j]))
		pos = end
		j++
	}
	*last = pos
	return true
}

const (
	burstHistory = 32
	burstBytes   = 1024
	burstOutput  = 256
	burstWords   = burstOutput + 768
)

type burstScratch [burstWords + burstHistory - 1]uint32

// Only shift states fit in 15 bits. Drop a speculative token and its
// reductions when the kernel returns partway through a step.
func burstCommitted(w []uint32) int {
	end := int(w[0])
	for end > burstOutput && w[end-1] >= 32768 {
		end--
	}
	return end
}

// C/length.h point_add for ASCII. A newline resets the byte column.
func burstLength(s []byte) Length {
	n := uint32(len(s))
	last := bytes.LastIndexByte(s, '\n')
	if last < 0 {
		return Length{bytes: n, col: n}
	}
	rows := uint32(1)
	if last > 0 {
		rows = uint32(ScanNewlines(s[:last+1]))
	}
	return Length{bytes: n, row: rows, col: n - uint32(last) - 1}
}

// reduceBurst applies C/parser.c:937 to a verified chain of single-owner
// links. The plan supplies the goto. Fill the current pages directly when
// there is space, otherwise leave growth and the ledger to the usual path.
func (p *Parser) reduceBurst(e *ActionEntry, next uint16) {
	a := e.first
	fragile := e.fastKind == actionKindRepeatReduce
	n := int(a.ChildCount)
	if n == 0 {
		p.reductions++
		// The general pop creates the empty record and preserves version
		// bookkeeping. There is no existing link to overwrite in place.
		version := p.reduce(0, a.Symbol, 0, int32(a.DynamicPrecedence), a.ProductionID, fragile, false)
		p.renumber(version, 0)
		return
	}
	cur := &p.core.pc
	idx := uint32(cur.recPage)<<recShift | uint32(cur.recSlot)
	if cur.recSlot >= recPageLen || idx > p.recLimit || cur.kidOff+n > kidPageLen || cap(p.free)-len(p.free) < n-1 {
		if !p.reduceLinearInPlace(a.Symbol, uint32(n), int32(a.DynamicPrecedence), a.ProductionID, fragile, false) {
			panic("ccore: invalid linear burst")
		}
		return
	}
	head := &p.heads[0]
	dst := &p.nodes[head.node]
	kids := p.kids[cur.kidPage][cur.kidOff : cur.kidOff+n]
	kids[n-1] = dst.link0Sub
	id := dst.link0Node
	for j := n - 2; j >= 0; j-- {
		link := &p.nodes[id]
		kids[j] = link.link0Sub
		p.free = p.free[:len(p.free)+1]
		p.free[len(p.free)-1] = id
		id = link.link0Node
	}
	pred := &p.nodes[id]
	side := p.refs[cur.recPage]
	r := &p.recs[cur.recPage][cur.recSlot]
	m := &side.meta[cur.recSlot]
	side.refs[cur.recSlot] |= flagOwned
	m.productionID = a.ProductionID
	r.symbol = a.Symbol
	if a.Symbol < 256 {
		r.flags = p.t.heapMetaFlags[a.Symbol]
	} else {
		r.flags = 0
		vis, named := p.meta(a.Symbol)
		if vis {
			r.flags |= heapVisible
		}
		if named {
			r.flags |= heapNamed
		}
	}
	r.childCount = uint32(n)
	r.childrenStart = uint32(cur.kidPage)<<kidShift | uint32(cur.kidOff)
	cur.recSlot++
	cur.kidOff += n
	if p.Store.led != nil {
		p.nKids += n
	}
	p.nNode++
	p.reductions++
	p.fastReductions++
	p.summarizeKids(r, m, kids)
	if r.size.bytes == 0 {
		p.zeroNodes++
	}
	r.parseState = pred.state
	if fragile {
		r.flags |= heapFragileLeft | heapFragileRight
		r.parseState = stateNone
	}
	r.dynamicPrecedence += int32(a.DynamicPrecedence)
	head.lookaheadWhenPaused = 0
	dst.state = next
	dst.link0Sub, dst.link0Node, dst.link0Pend = Handle(idx)<<1, id, false
	dst.errorCost = pred.errorCost + r.errorCost
	dst.nodeCount = pred.nodeCount + r.visibleDescendantCount + uint32(r.flags&heapVisible)
	dst.dynPrec = pred.dynPrec + r.dynamicPrecedence
	// The reduction covers exactly the popped links, so the head keeps its position.
}
