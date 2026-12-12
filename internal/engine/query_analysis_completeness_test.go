package engine

import (
	"fmt"
	"testing"
	"time"
)

func callLegalNamedChildren(t *testing.T, a *languageChildAnalysis, parent Symbol) (map[Symbol]bool, bool) {
	t.Helper()
	type result struct {
		children map[Symbol]bool
		ok       bool
	}
	done := make(chan result, 1)
	go func() {
		children, ok := a.legalNamedChildren(parent)
		done <- result{children, ok}
	}()
	select {
	case r := <-done:
		return r.children, r.ok
	case <-time.After(5 * time.Second):
		t.Fatal("legalNamedChildren timed out after 5s")
		return nil, false
	}
}

// manualChainAnalysis builds an analysis whose parent reduces through a
// chain of hidden wrappers to leaf: parent -> h1 -> ... -> hn -> leaf.
func manualChainAnalysis(chain int) (*languageChildAnalysis, Symbol, Symbol) {
	const (
		leaf   = Symbol(1)
		other  = Symbol(2)
		parent = Symbol(3)
	)
	names := []string{"end", "leaf", "other", "parent"}
	metas := []SymbolMetadata{
		{SymbolName: "end", Visible: true},
		{SymbolName: "leaf", Visible: true, Named: true},
		{SymbolName: "other", Visible: true, Named: true},
		{SymbolName: "parent", Visible: true, Named: true},
	}
	hidden := make([]Symbol, chain)
	for i := 0; i < chain; i++ {
		sym := Symbol(4 + i)
		hidden[i] = sym
		names = append(names, fmt.Sprintf("h%d", i+1))
		metas = append(metas, SymbolMetadata{SymbolName: fmt.Sprintf("h%d", i+1), Named: true})
	}
	lang := NewLanguage(&LanguageFields{
		SymbolCount:    uint32(len(names)),
		TokenCount:     1,
		SymbolNames:    names,
		SymbolMetadata: metas,
		AliasSequences: [][]Symbol{{}},
	})
	childOf := func(i int) Symbol {
		// i==0 is parent, i>=1 is hidden[i-1]
		if i == 0 {
			if chain == 0 {
				return leaf
			}
			return hidden[0]
		}
		if i == chain {
			return leaf
		}
		return hidden[i]
	}
	total := chain + 1
	preds := make([][]childEdge, total)
	reduces := make([][]stateReduce, total)
	for s := 0; s < total; s++ {
		target := parent
		if s > 0 {
			target = hidden[s-1]
		}
		reduces[s] = []stateReduce{{target: target, productionID: 0, childCount: 1}}
		preds[s] = []childEdge{{from: 0, sym: childOf(s)}}
	}
	_ = other
	a := &languageChildAnalysis{
		lang:           lang,
		predecessors:   preds,
		reducesByState: reduces,
		ok:             true,
		cache:          make(map[Symbol]childSetResult),
	}
	return a, parent, leaf
}

