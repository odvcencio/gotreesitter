package ccore

import "unsafe"

// Config names what a Parser needs from the root package.
type Config struct {
	Tables  *Tables
	Scanner ExtScanner  // nil when the language has no external scanner
	Nodes   *NodeTables // data for the node readers (node.go); nil when the adapter gives none
	checked *Tables     // the tables that CheckTables found good
}

// Parser is one parsing context (C TSParser).
//
// A *Parser is NOT safe for concurrent use: it carries mutable parse state
// (scratch buffers, scanner/provider bindings and counters shared across
// calls). Use one *Parser per goroutine, or serialize all calls on a single
// *Parser with an external lock; do not call methods on the same *Parser
// concurrently.
type Parser struct {
	testLimits *storeLimits // lowered store limits for stores this parser creates (tests only)

	// The balance step (subtree.go): zeroNodes counts the internal nodes of byte
	// size zero that the parse made (a statistic); multi holds, for each new
	// record that the finished tree reaches more than once, the owners beyond the
	// first (found before balancing, for every tree).
	zeroNodes, balanceChecks, balanceRefusals int
	multi                                     map[Handle]uint32
	seen                                      []Handle // scratch of findMulti
	hintRec, hintKid                          int      // pages the last fresh store took (api.go, pageHint)
	compressTmp                               []Handle // scratch of balance (compress's stack)
	reachBits                                 []uint64 // scratch of findMultiBits: one mark bit per record slot
	preBalance                                func()   // tests only: runs before the balance step
	Store
	nodeTables *NodeTables
	t          *Tables
	scanner    ExtScanner
	src        []byte
	scanProv   ScanProvider // bound for the length of one parse (api.go ParseWithScan); nil walks the automaton
	nodes      []stackNode
	free       []int32
	linkPool   []linkOverflow
	linkFree   []int32
	heads      []stackHead
	slices     []stackSlice
	iters      []stackIter
	bufs       [][]Handle
	trailing   []Handle
	trail2     []Handle
	scratch    []Handle

	// recovery scratch (recover.go)
	recSlices []stackSlice
	reduceSet []reduceAction
	// incremental parsing (reuse.go, edit.go)
	rn                []reusableEntry
	rnLastExt         Handle // C ReusableNode.last_external_token
	reuseCheck        bool   // tests: cross-check the external-token shortcut (SetReuseCheck)
	reuseChecked      int
	reuseDiffered     int
	reuseActive       bool
	reusedNodes       int
	reusedBytes       uint64
	largestReuse      uint32
	finished          Handle
	ops               int // steps of the parse loop in this parse (stop hook)
	stopAt            int
	stopPanics        bool
	stepSlow          bool // stopAt > 0 || hasWorkLimits
	ambObsOn          bool // ambObs != nil
	cacheTok          Handle
	cacheAt           uint32
	accepts           int
	logf              func(string)
	progress          func(offset uint32, hasError bool) bool // C parse_options.progress_callback, see SetProgress
	curByte           uint32                                  // C parse_state.current_byte_offset: the position of the version being advanced
	hasError          bool                                    // C self->has_error (C/parser.c:1481)
	stop              string
	ext               scannerState // external scanner side (scanner.go)
	forceRows         bool
	fail              [2]Length // where the last failed main scan began and ended
	kwFail            [2]Length // the same for a keyword scan (not read)
	lexTok            Token     // scratch tokens
	kwTok             Token
	skipTok           Token
	scannedBuiltinEnd bool
	acceptedNonEOF    bool

	// NormNames makes digest records compare node names with backslashes
	// removed (a test switch for grammars whose Go table spells a name with
	// a backslash that C's table does not).
	NormNames bool

	// linear reduction (reduce_linear.go)
	reduceCheck    bool
	fastReductions int
	noLinear       bool // tests: take the general path

	// Counters, always on.
	shifts, reductions, lexCalls, tokens, maxVersions, multiTokens int
	multiOps                                                       int // advance steps with more than one live version
	compressions                                                   int    // calls of compress in the last balance
	maxProcessed                                                   int    // largest len(heads) at a "process version" event (C/parser.c:2180-2186)
	selectCandidates                                               int    // selectChildren calls; each one built no record
	opCount                                                        int    // C self->operation_count
	ledBegun                                                       bool   // Parse began the request's account before the drain
	led                                                            Ledger // request account; its pages are the store's

	includedRanges          []Range // borrowed for one parse
	includedDifferences     rangeArray
	includedDifferenceIndex int
	includedLexPos          Length // C self->lexer.current_position for included-range ts_lexer_reset (C/lexer.c:424-428)
	includedLexIndex        int    // C self->lexer.current_included_range_index
	includedLexValid        bool

	// Cold work-limit and observer fields kept at the end of Parser so hot
	// parse-loop fields retain their cache-line alignment.
	iterLimit         int
	nodeLimit         int
	hasWorkLimits     bool
	ambObs            *AmbiguityObserver // read-only ambiguity observer, see SetAmbiguityObserver
	streamProv        TokenStream        // bound for one parse (api.go ParseWithStream); nil uses DFA/ScanProvider
	streamTok         StreamToken        // scratch token for streamLex
	cacheStreamCursor uint32             // streamCursor at which cacheTok was lexed
	repeatInline      [32]Handle         // inline scratch for top-level repeat roots in findMulti

	local localRun  // local.go
	notes noteTaker // local_notes.go

	// What the last findMultiWalk found, for the publication: the root it began at (0 for
	// none), and the older records that the new ones hold, one entry for each slot.
	walked Handle
	older  []Handle

	// The versions before turns have had their turn in this round (endTurns). halted counts the
	// halted ones among them, and nextAlive[v] is the first one from v on that a merge can meet.
	turns, halted int
	nextAlive     []int32
}

// NewParser returns a parser for the language described by c, or an error
// that says why the core cannot serve it (validate.go). It checks the tables,
// unless c comes from CheckTables, and the hooks once; parsing does not repeat
// the checks.
func NewParser(c Config) (*Parser, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &Parser{t: c.Tables, scanner: c.Scanner, nodeTables: c.Nodes}, nil
}

// NodeTables returns the node-reader data the parser was configured with (nil if none).
func (p *Parser) NodeTables() *NodeTables { return p.nodeTables }

