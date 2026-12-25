package query

import (
	"encoding/binary"
	"hash/maphash"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

const (
	maxStatePredecessorCount  = 256 // MAX_STATE_PREDECESSOR_COUNT (C/query.c:29)
	maxAnalysisStateDepth     = 8   // MAX_ANALYSIS_STATE_DEPTH (C/query.c:30)
	maxAnalysisIterationCount = 256 // MAX_ANALYSIS_ITERATION_COUNT (C/query.c:31)
)

// analysisStateEntry is C AnalysisStateEntry (C/query.c:248-254).
type analysisStateEntry struct {
	parseState   uint32
	parentSymbol uint16
	childIndex   uint16
	fieldID      uint16
	done         bool
}

// analysisState is C AnalysisState (C/query.c:256-261).
type analysisState struct {
	stack      [maxAnalysisStateDepth]analysisStateEntry
	depth      uint16
	stepIndex  uint16
	rootSymbol uint16
}

// recursionDepth is C analysis_state__recursion_depth (C/query.c:1060-1072).
func (s *analysisState) recursionDepth() uint32 {
	var result uint32
	for i := uint16(0); i < s.depth; i++ {
		sym := s.stack[i].parentSymbol
		for j := uint16(0); j < i; j++ {
			if s.stack[j].parentSymbol == sym {
				result++
				break
			}
		}
	}
	return result
}

// compareAnalysisStates is C analysis_state__compare (C/query.c:1074-1095).
// Deeper stacks sort first, matching C's exact ordering.
func compareAnalysisStates(a, b *analysisState) int {
	if a.depth < b.depth {
		return 1
	}
	for i := uint16(0); i < a.depth; i++ {
		if i >= b.depth {
			return -1
		}
		s1 := a.stack[i]
		s2 := b.stack[i]
		if s1.childIndex < s2.childIndex {
			return -1
		}
		if s1.childIndex > s2.childIndex {
			return 1
		}
		if s1.parentSymbol < s2.parentSymbol {
			return -1
		}
		if s1.parentSymbol > s2.parentSymbol {
			return 1
		}
		if s1.parseState < s2.parseState {
			return -1
		}
		if s1.parseState > s2.parseState {
			return 1
		}
		if s1.fieldID < s2.fieldID {
			return -1
		}
		if s1.fieldID > s2.fieldID {
			return 1
		}
	}
	if a.stepIndex < b.stepIndex {
		return -1
	}
	if a.stepIndex > b.stepIndex {
		return 1
	}
	return 0
}

// top is C analysis_state__top (C/query.c:1097-1102).
func (s *analysisState) top() *analysisStateEntry {
	if s.depth == 0 {
		return &s.stack[0]
	}
	return &s.stack[s.depth-1]
}

// hasSupertype is C analysis_state__has_supertype (C/query.c:1104-1109).
func (s *analysisState) hasSupertype(symbol uint16) bool {
	for i := uint16(0); i < s.depth; i++ {
		if s.stack[i].parentSymbol == symbol {
			return true
		}
	}
	return false
}

// analysisStateSet is C AnalysisStateSet (C/query.c:263, 1115-1180).
type analysisStateSet []*analysisState

func cloneOrReuseState(pool *analysisStateSet, borrowed *analysisState) *analysisState {
	var item *analysisState
	if n := len(*pool); n > 0 {
		item = (*pool)[n-1]
		*pool = (*pool)[:n-1]
	} else {
		item = new(analysisState)
	}
	*item = *borrowed
	return item
}

// insertSorted is C analysis_state_set__insert_sorted (C/query.c:1137-1148)
// using C's _array__search_sorted probe order (C/array.h:303-320).
// compareAnalysisStates is asymmetric across differing stack depths, so
// matching C's binary-search probe order preserves identical deduplication.
func (set *analysisStateSet) insertSorted(pool *analysisStateSet, borrowed *analysisState) {
	s := *set
	index := 0
	size := len(s)
	if size > 0 {
		for size > 1 {
			half := size / 2
			mid := index + half
			if compareAnalysisStates(s[mid], borrowed) <= 0 {
				index = mid
			}
			size -= half
		}
		cmp := compareAnalysisStates(s[index], borrowed)
		if cmp == 0 {
			return
		}
		if cmp < 0 {
			index++
		}
	}
	item := cloneOrReuseState(pool, borrowed)
	s = append(s, nil)
	copy(s[index+1:], s[index:])
	s[index] = item
	*set = s
}

// push is C analysis_state_set__push (C/query.c:1158-1165).
func (set *analysisStateSet) push(pool *analysisStateSet, borrowed *analysisState) {
	*set = append(*set, cloneOrReuseState(pool, borrowed))
}

// clear is C analysis_state_set__clear (C/query.c:1168-1171).
func (set *analysisStateSet) clear(pool *analysisStateSet) {
	*pool = append(*pool, (*set)...)
	*set = (*set)[:0]
}

// queryAnalysis is C QueryAnalysis (C/query.c:265-273).
type queryAnalysis struct {
	states                analysisStateSet
	nextStates            analysisStateSet
	deeperStates          analysisStateSet
	statePool             analysisStateSet
	finalStepIndices      []uint16
	finishedParentSymbols []uint16
	didAbort              bool
	subgraphs             map[uint16]*analysisSubgraph // those that this analysis asked for
}

// subgraph returns the subgraph of a symbol, or nil if no rule makes the symbol. C
// computes those of all hidden symbols first (C/query.c:1750-1885).
func (a *queryAnalysis) subgraph(cache *languageAnalysisCache, symbol uint16) *analysisSubgraph {
	subgraph, known := a.subgraphs[symbol]
	if !known {
		subgraph = cache.subgraphFor(symbol)
		if a.subgraphs == nil {
			a.subgraphs = make(map[uint16]*analysisSubgraph)
		}
		a.subgraphs[symbol] = subgraph
	}
	return subgraph
}

// seed adds a state at a step for each parse state in which a node of the subgraph's
// symbol can start.
func (a *queryAnalysis) seed(subgraph *analysisSubgraph, step uint16) {
	for _, parseState := range subgraph.startStates {
		seed := analysisState{stepIndex: step, depth: 1, rootSymbol: subgraph.symbol}
		seed.stack[0] = analysisStateEntry{parseState: parseState, parentSymbol: subgraph.symbol}
		a.states.push(&a.statePool, &seed)
	}
}

// analysisSubgraphNode is C AnalysisSubgraphNode (C/query.c:281-286).
type analysisSubgraphNode struct {
	state        uint32
	productionID uint16
	childIndex   uint8
	done         bool
}

// compareSubgraphNodes is C analysis_subgraph_node__compare (C/query.c:1211-1221).
func compareSubgraphNodes(a, b analysisSubgraphNode) int {
	if a.state < b.state {
		return -1
	}
	if a.state > b.state {
		return 1
	}
	if a.childIndex < b.childIndex {
		return -1
	}
	if a.childIndex > b.childIndex {
		return 1
	}
	if !a.done && b.done {
		return -1
	}
	if a.done && !b.done {
		return 1
	}
	if a.productionID < b.productionID {
		return -1
	}
	if a.productionID > b.productionID {
		return 1
	}
	return 0
}

// analysisSubgraph is C AnalysisSubgraph (C/query.c:288-292).
type analysisSubgraph struct {
	symbol      uint16
	startStates []uint32
	nodes       []analysisSubgraphNode
}

// languageAnalysisCache caches the query-independent parse-table scan per
// *Language (C/query.c:1770-1885): predecessor map, initial per-symbol
// startStates and reduced end nodes, and lazily backward-expanded subgraphs.
type languageAnalysisCache struct {
	predecessors [][]uint32               // [state] -> up to 256 predecessor states
	startStates  [][]uint32               // [symbol] -> primary start states in ascending order
	endNodes     [][]analysisSubgraphNode // [symbol] -> reduce end nodes in ascending state order
	hiddenSyms   []uint16                 // hidden non-terminals in ascending symbol order

	mu        sync.RWMutex
	expanded  []*analysisSubgraph // [symbol] -> fully expanded subgraph (nil if not yet expanded)
	populated []bool              // [symbol] -> true if expanded[symbol] has been computed
}

func (l *Language) getAnalysisCache() *languageAnalysisCache {
	l.analysisCacheOnce.Do(func() {
		if l.Tables == nil && l.LoadTables != nil {
			l.Tables = l.LoadTables()
		}
		l.analysisCache = buildLanguageAnalysisCache(l)
	})
	return l.analysisCache
}

// buildLanguageAnalysisCache runs C/query.c:1757-1843 once per *Language.
func buildLanguageAnalysisCache(l *Language) *languageAnalysisCache {
	if l == nil || l.Tables == nil {
		return nil
	}
	stateCount := l.stateCount()
	totalSyms := int(l.totalSymbolCount())
	if stateCount == 0 || totalSyms == 0 {
		return nil
	}

	c := &languageAnalysisCache{
		predecessors: make([][]uint32, stateCount),
		startStates:  make([][]uint32, totalSyms),
		endNodes:     make([][]analysisSubgraphNode, totalSyms),
		expanded:     make([]*analysisSubgraph, totalSyms),
		populated:    make([]bool, totalSyms),
	}

	tokenCount := l.tokenCount()
	grammarSymCount := l.grammarSymbolCount()
	for sym := tokenCount; sym < grammarSymCount; sym++ {
		if !l.symbolMetadata(uint16(sym)).Visible {
			c.hiddenSyms = append(c.hiddenSyms, uint16(sym))
		}
	}

	addPred := func(state, pred uint32) {
		if state >= stateCount {
			return
		}
		list := c.predecessors[state]
		n := len(list)
		if n == 0 || (n < maxStatePredecessorCount && list[n-1] != pred) {
			c.predecessors[state] = append(list, pred)
		}
	}

	primaryIDs := l.PrimaryStateIDs
	if len(primaryIDs) == 0 && (l.ABIVersion == 0 || l.ABIVersion >= languageVersionWithPrimaryStates) {
		primaryIDs = derivePrimaryStateIDs(l, stateCount)
	}

	// Shipped .bin grammar blobs often omit NonTerminalAliasMap and
	// PublicSymbolMap while preserving AliasSequences. When either table is
	// absent, record reduces whose production carries an alias so we can derive
	// the non-terminal alias targets directly from AliasSequences + predecessors.
	var hasAliasProd []bool
	if len(l.AliasSequences) > 0 && (len(l.NonTerminalAliasMap) == 0 || len(l.PublicSymbolMap) == 0) {
		anyAlias := false
		hasAliasProd = make([]bool, len(l.AliasSequences))
		for pid := 1; pid < len(l.AliasSequences); pid++ {
			for _, s := range l.AliasSequences[pid] {
				if s != 0 {
					hasAliasProd[pid] = true
					anyAlias = true
					break
				}
			}
		}
		if !anyAlias {
			hasAliasProd = nil
		}
	}
	type aliasedReduce struct {
		state      uint32
		prodID     uint16
		childCount uint8
	}
	var aliasedReds []aliasedReduce

	var aliasFallback [1]uint16
	for state := uint32(1); state < stateCount; state++ {
		isPrimary := true
		if int(state) < len(primaryIDs) {
			isPrimary = state == primaryIDs[state]
		}
		l.forEachLookahead(state, func(sym uint16, actions []ccore.Action, nextState uint32) {
			if len(actions) > 0 {
				for i := range actions {
					action := &actions[i]
					if action.Type == ccore.ActionReduce {
						if len(hasAliasProd) > 0 && int(action.ProductionID) < len(hasAliasProd) &&
							hasAliasProd[action.ProductionID] && action.ChildCount > 0 {
							aliasedReds = append(aliasedReds, aliasedReduce{
								state:      state,
								prodID:     action.ProductionID,
								childCount: action.ChildCount,
							})
						}
						aliases := l.aliasesForSymbol(uint16(action.Symbol), &aliasFallback)
						for _, target := range aliases {
							target = l.publicSymbol(target)
							if int(target) >= totalSyms {
								continue
							}
							nodes := c.endNodes[target]
							if len(nodes) == 0 || nodes[len(nodes)-1].state != state {
								c.endNodes[target] = append(nodes, analysisSubgraphNode{
									state:        state,
									productionID: action.ProductionID,
									childIndex:   action.ChildCount,
									done:         true,
								})
							}
						}
					} else if action.Type == ccore.ActionShift && !action.Extra {
						addPred(action.State, state)
					}
				}
			} else if nextState != 0 {
				if nextState != state {
					addPred(nextState, state)
				}
				if isPrimary {
					aliases := l.aliasesForSymbol(sym, &aliasFallback)
					for _, target := range aliases {
						target = l.publicSymbol(target)
						if int(target) >= totalSyms {
							continue
						}
						starts := c.startStates[target]
						if len(starts) == 0 || starts[len(starts)-1] != state {
							c.startStates[target] = append(starts, state)
						}
					}
				}
			}
		})
	}

	if len(aliasedReds) > 0 {
		type walkKey struct {
			state      uint32
			prodID     uint16
			childIndex uint8
		}
		visited := make(map[walkKey]struct{}, len(aliasedReds)*2)
		queue := make([]walkKey, 0, len(aliasedReds)*2)
		for _, r := range aliasedReds {
			k := walkKey{state: r.state, prodID: r.prodID, childIndex: r.childCount}
			if _, ok := visited[k]; !ok {
				visited[k] = struct{}{}
				queue = append(queue, k)
			}
		}
		derived := make(map[uint16][]uint16)
		for head := 0; head < len(queue); head++ {
			cur := queue[head]
			cIdx := int(cur.childIndex) - 1
			seq := l.AliasSequences[cur.prodID]
			var alias uint16
			if cIdx < len(seq) {
				alias = seq[cIdx]
			}
			pList := c.predecessors[cur.state]
			if alias != 0 {
				pubAlias := l.publicSymbol(alias)
				for _, prev := range pList {
					l.forEachLookahead(prev, func(sym uint16, actions []ccore.Action, nextState uint32) {
						if len(actions) == 0 && nextState == cur.state {
							if pubAlias != l.publicSymbol(sym) && !slices.Contains(derived[sym], pubAlias) {
								derived[sym] = append(derived[sym], pubAlias)
							}
						}
					})
				}
			}
			if cur.childIndex > 1 {
				for _, prev := range pList {
					nk := walkKey{state: prev, prodID: cur.prodID, childIndex: cur.childIndex - 1}
					if _, ok := visited[nk]; !ok {
						visited[nk] = struct{}{}
						queue = append(queue, nk)
					}
				}
			}
		}
		for origSym, targets := range derived {
			origPub := l.publicSymbol(origSym)
			if int(origPub) >= totalSyms {
				continue
			}
			srcEnd := c.endNodes[origPub]
			srcStart := c.startStates[origPub]
			for _, target := range targets {
				if int(target) >= totalSyms || target == origPub {
					continue
				}
				if len(srcEnd) > 0 {
					c.endNodes[target] = mergeEndNodesByState(c.endNodes[target], srcEnd)
				}
				if len(srcStart) > 0 {
					c.startStates[target] = mergeSortedUint32(c.startStates[target], srcStart)
				}
			}
		}
	}
	return c
}

func mergeEndNodesByState(dst, src []analysisSubgraphNode) []analysisSubgraphNode {
	if len(dst) == 0 {
		out := make([]analysisSubgraphNode, len(src))
		copy(out, src)
		return out
	}
	out := make([]analysisSubgraphNode, 0, len(dst)+len(src))
	i, j := 0, 0
	for i < len(dst) && j < len(src) {
		if dst[i].state < src[j].state {
			out = append(out, dst[i])
			i++
		} else if src[j].state < dst[i].state {
			out = append(out, src[j])
			j++
		} else {
			out = append(out, dst[i])
			i++
			j++
		}
	}
	out = append(out, dst[i:]...)
	out = append(out, src[j:]...)
	return out
}

func mergeSortedUint32(dst, src []uint32) []uint32 {
	if len(dst) == 0 {
		out := make([]uint32, len(src))
		copy(out, src)
		return out
	}
	out := make([]uint32, 0, len(dst)+len(src))
	i, j := 0, 0
	for i < len(dst) && j < len(src) {
		if dst[i] < src[j] {
			out = append(out, dst[i])
			i++
		} else if src[j] < dst[i] {
			out = append(out, src[j])
			j++
		} else {
			out = append(out, dst[i])
			i++
			j++
		}
	}
	out = append(out, dst[i:]...)
	out = append(out, src[j:]...)
	return out
}

// derivePrimaryStateIDs computes exact LR(0) analysis-equivalent state classes
// by partition refinement when a Language carries no explicit PrimaryStateIDs
// table. Two states land in the same class only when they have identical reduce
// productions, identical extra shifts, and identical shift/goto transitions to
// equivalent target classes; they therefore behave identically under
// performAnalysis (C/language.h:200-211).
func derivePrimaryStateIDs(l *Language, stateCount uint32) []uint32 {
	n := int(stateCount)
	class := make([]uint32, n)
	for i := 1; i < n; i++ {
		class[i] = 1
	}
	nextClass := make([]uint32, n)

	type edge struct {
		sym  uint16
		kind uint8 // 0=shift, 1=extraShift, 2=goto
		val  uint32
	}
	edges := make([][]edge, n)
	reds := make([][]uint64, n)

	for st := uint32(1); st < stateCount; st++ {
		var row []edge
		var rlist []uint64
		l.forEachLookahead(st, func(sym uint16, actions []ccore.Action, nextState uint32) {
			if len(actions) > 0 {
				for i := range actions {
					a := &actions[i]
					if a.Type == ccore.ActionReduce {
						item := uint64(a.Symbol)<<32 | uint64(a.ProductionID)<<16 | uint64(a.ChildCount)
						if !slices.Contains(rlist, item) {
							rlist = append(rlist, item)
						}
					}
				}
				last := &actions[len(actions)-1]
				if last.Type == ccore.ActionShift {
					if last.Extra {
						row = append(row, edge{sym: sym, kind: 1})
					} else {
						row = append(row, edge{sym: sym, kind: 0, val: last.State})
					}
				}
			} else if nextState != 0 {
				row = append(row, edge{sym: sym, kind: 2, val: nextState})
			}
		})
		slices.SortFunc(row, func(a, b edge) int {
			if a.sym != b.sym {
				if a.sym < b.sym {
					return -1
				}
				return 1
			}
			return int(a.kind) - int(b.kind)
		})
		slices.Sort(rlist)
		edges[st] = row
		reds[st] = rlist
	}

	seed := maphash.MakeSeed()
	var signature []byte
	// Link colliding representatives by state ID to reuse storage across rounds.
	byHash := make(map[uint64]int)
	nextRepresentative := make([]int, n)
	prevGroups := 1
	for iter := 0; iter < 64; iter++ {
		clear(byHash)
		numGroups := 0
		for st := 1; st < n; st++ {
			// The reduce count separates the two lists of packed records.
			signature = binary.LittleEndian.AppendUint64(signature[:0], uint64(len(reds[st])))
			for _, r := range reds[st] {
				signature = binary.LittleEndian.AppendUint64(signature, r)
			}
			for _, e := range edges[st] {
				v := e.val
				if (e.kind == 0 || e.kind == 2) && int(v) < n {
					v = class[v]
				}
				packed := uint64(e.sym) | uint64(e.kind)<<16 | uint64(v)<<24
				signature = binary.LittleEndian.AppendUint64(signature, packed)
			}
			// A hash match only selects representatives to compare exactly.
			hv := maphash.Bytes(seed, signature)
			head := byHash[hv]
			matched := 0
			for rep := head; rep != 0; rep = nextRepresentative[rep] {
				if len(reds[rep]) != len(reds[st]) || len(edges[rep]) != len(edges[st]) {
					continue
				}
				if !slices.Equal(reds[rep], reds[st]) {
					continue
				}
				eq := true
				for k := range edges[st] {
					a, b := edges[rep][k], edges[st][k]
					if a.sym != b.sym || a.kind != b.kind {
						eq = false
						break
					}
					av, bv := a.val, b.val
					if a.kind == 0 || a.kind == 2 {
						if int(av) < n {
							av = class[av]
						}
						if int(bv) < n {
							bv = class[bv]
						}
					}
					if av != bv {
						eq = false
						break
					}
				}
				if eq {
					matched = rep
					break
				}
			}
			if matched != 0 {
				nextClass[st] = nextClass[matched]
			} else {
				numGroups++
				nextClass[st] = uint32(st)
				nextRepresentative[st] = head
				byHash[hv] = st
			}
		}
		class, nextClass = nextClass, class
		if numGroups == prevGroups {
			break
		}
		prevGroups = numGroups
	}
	return class
}

// subgraphFor returns the backward-expanded AnalysisSubgraph for sym
// (C/query.c:1845-1885), or nil if sym has no reduce actions (e.g. a terminal).
func (c *languageAnalysisCache) subgraphFor(sym uint16) *analysisSubgraph {
	if c == nil || int(sym) >= len(c.endNodes) {
		return nil
	}
	c.mu.RLock()
	if c.populated[sym] {
		sg := c.expanded[sym]
		c.mu.RUnlock()
		return sg
	}
	c.mu.RUnlock()

	if len(c.endNodes[sym]) == 0 {
		c.mu.Lock()
		c.populated[sym] = true
		c.expanded[sym] = nil
		c.mu.Unlock()
		return nil
	}

	nodes := make([]analysisSubgraphNode, len(c.endNodes[sym]))
	copy(nodes, c.endNodes[sym])
	nextNodes := make([]analysisSubgraphNode, len(nodes))
	copy(nextNodes, nodes)

	for len(nextNodes) > 0 {
		node := nextNodes[len(nextNodes)-1]
		nextNodes = nextNodes[:len(nextNodes)-1]
		if node.childIndex > 1 && int(node.state) < len(c.predecessors) {
			preds := c.predecessors[node.state]
			for _, pred := range preds {
				predNode := analysisSubgraphNode{
					state:        pred,
					childIndex:   node.childIndex - 1,
					productionID: node.productionID,
					done:         false,
				}
				lo, hi := 0, len(nodes)
				exists := false
				for lo < hi {
					mid := int(uint(lo+hi) >> 1)
					cmp := compareSubgraphNodes(nodes[mid], predNode)
					if cmp < 0 {
						lo = mid + 1
					} else if cmp > 0 {
						hi = mid
					} else {
						exists = true
						break
					}
				}
				if !exists {
					nodes = append(nodes, analysisSubgraphNode{})
					copy(nodes[lo+1:], nodes[lo:])
					nodes[lo] = predNode
					nextNodes = append(nextNodes, predNode)
				}
			}
		}
	}

	sg := &analysisSubgraph{
		symbol:      sym,
		startStates: c.startStates[sym],
		nodes:       nodes,
	}

	c.mu.Lock()
	c.expanded[sym] = sg
	c.populated[sym] = true
	c.mu.Unlock()
	return sg
}

func insertSortedUint16(dst *[]uint16, val uint16) {
	s := *dst
	lo, hi := 0, len(s)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if s[mid] < val {
			lo = mid + 1
		} else if s[mid] > val {
			hi = mid
		} else {
			return
		}
	}
	s = append(s, 0)
	copy(s[lo+1:], s[lo:])
	s[lo] = val
	*dst = s
}

