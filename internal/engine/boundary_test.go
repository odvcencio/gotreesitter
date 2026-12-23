package engine_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"unsafe"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/coresource"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

func repoPath(parts ...string) string {
	if _, err := os.Stat("go.mod"); err == nil {
		return filepath.Join(parts...)
	}
	return filepath.Join(append([]string{"..", ".."}, parts...)...)
}

func engTree(t *gts.Tree) *engine.Tree {
	return (*engine.Tree)(unsafe.Pointer(t))
}

func pubTree(t *engine.Tree) *gts.Tree {
	return (*gts.Tree)(unsafe.Pointer(t))
}

func engParser(p *gts.Parser) *engine.Parser {
	return (*engine.Parser)(unsafe.Pointer(p))
}

func engHighlighter(h *gts.Highlighter) *engine.Highlighter {
	return (*engine.Highlighter)(unsafe.Pointer(h))
}

func engLang(l *gts.Language) *engine.Language {
	return engine.UnwrapHostLanguage(l)
}

func SetParseMemoryBudgetFloorMBForTest(mb int) func() {
	return engine.SetParseMemoryBudgetFloorMBForTest(mb)
}

func CcoreTestCertify(modes uint8, checked ...string) func() {
	return engine.CcoreTestCertify(modes, checked...)
}

func CcoreTestCertifyProviders(modes uint8, providers []string, checked ...string) func() {
	return engine.CcoreTestCertifyProviders(modes, providers, checked...)
}

func CcoreTestProviderScans() int64 {
	return engine.CcoreTestProviderScans()
}

func CcoreTestCounters() (map[string]int64, int64) {
	return engine.CcoreTestCounters()
}

func CcoreTestReset() {
	engine.CcoreTestReset()
}

func CcoreTestDrainPool(l *gts.Language) {
	engine.CcoreTestDrainPool(engLang(l))
}

func CcoreTestEmptyPool(l *gts.Language) {
	engine.CcoreTestEmptyPool(engLang(l))
}

func CcoreTestPooledRecords(l *gts.Language) int {
	return engine.CcoreTestPooledRecords(engLang(l))
}

func CcoreTestFromCore(t *gts.Tree) bool {
	return engine.CcoreTestFromCore(engTree(t))
}

func CcoreTestFullParse(p *gts.Parser, source []byte) (*gts.Tree, bool) {
	et, ok := engine.CcoreTestFullParse(engParser(p), source)
	return pubTree(et), ok
}

func CcoreTestLimits(p *gts.Parser, sourceLen int) (budget, ceiling int64, hooked bool, atBudget gts.ParseStopReason) {
	b, c, h, r := engine.CcoreTestLimits(engParser(p), sourceLen)
	return b, c, h, gts.ParseStopReason(r)
}

func CcoreTestAccountProbe(f func(base, alloc, arenaCharged, arenaHeld int64)) func() {
	return engine.CcoreTestAccountProbe(f)
}

func CcoreTestParserLease(f func(id uintptr, before bool)) func() {
	return engine.CcoreTestParserLease(f)
}

func CcoreTestStopAfter(steps int, panicking bool) func() {
	return engine.CcoreTestStopAfter(steps, panicking)
}

func CcoreTestCoreTree(t *gts.Tree) *ccore.Tree {
	return engine.CcoreTestCoreTree(engTree(t))
}

func CcoreTestFieldLookupVsReaders(t *gts.Tree, lang *gts.Language) (nodes, lookups int, diffs []string) {
	return engine.CcoreTestFieldLookupVsReaders(engTree(t), engLang(lang))
}

func TreeExtraHandles(t *gts.Tree) int {
	return engine.TreeExtraHandles(engTree(t))
}

