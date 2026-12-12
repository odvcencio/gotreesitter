package tablebuild

import (
	"encoding/binary"
	"errors"
	"runtime"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/lexbuild"
)

// closureChainGrammar builds R0 -> R1 "x", R1 -> R2 "x", ..., and
// Rlinks -> "x" "x": links two-step productions plus the final variable.
func closureChainGrammar(links int) (*lexbuild.SyntaxGrammar, *lexbuild.LexicalGrammar) {
	sg := &lexbuild.SyntaxGrammar{}
	for i := 0; i < links; i++ {
		addVariable(sg, "r", prod(plainStep(nonTerm(i+1)), plainStep(term(0))))
	}
	addVariable(sg, "r", prod(plainStep(term(0)), plainStep(term(0))))
	lg := &lexbuild.LexicalGrammar{Variables: []lexbuild.LexicalVariable{
		{Ident: "x", Kind: lexbuild.VarNamed},
	}}
	return sg, lg
}

func buildClosureBuilder(t *testing.T, sg *lexbuild.SyntaxGrammar, lg *lexbuild.LexicalGrammar, inlines *InlinedProductionMap, keyMap *ItemKeyMap) *ParseItemSetBuilder {
	t.Helper()
	if inlines == nil {
		inlines = &InlinedProductionMap{}
	}
	var b *ParseItemSetBuilder
	var err error
	if gerr := guardSize(func() { b, err = newParseItemSetBuilder(sg, lg, inlines, keyMap, ascendingVariables) }); gerr != nil {
		t.Fatal(gerr)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestItemKeyPrefixIdentity compares every key equality relationship of a
// small grammar against a slow test-only definition: cmp equality is
// itemContent equality, and eqWithSyms equality is cmp equality plus equal
// symbols before the dot. ParseItem.eq must follow the same definition.
func TestItemKeyPrefixIdentity(t *testing.T) {
	step := func(sym Symbol, alias, field string, reserved uint16) lexbuild.ProductionStep {
		st := plainStep(sym)
		if alias != "" {
			st.Alias = Alias{Set: true, Value: alias, Named: true}
		}
		if field != "" {
			st.Field, st.HasField = field, true
		}
		st.Reserved = reserved
		return st
	}
	base := func() []lexbuild.ProductionStep {
		return []lexbuild.ProductionStep{
			step(term(0), "a0", "f0", 0),
			step(term(1), "", "f1", 0),
			step(term(2), "", "", 0),
		}
	}
	sg := &lexbuild.SyntaxGrammar{}
	addVariable(sg, "v", prod(base()...)) // 0: base
	addVariable(sg, "v", prod(base()...)) // 1: identical to base
	s := base()
	s[0] = step(term(0), "b0", "f0", 0)
	addVariable(sg, "v", prod(s...)) // 2: alias of step 0 differs
	s = base()
	s[1] = step(term(1), "", "g1", 0)
	addVariable(sg, "v", prod(s...)) // 3: field of step 1 differs
	s = base()
	s[2] = step(term(2), "", "", 5)
	addVariable(sg, "v", prod(s...)) // 4: reserved of step 2 differs
	s = base()
	s[0] = step(term(9), "a0", "f0", 0)
	addVariable(sg, "v", prod(s...)) // 5: symbol of step 0 differs
	s = base()
	s[0].Precedence = precInt(3)
	addVariable(sg, "v", prod(s...)) // 6: precedence of step 0 differs
	s = base()
	s[2] = step(term(8), "", "", 0)
	addVariable(sg, "v", prod(s...))                         // 7: symbol of step 2 differs
	addVariable(sg, "v", prod())                             // 8: empty
	addVariable(sg, "v", prod(step(term(0), "a0", "f0", 0))) // 9: one step

	m := NewItemKeyMap(sg)
	if len(m.startKeys()) != 2 {
		t.Fatalf("start production keys %d, want 2", len(m.startKeys()))
	}

	type pd struct {
		id  uint32
		dot int
	}
	var all []pd
	for id := range sg.Productions {
		for dot := 0; dot <= len(sg.Productions[id].Steps); dot++ {
			all = append(all, pd{uint32(id), dot})
		}
	}
	content := func(x pd) itemContent { return itemContent{production(sg, x.id), x.dot} }
	prefixEqual := func(a, b pd) bool {
		pa := production(sg, a.id).steps[:a.dot]
		pb := production(sg, b.id).steps[:b.dot]
		if len(pa) != len(pb) {
			return false
		}
		for i := range pa {
			if pa[i].Symbol != pb[i].Symbol {
				return false
			}
		}
		return true
	}
	for _, a := range all {
		ka := m.keysFor(a.id)[a.dot]
		for _, b := range all {
			kb := m.keysFor(b.id)[b.dot]
			sign := content(a).cmp(content(b))
			if (sign < 0) != (ka.cmp < kb.cmp) || (sign > 0) != (ka.cmp > kb.cmp) || (sign == 0) != (ka.cmp == kb.cmp) {
				t.Fatalf("cmp rank order differs from content order at %v %v", a, b)
			}
			wantRefined := sign == 0 && prefixEqual(a, b)
			if (ka.eqWithSyms == kb.eqWithSyms) != wantRefined {
				t.Fatalf("eqWithSyms equality at %v %v: got equal=%v, want %v (cmp %d/%d, eqWithSyms %d/%d)",
					a, b, ka.eqWithSyms == kb.eqWithSyms, wantRefined, ka.cmp, kb.cmp, ka.eqWithSyms, kb.eqWithSyms)
			}
			for _, inherited := range []bool{false, true} {
				ia := ParseItem{VariableIndex: 3, StepIndex: uint32(a.dot), ProdID: a.id, HasPrecedingInheritedFields: inherited, keys: m.keysFor(a.id)}
				ib := ParseItem{VariableIndex: 3, StepIndex: uint32(b.dot), ProdID: b.id, HasPrecedingInheritedFields: inherited, keys: m.keysFor(b.id)}
				wantEq := a.dot == b.dot && sign == 0 && (!inherited || prefixEqual(a, b))
				if got := ia.eq(&ib); got != wantEq {
					t.Fatalf("ParseItem.eq (inherited=%v) at %v %v: got %v, want %v", inherited, a, b, got, wantEq)
				}
			}
		}
	}

	// Prefix interning does one extension per production step (plus the one
	// step of the augmented start production), whatever the production width.
	for _, n := range []int{0, 1, 2, 5, 16, 64} {
		steps := make([]lexbuild.ProductionStep, n)
		for i := range steps {
			steps[i] = plainStep(term(0))
		}
		sg1 := &lexbuild.SyntaxGrammar{}
		addVariable(sg1, "v", prod(steps...))
		mm := NewItemKeyMap(sg1)
		if mm.prefixExtensions != n+1 {
			t.Fatalf("width %d: prefix extensions = %d, want %d (linear)", n, mm.prefixExtensions, n+1)
		}
	}
}

// TestItemKeyMapRefinedClasses extends TestItemKeyMapRanks on Go: pairs with
// equal cmp and equal preceding symbols share a refined class, and pairs
// whose preceding symbols differ do not.
func TestItemKeyMapRefinedClasses(t *testing.T) {
	g, err := Prepare(readTestdataGrammar(t, "go"))
	if err != nil {
		t.Fatal(err)
	}
	sg := g.Syntax
	m := NewItemKeyMap(sg)
	type groupKey struct {
		cmp    uint32
		prefix string
	}
	byEq := map[uint32]groupKey{}
	byGroup := map[groupKey]uint32{}
	for id := range sg.Productions {
		p := production(sg, uint32(id))
		for dot := 0; dot <= len(p.steps); dot++ {
			k := m.keysFor(uint32(id))[dot]
			var buf []byte
			for _, s := range p.steps[:dot] {
				buf = append(buf, byte(s.Symbol.Kind))
				buf = binary.LittleEndian.AppendUint32(buf, s.Symbol.Index)
			}
			gk := groupKey{k.cmp, string(buf)}
			if prev, ok := byEq[k.eqWithSyms]; ok && prev != gk {
				t.Fatalf("eqWithSyms %d spans cmp %d and a different prefix at production %d dot %d", k.eqWithSyms, k.cmp, id, dot)
			}
			byEq[k.eqWithSyms] = gk
			if prev, ok := byGroup[gk]; ok && prev != k.eqWithSyms {
				t.Fatalf("equal cmp and prefix got refined classes %d and %d at production %d dot %d", prev, k.eqWithSyms, id, dot)
			}
			byGroup[gk] = k.eqWithSyms
		}
	}
}

// TestClosurePrecomputationBudget: a lowered retained-additions or work
// limit refuses the closure precomputation of a chain grammar with a
// *lexbuild.SizeError naming the exceeded budget, before any parse-state
// construction (the builder constructor is the precomputation).
func TestClosurePrecomputationBudget(t *testing.T) {
	run := func(t *testing.T, b *budget, limit int64) {
		t.Helper()
		saved := b.limit
		b.limit = limit
		defer func() { b.limit = saved }()
		sg, lg := closureChainGrammar(31)
		keyMap := NewItemKeyMap(sg)
		var builder *ParseItemSetBuilder
		var berr error
		err := guardSize(func() {
			builder, berr = newParseItemSetBuilder(sg, lg, &InlinedProductionMap{}, keyMap, ascendingVariables)
		})
		if berr != nil {
			t.Fatalf("builder: %v", berr)
		}
		var se *lexbuild.SizeError
		if !errors.As(err, &se) || se.What != b.what {
			t.Fatalf("got %v, want a size error on %q", err, b.what)
		}
		if builder != nil {
			t.Fatal("builder was constructed despite the exceeded precomputation budget")
		}
	}
	t.Run("retained additions", func(t *testing.T) { run(t, bClosureAdditions, 100) })
	t.Run("work", func(t *testing.T) { run(t, bClosurePrecomputeWork, 10) })
}

// TestClosureMembershipWork: the chain grammar needs one membership probe
// per candidate and retains the triangular number of additions. It also
// checks the exact addition key: duplicates by inlining collapse, while
// EOF, reserved and effective-key differences keep distinct additions.
func TestClosureMembershipWork(t *testing.T) {
	for _, links := range []int{0, 1, 2, 4, 7, 15} {
		sg, lg := closureChainGrammar(links)
		b := buildClosureBuilder(t, sg, lg, nil, NewItemKeyMap(sg))
		vars := int64(links + 1)
		want := vars * (vars + 1) / 2
		var retained int64
		for _, v := range b.transitiveClosureAdditions {
			retained += int64(len(v))
		}
		if b.membershipProbes != want || b.retainedAdditions != want || retained != want {
			t.Fatalf("links %d: probes=%d retained counter=%d retained=%d, want %d each",
				links, b.membershipProbes, b.retainedAdditions, retained, want)
		}
		if b.precomputeWork < b.membershipProbes {
			t.Fatalf("links %d: precompute work %d < probes %d", links, b.precomputeWork, b.membershipProbes)
		}
	}

	// The exact key, probed directly. Items are equal by the effective key
	// (cmp, or eqWithSyms when inherited fields are present), never by
	// ProdID, and the info fields all take part.
	t.Run("key", func(t *testing.T) {
		b := &ParseItemSetBuilder{}
		seen := map[closureAdditionKey]struct{}{}
		mkItem := func(variable, step, cmp, eq uint32, inherited bool, prodID uint32) ParseItem {
			keys := make([]dotKeys, step+1)
			keys[step] = dotKeys{cmp: cmp, eqWithSyms: eq}
			return ParseItem{VariableIndex: variable, StepIndex: step, ProdID: prodID, HasPrecedingInheritedFields: inherited, keys: keys}
		}
		normal := additionInfo{lookaheads: 1, reservedLookaheads: 2}
		eofInfo := additionInfo{lookaheads: 2}
		reserved := normal
		reserved.reservedLookaheads = 3
		word := normal
		word.containsWord = true
		propagating := normal
		propagating.propagatesLookaheads = true

		var additions []transitiveClosureAddition
		push := func(item ParseItem, info additionInfo) {
			additions = b.findOrPushAddition(additions, seen, transitiveClosureAddition{item, info})
		}
		push(mkItem(0, 0, 5, 7, false, 10), normal)      // retained
		push(mkItem(0, 0, 5, 99, false, 11), normal)     // same cmp, other ProdID/eqWithSyms: duplicate
		push(mkItem(0, 0, 5, 7, false, 12), eofInfo)     // EOF info differs: retained
		push(mkItem(0, 0, 5, 7, false, 13), reserved)    // reserved lookaheads differ: retained
		push(mkItem(0, 0, 5, 7, false, 14), word)        // containsWord differs: retained
		push(mkItem(0, 0, 5, 7, false, 15), propagating) // propagates differs: retained
		push(mkItem(0, 0, 5, 7, true, 16), normal)       // inherited flag differs: retained
		push(mkItem(0, 0, 9, 7, true, 17), normal)       // same eqWithSyms: duplicate
		push(mkItem(1, 0, 5, 7, false, 18), normal)      // variable differs: retained
		push(mkItem(0, 1, 5, 7, false, 19), normal)      // step differs: retained

		if b.membershipProbes != 10 {
			t.Fatalf("probes = %d, want 10 (one per candidate)", b.membershipProbes)
		}
		if len(additions) != 8 || b.retainedAdditions != 8 {
			t.Fatalf("retained = %d (counter %d), want 8", len(additions), b.retainedAdditions)
		}
		if additions[0].item.ProdID != 10 {
			t.Fatalf("first-insertion order lost: first retained ProdID = %d, want 10", additions[0].item.ProdID)
		}
		// The key agrees with transitiveClosureAddition.eq on the retained
		// additions: a candidate equal to the first (different ProdID) is
		// rejected, and the EOF-info addition is not equal to it.
		dup := transitiveClosureAddition{mkItem(0, 0, 5, 42, false, 99), normal}
		if !additions[0].eq(&dup) {
			t.Fatal("key and eq disagree on an equal candidate")
		}
		if additions[0].eq(&additions[1]) {
			t.Fatal("key and eq disagree on the EOF-info addition")
		}
	})

	// Duplicates created by inlining two identical productions collapse to
	// one retained addition, at one probe per inline alternative.
	t.Run("inlined duplicates", func(t *testing.T) {
		sg := &lexbuild.SyntaxGrammar{}
		addVariable(sg, "v0", prod(plainStep(nonTerm(1))))
		addVariable(sg, "v1", prod(plainStep(term(1))), prod(plainStep(term(1))))
		sg.VariablesToInline = []Symbol{nonTerm(1)}
		lg := &lexbuild.LexicalGrammar{Variables: []lexbuild.LexicalVariable{
			{Ident: "x", Kind: lexbuild.VarNamed},
			{Ident: "y", Kind: lexbuild.VarNamed},
		}}
		inlines, err := processInlines(sg, lg)
		if err != nil {
			t.Fatal(err)
		}
		b := buildClosureBuilder(t, sg, lg, &inlines, NewItemKeyMap(sg))
		if b.membershipProbes != 2 || b.retainedAdditions != 1 || len(b.transitiveClosureAdditions[0]) != 1 {
			t.Fatalf("probes=%d retained=%d additions=%d, want 2/1/1",
				b.membershipProbes, b.retainedAdditions, len(b.transitiveClosureAdditions[0]))
		}
	})

	// An EOF-gated inline alternative carries different info (and a
	// different item), so both alternatives are retained.
	t.Run("inlined eof", func(t *testing.T) {
		sg := &lexbuild.SyntaxGrammar{}
		addVariable(sg, "v0", prod(plainStep(nonTerm(1))))
		addVariable(sg, "v1", prod(plainStep(term(1))), prodSpec{steps: []lexbuild.ProductionStep{plainStep(term(1))}, eof: true})
		sg.VariablesToInline = []Symbol{nonTerm(1)}
		lg := &lexbuild.LexicalGrammar{Variables: []lexbuild.LexicalVariable{
			{Ident: "x", Kind: lexbuild.VarNamed},
			{Ident: "y", Kind: lexbuild.VarNamed},
		}}
		inlines, err := processInlines(sg, lg)
		if err != nil {
			t.Fatal(err)
		}
		b := buildClosureBuilder(t, sg, lg, &inlines, NewItemKeyMap(sg))
		adds := b.transitiveClosureAdditions[0]
		if b.membershipProbes != 2 || len(adds) != 2 {
			t.Fatalf("probes=%d additions=%d, want 2/2", b.membershipProbes, len(adds))
		}
		if adds[0].info == adds[1].info {
			t.Fatalf("EOF and normal additions share info %+v", adds[0].info)
		}
	})
}

// TestItemKeyMapWideProductionAllocationLinear: building the key map of one
// wide production must do linear allocation work. The refinement by prefix
// copies used to allocate one complete prefix per dot (about 5*n*n/2 bytes
// for n identical steps); the measured TotalAlloc growth must stay under a
// linear bound that a per-dot copy cannot meet.
func TestItemKeyMapWideProductionAllocationLinear(t *testing.T) {
	const n = 4000
	steps := make([]lexbuild.ProductionStep, n)
	for i := range steps {
		steps[i] = plainStep(term(0))
	}
	sg := &lexbuild.SyntaxGrammar{}
	addVariable(sg, "v", prod(steps...))
	// Warm up lazy runtime and map internals before measuring.
	_ = NewItemKeyMap(sg)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	m := NewItemKeyMap(sg)
	runtime.ReadMemStats(&after)
	if m.prefixExtensions != n+1 {
		t.Fatalf("prefix extensions = %d, want %d", m.prefixExtensions, n+1)
	}
	got := after.TotalAlloc - before.TotalAlloc
	bound := uint64(256*n + (1 << 20))
	if got > bound {
		t.Fatalf("wide production allocation = %d bytes, want <= %d (linear bound)", got, bound)
	}
}

// TestClosureMembershipComparisonsLinear: the closure precomputation must
// do O(1) comparison work per membership probe. It counts the calls to the
// comparison primitives (transitiveClosureAddition.eq and
// closureAdditionKeyOf) that any membership scan has to use, so a reinstated
// linear scan over the additions of a root with K >= 1,000 distinct
// additions (about K*K/2 eq calls) fails, while the map lookup (one key
// computation per probe) passes.
func TestClosureMembershipComparisonsLinear(t *testing.T) {
	const k = 1000
	sg := &lexbuild.SyntaxGrammar{}
	root := make([]prodSpec, 0, k)
	for i := 1; i <= k; i++ {
		root = append(root, prod(plainStep(nonTerm(i)), plainStep(term(0))))
	}
	addVariable(sg, "r0", root...)
	for i := 1; i <= k; i++ {
		addVariable(sg, "r", prod(plainStep(term(0))))
	}
	lg := &lexbuild.LexicalGrammar{Variables: []lexbuild.LexicalVariable{
		{Ident: "x", Kind: lexbuild.VarNamed},
	}}
	keyMap := NewItemKeyMap(sg)
	before := closureComparisonCalls.Load()
	b := buildClosureBuilder(t, sg, lg, nil, keyMap)
	calls := closureComparisonCalls.Load() - before
	if got := len(b.transitiveClosureAdditions[0]); got < k {
		t.Fatalf("root additions = %d, want at least %d distinct additions", got, k)
	}
	if calls > b.membershipProbes+16 {
		t.Fatalf("comparison calls = %d, want <= probes+16 = %d", calls, b.membershipProbes+16)
	}
}
