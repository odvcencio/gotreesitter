//go:build js && wasm

package main

import (
	"errors"
	"syscall/js"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
)

func main() {
	js.Global().Set("gotreesitter", js.ValueOf(map[string]interface{}{
		"importGrammar":    js.FuncOf(importGrammar),
		"generateLanguage": js.FuncOf(generateLanguage),
		"parse":            js.FuncOf(parse),
		"highlight":        js.FuncOf(highlight),
		"highlightQueries": js.FuncOf(highlightQueries),
		"version":          js.ValueOf("0.1.0"),
	}))

	// Keep alive
	select {}
}

// Cache for generated languages
var languageCache = map[string]*gotreesitter.Language{}
var grammarCache = map[string]*grammargen.Grammar{}
var highlightCache = map[string]string{}

// importGrammar(jsonString) -> {ok: bool, error: string, name: string}
func importGrammar(this js.Value, args []js.Value) interface{} {
	if len(args) < 1 {
		return errorResult("missing grammar JSON argument")
	}
	data := []byte(args[0].String())

	g, err := grammargen.ImportGrammarJSON(data)
	if err != nil {
		return errorResult(err.Error())
	}

	grammarCache[g.Name] = g
	return map[string]interface{}{
		"ok":   true,
		"name": g.Name,
	}
}

// generateLanguage(name) -> {ok: bool, error: string}
func generateLanguage(this js.Value, args []js.Value) interface{} {
	if len(args) < 1 {
		return errorResult("missing grammar name argument")
	}
	name := args[0].String()

	g, ok := grammarCache[name]
	if !ok {
		return errorResult("grammar not loaded: " + name)
	}

	lang, err := grammargen.GenerateLanguage(g)
	if err != nil {
		return errorResult(err.Error())
	}

	languageCache[name] = lang

	// Auto-generate highlight queries if base Go grammar is available
	if goGrammar := grammarCache["go"]; goGrammar != nil && g.Name != "go" {
		highlightCache[name] = grammargen.GenerateHighlightQueries(goGrammar, g)
	}

	return map[string]interface{}{
		"ok": true,
	}
}

// parse(grammarName, source) -> {ok: bool, error: string, sexp: string, hasError: bool}
func parse(this js.Value, args []js.Value) interface{} {
	if len(args) < 2 {
		return errorResult("usage: parse(grammarName, source)")
	}
	name := args[0].String()
	source := []byte(args[1].String())

	lang, ok := languageCache[name]
	if !ok {
		return errorResult("language not generated: " + name)
	}

	sexp, hasError, err := generatedParseResult(lang, source, nil)
	if err != nil {
		return errorResult(err.Error())
	}
	return map[string]interface{}{
		"ok":       true,
		"sexp":     sexp,
		"hasError": hasError,
	}
}

// generatedParseResult parses source with parser (a fresh parser when
// nil), releases the parse tree exactly once (including a partial tree
// accompanying a safety-stop error), and reports the root S-expression.
// A safety abort is reported as an error; accepted_prefix is a completed
// C-parity parse and passes through with its tree.
// It is the boundary the generated-parser tests inject a work-limited
// parser into.
func generatedParseResult(lang *gotreesitter.Language, source []byte, parser *gotreesitter.Parser) (string, bool, error) {
	if parser == nil {
		parser = gotreesitter.NewParser(lang)
	}
	tree, err := parser.Parse(source)
	if tree != nil {
		defer tree.Release()
	}
	if err != nil {
		return "", false, err
	}
	if tree == nil {
		return "", false, errNoTree
	}
	if treeAbortedEarly(tree) {
		return "", false, &gotreesitter.ParseStoppedEarlyError{
			Reason:  tree.ParseStopReason(),
			Runtime: tree.ParseRuntime(),
		}
	}
	root := tree.RootNode()
	sexp := ""
	hasError := false
	if root != nil {
		sexp = root.SExpr(lang)
		hasError = root.HasError()
	}
	return sexp, hasError, nil
}

var errNoTree = errors.New("parse returned no tree")

