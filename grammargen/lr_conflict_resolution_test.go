package grammargen

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestResolveConflictsHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "item", Kind: SymbolNonterminal},
		},
		Productions: []Production{{LHS: 1}},
	}
	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				0: {
					{kind: lrShift, state: 1},
					{kind: lrReduce, prodIdx: 0},
				},
			},
		},
		StateCount: 1,
	}

	stats, err := resolveConflicts(ctx, tables, ng)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("resolveConflicts error = %v, want context.Canceled", err)
	}
	if stats.ConflictsResolved != 0 {
		t.Fatalf("conflicts resolved after cancellation = %d, want 0", stats.ConflictsResolved)
	}
}

func TestResolveShiftReduceUsesAdvancedItemPrecedence(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "{", Kind: SymbolTerminal},
			{Name: "lambda_literal", Kind: SymbolNonterminal},
			{Name: "call_expression", Kind: SymbolNonterminal},
			{Name: "_if_let_binding", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3},
		},
	}
	shift := lrAction{
		kind:    lrShift,
		state:   10,
		prec:    0,
		hasPrec: true,
		lhsSym:  1,
	}
	shift.addConflictContributor(2, -2, true, AssocNone)
	reduce := lrAction{kind: lrReduce, prodIdx: 0}

	got, err := resolveActionConflict(0, []lrAction{shift, reduce}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce {
		t.Fatalf("resolved actions = %+v, want the higher-precedence reduce", got)
	}
}

func TestResolveShiftReducePreservesEqualAdvancedSelfConflict(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "{", Kind: SymbolTerminal},
			{Name: "lambda_literal", Kind: SymbolNonterminal},
			{Name: "call_suffix", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, Prec: -2, HasExplicitPrec: true},
		},
		Conflicts: [][]int{{2}},
	}
	shift := lrAction{
		kind:    lrShift,
		state:   10,
		prec:    0,
		hasPrec: true,
		lhsSym:  1,
		lhsSyms: []int{2},
	}
	shift.addConflictContributor(2, -2, true, AssocNone)
	reduce := lrAction{kind: lrReduce, prodIdx: 0}

	got, err := resolveActionConflict(0, []lrAction{shift, reduce}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want both declared interpretations", got)
	}
}

func TestResolveShiftReduceDoesNotUseClosureItemPrecedence(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "{", Kind: SymbolTerminal},
			{Name: "lambda_literal", Kind: SymbolNonterminal},
			{Name: "_if_let_binding", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2},
		},
	}
	shift := lrAction{
		kind:    lrShift,
		state:   10,
		prec:    0,
		hasPrec: true,
		lhsSym:  1,
	}
	reduce := lrAction{kind: lrReduce, prodIdx: 0}

	got, err := resolveActionConflict(0, []lrAction{shift, reduce}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want the default shift", got)
	}
}

func TestRRPickBestUsesSymbolVsNamedPrecedenceOrder(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "declaration", Kind: SymbolNonterminal},
			{Name: "expression", Kind: SymbolNonterminal},
			{Name: "internal_module", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 0, RHS: []int{2}, Prec: 13, HasExplicitPrec: true},
			{LHS: 1, RHS: []int{2}},
		},
		PrecedenceOrder: &precOrderTable{
			symbolPositions:    map[string]int{"expression": 2},
			symbolLevels:       map[string]int{"expression": 0},
			namedPrecPositions: map[int]int{13: 1},
		},
	}

	got := rrPickBest([]lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
	}, ng)
	if len(got) != 1 || got[0].prodIdx != 1 {
		t.Fatalf("rrPickBest picked %+v, want expression reduce prodIdx=1", got)
	}
}

func TestResolveReduceReduceKeepsTypeValueSingleTokenAmbiguity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: ">", Kind: SymbolTerminal},
			{Name: "string", Kind: SymbolNamedToken},
			{Name: "property_identifier", Kind: SymbolNonterminal},
			{Name: "predefined_type", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want both reduces kept", got)
	}
}

func TestResolveReduceReduceKeepsDeclaredEqualRankVisibleFamilies(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "low_wrapper", Kind: SymbolNonterminal},
			{Name: "visible_path", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "visible_access", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}, Prec: 1},
			{LHS: 3, RHS: []int{1}, Prec: 5},
			{LHS: 4, RHS: []int{1}, Prec: 5},
		},
		Conflicts: [][]int{{3, 4}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 1 || got[1].prodIdx != 2 {
		t.Fatalf("resolved actions = %+v, want declared equal-rank visible reduces", got)
	}
}

func TestResolveReduceReduceKeepsDeclaredSameChildVisibleSubset(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "unrelated_visible", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "declared_value", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "declared_type", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{1}},
		},
		Conflicts: [][]int{{3, 4}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 1 || got[1].prodIdx != 2 {
		t.Fatalf("resolved actions = %+v, want declared same-child visible subset", got)
	}
}

func TestResolveReduceReduceKeepsDeclaredUnaryChainVisibleSubset(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "neutral_wrapper", Kind: SymbolNonterminal},
			{Name: "unrelated_visible", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "declared_value", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "declared_type", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{1}},
			{LHS: 5, RHS: []int{2}},
		},
		Conflicts: [][]int{{4, 5}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
		{kind: lrReduce, prodIdx: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 2 || got[1].prodIdx != 3 {
		t.Fatalf("resolved actions = %+v, want declared unary-chain visible subset", got)
	}
}

func TestResolveReduceReduceKeepsSameLeafVisibleFamilies(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "hidden_wrapper", Kind: SymbolNonterminal},
			{Name: "visible_left", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "visible_right", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 4, RHS: []int{2}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 1 || got[1].prodIdx != 2 {
		t.Fatalf("resolved actions = %+v, want same-leaf visible families", got)
	}
}

func TestResolveShiftReducePrefersVisibleSiblingAlternativeContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "(", Kind: SymbolTerminal},
			{Name: "atom", Kind: SymbolNonterminal},
			{Name: "argument_suffix", Kind: SymbolNonterminal},
			{Name: "wrapper_type", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "applied_type", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "token_wrapper", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{0}},
			{LHS: 3, RHS: []int{1}, Prec: 2, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 3, RHS: []int{4}},
			{LHS: 4, RHS: []int{5, 2}},
			{LHS: 5, RHS: []int{1}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 4},
		{kind: lrShift, state: 1, lhsSym: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want longer visible sibling continuation shift", got)
	}
}

func TestResolveShiftReduceDoesNotPreferNonParenthesizedSiblingContinuation(t *testing.T) {
	for _, lookaheadName := range []string{":", "["} {
		t.Run(lookaheadName, func(t *testing.T) {
			ng := &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: lookaheadName, Kind: SymbolTerminal},
					{Name: "atom", Kind: SymbolNonterminal},
					{Name: "separator_suffix", Kind: SymbolNonterminal},
					{Name: "wrapper_type", Kind: SymbolNonterminal, Visible: true, Named: true},
					{Name: "continued_type", Kind: SymbolNonterminal, Visible: true, Named: true},
					{Name: "token_wrapper", Kind: SymbolNonterminal},
				},
				Productions: []Production{
					{LHS: 2, RHS: []int{0}},
					{LHS: 3, RHS: []int{1}, Prec: 2, HasExplicitPrec: true, Assoc: AssocLeft},
					{LHS: 3, RHS: []int{4}},
					{LHS: 4, RHS: []int{5, 2}},
					{LHS: 5, RHS: []int{1}},
				},
			}

			got, err := resolveActionConflict(0, []lrAction{
				{kind: lrReduce, prodIdx: 1},
				{kind: lrReduce, prodIdx: 4},
				{kind: lrShift, state: 1, lhsSym: 2},
			}, ng)
			if err != nil {
				t.Fatalf("resolveActionConflict: %v", err)
			}
			if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 1 {
				t.Fatalf("resolved actions = %+v, want precedence reduce for non-parenthesized continuation", got)
			}
		})
	}
}

func TestResolveReduceReduceKeepsBashStatementBoundaryReduces(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "|", Kind: SymbolTerminal},
			{Name: ">", Kind: SymbolTerminal},
			{Name: "_statement_not_subshell", Kind: SymbolNonterminal},
			{Name: "_statement_not_pipeline", Kind: SymbolNonterminal},
			{Name: "command", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{5}},
			{LHS: 4, RHS: []int{5}},
		},
	}
	reduces := []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
	}

	for _, lookahead := range []int{0, 2} {
		got, err := resolveActionConflict(lookahead, reduces, ng)
		if err != nil {
			t.Fatalf("resolveActionConflict(%d): %v", lookahead, err)
		}
		if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 1 {
			t.Fatalf("resolveActionConflict(%d) = %+v, want both Bash statement reductions", lookahead, got)
		}
	}
}

func TestResolveShiftReduceKeepsRepeatHelperConflictAmbiguity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "-", Kind: SymbolTerminal},
			{Name: "class_character", Kind: SymbolNamedToken},
			{Name: "class_range", Kind: SymbolNonterminal},
			{Name: "character_class_repeat3", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "character_class", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{3}},
		},
		Conflicts: [][]int{{2, 4}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrShift, state: 10, lhsSym: 2, hasPrec: true, assoc: AssocRight},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want repeat reduce and class_range shift kept", got)
	}
}

func TestResolveReduceReduceKeepsGeneratedRepeatContinuationsAtBlockTerminator(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "block_end", Kind: SymbolTerminal},
			{Name: "item", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "end_item", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "header_items_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "body_items_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "header_prefix", Kind: SymbolNonterminal},
			{Name: "body", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{3}},
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{2, 2}},
			{LHS: 4, RHS: []int{4, 2}},
			{LHS: 5, RHS: []int{2, 2}},
			{LHS: 5, RHS: []int{5, 2}},
			{LHS: 6, RHS: []int{4, 3}, Prec: 1, HasExplicitPrec: true},
			{LHS: 7, RHS: []int{5}},
		},
	}

	got, err := resolveActionConflict(1, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 2},
		{kind: lrReduce, prodIdx: 4},
		{kind: lrReduce, prodIdx: 6},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].prodIdx != 4 {
		t.Fatalf("resolved actions = %+v, want suffix-free generated repeat base reduction", got)
	}

	got, err = resolveActionConflict(1, []lrAction{
		{kind: lrReduce, prodIdx: 2},
		{kind: lrReduce, prodIdx: 4},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict pure repeats: %v", err)
	}
	if len(got) != 1 || got[0].prodIdx != 4 {
		t.Fatalf("pure repeat actions = %+v, want suffix-free generated repeat base reduction", got)
	}

	got, err = resolveActionConflict(1, []lrAction{
		{kind: lrReduce, prodIdx: 3},
		{kind: lrReduce, prodIdx: 5},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict recursive repeats: %v", err)
	}
	if len(got) != 1 || got[0].prodIdx != 5 {
		t.Fatalf("recursive repeat actions = %+v, want suffix-free generated repeat continuation reduction", got)
	}
}

func TestResolveReduceReduceDoesNotPreferSingleGeneratedRepeatOverUnrelatedReduce(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "block_end", Kind: SymbolTerminal},
			{Name: "item", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "end_item", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "items_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "unrelated", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{3}},
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{4, 3}},
			{LHS: 5, RHS: []int{1}, Prec: 1, HasExplicitPrec: true},
		},
	}

	got, err := resolveActionConflict(1, []lrAction{
		{kind: lrReduce, prodIdx: 2},
		{kind: lrReduce, prodIdx: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].prodIdx != 3 {
		t.Fatalf("resolved actions = %+v, want ordinary precedence resolution", got)
	}
}

func TestResolveReduceReducePrefersBashPipelineContinuationReduce(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "|", Kind: SymbolTerminal},
			{Name: "_statement_not_subshell", Kind: SymbolNonterminal},
			{Name: "_statement_not_pipeline", Kind: SymbolNonterminal},
			{Name: "command", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{4}},
			{LHS: 3, RHS: []int{4}},
		},
	}

	got, err := resolveActionConflict(1, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want _statement_not_pipeline reduce", got)
	}
}

func TestResolveReduceReduceDropsHiddenUnaryWrapperWhenChildReduceCompetes(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token", Kind: SymbolTerminal},
			{Name: "part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{4}},
			{LHS: 4, RHS: []int{2}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want child and enclosing reduces only", got)
	}
}

func TestResolveReduceReduceSuppressesHiddenUnaryPassthroughWithoutDeclaredPair(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{3}},
			{LHS: 3, RHS: []int{1}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want enclosing selector reduce only", got)
	}
}

func TestResolveReduceReduceKeepsDeclaredHiddenUnaryPassthroughPair(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{3}},
			{LHS: 3, RHS: []int{1}},
		},
		Conflicts: [][]int{{2, 3}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want actual declared wrapper/enclosing pair preserved", got)
	}
}

func TestResolveReduceReduceSuppressesHiddenUnaryPassthroughDespiteDeclaredParentConflict(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "leaf", Kind: SymbolNonterminal},
			{Name: "_assignable_selector_part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_assignable_selector", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{4}},
			{LHS: 3, RHS: []int{4}},
			{LHS: 4, RHS: []int{1}},
		},
		Conflicts: [][]int{{2, 3}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want selector reduce only", got)
	}
}

func TestResolveReduceReduceDropsHiddenUnaryWrapperBetweenTwoEnclosingReduces(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token", Kind: SymbolTerminal},
			{Name: "part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
			{Name: "wrapped_leaf", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{4}},
			{LHS: 3, RHS: []int{4}},
			{LHS: 4, RHS: []int{5}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want enclosing reduces only", got)
	}
}

func TestResolveReduceReduceFiltersHiddenUnaryWrapperBeforeDeclaredConflict(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token", Kind: SymbolTerminal},
			{Name: "part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
			{Name: "wrapped_leaf", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{4}},
			{LHS: 3, RHS: []int{4}},
			{LHS: 4, RHS: []int{5}},
		},
		Conflicts: [][]int{{2, 3}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want declared parent conflict after dropping passthrough wrapper", got)
	}
}

func TestResolveReduceReduceKeepsDeclaredHiddenUnaryWrapperPair(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token", Kind: SymbolTerminal},
			{Name: "_part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
			{Name: "wrapped_leaf", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{5}},
			{LHS: 3, RHS: []int{5}},
			{LHS: 4, RHS: []int{5}},
		},
		Conflicts: [][]int{{2, 3}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want declared hidden part and selector reduces only", got)
	}
}

func TestResolveReduceReduceKeepsDeclaredSameRHSUnarySubset(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token", Kind: SymbolTerminal},
			{Name: "_expr", Kind: SymbolNonterminal},
			{Name: "_name", Kind: SymbolNonterminal},
			{Name: "_concatable", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{1}},
		},
		Conflicts: [][]int{{2, 4}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 2 {
		t.Fatalf("resolved actions = %+v, want declared same-RHS unary subset", got)
	}
}

func TestResolveReduceReduceKeepsPairwiseDeclaredSameRHSUnaryGraph(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token", Kind: SymbolTerminal},
			{Name: "_expr", Kind: SymbolNonterminal},
			{Name: "_name", Kind: SymbolNonterminal},
			{Name: "_concatable", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{1}},
		},
		Conflicts: [][]int{{2, 3}, {3, 4}},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("resolved actions = %+v, want pairwise-declared same-RHS unary graph kept", got)
	}
}

func TestResolveReduceReducePrecedenceUsesFilteredWrapperConflict(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token", Kind: SymbolTerminal},
			{Name: "part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
			{Name: "wrapped_leaf", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{4}, Prec: -1},
			{LHS: 3, RHS: []int{4}, Prec: -1},
			{LHS: 4, RHS: []int{5}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 0 || got[1].prodIdx != 1 {
		t.Fatalf("resolved actions = %+v, want filtered parent conflict without resurrecting wrapper", got)
	}
}

func TestResolveReduceReduceOrdersFilteredWrapperConflictByChildCount(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "token_a", Kind: SymbolTerminal},
			{Name: "token_b", Kind: SymbolTerminal},
			{Name: "part", Kind: SymbolNonterminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "_wrapper", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}},
			{LHS: 4, RHS: []int{5}},
			{LHS: 5, RHS: []int{3}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 2},
		{kind: lrReduce, prodIdx: 1},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 || got[0].prodIdx != 1 || got[1].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want enclosing one-child reduce before two-child child reduce", got)
	}
}

func TestResolveShiftReduceCanPreserveKeywordIdentifierCallAmbiguity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "(", Kind: SymbolTerminal, Visible: true},
			{Name: "data", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "call_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{2}},
		},
		KeywordSymbols:                     []int{2},
		WordSymbolID:                       3,
		PreserveKeywordIdentifierConflicts: true,
	}

	got, err := resolveActionConflict(1, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 4, prec: 100},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want keyword identifier ambiguity kept", got)
	}
}

func TestResolveShiftReducePreservesDerivedKeywordAliasCallAmbiguity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "(", Kind: SymbolTerminal, Visible: true},
			{Name: "soft", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "identifier", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "primary_expression", Kind: SymbolNonterminal},
			{Name: "soft_statement", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{2}, Aliases: []AliasInfo{{ChildIndex: 0, Name: "identifier", Named: true}}},
		},
		KeywordSymbols:                     []int{2},
		WordSymbolID:                       3,
		PreserveKeywordIdentifierConflicts: true,
		DerivedKeywordIdentifierConflicts:  true,
	}

	got, err := resolveActionConflict(1, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 5, prec: 100},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want derived keyword alias ambiguity kept", got)
	}
}

func TestResolveShiftReducePrefersElixirExpressionOperatorIdentifierReduce(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "**", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "operator_identifier", Kind: SymbolNonterminal},
			{Name: "binary_operator", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 4, RHS: []int{2, 0, 2}},
		},
		PreferExpressionOperatorIdentifierReduces: true,
	}

	for _, tc := range []struct {
		name   string
		sym    string
		shift  lrAction
		reduce lrAction
	}{
		{
			name:   "atom to expression ignores operator identifier precedence",
			sym:    "**",
			shift:  lrAction{kind: lrShift, state: 10, lhsSym: 3, prec: 180, hasPrec: true},
			reduce: lrAction{kind: lrReduce, prodIdx: 0},
		},
		{
			name:   "completed binary operator",
			sym:    "**",
			shift:  lrAction{kind: lrShift, state: 10, lhsSym: 3},
			reduce: lrAction{kind: lrReduce, prodIdx: 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ng.Symbols[0].Name = tc.sym
			got, err := resolveActionConflict(0, []lrAction{
				tc.shift,
				tc.reduce,
			}, ng)
			if err != nil {
				t.Fatalf("resolveActionConflict: %v", err)
			}
			if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != tc.reduce.prodIdx {
				t.Fatalf("resolved actions = %+v, want reduce prodIdx=%d", got, tc.reduce.prodIdx)
			}
		})
	}
}

func TestResolveShiftReduceElixirOperatorIdentifierDoesNotPreferGenericArrowReduce(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "->", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "operator_identifier", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
		},
		PreferExpressionOperatorIdentifierReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 3, prec: 180, hasPrec: true},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want generic operator_identifier shift for ->", got)
	}
}

func TestResolveShiftReduceElixirStabClauseArrowPreservesExpressionAmbiguity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "->", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "operator_identifier", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
		},
		PreferExpressionOperatorIdentifierReduces: true,
		PreferStabClauseLeftArrowReduces:          true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 3, prec: 180, hasPrec: true},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want arrow expression/operator ambiguity preserved", got)
	}
}

func TestResolveShiftReduceElixirOperatorIdentifierHonorsPrecedence(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "*", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "operator_identifier", Kind: SymbolNonterminal},
			{Name: "binary_operator", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 0, 1}, Prec: 10, Assoc: AssocLeft, HasExplicitPrec: true},
		},
		PreferExpressionOperatorIdentifierReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 2, prec: 20, hasPrec: true},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict higher shift precedence: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("higher shift precedence actions = %+v, want operator_identifier shift", got)
	}

	got, err = resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 11, lhsSym: 2, prec: 10, hasPrec: true},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict same precedence: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("same precedence actions = %+v, want left-associative reduce", got)
	}
}

func TestResolveShiftReduceElixirOperatorIdentifierReduceRequiresExpressionShape(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "+", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "operator_identifier", Kind: SymbolNonterminal},
			{Name: "unrelated", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{0}},
		},
		PreferExpressionOperatorIdentifierReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 1},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want operator_identifier shift", got)
	}
}

func TestResolveShiftReducePrefersElixirParenthesizedCallBeforeDoBlock(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "do", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "_call_arguments_with_parentheses_immediate", Kind: SymbolNonterminal},
			{Name: "do_block", Kind: SymbolNonterminal},
			{Name: "_local_call_with_parentheses", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{1, 2}},
		},
		PreferParenthesizedCallDoBlockReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 3},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want parenthesized call reduce", got)
	}
}

func TestResolveShiftReducePrefersElixirRemoteCallBeforeDoBlock(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "do", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "_remote_dot", Kind: SymbolNonterminal},
			{Name: "do_block", Kind: SymbolNonterminal},
			{Name: "_remote_call_without_parentheses", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1}},
		},
		PreferParenthesizedCallDoBlockReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 2},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want remote-call reduce before do_block", got)
	}
}

func TestResolveShiftReducePrefersElixirRemoteCallBeforeBinaryOperator(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "|>", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "alias", Kind: SymbolNonterminal},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "_remote_call_without_parentheses", Kind: SymbolNonterminal},
			{Name: "binary_operator", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}},
		},
		PreferRemoteCallOperatorReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 4},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want remote-call reduce before binary operator", got)
	}
}

func TestResolveShiftReduceElixirRemoteCallReduceRequiresBinaryOperatorShift(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "-", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "alias", Kind: SymbolNonterminal},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "_remote_call_without_parentheses", Kind: SymbolNonterminal},
			{Name: "unary_operator", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}},
		},
		PreferRemoteCallOperatorReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 4},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want ordinary shift without binary-operator continuation", got)
	}
}

func TestResolveShiftReducePrefersElixirStabClauseLeftBeforeArrow(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "->", Kind: SymbolTerminal, Visible: true, Named: false},
			{Name: "_stab_clause_arguments_without_parentheses", Kind: SymbolNonterminal},
			{Name: "_stab_clause_left", Kind: SymbolNonterminal},
			{Name: "stab_clause", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
		},
		PreferStabClauseLeftArrowReduces: true,
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 3},
		{kind: lrReduce, prodIdx: 0},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want stab-clause-left reduce", got)
	}
}

func TestResolveShiftReducePrefersSpecificKeywordContinuation(t *testing.T) {
	tests := []struct {
		name  string
		shift lrAction
	}{
		{
			name:  "direct literal continuation",
			shift: lrAction{kind: lrShift, state: 10, lhsSym: 4},
		},
		{
			name:  "statement contributor continuation",
			shift: lrAction{kind: lrShift, state: 10, lhsSym: 5, lhsSyms: []int{6}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ng := &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: "end", Kind: SymbolTerminal},
					{Name: "(", Kind: SymbolTerminal, Visible: true},
					{Name: "null", Kind: SymbolTerminal, Visible: true, Named: false},
					{Name: "identifier", Kind: SymbolNonterminal},
					{Name: "null_literal", Kind: SymbolNonterminal},
					{Name: "_io_arguments", Kind: SymbolNonterminal},
					{Name: "open_statement", Kind: SymbolNonterminal},
				},
				Productions: []Production{
					{LHS: 3, RHS: []int{2}},
				},
				PreserveKeywordIdentifierConflicts: true,
			}

			got, err := resolveActionConflict(1, []lrAction{
				tc.shift,
				{kind: lrReduce, prodIdx: 0},
			}, ng)
			if err != nil {
				t.Fatalf("resolveActionConflict: %v", err)
			}
			if len(got) != 1 || got[0].kind != lrShift {
				t.Fatalf("resolved actions = %+v, want specific keyword shift", got)
			}
		})
	}
}

func TestResolveShiftReducePrefersRightAssocFinalOperandPostfixContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "(", Kind: SymbolTerminal, Visible: true},
			{Name: "?=", Kind: SymbolTerminal, Visible: true},
			{Name: "_expr", Kind: SymbolNonterminal},
			{Name: "cond_expr", Kind: SymbolNonterminal},
			{Name: "postfix_expr", Kind: SymbolNonterminal},
			{Name: "args", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{2, 1, 2}, Prec: 81, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 4, RHS: []int{2, 5}, Prec: 80, HasExplicitPrec: true},
			{LHS: 5, RHS: []int{0}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 17, lhsSym: 4, prec: 80, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 81, hasPrec: true, assoc: AssocRight},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 17 {
		t.Fatalf("resolved actions = %+v, want postfix continuation shift", got)
	}
}

