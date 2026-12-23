//go:build js && wasm

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"syscall/js"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func main() {
	runtime := js.Global().Get("Object").New()
	runtime.Set("parse", js.FuncOf(parse))
	runtime.Set("query", js.FuncOf(query))
	runtime.Set("highlight", js.FuncOf(highlight))
	runtime.Set("loadBlob", js.FuncOf(loadBlob))
	runtime.Set("open", js.FuncOf(openDocument))
	runtime.Set("update", js.FuncOf(updateDocument))
	runtime.Set("close", js.FuncOf(closeDocument))
	runtime.Set("queryDocument", js.FuncOf(queryDocument))
	runtime.Set("highlightDocument", js.FuncOf(highlightDocument))
	runtime.Set("version", "1.0.0-rc.4")
	runtime.Set("mode", "runtime")
	js.Global().Set("gotreesitter", runtime)
	select {}
}

var languages = map[string]runtimeLanguage{}
var highlighters = map[string]*gotreesitter.Highlighter{}
var documents = map[string]*runtimeDocument{}

// maxEncodedBlobSize bounds the encoded (still compressed) grammar blob
// accepted at the raw JavaScript boundary, before any allocation for the
// copy. The largest shipped encoded blob is under 1 MiB, so this leaves
// generous headroom for larger grammars while keeping a hostile length
// from forcing an unbounded allocation. It does not replace the separate
// decompressed-size limit LoadLanguage enforces while gunzipping.
const maxEncodedBlobSize = 16 << 20

var errBlobNotUint8 = errors.New("blob must be a Uint8Array or Uint8ClampedArray")

