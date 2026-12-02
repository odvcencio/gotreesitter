package gotreesitter

import (
	"encoding/binary"
	"errors"
	"maps"
	"reflect"
	"slices"
	"sort"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External scanner hook for internal/ccore: the language's ExternalScanner
// over an ExternalLexer, one call per scan. The lex automata are not here:
// internal/ccore walks them itself (lexdfa.go) over the lex tables that
// ccore_bind.go converts. Nothing in this file parses; ccore_bind.go hands the
// hook to internal/ccore/bind, which the equality tests in cgo_harness use.

// ccoreExtScanner serves ccore.ExtScanner (through bind.NewFuncScanner, so that no
// exported method lands on a root type and in the API snapshots) over a language's
// ExternalScanner. The payload is created on the first Scan and destroyed by
// Close.
type ccoreExtScanner struct {
	sc          ExternalScanner
	payload     any
	checkpoint  scanmode.CheckpointStatus
	live        bool
	el          ExternalLexer
	rangeCursor ccore.ScannerCursor
	// reg is the registration of the innermost scanner (scanmode.RegisterScanner);
	// unregistered is true when the innermost scanner is a custom ExternalScanner
	// not registered in scanmode (zero value false keeps registered checks on).
	// layers is the number of order adapters around it.
	reg          scanmode.Registered
	unregistered bool
	layers       int
}

// ccoreValueComparable reports whether v can be compared with == at runtime
// without panicking. Go's reflect.Type.Comparable returns true for interface
// types and structs/arrays containing interface fields even when the dynamic
// value inside an interface is uncomparable (for example, a struct holding a
// slice). Pointers are always runtime-comparable by address without walking
// their pointee, so recursion over inline values always terminates.
func ccoreValueComparable(v reflect.Value) bool {
	if !v.IsValid() {
		return true
	}
	switch v.Kind() {
	case reflect.Slice, reflect.Map, reflect.Func:
		return false
	case reflect.Interface:
		return v.IsNil() || ccoreValueComparable(v.Elem())
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if !ccoreValueComparable(v.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if !ccoreValueComparable(v.Field(i)) {
				return false
			}
		}
		return true
	default:
		return true
	}
}

// ccoreCustomScannerEqual compares two non-nil unregistered custom scanners of
// the same concrete type without panicking on non-comparable types or
// interface fields holding non-comparable dynamic values.
func ccoreCustomScannerEqual(a, b ExternalScanner, typ reflect.Type) bool {
	if typ != nil && typ.Comparable() {
		switch typ.Kind() {
		case reflect.Struct, reflect.Array, reflect.Interface:
			if ccoreValueComparable(reflect.ValueOf(a)) && ccoreValueComparable(reflect.ValueOf(b)) {
				return a == b
			}
		default:
			return a == b
		}
	}
	return reflect.DeepEqual(a, b)
}

// ccoreScannerMatches compares the caller's configuration with the private
// snapshot. A scanner without an exact comparison must be snapshotted again.
func ccoreScannerMatches(st *ccoreLanguageTables, sc ExternalScanner) bool {
	if !st.scannerPresent || st.scannerError != "" {
		return !st.scannerPresent && sc == nil
	}
	private := st.scanner
	for {
		original, ok := sc.(*externalScannerOrderAdapter)
		if !ok {
			break
		}
		copy, ok := private.(*externalScannerOrderAdapter)
		if !ok || original == nil || copy == nil || original.sourceCount != copy.sourceCount ||
			!slices.Equal(original.targetToSource, copy.targetToSource) ||
			!maps.Equal(original.sourceSymbolToIndex, copy.sourceSymbolToIndex) ||
			!maps.Equal(original.sourceResultToTarget, copy.sourceResultToTarget) ||
			original.targetGrammar != copy.targetGrammar || original.targetGrammarValid != copy.targetGrammarValid {
			return false
		}
		sc, private = original.inner, copy.inner
	}
	if isNilValue(sc) || isNilValue(private) || reflect.TypeOf(sc) != st.scannerType || reflect.TypeOf(private) != st.scannerType {
		return false
	}
	if st.scannerRegistered {
		reg, ok := scanmode.Lookup(sc)
		return ok && reg.SameConfig != nil && reg.SameConfig(sc, private)
	}
	return ccoreCustomScannerEqual(sc, private, st.scannerType)
}

// Reasons a grammar is not served by the core.
const (
	errScannerNotRegistered = scanmode.ReasonScannerNotRegistered
	errScannerNil           = scanmode.ReasonScannerNil
	errPayloadNotRegistered = scanmode.ReasonPayloadNotRegistered
)

// isNilValue reports whether v is a nil interface or holds a nil pointer, map,
// slice, channel or function.
func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	switch rv := reflect.ValueOf(v); rv.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func, reflect.Interface:
		return rv.IsNil()
	}
	return false
}