func TestResolveShiftReduceDoesNotTreatLowerPrecedenceRepeatMarkerAsPostfixContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "*", Kind: SymbolTerminal, Visible: true},
			{Name: "@", Kind: SymbolTerminal, Visible: true},
			{Name: "pattern", Kind: SymbolNonterminal},
			{Name: "capture_pattern", Kind: SymbolNonterminal},
			{Name: "repeat_pattern", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{2, 1, 2}, Prec: 8, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 4, RHS: []int{2, 0}, HasExplicitPrec: true, Assoc: AssocRight},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 17, lhsSym: 4, hasPrec: true, assoc: AssocRight},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 8, hasPrec: true, assoc: AssocRight},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want higher-precedence capture reduce", got)
	}
}

func TestResolveShiftReducePrefersRightAssocSameLHSOptionalPostfixContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "(", Kind: SymbolTerminal, Visible: true},
			{Name: "#", Kind: SymbolTerminal, Visible: true},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "expr", Kind: SymbolNonterminal},
			{Name: "args", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}, Prec: 81, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 3, RHS: []int{1, 2, 4}, Prec: 80, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 4, RHS: []int{0}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 17, lhsSym: 3, prec: 80, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 81, hasPrec: true, assoc: AssocRight},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 17 {
		t.Fatalf("resolved actions = %+v, want same-LHS optional postfix continuation shift", got)
	}
}

func TestResolveShiftReducePrefersRightAssocSameLHSOptionalPostfixContinuationFromUnannotatedPrefix(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "(", Kind: SymbolTerminal, Visible: true},
			{Name: "#", Kind: SymbolTerminal, Visible: true},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "expr", Kind: SymbolNonterminal},
			{Name: "args", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}, Prec: 81},
			{LHS: 3, RHS: []int{1, 2, 4}, Prec: 80, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 4, RHS: []int{0}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 17, lhsSym: 3, prec: 80, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 81, hasPrec: true},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 17 {
		t.Fatalf("resolved actions = %+v, want same-LHS optional postfix continuation shift", got)
	}
}

func TestResolveShiftReduceDoesNotTreatSameLHSInfixTailAsRightAssocPostfixContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "*", Kind: SymbolTerminal, Visible: true},
			{Name: "#", Kind: SymbolTerminal, Visible: true},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "expr", Kind: SymbolNonterminal},
			{Name: "tail", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}, Prec: 81, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 3, RHS: []int{1, 2, 4}, Prec: 80, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 4, RHS: []int{0, 2}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 17, lhsSym: 4, prec: 80, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 81, hasPrec: true, assoc: AssocRight},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want ordinary higher-precedence reduce", got)
	}
}

func TestResolveShiftReduceDoesNotTreatInfixTailAsRightAssocPostfixContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "*", Kind: SymbolTerminal, Visible: true},
			{Name: "^", Kind: SymbolTerminal, Visible: true},
			{Name: "_expr", Kind: SymbolNonterminal},
			{Name: "outer_expr", Kind: SymbolNonterminal},
			{Name: "binary_expr", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{2, 1, 2}, Prec: 81, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 4, RHS: []int{2, 0, 2}, Prec: 80, HasExplicitPrec: true},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 17, lhsSym: 4, prec: 80, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 81, hasPrec: true, assoc: AssocRight},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want ordinary higher-precedence reduce", got)
	}
}

func TestResolveShiftReduceDoesNotTreatFactoredInfixTailAsRightAssocPostfixContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "*", Kind: SymbolTerminal, Visible: true},
			{Name: "^", Kind: SymbolTerminal, Visible: true},
			{Name: "_expr", Kind: SymbolNonterminal},
			{Name: "outer_expr", Kind: SymbolNonterminal},
			{Name: "binary_expr", Kind: SymbolNonterminal},
			{Name: "infix_tail", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{2, 1, 2}, Prec: 81, HasExplicitPrec: true, Assoc: AssocRight},
			{LHS: 4, RHS: []int{2, 5}, Prec: 80, HasExplicitPrec: true},
			{LHS: 5, RHS: []int{0, 2}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 17, lhsSym: 4, prec: 80, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 81, hasPrec: true, assoc: AssocRight},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want ordinary higher-precedence reduce", got)
	}
}

func TestResolveShiftReducePrefersArithmeticCloseDelimiter(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "))", Kind: SymbolTerminal},
			{Name: "_arithmetic_expression", Kind: SymbolNonterminal},
			{Name: "postfix_expression", Kind: SymbolNonterminal},
			{Name: "arithmetic_expansion", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 1, RHS: []int{2}, Prec: 1},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 12, prec: 1, lhsSym: 3},
		{kind: lrReduce, prodIdx: 0, lhsSym: 1},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want close-delimiter shift", got)
	}
}

func TestResolveShiftReduceFiltersLowerPrecedenceBeforeLeftAssociativity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "operator", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "lower_wrapper", Kind: SymbolNonterminal},
			{Name: "choice", Kind: SymbolNonterminal},
			{Name: "infix", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}, Prec: 6, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 4, RHS: []int{1, 0, 1}, Prec: 6, HasExplicitPrec: true, Assoc: AssocLeft},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
		{kind: lrReduce, prodIdx: 1, lhsSym: 3},
		{kind: lrReduce, prodIdx: 2, lhsSym: 4},
		{kind: lrShift, state: 9, lhsSym: 4, prec: 6, hasPrec: true, assoc: AssocLeft},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 2 {
		t.Fatalf("resolved actions = %+v, want completed left-associative infix reduce", got)
	}
}

func TestResolveShiftReducePreservesActionOrderAfterReductionFiltering(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "operator", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "lower_wrapper", Kind: SymbolNonterminal},
			{Name: "short_choice", Kind: SymbolNonterminal},
			{Name: "long_choice", Kind: SymbolNonterminal},
			{Name: "continuation", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 3, RHS: []int{1}, Prec: 6, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 4, RHS: []int{1, 0, 1}, Prec: 6, HasExplicitPrec: true, Assoc: AssocLeft},
		},
		Conflicts: [][]int{{3, 4, 5}},
	}
	shift := lrAction{kind: lrShift, state: 9, lhsSym: 5, prec: 6, hasPrec: true, assoc: AssocLeft}
	shortReduce := lrAction{kind: lrReduce, prodIdx: 1, lhsSym: 3, prec: 6, hasPrec: true, assoc: AssocLeft}
	longReduce := lrAction{kind: lrReduce, prodIdx: 2, lhsSym: 4, prec: 6, hasPrec: true, assoc: AssocLeft}

	got, err := resolveActionConflict(0, []lrAction{
		shift,
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
		shortReduce,
		longReduce,
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	want := []lrAction{shift, shortReduce, longReduce}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolved actions = %+v, want shift-first order %+v", got, want)
	}
}

func TestHighestStaticReducePrecedenceTieRequiresTwoSurvivors(t *testing.T) {
	ng := &NormalizedGrammar{
		Productions: []Production{
			{Prec: 0},
			{Prec: 7, HasExplicitPrec: true, Assoc: AssocLeft},
		},
	}
	reduces := []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
	}

	got, ok := highestStaticReducePrecedenceTie(reduces, ng, getConflictResolutionCache(ng))
	if ok {
		t.Fatalf("highestStaticReducePrecedenceTie returned ok for one survivor: %+v", got)
	}
	if len(got) != len(reduces) {
		t.Fatalf("reduces = %+v, want the original ambiguity", got)
	}
}

func TestHighestStaticReducePrecedenceTieKeepsSymbolWinner(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "lookahead", Kind: SymbolTerminal},
			{Name: "named_a", Kind: SymbolNonterminal},
			{Name: "named_b", Kind: SymbolNonterminal},
			{Name: "symbol_winner", Kind: SymbolNonterminal},
			{Name: "shift", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 1, RHS: []int{0}, Prec: 13, HasExplicitPrec: true},
			{LHS: 2, RHS: []int{0}, Prec: 13, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{0}},
		},
		PrecedenceOrder: &precOrderTable{
			symbolPositions:    map[string]int{"symbol_winner": 2},
			symbolLevels:       map[string]int{"symbol_winner": 0},
			namedPrecPositions: map[int]int{13: 1},
		},
	}
	reduces := []lrAction{
		{kind: lrReduce, prodIdx: 0, lhsSym: 1},
		{kind: lrReduce, prodIdx: 1, lhsSym: 2},
		{kind: lrReduce, prodIdx: 2, lhsSym: 3},
	}

	filtered, ok := highestStaticReducePrecedenceTie(reduces, ng, getConflictResolutionCache(ng))
	if !ok || len(filtered) != 1 || filtered[0].prodIdx != 2 {
		t.Fatalf("static precedence filter = %+v, %t, want symbol winner", filtered, ok)
	}
	actions := append([]lrAction{{kind: lrShift, state: 9, lhsSym: 4, prec: 13, hasPrec: true}}, reduces...)
	resolved, err := resolveActionConflict(0, actions, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(resolved) != 1 || resolved[0].kind != lrReduce || resolved[0].prodIdx != 2 {
		t.Fatalf("resolved actions = %+v, want symbol-precedence reduce", resolved)
	}
}

func TestHighestStaticReducePrecedenceTiePreservesLowerRepeatHelper(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "operator", Kind: SymbolTerminal},
			{Name: "item", Kind: SymbolNonterminal},
			{Name: "items_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "short_choice", Kind: SymbolNonterminal},
			{Name: "long_choice", Kind: SymbolNonterminal},
			{Name: "continuation", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1}},
			{LHS: 2, RHS: []int{2, 1}},
			{LHS: 3, RHS: []int{1}, Prec: 6, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 4, RHS: []int{1, 0, 1}, Prec: 6, HasExplicitPrec: true, Assoc: AssocLeft},
		},
	}
	reduces := []lrAction{
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
		{kind: lrReduce, prodIdx: 3},
	}

	got, ok := highestStaticReducePrecedenceTie(reduces, ng, getConflictResolutionCache(ng))
	if ok {
		t.Fatalf("highestNumericReducePrecedenceTie removed a repeat helper: %+v", got)
	}
	if !reflect.DeepEqual(got, reduces) {
		t.Fatalf("reduces = %+v, want the original repeat ambiguity %+v", got, reduces)
	}

	resolved, err := resolveActionConflict(0, append([]lrAction{
		{kind: lrShift, state: 9, lhsSym: 5, prec: 6, hasPrec: true, assoc: AssocLeft},
	}, reduces...), ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(resolved) != 1 || resolved[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want the unchanged shift result after the repeat-filter veto", resolved)
	}
}

func TestPreferredMixedLeftAssociativeReduceRequiresStrictPrefixFamily(t *testing.T) {
	ng := &NormalizedGrammar{
		Productions: []Production{
			{RHS: []int{1}, Prec: 6, DynPrec: 2, Assoc: AssocLeft},
			{RHS: []int{1, 0, 1}, Prec: 6, DynPrec: 2, Assoc: AssocLeft},
			{RHS: []int{1, 2}, Prec: 6, DynPrec: 2, Assoc: AssocLeft},
		},
	}
	reduces := []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrReduce, prodIdx: 2},
	}

	if got, ok := preferredMixedLeftAssociativeReduce(reduces, ng); ok {
		t.Fatalf("preferredMixedLeftAssociativeReduce selected unrelated reduction %+v", got)
	}

	ng.Productions[2].RHS = []int{3, 2}
	if got, ok := preferredMixedLeftAssociativeReduce(reduces[:2], ng); !ok || got.prodIdx != 1 {
		t.Fatalf("preferredMixedLeftAssociativeReduce = (%+v, %t), want strict-prefix production 1", got, ok)
	}
	if got, ok := preferredMixedLeftAssociativeReduce([]lrAction{reduces[0], reduces[2]}, ng); ok {
		t.Fatalf("preferredMixedLeftAssociativeReduce selected different-prefix reduction %+v", got)
	}
}

func TestResolveShiftReducePrefersAnnotationTypeBeforeArguments(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "(", Kind: SymbolTerminal},
			{Name: "identifier", Kind: SymbolTerminal},
			{Name: "arguments", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "_simple_type", Kind: SymbolNonterminal},
			{Name: "_type_identifier", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1}},
			{LHS: 4, RHS: []int{1}},
		},
	}
	actions := []lrAction{
		{kind: lrReduce, prodIdx: 0},
		{kind: lrReduce, prodIdx: 1},
		{kind: lrShift, state: 7, lhsSym: 2, templateAnnotationContext: true},
	}

	got, err := resolveActionConflict(0, actions, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want annotation type reduction", got)
	}

	actions[2].templateAnnotationContext = false
	got, err = resolveActionConflict(0, actions, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict control: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("control actions = %+v, want constructor argument shift", got)
	}

	actions[2].templateAnnotationContext = true
	t.Run("explicit shift precedence", func(t *testing.T) {
		guardActions := append([]lrAction(nil), actions...)
		guardActions[2].hasPrec = true
		if shouldPreferTemplateAnnotationTypeReduce(0, guardActions[2:], guardActions[:2], ng) {
			t.Fatal("annotation rule overrode explicit shift precedence")
		}
	})
	t.Run("explicit reduce precedence", func(t *testing.T) {
		guardGrammar := *ng
		guardGrammar.Productions = append([]Production(nil), ng.Productions...)
		guardGrammar.Productions[1].HasExplicitPrec = true
		got, err := resolveActionConflict(0, actions, &guardGrammar)
		if err != nil {
			t.Fatalf("resolve explicit reduce precedence: %v", err)
		}
		if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 1 {
			t.Fatalf("resolved actions = %+v, want the explicit reduction", got)
		}
	})
	t.Run("dynamic reduce precedence", func(t *testing.T) {
		guardGrammar := *ng
		guardGrammar.Productions = append([]Production(nil), ng.Productions...)
		guardGrammar.Productions[1].DynPrec = 1
		got, err := resolveActionConflict(0, actions, &guardGrammar)
		if err != nil {
			t.Fatalf("resolve dynamic reduce precedence: %v", err)
		}
		if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 1 {
			t.Fatalf("resolved actions = %+v, want the dynamic-precedence reduction", got)
		}
	})
}

func TestMergeShiftContributorsPreservesAnnotationContext(t *testing.T) {
	left := lrAction{kind: lrShift, lhsSym: 1}
	right := lrAction{kind: lrShift, lhsSym: 2, templateAnnotationContext: true}

	left.mergeShiftContributors(right)

	if !left.templateAnnotationContext {
		t.Fatal("merged shift lost its annotation context")
	}
}

func TestAddActionPreservesAnnotationContextFromExtraShift(t *testing.T) {
	tables := &LRTables{ActionTable: map[int]map[int][]lrAction{0: {}}}
	tables.addAction(0, 1, lrAction{kind: lrShift, state: 2})
	tables.addAction(0, 1, lrAction{
		kind:                      lrShift,
		state:                     2,
		isExtra:                   true,
		templateAnnotationContext: true,
	})

	actions := tables.ActionTable[0][1]
	if len(actions) != 1 {
		t.Fatalf("actions = %+v, want one merged shift", actions)
	}
	if actions[0].isExtra {
		t.Fatal("an extra shift replaced the normal shift")
	}
	if !actions[0].templateAnnotationContext {
		t.Fatal("the normal shift lost the annotation context from the extra shift")
	}
}

func TestTemplateContextTagPropagatesIntoAnnotationTypeContinuation(t *testing.T) {
	productions := make([]Production, 2000)
	productions[1998] = Production{LHS: 4, RHS: []int{1}}
	productions[1999] = Production{LHS: 3, RHS: []int{1, 2}}
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "identifier", Kind: SymbolTerminal},
			{Name: "arguments", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "applied_constructor_type", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "unrelated", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: productions,
	}
	ctx := &lrContext{
		ng:                        ng,
		annotationArgumentsSym:    2,
		appliedConstructorTypeSym: 3,
		bracedTemplateBodySym:     -1,
		bracedTemplateBody1Sym:    -1,
		bracedTemplateBody2Sym:    -1,
		itemSets: []lrItemSet{{
			annotationArgTag: templateContextPendingTag,
			cores:            []coreEntry{{prodIdx: 1999, dot: 0}},
		}},
	}
	continuation := &lrItemSet{cores: []coreEntry{{prodIdx: 1999, dot: 1}}}

	if got := ctx.templateContextTagForTransition(0, 1, continuation); got != templateContextPendingTag {
		t.Fatalf("continuation tag = %d, want %d", got, templateContextPendingTag)
	}
	ctx.itemSets[0].cores = []coreEntry{{prodIdx: 1998, dot: 0}}
	nonContinuation := &lrItemSet{cores: []coreEntry{{prodIdx: 1999, dot: 0}}}
	if got := ctx.templateContextTagForTransition(0, 1, nonContinuation); got != 0 {
		t.Fatalf("non-continuation tag = %d, want 0", got)
	}
	mixedTarget := &lrItemSet{cores: []coreEntry{
		{prodIdx: 1998, dot: 1},
		{prodIdx: 1999, dot: 1},
	}}
	if got := ctx.templateContextTagForTransition(0, 1, mixedTarget); got != 0 {
		t.Fatalf("unrelated transition tag = %d, want 0", got)
	}
}

func TestResolveShiftReduceUsesArithmeticExpressionReducePrecedence(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "+", Kind: SymbolTerminal},
			{Name: "*", Kind: SymbolTerminal},
			{Name: "||", Kind: SymbolTerminal},
			{Name: "_arithmetic_expression", Kind: SymbolNonterminal},
			{Name: "_arithmetic_literal", Kind: SymbolNonterminal},
			{Name: "binary_expression", Kind: SymbolNonterminal},
			{Name: "unary_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{4}, Prec: 1},
			{LHS: 4, RHS: []int{4}, Prec: 1},
			{LHS: 5, RHS: []int{4, 0, 4}, Prec: 13, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 6, RHS: []int{0, 4}, Prec: 11, HasExplicitPrec: true},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
		{kind: lrReduce, prodIdx: 1, lhsSym: 4},
		{kind: lrReduce, prodIdx: 2, lhsSym: 5},
		{kind: lrShift, state: 12, prec: 13, lhsSym: 5},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict same-precedence: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 2 {
		t.Fatalf("same-precedence actions = %+v, want left-associative binary reduce", got)
	}

	got, err = resolveActionConflict(1, []lrAction{
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
		{kind: lrReduce, prodIdx: 1, lhsSym: 4},
		{kind: lrReduce, prodIdx: 2, lhsSym: 5},
		{kind: lrShift, state: 13, prec: 14, lhsSym: 5},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict higher-shift: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("higher-shift actions = %+v, want higher-precedence shift", got)
	}

	got, err = resolveActionConflict(2, []lrAction{
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
		{kind: lrReduce, prodIdx: 3, lhsSym: 6},
		{kind: lrShift, state: 14, prec: 3, lhsSym: 5},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict unary: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 3 {
		t.Fatalf("unary actions = %+v, want high-precedence unary reduce", got)
	}
}

func TestResolveShiftReduceShiftsArithmeticAssignmentFromWrapper(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "=", Kind: SymbolTerminal},
			{Name: "_arithmetic_expression", Kind: SymbolNonterminal},
			{Name: "_arithmetic_literal", Kind: SymbolNonterminal},
			{Name: "binary_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 1, RHS: []int{2}, Prec: 1},
			{LHS: 2, RHS: []int{2}, Prec: 1},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrReduce, prodIdx: 0, lhsSym: 1},
		{kind: lrReduce, prodIdx: 1, lhsSym: 2},
		{kind: lrShift, state: 9, prec: 1, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want arithmetic assignment shift", got)
	}
}

func TestResolveShiftReduceHonorsExplicitZeroAssignmentAssociativity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "=", Kind: SymbolTerminal},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "assignment_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{
				LHS:             2,
				RHS:             []int{1, 0, 1},
				Assoc:           AssocLeft,
				HasExplicitPrec: true,
			},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2},
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want left-associative assignment reduce", got)
	}
}

func TestResolveShiftReducePrefersVisibleSameLHSOptionalTailShift(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "'", Kind: SymbolTerminal},
			{Name: "continue", Kind: SymbolTerminal},
			{Name: "label", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "continue_expression", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1}},
			{LHS: 3, RHS: []int{1, 2}, HasExplicitPrec: true, Assoc: AssocLeft},
		},
	}
	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 7, lhsSym: 2, lhsSyms: []int{3}},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 7 {
		t.Fatalf("resolved actions = %+v, want visible optional-tail shift", got)
	}
}

func TestResolveShiftReduceDoesNotPreferHiddenSameLHSOptionalTailShift(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "{", Kind: SymbolTerminal},
			{Name: "break", Kind: SymbolTerminal},
			{Name: "block", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "break_expression", Kind: SymbolNonterminal, Visible: true, Named: true},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{1}},
			{LHS: 4, RHS: []int{1, 3}, HasExplicitPrec: true, Assoc: AssocLeft},
		},
	}
	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2, lhsSyms: []int{3, 4}},
		{kind: lrReduce, prodIdx: 0, lhsSym: 4},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want hidden optional-tail reduce", got)
	}
}
func TestResolveShiftReduceKeepsImmediateShiftOverLowerPrecedenceContributor(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "|", Kind: SymbolTerminal},
			{Name: "identifier", Kind: SymbolTerminal},
			{Name: "closure_parameters", Kind: SymbolNonterminal},
			{Name: "_pattern", Kind: SymbolNonterminal},
			{Name: "or_pattern", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{0, 3}, Prec: -2, HasExplicitPrec: true, Assoc: AssocLeft},
		},
	}
	tables := &LRTables{ActionTable: map[int]map[int][]lrAction{0: {}}}
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 2})
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 4, prec: -2, hasPrec: true, assoc: AssocLeft})

	actions := tables.ActionTable[0][0]
	cache := getConflictResolutionCache(ng)
	if meta := shiftMetadataForReduce(actions[0], 4, ng, cache); meta.prec != 0 {
		t.Fatalf("local shift metadata = %+v, want immediate closure-parameter shift precedence", meta)
	}
	got, err := resolveActionConflict(0, []lrAction{
		actions[0],
		{kind: lrReduce, prodIdx: 0, lhsSym: 4},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 9 {
		t.Fatalf("resolved actions = %+v, want immediate closure-parameter shift", got)
	}
}
func TestResolveShiftReduceUsesLocalShiftContributorPrecedence(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "{", Kind: SymbolTerminal},
			{Name: "break", Kind: SymbolTerminal},
			{Name: "block", Kind: SymbolNonterminal},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "break_expression", Kind: SymbolNonterminal},
			{Name: "call_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{1}},
			{LHS: 4, RHS: []int{1, 3}, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 3, RHS: []int{2}},
			{LHS: 3, RHS: []int{4}},
			{LHS: 5, RHS: []int{3}, Prec: 15, HasExplicitPrec: true},
		},
	}
	tables := &LRTables{ActionTable: map[int]map[int][]lrAction{0: {}}}
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 2})
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 4})
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 5, prec: 15, hasPrec: true})

	actions := tables.ActionTable[0][0]
	if len(actions) != 1 || actions[0].prec != 15 {
		t.Fatalf("merged shift actions = %+v, want one scalar high-precedence shift", actions)
	}
	cache := getConflictResolutionCache(ng)
	if inferred, ok := inferOptionalPrefixReduceMetadata(&ng.Productions[0], ng, cache); !ok || inferred.assoc != AssocLeft {
		t.Fatalf("optional-prefix metadata = %+v, %v; want left assoc", inferred, ok)
	}
	if meta := shiftMetadataForReduce(actions[0], 4, ng, cache); meta.prec != 0 || meta.assoc != AssocNone {
		t.Fatalf("local shift metadata = %+v, want zero/no-assoc break contributor", meta)
	}
	got, err := resolveActionConflict(0, []lrAction{
		actions[0],
		{kind: lrReduce, prodIdx: 0, lhsSym: 4},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want local break_expression reduce", got)
	}
}

func TestResolveShiftReduceUsesExactSameLHSContributorForMergedShift(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "..", Kind: SymbolTerminal},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "range_expression", Kind: SymbolNonterminal},
			{Name: "call_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{0}, Prec: 1, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 2, RHS: []int{0, 1}, Prec: 1, HasExplicitPrec: true, Assoc: AssocLeft},
			{LHS: 1, RHS: []int{2}},
			{LHS: 1, RHS: []int{3}},
		},
		PrecedenceOrder: &precOrderTable{
			symbolPositions: map[string]int{
				"range_expression": 1,
				"call_expression":  2,
			},
			symbolLevels: map[string]int{
				"range_expression": 0,
				"call_expression":  0,
			},
		},
	}
	tables := &LRTables{ActionTable: map[int]map[int][]lrAction{0: {}}}
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 2, hasPrec: true})
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 2, prec: 1, hasPrec: true, assoc: AssocLeft})
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 1})
	tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 3, prec: 15, hasPrec: true})

	actions := tables.ActionTable[0][0]
	cache := getConflictResolutionCache(ng)
	meta := shiftMetadataForReduce(actions[0], 2, ng, cache)
	if meta.prec != 1 || meta.assoc != AssocLeft {
		t.Fatalf("range shift metadata = %+v, want exact precedence 1 and left associativity", meta)
	}
	if preferred, ok := preferredSameLHSContinuationShift(
		[]lrAction{actions[0]},
		[]lrAction{{kind: lrReduce, prodIdx: 0, lhsSym: 2}},
		ng,
		cache,
	); ok {
		t.Fatalf("merged same-LHS continuation = %+v, want explicit associativity", preferred)
	}
	got, err := resolveActionConflict(0, []lrAction{
		actions[0],
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want exact range reduction", got)
	}
}

