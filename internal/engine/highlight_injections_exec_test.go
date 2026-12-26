package engine

import (
	"math/rand"
	"slices"
	"testing"
)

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
		return h.injectedLayers[injectedLayerKey{childLang, injectedHighlightCacheKey(childLang, "child"), `(NUMBER) @number`, text, "", "kept_layers_container", 1}]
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
	if first = kept(h, "1+2"); first == nil || first.tree == nil {
		t.Fatal("a part of the text did not keep the tree of the document")
	}
	parsed := first.tree
	source[1] = 'x' // the caller uses its buffer for something else
	if got := string(parsed.Source()); got != "1+2" {
		t.Errorf("the kept tree has the text %q, want its own copy of 1+2", got)
	}
	source[1] = '1'
	if got := formatHighlightRanges(h.HighlightTreeRange(tree, 2, 4)); got != "2-3:doc 3-4:number" || kept(h, "1+2").tree != parsed {
		t.Errorf("another part of the text: highlights %s; parsed again: %v", got, kept(h, "1+2").tree != parsed)
	}
	h.HighlightTreeRange(tree, 0, 5)
	if first = kept(h, "1+2"); first == nil || first.tree != nil {
		t.Fatal("a range around the whole text did not keep its highlights in place of the tree")
	}
	if !parsed.released {
		t.Error("the tree was not released")
	}
	if got := formatHighlightRanges(h.HighlightTreeRange(tree, 1, 3)); got != "1-2:number 2-3:doc" || kept(h, "1+2") != first {
		t.Errorf("a part of a kept text: highlights %s; parsed again: %v", got, kept(h, "1+2") != first)
	}
	h.HighlightTreeRange(h.parse([]byte("[3+4]"), nil), 1, 3)
	if first = kept(h, "3+4"); first == nil || first.tree == nil || len(h.injectedLayers) != 1 {
		t.Fatalf("after a change %d documents are kept, want only the tree of the new one", len(h.injectedLayers))
	}
	parsed = first.tree
	h.HighlightTreeRange(tree, 0, 1)
	if len(h.injectedLayers) != 0 || !parsed.released {
		t.Errorf("a part without injected text: %d documents kept, want none; tree released: %v", len(h.injectedLayers), parsed.released)
	}

	h = newHighlighter()
	source = append(append([]byte{'['}, bigArithmeticSource(20_000)...), ']')
	tree = h.parse(source, nil)
	h.parser.SetTimeoutMicros(1)
	h.HighlightTreeRange(tree, 5, 9)
	if len(h.injectedLayers) != 0 {
		t.Error("the tree of a parse that ran out of time was kept")
	}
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

