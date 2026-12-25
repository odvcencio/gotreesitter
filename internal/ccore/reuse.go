package ccore

// Node reuse from an old tree: C/reusable_node.h, C/parser.c ts_parser__reuse_node,
// ts_parser__breakdown_top_of_stack, ts_parser__breakdown_lookahead,
// ts_parser__has_included_range_difference, and
// C/stack.c ts_stack_pop_pending.

type reusableEntry struct { // C reusable_node.h StackEntry
	tree       Handle
	childIndex uint32
	byteOffset uint32
}

func (p *Parser) rnClear() { p.rn, p.rnLastExt = p.rn[:0], 0 } // reusable_node_clear

func (p *Parser) rnTree() Handle {
	if len(p.rn) > 0 {
		return p.rn[len(p.rn)-1].tree
	}
	return 0
}

// SetReuseCheck switches the cross-check of the reuse cursor's external-token
// shortcut (rnAdvanceAfterShift) on or off for this parser. Set it before
// parsing; it is off in normal use. While it is on, each use of the shortcut
// also walks the node and counts a difference (ReuseCheckStats).
func (p *Parser) SetReuseCheck(on bool) { p.reuseCheck = on }

// ReuseCheckStats returns, since the parser was made, the number of uses of the
// external-token shortcut that the cross-check compared and the number that
// differed from the walk.
func (p *Parser) ReuseCheckStats() (checked, differed int) {
	return p.reuseChecked, p.reuseDiffered
}

func (p *Parser) rnAdvance() { p.rnAdvanceAfterShift(0, 0) } // reusable_node_advance

// rnAdvanceAfterShift is rnAdvance after version shifted the handle shifted.
// When that handle is the reusable node itself and the node is internal, the
// head already holds the last external token that this advance needs, so the
// walk down the node is not repeated. Two facts make the head's value equal:
// shift copies only leaves (to set extra), so it pushed this node unchanged;
// and extShift stored lastExternalToken(pushed) in the head under the same
// guard as here, p.ext.active && hasExternalTokens(pushed) (ts_parser__shift,
// cgo_harness/internal/coracle/src/parser.c:918). Leaves are excluded because
// a copied leaf has a different handle than the one C keeps here, not
// because of cost.
func (p *Parser) rnAdvanceAfterShift(version int, shifted Handle) {
	last := p.rn[len(p.rn)-1]
	var totalBytes uint32
	var hasExt bool
	var childCount uint32
	if last.tree&1 == 0 {
		lr := p.rec(last.tree)
		totalBytes = lr.padding.bytes + lr.size.bytes
		hasExt = lr.flags&heapHasExternalTokens != 0
		childCount = lr.childCount
	} else {
		totalBytes = (uint32(last.tree>>48) & 0xff) + (uint32(last.tree>>56) & 0xff)
	}
	p.rnAdvanceKnown(version, shifted, totalBytes, hasExt, childCount)
}

func (p *Parser) rnAdvanceKnown(version int, shifted Handle, totalBytes uint32, hasExt bool, childCount uint32) {
	rn := p.rn
	n := len(rn) - 1
	last := rn[n]
	byteOffset := last.byteOffset + totalBytes
	if p.notes.was != nil && shifted != 0 {
		if childCount > 0 {
			p.keepNotes(last.byteOffset, byteOffset)
		} else if !p.local.on && p.symbol(last.tree) == p.t.KeywordCapture && p.isKeyword(last.tree) {
			p.noteWord(last.byteOffset) // it can have been a keyword
		}
	} else if p.local.on && !p.local.extras {
		p.local.extras = p.hasExtra(last.tree) // it is no longer there, or no longer the same
	}
	if hasExt {
		if p.ext.active && last.tree == shifted && childCount > 0 {
			p.rnLastExt = p.heads[version].lastExternal
			if p.reuseCheck {
				p.reuseChecked++
				if p.rnLastExt != p.lastExternalToken(last.tree) {
					p.reuseDiffered++
				}
			}
		} else {
			p.rnLastExt = p.lastExternalToken(last.tree)
		}
	}
	var next uint32
	var tr *rec
	for {
		popped := rn[n]
		if p.local.on && p.extra(popped.tree) {
			p.local.extras = true
		}
		rn = rn[:n]
		n--
		next = popped.childIndex + 1
		if n < 0 {
			p.rn = rn
			return
		}
		tree := rn[n].tree
		if tree&1 == 0 {
			tr = p.rec(tree)
			if tr.childCount > next {
				break
			}
		}
	}
	child := p.kidSpan(tr.childrenStart, tr.childCount)[next]
	if len(rn) == cap(rn) {
		rn = grow(&p.led, rn, 1)
	}
	rn = append(rn, reusableEntry{tree: child, childIndex: next, byteOffset: byteOffset})
	p.rn = rn
}