func TestResolveShiftReducePrefersSameLHSContinuationShift(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "(", Kind: SymbolTerminal},
			{Name: "prefix", Kind: SymbolTerminal},
			{Name: "selector", Kind: SymbolNonterminal},
			{Name: "section", Kind: SymbolNonterminal},
			{Name: "repeat_args", Kind: SymbolNonterminal},
			{Name: "argument_part", Kind: SymbolNonterminal},
			{Name: "arguments", Kind: SymbolNonterminal},
			{Name: "unrelated", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{1, 2, 4}, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 4, RHS: []int{5}},
			{LHS: 5, RHS: []int{6}},
			{LHS: 7, RHS: []int{6}},
		},
	}
	if cache := getConflictResolutionCache(ng); cache == nil {
		t.Fatal("conflict cache is nil for grammar without declared conflicts")
	} else if len(cache.groups) != 0 || len(cache.prodsByLHS[3]) != 2 {
		t.Fatalf("conflict cache = groups:%d sectionProds:%v, want no groups and two section productions", len(cache.groups), cache.prodsByLHS[3])
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 6},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 9 {
		t.Fatalf("resolved actions = %+v, want continuation shift", got)
	}

	got, err = resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 7},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict unrelated: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("unrelated actions = %+v, want normal left-associative reduce", got)
	}

	cache := getConflictResolutionCache(ng)
	if preferred, ok := preferredSameLHSContinuationShift(
		[]lrAction{{kind: lrShift, state: 9, lhsSym: 6}},
		[]lrAction{{kind: lrReduce, prodIdx: 0, lhsSym: 3}, {kind: lrReduce, prodIdx: 2, lhsSym: 4}},
		ng,
		cache,
	); ok {
		t.Fatalf("multi-reduce continuation helper = %+v, want no preference", preferred)
	}
	if preferred, ok := preferredSameLHSContinuationShift(
		[]lrAction{{kind: lrShift, state: 9, lhsSym: 6}, {kind: lrShift, state: 10, lhsSym: 6}},
		[]lrAction{{kind: lrReduce, prodIdx: 0, lhsSym: 3}},
		ng,
		cache,
	); ok {
		t.Fatalf("two-shift continuation helper = %+v, want no preference", preferred)
	}

	ng.Conflicts = [][]int{{3, 6}}
	ng.conflictCache = nil
	got, err = resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 6},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict pairwise declared conflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("pairwise declared conflict actions = %+v, want GLR preserved", got)
	}

	ng.Conflicts = [][]int{{3, 7}}
	ng.conflictCache = nil
	got, err = resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 6},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict reduce-LHS declared conflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 9 {
		t.Fatalf("reduce-LHS conflict actions = %+v, want continuation shift after non-pairwise conflict handling", got)
	}
}

func TestResolveShiftReducePrefersLoweredRepeatContinuationShift(t *testing.T) {
	ng := loweredRepeatContinuationGrammar()

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 9 {
		t.Fatalf("resolved actions = %+v, want lowered-repeat continuation shift", got)
	}
}

func TestResolveShiftReducePrefersLoweredRepeatContinuationBeforeParentPrecedence(t *testing.T) {
	ng := loweredRepeatContinuationGrammar()
	ng.Productions[0].Prec = 10
	ng.Productions[0].HasExplicitPrec = true
	ng.Productions[1].Prec = 10
	ng.Productions[1].HasExplicitPrec = true

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2, prec: 9, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 10, hasPrec: true},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 9 {
		t.Fatalf("resolved actions = %+v, want lowered-repeat continuation shift despite parent precedence", got)
	}
}

func TestResolveShiftReducePrefersLoweredRepeatPartialUnitContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "cast", Kind: SymbolTerminal},
			{Name: "|", Kind: SymbolTerminal},
			{Name: "prefix", Kind: SymbolNonterminal},
			{Name: "unit", Kind: SymbolNonterminal},
			{Name: "section", Kind: SymbolNonterminal},
			{Name: "section_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "cast_expression", Kind: SymbolNonterminal},
			{Name: "cast_tail", Kind: SymbolNonterminal},
			{Name: "unrelated", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{2, 1, 3}, Prec: 10, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 4, RHS: []int{2, 5}, Prec: 10, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{0}, Prec: 9, HasExplicitPrec: true},
			{LHS: 5, RHS: []int{1, 3}},
			{LHS: 5, RHS: []int{5, 1, 3}},
			{LHS: 6, RHS: []int{3, 7}, Prec: 9, HasExplicitPrec: true},
			{LHS: 7, RHS: []int{0}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 7, lhsSyms: []int{6}, prec: 9, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 4, prec: 10, hasPrec: true},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift || got[0].state != 9 {
		t.Fatalf("resolved actions = %+v, want partial lowered-repeat unit continuation shift", got)
	}

	got, err = resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 8, prec: 9, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 4, prec: 10, hasPrec: true},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict unrelated shift: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("unrelated shift actions = %+v, want parent reduce when unit continuation is not proven", got)
	}
}

func TestResolveShiftReduceDoesNotUseRepeatNameAsLoweredRepeatProof(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "op", Kind: SymbolTerminal},
			{Name: "prefix", Kind: SymbolNonterminal},
			{Name: "unit", Kind: SymbolNonterminal},
			{Name: "section", Kind: SymbolNonterminal},
			{Name: "ordinary_repeat_named", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}, Prec: 10, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{1, 4}, Prec: 10, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 2, RHS: []int{0}, Prec: 9, HasExplicitPrec: true},
			{LHS: 4, RHS: []int{2}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2, prec: 9, hasPrec: true},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3, prec: 10, hasPrec: true},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
		t.Fatalf("resolved actions = %+v, want parent precedence reduce for non-repeat symbol with repeat in name", got)
	}
}

func TestResolveActionConflictKeepsRecursiveRepeatShiftByLookaheadFirstSet(t *testing.T) {
	ng := loweredRepeatContinuationGrammar()

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2},
		{kind: lrReduce, prodIdx: 3, lhsSym: 4},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want recursive repeat reduce plus shift", got)
	}
	if got[0].kind != lrReduce || got[0].prodIdx != 3 {
		t.Fatalf("first action = %+v, want recursive repeat reduce", got[0])
	}
	if got[1].kind != lrShift || !got[1].repeat || got[1].state != 9 {
		t.Fatalf("second action = %+v, want repeat shift", got[1])
	}
}

func TestResolveShiftReduceKeepsLoweredRepeatMixedContinuation(t *testing.T) {
	ng := loweredRepeatContinuationGrammar()

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
		{kind: lrReduce, prodIdx: 4, lhsSym: 4},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want repeat-helper reduce plus shift", got)
	}
	if got[0].kind != lrReduce || got[0].prodIdx != 4 {
		t.Fatalf("first action = %+v, want repeat-helper tail reduce", got[0])
	}
	if got[1].kind != lrShift || !got[1].repeat || got[1].state != 9 {
		t.Fatalf("second action = %+v, want repeat shift", got[1])
	}
}

func TestResolveShiftReduceKeepsVisibleTailRepeatBoundary(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "label", Kind: SymbolTerminal},
			{Name: ":", Kind: SymbolTerminal},
			{Name: "statement", Kind: SymbolNonterminal},
			{Name: "group", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "group_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "statement_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{0, 1, 5}, Assoc: AssocLeft},
			{LHS: 4, RHS: []int{3}},
			{LHS: 4, RHS: []int{4, 3}},
			{LHS: 5, RHS: []int{2}},
			{LHS: 5, RHS: []int{5, 2}},
			{LHS: 2, RHS: []int{0}},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2},
		{kind: lrReduce, prodIdx: 0, lhsSym: 3},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want boundary GLR preserved", got)
	}
	if got[0].kind != lrShift || got[1].kind != lrReduce {
		t.Fatalf("resolved actions = %+v, want original shift/reduce boundary order", got)
	}
}

func loweredRepeatContinuationGrammar() *NormalizedGrammar {
	return &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "op", Kind: SymbolTerminal},
			{Name: "prefix", Kind: SymbolNonterminal},
			{Name: "unit", Kind: SymbolNonterminal},
			{Name: "section", Kind: SymbolNonterminal},
			{Name: "section_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1, 2}, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{1, 4}, Assoc: AssocLeft, HasExplicitPrec: true},
			{LHS: 2, RHS: []int{0}},
			{LHS: 4, RHS: []int{4, 2}},
			{LHS: 4, RHS: []int{2, 2}},
		},
	}
}

func TestResolveShiftReduceUsesContributorSymbolVsNamedPrecedence(t *testing.T) {
	ng := javascriptUpdateExpressionConflictGrammar(false)

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 3, lhsSyms: []int{4}},
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want update_expression contributor shift", got)
	}
}

func TestResolveShiftReduceUsesContributorSymbolVsNamedPrecedenceInConflictGroup(t *testing.T) {
	ng := javascriptUpdateExpressionConflictGrammar(true)

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 3, lhsSyms: []int{-1, 4, 4}},
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrShift {
		t.Fatalf("resolved actions = %+v, want update_expression contributor shift", got)
	}
}

func TestResolveShiftReduceUsesContributorSymbolVsSymbolPrecedence(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "[", Kind: SymbolTerminal},
			{Name: "type_query", Kind: SymbolNonterminal},
			{Name: "primary_expression", Kind: SymbolNonterminal},
			{Name: "_type_query_subscript_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 1, RHS: []int{}, Assoc: AssocRight, HasExplicitPrec: true},
		},
		PrecedenceOrder: &precOrderTable{
			symbolPositions: map[string]int{
				"type_query":                       2,
				"_type_query_subscript_expression": 1,
			},
			symbolLevels: map[string]int{
				"type_query":                       0,
				"_type_query_subscript_expression": 0,
			},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 2, lhsSyms: []int{3}},
		{kind: lrReduce, prodIdx: 0, lhsSym: 1},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce {
		t.Fatalf("resolved actions = %+v, want type_query reduce", got)
	}
}

func javascriptUpdateExpressionConflictGrammar(withConflictGroup bool) *NormalizedGrammar {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "||", Kind: SymbolTerminal},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "binary_expression", Kind: SymbolNonterminal},
			{Name: "unrelated_expression", Kind: SymbolNonterminal},
			{Name: "update_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 2, RHS: []int{1, 0, 1}, Prec: 5, Assoc: AssocLeft, HasExplicitPrec: true},
		},
		PrecedenceOrder: &precOrderTable{
			symbolPositions:    map[string]int{"update_expression": 2},
			symbolLevels:       map[string]int{"update_expression": 0},
			namedPrecPositions: map[int]int{5: 1},
		},
	}
	if withConflictGroup {
		ng.Conflicts = [][]int{{2, 99}}
	}
	return ng
}

func TestResolveShiftReduceKeepsExpressionStructInitializerAmbiguity(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "{", Kind: SymbolTerminal},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "_expression_except_range", Kind: SymbolNonterminal},
			{Name: "field_initializer_list", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{
				LHS:             2,
				RHS:             []int{1},
				Assoc:           AssocLeft,
				HasExplicitPrec: true,
			},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 3},
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want expression reduce and field initializer shift kept", got)
	}
}

func TestResolveShiftReduceClosureParametersNameDoesNotOverridePrecedence(t *testing.T) {
	// The completed closure_parameters reduction carries no precedence,
	// while the competing generic_type shift has explicit precedence 1.
	// The shift must win on precedence alone, and renaming the reduce LHS
	// must not change the outcome: the rule name confers no preference.
	for _, reduceName := range []string{"closure_parameters", "lambda_params"} {
		ng := &NormalizedGrammar{
			Symbols: []SymbolInfo{
				{Name: "identifier", Kind: SymbolNamedToken},
				{Name: reduceName, Kind: SymbolNonterminal},
				{Name: "generic_type", Kind: SymbolNonterminal},
			},
			Productions: []Production{
				{LHS: 1, RHS: []int{0}, Prec: 0},
				{LHS: 2, RHS: []int{0}, Prec: 1},
			},
		}

		got, err := resolveActionConflict(0, []lrAction{
			{kind: lrReduce, prodIdx: 0, lhsSym: 1},
			{kind: lrShift, state: 10, lhsSym: 2, prec: 1, hasPrec: true},
		}, ng)
		if err != nil {
			t.Fatalf("%s: resolveActionConflict: %v", reduceName, err)
		}
		if len(got) != 1 || got[0].kind != lrShift || got[0].lhsSym != 2 {
			t.Fatalf("%s: resolved actions = %+v, want the higher-precedence generic_type shift", reduceName, got)
		}
	}
}

func TestResolveShiftReduceStructInitializerAmbiguityRequiresExpressionReduce(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "{", Kind: SymbolTerminal},
			{Name: "identifier", Kind: SymbolNonterminal},
			{Name: "call_expression", Kind: SymbolNonterminal},
			{Name: "field_initializer_list", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{
				LHS:             2,
				RHS:             []int{1},
				Assoc:           AssocLeft,
				HasExplicitPrec: true,
			},
		},
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 9, lhsSym: 3},
		{kind: lrReduce, prodIdx: 0, lhsSym: 2},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 1 || got[0].kind != lrReduce {
		t.Fatalf("resolved actions = %+v, want normal explicit-left reduce", got)
	}
}

func TestResolveReduceReduceSameRHSExplicitNegative(t *testing.T) {
	tests := []struct {
		name       string
		wrapperA   string // LHS symbol 3
		wrapperB   string // LHS symbol 4
		rhsA, rhsB []int
		precB      int
		wantLen    int
		wantMsg    string
	}{
		{
			name:     "KeepsSameRHSExplicitNegativeAmbiguity",
			wrapperA: "scoped_identifier", wrapperB: "scoped_type_identifier_in_expression_position",
			rhsA: []int{1, 2, 1}, rhsB: []int{1, 2, 1}, precB: -2, wantLen: 2,
			wantMsg: "both same-RHS wrapper reductions kept",
		},
		{
			name:     "KeepsNestedScopedSameRHSExplicitNegativeAmbiguity",
			wrapperA: "scoped_identifier", wrapperB: "scoped_type_identifier_in_expression_position",
			rhsA: []int{3, 2, 1}, rhsB: []int{3, 2, 1}, precB: -2, wantLen: 2,
			wantMsg: "nested same-RHS wrapper reductions kept",
		},
		{
			name:     "RequiresScopedWrappers",
			wrapperA: "wrapper_a", wrapperB: "wrapper_b",
			rhsA: []int{1, 2, 1}, rhsB: []int{1, 2, 1}, precB: -2, wantLen: 1,
			wantMsg: "normal reduce/reduce precedence resolution",
		},
		{
			name:     "RequiresEqualRHS",
			wrapperA: "scoped_identifier", wrapperB: "scoped_type_identifier_in_expression_position",
			rhsA: []int{3, 2, 1}, rhsB: []int{1, 2, 1}, precB: -2, wantLen: 1,
			wantMsg: "normal reduce/reduce precedence resolution",
		},
		{
			name:     "RequiresNegativeScopedTypePrec",
			wrapperA: "scoped_identifier", wrapperB: "scoped_type_identifier_in_expression_position",
			rhsA: []int{3, 2, 1}, rhsB: []int{3, 2, 1}, precB: 0, wantLen: 1,
			wantMsg: "normal reduce/reduce precedence resolution",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ng := &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: "{", Kind: SymbolTerminal},
					{Name: "identifier", Kind: SymbolNonterminal},
					{Name: "::", Kind: SymbolTerminal},
					{Name: tt.wrapperA, Kind: SymbolNonterminal},
					{Name: tt.wrapperB, Kind: SymbolNonterminal},
				},
				Productions: []Production{
					{LHS: 3, RHS: tt.rhsA},
					{
						LHS:             4,
						RHS:             tt.rhsB,
						Prec:            tt.precB,
						HasExplicitPrec: true,
					},
				},
			}

			got, err := resolveActionConflict(0, []lrAction{
				{kind: lrReduce, prodIdx: 0, lhsSym: 3},
				{kind: lrReduce, prodIdx: 1, lhsSym: 4},
			}, ng)
			if err != nil {
				t.Fatalf("resolveActionConflict: %v", err)
			}
			if len(got) != tt.wantLen {
				t.Fatalf("resolved actions = %+v, want %s", got, tt.wantMsg)
			}
		})
	}
}

func TestPropagateEntryShiftMetadataThroughRepeatHelper(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "(", Kind: SymbolTerminal},
			{Name: "_expression", Kind: SymbolNonterminal},
			{Name: "call_expression_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "argument_list", Kind: SymbolNonterminal},
			{Name: "call_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 5, RHS: []int{2, 3}, Prec: 80, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{4}},
			{LHS: 4, RHS: []int{1}},
		},
	}
	ctx := &lrContext{
		tokenCount:       2,
		firstSets:        make([]bitset, len(ng.Symbols)),
		nullables:        make([]bool, len(ng.Symbols)),
		prodsByLHS:       map[int][]int{3: {1}, 4: {2}},
		repeatWrapperLHS: make([]bool, len(ng.Symbols)),
	}
	ctx.firstSets[3] = newBitset(2)
	ctx.firstSets[3].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 4}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 1}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 || got[0].prec != 80 || got[0].lhsSym != 4 {
		t.Fatalf("shift action = %+v, want argument_list shift upgraded to prec 80", got)
	}
	foundCallLHS := false
	for _, lhs := range got[0].lhsSyms {
		if lhs == 5 {
			foundCallLHS = true
			break
		}
	}
	if !foundCallLHS {
		t.Fatalf("shift lhsSyms = %v, want call_expression contributor", got[0].lhsSyms)
	}
}

func TestPropagateEntryShiftMetadataThroughLeadingWrapper(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "wrapper", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal},
			{Name: "outer_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{2}, Prec: 90, HasExplicitPrec: true},
			{LHS: 2, RHS: []int{3}},
			{LHS: 3, RHS: []int{1}},
		},
	}
	ctx := &lrContext{
		tokenCount: 2,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			2: {1},
			3: {2},
		},
	}
	ctx.firstSets[2] = newBitset(2)
	ctx.firstSets[2].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 3}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 0}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 || got[0].prec != 90 || got[0].lhsSym != 3 {
		t.Fatalf("shift action = %+v, want operator shift upgraded to prec 90", got)
	}
	foundOuterLHS := false
	for _, lhs := range got[0].lhsSyms {
		if lhs == 4 {
			foundOuterLHS = true
			break
		}
	}
	if !foundOuterLHS {
		t.Fatalf("shift lhsSyms = %v, want outer_expression contributor", got[0].lhsSyms)
	}
}

func TestPropagateEntryShiftMetadataSkipsNonPassThroughLeadingWrapper(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "tail", Kind: SymbolTerminal},
			{Name: "wrapper", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal},
			{Name: "outer_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 5, RHS: []int{3}, Prec: 90, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{4, 2}},
			{LHS: 4, RHS: []int{1}},
		},
	}
	ctx := &lrContext{
		tokenCount: 3,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			3: {1},
			4: {2},
		},
	}
	ctx.firstSets[3] = newBitset(3)
	ctx.firstSets[3].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 4}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 0}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 {
		t.Fatalf("shift actions = %+v, want no propagated duplicate", got)
	}
	if got[0].prec != 0 || got[0].hasPrec || len(got[0].lhsSyms) != 0 {
		t.Fatalf("shift action = %+v, want no enclosing precedence through non-pass-through wrapper", got[0])
	}
}

func TestPropagateEntryShiftMetadataSkipsLeadingWrapperWithNonNullableSuffix(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "required_tail", Kind: SymbolTerminal},
			{Name: "wrapper", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal},
			{Name: "outer_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 5, RHS: []int{3}, Prec: 90, HasExplicitPrec: true},
			{LHS: 3, RHS: []int{4, 2}},
			{LHS: 4, RHS: []int{1}},
		},
	}
	ctx := &lrContext{
		tokenCount: 3,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			3: {1},
			4: {2},
		},
	}
	ctx.firstSets[3] = newBitset(3)
	ctx.firstSets[3].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 4}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 0}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 {
		t.Fatalf("shift actions = %+v, want no propagated duplicate", got)
	}
	if got[0].prec != 0 || got[0].hasPrec || len(got[0].lhsSyms) != 0 {
		t.Fatalf("shift action = %+v, want no enclosing precedence through wrapper with non-nullable suffix", got[0])
	}
}

func TestPropagateEntryShiftMetadataThroughPostPrefixGeneratedRepeatContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "tail", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal},
			{Name: "continuation_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "outer_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 6, RHS: []int{3, 5}, Prec: 90, HasExplicitPrec: true},
			{LHS: 5, RHS: []int{4, 2}},
			{LHS: 4, RHS: []int{1}},
		},
	}
	ctx := &lrContext{
		tokenCount: 3,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			5: {1},
			4: {2},
		},
	}
	ctx.firstSets[5] = newBitset(3)
	ctx.firstSets[5].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 4}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 1}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 || got[0].prec != 90 || got[0].lhsSym != 4 {
		t.Fatalf("shift action = %+v, want post-prefix continuation shift upgraded to prec 90", got)
	}
	foundOuterLHS := false
	for _, lhs := range got[0].lhsSyms {
		if lhs == 6 {
			foundOuterLHS = true
			break
		}
	}
	if !foundOuterLHS {
		t.Fatalf("shift lhsSyms = %v, want outer_expression contributor", got[0].lhsSyms)
	}
}

func TestPropagateEntryShiftMetadataThroughPostPrefixSuffixChoiceWrapper(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "tail", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "suffix_cast", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "suffix_call", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "suffix_choice", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "outer_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 8, RHS: []int{3, 7}, Prec: 90, HasExplicitPrec: true},
			{LHS: 7, RHS: []int{5}},
			{LHS: 7, RHS: []int{6}},
			{LHS: 5, RHS: []int{4, 2}},
			{LHS: 4, RHS: []int{1}},
			{LHS: 6, RHS: []int{4}},
		},
	}
	ctx := &lrContext{
		tokenCount: 3,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			7: {1, 2},
			5: {3},
			4: {4},
			6: {5},
		},
	}
	ctx.firstSets[7] = newBitset(3)
	ctx.firstSets[7].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 4, lhsSyms: []int{5}}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 1}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 || got[0].prec != 90 || got[0].lhsSym != 4 {
		t.Fatalf("shift action = %+v, want suffix alternative shift upgraded to prec 90", got)
	}
	foundOuterLHS := false
	for _, lhs := range got[0].lhsSyms {
		if lhs == 8 {
			foundOuterLHS = true
			break
		}
	}
	if !foundOuterLHS {
		t.Fatalf("shift lhsSyms = %v, want outer_expression contributor", got[0].lhsSyms)
	}
}

func TestPropagateEntryShiftMetadataThroughPostPrefixVisibleSuffixWrapper(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "tail", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "suffix", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "outer_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 6, RHS: []int{3, 5}, Prec: 90, HasExplicitPrec: true},
			{LHS: 5, RHS: []int{4, 2}},
			{LHS: 4, RHS: []int{1}},
		},
	}
	ctx := &lrContext{
		tokenCount: 3,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			5: {1},
			4: {2},
		},
	}
	ctx.firstSets[5] = newBitset(3)
	ctx.firstSets[5].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 4}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 1}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 || got[0].prec != 90 || got[0].lhsSym != 4 {
		t.Fatalf("shift action = %+v, want visible suffix shift upgraded to prec 90", got)
	}
	foundOuterLHS := false
	for _, lhs := range got[0].lhsSyms {
		if lhs == 6 {
			foundOuterLHS = true
			break
		}
	}
	if !foundOuterLHS {
		t.Fatalf("shift lhsSyms = %v, want outer_expression contributor", got[0].lhsSyms)
	}
}

