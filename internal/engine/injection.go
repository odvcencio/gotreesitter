package engine

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// InjectionResult holds parse results for a multi-language document.
type InjectionResult struct {
	// Tree is the parent language's parse tree.
	Tree *Tree
	// Injections contains child language parse results in the order in which the injection
	// query first matches them. Those inside of an embedded text come right after it.
	Injections []Injection
}

// UTF16InjectionResult holds parse results for a UTF-16 multi-language
// document. Injection ranges are expressed in UTF-16 code units.
type UTF16InjectionResult struct {
	// Tree is the parent language's parse tree.
	Tree *Tree
	// Injections contains child language parse results in the order in which the injection
	// query first matches them. Those inside of an embedded text come right after it.
	Injections []UTF16Injection

	byteResult *InjectionResult
}

// Injection is a single embedded language region.
type Injection struct {
	// Language is the detected language name (e.g., "javascript").
	Language string
	// Tree is the parse tree for this region, or nil if the language
	// was not registered.
	Tree *Tree
	// Ranges are the source ranges this tree covers. There is more than one if the
	// content node has named children, whose text the injection leaves out, or if the
	// pattern has (#set! injection.combined).
	Ranges []Range
	// Node is the parent tree node that triggered the injection. With
	// (#set! injection.combined) it is the first of the nodes.
	Node *Node
}

// UTF16Injection is a single embedded language region with ranges in UTF-16
// code-unit coordinates.
type UTF16Injection struct {
	// Language is the detected language name (e.g., "javascript").
	Language string
	// Tree is the parse tree for this region, or nil if the language
	// was not registered.
	Tree *Tree
	// Ranges are the source ranges this tree covers in UTF-16 code units.
	Ranges []UTF16Range
	// Node is the parent tree node that triggered the injection.
	Node *Node
}

// InjectionParser parses documents with embedded languages.
//
// InjectionParser is not safe for concurrent use. It caches child parsers and
// mutates shared maps during parse operations.
type InjectionParser struct {
	// languages maps language name -> Language.
	languages map[string]*Language
	// injectionQueries maps parent language name -> compiled injection query.
	injectionQueries map[string]*Query
	// parsers caches Parser instances per language for reuse.
	parsers map[string]*Parser
	// maxDepth limits nested injection recursion. Zero means use default.
	maxDepth int
	// prevResult holds the previous parse result for reuse.
	prevResult *InjectionResult
	// timeoutMicros bounds every parse this InjectionParser performs, root
	// and nested. Zero disables timeout checks. See SetTimeoutMicros.
	timeoutMicros uint64
	// cancellationFlag stops every parse this InjectionParser performs, root
	// and nested, when the pointed value becomes non-zero. See
	// SetCancellationFlag.
	cancellationFlag *uint32
}

// NewInjectionParser creates an InjectionParser.
func NewInjectionParser() *InjectionParser {
	return &InjectionParser{
		languages:        make(map[string]*Language),
		injectionQueries: make(map[string]*Query),
		parsers:          make(map[string]*Parser),
	}
}

// RegisterLanguage adds a language that can be used as parent or child.
//
// Replacing the language registered under an existing name with a different
// *Language deletes the cached Parser for that name and any injection query
// registered for that name as a parent, because both were built against the
// old language. The query must be registered again with
// RegisterInjectionQuery before injections are detected for the replacement
// language; RegisterLanguage cannot report query compilation errors.
// Re-registering the identical *Language preserves both caches.
// Registration never releases result trees from earlier parses, which a
// caller may still pass as the old result of an incremental parse.
func (ip *InjectionParser) RegisterLanguage(name string, lang *Language) {
	if old, ok := ip.languages[name]; ok && old != lang {
		delete(ip.parsers, name)
		delete(ip.injectionQueries, name)
	}
	ip.languages[name] = lang
}

// SetTimeoutMicros configures a per-parse timeout in microseconds that
// bounds every parse this InjectionParser performs: the root parse and
// every nested injected parse, at every recursion depth. A value of zero
// disables timeout checks. It applies immediately to already-cached child
// parsers and to any parser created afterward.
func (ip *InjectionParser) SetTimeoutMicros(timeoutMicros uint64) {
	if ip == nil {
		return
	}
	ip.timeoutMicros = timeoutMicros
	for _, p := range ip.parsers {
		p.SetTimeoutMicros(timeoutMicros)
	}
}

// SetCancellationFlag configures a caller-owned cancellation flag that stops
// every parse this InjectionParser performs — the root parse and every
// nested injected parse, at every recursion depth — when the pointed value
// becomes non-zero. It applies immediately to already-cached child parsers
// and to any parser created afterward.
func (ip *InjectionParser) SetCancellationFlag(flag *uint32) {
	if ip == nil {
		return
	}
	ip.cancellationFlag = flag
	for _, p := range ip.parsers {
		p.SetCancellationFlag(flag)
	}
}