func CcoreTestWrapScanner(sc gts.ExternalScanner, wrap func(inner gts.ExternalScanner) gts.ExternalScanner) gts.ExternalScanner {
	engSc := engine.WrapHostScanner(sc)
	wrapped := engine.CcoreTestWrapScanner(engSc, func(inner engine.ExternalScanner) engine.ExternalScanner {
		var pubInner gts.ExternalScanner
		if raw := engine.UnwrapHostScanner(inner); raw != nil {
			pubInner = raw.(gts.ExternalScanner)
		}
		return engine.WrapHostScanner(wrap(pubInner))
	})
	if raw := engine.UnwrapHostScanner(wrapped); raw != nil {
		return raw.(gts.ExternalScanner)
	}
	return nil
}

func CcoreTestInnermostScanner(sc gts.ExternalScanner) gts.ExternalScanner {
	inner := engine.CcoreTestInnermostScanner(engine.WrapHostScanner(sc))
	if raw := engine.UnwrapHostScanner(inner); raw != nil {
		return raw.(gts.ExternalScanner)
	}
	return nil
}

func CcoreTestPollProbe(f func(total int64, sample bool, converting bool)) func() {
	return engine.CcoreTestPollProbe(f)
}

func CcoreTestPanicInConversion(n int) func() {
	return engine.CcoreTestPanicInConversion(n)
}

func CcoreTestEverTest() bool {
	return engine.CcoreTestEverTest()
}

func CcoreTestSetBlob(l *gts.Language, sha [32]byte) {
	engine.CcoreTestSetBlob(engLang(l), sha)
}

func CcoreTestIncr() (map[string]int64, int64) {
	return engine.CcoreTestIncr()
}

func CcoreTestLink(t *gts.Tree) (has bool, edits int, broken bool) {
	return engine.CcoreTestLink(engTree(t))
}

func CcoreTestReuse(t *gts.Tree) (nodes int, bytes uint64, incremental bool) {
	return engine.CcoreTestReuse(engTree(t))
}

func CcoreTestBreakLink(t *gts.Tree) {
	engine.CcoreTestBreakLink(engTree(t))
}

func CcoreTestStripCore(t *gts.Tree) {
	engine.CcoreTestStripCore(engTree(t))
}

func CcoreTestOwnerOverlayActive(t *gts.Tree) bool {
	return engine.CcoreTestOwnerOverlayActive(engTree(t))
}

func CcoreTestEditsDescribe(oldSrc, newSrc []byte, edits []gts.InputEdit) bool {
	var engEdits []engine.InputEdit
	if edits != nil {
		engEdits = unsafe.Slice((*engine.InputEdit)(unsafe.Pointer(unsafe.SliceData(edits))), len(edits))
	}
	return engine.CcoreTestEditsDescribe(oldSrc, newSrc, engEdits)
}

func CcoreTestStoreBytes(t *gts.Tree) int {
	return engine.CcoreTestStoreBytes(engTree(t))
}

func CcoreTestStoreLiveSlots(t *gts.Tree) int {
	return engine.CcoreTestStoreLiveSlots(engTree(t))
}

func CcoreTestCoreWalk(ct *ccore.Tree) int {
	return engine.CcoreTestCoreWalk(ct)
}

func CcoreTestSeamEdit(t *gts.Tree, e gts.InputEdit) bool {
	return engine.CcoreTestSeamEdit(engTree(t), *(*engine.InputEdit)(unsafe.Pointer(&e)))
}

func CcoreTestSeamRoot(t *gts.Tree) (root uint32, ok bool) {
	return engine.CcoreTestSeamRoot(engTree(t))
}

func CcoreTestSeamLink(t *gts.Tree) *ccore.Tree {
	return engine.CcoreTestSeamLink(engTree(t))
}

func CcoreTestEditBudget(t *gts.Tree, budget int64) (pageBytes int) {
	return engine.CcoreTestEditBudget(engTree(t), budget)
}

func CcoreTestViewsOn(on bool, shortcutOff ...bool) func() {
	return engine.CcoreTestViewsOn(on, shortcutOff...)
}

func CcoreTestViewCounters() (int64, int64, map[string]int64) {
	return engine.CcoreTestViewCounters()
}

func CountMemoryEnvReadsForTest() (reads func() (budget, ceiling int64), restore func()) {
	return engine.CountMemoryEnvReadsForTest()
}