func containsSortedUint16(s []uint16, val uint16) bool {
	lo, hi := 0, len(s)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if s[mid] < val {
			lo = mid + 1
		} else if s[mid] > val {
			hi = mid
		} else {
			return true
		}
	}
	return false
}

// performAnalysis is C ts_query__perform_analysis (C/query.c:1310-1616).
func (q *Query) performAnalysis(cache *languageAnalysisCache, analysis *queryAnalysis) {
	var recursionDepthLimit uint32
	prevFinalStepCount := 0
	analysis.finalStepIndices = analysis.finalStepIndices[:0]
	analysis.finishedParentSymbols = analysis.finishedParentSymbols[:0]
	tokenCount := q.language.tokenCount()

	for iteration := 0; ; iteration++ {
		if iteration == maxAnalysisIterationCount {
			analysis.didAbort = true
			break
		}

		if len(analysis.states) == 0 {
			if len(analysis.deeperStates) > 0 && len(analysis.finalStepIndices) > prevFinalStepCount {
				prevFinalStepCount = len(analysis.finalStepIndices)
				recursionDepthLimit++
				analysis.states, analysis.deeperStates = analysis.deeperStates, analysis.states
				continue
			}
			break
		}

		analysis.nextStates.clear(&analysis.statePool)
		for j := 0; j < len(analysis.states); j++ {
			state := analysis.states[j]

			if len(analysis.nextStates) > 0 {
				cmp := compareAnalysisStates(state, analysis.nextStates[len(analysis.nextStates)-1])
				if cmp == 0 {
					analysis.nextStates.insertSorted(&analysis.statePool, state)
					continue
				} else if cmp > 0 {
					for j < len(analysis.states) {
						analysis.nextStates.push(&analysis.statePool, analysis.states[j])
						j++
					}
					break
				}
			}

			top := state.top()
			parseState := top.parseState
			parentSymbol := top.parentSymbol
			parentFieldID := top.fieldID
			childIndex := top.childIndex
			step := &q.steps[state.stepIndex]

			subgraph := analysis.subgraph(cache, parentSymbol)
			if subgraph == nil {
				continue
			}

			q.language.forEachLookahead(parseState, func(sym uint16, actions []ccore.Action, nextStateID uint32) {
				successor := analysisSubgraphNode{
					state:      parseState,
					childIndex: uint8(childIndex),
				}
				if len(actions) > 0 {
					action := &actions[len(actions)-1]
					if action.Type == ccore.ActionShift {
						if !action.Extra {
							successor.state = action.State
							successor.childIndex++
						}
					} else {
						return
					}
				} else if nextStateID != 0 {
					successor.state = nextStateID
					successor.childIndex++
				} else {
					return
				}

				nodes := subgraph.nodes
				nodeIndex := sort.Search(len(nodes), func(idx int) bool {
					return compareSubgraphNodes(nodes[idx], successor) >= 0
				})

				for nodeIndex < len(nodes) {
					node := nodes[nodeIndex]
					nodeIndex++
					if node.state != successor.state || node.childIndex != successor.childIndex {
						break
					}

					alias := q.language.aliasAt(node.productionID, uint32(childIndex))
					var visibleSymbol uint16
					if alias != 0 {
						visibleSymbol = q.language.publicSymbol(alias)
					} else if q.language.symbolMetadata(sym).Visible {
						visibleSymbol = q.language.publicSymbol(sym)
					}

					fieldID := parentFieldID
					if fieldID == 0 {
						for _, fm := range q.language.fieldMap(node.productionID) {
							if !fm.Inherited && uint16(fm.ChildIndex) == childIndex {
								fieldID = fm.FieldID
								break
							}
						}
					}

					nextState := *state
					nextTop := nextState.top()
					nextTop.childIndex = uint16(successor.childIndex)
					nextTop.parseState = successor.state
					if node.done {
						nextTop.done = true
					}

					doesMatch := false
					if step.symbol == symError {
						doesMatch = true
					} else if visibleSymbol != 0 {
						doesMatch = true
						if step.symbol == wildcardSymbol {
							if step.isNamed && !q.language.symbolMetadata(visibleSymbol).Named {
								doesMatch = false
							}
						} else if step.symbol != visibleSymbol {
							doesMatch = false
						}
						if step.field != 0 && step.field != fieldID {
							doesMatch = false
						}
						if step.supertypeSymbol != 0 && !state.hasSupertype(step.supertypeSymbol) {
							doesMatch = false
						}
					} else if uint32(sym) >= tokenCount {
						if !nextTop.done {
							if nextState.depth+1 >= maxAnalysisStateDepth {
								analysis.didAbort = true
								continue
							}
							nextState.depth++
							nextTop = nextState.top()
						}
						*nextTop = analysisStateEntry{
							parseState:   parseState,
							parentSymbol: sym,
							childIndex:   0,
							fieldID:      fieldID,
							done:         false,
						}
						if nextState.recursionDepth() > recursionDepthLimit {
							analysis.deeperStates.insertSorted(&analysis.statePool, &nextState)
							continue
						}
					}

					for nextState.depth > 0 && nextTop.done {
						nextState.depth--
						nextTop = nextState.top()
					}

					nextStep := step
					if doesMatch {
						for {
							nextState.stepIndex++
							nextStep = &q.steps[nextState.stepIndex]
							if nextStep.depth == DoneDepth || nextStep.depth <= step.depth {
								break
							}
						}
					} else if successor.state == parseState {
						continue
					}

					for {
						if nextStep.isPassThrough {
							nextState.stepIndex++
							nextStep = &q.steps[nextState.stepIndex]
							continue
						}

						if !nextStep.isDeadEnd {
							didFinishPattern := q.steps[nextState.stepIndex].depth != step.depth
							if didFinishPattern {
								insertSortedUint16(&analysis.finishedParentSymbols, state.rootSymbol)
							} else if nextState.depth == 0 {
								insertSortedUint16(&analysis.finalStepIndices, nextState.stepIndex)
							} else {
								analysis.nextStates.insertSorted(&analysis.statePool, &nextState)
							}
						}

						if doesMatch &&
							nextStep.alternativeIndex != NoStep &&
							nextStep.alternativeIndex > nextState.stepIndex &&
							int(nextStep.alternativeIndex) < len(q.steps) {
							nextState.stepIndex = nextStep.alternativeIndex
							nextStep = &q.steps[nextState.stepIndex]
						} else {
							break
						}
					}
				}
			})
		}

		analysis.states, analysis.nextStates = analysis.nextStates, analysis.states
	}
}

