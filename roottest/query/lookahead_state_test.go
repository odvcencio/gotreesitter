package query_test

import (
	"math"
	"slices"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestNextState goes on from a node with symbols that are not in the text and looks at what
// can follow, as a program does that suggests the next word.
func TestNextState(t *testing.T) {
	lang := grammars.JsonLanguage()
	symbol := func(name string, named bool) gotreesitter.Symbol {
		t.Helper()
		sym, ok := lang.SymbolForName(name, named)
		if !ok {
			t.Fatalf("no symbol %q", name)
		}
		return sym
	}
	possible := func(state gotreesitter.StateID) []string {
		t.Helper()
		it, err := gotreesitter.NewLookaheadIterator(lang, state)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for it.Next() {
			if int(it.CurrentSymbol()) < int(lang.TokenCount) {
				names = append(names, it.CurrentSymbolName())
			}
		}
		slices.Sort(names)
		return names
	}
	tree, err := gotreesitter.NewParser(lang).Parse([]byte(`[1, 2]`))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	open, number, comma := tree.NodeAtByte(0), tree.NodeAtByte(1), tree.NodeAtByte(2)
	if a, b, c := open.Type(lang), number.Type(lang), comma.Type(lang); a != "[" || b != "number" || c != "," {
		t.Fatalf("the first nodes are %s, %s and %s", a, b, c)
	}

	inList := open.NextParseState()
	if got := lang.NextState(open.ParseState(), open.GrammarSymbol()); got != inList {
		t.Errorf("NextState over the bracket = %d, NextParseState = %d", got, inList)
	}
	want := []string{`"`, "[", "]", "comment", "false", "null", "number", "true", "{"}
	if got := possible(inList); !slices.Equal(got, want) {
		t.Errorf("after a bracket: %q, want %q", got, want)
	}
	// A list in the list that is not in the text.
	inner := lang.NextState(inList, symbol("[", false))
	if got := possible(inner); !slices.Equal(got, want) {
		t.Errorf("after a second bracket: %q, want %q", got, want)
	}
	if got := lang.NextState(inList, symbol("comment", true)); got != inList {
		t.Errorf("a comment leads from state %d to %d; it can stand anywhere, so the state stays", inList, got)
	}
	// What the guide says about the end of a rule: one state stands for all places where a value
	// can end, in a list, in an object and at the end of the file. Only a colon cannot follow.
	want = []string{`"`, ",", "[", "]", "comment", "end", "false", "null", "number", "true", "{", "}"}
	if got := possible(number.NextParseState()); !slices.Equal(got, want) {
		t.Errorf("after a number: %q, want %q", got, want)
	}
	// A rule can be read like a token, here a whole list in the list.
	if got := possible(lang.NextState(inList, symbol("array", true))); !slices.Equal(got, want) {
		t.Errorf("after a list in the list: %q, want %q", got, want)
	}
	if got := comma.NextParseState(); got != 0 {
		t.Errorf("the state after the comma is %d, want 0: the number ends before the parser goes on", got)
	}

	for _, c := range []struct {
		what  string
		lang  *gotreesitter.Language
		state gotreesitter.StateID
		sym   gotreesitter.Symbol
	}{
		{"a comma after a bracket", lang, inList, symbol(",", false)},
		{"a syntax error", lang, inList, symbol("ERROR", true)},
		{"no state of the language", lang, gotreesitter.StateID(lang.StateCount), symbol("[", false)},
		{"the state of a node without one", lang, math.MaxUint16, symbol("[", false)},
		{"a state beyond 16 bits", lang, 1<<16 + inList, symbol("[", false)},
		{"no language", nil, inList, symbol("[", false)},
		{"a language without tables", &gotreesitter.Language{}, 0, 0},
	} {
		if got := c.lang.NextState(c.state, c.sym); got != 0 {
			t.Errorf("%s: NextState = %d, want 0", c.what, got)
		}
	}
	for state := range lang.StateCount {
		for sym := lang.SymbolCount; sym <= math.MaxUint16; sym++ {
			if got := lang.NextState(gotreesitter.StateID(state), gotreesitter.Symbol(sym)); got != 0 {
				t.Fatalf("state %d with symbol %d, which the language does not have: NextState = %d, want 0", state, sym, got)
			}
		}
	}
}

// TestCaptureQuantifierForID checks each quantifier, and the cases where a pattern has no node
// for a capture.
func TestCaptureQuantifierForID(t *testing.T) {
	query, err := gotreesitter.NewQuery(`
(pair key: (string) @key value: (string)? @text)
(array (number)* @numbers (string)+ @texts)
[(true) @yes (false) @no]
(array (number) @numbers (number) @numbers)
(array (pair (string) @key)* )
`, grammars.JsonLanguage())
	if err != nil {
		t.Fatal(err)
	}
	const (
		zero       = gotreesitter.CaptureQuantifierZero
		zeroOrOne  = gotreesitter.CaptureQuantifierZeroOrOne
		zeroOrMore = gotreesitter.CaptureQuantifierZeroOrMore
		one        = gotreesitter.CaptureQuantifierOne
		oneOrMore  = gotreesitter.CaptureQuantifierOneOrMore
	)
	names := []string{"key", "text", "numbers", "texts", "yes", "no"}
	if got := query.CaptureNames(); !slices.Equal(got, names) {
		t.Fatalf("captures: %q", got)
	}
	for pattern, want := range [][]gotreesitter.CaptureQuantifier{
		{one, zeroOrOne, zero, zero, zero, zero},
		{zero, zero, zeroOrMore, oneOrMore, zero, zero},
		{zero, zero, zero, zero, zeroOrOne, zeroOrOne},
		{zero, zero, oneOrMore, zero, zero, zero},
		{zeroOrMore, zero, zero, zero, zero, zero},
	} {
		for id, name := range names {
			if got := query.CaptureQuantifierForID(uint32(pattern), uint32(id)); got != want[id] {
				t.Errorf("pattern %d has %s @%s, want %s", pattern, got, name, want[id])
			}
		}
	}
	for _, c := range []struct {
		what        string
		query       *gotreesitter.Query
		pattern, id uint32
	}{
		{"no pattern of the query", query, 5, 0},
		{"the largest pattern number", query, math.MaxUint32, 0},
		{"no capture of the query", query, 0, 6},
		{"no query", nil, 0, 0},
	} {
		if got := c.query.CaptureQuantifierForID(c.pattern, c.id); got != zero {
			t.Errorf("%s: %s, want %s", c.what, got, zero)
		}
	}
}