func CcoreTestCountNodes(on bool) (restore func()) { return engine.CcoreTestCountNodes(on) }
func CcoreTestNodeCounts() (made, refreshed int64) { return engine.CcoreTestNodeCounts() }

func CcoreTestViewsEnabled() bool {
	return engine.CcoreTestViewsEnabled()
}

func CcoreTestSupportedViewSelection(selection string) (bool, error) {
	return engine.CcoreTestSupportedViewSelection(selection)
}

func CcoreTestShortcutOffForTest() bool {
	return engine.CcoreTestShortcutOffForTest()
}

func CcoreTestQuickReparses() int64 { return engine.CcoreTestQuickReparses() }

func CcoreTestNodeCoreHandle(n *gts.Node) (uint64, bool, bool) {
	return engine.CcoreTestNodeCoreHandle((*engine.Node)(unsafe.Pointer(n)))
}

func NodeOutOfDate(n *gts.Node) bool {
	return engine.NodeOutOfDate((*engine.Node)(unsafe.Pointer(n)))
}

func ParseWithExpiredDeadlineForTests(p *gts.Parser, source []byte) (*gts.Tree, error) {
	et, err := engine.ParseWithExpiredDeadlineForTests(engParser(p), source)
	return pubTree(et), err
}

func CcoreTestViewHeaders(t *gts.Tree) (int64, bool) {
	return engine.CcoreTestViewHeaders(engTree(t))
}

func HighlighterTestTree(h *gts.Highlighter, tree *gts.Tree) []gts.HighlightRange {
	r := engine.HighlighterTestTree(engHighlighter(h), engTree(tree))
	if r == nil {
		return nil
	}
	return unsafe.Slice((*gts.HighlightRange)(unsafe.Pointer(unsafe.SliceData(r))), len(r))
}

func CcoreTestSparseOff() func() {
	return engine.CcoreTestSparseOff()
}

func CcoreTestViewTable(t *gts.Tree) (nodes int) {
	return engine.CcoreTestViewTable(engTree(t))
}

func CcoreTestNodeValues(t *gts.Tree) (compared int, diff string) {
	return engine.CcoreTestNodeValues(engTree(t))
}

func CcoreTestNodePlaces(t *gts.Tree) (places int) {
	return engine.CcoreTestNodePlaces(engTree(t))
}

func CcoreTestNodeBlocks(t *gts.Tree) (first []*gts.Node) {
	for _, n := range engine.CcoreTestNodeBlocks(engTree(t)) {
		first = append(first, (*gts.Node)(unsafe.Pointer(n)))
	}
	return first
}

func CcoreTestEager(t *gts.Tree) *gts.Tree {
	return pubTree(engine.CcoreTestEager(engTree(t)))
}

func CcoreTestMaxDepth() int {
	return engine.CcoreTestMaxDepth()
}

func NewCoreScanTokenSource(fallback gts.TokenSource, lang *gts.Language, src []byte) gts.TokenSource {
	if fallback == nil {
		return nil
	}
	if coresource.Mint == nil {
		return fallback
	}
	if ts, ok := coresource.Mint(fallback, lang, src).(gts.TokenSource); ok {
		return ts
	}
	return fallback
}

func TaggerCoreCapsDirtyCountForTest(tg *gts.Tagger) int {
	return engine.TaggerCoreCapsDirtyCountForTest((*engine.Tagger)(unsafe.Pointer(tg)))
}