// SetForceDerivedRows derives the external valid-symbol rows from the action
// table even when the tables carry them (a test switch).
func (p *Parser) SetForceDerivedRows(on bool) { p.forceRows = on }

// C/parser.c:914 ts_parser__shift.
func (p *Parser) shift(version int, state uint16, lookahead Handle, extra bool) {
	isLeaf := p.childCount(lookahead) == 0
	sub := lookahead
	if isLeaf && extra != p.extra(lookahead) {
		sub = p.setExtra(lookahead, extra)
	}
	if extra {
		p.local.extras = true
	}
	p.push(version, sub, !isLeaf, state)
	p.extShift(version, sub)
	if p.streamProv != nil && p.symbol(lookahead) != 0 {
		p.heads[version].streamCursor++
	}
}

// C/parser.c:889 ts_parser__select_children.
//
// C builds the comparison tree in a reusable scratch array and releases nothing
// (C/parser.c:889-912): it owns no persistent subtree. The candidate here is
// the same: a symbol, production 0 and the popped children, summarized on the
// stack by the code that summarizes a node. It claims no record, takes no
// child-list storage and leaves no handle behind, so a winner is built once by
// the caller (C/parser.c:1001-1011) and a loser costs no record.
func (p *Parser) selectChildren(left Handle, children []Handle) bool {
	sym := p.symbol(left)
	var cand rec
	var candMeta recMeta
	vis, nam := p.meta(sym)
	if vis {
		cand.flags |= heapVisible
	}
	if nam {
		cand.flags |= heapNamed
	}
	if sym == symError || sym == symErrorRepeat {
		cand.flags |= heapFragileLeft | heapFragileRight
	}
	cand.symbol, cand.childCount = sym, uint32(len(children))
	p.summarizeKids(&cand, &candMeta, children)
	p.selectCandidates++
	return p.selectWith(left, 0, &cand, children)
}

// C/parser.c:842 ts_parser__select_tree.
func (p *Parser) selectTree(left, right Handle) bool {
	return p.selectWith(left, right, nil, nil)
}

// selectWith is selectTree. The right tree is the record right, or, when cand
// is not nil, the summarized candidate cand over the children kids.
func (p *Parser) selectWith(left, right Handle, cand *rec, kids []Handle) bool {
	if left == 0 {
		return true
	}
	var rsym Symbol
	var re uint32
	var rd int32
	if cand != nil {
		rsym, re, rd = cand.symbol, cand.errorCost, cand.dynamicPrecedence
	} else {
		if right == 0 {
			return false
		}
		rsym, re, rd = p.symbol(right), p.errorCost(right), p.dynPrec(right)
	}
	lsym, le, ld := p.symbol(left), p.errorCost(left), p.dynPrec(left)
	if re < le {
		if p.logf != nil {
			p.log("select_smaller_error symbol:%s, over_symbol:%s", p.symName(rsym), p.symName(lsym))
		}
		return true
	}
	if le < re {
		if p.logf != nil {
			p.log("select_smaller_error symbol:%s, over_symbol:%s", p.symName(lsym), p.symName(rsym))
		}
		return false
	}
	if rd > ld {
		if p.logf != nil {
			p.log("select_higher_precedence symbol:%s, prec:%d, over_symbol:%s, other_prec:%d", p.symName(rsym), rd, p.symName(lsym), ld)
		}
		return true
	}
	if ld > rd {
		if p.logf != nil {
			p.log("select_higher_precedence symbol:%s, prec:%d, over_symbol:%s, other_prec:%d", p.symName(lsym), ld, p.symName(rsym), rd)
		}
		return false
	}
	if le > 0 {
		return true
	}
	var c int
	if cand != nil {
		c = p.compareCandidate(left, rsym, kids)
	} else {
		c = p.compare(left, right)
	}
	switch c {
	case -1:
		if p.logf != nil {
			p.log("select_earlier symbol:%s, over_symbol:%s", p.symName(lsym), p.symName(rsym))
		}
		return false
	case 1:
		if p.logf != nil {
			p.log("select_earlier symbol:%s, over_symbol:%s", p.symName(rsym), p.symName(lsym))
		}
		return true
	default:
		if p.logf != nil {
			p.log("select_existing symbol:%s, over_symbol:%s", p.symName(lsym), p.symName(rsym))
		}
		return false
	}
}

// C/parser.c:937 ts_parser__reduce.
func (p *Parser) reduce(version int, sym Symbol, count uint32, dynPrec int32, productionID uint16, isFragile, endOfNonTerminalExtra bool) int {
	initialCount := len(p.heads)
	if initialCount == 1 && !p.noLinear {
		if r, ok := p.reduceLinear(version, sym, count, dynPrec, productionID, isFragile, endOfNonTerminalExtra); ok {
			return r
		}
	}
	pop := p.iter(version, popCount, count)
	p.noteOrder(pop, p.nodes[p.heads[version].node].position.bytes)
	removed := 0
	halted := p.haltedCount()
	vcap := p.t.maxVersions()
	for i := 0; i < len(pop); i++ {
		slice := pop[i]
		sliceVersion := slice.version - removed
		if sliceVersion > vcap+maxVersionOverflow+halted {
			p.removeVersion(sliceVersion)
			p.putBuf(slice.subtrees)
			removed++
			for i+1 < len(pop) {
				if p.logf != nil {
					p.log("aborting reduce with too many versions")
				}
				next := pop[i+1]
				if next.version != slice.version {
					break
				}
				p.putBuf(next.subtrees)
				i++
			}
			continue
		}
		state := p.nodes[p.heads[sliceVersion].node].state
		next := p.nextState(state, sym)
		var children []Handle
		children, p.trailing = p.removeTrailingExtras(slice.subtrees, p.trailing)
		if sliceVersion > 1 && len(p.trailing) == 0 && (i+1 == len(pop) || pop[i+1].version != slice.version) && p.wouldRejectReduction(version, sliceVersion, sym, next, children) {
			p.putBuf(slice.subtrees)
			p.removeVersion(sliceVersion)
			removed++
			continue
		}
		parent := p.newNode(sym, children, productionID)
		if len(pop) > 1 {
			p.noteMet(p.heads[version].node, slice.subtrees)
		}
		p.putBuf(slice.subtrees)
		for i+1 < len(pop) {
			next := pop[i+1]
			if next.version != slice.version {
				break
			}
			i++
			var nextChildren []Handle
			nextChildren, p.trail2 = p.removeTrailingExtras(next.subtrees, p.trail2)
			p.noteChoice(p.children(parent), nextChildren, p.nodes[p.heads[sliceVersion].node].position.bytes)
			if p.selectChildren(parent, nextChildren) {
				p.trailing, p.trail2 = p.trail2, p.trailing
				parent = p.newNode(sym, nextChildren, productionID)
			} else {
				p.trail2 = p.trail2[:0]
			}
			p.noteMet(p.heads[version].node, next.subtrees)
			p.putBuf(next.subtrees)
		}
		r := p.rec(parent)
		if endOfNonTerminalExtra && next == state {
			r.flags |= heapExtra
			p.local.extras = true
		}
		if isFragile || len(pop) > 1 || initialCount > 1 {
			r.flags |= heapFragileLeft | heapFragileRight
			r.parseState = stateNone
		} else {
			r.parseState = state
		}
		r.dynamicPrecedence += dynPrec
		p.push(sliceVersion, parent, false, next)
		for _, t := range p.trailing {
			p.push(sliceVersion, t, false, next)
		}
		for j := p.mergeCandidate(0); j < sliceVersion; j = p.mergeCandidate(j + 1) {
			if j == version {
				continue
			}
			if p.merge(j, sliceVersion) {
				removed++
				break
			}
		}
	}
	if len(p.heads) > initialCount {
		return initialCount
	}
	return -1
}