// ccoreScannerChain walks sc: zero or more order adapters, then the innermost
// scanner. A nil scanner value, directly or under an adapter, is refused with
// errScannerNil before any method of it is called. For a built-in scanner
// registered with scanmode.RegisterScanner, registered is true and reg holds
// its registration; for any other non-nil custom ExternalScanner, registered is
// false and the core runs it directly.
func ccoreScannerChain(sc ExternalScanner) (reg scanmode.Registered, registered bool, layers int, reason string) {
	scanmode.Freeze()
	for {
		if isNilValue(sc) {
			return scanmode.Registered{}, false, 0, errScannerNil
		}
		a, isAdapter := sc.(*externalScannerOrderAdapter)
		if !isAdapter {
			break
		}
		layers++
		sc = a.inner
	}
	reg, ok := scanmode.Lookup(sc)
	return reg, ok, layers, ""
}

// ccoreScannerSnapshot copies the chain and encodes every adapter setting.
func ccoreScannerSnapshot(sc ExternalScanner) (ExternalScanner, reflect.Type, []byte, string) {
	cloned, scannerType, b, _, reason := ccoreScannerSnapshotInfo(sc)
	return cloned, scannerType, b, reason
}

// ccoreScannerSnapshotInfo is ccoreScannerSnapshot and also reports whether the
// innermost scanner is registered in scanmode.
func ccoreScannerSnapshotInfo(sc ExternalScanner) (ExternalScanner, reflect.Type, []byte, bool, string) {
	reg, registered, layers, reason := ccoreScannerChain(sc)
	if reason != "" {
		return nil, nil, nil, false, reason
	}
	adapters := make([]*externalScannerOrderAdapter, 0, layers)
	inner := sc
	for i := 0; i < layers; i++ {
		a := inner.(*externalScannerOrderAdapter)
		adapters = append(adapters, a)
		inner = a.inner
	}
	scannerType := reflect.TypeOf(inner)
	var cloned ExternalScanner
	var key []byte
	if registered {
		private, regKey, ok := reg.Snapshot(inner)
		var valid bool
		cloned, valid = private.(ExternalScanner)
		if !ok || !valid || isNilValue(cloned) || reflect.TypeOf(cloned) != scannerType {
			return nil, nil, nil, false, errScannerNotRegistered
		}
		key = regKey
	} else {
		cloned = inner
		key = []byte("custom:" + scannerType.String())
	}
	b := binary.AppendUvarint(nil, uint64(layers))
	putInt := func(v int) { b = binary.AppendVarint(b, int64(v)) }
	for _, a := range adapters {
		putInt(a.sourceCount)
		b = binary.AppendUvarint(b, uint64(len(a.targetToSource)))
		for _, v := range a.targetToSource {
			putInt(v)
		}
		keys := make([]int, 0, len(a.sourceSymbolToIndex))
		for k := range a.sourceSymbolToIndex {
			keys = append(keys, int(k))
		}
		sort.Ints(keys)
		b = binary.AppendUvarint(b, uint64(len(keys)))
		for _, k := range keys {
			putInt(k)
			putInt(a.sourceSymbolToIndex[Symbol(k)])
		}
		keys = keys[:0]
		for k := range a.sourceResultToTarget {
			keys = append(keys, int(k))
		}
		sort.Ints(keys)
		b = binary.AppendUvarint(b, uint64(len(keys)))
		for _, k := range keys {
			putInt(k)
			putInt(int(a.sourceResultToTarget[Symbol(k)]))
		}
		b = append(b, a.targetGrammar[:]...)
		if a.targetGrammarValid {
			b = append(b, 1)
		} else {
			b = append(b, 0)
		}
	}
	b = binary.AppendUvarint(b, uint64(len(key)))
	b = append(b, key...)
	for i := len(adapters) - 1; i >= 0; i-- {
		original := adapters[i]
		dup := *original
		dup.inner = cloned
		if original.targetToSource != nil {
			dup.targetToSource = append([]int{}, original.targetToSource...)
		}
		if original.sourceSymbolToIndex != nil {
			dup.sourceSymbolToIndex = make(map[Symbol]int, len(original.sourceSymbolToIndex))
			for k, v := range original.sourceSymbolToIndex {
				dup.sourceSymbolToIndex[k] = v
			}
		}
		if original.sourceResultToTarget != nil {
			dup.sourceResultToTarget = make(map[Symbol]Symbol, len(original.sourceResultToTarget))
			for k, v := range original.sourceResultToTarget {
				dup.sourceResultToTarget[k] = v
			}
		}
		cloned = &dup
	}
	return cloned, scannerType, b, registered, ""
}

