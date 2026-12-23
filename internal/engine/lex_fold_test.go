package engine

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"testing"
)

// letterLexLanguage has a lexer like those of real grammars: several states
// read the letters of an identifier, some of them after other characters.
func letterLexLanguage() *LanguageFields {
	r := rand.New(rand.NewPCG(7, 8))
	var letters []LexTransition
	for _, lo := range []rune{'A', '_', 'a', 0xaa, 0xb5, 0xc0, 0xd8, 0xf8, 0x370, 0x376, 0x4e00} {
		hi := lo
		if lo != '_' && r.IntN(4) != 0 {
			hi += 5
		}
		letters = append(letters, LexTransition{Lo: lo, Hi: hi, NextState: 1})
	}
	f := buildRichTestLanguageFields()
	f.LexStates = []LexState{
		{Default: -1, EOF: -1, Transitions: append([]LexTransition{{Lo: '\t', Hi: '\n', NextState: 0, Skip: true}, {Lo: ' ', Hi: ' ', NextState: 0, Skip: true}, {Lo: '0', Hi: '9', NextState: 2}}, letters...)},
		{AcceptToken: 1, Default: -1, EOF: -1, Transitions: letters},
		{AcceptToken: 2, Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: '0', Hi: '9', NextState: 2}}},
		{Default: -1, EOF: -1},
		{AcceptToken: 1, Default: -1, EOF: -1, Transitions: letters},
		{AcceptToken: 1, Default: -1, EOF: -1, Transitions: letters[:3]}, // the start of the same list
		// The order of a list that is not sorted decides: '"' leads to state 2.
		{Default: -1, EOF: -1, Transitions: append([]LexTransition{{Lo: '"', Hi: '"', NextState: 2}, {Lo: 0, Hi: '\n', NextState: 3}, {Lo: '!', Hi: '~', NextState: 3}}, letters...)},
	}
	f.KeywordLexStates = []LexState{
		{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: 'e', Hi: 'e', NextState: 1}, {Lo: 'i', Hi: 'i', NextState: 1}}},
		{AcceptToken: 2, Default: -1, EOF: -1},
	}
	return f
}

func TestLoadedLexStatesShareCharacterSets(t *testing.T) {
	fields := letterLexLanguage()
	want := slices.Clone(fields.LexStates)
	built := NewLanguage(fields)
	hash := func(l *Language) [32]byte {
		sum, err := ccoreConfigHash(l)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	for name, encode := range map[string]func(*Language, string) ([]byte, error){"gob": EncodeLanguageBlobWithGenerator, "v3": EncodeLanguageBlobV3} {
		blob, err := encode(built, "test")
		if err != nil {
			t.Fatal(name, err)
		}
		loaded, err := DecodeLanguageBlobContent(blob)
		if err != nil {
			t.Fatal(name, err)
		}
		states := loaded.lexStates()
		for i := range want {
			if got := states[i].PlainTransitions(); !slices.Equal(got, want[i].Transitions) {
				t.Errorf("%s: state %d has the transitions %+v, want %+v", name, i, got, want[i].Transitions)
			}
		}
		first, second := states[0].Transitions, states[1].Transitions
		if len(first) != 4 || len(second) != 2 || len(states[6].Transitions) != 4 {
			t.Fatalf("%s: states 0, 1 and 6 have %d, %d and %d transitions, want 4, 2 and 4", name, len(first), len(second), len(states[6].Transitions))
		}
		if first[2].set == nil || first[2].set != second[0].set || first[3].set != second[1].set {
			t.Errorf("%s: the letters of states 0 and 1 are not one set: %+v and %+v", name, first, second)
		}
		if kw := loaded.keywordLexStates()[0].Transitions; len(kw) != 1 || kw[0].set == nil {
			t.Errorf("%s: the keyword lexer has the transitions %+v, want one with a set", name, kw)
		}
		if again, err := encode(loaded, "test"); err != nil || !bytes.Equal(again, blob) {
			t.Errorf("%s: a loaded language encodes to other bytes (%v)", name, err)
		}
		foldLexStates(built.lexStates())
		if again, err := encode(built, "test"); err != nil || !bytes.Equal(again, blob) {
			t.Errorf("%s: folding the lists of a language changes its bytes (%v)", name, err)
		}
		if !slices.Equal(loaded.LexAsciiTable(), built.LexAsciiTable()) {
			t.Errorf("%s: the public lexer's ASCII table differs", name)
		}
		if got, want := loaded.buildKeywordLexPrefilter(), built.buildKeywordLexPrefilter(); got != want {
			t.Errorf("%s: keyword filter %+v, want %+v", name, got, want)
		}
		folded := hash(loaded)
		copy(states, PlainLexStates(states))
		copy(loaded.keywordLexStates(), PlainLexStates(loaded.keywordLexStates()))
		if len(states[1].Transitions) != len(want[1].Transitions) || hash(loaded) != folded {
			t.Errorf("%s: the configuration hash depends on the form of the lists", name)
		}
	}
}

// The core reads the lists of a loaded language where they are, and folds the
// lists of a language built in memory without changing them.
func TestCoreLexStatesUseTheLanguagesLists(t *testing.T) {
	fields := letterLexLanguage()
	before := slices.Clone(fields.LexStates[1].Transitions)
	core := ccoreLexStates(fields.LexStates, []bool{false, true})
	if !slices.Equal(fields.LexStates[1].Transitions, before) {
		t.Fatal("binding changed the language")
	}
	if len(core[1].Trans) != 2 || &core[1].Trans[0] != &core[4].Trans[0] {
		t.Fatalf("states 1 and 4 have the lists %+v and %+v, want one folded list", core[1].Trans, core[4].Trans)
	}
	if short := core[5].Trans; len(short) != 1 || len(short[0].Ranges()) != 3 {
		t.Fatalf("state 5 has the list %+v, want one transition with three ranges", short)
	}
	if &core[2].Trans[0] != &coreLexTrans(fields.LexStates[2].Transitions)[0] {
		t.Fatal("a list without neighbours to join was copied")
	}
	if core[0].AcceptEnd || !core[1].AcceptEnd || core[3].Trans != nil {
		t.Fatalf("states %+v", core)
	}
	foldLexStates(fields.LexStates)
	core = ccoreLexStates(fields.LexStates, nil)
	for i := range core {
		if ts := fields.LexStates[i].Transitions; len(ts) != 0 && &core[i].Trans[0] != &coreLexTrans(ts)[0] {
			t.Fatalf("the list of loaded state %d was copied", i)
		}
	}
}

func TestPublicLexerReadsCharacterSets(t *testing.T) {
	fields := letterLexLanguage()
	plain := slices.Clone(fields.LexStates)
	foldLexStates(fields.LexStates)
	for _, src := range []string{"a_b", "  \u0370\u0376x9", "\u4e05\u4e06", "Zz", "12a", "\u00d7", "\xff"} {
		want := NewLexer(plain, []byte(src)).Next(0)
		if got := NewLexer(fields.LexStates, []byte(src)).Next(0); got != want {
			t.Errorf("%q: token %+v, want %+v", src, got, want)
		}
	}
}