// TestPublicMaxDecompressedBlobSizeAuthoritativeOverEngineVar proves that when
// the root host package is linked, gotreesitter.MaxDecompressedBlobSize takes
// precedence over engine.MaxDecompressedBlobSize in both directions (raising
// and lowering).
func TestPublicMaxDecompressedBlobSizeAuthoritativeOverEngineVar(t *testing.T) {
	lang := &gts.Language{
		Name:            "blob_precedence_test",
		SymbolCount:     2,
		TokenCount:      1,
		StateCount:      2,
		LargeStateCount: 2,
		InitialState:    1,
		SymbolNames:     []string{"EOF", "root"},
		SymbolMetadata: []gts.SymbolMetadata{
			{Name: "EOF"},
			{Name: "root", Visible: true, Named: true},
		},
		ParseTable:   [][]uint16{{0, 0}, {1, 0}},
		ParseActions: []gts.ParseActionEntry{{}, {Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}}},
		LexModes:     []gts.LexMode{{}, {}},
		LexStates:    []gts.LexState{{Default: -1, EOF: -1}},
	}
	blob, err := gts.EncodeLanguageBlob(lang)
	if err != nil {
		t.Fatalf("EncodeLanguageBlob: %v", err)
	}

	origPub := gts.MaxDecompressedBlobSize
	origEng := engine.MaxDecompressedBlobSize
	t.Cleanup(func() {
		gts.MaxDecompressedBlobSize = origPub
		engine.MaxDecompressedBlobSize = origEng
	})

	// Lowering public limit must take effect even when engine.MaxDecompressedBlobSize
	// is set to a large non-default value.
	engine.MaxDecompressedBlobSize = 128 << 20
	gts.MaxDecompressedBlobSize = 16
	if _, err := gts.LoadLanguage(blob); !errors.Is(err, gts.ErrDecompressedBlobTooLarge) {
		t.Fatalf("LoadLanguage with lowered public limit and large engine var: err=%v, want ErrDecompressedBlobTooLarge", err)
	}

	// Raising public limit must take effect even when engine.MaxDecompressedBlobSize
	// is set to a tiny non-default value.
	engine.MaxDecompressedBlobSize = 16
	gts.MaxDecompressedBlobSize = 128 << 20
	decoded, err := gts.LoadLanguage(blob)
	if err != nil {
		t.Fatalf("LoadLanguage with raised public limit and tiny engine var: %v", err)
	}
	if decoded.Name != lang.Name {
		t.Fatalf("decoded.Name = %q, want %q", decoded.Name, lang.Name)
	}
}

type hostBridgePlainScanner struct {
	sym gts.Symbol
}

func (hostBridgePlainScanner) Create() any               { return nil }
func (hostBridgePlainScanner) Destroy(any)               {}
func (hostBridgePlainScanner) Serialize(any, []byte) int { return 0 }
func (hostBridgePlainScanner) Deserialize(any, []byte)   {}
func (s hostBridgePlainScanner) Scan(_ any, l *gts.ExternalLexer, valid []bool) bool {
	if len(valid) == 0 || !valid[0] || l.EOF() || l.Lookahead() != 'x' {
		return false
	}
	l.Advance(false)
	l.MarkEnd()
	l.SetResultSymbol(s.sym)
	return true
}

type hostBridgeTwoRangeScanner struct {
	sym gts.Symbol
}

func (hostBridgeTwoRangeScanner) Create() any               { return nil }
func (hostBridgeTwoRangeScanner) Destroy(any)               {}
func (hostBridgeTwoRangeScanner) Serialize(any, []byte) int { return 0 }
func (hostBridgeTwoRangeScanner) Deserialize(any, []byte)   {}
func (s hostBridgeTwoRangeScanner) Scan(_ any, l *gts.ExternalLexer, valid []bool) bool {
	if len(valid) == 0 || !valid[0] || l.Lookahead() != 'a' {
		return false
	}
	saved := *l
	l.Advance(false) // 'a'
	l.Advance(false) // 'b' -> jumps across range gap to 'c'
	if l.Lookahead() != 'c' {
		return false
	}
	*l = saved
	if l.Lookahead() != 'a' {
		return false
	}
	l.Advance(false)
	l.Advance(false)
	if l.Lookahead() != 'c' || l.Column() != 2 {
		return false
	}
	l.MarkEnd()
	l.Advance(false) // look ahead to 'd'
	if l.Lookahead() != 'd' {
		return false
	}
	l.SetResultSymbol(s.sym)
	return true
}

