package grammargen

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

func lexPriorityGrammar(precA, precB int, immediateA bool) *Grammar {
	g := NewGrammar("lex_priority_ordering")
	aRule := Token(Prec(precA, Str("a")))
	if immediateA {
		aRule = ImmToken(Prec(precA, Str("a")))
	}
	g.Define("root", Seq(
		Choice(Sym("a_tok"), Sym("ab_tok")),
		Optional(Str("b")),
	))
	g.Define("a_tok", aRule)
	g.Define("ab_tok", Token(Prec(precB, Str("ab"))))
	return g
}

func lexPriorityParse(t *testing.T, lang *gotreesitter.Language, src string) *gotreesitter.Node {
	t.Helper()
	type outcome struct {
		tree *gotreesitter.Tree
		err  error
	}
	ch := make(chan outcome, 1)
	go func() {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
		ch <- outcome{tree, err}
	}()
	select {
	case out := <-ch:
		if out.err != nil {
			t.Fatalf("parse %q: %v", src, out.err)
		}
		return out.tree.RootNode()
	case <-time.After(30 * time.Second):
		t.Fatalf("parse %q timed out", src)
		return nil
	}
}

func lexPrioritySelected(t *testing.T, lang *gotreesitter.Language, g *Grammar, src string) (string, uint32, uint32) {
	t.Helper()
	root := lexPriorityParse(t, lang, src)
	if root.HasError() {
		t.Fatalf("parse %q produced ERROR: %s", src, root.SExpr(lang))
	}
	if root.ChildCount() == 0 {
		t.Fatalf("parse %q produced no children: %s", src, root.SExpr(lang))
	}
	first := root.Child(0)
	return first.Type(lang), first.StartByte(), first.EndByte()
}

func TestLexPriorityPreservesOutOfRangeOrdering(t *testing.T) {
	cases := []struct {
		name       string
		precA      int
		precB      int
		immediateA bool
		wantFirst  string
	}{
		{name: "34 beats 33", precA: 34, precB: 33, wantFirst: "a_tok"},
		{name: "minus33 beats minus34", precA: -33, precB: -34, wantFirst: "a_tok"},
		{name: "equal priority longest wins", precA: 34, precB: 34, wantFirst: "ab_tok"},
		{name: "34 beats zero", precA: 34, precB: 0, wantFirst: "a_tok"},
		{name: "zero loses to 34", precA: 0, precB: 34, wantFirst: "ab_tok"},
		{name: "ordinary in-range", precA: 2, precB: 1, wantFirst: "a_tok"},
		{name: "immediate bonus at 34 beats 33", precA: 34, precB: 33, immediateA: true, wantFirst: "a_tok"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := lexPriorityGrammar(tc.precA, tc.precB, tc.immediateA)
			lang, blob, err := GenerateLanguageAndBlob(g)
			if err != nil {
				t.Fatalf("GenerateLanguageAndBlob: %v", err)
			}
			typ, start, end := lexPrioritySelected(t, lang, g, "ab")
			if typ != tc.wantFirst {
				t.Fatalf("selected token = %q, want %q (bytes %d-%d)", typ, tc.wantFirst, start, end)
			}
			wantEnd := uint32(1)
			if tc.wantFirst == "ab_tok" {
				wantEnd = 2
			}
			if start != 0 || end != wantEnd {
				t.Fatalf("selected token bytes = %d-%d, want 0-%d", start, end, wantEnd)
			}

			loaded, err := gotreesitter.LoadLanguage(blob)
			if err != nil {
				t.Fatalf("LoadLanguage: %v", err)
			}
			typ2, start2, end2 := lexPrioritySelected(t, loaded, g, "ab")
			if typ2 != tc.wantFirst || start2 != 0 || end2 != wantEnd {
				t.Fatalf("loaded selected token = %q %d-%d, want %q 0-%d", typ2, start2, end2, tc.wantFirst, wantEnd)
			}

			// Empty input must error rather than hang or succeed.
			if root := lexPriorityParse(t, lang, ""); !root.HasError() {
				t.Fatalf("empty input should produce ERROR, got %s", root.SExpr(lang))
			}
		})
	}

	t.Run("conversion preserves ordering and zero", func(t *testing.T) {
		dfa := []dfaState{
			{accept: 1, acceptPriority: -34000},
			{accept: 2, acceptPriority: -33000},
			{accept: 3, acceptPriority: -34000},
			{accept: 4, acceptPriority: 0},
			{accept: 5, acceptPriority: 34000, skip: true},
			{accept: 6, acceptPriority: -44000}, // -34000 with immediate bonus
			{accept: 0, acceptPriority: 0},
		}
		states := convertDFAToLexStates(dfa, false)
		if len(states) != len(dfa) {
			t.Fatalf("states = %d, want %d", len(states), len(dfa))
		}
		p := func(i int) int16 { return states[i].AcceptPriority }
		if !(p(5) < p(0) && p(0) < p(1) && p(1) < p(3) && p(3) < p(4)) {
			t.Fatalf("priority ordering not preserved: -44000:%d -34000:%d -33000:%d 0:%d 34000:%d", p(5), p(0), p(1), p(3), p(4))
		}
		if p(0) != p(2) {
			t.Fatalf("equal priorities diverged: %d vs %d", p(0), p(2))
		}
		if p(3) != 0 {
			t.Fatalf("zero priority mapped to %d, want 0 retained", p(3))
		}
	})

	t.Run("conversion preserves in-range values exactly", func(t *testing.T) {
		dfa := []dfaState{
			{accept: 1, acceptPriority: -1000},
			{accept: 2, acceptPriority: 0},
			{accept: 3, acceptPriority: 2000},
			{accept: 4, acceptPriority: 32767},
			{accept: 5, acceptPriority: -32768},
		}
		states := convertDFAToLexStates(dfa, false)
		want := []int16{-1000, 0, 2000, 32767, -32768}
		for i, w := range want {
			if states[i].AcceptPriority != w {
				t.Fatalf("state %d priority = %d, want preserved %d", i, states[i].AcceptPriority, w)
			}
		}
	})

	t.Run("conversion rejects excessive distinct priorities", func(t *testing.T) {
		dfa := make([]dfaState, 70000)
		for i := range dfa {
			dfa[i] = dfaState{accept: 1, acceptPriority: i * 50000}
		}
		if _, err := convertDFAToLexStatesChecked(dfa, false); err == nil {
			t.Fatalf("convertDFAToLexStatesChecked accepted 70000 distinct priorities")
		}

		neg := make([]dfaState, 40000)
		for i := range neg {
			neg[i] = dfaState{accept: 1, acceptPriority: -(i + 1) * 50000}
		}
		if _, err := convertDFAToLexStatesChecked(neg, false); err == nil {
			t.Fatalf("convertDFAToLexStatesChecked accepted 40000 distinct negative priorities below zero")
		}
	})

	t.Run("overflowing precedence is rejected", func(t *testing.T) {
		g := lexPriorityGrammar(math.MaxInt/1000+1, 0, false)
		if _, err := Normalize(g); err == nil {
			t.Fatalf("Normalize accepted overflowing -prec*1000 precedence")
		}
	})
}

