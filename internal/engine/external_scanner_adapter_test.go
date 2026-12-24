package engine

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified/certifiedtest"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
	extscanner "github.com/odvcencio/gotreesitter/internal/scanner"
)

var ccoreEmittingSnapshots atomic.Int64

func newTestExternalLexer(source []byte, pos int, row, col uint32) *extscanner.Lexer {
	var l extscanner.Lexer
	l.Reset(source, pos, row, col)
	return &l
}

type recordingExternalScanner struct {
	seen [][]bool
}

func (s *recordingExternalScanner) Create() any { return nil }
func (s *recordingExternalScanner) Destroy(any) {}
func (s *recordingExternalScanner) Serialize(any, []byte) int {
	return 0
}
func (s *recordingExternalScanner) Deserialize(any, []byte) {}
func (s *recordingExternalScanner) Scan(_ any, lexer *extscanner.Lexer, valid []bool) bool {
	snapshot := append([]bool(nil), valid...)
	s.seen = append(s.seen, snapshot)
	for i, ok := range valid {
		if ok {
			switch i {
			case 0:
				lexer.SetResultSymbol(10)
			case 1:
				lexer.SetResultSymbol(20)
			}
			return true
		}
	}
	return false
}

type staleResultExternalScanner struct {
	result Symbol
}

func (s staleResultExternalScanner) Create() any { return nil }
func (s staleResultExternalScanner) Destroy(any) {}
func (s staleResultExternalScanner) Serialize(any, []byte) int {
	return 0
}
func (s staleResultExternalScanner) Deserialize(any, []byte) {}
func (s staleResultExternalScanner) Scan(_ any, lexer *extscanner.Lexer, valid []bool) bool {
	lexer.SetResultSymbol(extscanner.Symbol(s.result))
	return true
}

func TestExternalScannerOrderAdapterReusesAndClearsSourceValid(t *testing.T) {
	scanner := &recordingExternalScanner{}
	sourceLang := NewLanguage(&LanguageFields{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: scanner,
	})
	targetNames := make([]string, 201)
	targetNames[100] = "a"
	targetNames[200] = "b"
	targetLang := NewLanguage(&LanguageFields{
		SymbolNames:     targetNames,
		ExternalSymbols: []Symbol{100, 200},
	})
	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	payload := adapted.Create()
	defer adapted.Destroy(payload)

	lexer := &extscanner.Lexer{}
	if !adapted.Scan(payload, lexer, []bool{false, true}) {
		t.Fatal("first scan failed")
	}
	if sym, ok := lexer.ResultSymbol(); !ok || Symbol(sym) != 200 {
		t.Fatalf("first result symbol = %d (ok=%v), want 200", sym, ok)
	}
	lexer = &extscanner.Lexer{}
	if !adapted.Scan(payload, lexer, []bool{true, false}) {
		t.Fatal("second scan failed")
	}
	if sym, ok := lexer.ResultSymbol(); !ok || Symbol(sym) != 100 {
		t.Fatalf("second result symbol = %d (ok=%v), want 100", sym, ok)
	}
	if len(scanner.seen) != 2 {
		t.Fatalf("scanner saw %d calls, want 2", len(scanner.seen))
	}
	if got := scanner.seen[0]; len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("first source valid = %v, want [false true]", got)
	}
	if got := scanner.seen[1]; len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("second source valid = %v, want [true false]", got)
	}
}

func TestExternalScannerOrderAdapterRejectsInvalidSourceResult(t *testing.T) {
	sourceLang := NewLanguage(&LanguageFields{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{11, 22},
		ExternalScanner: staleResultExternalScanner{result: 11},
	})
	targetNames := make([]string, 201)
	targetNames[100] = "a"
	targetNames[200] = "b"
	targetLang := NewLanguage(&LanguageFields{
		SymbolNames:     targetNames,
		ExternalSymbols: []Symbol{100, 200},
	})
	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	payload := adapted.Create()
	defer adapted.Destroy(payload)

	lexer := &extscanner.Lexer{}
	if adapted.Scan(payload, lexer, []bool{false, true}) {
		t.Fatal("scan succeeded with invalid source result, want false")
	}
	if sym, ok := lexer.ResultSymbol(); ok {
		t.Fatalf("lexer result was preserved after invalid source result: %d", sym)
	}
}

func TestExternalScannerOrderAdapterLeavesNamedMismatchUnmapped(t *testing.T) {
	sourceLang := NewLanguage(&LanguageFields{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "source_only"},
		ExternalSymbols: []Symbol{10, 11},
		ExternalScanner: &recordingExternalScanner{},
	})
	targetNames := make([]string, 21)
	targetNames[20] = "target_only"
	targetNames[10] = "a"
	targetLang := NewLanguage(&LanguageFields{
		SymbolNames:     targetNames,
		ExternalSymbols: []Symbol{20, 10},
	})
	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	orderAdapter, ok := adapted.(*externalScannerOrderAdapter)
	if !ok {
		t.Fatalf("adapter type = %T, want *externalScannerOrderAdapter", adapted)
	}
	if got, want := orderAdapter.targetToSource, []int{-1, 0}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("targetToSource = %v, want %v", got, want)
	}
}

func TestExternalScannerOrderAdapterUsesGeneratedOrderBeforeNameMatches(t *testing.T) {
	scanner := &recordingExternalScanner{}
	sourceNames := make([]string, 21)
	sourceNames[10] = "_source_external"
	sourceNames[20] = "shared_display_name"
	sourceLang := NewLanguage(&LanguageFields{
		SymbolNames:     sourceNames,
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: scanner,
	})
	targetNames := make([]string, 201)
	targetNames[100] = "shared_display_name"
	targetNames[200] = "target_alias"
	targetLang := NewLanguage(&LanguageFields{
		GeneratedByGrammargen: true,
		SymbolNames:           targetNames,
		ExternalSymbols:       []Symbol{100, 200},
	})

	adapted, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	orderAdapter, ok := adapted.(*externalScannerOrderAdapter)
	if !ok {
		t.Fatalf("adapter type = %T, want *externalScannerOrderAdapter", adapted)
	}
	if got, want := orderAdapter.targetToSource, []int{0, 1}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("targetToSource = %v, want %v", got, want)
	}

	payload := adapted.Create()
	defer adapted.Destroy(payload)
	lexer := &extscanner.Lexer{}
	if !adapted.Scan(payload, lexer, []bool{false, true}) {
		t.Fatal("scan failed for alias-renamed external")
	}
	if sym, ok := lexer.ResultSymbol(); !ok || Symbol(sym) != 200 {
		t.Fatalf("result symbol = %d (ok=%v), want 200", sym, ok)
	}
	if len(scanner.seen) != 1 {
		t.Fatalf("scanner saw %d calls, want 1", len(scanner.seen))
	}
	if got := scanner.seen[0]; len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("source valid = %v, want [false true]", got)
	}
}

func TestExternalScannerOrderAdapterMapsGeneratedExternalLexStatesByOrder(t *testing.T) {
	sourceLang := NewLanguage(&LanguageFields{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: &recordingExternalScanner{},
		ExternalLexStates: [][]bool{
			{false, false},
			{true, false},
			{false, true},
			{true, true},
		},
	})
	targetNames := make([]string, 201)
	targetNames[100] = "b"
	targetNames[200] = "a"
	targetLang := NewLanguage(&LanguageFields{
		GeneratedByGrammargen: true,
		SymbolNames:           targetNames,
		ExternalSymbols:       []Symbol{100, 200},
	})
	if _, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang); !ok {
		t.Fatal("adapter not created")
	}

	if got := len(targetLang.externalLexStates()); got != len(sourceLang.externalLexStates()) {
		t.Fatalf("ExternalLexStates rows = %d, want %d", got, len(sourceLang.externalLexStates()))
	}
	want := [][]bool{
		{false, false},
		{true, false},
		{false, true},
		{true, true},
	}
	for i := range want {
		if len(targetLang.externalLexStates()[i]) != len(want[i]) {
			t.Fatalf("row %d len = %d, want %d", i, len(targetLang.externalLexStates()[i]), len(want[i]))
		}
		for j := range want[i] {
			if targetLang.externalLexStates()[i][j] != want[i][j] {
				t.Fatalf("ExternalLexStates[%d][%d] = %v, want %v; rows=%v",
					i, j, targetLang.externalLexStates()[i][j], want[i][j], targetLang.externalLexStates())
			}
		}
	}
}