func TestQueryChildAnalysisRequiresCompleteProof(t *testing.T) {
	t.Run("chain of eight hidden wrappers is complete", func(t *testing.T) {
		a, parent, leaf := manualChainAnalysis(8)
		children, ok := callLegalNamedChildren(t, a, parent)
		if !ok {
			t.Fatal("chain 8: legalNamedChildren returned ok=false, want a complete proof")
		}
		if !children[leaf] {
			t.Fatalf("chain 8: children = %v, want leaf %d present", children, leaf)
		}
	})

	t.Run("back-edge to open symbol at depth limit is complete", func(t *testing.T) {
		a, parent, leaf := manualChainAnalysis(8)
		a.predecessors[8] = append(a.predecessors[8], childEdge{from: 0, sym: Symbol(4 + 7)})
		children, ok := callLegalNamedChildren(t, a, parent)
		if !ok {
			t.Fatal("back-edge at depth limit: legalNamedChildren returned ok=false, want a complete proof")
		}
		if !children[leaf] {
			t.Fatalf("back-edge at depth limit: children = %v, want leaf %d present", children, leaf)
		}
	})

	t.Run("chain of nine hidden wrappers is incomplete", func(t *testing.T) {
		a, parent, _ := manualChainAnalysis(9)
		if _, ok := callLegalNamedChildren(t, a, parent); ok {
			t.Fatal("chain 9: legalNamedChildren returned ok=true from a depth-bounded expansion")
		}
		// The call-stack-dependent failure must not be cached as complete.
		if _, ok := callLegalNamedChildren(t, a, parent); ok {
			t.Fatal("chain 9: second call returned ok=true after a depth-bounded expansion")
		}
	})

	t.Run("recursive hidden wrapper resolves its visible exit", func(t *testing.T) {
		const (
			leaf   = Symbol(1)
			parent = Symbol(2)
			rec    = Symbol(3)
		)
		lang := NewLanguage(&LanguageFields{
			SymbolCount: 4,
			TokenCount:  1,
			SymbolNames: []string{"end", "leaf", "parent", "rec"},
			SymbolMetadata: []SymbolMetadata{
				{SymbolName: "end", Visible: true},
				{SymbolName: "leaf", Visible: true, Named: true},
				{SymbolName: "parent", Visible: true, Named: true},
				{SymbolName: "rec", Named: true},
			},
			AliasSequences: [][]Symbol{{}},
		})
		a := &languageChildAnalysis{
			lang: lang,
			predecessors: [][]childEdge{
				{{from: 0, sym: rec}},
				{{from: 0, sym: leaf}, {from: 0, sym: rec}},
			},
			reducesByState: [][]stateReduce{
				{{target: parent, childCount: 1}},
				{{target: rec, childCount: 1}},
			},
			ok:    true,
			cache: make(map[Symbol]childSetResult),
		}
		// The recursive wrapper's reachable closure is itself plus its
		// visible exit, so a top-level lookup resolves it exactly: the
		// visible exit is a legal flattened child and must not be
		// flagged impossible, and the analysis must terminate.
		children, ok := callLegalNamedChildren(t, a, parent)
		if !ok || !children[leaf] {
			t.Fatalf("recursive wrapper: parent children=%v ok=%v, want leaf present with ok=true", children, ok)
		}
		children, ok = callLegalNamedChildren(t, a, rec)
		if !ok || !children[leaf] {
			t.Fatalf("recursive wrapper: rec children=%v ok=%v, want leaf present with ok=true", children, ok)
		}
	})

	t.Run("same-state same-arity productions with different aliases", func(t *testing.T) {
		const (
			raw    = Symbol(1)
			alias  = Symbol(2)
			parent = Symbol(3)
		)
		lang := NewLanguage(&LanguageFields{
			SymbolCount: 4,
			TokenCount:  1,
			SymbolNames: []string{"end", "raw", "alias", "parent"},
			SymbolMetadata: []SymbolMetadata{
				{SymbolName: "end", Visible: true},
				{SymbolName: "raw", Visible: true, Named: true},
				{SymbolName: "alias", Visible: true, Named: true},
				{SymbolName: "parent", Visible: true, Named: true},
			},
			AliasSequences: [][]Symbol{{alias}, {0}},
		})
		a := &languageChildAnalysis{
			lang: lang,
			predecessors: [][]childEdge{
				{{from: 0, sym: raw}},
			},
			reducesByState: [][]stateReduce{
				{
					{target: parent, productionID: 0, childCount: 1},
					{target: parent, productionID: 1, childCount: 1},
				},
			},
			ok:    true,
			cache: make(map[Symbol]childSetResult),
		}
		children, ok := callLegalNamedChildren(t, a, parent)
		if !ok {
			t.Fatal("alias productions: ok=false, want complete")
		}
		if !children[raw] {
			t.Fatalf("alias productions: raw child %d missing from %v (seed dedup collapsed productions)", raw, children)
		}
		if !children[alias] {
			t.Fatalf("alias productions: alias child %d missing from %v", alias, children)
		}
	})

	t.Run("missing metadata prevents a complete proof", func(t *testing.T) {
		const (
			leaf    = Symbol(1)
			parent  = Symbol(2)
			unknown = Symbol(3)
		)
		lang := NewLanguage(&LanguageFields{
			SymbolCount: 4,
			TokenCount:  1,
			SymbolNames: []string{"end", "leaf", "parent", "unknown"},
			SymbolMetadata: []SymbolMetadata{
				{SymbolName: "end", Visible: true},
				{SymbolName: "leaf", Visible: true, Named: true},
				{SymbolName: "parent", Visible: true, Named: true},
				// no metadata for unknown (index 3)
			},
			AliasSequences: [][]Symbol{{}},
		})
		a := &languageChildAnalysis{
			lang: lang,
			predecessors: [][]childEdge{
				{{from: 0, sym: leaf}, {from: 0, sym: unknown}},
			},
			reducesByState: [][]stateReduce{
				{{target: parent, childCount: 1}},
			},
			ok:    true,
			cache: make(map[Symbol]childSetResult),
		}
		if _, ok := callLegalNamedChildren(t, a, parent); ok {
			t.Fatal("missing metadata: ok=true despite an unclassifiable child edge")
		}
	})

	// Integration through ValidateQueryPatterns and strict query compilation.
	for _, chain := range []int{8, 9} {
		chain := chain
		t.Run(fmt.Sprintf("integration chain %d is not flagged", chain), func(t *testing.T) {
			lang := syntheticChainLanguage(chain, false)
			q, err := NewQuery("(parent (leaf) @c)", lang)
			if err != nil {
				t.Fatalf("NewQuery: %v", err)
			}
			if issues := ValidateQueryPatterns(lang, q); len(issues) != 0 {
				t.Fatalf("ValidateQueryPatterns flagged chain %d: %v", chain, issues)
			}
			if _, err := NewQueryWithOptions("(parent (leaf) @c)", lang, WithStrictPatternValidation()); err != nil {
				t.Fatalf("strict NewQuery rejected chain %d: %v", chain, err)
			}
		})
	}

	t.Run("integration completely analyzed impossible child is flagged", func(t *testing.T) {
		lang := syntheticChainLanguage(0, false)
		q, err := NewQuery("(parent (leaf) @c)", lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		issues := ValidateQueryPatterns(lang, q)
		if len(issues) != 1 || issues[0].Kind != PatternIssueImpossibleChild {
			t.Fatalf("ValidateQueryPatterns = %v, want one PatternIssueImpossibleChild", issues)
		}
		if issues[0].ParentType != "parent" || issues[0].ChildType != "leaf" {
			t.Fatalf("issue parent/child = %q/%q, want parent/leaf", issues[0].ParentType, issues[0].ChildType)
		}
		if _, err := NewQueryWithOptions("(parent (leaf) @c)", lang, WithStrictPatternValidation()); err == nil {
			t.Fatal("strict NewQuery accepted a completely analyzed impossible child")
		}
	})
}

// Symbols shared by every branchingDepthNineAnalysis graph.
const (
	branchingLeafSymbol        = Symbol(1)
	branchingHiddenStartSymbol = Symbol(4)
)

// branchingGraphShape selects the variants of branchingDepthNineAnalysis.
type branchingGraphShape struct {
	// incompleteEdgeFirst gives parent an earlier seed whose only
	// predecessor edge carries a symbol with no metadata, so parent's
	// backward walk is incomplete before the branching seed is reached.
	incompleteEdgeFirst bool
	// selfLoopLastLayer gives every last-layer symbol the predecessor
	// edges {leaf, itself}: the shape of a generated repeat helper.
	selfLoopLastLayer bool
	// unresolvedSiblingLast appends, after parent's layer-0 children, one
	// hidden nonterminal that no state reduces to, so parent's analysis
	// becomes incomplete only after the whole layered graph was expanded.
	unresolvedSiblingLast bool
}

// branchingDepthNineAnalysis builds a shared layered hidden graph:
// parent's hidden children are the width symbols of layer 0, every symbol
// in layer i has all width symbols of layer i+1 as hidden children, and
// the last layer points at leaf. Expanding it past the depth bound must
// not enumerate every root-to-leaf path through the shared layers. The
// dummyStates reducers for an unrelated symbol inflate the per-expansion
// seed scan over reducesByState, so path enumeration is expensive while a
// bounded (early-exit) expansion stays cheap. When incompleteEdgeFirst is
// set, parent has an earlier seed whose only predecessor edge carries a
// symbol with no metadata, making its backward walk incomplete before the
// branching seed is reached.
func branchingDepthNineAnalysis(width, layers, dummyStates int, shape branchingGraphShape) (*languageChildAnalysis, Symbol) {
	const (
		parent      = Symbol(2)
		dummyTarget = Symbol(3)
	)
	leaf := branchingLeafSymbol
	hiddenStart := branchingHiddenStartSymbol
	totalSymbols := int(hiddenStart) + layers*width + 1
	unresolved := Symbol(totalSymbols - 1)
	names := make([]string, totalSymbols)
	metas := make([]SymbolMetadata, totalSymbols)
	names[0], metas[0] = "end", SymbolMetadata{SymbolName: "end", Visible: true}
	names[leaf], metas[leaf] = "leaf", SymbolMetadata{SymbolName: "leaf", Visible: true, Named: true}
	names[parent], metas[parent] = "parent", SymbolMetadata{SymbolName: "parent", Visible: true, Named: true}
	names[dummyTarget], metas[dummyTarget] = "dummy", SymbolMetadata{SymbolName: "dummy", Visible: true, Named: true}
	for s := hiddenStart; s < Symbol(totalSymbols); s++ {
		names[s] = fmt.Sprintf("h%d", int(s))
		metas[s] = SymbolMetadata{SymbolName: names[s], Named: true}
	}
	lang := NewLanguage(&LanguageFields{
		SymbolCount:    uint32(totalSymbols),
		TokenCount:     1,
		SymbolNames:    names,
		SymbolMetadata: metas,
		AliasSequences: [][]Symbol{{}},
	})
	var predecessors [][]childEdge
	var reduces [][]stateReduce
	addState := func(target Symbol, childSyms []Symbol) {
		reduces = append(reduces, []stateReduce{{target: target, childCount: 1}})
		var preds []childEdge
		for _, c := range childSyms {
			preds = append(preds, childEdge{from: 0, sym: c})
		}
		predecessors = append(predecessors, preds)
	}
	hiddenSymbol := func(layer, j int) Symbol {
		return hiddenStart + Symbol(layer*width+j)
	}
	layerSymbols := func(layer int) []Symbol {
		syms := make([]Symbol, width)
		for j := range syms {
			syms[j] = hiddenSymbol(layer, j)
		}
		return syms
	}
	if shape.incompleteEdgeFirst {
		// Symbol(totalSymbols) has no metadata entry.
		addState(parent, []Symbol{Symbol(totalSymbols)})
	}
	rootChildren := layerSymbols(0)
	if shape.unresolvedSiblingLast {
		rootChildren = append(rootChildren, unresolved)
	}
	addState(parent, rootChildren)
	for layer := 0; layer < layers; layer++ {
		for j := 0; j < width; j++ {
			sym := hiddenSymbol(layer, j)
			next := []Symbol{leaf}
			if layer+1 < layers {
				next = layerSymbols(layer + 1)
			} else if shape.selfLoopLastLayer {
				next = []Symbol{leaf, sym}
			}
			addState(sym, next)
		}
	}
	for i := 0; i < dummyStates; i++ {
		reduces = append(reduces, []stateReduce{{target: dummyTarget, childCount: 1}})
		predecessors = append(predecessors, nil)
	}
	a := &languageChildAnalysis{
		lang:           lang,
		predecessors:   predecessors,
		reducesByState: reduces,
		ok:             true,
		cache:          make(map[Symbol]childSetResult),
	}
	return a, parent
}

func TestQueryChildAnalysisSharedBranchingDepthNineBoundedWork(t *testing.T) {
	for _, tc := range []struct {
		name                string
		incompleteEdgeFirst bool
	}{
		{name: "hidden expansion incomplete"},
		{name: "edge walk incomplete", incompleteEdgeFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, parent := branchingDepthNineAnalysis(4, 9, 100_000, branchingGraphShape{incompleteEdgeFirst: tc.incompleteEdgeFirst})
			start := time.Now()
			children, ok := callLegalNamedChildren(t, a, parent)
			t.Logf("legalNamedChildren returned ok=%v after %s", ok, time.Since(start))
			if ok {
				t.Fatal("branching depth nine: ok=true, want incomplete")
			}
			if len(children) != 0 {
				t.Fatalf("branching depth nine: partial children published: %v", children)
			}
			if cached, found := a.cache[parent]; found && cached.ok {
				t.Fatal("branching depth nine: partial result cached as complete")
			}
			if _, ok := callLegalNamedChildren(t, a, parent); ok {
				t.Fatal("branching depth nine: second call returned ok=true")
			}
			if cached, found := a.cache[parent]; found && cached.ok {
				t.Fatal("branching depth nine: partial result cached as complete after second call")
			}
		})
	}
}