// ccoreEnter walks a payload created by the chain: order adapter payloads (each
// marked as driven by the core), then for a registered scanner checks the
// innermost payload's concrete type. Unregistered custom scanners skip payload
// type enforcement.
func ccoreEnter(payload any, reg scanmode.Registered, unregistered bool, layers int) error {
	for i := 0; i < layers; i++ {
		w, ok := payload.(*externalScannerOrderAdapterPayload)
		if !ok || w == nil {
			return errors.New(errPayloadNotRegistered)
		}
		w.coreMode = true
		payload = w.inner
	}
	if unregistered {
		return nil
	}
	if _, isAdapter := payload.(*externalScannerOrderAdapterPayload); isAdapter || reflect.TypeOf(payload) != reg.Payload {
		return errors.New(errPayloadNotRegistered)
	}
	return nil
}

// ccoreLeave clears the adapter flag on every order-adapter layer of payload.
func ccoreLeave(payload any, layers int) {
	for i := 0; i < layers; i++ {
		w, ok := payload.(*externalScannerOrderAdapterPayload)
		if !ok || w == nil {
			return
		}
		next := w.inner
		w.coreMode = false
		payload = next
	}
}

// ccoreRelease ends the core's use of a payload: adapter flags are cleared and
// the scanner's Destroy runs exactly once.
func ccoreRelease(sc ExternalScanner, payload any, layers int) {
	ccoreLeave(payload, layers)
	sc.Destroy(payload)
}

// newCcoreExtScanner builds the core's scanner hook over sc, or fails with the
// named reason when the scanner is nil or a registered scanner's payload violates
// its contract: it creates a probe payload, enters it, and releases it.
func newCcoreExtScanner(sc ExternalScanner) (*ccoreExtScanner, error) {
	reg, registered, layers, reason := ccoreScannerChain(sc)
	if reason != "" {
		return nil, errors.New(reason)
	}
	unregistered := !registered
	p := sc.Create()
	defer ccoreRelease(sc, p, layers)
	if err := ccoreEnter(p, reg, unregistered, layers); err != nil {
		return nil, err
	}
	return &ccoreExtScanner{sc: sc, reg: reg, unregistered: unregistered, layers: layers}, nil
}

// scan runs C's deserialize, scan and serialize in that order
// (ts_parser__external_scanner_deserialize, _scan, _serialize).
func (a *ccoreExtScanner) scan(src []byte, pos int, row, col uint32, prev []byte, valid []bool, buf []byte, out *ccore.ExtScan) bool {
	return a.scanWithCursor(src, pos, row, col, nil, prev, valid, buf, out)
}

func (a *ccoreExtScanner) scanIncluded(src []byte, cursor ccore.ScannerCursor, prev []byte, valid []bool, buf []byte, out *ccore.ExtScan) bool {
	a.rangeCursor = cursor
	at := cursor.Position()
	return a.scanWithCursor(src, int(at.Bytes()), at.Row(), at.Col(), &a.rangeCursor, prev, valid, buf, out)
}