// wouldRejectReduction checks the first head that the reduced slice would merge
// into, in reduce's merge order. A full node can still update a compatible
// predecessor, so rule out subtreeEquivalent for each of its resident links.
// The positive, error-free parent has its first child's padding and covers
// exactly its children's bytes. Its symbol or byte extent must distinguish it
// from every resident link. Otherwise keep the ordinary push and merge.
func (p *Parser) wouldRejectReduction(version, sliceVersion int, sym Symbol, next uint16, children []Handle) bool {
	if !p.fresh || p.owner != nil || p.logging || p.reuseActive || p.ext.active || p.scanner != nil || p.streamProv != nil ||
		len(children) == 0 || len(children) > 2 || sym == symError || sym == symErrorRepeat {
		return false
	}
	head := p.heads[sliceVersion]
	pred := &p.nodes[head.node]
	if head.status != headActive || head.lastExternal != 0 || pred.errorCost != 0 {
		return false
	}
	if next == 0 {
		return false
	}
	var total uint64
	for _, ch := range children {
		if ch == 0 || p.missing(ch) || p.errorCost(ch) != 0 || p.symbol(ch) == symError || p.symbol(ch) == symErrorRepeat {
			return false
		}
		total += uint64(p.padding(ch).bytes) + uint64(p.size(ch).bytes)
	}
	end := uint64(pred.position.bytes) + total
	if total == 0 || end > uint64(^uint32(0)) {
		return false
	}
	padding := p.padding(children[0]).bytes
	size := uint32(total) - padding
	if size == 0 {
		return false
	}
	for j := p.mergeCandidate(0); j < sliceVersion; j = p.mergeCandidate(j + 1) {
		if j == version {
			continue
		}
		rh := p.heads[j]
		resident := &p.nodes[rh.node]
		if rh.status != headActive || resident.state != next || resident.position.bytes != uint32(end) || resident.errorCost != 0 {
			continue
		}
		// With external scanning inactive, canMerge considers all checkpoints
		// equal. If either head retained an unexpected checkpoint, let merge
		// handle this first eligible head in its regular order.
		if rh.lastExternal != head.lastExternal || resident.linkCount != maxLinkCount {
			return false
		}
		for i := 0; i < int(resident.linkCount); i++ {
			prior := p.nodeLink(rh.node, i).sub
			if prior != 0 && p.symbol(prior) == sym && p.padding(prior).bytes == padding && p.size(prior).bytes == size {
				return false
			}
		}
		return true
	}
	return false
}

// C/parser.c:1054 ts_parser__accept.
func (p *Parser) accept(version int, lookahead Handle) {
	isEOF := p.symbol(lookahead) == 0
	if isEOF {
		p.push(version, lookahead, false, 1)
	} else {
		p.acceptedNonEOF = true
	}
	for p.local.on && p.growStack() {
	}
	pop := p.iter(version, popAll, 0)
	p.noteOrder(pop, p.nodes[p.heads[version].node].position.bytes)
	for i := range pop {
		trees := pop[i].subtrees
		var root Handle
		for j := len(trees) - 1; j >= 0; j-- {
			tree := trees[j]
			if !p.extra(tree) {
				kids := p.children(tree)
				spliced := p.getBuf()
				if p.led.Active() { // reserve the whole buffer once, before the three appends make it
					spliced = grow(&p.led, spliced, len(trees)-1+len(kids))
				}
				{
					values := trees[:j]
					if len(values) > cap(spliced)-len(spliced) {
						spliced = grow(&p.led, spliced, len(values))
					}
					spliced = append(spliced, values...)
				}
				{
					values := kids
					if len(values) > cap(spliced)-len(spliced) {
						spliced = grow(&p.led, spliced, len(values))
					}
					spliced = append(spliced, values...)
				}
				{
					values := trees[j+1:]
					if len(values) > cap(spliced)-len(spliced) {
						spliced = grow(&p.led, spliced, len(values))
					}
					spliced = append(spliced, values...)
				}
				var prodID uint16
				if tree&1 == 0 {
					prodID = p.recMeta(tree).productionID
				}
				root = p.newNode(p.symbol(tree), spliced, prodID)
				if len(pop) > 1 {
					p.noteMet(p.heads[version].node, trees)
				}
				p.putBuf(spliced)
				break
			}
		}
		p.accepts++
		if p.finished != 0 {
			longer := 0
			if p.acceptedNonEOF { // tables of grammargen's older builder: the tree of more text wins
				longer = int(p.totalSize(root).bytes) - int(p.totalSize(p.finished).bytes)
			}
			if longer > 0 {
				p.finished = root
			} else if longer == 0 {
				if p.errorCost(p.finished) == p.errorCost(root) { // else nothing but the costs has a say
					p.noteChoice(p.children(p.finished), p.children(root), 0)
				}
				if p.selectTree(p.finished, root) {
					p.finished = root
				}
			}
		} else {
			p.finished = root
		}
		p.putBuf(trees)
	}
	p.removeVersion(pop[0].version)
	p.heads[version].status = headHalted
}

