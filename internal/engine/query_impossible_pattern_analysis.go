package engine

import (
	"sort"
	"sync"
)

// This file builds, per Language and on demand, an approximation of "which
// named node types can ever be an immediate child of which other named node
// type", read directly from the language's compiled LR parse tables (the
// same ParseTable/SmallParseTable/ParseActions/LargeStateGotos data the
// parser itself executes). ValidateQueryPatterns (query_impossible_pattern.go)
// is the only caller; see its doc comment for what the resulting analysis
// does and does not prove.
//
// The short version: gotreesitter does not have tree-sitter's original
// grammar production right-hand sides available for languages decoded from a
// ts2go blob (Language.ProductionSignatures is a grammargen-only field), so
// this cannot reproduce C's ts_query__analyze_patterns exactly. Instead it
// answers a narrower, existence-only question ("can child ever occur
// somewhere under parent") by walking the compiled automaton's shift/goto
// graph backward from every state that can reduce to `parent`, which is
// sound in one direction: every signal this collects (raw automaton edges,
// AliasSequences overrides, and hidden-symbol flattening) can only add
// candidate children, never remove a genuine one. A missing PatternIssue is
// therefore not proof a pattern is meaningful, only that this analysis could
// not disprove it.

// maxLanguageChildAnalysisStates bounds how large a language's compiled state
// space this analysis will walk. Every fleet language observed while writing
// this stays well under this (the largest, C++, has roughly 11.7k states);
// the bound exists only to fail closed (skip the whole language, report
// nothing) against a pathological or adversarial custom Language rather than
// spend unbounded time/memory building the edge graph.
const maxLanguageChildAnalysisStates = 200_000

// maxHiddenChildRecursionDepth bounds how many hidden (invisible) wrapper
// symbols this analysis will transparently unwrap while resolving a parent's
// legal children. Real grammars observed while writing this nest generated
// wrappers (repeat/choice helpers, `_type`-style hidden alternatives) at most
// two or three deep; this leaves ample headroom while guaranteeing
// termination independent of the cycle guard in legalNamedChildrenLocked.
const maxHiddenChildRecursionDepth = 8

// The child analysis is memoized on the Language itself (see
// Language.childAnalysisOnce), so its lifetime is the language's lifetime:
// a caller-owned Language and its analysis (which references the language
// back) remain collectable together once no caller retains them, and no
// process-global container retains every analyzed language for the life of
// the process.

// childEdge is one shift/goto transition in the compiled parser automaton,
// recorded on the state it lands in (so languageChildAnalysis.predecessors
// answers "how could we have arrived here").
type childEdge struct {
	from StateID
	sym  Symbol
}

// stateReduce records that some state has a reduce action publicly producing
// the given named symbol; productionID looks up that production's
// AliasSequences row, and childCount bounds how many shift/goto hops
// backward from this state belong to this exact production (see
// walkBackwardBounded).
type stateReduce struct {
	target       Symbol
	productionID uint16
	childCount   uint8
}

// stateChildCountKey dedupes seed (state, productionID, childCount) triples
// before walking: ParseActions stores one reduce entry per (state,
// lookahead terminal), so the same production is typically recorded dozens
// of times per state (once per terminal that can trigger it). Two distinct
// productions at the same state with the same arity must not collapse: they
// can carry different AliasSequences rows, and walkBackwardBounded selects
// alias overrides by productionID.
type stateChildCountKey struct {
	state        int
	productionID uint16
	childCount   uint8
}

// childSetResult is the memoized outcome for one parent symbol: ok is false
// when the analysis has no confident answer (no reduce to that symbol was
// ever observed, a recursion bound was hit, or the language could not be
// analyzed at all) and must never be treated as "no legal children".
type childSetResult struct {
	children map[Symbol]bool
	ok       bool
}

