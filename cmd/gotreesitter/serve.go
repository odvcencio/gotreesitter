package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/grep"
)

const (
	serveProtocolVersion = 1
	serveMaxQueryCache   = 256
	serveDefaultMaxNodes = 20_000
)

type serveRequest struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type serveResponse struct {
	ID     json.RawMessage `json:"id,omitempty"`
	OK     bool            `json:"ok"`
	Result any             `json:"result,omitempty"`
	Error  *serveError     `json:"error,omitempty"`
}

type serveError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type serveLang struct {
	name              string
	lang              *gotreesitter.Language
	parser            *gotreesitter.Parser
	entry             *grammars.LangEntry
	highlightQuery    string
	tagsQuery         string
	outlineOwnerRules []gotreesitter.OutlineOwnerRule

	queries     map[string]*gotreesitter.Query
	highlighter *gotreesitter.Highlighter
	tagger      *gotreesitter.Tagger
	outliner    *gotreesitter.Outliner
}

type serveDoc struct {
	id       string
	langName string
	lang     *serveLang
	source   []byte
	tree     *gotreesitter.Tree
	version  int
}

type serveTreeNode struct {
	Type      string           `json:"type"`
	Named     bool             `json:"named"`
	Field     string           `json:"field,omitempty"`
	Missing   bool             `json:"missing,omitempty"`
	Error     bool             `json:"error,omitempty"`
	Start     string           `json:"start"`
	End       string           `json:"end"`
	StartByte uint32           `json:"start_byte"`
	EndByte   uint32           `json:"end_byte"`
	Truncated bool             `json:"truncated,omitempty"`
	Children  []*serveTreeNode `json:"children,omitempty"`
}

type serveSession struct {
	langs map[string]*serveLang
	docs  map[string]*serveDoc
}

func newServeSession() *serveSession {
	return &serveSession{
		langs: make(map[string]*serveLang),
		docs:  make(map[string]*serveDoc),
	}
}

func (s *serveSession) closeAll() {
	for id, doc := range s.docs {
		if doc.tree != nil {
			doc.tree.Release()
		}
		delete(s.docs, id)
	}
}

func (s *serveSession) resolveLang(name, file string) (*serveLang, *serveError) {
	if name == "" && file != "" {
		if entry := grammars.DetectLanguage(file); entry != nil {
			name = entry.Name
		}
	}
	if name == "" {
		return nil, &serveError{Code: "invalid_request", Message: "language is required"}
	}
	if sl, ok := s.langs[name]; ok {
		return sl, nil
	}
	entry := grammars.DetectLanguageByName(name)
	if entry == nil {
		return nil, &serveError{
			Code:    "unknown_language",
			Message: fmt.Sprintf("unknown language %q", name),
		}
	}
	if sl, ok := s.langs[entry.Name]; ok {
		s.langs[name] = sl
		return sl, nil
	}
	lang := entry.Language()
	sl := &serveLang{
		name:              entry.Name,
		lang:              lang,
		parser:            gotreesitter.NewParser(lang),
		entry:             entry,
		highlightQuery:    entry.HighlightQuery,
		tagsQuery:         grammars.ResolveTagsQuery(*entry),
		outlineOwnerRules: grammars.OutlineOwnerRules(*entry),
		queries:           make(map[string]*gotreesitter.Query),
	}
	s.langs[entry.Name] = sl
	if name != entry.Name {
		s.langs[name] = sl
	}
	return sl, nil
}

func (sl *serveLang) parseRaw(src []byte) (*gotreesitter.Tree, *serveError) {
	var (
		tree *gotreesitter.Tree
		err  error
	)
	if sl.entry != nil && sl.entry.TokenSourceFactory != nil {
		tree, err = sl.parser.ParseWithTokenSource(src, sl.entry.TokenSourceFactory(src, sl.lang))
	} else {
		tree, err = sl.parser.Parse(src)
	}
	if err != nil {
		return nil, classifyParseError(err)
	}
	if tree.ParseStoppedEarly() {
		reason := tree.ParseStopReason()
		tree.Release()
		return nil, &serveError{
			Code:    "parse_stopped_early",
			Message: fmt.Sprintf("parse stopped early (%s)", reason),
		}
	}
	return tree, nil
}