// C/parser.c:1598 ts_parser__advance.
func (p *Parser) advance(version int, allowReuse bool, lastPosition uint32) bool {
	n := &p.nodes[p.heads[version].node]
	// The version count at the "process version" event, as C logs it
	// at C/parser.c:2180-2186, counted with logging off too.
	if len(p.heads) > p.maxProcessed {
		p.maxProcessed = len(p.heads)
	}
	if p.logf != nil {
		p.log("process version:%d, version_count:%d, state:%d, row:%d, col:%d", version, len(p.heads), n.state, n.position.row, n.position.col)
	}
	if len(p.heads) > 1 {
		p.multiOps++
	}
	if p.notes.on && p.notes.several != (len(p.heads) > 1) {
		p.noteVersions()
	}
	if p.ops++; p.stepSlow && !p.checkStepSlow() {
		return false
	}
	// C calls ts_parser__check_progress inside ts_parser__advance, after the
	// lookahead is chosen (C/parser.c:1654). The call sits in a loop that
	// repeats after a reduce, a keyword switch and a breakdown (the `continue`
	// statements at C/parser.c:1748, :1785 and :1804), so C calls it on every
	// pass. Here it is called once, as the first statement, before the loop.
	// The difference changes only how often the progress callback and the
	// cancellation flag are polled. It does not change the tree. The hook
	// receives only byte counts, and a stopped parse returns no tree.
	if p.progress != nil {
		p.curByte = p.nodes[p.heads[version].node].position.bytes // C/parser.c:1585-1589 reads the position the call passes
	}
	if (p.led.Active() || p.progress != nil) && !p.checkProgress(1) {
		return false
	}
	state := p.nodes[p.heads[version].node].state
	position := p.nodes[p.heads[version].node].position.bytes
	var entry *ActionEntry
	lastExternal := p.heads[version].lastExternal
	var lookahead Handle
	var laSym Symbol
	didReuse := false
	if allowReuse && p.reuseActive {
		if p.local.first != 0 {
			lookahead, laSym = p.local.first, p.symbol(p.local.first)
			entry, p.local.first = p.tableEntry(state, laSym), 0
		} else if !p.local.on || !p.tokenCached(position, lastExternal) { // else a version that is gone has read the token
			lookahead = p.reuseNode(version, &state, position, lastExternal, &entry, &laSym)
			didReuse = lookahead != 0
			if didReuse && p.local.on { // the other versions find it as if the lexer had read it
				p.cacheTok, p.cacheAt, p.ext.cacheLast = p.firstLeaf(lookahead), position, lastExternal
			}
		}
	}
	if lookahead == 0 && (p.streamProv == nil || p.cacheStreamCursor == p.heads[version].streamCursor) {
		lookahead = p.cachedToken(state, position, lastExternal, &entry)
		if lookahead != 0 {
			laSym = p.symbol(lookahead)
			if lookahead&1 == 0 {
				// lifetime.go, step 2: a cached heap token is handed out once; every later
				// hand-out is a copy of the record with its state bytes, so that no record sits in two slots
				// of a tree. C shares the leaf and counts two owners (C/parser.c:711-718).
				lookahead = p.copyHeapLeaf(lookahead)
			}
		}
	}
	needsLex := lookahead == 0
	for {
		if didReuse && p.local.on && p.localDone() {
			return true
		}
		if needsLex {
			needsLex = false
			var ok bool
			lookahead, ok = p.lex(version, state)
			if !ok {
				if p.hasDeferredSkip() {
					p.materializeDeferredSkip()
				}
				return false
			}
			if lookahead != 0 {
				p.cacheTok, p.cacheAt, p.ext.cacheLast = lookahead, position, lastExternal
				laSym = p.symbol(lookahead)
				entry = p.tableEntry(state, laSym)
				p.tokens++
				if len(p.heads) > 1 {
					p.multiTokens++
				}
				if p.notes.several {
					p.noteReach(position, lookahead)
				}
			} else {
				laSym = 0
				entry = p.tableEntry(state, 0)
			}
			if p.hasDeferredSkip() {
				p.resolveDeferredSkip(lookahead, entry)
			}
		}
		if !p.ambObsOn {
			switch entry.fastKind {
			case actionKindSingleReduce, actionKindRepeatReduce:
				if len(p.heads) == 1 && !p.reduceCheck && !p.noLinear && (!p.stepSlow || !p.hasWorkLimits) {
					a := entry.first
					if p.reduceLinearInPlace(a.Symbol, uint32(a.ChildCount), int32(a.DynamicPrecedence), a.ProductionID, entry.fastKind == actionKindRepeatReduce, lookahead == 0 || a.Extra) {
						state = p.nodes[p.heads[0].node].state
						if lookahead == 0 {
							needsLex = true
						} else {
							entry = p.tableEntry(state, laSym)
						}
						continue
					}
				}
			case actionKindSingleShift:
				a := entry.first
				var next uint16
				if a.Extra {
					next = state
					if p.logf != nil {
						p.log("shift_extra")
					}
				} else {
					next = uint16(a.State)
					if p.logf != nil {
						p.log("shift state:%d", next)
					}
				}
				if lookahead != 0 && lookahead&1 == 0 && p.rec(lookahead).childCount > 0 {
					lookahead = p.breakdownLookahead(lookahead, state)
					next = p.nextState(state, p.symbol(lookahead))
				}
				p.shifts++
				p.shift(version, next, lookahead, a.Extra)
				if didReuse {
					p.rnAdvanceAfterShift(version, lookahead)
					p.takeExtras(version, lookahead)
				}
				return true
			}
		}
		actions := entry.Actions
		tableAmbiguous := len(actions) > 1
		if p.ambObsOn && (tableAmbiguous || len(p.heads) > 1) {
			p.observeAction(state, lookahead, actions)
		}
		if len(p.heads) == 1 && !p.reduceCheck && !p.noLinear && (!p.stepSlow || !p.hasWorkLimits) {
			var action Action
			canInPlace := false
			if len(actions) == 1 && actions[0].Type == ActionReduce {
				action = actions[0]
				canInPlace = true
			} else if len(actions) == 2 {
				if actions[0].Type == ActionReduce && actions[1].Type == ActionShift && actions[1].Repetition {
					action = actions[0]
					canInPlace = true
				} else if actions[1].Type == ActionReduce && actions[0].Type == ActionShift && actions[0].Repetition {
					action = actions[1]
					canInPlace = true
				}
			}
			if canInPlace && p.reduceLinearInPlace(action.Symbol, uint32(action.ChildCount), int32(action.DynamicPrecedence), action.ProductionID, tableAmbiguous, lookahead == 0 || action.Extra) {
				state = p.nodes[p.heads[0].node].state
				if lookahead == 0 {
					needsLex = true
				} else {
					entry = p.tableEntry(state, laSym)
				}
				continue
			}
		}
		if len(actions) > 1 && p.notes.on && !p.notes.several && severalActions(actions) {
			p.noteSeveral(position, lookahead)
		}
		didReduce := false
		lastReduction := -1
		for actIdx, action := range actions {
			switch action.Type {
			case ActionShift:
				if action.Repetition {
					continue
				}
				hasMoreActions := false
				for _, rem := range actions[actIdx+1:] {
					if rem.Type == ActionShift && rem.Repetition {
						continue
					}
					hasMoreActions = true
					break
				}
				var next uint16
				if action.Extra {
					next = state
					if p.logf != nil {
						p.log("shift_extra")
					}
				} else {
					next = uint16(action.State)
					if p.logf != nil {
						p.log("shift state:%d", next)
					}
				}
				if p.childCount(lookahead) > 0 {
					lookahead = p.breakdownLookahead(lookahead, state)
					next = p.nextState(state, p.symbol(lookahead))
				}
				if hasMoreActions {
					// grammargen can emit multiple shift targets (or shifts before reduces)
					// in one ParseActionEntry (e.g. nonterminal extra-chain GLR states).
					// Fork a stack version for each earlier shift while keeping version on
					// the unshifted node for the remaining actions. Mark the fork headShifted
					// so parseWith does not advance it a second time in the same round, and
					// merge into any head already shifted to the same state/position.
					if len(p.heads) <= p.t.maxVersions()+maxVersionOverflow+p.haltedCount() {
						forkVer := p.addVersion(version, p.heads[version].node)
						forkLA := lookahead
						if forkLA != 0 && forkLA&1 == 0 && p.childCount(forkLA) == 0 {
							forkLA = p.copyHeapLeaf(forkLA)
						}
						p.shifts++
						p.shift(forkVer, next, forkLA, action.Extra)
						merged := false
						for j := p.mergeCandidate(0); j < forkVer; j = p.mergeCandidate(j + 1) {
							if j == version {
								continue
							}
							origStatus := p.heads[j].status
							if origStatus != headActive && origStatus != headShifted {
								continue
							}
							if origStatus == headShifted {
								p.heads[j].status = headActive
							}
							ok := p.merge(j, forkVer)
							if origStatus == headShifted {
								p.heads[j].status = headShifted
							}
							if ok {
								merged = true
								break
							}
						}
						if !merged {
							p.heads[forkVer].status = headShifted
						}
					}
					continue
				}
				p.shifts++
				p.shift(version, next, lookahead, action.Extra)
				if didReuse {
					p.rnAdvanceAfterShift(version, lookahead)
					p.takeExtras(version, lookahead)
				}
				return true
			case ActionReduce:
				if p.logf != nil {
					p.log("reduce sym:%s, child_count:%d", p.symName(action.Symbol), action.ChildCount)
				}
				p.reductions++
				rv := p.reduce(version, action.Symbol, uint32(action.ChildCount), int32(action.DynamicPrecedence), action.ProductionID, tableAmbiguous, lookahead == 0 || action.Extra)
				didReduce = true
				if rv >= 0 {
					lastReduction = rv
				}
			case ActionAccept:
				if p.logf != nil {
					p.log("accept")
				}
				p.accept(version, lookahead)
				return true
			case ActionRecover:
				if p.childCount(lookahead) > 0 {
					lookahead = p.breakdownLookahead(lookahead, 0)
				}
				p.recover(version, lookahead, lastPosition, didReuse)
				if didReuse {
					p.rnAdvance()
				}
				return true
			}
		}
		if lastReduction >= 0 {
			p.renumber(lastReduction, version)
			if len(p.heads) > 1 && p.notes.on && !p.notes.several {
				p.noteSeveral(position, lookahead)
			}
			if p.stepSlow && !p.checkReduceWorkLimits() {
				return false
			}
			state = p.nodes[p.heads[version].node].state
			if lookahead == 0 {
				needsLex = true
			} else {
				entry = p.tableEntry(state, laSym)
			}
			continue
		}
		if didReduce {
			p.heads[version].status = headHalted
			return true
		}
		if p.local.on && p.childCount(lookahead) > 0 { // C gives up here, but the first token can be a keyword
			for p.rnDescend() {
			}
			lookahead = p.rnTree()
		}
		if p.isKeyword(lookahead) && p.symbol(lookahead) != p.t.KeywordCapture && !p.isReserved(state, p.symbol(lookahead)) {
			entry = p.tableEntry(state, p.t.KeywordCapture)
			if len(entry.Actions) > 0 {
				if p.logf != nil {
					p.log("switch from_keyword:%s, to_word_token:%s", p.symName(p.symbol(lookahead)), p.symName(p.t.KeywordCapture))
				}
				lookahead = p.setSymbol(lookahead, p.t.KeywordCapture)
				laSym = p.t.KeywordCapture
				p.noteWord(position)
				continue
			}
		}
		if state == 0 {
			p.recover(version, lookahead, lastPosition, didReuse)
			return true
		}
		// ts_parser__breakdown_top_of_stack: pending links exist only after
		// node reuse, so a parse without an old tree skips the call.
		if p.reuseActive && p.breakdownTopOfStack(version) {
			state = p.nodes[p.heads[version].node].state
			needsLex = true
			continue
		}
		if p.logf != nil {
			p.log("detect_error lookahead:%s", p.symName(p.symbol(lookahead)))
		}
		h := &p.heads[version]
		h.status = headPaused
		h.lookaheadWhenPaused = lookahead
		h.nodeCountAtLastError = p.nodes[h.node].nodeCount
		return true
	}
}

