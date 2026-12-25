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

	memoryEnvFns     atomic.Pointer[memoryEnv] // read by every parse, so not behind a lock that all parses share
	maxDecompBlobMu  sync.RWMutex
	maxDecompBlobFn  func() int64
	fragmentWrapMu   sync.RWMutex
	fragmentWrappers = map[string]highlightFragmentWrapper{}
)

type highlightFragmentWrapper struct {
	prefix string
	suffix string
	except string // a text that begins with this is not a fragment
}

// memoryEnv reads the environment variables of the two memory limits: MiB, and whether the
// variable is set.
type memoryEnv struct{ budget, ceiling func() (mb int, set bool) }

// RegisterMemoryEnvProviders installs root's live env-var readers from
// parser_config.go so the two os.Getenv calls remain in root parser_config.go.
// Every parse calls each of them once.
func RegisterMemoryEnvProviders(budgetFn, ceilingFn func() (int, bool)) {
	memoryEnvFns.Store(&memoryEnv{budgetFn, ceilingFn})
}

// RegisterMaxDecompressedBlobSize installs a live reader for root's mutable
// MaxDecompressedBlobSize package variable.
func RegisterMaxDecompressedBlobSize(fn func() int64) {
	maxDecompBlobMu.Lock()
	defer maxDecompBlobMu.Unlock()
	maxDecompBlobFn = fn
}

// RegisterHighlightFragmentWrapper registers the text that an embedded piece of code of a
// language needs around it to be a document of its own. The highlighter adds it if the piece
// alone has no highlights, unless the piece begins with except.
func RegisterHighlightFragmentWrapper(langKey, prefix, suffix, except string) {
	if langKey == "" {
		return
	}
	fragmentWrapMu.Lock()
	fragmentWrappers[langKey] = highlightFragmentWrapper{prefix: prefix, suffix: suffix, except: except}
	fragmentWrapMu.Unlock()
}

func lookupHighlightFragmentWrapper(langKey string) (highlightFragmentWrapper, bool) {
	fragmentWrapMu.RLock()
	w, ok := fragmentWrappers[langKey]
	fragmentWrapMu.RUnlock()
	return w, ok
}

func parseMemoryBudgetEnv() (int, bool) {
	if ov := parseMemoryBudgetFloorOverride.Load(); ov != 0 {
		if ov < 0 {
			return 0, false
		}
		return int(ov), false
	}
	if env := memoryEnvFns.Load(); env != nil && env.budget != nil {
		return env.budget()
	}
	return 512, false
}

func parseMemoryHardCeilingEnv() (int, bool) {
	if env := memoryEnvFns.Load(); env != nil && env.ceiling != nil {
		return env.ceiling()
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
	maxDecompBlobMu.RLock()
	fn := maxDecompBlobFn
	maxDecompBlobMu.RUnlock()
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
		ViewsOn:   ccoreSetViewsOn,
		WholeText: ccoreTestWholeText.Swap,
		Local: func(tree any) bool {
			t := unwrapTree(tree)
			if t == nil {
				return false
			}
			o := t.ccoreOwnerOf()
			return o != nil && o.ct != nil && !o.ct.Released() && o.ct.Local()
		},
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
// direct NodeReader walks (not made by hand, not released).
func HasCoreTreeDirectCheck(t *Tree) bool {
	if t == nil {
		return false
	}
	o := t.ccoreOwnerOf()
	return o != nil && o.canUseDirectCore()
}