// syntheticChainLanguage builds parse tables (rather than a hand-built
// analysis) realizing parent -> h1 -> ... -> hn -> leaf, or, for chain==0
// with leafDirect==false, parent -> other. State 0 is the common
// predecessor source; state 1 is parent's reduce state and subsequent
// states are the hidden wrappers' reduce states.
func syntheticChainLanguage(chain int, leafDirect bool) *Language {
	const (
		leaf   = Symbol(1)
		other  = Symbol(2)
		parent = Symbol(3)
	)
	names := []string{"end", "leaf", "other", "parent"}
	metas := []SymbolMetadata{
		{SymbolName: "end", Visible: true},
		{SymbolName: "leaf", Visible: true, Named: true},
		{SymbolName: "other", Visible: true, Named: true},
		{SymbolName: "parent", Visible: true, Named: true},
	}
	hidden := make([]Symbol, chain)
	for i := 0; i < chain; i++ {
		sym := Symbol(4 + i)
		hidden[i] = sym
		names = append(names, fmt.Sprintf("h%d", i+1))
		metas = append(metas, SymbolMetadata{SymbolName: fmt.Sprintf("h%d", i+1), Named: true})
	}
	symbolCount := len(names)
	wrappers := []Symbol{parent}
	wrappers = append(wrappers, hidden...)
	totalStates := 1 + len(wrappers)
	actions := []ParseActionEntry{{}}
	actionIdx := make(map[Symbol]int)
	aliases := make([][]Symbol, len(wrappers))
	for i, w := range wrappers {
		actionIdx[w] = len(actions)
		actions = append(actions, ParseActionEntry{Actions: []ParseAction{{
			Type:         ParseActionReduce,
			Symbol:       w,
			ChildCount:   1,
			ProductionID: uint16(i),
		}}})
		aliases[i] = []Symbol{}
	}
	table := make([][]uint16, totalStates)
	for i := range table {
		table[i] = make([]uint16, symbolCount)
	}
	childOf := func(wrapperIdx int) Symbol {
		if wrapperIdx == 0 {
			if chain == 0 {
				if leafDirect {
					return leaf
				}
				return other
			}
			return hidden[0]
		}
		if wrapperIdx == chain {
			return leaf
		}
		return hidden[wrapperIdx]
	}
	seedState := func(wrapperIdx int) int { return 1 + wrapperIdx }
	for i := range wrappers {
		table[0][childOf(i)] = uint16(seedState(i))
		table[seedState(i)][0] = uint16(actionIdx[wrappers[i]])
	}
	return NewLanguage(&LanguageFields{
		SymbolCount:     uint32(symbolCount),
		TokenCount:      1,
		StateCount:      uint32(totalStates),
		LargeStateCount: uint32(totalStates),
		InitialState:    1,
		SymbolNames:     names,
		SymbolMetadata:  metas,
		ParseTable:      table,
		ParseActions:    actions,
		AliasSequences:  aliases,
	})
}