func TestPropagateEntryShiftMetadataSkipsPostPrefixNonRepeatContinuation(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "tail", Kind: SymbolTerminal},
			{Name: "operand", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal},
			{Name: "continuation", Kind: SymbolNonterminal},
			{Name: "outer_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 6, RHS: []int{3, 5}, Prec: 90, HasExplicitPrec: true},
			{LHS: 5, RHS: []int{4, 2}},
			{LHS: 4, RHS: []int{1}},
		},
	}
	ctx := &lrContext{
		tokenCount: 3,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			5: {1},
			4: {2},
		},
	}
	ctx.firstSets[5] = newBitset(3)
	ctx.firstSets[5].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {{kind: lrShift, state: 1, lhsSym: 4}},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 1}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	if len(got) != 1 {
		t.Fatalf("shift actions = %+v, want no propagated duplicate", got)
	}
	if got[0].prec != 0 || got[0].hasPrec || len(got[0].lhsSyms) != 0 {
		t.Fatalf("shift action = %+v, want no enclosing precedence through non-repeat continuation", got[0])
	}
}

func TestPropagateEntryShiftMetadataSkipsUnrelatedLeadingWrapperShift(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "op", Kind: SymbolTerminal},
			{Name: "wrapper", Kind: SymbolNonterminal},
			{Name: "operator", Kind: SymbolNonterminal},
			{Name: "outer_expression", Kind: SymbolNonterminal},
			{Name: "unrelated_operator", Kind: SymbolNonterminal},
			{Name: "lower_expression", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{2}, Prec: 90, HasExplicitPrec: true},
			{LHS: 2, RHS: []int{3}},
			{LHS: 3, RHS: []int{1}},
			{LHS: 5, RHS: []int{1}},
			{LHS: 6, RHS: []int{0}, Prec: 10, HasExplicitPrec: true},
		},
	}
	ctx := &lrContext{
		tokenCount: 2,
		firstSets:  make([]bitset, len(ng.Symbols)),
		nullables:  make([]bool, len(ng.Symbols)),
		prodsByLHS: map[int][]int{
			2: {1},
			3: {2},
			5: {3},
		},
	}
	ctx.firstSets[2] = newBitset(2)
	ctx.firstSets[2].add(1)

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {
				1: {
					{kind: lrShift, state: 1, lhsSym: 3},
					{kind: lrShift, state: 2, lhsSym: 5},
				},
			},
		},
	}
	itemSets := []lrItemSet{{
		cores: []coreEntry{{prodIdx: 0, dot: 0}},
	}}

	propagateEntryShiftMetadata(tables, itemSets, ctx, ng)
	got := tables.ActionTable[0][1]
	var matching, unrelated *lrAction
	for i := range got {
		switch got[i].state {
		case 1:
			matching = &got[i]
		case 2:
			unrelated = &got[i]
		}
	}
	if matching == nil {
		t.Fatalf("actions = %+v, missing leading-wrapper shift", got)
	}
	if unrelated == nil {
		t.Fatalf("actions = %+v, missing unrelated shift", got)
	}
	if matching.prec != 90 || matching.lhsSym != 3 {
		t.Fatalf("matching shift = %+v, want operator shift upgraded to prec 90", *matching)
	}
	foundOuterLHS := false
	for _, lhs := range matching.lhsSyms {
		if lhs == 4 {
			foundOuterLHS = true
			break
		}
	}
	if !foundOuterLHS {
		t.Fatalf("matching shift lhsSyms = %v, want outer_expression contributor", matching.lhsSyms)
	}
	if unrelated.prec != 0 || unrelated.hasPrec || len(unrelated.lhsSyms) != 0 {
		t.Fatalf("unrelated shift = %+v, want no parent metadata", *unrelated)
	}

	resolved, err := resolveActionConflict(1, []lrAction{
		*unrelated,
		{kind: lrReduce, prodIdx: 4, lhsSym: 6, prec: 10, hasPrec: true},
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict unrelated shift: %v", err)
	}
	if len(resolved) != 1 || resolved[0].kind != lrReduce || resolved[0].prodIdx != 4 {
		t.Fatalf("unrelated conflict actions = %+v, want lower_expression reduce", resolved)
	}
}

func TestResolveAuxToParentsUsesCachedReverseParents(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: "expression", Kind: SymbolNonterminal},
			{Name: "value_repeat1", Kind: SymbolNonterminal, GeneratedRepeatAux: true},
			{Name: "value_token1", Kind: SymbolNamedToken, GeneratedAux: true},
		},
		Productions: []Production{
			{LHS: 1, RHS: []int{2}},
			{LHS: 0, RHS: []int{1}},
		},
		Conflicts: [][]int{{0}},
	}

	cache := getConflictResolutionCache(ng)
	got := resolveAuxToParents(2, ng, cache)
	if len(got) != 1 || got[0] != 0 {
		t.Fatalf("resolveAuxToParents(value_token1) = %v, want [0]", got)
	}

	again := resolveAuxToParents(2, ng, cache)
	if len(again) != 1 || again[0] != 0 {
		t.Fatalf("cached resolveAuxToParents(value_token1) = %v, want [0]", again)
	}
}

// TestResolveShiftReduceKeepsLabeledStatementPropertyNameDeclaredConflict
// pins the T1 election-table-parity witness (spec.a2-election-table-parity,
// tranche T1): the real tree-sitter-javascript grammar.js declares
//
//	conflicts: $ => [ ..., [$.labeled_statement, $._property_name], ... ]
//
// because at statement position, `identifier ':'` right after `{` is
// ambiguous between a labeled_statement (`label ':' body`) and an object
// literal's pair (`_property_name ':' value`). On lookahead ':', the state
// offers a SHIFT that continues labeled_statement's `label • ':' body` and a
// REDUCE that completes `_property_name -> identifier`. Upstream's generator
// keeps both actions (a GLR table entry) whenever precedence does not
// resolve a declared-conflict pair; it never silently drops one side. This
// test asserts resolveActionConflict does the same for the exact shape that
// reaches it once shift/reduce metadata is separated (grammargen/lr.go
// shiftReduceInConflictGroup, ~lr.go:3676-3709): shift LHS and reduce LHS
// are different members of the same declared conflict group, so both
// actions must survive so the runtime GLR engine (labeled_statement carries
// prec.dynamic(-1); _property_name carries none) can elect the object
// literal at merge time.
func TestResolveShiftReduceKeepsLabeledStatementPropertyNameDeclaredConflict(t *testing.T) {
	ng := &NormalizedGrammar{
		Symbols: []SymbolInfo{
			{Name: ":", Kind: SymbolTerminal},
			{Name: "identifier", Kind: SymbolTerminal},
			{Name: "labeled_statement", Kind: SymbolNonterminal, Visible: true, Named: true},
			{Name: "_property_name", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 3, RHS: []int{1}}, // _property_name -> identifier
		},
		Conflicts: [][]int{{2, 3}}, // declared: [labeled_statement, _property_name]
	}

	got, err := resolveActionConflict(0, []lrAction{
		{kind: lrShift, state: 10, lhsSym: 2}, // labeled_statement: label . ':' body
		{kind: lrReduce, prodIdx: 0},          // _property_name -> identifier .
	}, ng)
	if err != nil {
		t.Fatalf("resolveActionConflict: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved actions = %+v, want both the labeled_statement shift and the _property_name reduce kept (declared conflict, GLR fork)", got)
	}
}