// TestHostExternalScannerBridgeZeroAllocsAndIdentity exercises a public
// gotreesitter.ExternalScanner across the real hostExternalScanner bridge into
// ccoreExtScanner (both plain scan and two-range scanIncluded), proving 0
// steady-state allocations and exact unwrapAnyScanner / scanmode identity.
func TestHostExternalScannerBridgeZeroAllocsAndIdentity(t *testing.T) {
	pubPlain := hostBridgePlainScanner{sym: 1}
	engPlain := engine.WrapHostScanner(pubPlain)
	if reflect.TypeOf(engPlain) == reflect.TypeOf(pubPlain) {
		t.Fatalf("WrapHostScanner(pubPlain) type = %T, want a wrapper", engPlain)
	}
	if got := engine.CcoreTestUnwrapAnyScanner(engPlain); got != pubPlain {
		t.Fatalf("unwrapAnyScanner(hostExternalScanner) = %#v, want %#v", got, pubPlain)
	}

	out, allocs := engine.CcoreTestScanExternalScannerAllocs(t, engPlain, []byte("x"), []bool{true})
	if out.Token.Symbol != 1 || out.Token.StartByte != 0 || out.Token.EndByte != 1 {
		t.Fatalf("plain hostExternalScanner scan token = %+v, want sym=1 0..1", out.Token)
	}
	if !raceEnabled && allocs != 0 {
		t.Fatalf("steady-state ccoreExtScanner.scan across hostExternalScanner allocated %v times, want 0", allocs)
	}

	// Two-range scanIncluded across hostExternalScanner.
	rangedLang := &gts.Language{
		Name:               "host_bridge_two_range_test",
		SymbolCount:        3,
		TokenCount:         2,
		StateCount:         4,
		InitialState:       1,
		ExternalTokenCount: 1,
		ExternalSymbols:    []gts.Symbol{1},
		ExternalLexStates:  [][]bool{{false}, {true}},
		ExternalScanner:    hostBridgeTwoRangeScanner{sym: 1},
		SymbolNames:        []string{"end", "tok", "root"},
		SymbolMetadata: []gts.SymbolMetadata{
			{Name: "end"},
			{Name: "tok", Visible: true, Named: true},
			{Name: "root", Visible: true, Named: true},
		},
		ParseActions: []gts.ParseActionEntry{
			{},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 1}}},
			{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
		},
		ParseTable: [][]uint16{
			{0, 0, 0},
			{0, 1, 3},
			{2, 0, 0},
			{3, 0, 0},
		},
		LexModes: []gts.LexMode{
			{},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
			{ExternalLexState: 1},
		},
		LexStates: []gts.LexState{{Default: -1, EOF: -1}},
	}
	incOut, incAllocs := engine.CcoreTestScanIncludedExternalScannerAllocs(
		t,
		engLang(rangedLang),
		[]byte("abSKIPcd"),
		[]ccore.Range{
			{StartByte: 0, EndByte: 2, StartRow: 0, StartCol: 0, EndRow: 0, EndCol: 2},
			{StartByte: 6, EndByte: 8, StartRow: 0, StartCol: 6, EndRow: 0, EndCol: 8},
		},
		[]bool{true},
	)
	if incOut.Token.Symbol != 1 || incOut.Token.StartByte != 0 || incOut.Token.EndByte != 2 || !incOut.DidGetColumn || incOut.LookaheadEnd != 8 {
		t.Fatalf("scanIncluded across hostExternalScanner = %+v, want sym=1 0..2 DidGetColumn=true LookaheadEnd=8", incOut)
	}
	if !raceEnabled && incAllocs != 0 {
		t.Fatalf("steady-state ccoreExtScanner.scanIncluded across hostExternalScanner allocated %v times, want 0", incAllocs)
	}

	// Verify real registered scanner (Python) unwraps cleanly through both
	// hostExternalScanner and AdaptExternalScannerByExternalOrder.
	py := grammars.PythonLanguage()
	if py.ExternalScanner == nil {
		t.Fatal("PythonLanguage.ExternalScanner is nil")
	}
	pyEng := engine.WrapHostScanner(py.ExternalScanner)
	unwrappedPy := engine.CcoreTestUnwrapAnyScanner(pyEng)
	if reflect.TypeOf(unwrappedPy) != reflect.TypeOf(py.ExternalScanner) {
		t.Fatalf("unwrapAnyScanner(Python) type = %T, want %T", unwrappedPy, py.ExternalScanner)
	}
	pyReg, ok := scanmode.Lookup(unwrappedPy)
	if !ok {
		t.Fatal("scanmode.Lookup failed on unwrapped Python scanner")
	}
	if pyReg.SameConfig == nil || !pyReg.SameConfig(unwrappedPy, py.ExternalScanner) {
		t.Fatal("scanmode.SameConfig returned false for unwrapped Python scanner")
	}
	if reg, layers, reason := engine.CcoreTestScannerChainInfo(pyEng); !reg || layers != 0 || reason != "" {
		t.Fatalf("CcoreTestScannerChainInfo(Python) = (%v, %d, %q), want (true, 0, \"\")", reg, layers, reason)
	}

	pyTarget := &gts.Language{
		Name:               py.Name,
		SymbolNames:        py.SymbolNames,
		ExternalSymbols:    py.ExternalSymbols,
		ExternalTokenCount: py.ExternalTokenCount,
	}
	adapted, ok := gts.AdaptExternalScannerByExternalOrder(py, pyTarget)
	if !ok || adapted == nil {
		t.Fatalf("AdaptExternalScannerByExternalOrder(Python) = (%v, %v), want non-nil, true", adapted, ok)
	}
	pyTarget.ExternalScanner = adapted
	pyAdaptedEng := engine.WrapHostScanner(pyTarget.ExternalScanner)
	if reg, layers, reason := engine.CcoreTestScannerChainInfo(pyAdaptedEng); !reg || layers != 1 || reason != "" {
		t.Fatalf("CcoreTestScannerChainInfo(Python adapted) = (%v, %d, %q), want (true, 1, \"\")", reg, layers, reason)
	}
	innermostPy := CcoreTestInnermostScanner(pyTarget.ExternalScanner)
	if reflect.TypeOf(innermostPy) != reflect.TypeOf(py.ExternalScanner) || !pyReg.SameConfig(innermostPy, py.ExternalScanner) {
		t.Fatalf("CcoreTestInnermostScanner(Python adapted) mismatch: got %T, want %T", innermostPy, py.ExternalScanner)
	}
}

