package grammarruntime

import (
	"strings"
	"sync"
	"testing"
	"unsafe"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func newCompactTestLanguage() *gotreesitter.Language {
	sharedTransitions := func() []gotreesitter.LexTransition {
		return []gotreesitter.LexTransition{
			{Lo: 'a', Hi: 'b', NextState: 1},
			{Lo: 'c', Hi: 'd', NextState: 1},
			{Lo: 'e', Hi: 'e', NextState: 2, Skip: true},
		}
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
			{Transitions: sharedTransitions()},
			{Transitions: sharedTransitions()},
		},
		KeywordLexStates: []gotreesitter.LexState{
			{Transitions: sharedTransitions()},
		},
	}
}

func compactTestPoolsFull() (stringFull bool, transitionFull bool) {
	stringInternMu.Lock()
	stringFull = stringInternLimit > 0 && len(stringInternPool) >= stringInternLimit
	stringInternMu.Unlock()
	transitionInternMu.Lock()
	transitionFull = transitionInternLimit > 0 && len(transitionInternPool) >= transitionInternLimit
	transitionInternMu.Unlock()
	return stringFull, transitionFull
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
	stringFull, wasTransitionFull := compactTestPoolsFull()
	if stringFull {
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
	if !wasTransitionFull && cap(got) != len(got) {
		t.Fatalf("merged/interned transitions cap = %d, want len %d (excess capacity must not be pinned)", cap(got), len(got))
	}
}

// TestLanguageCompactInternsIdenticalTransitions verifies that identical
// transition slices (across LexStates and KeywordLexStates) are interned to
// the same backing array.
func TestLanguageCompactInternsIdenticalTransitions(t *testing.T) {
	if !grammarCompactEnabled || transitionInternLimit == 0 {
		t.Skip("grammar compaction or transition interning disabled")
	}
	if _, transitionFull := compactTestPoolsFull(); transitionFull {
		t.Skip("transition intern pool full")
	}

	lang := newCompactTestLanguage()
	compactDecodedLanguage(lang)

	a := lang.LexStates[0].Transitions
	b := lang.LexStates[1].Transitions
	c := lang.KeywordLexStates[0].Transitions
	if len(a) == 0 || len(b) == 0 || len(c) == 0 {
		t.Fatalf("empty transitions after compaction: %v %v %v", a, b, c)
	}
	if &a[0] != &b[0] {
		t.Fatal("identical LexStates transitions were not interned to the same slice")
	}
	if &a[0] != &c[0] {
		t.Fatal("identical KeywordLexStates transitions were not interned to the same slice")
	}
	if !lexTransitionsEqual(a, b) || !lexTransitionsEqual(a, c) {
		t.Fatalf("interned transitions differ in content: %v %v %v", a, b, c)
	}
	if cap(a) != len(a) {
		t.Fatalf("interned transitions cap = %d, want len %d", cap(a), len(a))
	}
}

// TestCompactDecodedLanguageConcurrentCompaction verifies compactDecodedLanguage
// is race-free under concurrent use (run with -race) and that concurrent
// compactions of distinct languages still deduplicate strings and transitions.
func TestCompactDecodedLanguageConcurrentCompaction(t *testing.T) {
	if !grammarCompactEnabled || stringInternLimit == 0 || transitionInternLimit == 0 {
		t.Skip("grammar compaction disabled")
	}
	if stringFull, transitionFull := compactTestPoolsFull(); stringFull || transitionFull {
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
		if &lang.LexStates[0].Transitions[0] != &first.LexStates[0].Transitions[0] {
			t.Fatalf("langs[%d] transitions do not share pool backing with langs[0]", i)
		}
	}
}