// rawBlobBytes validates a raw JavaScript blob value and copies its bytes.
// The value must be a genuine Uint8Array or Uint8ClampedArray (a Node
// Buffer qualifies, as its internal typed-array name is Uint8Array);
// plain arrays, other typed arrays, fake length objects, null, empty
// values, Proxies wrapping a typed array, prototype-spoofed objects, and
// revoked Proxies are rejected. Validation never reads a property the
// caller controls: ArrayBuffer.isView checks only internal slots (and
// runs no traps), the type name comes from the built-in %TypedArray%
// Symbol.toStringTag getter, and buffer/byteOffset/byteLength come from
// the built-in %TypedArray% getters. Every later call goes through
// js.Value.Call/Invoke (whose JS side catches exceptions, which Go
// surfaces as recoverable panics) or a fresh Uint8Array built from those
// intrinsic reads, and the deferred recover below turns any such panic
// into an error instead of letting it escape the Go callback. The
// byteLength must be finite, integral, and positive, within
// maxEncodedBlobSize and this target's int capacity, and the copied byte
// count must equal it.
func rawBlobBytes(value js.Value) (blob []byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			blob = nil
			err = fmt.Errorf("%w: %v", errBlobNotUint8, recovered)
		}
	}()
	if value.Type() != js.TypeObject || value.IsNull() {
		return nil, errBlobNotUint8
	}
	global := js.Global()
	arrayBuffer := global.Get("ArrayBuffer")
	uint8Array := global.Get("Uint8Array")
	clampedArray := global.Get("Uint8ClampedArray")
	if arrayBuffer.Type() != js.TypeFunction || uint8Array.Type() != js.TypeFunction || clampedArray.Type() != js.TypeFunction {
		return nil, errBlobNotUint8
	}
	isView := arrayBuffer.Get("isView")
	if isView.Type() != js.TypeFunction || !isView.Invoke(value).Bool() {
		return nil, errBlobNotUint8
	}
	objectCtor := global.Get("Object")
	reflectCtor := global.Get("Reflect")
	if objectCtor.Type() != js.TypeFunction || reflectCtor.Type() != js.TypeObject {
		return nil, errBlobNotUint8
	}
	getPrototypeOf := objectCtor.Get("getPrototypeOf")
	getOwnPropertyDescriptor := objectCtor.Get("getOwnPropertyDescriptor")
	reflectApply := reflectCtor.Get("apply")
	reflectConstruct := reflectCtor.Get("construct")
	if getPrototypeOf.Type() != js.TypeFunction || getOwnPropertyDescriptor.Type() != js.TypeFunction || reflectApply.Type() != js.TypeFunction || reflectConstruct.Type() != js.TypeFunction {
		return nil, errBlobNotUint8
	}
	typedArray := getPrototypeOf.Invoke(uint8Array)
	typedArrayPrototype := typedArray.Get("prototype")
	if typedArrayPrototype.Type() != js.TypeObject {
		return nil, errBlobNotUint8
	}
	emptyArgs := js.ValueOf([]interface{}{})
	intrinsicGetter := func(property js.Value) js.Value {
		descriptor := getOwnPropertyDescriptor.Invoke(typedArrayPrototype, property)
		if descriptor.Type() != js.TypeObject {
			return js.Undefined()
		}
		return descriptor.Get("get")
	}
	applyGetter := func(getter js.Value, receiver js.Value) js.Value {
		return reflectApply.Invoke(getter, receiver, emptyArgs)
	}
	symbolCtor := global.Get("Symbol")
	if symbolCtor.Type() != js.TypeFunction {
		return nil, errBlobNotUint8
	}
	tagGetter := intrinsicGetter(symbolCtor.Get("toStringTag"))
	if tagGetter.Type() != js.TypeFunction {
		return nil, errBlobNotUint8
	}
	tag := applyGetter(tagGetter, value)
	if tag.Type() != js.TypeString || (tag.String() != "Uint8Array" && tag.String() != "Uint8ClampedArray") {
		return nil, errBlobNotUint8
	}
	bufferGetter := intrinsicGetter(js.ValueOf("buffer"))
	byteOffsetGetter := intrinsicGetter(js.ValueOf("byteOffset"))
	byteLengthGetter := intrinsicGetter(js.ValueOf("byteLength"))
	if bufferGetter.Type() != js.TypeFunction || byteOffsetGetter.Type() != js.TypeFunction || byteLengthGetter.Type() != js.TypeFunction {
		return nil, errBlobNotUint8
	}
	buffer := applyGetter(bufferGetter, value)
	byteOffset := applyGetter(byteOffsetGetter, value)
	length, lengthErr := validatedBlobLength(applyGetter(byteLengthGetter, value))
	if lengthErr != nil {
		return nil, lengthErr
	}
	if byteOffset.Type() != js.TypeNumber {
		return nil, errors.New("blob byteOffset must be a number")
	}
	offset := byteOffset.Float()
	if math.IsNaN(offset) || math.IsInf(offset, 0) || offset != math.Trunc(offset) || offset < 0 {
		return nil, errors.New("blob byteOffset must be a non-negative integer")
	}
	// Copy from a fresh Uint8Array over the intrinsic buffer slice so
	// js.CopyBytesToGo never reads a property the caller controls.
	freshArgs := js.ValueOf([]interface{}{buffer, byteOffset, length})
	fresh := reflectConstruct.Invoke(uint8Array, freshArgs)
	blob = make([]byte, length)
	if copied := js.CopyBytesToGo(blob, fresh); copied != length {
		return nil, fmt.Errorf("blob copy copied %d of %d bytes", copied, length)
	}
	return blob, nil
}

func validatedBlobLength(value js.Value) (int, error) {
	if value.Type() != js.TypeNumber {
		return 0, errors.New("blob byteLength must be a number")
	}
	f := value.Float()
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) || f <= 0 {
		return 0, fmt.Errorf("blob length must be a positive integer, got %v", f)
	}
	if f > float64(maxEncodedBlobSize) {
		return 0, fmt.Errorf("blob length %v exceeds the %d-byte encoded limit", f, maxEncodedBlobSize)
	}
	// The wasm target's int is 32 bits; the encoded limit above is far
	// below it, but keep the capacity check explicit before converting.
	if f > float64(math.MaxInt) {
		return 0, fmt.Errorf("blob length %v exceeds the target integer capacity", f)
	}
	return int(f), nil
}

