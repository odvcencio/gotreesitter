package main

import (
	"encoding/json"
	"errors"
	"unicode/utf16"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/wasm/internal/highlightfallback"
)

type runtimeLanguage struct {
	language           *gotreesitter.Language
	tokenSourceFactory func([]byte) gotreesitter.TokenSource
	highlighter        *gotreesitter.Highlighter
	tagger             *gotreesitter.Tagger
}

func newRuntimeLanguage(name string, lang *gotreesitter.Language) runtimeLanguage {
	loaded := runtimeLanguage{language: lang}
	if lang == nil {
		return loaded
	}
	entry := grammars.DetectLanguageByName(name)
	if entry != nil && entry.TokenSourceFactory != nil {
		loaded.tokenSourceFactory = func(source []byte) gotreesitter.TokenSource {
			return entry.TokenSourceFactory(source, lang)
		}
	}
	return loaded
}

func (l runtimeLanguage) parseUTF16(source string) (*gotreesitter.Tree, error) {
	parser := gotreesitter.NewParser(l.language)
	return l.parseUTF16Units(parser, toUTF16(source), nil)
}

func (l runtimeLanguage) parseUTF16Units(parser *gotreesitter.Parser, source []uint16, oldTree *gotreesitter.Tree) (*gotreesitter.Tree, error) {
	if parser == nil {
		parser = gotreesitter.NewParser(l.language)
	}
	var tree *gotreesitter.Tree
	var err error
	if l.tokenSourceFactory == nil {
		if oldTree != nil {
			tree, err = parser.ParseIncrementalUTF16(source, oldTree)
		} else {
			tree, err = parser.ParseUTF16(source)
		}
	} else {
		factory := func(source []byte) (gotreesitter.TokenSource, error) {
			return l.tokenSourceFactory(source), nil
		}
		if oldTree != nil {
			tree, err = parser.ParseIncrementalUTF16WithTokenSourceFactory(source, oldTree, factory)
		} else {
			tree, err = parser.ParseUTF16WithTokenSourceFactory(source, factory)
		}
	}
	return checkParseResult(tree, err, oldTree)
}

// checkParseResult is the central postparse gate for every route above.
// Ordinary parse errors are preserved and a nil tree with no error is
// rejected. A tree that stopped early (a parser safety limit, cancellation,
// or a like stop) is rejected with its exact stop reason instead of being
// published as a completed parse; an ordinary syntax error is not a stop
// and passes through with its tree.
// accepted_prefix is exempt: it is a completed C-parity parse whose root
// ends before EOF (see treeAbortedEarly), not a safety abort.
//
// The helper consumes a rejected tree: it releases the tree exactly once
// and returns a nil tree. The one exception is a rejected tree that is
// oldTree itself (an unchanged-source shortcut aliasing the caller's tree):
// ownership stays with the caller, who must release or restore it.
func checkParseResult(tree *gotreesitter.Tree, err error, oldTree *gotreesitter.Tree) (*gotreesitter.Tree, error) {
	if err != nil {
		if tree != nil && tree != oldTree {
			tree.Release()
		}
		return nil, err
	}
	if tree == nil {
		return nil, errors.New("parse returned no tree")
	}
	if treeAbortedEarly(tree) {
		stopped := &gotreesitter.ParseStoppedEarlyError{
			Reason:  tree.ParseStopReason(),
			Runtime: tree.ParseRuntime(),
		}
		if tree != oldTree {
			tree.Release()
		}
		return nil, stopped
	}
	return tree, nil
}

// treeAbortedEarly reports whether tree stopped early for a reason other
// than accepted_prefix. A completed C-parity parse whose root ends before
// EOF carries accepted_prefix and is not an abort, matching the engine's
// ccoreTreeAbortedEarly exemption.
func treeAbortedEarly(tree *gotreesitter.Tree) bool {
	return tree != nil && tree.ParseStoppedEarly() && tree.ParseStopReason() != gotreesitter.ParseStopAcceptedPrefix
}

// highlightWithFallback delegates to wasm/internal/highlightfallback.WithFallback.
func highlightWithFallback(strict func([]byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error), fallback func([]byte) []gotreesitter.HighlightRange, src []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
	return highlightfallback.WithFallback(strict, fallback, src)
}

// highlightStrictWithAcceptedPrefixFallback delegates to wasm/internal/highlightfallback.
func highlightStrictWithAcceptedPrefixFallback(hl *gotreesitter.Highlighter, source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
	return highlightfallback.StrictWithAcceptedPrefixFallback(hl, source)
}

func (l runtimeLanguage) newHighlighter(query string) (*gotreesitter.Highlighter, error) {
	if l.tokenSourceFactory == nil {
		return gotreesitter.NewHighlighter(l.language, query)
	}
	return gotreesitter.NewHighlighter(
		l.language,
		query,
		gotreesitter.WithTokenSourceFactory(l.tokenSourceFactory),
	)
}