// RegisterInjectionQuery sets the injection query for a parent language. The query is
// compiled against the registered parent language.
//
// A pattern captures the embedded text as @injection.content. The text of the named children
// of that node is left out, unless the pattern has (#set! injection.include-children). With
// (#set! injection.combined) all matches of the pattern that name the same language are one
// document, such as the HTML around the code of a template.
//
// A match names its language with the capture @injection.language. If it has none, the
// pattern does: with (#set! injection.language "name"), with (#set! injection.self) for the
// parent language itself, or with (#set! injection.parent) for the language around the
// parent. If a pattern has several of these, the first that gives a name counts.
func (ip *InjectionParser) RegisterInjectionQuery(parentLang string, query string) error {
	lang, ok := ip.languages[parentLang]
	if !ok {
		return fmt.Errorf("injection: parent language %q not registered", parentLang)
	}
	q, err := NewQuery(query, lang)
	if err != nil {
		return fmt.Errorf("injection: compiling query for %q: %w", parentLang, err)
	}
	ip.injectionQueries[parentLang] = q
	return nil
}

// releaseResult releases all parse trees held by r. Safe to call with nil.
func releaseResult(r *InjectionResult) {
	if r == nil {
		return
	}
	r.Tree.Release()
	for _, inj := range r.Injections {
		if inj.Tree != nil {
			inj.Tree.Release()
		}
	}
}

// releasePrevResult disposes of prev, the result detached at the start of
// ParseIncremental, once the published result (ip.prevResult, nil on
// failure) is known.
//
// Parent ownership is separate from child ownership: prev's parent is
// released exactly once even when published holds the same tree. A
// successful unchanged incremental parse acquired a new handle for that
// tree, so releasing prev's handle balances it without freeing the tree
// the published result owns; a fresh parent, or a failed parse, likewise
// leaves exactly prev's handle to release here. Reused children, in
// contrast, are transferred to the published result without a new handle,
// so a prev child still present in published is not released; every other
// prev child is released exactly once.
func releasePrevResult(prev, published *InjectionResult) {
	if prev == nil {
		return
	}
	if prev.Tree != nil {
		prev.Tree.Release()
	}
	var kept map[*Tree]struct{}
	if published != nil {
		kept = make(map[*Tree]struct{}, len(published.Injections))
		for _, inj := range published.Injections {
			if inj.Tree != nil {
				kept[inj.Tree] = struct{}{}
			}
		}
	}
	var seen map[*Tree]struct{}
	for _, inj := range prev.Injections {
		if inj.Tree == nil {
			continue
		}
		if _, ok := kept[inj.Tree]; ok {
			continue
		}
		if _, dup := seen[inj.Tree]; dup {
			continue
		}
		if seen == nil {
			seen = make(map[*Tree]struct{}, len(prev.Injections))
		}
		seen[inj.Tree] = struct{}{}
		inj.Tree.Release()
	}
}

// releaseAcquiredInjections releases the trees of a list of injections that is
// abandoned, each once, and not those in skip.
func releaseAcquiredInjections(injections []Injection, skip map[*Tree]struct{}) {
	seen := make(map[*Tree]struct{})
	for _, inj := range injections {
		if inj.Tree == nil {
			continue
		}
		if _, ok := skip[inj.Tree]; ok {
			continue
		}
		if _, dup := seen[inj.Tree]; dup {
			continue
		}
		seen[inj.Tree] = struct{}{}
		inj.Tree.Release()
	}
}

func injectionChildParseError(language string, ranges []Range, err error) error {
	var start, end uint32
	if len(ranges) > 0 {
		start = ranges[0].StartByte
		end = ranges[0].EndByte
	}
	return fmt.Errorf("injection: parsing child language %q at bytes %d-%d: %w", language, start, end, err)
}

func injectionTransferredTrees(oldResult *InjectionResult) map[*Tree]struct{} {
	if oldResult == nil {
		return nil
	}
	set := make(map[*Tree]struct{}, len(oldResult.Injections))
	for _, inj := range oldResult.Injections {
		if inj.Tree != nil {
			set[inj.Tree] = struct{}{}
		}
	}
	return set
}

// injectionParseRuntimeHook, when non-nil, is called with the parse
// runtime of the parent tree of InjectionParser.Parse, and of each injected
// tree that is parsed and not reused. It is a test-only observation point:
// production code never sets it. Tests use it to record directly which
// runtimes a parse acquired, instead of inferring acquisition from
// sync.Pool contents after Parse releases the previous result into
// that pool (pool entries may be dropped or reused independently of
// correct cleanup, especially under -race and GC).
var injectionParseRuntimeHook func(rt *ParseRuntime)

// reportInjectionParseRuntime calls injectionParseRuntimeHook, if set,
// with tree's parse runtime.
func reportInjectionParseRuntime(tree *Tree) {
	if injectionParseRuntimeHook == nil || tree == nil {
		return
	}
	if rt := tree.rawParseRuntime(); rt != nil && rt != &parseRuntimeNone {
		injectionParseRuntimeHook(rt)
	}
}

// Parse parses source as parentLang, then recursively parses injected regions.
func (ip *InjectionParser) Parse(source []byte, parentLang string) (*InjectionResult, error) {
	// Release previous result to allow arena reuse.
	releaseResult(ip.prevResult)
	ip.prevResult = nil

	lang, ok := ip.languages[parentLang]
	if !ok {
		return nil, fmt.Errorf("injection: language %q not registered", parentLang)
	}

	parser := ip.getParser(parentLang, lang)
	tree, err := parser.Parse(source)
	if err != nil {
		return nil, fmt.Errorf("injection: parsing %q: %w", parentLang, err)
	}
	reportInjectionParseRuntime(tree)

	injections, err := ip.findInjections(source, "", parentLang, tree, 0, nil, []Injection{})
	if err != nil {
		releaseAcquiredInjections(injections, nil)
		tree.Release()
		return nil, err
	}

	ip.prevResult = &InjectionResult{
		Tree:       tree,
		Injections: injections,
	}

	return ip.prevResult, nil
}