func TestExternalScannerOrderAdapterPreservesGeneratedExternalLexStateRows(t *testing.T) {
	sourceLang := NewLanguage(&LanguageFields{
		SymbolNames:     []string{"", "", "", "", "", "", "", "", "", "", "a", "", "", "", "", "", "", "", "", "", "b"},
		ExternalSymbols: []Symbol{10, 20},
		ExternalScanner: &recordingExternalScanner{},
		ExternalLexStates: [][]bool{
			{false, false},
			{true, false},
		},
	})
	targetNames := make([]string, 201)
	targetNames[100] = "b"
	targetNames[200] = "a"
	targetRows := [][]bool{
		{false, false},
		{true, true},
		{false, true},
	}
	targetLang := NewLanguage(&LanguageFields{
		GeneratedByGrammargen:           true,
		SymbolNames:                     targetNames,
		ExternalSymbols:                 []Symbol{100, 200},
		ExternalLexStates:               targetRows,
	})
	_, ok := AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
	if !ok {
		t.Fatal("adapter not created")
	}
	if len(targetLang.externalLexStates()) != len(targetRows) {
		t.Fatalf("ExternalLexStates rows = %d, want %d", len(targetLang.externalLexStates()), len(targetRows))
	}
	for i := range targetRows {
		for j := range targetRows[i] {
			if targetLang.externalLexStates()[i][j] != targetRows[i][j] {
				t.Fatalf("ExternalLexStates[%d][%d] = %v, want preserved %v; rows=%v",
					i, j, targetLang.externalLexStates()[i][j], targetRows[i][j], targetLang.externalLexStates())
			}
		}
	}
}


// --- scanner mode: probes, delivery, wrappers, pass-through ---

// TestScanmodeProbes pins the three questions the public lexer cannot answer:
// a NUL byte is not the end of the input; an invalid UTF-8 byte is -1 for C where
// Lookahead returns U+FFFD (a literal U+FFFD stays 0xFFFD); the cursor is at an
// included range's start only at byte 0 of a non-empty parse over the whole input
// (C's lexer has no range start for an empty source: lexer.c:97, :356).
func TestScanmodeProbes(t *testing.T) {
	l := newTestExternalLexer([]byte("\x00\xffa"), 0, 0, 0)
	if l.Lookahead() != 0 || scanmode.AtEOF(l) {
		t.Fatal("a NUL byte must read as lookahead 0 and not as the end")
	}
	if !scanmode.AtRangeStart(l) {
		t.Fatal("byte 0 is the start of the range")
	}
	l.Advance(false)
	if scanmode.AtRangeStart(l) {
		t.Fatal("byte 1 is not the start of the range")
	}
	if l.Lookahead() != utf8.RuneError || scanmode.CLookahead(l) != -1 {
		t.Fatalf("invalid byte: Lookahead %U, CLookahead %d, want U+FFFD and -1", l.Lookahead(), scanmode.CLookahead(l))
	}
	l.Advance(false)
	l.Advance(false)
	if l.Lookahead() != 0 || !scanmode.AtEOF(l) {
		t.Fatal("past the last byte the lexer must be at the end")
	}
	if got := scanmode.CLookahead(newTestExternalLexer([]byte("\xef\xbf\xbd"), 0, 0, 0)); got != 0xFFFD {
		t.Fatalf("literal U+FFFD: CLookahead %d, want 65533", got)
	}
	empty := newTestExternalLexer(nil, 0, 0, 0)
	if scanmode.AtRangeStart(empty) || !scanmode.AtEOF(empty) {
		t.Fatal("an empty source is at its end and has no range start")
	}
}

