package engine

import "testing"

func TestChildHighlightQueryCacheIncludesQuerySource(t *testing.T) {
	lang := queryTestLanguage()
	h := &Highlighter{childQueries: make(map[childQueryKey]*Query)}

	first, ok := h.childHighlightQuery("shared-language", `(identifier) @first`, lang)
	if !ok {
		t.Fatal("first child query did not compile")
	}
	firstAgain, ok := h.childHighlightQuery("shared-language", `(identifier) @first`, lang)
	if !ok {
		t.Fatal("repeated child query did not compile")
	}
	if firstAgain != first {
		t.Fatal("identical resolver query sources did not reuse one cached query")
	}

	second, ok := h.childHighlightQuery("shared-language", `(identifier) @second`, lang)
	if !ok {
		t.Fatal("second child query did not compile")
	}
	if first == second {
		t.Fatal("different resolver query sources reused one cached query")
	}

	matches := second.Execute(buildSimpleTree(lang))
	if len(matches) != 1 || len(matches[0].Captures) != 1 || matches[0].Captures[0].CaptureName != "second" {
		t.Fatalf("second query captures = %#v, want @second", matches)
	}
}

func TestHighlightInjectionUsesEffectiveCaptures(t *testing.T) {
	parentLang := buildContainerLanguage()
	parentLang.StandaloneFields().LanguageName = "a2_effective_highlight_container"
	childLang := buildArithmeticLanguage()
	var hints []string
	RegisterHighlighterInjection(parentLang.langName(), HighlighterInjectionSpec{
		Query: `((content) @injection.content @injection.language (#strip! @injection.language "^[^:]+:|:.+$") (#offset! @injection.content 0 14 0 0))`,
		ResolveLanguage: func(hint string) (*Language, string, func([]byte) TokenSource, bool) {
			hints = append(hints, hint)
			if hint != "arithmetic" {
				return nil, "", nil, false
			}
			return childLang, `(NUMBER) @number`, nil, true
		},
	})
	h, err := NewHighlighter(parentLang, `(document) @doc`)
	if err != nil {
		t.Fatal(err)
	}
	source := []byte("[zz:arithmetic:42+77]")
	got := formatHighlightRanges(h.Highlight(source))
	if len(hints) == 0 || hints[0] != "arithmetic" {
		t.Fatalf("resolver hints = %q, want first hint %q", hints, "arithmetic")
	}
	want := "0-15:doc 15-17:number 17-18:doc 18-20:number 20-21:doc"
	if got != want {
		t.Fatalf("highlight = %s, want %s (hints %q)", got, want, hints)
	}
}