// languageChildAnalysis is the per-Language, lazily-built index described at
// the top of this file.
type languageChildAnalysis struct {
	lang *Language

	// predecessors[state] lists every (fromState, symbol) shift/goto edge
	// whose target is `state`.
	predecessors [][]childEdge
	// reducesByState[state] lists every reduce action available in `state`,
	// canonicalized to its public named symbol.
	reducesByState [][]stateReduce

	// namedExtras holds the public named symbols that occur as extra
	// terminal shifts (e.g. comment). Extras may appear as a child of any
	// parent, so legalNamedChildrenLocked adds them to every child set.
	// It is written only while the analysis is being built, before the
	// analysis is published, and it is read only under mu, in
	// legalNamedChildrenLocked (which legalNamedChildren calls with mu
	// held; the recursion for hidden symbols stays under the same lock).
	namedExtras map[Symbol]bool

	ok bool // false if the tables could not be walked; always fail closed

	mu    sync.Mutex
	cache map[Symbol]childSetResult

	// expansions counts the full passes over reducesByState made by
	// legalNamedChildrenLocked, one per symbol expansion, over the
	// analysis's lifetime. It is guarded by mu. Production code never
	// reads it; the bounded-work regression tests assert on it, because a
	// pass count is deterministic and a wall-clock limit is not.
	expansions int
}

// languageChildAnalysisFor returns the memoized analysis for lang, building
// it on first use. Returned value is never nil, but callers must check .ok.
func languageChildAnalysisFor(lang *Language) *languageChildAnalysis {
	if lang == nil {
		return &languageChildAnalysis{}
	}
	lang.childAnalysisOnce.Do(func() {
		lang.childAnalysis = buildLanguageChildAnalysis(lang)
	})
	if lang.childAnalysis == nil {
		return &languageChildAnalysis{}
	}
	return lang.childAnalysis
}

// buildLanguageChildAnalysis walks every reachable parser state once,
// recording shift/goto edges (inverted, keyed by target state) and reduce
// actions. It reuses (*Parser).lookupActionIndex and (*Parser).lookupGoto --
// the same single-symbol primitives the real parser calls during actual
// parsing -- rather than re-decoding the dense/small parse table encodings
// itself, including the ts2go-direct-state-id-vs-action-index goto encoding
// split (see (*Parser).lookupGoto in parser_tables.go) that a hand-rolled
// decoder here would otherwise have to rediscover and could get subtly
// wrong per language.
func buildLanguageChildAnalysis(lang *Language) *languageChildAnalysis {
	a := &languageChildAnalysis{lang: lang, cache: make(map[Symbol]childSetResult)}
	if lang == nil || lang.tokenCount() == 0 || len(lang.parseActions()) == 0 {
		return a
	}
	if lang.tokenCount() > maxOrdinarySymbolCount || lang.symbolCount() > maxOrdinarySymbolCount ||
		len(lang.symbolNames()) > maxOrdinarySymbolCount || len(lang.symbolMetadata()) > maxOrdinarySymbolCount {
		return a
	}
	if len(lang.parseTable()) == 0 && len(lang.smallParseTableMap()) == 0 {
		return a
	}

	p := NewParser(lang)
	if p == nil {
		return a
	}

	totalStates := int(lang.stateCount())
	if totalStates <= 0 {
		totalStates = len(lang.parseTable())
		if alt := p.smallBase + len(lang.smallParseTableMap()); alt > totalStates {
			totalStates = alt
		}
	}
	if totalStates <= 0 || totalStates > maxLanguageChildAnalysisStates {
		return a
	}

	predecessors := make([][]childEdge, totalStates)
	reducesByState := make([][]stateReduce, totalStates)
	namedExtras := make(map[Symbol]bool)

	symbolCount := int(lang.symbolCount())
	if symbolCount < len(lang.symbolNames()) {
		symbolCount = len(lang.symbolNames())
	}

	// Enumerate every (state, symbol) cell directly through
	// (*Parser).lookupActionIndex/lookupGoto -- the same single-lookup
	// primitives the real parser calls during actual parsing -- rather than
	// (*Parser).forEachActionIndexInState's row enumeration. The latter can
	// legitimately skip a "small" (sparse-table) state's entire dense
	// terminal row: it returns as soon as it finds a non-empty
	// smallLookup overflow slice for that state, without also checking
	// smallTokenLookup, which is correct only when the two happen to be
	// mutually exclusive per state. They are not always: a state with many
	// terminal-triggered reduce actions (so smallTokenLookup builds a dense
	// row for it) that also has any nonterminal goto entry (so smallLookup
	// is non-empty too) silently loses its entire terminal row under that
	// enumeration. This was found empirically while writing this analysis:
	// it made every reduce action for Rust's call_expression invisible to a
	// forEachActionIndexInState-based walk. lookupActionIndex/lookupGoto
	// check both structures correctly for a single symbol, so paying for
	// state*symbolCount lookups here avoids depending on a fix to that
	// shared enumeration helper, which is out of scope for this analysis.
	for s := 0; s < totalStates; s++ {
		state := StateID(s)
		for sym32 := uint32(0); sym32 < lang.tokenCount(); sym32++ {
			sym := Symbol(sym32)
			idx := p.lookupActionIndex(state, sym)
			if idx == 0 {
				continue
			}
			recordTerminalActions(lang, predecessors, reducesByState, namedExtras, state, sym, idx, totalStates)
		}
		for sym32 := lang.tokenCount(); sym32 < uint32(symbolCount); sym32++ {
			sym := Symbol(sym32)
			target := p.lookupGoto(state, sym)
			if target != 0 && int(target) < totalStates {
				predecessors[target] = append(predecessors[target], childEdge{from: state, sym: sym})
			}
		}
	}

	// LargeStateGotos can hold (state, symbol) entries that never appear as a
	// literal row entry in ParseTable/SmallParseTable -- it is overflow
	// storage for wide grammars (see Language.LargeStateGotos) -- so walk it
	// separately to avoid silently missing those edges.
	lang.iterLargeStateGotos(func(key uint64, target StateID) bool {
		state := StateID(key >> 32)
		if uint32(key) > maxOrdinarySymbolCount {
			return true
		}
		sym := Symbol(uint32(key))
		if target == 0 || int(state) >= totalStates || int(target) >= totalStates {
			return true
		}
		predecessors[target] = append(predecessors[target], childEdge{from: state, sym: sym})
		return true
	})

	a.predecessors = predecessors
	a.reducesByState = reducesByState
	a.namedExtras = namedExtras
	a.ok = true
	return a
}