// ParseUTF16 parses UTF-16 source as parentLang, then recursively parses
// injected regions. The returned injection ranges are in UTF-16 code units.
func (ip *InjectionParser) ParseUTF16(source []uint16, parentLang string) (*UTF16InjectionResult, error) {
	utf8Source, sourceMap, err := encodeUTF16ToUTF8WithMapChecked(source)
	if err != nil {
		return nil, err
	}
	result, err := ip.Parse(utf8Source, parentLang)
	if err != nil {
		return nil, err
	}
	attachUTF16SourceToInjectionResult(result, source, sourceMap)
	return ip.utf16InjectionResult(result)
}

// ParseIncremental re-parses after edits, reusing unchanged child trees.
//
// It detects and parses injections the same way Parse does — recursing into
// each injected language's own injection query, and routing single-range
// injections through the slice-and-rebase path — so a ParseIncremental call
// produces the same nested injection tree as a fresh Parse of the same
// (edited) source. The only difference is that a detected injection whose
// byte range does not overlap any changed range reuses its old child tree
// instead of reparsing it.
func (ip *InjectionParser) ParseIncremental(source []byte, parentLang string,
	oldResult *InjectionResult) (*InjectionResult, error) {
	return ip.parseIncremental(source, parentLang, oldResult, InputEncodingUTF8, nil)
}

// parseIncremental is ParseIncremental with an explicit session encoding.
// The parent tree built during the reparse always carries UTF-8 encoding
// (UTF-16 metadata is attached only after the byte parse returns), so a
// UTF-16 session must pass its encoding in rather than reading it back
// from the new parent tree. utf16Map is the new document's map for a
// UTF-16 session, nil for UTF-8.
func (ip *InjectionParser) parseIncremental(source []byte, parentLang string,
	oldResult *InjectionResult, sessionEncoding InputEncoding, utf16Map *utf16SourceMap) (*InjectionResult, error) {

	if oldResult == nil {
		return ip.Parse(source, parentLang)
	}

	// Detach prevResult now; release it after parsing so that oldResult.Tree
	// (which may be the same object) remains valid throughout the parse.
	prev := ip.prevResult
	ip.prevResult = nil
	defer func() {
		releasePrevResult(prev, ip.prevResult)
	}()

	// Capture the parent's recorded edits before the reparse. A child
	// tree's retained source may alias the caller's buffer, so after an
	// in-place edit the byte comparison in injectionTreeReusable can
	// compare the new bytes with themselves; the recorded edits are the
	// authoritative record of which old ranges changed.
	var parentEdits []InputEdit
	if oldResult.Tree != nil && len(oldResult.Tree.edits) > 0 {
		parentEdits = append(parentEdits, oldResult.Tree.edits...)
	}

	lang, ok := ip.languages[parentLang]
	if !ok {
		return nil, fmt.Errorf("injection: language %q not registered", parentLang)
	}

	parser := ip.getParser(parentLang, lang)
	newTree, err := parser.ParseIncremental(source, oldResult.Tree)
	if err != nil {
		return nil, fmt.Errorf("injection: incremental parsing %q: %w", parentLang, err)
	}

	injections, err := ip.findInjections(source, "", parentLang, newTree, 0, &injectionReuse{
		old:      oldResult,
		changed:  DiffChangedRanges(oldResult.Tree, newTree),
		edits:    parentEdits,
		encoding: sessionEncoding,
		utf16Map: utf16Map,
	}, []Injection{})
	if err != nil {
		releaseAcquiredInjections(injections, injectionTransferredTrees(oldResult))
		newTree.Release()
		return nil, err
	}

	ip.prevResult = &InjectionResult{
		Tree:       newTree,
		Injections: injections,
	}

	return ip.prevResult, nil
}

// ParseIncrementalUTF16 re-parses UTF-16 source after edits, reusing unchanged
// child trees. Call oldResult.Tree.EditUTF16 before calling this.
func (ip *InjectionParser) ParseIncrementalUTF16(source []uint16, parentLang string,
	oldResult *UTF16InjectionResult) (*UTF16InjectionResult, error) {

	if oldResult == nil {
		return ip.ParseUTF16(source, parentLang)
	}
	utf8Source, sourceMap, err := encodeUTF16ToUTF8WithMapChecked(source)
	if err != nil {
		return nil, err
	}
	byteResult := oldResult.byteResult
	if byteResult == nil {
		byteResult = oldResult.toByteResult()
	}
	result, err := ip.parseIncremental(utf8Source, parentLang, byteResult, InputEncodingUTF16, sourceMap)
	if err != nil {
		return nil, err
	}
	attachUTF16SourceToInjectionResult(result, source, sourceMap)
	return ip.utf16InjectionResult(result)
}

// defaultMaxInjectionDepth limits recursion to prevent infinite loops.
const defaultMaxInjectionDepth = 10

// SetMaxDepth overrides the nested injection recursion limit.
// Depth values <= 0 restore the default limit.
func (ip *InjectionParser) SetMaxDepth(depth int) {
	if ip == nil {
		return
	}
	if depth <= 0 {
		ip.maxDepth = 0
		return
	}
	ip.maxDepth = depth
}

