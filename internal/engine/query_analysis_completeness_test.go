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
func branchingDepthNineAnalysis(width, layers, dummyStates int, incompleteEdgeFirst bool) (*languageChildAnalysis, Symbol) {
	const (
		leaf        = Symbol(1)
		parent      = Symbol(2)
		dummyTarget = Symbol(3)
		hiddenStart = Symbol(4)
	)
	totalSymbols := int(hiddenStart) + layers*width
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
	if incompleteEdgeFirst {
		// Symbol(totalSymbols) has no metadata entry.
		addState(parent, []Symbol{Symbol(totalSymbols)})
	}
	addState(parent, layerSymbols(0))
	for layer := 0; layer < layers; layer++ {
		for j := 0; j < width; j++ {
			next := []Symbol{leaf}
			if layer+1 < layers {
				next = layerSymbols(layer + 1)
			}
			addState(hiddenSymbol(layer, j), next)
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
			a, parent := branchingDepthNineAnalysis(4, 9, 100_000, tc.incompleteEdgeFirst)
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