func (p *Parser) rnDescend() bool { // reusable_node_descend
	last := p.rn[len(p.rn)-1]
	if last.tree&1 == 0 {
		r := p.rec(last.tree)
		if r.childCount > 0 {
			first := p.kidSpan(r.childrenStart, r.childCount)[0]
			if len(p.rn) == cap(p.rn) {
				p.rn = grow(&p.led, p.rn, 1)
			}
			p.rn = append(p.rn, reusableEntry{tree: first, childIndex: 0, byteOffset: last.byteOffset})
			return true
		}
	}
	return false
}

func (p *Parser) rnAdvancePastLeaf() { // reusable_node_advance_past_leaf
	for p.rnDescend() {
	}
	p.rnAdvance()
}

func (p *Parser) rnReset(tree Handle) { // reusable_node_reset
	p.rnClear()
	if len(p.rn) == cap(p.rn) {
		p.rn = grow(&p.led, p.rn, 1)
	}
	p.rn = append(p.rn, reusableEntry{tree: tree})
	if !p.rnDescend() {
		p.rnClear()
	}
}

// C/parser.c:753 ts_parser__reuse_node. The record of the candidate is fetched
// once per candidate; the answers are the accessors' (symbol, totalSize,
// hasChanges, missing, isFragile).
func (p *Parser) reuseNode(version int, state *uint16, position uint32, lastExternal Handle, entry **ActionEntry, outLeafSym *Symbol) Handle {
	const heapCantReuse = heapHasChanges | heapMissing | heapFragileLeft | heapFragileRight
	for {
		if len(p.rn) == 0 {
			break
		}
		top := p.rn[len(p.rn)-1]
		result := top.tree
		if result == 0 {
			break
		}
		byteOffset := top.byteOffset
		var r *rec
		var sym Symbol
		var totalBytes uint32
		if result&1 == 0 {
			r = p.rec(result)
			sym = r.symbol
			totalBytes = r.padding.bytes + r.size.bytes
		} else {
			sym = Symbol((result >> 8) & 0xff)
			totalBytes = (uint32(result>>48) & 0xff) + (uint32(result>>56) & 0xff)
		}
		endByteOffset := byteOffset + totalBytes
		if sym == 0 {
			endByteOffset = ^uint32(0)
		}
		if byteOffset > position {
			if p.logf != nil {
				p.log("before_reusable_node symbol:%s", p.symName(sym))
			}
			break
		}
		if byteOffset < position {
			if p.logf != nil {
				p.log("past_reusable_node symbol:%s", p.symName(sym))
			}
			if endByteOffset > position && r != nil && r.childCount > 0 {
				if p.logf == nil && !p.local.on {
					kids := p.kidSpan(r.childrenStart, r.childCount)
					off := byteOffset
					var lastExtKid Handle
					pushed := false
					for i, k := range kids {
						var kBytes uint32
						var kHasExt bool
						var kSym Symbol
						if k&1 != 0 {
							kBytes = (uint32(k>>48) & 0xff) + (uint32(k>>56) & 0xff)
							kSym = Symbol((k >> 8) & 0xff)
						} else {
							kr := p.rec(k)
							kBytes = kr.padding.bytes + kr.size.bytes
							kHasExt = kr.flags&heapHasExternalTokens != 0
							kSym = kr.symbol
						}
						if kSym == 0 || off+kBytes > position {
							if p.ext.active && lastExtKid != 0 {
								p.rnLastExt = p.lastExternalToken(lastExtKid)
							}
							if len(p.rn) == cap(p.rn) {
								p.rn = grow(&p.led, p.rn, 1)
							}
							p.rn = append(p.rn, reusableEntry{tree: k, childIndex: uint32(i), byteOffset: off})
							pushed = true
							break
						}
						off += kBytes
						if kHasExt {
							lastExtKid = k
						}
					}
					if !pushed {
						if p.ext.active && lastExtKid != 0 {
							p.rnLastExt = p.lastExternalToken(lastExtKid)
						}
						p.rnAdvanceKnown(0, 0, totalBytes, r.flags&heapHasExternalTokens != 0, r.childCount)
					}
				} else {
					first := p.kidSpan(r.childrenStart, r.childCount)[0]
					if len(p.rn) == cap(p.rn) {
						p.rn = grow(&p.led, p.rn, 1)
					}
					p.rn = append(p.rn, reusableEntry{tree: first, childIndex: 0, byteOffset: byteOffset})
				}
			} else {
				var childCount uint32
				if r != nil {
					childCount = r.childCount
				}
				p.rnAdvanceKnown(0, 0, totalBytes, r != nil && r.flags&heapHasExternalTokens != 0, childCount)
			}
			continue
		}
		if p.ext.active && !p.extStateEq(p.rnLastExt, lastExternal) {
			if p.logf != nil {
				p.log("reusable_node_has_different_external_scanner_state symbol:%s", p.symName(sym))
			}
			// C skips the whole node. The states can be the same again after a token of it.
			if !p.local.on || !p.rnDescend() {
				p.rnAdvance()
			}
			continue
		}
		cantReuse := false
		var reason string
		if r != nil {
			if r.flags&heapCantReuse != 0 || sym == symError {
				cantReuse = true
				if p.logf != nil {
					switch {
					case r.flags&heapHasChanges != 0:
						reason = "has_changes"
					case sym == symError:
						reason = "is_error"
					case r.flags&heapMissing != 0:
						reason = "is_missing"
					default:
						reason = "is_fragile"
					}
				}
			}
		} else if uint64(result)&(inlHasChanges|inlMissing) != 0 || sym == symError {
			cantReuse = true
			if p.logf != nil {
				switch {
				case uint64(result)&inlHasChanges != 0:
					reason = "has_changes"
				case sym == symError:
					reason = "is_error"
				default:
					reason = "is_missing"
				}
			}
		}
		if !cantReuse && p.includedDifferenceIndex < len(p.includedDifferences) {
			end := endByteOffset
			if sym != 0 {
				if r != nil {
					end += r.lookaheadBytes
				} else {
					end += uint32(result>>44) & 0xf
				}
			}
			if p.includedDifferences.intersects(p.includedDifferenceIndex, byteOffset, end) {
				cantReuse = true
				reason = "contains_different_included_range"
			}
		}
		if cantReuse {
			if p.logf != nil {
				p.log("cant_reuse_node_%s tree:%s", reason, p.symName(sym))
			}
			if r != nil && r.childCount > 0 {
				first := p.kidSpan(r.childrenStart, r.childCount)[0]
				if len(p.rn) == cap(p.rn) {
					p.rn = grow(&p.led, p.rn, 1)
				}
				p.rn = append(p.rn, reusableEntry{tree: first, childIndex: 0, byteOffset: byteOffset})
			} else {
				p.rnAdvanceKnown(0, 0, totalBytes, r != nil && r.flags&heapHasExternalTokens != 0, 0)
				p.breakdownTopOfStack(version)
				*state = p.nodes[p.heads[version].node].state
			}
			continue
		}
		var leafSym Symbol
		var leafState, nodeState uint16
		var isKw bool
		var sizeBytes uint32
		if r != nil {
			if r.childCount == 0 {
				leafSym, leafState = r.symbol, r.parseState
			} else {
				m := p.recMeta(result)
				leafSym, leafState = m.firstLeafSymbol, m.firstLeafState
			}
			isKw = r.flags&heapKeyword != 0
			nodeState = r.parseState
			sizeBytes = r.size.bytes
		} else {
			leafSym = sym
			leafState = uint16(result >> 16)
			nodeState = leafState
			isKw = uint64(result)&inlKeyword != 0
			sizeBytes = uint32(result>>56) & 0xff
		}
		e := p.tableEntry(*state, leafSym)
		*entry = e
		// a word that is or begins with a keyword: the lexer can read it as that in another state
		word := p.local.on && leafSym == p.t.KeywordCapture && p.isKeyword(p.firstLeaf(result))
		if p.local.on && position == p.local.known {
			p.local.known = maxByte
		} else if p.local.on && (word || p.t.LexModes[*state] != p.t.LexModes[leafState]) || !p.canReuseFirstLeafFields(*state, leafSym, leafState, isKw, nodeState, sizeBytes, e) {
			if p.logf != nil {
				p.log("cant_reuse_node symbol:%s, first_leaf_symbol:%s", p.symName(sym), p.symName(leafSym))
			}
			p.rnAdvancePastLeaf()
			break
		}
		if p.logf != nil {
			p.log("reuse_node symbol:%s", p.symName(sym))
		}
		p.reusedNodes++
		p.reusedBytes += uint64(totalBytes)
		if totalBytes > p.largestReuse {
			p.largestReuse = totalBytes
		}
		*outLeafSym = leafSym
		return result
	}
	return 0
}

