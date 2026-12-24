package engine

import (
	"encoding/binary"
	"strings"
)

// appendInjectedRanges adds the highlights of the injected documents that touch span to tiers.
func (h *Highlighter) appendInjectedRanges(tree *Tree, source []byte, span highlightSpan, tiers *highlightTiers, strict bool) error {
	if h == nil || tree == nil || h.injectionQuery == nil || h.injectionResolver == nil || len(source) == 0 {
		return nil
	}
	root := tree.RootNode()
	if root == nil {
		return nil
	}

	h.injectedCalls++
	defer h.dropUnusedInjectedLayers()

	cursor := h.injectionQuery.Exec(root, h.lang, source)
	cursor.SetByteRange(span.start, span.end)
	for {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}

		ctx, ok := h.injectedHighlightContext(match, source)
		if !ok {
			continue
		}
		part := span.inside(ctx.start, uint32(len(ctx.source)))
		if part.start >= part.end {
			continue
		}
		var layer *injectedLayer
		key := injectedLayerKey{ctx.lang, ctx.cacheKey, ctx.querySource, string(ctx.source), partsKey(ctx.parts)}
		if ctx.tokenSourceFactory == nil {
			layer = h.injectedLayers[key]
		}
		if layer == nil {
			found, whole, err := h.collectInjectedHighlightRanges(ctx, part, strict)
			if err != nil {
				return err
			}
			layer = &injectedLayer{tiers: found}
			if whole {
				if h.injectedLayers == nil {
					h.injectedLayers = make(map[injectedLayerKey]*injectedLayer)
				}
				h.injectedLayers[key] = layer
			}
		}
		layer.call = h.injectedCalls
		tiers.merge(&layer.tiers, ctx.start, h.query.PatternCount())
	}
	return nil
}

// injectedLayerKey is everything that the highlights of an injected document depend on.
type injectedLayerKey struct {
	lang        *Language
	cacheKey    string
	querySource string
	text        string
	parts       string // the places of the parts of text that count, if not all of it does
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

// injectedLayer holds all highlights of an injected document, and the number of the last
// call that used them.
type injectedLayer struct {
	tiers highlightTiers
	call  uint
}

func (h *Highlighter) dropUnusedInjectedLayers() {
	for key, layer := range h.injectedLayers {
		if layer.call != h.injectedCalls {
			delete(h.injectedLayers, key)
		}
	}
}

type injectionMatchCaptures struct {
	contentNode    *Node
	contentCapture QueryCapture
	startCapture   QueryCapture
	hasStart       bool
	langHint       string
}

type injectedHighlightContext struct {
	lang               *Language
	querySource        string
	tokenSourceFactory func(source []byte) TokenSource
	cacheKey           string
	source             []byte
	start              uint32
	parts              []Range // of source that belong to the document; nil for all of it
}

func (h *Highlighter) injectedHighlightContext(match QueryMatch, source []byte) (injectedHighlightContext, bool) {
	captures := h.collectInjectionCaptures(match, source)
	if captures.contentNode == nil {
		return injectedHighlightContext{}, false
	}
	normalizedHint := normalizeInjectionLanguageHint(captures.langHint)
	if normalizedHint == "" {
		return injectedHighlightContext{}, false
	}

	childLang, childQueryStr, childTSFactory, ok := h.injectionResolver(normalizedHint)
	if !ok || childLang == nil || strings.TrimSpace(childQueryStr) == "" {
		return injectedHighlightContext{}, false
	}

	content, ok := injectedContentRange(captures.contentCapture, captures.startCapture, captures.hasStart, len(source))
	if !ok {
		return injectedHighlightContext{}, false
	}
	ranges := match.injectionRanges(h.injectionQuery, content, captures.contentNode, nil)
	if len(ranges) == 0 {
		return injectedHighlightContext{}, false
	}
	span, parts := injectionSpan(ranges)

	return injectedHighlightContext{
		lang:               childLang,
		querySource:        childQueryStr,
		tokenSourceFactory: childTSFactory,
		cacheKey:           injectedHighlightCacheKey(childLang, normalizedHint),
		source:             source[span.StartByte:span.EndByte],
		start:              span.StartByte,
		parts:              parts,
	}, true
}

func (h *Highlighter) collectInjectionCaptures(match QueryMatch, source []byte) injectionMatchCaptures {
	captures := injectionMatchCaptures{}
	if vals := match.SetValues(h.injectionQuery, "injection.language"); len(vals) > 0 {
		captures.langHint = vals[0]
	}
	for _, c := range match.Captures {
		switch c.CaptureName {
		case "injection.content":
			captures.contentNode = c.Node
			captures.contentCapture = c
		case "injection.start":
			captures.startCapture = c
			captures.hasStart = true
		case "injection.language":
			// Effective capture text honors #strip!/#offset!; a static
			// #set! value collected above keeps precedence.
			if captures.langHint == "" {
				captures.langHint = c.Text(source)
			}
		}
	}
	return captures
}

// injectedContentRange returns the effective (directive-adjusted)
// content range. The optional injection.start capture retains its
// existing semantics: when its effective start precedes the content start,
// the range is extended back to it. The effective range is validated with
// unsigned comparisons before any slicing of source.
func injectedContentRange(content, start QueryCapture, hasStart bool, sourceLen int) (Range, bool) {
	r := content.Range()
	if hasStart && start.Node != nil {
		if s := start.Range(); s.StartByte < r.StartByte {
			r.StartByte, r.StartPoint = s.StartByte, s.StartPoint
		}
	}
	return r, r.EndByte > r.StartByte && uint64(r.EndByte) <= uint64(sourceLen)
}

func injectedHighlightCacheKey(lang *Language, fallback string) string {
	if lang.langName() != "" {
		return lang.langName()
	}
	return fallback
}

// collectInjectedHighlightRanges returns the highlights of the injected document that
// touch span, and possibly others. It reports whether they are the highlights of the whole
// text, and a later parse of the same text can only find the same.
func (h *Highlighter) collectInjectedHighlightRanges(ctx injectedHighlightContext, span highlightSpan, strict bool) (highlightTiers, bool, error) {
	childTree, err := h.parseHighlightInjection(ctx, ctx.source, ctx.parts, strict)
	if childTree == nil {
		return highlightTiers{}, false, err
	}
	defer childTree.Release()

	childQuery, ok := h.childHighlightQuery(ctx.cacheKey, ctx.querySource, ctx.lang)
	if !ok {
		return highlightTiers{}, false, nil
	}
	wrap, wrappable := lookupHighlightFragmentWrapper(ctx.cacheKey)
	if wrappable {
		span = wholeDocument // only a document without any highlight is wrapped
	}
	whole := span.start == 0 && uint64(span.end) >= uint64(len(ctx.source)) &&
		!childTree.ParseStoppedEarly() && ctx.tokenSourceFactory == nil
	layer := collectHighlightTiers(childQuery, childTree, span)
	if wrappable && layer.empty() {
		var wrappedWhole bool
		layer, wrappedWhole, err = h.collectWrappedHighlightRanges(ctx, childQuery, wrap.prefix, wrap.suffix, strict)
		whole = whole && wrappedWhole
	}
	return layer, whole, err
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
