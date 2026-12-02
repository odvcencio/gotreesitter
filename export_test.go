package gotreesitter

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified/certifiedtest"
)

// ParseRuntimeMemoryMinSourceBytesForTest exposes the source-length floor
// where the automatic runtime memory budget arms (parser_memory_budget_runtime.go).
func ParseRuntimeMemoryMinSourceBytesForTest() int {
	return parseRuntimeMemoryMinSourceBytes
}

// BeginParseOperationBudgetForTest opens the same outer parse-budget scope
// Parse itself opens (beginParseOperationBudget).
func (p *Parser) BeginParseOperationBudgetForTest() func() {
	state := p.beginParseOperationBudget()
	return func() {
		p.endParseOperationBudget(state)
	}
}

// InjectionChildParserForTest returns a freshly constructed injection child
// parser via the same getParser path the injection engine uses.
func InjectionChildParserForTest(lang *Language) *Parser {
	ip := NewInjectionParser()
	return ip.getParser("test", lang)
}

// ParserPoolCheckoutForTest checks a parser out of the pool (applying defaults).
func ParserPoolCheckoutForTest(pp *ParserPool) *Parser { return pp.checkout() }

// ParserPoolReleaseForTest returns a parser to the pool (applying defaults).
func ParserPoolReleaseForTest(pp *ParserPool, p *Parser) { pp.release(p) }

// ResetParseEnvConfigCacheForTests resets cached parse memory-budget env vars
// for tests in package gotreesitter_test.
func ResetParseEnvConfigCacheForTests() {
	resetParseEnvConfigCacheForTests()
}

// SetParseMemoryBudgetFloorMBForTest replaces the default budget floor and
// keeps the size scaling on. It returns a function that restores the
// environment-derived value.
func SetParseMemoryBudgetFloorMBForTest(mb int) func() {
	enc := int64(mb)
	if enc == 0 {
		enc = -1
	}
	prev := parseMemoryBudgetFloorOverride.Swap(enc)
	return func() {
		parseMemoryBudgetFloorOverride.Store(prev)
	}
}

// ExpireParseDeadlineForTests moves the active parse deadline of p into the
// past, so the next stop check reports ParseStopTimeout.
func ExpireParseDeadlineForTests(p *Parser) {
	if p != nil && !p.parseDeadline.IsZero() {
		p.parseDeadline = time.Now().Add(-time.Second)
	}
}

// SetPoolParserInitForTests runs init on every parser that pp creates later.
func SetPoolParserInitForTests(pp *ParserPool, init func(*Parser)) {
	create := pp.pool.New
	pp.pool.New = func() any {
		p := create().(*Parser)
		init(p)
		return p
	}
}

// ParseWithExpiredDeadlineForTests parses source inside a timeout scope whose
// deadline is already over, so the first pass stops with ParseStopTimeout.
func ParseWithExpiredDeadlineForTests(p *Parser, source []byte) (*Tree, error) {
	p.parseBudgetDepth = 1
	p.parseDeadline = time.Now().Add(-time.Second)
	defer func() {
		p.parseBudgetDepth = 0
		p.parseDeadline = time.Time{}
		p.parseStoppedReason = ParseStopNone
	}()
	return p.Parse(source)
}

func CcoreTestCertify(modes uint8, checked ...string) func() {
	return certifiedtest.Install(modes, checked, nil)
}

// CcoreTestCertifyProviders is CcoreTestCertify that also grants the scan
// providers (by identity) to every blob the test certification covers.
func CcoreTestCertifyProviders(modes uint8, providers []string, checked ...string) func() {
	return certifiedtest.InstallProviders(modes, checked, nil, providers)
}

// CcoreTestProviderScans is the number of scans that scan providers answered for
// the core since the last CcoreTestReset.
func CcoreTestProviderScans() int64 { return ccoreProviderScans.Load() }