func (l runtimeLanguage) newTagger(query string) (*gotreesitter.Tagger, error) {
	if l.tokenSourceFactory == nil {
		return gotreesitter.NewTagger(l.language, query)
	}
	return gotreesitter.NewTagger(
		l.language,
		query,
		gotreesitter.WithTaggerTokenSourceFactory(l.tokenSourceFactory),
	)
}

func toUTF16(source string) []uint16 {
	units := make([]uint16, len(source)) // a character has no more code units than bytes
	n := 0
	for _, r := range source {
		if r > 0xffff {
			lead, trail := utf16.EncodeRune(r)
			units[n], units[n+1] = uint16(lead), uint16(trail)
			n += 2
			continue
		}
		units[n] = uint16(r)
		n++
	}
	return units[:n]
}

// jsonNode is the wire shape of one syntax node in the structured tree the
// parse global returns. start/end are canonical UTF-8 byte offsets;
// start16/end16 are UTF-16 code-unit offsets into the original JS string.
type jsonNode struct {
	Type      string      `json:"type"`
	Start     uint32      `json:"start"`
	End       uint32      `json:"end"`
	Start16   uint32      `json:"start16"`
	End16     uint32      `json:"end16"`
	Named     bool        `json:"named"`
	Missing   bool        `json:"missing,omitempty"`
	Error     bool        `json:"error,omitempty"`
	Field     string      `json:"field,omitempty"`
	Children  []*jsonNode `json:"children,omitempty"`
	Truncated bool        `json:"truncated,omitempty"` // set on the root only when nodes were omitted
}

// maxTreeNodes caps the structured tree payload. Past this we stop
// descending and mark the root truncated; the client renders what it got.
const maxTreeNodes = 20000

func spans16(tree *gotreesitter.Tree, startByte, endByte uint32) (uint32, uint32) {
	if tree != nil {
		if rng, has := tree.UTF16RangeForByteRange(startByte, endByte); has {
			return rng.StartCodeUnit, rng.EndCodeUnit
		}
	}
	// A parsed UTF-16 tree should always have a source map. For nil trees or a
	// missing map entry, degrade to byte offsets rather than lying with zeros.
	return startByte, endByte
}

type jsonTreeBuilder struct {
	remaining int
	omitted   bool
}

func buildJSONTree(tree *gotreesitter.Tree, lang *gotreesitter.Language, root *gotreesitter.Node, limit int) (*jsonNode, bool) {
	builder := jsonTreeBuilder{remaining: limit}
	jsonRoot := builder.build(tree, lang, root, "")
	if jsonRoot != nil {
		jsonRoot.Truncated = builder.omitted
	}
	return jsonRoot, builder.omitted
}

func (b *jsonTreeBuilder) build(tree *gotreesitter.Tree, lang *gotreesitter.Language, n *gotreesitter.Node, field string) *jsonNode {
	if n == nil {
		return nil
	}
	if b.remaining <= 0 {
		b.omitted = true
		return nil
	}
	b.remaining--

	start16, end16 := spans16(tree, n.StartByte(), n.EndByte())
	out := &jsonNode{
		Type:    n.Type(lang),
		Start:   n.StartByte(),
		End:     n.EndByte(),
		Start16: start16,
		End16:   end16,
		Named:   n.IsNamed(),
		Missing: n.IsMissing(),
		Error:   n.IsError(),
		Field:   field,
	}
	count := n.ChildCount()
	for i := 0; i < count; i++ {
		if b.remaining <= 0 {
			b.omitted = true
			break
		}
		child := b.build(tree, lang, n.Child(i), n.FieldNameForChild(i, lang))
		if child != nil {
			out.Children = append(out.Children, child)
		}
	}
	return out
}

func marshalJSONTree(tree *gotreesitter.Tree, lang *gotreesitter.Language, root *gotreesitter.Node, limit int) ([]byte, error) {
	jsonRoot, _ := buildJSONTree(tree, lang, root, limit)
	return json.Marshal(jsonRoot)
}

type jsonParseResult struct {
	SExpr    string
	HasError bool
	Tree     string
}

func buildJSONParseResult(tree *gotreesitter.Tree, lang *gotreesitter.Language, root *gotreesitter.Node, limit int) (jsonParseResult, error) {
	treeJSON, err := marshalJSONTree(tree, lang, root, limit)
	if err != nil {
		return jsonParseResult{}, err
	}
	result := jsonParseResult{Tree: string(treeJSON)}
	if root != nil {
		result.SExpr = root.SExpr(lang)
		result.HasError = root.HasError()
	}
	return result, nil
}

// maxQueryMatches caps the query result count retained by the bridge.
// QueryCursor probes at most one additional
// match so it can distinguish exactly-at-limit from omitted results.
const maxQueryMatches = 500

type jsonQueryCapture struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Start   uint32 `json:"start"`
	End     uint32 `json:"end"`
	Start16 uint32 `json:"start16"`
	End16   uint32 `json:"end16"`
	Text    string `json:"text"`
}

type jsonQueryMatch struct {
	Pattern  int                `json:"pattern"`
	Captures []jsonQueryCapture `json:"captures"`
}