func stringArg(value js.Value) (string, bool) {
	if value.Type() != js.TypeString {
		return "", false
	}
	return value.String(), true
}

func loadBlob(this js.Value, args []js.Value) interface{} {
	if len(args) < 3 {
		return err("usage: loadBlob(name, blobUint8Array, highlightQuery, [tagsQuery])")
	}
	name, nameOK := stringArg(args[0])
	queryText, queryOK := stringArg(args[2])
	if !nameOK || !queryOK {
		return err("usage: loadBlob(name, blobUint8Array, highlightQuery, [tagsQuery])")
	}
	tagsText := ""
	if len(args) >= 4 && !args[3].IsUndefined() && !args[3].IsNull() {
		var tagsOK bool
		tagsText, tagsOK = stringArg(args[3])
		if !tagsOK {
			return err("usage: loadBlob(name, blobUint8Array, highlightQuery, [tagsQuery])")
		}
	}

	blob, blobErr := rawBlobBytes(args[1])
	if blobErr != nil {
		return err("load blob: " + blobErr.Error())
	}

	lang, langErr := grammars.LoadLanguage(name, blob)
	if langErr != nil {
		return err("load blob: " + langErr.Error())
	}
	loaded := runtimeLanguage{language: lang}

	var hl *gotreesitter.Highlighter
	if queryText != "" {
		var hlErr error
		hl, hlErr = loaded.newHighlighter(queryText)
		if hlErr != nil {
			return err("highlighter: " + hlErr.Error())
		}
	}
	var tagger *gotreesitter.Tagger
	if tagsText != "" {
		tagger, langErr = loaded.newTagger(tagsText)
		if langErr != nil {
			return err("tagger: " + langErr.Error())
		}
	}
	loaded.highlighter = hl
	loaded.tagger = tagger

	// Publish the language and its optional highlighter together only after all
	// validation succeeds. Reloading without a query intentionally clears an
	// older highlighter bound to the previous language instance.
	languages[name] = loaded
	if hl != nil {
		highlighters[name] = hl
	} else {
		delete(highlighters, name)
	}

	return ok(map[string]interface{}{
		"name":         name,
		"highlighting": hl != nil,
		"tags":         tagger != nil,
	})
}

func parse(this js.Value, args []js.Value) interface{} {
	if len(args) < 2 {
		return err("usage: parse(name, source)")
	}
	name, nameOK := stringArg(args[0])
	source, sourceOK := stringArg(args[1])
	if !nameOK || !sourceOK {
		return err("usage: parse(name, source)")
	}
	loaded, has := languages[name]
	if !has {
		return err("language not loaded: " + name)
	}
	tree, parseErr := loaded.parseUTF16(source)
	if parseErr != nil {
		return err(parseErr.Error())
	}
	if tree == nil {
		return err("parse returned no tree")
	}
	defer tree.Release()

	result, marshalErr := buildJSONParseResult(tree, loaded.language, tree.RootNode(), maxTreeNodes)
	if marshalErr != nil {
		return err("tree marshal: " + marshalErr.Error())
	}

	return ok(map[string]interface{}{
		"sexp":     result.SExpr,
		"hasError": result.HasError,
		// One JSON string over the JS boundary; the client JSON.parses it.
		"tree": result.Tree,
	})
}

// queryErrorPos extracts the byte offset embedded in NewQuery error text
// ("... at position 17 ..."). The engine reports positions inside the
// message rather than as a structured field; most compile errors carry one.
var queryErrorPos = regexp.MustCompile(`at position (\d+)`)