// C/parser.c:224 ts_parser__breakdown_lookahead.
func (p *Parser) breakdownLookahead(lookahead Handle, state uint16) Handle {
	didDescend := false
	tree := p.rnTree()
	for p.childCount(tree) > 0 && (p.parseState(tree) != state || p.local.on && !p.takesWhole()) {
		if p.logf != nil {
			p.log("state_mismatch sym:%s", p.symName(p.symbol(tree)))
		}
		p.rnDescend()
		tree = p.rnTree()
		didDescend = true
	}
	if didDescend {
		return tree
	}
	return lookahead
}

// popPending is C/stack.c ts_stack_pop_pending.
func (p *Parser) popPending(version int) []stackSlice {
	pop := p.iterCB(version, func(it *stackIter) (bool, bool) {
		if it.subtreeCount >= 1 {
			if it.pending {
				return true, true
			}
			return false, true
		}
		return false, false
	}, true)
	if len(pop) > 0 {
		p.renumber(pop[0].version, version)
		pop[0].version = version
	}
	return pop
}

// C/parser.c:176 ts_parser__breakdown_top_of_stack.
func (p *Parser) breakdownTopOfStack(version int) bool {
	didBreakDown := false
	pending := false
	for {
		pop := p.recSlices[:0]
		{
			values := p.popPending(version)
			if len(values) > cap(pop)-len(pop) {
				pop = grow(&p.led, pop, len(values))
			}
			pop = append(pop, values...)
		}
		p.recSlices = pop[:0]
		if len(pop) == 0 {
			break
		}
		didBreakDown = true
		pending = false
		for _, slice := range pop {
			state := p.nodes[p.heads[slice.version].node].state
			parent := slice.subtrees[0]
			for _, child := range p.children(parent) {
				pending = p.childCount(child) > 0
				if p.symbol(child) == symError {
					state = 0
				} else if !p.extra(child) {
					state = p.nextState(state, p.symbol(child))
				}
				p.push(slice.version, child, pending, state)
			}
			for _, tree := range slice.subtrees[1:] {
				p.push(slice.version, tree, false, state)
			}
			if p.logf != nil {
				p.log("breakdown_top_of_stack tree:%s", p.symName(p.symbol(parent)))
			}
			p.putBuf(slice.subtrees)
		}
		if !pending {
			break
		}
	}
	return didBreakDown
}
