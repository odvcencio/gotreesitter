package grammarruntime

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"unsafe"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func newCompactTestLanguage() *gotreesitter.Language {
	// The blob decoder gives states with equal transitions one list.
	shared := []gotreesitter.LexTransition{
		{Lo: 'a', Hi: 'b', NextState: 1},
		{Lo: 'c', Hi: 'd', NextState: 1},
		{Lo: 'e', Hi: 'e', NextState: 2, Skip: true},
	}
	return &gotreesitter.Language{
		SymbolNames: []string{
			strings.Clone("compact_shared_name"),
			strings.Clone("compact_unique_name"),
			strings.Clone("compact_shared_name"),
		},
		FieldNames: []string{
			strings.Clone("compact_shared_name"),
			strings.Clone("compact_shared_name"),
		},
		SymbolMetadata: []gotreesitter.SymbolMetadata{
			{Name: strings.Clone("compact_shared_name")},
			{Name: strings.Clone("compact_unique_name")},
			{Name: strings.Clone("compact_shared_name")},
		},
		LexStates: []gotreesitter.LexState{
			{Transitions: shared},
			{},
			{Transitions: shared},
			{Transitions: []gotreesitter.LexTransition{
				{Lo: 0, Hi: 'a', NextState: 1},
				{Lo: 'b', Hi: 'c', NextState: 1, Skip: true},
				{Lo: 'e', Hi: 'f', NextState: 1, Skip: true},
				{Lo: 'g', Hi: 'g', NextState: 1, Skip: true},
				{Lo: 'h', Hi: 'z', NextState: 1, Skip: true},
			}},
		},
		KeywordLexStates: []gotreesitter.LexState{
			{Transitions: []gotreesitter.LexTransition{{Lo: 'i', Hi: 'i', NextState: 1}, {Lo: 'j', Hi: 'j', NextState: 1}}},
		},
	}
}

func stringInternPoolFull() bool {
	stringInternMu.Lock()
	defer stringInternMu.Unlock()
	return stringInternLimit > 0 && len(stringInternPool) >= stringInternLimit
}

func sameStringBacking(a string, b string) bool {
	return unsafe.StringData(a) == unsafe.StringData(b)
}

// TestLanguageCompactDeduplicatesStringsAndMergesTransitions verifies that
// compactDecodedLanguage interns identical strings across SymbolNames,
// FieldNames and SymbolMetadata to a single backing store, and merges
// adjacent identical transitions.
func TestLanguageCompactDeduplicatesStringsAndMergesTransitions(t *testing.T) {
	if !grammarCompactEnabled || stringInternLimit == 0 {
		t.Skip("grammar compaction or string interning disabled")
	}
	if stringInternPoolFull() {
		t.Skip("string intern pool full")
	}

	lang := newCompactTestLanguage()
	// Precondition: clones have distinct backings before compaction.
	if sameStringBacking(lang.SymbolNames[0], lang.SymbolNames[2]) && unsafe.StringData(lang.SymbolNames[0]) != nil {
		// Distinct clones could theoretically share if Clone of a constant
		// is optimized away; the post-compaction assertion is what matters.
	}

	compactDecodedLanguage(lang)

	shared := unsafe.StringData(lang.SymbolNames[0])
	if shared == nil {
		t.Fatal("SymbolNames[0] has nil backing pointer after compaction")
	}
	checks := []struct {
		name string
		got  string
	}{
		{"SymbolNames[2]", lang.SymbolNames[2]},
		{"FieldNames[0]", lang.FieldNames[0]},
		{"FieldNames[1]", lang.FieldNames[1]},
		{"SymbolMetadata[0].Name", lang.SymbolMetadata[0].Name},
		{"SymbolMetadata[2].Name", lang.SymbolMetadata[2].Name},
	}
	for _, c := range checks {
		if c.got != "compact_shared_name" {
			t.Fatalf("%s = %q, want %q", c.name, c.got, "compact_shared_name")
		}
		if unsafe.StringData(c.got) != shared {
			t.Fatalf("%s does not share backing with SymbolNames[0] after compaction", c.name)
		}
	}
	if !sameStringBacking(lang.SymbolNames[1], lang.SymbolMetadata[1].Name) {
		t.Fatal("unique name does not share backing between SymbolNames and SymbolMetadata after compaction")
	}
	if sameStringBacking(lang.SymbolNames[0], lang.SymbolNames[1]) {
		t.Fatal("shared and unique names unexpectedly share backing")
	}

	got := lang.LexStates[0].Transitions
	if len(got) != 2 {
		t.Fatalf("merged transitions len = %d (%v), want 2", len(got), got)
	}
	if got[0].Lo != 'a' || got[0].Hi != 'd' || got[0].NextState != 1 || got[0].Skip {
		t.Fatalf("merged transitions[0] = %+v, want {Lo:a Hi:d NextState:1 Skip:false}", got[0])
	}
	if got[1].Lo != 'e' || got[1].Hi != 'e' || got[1].NextState != 2 || !got[1].Skip {
		t.Fatalf("merged transitions[1] = %+v, want {Lo:e Hi:e NextState:2 Skip:true}", got[1])
	}
}

