package engine

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// highlightInjections finds the documents that are embedded in the text of a language.
type highlightInjections struct {
	query   *Query
	resolve HighlighterInjectionResolver
}

// highlighterInjections returns the injections registered for lang, or nil if there are none.
func highlighterInjections(lang *Language) (*highlightInjections, error) {
	if lang == nil {
		return nil, nil
	}
	spec, ok := lookupHighlighterInjection(lang.langName())
	if !ok {
		return nil, nil
	}
	q, err := NewQuery(spec.Query, lang)
	if err != nil {
		return nil, fmt.Errorf("highlighter injection query for %q: %w", lang.langName(), err)
	}
	return &highlightInjections{query: q, resolve: spec.ResolveLanguage}, nil
}

// childInjections returns the injections of an embedded language. A query that does not
// compile finds none.
func (h *Highlighter) childInjections(lang *Language) *highlightInjections {
	in, ok := h.innerInjections[lang]
	if !ok {
		in, _ = highlighterInjections(lang)
		if h.innerInjections == nil {
			h.innerInjections = make(map[*Language]*highlightInjections)
		}
		h.innerInjections[lang] = in
	}
	return in
}

// appendInjectedRanges adds the highlights of the injected documents that touch span to tiers.
func (h *Highlighter) appendInjectedRanges(tree *Tree, source []byte, span highlightSpan, tiers *highlightTiers, strict bool) error {
	if h == nil || tree == nil || h.injections == nil || len(source) == 0 {
		return nil
	}
	h.injectedCalls++
	defer h.dropUnusedInjectedLayers()
	doc := highlightDocument{tree: tree, lang: h.lang, source: source, injections: h.injections, patterns: h.query.PatternCount()}
	_, _, err := h.appendInnerLayers(doc, span, tiers, strict)
	return err
}

// highlightDocument is a document that may have others in it.
type highlightDocument struct {
	tree       *Tree
	lang       *Language
	source     []byte
	injections *highlightInjections
	patterns   int    // of its highlight query
	outer      string // the language around it, if it is itself embedded
	depth      int
}

// appendInnerLayers adds the highlights of the documents in doc that touch span to tiers. It
// returns their layers, and whether these hold all there is to find in the part of the text.
func (h *Highlighter) appendInnerLayers(doc highlightDocument, span highlightSpan, tiers *highlightTiers, strict bool) (layers []*injectedLayer, whole bool, err error) {
	if doc.injections == nil || doc.depth >= defaultMaxInjectionDepth {
		return nil, true, nil
	}
	whole = true
	self := doc.lang.langName()
	for _, inj := range doc.injections.query.injections(doc.tree, doc.lang, doc.source, doc.outer, self, span) {
		ctx, ok := doc.injections.context(inj, doc.source)
		if !ok {
			continue
		}
		part := span.inside(ctx.start, uint32(len(ctx.source)))
		if part.start >= part.end {
			continue
		}
		ctx.outer, ctx.depth = self, doc.depth+1
		key := injectedLayerKey{ctx.lang, ctx.cacheKey, ctx.querySource, string(ctx.source), partsKey(ctx.parts), ctx.outer, ctx.depth}
		var layer *injectedLayer
		if ctx.tokenSourceFactory == nil {
			layer = h.injectedLayers[key]
		}
		if layer == nil {
			var all bool
			if layer, all, err = h.collectInjectedLayer(ctx, part, strict); err != nil {
				return layers, false, err
			}
			if all {
				if h.injectedLayers == nil {
					h.injectedLayers = make(map[injectedLayerKey]*injectedLayer)
				}
				h.injectedLayers[key] = layer
			}
			whole = whole && all
		}
		layer.use(h.injectedCalls)
		layers = append(layers, layer)
		tiers.merge(&layer.tiers, ctx.start, doc.patterns)
	}
	return layers, whole, nil
}

// injectedLayerKey is everything that the highlights of an injected document depend on.
type injectedLayerKey struct {
	lang        *Language
	cacheKey    string
	querySource string
	text        string
	parts       string // the places of the parts of text that count, if not all of it does
	outer       string // the language around it, which a pattern can name with injection.parent
	depth       int
}

func partsKey(parts []Range) string {
	if parts == nil {
		return ""
	}
	key := make([]byte, 0, 8*len(parts))
	for _, r := range parts {
		key = binary.LittleEndian.AppendUint32(key, r.StartByte)
		key = binary.LittleEndian.AppendUint32(key, r.EndByte)
	}
	return string(key)
}

