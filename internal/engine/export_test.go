package engine

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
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

// CountInjectionParsesForTest counts the injected texts that an InjectionParser parses. A tree
// that it keeps does not count.
func CountInjectionParsesForTest(count *int) (restore func()) {
	injectionParseRuntimeHook = func(*ParseRuntime) { *count++ }
	return func() { injectionParseRuntimeHook = nil }
}

// ParserPoolCheckoutForTest checks a parser out of the pool (applying defaults).
func ParserPoolCheckoutForTest(pp *ParserPool) *Parser { return pp.checkout() }

// ParserPoolReleaseForTest returns a parser to the pool (applying defaults).
func ParserPoolReleaseForTest(pp *ParserPool, p *Parser) { pp.release(p) }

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

// CountMemoryEnvReadsForTest counts how often the two memory limits are read.
func CountMemoryEnvReadsForTest() (reads func() (budget, ceiling int64), restore func()) {
	var budget, ceiling atomic.Int64
	was := memoryEnvFns.Load()
	RegisterMemoryEnvProviders(
		func() (int, bool) { budget.Add(1); return was.budget() },
		func() (int, bool) { ceiling.Add(1); return was.ceiling() },
	)
	return func() (int64, int64) { return budget.Swap(0), ceiling.Swap(0) }, func() { memoryEnvFns.Store(was) }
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

func CcoreTestFromCore(t *Tree) bool { return t.ccoreOwnerOf() != nil }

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
	if st := t.ccoreOwnerOf(); st != nil {
		return st.ct
	}
	return nil
}