// TestTokenFullFieldLayoutParity compares the full field layout (including
// unexported fields such as lexerLookaheadEndByte, missingStackRef,
// lexerSkippedPrefixStart and lexFlags) of the public gts.Token facade type
// against engine.Token, since the two types are aliased via unsafe.Pointer.
func TestTokenFullFieldLayoutParity(t *testing.T) {
	pub := reflect.TypeOf(gts.Token{})
	eng := reflect.TypeOf(engine.Token{})

	if pub.Size() != eng.Size() {
		t.Errorf("Token Size: gts=%d engine=%d", pub.Size(), eng.Size())
	}
	if pub.Align() != eng.Align() {
		t.Errorf("Token Align: gts=%d engine=%d", pub.Align(), eng.Align())
	}
	if pub.NumField() != eng.NumField() {
		t.Errorf("Token NumField: gts=%d engine=%d", pub.NumField(), eng.NumField())
	}

	n := pub.NumField()
	if eng.NumField() < n {
		n = eng.NumField()
	}
	for i := 0; i < n; i++ {
		pf := pub.Field(i)
		ef := eng.Field(i)
		if pf.Offset != ef.Offset {
			t.Errorf("Token field %d (%q vs %q): Offset gts=%d engine=%d", i, pf.Name, ef.Name, pf.Offset, ef.Offset)
		}
		if pf.Type.Size() != ef.Type.Size() {
			t.Errorf("Token field %d (%q vs %q): Type.Size gts=%d engine=%d", i, pf.Name, ef.Name, pf.Type.Size(), ef.Type.Size())
		}
		if pf.Type.Align() != ef.Type.Align() {
			t.Errorf("Token field %d (%q vs %q): Type.Align gts=%d engine=%d", i, pf.Name, ef.Name, pf.Type.Align(), ef.Type.Align())
		}
	}
}
