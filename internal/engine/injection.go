package engine

import (
	"bytes"
	"fmt"
	"strings"
)

// InjectionResult holds parse results for a multi-language document.
type InjectionResult struct {
	// Tree is the parent language's parse tree.
	Tree *Tree
	// Injections contains child language parse results, ordered by position.
	Injections []Injection
}

// UTF16InjectionResult holds parse results for a UTF-16 multi-language
// document. Injection ranges are expressed in UTF-16 code units.
type UTF16InjectionResult struct {
	// Tree is the parent language's parse tree.
	Tree *Tree
	// Injections contains child language parse results, ordered by position.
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
	// Ranges are the source ranges this tree covers.
	Ranges []Range
	// Node is the parent tree node that triggered the injection.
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

// RegisterInjectionQuery sets the injection query for a parent language.
// The query should use @injection.content and #set! injection.language
// conventions. It is compiled against the registered parent language.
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

// releaseAcquiredInjections releases trees acquired while building a
// partial injection list after an error, skipping transferred old trees
// (present in skip) and releasing each distinct tree at most once.
// transferred trees remain owned by the old result / prev cleanup.
func releaseAcquiredInjections(injections []Injection, current *Tree, skip map[*Tree]struct{}) {
	seen := make(map[*Tree]struct{})
	release := func(t *Tree) {
		if t == nil {
			return
		}
		if _, ok := skip[t]; ok {
			return
		}
		if _, dup := seen[t]; dup {
			return
		}
		seen[t] = struct{}{}
		t.Release()
	}
	release(current)
	for _, inj := range injections {
		release(inj.Tree)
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

	injections, err := ip.findAndParseInjections(source, parentLang, tree, 0)
	if err != nil {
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

// ParseUTF16Bytes is like ParseUTF16 for endian-specific UTF-16 bytes.
func (ip *InjectionParser) ParseUTF16Bytes(source []byte, parentLang string, order UTF16ByteOrder) (*UTF16InjectionResult, error) {
	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	return ip.ParseUTF16(units, parentLang)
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

	lang, ok := ip.languages[parentLang]
	if !ok {
		return nil, fmt.Errorf("injection: language %q not registered", parentLang)
	}

	parser := ip.getParser(parentLang, lang)
	newTree, err := parser.ParseIncremental(source, oldResult.Tree)
	if err != nil {
		return nil, fmt.Errorf("injection: incremental parsing %q: %w", parentLang, err)
	}

	// Determine which ranges changed between old and new parent trees.
	changedRanges := DiffChangedRanges(oldResult.Tree, newTree)

	injections, err := ip.findAndReuseInjections(source, parentLang, newTree, 0, oldResult, changedRanges)
	if err != nil {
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
	result, err := ip.ParseIncremental(utf8Source, parentLang, byteResult)
	if err != nil {
		return nil, err
	}
	attachUTF16SourceToInjectionResult(result, source, sourceMap)
	return ip.utf16InjectionResult(result)
}

// ParseIncrementalUTF16Bytes is like ParseIncrementalUTF16 for endian-specific
// UTF-16 bytes.
func (ip *InjectionParser) ParseIncrementalUTF16Bytes(source []byte, parentLang string,
	oldResult *UTF16InjectionResult, order UTF16ByteOrder) (*UTF16InjectionResult, error) {

	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	return ip.ParseIncrementalUTF16(units, parentLang, oldResult)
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

// findAndParseInjections detects injections in tree and parses them, recursing.
func (ip *InjectionParser) findAndParseInjections(source []byte, parentLang string,
	tree *Tree, depth int) ([]Injection, error) {

	if depth >= ip.effectiveMaxDepth() {
		return nil, nil
	}

	detected, err := ip.detectInjections(source, parentLang, tree)
	if err != nil {
		return nil, err
	}

	result := make([]Injection, 0, len(detected))
	for _, det := range detected {
		if det.Language == "" {
			result = append(result, det)
			continue
		}

		childLang, ok := ip.languages[det.Language]
		if !ok {
			// Language not registered — record injection without tree.
			result = append(result, det)
			continue
		}

		childParser := ip.getParser(det.Language, childLang)

		childTree, err := ip.parseInjectionRegion(source, childParser, det.Ranges)
		if err != nil {
			releaseAcquiredInjections(result, childTree, nil)
			return nil, injectionChildParseError(det.Language, det.Ranges, err)
		}
		det.Tree = childTree

		// Recurse: check if this child language has injection queries too.
		if _, hasQuery := ip.injectionQueries[det.Language]; hasQuery {
			nested, err := ip.findAndParseInjections(source, det.Language, childTree, depth+1)
			if err != nil {
				releaseAcquiredInjections(result, childTree, nil)
				return nil, err
			}
			result = append(result, det)
			result = append(result, nested...)
		} else {
			result = append(result, det)
		}
	}

	return result, nil
}

// parseInjectionRegion parses one detected injection's byte ranges with
// childParser. For a single-range injection (the common case), it parses
// only the range bytes via ParseIncremental(rangeBytes, nil). This lets the
// parser use an incremental-class arena (16 KB slab vs 2 MB for full parse),
// which is orders of magnitude cheaper when there are many small
// injections. It rebases the resulting tree back into document coordinates
// so callers still see the same byte/point space as the included-range
// path. A multi-range injection, or a single-range parse that fails or
// stops early, falls back to the full-source path with SetIncludedRanges,
// since the lexer needs non-contiguous byte ranges.
//
// findAndParseInjections and findAndReuseInjections both call this so a
// freshly-parsed injection takes the same route regardless of which one
// found it.
func (ip *InjectionParser) parseInjectionRegion(source []byte, childParser *Parser, ranges []Range) (*Tree, error) {
	if len(ranges) == 1 {
		r := ranges[0]
		if r.StartByte <= r.EndByte && uint64(r.EndByte) <= uint64(len(source)) {
			rangeSource := source[r.StartByte:r.EndByte]
			childTree, err := childParser.ParseIncremental(rangeSource, nil)
			if err == nil && childTree != nil && !childTree.ParseStoppedEarly() {
				rebaseInjectionTree(childTree, source, r)
				return childTree, nil
			}
			if childTree != nil {
				// Abandoned slice result (stopped early, or returned with
				// an error) before the included-range retry below.
				childTree.Release()
			}
		}
	}
	childParser.SetIncludedRanges(ranges)
	return childParser.Parse(source)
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

// findAndReuseInjections mirrors findAndParseInjections's detection,
// per-region parse route, and recursion into nested injection queries, but
// reuses an old child tree instead of reparsing wherever a region's byte
// range does not overlap changedRanges and oldResult has a matching old
// injection (same language and ranges). This keeps ParseIncremental's
// injection tree the same shape as a fresh Parse of the same edited source,
// while still avoiding redundant reparses of untouched regions.
func (ip *InjectionParser) findAndReuseInjections(source []byte, parentLang string,
	tree *Tree, depth int, oldResult *InjectionResult, changedRanges []Range) ([]Injection, error) {

	if depth >= ip.effectiveMaxDepth() {
		return nil, nil
	}

	detected, err := ip.detectInjections(source, parentLang, tree)
	if err != nil {
		return nil, err
	}

	transferred := injectionTransferredTrees(oldResult)
	result := make([]Injection, 0, len(detected))
	for _, det := range detected {
		if det.Language == "" {
			result = append(result, det)
			continue
		}

		childLang, ok := ip.languages[det.Language]
		if !ok {
			// Language not registered — record injection without tree.
			result = append(result, det)
			continue
		}

		var childTree *Tree
		if oldResult != nil && !injectionRangesOverlapChanged(det.Ranges, changedRanges) {
			childTree = ip.findOldInjection(oldResult, det.Language, det.Ranges, source, childLang, tree.SourceEncoding())
		}

		if childTree == nil {
			childParser := ip.getParser(det.Language, childLang)
			childTree, err = ip.parseInjectionRegion(source, childParser, det.Ranges)
			if err != nil {
				releaseAcquiredInjections(result, childTree, transferred)
				return nil, injectionChildParseError(det.Language, det.Ranges, err)
			}
		}
		det.Tree = childTree

		// Recurse: check if this child language has injection queries too.
		if _, hasQuery := ip.injectionQueries[det.Language]; hasQuery {
			nested, err := ip.findAndReuseInjections(source, det.Language, childTree, depth+1, oldResult, changedRanges)
			if err != nil {
				releaseAcquiredInjections(result, childTree, transferred)
				return nil, err
			}
			result = append(result, det)
			result = append(result, nested...)
		} else {
			result = append(result, det)
		}
	}

	return result, nil
}

// detectInjections runs the injection query for parentLang against tree
// and returns detected injection regions (without parsing them).
func (ip *InjectionParser) detectInjections(source []byte, parentLang string,
	tree *Tree) ([]Injection, error) {

	q, ok := ip.injectionQueries[parentLang]
	if !ok {
		return nil, nil
	}

	lang := ip.languages[parentLang]
	root := tree.RootNode()
	if root == nil {
		return nil, nil
	}

	cursor := q.Exec(root, lang, source)

	// Collect injection regions grouped by language.
	type injectionEntry struct {
		language string
		ranges   []Range
		node     *Node
	}
	var entries []injectionEntry

	for {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}

		var contentNode *Node
		var contentCapture QueryCapture
		var langName string

		// Check for static language from #set! injection.language.
		if vals := match.SetValues(q, "injection.language"); len(vals) > 0 {
			langName = vals[0]
		}

		for _, cap := range match.Captures {
			switch cap.CaptureName {
			case "injection.content":
				contentNode = cap.Node
				contentCapture = cap
			case "injection.language":
				// Dynamic language detection: effective capture text (after
				// #strip!/#offset!) is the language name. A static #set!
				// value above keeps precedence.
				if langName == "" {
					langName = strings.TrimSpace(cap.Text(source))
				}
			}
		}

		if contentNode == nil {
			continue
		}

		// Effective range honors #offset!; the original node is retained
		// above for identity/navigation and is never modified.
		effectiveRange := contentCapture.Range()
		if effectiveRange.EndByte < effectiveRange.StartByte || uint64(effectiveRange.EndByte) > uint64(len(source)) {
			continue
		}

		entries = append(entries, injectionEntry{
			language: langName,
			ranges:   []Range{effectiveRange},
			node:     contentNode,
		})
	}

	// Convert entries to Injection structs.
	injections := make([]Injection, len(entries))
	for i, e := range entries {
		injections[i] = Injection{
			Language: e.language,
			Ranges:   e.ranges,
			Node:     e.node,
		}
	}

	return injections, nil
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
// Byte identity of every covered range, plus complete-document and
// encoding agreement for pointer reuse, is required in addition. Where
// the complete document differs, this returns nil and the caller reparses
// (the conservative safe route) rather than rebinding a tree that still
// belongs to the previous result. The same checks apply recursively to
// nested injections, which route through this function.
func (ip *InjectionParser) findOldInjection(oldResult *InjectionResult, langName string, ranges []Range, newSource []byte, lang *Language, wantEncoding InputEncoding) *Tree {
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
		if match && injectionTreeReusable(old.Tree, ranges, newSource, lang, wantEncoding) {
			return old.Tree
		}
	}
	return nil
}

// injectionTreeReusable reports whether tree may be reused as the child for
// ranges in newSource. It rejects a different language, a released or
// rootless tree, pending edits, an early-stopped or truncated parse,
// incomplete coverage of ranges, a source-length mismatch, ranges outside
// either document or with different bytes, and any complete-document or
// source-encoding difference (so a reused pointer never has to be rebound
// to a new document or have UTF-16 metadata overwritten).
func injectionTreeReusable(tree *Tree, ranges []Range, newSource []byte, lang *Language, wantEncoding InputEncoding) bool {
	if tree == nil || tree.released || tree.root == nil || tree.language != lang {
		return false
	}
	if len(tree.edits) > 0 || tree.ParseStoppedEarly() {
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
		if root.StartByte() > r.StartByte || root.EndByte() < r.EndByte {
			return false
		}
		if pointLessThan(r.StartPoint, root.StartPoint()) || pointLessThan(root.EndPoint(), r.EndPoint) {
			return false
		}
		if !bytes.Equal(oldSource[r.StartByte:r.EndByte], newSource[r.StartByte:r.EndByte]) {
			return false
		}
	}
	if len(tree.includedRanges) > 0 && !includedRangesMatchTree(tree, ranges) {
		return false
	}
	return bytes.Equal(oldSource, newSource)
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
	// UTF-16 metadata (complete-document equality was required for reuse);
	// overwriting it would corrupt the previous result still referencing
	// the same tree. Only freshly parsed trees (no map yet) are attached.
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
	// tree as an unchanged parse of the full document.
	tree.setIncludedRanges([]Range{span})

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