// treeAbortedEarly reports whether tree stopped early for a reason other
// than accepted_prefix. A completed C-parity parse whose root ends before
// EOF carries accepted_prefix and is not an abort, matching the engine's
// ccoreTreeAbortedEarly exemption.
func treeAbortedEarly(tree *gotreesitter.Tree) bool {
	return tree != nil && tree.ParseStoppedEarly() && tree.ParseStopReason() != gotreesitter.ParseStopAcceptedPrefix
}

// isAcceptedPrefixStop reports whether err is a ParseStoppedEarlyError
// with reason accepted_prefix.
func isAcceptedPrefixStop(err error) bool {
	var stopped *gotreesitter.ParseStoppedEarlyError
	return errors.As(err, &stopped) && stopped.Reason == gotreesitter.ParseStopAcceptedPrefix
}

// highlightWithFallback runs strict and, only when strict stops with
// accepted_prefix, releases any partial tree and falls back. A real
// safety stop (or any other error) is returned as-is with no fallback
// call, so widening the accepted_prefix check would silently hide stops.
// The identical function in wasm/runtime/bridge.go must stay in sync;
// there is no importable shared package between the two mains in this lane.
func highlightWithFallback(strict func([]byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error), fallback func([]byte) []gotreesitter.HighlightRange, src []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
	ranges, tree, err := strict(src)
	if err == nil || !isAcceptedPrefixStop(err) {
		return ranges, tree, err
	}
	if tree != nil {
		tree.Release()
	}
	return fallback(src), nil, nil
}

// highlightStrictWithAcceptedPrefixFallback is a WASM-only stopgap until
// the engine offers a strict mode exempting accepted_prefix for host and
// injected parses: when the strict call stops only with accepted_prefix,
// fall back to the non-strict Highlight. The fallback therefore misses an
// injected abort that coincides with a host accepted_prefix.
func highlightStrictWithAcceptedPrefixFallback(hl *gotreesitter.Highlighter, source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
	return highlightWithFallback(func(src []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
		return hl.HighlightIncrementalStrict(src, nil)
	}, hl.Highlight, source)
}

// highlight(grammarName, source, highlightQuery?) -> {ok: bool, error: string, ranges: [...]}
func highlight(this js.Value, args []js.Value) interface{} {
	if len(args) < 2 {
		return errorResult("usage: highlight(grammarName, source, [highlightQuery])")
	}
	name := args[0].String()
	source := []byte(args[1].String())

	lang, ok := languageCache[name]
	if !ok {
		return errorResult("language not generated: " + name)
	}

	// Use provided query or cached auto-generated query
	query := ""
	if len(args) >= 3 && args[2].Type() == js.TypeString {
		query = args[2].String()
	} else if cached, ok := highlightCache[name]; ok {
		query = cached
	}

	if query == "" {
		return errorResult("no highlight query available for: " + name)
	}

	hl, err := gotreesitter.NewHighlighter(lang, query)
	if err != nil {
		return errorResult("highlighter init: " + err.Error())
	}

	ranges, tree, hlErr := highlightStrictWithAcceptedPrefixFallback(hl, source)
	if tree != nil {
		defer tree.Release()
	}
	if hlErr != nil {
		return errorResult(hlErr.Error())
	}

	// Convert to JS-friendly format
	jsRanges := make([]interface{}, len(ranges))
	for i, r := range ranges {
		jsRanges[i] = map[string]interface{}{
			"startByte": r.StartByte,
			"endByte":   r.EndByte,
			"capture":   r.Capture,
		}
	}

	return map[string]interface{}{
		"ok":     true,
		"ranges": jsRanges,
	}
}

// highlightQueries(grammarName) -> {ok: bool, query: string}
func highlightQueries(this js.Value, args []js.Value) interface{} {
	if len(args) < 1 {
		return errorResult("missing grammar name")
	}
	name := args[0].String()

	if q, ok := highlightCache[name]; ok {
		return map[string]interface{}{"ok": true, "query": q}
	}
	return errorResult("no highlight query for: " + name)
}

func errorResult(msg string) interface{} {
	return map[string]interface{}{
		"ok":    false,
		"error": msg,
	}
}