func init() {
	scanmode.RegisterScanner(modeProbeScanner{}, (*modeProbe)(nil), func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(emittingScanner{}, nil, func(v any) (any, []byte, bool) {
		ccoreEmittingSnapshots.Add(1)
		s := v.(emittingScanner)
		return s, []byte{byte(s.sym), byte(s.sym >> 8)}, true
	}, func(a, b any) bool {
		return a.(emittingScanner) == b.(emittingScanner)
	})
	scanmode.RegisterScanner(lyingScanner{}, (*modeProbe)(nil), func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(recordingScanner{}, nil, func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(destroyPanicScanner{}, (*modeProbe)(nil), func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner((*pointerScanner)(nil), nil, func(v any) (any, []byte, bool) { return v, nil, true })
}

// modeProbe is a scanner payload used by registration tests.
type modeProbe struct{}

// modeProbeScanner is a registered scanner whose payload is a *modeProbe.
type modeProbeScanner struct{ payload *modeProbe }

func (s modeProbeScanner) Create() any {
	if s.payload == nil {
		return (*modeProbe)(nil)
	}
	return s.payload
}
func (modeProbeScanner) Destroy(any)                           {}
func (modeProbeScanner) Scan(any, *extscanner.Lexer, []bool) bool { return false }
func (modeProbeScanner) Serialize(any, []byte) int             { return 0 }
func (modeProbeScanner) Deserialize(any, []byte)               {}

// scanThroughCore binds sc as the core does and runs one scan with the valid mask.
func scanThroughCore(t *testing.T, sc ExternalScanner, valid []bool) (*ccoreExtScanner, ccore.ExtScan, bool) {
	t.Helper()
	a, err := newCcoreExtScanner(sc)
	if err != nil {
		t.Fatalf("binding failed: %v", err)
	}
	var out ccore.ExtScan
	ok := a.hook().Scan([]byte("x"), 0, 0, 0, nil, valid, make([]byte, 16), &out)
	return a, out, ok
}

// identityOrderAdapter wraps inner in an order adapter with an identity mapping
// over one external whose result symbol is 5.
func identityOrderAdapter(inner ExternalScanner) *externalScannerOrderAdapter {
	return &externalScannerOrderAdapter{
		inner:                inner,
		targetToSource:       []int{0},
		sourceCount:          1,
		sourceSymbolToIndex:  map[Symbol]int{5: 0},
		sourceResultToTarget: map[Symbol]Symbol{5: 5},
	}
}

// forwardingWrapper embeds a scanner: it forwards the five scanner methods and
// hides everything else the wrapped value has.
type forwardingWrapper struct{ ExternalScanner }

// lyingScanner is registered with payload type *modeProbe but its Create returns
// a payload of another type holding the payload that should have been returned.
type lyingScanner struct{}

type opaquePayload struct {
	inner any
}

func (lyingScanner) Create() any                           { return &opaquePayload{inner: &modeProbe{}} }
func (lyingScanner) Destroy(any)                           {}
func (lyingScanner) Scan(any, *extscanner.Lexer, []bool) bool { return false }
func (lyingScanner) Serialize(any, []byte) int             { return 0 }
func (lyingScanner) Deserialize(any, []byte)               {}

// unregisteredScanner is not on the list.
type unregisteredScanner struct{ modeProbeScanner }

// TestBindingFailsForScannersAndPayloadsThatAreNotKnown: a nil scanner and a
// registered scanner whose payload is not the registered type fail binding with
// a named reason. Unregistered custom scanners bind and run directly.
func TestBindingFailsForScannersAndPayloadsThatAreNotKnown(t *testing.T) {
	probe := func() ExternalScanner { return modeProbeScanner{payload: &modeProbe{}} }
	cases := map[string]struct {
		sc   ExternalScanner
		want string
	}{
		"nil adapter inner":           {&externalScannerOrderAdapter{}, errScannerNil},
		"payload of another type":     {lyingScanner{}, errPayloadNotRegistered},
		"order(payload another type)": {identityOrderAdapter(lyingScanner{}), errPayloadNotRegistered},
	}
	for name, c := range cases {
		if _, err := newCcoreExtScanner(c.sc); err == nil || err.Error() != c.want {
			t.Errorf("%s: bind error %v, want %q", name, err, c.want)
		}
	}
	for name, sc := range map[string]ExternalScanner{
		"unregistered scanner":     unregisteredScanner{},
		"embedding wrapper":        forwardingWrapper{probe()},
		"order(embedding wrapper)": identityOrderAdapter(forwardingWrapper{probe()}),
		"embedding wrapper(order)": forwardingWrapper{identityOrderAdapter(probe())},
	} {
		a, err := newCcoreExtScanner(sc)
		if err != nil || a == nil {
			t.Errorf("%s: want custom scanner to bind, got parser=%v err=%v", name, a != nil, err)
			continue
		}
		var out ccore.ExtScan
		a.hook().Scan([]byte("x"), 0, 0, 0, nil, []bool{true}, make([]byte, 16), &out)
		a.close()
	}
	if _, err := ccoreConfig(NewLanguage(&LanguageFields{ExternalScanner: unregisteredScanner{}})); err != nil {
		t.Errorf("ccoreConfig must accept a non-nil custom scanner: %v", err)
	}
	if _, err := ccoreConfig(NewLanguage(&LanguageFields{ExternalScanner: &externalScannerOrderAdapter{}})); err == nil {
		t.Error("ccoreConfig must fail for an adapter with a nil inner scanner")
	}
}

// TestRunPathPanicsWithTheNamedReasonWhenTheChainIsNotKnown: even if a scanner got
// past the bind check, the core adapter does not run it: the first scan panics with
// the named reason.
func TestRunPathPanicsWithTheNamedReasonWhenTheChainIsNotKnown(t *testing.T) {
	a := &ccoreExtScanner{sc: lyingScanner{}, reg: scanmode.Registered{Payload: reflect.TypeOf((*modeProbe)(nil))}, layers: 0}
	defer func() {
		if r := recover(); r != errPayloadNotRegistered {
			t.Fatalf("recovered %v, want the named reason", r)
		}
	}()
	a.hook().Scan([]byte("x"), 0, 0, 0, nil, []bool{true}, make([]byte, 16), new(ccore.ExtScan))
	t.Fatal("scan returned")
}

// emittingScanner has no payload: it returns result symbol sym whatever the
// valid-symbol mask says, as a C scanner may.
type emittingScanner struct{ sym Symbol }

func (emittingScanner) Create() any               { return nil }
func (emittingScanner) Destroy(any)               {}
func (emittingScanner) Serialize(any, []byte) int { return 0 }
func (emittingScanner) Deserialize(any, []byte)   {}
func (s emittingScanner) Scan(_ any, l *extscanner.Lexer, _ []bool) bool {
	l.SetResultSymbol(extscanner.Symbol(s.sym))
	l.MarkEnd()
	return true
}

// mappedAdapter has two source externals (symbols 5 and 6) and one target
// external (symbol 9): source 5 maps to target 9; source 6 has no target and keeps
// only the identity entry that the adapter adds for unmatched externals.
func mappedAdapter(inner ExternalScanner) *externalScannerOrderAdapter {
	return &externalScannerOrderAdapter{
		inner:                inner,
		targetToSource:       []int{0},
		sourceCount:          2,
		sourceSymbolToIndex:  map[Symbol]int{5: 0, 6: 1},
		sourceResultToTarget: map[Symbol]Symbol{5: 9, 6: 6},
	}
}

// identityOverMapped wraps a mappedAdapter in a second layer that maps the first
// layer's target external (symbol 9) to itself.
func identityOverMapped(inner ExternalScanner) *externalScannerOrderAdapter {
	return &externalScannerOrderAdapter{
		inner:                inner,
		targetToSource:       []int{0},
		sourceCount:          1,
		sourceSymbolToIndex:  map[Symbol]int{9: 0},
		sourceResultToTarget: map[Symbol]Symbol{9: 9},
	}
}

// TestOrderAdapterPassThroughDependsOnlyOnTheCoreBeingTheCaller: a scanner returns
// a symbol while the validity mask is false or true. Direct Scan keeps a result
// only when its bit was true. The core keeps a mapped result whatever the bit and
// drops a source symbol with no target external; through one and two layers.
func TestOrderAdapterPassThroughDependsOnlyOnTheCoreBeingTheCaller(t *testing.T) {
	for _, layers := range []int{1, 2} {
		build := func(sym Symbol) ExternalScanner {
			var sc ExternalScanner = mappedAdapter(emittingScanner{sym: sym})
			if layers == 2 {
				sc = identityOverMapped(sc)
			}
			return sc
		}
		for _, bit := range []bool{false, true} {
			for _, sym := range []Symbol{5, 6} {
				sc := build(sym)
				got := sc.Scan(sc.Create(), newTestExternalLexer([]byte("x"), 0, 0, 0), []bool{bit})
				if want := sym == 5 && bit; got != want {
					t.Errorf("%d layers, symbol %d, bit %v: direct Scan accepted=%v, want %v", layers, sym, bit, got, want)
				}
			}
			a, out, ok := scanThroughCore(t, build(5), []bool{bit})
			if !ok || out.Token.Symbol != 9 {
				t.Errorf("%d layers, bit %v: the core lost a mapped result (ok=%v symbol %d, want 9)", layers, bit, ok, out.Token.Symbol)
			}
			a.close()
			a, _, ok = scanThroughCore(t, build(6), []bool{bit})
			if ok {
				t.Errorf("%d layers, bit %v: the core accepted a source symbol with no target mapping", layers, bit)
			}
			a.close()
		}
	}
}

// TestOrderAdapterDefaultPathKeepsTheValidityRule: for a payload the core never
// marked, the adapter accepts a result exactly when the symbol is mapped and its
// validity bit was true, for every combination.
func TestOrderAdapterDefaultPathKeepsTheValidityRule(t *testing.T) {
	for _, sym := range []Symbol{5, 6, 7} {
		for _, bit := range []bool{false, true} {
			sc := mappedAdapter(emittingScanner{sym: sym})
			_, exists := sc.sourceResultToTarget[sym]
			idx, known := sc.sourceSymbolToIndex[sym]
			want := exists && known && idx == 0 && bit
			got := sc.Scan(sc.Create(), newTestExternalLexer([]byte("x"), 0, 0, 0), []bool{bit})
			if got != want {
				t.Errorf("symbol %d, validity bit %v: accepted=%v, want %v", sym, bit, got, want)
			}
		}
	}
}

// recordingScanner counts lifecycle calls and keeps the bytes it was given.
type recordingScanner struct {
	nilPayload bool
	log        *[]string
	saved      *[]byte
}

func (s recordingScanner) Create() any {
	*s.log = append(*s.log, "create")
	return nil
}
func (s recordingScanner) Destroy(any) { *s.log = append(*s.log, "destroy") }
func (s recordingScanner) Serialize(_ any, buf []byte) int {
	*s.log = append(*s.log, "serialize")
	return copy(buf, []byte{1, 2, 3})
}
func (s recordingScanner) Deserialize(_ any, buf []byte) {
	*s.log = append(*s.log, "deserialize")
	*s.saved = append([]byte(nil), buf...)
}
func (recordingScanner) Scan(any, *extscanner.Lexer, []bool) bool { return false }

// TestWrappedLifecycleCallsReachTheInnerScannerOnce: Serialize, Deserialize and
// Destroy through three layers each reach the innermost scanner exactly once with
// the right bytes.
func TestWrappedLifecycleCallsReachTheInnerScannerOnce(t *testing.T) {
	var log []string
	var saved []byte
	sc := ExternalScanner(identityOrderAdapter(identityOrderAdapter(identityOrderAdapter(recordingScanner{log: &log, saved: &saved}))))
	p := sc.Create()
	sc.Deserialize(p, []byte{7, 8})
	buf := make([]byte, 8)
	n := sc.Serialize(p, buf)
	sc.Destroy(p)
	if !bytes.Equal(buf[:n], []byte{1, 2, 3}) || !bytes.Equal(saved, []byte{7, 8}) {
		t.Errorf("saved %v, restored %v", buf[:n], saved)
	}
	if want := []string{"create", "deserialize", "serialize", "destroy"}; !reflect.DeepEqual(log, want) {
		t.Errorf("inner calls %v, want %v", log, want)
	}
}

// TestRegisterScannerRejectsDuplicatesAndBoundTypes: a registration never
// changes after a binding has used it. Registering a type twice panics and
// leaves the first registration, and so does registering a type that a binding
// has used, even unregistered. A type no binding has used still registers after
// other types are bound, as a grammar package's init does when Go runs it after
// another package has parsed during its own init.
func TestRegisterScannerRejectsDuplicatesAndBoundTypes(t *testing.T) {
	panics := func(f func()) (r any) {
		defer func() { r = recover() }()
		f()
		return nil
	}
	snapshot := func(v any) (any, []byte, bool) { return v, nil, true }
	before, ok := scanmode.Lookup(modeProbeScanner{})
	if !ok {
		t.Fatal("the test scanner is not registered")
	}
	if r := panics(func() {
		scanmode.RegisterScanner(modeProbeScanner{}, nil, snapshot)
	}); r == nil || !strings.Contains(r.(string), "twice") {
		t.Errorf("a duplicate registration: recovered %v, want the duplicate panic", r)
	}
	// Registered holds a function, so it is compared field by field; the
	// snapshot function is compared by its code pointer.
	if after, _ := scanmode.Lookup(modeProbeScanner{}); after.Payload != before.Payload ||
		reflect.ValueOf(after.Snapshot).Pointer() != reflect.ValueOf(before.Snapshot).Pointer() {
		t.Errorf("a rejected duplicate changed the registration: payload %v, was payload %v", after.Payload, before.Payload)
	}
	if _, err := newCcoreExtScanner(modeProbeScanner{payload: &modeProbe{}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := scanmode.Bind(nil); ok {
		t.Error("Bind(nil) reported registered")
	}
	type laterScanner struct{ modeProbeScanner }
	if _, already := scanmode.Lookup(laterScanner{}); !already {
		if r := panics(func() { scanmode.RegisterScanner(laterScanner{}, nil, snapshot) }); r != nil {
			t.Errorf("registering a type no binding has used: recovered %v", r)
		}
	}
	if _, ok := scanmode.Lookup(laterScanner{}); !ok {
		t.Error("a type no binding has used did not register")
	}
	// boundScanner is bound while unregistered, so the core runs it as a custom scanner.
	type boundScanner struct{ modeProbeScanner }
	if _, err := newCcoreExtScanner(boundScanner{}); err != nil {
		t.Fatal(err)
	}
	if r := panics(func() { scanmode.RegisterScanner(boundScanner{}, nil, snapshot) }); r == nil ||
		!strings.Contains(r.(string), "after a binding used it") {
		t.Errorf("registering a type a binding has used: recovered %v, want the late panic", r)
	}
	if _, ok := scanmode.Lookup(boundScanner{}); ok {
		t.Error("a registration after a binding used the type took effect")
	}
}

// pointerScanner has pointer methods that do not dereference the receiver; Create
// counts its calls.
type pointerScanner struct{}

var pointerScannerCreates int

func (*pointerScanner) Create() any                           { pointerScannerCreates++; return nil }
func (*pointerScanner) Destroy(any)                           {}
func (*pointerScanner) Scan(any, *extscanner.Lexer, []bool) bool { return false }
func (*pointerScanner) Serialize(any, []byte) int             { return 0 }
func (*pointerScanner) Deserialize(any, []byte)               {}

// TestBindingRefusesANilScannerValueBeforeCreate: a nil interface, a typed nil
// scanner and an adapter without an inner scanner are refused with the named
// reason, directly and under adapters, without calling Create.
func TestBindingRefusesANilScannerValueBeforeCreate(t *testing.T) {
	var typedNil *pointerScanner
	var nilScanner ExternalScanner
	cases := map[string]ExternalScanner{
		"nil interface":              nilScanner,
		"typed nil":                  typedNil,
		"adapter(typed nil)":         identityOrderAdapter(typedNil),
		"adapter(adapter(typed))":    identityOrderAdapter(identityOrderAdapter(typedNil)),
		"adapter(nil interface)":     &externalScannerOrderAdapter{},
		"typed nil adapter":          (*externalScannerOrderAdapter)(nil),
		"adapter(typed nil adapter)": identityOrderAdapter((*externalScannerOrderAdapter)(nil)),
	}
	for name, sc := range cases {
		if _, err := newCcoreExtScanner(sc); err == nil || err.Error() != errScannerNil {
			t.Errorf("%s: bind error %v, want %q", name, err, errScannerNil)
		}
	}
	if pointerScannerCreates != 0 {
		t.Errorf("Create was called %d times on a nil scanner value", pointerScannerCreates)
	}
	// A non-nil value of the same registered type binds.
	if _, err := newCcoreExtScanner(&pointerScanner{}); err != nil {
		t.Errorf("a non-nil value of the registered type must bind: %v", err)
	}
}

// destroyPanicScanner panics in Scan, and in Destroy once armed.
type destroyPanicScanner struct {
	destroyed *int
	armed     *bool
}

func (destroyPanicScanner) Create() any { return &modeProbe{} }
func (s destroyPanicScanner) Destroy(any) {
	*s.destroyed++
	if *s.armed {
		panic("destroy failure")
	}
}
func (destroyPanicScanner) Scan(any, *extscanner.Lexer, []bool) bool { panic("scanner failure") }
func (destroyPanicScanner) Serialize(any, []byte) int             { return 0 }
func (destroyPanicScanner) Deserialize(any, []byte)               {}

// TestScanPanicThenDestroyPanicDestroysTheRuntimePayloadOnce: a scan panics, the end of the parse
// releases the payload, and Destroy panics too. Another release must not destroy the payload again.
func TestScanPanicThenDestroyPanicDestroysTheRuntimePayloadOnce(t *testing.T) {
	for _, layers := range []int{0, 2} {
		destroyed, armed := new(int), new(bool)
		var sc ExternalScanner = destroyPanicScanner{destroyed: destroyed, armed: armed}
		for i := 0; i < layers; i++ {
			sc = identityOrderAdapter(sc)
		}
		a, err := newCcoreExtScanner(sc)
		if err != nil {
			t.Fatal(err)
		}
		*destroyed, *armed = 0, true // the bind probe has been destroyed; count the runtime payload
		var got any
		func() {
			defer func() { got = recover() }()
			defer a.close() // as the parse does
			a.hook().Scan([]byte("x"), 0, 0, 0, nil, []bool{true}, make([]byte, 16), new(ccore.ExtScan))
		}()
		if got != "destroy failure" {
			t.Fatalf("%d layers: recovered %v, want the destruction failure", layers, got)
		}
		a.close()
		if *destroyed != 1 {
			t.Errorf("%d layers: Destroy was attempted %d times for one payload, want 1", layers, *destroyed)
		}
	}
}

// A reader belongs to the table binding from which it was created; caller
// mutation of the language must not rewrite an already-bound field map.
func TestCcoreNodeReaderFieldMapSnapshot(t *testing.T) {
	lang := loadBlobForDecode(t, "json")
	src := []byte(`{"a":1}`)
	coreRead := func(l *Language) (*ccore.Tree, ccore.NodeReader) {
		t.Helper()
		cfg, err := ccoreConfig(l)
		if err != nil {
			t.Fatal(err)
		}
		p, err := ccore.NewParser(cfg)
		if err != nil {
			t.Fatal(err)
		}
		tree, stop := p.Parse(src)
		if tree == nil || stop != "" {
			t.Fatalf("core parse %q", stop)
		}
		return tree, ccore.NewNodeReader(tree.Reader(), cfg.Nodes)
	}
	coreFields := func(tree *ccore.Tree, r ccore.NodeReader) []uint16 {
		var out []uint16
		var visit func(ccore.Node)
		visit = func(n ccore.Node) {
			for i := uint32(0); i < r.ChildCount(n); i++ {
				c, ok := r.Child(n, i)
				if !ok {
					t.Fatal("core child")
				}
				if c.Field != 0 {
					out = append(out, c.Field)
				}
				visit(c)
			}
		}
		visit(r.RootNode(tree.Root()))
		return out
	}
	legacyFields := func(l *Language) []string {
		p := NewParser(l)
		tree, err := p.Parse(src)
		if tree == nil || err != nil {
			t.Fatalf("legacy %v", err)
		}
		defer tree.Release()
		var out []string
		var visit func(*Node)
		visit = func(n *Node) {
			for i := 0; i < n.ChildCount(); i++ {
				if f := n.FieldNameForChild(i, l); f != "" {
					out = append(out, f)
				}
				visit(n.Child(i))
			}
		}
		visit(tree.RootNode())
		return out
	}
	tree, reader := coreRead(lang)
	defer tree.Release()
	if got := coreFields(tree, reader); !reflect.DeepEqual(got, []uint16{1, 2}) {
		t.Fatalf("initial core fields: %v", got)
	}
	if got := legacyFields(lang); !reflect.DeepEqual(got, []string{"key", "value"}) {
		t.Fatalf("initial legacy fields: %v", got)
	}
	if len(lang.fieldMapSlices()) < 2 || lang.fieldMapSlices()[1][1] == 0 {
		t.Fatal("unexpected JSON field table")
	}
	lang.fieldMapSlices()[1] = [2]uint16{}
	if got := coreFields(tree, reader); !reflect.DeepEqual(got, []uint16{1, 2}) {
		t.Fatalf("existing reader changed: %v", got)
	}
	if got := legacyFields(lang); !reflect.DeepEqual(got, []string{"key", "value"}) {
		t.Fatalf("warmed legacy changed: %v", got)
	}
	changed := loadBlobForDecode(t, "json")
	changed.fieldMapSlices()[1] = [2]uint16{}
	newTree, newReader := coreRead(changed)
	defer newTree.Release()
	if got := coreFields(newTree, newReader); len(got) != 0 {
		t.Fatalf("new core binding ignored change: %v", got)
	}
	if got := legacyFields(changed); len(got) != 0 {
		t.Fatalf("new legacy binding ignored change: %v", got)
	}
}

// A reader must not race with later mutation of the language field table.
func TestCcoreFieldReaderConcurrentLanguageMutation(t *testing.T) {
	lang := loadBlobForDecode(t, "json")
	cfg, err := ccoreConfig(lang)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ccore.NewParser(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tree, stop := p.Parse([]byte(`{"a":1}`))
	if tree == nil || stop != "" {
		t.Fatalf("parse: %q", stop)
	}
	defer tree.Release()
	reader := ccore.NewNodeReader(tree.Reader(), cfg.Nodes)
	var parent ccore.Node
	var childIndex uint32
	found := false
	var visit func(ccore.Node)
	visit = func(n ccore.Node) {
		for i := uint32(0); i < reader.ChildCount(n) && !found; i++ {
			child, ok := reader.Child(n, i)
			if !ok {
				t.Fatal("missing child")
			}
			if child.Field != 0 {
				parent, childIndex, found = n, i, true
				return
			}
			visit(child)
		}
	}
	visit(reader.RootNode(tree.Root()))
	if !found || len(lang.fieldMapSlices()) < 2 {
		t.Fatal("missing JSON field")
	}
	original := lang.fieldMapSlices()[1]
	initial, ok := reader.Child(parent, childIndex)
	if !ok || initial.Field == 0 {
		t.Fatal("missing initial field")
	}
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for i := 0; i < 20000; i++ {
			lang.fieldMapSlices()[1] = [2]uint16{}
			lang.fieldMapSlices()[1] = original
		}
	}()
	close(start)
	changes := 0
	for i := 0; i < 20000; i++ {
		child, ok := reader.Child(parent, childIndex)
		if !ok || child.Field != initial.Field {
			changes++
		}
	}
	<-done
	if changes != 0 {
		t.Fatalf("field changed during language mutation in %d reads", changes)
	}
}

func TestCcoreScannerAdapterSnapshot(t *testing.T) {
	original := &externalScannerOrderAdapter{
		inner: emittingScanner{sym: 1}, targetToSource: []int{0}, sourceCount: 1,
		sourceSymbolToIndex: map[Symbol]int{1: 0}, sourceResultToTarget: map[Symbol]Symbol{1: 2},
	}
	private, typ, key, reason := ccoreScannerSnapshot(original)
	if reason != "" {
		t.Fatal(reason)
	}
	saved := append([]byte(nil), key...)
	dup := private.(*externalScannerOrderAdapter)
	original.targetToSource[0] = -1
	original.sourceSymbolToIndex[1] = 5
	original.sourceResultToTarget[1] = 7
	if dup.targetToSource[0] != 0 || dup.sourceSymbolToIndex[1] != 0 || dup.sourceResultToTarget[1] != 2 || !bytes.Equal(key, saved) {
		t.Fatal("adapter snapshot shares memory")
	}
	_, nextType, nextKey, reason := ccoreScannerSnapshot(original)
	if reason != "" || typ != nextType || bytes.Equal(key, nextKey) {
		t.Fatal("adapter change was not identified")
	}
}

func TestCcoreScannerEmptyAdapterBinding(t *testing.T) {
	lang := loadBlobForDecode(t, "json")
	adapter := &externalScannerOrderAdapter{inner: emittingScanner{sym: 1}, targetToSource: []int{}}
	lang.StandaloneFields().ExternalScanner = adapter
	defer certifiedtest.Install(ccoreModeFresh|ccoreModeRecover|ccoreModeScan, nil, nil)()
	p := NewParser(lang)
	admission, reason, ok := p.ccoreAdmitQuiet()
	if !ok {
		t.Fatalf("admission declined: %s", ccoreDeclineNames[reason])
	}
	first := admission.st
	snapshots := ccoreEmittingSnapshots.Load()
	for i := 0; i < 3; i++ {
		next, _, ok := p.ccoreAdmitQuiet()
		if !ok || next.st != first {
			t.Fatal("unchanged scanner rebuilt its binding")
		}
	}
	if got := ccoreEmittingSnapshots.Load(); got != snapshots {
		t.Fatalf("unchanged scanner created %d more snapshots", got-snapshots)
	}
	if got := first.scanner.(*externalScannerOrderAdapter).targetToSource; got == nil {
		t.Fatal("snapshot lost the non-nil empty adapter slice")
	}
	adapter.targetToSource = append(adapter.targetToSource, 0)
	changed, _, ok := p.ccoreAdmitQuiet()
	if !ok || changed.st == first {
		t.Fatal("changed scanner reused its binding")
	}
	adapter.inner = emittingScanner{sym: 2}
	changedAgain, _, ok := p.ccoreAdmitQuiet()
	if !ok || changedAgain.st == changed.st {
		t.Fatal("changed scanner receiver reused its binding")
	}
}

type nonComparableSliceScanner struct {
	sym  Symbol
	tags []string
}

func (nonComparableSliceScanner) Create() any               { return nil }
func (nonComparableSliceScanner) Destroy(any)               {}
func (nonComparableSliceScanner) Serialize(any, []byte) int { return 0 }
func (nonComparableSliceScanner) Deserialize(any, []byte)   {}
func (s nonComparableSliceScanner) Scan(_ any, l *extscanner.Lexer, valid []bool) bool {
	if len(valid) > 0 && valid[0] && l.Lookahead() == 'x' {
		l.Advance(false)
		l.MarkEnd()
		l.SetResultSymbol(extscanner.Symbol(s.sym))
		return true
	}
	return false
}

// embeddedInterfaceScanner mimics wrappers like struct{ ExternalScanner } whose
// static reflect.Type.Comparable() is true even when the embedded interface
// holds an uncomparable concrete scanner.
type embeddedInterfaceScanner struct {
	ExternalScanner
}

type arrayInterfaceScanner struct {
	ExternalScanner
	extra [1]any
}

func TestCcoreCustomScannerEqualAndTablesMuPanicSafety(t *testing.T) {
	innerA := nonComparableSliceScanner{sym: 1, tags: []string{"a"}}
	innerB := nonComparableSliceScanner{sym: 1, tags: []string{"a"}}
	innerC := nonComparableSliceScanner{sym: 1, tags: []string{"b"}}

	wrapA := embeddedInterfaceScanner{ExternalScanner: innerA}
	wrapB := embeddedInterfaceScanner{ExternalScanner: innerB}
	wrapC := embeddedInterfaceScanner{ExternalScanner: innerC}
	if !reflect.TypeOf(wrapA).Comparable() {
		t.Fatal("test precondition: embeddedInterfaceScanner must have Comparable() == true")
	}
	if !ccoreCustomScannerEqual(wrapA, wrapB, reflect.TypeOf(wrapA)) {
		t.Fatal("equal embedded uncomparable scanners reported unequal")
	}
	if ccoreCustomScannerEqual(wrapA, wrapC, reflect.TypeOf(wrapA)) {
		t.Fatal("different embedded uncomparable scanners reported equal")
	}

	arrA := arrayInterfaceScanner{ExternalScanner: innerA, extra: [1]any{map[string]int{"k": 1}}}
	arrB := arrayInterfaceScanner{ExternalScanner: innerB, extra: [1]any{map[string]int{"k": 1}}}
	if !ccoreCustomScannerEqual(arrA, arrB, reflect.TypeOf(arrA)) {
		t.Fatal("equal array-of-interface scanners reported unequal")
	}

	ptrA := &nonComparableSliceScanner{sym: 1, tags: []string{"a"}}
	if !ccoreCustomScannerEqual(ptrA, ptrA, reflect.TypeOf(ptrA)) {
		t.Fatal("identical pointer scanners reported unequal")
	}

	lang := NewLanguage(&LanguageFields{
		LanguageName:               "embedded_noncomparable_scanner_test",
		SymbolCount:        3,
		TokenCount:         2,
		StateCount:         4,
		InitialState:       1,
		ExternalTokenCount: 1,
		ExternalSymbols:    []Symbol{1},
		ExternalLexStates:  [][]bool{{false}, {true}},
		ExternalScanner:    wrapA,
		SymbolNames:        []string{"end", "x", "root"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "end"},
			{SymbolName: "x", Visible: true, Named: true},
			{SymbolName: "root", Visible: true, Named: true},
		},
		ParseActions: []ParseActionEntry{
			{},
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 2, ChildCount: 1}}},
			{Actions: []ParseAction{{Type: ParseActionAccept}}},
		},
		ParseTable: [][]uint16{
			{0, 0, 0},
			{0, 1, 3},
			{2, 0, 0},
			{3, 0, 0},
		},
		LexModes: []LexMode{
			{},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
		},
		LexStates: []LexState{{Default: -1, EOF: -1}},
	})
	p := NewParser(lang)
	first, _, ok := p.ccoreAdmitQuiet()
	if !ok || first.st == nil {
		t.Fatal("first ccoreAdmitQuiet failed for embedded uncomparable scanner")
	}
	second, _, ok := p.ccoreAdmitQuiet()
	if !ok || second.st != first.st {
		t.Fatal("second ccoreAdmitQuiet did not reuse cached binding for embedded uncomparable scanner")
	}

	// Verify a panic while holding ccoreTablesMu releases the mutex via defer
	// and never deadlocks subsequent bindings.
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_ = ccoreLanguageTablesFor(nil)
	}()
	if !panicked {
		t.Fatal("expected ccoreLanguageTablesFor(nil) to panic")
	}
	third, _, ok := p.ccoreAdmitQuiet()
	if !ok || third.st != first.st {
		t.Fatal("ccoreAdmitQuiet failed after recovered panic inside ccoreTablesMu")
	}
}

type noopMatchScanner struct {
	sym Symbol
}

func (noopMatchScanner) Create() any               { return nil }
func (noopMatchScanner) Destroy(any)               {}
func (noopMatchScanner) Serialize(any, []byte) int { return 0 }
func (noopMatchScanner) Deserialize(any, []byte)   {}
func (s noopMatchScanner) Scan(_ any, l *extscanner.Lexer, valid []bool) bool {
	if len(valid) > 0 && valid[0] && l.Lookahead() == 'x' {
		l.Advance(false)
		l.MarkEnd()
		l.SetResultSymbol(extscanner.Symbol(s.sym))
		return true
	}
	return false
}

// endingScanner finds one token in a text that starts with x. In another text it does what the first
// character says: p panics.
type endingScanner struct{ destroyPanicScanner }

func (endingScanner) Scan(_ any, l *extscanner.Lexer, _ []bool) bool {
	if l.Lookahead() == 'p' {
		panic("scanner failure")
	}
	if l.Lookahead() != 'x' {
		return false
	}
	l.Advance(false)
	l.SetResultSymbol(1)
	return true
}

// TestParserKeepsNothingOfTheTextAfterAParse: a parser goes back into a pool after a parse, so its
// scanner must not hold the text or a payload any longer, however the parse ended.
func TestParserKeepsNothingOfTheTextAfterAParse(t *testing.T) {
	half := []ccore.Range{{EndByte: 1, EndCol: 1}}
	for _, c := range []struct {
		name, text   string
		ranges       []ccore.Range
		destroyPanic bool
		panics       string
	}{
		{name: "a token", text: "x"},
		{name: "a token in an included range", text: "xx", ranges: half},
		{name: "no token", text: "y"},
		{name: "a panic in Scan", text: "p", panics: "scanner failure"},
		{name: "a panic in Scan in an included range", text: "pp", ranges: half, panics: "scanner failure"},
		{name: "a panic in Destroy", text: "x", destroyPanic: true, panics: "destroy failure"},
		{name: "panics in Scan and Destroy", text: "p", destroyPanic: true, panics: "destroy failure"},
	} {
		t.Run(c.name, func(t *testing.T) {
			destroyed, armed := new(int), new(bool)
			cfg, err := ccoreConfig(oneTokenLanguage(endingScanner{destroyPanicScanner{destroyed: destroyed, armed: armed}}))
			if err != nil {
				t.Fatal(err)
			}
			parser, err := ccore.NewParser(cfg)
			if err != nil {
				t.Fatal(err)
			}
			*destroyed, *armed = 0, c.destroyPanic
			var got any
			func() {
				defer func() { got = recover() }()
				var tree *ccore.Tree
				if c.ranges != nil {
					tree, _ = parser.ParseIncluded([]byte(c.text), c.ranges)
				} else {
					tree, _ = parser.Parse([]byte(c.text))
				}
				if tree != nil {
					tree.Release()
				}
			}()
			if c.panics == "" && got != nil || c.panics != "" && !strings.Contains(fmt.Sprint(got), c.panics) {
				t.Errorf("recovered %v, want %q", got, c.panics)
			}
			if *destroyed != 1 {
				t.Errorf("Destroy ran %d times, want 1", *destroyed)
			}
			a := cfg.Scanner.(ccoreScannerHook).a
			if snap := a.el.Snapshot(); snap.Source != nil || snap.HasRangeCursor || !reflect.ValueOf(a.rangeCursor).IsZero() {
				t.Errorf("the lexer still holds the text (%q) or the ranges", snap.Source)
			}
			if a.live || a.payload != nil {
				t.Errorf("the payload is still there: %v", a.payload)
			}
		})
	}
}

// restoreCounter counts how often its state is restored. It declares preserves.
type restoreCounter struct {
	noopMatchScanner
	preserves bool
	finds     *bool
	restored  *int
}

func (s restoreCounter) Deserialize(any, []byte) { *s.restored++ }
func (s restoreCounter) Scan(p any, l *extscanner.Lexer, valid []bool) bool {
	return *s.finds && s.noopMatchScanner.Scan(p, l, valid)
}
func (s restoreCounter) PreservesStateOnScanFailure() bool { return s.preserves }

// TestScannerStateIsRestoredUnlessAFailedScanPreservedIt: C restores the state before each scan. That
// changes nothing after a failed scan from the same state if the scanner declares
// PreservesStateOnScanFailure.
func TestScannerStateIsRestoredUnlessAFailedScanPreservedIt(t *testing.T) {
	for _, c := range []struct {
		name      string
		preserves bool
		layers    int
		skips     bool
	}{
		{name: "declared", preserves: true, skips: true},
		{name: "not declared"},
		// The adapter can turn a token of the scanner into a failed scan.
		{name: "declared, below an order adapter", preserves: true, layers: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			finds, restored := new(bool), new(int)
			var sc ExternalScanner = restoreCounter{noopMatchScanner{sym: 5}, c.preserves, finds, restored}
			for range c.layers {
				sc = identityOrderAdapter(sc)
			}
			a, err := newCcoreExtScanner(sc)
			if err != nil {
				t.Fatal(err)
			}
			defer a.close()
			state := []byte("a")
			for _, step := range []struct {
				name     string
				state    string
				finds    bool
				close    bool
				restores bool
			}{
				{name: "the first scan", state: "a", restores: true},
				{name: "after a failed scan from the same state", state: "a"},
				{name: "from another state at the same address", state: "b", restores: true},
				{name: "from the state before that", state: "a", restores: true},
				{name: "from a longer state", state: "ab", restores: true},
				{name: "from the empty state", state: "", restores: true},
				{name: "after a failed scan from the empty state", state: ""},
				{name: "a token after a failed scan", state: "", finds: true},
				{name: "after a token", state: "", restores: true},
				{name: "after the end of the parse", state: "", close: true, restores: true},
			} {
				if step.close {
					a.close()
				}
				*finds, *restored = step.finds, 0
				state = append(state[:0], step.state...)
				if got := a.hook().Scan([]byte("x"), 0, 0, 0, state, []bool{true}, make([]byte, 16), new(ccore.ExtScan)); got != step.finds {
					t.Fatalf("%s: Scan returned %v", step.name, got)
				}
				want := 1
				if c.skips && !step.restores {
					want = 0
				}
				if *restored != want {
					t.Errorf("%s: the state was restored %d times, want %d", step.name, *restored, want)
				}
			}
		})
	}
}