func query(this js.Value, args []js.Value) interface{} {
	if len(args) < 3 {
		return err("usage: query(name, source, queryText)")
	}
	name, nameOK := stringArg(args[0])
	source, sourceOK := stringArg(args[1])
	queryText, queryOK := stringArg(args[2])
	if !nameOK || !sourceOK || !queryOK {
		return err("usage: query(name, source, queryText)")
	}
	loaded, has := languages[name]
	if !has {
		return err("language not loaded: " + name)
	}

	q, qErr := gotreesitter.NewQuery(queryText, loaded.language)
	if qErr != nil {
		res := map[string]interface{}{"ok": false, "error": qErr.Error()}
		if m := queryErrorPos.FindStringSubmatch(qErr.Error()); m != nil {
			if off, convErr := strconv.Atoi(m[1]); convErr == nil {
				res["errorOffset"] = off
			}
		}
		return res
	}

	tree, parseErr := loaded.parseUTF16(source)
	if parseErr != nil {
		return err(parseErr.Error())
	}
	if tree == nil {
		return err("parse returned no tree")
	}
	defer tree.Release()

	return toJS(newQueryResult(executeQueryJSON(q, tree, loaded.language, maxQueryMatches)))
}

func highlight(this js.Value, args []js.Value) interface{} {
	if len(args) < 2 {
		return err("usage: highlight(name, source)")
	}
	name, nameOK := stringArg(args[0])
	source, sourceOK := stringArg(args[1])
	if !nameOK || !sourceOK {
		return err("usage: highlight(name, source)")
	}
	hl, has := highlighters[name]
	if !has {
		return err("no highlighter for: " + name)
	}
	ranges, tree, hlErr := highlightStrictWithAcceptedPrefixFallback(hl, []byte(source))
	if tree != nil {
		defer tree.Release()
	}
	if hlErr != nil {
		return err(hlErr.Error())
	}
	result := jsonHighlightResult{OK: true, Ranges: make([]jsonByteRange, len(ranges))}
	for i, r := range ranges {
		result.Ranges[i] = jsonByteRange{r.StartByte, r.EndByte, r.Capture}
	}
	return toJS(result)
}

// listsArg reads the optional last argument {highlights, tags} of open and update. A list is
// wanted unless its field is false.
func listsArg(args []js.Value, index int) (lists analysisLists, ok bool) {
	lists = analysisLists{highlights: true, tags: true}
	if len(args) <= index || args[index].IsUndefined() || args[index].IsNull() {
		return lists, true
	}
	defer func() { ok = recover() == nil && ok }()
	for name, wanted := range map[string]*bool{"highlights": &lists.highlights, "tags": &lists.tags} {
		// A property that throws is a panic in Call. In Get it would end the runtime.
		value := js.Global().Get("Reflect").Call("get", args[index], name)
		switch value.Type() {
		case js.TypeUndefined:
		case js.TypeBoolean:
			*wanted = value.Bool()
		default:
			return lists, false
		}
	}
	return lists, true
}

func openDocument(this js.Value, args []js.Value) interface{} {
	const usage = "usage: open(name, documentID, source, [{highlights, tags}])"
	if len(args) < 3 {
		return err(usage)
	}
	name, nameOK := stringArg(args[0])
	documentID, idOK := stringArg(args[1])
	sourceText, sourceOK := stringArg(args[2])
	lists, listsOK := listsArg(args, 3)
	if !nameOK || !idOK || !sourceOK || !listsOK {
		return err(usage)
	}
	if documentID == "" {
		return err("document id is required")
	}
	loaded, has := languages[name]
	if !has {
		return err("language not loaded: " + name)
	}

	source := toUTF16(sourceText)
	document := &runtimeDocument{
		runtime:  loaded,
		source:   source,
		parser:   gotreesitter.NewParser(loaded.language),
		revision: 1,
	}
	var parseErr error
	document.tree, parseErr = loaded.parseUTF16Units(document.parser, source, nil)
	if parseErr != nil {
		if document.tree != nil {
			document.tree.Release()
		}
		return err(parseErr.Error())
	}
	if document.tree == nil {
		return err("parse returned no tree")
	}
	if previous := documents[documentID]; previous != nil {
		previous.release()
	}
	documents[documentID] = document
	return toJS(document.analysis(false, nil, lists))
}

