//go:build js && wasm

package main

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"syscall/js"
	"testing"
)

// call runs an entry point with JavaScript values and returns its result as JSON text.
func call(entry func(js.Value, []js.Value) interface{}, args ...interface{}) string {
	values := make([]js.Value, len(args))
	for i, arg := range args {
		values[i] = js.ValueOf(arg)
	}
	return js.Global().Get("JSON").Call("stringify", entry(js.Undefined(), values)).String()
}

// TestResultsInJavaScript pins what a page gets from every call that returns lists.
func TestResultsInJavaScript(t *testing.T) {
	blob, err := os.ReadFile("../../grammars/grammar_blobs/go.bin")
	if err != nil {
		t.Fatal(err)
	}
	data := js.Global().Get("Uint8Array").New(len(blob))
	js.CopyBytesToJS(data, blob)
	const (
		names    = `(identifier) @variable (interpreted_string_literal) @string`
		function = `(function_declaration name: (identifier) @name) @definition.function`
		source   = "package p\n\nfunc é() { f(\"😀\") }\n"
		edited   = "package p\n\nfunc é() { fé(\"😀\") }\n"

		updateUsage    = `{"ok": false, "error": "usage: update(documentID, source, [{highlights, tags}])"}`
		highlightUsage = `{"ok": false, "error": "usage: highlightDocument(documentID, start16, end16)"}`
	)
	noLists := map[string]interface{}{"highlights": false, "tags": false}
	throws := js.Global().Get("Function").New("return {get tags() { throw new Error('no') }}").Invoke()
	for _, c := range []struct{ name, got, want string }{
		{"loadBlob", call(loadBlob, "go", data, names, function), `{"ok": true, "name": "go", "highlighting": true, "tags": true}`},
		{"loadBlob without queries", call(loadBlob, "plain", data, ""), `{"ok": true, "name": "plain", "highlighting": false, "tags": false}`},
		{"open", call(openDocument, "go", "a", source), `{"ok": true, "revision": 1, "incremental": false, "hasError": false,
			"highlights": [
				{"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}, "capture": "variable", "patternIndex": 0},
				{"start16": 22, "end16": 23, "startPoint": {"row": 2, "column": 11}, "endPoint": {"row": 2, "column": 12}, "capture": "variable", "patternIndex": 0},
				{"start16": 24, "end16": 28, "startPoint": {"row": 2, "column": 13}, "endPoint": {"row": 2, "column": 17}, "capture": "string", "patternIndex": 1}],
			"tags": [{"kind": "definition.function", "name": "é",
				"range": {"start16": 11, "end16": 31, "startPoint": {"row": 2, "column": 0}, "endPoint": {"row": 2, "column": 20}},
				"nameRange": {"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}}}]}`},
		{"update", call(updateDocument, "a", edited), `{"ok": true, "revision": 2, "incremental": true, "hasError": false,
			"edit": {"start16": 23, "oldEnd16": 23, "newEnd16": 24},
			"highlights": [
				{"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}, "capture": "variable", "patternIndex": 0},
				{"start16": 22, "end16": 24, "startPoint": {"row": 2, "column": 11}, "endPoint": {"row": 2, "column": 13}, "capture": "variable", "patternIndex": 0},
				{"start16": 25, "end16": 29, "startPoint": {"row": 2, "column": 14}, "endPoint": {"row": 2, "column": 18}, "capture": "string", "patternIndex": 1}],
			"tags": [{"kind": "definition.function", "name": "é",
				"range": {"start16": 11, "end16": 32, "startPoint": {"row": 2, "column": 0}, "endPoint": {"row": 2, "column": 21}},
				"nameRange": {"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}}}]}`},
		{"queryDocument", call(queryDocument, "a", function), `{"ok": true, "truncated": false, "matches": [{"pattern": 0, "captures": [
				{"name": "definition.function", "type": "function_declaration", "start": 11, "end": 36, "start16": 11, "end16": 32, "text": "func é() { fé(\"😀\") }"},
				{"name": "name", "type": "identifier", "start": 16, "end": 18, "start16": 16, "end16": 17, "text": "é"}]}]}`},
		{"queryDocument without a match", call(queryDocument, "a", `(comment) @c`), `{"ok": true, "truncated": false, "matches": []}`},
		{"queryDocument with a wrong query", call(queryDocument, "a", `(comment) @c (nothing) @d`), `{"ok": false, "error": "query: unknown node type \"nothing\""}`},
		{"highlightDocument cuts at both ends", call(highlightDocument, "a", 23, 26), `{"ok": true, "highlights": [
				{"start16": 23, "end16": 24, "startPoint": {"row": 2, "column": 12}, "endPoint": {"row": 2, "column": 13}, "capture": "variable", "patternIndex": 0},
				{"start16": 25, "end16": 26, "startPoint": {"row": 2, "column": 14}, "endPoint": {"row": 2, "column": 15}, "capture": "string", "patternIndex": 1}]}`},
		{"highlightDocument beyond the text", call(highlightDocument, "a", 28, math.Inf(1)), `{"ok": true, "highlights": [
				{"start16": 28, "end16": 29, "startPoint": {"row": 2, "column": 17}, "endPoint": {"row": 2, "column": 18}, "capture": "string", "patternIndex": 1}]}`},
		{"highlightDocument before the text", call(highlightDocument, "a", -5, 0), `{"ok": true, "highlights": []}`},
		{"highlightDocument without an end", call(highlightDocument, "a", 0), highlightUsage},
		{"highlightDocument with a wrong offset", call(highlightDocument, "a", math.NaN(), 9), highlightUsage},
		{"update without lists", call(updateDocument, "a", source, noLists), `{"ok": true, "revision": 3, "incremental": true, "hasError": false,
			"edit": {"start16": 23, "oldEnd16": 24, "newEnd16": 23}, "highlights": [], "tags": []}`},
		{"update with the same text returns the lists", call(updateDocument, "a", source, map[string]interface{}{"highlights": false}), `{"ok": true, "revision": 3, "incremental": true, "hasError": false,
			"edit": {"start16": 32, "oldEnd16": 32, "newEnd16": 32}, "highlights": [],
			"tags": [{"kind": "definition.function", "name": "é",
				"range": {"start16": 11, "end16": 31, "startPoint": {"row": 2, "column": 0}, "endPoint": {"row": 2, "column": 20}},
				"nameRange": {"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}}}]}`},
		{"update with a wrong list", call(updateDocument, "a", edited, map[string]interface{}{"tags": 1}), updateUsage},
		{"update with a text for the lists", call(updateDocument, "a", edited, "tags"), updateUsage},
		{"update with a property that throws", call(updateDocument, "a", edited, throws), updateUsage},
		{"close", call(closeDocument, "a"), `{"ok": true, "closed": true}`},
		{"query", call(query, "go", source, `(call_expression function: _ @f (argument_list) @args)`), `{"ok": true, "truncated": false, "matches": [{"pattern": 0, "captures": [
				{"name": "f", "type": "identifier", "start": 23, "end": 24, "start16": 22, "end16": 23, "text": "f"},
				{"name": "args", "type": "argument_list", "start": 24, "end": 32, "start16": 23, "end16": 29, "text": "(\"😀\")"}]}]}`},
		{"query of an empty text", call(query, "go", "", function), `{"ok": true, "truncated": false, "matches": []}`},
		{"highlight", call(highlight, "go", source), `{"ok": true, "ranges": [{"startByte": 16, "endByte": 18, "capture": "variable"},
				{"startByte": 23, "endByte": 24, "capture": "variable"}, {"startByte": 25, "endByte": 31, "capture": "string"}]}`},
		{"parse", call(parse, "go", "p"), `{"ok": true, "hasError": true, "sexp": "(source_file (ERROR (identifier)))",
				"tree": "{\"type\":\"source_file\",\"start\":0,\"end\":1,\"start16\":0,\"end16\":1,\"named\":true,\"children\":[{\"type\":\"ERROR\",\"start\":0,\"end\":1,\"start16\":0,\"end16\":1,\"named\":true,\"error\":true,\"children\":[{\"type\":\"identifier\",\"start\":0,\"end\":1,\"start16\":0,\"end16\":1,\"named\":true}]}]}"}`},
		{"open without queries", call(openDocument, "plain", "b", source), `{"ok": true, "revision": 1, "incremental": false, "hasError": false, "highlights": [], "tags": []}`},
		{"highlightDocument without a query", call(highlightDocument, "b", 0, 9), `{"ok": false, "error": "no highlight query was loaded for the language of document: b"}`},
		{"highlightDocument of a document that is not open", call(highlightDocument, "a", 0, 9), `{"ok": false, "error": "document not open: a"}`},
		{"open without lists", call(openDocument, "go", "d", source, noLists), `{"ok": true, "revision": 1, "incremental": false, "hasError": false, "highlights": [], "tags": []}`},
		{"update of a document that is not open", call(updateDocument, "c", source), `{"ok": false, "error": "document not open: c"}`},
	} {
		var got, want interface{}
		if err := json.Unmarshal([]byte(c.got), &got); err != nil {
			t.Fatalf("%s: %v in %s", c.name, err, c.got)
		}
		if err := json.Unmarshal([]byte(c.want), &want); err != nil || !reflect.DeepEqual(got, want) {
			text, _ := json.Marshal(got)
			t.Errorf("%s:\n got %s\nwant %s", c.name, text, c.want)
		}
	}
}
