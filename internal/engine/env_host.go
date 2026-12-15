package engine

import (
	"io"
	"sync"
	"sync/atomic"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/diag"
)

var (
	parseMemoryBudgetFloorOverride atomic.Int64 // 0=default(512), >0=mb, -1=0

	memoryEnvMu      sync.RWMutex
	memoryBudgetFn   func() (int, bool)
	memoryCeilingFn  func() (int, bool)
	maxDecompBlobFn  func() int64
	fragmentWrapMu   sync.RWMutex
	fragmentWrappers = map[string]highlightFragmentWrapper{}
)

type highlightFragmentWrapper struct {
	prefix string
	suffix string
}

// RegisterMemoryEnvProviders installs root's live env-var readers from
// parser_config.go so the two os.Getenv calls remain in root parser_config.go
// and execute dynamically at each call site.
func RegisterMemoryEnvProviders(budgetFn, ceilingFn func() (int, bool)) {
	memoryEnvMu.Lock()
	defer memoryEnvMu.Unlock()
	memoryBudgetFn = budgetFn
	memoryCeilingFn = ceilingFn
}

// RegisterMaxDecompressedBlobSize installs a live reader for root's mutable
// MaxDecompressedBlobSize package variable.
func RegisterMaxDecompressedBlobSize(fn func() int64) {
	memoryEnvMu.Lock()
	defer memoryEnvMu.Unlock()
	maxDecompBlobFn = fn
}

// RegisterHighlightFragmentWrapper registers an optional snippet wrapper used
// when an injected highlight block parses with zero highlight ranges.
func RegisterHighlightFragmentWrapper(langKey, prefix, suffix string) {
	if langKey == "" {
		return
	}
	fragmentWrapMu.Lock()
	fragmentWrappers[langKey] = highlightFragmentWrapper{prefix: prefix, suffix: suffix}
	fragmentWrapMu.Unlock()
}

func lookupHighlightFragmentWrapper(langKey string) (highlightFragmentWrapper, bool) {
	fragmentWrapMu.RLock()
	w, ok := fragmentWrappers[langKey]
	fragmentWrapMu.RUnlock()
	return w, ok
}

func resetParseEnvConfigCacheForTests() {}

func parseMemoryBudgetEnv() (int, bool) {
	if ov := parseMemoryBudgetFloorOverride.Load(); ov != 0 {
		if ov < 0 {
			return 0, false
		}
		return int(ov), false
	}
	memoryEnvMu.RLock()
	fn := memoryBudgetFn
	memoryEnvMu.RUnlock()
	if fn != nil {
		return fn()
	}
	return 512, false
}

func parseMemoryHardCeilingEnv() (int, bool) {
	memoryEnvMu.RLock()
	fn := memoryCeilingFn
	memoryEnvMu.RUnlock()
	if fn != nil {
		return fn()
	}
	return 2048, false
}

var (
	testMaxDecompBlobMu     sync.RWMutex
	testMaxDecompBlobActive bool
	testMaxDecompBlobValue  int64
)

func setTestMaxDecompressedBlobSizeOverride(active bool, limit int64) (prevActive bool, prevLimit int64) {
	testMaxDecompBlobMu.Lock()
	prevActive, prevLimit = testMaxDecompBlobActive, testMaxDecompBlobValue
	testMaxDecompBlobActive, testMaxDecompBlobValue = active, limit
	testMaxDecompBlobMu.Unlock()
	return prevActive, prevLimit
}

func currentMaxDecompressedBlobSize() int64 {
	testMaxDecompBlobMu.RLock()
	if testMaxDecompBlobActive {
		v := testMaxDecompBlobValue
		testMaxDecompBlobMu.RUnlock()
		return v
	}
	testMaxDecompBlobMu.RUnlock()
	memoryEnvMu.RLock()
	fn := maxDecompBlobFn
	memoryEnvMu.RUnlock()
	if fn != nil {
		return fn()
	}
	return MaxDecompressedBlobSize
}

// BindAdapter returns the internal/ccore/bind.Adapter wired to engine's
// ccore binding functions. Root registers it in init() after wrapping language
// and tree arguments through UnwrapHostLanguage / UnwrapHostTree.
func BindAdapter(unwrapTree func(any) *Tree) bind.Adapter {
	return bind.Adapter{
		Config: func(lang any) (ccore.Config, error) {
			return ccoreBindConfig(UnwrapHostLanguage(lang))
		},
		ConfigHash: func(lang any) ([32]byte, error) {
			return ccoreBindConfigHash(UnwrapHostLanguage(lang))
		},
		CheckTables: func(lang any) (int, int, error) {
			return ccoreBindCheckTables(UnwrapHostLanguage(lang))
		},
		RouteCounters:  ccoreRouteCounters,
		CreatedRecords: ccoreRouteCreatedRecords,
		CompactRecords: func(tree any, w io.Writer) (uint64, uint64) {
			if t := unwrapTree(tree); t != nil {
				return ccoreCompactRecords(t, w)
			}
			return ccoreCompactRecords(tree, w)
		},
		IncrFallbacks: ccoreRouteIncrFallbacks,
		RouteNanos:    ccoreRouteNanos,
		RouteLimits: func(lang any, sourceLen int, softOff bool) (int64, int64, bool) {
			return ccoreRouteLimits(UnwrapHostLanguage(lang), sourceLen, softOff)
		},
		RootOnlyFields: func(lang any) []string {
			return ccoreBindRootOnlyFields(UnwrapHostLanguage(lang))
		},
		ViewsOn:      ccoreSetViewsOn,
		ViewCounters: ccoreViewCounters,
	}
}

