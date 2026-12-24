package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"maps"
	"reflect"
	"slices"
	"sort"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// External scanner hook for internal/ccore: the language's ExternalScanner
// over an ExternalLexer, one call per scan. The lex automata are not here:
// internal/ccore walks them itself (lexdfa.go) over the lex tables that
// ccore_bind.go converts. Nothing in this file parses; ccore_bind.go hands the
// hook to internal/ccore/bind, which the equality tests in cgo_harness use.

// unwrapAnyScanner returns the scanner inside the wrappers of the host, which is the one that
// scanmode knows and that a user has set.
func unwrapAnyScanner(v any) any {
	for langHost != nil && langHost.UnwrapScanner != nil {
		inner, ok := langHost.UnwrapScanner(v)
		if !ok {
			break
		}
		v = inner
	}
	return v
}

// ccoreExtScanner runs a language's ExternalScanner for one parser. The payload is created on the
// first scan. Every parse ends with close, also after a panic (ccore.Parser.extFinish); until then
// the lexer holds the text of the parse.
type ccoreExtScanner struct {
	sc           ExternalScanner
	payload      any
	checkpoint   scanmode.CheckpointStatus
	live         bool
	el           scanner.Lexer
	rangeCursor  bind.ScannerRangeCursor
	reg          scanmode.Registered
	unregistered bool
	layers       int

	// preserves says that the scanner declares PreservesStateOnScanFailure. preserved says that the
	// last scan was such a failed one, so that the payload is still in the state that it was
	// restored to; restored is a copy of the bytes of that state.
	preserves bool
	preserved bool
	restored  []byte
}