func (sl *serveLang) parse(src []byte) (*gotreesitter.BoundTree, *serveError) {
	tree, serr := sl.parseRaw(src)
	if serr != nil {
		return nil, serr
	}
	return gotreesitter.Bind(tree), nil
}

func (sl *serveLang) parseIncremental(src []byte, oldTree *gotreesitter.Tree) (*gotreesitter.Tree, *serveError) {
	var (
		tree *gotreesitter.Tree
		err  error
	)
	if sl.entry != nil && sl.entry.TokenSourceFactory != nil {
		tree, err = sl.parser.ParseIncrementalWithTokenSource(src, oldTree, sl.entry.TokenSourceFactory(src, sl.lang))
	} else {
		tree, err = sl.parser.ParseIncremental(src, oldTree)
	}
	if err != nil {
		return nil, classifyParseError(err)
	}
	if tree.ParseStoppedEarly() {
		reason := tree.ParseStopReason()
		tree.Release()
		return nil, &serveError{
			Code:    "parse_stopped_early",
			Message: fmt.Sprintf("parse stopped early (%s)", reason),
		}
	}
	return tree, nil
}

func (sl *serveLang) getQuery(pattern string) (*gotreesitter.Query, *serveError) {
	if q, ok := sl.queries[pattern]; ok {
		return q, nil
	}
	q, err := gotreesitter.NewQuery(pattern, sl.lang)
	if err != nil {
		return nil, &serveError{Code: "invalid_query", Message: err.Error()}
	}
	if len(sl.queries) >= serveMaxQueryCache {
		clear(sl.queries)
	}
	sl.queries[pattern] = q
	return q, nil
}

func (sl *serveLang) getHighlighter() (*gotreesitter.Highlighter, *serveError) {
	if sl.highlighter != nil {
		return sl.highlighter, nil
	}
	if strings.TrimSpace(sl.highlightQuery) == "" {
		return nil, &serveError{
			Code:    "no_highlight_query",
			Message: fmt.Sprintf("%s has no highlight query", sl.name),
		}
	}
	var opts []gotreesitter.HighlighterOption
	if sl.entry != nil && sl.entry.TokenSourceFactory != nil {
		f := sl.entry.TokenSourceFactory
		lang := sl.lang
		opts = append(opts, gotreesitter.WithTokenSourceFactory(func(src []byte) gotreesitter.TokenSource {
			return f(src, lang)
		}))
	}
	h, err := gotreesitter.NewHighlighter(sl.lang, sl.highlightQuery, opts...)
	if err != nil {
		return nil, &serveError{Code: "invalid_query", Message: err.Error()}
	}
	sl.highlighter = h
	return h, nil
}

func (sl *serveLang) getTagger() (*gotreesitter.Tagger, *serveError) {
	if sl.tagger != nil {
		return sl.tagger, nil
	}
	if strings.TrimSpace(sl.tagsQuery) == "" {
		return nil, &serveError{
			Code:    "no_tags_query",
			Message: fmt.Sprintf("%s has no tags query", sl.name),
		}
	}
	var opts []gotreesitter.TaggerOption
	if sl.entry != nil && sl.entry.TokenSourceFactory != nil {
		f := sl.entry.TokenSourceFactory
		lang := sl.lang
		opts = append(opts, gotreesitter.WithTaggerTokenSourceFactory(func(src []byte) gotreesitter.TokenSource {
			return f(src, lang)
		}))
	}
	tg, err := gotreesitter.NewTagger(sl.lang, sl.tagsQuery, opts...)
	if err != nil {
		return nil, &serveError{Code: "invalid_query", Message: err.Error()}
	}
	sl.tagger = tg
	return tg, nil
}