// SetParserAmbiguityProfile attaches or detaches an AmbiguityProfile on p.
func SetParserAmbiguityProfile(p *Parser, profile *diag.AmbiguityProfile) {
	if p != nil {
		p.ambiguityProfile = profile
	}
}

// DirectTreeRoot returns the zero-Node ccore.NodeReader, root *Node, and root
// ccore.Node when t can be read directly without interning public *Node headers.
func DirectTreeRoot(t *Tree) (ccore.NodeReader, *Node, ccore.Node, bool) {
	return directCoreTreeRoot(t)
}

// NodeCoreChain extracts the root-to-n ccore.Node chain into buf without
// allocating public *Node headers, returning false if n is not live-core backed.
func NodeCoreChain(n *Node, buf []ccore.Node) ([]ccore.Node, bool) {
	if n == nil || n.value.H == 0 {
		return nil, false
	}
	if n.parent == nil {
		return append(buf[:0], n.value), true
	}
	chain := buf[:0]
	for cur := n; cur != nil; cur = cur.parent {
		if cur.owner != n.owner || cur.value.H == 0 {
			return nil, false
		}
		chain = append(chain, cur.value)
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, true
}

// SameCoreOwnerValue reports whether p shares root's non-nil core owner and has
// a live ccore.Node value, returning that value without interning headers.
func SameCoreOwnerValue(root, p *Node) (ccore.Node, bool) {
	if root == nil || p == nil || root.owner == nil || p.owner != root.owner || p.value.H == 0 {
		return ccore.Node{}, false
	}
	return p.value, true
}

// CoreNodeType returns the grammar type string of n using rd and lang.
func CoreNodeType(rd ccore.NodeReader, n ccore.Node, lang *Language) string {
	return coreNodeType(rd, n, lang)
}

// CoreNodeText returns the source text slice of n.
func CoreNodeText(rd ccore.NodeReader, n ccore.Node, source []byte) string {
	return coreNodeText(rd, n, source)
}

// CoreChildByFieldName returns the first child of n matching fieldName.
func CoreChildByFieldName(rd ccore.NodeReader, n ccore.Node, fieldName string, lang *Language) (ccore.Node, bool) {
	return coreChildByFieldName(rd, n, fieldName, lang)
}

// CoreChildByFieldID returns the first child of n matching fid.
func CoreChildByFieldID(rd ccore.NodeReader, n ccore.Node, fid FieldID) (ccore.Node, bool) {
	return coreChildByFieldID(rd, n, fid)
}

// FirstDescendantByTypeCore returns the first visible descendant of n matching any of types.
func FirstDescendantByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, types ...string) (ccore.Node, bool) {
	return firstDescendantByTypeCore(rd, n, lang, types...)
}

// FirstDescendantTextCore returns the text of the first visible descendant of n matching any of types.
func FirstDescendantTextCore(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte, types ...string) string {
	return firstDescendantTextCore(rd, n, lang, source, types...)
}

// LastDescendantByTypeCore returns the last visible descendant of n matching any of types.
func LastDescendantByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, types ...string) (ccore.Node, bool) {
	return lastDescendantByTypeCore(rd, n, lang, types...)
}

// CollectDescendantsByTypeCore collects all visible descendants of n matching typ.
func CollectDescendantsByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, typ string) []ccore.Node {
	return collectDescendantsByTypeCore(rd, n, lang, typ)
}

// WalkCoreTree walks the visible subtree rooted at root in pre-order.
func WalkCoreTree(rd ccore.NodeReader, root ccore.Node, fn func(ccore.Node) bool) {
	walkCoreTree(rd, root, fn)
}

// UnescapePunctuationSymbolName unescapes punctuation symbol names for query-language symbol matching.
func UnescapePunctuationSymbolName(name string) string {
	return unescapePunctuationSymbolName(name)
}

// NodeChildCountNoMaterialize returns the child count without forcing lazy materialization.
func NodeChildCountNoMaterialize(n *Node) int {
	return nodeChildCountNoMaterialize(n)
}

// NodeChildAtForParentAPI returns child i with parent-API materialization accounting.
func NodeChildAtForParentAPI(n *Node, i int) *Node {
	return nodeChildAtForReason(n, i, materializeForParentAPI)
}

// NodeFieldIDAt returns the FieldID for child i of n.
func NodeFieldIDAt(n *Node, i int) FieldID {
	return nodeFieldIDAt(n, i)
}

// BoundTreeInner returns the underlying *Tree of a *BoundTree.
func BoundTreeInner(bt *BoundTree) *Tree {
	if bt == nil {
		return nil
	}
	return bt.tree
}

// HasCoreTreeDirectCheck reports whether t has a live core tree eligible for
// direct NodeReader walks (non-overlay, non-offset, non-synthetic).
func HasCoreTreeDirectCheck(t *Tree) bool {
	if t == nil {
		return false
	}
	o := t.ccoreOwnerOf()
	return o != nil && o.canUseDirectCore()
}