type errorStatus struct { // C ErrorStatus
	cost, nodeCount uint32
	dynPrec         int32
	inError         bool
}

func (p *Parser) versionStatus(v int) errorStatus { // C/parser.c:289
	cost := p.errorCostOf(v)
	paused := p.heads[v].status == headPaused
	if paused {
		cost += costPerSkippedTree
	}
	return errorStatus{cost: cost, nodeCount: p.nodeCountSinceError(v), dynPrec: p.nodes[p.heads[v].node].dynPrec,
		inError: paused || p.nodes[p.heads[v].node].state == 0}
}

const (
	takeLeft = iota
	preferLeft
	cmpNone
	preferRight
	takeRight
)

func compareVersions(a, b errorStatus) int { // C/parser.c:246
	if !a.inError && b.inError {
		if a.cost < b.cost {
			return takeLeft
		}
		return preferLeft
	}
	if a.inError && !b.inError {
		if b.cost < a.cost {
			return takeRight
		}
		return preferRight
	}
	if a.cost < b.cost {
		if (b.cost-a.cost)*(1+a.nodeCount) > maxCostDifference {
			return takeLeft
		}
		return preferLeft
	}
	if b.cost < a.cost {
		if (a.cost-b.cost)*(1+b.nodeCount) > maxCostDifference {
			return takeRight
		}
		return preferRight
	}
	if a.dynPrec > b.dynPrec {
		return preferLeft
	}
	if b.dynPrec > a.dynPrec {
		return preferRight
	}
	return cmpNone
}