// queryAnalysisState says which results of C's ts_query__analyze_patterns
// (C/query.c:1656-2178) a query has. C computes all of them when it makes a query. They
// can cost more than parsing a file, and most queries never need one, so a query that is
// not checked for impossible patterns computes each when it is first asked for.
type queryAnalysisState struct {
	mu       sync.Mutex
	patterns []atomic.Bool // the guarantees of the steps of a pattern are known
	rootless atomic.Bool   // so are repeatSymbolsWithRootlessPatterns and isNonLocal
	// starts holds the entries of the patterns without a root that start with a symbol.
	starts []patternEntry
}

// analyzeLater prepares q for an analysis on demand.
func (q *Query) analyzeLater(checkSubtypes bool) (uint32, bool) {
	if offset, ok := q.prepareAnalysis(checkSubtypes); !ok {
		return offset, false
	}
	starts := q.rootlessStarts()
	state := &queryAnalysisState{patterns: make([]atomic.Bool, len(q.patterns)), starts: starts}
	if len(starts) == 0 {
		state.rootless.Store(true)
	}
	q.analysis = state
	return 0, true
}

// analyzePatterns is C ts_query__analyze_patterns (C/query.c:1656-2178). If a pattern
// is impossible it returns the offset of the step that cannot match, and false.
func (q *Query) analyzePatterns() (uint32, bool) {
	if offset, ok := q.prepareAnalysis(true); !ok {
		return offset, false
	}
	var scratch queryAnalysis
	for i := range q.patterns {
		if offset, ok := q.analyzePattern(i, false, &scratch); !ok {
			return offset, false
		}
	}
	q.analyzeRootless(q.rootlessStarts(), &scratch)
	return 0, true
}