func TestQueryChildAnalysisSharedCyclicSubgraphBoundedWork(t *testing.T) {
	const layers = 7
	for _, tc := range []struct {
		name        string
		width       int
		dummyStates int
	}{
		// No dummy states: every expansion is cheap, so this case always
		// reaches the expansion-count assertion and fails there, not on
		// the timeout, when a shared cyclic subgraph is expanded per path.
		{name: "expansion count", width: 4, dummyStates: 0},
		// 100,000 dummy states make each expansion scan 100,000 reduce
		// entries. Per-path expansion then needs about 1e10 loop
		// iterations. The helper's 5 s timeout is a backstop that catches
		// that on most hosts; on a host fast enough to finish, the
		// expansion-count assertion below catches it.
		{name: "bounded time", width: 5, dummyStates: 100_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, parent := branchingDepthNineAnalysis(tc.width, layers, tc.dummyStates, branchingGraphShape{selfLoopLastLayer: true})
			// parent plus every hidden symbol, each expanded exactly once.
			wantExpansions := 1 + tc.width*layers
			children, ok := callLegalNamedChildren(t, a, parent)
			if !ok {
				t.Fatal("shared cyclic subgraph: ok=false, want a complete proof")
			}
			if len(children) != 1 || !children[branchingLeafSymbol] {
				t.Fatalf("shared cyclic subgraph: children = %v, want exactly leaf %d", children, branchingLeafSymbol)
			}
			if a.expansions != wantExpansions {
				t.Fatalf("shared cyclic subgraph: expansions = %d, want %d (each reachable symbol expanded once)", a.expansions, wantExpansions)
			}
			// Every hidden symbol's exact set is now cached: later lookups
			// return it and expand nothing.
			for i := 0; i < tc.width*layers; i++ {
				sym := branchingHiddenStartSymbol + Symbol(i)
				got, ok := callLegalNamedChildren(t, a, sym)
				if !ok || len(got) != 1 || !got[branchingLeafSymbol] {
					t.Fatalf("hidden symbol %d: children=%v ok=%v, want exactly leaf with ok=true", sym, got, ok)
				}
			}
			if a.expansions != wantExpansions {
				t.Fatalf("later lookups expanded again: expansions = %d, want %d", a.expansions, wantExpansions)
			}
		})
	}
}

