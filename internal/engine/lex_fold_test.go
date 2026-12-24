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
	hash := func(f *LanguageFields) [32]byte {
		sum, err := ccoreConfigHash(NewLanguage(f))
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	encode := func(f *LanguageFields) []byte {
		blob, err := EncodeLanguageBlob(NewLanguage(f))
		if err != nil {
			t.Fatal(err)
		}
		return blob
	}
	blob := encode(fields)
	loaded, err := DecodeLanguageBlobContent(blob)
	if err != nil {
		t.Fatal(err)
	}
	states := loaded.LexStates
	for i := range want {
		if got := states[i].PlainTransitions(); !slices.Equal(got, want[i].Transitions) {
			t.Errorf("state %d has the transitions %+v, want %+v", i, got, want[i].Transitions)
		}
	}
	first, second := states[0].Transitions, states[1].Transitions
	if len(first) != 4 || len(second) != 2 || len(states[6].Transitions) != 4 {
		t.Fatalf("states 0, 1 and 6 have %d, %d and %d transitions, want 4, 2 and 4", len(first), len(second), len(states[6].Transitions))
	}
	if first[2].set == nil || first[2].set != second[0].set || first[3].set != second[1].set {
		t.Errorf("the letters of states 0 and 1 are not one set: %+v and %+v", first, second)
	}
	if kw := loaded.KeywordLexStates[0].Transitions; len(kw) != 1 || kw[0].set == nil {
		t.Errorf("the keyword lexer has the transitions %+v, want one with a set", kw)
	}
	if !bytes.Equal(encode(loaded), blob) {
		t.Error("a loaded language encodes to other bytes")
	}
	foldLexStates(fields.LexStates)
	if !bytes.Equal(encode(fields), blob) {
		t.Error("folding the lists of a language changes its bytes")
	}
	folded := hash(loaded)
	copy(states, plainLexStates(states))
	copy(loaded.KeywordLexStates, plainLexStates(loaded.KeywordLexStates))
	if len(states[1].Transitions) != len(want[1].Transitions) || hash(loaded) != folded {
		t.Error("the configuration hash depends on the form of the lists")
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
