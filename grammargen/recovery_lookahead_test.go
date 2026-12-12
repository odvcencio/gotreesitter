package grammargen

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

func buildStealLiteralTables() *LRTables {
	return &LRTables{
		StateCount: 3,
		ActionTable: map[int]map[int][]lrAction{
			0: {1: {{kind: lrShift, state: 1}}},
			1: {2: {{kind: lrShift, state: 2}}},
			2: {0: {{kind: lrAccept}}},
		},
	}
}

func TestRecoveryLookaheadCannotStealLongerLiteral(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	for _, candLen := range []int{3, 4, 8} {
		candLen := candLen
		candStr := strings.Repeat("a", candLen)
		for _, explicit := range []bool{false, true} {
			explicit := explicit
			name := fmt.Sprintf("len=%d explicitAllowlist=%v", candLen, explicit)
			t.Run(name, func(t *testing.T) {
				// Unit level: the recovery widening wrapper itself.
				ng := &NormalizedGrammar{Symbols: []SymbolInfo{
					{Name: "end"},
					{Name: "a"},
					{Name: candStr},
				}}
				patterns := []TerminalPattern{
					{SymbolID: 1, Rule: Str("a")},
					{SymbolID: 2, Rule: Str(candStr)},
				}
				var additional []string
				if explicit {
					additional = []string{candStr}
				}
				fn := buildLexModeMissingRecoveryTokensFunc(ctx, buildStealLiteralTables(), 3, patterns, nil, ng, nil, additional...)
				if !explicit {
					if fn != nil {
						t.Fatalf("empty recovery allowlist returned a widening func (state0=%v), want nil", fn(0))
					}
				} else {
					if fn == nil {
						t.Fatal("explicit recovery allowlist returned nil widening func")
					}
					for _, sym := range fn(0) {
						if sym == 2 {
							t.Fatalf("explicit recovery widening at state0 contains the %q candidate symbol 2, want it suppressed as preempting", candStr)
						}
					}
				}

				// End to end: the valid sentence must tokenize as
				// "a" over [0,1) followed by the long literal over
				// [1,1+candLen), with no final newline.
				g := NewGrammar(fmt.Sprintf("steal_literal_%d_%v", candLen, explicit))
				g.Define("root", Seq(Str("a"), Str(candStr)))
				if explicit {
					g.RecoveryLookaheadTokens = []string{candStr}
				}
				lang, err := GenerateLanguageWithContext(ctx, g)
				if err != nil {
					t.Fatalf("GenerateLanguage: %v", err)
				}
				input := strings.Repeat("a", candLen+1)
				tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
				if err != nil {
					t.Fatalf("Parse(%q): %v", input, err)
				}
				root := tree.RootNode()
				if root == nil || root.HasErrorOrMissing() || strings.Contains(root.SExpr(lang), "ERROR") {
					t.Fatalf("Parse(%q) = %v, want clean parse", input, root)
				}
				if got := root.ChildCount(); got != 2 {
					t.Fatalf("root child count = %d, want 2 (tree=%s)", got, root.SExpr(lang))
				}
				first, second := root.Child(0), root.Child(1)
				if first == nil || second == nil {
					t.Fatal("root children are nil")
				}
				if first.StartByte() != 0 || first.EndByte() != 1 {
					t.Fatalf("first token span = [%d,%d), want [0,1)", first.StartByte(), first.EndByte())
				}
				if second.StartByte() != 1 || second.EndByte() != uint32(candLen+1) {
					t.Fatalf("second token span = [%d,%d), want [1,%d)", second.StartByte(), second.EndByte(), candLen+1)
				}

				// Empty input must error cleanly, not hang.
				emptyTree, err := gotreesitter.NewParser(lang).Parse(nil)
				if err != nil {
					t.Fatalf("Parse(empty): %v", err)
				}
				if emptyTree.RootNode() == nil || !emptyTree.RootNode().HasErrorOrMissing() {
					t.Fatalf("Parse(empty) = %v, want an error tree", emptyTree.RootNode())
				}
			})
		}
	}

	// Positive control: punctuation missing-token recovery still works
	// through an explicit allowlist (the ":" lookahead that lets a missing
	// identifier be inserted before the colon).
	const identifier, colon, equal, tokenCount = 1, 2, 3, 4
	tables := &LRTables{
		StateCount: 3,
		ActionTable: map[int]map[int][]lrAction{
			0: {identifier: {{kind: lrShift, state: 1}}},
			1: {colon: {{kind: lrShift, state: 2}}, equal: {{kind: lrShift, state: 2}}},
		},
	}
	ng := &NormalizedGrammar{Symbols: []SymbolInfo{{Name: "end"}, {Name: "identifier"}, {Name: ":"}, {Name: "="}}}
	fn := buildLexModeMissingRecoveryTokensFunc(ctx, tables, tokenCount, nil, nil, ng, nil, ":")
	if fn == nil {
		t.Fatal("positive control: punctuation recovery func = nil, want non-nil")
	}
	got := fn(0)
	found := false
	for _, sym := range got {
		if sym == colon {
			found = true
		}
		if sym == equal {
			t.Fatalf("positive control: recovery lookaheads = %v, want only the allowlisted colon", got)
		}
	}
	if !found {
		t.Fatalf("positive control: recovery lookaheads = %v, want colon %d", got, colon)
	}
}