// TestInnerLayersAreKept checks that a document inside of an injected one stays kept while that
// one does not change, so that an edit next to it does not parse it again.
func TestInnerLayersAreKept(t *testing.T) {
	outer, sum, number := buildContainerLanguage(), buildArithmeticLanguage(), buildArithmeticLanguage()
	for lang, name := range map[*Language]string{outer: "inner_layers_outer", sum: "inner_layers_sum", number: "inner_layers_number"} {
		lang.StandaloneFields().LanguageName = name
	}
	var factory func([]byte) TokenSource
	register := func(parent *Language, query string, child *Language) {
		RegisterHighlighterInjection(parent.langName(), HighlighterInjectionSpec{
			Query: query,
			ResolveLanguage: func(string) (*Language, string, func([]byte) TokenSource, bool) {
				if child == number {
					return child, `(NUMBER) @number`, factory, true
				}
				return child, `(NUMBER) @number`, nil, true
			},
		})
	}
	register(outer, `((content) @injection.content (#set! injection.language "sum") (#set! injection.include-children))`, sum)
	register(sum, `((NUMBER) @injection.content (#set! injection.language "number"))`, number)

	h, err := NewHighlighter(outer, `(document) @doc`)
	if err != nil {
		t.Fatal(err)
	}
	kept := func(text string) *injectedLayer {
		return h.injectedLayers[injectedLayerKey{number, "inner_layers_number", `(NUMBER) @number`, text, "", "inner_layers_sum", 2}]
	}
	h.Highlight([]byte("[1+2]"))
	one := kept("1")
	if one == nil || kept("2") == nil {
		t.Fatal("the first call did not keep the numbers")
	}
	h.Highlight([]byte("[1+2]"))
	h.Highlight([]byte("[1+3]"))
	if kept("1") != one {
		t.Error("the number 1, which did not change, was parsed again")
	}
	if kept("3") == nil || kept("2") != nil || len(h.injectedLayers) != 3 {
		t.Errorf("the highlighter keeps %d documents, want the sum and its two numbers", len(h.injectedLayers))
	}

	// What a token source of the caller finds can change, and so can all that is around it.
	factory = func([]byte) TokenSource { return &oneNumberSource{} }
	h.Highlight([]byte("[3+4]"))
	if len(h.injectedLayers) != 0 {
		t.Errorf("numbers with a token source of the caller: %d documents kept, want none", len(h.injectedLayers))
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

// TestRangesWithin compares rangesWithin with a look at every single byte.
func TestRangesWithin(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	random := func(n int) (ranges []Range) {
		at := uint32(0)
		for range n {
			start := at + uint32(rng.Intn(4))
			at = start + 1 + uint32(rng.Intn(5))
			ranges = append(ranges, Range{StartByte: start, EndByte: at, StartPoint: Point{Column: start}, EndPoint: Point{Column: at}})
		}
		return ranges
	}
	bytesOf := func(ranges []Range) (bytes []uint32) {
		for _, r := range ranges {
			for at := r.StartByte; at < r.EndByte; at++ {
				bytes = append(bytes, at)
			}
		}
		return bytes
	}
	for range 2000 {
		ranges, outer := random(rng.Intn(4)), random(1+rng.Intn(9))
		ranges = ranges[min(len(ranges), rng.Intn(3)):]
		within := bytesOf(outer)
		want := slices.DeleteFunc(bytesOf(ranges), func(at uint32) bool { return !slices.Contains(within, at) })
		both := rangesWithin(ranges, outer)
		if got := bytesOf(both); !slices.Equal(got, want) {
			t.Fatalf("%v within %v: got bytes %v, want %v", ranges, outer, got, want)
		}
		for _, r := range both {
			if r.StartByte >= r.EndByte || r.StartPoint.Column != r.StartByte || r.EndPoint.Column != r.EndByte {
				t.Fatalf("%v within %v: %v has wrong points or no text", ranges, outer, r)
			}
		}
	}
}

func TestHighlighterInjectionReuseMatchesFresh(t *testing.T) {
	outerLang := buildContainerLanguage()
	outerLang.StandaloneFields().LanguageName = "reuse_outer_container"
	midLang := buildArithmeticLanguage()
	midLang.StandaloneFields().LanguageName = "reuse_mid_arith"
	leafLang := buildArithmeticLanguage()
	leafLang.StandaloneFields().LanguageName = "reuse_leaf_arith"

	RegisterHighlighterInjection(outerLang.langName(), HighlighterInjectionSpec{
		Query: `((content) @injection.content (#set! injection.language "mid") (#set! injection.include-children))`,
		ResolveLanguage: func(hint string) (*Language, string, func([]byte) TokenSource, bool) {
			if hint == "mid" {
				return midLang, `(NUMBER) @mid`, nil, true
			}
			return nil, "", nil, false
		},
	})
	RegisterHighlighterInjection(midLang.langName(), HighlighterInjectionSpec{
		Query: `((NUMBER) @injection.content (#set! injection.language "leaf"))`,
		ResolveLanguage: func(hint string) (*Language, string, func([]byte) TokenSource, bool) {
			if hint == "leaf" {
				return leafLang, `(NUMBER) @number`, nil, true
			}
			return nil, "", nil, false
		},
	})

	// Also exercise combined injections and range clearing (parts != nil -> nil).
	combinedOuter := buildContainerLanguage()
	combinedOuter.StandaloneFields().LanguageName = "reuse_combined_container"
	RegisterHighlighterInjection(combinedOuter.langName(), HighlighterInjectionSpec{
		Query: `((content) @injection.content (#set! injection.language "leaf") (#set! injection.include-children) (#set! injection.combined))`,
		ResolveLanguage: func(hint string) (*Language, string, func([]byte) TokenSource, bool) {
			if hint == "leaf" {
				return leafLang, `(NUMBER) @number`, nil, true
			}
			return nil, "", nil, false
		},
	})

	compareFresh := func(t *testing.T, h *Highlighter, lang *Language, query string, src []byte, start, end uint32) {
		t.Helper()
		fresh, err := NewHighlighter(lang, query)
		if err != nil {
			t.Fatal(err)
		}
		var got, want []HighlightRange
		if start == 0 && end == uint32(len(src)) {
			got = slices.Clone(h.Highlight(src))
			want = fresh.Highlight(src)
		} else {
			tree := h.parse(src, nil)
			defer tree.Release()
			got = slices.Clone(h.HighlightTreeRange(tree, start, end))
			ftree := fresh.parse(src, nil)
			defer ftree.Release()
			want = fresh.HighlightTreeRange(ftree, start, end)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("range [%d,%d) of %q:\ngot:  %v\nwant: %v", start, end, src, formatHighlightRanges(got), formatHighlightRanges(want))
		}
	}

	h, err := NewHighlighter(outerLang, `(document) @doc`)
	if err != nil {
		t.Fatal(err)
	}
	nestedInputs := [][]byte{
		[]byte("[1+2]"),
		[]byte("[10+20]"),
		[]byte("[3+4+5+6]"),
		[]byte("[7+8]"),
	}
	var cachedMid, cachedLeaf *Parser
	for i, src := range nestedInputs {
		compareFresh(t, h, outerLang, `(document) @doc`, src, 0, uint32(len(src)))
		if i == 0 {
			cachedMid = h.injectedParsers[midLang]
			cachedLeaf = h.injectedParsers[leafLang]
			if cachedMid == nil || cachedLeaf == nil {
				t.Fatalf("expected cached injected parsers for mid and leaf, got mid=%v leaf=%v", cachedMid, cachedLeaf)
			}
			if h.injectedHighlightCursor == nil {
				t.Fatal("expected injectedHighlightCursor to be populated after nested highlight")
			}
		} else {
			if h.injectedParsers[midLang] != cachedMid || h.injectedParsers[leafLang] != cachedLeaf {
				t.Fatal("injected parser was recreated instead of reused")
			}
		}
		if h.injectionQueryCursor.coreCursor != nil || h.injectionQueryCursor.coreNodeCursor != nil {
			t.Fatal("injectionQueryCursor retained active core/node cursor after Highlight returned")
		}
		if len(h.injectionScratch) != 0 {
			t.Fatalf("injectionScratch length = %d after Highlight returned, want 0", len(h.injectionScratch))
		}
	}

	// Partial range highlight exercises combined injections + recursive scratch slicing.
	hc, err := NewHighlighter(combinedOuter, `(document) @doc`)
	if err != nil {
		t.Fatal(err)
	}
	combSrc := []byte("[1+2]")
	compareFresh(t, hc, combinedOuter, `(document) @doc`, combSrc, 1, 3)
	compareFresh(t, hc, combinedOuter, `(document) @doc`, combSrc, 0, uint32(len(combSrc)))
	// Switch to a non-combined leaf parse after multi-range parse so IncludedRanges resets to nil.
	combSrc2 := []byte("[99+100]")
	compareFresh(t, hc, combinedOuter, `(document) @doc`, combSrc2, 0, uint32(len(combSrc2)))
	// Verify dynamic limit updates propagate to an already-cached injected parser.
	hc.parser.SetTimeoutMicros(1)
	hc.parser.SetParseWorkLimits(ParseWorkLimits{IterationLimit: 17, NodeLimit: 29})
	hc.parser.SetMemoryBudgetBytes(1 << 20)
	var cancel uint32 = 1
	hc.parser.SetCancellationFlag(&cancel)
	gotParser := hc.injectedParser(leafLang)
	if gotParser.TimeoutMicros() != 1 || gotParser.CancellationFlag() != &cancel ||
		gotParser.ParseWorkLimits() != (ParseWorkLimits{IterationLimit: 17, NodeLimit: 29}) ||
		gotParser.MemoryBudgetBytes() != 1<<20 {
		t.Fatalf("cached injected parser did not sync updated parent parser limits: timeout=%d cancel=%v limits=%+v mem=%d",
			gotParser.TimeoutMicros(), gotParser.CancellationFlag(), gotParser.ParseWorkLimits(), gotParser.MemoryBudgetBytes())
	}
	// Reset limits back to zero and verify IncludedRanges(nil) works on the cached parser.
	hc.parser.SetTimeoutMicros(0)
	hc.parser.SetCancellationFlag(nil)
	hc.parser.SetParseWorkLimits(ParseWorkLimits{})
	hc.parser.SetMemoryBudgetBytes(0)
	childTree, err := hc.parseInjectedTree(leafLang, nil, []byte("12+34"), nil)
	if err != nil || childTree == nil || childTree.ParseStoppedEarly() {
		t.Fatalf("cached parser failed to clear limits/ranges: tree=%v err=%v", childTree, err)
	}
	childTree.Release()
}
