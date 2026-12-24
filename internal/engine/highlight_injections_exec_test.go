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
		Query: `((content) @injection.content @injection.language (#strip! @injection.language "^[^:]+:|:.+$") (#offset! @injection.content 0 14 0 0) (#set! injection.include-children))`,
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

// TestInjectedLayersAreKept wants a call to parse only the injected documents that the
// last call did not see, and to keep nothing that a later parse could change.
func TestInjectedLayersAreKept(t *testing.T) {
	parentLang := buildContainerLanguage()
	parentLang.StandaloneFields().LanguageName = "kept_layers_container"
	childLang := buildArithmeticLanguage()
	var factory func([]byte) TokenSource
	RegisterHighlighterInjection(parentLang.langName(), HighlighterInjectionSpec{
		Query: `((content) @injection.content (#set! injection.language "child") (#set! injection.include-children))`,
		ResolveLanguage: func(string) (*Language, string, func([]byte) TokenSource, bool) {
			return childLang, `(NUMBER) @number`, factory, true
		},
	})
	newHighlighter := func(opts ...HighlighterOption) *Highlighter {
		h, err := NewHighlighter(parentLang, `(document) @doc`, opts...)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	kept := func(h *Highlighter, text string) *injectedLayer {
		return h.injectedLayers[injectedLayerKey{childLang, injectedHighlightCacheKey(childLang, "child"), `(NUMBER) @number`, text, ""}]
	}

	h := newHighlighter()
	want := formatHighlightRanges(h.Highlight([]byte("[1+2]")))
	first := kept(h, "1+2")
	if first == nil {
		t.Fatal("the first call kept nothing")
	}
	if got := formatHighlightRanges(h.Highlight([]byte("[1+2]"))); got != want || kept(h, "1+2") != first {
		t.Errorf("the same text again: highlights %s, want %s; parsed again: %v", got, want, kept(h, "1+2") != first)
	}
	h.Highlight([]byte("[3+4]"))
	if kept(h, "3+4") == nil || len(h.injectedLayers) != 1 {
		t.Errorf("after a change the highlighter keeps %d documents, want only the new one", len(h.injectedLayers))
	}

	h = newHighlighter()
	source := []byte("[1+2]")
	tree := h.parse(source, nil)
	h.HighlightTreeRange(tree, 1, 3)
	if len(h.injectedLayers) != 0 {
		t.Error("the highlights of a part were kept as those of the whole text")
	}
	h.HighlightTreeRange(tree, 0, 5)
	if first = kept(h, "1+2"); first == nil {
		t.Fatal("a range around the whole text kept nothing")
	}
	if got := formatHighlightRanges(h.HighlightTreeRange(tree, 1, 3)); got != "1-2:number 2-3:doc" || kept(h, "1+2") != first {
		t.Errorf("a part of a kept text: highlights %s; parsed again: %v", got, kept(h, "1+2") != first)
	}

	h = newHighlighter()
	source = append(append([]byte{'['}, bigArithmeticSource(20_000)...), ']')
	tree = h.parse(source, nil)
	h.parser.SetTimeoutMicros(1)
	stopped := h.HighlightTreeRange(tree, 0, uint32(len(source)))
	h.parser.SetTimeoutMicros(0)
	if all := h.HighlightTreeRange(tree, 0, uint32(len(source))); len(all) != 40_003 || len(stopped) >= len(all) {
		t.Errorf("%d highlights after a parse that ran out of time with %d, want 40003", len(all), len(stopped))
	}

	factory = func([]byte) TokenSource { return &oneNumberSource{} }
	h = newHighlighter()
	if got := formatHighlightRanges(h.Highlight([]byte("[1]"))); got != "0-1:doc 1-2:number 2-3:doc" || len(h.injectedLayers) != 0 {
		t.Errorf("with a token source of the caller: highlights %s, %d documents kept, want none", got, len(h.injectedLayers))
	}

	factory = nil
	h = newHighlighter()
	h.Highlight([]byte("[1]"))
	if kept(h, "1") == nil {
		t.Fatal("expected [1] to be kept when factory is nil")
	}
	called := 0
	factory = func([]byte) TokenSource {
		called++
		return &oneNumberSource{}
	}
	if got := formatHighlightRanges(h.Highlight([]byte("[1]"))); got != "0-1:doc 1-2:number 2-3:doc" || called != 1 || len(h.injectedLayers) != 0 {
		t.Errorf("same highlighter switched to custom token source: highlights %s, called=%d, kept=%d, want called=1 kept=0", got, called, len(h.injectedLayers))
	}
}

// oneNumberSource returns the tokens of the text "1".
type oneNumberSource struct{ done bool }

func (s *oneNumberSource) Next() Token {
	end := Point{Column: 1}
	if s.done {
		return Token{StartByte: 1, EndByte: 1, StartPoint: end, EndPoint: end}
	}
	s.done = true
	return Token{Symbol: 1, EndByte: 1, EndPoint: end}
}
