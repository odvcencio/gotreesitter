package engine

import (
	"math"
	"testing"
)

func TestValidateLanguageKeywordLexTablesAndCaptureToken(t *testing.T) {
	makeLang := func() *Language {
		return NewLanguage(&LanguageFields{
			SymbolCount:    2,
			TokenCount:     2,
			StateCount:     1,
			SymbolMetadata: []SymbolMetadata{{Visible: false, Named: false}, {Visible: true, Named: true}},
			SymbolNames:    []string{"end", "id"},
			LexModes:       []LexMode{{LexState: 0}},
			LexStates:      []LexState{{AcceptToken: 1, Default: -1, EOF: -1}},
		})
	}

	t.Run("valid keyword tables pass", func(t *testing.T) {
		lang := makeLang()
		sf := lang.StandaloneFields()
		sf.KeywordLexStates = []LexState{{AcceptToken: 1, Default: -1, EOF: -1}}
		sf.KeywordCaptureToken = 1
		if err := validateLanguageLexTables(lang); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("invalid KeywordLexStates AcceptToken", func(t *testing.T) {
		lang := makeLang()
		lang.StandaloneFields().KeywordLexStates = []LexState{{AcceptToken: 9, Default: -1, EOF: -1}}
		if err := validateLanguageLexTables(lang); err == nil {
			t.Fatal("expected error for out-of-range KeywordLexStates.AcceptToken")
		}
	})

	t.Run("invalid KeywordLexStates NextState", func(t *testing.T) {
		lang := makeLang()
		lang.StandaloneFields().KeywordLexStates = []LexState{{
			Default:     -1,
			EOF:         -1,
			Transitions: []LexTransition{{Lo: 'a', Hi: 'z', NextState: 3}},
		}}
		if err := validateLanguageLexTables(lang); err == nil {
			t.Fatal("expected error for out-of-range KeywordLexStates transition NextState")
		}
	})

	t.Run("invalid KeywordCaptureToken", func(t *testing.T) {
		lang := makeLang()
		lang.StandaloneFields().KeywordCaptureToken = 5
		if err := validateLanguageLexTables(lang); err == nil {
			t.Fatal("expected error for out-of-range KeywordCaptureToken")
		}
	})
}

func TestAddOffsetComponentClampsUpperBound(t *testing.T) {
	if got := addOffsetComponent(math.MaxUint32, 10); got != math.MaxUint32 {
		t.Fatalf("got %d, want MaxUint32", got)
	}
	if got := addOffsetComponent(5, -10); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}

func TestChildHighlightQueryCacheIncludesLanguagePointer(t *testing.T) {
	langA := queryTestLanguage()
	langB := queryTestLanguage()
	h := &Highlighter{}

	qa, ok := h.childHighlightQuery("same-key", `(identifier) @a`, langA)
	if !ok {
		t.Fatal("langA query did not compile")
	}
	qb, ok := h.childHighlightQuery("same-key", `(identifier) @a`, langB)
	if !ok {
		t.Fatal("langB query did not compile")
	}
	if qa == qb {
		t.Fatal("different *Language pointers unexpectedly shared a cached child query")
	}
}

func TestNewInjectedParserCopiesWorkLimitsAndMemoryBudget(t *testing.T) {
	parentLang := queryTestLanguage()
	childLang := queryTestLanguage()
	h := &Highlighter{parser: NewParser(parentLang)}
	wantLimits := ParseWorkLimits{IterationLimit: 123, NodeLimit: 456}
	h.parser.SetParseWorkLimits(wantLimits)
	h.parser.SetMemoryBudgetBytes(1 << 20)

	child := h.newInjectedParser(childLang)
	if got := child.ParseWorkLimits(); got != wantLimits {
		t.Fatalf("ParseWorkLimits = %+v, want %+v", got, wantLimits)
	}
	if got := child.MemoryBudgetBytes(); got != 1<<20 {
		t.Fatalf("MemoryBudgetBytes = %d, want %d", got, 1<<20)
	}
}