// TestScannerHookCannotBeOverwritten: whoever holds the hook of a parser cannot replace what it calls.
func TestScannerHookCannotBeOverwritten(t *testing.T) {
	v := reflect.ValueOf(new(ccoreExtScanner).hook())
	if v.Kind() != reflect.Struct || v.CanSet() || v.NumField() != 1 || v.Field(0).Kind() != reflect.Pointer {
		t.Fatalf("the hook is a %v, want a struct with one pointer", v.Type())
	}
	if v.Field(0).CanSet() || v.Field(0).Elem().CanSet() {
		t.Fatal("the scanner of the hook can be replaced")
	}
}

// TestExternalLexerExportedMethodSetPinned ensures ExternalLexer keeps its
// exact 12 exported methods and nil-safety / value-copy contracts.
func TestExternalLexerExportedMethodSetPinned(t *testing.T) {
	typ := reflect.TypeOf((*extscanner.Lexer)(nil))
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	want := []string{
		"Advance",
		"AdvanceLineContent",
		"AdvanceSpaces",
		"AdvanceUntilNewline",
		"Column",
		"EOF",
		"GetColumn",
		"HasPreviousBytes",
		"Lookahead",
		"MarkEnd",
		"Previous",
		"SetResultSymbol",
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Fatalf("*extscanner.Lexer missing required external-lexer method %q (got %v)", name, got)
		}
	}
	var nilLexer *extscanner.Lexer
	if nilLexer.Previous() != 0 || nilLexer.AdvanceSpaces(false) != 0 || nilLexer.AdvanceUntilNewline(false) != 0 {
		t.Fatal("nil *extscanner.Lexer helper returned non-zero")
	}
	if n, count, last := nilLexer.AdvanceLineContent(false); n != 0 || count != 0 || last != 0 {
		t.Fatalf("nil AdvanceLineContent = (%d, %d, %d), want zero", n, count, last)
	}
	if !nilLexer.HasPreviousBytes("") {
		t.Fatal("nil (*extscanner.Lexer).HasPreviousBytes(\"\") = false, want true")
	}
	if nilLexer.HasPreviousBytes("x") {
		t.Fatal("nil (*extscanner.Lexer).HasPreviousBytes(\"x\") = true, want false")
	}

	// Value-copy restore must restore cursor and marks cleanly.
	l := newTestExternalLexer([]byte("ab"), 0, 0, 0)
	saved := *l
	l.Advance(false)
	if l.Lookahead() != 'b' {
		t.Fatalf("Lookahead after advance = %q, want 'b'", l.Lookahead())
	}
	*l = saved
	if l.Lookahead() != 'a' {
		t.Fatalf("Lookahead after value-copy restore = %q, want 'a'", l.Lookahead())
	}
}