// ensurePattern computes the guarantees of a pattern's steps if q does not have them.
func (q *Query) ensurePattern(pattern uint16) {
	state := q.analysis
	if state == nil || int(pattern) >= len(state.patterns) || state.patterns[pattern].Load() {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.patterns[pattern].Load() {
		q.analyzePattern(int(pattern), true, new(queryAnalysis))
		state.patterns[pattern].Store(true)
	}
}

// ensureRootless computes repeatSymbolsWithRootlessPatterns and isNonLocal if q does
// not have them.
func (q *Query) ensureRootless() {
	state := q.analysis
	if state == nil || state.rootless.Load() {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.rootless.Load() {
		q.analyzeRootless(state.starts, new(queryAnalysis))
		state.rootless.Store(true)
	}
}

// AnalyzedPatterns returns the number of patterns whose steps have been analysed.
func (q *Query) AnalyzedPatterns() int {
	if q.analysis == nil {
		return len(q.patterns)
	}
	n := 0
	for i := range q.analysis.patterns {
		if q.analysis.patterns[i].Load() {
			n++
		}
	}
	return n
}

// ensureAnalyzed computes every result that q does not have.
func (q *Query) ensureAnalyzed() {
	for i := range q.patterns {
		q.ensurePattern(uint16(i))
	}
	q.ensureRootless()
}

// rootGuaranteed reports whether a match of the pattern is certain once it reaches a
// step (root_pattern_guaranteed in C).
func (q *Query) rootGuaranteed(pattern, step uint16) bool {
	q.ensurePattern(pattern)
	return q.steps[step].rootPatternGuaranteed
}

// repeatsRootless reports whether a pattern without a root can match below a hidden
// repetition symbol.
func (q *Query) repeatsRootless(symbol uint16) bool {
	q.ensureRootless()
	return containsSortedUint16(q.repeatSymbolsWithRootlessPatterns, symbol)
}

// patternSteps returns the range of the steps of a pattern, with those that the fixup
// of its loops put after its last step.
func (q *Query) patternSteps(pattern int) (from, to int) {
	from, to = int(q.patterns[pattern].stepsOffset), len(q.steps)
	if pattern+1 < len(q.patterns) {
		to = int(q.patterns[pattern+1].stepsOffset)
	}
	return from, to
}

func (q *Query) rootlessStarts() []patternEntry {
	var starts []patternEntry
	for _, entry := range q.patternMap {
		if !entry.isRooted && q.steps[entry.stepIndex].symbol != wildcardSymbol {
			starts = append(starts, entry)
		}
	}
	return starts
}

// prepareAnalysis does the parts of the analysis that need no parse tables: it finds the
// steps that contain captures (C/query.c:1669-1709) and takes back the guarantee of the
// steps whose captures a predicate tests (C/query.c:2016-2052). Any other step below a
// parent that is not a wildcard starts out guaranteed.
func (q *Query) prepareAnalysis(checkSubtypes bool) (uint32, bool) {
	for i := range q.steps {
		step := &q.steps[i]
		if step.depth == DoneDepth {
			step.parentPatternGuaranteed = true
			step.rootPatternGuaranteed = true
			continue
		}
		isWildcard := step.symbol == wildcardSymbol
		step.containsCaptures = step.captureIDs[0] != NoStep
		for j := i + 1; j < len(q.steps); j++ {
			nextStep := &q.steps[j]
			if nextStep.depth == DoneDepth || nextStep.depth <= step.depth {
				break
			}
			if nextStep.captureIDs[0] != NoStep {
				step.containsCaptures = true
			}
			if !isWildcard {
				nextStep.rootPatternGuaranteed = true
				nextStep.parentPatternGuaranteed = true
			}
		}
		if checkSubtypes && isWildcard && step.supertypeSymbol != 0 && q.language.hasSupertypeMap() {
			if offset, ok := q.checkSubtypes(i); !ok {
				return offset, false
			}
		}
	}

	var predCaptureIDs []uint16
	for i := range q.patterns {
		pat := &q.patterns[i]
		predCaptureIDs = predCaptureIDs[:0]
		for _, ps := range q.predicateSteps[pat.predicateStepsOffset : pat.predicateStepsOffset+pat.predicateStepsLength] {
			if ps.Type == PredicateStepCapture {
				insertSortedUint16(&predCaptureIDs, uint16(ps.ValueID))
			}
		}
		for j := pat.stepsOffset; j < pat.stepsOffset+pat.stepsLength; j++ {
			step := &q.steps[j]
			for _, id := range step.captureIDs {
				if id == NoStep {
					break
				}
				if containsSortedUint16(predCaptureIDs, id) {
					step.rootPatternGuaranteed = false
					break
				}
			}
		}
	}
	return 0, true
}

// checkSubtypes reports whether the children that a pattern wants below the supertype at
// a step are subtypes of it (C/query.c:1703-1738).
func (q *Query) checkSubtypes(parent int) (uint32, bool) {
	step := &q.steps[parent]
	subtypes := q.language.subtypes(step.supertypeSymbol)
	for j := parent + 1; j < len(q.steps); j++ {
		child := &q.steps[j]
		if child.depth == DoneDepth || child.depth <= step.depth {
			break
		}
		if child.depth != step.depth+1 || child.symbol == wildcardSymbol || slices.Contains(subtypes, child.symbol) {
			continue
		}
		for _, so := range q.stepOffsets {
			if int(so.stepIndex) >= j {
				return so.byteOffset, false
			}
		}
		return 0, false
	}
	return 0, true
}

// markFallible takes back the guarantee of the steps below a parent step.
func (q *Query) markFallible(parent int) {
	depth := q.steps[parent].depth
	for j := parent + 1; j < len(q.steps); j++ {
		step := &q.steps[j]
		if step.depth <= depth || step.depth == DoneDepth {
			break
		}
		if !step.isDeadEnd {
			step.parentPatternGuaranteed = false
			step.rootPatternGuaranteed = false
		}
	}
}

// offsetFrom returns the offset in the source of the first step from index on, or of the
// last step if there is none.
func (q *Query) offsetFrom(index uint16, last bool) uint32 {
	i := sort.Search(len(q.stepOffsets), func(i int) bool { return q.stepOffsets[i].stepIndex >= index })
	if i == len(q.stepOffsets) {
		if !last {
			return 0
		}
		i--
	}
	return q.stepOffsets[i].byteOffset
}

// analyzePattern walks the parse states of each parent in a pattern (C/query.c:1886-2015)
// and takes back the guarantee of each step at which a node of that kind can fail to match.
// With allowImpossible, no step below a parent that cannot match is guaranteed.
func (q *Query) analyzePattern(pattern int, allowImpossible bool, analysis *queryAnalysis) (uint32, bool) {
	var cache *languageAnalysisCache
	var cacheLoaded bool
	from, to := q.patternSteps(pattern)
	for i := from; i < to; i++ {
		parent := q.steps[i]
		if parent.depth == DoneDepth || parent.symbol == wildcardSymbol || i+1 == len(q.steps) {
			continue
		}
		if next := q.steps[i+1].depth; next == DoneDepth || next <= parent.depth {
			continue // no children
		}
		if !cacheLoaded {
			cache = q.language.getAnalysisCache()
			cacheLoaded = true
		}
		if cache == nil { // no parse tables
			q.markFallible(i)
			continue
		}
		if parent.symbol == symError {
			continue
		}
		subgraph := analysis.subgraph(cache, parent.symbol)
		if subgraph == nil {
			if !allowImpossible {
				return q.offsetFrom(uint16(i)+1, false), false
			}
			q.markFallible(i)
			continue
		}

		analysis.states.clear(&analysis.statePool)
		analysis.deeperStates.clear(&analysis.statePool)
		analysis.seed(subgraph, uint16(i)+1)
		analysis.didAbort = false
		q.performAnalysis(cache, analysis)
		if analysis.didAbort {
			q.markFallible(i)
			continue
		}
		if len(analysis.finishedParentSymbols) == 0 {
			if !allowImpossible {
				impossible := uint16(i)
				if n := len(analysis.finalStepIndices); n > 0 {
					impossible = analysis.finalStepIndices[n-1]
				}
				return q.offsetFrom(impossible, true), false
			}
			q.markFallible(i)
			continue
		}
		for _, final := range analysis.finalStepIndices {
			step := &q.steps[final]
			if step.depth != DoneDepth && step.depth > parent.depth && !step.isDeadEnd {
				step.parentPatternGuaranteed = false
				step.rootPatternGuaranteed = false
			}
		}
	}
	q.propagateFallibility(from, to)
	return 0, true
}

// analyzeRootless finds the hidden repetition symbols below which a pattern without a
// root can match (C/query.c:2096-2148).
func (q *Query) analyzeRootless(starts []patternEntry, analysis *queryAnalysis) {
	if len(starts) == 0 {
		return
	}
	cache := q.language.getAnalysisCache()
	if cache == nil {
		return
	}
	for _, entry := range starts {
		analysis.states.clear(&analysis.statePool)
		analysis.deeperStates.clear(&analysis.statePool)
		for _, sym := range cache.hiddenSyms {
			if q.language.symbolMetadata(sym).Named {
				continue
			}
			if subgraph := analysis.subgraph(cache, sym); subgraph != nil {
				analysis.seed(subgraph, entry.stepIndex)
			}
		}
		q.performAnalysis(cache, analysis)
		if len(analysis.finishedParentSymbols) > 0 {
			q.patterns[entry.patternIndex].isNonLocal = true
		}
		for _, sym := range analysis.finishedParentSymbols {
			insertSortedUint16(&q.repeatSymbolsWithRootlessPatterns, sym)
		}
	}
}

// propagateFallibility takes back the guarantee of each step of a pattern, from the
// last one on, that a step without one follows (C/query.c:2054-2090).
func (q *Query) propagateFallibility(from, to int) {
	for done := false; !done; {
		done = true
		for i := to - 1; i > from; i-- {
			step := &q.steps[i]
			if step.depth == DoneDepth {
				continue
			}

			guaranteed := false
			cur := step
			// C/query.c:2066-2074 follows alternatives while
			// alternative_index >= i (compared with the original i).
			// This Go guard counts visited steps and stops after
			// len(q.steps) iterations, treating a cycle as not
			// guaranteed; it cannot change the result of any walk
			// that terminates in C, and should never fire on a
			// compiled query because Compile rejects patterns with a
			// zero-consumption cycle.
			for visited := 0; visited < len(q.steps); visited++ {
				if cur.rootPatternGuaranteed {
					guaranteed = true
					break
				}
				if cur.alternativeIndex == NoStep || int(cur.alternativeIndex) < i || int(cur.alternativeIndex) >= len(q.steps) {
					break
				}
				cur = &q.steps[cur.alternativeIndex]
			}

			if !guaranteed {
				prev := &q.steps[i-1]
				if !prev.isDeadEnd && prev.depth != DoneDepth && prev.rootPatternGuaranteed {
					prev.rootPatternGuaranteed = false
					done = false
				}
			}
		}
	}
}

// stepIsFallible is C ts_query__step_is_fallible (C/query.c:3371-3389) for a step of
// a pattern.
func (q *Query) stepIsFallible(pattern, stepIndex uint16) bool {
	if int(stepIndex) >= len(q.steps) {
		return true
	}
	step := &q.steps[stepIndex]
	i := uint32(stepIndex) + 1
	var nextStep *queryStep
	for {
		if int(i) >= len(q.steps) {
			return true
		}
		nextStep = &q.steps[i]
		i++
		if !nextStep.isPassThrough {
			break
		}
	}
	if nextStep.depth == DoneDepth || nextStep.depth < step.depth || nextStep.depth == step.depth && !nextStep.isImmediate {
		return false
	}
	if step.symbol == wildcardSymbol {
		return true
	}
	q.ensurePattern(pattern)
	return !nextStep.parentPatternGuaranteed
}