func TestResolveShiftReducePrefersReduceOverNegativeAdvancedShiftDespiteRightAssoc(t *testing.T) {
	t.Run("zero_prec_right_assoc_reduce_beats_negative_advanced_shift", func(t *testing.T) {
		ng := &NormalizedGrammar{
			Symbols: []SymbolInfo{
				{Name: "integer", Kind: SymbolTerminal},
				{Name: "init_class", Kind: SymbolNonterminal, Visible: true, Named: true},
				{Name: "expr", Kind: SymbolNonterminal, Visible: true, Named: true},
				{Name: "constant", Kind: SymbolNonterminal, Visible: true, Named: true},
			},
			Productions: []Production{
				{LHS: 1, RHS: []int{0}, Prec: 0, HasExplicitPrec: true, Assoc: AssocRight},
			},
		}
		tables := &LRTables{ActionTable: map[int]map[int][]lrAction{0: {}}}
		// Closure item at dot=0 clamps merged shift.prec up to 0 while the only
		// advanced (dot>0) shift contributor carries prec=-1.
		tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 3})
		adv := lrAction{kind: lrShift, state: 9, lhsSym: 2, prec: -1, hasPrec: true, assoc: AssocRight}
		adv.addConflictContributor(2, -1, true, AssocRight)
		tables.addAction(0, 0, adv)

		got, err := resolveActionConflict(0, []lrAction{
			tables.ActionTable[0][0][0],
			{kind: lrReduce, prodIdx: 0, prec: 0, hasPrec: true, assoc: AssocRight, lhsSym: 1},
		}, ng)
		if err != nil {
			t.Fatalf("resolveActionConflict: %v", err)
		}
		if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
			t.Fatalf("resolved actions = %+v, want init_class reduce", got)
		}
	})

	t.Run("negative_prec_reduce_beats_more_negative_advanced_shift", func(t *testing.T) {
		ng := &NormalizedGrammar{
			Symbols: []SymbolInfo{
				{Name: "integer", Kind: SymbolTerminal},
				{Name: "stmt_rule", Kind: SymbolNonterminal, Visible: true, Named: true},
				{Name: "expr", Kind: SymbolNonterminal, Visible: true, Named: true},
				{Name: "constant", Kind: SymbolNonterminal, Visible: true, Named: true},
			},
			Productions: []Production{
				{LHS: 1, RHS: []int{0}, Prec: -1, HasExplicitPrec: true, Assoc: AssocRight},
			},
		}
		tables := &LRTables{ActionTable: map[int]map[int][]lrAction{0: {}}}
		tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 3})
		adv := lrAction{kind: lrShift, state: 9, lhsSym: 2, prec: -2, hasPrec: true, assoc: AssocRight}
		adv.addConflictContributor(2, -2, true, AssocRight)
		tables.addAction(0, 0, adv)

		got, err := resolveActionConflict(0, []lrAction{
			tables.ActionTable[0][0][0],
			{kind: lrReduce, prodIdx: 0, prec: -1, hasPrec: true, assoc: AssocRight, lhsSym: 1},
		}, ng)
		if err != nil {
			t.Fatalf("resolveActionConflict: %v", err)
		}
		if len(got) != 1 || got[0].kind != lrReduce || got[0].prodIdx != 0 {
			t.Fatalf("resolved actions = %+v, want stmt_rule reduce", got)
		}
	})

	t.Run("named_prec_reduce_vs_negative_advanced_shift_uses_assoc", func(t *testing.T) {
		g := NewGrammar("named_vs_negative_advanced_shift")
		g.Precedences = [][]PrecEntry{{{IsSymbol: false, Name: "pick"}}}
		g.Define("source_file", Repeat(Choice(Sym("item"), Str("e"))))
		g.Define("item", Choice(Sym("short"), Sym("long")))
		g.Define("short", PrecRightNamed("pick", Seq(Str("p"), Str("q"))))
		g.Define("long", Prec(-1, Seq(Str("p"), Str("q"), Sym("entry"))))
		g.Define("entry", Choice(Str("e"), Seq(Sym("entry"), Str("x"))))

		legacyLang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage(legacy): %v", err)
		}
		g.TableBuilder = TableBuilderTreeSitter
		tsLang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
		}

		for _, src := range []string{"pqe", "pqex"} {
			legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("legacy Parse(%q): %v", src, err)
			}
			tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("ts Parse(%q): %v", src, err)
			}
			got := legacyTree.RootNode().SExpr(legacyLang)
			want := tsTree.RootNode().SExpr(tsLang)
			if legacyTree.RootNode().HasError() || got != want {
				t.Fatalf("Parse(%q) legacy=%s want=%s", src, got, want)
			}
			if !strings.Contains(got, "(long ") {
				t.Fatalf("Parse(%q) = %s, want conflict resolved to (long ...)", src, got)
			}
			legacyTree.Release()
			tsTree.Release()
		}
	})

	t.Run("deduplicate_preserves_mixed_named_and_integer_prec_shift_alternatives", func(t *testing.T) {
		g := NewGrammar("dedup_mixed_prec_kind")
		g.Precedences = [][]PrecEntry{{{IsSymbol: false, Name: "pick"}}}
		g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
		g.Define("short", PrecRight(1, Seq(Str("p"), Str("q"))))
		g.Define("long", Choice(
			Prec(0, Seq(Str("p"), Str("q"), Sym("entry"))),
			PrecNamed("pick", Seq(Str("p"), Str("q"), Sym("entry"))),
		))
		g.Define("entry", Choice(Str("e"), Prec(2, Seq(Sym("entry"), Str("x")))))

		legacyLang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage(legacy): %v", err)
		}
		g.TableBuilder = TableBuilderTreeSitter
		tsLang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
		}

		for _, src := range []string{"pqe", "pqex"} {
			legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("legacy Parse(%q): %v", src, err)
			}
			tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("ts Parse(%q): %v", src, err)
			}
			got := legacyTree.RootNode().SExpr(legacyLang)
			want := tsTree.RootNode().SExpr(tsLang)
			if legacyTree.RootNode().HasError() || got != want {
				t.Fatalf("Parse(%q) legacy=%s want=%s", src, got, want)
			}
			legacyTree.Release()
			tsTree.Release()
		}
	})

	t.Run("inline_prec_right_of_dot_keeps_shift", func(t *testing.T) {
		// Prec(-1, entry) wraps only the last step of long. At the conflict
		// after "p q" the advanced item long -> p q . entry has no precedence
		// (tree-sitter takes the step before the dot), so the 0/0 tie goes to
		// the right associativity of short and the parser shifts. The -1 of
		// the completed long must not make the reduce of short win here.
		g := NewGrammar("inline_prec_right_of_dot")
		g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
		g.Define("short", PrecRight(0, Seq(Str("p"), Str("q"))))
		g.Define("long", Seq(Str("p"), Str("q"), Prec(-1, Sym("entry"))))
		g.Define("entry", Choice(Str("e"), Seq(Sym("entry"), Str("x"))))

		ng, err := Normalize(g)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		var sawLong, sawShort bool
		for _, prod := range ng.Productions {
			switch ng.Symbols[prod.LHS].Name {
			case "long":
				sawLong = true
				if !prod.PrecInline || prod.Prec != -1 {
					t.Fatalf("long production = %+v, want Prec -1 marked PrecInline", prod)
				}
			case "short":
				sawShort = true
				if prod.PrecInline || prod.Assoc != AssocRight {
					t.Fatalf("short production = %+v, want a whole-rule right associativity, not PrecInline", prod)
				}
			}
		}
		if !sawLong || !sawShort {
			t.Fatalf("productions for long=%v short=%v, want both", sawLong, sawShort)
		}

		legacyLang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage(legacy): %v", err)
		}
		g.TableBuilder = TableBuilderTreeSitter
		tsLang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
		}

		for _, src := range []string{"pqe", "pqex", "pqexx"} {
			legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("legacy Parse(%q): %v", src, err)
			}
			tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("ts Parse(%q): %v", src, err)
			}
			got := legacyTree.RootNode().SExpr(legacyLang)
			want := tsTree.RootNode().SExpr(tsLang)
			if legacyTree.RootNode().HasError() || got != want {
				t.Fatalf("Parse(%q) legacy=%s want=%s", src, got, want)
			}
			if !strings.Contains(got, "(long ") {
				t.Fatalf("Parse(%q) = %s, want conflict resolved to (long ...)", src, got)
			}
			legacyTree.Release()
			tsTree.Release()
		}
	})

	t.Run("inlined_rule_under_whole_rule_prec", func(t *testing.T) {
		// SetInline splices the body of an inline rule into the rule that
		// references it. The tree-sitter builder inlines after it flattens
		// the rule: the spliced steps keep their own precedence, and only
		// the last of them takes the precedence of the step it replaces.
		// With long = prec(-1, seq("p", _tail)) and _tail = seq("q", entry),
		// the item long -> p q . entry has the precedence of "q", which is
		// none. The conflict with the reduce of short (0, right) is then a
		// tie, and the parser shifts.
		//
		// Only a dot that follows a spliced step that is not the last of its
		// splice is affected. Every other dot keeps the wrapper's -1, and
		// there the reduce of short still wins, as the tree-sitter builder
		// decides.
		//
		// The item at such a dot has no precedence, whatever the wrapper
		// says: a reduce with a positive precedence wins against it, and
		// neither a positive wrapper nor a precedence in the closure of
		// entry makes the parser shift.
		type inlineRule struct {
			name string
			body func() *Rule
		}
		tail := inlineRule{"_tail", func() *Rule { return Seq(Str("q"), Sym("entry")) }}
		longTrees := map[string]string{
			"pqe":   "(source_file (long (entry)))",
			"pqex":  "(source_file (long (entry (entry))))",
			"pqexx": "(source_file (long (entry (entry (entry)))))",
		}
		shortTree := map[string]string{"pqe": "(source_file (short))"}
		tailTerminal := inlineRule{"_tail", func() *Rule { return Seq(Str("q"), Str("e")) }}
		shortPrec1 := func() *Rule { return PrecRight(1, Seq(Str("p"), Str("q"))) }
		for _, tc := range []struct {
			name string
			// short replaces the default short = prec.right(0, seq("p", "q")).
			short func() *Rule
			long  func() *Rule
			// wrapper is the precedence of the wrapper of long; 0 means -1.
			wrapper int
			// entry replaces the default entry = choice("e", seq(entry, "x")).
			entry func() *Rule
			// noEntry leaves entry out: no rule refers to it.
			noEntry bool
			inlines []inlineRule
			// conflicts declares conflict groups. The tree-sitter builder
			// accepts a group that no conflict needs.
			conflicts [][]string
			// gaps gives the wanted spliceGaps of each production of long,
			// keyed by the names of its right-hand side.
			gaps  map[string][]bool
			trees map[string]string
		}{
			{
				name:    "prec",
				long:    func() *Rule { return Prec(-1, Seq(Str("p"), Sym("_tail"))) },
				inlines: []inlineRule{tail},
				gaps:    map[string][]bool{"p q entry": {false, false, true}},
				trees:   longTrees,
			},
			{
				name:    "prec_left",
				long:    func() *Rule { return PrecLeft(-1, Seq(Str("p"), Sym("_tail"))) },
				inlines: []inlineRule{tail},
				gaps:    map[string][]bool{"p q entry": {false, false, true}},
				trees:   longTrees,
			},
			{
				name: "wrapper_on_choice_arm",
				long: func() *Rule {
					return Choice(Prec(-1, Seq(Str("p"), Sym("_tail"))), Seq(Str("z"), Str("z")))
				},
				inlines: []inlineRule{tail},
				gaps:    map[string][]bool{"p q entry": {false, false, true}, "z z": nil},
				trees:   longTrees,
			},
			{
				name: "nested_inline",
				long: func() *Rule { return Prec(-1, Seq(Str("p"), Sym("_tail"))) },
				inlines: []inlineRule{
					{"_tail", func() *Rule { return Seq(Str("q"), Sym("_inner")) }},
					{"_inner", func() *Rule { return Sym("entry") }},
				},
				gaps:  map[string][]bool{"p q entry": {false, false, true}},
				trees: longTrees,
			},
			{
				// The splice is in the other alternative under the same
				// wrapper. long -> p q entry has no spliced step, so its
				// item p q . entry keeps -1 and the reduce of short wins.
				name: "splice_in_sibling_alternative",
				long: func() *Rule {
					return Prec(-1, Choice(Seq(Str("p"), Str("q"), Sym("entry")), Seq(Str("z"), Sym("_tail"))))
				},
				inlines: []inlineRule{tail},
				gaps:    map[string][]bool{"p q entry": nil, "z q entry": {false, false, true}},
				trees:   shortTree,
			},
			{
				// The splice is later in the same production. The dot after
				// "q" follows a step of long itself, so it keeps -1.
				name: "splice_later_in_production",
				long: func() *Rule {
					return Prec(-1, Seq(Str("p"), Str("q"), Sym("entry"), Sym("_tail2")))
				},
				inlines: []inlineRule{{"_tail2", func() *Rule { return Seq(Str("y"), Str("w")) }}},
				gaps:    map[string][]bool{"p q entry y w": {false, false, false, false, true}},
				trees:   shortTree,
			},
			{
				// A body of one step takes the precedence of the step it
				// replaces, so nothing changes.
				name: "one_step_inline_body",
				long: func() *Rule {
					return Prec(-1, Seq(Str("p"), Str("q"), Sym("_one")))
				},
				inlines: []inlineRule{{"_one", func() *Rule { return Sym("entry") }}},
				gaps:    map[string][]bool{"p q entry": nil},
				trees:   shortTree,
			},
			{
				// The wrapper is part of the inlined body. It is the own
				// precedence of every step of that body, so no dot loses it.
				name: "wrapper_inside_inline_body",
				long: func() *Rule { return Sym("_body") },
				inlines: []inlineRule{
					{"_body", func() *Rule { return Prec(-1, Seq(Str("p"), Str("q"), Sym("entry"))) }},
				},
				gaps:  map[string][]bool{"p q entry": nil},
				trees: shortTree,
			},
			{
				name: "wrapper_inside_inline_body_on_choice_arm",
				long: func() *Rule { return Choice(Sym("_body"), Seq(Str("z"), Str("z"))) },
				inlines: []inlineRule{
					{"_body", func() *Rule { return Prec(-1, Seq(Str("p"), Str("q"), Sym("entry"))) }},
				},
				gaps:  map[string][]bool{"p q entry": nil, "z z": nil},
				trees: shortTree,
			},
			{
				// The inner wrapper gives the precedence, and it is part of
				// the inlined body.
				name: "outer_wrapper_above_inline_wrapper",
				long: func() *Rule { return Prec(3, Sym("_body")) },
				inlines: []inlineRule{
					{"_body", func() *Rule { return Prec(-1, Seq(Str("p"), Str("q"), Sym("entry"))) }},
				},
				gaps:  map[string][]bool{"p q entry": nil},
				trees: shortTree,
			},
			{
				// _t is spliced into the body that holds the wrapper. "p" is
				// a step of that body and keeps -1; "q" is a step of _t that
				// is not its last, so the dot after it has no precedence.
				name: "splice_nested_in_inline_body_with_wrapper",
				long: func() *Rule { return Sym("_body") },
				inlines: []inlineRule{
					{"_body", func() *Rule { return Prec(-1, Seq(Str("p"), Sym("_t"))) }},
					{"_t", func() *Rule { return Seq(Str("q"), Sym("entry")) }},
				},
				gaps:  map[string][]bool{"p q entry": {false, false, true}},
				trees: longTrees,
			},
			{
				// The reduce of short has 1 and the item long -> p q . entry
				// has none, so the reduce wins. The 2 of entry -> entry "x"
				// belongs to an item with the dot at zero, which the
				// tree-sitter builder does not compare.
				name:  "reduce_outranks_gap_despite_closure_precedence",
				short: shortPrec1,
				long:  func() *Rule { return Prec(-1, Seq(Str("p"), Sym("_tail"))) },
				entry: func() *Rule {
					return Choice(Str("e"), Prec(2, Seq(Sym("entry"), Str("x"))))
				},
				inlines: []inlineRule{tail},
				gaps:    map[string][]bool{"p q entry": {false, false, true}},
				trees:   shortTree,
			},
			{
				// The reduce ties the item at the gap and is
				// left-associative, so it wins. The 2 of the closure item
				// entry -> . entry "x" does not take part.
				name:  "left_assoc_reduce_ties_gap_despite_closure_precedence",
				short: func() *Rule { return PrecLeft(0, Seq(Str("p"), Str("q"))) },
				long:  func() *Rule { return Prec(-1, Seq(Str("p"), Sym("_tail"))) },
				entry: func() *Rule {
					return Choice(Str("e"), Prec(2, Seq(Sym("entry"), Str("x"))))
				},
				inlines: []inlineRule{tail},
				gaps:    map[string][]bool{"p q entry": {false, false, true}},
				trees:   shortTree,
			},
			{
				// The step after the gap is a terminal, so no closure item
				// takes part: the shift has the precedence of the gap alone.
				name:    "terminal_after_gap",
				long:    func() *Rule { return Prec(-1, Seq(Str("p"), Sym("_tail"))) },
				noEntry: true,
				inlines: []inlineRule{tailTerminal},
				gaps:    map[string][]bool{"p q e": {false, false, true}},
				trees:   map[string]string{"pqe": "(source_file (long))"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				wrapper := tc.wrapper
				if wrapper == 0 {
					wrapper = -1
				}
				build := func() *Grammar {
					g := NewGrammar("inlined_rule_under_whole_rule_prec")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
					if tc.short != nil {
						g.Define("short", tc.short())
					} else {
						g.Define("short", PrecRight(0, Seq(Str("p"), Str("q"))))
					}
					g.Define("long", tc.long())
					var names []string
					for _, in := range tc.inlines {
						g.Define(in.name, in.body())
						names = append(names, in.name)
					}
					switch {
					case tc.noEntry:
					case tc.entry != nil:
						g.Define("entry", tc.entry())
					default:
						g.Define("entry", Choice(Str("e"), Seq(Sym("entry"), Str("x"))))
					}
					g.SetInline(names...)
					if len(tc.conflicts) > 0 {
						g.SetConflicts(tc.conflicts...)
					}
					return g
				}

				ng, err := Normalize(build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				seen := map[string]bool{}
				for _, prod := range ng.Productions {
					if ng.Symbols[prod.LHS].Name != "long" {
						continue
					}
					var names []string
					for _, sym := range prod.RHS {
						names = append(names, ng.Symbols[sym].Name)
					}
					rhs := strings.Join(names, " ")
					want, ok := tc.gaps[rhs]
					if !ok {
						t.Fatalf("unexpected production long -> %s", rhs)
					}
					seen[rhs] = true
					if !reflect.DeepEqual(prod.spliceGaps, want) {
						t.Fatalf("long -> %s: spliceGaps = %v, want %v", rhs, prod.spliceGaps, want)
					}
					if prod.Prec != wrapper || prod.PrecInline {
						if rhs != "z z" {
							t.Fatalf("long -> %s = %+v, want Prec %d from the whole-rule wrapper and not PrecInline", rhs, prod, wrapper)
						}
					}
				}
				if len(seen) != len(tc.gaps) {
					t.Fatalf("productions of long = %v, want %d", seen, len(tc.gaps))
				}

				legacyLang, err := GenerateLanguage(build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				if len(tc.trees) == 0 {
					t.Fatal("no inputs")
				}
				for src, want := range tc.trees {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					tsTree.Release()
				}
			})
		}
	})

	t.Run("explicit_and_inlined_alternative_with_one_right_hand_side", func(t *testing.T) {
		// long = prec(N, choice(seq("p", "q", X), seq("p", _tail))) with
		// _tail = seq("q", X) inline: both alternatives flatten to p q X.
		// The item of the first one has N after "q", and the item of the
		// second one has none. The tree-sitter builder keeps both items and
		// compares the reduce of short with both. When one ties and the
		// other is lower, a right-associative reduce still loses to the
		// shift (internal/tablebuild/conflict.go, shiftIsEqual && pureRight),
		// and a left-associative one wins.
		right := func(n int) *Rule { return PrecRight(n, Seq(Str("p"), Str("q"))) }
		terminalTrees := map[string]string{"pqex": "(source_file (long))"}
		entryTrees := map[string]string{
			"pqe":  "(source_file (long (entry)))",
			"pqex": "(source_file (long (entry (entry))))",
		}
		shortTree := map[string]string{"pqe": "(source_file (short))"}
		for _, tc := range []struct {
			name    string
			short   *Rule
			wrapper int
			// entry makes X the rule entry; otherwise X is "e" "x".
			entry bool
			// entryPrec, when not 0, gives the recursive alternative of
			// entry that precedence: an item with the dot at zero has it.
			entryPrec int
			trees     map[string]string
		}{
			{name: "wrapper_ties_right_assoc_reduce", short: right(5), wrapper: 5, trees: terminalTrees},
			{name: "gap_ties_right_assoc_reduce", short: right(0), wrapper: -1, trees: terminalTrees},
			{name: "wrapper_ties_right_assoc_reduce_before_rule", short: right(5), wrapper: 5, entry: true, trees: entryTrees},
			{name: "gap_ties_right_assoc_reduce_before_rule", short: right(0), wrapper: -1, entry: true, trees: entryTrees},
			{name: "wrapper_ties_left_assoc_reduce", short: PrecLeft(5, Seq(Str("p"), Str("q"))), wrapper: 5, trees: shortTree},
			{name: "reduce_above_both", short: right(7), wrapper: 5, trees: shortTree},
			// A reduce without associativity: one item ties it and the other
			// is lower, so the reduce wins.
			{name: "gap_ties_reduce_without_assoc", short: Prec(0, Seq(Str("p"), Str("q"))), wrapper: -1, trees: shortTree},
			{name: "gap_ties_reduce_without_precedence", short: Seq(Str("p"), Str("q")), wrapper: -1, trees: shortTree},
			{name: "gap_ties_reduce_without_assoc_before_rule", short: Prec(0, Seq(Str("p"), Str("q"))), wrapper: -1, entry: true, trees: shortTree},
			{name: "gap_ties_reduce_without_precedence_before_rule", short: Seq(Str("p"), Str("q")), wrapper: -1, entry: true, trees: shortTree},
			// The wrapper is above a reduce without a precedence and the gap
			// ties it, so the shift wins.
			{name: "wrapper_above_reduce_without_precedence", short: Seq(Str("p"), Str("q")), wrapper: 5, trees: terminalTrees},
			// A precedence of an item with the dot at zero does not take
			// part: the tie and the lower item decide.
			{name: "gap_ties_left_assoc_reduce_despite_closure_precedence", short: PrecLeft(0, Seq(Str("p"), Str("q"))), wrapper: -1, entry: true, entryPrec: 2, trees: shortTree},
			{name: "gap_ties_reduce_without_assoc_despite_closure_precedence", short: Prec(0, Seq(Str("p"), Str("q"))), wrapper: -1, entry: true, entryPrec: 2, trees: shortTree},
			{name: "gap_ties_right_assoc_reduce_despite_closure_precedence", short: right(0), wrapper: -1, entry: true, entryPrec: 2, trees: entryTrees},
		} {
			t.Run(tc.name, func(t *testing.T) {
				build := func() *Grammar {
					g := NewGrammar("explicit_and_inlined_alternative")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
					g.Define("short", cloneRule(tc.short))
					if tc.entry {
						g.Define("long", Prec(tc.wrapper, Choice(Seq(Str("p"), Str("q"), Sym("entry")), Seq(Str("p"), Sym("_tail")))))
						g.Define("_tail", Seq(Str("q"), Sym("entry")))
						if tc.entryPrec != 0 {
							g.Define("entry", Choice(Str("e"), Prec(tc.entryPrec, Seq(Sym("entry"), Str("x")))))
						} else {
							g.Define("entry", Choice(Str("e"), Seq(Sym("entry"), Str("x"))))
						}
					} else {
						g.Define("long", Prec(tc.wrapper, Choice(Seq(Str("p"), Str("q"), Str("e"), Str("x")), Seq(Str("p"), Sym("_tail")))))
						g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
					}
					g.SetInline("_tail")
					return g
				}

				ng, err := Normalize(build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				// One production stands for both alternatives, and its gaps
				// are mixed.
				wantGaps := []bool{false, false, true, true}
				if tc.entry {
					wantGaps = []bool{false, false, true}
				}
				productions := 0
				for _, prod := range ng.Productions {
					if ng.Symbols[prod.LHS].Name != "long" {
						continue
					}
					productions++
					if prod.Prec != tc.wrapper || prod.PrecInline {
						t.Fatalf("production of long = %+v, want Prec %d and not PrecInline", prod, tc.wrapper)
					}
					if !reflect.DeepEqual(prod.spliceGaps, wantGaps) || !reflect.DeepEqual(prod.spliceGapMixed, wantGaps) {
						t.Fatalf("production of long: spliceGaps = %v, spliceGapMixed = %v, want both %v", prod.spliceGaps, prod.spliceGapMixed, wantGaps)
					}
				}
				if productions != 1 {
					t.Fatalf("productions of long = %d, want 1", productions)
				}

				legacyLang, err := GenerateLanguage(build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				if len(tc.trees) == 0 {
					t.Fatal("no inputs")
				}
				for src, want := range tc.trees {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					tsTree.Release()
				}
			})
		}
	})

	t.Run("reduced_rule_has_an_item_at_a_splice_gap", func(t *testing.T) {
		// short has the reduce short -> p q . and, from its second
		// alternative prec(N, seq("p", _tail)) with _tail = seq("q", "e",
		// "y") inline, the item short -> p q . e y at a splice gap. The
		// resolver's one number for the shift is that of the item with the
		// left-hand side of the reduce, which the gap left without a
		// precedence. The item long -> p q . e x ties the reduce or is on
		// one side of it. The tree-sitter builder decides from both items:
		// when one ties a right-associative reduce and the other is lower,
		// it shifts (internal/tablebuild/conflict.go, shiftIsEqual &&
		// pureRight).
		pq := func() *Rule { return Seq(Str("p"), Str("q")) }
		longAt := func(n int) *Rule {
			body := Seq(Str("p"), Str("q"), Str("e"), Str("x"))
			if n == 0 {
				return body
			}
			return Prec(n, body)
		}
		inlined := func(reduce *Rule, wrapper int) *Rule {
			return Choice(reduce, Prec(wrapper, Seq(Str("p"), Sym("_tail"))))
		}
		// With the shift, p q e x is a long and p q e y is a short.
		shiftTrees := map[string]string{"pqex": "(source_file (long))", "pqeyez": "(source_file (short))"}
		for _, tc := range []struct {
			name  string
			short *Rule
			long  *Rule
			// explicit writes the second alternative of short without the
			// inline rule, so it has no gap.
			explicit  bool
			conflicts [][]string
			trees     map[string]string
		}{
			{name: "right_assoc_reduce_ties_the_other_rule", short: inlined(PrecRight(5, pq()), 7), long: longAt(5), trees: shiftTrees},
			{name: "right_assoc_reduce_ties_the_other_rule_under_negative_wrapper", short: inlined(PrecRight(5, pq()), -1), long: longAt(5), trees: shiftTrees},
			{name: "right_assoc_reduce_ties_every_item", short: inlined(PrecRight(0, pq()), 7), long: longAt(0), trees: shiftTrees},
			// A declared conflict does not change the answer: precedence
			// resolves the conflict first.
			{name: "declared_conflict_of_both_rules", short: inlined(PrecRight(5, pq()), 7), long: longAt(5), conflicts: [][]string{{"short", "long"}}, trees: shiftTrees},
			{name: "declared_conflict_of_the_reduced_rule", short: inlined(PrecRight(5, pq()), 7), long: longAt(5), conflicts: [][]string{{"short"}}, trees: shiftTrees},
			{name: "declared_conflict_of_the_other_rule", short: inlined(PrecRight(5, pq()), 7), long: longAt(5), conflicts: [][]string{{"long"}}, trees: shiftTrees},
			// With a negative wrapper on the alternative with the gap, the
			// one number of the shift is that -1 in the branch for a
			// declared conflict of one rule, and the reduce at 5 would win
			// there.
			{name: "declared_conflict_of_the_reduced_rule_under_negative_wrapper", short: inlined(PrecRight(5, pq()), -1), long: longAt(5), conflicts: [][]string{{"short"}}, trees: shiftTrees},
			{name: "declared_conflict_of_both_rules_under_negative_wrapper", short: inlined(PrecRight(5, pq()), -1), long: longAt(5), conflicts: [][]string{{"short", "long"}}, trees: shiftTrees},
			// Without the inline rule the item keeps 7 and is above the
			// reduce.
			{name: "explicit_alternative", short: Choice(PrecRight(5, pq()), Prec(7, Seq(Str("p"), Str("q"), Str("e"), Str("y")))), long: longAt(5), explicit: true, trees: shiftTrees},
		} {
			t.Run(tc.name, func(t *testing.T) {
				build := func() *Grammar {
					g := NewGrammar("reduced_rule_has_gap_item")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e"), Str("z")), Sym("long")))
					g.Define("short", cloneRule(tc.short))
					g.Define("long", cloneRule(tc.long))
					if !tc.explicit {
						g.Define("_tail", Seq(Str("q"), Str("e"), Str("y")))
						g.SetInline("_tail")
					}
					if len(tc.conflicts) > 0 {
						g.SetConflicts(tc.conflicts...)
					}
					return g
				}

				ng, err := Normalize(build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				wantGaps := []bool{false, false, true, true}
				if tc.explicit {
					wantGaps = nil
				}
				found := false
				for _, prod := range ng.Productions {
					if ng.Symbols[prod.LHS].Name != "short" || len(prod.RHS) != 4 {
						continue
					}
					found = true
					if prod.PrecInline || !reflect.DeepEqual(prod.spliceGaps, wantGaps) || prod.spliceGapMixed != nil {
						t.Fatalf("short -> p q e y = %+v, want spliceGaps %v, no mixed gap and not PrecInline", prod, wantGaps)
					}
				}
				if !found {
					t.Fatal("no production short -> p q e y")
				}

				legacyLang, err := GenerateLanguage(build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				if len(tc.trees) == 0 {
					t.Fatal("no inputs")
				}
				for src, want := range tc.trees {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					tsTree.Release()
				}
			})
		}
	})

	t.Run("precedence_lists_order_an_item_at_a_splice_gap", func(t *testing.T) {
		// The tree-sitter builder compares an advanced item with the reduce
		// by number only when one of the two precedences is a number that
		// is not zero. Every other pair is ordered by the grammar's
		// precedence lists: by the rule of each side, and by the name of a
		// named precedence (internal/tablebuild/conflict.go
		// comparePrecedence). Associativity decides only when the lists say
		// nothing. An item at a splice gap has no precedence, so the lists
		// decide for it where the number or the name of the wrapper decided
		// before. The resolver's comparisons of one number per shift with
		// the lists also read the rule and the name of an item with the dot
		// at zero, which does not take part.
		pq := func() *Rule { return Seq(Str("p"), Str("q")) }
		inlined := func() *Rule { return Seq(Str("p"), Sym("_tail")) }
		// both is an explicit alternative and an inlined one with the same
		// symbols: one production that stands for two items.
		both := func() *Rule { return Choice(Seq(Str("p"), Str("q"), Str("e"), Str("x")), inlined()) }
		rule := func(name string) PrecEntry { return PrecEntry{IsSymbol: true, Name: name} }
		named := func(name string) PrecEntry { return PrecEntry{Name: name} }
		names := []PrecEntry{named("top"), named("mid"), named("low")}
		// entryNamed gives the item entry -> . entry "x" the named
		// precedence top.
		entryNamed := func() *Rule {
			return Choice(Str("e"), PrecNamed("top", Seq(Sym("entry"), Str("x"))))
		}
		// The second alternative of short is inlined, so the reduced rule
		// has the item at the gap.
		shortWithGap := func(reduce *Rule) *Rule {
			return Choice(reduce, Prec(7, Seq(Str("p"), Sym("_tail"))))
		}
		plainLong := func() *Rule { return Seq(Str("p"), Str("q"), Str("e"), Str("x")) }

		shiftTrees := map[string]string{"pqex": "(source_file (long))"}
		reduceTrees := map[string]string{"pqe": "(source_file (short))"}
		entryShiftTrees := map[string]string{"pqe": "(source_file (long (entry)))", "pqex": "(source_file (long (entry (entry))))"}
		sameRuleShiftTrees := map[string]string{"pqex": "(source_file (long))", "pqeyez": "(source_file (short))"}
		for _, tc := range []struct {
			name  string
			short *Rule
			long  *Rule
			// entry, when set, makes _tail = seq("q", entry).
			entry *Rule
			// sameRule puts the item at the gap into short:
			// source_file = choice(seq(short, "e", "z"), long) and
			// _tail = seq("q", "e", "y").
			sameRule    bool
			precedences [][]PrecEntry
			conflicts   [][]string
			trees       map[string]string
		}{
			// The lists order the rule of the item and the rule of the
			// reduce.
			{name: "rule_order_puts_right_assoc_reduce_above_the_gap", short: PrecRight(0, pq()), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("short"), rule("long")}}, trees: reduceTrees},
			{name: "rule_order_puts_reduce_without_precedence_above_the_gap", short: pq(), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("short"), rule("long")}}, trees: reduceTrees},
			{name: "rule_order_puts_left_assoc_reduce_below_the_gap", short: PrecLeft(0, pq()), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("long"), rule("short")}}, trees: shiftTrees},
			{name: "order_of_other_rules_leaves_the_tie_to_associativity", short: PrecRight(0, pq()), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("short"), rule("source_file")}}, trees: shiftTrees},
			{name: "second_list_orders_the_rules", short: PrecRight(0, pq()), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("short"), rule("source_file")}, {rule("long"), rule("short")}}, trees: shiftTrees},
			{name: "rule_order_above_the_gap_with_declared_conflict_of_the_reduced_rule", short: PrecRight(0, pq()), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("short"), rule("long")}}, conflicts: [][]string{{"short", "source_file"}}, trees: reduceTrees},
			{name: "rule_order_below_the_gap_with_declared_conflict_of_the_reduced_rule", short: PrecLeft(0, pq()), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("long"), rule("short")}}, conflicts: [][]string{{"short", "source_file"}}, trees: shiftTrees},
			{name: "rule_order_puts_reduce_above_both_items", short: PrecRight(0, pq()), long: Prec(-1, both()),
				precedences: [][]PrecEntry{{rule("short"), rule("long")}}, trees: reduceTrees},
			{name: "rule_order_puts_reduce_below_both_items", short: PrecLeft(0, pq()), long: Prec(5, both()),
				precedences: [][]PrecEntry{{rule("long"), rule("short")}}, trees: shiftTrees},
			// The item of the reduced rule ties the reduce, and the lists
			// place the item of the other rule.
			{name: "rule_order_puts_the_other_rule_above_a_left_assoc_reduce", short: shortWithGap(PrecLeft(0, pq())), long: plainLong(), sameRule: true,
				precedences: [][]PrecEntry{{rule("long"), rule("short")}}, trees: sameRuleShiftTrees},
			{name: "rule_order_puts_the_other_rule_below_a_right_assoc_reduce", short: shortWithGap(PrecRight(0, pq())), long: plainLong(), sameRule: true,
				precedences: [][]PrecEntry{{rule("short"), rule("long")}}, trees: sameRuleShiftTrees},
			// The reduce has a named precedence. The item at the gap has
			// none, whatever the name on its wrapper, so the two tie
			// unless a list holds the rule of the item.
			{name: "named_right_assoc_reduce_ties_the_gap_under_higher_name", short: PrecRightNamed("mid", pq()), long: PrecNamed("top", inlined()),
				precedences: [][]PrecEntry{names}, trees: shiftTrees},
			{name: "named_right_assoc_reduce_ties_the_gap_under_lower_name", short: PrecRightNamed("mid", pq()), long: PrecNamed("low", inlined()),
				precedences: [][]PrecEntry{names}, trees: shiftTrees},
			{name: "named_right_assoc_reduce_ties_the_gap_and_is_above_the_twin", short: PrecRightNamed("mid", pq()), long: PrecNamed("low", both()),
				precedences: [][]PrecEntry{names}, trees: shiftTrees},
			{name: "named_left_assoc_reduce_ties_the_gap_and_is_above_the_twin", short: PrecLeftNamed("mid", pq()), long: PrecNamed("low", both()),
				precedences: [][]PrecEntry{names}, trees: reduceTrees},
			{name: "named_left_assoc_reduce_ties_the_gap_and_is_below_the_twin", short: PrecLeftNamed("mid", pq()), long: PrecNamed("top", both()),
				precedences: [][]PrecEntry{names}, trees: shiftTrees},
			{name: "rule_of_the_gap_above_the_name_of_the_reduce", short: PrecLeftNamed("mid", pq()), long: PrecNamed("low", inlined()),
				precedences: [][]PrecEntry{{rule("long"), named("top"), named("mid"), named("low")}}, trees: shiftTrees},
			// Normalization numbers the names top, mid and low 2, 1 and 0.
			// A reduce with the number 1 or 2 is not a reduce with the
			// name mid or top: the rule entry above the names does not
			// outrank it, and the number decides.
			{name: "number_of_a_right_assoc_reduce_is_not_a_name", short: PrecRight(2, pq()), long: Prec(-1, inlined()),
				precedences: [][]PrecEntry{{rule("long"), named("top"), named("mid"), named("low")}}, trees: reduceTrees},
			// The name or the rule of an item with the dot at zero is
			// ordered against the reduced rule. That item does not take
			// part: the item at the gap ties the reduce.
			{name: "name_of_an_item_with_the_dot_at_zero_below_the_reduced_rule", short: PrecRight(0, pq()), long: Prec(-1, inlined()), entry: entryNamed(),
				precedences: [][]PrecEntry{{rule("short"), named("top"), named("bot")}}, trees: entryShiftTrees},
			{name: "name_of_an_item_with_the_dot_at_zero_below_the_reduced_rule_with_declared_conflict", short: PrecRight(0, pq()), long: Prec(-1, inlined()), entry: entryNamed(),
				precedences: [][]PrecEntry{{rule("short"), named("top"), named("bot")}}, conflicts: [][]string{{"short", "source_file"}}, trees: entryShiftTrees},
		} {
			t.Run(tc.name, func(t *testing.T) {
				build := func() *Grammar {
					g := NewGrammar("precedence_lists_at_gap")
					if tc.sameRule {
						g.Define("source_file", Choice(Seq(Sym("short"), Str("e"), Str("z")), Sym("long")))
					} else {
						g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
					}
					g.Define("short", cloneRule(tc.short))
					g.Define("long", cloneRule(tc.long))
					switch {
					case tc.entry != nil:
						g.Define("_tail", Seq(Str("q"), Sym("entry")))
						g.Define("entry", cloneRule(tc.entry))
					case tc.sameRule:
						g.Define("_tail", Seq(Str("q"), Str("e"), Str("y")))
					default:
						g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
					}
					g.SetInline("_tail")
					g.Precedences = tc.precedences
					if len(tc.conflicts) > 0 {
						g.SetConflicts(tc.conflicts...)
					}
					return g
				}

				// The conflict after "p" "q" has an item at a gap: a
				// production of long, or of short for sameRule, with a
				// gap at dot 2.
				ng, err := Normalize(build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				gapRule := "long"
				if tc.sameRule {
					gapRule = "short"
				}
				found := false
				for i := range ng.Productions {
					prod := &ng.Productions[i]
					if ng.Symbols[prod.LHS].Name == gapRule && prod.inlineSpliceGapAt(2) {
						found = true
					}
				}
				if !found {
					t.Fatalf("no production of %s with a splice gap at dot 2", gapRule)
				}

				legacyLang, err := GenerateLanguage(build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				if len(tc.trees) == 0 {
					t.Fatal("no inputs")
				}
				for src, want := range tc.trees {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					tsTree.Release()
				}
			})
		}
	})

	t.Run("step_level_precedence_beside_a_splice_gap_resolves_as_before", func(t *testing.T) {
		// other = seq(prec(F, seq("p", "q", "e")), prec(S, "y")) has a
		// step-level precedence: its production keeps one number, S, for
		// every dot, and that is not the precedence of the item
		// other -> p q . e y, which is F (Production.PrecInline). The rule
		// for conflicts at a gap cannot compare that item, so it gives no
		// answer (advancedPrecedenceAppliesAtConflict), and the conflict
		// resolves as it did before gaps were recorded: the shift keeps the
		// 5 of long's wrapper as its one number. In these grammars that is
		// also the answer of the tree-sitter builder, where the item of
		// other is above the reduce or ties a right-associative one.
		pq := func() *Rule { return Seq(Str("p"), Str("q")) }
		other := func(first, second int) *Rule {
			return Seq(Prec(first, Seq(Str("p"), Str("q"), Str("e"))), Prec(second, Str("y")))
		}
		trees := map[string]string{"pqex": "(source_file (long))", "pqey": "(source_file (other))"}
		for _, tc := range []struct {
			name  string
			short *Rule
			other *Rule
		}{
			{name: "reduce_without_precedence", short: pq(), other: other(2, -2)},
			{name: "left_assoc_reduce", short: PrecLeft(0, pq()), other: other(2, -2)},
			{name: "right_assoc_reduce_ties_the_step", short: PrecRight(3, pq()), other: other(3, -2)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				build := func() *Grammar {
					g := NewGrammar("step_level_precedence_beside_gap")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e"), Str("z")), Sym("long"), Sym("other")))
					g.Define("short", cloneRule(tc.short))
					g.Define("long", Prec(5, Seq(Str("p"), Sym("_tail"))))
					g.Define("other", cloneRule(tc.other))
					g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
					g.SetInline("_tail")
					return g
				}

				ng, err := Normalize(build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				gap, stepLevel := false, false
				for i := range ng.Productions {
					prod := &ng.Productions[i]
					switch ng.Symbols[prod.LHS].Name {
					case "long":
						gap = gap || prod.inlineSpliceGapAt(2)
					case "other":
						stepLevel = stepLevel || prod.PrecInline
					}
				}
				if !gap || !stepLevel {
					t.Fatalf("gap in long = %v, step-level precedence in other = %v, want both", gap, stepLevel)
				}

				legacyLang, err := GenerateLanguage(build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				for src, want := range trees {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					tsTree.Release()
				}
			})
		}
	})

	t.Run("stacked_precedence_wrappers_beside_a_splice_gap_resolve_as_before", func(t *testing.T) {
		// short = prec(-1, choice(prec.left(0, seq("p", "q")), "z")) has two
		// wrappers above its first alternative. This builder gives the
		// production the outer -1 and the inner associativity. The
		// tree-sitter builder keeps the explicit 0 of the inner wrapper
		// (internal/lexbuild/prepare.go, flatten). The rule for conflicts at
		// a gap would compare the reduce at -1 with the item at the gap and
		// shift; the reference ties them at 0 and reduces by the left
		// associativity. Such a rule is not in the allow-list of the rule
		// (Production.precPlain is false), the rule gives no answer, and the
		// conflict resolves as it did before gaps were recorded: -1 against
		// the -1 of long's wrapper is a tie, and the left associativity
		// reduces.
		pq := func() *Rule { return Seq(Str("p"), Str("q")) }
		for _, tc := range []struct {
			name    string
			build   func() *Grammar
			stacked string // the rule with the stacked production
			gap     string // the rule with the gap at dot 2
			trees   map[string]string
		}{
			{name: "left_assoc_alternative_under_negative_wrapper", stacked: "short", gap: "long",
				build: func() *Grammar {
					g := NewGrammar("stacked_wrappers_beside_gap")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
					g.Define("short", Prec(-1, Choice(PrecLeft(0, pq()), Str("z"))))
					g.Define("long", Prec(-1, Seq(Str("p"), Sym("_tail"))))
					g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
					g.SetInline("_tail")
					return g
				},
				trees: map[string]string{"pqe": "(source_file (short))"}},
			{name: "left_assoc_alternative_under_right_assoc_wrapper", stacked: "short", gap: "long",
				build: func() *Grammar {
					g := NewGrammar("stacked_wrappers_beside_gap")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
					g.Define("short", PrecRight(-1, Choice(PrecLeft(0, pq()), Str("z"))))
					g.Define("long", Prec(-1, Seq(Str("p"), Sym("_tail"))))
					g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
					g.SetInline("_tail")
					return g
				},
				trees: map[string]string{"pqe": "(source_file (short))"}},
			{name: "stacked_alternative_and_gap_in_one_rule", stacked: "long", gap: "long",
				build: func() *Grammar {
					g := NewGrammar("stacked_wrappers_beside_gap")
					g.Define("source_file", Seq(Sym("long"), Optional(Sym("after"))))
					g.Define("long", Prec(-1, Choice(PrecLeft(0, Seq(Str("q"), Str("e"))), Seq(Str("q"), Sym("_ef")))))
					g.Define("_ef", Seq(Str("e"), Str("f")))
					g.Define("after", Seq(Str("f"), Str("g")))
					g.SetInline("_ef")
					return g
				},
				trees: map[string]string{"qefg": "(source_file (long) (after))", "qe": "(source_file (long))"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ng, err := Normalize(tc.build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				gap, stacked := false, false
				for i := range ng.Productions {
					prod := &ng.Productions[i]
					name := ng.Symbols[prod.LHS].Name
					if name == tc.gap && prod.inlineSpliceGapAt(2) {
						gap = true
						if !prod.precPlain && name != tc.stacked {
							t.Fatalf("%s -> … with the gap is not precPlain: its rule has one wrapper", name)
						}
					}
					if name == tc.stacked && len(prod.RHS) == 2 {
						stacked = stacked || !prod.precPlain
					}
				}
				if !gap || !stacked {
					t.Fatalf("gap in %s = %v, stacked wrappers in %s = %v, want both", tc.gap, gap, tc.stacked, stacked)
				}

				legacyLang, err := GenerateLanguage(tc.build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := tc.build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				for src, want := range tc.trees {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					tsTree.Release()
				}
			})
		}

	})

	t.Run("rule_shapes_outside_the_allow_list_resolve_as_before", func(t *testing.T) {
		// The rule for conflicts at a gap compares the precedence and the
		// associativity that this builder gives a production. For a rule
		// that is not a plain sequence or a choice of plain sequences this
		// builder rewrites the rule first, and what it computes can differ
		// from the tree-sitter builder: a zero-precedence wrapper loses its
		// associativity on a production from an optional's blank arm or on
		// a single-symbol alternative; an alternative of a hidden rule or
		// the first copy of a repeat body moves into the parent and takes
		// the parent's precedence. In each grammar below that wrong value
		// would make the rule drop a parse that the tree-sitter builder
		// keeps. Such productions are not precPlain, the rule gives no
		// answer, and the conflict resolves as it did before gaps were
		// recorded.
		for _, tc := range []struct {
			name     string
			build    func() *Grammar
			gap      string // the rule with a gap at dot 2
			notPlain string // the rule of the reduce
			reduce   int    // the length of the reduce, which is not precPlain
			trees    map[string]string
		}{
			{name: "optional_under_right_assoc_zero_wrapper", gap: "long", notPlain: "short", reduce: 2,
				build: func() *Grammar {
					g := NewGrammar("outside_allow_list")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long"), Sym("other")))
					g.Define("short", PrecRight(0, Seq(Str("p"), Str("q"), Optional(Str("k")))))
					g.Define("long", Prec(1, Seq(Str("p"), Sym("_tail"))))
					g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
					g.Define("other", Prec(-1, Seq(Str("p"), Str("q"), Str("e"), Str("w"))))
					g.SetInline("_tail")
					return g
				},
				trees: map[string]string{"pqex": "(source_file (long))", "pqew": "(source_file (other))", "pqke": "(source_file (short))"}},
			{name: "single_symbol_alternative_under_right_assoc_zero_wrapper", gap: "long", notPlain: "short", reduce: 1,
				build: func() *Grammar {
					g := NewGrammar("outside_allow_list")
					g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long"), Sym("other")))
					g.Define("short", PrecRight(0, Choice(Sym("pq"), Seq(Sym("pq"), Str("k")))))
					g.Define("pq", Seq(Str("p"), Str("q")))
					g.Define("long", Prec(1, Sym("_tail")))
					g.Define("_tail", Seq(Sym("pq"), Str("e"), Str("x")))
					g.Define("other", Prec(-1, Seq(Sym("pq"), Str("e"), Str("w"))))
					g.SetInline("_tail")
					return g
				},
				trees: map[string]string{"pqex": "(source_file (long (pq)))", "pqew": "(source_file (other (pq)))", "pqke": "(source_file (short (pq)))"}},
			{name: "alternative_of_a_hidden_rule_copied_into_the_parent", gap: "parent", notPlain: "parent", reduce: 2,
				build: func() *Grammar {
					g := NewGrammar("outside_allow_list")
					g.Define("source_file", Choice(Seq(Sym("parent"), Str("e")), Sym("other")))
					g.Define("parent", PrecLeft(-2, Choice(Seq(Str("x"), Sym("_h")), Seq(Str("x"), Sym("_tail")))))
					g.Define("_h", Choice(Str("a"), Seq(Str("b"), Str("c"))))
					g.Define("_tail", Seq(Str("a"), Str("e"), Str("y")))
					g.Define("other", Prec(-1, Seq(Str("x"), Str("a"), Str("e"), Str("w"))))
					g.SetInline("_tail")
					return g
				},
				trees: map[string]string{"xae": "(source_file (parent))", "xbce": "(source_file (parent))"}},
			{name: "first_copy_of_a_repeat_body_in_the_parent", gap: "parent", notPlain: "parent", reduce: 2,
				build: func() *Grammar {
					g := NewGrammar("outside_allow_list")
					g.Define("source_file", Choice(Seq(Sym("parent"), Str("e")), Sym("other")))
					g.Define("parent", PrecLeft(-2, Choice(Seq(Str("x"), Repeat1(Str("a"))), Seq(Str("x"), Sym("_tail")))))
					g.Define("_tail", Seq(Str("a"), Str("e"), Str("y")))
					g.Define("other", Prec(-1, Seq(Str("x"), Str("a"), Str("e"), Str("w"))))
					g.SetInline("_tail")
					return g
				},
				trees: map[string]string{"xae": "(source_file (parent))", "xaae": "(source_file (parent))"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ng, err := Normalize(tc.build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				gap, notPlain := false, 0
				for i := range ng.Productions {
					prod := &ng.Productions[i]
					name := ng.Symbols[prod.LHS].Name
					gap = gap || (name == tc.gap && prod.inlineSpliceGapAt(2))
					if name == tc.notPlain && len(prod.RHS) == tc.reduce {
						if prod.precPlain {
							t.Fatalf("%s -> %v is precPlain", name, prod.RHS)
						}
						notPlain++
					}
				}
				if !gap || notPlain == 0 {
					t.Fatalf("gap in %s = %v, productions of %s with %d symbols = %d, want a gap and such a production", tc.gap, gap, tc.notPlain, tc.reduce, notPlain)
				}

				legacyLang, err := GenerateLanguage(tc.build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := tc.build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				for src, want := range tc.trees {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					tsTree.Release()
				}
			})
		}
	})

	t.Run("allow_list_of_rule_shapes", func(t *testing.T) {
		// precedencePlainRules reads the rules as written, after inline
		// expansion. A rule is in the list when it is visible and is a
		// plain sequence, or a choice of plain sequences, with at most one
		// precedence wrapper above each sequence.
		pq := func() *Rule { return Seq(Str("p"), Str("q")) }
		g := NewGrammar("allow_list")
		g.Define("source_file", Choice(Sym("a"), Sym("b")))
		for name, rule := range map[string]*Rule{
			// In the list.
			"a":                    Seq(Str("p"), Sym("_tail")),
			"b":                    Prec(-1, Seq(Str("p"), Sym("_tail"))),
			"wrapped_choice":       PrecLeft(5, Choice(pq(), Seq(Str("p"), Sym("_tail")))),
			"wrapped_alternatives": Choice(PrecRight(5, pq()), Prec(7, Seq(Str("p"), Sym("_tail"))), Str("z")),
			"with_field":           Seq(Field("name", Str("p")), Sym("a")),
			"with_token_rule":      Seq(Sym("tok"), Sym("_hidden_tok")),
			"nested_seq":           Seq(Str("p"), Seq(Str("q"), Str("e"))),
			// Not in the list.
			"stacked_choice":        Prec(-1, Choice(PrecLeft(0, pq()), Str("z"))),
			"stacked_direct":        Prec(-1, PrecLeft(0, pq())),
			"wrapper_inside":        Seq(Str("p"), Prec(3, Str("q"))),
			"with_optional":         PrecRight(0, Seq(Str("p"), Str("q"), Optional(Str("k")))),
			"with_repeat":           Seq(Str("p"), Repeat1(Str("q"))),
			"with_repeat0":          Seq(Str("p"), Repeat(Str("q"))),
			"with_inner_choice":     Seq(Str("p"), Choice(Str("q"), Str("k"))),
			"with_blank":            Choice(pq(), Blank()),
			"with_hidden_rule":      Seq(Str("p"), Sym("_hidden")),
			"with_hidden_choice":    Seq(Str("p"), Sym("_hidden_strings")),
			"with_alias":            Seq(Str("p"), Alias(Str("q"), "qq", true)),
			"with_dynamic":          PrecDynamic(1, pq()),
			"with_undefined_symbol": Seq(Str("p"), Sym("nowhere")),
			"_hidden":               Choice(Str("a"), Seq(Str("b"), Str("c"))),
		} {
			g.Define(name, rule)
		}
		g.Define("tok", Str("t"))
		g.Define("_hidden_tok", Str("h"))
		g.Define("_hidden_strings", Choice(Str("a"), Str("b")))
		g.Define("_tail", Seq(Str("q"), Str("e")))
		g.SetInline("_tail")
		want := map[string]bool{"source_file": true, "a": true, "b": true, "wrapped_choice": true, "wrapped_alternatives": true,
			"with_field": true, "with_token_rule": true, "nested_seq": true}
		got := precedencePlainRules(expandInlineRules(g))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("precedencePlainRules = %v, want %v", got, want)
		}

		// A production gets the mark when its rule is in the list and it has
		// two or more symbols. A grammar without an inline rule has no gap,
		// and nothing is marked.
		marked := func(g *Grammar) map[string][]bool {
			ng, err := Normalize(g)
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			out := map[string][]bool{}
			for i := range ng.Productions {
				prod := &ng.Productions[i]
				name := ng.Symbols[prod.LHS].Name
				if name == "long" || name == "short" {
					out[name] = append(out[name], prod.precPlain)
				}
			}
			return out
		}
		build := func(inline bool) *Grammar {
			g := NewGrammar("marks")
			g.Define("source_file", Choice(Seq(Sym("short"), Str("e")), Sym("long")))
			g.Define("short", Choice(PrecRight(0, pq()), Str("z")))
			if inline {
				g.Define("long", Prec(-1, Seq(Str("p"), Sym("_tail"))))
				g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
				g.SetInline("_tail")
			} else {
				g.Define("long", Prec(-1, Seq(Str("p"), Str("q"), Str("e"), Str("x"))))
			}
			return g
		}
		if got, want := marked(build(true)), (map[string][]bool{"short": {true, false}, "long": {true}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("precPlain with an inline rule = %v, want %v", got, want)
		}
		if got, want := marked(build(false)), (map[string][]bool{"short": {false, false}, "long": {false}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("precPlain without an inline rule = %v, want %v", got, want)
		}

		// The whole list is off for a grammar that lifts wide choices into
		// helper rules, and for one with an extra that is not written as a
		// string, a pattern or a symbol.
		none := map[string][]bool{"short": {false, false}, "long": {false}}
		lifted := build(true)
		lifted.ChoiceLiftThreshold = 8
		if got := marked(lifted); !reflect.DeepEqual(got, none) {
			t.Fatalf("precPlain with ChoiceLiftThreshold = %v, want %v", got, none)
		}
		wrappedExtra := build(true)
		wrappedExtra.SetExtras(Pat(`\s`), Token(Str("#")))
		if got := marked(wrappedExtra); !reflect.DeepEqual(got, none) {
			t.Fatalf("precPlain with a token() extra = %v, want %v", got, none)
		}
		plainExtras := build(true)
		plainExtras.SetExtras(Pat(`\s`), Str("#"))
		if got, want := marked(plainExtras), (map[string][]bool{"short": {true, false}, "long": {true}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("precPlain with string and pattern extras = %v, want %v", got, want)
		}
	})

	t.Run("reduce_answers_are_left_to_the_older_resolution", func(t *testing.T) {
		// This builder merges the state after "1" "a" with the state after
		// "2" "a", because the items in them are two or more symbols from
		// their ends. The reduce of short then has the lookaheads of both
		// contexts, and after "a" "b" "c" it meets the item of long at the
		// gap on "e" in both. The tree-sitter builder keeps the contexts
		// apart: after "2", short is never followed by "e", and there is no
		// conflict. Its rule says "reduce" for the conflict after "1" (the
		// item at the gap has no precedence, the reduce has 1 or is
		// left-associative). Applied to the merged state, that answer
		// drops the parse of "2abcex". The rule for conflicts at a gap
		// therefore passes on only shift answers, which are right in every
		// context, and this conflict resolves as it did before gaps were
		// recorded: the shift keeps the 5 of long's wrapper.
		//
		// "1abce" is a short in the tree-sitter builder. This builder
		// parses it as an incomplete long, before and after this change:
		// the merged state has one action for "e".
		for _, tc := range []struct {
			name  string
			short *Rule
		}{
			{name: "reduce_above_the_gap", short: Prec(1, Seq(Str("a"), Str("b"), Str("c")))},
			{name: "left_assoc_reduce_ties_the_gap", short: PrecLeft(0, Seq(Str("a"), Str("b"), Str("c")))},
		} {
			t.Run(tc.name, func(t *testing.T) {
				build := func() *Grammar {
					g := NewGrammar("merged_contexts")
					g.Define("source_file", Choice(
						Seq(Str("1"), Sym("short"), Str("e")),
						Seq(Str("1"), Sym("long")),
						Seq(Str("2"), Sym("short")),
						Seq(Str("2"), Sym("long")),
					))
					g.Define("short", cloneRule(tc.short))
					g.Define("long", Prec(5, Seq(Str("a"), Sym("_tail"))))
					g.Define("_tail", Seq(Str("b"), Str("c"), Str("e"), Str("x")))
					g.SetInline("_tail")
					return g
				}
				ng, err := Normalize(build())
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				gap, plain := false, 0
				for i := range ng.Productions {
					prod := &ng.Productions[i]
					switch ng.Symbols[prod.LHS].Name {
					case "long":
						gap = gap || prod.inlineSpliceGapAt(3)
						if prod.precPlain {
							plain++
						}
					case "short":
						if prod.precPlain {
							plain++
						}
					}
				}
				if !gap || plain != 2 {
					t.Fatalf("gap in long = %v, precPlain productions of short and long = %d, want a gap and 2", gap, plain)
				}

				legacyLang, err := GenerateLanguage(build())
				if err != nil {
					t.Fatalf("GenerateLanguage(legacy): %v", err)
				}
				tsGrammar := build()
				tsGrammar.TableBuilder = TableBuilderTreeSitter
				tsLang, err := GenerateLanguage(tsGrammar)
				if err != nil {
					t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
				}
				for src, want := range map[string]string{"2abcex": "(source_file (long))", "1abcex": "(source_file (long))", "2abc": "(source_file (short))"} {
					legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("legacy Parse(%q): %v", src, err)
					}
					got := legacyTree.RootNode().SExpr(legacyLang)
					if got != want || legacyTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
					}
					legacyTree.Release()
					if src == "1abcex" {
						// Not valid for the tree-sitter builder, which
						// reduces short after "1".
						continue
					}
					tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
					if err != nil {
						t.Fatalf("ts Parse(%q): %v", src, err)
					}
					ref := tsTree.RootNode().SExpr(tsLang)
					if ref != want || tsTree.RootNode().HasError() {
						t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
					}
					tsTree.Release()
				}
			})
		}
	})

	t.Run("a_filtered_reduce_leaves_the_conflict_to_the_older_resolution", func(t *testing.T) {
		// After "p" "q" the lookahead "e" has two reduces, long -> p q and
		// other -> p q, and the shift of long -> p q . e z at a gap. This
		// builder ranks the named precedence x of the first reduce above
		// the rule other of the second, because it compares positions
		// across all precedence lists, and removes the second reduce
		// (highestStaticReducePrecedenceTie). The tree-sitter builder
		// compares only within one list, finds the reduces equal, keeps
		// both, and with them the shift: the declared conflict keeps all
		// three actions. Judged against the surviving reduce alone, the
		// item at the gap ties a right-associative reduce and the rule
		// says "shift", which drops the parse of "pqe". The rule is
		// therefore not asked when the lookahead had more than one reduce,
		// and the conflict resolves as it did before gaps were recorded.
		//
		// "pqez" and "pqek" are valid for the tree-sitter builder. This
		// builder rejects them, before and after this change: it has
		// removed the second reduce and resolves the rest to one action.
		build := func() *Grammar {
			g := NewGrammar("filtered_reduce")
			g.Define("source_file", Choice(
				Seq(Sym("long"), Str("e")),
				Seq(Sym("other"), Str("e"), Str("k")),
				Sym("long"),
			))
			g.Define("long", Choice(
				PrecRightNamed("x", Seq(Str("p"), Str("q"))),
				Prec(-1, Seq(Str("p"), Sym("_tail"))),
			))
			g.Define("_tail", Seq(Str("q"), Str("e"), Str("z")))
			g.Define("other", Seq(Str("p"), Str("q")))
			g.SetInline("_tail")
			g.SetConflicts([]string{"long", "other"})
			g.Precedences = [][]PrecEntry{
				{{Name: "x"}, {Name: "w"}},
				{{IsSymbol: true, Name: "other"}},
			}
			return g
		}
		ng, err := Normalize(build())
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		gap, plain := false, 0
		for i := range ng.Productions {
			prod := &ng.Productions[i]
			switch ng.Symbols[prod.LHS].Name {
			case "long":
				gap = gap || prod.inlineSpliceGapAt(2)
				if prod.precPlain {
					plain++
				}
			case "other":
				if prod.precPlain {
					plain++
				}
			}
		}
		if !gap || plain != 3 {
			t.Fatalf("gap in long = %v, precPlain productions of long and other = %d, want a gap and 3", gap, plain)
		}
		legacyLang, err := GenerateLanguage(build())
		if err != nil {
			t.Fatalf("GenerateLanguage(legacy): %v", err)
		}
		tsGrammar := build()
		tsGrammar.TableBuilder = TableBuilderTreeSitter
		tsLang, err := GenerateLanguage(tsGrammar)
		if err != nil {
			t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
		}
		for src, want := range map[string]string{"pqe": "(source_file (long))", "pq": "(source_file (long))"} {
			legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("legacy Parse(%q): %v", src, err)
			}
			tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("ts Parse(%q): %v", src, err)
			}
			got := legacyTree.RootNode().SExpr(legacyLang)
			ref := tsTree.RootNode().SExpr(tsLang)
			if ref != want || tsTree.RootNode().HasError() {
				t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
			}
			if got != want || legacyTree.RootNode().HasError() {
				t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
			}
			legacyTree.Release()
			tsTree.Release()
		}
	})

	t.Run("a_nonterminal_extra_leaves_conflicts_to_the_older_resolution", func(t *testing.T) {
		// ext is a nonterminal extra and is also used as an ordinary rule.
		// This builder builds the shift of ext -> p q . e w as an extra
		// shift and, where it meets the shift of long -> p q . e x at the
		// gap, drops its conflict contributor (LRTables.addAction). The
		// tree-sitter builder compares both items: the one at the gap is
		// above the reduce of long -> p q at -1, the one of ext at -5 is
		// below, and the declared conflict keeps the shift and the reduce.
		// With the item of ext missing, the rule for conflicts at a gap
		// would say "shift" and drop the parse of "pqe". It is therefore
		// not asked in a grammar with a nonterminal extra.
		build := func() *Grammar {
			g := NewGrammar("nonterminal_extra")
			g.Define("source_file", Choice(Seq(Sym("long"), Str("e")), Sym("long"), Sym("ext")))
			g.Define("long", Choice(
				Prec(-1, Seq(Str("p"), Str("q"))),
				Prec(-1, Seq(Str("p"), Sym("_tail"))),
			))
			g.Define("_tail", Seq(Str("q"), Str("e"), Str("x")))
			g.Define("ext", Prec(-5, Seq(Str("p"), Str("q"), Str("e"), Str("w"))))
			g.SetInline("_tail")
			g.SetExtras(Pat(`\s`), Sym("ext"))
			g.SetConflicts([]string{"ext", "long"})
			return g
		}
		ng, err := Normalize(build())
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		gap, extra := false, false
		for i := range ng.Productions {
			prod := &ng.Productions[i]
			name := ng.Symbols[prod.LHS].Name
			gap = gap || (name == "long" && prod.inlineSpliceGapAt(2))
			extra = extra || (name == "ext" && prod.IsExtra)
			if prod.precPlain {
				t.Fatalf("%s -> %v is precPlain in a grammar with a nonterminal extra", name, prod.RHS)
			}
		}
		if !gap || !extra {
			t.Fatalf("gap in long = %v, ext is an extra = %v, want both", gap, extra)
		}
		legacyLang, err := GenerateLanguage(build())
		if err != nil {
			t.Fatalf("GenerateLanguage(legacy): %v", err)
		}
		tsGrammar := build()
		tsGrammar.TableBuilder = TableBuilderTreeSitter
		tsLang, err := GenerateLanguage(tsGrammar)
		if err != nil {
			t.Fatalf("GenerateLanguage(tree-sitter): %v", err)
		}
		for src, want := range map[string]string{"pqe": "(source_file (long))", "pqex": "(source_file (long))", "pq": "(source_file (long))"} {
			legacyTree, err := gotreesitter.NewParser(legacyLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("legacy Parse(%q): %v", src, err)
			}
			tsTree, err := gotreesitter.NewParser(tsLang).Parse([]byte(src))
			if err != nil {
				t.Fatalf("ts Parse(%q): %v", src, err)
			}
			got := legacyTree.RootNode().SExpr(legacyLang)
			ref := tsTree.RootNode().SExpr(tsLang)
			if ref != want || tsTree.RootNode().HasError() {
				t.Fatalf("Parse(%q) tree-sitter builder = %s, want %s", src, ref, want)
			}
			if got != want || legacyTree.RootNode().HasError() {
				t.Fatalf("Parse(%q) default builder = %s, want %s", src, got, want)
			}
			legacyTree.Release()
			tsTree.Release()
		}
	})

	t.Run("an_external_lookahead_leaves_the_conflict_to_the_older_resolution", func(t *testing.T) {
		// The reduce short -> p q is right-associative at 0. The shift is
		// of long -> p q . e x at a gap, in a production with -1. The rule
		// for conflicts at a gap ties the two and keeps the shift; the older
		// comparison reads the -1 of the production and reduces. On a token
		// of the external scanner the rule is not asked: this builder adds
		// and removes reduce lookaheads on such tokens by its own rules, so
		// the reduces of that lookahead need not be the ones that
		// tree-sitter has.
		build := func(external bool) *NormalizedGrammar {
			ng := &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: "e", Kind: SymbolTerminal},
					{Name: "short", Kind: SymbolNonterminal, Visible: true, Named: true},
					{Name: "long", Kind: SymbolNonterminal, Visible: true, Named: true},
				},
				Productions: []Production{
					{LHS: 1, RHS: []int{0, 0}, HasExplicitPrec: true, Assoc: AssocRight, precPlain: true},
					{LHS: 2, RHS: []int{0, 0, 0, 0}, Prec: -1, HasExplicitPrec: true, spliceGaps: []bool{false, false, true, true}, precPlain: true},
				},
			}
			if external {
				ng.ExternalSymbols = []int{0}
			}
			return ng
		}
		for _, tc := range []struct {
			name     string
			external bool
			want     lrActionKind
		}{
			{"ordinary_token_keeps_the_shift", false, lrShift},
			{"external_token_resolves_as_before", true, lrReduce},
		} {
			ng := build(tc.external)
			shift := lrAction{kind: lrShift, state: 7, lhsSym: 2, prec: -1, hasPrec: true}
			shift.addConflictContributorFromProduction(&ng.Productions[1], 2)
			if len(shift.conflictContributors) != 1 || !shift.conflictContributors[0].spliceGap || !shift.conflictContributors[0].precPlain {
				t.Fatalf("%s: contributors = %+v, want one at a gap with precPlain", tc.name, shift.conflictContributors)
			}
			reduce := lrAction{kind: lrReduce, prodIdx: 0, hasPrec: true, assoc: AssocRight, lhsSym: 1}
			got, err := resolveActionConflict(0, []lrAction{shift, reduce}, ng)
			if err != nil {
				t.Fatalf("%s: resolveActionConflict: %v", tc.name, err)
			}
			if len(got) != 1 || got[0].kind != tc.want {
				t.Fatalf("%s: resolved to %+v, want one action of kind %d", tc.name, got, tc.want)
			}
		}
	})

	t.Run("copies_of_a_spliced_step_are_separate_splices", func(t *testing.T) {
		// A pass that copies a rule body copies its splice ids with it. Two
		// copies side by side are two splices, so there is no gap between
		// them: not for a hidden-rule alternative that is copied to two
		// adjacent references, and not for a repeat body that is written out
		// twice.
		noGaps := func(t *testing.T, g *Grammar, wantProductions ...string) {
			t.Helper()
			ng, err := Normalize(g)
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			seen := map[string]bool{}
			for _, prod := range ng.Productions {
				var names []string
				for _, sym := range prod.RHS {
					names = append(names, ng.Symbols[sym].Name)
				}
				text := ng.Symbols[prod.LHS].Name + " -> " + strings.Join(names, " ")
				seen[text] = true
				if prod.spliceGaps != nil {
					t.Fatalf("%s: spliceGaps = %v, want none", text, prod.spliceGaps)
				}
			}
			for _, want := range wantProductions {
				if !seen[want] {
					t.Fatalf("no production %q", want)
				}
			}
		}

		t.Run("hidden_rule_alternative_at_adjacent_references", func(t *testing.T) {
			// _one is inline and has one step, so atom takes the place of
			// _one in _wrap without a gap. Hidden-rule flattening then copies
			// that atom to both references of _wrap in long. The item
			// long -> p atom . atom entry keeps the wrapper's -1, and the
			// reduce of short (0) wins on "a".
			build := func() *Grammar {
				g := NewGrammar("hidden_rule_copies")
				g.Define("source_file", Choice(Seq(Sym("short"), Sym("atom")), Sym("long")))
				g.Define("short", PrecRight(0, Seq(Str("p"), Sym("atom"))))
				g.Define("long", Prec(-1, Seq(Str("p"), Sym("_wrap"), Sym("_wrap"), Sym("entry"))))
				g.Define("_wrap", Choice(Sym("_one"), Seq(Str("z"), Str("z"))))
				g.Define("_one", Sym("atom"))
				g.Define("atom", Str("a"))
				g.Define("entry", Choice(Str("e"), Seq(Sym("entry"), Str("x"))))
				g.SetInline("_one")
				return g
			}
			noGaps(t, build(), "long -> p atom atom entry")

			lang, err := GenerateLanguage(build())
			if err != nil {
				t.Fatalf("GenerateLanguage: %v", err)
			}
			tree, err := gotreesitter.NewParser(lang).Parse([]byte("paa"))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			defer tree.Release()
			const want = "(source_file (short (atom)) (atom))"
			if got := tree.RootNode().SExpr(lang); got != want || tree.RootNode().HasError() {
				t.Fatalf("Parse(\"paa\") = %s, want %s", got, want)
			}
		})

		t.Run("top_level_repeat_body", func(t *testing.T) {
			// _xs -> x | x x | _xs x, and each x is one step of its own
			// splice of _x.
			g := NewGrammar("top_level_repeat_copies")
			g.Define("source_file", Sym("_xs"))
			g.Define("_xs", Prec(-1, Repeat1(Sym("_x"))))
			g.Define("_x", Choice(Str("a"), Str("b")))
			g.SetInline("_x")
			noGaps(t, g, "_xs -> a b", "_xs -> a a", "_xs -> b a")
		})

		t.Run("repeat_helper_body", func(t *testing.T) {
			// The helper of the repeat is list_repeat1 -> list_repeat1 x | x x.
			g := NewGrammar("repeat_helper_copies")
			g.Define("source_file", Sym("list"))
			g.Define("list", Prec(-1, Seq(Str("p"), Repeat(Sym("_x")), Str("e"))))
			g.Define("_x", Choice(Str("a"), Str("b")))
			g.SetInline("_x")
			noGaps(t, g, "list_repeat1 -> a b", "list_repeat1 -> a a", "list -> p a e")
		})

		// The gap inside each copy stays: q and r are two steps of one
		// splice in both copies, and r of the first copy is not followed by
		// a step of its own splice.
		twoStepCopies := func(t *testing.T, g *Grammar) {
			t.Helper()
			ng, err := Normalize(g)
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			found := false
			for _, prod := range ng.Productions {
				if ng.Symbols[prod.LHS].Name != "_ys" || len(prod.RHS) != 4 {
					continue
				}
				found = true
				if want := []bool{false, true, false, true}; !reflect.DeepEqual(prod.spliceGaps, want) {
					t.Fatalf("_ys -> q r q r: spliceGaps = %v, want %v", prod.spliceGaps, want)
				}
			}
			if !found {
				t.Fatal("no production _ys -> q r q r")
			}
		}

		t.Run("copy_of_a_two_step_splice_keeps_its_gap", func(t *testing.T) {
			g := NewGrammar("two_step_copies")
			g.Define("source_file", Sym("_ys"))
			g.Define("_ys", Prec(-1, Repeat1(Sym("_y"))))
			g.Define("_y", Seq(Str("q"), Str("r")))
			g.SetInline("_y")
			twoStepCopies(t, g)
		})

		t.Run("wrapper_above_a_repeat_in_the_inline_body_keeps_the_gap", func(t *testing.T) {
			// The wrapper is written in the inlined body, above the repeat.
			// The tree-sitter builder moves the repeated steps to an
			// auxiliary rule that the wrapper does not reach, so the wrapper
			// is not the precedence of the dot between q and r.
			g := NewGrammar("wrapped_repeat_body")
			g.Define("source_file", Sym("_ys"))
			g.Define("_ys", Sym("_body"))
			g.Define("_body", Prec(-1, Repeat1(Seq(Str("q"), Str("r")))))
			g.SetInline("_body")
			twoStepCopies(t, g)
		})
	})

	t.Run("item_at_a_splice_gap_is_marked", func(t *testing.T) {
		// A gap counts only where it is and only when the production has a
		// precedence to lose: no precedence compares as integer 0.
		prod := Production{LHS: 2, RHS: []int{0, 0, 0}, Prec: -1, HasExplicitPrec: true, spliceGaps: []bool{false, false, true}}
		for dot, want := range []bool{false, false, true, false, false} {
			if got := prod.inlineSpliceGapAt(dot); got != want {
				t.Fatalf("inlineSpliceGapAt(%d) = %v, want %v", dot, got, want)
			}
		}
		named := prod
		named.Prec, named.PrecIsNamed = 0, true
		if !named.inlineSpliceGapAt(2) {
			t.Fatal("a named precedence has a gap at the spliced dot")
		}
		none := prod
		none.Prec, none.HasExplicitPrec = 0, false
		if none.inlineSpliceGapAt(2) {
			t.Fatal("a production without a precedence has no gap")
		}

		contributorAt := func(prod *Production, dot int) lrShiftContributor {
			var act lrAction
			act.kind = lrShift
			act.addConflictContributorFromProduction(prod, dot)
			if len(act.conflictContributors) != 1 {
				t.Fatalf("contributors = %d, want 1", len(act.conflictContributors))
			}
			return act.conflictContributors[0]
		}
		left := prod
		left.Assoc = AssocLeft
		if got, want := contributorAt(&left, 1), (lrShiftContributor{lhsSym: 2, prec: -1, hasPrec: true, assoc: AssocLeft}); got != want {
			t.Fatalf("contributor at dot 1 = %+v, want %+v: the step before it is not spliced", got, want)
		}
		// The contributor keeps the precedence of the production, which
		// every comparison of one number per shift reads as before. The
		// mark tells the rule for conflicts at a gap that the item has none.
		if got, want := contributorAt(&left, 2), (lrShiftContributor{lhsSym: 2, prec: -1, hasPrec: true, assoc: AssocLeft, spliceGap: true}); got != want {
			t.Fatalf("contributor at dot 2 = %+v, want %+v: the production's precedence and the gap mark", got, want)
		}
		// One step of a PrecInline production has a precedence of its own,
		// and it may be the spliced one: the scalar stays, marked as unknown.
		inline := left
		inline.PrecInline = true
		if got, want := contributorAt(&inline, 2), (lrShiftContributor{lhsSym: 2, prec: -1, hasPrec: true, precInline: true, assoc: AssocLeft}); got != want {
			t.Fatalf("contributor of a PrecInline production at dot 2 = %+v, want %+v", got, want)
		}
	})

	t.Run("deduplicate_records_where_merged_productions_disagree", func(t *testing.T) {
		// A production that stands for several duplicates has a gap wherever
		// one of them has one. Where they disagree the gap is mixed: the
		// production stands for an item with its precedence and for one
		// without.
		plain := Production{LHS: 2, RHS: []int{0, 0, 0}, Prec: -1, HasExplicitPrec: true, Assoc: AssocLeft}
		spliced := plain
		spliced.spliceGaps = []bool{false, false, true}
		for _, order := range [][]Production{{plain, spliced}, {spliced, plain}} {
			got := deduplicateProductions(order)
			if len(got) != 1 || !reflect.DeepEqual(got[0].spliceGaps, []bool{false, false, true}) || !reflect.DeepEqual(got[0].spliceGapMixed, []bool{false, false, true}) {
				t.Fatalf("deduplicateProductions = %+v, want one production with a mixed gap at dot 2", got)
			}
			if got[0].inlineSpliceGapMixedAt(1) || !got[0].inlineSpliceGapMixedAt(2) {
				t.Fatalf("inlineSpliceGapMixedAt = %v, %v, want false, true", got[0].inlineSpliceGapMixedAt(1), got[0].inlineSpliceGapMixedAt(2))
			}
			var act lrAction
			act.kind = lrShift
			act.addConflictContributorFromProduction(&got[0], 2)
			want := []lrShiftContributor{{lhsSym: 2, prec: -1, hasPrec: true, assoc: AssocLeft, spliceGap: true, spliceGapMixed: true}}
			if !reflect.DeepEqual(act.conflictContributors, want) {
				t.Fatalf("contributors at the mixed gap = %+v, want %+v", act.conflictContributors, want)
			}
		}
		same := spliced
		same.spliceGaps = []bool{false, false, true}
		if got := deduplicateProductions([]Production{spliced, same}); len(got) != 1 || !reflect.DeepEqual(got[0].spliceGaps, []bool{false, false, true}) || got[0].spliceGapMixed != nil {
			t.Fatalf("deduplicateProductions = %+v, want one production with a gap at dot 2 that is not mixed", got)
		}
		other := plain
		other.spliceGaps = []bool{false, true, false}
		got := deduplicateProductions([]Production{spliced, other, plain})
		if len(got) != 1 || !reflect.DeepEqual(got[0].spliceGaps, []bool{false, true, true}) || !reflect.DeepEqual(got[0].spliceGapMixed, []bool{false, true, true}) {
			t.Fatalf("deduplicateProductions = %+v, want mixed gaps at dots 1 and 2", got)
		}
		if !reflect.DeepEqual(spliced.spliceGaps, []bool{false, false, true}) || spliced.spliceGapMixed != nil {
			t.Fatalf("merge changed the input: %v %v", spliced.spliceGaps, spliced.spliceGapMixed)
		}
		var act lrAction
		act.kind = lrShift
		act.addConflictContributorFromProduction(&spliced, 2)
		if want := []lrShiftContributor{{lhsSym: 2, prec: -1, hasPrec: true, assoc: AssocLeft, spliceGap: true}}; !reflect.DeepEqual(act.conflictContributors, want) {
			t.Fatalf("contributors at a gap that is not mixed = %+v, want %+v", act.conflictContributors, want)
		}
	})

	t.Run("conflict_with_an_item_at_a_splice_gap", func(t *testing.T) {
		// spliceGapAdvancedPrecedence is the rule of the tree-sitter builder
		// for the advanced items of a conflict, ties included. The item at
		// the gap is compared without a precedence, whatever its production
		// has (9 below). spliceGapConflictPreference is the gate in front
		// of it: it passes the answer on only when an item at a gap takes
		// part, every production is one whose precedence this builder and
		// tree-sitter compute alike, and the answer is the shift. A reduce
		// answer is not passed on: this builder merges states that
		// tree-sitter keeps apart, so a reduce that is right in one context
		// can drop a parse in another, while keeping the shift is right in
		// every context. Where the gate gives no answer the conflict
		// resolves as it did before gaps were recorded.
		ngFor := func(reducePrec int, assoc Assoc) *NormalizedGrammar {
			return &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: "e", Kind: SymbolTerminal},
					{Name: "short", Kind: SymbolNonterminal, Visible: true, Named: true},
					{Name: "long", Kind: SymbolNonterminal, Visible: true, Named: true},
				},
				Productions: []Production{{LHS: 1, RHS: []int{0, 0}, Prec: reducePrec, Assoc: assoc, precPlain: true}},
			}
		}
		decide := func(reducePrec int, assoc Assoc, contributors ...lrShiftContributor) string {
			shift := lrAction{kind: lrShift, state: 7, lhsSym: 2, conflictContributors: contributors}
			reduce := lrAction{kind: lrReduce, prodIdx: 0, lhsSym: 1}
			ng := ngFor(reducePrec, assoc)
			preferred, ok := spliceGapAdvancedPrecedence(shift, reduce, &ng.Productions[0], ng)
			switch {
			case !ok:
				return "none"
			case len(preferred) == 1 && preferred[0].kind == lrReduce:
				return "reduce"
			case len(preferred) == 1 && preferred[0].kind == lrShift:
				return "shift"
			}
			return "other"
		}
		// gap is the item at a gap alone, in a production with the
		// precedence 9, which the item does not have; twins is a production
		// that also stands for an item with its precedence.
		gap := []lrShiftContributor{{lhsSym: 2, prec: 9, hasPrec: true, spliceGap: true, precPlain: true}}
		twins := func(prec int) []lrShiftContributor {
			return []lrShiftContributor{{lhsSym: 2, prec: prec, hasPrec: true, spliceGap: true, spliceGapMixed: true, precPlain: true}}
		}
		other := func(prec int) lrShiftContributor {
			return lrShiftContributor{lhsSym: 3, prec: prec, hasPrec: prec != 0, precPlain: true}
		}
		with := func(items []lrShiftContributor, more ...lrShiftContributor) []lrShiftContributor {
			return append(append([]lrShiftContributor{}, items...), more...)
		}
		for _, tc := range []struct {
			name         string
			reducePrec   int
			assoc        Assoc
			contributors []lrShiftContributor
			want         string
		}{
			// Every item ties.
			{"gap_ties_left_assoc_reduce", 0, AssocLeft, gap, "reduce"},
			{"gap_ties_right_assoc_reduce", 0, AssocRight, gap, "shift"},
			{"gap_ties_reduce_without_assoc", 0, AssocNone, gap, "none"},
			{"gap_and_another_item_tie_left_assoc", 0, AssocLeft, with(gap, other(0)), "reduce"},
			{"gap_and_another_item_tie_right_assoc", 0, AssocRight, with(gap, other(0)), "shift"},
			{"gap_and_another_item_tie_without_assoc", 0, AssocNone, with(gap, other(0)), "none"},
			// One item ties and the other is lower.
			{"gap_ties_and_twin_is_lower", 0, AssocNone, twins(-1), "reduce"},
			{"gap_ties_and_twin_is_lower_left_assoc", 0, AssocLeft, twins(-1), "reduce"},
			{"gap_ties_and_twin_is_lower_right_assoc", 0, AssocRight, twins(-1), "shift"},
			{"twin_ties_and_gap_is_lower", 5, AssocNone, twins(5), "reduce"},
			{"twin_ties_and_gap_is_lower_left_assoc", 5, AssocLeft, twins(5), "reduce"},
			{"twin_ties_and_gap_is_lower_right_assoc", 5, AssocRight, twins(5), "shift"},
			{"another_item_ties_and_gap_is_lower", 5, AssocNone, with(gap, other(5)), "reduce"},
			{"another_item_ties_and_gap_is_lower_left_assoc", 5, AssocLeft, with(gap, other(5)), "reduce"},
			{"another_item_ties_and_gap_is_lower_right_assoc", 5, AssocRight, with(gap, other(5)), "shift"},
			{"gap_ties_and_another_item_is_lower", 0, AssocLeft, with(gap, other(-3)), "reduce"},
			{"gap_ties_and_another_item_is_lower_right_assoc", 0, AssocRight, with(gap, other(-3)), "shift"},
			// One item ties and the other is higher.
			{"gap_ties_and_twin_is_higher", 0, AssocNone, twins(5), "shift"},
			{"gap_ties_and_twin_is_higher_left_assoc", 0, AssocLeft, twins(5), "shift"},
			{"twin_ties_and_gap_is_higher", -1, AssocNone, twins(-1), "shift"},
			{"twin_ties_and_gap_is_higher_left_assoc", -1, AssocLeft, twins(-1), "shift"},
			{"gap_ties_and_another_item_is_higher", 0, AssocLeft, with(gap, other(4)), "shift"},
			// No tie.
			{"both_lower", 7, AssocNone, twins(5), "reduce"},
			{"both_lower_right_assoc", 7, AssocRight, twins(5), "reduce"},
			{"both_higher", -2, AssocNone, twins(-1), "shift"},
			{"one_lower_one_higher", 3, AssocNone, twins(5), "none"},
			{"gap_is_lower_and_another_item_is_higher", 5, AssocRight, with(gap, other(9)), "none"},
		} {
			if got := decide(tc.reducePrec, tc.assoc, tc.contributors...); got != tc.want {
				t.Errorf("%s: spliceGapAdvancedPrecedence = %s, want %s", tc.name, got, tc.want)
			}
			// The answer does not depend on the order of the items.
			reversed := make([]lrShiftContributor, 0, len(tc.contributors))
			for i := len(tc.contributors) - 1; i >= 0; i-- {
				reversed = append(reversed, tc.contributors[i])
			}
			if got := decide(tc.reducePrec, tc.assoc, reversed...); got != tc.want {
				t.Errorf("%s, items reversed: spliceGapAdvancedPrecedence = %s, want %s", tc.name, got, tc.want)
			}
		}

		// The older preference does not read the marks: it compares the
		// production's precedence, as it did before gaps were recorded, and
		// answers only for a strict difference.
		older := func(reducePrec int, contributors ...lrShiftContributor) string {
			shift := lrAction{kind: lrShift, state: 7, lhsSym: 2, conflictContributors: contributors}
			reduce := lrAction{kind: lrReduce, prodIdx: 0, lhsSym: 1}
			preferred, ok := preferredAdvancedShiftPrecedence([]lrAction{shift}, []lrAction{reduce}, ngFor(reducePrec, AssocNone))
			switch {
			case !ok:
				return "none"
			case len(preferred) == 1 && preferred[0].kind == lrReduce:
				return "reduce"
			}
			return "shift"
		}
		if got := older(0, gap...); got != "shift" {
			t.Errorf("older preference with the production's 9 against a reduce at 0 = %s, want shift", got)
		}
		if got := older(9, gap...); got != "none" {
			t.Errorf("older preference at a tie of the production's 9 = %s, want none", got)
		}
		if got := older(0, twins(-1)...); got != "reduce" {
			t.Errorf("older preference with the production's -1 against a reduce at 0 = %s, want reduce", got)
		}

		// The gate.
		gate := func(reducePrec int, assoc Assoc, reducePlain bool, contributors ...lrShiftContributor) string {
			ng := ngFor(reducePrec, assoc)
			ng.Productions[0].precPlain = reducePlain
			shift := lrAction{kind: lrShift, state: 7, lhsSym: 2, conflictContributors: contributors}
			reduce := lrAction{kind: lrReduce, prodIdx: 0, lhsSym: 1}
			preferred, ok := spliceGapConflictPreference([]lrAction{shift}, []lrAction{reduce}, ng)
			switch {
			case !ok:
				return "none"
			case len(preferred) == 1 && preferred[0].kind == lrShift:
				return "shift"
			}
			return "other"
		}
		stepLevel := lrShiftContributor{lhsSym: 3, prec: 7, hasPrec: true, precInline: true, precPlain: true}
		notPlain := lrShiftContributor{lhsSym: 3, prec: 7, hasPrec: true}
		for _, tc := range []struct {
			name         string
			reducePrec   int
			assoc        Assoc
			reducePlain  bool
			contributors []lrShiftContributor
			want         string
		}{
			// A shift answer passes.
			{"shift_on_a_right_assoc_tie", 0, AssocRight, true, gap, "shift"},
			{"shift_above_the_reduce", -2, AssocNone, true, gap, "shift"},
			{"shift_with_another_item_above", 0, AssocLeft, true, with(gap, other(4)), "shift"},
			{"shift_on_a_right_assoc_tie_with_a_lower_twin", 0, AssocRight, true, twins(-1), "shift"},
			// A reduce answer does not.
			{"reduce_on_a_left_assoc_tie_is_not_passed_on", 0, AssocLeft, true, gap, "none"},
			{"reduce_above_the_gap_is_not_passed_on", 1, AssocNone, true, gap, "none"},
			{"reduce_above_both_items_is_not_passed_on", 7, AssocRight, true, twins(5), "none"},
			// No answer from the rule.
			{"tie_without_assoc", 0, AssocNone, true, gap, "none"},
			{"items_on_both_sides", 3, AssocNone, true, twins(5), "none"},
			// No item at a gap, whatever the rule would say.
			{"no_gap_tie", 0, AssocRight, true, []lrShiftContributor{{lhsSym: 2, precPlain: true}}, "none"},
			{"no_gap_higher", -1, AssocLeft, true, []lrShiftContributor{{lhsSym: 2, precPlain: true}, other(3)}, "none"},
			// A production with a step-level precedence, or of a rule
			// outside the allow-list, on either side.
			{"step_level_precedence", 0, AssocRight, true, with(gap, stepLevel), "none"},
			{"item_outside_the_allow_list", 0, AssocRight, true, with(gap, notPlain), "none"},
			{"gap_item_outside_the_allow_list", 0, AssocRight, true, []lrShiftContributor{{lhsSym: 2, prec: 9, hasPrec: true, spliceGap: true}}, "none"},
			{"reduce_outside_the_allow_list", 0, AssocRight, false, gap, "none"},
		} {
			if got := gate(tc.reducePrec, tc.assoc, tc.reducePlain, tc.contributors...); got != tc.want {
				t.Errorf("%s: spliceGapConflictPreference = %s, want %s", tc.name, got, tc.want)
			}
			reversed := make([]lrShiftContributor, 0, len(tc.contributors))
			for i := len(tc.contributors) - 1; i >= 0; i-- {
				reversed = append(reversed, tc.contributors[i])
			}
			if got := gate(tc.reducePrec, tc.assoc, tc.reducePlain, reversed...); got != tc.want {
				t.Errorf("%s, items reversed: spliceGapConflictPreference = %s, want %s", tc.name, got, tc.want)
			}
		}
	})

	t.Run("item_and_reduce_compare_as_in_tree_sitter", func(t *testing.T) {
		// compareAdvancedItemWithReduce is the comparison that the
		// tree-sitter builder makes between an advanced item and a reduce
		// (internal/tablebuild/conflict.go comparePrecedence). Numbers
		// compare when neither side is named and one number is not zero.
		// Every other pair is ordered only by the precedence lists.
		rule := func(name string) PrecEntry { return PrecEntry{IsSymbol: true, Name: name} }
		named := func(name string) PrecEntry { return PrecEntry{Name: name} }
		// Normalization would number the names top, mid and low 2, 1, 0.
		numbers := map[string]int{"top": 2, "mid": 1, "low": 0}
		ngWith := func(lists [][]PrecEntry) *NormalizedGrammar {
			return &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: "e", Kind: SymbolTerminal},
					{Name: "short", Kind: SymbolNonterminal, Visible: true, Named: true},
					{Name: "long", Kind: SymbolNonterminal, Visible: true, Named: true},
					{Name: "other", Kind: SymbolNonterminal, Visible: true, Named: true},
				},
				precedenceOrderings:  lists,
				namedPrecedenceNames: map[int]string{2: "top", 1: "mid", 0: "low"},
			}
		}
		// side is a precedence: a number, or a name when name is set.
		type side struct {
			number int
			name   string
		}
		num := func(n int) side { return side{number: n} }
		nam := func(name string) side { return side{name: name} }
		const short, long = 1, 2
		for _, tc := range []struct {
			name    string
			item    side
			itemLHS int
			reduce  side
			lists   [][]PrecEntry
			want    int
		}{
			// Numbers.
			{"lower_number", num(-1), long, num(0), nil, -1},
			{"higher_number", num(5), long, num(0), nil, 1},
			{"no_precedence_below_a_number", num(0), long, num(5), nil, -1},
			{"equal_numbers", num(5), long, num(5), nil, 0},
			{"equal_numbers_do_not_read_the_lists", num(5), long, num(5), [][]PrecEntry{{rule("long"), rule("short")}}, 0},
			{"number_decides_before_the_rule_order", num(0), long, num(5), [][]PrecEntry{{rule("long"), rule("short")}}, -1},
			// Neither side has a number that is not zero: the rules.
			{"no_lists", num(0), long, num(0), nil, 0},
			{"rule_of_the_item_below", num(0), long, num(0), [][]PrecEntry{{rule("short"), rule("long")}}, -1},
			{"rule_of_the_item_above", num(0), long, num(0), [][]PrecEntry{{rule("long"), rule("short")}}, 1},
			{"item_of_the_reduced_rule", num(0), short, num(0), [][]PrecEntry{{rule("long"), rule("short")}}, 0},
			{"order_of_other_rules", num(0), long, num(0), [][]PrecEntry{{rule("short"), rule("other")}}, 0},
			{"second_list_orders_the_rules", num(0), long, num(0), [][]PrecEntry{{rule("short"), rule("other")}, {rule("long"), rule("short")}}, 1},
			// Names.
			{"higher_name", nam("top"), long, nam("mid"), [][]PrecEntry{{named("top"), named("mid"), named("low")}}, 1},
			{"lower_name", nam("low"), long, nam("mid"), [][]PrecEntry{{named("top"), named("mid"), named("low")}}, -1},
			{"same_name", nam("mid"), long, nam("mid"), [][]PrecEntry{{named("top"), named("mid"), named("low")}}, 0},
			{"names_of_different_lists", nam("top"), long, nam("mid"), [][]PrecEntry{{named("top")}, {named("mid"), named("low")}}, 0},
			// A name and no precedence: only a rule entry orders them.
			{"no_precedence_and_a_name", num(0), long, nam("mid"), [][]PrecEntry{{named("top"), named("mid"), named("low")}}, 0},
			{"rule_of_the_item_above_the_name", num(0), long, nam("mid"), [][]PrecEntry{{rule("long"), named("top"), named("mid")}}, 1},
			{"rule_of_the_item_below_the_name", num(0), long, nam("mid"), [][]PrecEntry{{named("mid"), rule("long")}}, -1},
			{"name_of_the_item_above_the_reduced_rule", nam("top"), long, num(0), [][]PrecEntry{{named("top"), rule("short")}}, 1},
			{"name_of_the_item_below_the_reduced_rule", nam("top"), long, num(0), [][]PrecEntry{{rule("short"), named("top")}}, -1},
			// A name and a number that is not zero do not compare as
			// numbers, although normalization gave the name a number.
			{"name_and_a_number", nam("top"), long, num(1), [][]PrecEntry{{named("top"), named("mid"), named("low")}}, 0},
			{"number_and_a_name", num(5), long, nam("mid"), [][]PrecEntry{{named("top"), named("mid"), named("low")}}, 0},
			{"name_and_a_number_with_rule_order", nam("top"), long, num(1), [][]PrecEntry{{rule("short"), named("top")}}, -1},
			// An entry that stands for both sides counts for the item.
			{"shared_name_then_the_reduced_rule", nam("mid"), long, nam("mid"), [][]PrecEntry{{named("mid"), rule("short")}}, 1},
			{"reduced_rule_then_the_shared_name", nam("mid"), long, nam("mid"), [][]PrecEntry{{rule("short"), named("mid")}}, -1},
		} {
			ng := ngWith(tc.lists)
			item := lrShiftContributor{lhsSym: tc.itemLHS, prec: tc.item.number, hasPrec: tc.item.number != 0}
			if tc.item.name != "" {
				item.prec, item.hasPrec, item.precIsNamed = numbers[tc.item.name], true, true
			}
			reduceProd := Production{LHS: short, RHS: []int{0, 0}, Prec: tc.reduce.number}
			if tc.reduce.name != "" {
				reduceProd.Prec, reduceProd.HasExplicitPrec, reduceProd.PrecIsNamed = numbers[tc.reduce.name], true, true
			}
			if got := compareAdvancedItemWithReduce(ng, item, &reduceProd); got != tc.want {
				t.Errorf("%s: compareAdvancedItemWithReduce = %d, want %d", tc.name, got, tc.want)
			}
		}

		// Normalization gives every declared name its own number, also
		// across lists, so the way back from a number to its name does not
		// depend on map order (namedPrecedenceNames).
		{
			g := NewGrammar("names_in_two_lists")
			g.Define("source_file", Choice(PrecNamed("a", Str("x")), PrecNamed("d", Str("y"))))
			g.Precedences = [][]PrecEntry{{named("a"), named("b"), rule("source_file")}, {named("c"), named("d"), named("a")}}
			ng, err := Normalize(g)
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			want := map[string]bool{"a": true, "b": true, "c": true, "d": true}
			if len(ng.namedPrecedenceNames) != len(want) {
				t.Fatalf("namedPrecedenceNames = %v, want one number for each of 4 names", ng.namedPrecedenceNames)
			}
			for number, name := range ng.namedPrecedenceNames {
				if !want[name] {
					t.Fatalf("namedPrecedenceNames[%d] = %q", number, name)
				}
				delete(want, name)
			}
		}

		// The rule uses the comparison: with the rule of the item above
		// the reduced rule in a list, a left-associative tie becomes a
		// shift. The gate gives no answer without an item at a gap.
		lists := [][]PrecEntry{{rule("long"), rule("short")}}
		for _, tc := range []struct {
			name      string
			lists     [][]PrecEntry
			spliceGap bool
			want      string
		}{
			{"left_assoc_reduce_below_the_gap_by_rule_order", lists, true, "shift"},
			{"left_assoc_tie_without_lists_is_a_reduce_and_not_passed_on", nil, true, "none"},
			{"rule_order_without_a_gap", lists, false, "none"},
		} {
			ng := ngWith(tc.lists)
			ng.Productions = []Production{{LHS: short, RHS: []int{0, 0}, Assoc: AssocLeft, precPlain: true}}
			shift := lrAction{kind: lrShift, state: 7, lhsSym: long, conflictContributors: []lrShiftContributor{{lhsSym: long, spliceGap: tc.spliceGap, precPlain: true}}}
			reduce := lrAction{kind: lrReduce, prodIdx: 0, lhsSym: short}
			got := "none"
			if preferred, ok := spliceGapConflictPreference([]lrAction{shift}, []lrAction{reduce}, ng); ok && len(preferred) == 1 {
				got = map[lrActionKind]string{lrReduce: "reduce", lrShift: "shift"}[preferred[0].kind]
			}
			if got != tc.want {
				t.Errorf("%s: spliceGapConflictPreference = %s, want %s", tc.name, got, tc.want)
			}
		}
	})

	t.Run("repeat_helper_reuse_keeps_spliced_bodies_apart", func(t *testing.T) {
		// one repeats an explicit body and two repeats the same symbols from
		// an inline rule. The item q . e has 5 in the helper of one and no
		// precedence in the helper of two, so the two must not share a
		// helper, whichever is defined first. three repeats the inline rule
		// like two and shares its helper.
		for _, order := range [][]string{{"one", "two", "three"}, {"three", "two", "one"}, {"two", "one", "three"}} {
			t.Run(strings.Join(order, "_"), func(t *testing.T) {
				g := NewGrammar("repeat_helper_reuse")
				g.Define("source_file", Choice(Sym("one"), Sym("two"), Sym("three")))
				for _, name := range order {
					switch name {
					case "one":
						g.Define("one", Seq(Str("x"), Repeat1(Prec(5, Seq(Str("q"), Str("e"))))))
					case "two":
						g.Define("two", Seq(Str("y"), Repeat1(Prec(5, Sym("_tail")))))
					case "three":
						g.Define("three", Seq(Str("z"), Repeat1(Prec(5, Sym("_tail")))))
					}
				}
				g.Define("_tail", Seq(Str("q"), Str("e")))
				g.SetInline("_tail")
				g.BinaryRepeatMode = true
				g.ReuseRepeatAuxForParents = []string{"one", "two", "three"}
				ng, err := Normalize(g)
				if err != nil {
					t.Fatalf("Normalize: %v", err)
				}
				var plain, spliced int
				for _, prod := range ng.Productions {
					if len(prod.RHS) != 2 || ng.Symbols[prod.RHS[0]].Name != "q" || ng.Symbols[prod.RHS[1]].Name != "e" {
						continue
					}
					if prod.Prec != 5 || prod.PrecInline {
						t.Fatalf("%s -> q e = %+v, want Prec 5 and not PrecInline", ng.Symbols[prod.LHS].Name, prod)
					}
					switch {
					case prod.spliceGaps == nil:
						plain++
					case reflect.DeepEqual(prod.spliceGaps, []bool{false, true}) && prod.spliceGapMixed == nil:
						spliced++
					default:
						t.Fatalf("%s -> q e: spliceGaps = %v, spliceGapMixed = %v", ng.Symbols[prod.LHS].Name, prod.spliceGaps, prod.spliceGapMixed)
					}
				}
				if plain != 1 || spliced != 1 {
					t.Fatalf("helpers with q e: %d without a gap and %d with one, want 1 and 1", plain, spliced)
				}
			})
		}
	})

	t.Run("inline_prec_contributor_does_not_prefer_reduce", func(t *testing.T) {
		// The conflict of the first subtest, where the advanced contributor's
		// -1 comes from a whole-rule wrapper and the reduce wins. With the
		// same -1 from an inline wrapper the precedence at the dot is not
		// known, so the 0/0 tie goes to the reduce's right associativity and
		// the parser shifts, as before the reduce preference was added.
		ng := &NormalizedGrammar{
			Symbols: []SymbolInfo{
				{Name: "integer", Kind: SymbolTerminal},
				{Name: "init_class", Kind: SymbolNonterminal, Visible: true, Named: true},
				{Name: "expr", Kind: SymbolNonterminal, Visible: true, Named: true},
				{Name: "constant", Kind: SymbolNonterminal, Visible: true, Named: true},
			},
			Productions: []Production{
				{LHS: 1, RHS: []int{0}, Prec: 0, HasExplicitPrec: true, Assoc: AssocRight},
			},
		}
		// The advanced expr items stay out of ng.Productions, as in the first
		// subtest: the resolver reads them only through the contributor.
		wholeProd := Production{LHS: 2, RHS: []int{0, 0}, Prec: -1, HasExplicitPrec: true, Assoc: AssocRight}
		inlineProd := wholeProd
		inlineProd.PrecInline = true
		mergedShift := func(advanced *Production) lrAction {
			tables := &LRTables{ActionTable: map[int]map[int][]lrAction{0: {}}}
			tables.addAction(0, 0, lrAction{kind: lrShift, state: 9, lhsSym: 3})
			adv := lrAction{kind: lrShift, state: 9, lhsSym: 2, prec: -1, hasPrec: true, assoc: AssocRight}
			adv.addConflictContributorFromProduction(advanced, 1)
			tables.addAction(0, 0, adv)
			return tables.ActionTable[0][0][0]
		}
		reduce := lrAction{kind: lrReduce, prodIdx: 0, prec: 0, hasPrec: true, assoc: AssocRight, lhsSym: 1}
		whole, inline := mergedShift(&wholeProd), mergedShift(&inlineProd)

		if !advancedPrecedenceAppliesAtConflict([]lrAction{whole}, []lrAction{reduce}, ng) {
			t.Fatalf("whole-rule precedences on both sides: want the comparison to apply")
		}
		if advancedPrecedenceAppliesAtConflict([]lrAction{inline}, []lrAction{reduce}, ng) {
			t.Fatalf("inline contributor precedence: want the comparison not to apply")
		}
		inlineReduceGrammar := &NormalizedGrammar{
			Symbols: ng.Symbols,
			Productions: []Production{
				{LHS: 1, RHS: []int{0}, Prec: 0, HasExplicitPrec: true, PrecInline: true, Assoc: AssocRight},
			},
		}
		if advancedPrecedenceAppliesAtConflict([]lrAction{whole}, []lrAction{reduce}, inlineReduceGrammar) {
			t.Fatalf("inline reduce precedence: want the comparison not to apply")
		}
		// An empty production has no step: a precedence on it is copied from
		// a wrapper or a sibling alternative, and tree-sitter gives the
		// reduce none.
		emptyReduceGrammar := &NormalizedGrammar{
			Symbols:     ng.Symbols,
			Productions: []Production{{LHS: 1, Prec: 1, HasExplicitPrec: true}},
		}
		if advancedPrecedenceAppliesAtConflict([]lrAction{whole}, []lrAction{reduce}, emptyReduceGrammar) {
			t.Fatalf("empty reduce with a copied precedence: want the comparison not to apply")
		}
		emptyReduceGrammar.Productions[0] = Production{LHS: 1}
		if !advancedPrecedenceAppliesAtConflict([]lrAction{whole}, []lrAction{reduce}, emptyReduceGrammar) {
			t.Fatalf("empty reduce without precedence: want the comparison to apply")
		}

		got, err := resolveActionConflict(0, []lrAction{whole, reduce}, ng)
		if err != nil {
			t.Fatalf("resolveActionConflict(whole): %v", err)
		}
		if len(got) != 1 || got[0].kind != lrReduce {
			t.Fatalf("whole-rule -1: resolved actions = %+v, want the reduce", got)
		}
		got, err = resolveActionConflict(0, []lrAction{inline, reduce}, ng)
		if err != nil {
			t.Fatalf("resolveActionConflict(inline): %v", err)
		}
		if len(got) != 1 || got[0].kind != lrShift {
			t.Fatalf("inline -1: resolved actions = %+v, want the shift", got)
		}
	})

	t.Run("deduplicate_keeps_inline_mark_of_any_duplicate", func(t *testing.T) {
		prods := deduplicateProductions([]Production{
			{LHS: 1, RHS: []int{2, 3}, Prec: 1, HasExplicitPrec: true},
			{LHS: 1, RHS: []int{2, 3}, Prec: 1, HasExplicitPrec: true, PrecInline: true},
			{LHS: 1, RHS: []int{2}, Prec: 1, HasExplicitPrec: true},
		})
		if len(prods) != 2 {
			t.Fatalf("deduplicateProductions kept %d productions, want 2", len(prods))
		}
		if !prods[0].PrecInline || prods[1].PrecInline {
			t.Fatalf("PrecInline = %v, %v; want true, false", prods[0].PrecInline, prods[1].PrecInline)
		}
	})

	t.Run("negative_prec_reduce_vs_named_advanced_shift_skipped", func(t *testing.T) {
		ng := &NormalizedGrammar{
			Symbols: []SymbolInfo{
				{Name: "p", Kind: SymbolTerminal},
				{Name: "short", Kind: SymbolNonterminal, Visible: true, Named: true},
				{Name: "long", Kind: SymbolNonterminal, Visible: true, Named: true},
			},
			Productions: []Production{
				{LHS: 1, RHS: []int{0}, Prec: -1, HasExplicitPrec: true, Assoc: AssocLeft},
			},
		}
		shift := lrAction{kind: lrShift, state: 9, lhsSym: 2, prec: 0, hasPrec: true, precIsNamed: true, assoc: AssocRight}
		shift.addConflictContributorWithNamed(2, 0, true, true, AssocRight)
		if preferred, ok := preferredAdvancedShiftPrecedence([]lrAction{shift}, []lrAction{{kind: lrReduce, prodIdx: 0}}, ng); ok || preferred != nil {
			t.Fatalf("preferredAdvancedShiftPrecedence = (%+v, %v), want (nil, false) for named shift prec", preferred, ok)
		}
	})
}