func CcoreTestCounters() (map[string]int64, int64) {
	out := map[string]int64{}
	for i := range ccoreDeclines {
		if v := ccoreDeclines[i].Load(); v != 0 {
			out[ccoreDeclineNames[i]] = v
		}
	}
	return out, ccoreServedFresh.Load()
}
func CcoreTestReset() {
	ccoreProviderScans.Store(0)
	for i := range ccoreDeclines {
		ccoreDeclines[i].Store(0)
	}
	ccoreServedFresh.Store(0)
	ccoreServedIncr.Store(0)
	for i := range ccoreIncrFallbacks {
		ccoreIncrFallbacks[i].Store(0)
	}
	ccoreEditNanos.Store(0)
	ccoreCheckNanos.Store(0)
	ccoreParseNanos.Store(0)
	ccoreConvertNanos.Store(0)
}
func ccoreTestState(l *Language) *ccoreLanguageTables {
	ccoreTablesMu.Lock()
	defer ccoreTablesMu.Unlock()
	return ccoreLanguageTablesForLocked(l)
}
func CcoreTestDrainPool(l *Language) {
	st := ccoreTestState(l)
	for st.pool.Get() != nil {
	}
	for st.streamPool.Get() != nil {
	}
	ccore.DropPooledPages()
	drainArenaPools()
}

// CcoreTestEmptyPool empties the language's pool of core parsers for every P
// (a processor of the Go scheduler), then the page pool, so that the next
// request leases a new parser with no buffers. CcoreTestDrainPool cannot
// promise that: the parser pool is a sync.Pool, whose Get takes from the
// shared queues of other Ps but not from their private slots, so a parser that
// another P keeps survives the drain, and a request that later runs on that P
// leases it with the buffers of an earlier parse. A collection moves the pool
// to its victim cache and the next one drops the victim cache, so two
// collections empty every slot.
func CcoreTestEmptyPool(l *Language) {
	runtime.GC()
	runtime.GC()
	CcoreTestDrainPool(l)
}
func CcoreTestPooledRecords(l *Language) int {
	st := ccoreTestState(l)
	if cp, ok := st.pool.Get().(*ccore.Parser); ok {
		n := cp.Stats().HeapRecords
		st.pool.Put(cp)
		return n
	}
	return 0
}

type ccoreFakeView struct {
	kids    map[ccore.Handle][]ccore.Handle
	visible map[ccore.Handle]bool
	extra   map[ccore.Handle]bool
	prod    map[ccore.Handle]uint16
}

func (f *ccoreFakeView) Children(h ccore.Handle) []ccore.Handle { return f.kids[h] }
func (f *ccoreFakeView) Extra(h ccore.Handle) bool              { return f.extra[h] }
func (f *ccoreFakeView) Visible(h ccore.Handle) bool            { return f.visible[h] }
func (f *ccoreFakeView) ChildCount(h ccore.Handle) uint32       { return uint32(len(f.kids[h])) }
func (f *ccoreFakeView) ProductionID(h ccore.Handle) uint16     { return f.prod[h] }

func CcoreTestFromCore(t *Tree) bool { return t.ccoreStateOf() != nil }

func CcoreTestFullParse(p *Parser, source []byte) (*Tree, bool) {
	t, ok, _ := p.ccoreFullParseProviderErr(source, "")
	return t, ok
}

func CcoreTestLimits(p *Parser, sourceLen int) (budget, ceiling int64, hooked bool, atBudget ParseStopReason) {
	l := p.ccoreLimitsFor(sourceLen)
	if l.budget > 0 {
		atBudget = p.ccorePoll(l, uint64(l.budget), false)
	}
	return l.budget, l.ceiling, l.active(), atBudget
}

func CcoreTestAccountProbe(f func(base, alloc, arenaCharged, arenaHeld int64)) func() {
	ccoreTestAccountHook.Store(&f)
	return func() { ccoreTestAccountHook.Store(nil) }
}

func CcoreTestHiddenInvisibleFieldShape() (got ccore.Handle, found bool) {
	view := &ccoreFakeView{
		kids:    map[ccore.Handle][]ccore.Handle{1: {2, 3}, 2: {4}},
		visible: map[ccore.Handle]bool{3: true},
		prod:    map[ccore.Handle]uint16{1: 1},
	}
	conv := &ccoreConvTables{
		fieldSlices:  [][2]uint16{{0, 0}, {0, 2}},
		fieldEntries: []FieldMapEntry{{FieldID: 1, ChildIndex: 0}, {FieldID: 1, ChildIndex: 1}},
	}
	c := &ccoreConv{fs: view, conv: conv}
	return c.cFieldChild(1, 1, 0)
}