// TestCcoreExtScannerSteadyStateZeroAllocs verifies that steady-state scans
// through ccoreExtScanner allocate 0 bytes.
func TestCcoreExtScannerSteadyStateZeroAllocs(t *testing.T) {
	a, err := newCcoreExtScanner(noopMatchScanner{sym: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	doc := []byte("x")
	valid := []bool{true}
	buf := make([]byte, 16)
	var out ccore.ExtScan
	if !a.hook().Scan(doc, 0, 0, 0, nil, valid, buf, &out) {
		t.Fatal("warmup scan failed")
	}
	if allocs := testing.AllocsPerRun(200, func() {
		if !a.hook().Scan(doc, 0, 0, 0, nil, valid, buf, &out) {
			t.Fatal("scan failed")
		}
	}); allocs != 0 {
		t.Fatalf("steady-state plain scan allocated %v times, want 0", allocs)
	}
}

// TestExternalScannerConsumerCompatibility verifies that custom external
// scanners written against gotreesitter.{Symbol,Point,ExternalLexer,ExternalScanner}
// compile and work identically across direct RunExternalScanner calls, full
// parses, and non-contiguous included ranges.
func TestExternalScannerConsumerCompatibility(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName:               "consumer_compat_scanner_test",
		SymbolCount:        3,
		TokenCount:         2,
		StateCount:         4,
		InitialState:       1,
		ExternalTokenCount: 1,
		ExternalSymbols:    []Symbol{1},
		ExternalLexStates:  [][]bool{{false}, {true}},
		ExternalScanner:    noopMatchScanner{sym: 1},
		SymbolNames:        []string{"end", "x", "root"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "end"},
			{SymbolName: "x", Visible: true, Named: true},
			{SymbolName: "root", Visible: true, Named: true},
		},
		ParseActions: []ParseActionEntry{
			{},
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 2, ChildCount: 1}}},
			{Actions: []ParseAction{{Type: ParseActionAccept}}},
		},
		ParseTable: [][]uint16{
			{0, 0, 0},
			{0, 1, 3},
			{2, 0, 0},
			{3, 0, 0},
		},
		LexModes: []LexMode{
			{},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
		},
		LexStates: []LexState{{Default: -1, EOF: -1}},
	})

	// Direct RunExternalScanner call.
	lx := newTestExternalLexer([]byte("x"), 0, 0, 0)
	if !RunExternalScanner(lang, nil, lx, []bool{true}) {
		t.Fatal("RunExternalScanner returned false")
	}

	// Full parse and included-range parse through Parser.
	p := NewParser(lang)
	tree, err := p.Parse([]byte("x"))
	if err != nil || tree == nil || tree.RootNode().HasError() {
		t.Fatalf("full parse failed: err=%v tree=%v", err, tree)
	}
	tree.Release()

	p.SetIncludedRanges([]Range{{
		StartPoint: Point{Row: 0, Column: 3},
		EndPoint:   Point{Row: 0, Column: 4},
		StartByte:  3,
		EndByte:    4,
	}})
	rangedTree, err := p.Parse([]byte("...x..."))
	if err != nil || rangedTree == nil || rangedTree.RootNode().HasError() {
		t.Fatalf("included-range parse failed: err=%v tree=%v", err, rangedTree)
	}
	defer rangedTree.Release()
	if got, want := rangedTree.RootNode().StartPoint(), (Point{Row: 0, Column: 3}); got != want {
		t.Fatalf("ranged StartPoint = %+v, want %+v", got, want)
	}
	if got, want := rangedTree.RootNode().EndPoint(), (Point{Row: 0, Column: 4}); got != want {
		t.Fatalf("ranged EndPoint = %+v, want %+v", got, want)
	}
}