// injectedLayer holds all highlights of an injected document with those of the documents
// inside of it, and the number of the last call that used them.
type injectedLayer struct {
	tiers highlightTiers
	inner []*injectedLayer
	call  uint
}

func (l *injectedLayer) use(call uint) {
	l.call = call
	for _, inner := range l.inner {
		inner.use(call)
	}
}

func (h *Highlighter) dropUnusedInjectedLayers() {
	for key, layer := range h.injectedLayers {
		if layer.call != h.injectedCalls {
			delete(h.injectedLayers, key)
		}
	}
}

type injectedHighlightContext struct {
	lang               *Language
	querySource        string
	tokenSourceFactory func(source []byte) TokenSource
	cacheKey           string
	source             []byte
	start              uint32
	parts              []Range // of source that belong to the document; nil for all of it
	outer              string  // the language around it
	depth              int
}

func (in *highlightInjections) context(inj Injection, source []byte) (injectedHighlightContext, bool) {
	span, parts := injectionSpan(inj.Ranges)
	hint := normalizeInjectionLanguageHint(inj.Language)
	if hint == "" || span.StartByte >= span.EndByte {
		return injectedHighlightContext{}, false
	}
	lang, query, tokenSourceFactory, ok := in.resolve(hint)
	if !ok || lang == nil || strings.TrimSpace(query) == "" {
		return injectedHighlightContext{}, false
	}
	return injectedHighlightContext{
		lang:               lang,
		querySource:        query,
		tokenSourceFactory: tokenSourceFactory,
		cacheKey:           injectedHighlightCacheKey(lang, hint),
		source:             source[span.StartByte:span.EndByte],
		start:              span.StartByte,
		parts:              parts,
	}, true
}

func injectedHighlightCacheKey(lang *Language, fallback string) string {
	if lang.langName() != "" {
		return lang.langName()
	}
	return fallback
}

// collectInjectedLayer returns the highlights of an injected document that touch span, and
// possibly others. It reports whether they are the highlights of the whole text, and a later
// parse of the same text can only find the same.
func (h *Highlighter) collectInjectedLayer(ctx injectedHighlightContext, span highlightSpan, strict bool) (*injectedLayer, bool, error) {
	layer := &injectedLayer{}
	childTree, err := h.parseHighlightInjection(ctx, ctx.source, ctx.parts, strict)
	if childTree == nil {
		return layer, false, err
	}
	defer childTree.Release()

	childQuery, ok := h.childHighlightQuery(ctx.cacheKey, ctx.querySource, ctx.lang)
	if !ok {
		return layer, false, nil
	}
	wrap, wrappable := lookupHighlightFragmentWrapper(ctx.cacheKey)
	if wrappable {
		span = wholeDocument // only a document without any highlight is wrapped
	}
	whole := span.start == 0 && uint64(span.end) >= uint64(len(ctx.source)) &&
		!childTree.ParseStoppedEarly() && ctx.tokenSourceFactory == nil
	layer.tiers = collectHighlightTiers(childQuery, childTree, span)
	if wrappable && layer.tiers.empty() {
		var wrappedWhole bool
		layer.tiers, wrappedWhole, err = h.collectWrappedHighlightRanges(ctx, childQuery, wrap.prefix, wrap.suffix, strict)
		if err != nil {
			return layer, false, err
		}
		whole = whole && wrappedWhole
	}
	if ctx.parts != nil {
		layer.tiers.keepWithin(ctx.parts)
	}
	var innerWhole bool
	layer.inner, innerWhole, err = h.appendInnerLayers(highlightDocument{
		tree: childTree, lang: ctx.lang, source: ctx.source, injections: h.childInjections(ctx.lang),
		patterns: childQuery.PatternCount(), outer: ctx.outer, depth: ctx.depth,
	}, span, &layer.tiers, strict)
	return layer, whole && innerWhole, err
}