// C/parser.c:1814 ts_parser__condense_stack. It returns the minimum error
// cost of the live versions that are not in error.
func (p *Parser) condense() uint32 {
	made := false
	minCost := ^uint32(0)
	for i := 0; i < len(p.heads); i++ {
		if status := p.heads[i].status; status == headHalted || status == headDominated {
			if status == headDominated {
				made = true
			}
			p.removeVersion(i)
			i--
			continue
		} else if status == headShifted {
			p.heads[i].status = headActive
		}
		si := p.versionStatus(i)
		if !si.inError && si.cost < minCost {
			minCost = si.cost
		}
		for j := 0; j < i; j++ {
			sj := p.versionStatus(j)
			switch compareVersions(sj, si) {
			case takeLeft:
				made = true
				p.removeVersion(i)
				i--
				j = i
			case preferLeft, cmpNone:
				if p.merge(j, i) {
					made = true
					i--
					j = i
				}
			case preferRight:
				made = true
				if p.merge(j, i) {
					i--
					j = i
				} else {
					p.heads[i], p.heads[j] = p.heads[j], p.heads[i]
				}
			case takeRight:
				made = true
				p.removeVersion(j)
				i--
				j--
			}
		}
	}
	vcap := p.t.maxVersions()
	for len(p.heads) > vcap {
		p.removeVersion(vcap)
		made = true
	}
	if len(p.heads) > 0 {
		unpaused := false
		for i, n := 0, len(p.heads); i < n; i++ {
			if p.heads[i].status == headPaused {
				if !unpaused && p.accepts < maxVersionCount {
					if p.logf != nil {
						p.log("resume version:%d", i)
					}
					minCost = p.errorCostOf(i)
					h := &p.heads[i]
					lookahead := h.lookaheadWhenPaused
					h.status, h.lookaheadWhenPaused = headActive, 0
					p.handleError(i, lookahead)
					unpaused = true
					continue
				}
				p.removeVersion(i)
				made = true
				i--
				n--
			} else {
				unpaused = true
			}
		}
	}
	if made {
		if p.logf != nil {
			p.log("condense")
		}
	}
	return minCost
}

//go:noinline
func (p *Parser) condenseObserved() uint32 {
	obs := p.ambObs
	active := len(p.heads) > 1 && obs != nil && obs.OnCondense != nil
	if active {
		p.reportCondense(true)
	}
	minCost := p.condense()
	if active {
		p.reportCondense(false)
	}
	return minCost
}

func (p *Parser) observeAction(state uint16, lookahead Handle, actions []Action) {
	if p.ambObs.OnAction == nil {
		return
	}
	var la Symbol
	if lookahead != 0 {
		la = p.symbol(lookahead)
	}
	p.ambObs.OnAction(state, la, actions, len(p.heads))
}

func (p *Parser) reportCondense(before bool) {
	var buf [maxVersionCount + maxVersionOverflow + 4]uint16
	n := 0
	for i := range p.heads {
		if n == len(buf) {
			break
		}
		buf[n] = p.nodes[p.heads[i].node].state
		n++
	}
	if n > 0 {
		p.ambObs.OnCondense(before, buf[:n])
	}
}

// parseWith is C/parser.c:2124 ts_parser_parse with an optional edited old tree (C: old_tree). It
// tries a local reparse before it goes through the whole text. If that one had only met its
// limit, or if there is a logger, it does so after it, for a text without an error (see Exact).
// ParseWith (api.go) holds the lease, sets up the store and ends the parse.
//
// With a limit active (Ledger().SetPoll) the parse starts an account (Begin) and
// a refused reservation anywhere in the core unwinds by a private panic that this
// function turns into the stop "stopped"; any other panic passes on unchanged. The
// next call rebuilds all state it reads.
func (p *Parser) parseWith(src []byte, old Handle) (stop string) {
	if p.led.Active() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(ledgerStop); !ok {
					panic(r)
				}
				p.finished = 0
				p.stop = stopProgress
				stop = p.stop
			}
		}()
		// Base: what the parse holds before it claims anything. The pages that an old
		// tree already holds are in it (not charged again); the parser's own buffers too.
		if p.ledBegun { // Parse began the account before the drain
			p.ledBegun = false
		} else {
			p.clearStaleHeaders() // no header of an earlier parse is live here
			if !p.led.Begin(p.accountBase()) {
				p.finished = 0
				p.stop = stopProgress
				return p.stop
			}
		}
	}
	p.src = src
	was, on, logf := p.notes.was, p.notes.on, p.logf
	limit := noLimit
	if p.local.old != old { // the text before the edits had an error, and the new one can still have it
		limit = localWork
	}
	if was != nil && logf == nil && p.parseLocal(src, limit) {
		return p.stop
	}
	again := was != nil && (logf != nil || p.local.why == tooFar)
	p.notes.was, p.notes.on = nil, on && old == 0
	stop = p.parseText(src, old)
	if !again || stop != "" || p.errorCost(p.finished) != 0 {
		return stop
	}
	// The text has no error, and a parse without an old tree can make another tree. The parser
	// tries again to come to the end of the change, now without a limit. A log shows what C does.
	root := p.finished
	p.notes.was, p.notes.on, p.notes.left, p.logf = was, on, noteLimit(src), nil
	defer func() { p.logf = logf }()
	if p.parseLocal(src, noLimit) {
		return p.stop
	}
	p.finished, p.notes.on = root, false
	return ""
}