func (sl *serveLang) getOutliner() (*gotreesitter.Outliner, *serveError) {
	if sl.outliner != nil {
		return sl.outliner, nil
	}
	if strings.TrimSpace(sl.tagsQuery) == "" {
		return nil, &serveError{
			Code:    "no_tags_query",
			Message: fmt.Sprintf("%s has no tags query, so no outline", sl.name),
		}
	}
	o, err := gotreesitter.NewOutliner(sl.lang, sl.tagsQuery,
		gotreesitter.WithOutlineOwnerRules(sl.outlineOwnerRules))
	if err != nil {
		return nil, &serveError{Code: "invalid_query", Message: err.Error()}
	}
	sl.outliner = o
	return o, nil
}

func classifyParseError(err error) *serveError {
	if errors.Is(err, gotreesitter.ErrParseStoppedEarly) {
		return &serveError{Code: "parse_stopped_early", Message: err.Error()}
	}
	return &serveError{Code: "internal_error", Message: err.Error()}
}

func decodeParams(raw json.RawMessage, dst any) *serveError {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return &serveError{Code: "invalid_request", Message: fmt.Sprintf("invalid params: %v", err)}
	}
	return nil
}

func buildServeTree(n *gotreesitter.Node, lang *gotreesitter.Language, maxNodes int) *serveTreeNode {
	if n == nil {
		return nil
	}
	if maxNodes <= 0 {
		maxNodes = serveDefaultMaxNodes
	}
	count := 0
	truncated := false
	var walk func(node *gotreesitter.Node, field string) *serveTreeNode
	walk = func(node *gotreesitter.Node, field string) *serveTreeNode {
		if count >= maxNodes {
			truncated = true
			return nil
		}
		count++
		tn := &serveTreeNode{
			Type:      node.Type(lang),
			Named:     node.IsNamed(),
			Field:     field,
			Missing:   node.IsMissing(),
			Error:     node.IsError(),
			Start:     pos(node.StartPoint()),
			End:       pos(node.EndPoint()),
			StartByte: node.StartByte(),
			EndByte:   node.EndByte(),
		}
		childCount := node.ChildCount()
		if childCount > 0 {
			children := make([]*serveTreeNode, 0, childCount)
			for i := 0; i < childCount; i++ {
				child := walk(node.Child(i), node.FieldNameForChild(i, lang))
				if child == nil {
					break
				}
				children = append(children, child)
			}
			if len(children) > 0 {
				tn.Children = children
			}
		}
		return tn
	}
	root := walk(n, "")
	if root != nil && truncated {
		root.Truncated = true
	}
	return root
}

func isRuneStartAt(src []byte, pos int) bool {
	return pos == 0 || pos == len(src) || utf8.RuneStart(src[pos])
}

// computeByteEdit computes a minimal single-span InputEdit transforming oldSrc
// into newSrc for incremental reparsing, keeping boundaries UTF-8 rune-aligned.
func computeByteEdit(oldSrc, newSrc []byte) gotreesitter.InputEdit {
	prefix := 0
	minLen := len(oldSrc)
	if len(newSrc) < minLen {
		minLen = len(newSrc)
	}
	for prefix < minLen && oldSrc[prefix] == newSrc[prefix] {
		prefix++
	}
	for prefix > 0 && !(isRuneStartAt(oldSrc, prefix) && isRuneStartAt(newSrc, prefix)) {
		prefix--
	}
	suffix := 0
	for suffix < len(oldSrc)-prefix && suffix < len(newSrc)-prefix &&
		oldSrc[len(oldSrc)-1-suffix] == newSrc[len(newSrc)-1-suffix] {
		suffix++
	}
	for suffix > 0 && !(isRuneStartAt(oldSrc, len(oldSrc)-suffix) && isRuneStartAt(newSrc, len(newSrc)-suffix)) {
		suffix--
	}
	oldEnd := len(oldSrc) - suffix
	newEnd := len(newSrc) - suffix
	startPt := pointAtByte(oldSrc, prefix)
	oldEndPt := advancePoint(startPt, oldSrc[prefix:oldEnd])
	newEndPt := advancePoint(startPt, newSrc[prefix:newEnd])
	return gotreesitter.InputEdit{
		StartByte:   uint32(prefix),
		OldEndByte:  uint32(oldEnd),
		NewEndByte:  uint32(newEnd),
		StartPoint:  startPt,
		OldEndPoint: oldEndPt,
		NewEndPoint: newEndPt,
	}
}