func recordTerminalActions(lang *Language, predecessors [][]childEdge, reducesByState [][]stateReduce, namedExtras map[Symbol]bool, state StateID, sym Symbol, idx uint16, totalStates int) {
	if int(idx) >= len(lang.parseActions()) {
		return
	}
	for _, act := range lang.parseActions()[idx].Actions {
		switch act.Type {
		case ParseActionShift:
			if act.Extra {
				// C/query.c:1424-1436 does not skip an extra shift while
				// analysing patterns: successor starts as {parse_state,
				// child_index}, and only a non-extra shift (1431) replaces
				// successor.state with action->shift.state and increments
				// child_index. For an extra shift successor therefore keeps
				// the same state and child index, is looked up among the
				// subgraph nodes at that (state, child_index), and its
				// visible symbol is tested against the current step
				// (does_match, C/query.c:1483-1505); a match may advance
				// past the step, while a non-match with
				// successor.state == parse_state continues
				// (C/query.c:1565). By contrast, when building
				// predecessor_map, C/query.c:1806 adds an edge only for a
				// shift with !extra, so extra shifts get no predecessor
				// edge there. This backward walk is likewise
				// predecessor-based, so extra shifts are not filed as
				// predecessor edges here either. Record named extras
				// instead so they can be treated as legal children of
				// any parent.
				if meta, known := symbolMetaFor(lang, sym); known && meta.Named {
					namedExtras[lang.PublicSymbolForNamedness(sym, true)] = true
				}
				continue
			}
			if int(act.State) < totalStates {
				predecessors[act.State] = append(predecessors[act.State], childEdge{from: state, sym: sym})
			}
		case ParseActionReduce:
			pub := lang.PublicSymbolForNamedness(act.Symbol, true)
			reducesByState[state] = append(reducesByState[state], stateReduce{target: pub, productionID: act.ProductionID, childCount: act.ChildCount})
		}
	}
}

// childSetClosed is the low-link value legalNamedChildrenLocked returns
// together with a child set that is exact for its symbol. It is larger than
// every discovery number, so callers fold low-links with a plain minimum.
const childSetClosed = int(^uint(0) >> 1)