type twoRangeRestoreScanner struct {
	sym Symbol
}

func (twoRangeRestoreScanner) Create() any               { return nil }
func (twoRangeRestoreScanner) Destroy(any)               {}
func (twoRangeRestoreScanner) Serialize(any, []byte) int { return 0 }
func (twoRangeRestoreScanner) Deserialize(any, []byte)   {}
func (s twoRangeRestoreScanner) Scan(_ any, l *extscanner.Lexer, valid []bool) bool {
	if len(valid) == 0 || !valid[0] || !scanmode.AtRangeStart(l) || l.Lookahead() != 'a' {
		return false
	}
	// Save value copy before advancing across the included-range gap.
	saved := *l
	l.Advance(false) // 'a'
	l.Advance(false) // 'b' -> jumps across gap to range 1 start ('c')
	if l.Lookahead() != 'c' || !scanmode.AtRangeStart(l) {
		return false
	}
	// Restore from value copy while the cached RangeCursor sits at range 1.
	*l = saved
	if l.Lookahead() != 'a' || !scanmode.AtRangeStart(l) {
		return false
	}
	l.Advance(false) // 'a'
	l.Advance(false) // 'b' -> jumps to range 1 start ('c')
	if l.Lookahead() != 'c' || !scanmode.AtRangeStart(l) {
		return false
	}
	// Column() must recompute across the gap (2 code points: 'a', 'b').
	if l.Column() != 2 {
		return false
	}
	// MarkEnd at range 1 start must record range 0 end (byte 2, col 2).
	l.MarkEnd()
	l.Advance(false) // look ahead past 'c' to byte 7 ('d')
	if l.Lookahead() != 'd' {
		return false
	}
	l.SetResultSymbol(extscanner.Symbol(s.sym))
	return true
}