func (ip *InjectionParser) effectiveMaxDepth() int {
	if ip == nil || ip.maxDepth <= 0 {
		return defaultMaxInjectionDepth
	}
	return ip.maxDepth
}

// injectionReuse is what ParseIncremental knows of the parse before.
type injectionReuse struct {
	old      *InjectionResult
	changed  []Range     // between the old and the new parent tree
	edits    []InputEdit // of the parent tree
	encoding InputEncoding
	utf16Map *utf16SourceMap
}

// findInjections finds the injections in tree, which is of the language self inside of outer,
// and parses them. It appends each to found, then those inside it. With reuse it takes the old
// tree of a region that is as before. The injections are the same either way, so
// ParseIncremental gives what Parse gives. After an error the caller has to release the trees
// in the list.
func (ip *InjectionParser) findInjections(source []byte, outer, self string, tree *Tree, depth int, reuse *injectionReuse, found []Injection) ([]Injection, error) {
	query := ip.injectionQueries[self]
	if query == nil || depth >= ip.effectiveMaxDepth() {
		return found, nil
	}
	detected := query.injections(tree, ip.languages[self], source, outer, self, wholeDocument)
	var err error
	for _, det := range detected {
		lang, ok := ip.languages[det.Language]
		if !ok || det.Language == "" {
			found = append(found, det) // without a tree
			continue
		}
		if reuse != nil {
			det.Tree = ip.reusedInjectionTree(source, det, lang, reuse)
		}
		if det.Tree == nil {
			if det.Tree, err = ip.parseInjectionRegion(source, ip.getParser(det.Language, lang), det.Ranges); err != nil {
				return append(found, det), injectionChildParseError(det.Language, det.Ranges, err)
			}
			reportInjectionParseRuntime(det.Tree)
		}
		found = append(found, det)
		if found, err = ip.findInjections(source, self, det.Language, det.Tree, depth+1, reuse, found); err != nil {
			return found, err
		}
	}
	return found, nil
}

// reusedInjectionTree returns the old tree of a region that is as before, or nil.
func (ip *InjectionParser) reusedInjectionTree(source []byte, det Injection, lang *Language, reuse *injectionReuse) *Tree {
	if injectionRangesOverlapChanged(det.Ranges, reuse.changed) {
		return nil
	}
	tree := ip.findOldInjection(reuse.old, det.Language, det.Ranges, source, lang, reuse.encoding, reuse.edits)
	if tree == nil {
		return nil
	}
	newMap := reuse.encoding == InputEncodingUTF16 && reuse.utf16Map != nil && utf16MapDiffersForRanges(tree, det.Ranges, reuse.utf16Map)
	if !newMap && sameTextBetween(det.Ranges, tree.Source(), source) {
		return tree
	}
	// Give the new document's text and map to a copy, so that the tree of the previous
	// result keeps its own.
	copied := tree.Copy()
	if copied == nil {
		return nil
	}
	if newMap {
		attachUTF16Source(copied, nil, reuse.utf16Map)
	}
	copied.source = source
	rt := copied.ParseRuntime()
	rt.SourceLen = uint32(len(source))
	copied.setParseRuntime(rt)
	return copied
}

// sameTextBetween reports whether two documents have the same text between ranges. A node of a
// tree with several ranges can go across that text, such as an attribute with code in it.
func sameTextBetween(ranges []Range, a, b []byte) bool {
	for i := 1; i < len(ranges); i++ {
		from, to := ranges[i-1].EndByte, ranges[i].StartByte
		if !bytes.Equal(a[from:to], b[from:to]) {
			return false
		}
	}
	return true
}

// parseInjectionRegion parses one detected injection's byte ranges with
// childParser. It parses only the text from the first range to the last, which
// is cheap when there are many small injections in a large document, and
// rebases the resulting tree back into document coordinates. A parse that
// fails or stops early is tried again with the full source.
func (ip *InjectionParser) parseInjectionRegion(source []byte, childParser *Parser, ranges []Range) (*Tree, error) {
	span, parts := injectionSpan(ranges)
	if span.StartByte <= span.EndByte && uint64(span.EndByte) <= uint64(len(source)) {
		childParser.SetIncludedRanges(parts)
		childTree, err := childParser.ParseIncremental(source[span.StartByte:span.EndByte], nil)
		if err == nil && childTree != nil && !childTree.ParseStoppedEarly() {
			rebaseInjectionTree(childTree, source, span)
			childTree.setIncludedRanges(ranges)
			return childTree, nil
		}
		if childTree != nil {
			// Abandoned slice result (stopped early, or returned with
			// an error) before the included-range retry below.
			childTree.Release()
		}
	}
	childParser.SetIncludedRanges(ranges)
	return childParser.Parse(source)
}

