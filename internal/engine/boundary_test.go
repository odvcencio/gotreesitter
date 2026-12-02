package engine_test

import (
	"os"
	"path/filepath"
	"unsafe"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/coresource"
	"github.com/odvcencio/gotreesitter/internal/engine"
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

func ResetParseEnvConfigCacheForTests() {
	engine.ResetParseEnvConfigCacheForTests()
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

func CcoreTestViewsEnabled() bool {
	return engine.CcoreTestViewsEnabled()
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

func CcoreTestViewTable(t *gts.Tree) (small, large, repeated, pages int) {
	return engine.CcoreTestViewTable(engTree(t))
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