func updateDocument(this js.Value, args []js.Value) interface{} {
	const usage = "usage: update(documentID, source, [{highlights, tags}])"
	if len(args) < 2 {
		return err(usage)
	}
	documentID, idOK := stringArg(args[0])
	sourceText, sourceOK := stringArg(args[1])
	lists, listsOK := listsArg(args, 2)
	if !idOK || !sourceOK || !listsOK {
		return err(usage)
	}
	document, has := documents[documentID]
	if !has {
		return err("document not open: " + documentID)
	}
	newSource := toUTF16(sourceText)
	edit, _, closed, updateErr := document.updateSource(newSource)
	if updateErr != nil {
		if closed {
			delete(documents, documentID)
		}
		return err(updateErr.Error())
	}
	if closed {
		delete(documents, documentID)
		return err("update failed and the document was closed")
	}
	return toJS(document.analysis(true, &jsonEdit{edit.StartCodeUnit, edit.OldEndCodeUnit, edit.NewEndCodeUnit}, lists))
}

// offsetArg reads a UTF-16 offset. One outside of the text stands for the start or the end.
func offsetArg(value js.Value) (uint32, bool) {
	if value.Type() != js.TypeNumber || math.IsNaN(value.Float()) {
		return 0, false
	}
	return uint32(math.Max(0, math.Min(value.Float(), math.MaxUint32))), true
}

func highlightDocument(this js.Value, args []js.Value) interface{} {
	const usage = "usage: highlightDocument(documentID, start16, end16)"
	if len(args) < 3 {
		return err(usage)
	}
	documentID, idOK := stringArg(args[0])
	start16, startOK := offsetArg(args[1])
	end16, endOK := offsetArg(args[2])
	if !idOK || !startOK || !endOK {
		return err(usage)
	}
	document, has := documents[documentID]
	if !has {
		return err("document not open: " + documentID)
	}
	if document.runtime.highlighter == nil {
		return err("no highlight query was loaded for the language of document: " + documentID)
	}
	return toJS(document.highlightRange(start16, end16))
}

func closeDocument(this js.Value, args []js.Value) interface{} {
	if len(args) < 1 {
		return err("usage: close(documentID)")
	}
	documentID, idOK := stringArg(args[0])
	if !idOK {
		return err("usage: close(documentID)")
	}
	document, has := documents[documentID]
	if has {
		document.release()
		delete(documents, documentID)
	}
	return ok(map[string]interface{}{"closed": has})
}

func queryDocument(this js.Value, args []js.Value) interface{} {
	if len(args) < 2 {
		return err("usage: queryDocument(documentID, queryText)")
	}
	documentID, idOK := stringArg(args[0])
	queryText, queryOK := stringArg(args[1])
	if !idOK || !queryOK {
		return err("usage: queryDocument(documentID, queryText)")
	}
	document, has := documents[documentID]
	if !has {
		return err("document not open: " + documentID)
	}
	q, queryErr := gotreesitter.NewQuery(queryText, document.runtime.language)
	if queryErr != nil {
		res := map[string]interface{}{"ok": false, "error": queryErr.Error()}
		if m := queryErrorPos.FindStringSubmatch(queryErr.Error()); m != nil {
			if off, convErr := strconv.Atoi(m[1]); convErr == nil {
				res["errorOffset"] = off
			}
		}
		return res
	}
	return toJS(newQueryResult(executeQueryJSON(q, document.tree, document.runtime.language, maxQueryMatches)))
}

// ok and err return small results as Go maps, which syscall/js converts to JavaScript objects.
func ok(extra map[string]interface{}) interface{} {
	extra["ok"] = true
	return extra
}

func err(msg string) interface{} {
	return map[string]interface{}{"ok": false, "error": msg}
}

// toJS converts a result that can hold thousands of entries. It crosses as one JSON string,
// because every property that Go sets is a call into JavaScript.
func toJS(result interface{}) js.Value {
	text, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		panic(marshalErr) // results hold only numbers, strings, booleans and lists of them
	}
	return js.Global().Get("JSON").Call("parse", string(text))
}