// injectionRanges returns the parts of the text that an injected document consists of: the
// content without the named children of its node. The text of a child belongs to the outer
// document, such as the indentation of code in a Markdown list. A pattern with
// (#set! injection.include-children) takes in the whole content. If the outer document is
// itself made of ranges, only the text in these counts.
//
// This is what Neovim does. tree-sitter-highlight leaves out the anonymous children too, but
// then the text of a Markdown file has no punctuation, which is an anonymous child there.
func (m QueryMatch) injectionRanges(q *Query, content Range, node *Node, outer []Range) []Range {
	count := node.NamedChildCount()
	if count == 0 || m.setDirective(q, "injection.include-children") != nil {
		return rangesWithin([]Range{content}, outer)
	}
	var ranges []Range
	for i := range count {
		child := node.NamedChild(i).Range()
		if child.StartByte == child.EndByte || child.EndByte <= content.StartByte {
			continue
		}
		if child.StartByte >= content.EndByte {
			break
		}
		if child.StartByte > content.StartByte {
			ranges = append(ranges, Range{StartByte: content.StartByte, EndByte: child.StartByte, StartPoint: content.StartPoint, EndPoint: child.StartPoint})
		}
		content.StartByte, content.StartPoint = child.EndByte, child.EndPoint
	}
	if content.StartByte < content.EndByte {
		ranges = append(ranges, content)
	}
	return rangesWithin(ranges, outer)
}

// rangesWithin returns the parts of ranges that are also in outer. Both are in the order of
// the text. No outer ranges stand for the whole text.
func rangesWithin(ranges, outer []Range) []Range {
	if len(outer) == 0 {
		return ranges
	}
	if len(ranges) > 0 { // most matches touch few of the outer ranges
		first, _ := slices.BinarySearchFunc(outer, ranges[0].StartByte, func(r Range, at uint32) int {
			if r.EndByte <= at {
				return -1
			}
			return 1
		})
		outer = outer[first:]
	}
	var both []Range
	for len(ranges) > 0 && len(outer) > 0 {
		part, limit := ranges[0], outer[0]
		if limit.EndByte < part.EndByte {
			outer = outer[1:]
			part.EndByte, part.EndPoint = limit.EndByte, limit.EndPoint
		} else {
			ranges = ranges[1:]
		}
		if limit.StartByte > part.StartByte {
			part.StartByte, part.StartPoint = limit.StartByte, limit.StartPoint
		}
		if part.StartByte < part.EndByte {
			both = append(both, part)
		}
	}
	return both
}

// injectionSpan returns the span from the first range to the last. If there is more than
// one, it also returns them as ranges of the text of the span.
func injectionSpan(ranges []Range) (span Range, parts []Range) {
	last := ranges[len(ranges)-1]
	span = Range{StartByte: ranges[0].StartByte, EndByte: last.EndByte, StartPoint: ranges[0].StartPoint, EndPoint: last.EndPoint}
	if len(ranges) == 1 {
		return span, nil
	}
	parts = make([]Range, len(ranges))
	for i, r := range ranges {
		parts[i] = Range{
			StartByte: r.StartByte - span.StartByte, StartPoint: subtractPointDelta(r.StartPoint, span.StartPoint),
			EndByte: r.EndByte - span.StartByte, EndPoint: subtractPointDelta(r.EndPoint, span.StartPoint),
		}
	}
	return span, parts
}

// injectionRangesOverlapChanged reports whether any of ranges overlaps any
// of changedRanges.
func injectionRangesOverlapChanged(ranges, changedRanges []Range) bool {
	for _, cr := range changedRanges {
		for _, r := range ranges {
			if r.StartByte < cr.EndByte && r.EndByte > cr.StartByte {
				return true
			}
		}
	}
	return false
}

// combinedInjection names a document that the matches of a pattern with
// (#set! injection.combined) form together: there is one for each language.
type combinedInjection struct {
	pattern  int
	language string
}

// injections runs an injection query on a tree and returns the injections whose text touches
// span, without parsing them, in the order of their first matches. The tree is of the language
// self, which is embedded in the language outer; outer is empty for the document itself.
func (q *Query) injections(tree *Tree, lang *Language, source []byte, outer, self string, span highlightSpan) []Injection {
	_, found := q.injectionsReuse(tree, lang, source, outer, self, span, nil, nil)
	return found
}

// injectionsReuse is injections backed by a caller-owned QueryCursor and scratch
// slice. Found injections are appended to dst; the returned second slice aliases
// the newly appended tail so recursive callers that pass the updated dst and
// slice back to their own start offset never overwrite an outer frame's matches.
func (q *Query) injectionsReuse(tree *Tree, lang *Language, source []byte, outer, self string, span highlightSpan, cursor *QueryCursor, dst []Injection) ([]Injection, []Injection) {
	if cursor == nil {
		var local QueryCursor
		cursor = &local
	}
	start := len(dst)
	var combined map[combinedInjection]int
	dst, combined = q.injectionsInReuse(tree, lang, source, outer, self, span, cursor, dst)
	if len(combined) > 0 && (span.start > 0 || uint64(span.end) < uint64(len(source))) {
		// The text of a combined document outside of span counts too.
		allStart := len(dst)
		var places map[combinedInjection]int
		dst, places = q.injectionsInReuse(tree, lang, source, outer, self, wholeDocument, cursor, dst)
		for name, i := range combined {
			if j, ok := places[name]; ok {
				dst[start+i] = dst[allStart+j]
			}
		}
		clear(dst[allStart:])
		dst = dst[:allStart]
	}
	return dst, dst[start:]
}