// parseLocal reports whether the parse is over: a local reparse has made the tree, or the parser
// has to stop.
func (p *Parser) parseLocal(src []byte, limit int) bool {
	if p.tryLocal(src, limit) && !p.ext.stateLost {
		return true
	}
	p.local.done = false
	return p.stop == stopProgress
}

// parseText goes through the whole text and does what C's parser does. It takes nodes from the
// edited old tree with the root old, if that is not 0.
func (p *Parser) parseText(src []byte, old Handle) string {
	if p.led.Active() || p.progress != nil {
		p.opCount = 0
	}
	p.hasError, p.curByte = false, 0 // C/parser.c:2122-2125 ts_parser_reset
	p.includedLexValid = false
	p.nodes = p.nodes[:0]
	p.free = p.free[:0]
	p.linkPool = p.linkPool[:0]
	p.linkFree = p.linkFree[:0]
	p.heads = p.heads[:0]
	p.finished, p.cacheTok, p.cacheAt, p.cacheStreamCursor, p.accepts, p.stop = 0, 0, 0, 0, 0, ""
	p.clearCounts()
	p.startNotes(0)
	p.extReset(old == 0)
	defer p.extFinish()
	base := p.nodeNew(-1, 0, false, 1)
	p.nodes[base].refCount++ // ts_stack_clear retains the base node
	if len(p.heads) == cap(p.heads) {
		p.heads = grow(&p.led, p.heads, 1)
	}
	p.heads = append(p.heads, stackHead{node: base, status: headActive})
	p.reuseActive = old != 0
	if old != 0 {
		p.rnReset(old)
		if p.logf != nil {
			p.log("parse_after_edit")
			for _, r := range p.includedDifferences {
				p.log("different_included_range %d - %d", r.StartByte, r.EndByte)
			}
		}
	} else {
		p.rnClear()
		if p.logf != nil {
			p.log("new_parse")
		}
	}
	var position, lastPosition uint32
	versionCount := 0
	for {
		for version := 0; ; version++ {
			versionCount = len(p.heads)
			if version >= versionCount {
				break
			}
			if versionCount > p.maxVersions {
				p.maxVersions = versionCount
			}
			for p.heads[version].status == headActive {
				if !p.advance(version, versionCount == 1, lastPosition) {
					return p.stop
				}
				h := &p.heads[version]
				position = p.nodes[h.node].position.bytes
				if h.status == headAwaitingSkip {
					// Preserve the skipped version's logical end while its sibling lexes.
					position += p.totalSize(h.lookaheadWhenPaused).bytes
				}
				if position > lastPosition || (version > 0 && position == lastPosition) {
					lastPosition = position
					break
				}
			}
			if len(p.heads) > manyVersions {
				p.endTurns(version)
			}
		}
		p.endRound()
		if !p.ambObsOn && p.finished == 0 && len(p.heads) == 1 && p.heads[0].status == headActive {
			// Single active head with no finished tree: condense has no effect
			// (C/parser.c:1814 ts_parser__condense_stack).
		} else {
			var minCost uint32
			if p.ambObsOn {
				minCost = p.condenseObserved()
			} else {
				minCost = p.condense()
			}
			if p.finished != 0 && p.errorCost(p.finished) < minCost {
				for len(p.heads) > 0 {
					p.removeVersion(len(p.heads) - 1)
				}
				break
			}
		}
		for p.includedDifferenceIndex < len(p.includedDifferences) &&
			p.includedDifferences[p.includedDifferenceIndex].EndByte <= position {
			p.includedDifferenceIndex++
		}
		if versionCount == 0 {
			break
		}
	}
	return p.finishVersions()
}

func (p *Parser) finishVersions() string {
	if p.finished == 0 {
		return "no finished tree"
	}
	if !p.balance() {
		p.finished = 0 // a stopped parse returns no tree
		p.stop = stopProgress
		return p.stop
	}
	if p.logf != nil {
		p.log("done")
	}
	return ""
}

// stopProgress is the stop text of a parse that the Progress hook ended.
const stopProgress = "stopped"

// StopIterationLimit and StopNodeLimit are returned when a parse exceeds
// explicit work limits configured through SetWorkLimits.
const (
	StopIterationLimit = "iteration_limit"
	StopNodeLimit      = "node_limit"
)

// WorkLimits bounds deterministic core parser work for one parse. A zero or
// negative field leaves that limit disabled.
type WorkLimits struct {
	IterationLimit int
	NodeLimit      int
}

// SetWorkLimits sets deterministic operation and record-allocation caps for
// subsequent parses. Zero or negative fields disable their respective caps.
func (p *Parser) SetWorkLimits(limits WorkLimits) {
	if limits.IterationLimit < 0 {
		limits.IterationLimit = 0
	}
	if limits.NodeLimit < 0 {
		limits.NodeLimit = 0
	}
	p.iterLimit = limits.IterationLimit
	p.nodeLimit = limits.NodeLimit
	p.hasWorkLimits = p.iterLimit > 0 || p.nodeLimit > 0
	p.stepSlow = p.stopAt > 0 || p.hasWorkLimits
}

//go:noinline
func (p *Parser) checkStepSlow() bool {
	if p.stopAt > 0 && p.ops >= p.stopAt {
		if p.stopPanics {
			panic("ccore: stop hook")
		}
		p.stop = "stopped by hook"
		return false
	}
	if p.hasWorkLimits {
		return p.checkWorkLimits()
	}
	return true
}

//go:noinline
func (p *Parser) checkReduceWorkLimits() bool {
	if !p.hasWorkLimits {
		return true
	}
	p.ops++
	return p.checkWorkLimits()
}

func (p *Parser) checkWorkLimits() bool {
	if p.iterLimit > 0 && p.ops > p.iterLimit {
		p.stop = StopIterationLimit
		return false
	}
	if p.nodeLimit > 0 && p.nLeaf+p.nNode+p.nCopy > p.nodeLimit {
		p.stop = StopNodeLimit
		return false
	}
	return true
}