func CcoreTestFieldLookupVsReaders(t *Tree, lang *Language) (nodes, lookups int, diffs []string) {
	st := t.ccoreOwnerOf()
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
		for fid := 1; fid < len(lang.fieldNames()); fid++ {
			want := -1
			for i, c := range rkids {
				if int(c.Field) == fid {
					want = i
					break
				}
			}
			got := -1
			if c := n.ChildByFieldName(lang.fieldNames()[fid], lang); c != nil {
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
				diffs = append(diffs, fmt.Sprintf("%s %s field %q: conversion child %d, readers child %d", path, n.Type(lang), lang.fieldNames()[fid], got, want))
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

// NodeOutOfDate reports whether an edit left n to be brought up to date when it is read.
func NodeOutOfDate(n *Node) bool { return atomic.LoadUint32(&n.edits) != n.owner.nodeEdits }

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
	h := func(_ int) {
		if n > 0 {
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
	if st := t.ccoreOwnerOf(); st != nil {
		return st.ct != nil, st.edits, st.broken
	}
	return false, 0, false
}

// CcoreTestReuse is the core's reuse count of the parse that built the tree
// (nodes reused, their bytes) and whether that parse was incremental.
func CcoreTestReuse(t *Tree) (nodes int, bytes uint64, incremental bool) {
	if st := t.ccoreOwnerOf(); st != nil {
		return st.reusedNodes, st.reusedBytes, st.incremental
	}
	return 0, 0, false
}

// CcoreTestBreakLink makes the public tree look like one whose edits did not reach the core tree.
func CcoreTestBreakLink(t *Tree) { t.ccoreOwnerOf().edits-- }

// CcoreTestStripCore removes the core tree from a public tree (a tree from the present engine).
func CcoreTestStripCore(t *Tree) { t.ccoreOwnerOf().releaseCore() }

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

// CcoreTestSeamRoot is ccoreRoot, the core root after the edits, and CcoreTestSeamLink is ccoreLink.
func CcoreTestSeamRoot(t *Tree) (root uint32, ok bool) {
	h, ok := t.ccoreRoot()
	return uint32(h), ok
}
func CcoreTestSeamLink(t *Tree) *ccore.Tree { return t.ccoreLink() }

// CcoreTestEditBudget sets the budget of the parse that built the tree and returns the page
// bytes that the tree's core store holds now. An edit that brings the store to the budget
// makes the next parse a fresh one.
func CcoreTestEditBudget(t *Tree, budget int64) (pageBytes int) {
	st := t.ccoreOwnerOf()
	st.budget = budget
	return st.ct.PageBytes()
}

// CcoreTestSupportedViewSelection resolves a CCORE_VIEWS selection against the
// unified view implementation: the default and "1" are supported (views on),
// "0" is explicitly unsupported, and any other value is invalid.
func CcoreTestSupportedViewSelection(selection string) (bool, error) {
	switch selection {
	case "", "1":
		return true, nil
	case "0":
		return false, fmt.Errorf("unsupported CCORE_VIEWS=0: views are unified and cannot be disabled")
	default:
		return false, fmt.Errorf("invalid view selection %q: want default or 1", selection)
	}
}

// CcoreTestWholeText reports the test-only switch that sends every reparse through the whole
// text. The variadic argument of CcoreTestViewsOn sets it.
func CcoreTestWholeText() bool { return ccoreTestWholeText.Load() }

// CcoreTestQuickReparses counts the reparses that did not go through the whole text.
func CcoreTestQuickReparses() int64 { return ccoreLocalReparses.Load() }

// CcoreTestNodeCoreHandle returns the core handle behind a public node and
// whether it names a heap record (an even handle) rather than an inline leaf.
func CcoreTestNodeCoreHandle(n *Node) (handle uint64, heap bool, ok bool) {
	if n == nil || n.owner == nil || n.owner.synthetic != nil {
		return 0, false, false
	}
	h := uint64(n.core().H)
	return h, h&1 == 0 && h != 0, h != 0
}

func CcoreTestViewsOn(_ bool, wholeText ...bool) func() {
	if len(wholeText) == 0 {
		return func() {}
	}
	previous := ccoreTestWholeText.Swap(wholeText[0])
	return func() { ccoreTestWholeText.Store(previous) }
}
func CcoreTestViewCounters() (int64, int64, map[string]int64) { return ccoreViewCounters() }
func CcoreTestViewsEnabled() bool                             { return true }

// CcoreTestCountNodes sets whether the shared counters of nodes count.
func CcoreTestCountNodes(on bool) (restore func()) {
	was := ccoreCountNodes.Swap(on)
	return func() { ccoreCountNodes.Store(was) }
}

// CcoreTestNodeCounts reads those counters without starting them.
func CcoreTestNodeCounts() (made, refreshed int64) {
	return ccoreViewsMade.Load(), ccoreViewSparseMoved.Load()
}

func CcoreTestViewHeaders(t *Tree) (int64, bool) {
	if t == nil {
		return 0, false
	}
	o := t.ccoreOwnerOf()
	if o == nil || !o.isLiveCore() {
		return 0, false
	}
	return 1 + int64(CcoreTestViewTable(t)), true
}

// HighlighterTestTree runs h's highlight query on a tree that is already parsed
// (the second half of HighlightIncremental), so a test can time the reparse and
// the highlight apart.
func HighlighterTestTree(h *Highlighter, tree *Tree) []HighlightRange {
	return h.highlightTree(tree, tree.Source())
}

// CcoreTestViewTable counts the nodes below the root that exist.
func CcoreTestViewTable(t *Tree) (nodes int) {
	o := t.ccoreOwnerOf()
	if o == nil || !o.isLiveCore() || o.nodes.Load() == nil {
		return 0
	}
	s := o.nodes.Load()
	for i := range s.pages {
		if page := s.pages[i].Load(); page != nil {
			for j := range page {
				if page[j].Load() != 0 {
					nodes++
				}
			}
		}
	}
	return nodes
}

// CcoreTestNodePlaces returns how many places for nodes below the root were given out. Some of
// them can be unused, and then there are fewer nodes.
func CcoreTestNodePlaces(t *Tree) (places int) {
	s := t.owner.nodes.Load()
	for _, block := range s.nodes.local[1 : s.nodes.last+1] {
		places += len(block)
	}
	return places - len(s.nodes.spare)
}

// CcoreTestNodeBlocks returns the first node of each block of memory.
func CcoreTestNodeBlocks(t *Tree) (first []*Node) {
	s := t.owner.nodes.Load()
	for _, block := range (*s.nodes.blocks.Load())[1 : s.nodes.last+1] {
		first = append(first, &block[0])
	}
	return first
}

// CcoreTestNodeValues compares every node below the root that exists with what
// the core gives for its place in the tree. It returns how many nodes it
// compared and a description of the first one that differs.
func CcoreTestNodeValues(t *Tree) (compared int, diff string) {
	o := t.ccoreOwnerOf()
	if o == nil || !o.isLiveCore() {
		return 0, "the tree has no core"
	}
	work := []ccore.Node{*o.root.core()}
	for len(work) > 0 {
		parent := work[len(work)-1]
		work = work[:len(work)-1]
		named := uint32(0)
		for i, want := range o.rd.Children(parent, nil) {
			if o.rd.Named(want) {
				named++
			}
			work = append(work, want)
			n := o.nodeAt(want.Index)
			if n == nil {
				continue
			}
			compared++
			if got := *n.core(); got != want || n.up != parent.Index || n.owner != o {
				return compared, fmt.Sprintf("child %d of node %d: have %+v below %d, the core gives %+v", i, parent.Index, got, n.up, want)
			}
			up := o.nodeAt(parent.Index)
			if up == nil {
				continue
			}
			if kid := up.kid(parent, uint32(i), allChildren); kid != nil && kid != n {
				return compared, fmt.Sprintf("child %d of node %d is another node than the one with its index", i, parent.Index)
			}
			if o.rd.Named(want) {
				if kid := up.kid(parent, named-1, namedChildren); kid != nil && kid != n {
					return compared, fmt.Sprintf("named child %d of node %d is another node than the one with its index", named-1, parent.Index)
				}
			}
		}
	}
	if nodes := CcoreTestViewTable(t); nodes != compared {
		return compared, fmt.Sprintf("the store has %d nodes, and %d of them are in the tree", nodes, compared)
	}
	return compared, ""
}

// CcoreTestEager builds an independent synthetic snapshot of t directly from its
// core tree via ccore.NodeReader (iteratively, with zero eager converter dependency).
func CcoreTestEager(t *Tree) *Tree {
	o := t.ccoreOwnerOf()
	if o == nil || !o.isLiveCore() {
		return nil
	}
	ct := o.ct.Copy()
	if ct == nil {
		return nil
	}
	defer ct.Release()
	rd := ccore.NewNodeReader(ct.Reader(), o.rd.T)
	rootVal := rd.RootNode(ct.Root())
	if rootVal.Null() {
		return nil
	}
	makeNode := func(v ccore.Node, isRoot bool) *Node {
		end := rd.End(v)
		sb, eb := v.Start.Bytes(), end.Bytes()
		sp := Point{Row: v.Start.Row(), Column: v.Start.Col()}
		ep := Point{Row: end.Row(), Column: end.Col()}
		if o.offset != nil {
			sb = o.offset.applyByte(sb)
			eb = o.offset.applyByte(eb)
			sp = o.offset.applyPoint(sp)
			ep = o.offset.applyPoint(ep)
		}
		state, next := StateID(rd.ParseState(v)), ccoreStateNone
		if state != ccoreStateNone && o.tables != nil {
			next = StateID(o.tables.NextState(uint16(state), rd.GrammarSymbol(v)))
		}
		s := &syntheticNode{
			symbol:         Symbol(rd.Symbol(v)),
			startByte:      sb,
			endByte:        eb,
			startPoint:     sp,
			endPoint:       ep,
			parseState:     state,
			nextParseState: next,
			lang:           o.lang,
			supertype:      v.Mask,
			childIndex:     -1,
		}
		if rd.Named(v) {
			s.flags |= nodeFlagNamed
		}
		if rd.Extra(v) {
			s.flags |= nodeFlagExtra
		}
		if rd.Missing(v) {
			s.flags |= nodeFlagMissing
		}
		if rd.HasError(v) || (isRoot && (o.rootForceHasError.Load() || s.symbol == errorSymbol)) {
			s.flags |= nodeFlagHasError
		}
		if rd.HasChanges(v) {
			s.flags |= nodeFlagDirty
		}
		return &Node{owner: newSyntheticOwner(s)}
	}
	rootNode := makeNode(rootVal, true)
	stack := []syntheticFieldWork{{val: rootVal, n: rootNode}}
	var post []syntheticFieldWork
	var kidBuf []ccore.Node
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		kidsVal := rd.Children(cur.val, kidBuf[:0])
		if len(kidsVal) == 0 {
			continue
		}
		post = append(post, cur)
		kids := make([]*Node, len(kidsVal))
		var fids, cfids []FieldID
		var stops []uint32
		anyField, anyCursorDiff := false, false
		for i, kv := range kidsVal {
			kn := makeNode(kv, false)
			kn.owner.synthetic.parent = cur.n
			kn.val.Ordinal = uint32(i)
			kn.owner.synthetic.childIndex = int32(i)
			kids[i] = kn
			f := FieldID(kv.Field)
			cf := FieldID(kv.CField)
			if f != 0 {
				anyField = true
			}
			if cf != f {
				anyCursorDiff = true
			}
			if anyField {
				if fids == nil {
					fids = make([]FieldID, len(kidsVal))
				}
				fids[i] = f
			}
			if anyCursorDiff {
				if cfids == nil {
					cfids = make([]FieldID, len(kidsVal))
					if fids != nil {
						copy(cfids, fids[:i])
					}
				}
				cfids[i] = cf
			}
			if later, ok := rd.CanHaveLaterSiblingsWithThisField(cur.val, uint32(i)); ok && !later {
				stops = append(stops, uint32(i))
			}
		}
		s := cur.n.owner.synthetic
		s.children = kids
		s.fieldIDs = fids
		if anyCursorDiff {
			for i := 0; i < len(kidsVal); i++ {
				cfids[i] = FieldID(kidsVal[i].CField)
			}
			s.cursorFields = cfids
		}
		s.queryStops = stops
		for i := len(kidsVal) - 1; i >= 0; i-- {
			stack = append(stack, syntheticFieldWork{val: kidsVal[i], n: kids[i]})
		}
	}
	populateSyntheticFieldLookups(rd, post)
	out := NewTree(rootNode, t.source, t.language)
	out.setIncludedRanges(t.includedRanges)
	if len(t.edits) > 0 {
		out.edits = append([]InputEdit(nil), t.edits...)
	}
	return out
}

type syntheticFieldWork struct {
	val ccore.Node
	n   *Node
}

// populateSyntheticFieldLookups computes FieldPath overrides bottom-up where C
// ts_node_child_by_field_id differs from direct-child fieldIDs (inherited fields
// into visible/hidden subtrees).
func populateSyntheticFieldLookups(rd ccore.NodeReader, post []syntheticFieldWork) {
	if rd.S == nil || rd.T == nil {
		return
	}
	for i := len(post) - 1; i >= 0; i-- {
		cur := post[i]
		s := cur.n.owner.synthetic
		prod := rd.S.ProductionID(cur.val.H)
		var cand [16]FieldID
		cands := cand[:0]
		addCand := func(f FieldID) {
			if f == 0 {
				return
			}
			for _, x := range cands {
				if x == f {
					return
				}
			}
			cands = append(cands, f)
		}
		if int(prod) < len(rd.T.FieldSlices) {
			sl := rd.T.FieldSlices[prod]
			if end := int(sl[0]) + int(sl[1]); end <= len(rd.T.FieldEntries) {
				for _, e := range rd.T.FieldEntries[sl[0]:end] {
					addCand(FieldID(e.FieldID))
				}
			}
		}
		for _, f := range s.fieldIDs {
			addCand(f)
		}
		for _, fid := range cands {
			var direct *Node
			for ci, f := range s.fieldIDs {
				if f == fid && ci < len(s.children) {
					direct = s.children[ci]
					break
				}
			}
			var want *Node
			if path, ok := rd.FieldPath(cur.val, uint16(fid)); ok {
				target := cur.n
				for _, step := range path {
					target = target.Child(int(step))
					if target == nil {
						break
					}
				}
				want = target
			}
			if want != direct {
				if s.fieldLookup == nil {
					s.fieldLookup = make(map[FieldID]*Node, 2)
				}
				s.fieldLookup[fid] = want
			}
		}
	}
}

func CcoreTestMaxDepth() int { return ccoreMaxDepth }

// NewCoreScanTokenSource marks a source for the core scan provider, as library
// code does through internal/coresource.
func NewCoreScanTokenSource(fallback TokenSource, lang *Language, src []byte) TokenSource {
	return newCoreScanTokenSource(fallback, lang, src)
}

// TaggerCoreCapsDirtyCountForTest returns the number of non-zero entries
// remaining anywhere in tg.coreCapsBuf[:cap(tg.coreCapsBuf)] after TagTree.
func TaggerCoreCapsDirtyCountForTest(tg *Tagger) int {
	if tg == nil {
		return 0
	}
	full := tg.coreCapsBuf[:cap(tg.coreCapsBuf)]
	dirty := 0
	for i := range full {
		if full[i] != (queryValueCapture{}) {
			dirty++
		}
	}
	return dirty
}

// CcoreTestUnwrapAnyScanner exposes unwrapAnyScanner for host-bridge identity tests.
func CcoreTestUnwrapAnyScanner(v any) any {
	return unwrapAnyScanner(v)
}

// CcoreTestScannerChainInfo reports whether sc resolves to a registered scanner
// through ccoreScannerChain, how many order adapter layers wrap it, and any
// rejection reason.
func CcoreTestScannerChainInfo(sc ExternalScanner) (registered bool, layers int, reason string) {
	_, registered, layers, reason = ccoreScannerChain(sc)
	return registered, layers, reason
}

// CcoreTestScanExternalScannerAllocs drives a real ccoreExtScanner over sc
// (including a hostExternalScanner wrapping a public gotreesitter.ExternalScanner)
// and returns the steady-state allocations per scan plus the scanned result.
func CcoreTestScanExternalScannerAllocs(t *testing.T, sc ExternalScanner, doc []byte, valid []bool) (ccore.ExtScan, float64) {
	t.Helper()
	a, err := newCcoreExtScanner(sc)
	if err != nil {
		t.Fatalf("newCcoreExtScanner: %v", err)
	}
	defer a.close()
	buf := make([]byte, 32)
	var out ccore.ExtScan
	if !a.hook().Scan(doc, 0, 0, 0, nil, valid, buf, &out) {
		t.Fatal("warmup scan returned false")
	}
	allocs := testing.AllocsPerRun(200, func() {
		if !a.hook().Scan(doc, 0, 0, 0, nil, valid, buf, &out) {
			t.Fatal("steady-state scan returned false")
		}
	})
	return out, allocs
}

// cursorProbe is a scanner hook that finds nothing. It keeps the first cursor that the core gives it.
type cursorProbe struct {
	cursor ccore.ScannerCursor
	called bool
}

func (*cursorProbe) Scan([]byte, int, uint32, uint32, []byte, []bool, []byte, *ccore.ExtScan) bool {
	return false
}

func (p *cursorProbe) ScanIncluded(_ []byte, cursor ccore.ScannerCursor, _ []byte, _ []bool, _ []byte, _ *ccore.ExtScan) bool {
	if !p.called {
		p.cursor, p.called = cursor, true
	}
	return false
}

func (*cursorProbe) Close() bool { return false }

// CcoreTestScanIncludedExternalScannerAllocs captures a real multi-range
// ccore.ScannerCursor from ccore.Parser.ParseIncluded and drives a real
// ccoreExtScanner over lang.externalScanner(), returning the scan result and
// steady-state allocations per scanIncluded call.
func CcoreTestScanIncludedExternalScannerAllocs(t *testing.T, lang *Language, src []byte, ranges []ccore.Range, valid []bool) (ccore.ExtScan, float64) {
	t.Helper()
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
	if tree, _ := cp.ParseIncluded(src, ranges); tree != nil {
		tree.Release()
	}
	if !probe.called {
		t.Fatal("ccore.Parser did not invoke ScanIncluded to supply a ScannerCursor")
	}

	a, err := newCcoreExtScanner(lang.externalScanner())
	if err != nil {
		t.Fatalf("newCcoreExtScanner: %v", err)
	}
	defer a.close()
	buf := make([]byte, 32)
	var out ccore.ExtScan
	if !a.hook().ScanIncluded(src, probe.cursor, nil, valid, buf, &out) {
		t.Fatal("warmup scanIncluded returned false")
	}
	allocs := testing.AllocsPerRun(200, func() {
		if !a.hook().ScanIncluded(src, probe.cursor, nil, valid, buf, &out) {
			t.Fatal("steady-state scanIncluded returned false")
		}
	})
	return out, allocs
}