// ccoreScannerHook is the ccore.ExtScanner over a ccoreExtScanner. Its only field is not exported, so
// that nobody who holds the hook can replace what it calls.
type ccoreScannerHook struct{ a *ccoreExtScanner }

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
func ccoreCustomScannerEqual(a, b any, typ reflect.Type) bool {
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

func ccoreScannerMatches(st *ccoreLanguageTables, rawSC any) bool {
	if !st.scannerPresent || st.scannerError != "" {
		return !st.scannerPresent && rawSC == nil
	}
	rawInner := unwrapAnyScanner(rawSC)
	var private any = st.scanner
	for {
		original, ok := rawInner.(*externalScannerOrderAdapter)
		if !ok {
			break
		}
		copyAdapter, ok := private.(*externalScannerOrderAdapter)
		if !ok || original == nil || copyAdapter == nil || original.sourceCount != copyAdapter.sourceCount ||
			!slices.Equal(original.targetToSource, copyAdapter.targetToSource) ||
			!maps.Equal(original.sourceSymbolToIndex, copyAdapter.sourceSymbolToIndex) ||
			!maps.Equal(original.sourceResultToTarget, copyAdapter.sourceResultToTarget) ||
			original.targetGrammar != copyAdapter.targetGrammar || original.targetGrammarValid != copyAdapter.targetGrammarValid {
			return false
		}
		rawInner, private = unwrapAnyScanner(original.inner), copyAdapter.inner
	}
	rawPrivate := unwrapAnyScanner(private)
	if isNilValue(rawInner) || isNilValue(rawPrivate) || reflect.TypeOf(rawInner) != st.scannerType || reflect.TypeOf(rawPrivate) != st.scannerType {
		return false
	}
	if st.scannerRegistered {
		reg, ok := scanmode.Lookup(rawInner)
		return ok && reg.SameConfig != nil && reg.SameConfig(rawInner, rawPrivate)
	}
	return ccoreCustomScannerEqual(rawInner, rawPrivate, st.scannerType)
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
// false and the core runs it directly. Either way the innermost scanner's type
// can no longer register (scanmode.Bind).
func ccoreScannerChain(sc ExternalScanner) (reg scanmode.Registered, registered bool, layers int, reason string) {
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
	raw := unwrapAnyScanner(sc)
	if isNilValue(raw) {
		return scanmode.Registered{}, false, 0, errScannerNil
	}
	reg, ok := scanmode.Bind(raw)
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
	rawInner := unwrapAnyScanner(inner)
	scannerType := reflect.TypeOf(rawInner)
	var cloned ExternalScanner
	var key []byte
	if registered {
		private, regKey, ok := reg.Snapshot(rawInner)
		if !ok || isNilValue(private) || reflect.TypeOf(private) != scannerType {
			return nil, nil, nil, false, errScannerNotRegistered
		}
		cloned = WrapHostScanner(private)
		if cloned == nil {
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
	a := &ccoreExtScanner{sc: sc, reg: reg, unregistered: unregistered, layers: layers}
	// An order adapter does not have this method: it can turn a token of its scanner into a failed scan.
	if s, ok := unwrapAnyScanner(sc).(interface{ PreservesStateOnScanFailure() bool }); ok {
		a.preserves = s.PreservesStateOnScanFailure()
	}
	return a, nil
}

// Scan is ccore.ExtScanner.Scan.
func (h ccoreScannerHook) Scan(src []byte, pos int, row, col uint32, prev []byte, valid []bool, buf []byte, out *ccore.ExtScan) bool {
	h.a.el.Reset(src, pos, row, col) // ts_lexer_start
	return h.a.scan(prev, valid, buf, out)
}

// ScanIncluded is ccore.RangedExtScanner.ScanIncluded.
func (h ccoreScannerHook) ScanIncluded(src []byte, cursor ccore.ScannerCursor, prev []byte, valid []bool, buf []byte, out *ccore.ExtScan) bool {
	a := h.a
	a.rangeCursor.Reset(cursor)
	at := cursor.Position()
	a.el.ResetIncluded(src, int(at.Bytes()), at.Row(), at.Col(), &a.rangeCursor)
	return a.scan(prev, valid, buf, out)
}

// Close is ccore.ExtScanner.Close.
func (h ccoreScannerHook) Close() (stateLost bool) { return h.a.close() }

// scan runs C's deserialize, scan and serialize in that order, from the position of the lexer
// (ts_parser__external_scanner_deserialize, _scan, _serialize).
func (a *ccoreExtScanner) scan(prev []byte, valid []bool, buf []byte, out *ccore.ExtScan) bool {
	if !a.live {
		a.create()
	}
	if !a.preserved || !bytes.Equal(prev, a.restored) {
		a.sc.Deserialize(a.payload, prev)
		if a.preserves {
			a.restored = append(a.restored[:0], prev...)
		}
	}
	el := &a.el
	found := a.sc.Scan(a.payload, el, valid)
	a.preserved = a.preserves && !found
	out.DidGetColumn = el.DidGetColumn()
	out.LookaheadEnd = el.LookaheadEndByte() // ts_lexer_finish
	if !found {
		return false
	}
	res, ok := el.Result()
	if !ok {
		return false
	}
	out.StateLen = a.sc.Serialize(a.payload, buf)
	out.CheckpointIncomplete = a.stateIncomplete()
	out.Token = ccore.Token{
		Symbol:       ccore.Symbol(res.Symbol),
		StartByte:    res.StartByte,
		EndByte:      res.EndByte,
		StartRow:     res.StartPoint.Row,
		StartCol:     res.StartPoint.Column,
		EndRow:       res.EndPoint.Row,
		EndCol:       res.EndPoint.Column,
		LookaheadEnd: res.LookaheadEndByte,
	}
	return true
}

// create is ts_parser__external_scanner_create.
func (a *ccoreExtScanner) create() {
	a.payload, a.live, a.preserved = a.sc.Create(), true, false
	if err := ccoreEnter(a.payload, a.reg, a.unregistered, a.layers); err != nil {
		panic(err.Error())
	}
	inner := a.payload
	for range a.layers {
		inner = inner.(*externalScannerOrderAdapterPayload).inner
	}
	a.checkpoint, _ = inner.(scanmode.CheckpointStatus)
}

// close clears the embedded lexer and destroys the scanner payload if one exists
// (ts_parser__external_scanner_destroy). The lexer and cursor are cleared before
// any early return or release call so a pooled parser never retains the last
// document slice. The payload is detached and live is cleared before anything of
// the scanner runs, so a panic in Destroy leaves one destruction attempt only:
// a second close does nothing. It reports whether the payload says that it has not
// saved all of its state.
func (a *ccoreExtScanner) close() (stateLost bool) {
	a.el.ClearSource()
	a.rangeCursor.Clear()
	if !a.live {
		return false
	}
	stateLost = a.stateIncomplete()
	p := a.payload
	a.payload, a.live = nil, false
	a.checkpoint = nil
	ccoreRelease(a.sc, p, a.layers)
	return stateLost
}

func (a *ccoreExtScanner) stateIncomplete() bool {
	return a.checkpoint != nil && a.checkpoint.CheckpointIncomplete()
}

// hook returns the ccore.ExtScanner for this scanner.
func (a *ccoreExtScanner) hook() ccoreScannerHook { return ccoreScannerHook{a} }

// ccoreNoScanner is the hook of a language that declares external symbols but has no external
// scanner, such as one that grammargen.GenerateLanguage made without a Go scanner. It finds nothing
// and does not move the lookahead frontier, as in C (C/parser.c:653, external_scanner.scan ==
// NULL), so that the language parses with its internal lexer.
type ccoreNoScanner struct{}

func (ccoreNoScanner) Scan([]byte, int, uint32, uint32, []byte, []bool, []byte, *ccore.ExtScan) bool {
	return false
}

func (ccoreNoScanner) ScanIncluded([]byte, ccore.ScannerCursor, []byte, []bool, []byte, *ccore.ExtScan) bool {
	return false
}

func (ccoreNoScanner) Close() (stateLost bool) { return false }