func CcoreTestParserLease(f func(id uintptr, before bool)) func() {
	h := func(cp *ccore.Parser, before bool) { f(uintptr(unsafe.Pointer(cp)), before) }
	ccoreTestParserHook.Store(&h)
	return func() { ccoreTestParserHook.Store(nil) }
}

// CcoreTestStopAfter makes a route parse stop or panic inside the core loop.
func CcoreTestStopAfter(steps int, panicking bool) func() {
	h := func(p *ccore.Parser, before bool) {
		if before {
			p.SetStopAfter(steps, panicking)
		} else {
			p.SetStopAfter(0, false)
		}
	}
	ccoreTestParserHook.Store(&h)
	return func() { ccoreTestParserHook.Store(nil) }
}

func CcoreTestCoreTree(t *Tree) *ccore.Tree {
	if st := t.ccoreStateOf(); st != nil {
		return st.ct
	}
	return nil
}

func CcoreTestFieldOccurrence() (path []int32, ok bool) {
	view := &ccoreFakeView{
		kids:    map[ccore.Handle][]ccore.Handle{1: {2, 10}, 10: {2}},
		visible: map[ccore.Handle]bool{2: true},
		prod:    map[ccore.Handle]uint16{1: 1},
	}
	conv := &ccoreConvTables{
		fieldSlices:  [][2]uint16{{0, 0}, {0, 1}},
		fieldEntries: []FieldMapEntry{{FieldID: 1, ChildIndex: 1}},
	}
	c := &ccoreConv{fs: view, conv: conv}
	if _, ok := c.cFieldChild(1, 1, 0); !ok {
		return nil, false
	}
	return c.publicPath(1, c.cpath)
}

func CcoreTestFieldLookupVsReaders(t *Tree, lang *Language) (nodes, lookups int, diffs []string) {
	st := t.ccoreStateOf()
	if st == nil || st.ct == nil {
		return 0, 0, []string{"no core tree"}
	}
	store := st.ct.Reader()
	r := ccore.NewNodeReader(store, ccoreNodeTablesFor(lang))
	var walk func(n *Node, rn ccore.Node, path string)
	walk = func(n *Node, rn ccore.Node, path string) {
		nodes++
		kids := n.Children()
		rkids := r.Children(rn, nil)
		if len(kids) != len(rkids) {
			if len(diffs) < 20 {
				diffs = append(diffs, fmt.Sprintf("%s: %d public children, %d reader children", path, len(kids), len(rkids)))
			}
			return
		}
		for fid := 1; fid < len(lang.FieldNames); fid++ {
			want := -1
			for i, c := range rkids {
				if int(c.Field) == fid {
					want = i
					break
				}
			}
			got := -1
			if c := n.ChildByFieldName(lang.FieldNames[fid], lang); c != nil {
				for i, k := range kids {
					if k == c {
						got = i
						break
					}
				}
				if got < 0 {
					got = -2 // not a child of n
				}
			}
			lookups++
			if got != want && len(diffs) < 20 {
				diffs = append(diffs, fmt.Sprintf("%s %s field %q: conversion child %d, readers child %d", path, n.Type(lang), lang.FieldNames[fid], got, want))
			}
		}
		for i := range kids {
			walk(kids[i], rkids[i], fmt.Sprintf("%s/%d", path, i))
		}
	}
	walk(t.RootNode(), r.RootNode(st.ct.Root()), "")
	return nodes, lookups, diffs
}

func TreeExtraHandles(t *Tree) int { return int(t.extraHandles) }

func CcoreTestWrapScanner(sc ExternalScanner, wrap func(inner ExternalScanner) ExternalScanner) ExternalScanner {
	if a, ok := sc.(*externalScannerOrderAdapter); ok {
		b := *a
		b.inner = CcoreTestWrapScanner(a.inner, wrap)
		return &b
	}
	return wrap(sc)
}

