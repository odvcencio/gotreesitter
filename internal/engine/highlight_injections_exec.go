package engine

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter/internal/query"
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
	start := len(h.injectionScratch)
	var found []Injection
	h.injectionScratch, found = doc.injections.query.injectionsReuse(doc.tree, doc.lang, doc.source, doc.outer, self, span, &h.injectionQueryCursor, h.injectionScratch)
	defer func() {
		clear(h.injectionScratch[start:])
		h.injectionScratch = h.injectionScratch[:start]
	}()
	for _, inj := range found {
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
		if layer == nil || layer.tree != nil {
			var keep bool
			layer, keep, err = h.collectInjectedLayer(ctx, layer, part, strict)
			if !keep {
				delete(h.injectedLayers, key)
			} else if h.injectedLayers == nil {
				h.injectedLayers = map[injectedLayerKey]*injectedLayer{key: layer}
			} else {
				h.injectedLayers[key] = layer
			}
			if err != nil {
				return layers, false, err
			}
			whole = whole && keep && layer.tree == nil
		}
		layer.use(h.injectedCalls)
		layers = append(layers, layer)
		tiers.merge(&layer.tiers, part, ctx.start, doc.patterns)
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

// injectedLayer is what the highlighter keeps of an injected document: all the highlights in
// it with those of the documents inside of it. While it has seen only a part of the text, it
// keeps the tree instead, to find the highlights of another part.
type injectedLayer struct {
	tiers highlightTiers // with a tree, those of the part that the last call asked for
	inner []*injectedLayer
	tree  *Tree
	call  uint // the number of the last call that used the layer
}

func (l *injectedLayer) use(call uint) {
	l.call = call
	for _, inner := range l.inner {
		inner.use(call)
	}
}

func (l *injectedLayer) releaseTree() {
	if l.tree != nil {
		l.tree.Release()
		l.tree = nil
	}
}

func (h *Highlighter) dropUnusedInjectedLayers() {
	for key, layer := range h.injectedLayers {
		if layer.call != h.injectedCalls {
			layer.releaseTree()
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

// collectInjectedLayer finds the highlights of an injected document that touch span, and
// possibly others. layer is what the highlighter has of the document, or nil. It reports
// whether to keep the result: a later parse of the same text can only find the same.
func (h *Highlighter) collectInjectedLayer(ctx injectedHighlightContext, layer *injectedLayer, span highlightSpan, strict bool) (_ *injectedLayer, keep bool, err error) {
	if layer == nil {
		layer = &injectedLayer{}
	}
	query, ok := h.childHighlightQuery(ctx.cacheKey, ctx.querySource, ctx.lang)
	if !ok {
		return layer, false, nil
	}
	wrap, wrappable := lookupHighlightFragmentWrapper(ctx.cacheKey)
	if wrappable {
		span = wholeDocument // only a document without any highlight is wrapped
	}
	partial := span.start > 0 || uint64(span.end) < uint64(len(ctx.source))
	if layer.tree == nil {
		if partial {
			ctx.source = slices.Clone(ctx.source) // the caller can use its buffer again before the next call
		}
		if layer.tree, err = h.parseHighlightInjection(ctx, strict); layer.tree == nil {
			return layer, false, err
		}
	}
	defer func() {
		if !partial || !keep {
			layer.releaseTree()
		}
	}()
	complete := !layer.tree.ParseStoppedEarly() && ctx.tokenSourceFactory == nil
	layer.tiers = h.collectHighlightTiers(query, layer.tree, span)
	from, size := uint32(0), uint32(len(ctx.source))
	fragment := wrappable && layer.tiers.empty() && (wrap.except == "" || !bytes.HasPrefix(bytes.TrimSpace(ctx.source), []byte(wrap.except)))
	if fragment {
		ctx, from = ctx.wrapped(wrap), uint32(len(wrap.prefix))
		layer.releaseTree()
		if layer.tree, err = h.parseHighlightInjection(ctx, strict); layer.tree == nil {
			return layer, false, err
		}
		complete = complete && !layer.tree.ParseStoppedEarly()
		layer.tiers = h.collectHighlightTiers(query, layer.tree, span)
	}
	if ctx.parts != nil {
		layer.tiers.keepWithin(ctx.parts)
	}
	var whole bool
	layer.inner, whole, err = h.appendInnerLayers(highlightDocument{
		tree: layer.tree, lang: ctx.lang, source: layer.tree.Source(), injections: h.childInjections(ctx.lang),
		patterns: query.PatternCount(), outer: ctx.outer, depth: ctx.depth,
	}, span, &layer.tiers, strict)
	if fragment {
		layer.tiers.clip(from, from+size)
	}
	return layer, err == nil && complete && (partial || whole), err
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

// wrapped returns the context of the same document with the text of wrap around it.
func (ctx injectedHighlightContext) wrapped(wrap highlightFragmentWrapper) injectedHighlightContext {
	ctx.source = slices.Concat([]byte(wrap.prefix), ctx.source, []byte(wrap.suffix))
	if ctx.parts == nil {
		return ctx
	}
	offset := uint32(len(wrap.prefix))
	at := pointForByte(ctx.source, offset)
	parts := make([]Range, len(ctx.parts))
	for i, r := range ctx.parts {
		parts[i] = Range{StartByte: offset + r.StartByte, EndByte: offset + r.EndByte,
			StartPoint: addPointDelta(at, r.StartPoint), EndPoint: addPointDelta(at, r.EndPoint)}
	}
	first, last := &parts[0], &parts[len(parts)-1]
	first.StartByte, first.StartPoint = 0, Point{}
	last.EndByte, last.EndPoint = uint32(len(ctx.source)), pointForByte(ctx.source, uint32(len(ctx.source)))
	ctx.parts = parts
	return ctx
}

func (h *Highlighter) parseHighlightInjection(ctx injectedHighlightContext, strict bool) (*Tree, error) {
	tree, err := h.parseInjectedTree(ctx.lang, ctx.tokenSourceFactory, ctx.source, ctx.parts)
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
	childParser := h.injectedParser(lang)
	childParser.SetIncludedRanges(parts)
	if tokenSourceFactory != nil {
		return childParser.ParseWithTokenSource(source, tokenSourceFactory(source))
	}
	return childParser.Parse(source)
}

func (h *Highlighter) injectedParser(lang *Language) *Parser {
	if h == nil {
		return NewParser(lang)
	}
	childParser := h.injectedParsers[lang]
	if childParser == nil {
		childParser = NewParser(lang)
		if h.injectedParsers == nil {
			h.injectedParsers = make(map[*Language]*Parser)
		}
		h.injectedParsers[lang] = childParser
	}
	h.syncInjectedParserLimits(childParser)
	return childParser
}

func (h *Highlighter) syncInjectedParserLimits(childParser *Parser) {
	// Injected parses must inherit the document parser's timeout,
	// cancellation flag, work limits, and memory budget; otherwise a large
	// injected block ignores the caller's configured bound and can run unbounded.
	if h != nil && h.parser != nil {
		childParser.SetTimeoutMicros(h.parser.TimeoutMicros())
		childParser.SetCancellationFlag(h.parser.CancellationFlag())
		childParser.SetParseWorkLimits(h.parser.ParseWorkLimits())
		childParser.SetMemoryBudgetBytes(h.parser.MemoryBudgetBytes())
	}
}

func (h *Highlighter) newInjectedParser(lang *Language) *Parser {
	childParser := NewParser(lang)
	h.syncInjectedParserLimits(childParser)
	return childParser
}

// collectHighlightTiers runs a child highlight query over the nodes of an injected tree
// that touch span, reusing h.injectedHighlightCursor across calls.
func (h *Highlighter) collectHighlightTiers(q *Query, tree *Tree, span highlightSpan) highlightTiers {
	var tiers highlightTiers
	if q == nil || tree == nil {
		return tiers
	}
	if o := ccoreDirectOwnerOf(tree.RootNode()); o != nil {
		var cur *query.Cursor
		if h != nil {
			cur = h.injectedHighlightCursor
		}
		var ok bool
		cur, ok = o.highlightMatches(q, tree.RootNode(), tree.Language(), tree.Source(), cur, span, &tiers)
		if h != nil {
			h.injectedHighlightCursor = cur
		}
		if ok {
			return tiers
		}
	}
	if matches := q.Execute(tree); len(matches) > 0 {
		tiers.base = make([]HighlightRange, 0, len(matches)*2)
		tiers.addMatches(q, matches, 0)
	}
	return tiers
}