// childSetWalk is the state of one top-level legalNamedChildren call: one
// depth-first walk over the hidden symbols reachable from the queried
// parent, run as Tarjan's strongly-connected-components algorithm.
//
// Hidden symbols can refer to each other in cycles; every generated repeat
// helper refers to itself. The symbols of one cycle group (one strongly
// connected component) all reach the same symbols, so they share one exact
// child set: the union of the direct children of every symbol the group
// reaches. A symbol's own collected set is exact only once its whole
// component has been walked, so results are published per component:
//
//   - A symbol whose expansion has started stays in order until its
//     component closes. Reaching it again within the depth bound (from
//     itself, from a descendant, or along another path) returns at once
//     with its discovery number and expands nothing, so one walk expands
//     each symbol at most once. Reaching it past the depth bound fails the
//     walk, as for any symbol that is not cached: the depth check runs
//     before the open check.
//   - When the first-discovered symbol of a component finishes, and nothing
//     below it reached an earlier-discovered open symbol, its set is the
//     component's exact set. The walk stores that set in a.cache for every
//     member, so later top-level calls expand none of them again.
//   - An incomplete result (see legalNamedChildrenLocked) abandons the whole
//     walk. Components that closed before that point stay cached, because
//     their sets are exact; open symbols are dropped with the walk.
type childSetWalk struct {
	// order maps each open symbol to its discovery number in this walk.
	order map[Symbol]int
	// open lists the open symbols by ascending discovery number.
	open []Symbol
	// next is the discovery number the next expanded symbol receives.
	next int
}