func TestQueryChildAnalysisIncompleteAfterSharedCyclicSubgraphBoundedWork(t *testing.T) {
	const layers = 7
	for _, tc := range []struct {
		name        string
		width       int
		dummyStates int
	}{
		{name: "expansion count", width: 4, dummyStates: 0},
		{name: "bounded time", width: 5, dummyStates: 100_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, parent := branchingDepthNineAnalysis(tc.width, layers, tc.dummyStates, branchingGraphShape{selfLoopLastLayer: true, unresolvedSiblingLast: true})
			// parent, every layered hidden symbol once, and the unresolved
			// sibling (its seed scan finds nothing).
			wantExpansions := 1 + tc.width*layers + 1
			assertNothingPartial := func(stage string) {
				t.Helper()
				if cached, found := a.cache[parent]; found && cached.ok {
					t.Fatalf("%s: incomplete parent cached as complete", stage)
				}
				// Every hidden symbol's exact set in this graph is {leaf}.
				for sym, cached := range a.cache {
					if cached.ok && (len(cached.children) != 1 || !cached.children[branchingLeafSymbol]) {
						t.Fatalf("%s: symbol %d cached with a set that is not exact: %v", stage, sym, cached.children)
					}
				}
			}
			children, ok := callLegalNamedChildren(t, a, parent)
			if ok {
				t.Fatal("unresolved sibling: ok=true, want incomplete")
			}
			if len(children) != 0 {
				t.Fatalf("unresolved sibling: partial children published: %v", children)
			}
			if a.expansions != wantExpansions {
				t.Fatalf("first call: expansions = %d, want %d (each symbol expanded once before the incomplete result)", a.expansions, wantExpansions)
			}
			assertNothingPartial("first call")
			if _, ok := callLegalNamedChildren(t, a, parent); ok {
				t.Fatal("unresolved sibling: second call returned ok=true")
			}
			// Only parent is expanded again: the layered symbols are
			// cached as exact and the unresolved sibling as unresolved.
			if a.expansions != wantExpansions+1 {
				t.Fatalf("second call: expansions = %d, want %d", a.expansions, wantExpansions+1)
			}
			assertNothingPartial("second call")
		})
	}
}

func TestQueryChildAnalysisCyclicComponentSetsAreExact(t *testing.T) {
	const (
		y      = Symbol(1)
		z      = Symbol(2)
		w      = Symbol(3)
		parent = Symbol(4)
		hidA   = Symbol(5)
		hidB   = Symbol(6)
		hidC   = Symbol(7)
	)
	build := func() *languageChildAnalysis {
		lang := NewLanguage(&LanguageFields{
			SymbolCount: 8,
			TokenCount:  1,
			SymbolNames: []string{"end", "y", "z", "w", "parent", "a", "b", "c"},
			SymbolMetadata: []SymbolMetadata{
				{SymbolName: "end", Visible: true},
				{SymbolName: "y", Visible: true, Named: true},
				{SymbolName: "z", Visible: true, Named: true},
				{SymbolName: "w", Visible: true, Named: true},
				{SymbolName: "parent", Visible: true, Named: true},
				{SymbolName: "a", Named: true},
				{SymbolName: "b", Named: true},
				{SymbolName: "c", Named: true},
			},
			AliasSequences: [][]Symbol{{}},
		})
		return &languageChildAnalysis{
			lang: lang,
			predecessors: [][]childEdge{
				{{from: 0, sym: hidA}},                       // parent -> a
				{{from: 0, sym: hidB}, {from: 0, sym: hidC}}, // a -> b | c
				{{from: 0, sym: hidA}, {from: 0, sym: y}},    // b -> a | y
				{{from: 0, sym: hidB}, {from: 0, sym: z}},    // c -> b | z
			},
			reducesByState: [][]stateReduce{
				{{target: parent, childCount: 1}},
				{{target: hidA, childCount: 1}},
				{{target: hidB, childCount: 1}},
				{{target: hidC, childCount: 1}},
			},
			ok:    true,
			cache: make(map[Symbol]childSetResult),
		}
	}
	for _, tc := range []struct {
		name  string
		order []Symbol
	}{
		{name: "parent first", order: []Symbol{parent, hidA, hidB, hidC}},
		{name: "cycle member first", order: []Symbol{hidB, parent, hidA, hidC}},
		{name: "last member first", order: []Symbol{hidC, hidA, parent, hidB}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := build()
			for _, sym := range tc.order {
				children, ok := callLegalNamedChildren(t, a, sym)
				if !ok {
					t.Fatalf("symbol %d: ok=false, want a complete proof", sym)
				}
				// y and z are legal (accepted); w is impossible (flagged).
				if len(children) != 2 || !children[y] || !children[z] || children[w] {
					t.Fatalf("symbol %d: children = %v, want exactly {y, z}", sym, children)
				}
			}
			// Four symbols, each expanded once in the analysis's lifetime.
			if a.expansions != 4 {
				t.Fatalf("expansions = %d, want 4 (each symbol expanded once across all lookups)", a.expansions)
			}
		})
	}
}

