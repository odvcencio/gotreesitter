package grammargen

import "testing"

// flattenDynPrecByFirstSymbol flattens rule as the body of a rule named
// "list" and returns each production's dynamic precedence, keyed by the name
// of the symbol that follows the opening "(".
func flattenDynPrecByFirstSymbol(t *testing.T, rule *Rule) map[string]int {
	t.Helper()
	st := newSymbolTable()
	lhs := st.addSymbol("list", SymbolInfo{Name: "list", Kind: SymbolNonterminal})
	names := map[int]string{}
	for _, name := range []string{"a", "b"} {
		names[st.addSymbol(name, SymbolInfo{Name: name, Kind: SymbolNonterminal})] = name
	}
	for _, name := range []string{"(", ")"} {
		names[st.addSymbol(name, SymbolInfo{Name: name, Kind: SymbolTerminal})] = name
	}
	prodID := 0
	got := map[string]int{}
	for _, prod := range flattenRule2(rule, lhs, st, &prodID) {
		if len(prod.RHS) < 2 {
			t.Fatalf("production %+v has fewer than two symbols", prod)
		}
		key := names[prod.RHS[1]]
		if _, dup := got[key]; dup {
			t.Fatalf("two productions have %q after the opening parenthesis", key)
		}
		got[key] = prod.DynPrec
	}
	return got
}

// A prec.dynamic inside one arm of a choice belongs to the productions of
// that arm only, as in tree-sitter's flatten step. The whole-rule scan used
// to give it to the sibling arm, so both readings of an ambiguous input tied.
func TestFlattenRuleDynamicPrecedenceStaysOnItsChoiceArm(t *testing.T) {
	got := flattenDynPrecByFirstSymbol(t, Seq(
		Str("("),
		Choice(PrecDynamic(2, Sym("a")), Sym("b")),
		Str(")"),
	))
	if len(got) != 2 || got["a"] != 2 || got["b"] != 0 {
		t.Fatalf("dynamic precedence by arm = %v, want a=2 b=0", got)
	}
}

func TestFlattenRuleWholeRuleDynamicPrecedenceCoversEveryArm(t *testing.T) {
	got := flattenDynPrecByFirstSymbol(t, PrecDynamic(3, Seq(
		Str("("),
		Choice(Sym("a"), Sym("b")),
		Str(")"),
	)))
	if len(got) != 2 || got["a"] != 3 || got["b"] != 3 {
		t.Fatalf("dynamic precedence by arm = %v, want a=3 b=3", got)
	}
}

// The arm that expands to nothing is still inside the wrapper.
func TestFlattenRuleDynamicPrecedenceCoversItsBlankArm(t *testing.T) {
	got := flattenDynPrecByFirstSymbol(t, Seq(
		Str("("),
		PrecDynamic(1, Choice(Sym("a"), Blank())),
		Str(")"),
	))
	if len(got) != 2 || got["a"] != 1 || got[")"] != 1 {
		t.Fatalf("dynamic precedence by arm = %v, want a=1 and the blank arm )=1", got)
	}
}

// A negative dynamic precedence stays on its arm as well.
func TestFlattenRuleNegativeDynamicPrecedenceStaysOnItsChoiceArm(t *testing.T) {
	got := flattenDynPrecByFirstSymbol(t, Seq(
		Str("("),
		Choice(PrecDynamic(-2, Sym("a")), Sym("b")),
		Str(")"),
	))
	if len(got) != 2 || got["a"] != -2 || got["b"] != 0 {
		t.Fatalf("dynamic precedence by arm = %v, want a=-2 b=0", got)
	}
}

// flattenByRHSLen flattens rule as the body of "list" and returns each
// production keyed by the length of its right-hand side.
func flattenByRHSLen(t *testing.T, rule *Rule) map[int]Production {
	t.Helper()
	st := newSymbolTable()
	lhs := st.addSymbol("list", SymbolInfo{Name: "list", Kind: SymbolNonterminal})
	for _, name := range []string{"a", "b"} {
		st.addSymbol(name, SymbolInfo{Name: name, Kind: SymbolNonterminal})
	}
	prodID := 0
	got := map[int]Production{}
	for _, prod := range flattenRule2(rule, lhs, st, &prodID) {
		if _, dup := got[len(prod.RHS)]; dup {
			t.Fatalf("two productions have %d symbols", len(prod.RHS))
		}
		got[len(prod.RHS)] = prod
	}
	return got
}

// A wrapper on one arm does not reach the empty sibling arm.
func TestFlattenRuleDynamicPrecedenceDoesNotReachEmptySiblingArm(t *testing.T) {
	got := flattenByRHSLen(t, Seq(Sym("a"), Choice(PrecDynamic(2, Sym("b")), Blank())))
	short, okShort := got[1]
	long, okLong := got[2]
	if !okShort || !okLong || short.DynPrec != 0 || long.DynPrec != 2 {
		t.Fatalf("DynPrec: [a]=%d (present %t), [a b]=%d (present %t), want 0 and 2", short.DynPrec, okShort, long.DynPrec, okLong)
	}
}

// The empty arm's wrapper does not replace a wrapper of larger magnitude on
// the same path: tree-sitter keeps the larger one (flatten_grammar.rs: fn apply).
func TestFlattenRuleBlankArmKeepsLargerDynamicPrecedence(t *testing.T) {
	got := flattenByRHSLen(t, Seq(PrecDynamic(3, Sym("a")), PrecDynamic(1, Choice(Sym("b"), Blank()))))
	if p, ok := got[1]; !ok || p.DynPrec != 3 {
		t.Fatalf("production [a]: DynPrec = %d (present %t), want 3", p.DynPrec, ok)
	}
}

// Reading the empty arm's dynamic precedence must not switch off the
// blank-arm reset of an outer zero-precedence wrapper.
func TestFlattenRuleBlankArmDynamicPrecedenceKeepsZeroWrapperReset(t *testing.T) {
	got := flattenByRHSLen(t, PrecLeft(0, Seq(Sym("a"), PrecDynamic(1, Choice(Sym("b"), Blank())))))
	p, ok := got[1]
	if !ok {
		t.Fatalf("no production [a]: %v", got)
	}
	if p.DynPrec != 1 || p.HasExplicitPrec || p.Assoc != AssocNone {
		t.Fatalf("production [a]: DynPrec=%d HasExplicitPrec=%t Assoc=%v, want 1 false none", p.DynPrec, p.HasExplicitPrec, p.Assoc)
	}
}