func pointAtByte(src []byte, offset int) gotreesitter.Point {
	return advancePoint(gotreesitter.Point{}, src[:offset])
}

func advancePoint(pt gotreesitter.Point, chunk []byte) gotreesitter.Point {
	for _, b := range chunk {
		if b == '\n' {
			pt.Row++
			pt.Column = 0
		} else {
			pt.Column++
		}
	}
	return pt
}

func (s *serveSession) handle(req serveRequest) (any, *serveError, bool) {
	switch req.Method {
	case "ping":
		return map[string]any{"protocol_version": serveProtocolVersion}, nil, false

	case "shutdown":
		s.closeAll()
		return map[string]any{"shutdown": true}, nil, true

	case "languages":
		type langInfo struct {
			Name         string   `json:"name"`
			Extensions   []string `json:"extensions,omitempty"`
			HasHighlight bool     `json:"has_highlight"`
			HasTags      bool     `json:"has_tags"`
			Custom       bool     `json:"custom,omitempty"`
		}
		seen := make(map[string]bool)
		var out []langInfo
		for _, e := range grammars.AllLanguages() {
			seen[e.Name] = true
			out = append(out, langInfo{
				Name:         e.Name,
				Extensions:   e.Extensions,
				HasHighlight: strings.TrimSpace(e.HighlightQuery) != "",
				HasTags:      strings.TrimSpace(grammars.ResolveTagsQuery(e)) != "",
			})
		}
		var customNames []string
		for name, sl := range s.langs {
			if sl.entry == nil && !seen[name] {
				customNames = append(customNames, name)
			}
		}
		sort.Strings(customNames)
		for _, name := range customNames {
			sl := s.langs[name]
			out = append(out, langInfo{
				Name:         name,
				HasHighlight: strings.TrimSpace(sl.highlightQuery) != "",
				HasTags:      strings.TrimSpace(sl.tagsQuery) != "",
				Custom:       true,
			})
		}
		return map[string]any{"languages": out}, nil, false

	case "load_blob":
		var p struct {
			Name           string `json:"name"`
			Path           string `json:"path"`
			BlobBase64     string `json:"blob_base64"`
			HighlightQuery string `json:"highlight_query"`
			TagsQuery      string `json:"tags_query"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		if strings.TrimSpace(p.Name) == "" {
			return nil, &serveError{Code: "invalid_request", Message: "name is required"}, false
		}
		if (p.Path == "") == (p.BlobBase64 == "") {
			return nil, &serveError{Code: "invalid_request", Message: "specify exactly one of path or blob_base64"}, false
		}
		var (
			data []byte
			err  error
		)
		if p.Path != "" {
			data, err = os.ReadFile(p.Path)
			if err != nil {
				return nil, &serveError{Code: "invalid_blob", Message: fmt.Sprintf("read grammar blob %s: %v", p.Path, err)}, false
			}
		} else {
			data, err = base64.StdEncoding.DecodeString(p.BlobBase64)
			if err != nil {
				return nil, &serveError{Code: "invalid_blob", Message: fmt.Sprintf("decode blob_base64: %v", err)}, false
			}
		}
		lang, err := gotreesitter.LoadLanguage(data)
		if err != nil {
			return nil, &serveError{Code: "invalid_blob", Message: fmt.Sprintf("load grammar blob: %v", err)}, false
		}
		if prev := s.langs[p.Name]; prev != nil {
			for k, v := range s.langs {
				if v == prev {
					delete(s.langs, k)
				}
			}
		}
		s.langs[p.Name] = &serveLang{
			name:           p.Name,
			lang:           lang,
			parser:         gotreesitter.NewParser(lang),
			highlightQuery: p.HighlightQuery,
			tagsQuery:      p.TagsQuery,
			queries:        make(map[string]*gotreesitter.Query),
		}
		return map[string]any{
			"name":         p.Name,
			"symbol_count": lang.SymbolCount,
		}, nil, false

	case "parse":
		var p struct {
			Language    string `json:"language"`
			File        string `json:"file"`
			Source      string `json:"source"`
			IncludeTree bool   `json:"include_tree"`
			MaxNodes    int    `json:"max_nodes"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		sl, serr := s.resolveLang(p.Language, p.File)
		if serr != nil {
			return nil, serr, false
		}
		bt, serr := sl.parse([]byte(p.Source))
		if serr != nil {
			return nil, serr, false
		}
		defer bt.Release()
		root := bt.RootNode()
		res := map[string]any{
			"language":  sl.name,
			"has_error": root.HasErrorOrMissing(),
			"sexp":      root.SExpr(sl.lang),
		}
		if p.IncludeTree {
			res["tree"] = buildServeTree(root, sl.lang, p.MaxNodes)
		}
		return res, nil, false

	case "query":
		var p struct {
			Language string   `json:"language"`
			File     string   `json:"file"`
			Query    string   `json:"query"`
			Source   *string  `json:"source"`
			Sources  []string `json:"sources"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		if p.Query == "" {
			return nil, &serveError{Code: "invalid_request", Message: "query is required"}, false
		}
		if p.Source == nil && p.Sources == nil {
			return nil, &serveError{Code: "invalid_request", Message: "source or sources is required"}, false
		}
		sl, serr := s.resolveLang(p.Language, p.File)
		if serr != nil {
			return nil, serr, false
		}
		q, serr := sl.getQuery(p.Query)
		if serr != nil {
			return nil, serr, false
		}
		if p.Sources != nil {
			results := make([][]queryMatch, len(p.Sources))
			for i, src := range p.Sources {
				raw := []byte(src)
				bt, serr := sl.parse(raw)
				if serr != nil {
					serr.Message = fmt.Sprintf("document %d: %s", i+1, serr.Message)
					return nil, serr, false
				}
				results[i] = queryMatches(q, bt, raw)
				bt.Release()
			}
			return map[string]any{"results": results}, nil, false
		}
		raw := []byte(*p.Source)
		bt, serr := sl.parse(raw)
		if serr != nil {
			return nil, serr, false
		}
		defer bt.Release()
		return map[string]any{"matches": queryMatches(q, bt, raw)}, nil, false

	case "highlight":
		var p struct {
			Language string `json:"language"`
			File     string `json:"file"`
			Source   string `json:"source"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		sl, serr := s.resolveLang(p.Language, p.File)
		if serr != nil {
			return nil, serr, false
		}
		h, serr := sl.getHighlighter()
		if serr != nil {
			return nil, serr, false
		}
		ranges, tree, err := h.HighlightIncrementalStrict([]byte(p.Source), nil)
		if tree != nil {
			defer tree.Release()
		}
		if err != nil {
			return nil, classifyParseError(err), false
		}
		return map[string]any{"ranges": ranges}, nil, false

	case "tags":
		var p struct {
			Language string `json:"language"`
			File     string `json:"file"`
			Source   string `json:"source"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		sl, serr := s.resolveLang(p.Language, p.File)
		if serr != nil {
			return nil, serr, false
		}
		tg, serr := sl.getTagger()
		if serr != nil {
			return nil, serr, false
		}
		tags, err := tg.TagStrict([]byte(p.Source))
		if err != nil {
			return nil, classifyParseError(err), false
		}
		return map[string]any{"tags": tags}, nil, false

	case "outline":
		var p struct {
			Language string `json:"language"`
			File     string `json:"file"`
			Source   string `json:"source"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		sl, serr := s.resolveLang(p.Language, p.File)
		if serr != nil {
			return nil, serr, false
		}
		o, serr := sl.getOutliner()
		if serr != nil {
			return nil, serr, false
		}
		bt, serr := sl.parse([]byte(p.Source))
		if serr != nil {
			return nil, serr, false
		}
		defer bt.Release()
		symbols, report := o.OutlineBound(bt)
		return map[string]any{"symbols": symbols, "report": report}, nil, false

	case "grep":
		var p struct {
			Language    string  `json:"language"`
			File        string  `json:"file"`
			Pattern     string  `json:"pattern"`
			Source      string  `json:"source"`
			Replacement *string `json:"replacement"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		if p.Pattern == "" {
			return nil, &serveError{Code: "invalid_request", Message: "pattern is required"}, false
		}
		sl, serr := s.resolveLang(p.Language, p.File)
		if serr != nil {
			return nil, serr, false
		}
		raw := []byte(p.Source)
		if p.Replacement == nil {
			results, err := grep.Match(sl.lang, p.Pattern, raw)
			if err != nil {
				return nil, classifyParseError(err), false
			}
			defer grep.ReleaseResults(results)
			matches := make([]grepJSONMatch, 0, len(results))
			for _, r := range results {
				slLine, slCol := lineCol(raw, r.StartByte)
				elLine, elCol := lineCol(raw, r.EndByte)
				matches = append(matches, grepJSONMatch{
					Start:     fmt.Sprintf("%d:%d", slLine, slCol),
					End:       fmt.Sprintf("%d:%d", elLine, elCol),
					StartByte: r.StartByte,
					EndByte:   r.EndByte,
					Text:      string(raw[r.StartByte:r.EndByte]),
				})
			}
			return map[string]any{"matches": matches}, nil, false
		}
		res, err := grep.Replace(sl.lang, p.Pattern, *p.Replacement, raw)
		if err != nil {
			return nil, classifyParseError(err), false
		}
		out := grep.ApplyEdits(raw, res.Edits)
		diags := make([]string, 0, len(res.Diagnostics))
		for _, d := range res.Diagnostics {
			diags = append(diags, d.Message)
		}
		return map[string]any{
			"output":      string(out),
			"edits":       len(res.Edits),
			"diagnostics": diags,
		}, nil, false

	case "open":
		var p struct {
			ID       string `json:"id"`
			Language string `json:"language"`
			File     string `json:"file"`
			Source   string `json:"source"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		if p.ID == "" {
			return nil, &serveError{Code: "invalid_request", Message: "id is required"}, false
		}
		sl, serr := s.resolveLang(p.Language, p.File)
		if serr != nil {
			return nil, serr, false
		}
		raw := []byte(p.Source)
		tree, serr := sl.parseRaw(raw)
		if serr != nil {
			return nil, serr, false
		}
		if prev, ok := s.docs[p.ID]; ok && prev.tree != nil {
			prev.tree.Release()
		}
		doc := &serveDoc{
			id:       p.ID,
			langName: sl.name,
			lang:     sl,
			source:   raw,
			tree:     tree,
			version:  1,
		}
		s.docs[p.ID] = doc
		root := tree.RootNode()
		return map[string]any{
			"id":        doc.id,
			"language":  sl.name,
			"version":   doc.version,
			"has_error": root.HasErrorOrMissing(),
			"sexp":      root.SExpr(sl.lang),
		}, nil, false

	case "edit":
		var p struct {
			ID     string `json:"id"`
			Source string `json:"source"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		doc, ok := s.docs[p.ID]
		if !ok {
			return nil, &serveError{Code: "document_not_found", Message: fmt.Sprintf("unknown document %q", p.ID)}, false
		}
		sl := doc.lang
		var serr *serveError
		if sl == nil {
			sl, serr = s.resolveLang(doc.langName, "")
			if serr != nil {
				return nil, serr, false
			}
		}
		newSrc := []byte(p.Source)
		edit := computeByteEdit(doc.source, newSrc)
		var newTree *gotreesitter.Tree
		if doc.tree != nil {
			editedTree := doc.tree.Copy()
			if editedTree == nil {
				return nil, &serveError{Code: "internal_error", Message: "copy document tree failed"}, false
			}
			editedTree.Edit(edit)
			newTree, serr = sl.parseIncremental(newSrc, editedTree)
			editedTree.Release()
			if serr != nil {
				return nil, serr, false
			}
			doc.tree.Release()
		} else {
			newTree, serr = sl.parseRaw(newSrc)
			if serr != nil {
				return nil, serr, false
			}
		}
		doc.tree = newTree
		doc.source = newSrc
		doc.version++
		root := newTree.RootNode()
		return map[string]any{
			"id":        doc.id,
			"language":  sl.name,
			"version":   doc.version,
			"has_error": root.HasErrorOrMissing(),
			"sexp":      root.SExpr(sl.lang),
		}, nil, false

	case "query_document":
		var p struct {
			ID    string `json:"id"`
			Query string `json:"query"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		if p.Query == "" {
			return nil, &serveError{Code: "invalid_request", Message: "query is required"}, false
		}
		doc, ok := s.docs[p.ID]
		if !ok {
			return nil, &serveError{Code: "document_not_found", Message: fmt.Sprintf("unknown document %q", p.ID)}, false
		}
		sl := doc.lang
		if sl == nil {
			var serr *serveError
			sl, serr = s.resolveLang(doc.langName, "")
			if serr != nil {
				return nil, serr, false
			}
		}
		q, serr := sl.getQuery(p.Query)
		if serr != nil {
			return nil, serr, false
		}
		return map[string]any{
			"id":      doc.id,
			"version": doc.version,
			"matches": queryMatches(q, gotreesitter.Bind(doc.tree), doc.source),
		}, nil, false

	case "close":
		var p struct {
			ID string `json:"id"`
		}
		if serr := decodeParams(req.Params, &p); serr != nil {
			return nil, serr, false
		}
		doc, ok := s.docs[p.ID]
		if ok {
			if doc.tree != nil {
				doc.tree.Release()
			}
			delete(s.docs, p.ID)
		}
		return map[string]any{"id": p.ID, "closed": ok}, nil, false

	default:
		return nil, &serveError{
			Code:    "invalid_request",
			Message: fmt.Sprintf("unknown method %q", req.Method),
		}, false
	}
}

func (c *cli) serve(args []string) int {
	fs := c.flags("serve")
	version := fs.Int("protocol-version", serveProtocolVersion, "serve protocol version")
	if code, stop := parseFlags(fs, args); stop {
		return code
	}
	if *version != serveProtocolVersion {
		return c.fail("unsupported serve protocol version %d", *version)
	}
	if fs.NArg() != 0 {
		return c.fail("serve takes no positional arguments")
	}

	sess := newServeSession()
	defer sess.closeAll()

	reader := bufio.NewReader(c.stdin)
	encoder := json.NewEncoder(c.stdout)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var req serveRequest
			if jerr := json.Unmarshal(trimmed, &req); jerr != nil {
				_ = encoder.Encode(serveResponse{
					OK:    false,
					Error: &serveError{Code: "invalid_request", Message: fmt.Sprintf("invalid JSON: %v", jerr)},
				})
			} else {
				result, serr, shouldStop := sess.handle(req)
				resp := serveResponse{ID: req.ID, OK: serr == nil, Result: result, Error: serr}
				if werr := encoder.Encode(resp); werr != nil {
					return c.fail("write response: %v", werr)
				}
				if shouldStop {
					return 0
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0
			}
			return c.fail("read request: %v", err)
		}
	}
}