// syntheticSelfLoopLanguage builds parse tables realizing parent -> rec and
// rec -> leaf | rec (the shape of a generated repeat helper). State 1 is
// parent's reduce state and state 2 is rec's reduce state.
func syntheticSelfLoopLanguage() *Language {
	const (
		leaf   = Symbol(1)
		parent = Symbol(3)
		rec    = Symbol(4)
	)
	names := []string{"end", "leaf", "other", "parent", "rec"}
	metas := []SymbolMetadata{
		{SymbolName: "end", Visible: true},
		{SymbolName: "leaf", Visible: true, Named: true},
		{SymbolName: "other", Visible: true, Named: true},
		{SymbolName: "parent", Visible: true, Named: true},
		{SymbolName: "rec", Named: true},
	}
	actions := []ParseActionEntry{
		{},
		{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: parent, ChildCount: 1, ProductionID: 0}}},
		{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: rec, ChildCount: 1, ProductionID: 1}}},
	}
	table := make([][]uint16, 3)
	for i := range table {
		table[i] = make([]uint16, len(names))
	}
	table[0][rec] = 1  // parent -> rec
	table[0][leaf] = 2 // rec -> leaf
	table[1][rec] = 2  // rec -> rec
	table[1][0] = 1    // state 1 reduces to parent
	table[2][0] = 2    // state 2 reduces to rec
	return NewLanguage(&LanguageFields{
		SymbolCount:     uint32(len(names)),
		TokenCount:      1,
		StateCount:      3,
		LargeStateCount: 3,
		InitialState:    1,
		SymbolNames:     names,
		SymbolMetadata:  metas,
		ParseTable:      table,
		ParseActions:    actions,
		AliasSequences:  [][]Symbol{{}, {}},
	})
}

func TestQueryChildAnalysisSelfLoopWrapperThroughQueryValidation(t *testing.T) {
	lang := syntheticSelfLoopLanguage()
	legal, err := NewQuery("(parent (leaf) @c)", lang)
	if err != nil {
		t.Fatalf("NewQuery legal: %v", err)
	}
	if issues := ValidateQueryPatterns(lang, legal); len(issues) != 0 {
		t.Fatalf("legal child through a self-referential wrapper was flagged: %v", issues)
	}
	if _, err := NewQueryWithOptions("(parent (leaf) @c)", lang, WithStrictPatternValidation()); err != nil {
		t.Fatalf("strict NewQuery rejected a legal child: %v", err)
	}
	impossible, err := NewQuery("(parent (other) @c)", lang)
	if err != nil {
		t.Fatalf("NewQuery impossible: %v", err)
	}
	issues := ValidateQueryPatterns(lang, impossible)
	if len(issues) != 1 || issues[0].Kind != PatternIssueImpossibleChild {
		t.Fatalf("ValidateQueryPatterns = %v, want one PatternIssueImpossibleChild", issues)
	}
	if _, err := NewQueryWithOptions("(parent (other) @c)", lang, WithStrictPatternValidation()); err == nil {
		t.Fatal("strict NewQuery accepted an impossible child")
	}
}

// Symbols of the deep-loop graph: parent -> x | c1, x -> leaf | x (the shape
// of a repeat helper), and the chain c1 -> c2 -> ... -> c7 -> x. The chain
// reaches x at recursion depth 8, the last depth inside the bound, so the
// self-edge of an x first expanded there is at depth 9.
// c(i) is deepLoopChainStart + i - 1.
const (
	deepLoopLeaf       = Symbol(1)
	deepLoopOther      = Symbol(2)
	deepLoopParent     = Symbol(3)
	deepLoopX          = Symbol(4)
	deepLoopChainStart = Symbol(5)
	deepLoopChain      = maxHiddenChildRecursionDepth - 1
)

func deepLoopSymbols() ([]string, []SymbolMetadata) {
	names := []string{"end", "leaf", "other", "parent", "x"}
	metas := []SymbolMetadata{
		{SymbolName: "end", Visible: true},
		{SymbolName: "leaf", Visible: true, Named: true},
		{SymbolName: "other", Visible: true, Named: true},
		{SymbolName: "parent", Visible: true, Named: true},
		{SymbolName: "x", Named: true},
	}
	for i := 1; i <= deepLoopChain; i++ {
		name := fmt.Sprintf("c%d", i)
		names = append(names, name)
		metas = append(metas, SymbolMetadata{SymbolName: name, Named: true})
	}
	return names, metas
}

// deepLoopAnalysis builds the deep-loop graph as a hand-built analysis.
// xFirst puts x before c1 in parent's hidden children.
func deepLoopAnalysis(xFirst bool) *languageChildAnalysis {
	names, metas := deepLoopSymbols()
	lang := NewLanguage(&LanguageFields{
		SymbolCount:    uint32(len(names)),
		TokenCount:     1,
		SymbolNames:    names,
		SymbolMetadata: metas,
		AliasSequences: [][]Symbol{{}},
	})
	var predecessors [][]childEdge
	var reduces [][]stateReduce
	addState := func(target Symbol, childSyms ...Symbol) {
		reduces = append(reduces, []stateReduce{{target: target, childCount: 1}})
		var preds []childEdge
		for _, c := range childSyms {
			preds = append(preds, childEdge{from: 0, sym: c})
		}
		predecessors = append(predecessors, preds)
	}
	if xFirst {
		addState(deepLoopParent, deepLoopX, deepLoopChainStart)
	} else {
		addState(deepLoopParent, deepLoopChainStart, deepLoopX)
	}
	addState(deepLoopX, deepLoopLeaf, deepLoopX)
	for i := 0; i < deepLoopChain; i++ {
		next := deepLoopX
		if i+1 < deepLoopChain {
			next = deepLoopChainStart + Symbol(i+1)
		}
		addState(deepLoopChainStart+Symbol(i), next)
	}
	return &languageChildAnalysis{
		lang:           lang,
		predecessors:   predecessors,
		reducesByState: reduces,
		ok:             true,
		cache:          make(map[Symbol]childSetResult),
	}
}

