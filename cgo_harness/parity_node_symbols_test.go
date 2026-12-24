//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// otherStateNumbers are grammars that this repository maintains. Their tables number the parse
// states in another order than the C tables of the harness, which come from upstream.
var otherStateNumbers = map[string]bool{"dot": true, "gn": true, "squirrel": true, "uxntal": true}

// TestParityNodeSymbols compares the functions that carry the names of C functions about
// symbols and parse states with these functions, in every node of the sample of a language,
// and once more with a piece cut out of the sample, for the nodes of a syntax error:
//
//   - Node.Symbol is the symbol that SymbolForName finds for the node's type, as in C.
//   - Node.GrammarSymbol, Node.ParseState and Node.NextParseState are C's numbers.
//   - Language.SymbolForName finds the names that C finds.
//   - A LookaheadIterator lists the symbols that C lists for the state before a node, and
//     Language.NextState goes from there where C goes, with every symbol of the language.
//
// The number of Node.Symbol can be another one than in C. Of the symbols with one name, C takes
// one that the grammar does not alias, and the tables here do not say which one that is.
func TestParityNodeSymbols(t *testing.T) {
	languages, nodes, noState, numbers, steps := 0, 0, 0, 0, 0
	for _, entry := range grammars.AllLanguages() {
		if !parityRunExhaustive() && !smokeParityLanguages[entry.Name] && !symbolNameLanguages[entry.Name] {
			continue
		}
		languages++
		cLang, err := ParityCLanguage(entry.Name)
		if err != nil {
			t.Errorf("%s: load the C grammar: %v", entry.Name, err)
			continue
		}
		compareSymbolLookups(t, entry.Name, entry.Language(), cLang)
		sample := []byte(grammars.ParseSmokeSample(entry.Name))
		for _, src := range [][]byte{sample, withoutMiddle(sample)} {
			n, none, other, next := compareNodeSymbols(t, entry.Name, cLang, src)
			nodes, noState, numbers, steps = nodes+n, noState+none, numbers+other, steps+next
		}
	}
	if languages == 0 || nodes < 15*languages || noState == 0 || steps < 100*languages {
		t.Fatalf("compared %d nodes of %d languages, %d without a parse state, and %d steps from one state to another", nodes, languages, noState, steps)
	}
	t.Logf("compared %d nodes of %d languages, %d without a parse state, and %d steps from one state to another; Symbol is another number than in C for %d nodes", nodes, languages, noState, steps, numbers)
}

// withoutMiddle cuts a tenth out of the middle of a text, which breaks the syntax of most.
func withoutMiddle(src []byte) []byte {
	return append(append([]byte{}, src[:len(src)*45/100]...), src[len(src)*55/100:]...)
}

// compareSymbolLookups looks every name of a C grammar up, as a named node type and as a token.
func compareSymbolLookups(t *testing.T, name string, lang *gotreesitter.Language, cLang *sitter.Language) {
	for id := 0; id < int(cLang.NodeKindCount()); id++ {
		kind := cLang.NodeKindForId(uint16(id))
		if kind == "" {
			continue // a NUL token: its name is "\x00" here, and a C string ends there
		}
		for _, named := range []bool{true, false} {
			if named && kind != "ERROR" && strings.HasPrefix("ERROR", kind) {
				continue // C takes any beginning of "ERROR" for it (C/language.c:284)
			}
			want := cLang.IdForNodeKind(kind, named)
			got, ok := lang.SymbolForName(kind, named)
			if ok != (want != 0) {
				t.Errorf("%s: SymbolForName(%q, %v) = %d, %v; C has %d", name, kind, named, got, ok, want)
			} else if ok && int(got) < len(lang.SymbolNames) && (lang.SymbolNames[got] != kind || lang.SymbolMetadata[got].Named != named) {
				t.Errorf("%s: SymbolForName(%q, %v) = %d, which is %q", name, kind, named, got, lang.SymbolNames[got])
			}
		}
	}
}