func TestZeekLocalDeclarationKeepsInitializerNode(t *testing.T) {
	// Models Zeek's local declaration vs local assignment expression (#1984):
	// init_class uses prec.right(choice("=", "+=", "-=")) (prec 0, right assoc),
	// while expr's local assignment uses prec.right(-1, seq("local", id, "=", expr)).
	g := NewGrammar("zeek_local_initializer")
	g.Define("source_file", Repeat(Sym("stmt")))
	g.Define("stmt", Choice(
		Seq(Str("local"), Sym("id"), Optional(Seq(Str(":"), Sym("type"))), Optional(Sym("initializer")), Str(";")),
		Seq(Sym("expr"), Str(";")),
	))
	g.Define("type", Str("int"))
	g.Define("initializer", Seq(Optional(Sym("init_class")), Sym("expr")))
	g.Define("init_class", PrecRight(0, Choice(Str("="), Str("+="), Str("-="))))
	g.Define("expr", Choice(
		Sym("id"),
		Sym("constant"),
		PrecLeft(19, Seq(Sym("expr"), Str("+"), Sym("expr"))),
		PrecRight(17, Seq(Str("-"), Sym("expr"))),
		Seq(Str("("), Sym("expr"), Str(")")),
		PrecRight(-1, Seq(Str("local"), Sym("id"), Str("="), Sym("expr"))),
	))
	g.Define("constant", Choice(Sym("integer"), Sym("string")))
	g.Define("id", Pat(`[A-Za-z_][A-Za-z_0-9]*`))
	g.Define("integer", Pat(`[0-9]+`))
	g.Define("string", Pat(`"[^"\r\n]*"`))
	g.SetExtras(Pat(`[ \t\r\n]+`))

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage: %v", err)
	}
	parser := gotreesitter.NewParser(lang)

	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "local_eq_integer",
			src:  "local a = 5;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (constant (integer))))))",
		},
		{
			name: "local_eq_neg_integer",
			src:  "local a = -5;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (expr (constant (integer)))))))",
		},
		{
			name: "local_eq_string",
			src:  "local a = \"hi\";\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (constant (string))))))",
		},
		{
			name: "local_typed_eq_integer",
			src:  "local a: int = 5;\n",
			want: "(source_file (stmt (id) (type) (initializer (init_class) (expr (constant (integer))))))",
		},
		{
			name: "local_plus_eq_integer",
			src:  "local a += 5;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (constant (integer))))))",
		},
		{
			name: "local_eq_id",
			src:  "local a = b;\n",
			want: "(source_file (stmt (id) (initializer (init_class) (expr (id)))))",
		},
		{
			name: "parenthesized_local_expr",
			src:  "(local a = 5);\n",
			want: "(source_file (stmt (expr (expr (id) (expr (constant (integer)))))))",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := parser.Parse([]byte(tc.src))
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.src, err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasError() {
				t.Fatalf("Parse(%q) returned error tree: %s", tc.src, root.SExpr(lang))
			}
			if got := root.SExpr(lang); got != tc.want {
				t.Fatalf("Parse(%q) = %s, want %s", tc.src, got, tc.want)
			}
		})
	}
}