func TestQueryChildAnalysisReusesClosedSelfLoopBelowDeepChain(t *testing.T) {
	// parent, x and c1..c7.
	const symbols = 2 + deepLoopChain
	wantExactlyLeaf := func(t *testing.T, what string, children map[Symbol]bool, ok bool) {
		t.Helper()
		if !ok {
			t.Fatalf("%s: ok=false, want a complete proof", what)
		}
		if len(children) != 1 || !children[deepLoopLeaf] || children[deepLoopOther] {
			t.Fatalf("%s: children = %v, want exactly leaf %d", what, children, deepLoopLeaf)
		}
	}

	t.Run("self-loop symbol first", func(t *testing.T) {
		// x closes at depth 1 with {leaf}. The chain then reaches it at
		// depth 8 and must reuse that set, not expand x again: a second
		// expansion puts x's self-edge at depth 9, past the bound.
		a := deepLoopAnalysis(true)
		children, ok := callLegalNamedChildren(t, a, deepLoopParent)
		wantExactlyLeaf(t, "parent", children, ok)
		if a.expansions != symbols {
			t.Fatalf("expansions = %d, want %d (each symbol expanded once)", a.expansions, symbols)
		}
	})

	t.Run("chain first", func(t *testing.T) {
		// The chain reaches x first, at depth 8, so x's self-edge is at
		// depth 9. That edge is a back-edge to an open symbol: it expands
		// nothing, so the proof stays exact and must publish {leaf}.
		a := deepLoopAnalysis(false)
		children, ok := callLegalNamedChildren(t, a, deepLoopParent)
		wantExactlyLeaf(t, "parent", children, ok)
		if a.expansions != symbols {
			t.Fatalf("expansions = %d, want %d (each symbol expanded once)", a.expansions, symbols)
		}
		children, ok = callLegalNamedChildren(t, a, deepLoopX)
		wantExactlyLeaf(t, "x", children, ok)
	})
}

// syntheticDeepLoopLanguage builds parse tables realizing the deep-loop
// graph. State 0 is a source state, state 1 reduces to parent, state 2 to x
// and states 3..9 to c1..c7. A goto cell holds the state it leads to and
// each (state, symbol) cell holds one target, so the three edges labelled x
// leave three different states. buildLanguageChildAnalysis records
// predecessor edges in (source state, symbol) order, which fixes the order
// of parent's hidden children.
func syntheticDeepLoopLanguage(xFirst bool) *Language {
	const (
		parentState = 1
		xState      = 2
		chainState  = 3 // c1's reduce state; c(i) reduces in chainState+i-1
	)
	names, metas := deepLoopSymbols()
	wrappers := []Symbol{deepLoopParent, deepLoopX}
	for i := 0; i < deepLoopChain; i++ {
		wrappers = append(wrappers, deepLoopChainStart+Symbol(i))
	}
	totalStates := 1 + len(wrappers)
	table := make([][]uint16, totalStates)
	for i := range table {
		table[i] = make([]uint16, len(names))
	}
	actions := []ParseActionEntry{{}}
	aliases := make([][]Symbol, len(wrappers))
	for i, w := range wrappers {
		// Wrapper i reduces in state 1+i through action 1+i.
		actions = append(actions, ParseActionEntry{Actions: []ParseAction{{
			Type:         ParseActionReduce,
			Symbol:       w,
			ChildCount:   1,
			ProductionID: uint16(i),
		}}})
		aliases[i] = []Symbol{}
		table[1+i][0] = uint16(1 + i)
	}
	table[0][deepLoopLeaf] = xState        // x -> leaf
	table[parentState][deepLoopX] = xState // x -> x
	for i := 0; i+1 < deepLoopChain; i++ {
		// c(i+1) -> c(i+2)
		table[0][deepLoopChainStart+Symbol(i+1)] = uint16(chainState + i)
	}
	table[xState][deepLoopX] = uint16(chainState + deepLoopChain - 1) // c7 -> x
	table[0][deepLoopChainStart] = parentState                        // parent -> c1
	if xFirst {
		// parent -> x from state 0: recorded before c1 (lower symbol).
		table[0][deepLoopX] = parentState
	} else {
		// parent -> x from a later state: recorded after c1.
		table[chainState][deepLoopX] = parentState
	}
	return NewLanguage(&LanguageFields{
		SymbolCount:     uint32(len(names)),
		TokenCount:      1,
		StateCount:      uint32(totalStates),
		LargeStateCount: uint32(totalStates),
		InitialState:    1,
		SymbolNames:     names,
		SymbolMetadata:  metas,
		ParseTable:      table,
		ParseActions:    actions,
		AliasSequences:  aliases,
	})
}