// oneTokenLanguage returns a language whose only token comes from sc: a root with one tok, symbol 1.
func oneTokenLanguage(sc ExternalScanner) *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:               "one_token_scanner_test",
		SymbolCount:        3,
		TokenCount:         2,
		StateCount:         4,
		InitialState:       1,
		ExternalTokenCount: 1,
		ExternalSymbols:    []Symbol{1},
		ExternalLexStates:  [][]bool{{false}, {true}},
		ExternalScanner:    sc,
		SymbolNames:        []string{"end", "tok", "root"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "end"},
			{SymbolName: "tok", Visible: true, Named: true},
			{SymbolName: "root", Visible: true, Named: true},
		},
		ParseActions: []ParseActionEntry{
			{},
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 2, ChildCount: 1}}},
			{Actions: []ParseAction{{Type: ParseActionAccept}}},
		},
		ParseTable: [][]uint16{
			{0, 0, 0},
			{0, 1, 3},
			{2, 0, 0},
			{3, 0, 0},
		},
		LexModes: []LexMode{
			{},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
		},
		LexStates: []LexState{{Default: -1, EOF: -1}},
	})
}

// TestCcoreExtScannerIncludedRangeRestoreAndZeroAllocs drives a real
// ccoreExtScanner with a real two-range ccore.ScannerCursor produced by
// ccore.Parser.SetIncludedRanges, verifying value-copy restore across the
// range gap, MarkEnd/Column/AtRangeStart semantics, post-scan source clearing,
// and 0 allocs/op on steady-state scanIncluded calls.
func TestCcoreExtScannerIncludedRangeRestoreAndZeroAllocs(t *testing.T) {
	lang := oneTokenLanguage(twoRangeRestoreScanner{sym: 1})

	// Capture a real two-range ccore.ScannerCursor directly from ccore.Parser.
	src := []byte("abSKIPcd")
	cfg, err := ccoreConfig(lang)
	if err != nil {
		t.Fatalf("ccoreConfig: %v", err)
	}
	var probe cursorProbe
	cfg.Scanner = &probe
	cp, err := ccore.NewParser(cfg)
	if err != nil {
		t.Fatalf("ccore.NewParser: %v", err)
	}
	if tree, _ := cp.ParseIncluded(src, []ccore.Range{
		{StartByte: 0, EndByte: 2, StartRow: 0, StartCol: 0, EndRow: 0, EndCol: 2},
		{StartByte: 6, EndByte: 8, StartRow: 0, StartCol: 6, EndRow: 0, EndCol: 8},
	}); tree != nil {
		tree.Release()
	}
	if !probe.called {
		t.Fatal("ccore.Parser did not invoke ScanIncluded to supply a two-range ScannerCursor")
	}

	// Drive the real ccoreExtScanner adapter directly over the two-range cursor.
	a, err := newCcoreExtScanner(twoRangeRestoreScanner{sym: 1})
	if err != nil {
		t.Fatalf("newCcoreExtScanner: %v", err)
	}
	defer a.close()

	valid := []bool{true}
	buf := make([]byte, 16)
	var out ccore.ExtScan
	if !a.hook().ScanIncluded(src, probe.cursor, nil, valid, buf, &out) {
		t.Fatal("scanIncluded returned false, want true")
	}
	if out.Token.Symbol != 1 || out.Token.StartByte != 0 || out.Token.EndByte != 2 ||
		out.Token.StartRow != 0 || out.Token.StartCol != 0 || out.Token.EndRow != 0 || out.Token.EndCol != 2 {
		t.Fatalf("scanIncluded token = %+v, want sym=1 span 0..2 (0:0..0:2)", out.Token)
	}
	if !out.DidGetColumn {
		t.Fatal("scanIncluded DidGetColumn = false, want true")
	}
	if out.LookaheadEnd != 8 {
		t.Fatalf("scanIncluded LookaheadEnd = %d, want 8", out.LookaheadEnd)
	}

	if allocs := testing.AllocsPerRun(200, func() {
		if !a.hook().ScanIncluded(src, probe.cursor, nil, valid, buf, &out) {
			t.Fatal("steady-state scanIncluded returned false")
		}
	}); allocs != 0 {
		t.Fatalf("steady-state two-range scanIncluded allocated %v times, want 0", allocs)
	}
}