type jsonQueryResult struct {
	OK        bool             `json:"ok"`
	Matches   []jsonQueryMatch `json:"matches"`
	Truncated bool             `json:"truncated"`
}

func newQueryResult(matches []jsonQueryMatch, truncated bool) jsonQueryResult {
	return jsonQueryResult{OK: true, Matches: matches, Truncated: truncated}
}

func executeQueryJSON(q *gotreesitter.Query, tree *gotreesitter.Tree, lang *gotreesitter.Language, limit uint32) ([]jsonQueryMatch, bool) {
	if q == nil || tree == nil || lang == nil {
		return []jsonQueryMatch{}, false
	}

	root := tree.RootNode()
	if root == nil {
		return []jsonQueryMatch{}, false
	}
	cursor := q.Exec(root, lang, tree.Source())
	cursor.SetMatchLimit(limit)

	capacity := int(limit)
	if capacity == 0 || capacity > maxQueryMatches {
		capacity = maxQueryMatches
	}
	matches := make([]jsonQueryMatch, 0, capacity)
	for {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}
		captures := make([]jsonQueryCapture, len(match.Captures))
		for i, capture := range match.Captures {
			var startByte, endByte uint32
			var nodeType, text string
			if capture.Node != nil {
				startByte, endByte = capture.ByteRange()
				nodeType = capture.Node.Type(lang)
				text = capture.Text(tree.Source())
			}
			start16, end16 := spans16(tree, startByte, endByte)
			captures[i] = jsonQueryCapture{
				Name:    capture.Name,
				Type:    nodeType,
				Start:   startByte,
				End:     endByte,
				Start16: start16,
				End16:   end16,
				Text:    text,
			}
		}
		matches = append(matches, jsonQueryMatch{
			Pattern:  match.PatternIndex,
			Captures: captures,
		})
	}
	return matches, cursor.DidExceedMatchLimit()
}

// jsonByteRange is a highlight of the stateless highlight call, in UTF-8 byte offsets.
type jsonByteRange struct {
	StartByte uint32 `json:"startByte"`
	EndByte   uint32 `json:"endByte"`
	Capture   string `json:"capture"`
}

type jsonHighlightResult struct {
	OK     bool            `json:"ok"`
	Ranges []jsonByteRange `json:"ranges"`
}

type jsonPoint struct {
	Row    uint32 `json:"row"`
	Column uint32 `json:"column"`
}

type jsonRange struct {
	Start16    uint32    `json:"start16"`
	End16      uint32    `json:"end16"`
	StartPoint jsonPoint `json:"startPoint"`
	EndPoint   jsonPoint `json:"endPoint"`
}

func toJSONRange(r gotreesitter.UTF16Range) jsonRange {
	return jsonRange{r.StartCodeUnit, r.EndCodeUnit, jsonPoint(r.StartPoint), jsonPoint(r.EndPoint)}
}

type jsonHighlight struct {
	Start16      uint32    `json:"start16"`
	End16        uint32    `json:"end16"`
	StartPoint   jsonPoint `json:"startPoint"`
	EndPoint     jsonPoint `json:"endPoint"`
	Capture      string    `json:"capture"`
	PatternIndex int       `json:"patternIndex"`
}

type jsonTag struct {
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Range     jsonRange `json:"range"`
	NameRange jsonRange `json:"nameRange"`
}

type jsonEdit struct {
	Start16  uint32 `json:"start16"`
	OldEnd16 uint32 `json:"oldEnd16"`
	NewEnd16 uint32 `json:"newEnd16"`
}

// jsonAnalysis is what open and update return.
type jsonAnalysis struct {
	OK          bool            `json:"ok"`
	Revision    uint64          `json:"revision"`
	Incremental bool            `json:"incremental"`
	HasError    bool            `json:"hasError"`
	Highlights  []jsonHighlight `json:"highlights"`
	Tags        []jsonTag       `json:"tags"`
	Edit        *jsonEdit       `json:"edit,omitempty"`
}

func (document *runtimeDocument) analysis(incremental bool, edit *jsonEdit) jsonAnalysis {
	root := document.tree.RootNode()
	result := jsonAnalysis{
		OK:          true,
		Revision:    document.revision,
		Incremental: incremental,
		HasError:    root != nil && root.HasError(),
		Highlights:  []jsonHighlight{},
		Tags:        []jsonTag{},
		Edit:        edit,
	}
	if document.runtime.highlighter != nil {
		ranges := document.runtime.highlighter.HighlightTreeUTF16(document.tree)
		result.Highlights = make([]jsonHighlight, len(ranges))
		for i, r := range ranges {
			result.Highlights[i] = jsonHighlight{r.StartCodeUnit, r.EndCodeUnit, jsonPoint(r.StartPoint), jsonPoint(r.EndPoint), r.Capture, r.PatternIndex}
		}
	}
	if document.runtime.tagger != nil {
		for _, tag := range document.runtime.tagger.TagTreeUTF16(document.tree) {
			result.Tags = append(result.Tags, jsonTag{tag.Kind, tag.Name, toJSONRange(tag.Range), toJSONRange(tag.NameRange)})
		}
	}
	return result
}