// injectionsInReuse appends the injections as far as their matches touch span to
// dst, returning the updated slice and the positions of combined injections
// relative to the start of this call's appended segment.
func (q *Query) injectionsInReuse(tree *Tree, lang *Language, source []byte, outer, self string, span highlightSpan, cursor *QueryCursor, dst []Injection) ([]Injection, map[combinedInjection]int) {
	root := tree.RootNode()
	if root == nil {
		return dst, nil
	}
	start := len(dst)
	var combined map[combinedInjection]int
	cursor.resetForExec(q, root, lang, source)
	defer func() {
		if cursor.coreCursor != nil {
			cursor.endCore()
		}
		cursor.coreNodeCursor = nil
		clear(cursor.coreCapSlab)
		clear(cursor.captureScratch)
		clear(cursor.directiveScratch.caps)
		cursor.coreCapSlab = cursor.coreCapSlab[:0]
		cursor.captureScratch = cursor.captureScratch[:0]
		cursor.directiveScratch.caps = cursor.directiveScratch.caps[:0]
		cursor.directiveScratch.pos = cursor.directiveScratch.pos[:0]
	}()
	cursor.SetByteRange(span.start, span.end)
	for {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}
		inj, ok := match.injection(q, source, outer, self, tree.includedRanges)
		if !ok {
			continue
		}
		if match.setDirective(q, "injection.combined") != nil {
			name := combinedInjection{match.PatternIndex, inj.Language}
			if i, ok := combined[name]; ok {
				dst[start+i].Ranges = append(dst[start+i].Ranges, inj.Ranges...)
				continue
			}
			if combined == nil {
				combined = make(map[combinedInjection]int)
			}
			combined[name] = len(dst) - start
		}
		dst = append(dst, inj)
	}
	for _, i := range combined {
		dst[start+i].Ranges = joinRanges(dst[start+i].Ranges)
	}
	return dst, combined
}

// injection returns what a match of an injection query injects, or false for nothing.
func (m QueryMatch) injection(q *Query, source []byte, outer, self string, within []Range) (Injection, bool) {
	var content, start QueryCapture
	var language string
	named := false
	for _, c := range m.Captures {
		switch c.CaptureName {
		case "injection.content":
			content = c
		case "injection.start":
			start = c
		case "injection.language":
			language, named = strings.TrimSpace(c.Text(source)), true
		}
	}
	if content.Node == nil {
		return Injection{}, false
	}
	// The range honors #offset!. The content can begin at another node.
	r := content.Range()
	if start.Node != nil {
		if s := start.Range(); s.StartByte < r.StartByte {
			r.StartByte, r.StartPoint = s.StartByte, s.StartPoint
		}
	}
	if r.EndByte < r.StartByte || uint64(r.EndByte) > uint64(len(source)) {
		return Injection{}, false
	}
	if !named {
		language = m.injectedLanguage(q, outer, self)
	}
	ranges := m.injectionRanges(q, r, content.Node, within)
	return Injection{Language: language, Ranges: ranges, Node: content.Node}, len(ranges) > 0
}

// injectedLanguage is the language that a pattern sets for its injections. As in
// tree-sitter-highlight, the first directive that gives a name decides, and a name that the
// match captures comes before it.
func (m QueryMatch) injectedLanguage(q *Query, outer, self string) string {
	preds := q.patterns[m.PatternIndex].predicates
	for i := range preds {
		if preds[i].kind != predicateSet || preds[i].leftCapture != "" {
			continue
		}
		name := ""
		switch key := preds[i].literal; key {
		case "injection.language":
			if values := m.SetValues(q, key); len(values) > 0 {
				name = values[0]
			}
		case "injection.self":
			name = self
		case "injection.parent":
			name = outer
		}
		if name != "" {
			return name
		}
	}
	return ""
}

// joinRanges puts ranges in the order of the text and joins those that overlap, as they do if
// a node and one inside of it are both the content of a pattern. It drops empty ranges, but
// leaves one if there is nothing else: a parser takes an empty list for the whole text.
func joinRanges(ranges []Range) []Range {
	first := ranges[0]
	ranges = slices.DeleteFunc(ranges, func(r Range) bool { return r.StartByte == r.EndByte })
	if len(ranges) == 0 {
		return append(ranges, first)
	}
	slices.SortStableFunc(ranges, func(a, b Range) int { return cmp.Compare(a.StartByte, b.StartByte) })
	joined := ranges[:0]
	for _, r := range ranges {
		if n := len(joined); n > 0 && r.StartByte < joined[n-1].EndByte {
			if last := &joined[n-1]; r.EndByte > last.EndByte {
				last.EndByte, last.EndPoint = r.EndByte, r.EndPoint
			}
			continue
		}
		joined = append(joined, r)
	}
	return joined
}

// findOldInjection searches oldResult for a matching injection by language
// and ranges, returning its tree only when that tree is eligible for reuse
// against newSource under the currently registered language.
//
// Reuse eligibility requires more than structural equality. The changed
// ranges from DiffChangedRanges follow C/get_changed_ranges.c:471-484,
// where IteratorMayDiffer descends and otherwise advances by length_min of
// the old and new iterator end positions; a same-symbol, same-sized leaf
// replacement (for example editing "+" to "1" inside a TEXT token) can
// therefore produce no changed range while the child bytes differ.
// Byte identity of every covered range, plus encoding agreement, is
// required in addition, as is freedom from any recorded parent edit
// touching the child's old ranges (the retained source may alias the
// caller's edited buffer, making the byte check compare new with new).
// Bytes outside the covered ranges may differ: a
// child whose ranges lie outside the edit has the same input as before,
// so its tree is reused unchanged (never rebound to the new document,
// which would corrupt the previous result still referencing it). The
// same checks apply recursively to nested injections, which route
// through this function.
func (ip *InjectionParser) findOldInjection(oldResult *InjectionResult, langName string, ranges []Range, newSource []byte, lang *Language, wantEncoding InputEncoding, parentEdits []InputEdit) *Tree {
	if oldResult == nil || lang == nil {
		return nil
	}
	for _, old := range oldResult.Injections {
		if old.Language != langName || len(old.Ranges) != len(ranges) {
			continue
		}
		match := true
		for i, r := range old.Ranges {
			if r != ranges[i] {
				match = false
				break
			}
		}
		if match && injectionTreeReusableWithEdits(old.Tree, ranges, newSource, lang, wantEncoding, parentEdits) {
			return old.Tree
		}
	}
	return nil
}