// legalNamedChildren returns the set of named symbols this analysis can
// confirm are reachable as an immediate child of `parent` somewhere in the
// grammar, and whether the analysis reached a confident answer at all. Only
// call with a symbol already canonicalized via
// Language.PublicSymbolForNamedness(sym, true). The returned map is shared
// with the cache and must not be modified.
func (a *languageChildAnalysis) legalNamedChildren(parent Symbol) (map[Symbol]bool, bool) {
	if a == nil || !a.ok {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	walk := &childSetWalk{order: make(map[Symbol]int)}
	children, low, ok := a.legalNamedChildrenLocked(parent, 0, walk)
	if !ok || low != childSetClosed {
		// The walk's root is discovered first, so nothing can keep its
		// component open and low is always childSetClosed here. Fail
		// closed regardless: a set that is not known to be exact must
		// never be published as a proof.
		return nil, false
	}
	return children, true
}

// legalNamedChildrenLocked does the real work. It must be called with a.mu
// held. It returns the child set collected for parent, a low-link, and
// whether the result can be trusted at all:
//
//   - (set, childSetClosed, true): set is exact for parent and is in
//     a.cache.
//   - (set, n, true) with n < childSetClosed: parent's component is still
//     open. If parent was already open when it was reached, set is nil and
//     n is parent's own discovery number. Otherwise this call expanded
//     parent, set holds only what this expansion collected, and n is
//     parent's Tarjan low-link: the discovery number of an open symbol,
//     discovered before parent, that parent reaches. It is not always the
//     smallest such number, because an edge to an open symbol contributes
//     that symbol's own discovery number and not its low-link. The caller
//     merges set and keeps the minimum n; the component's first-discovered
//     symbol publishes the exact set for all members when it finishes.
//   - (nil, childSetClosed, false): no confident answer (depth bound
//     exceeded, a hidden nonterminal with no reductions, or an edge label
//     without metadata). The caller must return the same at once: going on
//     cannot make the result trustworthy. Only "no reductions" is cached,
//     because the depth bound depends on this walk's path, not on the
//     symbol, so a later, differently nested lookup must get a fresh chance.
func (a *languageChildAnalysis) legalNamedChildrenLocked(parent Symbol, depth int, walk *childSetWalk) (map[Symbol]bool, int, bool) {
	if cached, found := a.cache[parent]; found {
		if cached.ok {
			return cached.children, childSetClosed, true
		}
		return nil, childSetClosed, false
	}
	if order, isOpen := walk.order[parent]; isOpen {
		// parent was already expanded, or is being expanded, in this
		// walk. Its direct children reach the component's
		// first-discovered symbol along the path that expanded it, so
		// there is nothing to merge here and nothing to expand again.
		return nil, order, true
	}
	if depth > maxHiddenChildRecursionDepth {
		return nil, childSetClosed, false
	}

	a.expansions++
	var seeds []stateReduce
	var seedStates []int
	for s, reduces := range a.reducesByState {
		for _, r := range reduces {
			if r.target == parent {
				seeds = append(seeds, r)
				seedStates = append(seedStates, s)
			}
		}
	}
	if len(seeds) == 0 {
		a.cache[parent] = childSetResult{ok: false}
		return nil, childSetClosed, false
	}

	order := walk.next
	walk.next++
	walk.order[parent] = order
	walk.open = append(walk.open, parent)
	low := order

	children := make(map[Symbol]bool)

	// Alias signal: a production's AliasSequences row forces a specific
	// display symbol for one of its children regardless of that child's
	// natural reduced symbol, so any nonzero entry is a confirmed legal
	// child of `parent` independent of the edge walk below.
	for _, r := range seeds {
		if int(r.productionID) >= len(a.lang.aliasSequences()) {
			continue
		}
		for _, alias := range a.lang.aliasSequences()[r.productionID] {
			if alias != 0 {
				children[a.lang.PublicSymbolForNamedness(alias, true)] = true
			}
		}
	}

	// Backward reachability signal: for each distinct (seed state,
	// production) pair, walk shift/goto predecessor edges backward EXACTLY
	// as many hops as that production's own child count, then stop.
	//
	// Bounding by child count is essential, not an optimization. An
	// unbounded walk keeps following predecessor edges past `parent`'s own
	// production into whatever else happens to reach the same states, and
	// LALR table compaction merges states whenever their remaining behavior
	// is identical -- which erases exactly the "which production is this
	// edge part of" context this analysis needs. Left unbounded, the
	// reported legal-children set balloons to include most of the grammar
	// within a handful of hops for any language with meaningfully shared
	// structure (confirmed empirically against this repository's own
	// fleet grammars while writing this: unbounded walks starting from
	// JavaScript's `method_definition` reached "identifier", "typeof",
	// "new", and dozens of unrelated statement/expression types by hop 5).
	// See the package doc comment for why bounding by production length
	// still cannot recover full per-position precision the way C's
	// stack-tracked forward analysis does.
	seenSeed := make(map[stateChildCountKey]bool, len(seeds))
	var hiddenChildren []Symbol
	seenHidden := make(map[Symbol]bool)
	for i, r := range seeds {
		key := stateChildCountKey{state: seedStates[i], productionID: r.productionID, childCount: r.childCount}
		if seenSeed[key] {
			continue
		}
		seenSeed[key] = true
		if !walkBackwardBounded(a, seedStates[i], int(r.childCount), r.productionID, children, &hiddenChildren, seenHidden) {
			// An incomplete walk means this parent has no confident
			// child set. Stop at once: continuing cannot make the
			// result trustworthy.
			return nil, childSetClosed, false
		}
	}

	// Hidden wrapper symbols are invisible in the real tree -- their own
	// children are spliced directly into the parent -- so a pattern
	// targeting the flattened descendant must still resolve as legal.
	sort.Slice(hiddenChildren, func(i, j int) bool { return hiddenChildren[i] < hiddenChildren[j] })
	for _, h := range hiddenChildren {
		if uint32(h) < a.lang.tokenCount() {
			// A hidden terminal token (an extra/trivia leaf) has
			// no named descendants to splice into the parent.
			continue
		}
		grandChildren, hLow, ok := a.legalNamedChildrenLocked(h, depth+1, walk)
		if !ok {
			// An unresolved hidden expansion makes this parent's
			// set partial. Propagate it at once and publish
			// nothing for the symbols that are still open.
			return nil, childSetClosed, false
		}
		for c := range grandChildren {
			children[c] = true
		}
		if hLow < low {
			low = hLow
		}
	}

	// Named extras (e.g. comment) may appear under any parent.
	for sym := range a.namedExtras {
		children[sym] = true
	}

	if low < order {
		// parent can reach an open symbol discovered before it, so its
		// component is not finished. Hand the collected set up the
		// recursion path; parent stays open.
		return children, low, true
	}

	// parent is the first-discovered symbol of its component and the walk
	// below it is finished, so children is the exact set for every member.
	// The members are parent and every symbol opened after it.
	for {
		last := len(walk.open) - 1
		member := walk.open[last]
		walk.open = walk.open[:last]
		delete(walk.order, member)
		a.cache[member] = childSetResult{children: children, ok: true}
		if member == parent {
			break
		}
	}
	return children, childSetClosed, true
}

// walkBackwardBounded explores predecessor edges backward from seedState for
// exactly maxHops layers (maxHops is the triggering production's own child
// count: how many stack entries its reduce action pops), classifying each
// layer's edge labels into children (visible, named -- a confirmed
// candidate) or hiddenChildren (invisible -- the caller expands these
// transitively). Each layer is its own BFS frontier over ALL states reached
// at that exact hop distance from seedState; a state reachable at multiple
// hop distances is processed once per distance it appears at, matching what
// "N hops back from this specific reduce" means positionally.
//
// productionID identifies exactly which production seedState's reduce
// belongs to, which -- combined with the loop's hop count -- gives the
// child index each layer corresponds to (hop h, 0-indexed, is child index
// maxHops-1-h). tree-sitter grammars commonly write a child position as
// alias($.raw_rule, $.display_type) (for example
// tree-sitter-javascript aliases a bare identifier to property_identifier
// wherever an object/class member name can also just be a plain
// identifier); AliasSequences[productionID][childIndex] records that
// override, and this must classify the ALIASED display symbol at that
// position, not the raw edge label -- using the raw label there would
// silently readmit the pre-alias symbol as if it were separately legal,
// which is exactly what made this analysis unable to prove
// "identifier can never be a property name" the way tree-sitter's C
// query compiler can, before this override lookup was added.
// walkBackwardBounded returns false when an edge label could not be
// classified (its symbol metadata is missing): such a walk cannot support
// a confident impossibility proof for the parent, so the caller must treat
// the parent's child set as incomplete.
func walkBackwardBounded(a *languageChildAnalysis, seedState, maxHops int, productionID uint16, children map[Symbol]bool, hiddenChildren *[]Symbol, seenHidden map[Symbol]bool) bool {
	if maxHops <= 0 {
		return true
	}
	complete := true
	var aliasRow []Symbol
	if int(productionID) < len(a.lang.aliasSequences()) {
		aliasRow = a.lang.aliasSequences()[productionID]
	}
	frontier := map[int]bool{seedState: true}
	for hop := 0; hop < maxHops; hop++ {
		childIndex := maxHops - 1 - hop
		var aliasSym Symbol
		if childIndex >= 0 && childIndex < len(aliasRow) {
			aliasSym = aliasRow[childIndex]
		}
		next := make(map[int]bool)
		frontierStates := make([]int, 0, len(frontier))
		for s := range frontier {
			frontierStates = append(frontierStates, s)
		}
		sort.Ints(frontierStates)
		for _, s := range frontierStates {
			if s < 0 || s >= len(a.predecessors) {
				continue
			}
			for _, edge := range a.predecessors[s] {
				effective := edge.sym
				if aliasSym != 0 {
					effective = aliasSym
				}
				meta, known := symbolMetaFor(a.lang, effective)
				switch {
				case !known:
					// Cannot classify this edge label; the predecessor state
					// is still worth walking further back for earlier
					// positions. For a raw edge the parent's set is then
					// incomplete; for an aliased edge the alias signal
					// already classified the display symbol, so missing
					// metadata for it loses nothing.
					if aliasSym == 0 {
						complete = false
					}
				case meta.Visible && meta.Named:
					children[a.lang.PublicSymbolForNamedness(effective, true)] = true
				case !meta.Visible:
					if !seenHidden[effective] {
						seenHidden[effective] = true
						*hiddenChildren = append(*hiddenChildren, effective)
					}
				}
				next[int(edge.from)] = true
			}
		}
		if len(next) == 0 {
			return complete
		}
		frontier = next
	}
	return complete
}

func symbolMetaFor(lang *Language, sym Symbol) (SymbolMetadata, bool) {
	if lang == nil || int(sym) < 0 || int(sym) >= len(lang.symbolMetadata()) {
		return SymbolMetadata{}, false
	}
	return lang.symbolMetadata()[sym], true
}
