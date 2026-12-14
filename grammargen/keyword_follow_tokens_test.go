package grammargen

import (
	"reflect"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestKeywordFollowTokensAllowKeywordAfterReduce(t *testing.T) {
	g := NewGrammar("keyword_follow_tokens")

	g.Define("source_file", Seq(Sym("name"), Sym("alias_clause")))
	g.Define("name", Sym("identifier"))
	g.Define("alias_clause", Seq(Str("AS"), Sym("identifier")))
	g.Define("identifier", Pat(`[A-Za-z_][A-Za-z0-9_]*`))
	g.SetWord("identifier")
	g.SetExtras(Pat(`\s`))

	lang, err := GenerateLanguage(g)
	if err != nil {
		t.Fatalf("GenerateLanguage failed: %v", err)
	}

	tree, err := gotreesitter.NewParser(lang).Parse([]byte("foo AS bar"))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	sexpr := root.SExpr(lang)
	if strings.Contains(sexpr, "ERROR") {
		t.Fatalf("unexpected parse error: %s", sexpr)
	}
	if !strings.Contains(sexpr, "alias_clause") {
		t.Fatalf("missing alias_clause after reduce-follow keyword: %s", sexpr)
	}
}

func buildFollowGotoWitnessTables() (*LRTables, int, int) {
	const (
		tokPlain    = 1
		tokExtSel   = 2
		tokExtUnsel = 3
		nontermN    = 4
		tokenCount  = 4
	)
	tables := &LRTables{
		StateCount: 3,
		ActionTable: map[int]map[int][]lrAction{
			1: {
				0: {{kind: lrReduce, prodIdx: 0, lhsSym: nontermN}},
			},
			2: {
				tokPlain:    {{kind: lrShift, state: 0}},
				tokExtSel:   {{kind: lrShift, state: 0}},
				tokExtUnsel: {{kind: lrShift, state: 0}},
			},
		},
		GotoTable: map[int]map[int]int{
			0: {nontermN: 2},
		},
	}
	return tables, tokenCount, nontermN
}

func TestFollowTokensUseGotoTable(t *testing.T) {
	tables, tokenCount, nontermN := buildFollowGotoWitnessTables()
	// Token ids: 1 plain, 2 selected external, 3 unselected external.
	want := []int{1, 2, 3}

	follow := buildFollowTokensFunc(tables, tokenCount)
	if follow == nil {
		t.Fatal("buildFollowTokensFunc returned nil")
	}
	if got := follow(1); !reflect.DeepEqual(got, want) {
		t.Fatalf("follow(1) via GotoTable[0][N]=2 = %v, want exact %v", got, want)
	}

	// No goto at all: the reduce has nowhere to go.
	noGoto, tc2, _ := buildFollowGotoWitnessTables()
	noGoto.GotoTable = map[int]map[int]int{}
	if got := buildFollowTokensFunc(noGoto, tc2)(1); len(got) != 0 {
		t.Fatalf("follow(1) with no goto = %v, want empty", got)
	}

	// Duplicate goto (real goto plus the same legacy action shift):
	// the follow set still contains each terminal exactly once.
	dup, tc3, nt3 := buildFollowGotoWitnessTables()
	dup.ActionTable[0] = map[int][]lrAction{nt3: {{kind: lrShift, state: 2}}}
	if got := buildFollowTokensFunc(dup, tc3)(1); !reflect.DeepEqual(got, want) {
		t.Fatalf("follow(1) with duplicate goto = %v, want %v", got, want)
	}

	// Invalid goto target is ignored.
	bad, tc4, nt4 := buildFollowGotoWitnessTables()
	bad.GotoTable[0][nt4] = 99
	if got := buildFollowTokensFunc(bad, tc4)(1); len(got) != 0 {
		t.Fatalf("follow(1) with invalid goto target 99 = %v, want empty", got)
	}

	// Legacy fallback only where no actual goto exists for that pair.
	legacy, tc5, nt5 := buildFollowGotoWitnessTables()
	legacy.GotoTable = map[int]map[int]int{}
	legacy.ActionTable[0] = map[int][]lrAction{nt5: {{kind: lrShift, state: 2}}}
	if got := buildFollowTokensFunc(legacy, tc5)(1); !reflect.DeepEqual(got, want) {
		t.Fatalf("follow(1) legacy-only goto = %v, want %v", got, want)
	}

	// An actual goto wins over a differing legacy action shift.
	both, tc6, nt6 := buildFollowGotoWitnessTables()
	both.ActionTable[0] = map[int][]lrAction{nt6: {{kind: lrShift, state: 1}}}
	if got := buildFollowTokensFunc(both, tc6)(1); !reflect.DeepEqual(got, want) {
		t.Fatalf("follow(1) goto-authoritative = %v, want %v", got, want)
	}

	// External lex states: buildExternalLexStates remaps LR state 1 to
	// parser state 2 (error state 0). Only the selected external symbol
	// (named in ExternalReduceFollowLookaheads) becomes valid there.
	ng := &NormalizedGrammar{
		GrammarName: "follow_goto_external",
		Symbols: []SymbolInfo{
			{Name: "", Kind: SymbolTerminal},
			{Name: "plain", Kind: SymbolTerminal},
			{Name: "_ext", Kind: SymbolExternal},
			{Name: "_other_ext", Kind: SymbolExternal},
			{Name: "N", Kind: SymbolNonterminal},
		},
		ExternalSymbols:                []int{2, 3},
		ExternalReduceFollowLookaheads: map[string]bool{"_ext": true},
	}
	lang := &gotreesitter.Language{
		StateCount: 4,
		LexModes:   make([]gotreesitter.LexMode, 4),
	}
	extTables, _, _ := buildFollowGotoWitnessTables()
	if err := buildExternalLexStates(lang, extTables, ng); err != nil {
		t.Fatalf("buildExternalLexStates: %v", err)
	}
	rowIdx := int(lang.LexModes[2].ExternalLexState)
	if rowIdx <= 0 || rowIdx >= len(lang.ExternalLexStates) {
		t.Fatalf("parser state 2 (LR state 1) ExternalLexState row = %d, want a non-zero row among %d rows", rowIdx, len(lang.ExternalLexStates))
	}
	row := lang.ExternalLexStates[rowIdx]
	if len(row) != 2 || !row[0] || row[1] {
		t.Fatalf("parser state 2 external validity row = %v, want [true false] (selected external only)", row)
	}
	_ = nontermN
}