func TestQueryChildAnalysisDeepLoopThroughQueryValidation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		xFirst      bool
		wantFlagged bool
	}{
		{name: "self-loop symbol first proves the child set", xFirst: true, wantFlagged: true},
		{name: "chain first proves the child set", xFirst: false, wantFlagged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lang := syntheticDeepLoopLanguage(tc.xFirst)

			// Fixture precondition: the tables decode to the intended
			// order of parent's hidden children.
			a := languageChildAnalysisFor(lang)
			if !a.ok || len(a.predecessors) != 3+deepLoopChain {
				t.Fatalf("fixture: analysis ok=%v with %d states, want ok with %d", a.ok, len(a.predecessors), 3+deepLoopChain)
			}
			first, second := deepLoopX, deepLoopChainStart
			if !tc.xFirst {
				first, second = second, first
			}
			if preds := a.predecessors[1]; len(preds) != 2 || preds[0].sym != first || preds[1].sym != second {
				t.Fatalf("fixture: parent's predecessor edges = %v, want symbols [%d %d]", preds, first, second)
			}

			// Passing case: a legal child is accepted either way.
			legal, err := NewQuery("(parent (leaf) @c)", lang)
			if err != nil {
				t.Fatalf("NewQuery legal: %v", err)
			}
			if issues := ValidateQueryPatterns(lang, legal); len(issues) != 0 {
				t.Fatalf("legal child was flagged: %v", issues)
			}
			if _, err := NewQueryWithOptions("(parent (leaf) @c)", lang, WithStrictPatternValidation()); err != nil {
				t.Fatalf("strict NewQuery rejected a legal child: %v", err)
			}

			impossible, err := NewQuery("(parent (other) @c)", lang)
			if err != nil {
				t.Fatalf("NewQuery impossible: %v", err)
			}
			issues := ValidateQueryPatterns(lang, impossible)
			_, strictErr := NewQueryWithOptions("(parent (other) @c)", lang, WithStrictPatternValidation())
			if !tc.wantFlagged {
				// No complete proof: the analysis must report nothing.
				if len(issues) != 0 || strictErr != nil {
					t.Fatalf("unproven child set was used as a proof: issues=%v strict err=%v", issues, strictErr)
				}
				return
			}
			// Failing case: the child set is proven, so the impossible
			// child is flagged and strict compilation rejects it.
			if len(issues) != 1 || issues[0].Kind != PatternIssueImpossibleChild ||
				issues[0].ParentType != "parent" || issues[0].ChildType != "other" {
				t.Fatalf("ValidateQueryPatterns = %v, want one PatternIssueImpossibleChild for other under parent", issues)
			}
			if strictErr == nil {
				t.Fatal("strict NewQuery accepted an impossible child")
			}
		})
	}
}

// FU-115: parent's hidden expansion must not depend on map iteration order.
// Parent has two children in one production; the second hop's frontier
// holds two states, one reaching x directly and one reaching the chain
// c1..c7 -> x. x expands to a hidden non-cyclic child y -> leaf, so y is
// past the depth bound only when the chain is expanded before x. The
// result must be identical for every fresh Language instance.
func TestQueryChildAnalysisHiddenExpansionOrderDeterministic(t *testing.T) {
	const (
		leaf       = Symbol(1)
		parent     = Symbol(3)
		x          = Symbol(4)
		chainStart = Symbol(5) // c1; c(i) is chainStart+i-1, i=1..7
		y          = Symbol(12)
	)
	build := func() *languageChildAnalysis {
		names := []string{"end", "leaf", "other", "parent", "x"}
		metas := []SymbolMetadata{
			{SymbolName: "end", Visible: true},
			{SymbolName: "leaf", Visible: true, Named: true},
			{SymbolName: "other", Visible: true, Named: true},
			{SymbolName: "parent", Visible: true, Named: true},
			{SymbolName: "x", Named: true},
		}
		for i := 1; i <= 7; i++ {
			name := fmt.Sprintf("c%d", i)
			names = append(names, name)
			metas = append(metas, SymbolMetadata{SymbolName: name, Named: true})
		}
		names = append(names, "y")
		metas = append(metas, SymbolMetadata{SymbolName: "y", Named: true})
		lang := NewLanguage(&LanguageFields{
			SymbolCount:    uint32(len(names)),
			TokenCount:     1,
			SymbolNames:    names,
			SymbolMetadata: metas,
			AliasSequences: [][]Symbol{{}},
		})
		const (
			parentState = 1
			stateA      = 2 // second-hop frontier state reaching x
			stateB      = 3 // second-hop frontier state reaching c1
			xState      = 4
			yState      = 5
			chainState0 = 6 // c1's reduce state; c(i) reduces in chainState0+i-1
		)
		predecessors := make([][]childEdge, chainState0+7)
		reduces := make([][]stateReduce, chainState0+7)
		reduces[parentState] = []stateReduce{{target: parent, childCount: 2}}
		predecessors[parentState] = []childEdge{{from: stateA, sym: leaf}, {from: stateB, sym: leaf}}
		predecessors[stateA] = []childEdge{{from: 0, sym: x}}
		predecessors[stateB] = []childEdge{{from: 0, sym: chainStart}}
		reduces[xState] = []stateReduce{{target: x, childCount: 1}}
		predecessors[xState] = []childEdge{{from: 0, sym: y}}
		reduces[yState] = []stateReduce{{target: y, childCount: 1}}
		predecessors[yState] = []childEdge{{from: 0, sym: leaf}}
		for i := 0; i < 7; i++ {
			state := chainState0 + i
			next := x
			if i+1 < 7 {
				next = chainStart + Symbol(i+1)
			}
			reduces[state] = []stateReduce{{target: chainStart + Symbol(i), childCount: 1}}
			predecessors[state] = []childEdge{{from: 0, sym: next}}
		}
		return &languageChildAnalysis{
			lang:           lang,
			predecessors:   predecessors,
			reducesByState: reduces,
			ok:             true,
			cache:          make(map[Symbol]childSetResult),
		}
	}

	var firstChildren map[Symbol]bool
	var firstOK bool
	for iter := 0; iter < 64; iter++ {
		a := build()
		children, ok := callLegalNamedChildren(t, a, parent)
		if iter == 0 {
			firstChildren, firstOK = children, ok
			continue
		}
		if ok != firstOK || len(children) != len(firstChildren) {
			t.Fatalf("iteration %d: result differs from first: ok=%v children=%v, want ok=%v children=%v", iter, ok, children, firstOK, firstChildren)
		}
		for sym := range children {
			if !firstChildren[sym] {
				t.Fatalf("iteration %d: result differs from first: ok=%v children=%v, want ok=%v children=%v", iter, ok, children, firstOK, firstChildren)
			}
		}
	}
	if !firstOK || !firstChildren[leaf] {
		t.Fatalf("deterministic result = ok=%v children=%v, want a complete proof with leaf %d", firstOK, firstChildren, leaf)
	}
}