// CcoreTestInnermostScanner is the scanner under the order adapters of sc.
func CcoreTestInnermostScanner(sc ExternalScanner) ExternalScanner {
	for {
		a, ok := sc.(*externalScannerOrderAdapter)
		if !ok {
			return sc
		}
		sc = a.inner
	}
}

func CcoreTestPollProbe(f func(total int64, sample bool, converting bool)) func() {
	ccoreTestPollHook.Store(&f)
	return func() { ccoreTestPollHook.Store(nil) }
}

func CcoreTestPanicInConversion(n int) func() {
	h := func(count int) {
		if count >= n {
			panic("ccore test: conversion")
		}
	}
	ccoreTestConvertHook.Store(&h)
	return func() { ccoreTestConvertHook.Store(nil) }
}

// CcoreTestEverTest reports whether a test certification was ever installed in
// this process.
func CcoreTestEverTest() bool { return certified.EverTest() }

func CcoreTestSetBlob(l *Language, sha [32]byte) {
	l.grammarBlobSHA256 = sha
	l.grammarBlobSHA256Valid = true
	atomic.StoreUint32(&l.ccoreCertState, 0) // a copied language asks again
}

// CcoreTestIncr returns the reasons for which a reparse was a fresh core parse
// (nonzero only) and the number of reparses the core served incrementally.
func CcoreTestIncr() (map[string]int64, int64) {
	out := map[string]int64{}
	for i := range ccoreIncrFallbacks {
		if v := ccoreIncrFallbacks[i].Load(); v != 0 {
			out[ccoreIncrFallbackNames[i]] = v
		}
	}
	return out, ccoreServedIncr.Load()
}

// CcoreTestLink describes the link of a public tree to its core tree: whether it
// has one, how many edits reached it, and whether an edit did not.
func CcoreTestLink(t *Tree) (has bool, edits int, broken bool) {
	if st := t.ccoreStateOf(); st != nil {
		return st.ct != nil, st.edits, st.broken
	}
	return false, 0, false
}

// CcoreTestReuse is the core's reuse count of the parse that built the tree
// (nodes reused, their bytes) and whether that parse was incremental.
func CcoreTestReuse(t *Tree) (nodes int, bytes uint64, incremental bool) {
	if st := t.ccoreStateOf(); st != nil {
		return st.reusedNodes, st.reusedBytes, st.incremental
	}
	return 0, 0, false
}

// CcoreTestBreakLink makes the public tree look like one whose edits did not reach the core tree.
func CcoreTestBreakLink(t *Tree) { t.ccoreStateOf().edits-- }

// CcoreTestStripCore removes the core tree from a public tree (a tree from the present engine).
func CcoreTestStripCore(t *Tree) { t.ccoreStateOf().releaseCore() }

// CcoreTestEditsDescribe is ccoreEditsDescribe.
func CcoreTestEditsDescribe(oldSrc, newSrc []byte, edits []InputEdit) bool {
	return ccoreEditsDescribe(oldSrc, newSrc, edits)
}

// CcoreTestStoreBytes is the page bytes held by the store of a public tree's core tree.
func CcoreTestStoreBytes(t *Tree) int {
	ct := CcoreTestCoreTree(t)
	if ct == nil {
		return 0
	}
	used, _ := (&ccore.Parser{}).ArenaUse(ct)
	return used
}

// CcoreTestStoreLiveSlots returns the record slots in use in the store of the core tree behind t.
func CcoreTestStoreLiveSlots(t *Tree) int {
	ct := CcoreTestCoreTree(t)
	if ct == nil {
		return 0
	}
	return (&ccore.Parser{}).LiveRecords(ct)
}

// CcoreTestCoreWalk reads a core tree through the core's reader: the end byte of its root (0 for a released tree).
func CcoreTestCoreWalk(ct *ccore.Tree) int { return int((&ccore.Parser{}).RootEnd(ct)) }