// lexAcceptPriorityForSymbol returns the accept priority of the first state
// accepting sym reachable from the lex state at start.
func lexAcceptPriorityForSymbol(t *testing.T, states []gotreesitter.LexState, start int, sym gotreesitter.Symbol) int16 {
	t.Helper()
	seen := map[int]bool{}
	stack := []int{start}
	for len(stack) > 0 {
		idx := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if idx < 0 || idx >= len(states) || seen[idx] {
			continue
		}
		seen[idx] = true
		if states[idx].AcceptToken == sym {
			return states[idx].AcceptPriority
		}
		for _, tr := range states[idx].Transitions {
			stack = append(stack, tr.NextState)
		}
		if states[idx].Default >= 0 {
			stack = append(stack, states[idx].Default)
		}
		if states[idx].EOF >= 0 {
			stack = append(stack, states[idx].EOF)
		}
	}
	t.Fatalf("symbol %d not reachable from lex state %d", sym, start)
	return 0
}

// TestLexPriorityRanksSharedAcrossModes: symbol 1 has the out-of-int16-range
// priority -34000 and is valid in both lex modes, but the modes hold
// different other priorities (-33000 in mode 0, -100000 in mode 1). Ranking
// per mode would give symbol 1 rank -2 in mode 0 and -1 in mode 1; one
// shared rank map must give it the same priority in both modes. (With
// per-mode ranks the ordering assertions below still hold, but the two
// priorities for symbol 1 differ.)
func TestLexPriorityRanksSharedAcrossModes(t *testing.T) {
	patterns := []TerminalPattern{
		{SymbolID: 1, Rule: Str("a"), Priority: -34000},
		{SymbolID: 2, Rule: Str("b"), Priority: -33000},
		{SymbolID: 3, Rule: Str("c"), Priority: -100000},
	}
	modes := []lexModeSpec{
		{validSymbols: map[int]bool{1: true, 2: true}},
		{validSymbols: map[int]bool{1: true, 3: true}},
	}
	states, offsets, err := buildLexDFA(context.Background(), patterns, nil, nil, modes)
	if err != nil {
		t.Fatalf("buildLexDFA: %v", err)
	}
	if len(offsets) != 2 {
		t.Fatalf("len(modeOffsets) = %d, want 2", len(offsets))
	}
	shared0 := lexAcceptPriorityForSymbol(t, states, offsets[0], 1)
	shared1 := lexAcceptPriorityForSymbol(t, states, offsets[1], 1)
	if shared0 != shared1 {
		t.Fatalf("shared token priority differs across modes: mode 0 = %d, mode 1 = %d", shared0, shared1)
	}
	other0 := lexAcceptPriorityForSymbol(t, states, offsets[0], 2)
	other1 := lexAcceptPriorityForSymbol(t, states, offsets[1], 3)
	if !(other1 < shared0 && shared0 < other0) {
		t.Fatalf("priority ordering not preserved across modes: -100000:%d -34000:%d -33000:%d", other1, shared0, other0)
	}
}
