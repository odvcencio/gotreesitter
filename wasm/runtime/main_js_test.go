//go:build js && wasm

package main

import (
	"encoding/json"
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
		// One pattern for both captures: the ranges of a highlighter do not keep the
		// index of their pattern, so this test must not depend on it.
		names    = `[(identifier) @variable (interpreted_string_literal) @string]`
		function = `(function_declaration name: (identifier) @name) @definition.function`
		source   = "package p\n\nfunc é() { f(\"😀\") }\n"
		edited   = "package p\n\nfunc é() { fé(\"😀\") }\n"
	)
	for _, c := range []struct{ name, got, want string }{
		{"loadBlob", call(loadBlob, "go", data, names, function), `{"ok": true, "name": "go", "highlighting": true, "tags": true}`},
		{"loadBlob without queries", call(loadBlob, "plain", data, ""), `{"ok": true, "name": "plain", "highlighting": false, "tags": false}`},
		{"open", call(openDocument, "go", "a", source), `{"ok": true, "revision": 1, "incremental": false, "hasError": false,
			"highlights": [
				{"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}, "capture": "variable", "patternIndex": 0},
				{"start16": 22, "end16": 23, "startPoint": {"row": 2, "column": 11}, "endPoint": {"row": 2, "column": 12}, "capture": "variable", "patternIndex": 0},
				{"start16": 24, "end16": 28, "startPoint": {"row": 2, "column": 13}, "endPoint": {"row": 2, "column": 17}, "capture": "string", "patternIndex": 0}],
			"tags": [{"kind": "definition.function", "name": "é",
				"range": {"start16": 11, "end16": 31, "startPoint": {"row": 2, "column": 0}, "endPoint": {"row": 2, "column": 20}},
				"nameRange": {"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}}}]}`},
		{"update", call(updateDocument, "a", edited), `{"ok": true, "revision": 2, "incremental": true, "hasError": false,
			"edit": {"start16": 23, "oldEnd16": 23, "newEnd16": 24},
			"highlights": [
				{"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}, "capture": "variable", "patternIndex": 0},
				{"start16": 22, "end16": 24, "startPoint": {"row": 2, "column": 11}, "endPoint": {"row": 2, "column": 13}, "capture": "variable", "patternIndex": 0},
				{"start16": 25, "end16": 29, "startPoint": {"row": 2, "column": 14}, "endPoint": {"row": 2, "column": 18}, "capture": "string", "patternIndex": 0}],
			"tags": [{"kind": "definition.function", "name": "é",
				"range": {"start16": 11, "end16": 32, "startPoint": {"row": 2, "column": 0}, "endPoint": {"row": 2, "column": 21}},
				"nameRange": {"start16": 16, "end16": 17, "startPoint": {"row": 2, "column": 5}, "endPoint": {"row": 2, "column": 6}}}]}`},
		{"queryDocument", call(queryDocument, "a", function), `{"ok": true, "truncated": false, "matches": [{"pattern": 0, "captures": [
				{"name": "definition.function", "type": "function_declaration", "start": 11, "end": 36, "start16": 11, "end16": 32, "text": "func é() { fé(\"😀\") }"},
				{"name": "name", "type": "identifier", "start": 16, "end": 18, "start16": 16, "end16": 17, "text": "é"}]}]}`},
		{"queryDocument without a match", call(queryDocument, "a", `(comment) @c`), `{"ok": true, "truncated": false, "matches": []}`},
		{"queryDocument with a wrong query", call(queryDocument, "a", `(comment) @c (nothing) @d`), `{"ok": false, "error": "query: unknown node type \"nothing\""}`},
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