func TestUserTokenNamesPreserveDeclaredConflict(t *testing.T) {
	for _, names := range [][2]string{{"a_token", "b_token"}, {"a_rule", "b_rule"}} {
		aName, bName := names[0], names[1]
		t.Run(aName, func(t *testing.T) {
			// Unit level: a reduce/reduce conflict between the two
			// authored rules, declared in a conflict group, keeps both
			// reductions regardless of the "_token" substring in the names.
			ng := &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: "end", Kind: SymbolTerminal},
					{Name: "c", Kind: SymbolTerminal},
					{Name: "!x", Kind: SymbolTerminal},
					{Name: "!y", Kind: SymbolTerminal},
					{Name: "start", Kind: SymbolNonterminal},
					{Name: aName, Kind: SymbolNonterminal},
					{Name: bName, Kind: SymbolNonterminal},
				},
				Productions: []Production{
					{LHS: 5, RHS: []int{1}},
					{LHS: 6, RHS: []int{1}},
					{LHS: 4, RHS: []int{5, 2}},
					{LHS: 4, RHS: []int{6, 3}},
				},
				Conflicts: [][]int{{5, 6}},
			}
			got, err := resolveActionConflict(2, []lrAction{
				{kind: lrReduce, prodIdx: 0, lhsSym: 5},
				{kind: lrReduce, prodIdx: 1, lhsSym: 6},
			}, ng)
			if err != nil {
				t.Fatalf("resolveActionConflict: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("declared-conflict reduce/reduce for %s/%s resolved to %d actions (%+v), want both reductions kept", aName, bName, len(got), got)
			}

			// End to end: the classic merged-state grammar over the
			// "c!x" / "c!y" alternatives. With LALR merging the state
			// after "c" carries both reductions on each suffix lookahead;
			// the declared conflict must keep both so every combination
			// parses.
			build := func() *Grammar {
				g := NewGrammar("user_token_conflict")
				g.Define("start", Choice(
					Seq(Str("a"), Sym(aName), Str("!x")),
					Seq(Str("b"), Sym(aName), Str("!y")),
					Seq(Str("a"), Sym(bName), Str("!y")),
					Seq(Str("b"), Sym(bName), Str("!x")),
					Sym("filler_rule"),
				))
				g.Define(aName, Seq(Str("c")))
				g.Define(bName, Seq(Str("c")))
				filler := make([]*Rule, 401)
				for i := range filler {
					filler[i] = Str(fmt.Sprintf("z%03d", i))
				}
				g.Define("filler_rule", Choice(filler...))
				g.SetConflicts([]string{aName, bName})
				return g
			}
			lang, err := GenerateLanguage(build())
			if err != nil {
				t.Fatalf("GenerateLanguage(%s/%s): %v", aName, bName, err)
			}
			for _, input := range []string{"ac!x", "ac!y", "bc!x", "bc!y"} {
				tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
				if err != nil {
					t.Fatalf("Parse(%q): %v", input, err)
				}
				root := tree.RootNode()
				if root == nil || root.HasErrorOrMissing() || strings.Contains(root.SExpr(lang), "ERROR") {
					t.Fatalf("Parse(%q) with %s/%s = %s, want clean parse", input, aName, bName, root.SExpr(lang))
				}
			}
		})
	}
}