// symbolNumbersInC returns the number that each symbol of a language has in C. It is the same
// one except in the TypeScript grammars: a rule of our own changes the order of the symbols.
func symbolNumbersInC(t *testing.T, name string, lang *gotreesitter.Language, cLang *sitter.Language) []int {
	inC := map[string][]int{}
	for sym := 0; sym < int(cLang.NodeKindCount()); sym++ {
		kind := cLang.NodeKindForId(uint16(sym))
		inC[kind] = append(inC[kind], sym)
	}
	numbers := make([]int, lang.SymbolCount)
	for sym := range numbers {
		kind, _, _ := strings.Cut(lang.SymbolNames[sym], "\x00") // where a C string ends
		if len(inC[kind]) == 0 {
			t.Errorf("%s: C has no symbol %q", name, kind)
			continue
		}
		numbers[sym], inC[kind] = inC[kind][0], inC[kind][1:]
	}
	return numbers
}

func compareNodeSymbols(t *testing.T, name string, cLang *sitter.Language, src []byte) (nodes, noState, numbers, steps int) {
	goTree, lang, err := parseWithGo(parityCase{name: name, source: string(src)}, src, nil)
	if err != nil {
		t.Error(err)
		return 0, 0, 0, 0
	}
	defer releaseGoTree(goTree)
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(cLang); err != nil {
		t.Error(err)
		return 0, 0, 0, 0
	}
	cTree := parser.Parse(src, nil)
	defer cTree.Close()

	differences := map[string]int{}
	differ := func(what string, n *gotreesitter.Node, got, want any) {
		if differences[what]++; differences[what] <= 3 {
			t.Errorf("%s: %s of %s [%d-%d] = %v, C has %v", name, what, n.Type(lang), n.StartByte(), n.EndByte(), got, want)
		}
	}
	numberInC := symbolNumbersInC(t, name, lang, cLang)
	seen := map[gotreesitter.StateID]bool{}
	nextStates := func(n *gotreesitter.Node) {
		from := n.ParseState()
		if from == 65535 || seen[from] || otherStateNumbers[name] {
			return
		}
		seen[from] = true
		var symbols []int
		it, err := gotreesitter.NewLookaheadIterator(lang, from)
		for err == nil && it.Next() {
			symbols = append(symbols, numberInC[it.CurrentSymbol()])
		}
		slices.Sort(symbols)
		var want []int
		cIt := cLang.LookaheadIterator(uint16(from))
		for _, sym := range cIt.Iter() {
			want = append(want, int(sym))
		}
		cIt.Close()
		slices.Sort(want)
		if err != nil || !slices.Equal(symbols, want) {
			differ("the lookahead before", n, symbols, want)
		}
		for sym, inC := range numberInC {
			got := lang.NextState(from, gotreesitter.Symbol(sym))
			if want := cLang.NextState(uint16(from), uint16(inC)); uint16(got) != want {
				differ(fmt.Sprintf("NextState(%d, %q) before", from, lang.SymbolNames[sym]), n, got, want)
			}
			if got != 0 {
				steps++ // a step that the grammar has
			}
		}
	}
	var walk func(n *gotreesitter.Node, c *sitter.Node)
	walk = func(n *gotreesitter.Node, c *sitter.Node) {
		if n.Type(lang) != c.Kind() || n.ChildCount() != int(c.ChildCount()) {
			differ("type and children", n, fmt.Sprint(n.Type(lang), n.ChildCount()), fmt.Sprint(c.Kind(), c.ChildCount()))
			return
		}
		nodes++
		if want, ok := lang.SymbolForName(n.Type(lang), n.IsNamed()); !ok || n.Symbol() != want {
			differ("Symbol", n, n.Symbol(), want)
		}
		if want := cLang.IdForNodeKind(c.Kind(), c.IsNamed()); c.KindId() != want {
			differ("the lookup in C", n, want, c.KindId())
		}
		if uint16(n.Symbol()) != c.KindId() {
			numbers++
		}
		state := func(what string, got gotreesitter.StateID, want uint16) {
			if uint16(got) != want && (!otherStateNumbers[name] || got == 65535 || want == 65535) {
				differ(what, n, got, want)
			}
		}
		state("ParseState", n.ParseState(), c.ParseState())
		state("NextParseState", n.NextParseState(), c.NextParseState())
		if got, want := uint16(n.GrammarSymbol()), c.GrammarId(); got != want {
			differ("GrammarSymbol", n, got, want)
		}
		if c.ParseState() == 65535 {
			noState++
		}
		nextStates(n)
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i), c.Child(uint(i)))
		}
	}
	walk(goTree.RootNode(), cTree.RootNode())
	return nodes, noState, numbers, steps
}