// These helpers expose ccoreEdit
// (reports whether the core tree took the edit), ccoreRoot (the core root after
// the edit) and ccoreLink.
func CcoreTestSeamEdit(t *Tree, e InputEdit) bool { return t.ccoreEdit(e) }
func CcoreTestSeamRoot(t *Tree) (root uint32, ok bool) {
	h, ok := t.ccoreRoot()
	return uint32(h), ok
}
func CcoreTestSeamLink(t *Tree) *ccore.Tree { return t.ccoreLink() }

// CcoreTestEditBudget sets the budget that Tree.Edit charges the pages of an edit against
// (the budget of the request that built the tree) and returns the page bytes the tree's
// core store holds now.
func CcoreTestEditBudget(t *Tree, budget int64) (pageBytes int) {
	st := t.ccoreStateOf()
	st.budget = budget
	return st.ct.PageBytes()
}

func CcoreTestViewsOn(on bool, shortcutOff ...bool) func() {
	prev := ccoreViewsOn.Swap(on)
	if len(shortcutOff) == 0 {
		return func() { ccoreViewsOn.Store(prev) }
	}
	prevShortcut := ccoreTestShortcutOff.Swap(shortcutOff[0])
	return func() { ccoreViewsOn.Store(prev); ccoreTestShortcutOff.Store(prevShortcut) }
}
func CcoreTestViewCounters() (int64, int64, map[string]int64) { return ccoreViewCounters() }
func CcoreTestViewsEnabled() bool                             { return ccoreViewsOn.Load() }
func CcoreTestMaterializeViaBacking(t *Tree)                  { materializeNodeViews(t.root) }
func CcoreTestViewHeaders(t *Tree) (int64, bool) {
	if t == nil {
		return 0, false
	}
	v := ccoreViewsOf(t.root)
	if v == nil {
		return 0, false
	}
	return v.made.Load(), true
}

// HighlighterTestTree runs h's highlight query on a tree that is already parsed
// (the second half of HighlightIncremental), so a test can time the reparse and
// the highlight apart.
func HighlighterTestTree(h *Highlighter, tree *Tree) []HighlightRange {
	return h.highlightTree(tree, tree.Source())
}

// CcoreTestSparseOff makes Tree.Edit on a view tree with views below the root
// convert the tree (the path before the sparse rebind) until the returned
// function runs.
func CcoreTestSparseOff() func() {
	prev := ccoreTestSparseOff.Swap(true)
	return func() { ccoreTestSparseOff.Store(prev) }
}

// CcoreTestViewTable reports what the view table of t holds: the views in small
// slots, in large lists and in the map of repeated slots, and its pages.
func CcoreTestViewTable(t *Tree) (small, large, repeated, pages int) {
	v := ccoreViewsOf(t.root)
	if v == nil {
		return 0, 0, 0, 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if top := v.top.Load(); top != nil {
		for i := range top.pages {
			page := top.pages[i].Load()
			if page == nil {
				continue
			}
			pages++
			for j := range page {
				if page[j].Load() != nil {
					small++
				}
			}
		}
	}
	return small, len(v.large), len(v.duplicates), pages
}

func CcoreTestEager(t *Tree) *Tree {
	st := t.ccoreStateOf()
	if st == nil || st.ct == nil || st.ct.Released() {
		return nil
	}
	ct := st.ct.Copy()
	if ct == nil {
		return nil
	}
	ccoreTablesMu.Lock()
	binding := ccoreLanguageTablesForLocked(t.language)
	ccoreTablesMu.Unlock()
	var end ccoreConvEnd
	eager, _ := ccoreConvertTree(ct, t.source, t.language, [32]byte{}, binding, &ccore.Ledger{}, &end)
	if eager == nil {
		ct.Release()
	}
	return eager
}
func CcoreTestMaterialize(t *Tree) bool {
	if t == nil || ccoreViewsOf(t.root) == nil {
		return false
	}
	ccoreMaterializeForReason(t.root, ccoreViewConvTest)
	return true
}

func CcoreTestMaxDepth() int { return ccoreMaxDepth }

// NewCoreScanTokenSource marks a source for the core scan provider, as library
// code does through internal/coresource.
func NewCoreScanTokenSource(fallback TokenSource, lang *Language, src []byte) TokenSource {
	return newCoreScanTokenSource(fallback, lang, src)
}