// injectionTreeReusable reports whether tree may be reused as the child for
// ranges in newSource. It rejects a different language, a released or
// rootless tree, pending edits, an early-stopped or truncated parse,
// incomplete end coverage of ranges (a root may start after a range
// start by padding), an internally inconsistent source
// length, ranges outside either document or with different bytes, and
// any source-encoding difference. Bytes outside ranges may differ; the
// reused tree is returned unchanged, never rebound to newSource.
func injectionTreeReusable(tree *Tree, ranges []Range, newSource []byte, lang *Language, wantEncoding InputEncoding) bool {
	return injectionTreeReusableWithEdits(tree, ranges, newSource, lang, wantEncoding, nil)
}

// injectionTreeReusableWithEdits is injectionTreeReusable plus the
// parent's recorded edits: ranges are the child's old ranges (equal
// to the new ranges when findOldInjection matched them).
func injectionTreeReusableWithEdits(tree *Tree, ranges []Range, newSource []byte, lang *Language, wantEncoding InputEncoding, parentEdits []InputEdit) bool {
	if tree == nil || tree.released || tree.root == nil || tree.language != lang {
		return false
	}
	if len(tree.edits) > 0 || tree.ParseStoppedEarly() {
		return false
	}
	if injectionRangesTouchedByEdits(ranges, parentEdits) {
		return false
	}
	if tree.SourceEncoding() != wantEncoding {
		return false
	}
	rt := tree.ParseRuntime()
	if rt.Truncated {
		return false
	}
	oldSource := tree.Source()
	if uint64(rt.SourceLen) != uint64(len(oldSource)) {
		return false
	}
	root := tree.RootNode()
	for _, r := range ranges {
		if r.StartByte > r.EndByte || uint64(r.EndByte) > uint64(len(oldSource)) || uint64(r.EndByte) > uint64(len(newSource)) {
			return false
		}
		if root.EndByte() < r.EndByte {
			return false
		}
		if pointLessThan(root.EndPoint(), r.EndPoint) {
			return false
		}
		if !bytes.Equal(oldSource[r.StartByte:r.EndByte], newSource[r.StartByte:r.EndByte]) {
			return false
		}
	}
	if len(tree.includedRanges) > 0 && !includedRangesMatchTree(tree, ranges) {
		return false
	}
	return true
}

// injectionRangesTouchedByEdits reports whether any recorded parent edit
// touches any of ranges, which are in the coordinates of the document
// before the first edit. Each InputEdit is in the coordinates left by
// the earlier edits, so ranges are mapped through each edit in order
// before testing the next one. A pure insertion touches a range only
// when it lands strictly inside it; insertions at its boundaries leave
// the covered bytes unchanged. An edit entirely before a range shifts
// the range without touching its bytes, so the mapped ranges are
// compared with the originals at the end: a shift means the bytes now
// at the original range came from a different old range, and
// findOldInjection only pairs old and new injections by exact range
// equality in the respective documents.
func injectionRangesTouchedByEdits(ranges []Range, edits []InputEdit) bool {
	if len(edits) == 0 || len(ranges) == 0 {
		return false
	}
	mapped := append([]Range(nil), ranges...)
	for _, e := range edits {
		delta := int64(e.NewEndByte) - int64(e.OldEndByte)
		for i := range mapped {
			r := mapped[i]
			if e.StartByte < e.OldEndByte {
				if r.StartByte < e.OldEndByte && r.EndByte > e.StartByte {
					return true
				}
			} else if e.StartByte == e.OldEndByte {
				if e.StartByte > r.StartByte && e.StartByte < r.EndByte {
					return true
				}
			}
			if r.StartByte >= e.OldEndByte {
				mapped[i].StartByte = uint32(int64(r.StartByte) + delta)
				mapped[i].EndByte = uint32(int64(r.EndByte) + delta)
			} else if r.EndByte > e.StartByte {
				return true
			}
		}
	}
	for i := range mapped {
		if mapped[i].StartByte != ranges[i].StartByte || mapped[i].EndByte != ranges[i].EndByte {
			return true
		}
	}
	return false
}

// utf16MapDiffersForRanges reports whether tree's effective UTF-16 map
// disagrees with newMap on any range. The full UTF-16 range matters,
// not only the code-unit offsets at its boundaries: an edit before the
// range can keep both boundary offsets while moving a newline across
// a multi-unit character, changing the range's points. Within a range
// the bytes are equal, so equal start points imply equal interior
// columns. Bytes after the child cannot move its nodes, and a changed
// mapping means the reused tree needs a copy carrying newMap.
func utf16MapDiffersForRanges(tree *Tree, ranges []Range, newMap *utf16SourceMap) bool {
	if tree == nil || newMap == nil {
		return false
	}
	eff := tree.utf16EditSourceMap()
	if eff == nil {
		return true
	}
	for _, r := range ranges {
		oldRange, ok := eff.rangeForByteRange(r.StartByte, r.EndByte)
		if !ok {
			return true
		}
		newRange, ok := newMap.rangeForByteRange(r.StartByte, r.EndByte)
		if !ok {
			return true
		}
		if oldRange != newRange {
			return true
		}
	}
	return false
}