func TestClosureParametersNameDoesNotOverridePrecedence(t *testing.T) {
	for _, reduceName := range []string{"closure_parameters", "lambda_params"} {
		t.Run(reduceName, func(t *testing.T) {
			ng := &NormalizedGrammar{
				Symbols: []SymbolInfo{
					{Name: "{", Kind: SymbolTerminal},
					{Name: "lambda_literal", Kind: SymbolNonterminal},
					{Name: "call_expression", Kind: SymbolNonterminal},
					{Name: reduceName, Kind: SymbolNonterminal},
				},
				Productions: []Production{
					{LHS: 3},
				},
			}
			shift := lrAction{
				kind:    lrShift,
				state:   10,
				prec:    0,
				hasPrec: true,
				lhsSym:  1,
			}
			// Advanced item with explicit precedence above the reduce.
			shift.addConflictContributor(2, 5, true, AssocNone)
			reduce := lrAction{kind: lrReduce, prodIdx: 0, lhsSym: 3}

			got, err := resolveActionConflict(0, []lrAction{shift, reduce}, ng)
			if err != nil {
				t.Fatalf("resolveActionConflict: %v", err)
			}
			if len(got) != 1 || got[0].kind != lrShift {
				t.Fatalf("reduce LHS %q: resolved actions = %+v, want the higher-precedence shift", reduceName, got)
			}
		})
	}
}