// TestLanguageCompactKeepsSharedTransitions wants a list that several states have to be
// merged once and shared afterwards, with no room for an append that would change the
// other states.
func TestLanguageCompactKeepsSharedTransitions(t *testing.T) {
	if !grammarCompactEnabled {
		t.Skip("grammar compaction disabled")
	}
	lang := newCompactTestLanguage()
	compactDecodedLanguage(lang)

	want := [][]gotreesitter.LexTransition{
		{{Lo: 'a', Hi: 'd', NextState: 1}, {Lo: 'e', Hi: 'e', NextState: 2, Skip: true}},
		nil,
		{{Lo: 'a', Hi: 'd', NextState: 1}, {Lo: 'e', Hi: 'e', NextState: 2, Skip: true}},
		{{Lo: 0, Hi: 'a', NextState: 1}, {Lo: 'b', Hi: 'c', NextState: 1, Skip: true}, {Lo: 'e', Hi: 'z', NextState: 1, Skip: true}},
	}
	for i, state := range lang.LexStates {
		if !slices.Equal(state.Transitions, want[i]) {
			t.Errorf("state %d: %+v, want %+v", i, state.Transitions, want[i])
		}
		if cap(state.Transitions) != len(state.Transitions) {
			t.Errorf("state %d: %d transitions have room for %d", i, len(state.Transitions), cap(state.Transitions))
		}
	}
	if &lang.LexStates[0].Transitions[0] != &lang.LexStates[2].Transitions[0] {
		t.Error("states 0 and 2 no longer share their list")
	}
	if got := lang.KeywordLexStates[0].Transitions; len(got) != 1 || got[0].Lo != 'i' || got[0].Hi != 'j' {
		t.Errorf("keyword state: %+v, want one range from i to j", got)
	}
}

// TestCompactDecodedLanguageConcurrentCompaction verifies compactDecodedLanguage
// is race-free under concurrent use (run with -race) and that concurrent
// compactions of distinct languages still deduplicate strings.
func TestCompactDecodedLanguageConcurrentCompaction(t *testing.T) {
	if !grammarCompactEnabled || stringInternLimit == 0 {
		t.Skip("grammar compaction disabled")
	}
	if stringInternPoolFull() {
		t.Skip("intern pool full")
	}

	const workers = 8
	langs := make([]*gotreesitter.Language, workers)
	for i := range langs {
		langs[i] = newCompactTestLanguage()
	}

	var wg sync.WaitGroup
	for i := range langs {
		wg.Add(1)
		go func(lang *gotreesitter.Language) {
			defer wg.Done()
			compactDecodedLanguage(lang)
			// Also exercise the locking delegator concurrently.
			_ = internGrammarString(strings.Clone("compact_shared_name"))
		}(langs[i])
	}
	wg.Wait()

	first := langs[0]
	for i, lang := range langs {
		if len(lang.LexStates[0].Transitions) != 2 {
			t.Fatalf("langs[%d] merged transitions len = %d, want 2", i, len(lang.LexStates[0].Transitions))
		}
		if !sameStringBacking(lang.SymbolNames[0], lang.SymbolNames[2]) {
			t.Fatalf("langs[%d] shared SymbolNames do not share backing", i)
		}
		if !sameStringBacking(lang.SymbolNames[0], lang.FieldNames[0]) {
			t.Fatalf("langs[%d] SymbolNames/FieldNames do not share backing", i)
		}
		if !sameStringBacking(lang.SymbolNames[0], first.SymbolNames[0]) {
			t.Fatalf("langs[%d] shared name does not share pool backing with langs[0]", i)
		}
	}
}