func (ip *InjectionParser) utf16InjectionResult(result *InjectionResult) (*UTF16InjectionResult, error) {
	if result == nil {
		return nil, nil
	}
	out := &UTF16InjectionResult{
		Tree:       result.Tree,
		Injections: make([]UTF16Injection, 0, len(result.Injections)),
		byteResult: result,
	}
	for _, inj := range result.Injections {
		converted := UTF16Injection{
			Language: inj.Language,
			Tree:     inj.Tree,
			Node:     inj.Node,
		}
		if len(inj.Ranges) > 0 {
			converted.Ranges = make([]UTF16Range, 0, len(inj.Ranges))
			for _, r := range inj.Ranges {
				utf16Range, ok := result.Tree.UTF16RangeForRange(r)
				if !ok {
					return nil, ErrInvalidUTF16Range
				}
				converted.Ranges = append(converted.Ranges, utf16Range)
			}
		}
		out.Injections = append(out.Injections, converted)
	}
	return out, nil
}

func attachUTF16SourceToInjectionResult(result *InjectionResult, source []uint16, sourceMap *utf16SourceMap) {
	if result == nil {
		return
	}
	// A tree reused from the previous result already carries that result's
	// UTF-16 metadata; overwriting it would corrupt the previous result
	// still referencing the same tree. Only freshly parsed trees (no
	// map yet) are attached.
	attach := func(tree *Tree) {
		if tree != nil && tree.utf16Map == nil {
			attachUTF16Source(tree, source, sourceMap)
		}
	}
	attach(result.Tree)
	for _, inj := range result.Injections {
		attach(inj.Tree)
	}
}

func (r *UTF16InjectionResult) toByteResult() *InjectionResult {
	if r == nil {
		return nil
	}
	out := &InjectionResult{
		Tree:       r.Tree,
		Injections: make([]Injection, 0, len(r.Injections)),
	}
	if r.Tree == nil || r.Tree.utf16Map == nil {
		return out
	}
	sourceMap := r.Tree.utf16Map
	for _, inj := range r.Injections {
		byteInjection := Injection{
			Language: inj.Language,
			Tree:     inj.Tree,
			Node:     inj.Node,
		}
		for _, rng := range inj.Ranges {
			startByte, ok := r.Tree.UTF8ByteForUTF16Offset(rng.StartCodeUnit)
			if !ok {
				continue
			}
			endByte, ok := r.Tree.UTF8ByteForUTF16Offset(rng.EndCodeUnit)
			if !ok {
				continue
			}
			startPoint, ok := sourceMap.pointForUTF8Byte(startByte)
			if !ok {
				continue
			}
			endPoint, ok := sourceMap.pointForUTF8Byte(endByte)
			if !ok {
				continue
			}
			byteInjection.Ranges = append(byteInjection.Ranges, Range{
				StartByte:  startByte,
				EndByte:    endByte,
				StartPoint: startPoint,
				EndPoint:   endPoint,
			})
		}
		out.Injections = append(out.Injections, byteInjection)
	}
	return out
}

func rebaseInjectionTree(tree *Tree, source []byte, span Range) {
	if tree == nil {
		return
	}
	if tree.root != nil && (span.StartByte != 0 || span.StartPoint != (Point{})) {
		if root := tree.RootNodeWithOffset(span.StartByte, span.StartPoint); root != nil {
			oldOwner := tree.owner
			tree.root = root
			tree.owner = root.owner
			if oldOwner != nil && oldOwner != tree.owner {
				oldOwner.release()
			}
		}
	}
	tree.source = source
	// The tree now describes the whole document but only the span was parsed:
	// record it, so that a parser given this tree and source does not take the
	// tree as an unchanged parse of the full document, nor as an old tree of it.
	tree.setIncludedRanges([]Range{span})
	tree.owner.broken = true

	rt := tree.ParseRuntime()
	rt.SourceLen = uint32(len(source))
	rt.ExpectedEOFByte = addUint32Delta(rt.ExpectedEOFByte, int64(span.StartByte))
	if rt.LastTokenEndByte != 0 {
		rt.LastTokenEndByte = addUint32Delta(rt.LastTokenEndByte, int64(span.StartByte))
	}
	if tree.root != nil {
		rt.RootEndByte = tree.root.EndByte()
	} else {
		rt.RootEndByte = span.StartByte
	}
	rt.Truncated = rt.RootEndByte < rt.ExpectedEOFByte
	tree.setParseRuntime(rt)
}

// getParser returns a cached Parser for the language, creating one if needed.
func (ip *InjectionParser) getParser(name string, lang *Language) *Parser {
	if p, ok := ip.parsers[name]; ok && p.Language() == lang {
		// Reset included ranges for fresh use.
		p.SetIncludedRanges(nil)
		return p
	}
	p := NewParser(lang)
	p.SetTimeoutMicros(ip.timeoutMicros)
	p.SetCancellationFlag(ip.cancellationFlag)
	ip.parsers[name] = p
	return p
}