func (a *ccoreExtScanner) scanWithCursor(src []byte, pos int, row, col uint32, cursor *ccore.ScannerCursor, prev []byte, valid []bool, buf []byte, out *ccore.ExtScan) bool {
	defer func() {
		a.el.clearSource()
		if cursor != nil {
			a.rangeCursor = ccore.ScannerCursor{}
		}
		if r := recover(); r != nil { // a panic ends the parse: release the payload
			a.close()
			panic(r)
		}
	}()
	if !a.live { // ts_parser__external_scanner_create
		a.payload, a.live = a.sc.Create(), true
		if err := ccoreEnter(a.payload, a.reg, a.unregistered, a.layers); err != nil {
			panic(err.Error())
		}
		inner := a.payload
		for range a.layers {
			inner = inner.(*externalScannerOrderAdapterPayload).inner
		}
		a.checkpoint, _ = inner.(scanmode.CheckpointStatus)
	}
	el := &a.el
	el.reset(src, pos, row, col) // ts_lexer_start
	if cursor != nil {
		el.rangeCursor = cursor
		if pos == 0 && !el.atEOF() {
			if el.Lookahead() == byteOrderMarkRune {
				el.Advance(true)
			}
			el.columnData, el.columnDataValid = 0, true
		}
	}
	a.sc.Deserialize(a.payload, prev)
	found := a.sc.Scan(a.payload, el, valid)
	out.DidGetColumn = el.didGetColumn
	out.LookaheadEnd = el.lookaheadEndByteAtCursor() // ts_lexer_finish
	if !found {
		return false
	}
	tok, ok := el.token()
	if !ok {
		return false
	}
	out.StateLen = a.sc.Serialize(a.payload, buf)
	out.CheckpointIncomplete = a.checkpoint != nil && a.checkpoint.CheckpointIncomplete()
	out.Token = ccore.Token{
		Symbol:       ccore.Symbol(tok.Symbol),
		StartByte:    tok.StartByte,
		EndByte:      tok.EndByte,
		StartRow:     tok.StartPoint.Row,
		StartCol:     tok.StartPoint.Column,
		EndRow:       tok.EndPoint.Row,
		EndCol:       tok.EndPoint.Column,
		LookaheadEnd: tok.lexerLookaheadEndByte,
	}
	return true
}

// close clears the embedded lexer and destroys the scanner payload if one exists
// (ts_parser__external_scanner_destroy). The lexer and cursor are cleared before
// any early return or release call so a pooled parser never retains the last
// document slice. The payload is detached and live is cleared before anything of
// the scanner runs, so a panic in Destroy leaves one destruction attempt only:
// a second close does nothing.
func (a *ccoreExtScanner) close() {
	a.el.clearSource()
	a.rangeCursor = ccore.ScannerCursor{}
	if !a.live {
		return
	}
	p := a.payload
	a.payload, a.live = nil, false
	a.checkpoint = nil
	ccoreRelease(a.sc, p, a.layers)
}

// hook returns the ccore.ExtScanner for this scanner.
func (a *ccoreExtScanner) hook() ccore.ExtScanner {
	return bind.NewRangedFuncScanner(a.scan, a.scanIncluded, a.close)
}

// ccoreNoopScannerHook returns a stateless external scanner hook that always
// reports no match without advancing the lookahead frontier. It matches C
// tree-sitter's behavior when a Language declares external symbols without an
// attached external scanner (C/parser.c:653, external_scanner.scan == NULL),
// allowing grammars generated without a Go scanner (for example via
// grammargen.GenerateLanguage) to parse with their internal DFA lexer.
func ccoreNoopScannerHook() ccore.ExtScanner {
	return bind.NewRangedFuncScanner(
		func([]byte, int, uint32, uint32, []byte, []bool, []byte, *ccore.ExtScan) bool {
			return false
		},
		func([]byte, ccore.ScannerCursor, []byte, []bool, []byte, *ccore.ExtScan) bool {
			return false
		},
		func() {},
	)
}