// operationsPerCheck is C OP_COUNT_PER_PARSER_CALLBACK_CHECK (C/parser.c:81).
const operationsPerCheck = 100

// checkProgress is C ts_parser__check_progress (C/parser.c:1581-1599)
// without the position fields: C adds the operations, resets the count to
// 0 once it reaches 100, and then polls whenever the count is 0 -- so a
// call with 0 operations at a count of 0 fires the callback again, as the
// balance does for a compression narrowed to uint8 0. (For operations >= 0
// and a non-negative count these are the only cases: a positive count
// below 100 does not poll.) C polls parse_options.progress_callback every
// 100 operations (called from ts_parser__advance and from
// ts_parser__balance_subtree). Here the poll is the ledger's limit check
// (Ledger().SetPoll); a parse that it stops returns no tree and the text
// "stopped". With no limit the call sites cost one nil check.
func (p *Parser) checkProgress(operations int) bool {
	p.opCount += operations
	if p.opCount >= operationsPerCheck {
		p.opCount = 0
	}
	if p.opCount == 0 {
		return p.checkProgressNow()
	}
	return true
}

// checkProgressNow asks the hook at once, whatever the operation count.
func (p *Parser) checkProgressNow() bool {
	p.opCount = 0
	// C/parser.c:1590-1597: the callback gets the byte offset and the error flag; true stops the parse.
	if p.progress != nil && p.progress(p.curByte, p.hasError) {
		p.stop = stopProgress
		return false
	}
	if p.led.Check(false) {
		return true
	}
	p.stop = stopProgress
	return false
}

// bufferBytes is the memory the parser's own buffers hold, by capacity: the
// stack nodes, heads (with their recovery summaries), slices, iterators and the
// scratch arrays of the parse loop, the recovery code and the reuse walk. It
// does not include the arena (capBytes) or the payload the language's own scanner holds.
func (p *Parser) bufferBytes() int {
	const hs = int(unsafe.Sizeof(Handle(0)))
	n := cap(p.nodes)*stackNodeBytes + cap(p.free)*4 +
		cap(p.linkPool)*linkOverflowBytes + cap(p.linkFree)*4
	n += cap(p.heads) * int(unsafe.Sizeof(stackHead{}))
	for _, h := range p.heads[:cap(p.heads)] {
		n += cap(h.summary) * int(unsafe.Sizeof(summaryEntry{}))
	}
	n += cap(p.slices)*int(unsafe.Sizeof(stackSlice{})) + cap(p.recSlices)*int(unsafe.Sizeof(stackSlice{}))
	for _, sl := range p.slices[:cap(p.slices)] {
		n += cap(sl.subtrees) * hs
	}
	for _, sl := range p.recSlices[:cap(p.recSlices)] {
		n += cap(sl.subtrees) * hs
	}
	n += cap(p.iters) * int(unsafe.Sizeof(stackIter{}))
	for _, it := range p.iters[:cap(p.iters)] {
		n += cap(it.subtrees) * hs
	}
	n += cap(p.bufs) * int(unsafe.Sizeof([]Handle(nil)))
	for _, b := range p.bufs[:cap(p.bufs)] {
		n += cap(b) * hs
	}
	n += (cap(p.trailing) + cap(p.trail2) + cap(p.scratch) + cap(p.compressTmp)) * hs
	n += cap(p.includedDifferences) * int(unsafe.Sizeof(Range{}))
	n += (cap(p.seen) + cap(p.older)) * hs
	n += cap(p.reachBits) * int(unsafe.Sizeof(uint64(0))) // the mark bits of findMultiBits
	n += cap(p.reduceSet)*int(unsafe.Sizeof(reduceAction{})) + cap(p.rn)*int(unsafe.Sizeof(reusableEntry{}))
	n += p.local.bytes() + p.notes.bytes() + cap(p.nextAlive)*4
	// the scanner side the core owns: the serialized state of every external leaf,
	// the serialization buffer and the derived valid-symbol rows (not the payload the
	// language's own scanner holds)
	n += cap(p.ext.buf) + cap(p.ext.rows)*int(unsafe.Sizeof([]bool(nil)))
	for _, r := range p.ext.rows {
		n += cap(r)
	}
	return n
}

// BufferBytes is the memory the parser's own buffers hold, by capacity, without the
// store's pages. A pooled parser is judged by this number: the store's pages
// belong to the trees that keep them.
func (p *Parser) BufferBytes() int { return p.bufferBytes() }

// FinishScanner destroys the external scanner's payload and lets it drop its
// reference to the source. A parse does it when it ends; the caller repeats it
// after a panic, which can leave the scanner in the middle of a scan.
func (p *Parser) FinishScanner() { p.extFinish() }

// clearStaleHeaders zeroes the headers the last parse left in the parser's own
// arrays. A stale slice or iterator header keeps a subtree buffer that bufs also
// owns; zeroed, each buffer has one owner and bufferBytes counts it once. It
// must run only between parses, when none of these headers is live. Reset
// calls it, and so does a request with a limit before it takes the base of its
// account: a parser reused without Reset would otherwise start the request with
// its buffers counted two or three times and be stopped for it.
func (p *Parser) clearStaleHeaders() {
	clear(p.heads[:cap(p.heads)])
	clear(p.slices[:cap(p.slices)])
	clear(p.iters[:cap(p.iters)])
	clear(p.recSlices[:cap(p.recSlices)])
	clear(p.bufs[len(p.bufs):cap(p.bufs)])
}

// Reset drops the parser's view of the store and its reference to the last source,
// so a pooled parser holds neither a tree nor a document. The buffers keep their
// capacity; BufferBytes tells how much that is.
func (p *Parser) Reset() {
	p.clearStaleHeaders()
	p.Store = Store{} // a pooled parser must not point at the store of a tree that a public tree still keeps
	p.ext.cacheLast = 0
	p.finished = 0
	p.src = nil
	p.scanProv = nil
	p.streamProv = nil
	p.streamTok = StreamToken{}
	p.iterLimit, p.nodeLimit, p.hasWorkLimits = 0, 0, false
	p.stepSlow = p.stopAt > 0
	p.ambObs, p.ambObsOn = nil, false
	p.cacheTok, p.cacheAt, p.cacheStreamCursor = 0, 0, 0
}