func (h *Highlighter) childHighlightQuery(cacheKey string, querySource string, lang *Language) (*Query, bool) {
	// Combine the language pointer, resolver key, and exact query source so
	// queries compiled for different languages or sources are never confused.
	compositeKey := childQueryKey{lang: lang, cacheKey: cacheKey, querySource: querySource}
	if h.childQueries != nil {
		if childQuery := h.childQueries[compositeKey]; childQuery != nil {
			return childQuery, true
		}
	}
	childQuery, err := NewQuery(querySource, lang)
	if err != nil {
		return nil, false
	}
	disableNonHighlightCaptures(childQuery)
	if h.childQueries == nil {
		h.childQueries = make(map[childQueryKey]*Query)
	}
	h.childQueries[compositeKey] = childQuery
	return childQuery, true
}

func (h *Highlighter) collectWrappedHighlightRanges(ctx injectedHighlightContext, childQuery *Query, prefix, suffix string, strict bool) (highlightTiers, bool, error) {
	wrapped := make([]byte, 0, len(prefix)+len(ctx.source)+len(suffix))
	wrapped = append(wrapped, []byte(prefix)...)
	wrapped = append(wrapped, ctx.source...)
	wrapped = append(wrapped, []byte(suffix)...)

	offset := uint32(len(prefix))
	var parts []Range
	if ctx.parts != nil {
		at := pointForByte(wrapped, offset)
		for _, r := range ctx.parts {
			parts = append(parts, Range{StartByte: offset + r.StartByte, EndByte: offset + r.EndByte,
				StartPoint: addPointDelta(at, r.StartPoint), EndPoint: addPointDelta(at, r.EndPoint)})
		}
		first, last := &parts[0], &parts[len(parts)-1]
		first.StartByte, first.StartPoint = 0, Point{}
		last.EndByte, last.EndPoint = uint32(len(wrapped)), pointForByte(wrapped, uint32(len(wrapped)))
	}
	wrappedTree, err := h.parseHighlightInjection(ctx, wrapped, parts, strict)
	if wrappedTree == nil {
		return highlightTiers{}, false, err
	}
	defer wrappedTree.Release()

	layer := collectHighlightTiers(childQuery, wrappedTree, wholeDocument)
	layer.clip(offset, offset+uint32(len(ctx.source)))
	return layer, !wrappedTree.ParseStoppedEarly(), nil
}

func (h *Highlighter) parseHighlightInjection(ctx injectedHighlightContext, source []byte, parts []Range, strict bool) (*Tree, error) {
	tree, err := h.parseInjectedTree(ctx.lang, ctx.tokenSourceFactory, source, parts)
	if strict && err == nil {
		err = parseStoppedEarlyError(tree)
	}
	if err != nil || tree.RootNode() == nil {
		tree.Release()
		if strict {
			return nil, err
		}
		return nil, nil
	}
	return tree, nil
}

func (h *Highlighter) parseInjectedTree(lang *Language, tokenSourceFactory func(source []byte) TokenSource, source []byte, parts []Range) (*Tree, error) {
	childParser := h.newInjectedParser(lang)
	childParser.SetIncludedRanges(parts)
	if tokenSourceFactory != nil {
		return childParser.ParseWithTokenSource(source, tokenSourceFactory(source))
	}
	return childParser.Parse(source)
}

func (h *Highlighter) newInjectedParser(lang *Language) *Parser {
	childParser := NewParser(lang)
	// Injected parses must inherit the document parser's timeout and
	// cancellation flag; otherwise a large injected block ignores the
	// caller's configured bound and can run unbounded.
	if h != nil && h.parser != nil {
		childParser.SetTimeoutMicros(h.parser.TimeoutMicros())
		childParser.SetCancellationFlag(h.parser.CancellationFlag())
		childParser.SetParseWorkLimits(h.parser.ParseWorkLimits())
		childParser.SetMemoryBudgetBytes(h.parser.MemoryBudgetBytes())
	}
	return childParser
}

// collectHighlightTiers runs a child highlight query over the nodes of an injected tree
// that touch span.
func collectHighlightTiers(q *Query, tree *Tree, span highlightSpan) highlightTiers {
	var tiers highlightTiers
	if q == nil || tree == nil {
		return tiers
	}
	if o := ccoreDirectOwnerOf(tree.RootNode()); o != nil {
		if _, ok := o.highlightMatches(q, tree.RootNode(), tree.Language(), tree.Source(), nil, span, &tiers); ok {
			return tiers
		}
	}
	if matches := q.Execute(tree); len(matches) > 0 {
		tiers.base = make([]HighlightRange, 0, len(matches)*2)
		tiers.addMatches(q, matches, 0)
	}
	return tiers
}
