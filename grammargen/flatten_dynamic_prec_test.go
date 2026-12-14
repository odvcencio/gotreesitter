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
