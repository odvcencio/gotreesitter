package engine

import (
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// Range is a span of source text. EndByte is the byte after the span, and EndPoint is its position.
type Range struct {
	StartByte  uint32
	EndByte    uint32
	StartPoint Point
	EndPoint   Point
}

type nodeFlags uint16

const (
	nodeFlagNamed nodeFlags = 1 << iota
	nodeFlagExtra
	nodeFlagMissing
	nodeFlagHasError
	nodeFlagDirty
	nodeFlagExternalScannerToken
	nodeFlagHasOffset
)

// Node is a node of a syntax tree. A tree always returns the same pointer for the same node, so
// == compares two nodes.
type Node struct {
	// The layout matters for speed and memory: TestNodeLayoutSizeBudget limits the size.
	_     [0]func()  // preserves value non-comparability while *Node stays comparable
	owner *treeOwner // owning tree backing (nil for zero-value Node)
	// val is what the core says about the node. Tree.Edit leaves H and Start out of date,
	// so read them through core. An edit does not change the other fields.
	val   ccore.Node
	up    uint32 // val.Index of the visible parent; a hand-built node has it in syntheticNode
	edits uint32 // owner.nodeEdits of the edit that val is up to date with; readers load it atomically
	// kids says for each childList where nodeStore.kids holds the place of each child
	// that child returned (no length prefix; allChildren slot 0 is unused because child 0
	// is at val.Index+1). It is 0 as long as child returned none.
	kids [2]atomic.Uint32
}

// core returns n's core node, up to date with every Tree.Edit.
func (n *Node) core() *ccore.Node {
	if atomic.LoadUint32(&n.edits) != n.owner.nodeEdits {
		n.owner.refresh(n)
	}
	return &n.val
}

// treeOffset is what RootNodeWithOffset adds to every place, with C's point_add
// on uint32, which wraps.
type treeOffset struct {
	byteDelta uint32
	point     Point
}

// edit splits an edit of a text into the new place of the tree in it and the edit of the tree,
// which has places from 0. In C the text in front belongs to the first leaf: an edit there marks
// the nodes that begin with that leaf, and the end of an edit across the start of the tree is
// where the tree begins.
func (o treeOffset) edit(e InputEdit) (treeOffset, InputEdit) {
	inTree := func(b *uint32, p *Point) {
		if *b <= o.byteDelta {
			*b, *p = 0, Point{}
		} else {
			*b, *p = *b-o.byteDelta, subtractPointDelta(*p, o.point)
		}
	}
	at, in := o, e
	inTree(&in.StartByte, &in.StartPoint)
	inTree(&in.OldEndByte, &in.OldEndPoint)
	if e.StartByte >= o.byteDelta {
		inTree(&in.NewEndByte, &in.NewEndPoint)
		return at, in
	}
	in.NewEndByte, in.NewEndPoint = 0, Point{}
	at.byteDelta, at.point = e.NewEndByte, e.NewEndPoint
	if e.OldEndByte < o.byteDelta {
		at.byteDelta += o.byteDelta - e.OldEndByte
		at.point = addPointDelta(at.point, subtractPointDelta(o.point, e.OldEndPoint))
	}
	return at, in
}

func (o *treeOffset) applyByte(b uint32) uint32 {
	if o == nil {
		return b
	}
	return b + o.byteDelta
}

func (o *treeOffset) applyPoint(p Point) Point {
	if o == nil {
		return p
	}
	originalRow := p.Row
	p.Row += o.point.Row
	if originalRow == 0 {
		p.Column += o.point.Column
	}
	return p
}

// syntheticNode backs hand-built test nodes created outside the core parser.
type syntheticNode struct {
	parent         *Node
	children       []*Node
	fieldIDs       []FieldID
	cursorFields   []FieldID
	fieldLookup    map[FieldID]*Node
	queryStops     []uint32
	startPoint     Point
	endPoint       Point
	startByte      uint32
	endByte        uint32
	parseState     StateID
	nextParseState StateID
	lang           *Language
	supertype      uint32
	symbol         Symbol
	productionID   uint16
	flags          nodeFlags
	childIndex     int32
}

// treeOwner owns the backing store, occurrence interning cache, lifecycle state,
// and optional offset or synthetic backing for one published public tree.
// Held *Node and *TreeCursor values reference treeOwner, keeping its core tree
// cell reachable until all references drop or Tree.Release runs.
type treeOwner struct {
	ct      *ccore.Tree
	rd      ccore.NodeReader
	tables  *ccore.Tables
	binding *ccoreBinding
	lang    *Language
	root    *Node

	// Core reuse and edit tracking (previously on ccoreArenaState).
	edits       int
	curLen      int64
	budget      int64
	reusedNodes int
	reusedBytes uint64

	offset    *treeOffset
	synthetic *syntheticNode

	mu         sync.Mutex
	nodes      atomic.Pointer[nodeStore] // the nodes below root; nil while there is none
	nodesLocal *nodeStore                // same store as nodes, accessed only while holding mu
	nodeEdits  uint32                    // edits after which the nodes below root were left stale

	released          atomic.Bool
	rootForceHasError atomic.Bool

	broken      bool
	incremental bool
	fromStream  bool
}

func (o *treeOwner) isLiveCore() bool {
	return o != nil && o.synthetic == nil && o.ct != nil && o.rd.S != nil && !o.released.Load()
}

func (o *treeOwner) canUseDirectCore() bool {
	return o.isLiveCore() && o.offset == nil
}

func (o *treeOwner) onlyRoot() bool {
	return o != nil && o.nodes.Load() == nil
}

func (o *treeOwner) release() {
	if o == nil || o.synthetic != nil {
		return
	}
	if !o.released.CompareAndSwap(false, true) {
		return
	}
	o.releaseCore()
	o.mu.Lock()
	if s := o.nodesLocal; s != nil && s.walk != nil {
		s.walk.Clear(maxNodeWalkLevels, 1)
		nodeWalks.Put(s.walk)
		s.walk = nil
	}
	o.nodesLocal = nil
	o.nodes.Store(nil)
	o.root = nil
	o.mu.Unlock()
}

func (o *treeOwner) releaseCore() {
	if o == nil {
		return
	}
	if o.ct != nil {
		o.ct.Release()
		o.ct = nil
	}
	o.rd = ccore.NodeReader{}
}

func (o *treeOwner) valueByteRange(c ccore.Node) (uint32, uint32) {
	sb := c.Start.Bytes()
	eb := o.rd.EndByte(c)
	if o.offset != nil {
		sb = o.offset.applyByte(sb)
		eb = o.offset.applyByte(eb)
	}
	return sb, eb
}

func (o *treeOwner) valueStartPoint(c ccore.Node) Point {
	p := Point{Row: c.Start.Row(), Column: c.Start.Col()}
	if o.offset != nil {
		p = o.offset.applyPoint(p)
	}
	return p
}

func (o *treeOwner) valueEndPoint(c ccore.Node) Point {
	end := o.rd.End(c)
	p := Point{Row: end.Row(), Column: end.Col()}
	if o.offset != nil {
		p = o.offset.applyPoint(p)
	}
	return p
}

func (o *treeOwner) valueRange(c ccore.Node) Range {
	end := o.rd.End(c)
	sb, eb := c.Start.Bytes(), end.Bytes()
	sp := Point{Row: c.Start.Row(), Column: c.Start.Col()}
	ep := Point{Row: end.Row(), Column: end.Col()}
	if o.offset != nil {
		sb = o.offset.applyByte(sb)
		eb = o.offset.applyByte(eb)
		sp = o.offset.applyPoint(sp)
		ep = o.offset.applyPoint(ep)
	}
	return Range{StartByte: sb, EndByte: eb, StartPoint: sp, EndPoint: ep}
}

func newSyntheticOwner(s *syntheticNode) *treeOwner {
	return &treeOwner{synthetic: s, lang: s.lang}
}

func (n *Node) supertypeMask() uint32 {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.supertype
	}
	if !n.owner.isLiveCore() {
		return 0
	}
	return n.core().Mask
}

func (n *Node) setSyntheticFlag(flag nodeFlags, enabled bool) {
	if n == nil {
		return
	}
	if n.owner == nil {
		n.owner = newSyntheticOwner(&syntheticNode{childIndex: -1})
	}
	s := n.owner.synthetic
	if s == nil {
		return
	}
	if enabled {
		s.flags |= flag
	} else {
		s.flags &^= flag
	}
}

func (n *Node) setExtra(v bool)   { n.setSyntheticFlag(nodeFlagExtra, v) }
func (n *Node) setMissing(v bool) { n.setSyntheticFlag(nodeFlagMissing, v) }
func (n *Node) setHasError(v bool) {
	if n != nil && n.owner != nil && n.owner.synthetic == nil {
		if n == n.owner.root {
			n.owner.rootForceHasError.Store(v)
		}
		return
	}
	n.setSyntheticFlag(nodeFlagHasError, v)
}
func (n *Node) setDirty(v bool) { n.setSyntheticFlag(nodeFlagDirty, v) }

// nodeParentLink returns the parent of a hand-built node, and the node's index
// there if it is known.
func nodeParentLink(n *Node) (*Node, int, bool) {
	s := n.owner.synthetic
	if s.parent == nil {
		return nil, -1, false
	}
	return s.parent, int(s.childIndex), s.childIndex >= 0
}

type materializeReason uint8

const (
	materializeForParentAPI materializeReason = iota
	materializeForQuery
	materializeForCursor
	materializeForEdit
)

func nodeChildCountNoMaterialize(n *Node) int { return n.ChildCount() }

func nodeChildAtForReason(n *Node, i int, _ materializeReason) *Node {
	return n.Child(i)
}

func nodeFieldIDAt(n *Node, i int) FieldID {
	if n == nil || n.owner == nil || i < 0 {
		return 0
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		if i >= len(s.fieldIDs) {
			return 0
		}
		return s.fieldIDs[i]
	}
	if !o.isLiveCore() {
		return 0
	}
	c := *n.core()
	if c.H == 0 || uint64(i) >= 1<<32 {
		return 0
	}
	if kid := n.kid(c, uint32(i), allChildren); kid != nil {
		return FieldID(kid.val.Field)
	}
	k, ok := o.rd.Child(c, uint32(i))
	if !ok {
		return 0
	}
	return FieldID(k.Field)
}

// ParseStopReason reports why parsing terminated.
type ParseStopReason string

const (
	ParseStopNone           ParseStopReason = "none"
	ParseStopAccepted       ParseStopReason = "accepted"
	ParseStopAcceptedPrefix ParseStopReason = "accepted_prefix"
	ParseStopTokenSourceEOF ParseStopReason = "token_source_eof"
	ParseStopTimeout        ParseStopReason = "timeout"
	ParseStopCancelled      ParseStopReason = "cancelled"
	ParseStopIterationLimit ParseStopReason = "iteration_limit"
	ParseStopNodeLimit      ParseStopReason = "node_limit"
	ParseStopMemoryBudget   ParseStopReason = "memory_budget"
)

// ParseRuntime tells how a parse went: why it ended, what it read, and how much work it was.
// If the parser gives an incremental parse up and parses the whole text again, the counts are those
// of both.
type ParseRuntime struct {
	// StopReason is why the parse ended. ParseStopAccepted is the normal end.
	StopReason ParseStopReason
	// IncrementalOldTreeReuseRoute reports whether the parse could take nodes from an old tree.
	IncrementalOldTreeReuseRoute bool
	// SourceLen is the length of the source in bytes.
	SourceLen uint32
	// ExpectedEOFByte is where the text ends for the parser: SourceLen, or the end of the last
	// included range.
	ExpectedEOFByte uint32
	// RootEndByte is where the root node ends.
	RootEndByte uint32
	// Truncated reports whether the root node ends before ExpectedEOFByte and leaves out more than
	// white space.
	Truncated bool
	// TokenSourceEOFEarly reports whether a TokenSource ended before ExpectedEOFByte.
	TokenSourceEOFEarly bool
	// TokensConsumed is the number of tokens that were read. The tokens of a node from an old tree
	// are not read again.
	TokensConsumed uint64
	// LastTokenEndByte, LastTokenSymbol and LastTokenWasEOF describe the last token of a
	// TokenSource. They stay zero in a parse without one.
	LastTokenEndByte uint32
	LastTokenSymbol  Symbol
	LastTokenWasEOF  bool
	// IterationLimit and NodeLimit are the limits set with Parser.SetParseWorkLimits, or 0.
	IterationLimit int
	NodeLimit      int
	// MemoryBudgetBytes is the memory budget of the parse, or 0 without one.
	MemoryBudgetBytes int64
	// MemoryBudgetStopSource tells which limit ended a parse with ParseStopMemoryBudget: "arena" is
	// the budget, "hard_ceiling" the limit for the growth of the process heap.
	MemoryBudgetStopSource string
	// RuntimeHeapGrowthBytes and RuntimeSysGrowthBytes tell how much the heap of the process, and
	// the memory it got from the system, had grown when the hard ceiling ended the parse.
	RuntimeHeapGrowthBytes uint64
	RuntimeSysGrowthBytes  uint64
	// Iterations is the number of steps of the parser: one for each token and each stack that takes
	// it. With an IterationLimit or a NodeLimit it counts the reductions too.
	Iterations int
	// NodesAllocated is the number of nodes that the parse made, also hidden ones and ones that it
	// dropped again. Most short tokens need no node of their own. NodeLimit limits it.
	NodesAllocated int
	// ArenaBytesAllocated is the memory that counts against MemoryBudgetBytes: the old tree, the
	// buffers of the parser, and what the parse allocated. It is 0 when nothing limits the parse.
	ArenaBytesAllocated int64
	// MaxStacksSeen is the largest number of parse stacks that were alive at the same time. A parse
	// has more than one where the grammar is ambiguous or the text has an error.
	MaxStacksSeen int
	// SingleStackTokens and MultiStackTokens split TokensConsumed: tokens read with one stack alive,
	// and with more than one.
	SingleStackTokens uint64
	MultiStackTokens  uint64
	// MultiStackIterations is the part of Iterations with more than one stack alive.
	MultiStackIterations int
}

var parseRuntimePool = sync.Pool{
	New: func() any {
		return &ParseRuntime{StopReason: ParseStopNone}
	},
}

var parseRuntimeNone = ParseRuntime{StopReason: ParseStopNone}

func acquireParseRuntime() *ParseRuntime {
	rt := parseRuntimePool.Get().(*ParseRuntime)
	*rt = ParseRuntime{StopReason: ParseStopNone}
	return rt
}

func releaseParseRuntime(rt *ParseRuntime) {
	if rt == nil || rt == &parseRuntimeNone {
		return
	}
	*rt = ParseRuntime{}
	parseRuntimePool.Put(rt)
}

// Summary returns the runtime counters as one line of space-separated
// key=value fields: truncated, stopReason, tokenEOFEarly, tokens, lastTokenEnd,
// expectedEOF, lastTokenSymbol, lastTokenEOF, iterations (used/limit), nodes
// (allocated/limit), arena (allocated bytes/memory budget) and maxStacks. When
// MemoryBudgetStopSource is set, it appends memoryBudgetStop={source=...
// heapGrowth=... sysGrowth=...}. An empty StopReason prints as ParseStopNone.
func (rt ParseRuntime) Summary() string {
	stopReason := rt.StopReason
	if stopReason == "" {
		stopReason = ParseStopNone
	}
	s := fmt.Sprintf(
		"truncated=%v stopReason=%s tokenEOFEarly=%v tokens=%d lastTokenEnd=%d expectedEOF=%d lastTokenSymbol=%d lastTokenEOF=%v iterations=%d/%d nodes=%d/%d arena=%d/%d maxStacks=%d",
		rt.Truncated, stopReason, rt.TokenSourceEOFEarly, rt.TokensConsumed,
		rt.LastTokenEndByte, rt.ExpectedEOFByte, rt.LastTokenSymbol, rt.LastTokenWasEOF,
		rt.Iterations, rt.IterationLimit, rt.NodesAllocated, rt.NodeLimit,
		rt.ArenaBytesAllocated, rt.MemoryBudgetBytes, rt.MaxStacksSeen,
	)
	if rt.MemoryBudgetStopSource != "" {
		s += fmt.Sprintf(
			" memoryBudgetStop={source=%s heapGrowth=%d sysGrowth=%d}",
			rt.MemoryBudgetStopSource,
			rt.RuntimeHeapGrowthBytes,
			rt.RuntimeSysGrowthBytes,
		)
	}
	return s
}

// Symbol returns the symbol of the node's type, as C's ts_node_symbol does (C/node.c:457).
// Nodes with the same Type and the same IsNamed have the same symbol, also if several rules of
// the grammar make them, and Language.SymbolForName finds it. Returns 0 for a nil node.
func (n *Node) Symbol() Symbol {
	sym := n.typeSymbol()
	if sym == 0 || n.owner.lang == nil {
		return sym
	}
	return n.owner.lang.PublicSymbol(sym)
}

// typeSymbol returns the symbol that gives the node its type, before the mapping to the public
// symbol of that type: an alias, or else the grammar symbol.
func (n *Node) typeSymbol() Symbol {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.symbol
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	return Symbol(o.rd.Symbol(*n.core()))
}

// GrammarSymbol returns the symbol of the grammar rule or token that made the node, without
// the alias that can give the node another type. It is C's ts_node_grammar_symbol
// (C/node.c:473). Returns 0 for a nil node.
func (n *Node) GrammarSymbol() Symbol {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.symbol
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	return Symbol(o.rd.GrammarSymbol(*n.core()))
}

// ParseState returns the state of the parser before it read the node, as C's
// ts_node_parse_state does (C/node.c:533). A LookaheadIterator lists the symbols that the
// grammar allows there. The state is 65535 if the tree does not hold it, for example because
// the parser followed several interpretations at that place, and for a nil node.
func (n *Node) ParseState() StateID {
	if n == nil || n.owner == nil {
		return ccoreStateNone
	}
	if s := n.owner.synthetic; s != nil {
		return s.parseState
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return ccoreStateNone
	}
	return StateID(o.rd.ParseState(*n.core()))
}

// NextParseState returns the state of the parser after it read the node, as C's
// ts_node_next_parse_state does (C/node.c:537). A LookaheadIterator lists the symbols that the
// parser can go on with there. The state is 0 for a token that comes after the end of a rule,
// such as the comma behind the first number of a list, because the parser goes on from another
// state than the one before the token. The state is 65535 if ParseState is.
func (n *Node) NextParseState() StateID {
	if n == nil || n.owner == nil {
		return ccoreStateNone
	}
	if s := n.owner.synthetic; s != nil {
		return s.nextParseState
	}
	st := n.ParseState()
	o := n.owner
	if st == ccoreStateNone || o.tables == nil {
		return ccoreStateNone
	}
	return StateID(o.tables.NextState(uint16(st), o.rd.GrammarSymbol(*n.core())))
}

// IsNamed reports whether this is a named node. Returns false for a nil node.
func (n *Node) IsNamed() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagNamed != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	return o.rd.Named(*n.core())
}

// IsExtra reports whether this node was marked as extra syntax.
func (n *Node) IsExtra() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagExtra != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	return o.rd.Extra(*n.core())
}

// IsMissing reports whether this node was inserted by error recovery.
func (n *Node) IsMissing() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagMissing != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	return o.rd.Missing(*n.core())
}

// IsError reports whether this node is an explicit error node.
func (n *Node) IsError() bool {
	return n.typeSymbol() == errorSymbol
}

// HasError reports whether this node or any descendant contains a parse error.
func (n *Node) HasError() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagHasError != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	if n == o.root && o.rootForceHasError.Load() {
		return true
	}
	return o.rd.HasError(*n.core())
}

// HasErrorOrMissing reports whether this node or a descendant contains an
// ERROR or MISSING node.
func (n *Node) HasErrorOrMissing() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if n.HasError() || n.IsError() || n.IsMissing() {
		return true
	}
	o := n.owner
	if o.synthetic == nil {
		if !o.isLiveCore() || n.core().H == 0 {
			return false
		}
		var local [64]ccore.Node
		stack := append(local[:0], *n.core())
		var kidBuf [16]ccore.Node
		for len(stack) > 0 {
			last := len(stack) - 1
			cur := stack[last]
			stack = stack[:last]
			for _, child := range o.rd.Children(cur, kidBuf[:0]) {
				if o.rd.HasError(child) || o.rd.IsError(child) || o.rd.Missing(child) {
					return true
				}
				if o.rd.ChildCount(child) > 0 {
					stack = append(stack, child)
				}
			}
		}
		return false
	}
	var local [64]*Node
	stack := append(local[:0], n)
	for len(stack) > 0 {
		last := len(stack) - 1
		current := stack[last]
		stack = stack[:last]
		if current.owner == nil || current.owner.synthetic == nil {
			continue
		}
		for _, child := range current.owner.synthetic.children {
			if child == nil {
				continue
			}
			if child.HasError() || child.IsError() || child.IsMissing() {
				return true
			}
			stack = append(stack, child)
		}
	}
	return false
}

// HasChanges reports whether this node was marked dirty by Tree.Edit.
func (n *Node) HasChanges() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagDirty != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	return o.rd.HasChanges(*n.core())
}

// StartByte returns the byte offset where this node begins.
func (n *Node) StartByte() uint32 {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.startByte
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	sb := n.core().Start.Bytes()
	if o.offset != nil {
		sb = o.offset.applyByte(sb)
	}
	return sb
}

// EndByte returns the byte offset where this node ends (exclusive).
func (n *Node) EndByte() uint32 {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.endByte
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	eb := o.rd.EndByte(*n.core())
	if o.offset != nil {
		eb = o.offset.applyByte(eb)
	}
	return eb
}

// StartPoint returns the row/column position where this node begins.
func (n *Node) StartPoint() Point {
	if n == nil || n.owner == nil {
		return Point{}
	}
	if s := n.owner.synthetic; s != nil {
		return s.startPoint
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return Point{}
	}
	return o.valueStartPoint(*n.core())
}

// EndPoint returns the row/column position where this node ends.
func (n *Node) EndPoint() Point {
	if n == nil || n.owner == nil {
		return Point{}
	}
	if s := n.owner.synthetic; s != nil {
		return s.endPoint
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return Point{}
	}
	return o.valueEndPoint(*n.core())
}

// Range returns the full span of this node as a Range.
func (n *Node) Range() Range {
	if n == nil || n.owner == nil {
		return Range{}
	}
	if s := n.owner.synthetic; s != nil {
		return Range{
			StartByte:  s.startByte,
			EndByte:    s.endByte,
			StartPoint: s.startPoint,
			EndPoint:   s.endPoint,
		}
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return Range{}
	}
	return o.valueRange(*n.core())
}

// Parent returns this node's parent, or nil if it is the root.
func (n *Node) Parent() *Node {
	if n == nil || n.owner == nil {
		return nil
	}
	if s := n.owner.synthetic; s != nil {
		return s.parent
	}
	if n.val.Index == 0 {
		return nil
	}
	return n.owner.nodeFor(n.up)
}

// ChildCount returns the number of children (both named and anonymous).
func (n *Node) ChildCount() int {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return len(s.children)
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	return int(o.rd.ChildCount(*n.core()))
}

// Child returns the i-th child, or nil if i is out of range.
func (n *Node) Child(i int) *Node {
	if n == nil || n.owner == nil || i < 0 {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		if i >= len(s.children) {
			return nil
		}
		return s.children[i]
	}
	if !o.isLiveCore() {
		return nil
	}
	c := *n.core()
	if c.H == 0 || uint64(i) >= 1<<32 {
		return nil
	}
	return n.child(c, uint32(i), allChildren)
}

// NextSibling returns the next sibling node, or nil when this is the last child
// or has no parent.
func (n *Node) NextSibling() *Node {
	if n == nil || n.owner == nil {
		return nil
	}
	if n.owner.synthetic == nil {
		return n.owner.next(n)
	}
	parent, index, ok := nodeParentLink(n)
	if parent == nil {
		return nil
	}
	childCount := parent.ChildCount()
	if ok && index >= 0 && index < childCount && parent.Child(index) == n {
		if index+1 < childCount {
			return parent.Child(index + 1)
		}
		return nil
	}
	for i := 0; i < childCount; i++ {
		if parent.Child(i) != n {
			continue
		}
		if i+1 < childCount {
			return parent.Child(i + 1)
		}
		return nil
	}
	return nil
}

// PrevSibling returns the previous sibling node, or nil when this is the first
// child or has no parent.
func (n *Node) PrevSibling() *Node {
	if n == nil || n.owner == nil {
		return nil
	}
	if n.owner.synthetic == nil {
		return n.owner.prev(n)
	}
	parent, index, ok := nodeParentLink(n)
	if parent == nil {
		return nil
	}
	childCount := parent.ChildCount()
	if ok && index >= 0 && index < childCount && parent.Child(index) == n {
		if index > 0 {
			return parent.Child(index - 1)
		}
		return nil
	}
	for i := 0; i < childCount; i++ {
		if parent.Child(i) != n {
			continue
		}
		if i > 0 {
			return parent.Child(i - 1)
		}
		return nil
	}
	return nil
}

// NamedChildCount returns the number of named children.
func (n *Node) NamedChildCount() int {
	if n == nil || n.owner == nil {
		return 0
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		count := 0
		for _, child := range s.children {
			if child != nil && child.IsNamed() {
				count++
			}
		}
		return count
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	return int(o.rd.NamedChildCount(*n.core()))
}

// NamedChild returns the i-th named child (skipping anonymous children),
// or nil if i is out of range.
func (n *Node) NamedChild(i int) *Node {
	if n == nil || n.owner == nil || i < 0 {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		count := 0
		for _, child := range s.children {
			if child == nil || !child.IsNamed() {
				continue
			}
			if count == i {
				return child
			}
			count++
		}
		return nil
	}
	if !o.isLiveCore() {
		return nil
	}
	c := *n.core()
	if c.H == 0 || uint64(i) >= 1<<32 {
		return nil
	}
	return n.child(c, uint32(i), namedChildren)
}

// ChildByFieldName returns the first child assigned to the given field name,
// or nil if no child has that field.
func (n *Node) ChildByFieldName(name string, lang *Language) *Node {
	if n == nil || n.owner == nil {
		return nil
	}
	fid, ok := lang.FieldByName(name)
	if !ok {
		return nil
	}
	return n.ChildByFieldID(fid)
}

// ChildByFieldID returns the first child assigned to the field with the given
// number, or nil if no child has that field. Language.FieldByName gives the number.
func (n *Node) ChildByFieldID(fid FieldID) *Node {
	if n == nil || n.owner == nil || fid == 0 {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		if s.fieldLookup != nil {
			if target, present := s.fieldLookup[fid]; present {
				return target
			}
		}
		for i := 0; i < len(s.children) && i < len(s.fieldIDs); i++ {
			if s.fieldIDs[i] == fid {
				return s.children[i]
			}
		}
		return nil
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return nil
	}
	path, found := o.rd.FieldPath(*n.core(), uint16(fid))
	if !found {
		return nil
	}
	cur := n
	for _, idx := range path {
		if cur = cur.Child(int(idx)); cur == nil {
			return nil
		}
	}
	return cur
}

// FieldNameForChild returns the field name assigned to the i-th child,
// or an empty string when no field is assigned.
func (n *Node) FieldNameForChild(i int, lang *Language) string {
	if n == nil || lang == nil || i < 0 || i >= n.ChildCount() {
		return ""
	}
	fid := nodeFieldIDAt(n, i)
	if fid == 0 || int(fid) >= len(lang.fieldNames()) {
		return ""
	}
	return lang.fieldNames()[fid]
}

// Children returns a slice of all children.
func (n *Node) Children() []*Node {
	if n == nil || n.owner == nil {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		return s.children
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return nil
	}
	return o.children(n)
}

// SExpr returns a tree-sitter-style S-expression for this node.
func (n *Node) SExpr(lang *Language) string {
	if n == nil || lang == nil {
		return ""
	}
	if !n.IsNamed() && !n.IsError() {
		return ""
	}
	var b strings.Builder
	b.Grow(sexprGrowHint(n.StartByte(), n.EndByte()))
	if o := n.owner; o != nil && o.synthetic == nil && o.isLiveCore() && n.core().H != 0 {
		sexprWriteCore(o, *n.core(), lang, &b)
		return b.String()
	}
	sexprWriteSynthetic(n, lang, &b)
	return b.String()
}

const sexprGrowCap = 1 << 20 // 1 MiB

func sexprGrowHint(startByte, endByte uint32) int {
	if endByte < startByte {
		return 32
	}
	span := uint64(endByte - startByte)
	hint := span*5 + 32
	if hint > sexprGrowCap {
		return sexprGrowCap
	}
	return int(hint)
}

func symbolTypeName(sym Symbol, lang *Language) string {
	if lang == nil {
		return ""
	}
	if sym == errorSymbol {
		return "ERROR"
	}
	if names := lang.symbolNames(); int(sym) < len(names) {
		return names[sym]
	}
	return ""
}

func sexprWriteCore(o *treeOwner, root ccore.Node, lang *Language, b *strings.Builder) {
	type frame struct {
		node  ccore.Node
		close bool
		space bool
	}
	var stackBuf [64]frame
	stack := append(stackBuf[:0], frame{node: root})
	var kidBuf [16]ccore.Node
	for len(stack) > 0 {
		last := len(stack) - 1
		f := stack[last]
		stack = stack[:last]
		if f.close {
			b.WriteByte(')')
			continue
		}
		if f.space {
			b.WriteByte(' ')
		}
		b.WriteByte('(')
		b.WriteString(symbolTypeName(Symbol(o.rd.Symbol(f.node)), lang))
		stack = append(stack, frame{close: true})
		if o.rd.ChildCount(f.node) == 0 {
			continue
		}
		kids := o.rd.Children(f.node, kidBuf[:0])
		for i := len(kids) - 1; i >= 0; i-- {
			k := kids[i]
			if !o.rd.Named(k) && Symbol(o.rd.Symbol(k)) != errorSymbol {
				continue
			}
			stack = append(stack, frame{node: k, space: true})
		}
	}
}

func sexprWriteSynthetic(n *Node, lang *Language, b *strings.Builder) {
	type frame struct {
		node  *Node
		close bool
		space bool
	}
	var stackBuf [64]frame
	stack := append(stackBuf[:0], frame{node: n})
	for len(stack) > 0 {
		last := len(stack) - 1
		f := stack[last]
		stack = stack[:last]
		if f.close {
			b.WriteByte(')')
			continue
		}
		if f.node == nil || (!f.node.IsNamed() && !f.node.IsError()) {
			continue
		}
		if f.space {
			b.WriteByte(' ')
		}
		b.WriteByte('(')
		b.WriteString(f.node.Type(lang))
		stack = append(stack, frame{close: true})
		count := f.node.ChildCount()
		for i := count - 1; i >= 0; i-- {
			child := f.node.Child(i)
			if child == nil || (!child.IsNamed() && !child.IsError()) {
				continue
			}
			stack = append(stack, frame{node: child, space: true})
		}
	}
}

// Text returns the source text covered by this node.
func (n *Node) Text(source []byte) string {
	if n == nil {
		return ""
	}
	startByte, endByte := n.StartByte(), n.EndByte()
	if endByte < startByte || uint64(endByte) > uint64(len(source)) {
		return ""
	}
	return string(source[int(startByte):int(endByte)])
}

// Type returns the node's type name from the language.
func (n *Node) Type(lang *Language) string {
	if n == nil || lang == nil {
		return ""
	}
	return symbolTypeName(n.typeSymbol(), lang)
}

func pointLessThan(a, b Point) bool {
	if a.Row != b.Row {
		return a.Row < b.Row
	}
	return a.Column < b.Column
}

// nodePlace is the range that a lookup is for: two bytes, or two points as pointKey
// gives them.
type nodePlace struct {
	start, end uint64
	points     bool
}

func bytePlace(start, end uint32) nodePlace {
	return nodePlace{start: uint64(start), end: uint64(end)}
}

func pointPlace(start, end Point) nodePlace {
	return nodePlace{start: pointKey(start), end: pointKey(end), points: true}
}

// pointKey maps points to numbers in the same order.
func pointKey(p Point) uint64 { return uint64(p.Row)<<32 | uint64(p.Column) }

// side says where a child that goes from start to end lies: before the range (-1), after
// it (1), or so that the lookup goes into the child (0). See C/node.c:374-386 and :420-434.
func (p nodePlace) side(start, end uint64) int {
	switch {
	case end < p.end, end < p.start, end == p.start && start != end:
		return -1
	case p.start < start:
		return 1
	}
	return 0
}

// descendantAt is C ts_node__descendant_for_byte_range (C/node.c:353) and
// ts_node__descendant_for_point_range (:399).
func (n *Node) descendantAt(place nodePlace, namedOnly bool) *Node {
	if n == nil || place.end < place.start {
		return nil
	}
	found := n
	if o := n.owner; o != nil && o.synthetic == nil && o.isLiveCore() && n.core().H != 0 {
		var pathBuf [32]ccore.Node
		path := o.rd.Descend(*n.core(), !namedOnly, func(start, end ccore.Length) int {
			if place.points {
				return place.side(pointKey(o.offset.applyPoint(Point{Row: start.Row(), Column: start.Col()})),
					pointKey(o.offset.applyPoint(Point{Row: end.Row(), Column: end.Col()})))
			}
			return place.side(uint64(o.offset.applyByte(start.Bytes())), uint64(o.offset.applyByte(end.Bytes())))
		}, pathBuf[:0])
		switch last := len(path) - 1; last {
		case -1:
			return n
		case 0:
			return o.nodeOf(&path[0], n.val.Index)
		default:
			return o.nodeOf(&path[last], path[last-1].Index)
		}
	}
	// A tree made by hand has no core nodes to go through.
	for node, i := n, 0; i < node.ChildCount(); i++ {
		child := node.Child(i)
		if child == nil {
			continue
		}
		start, end := uint64(child.StartByte()), uint64(child.EndByte())
		if place.points {
			start, end = pointKey(child.StartPoint()), pointKey(child.EndPoint())
		}
		where := place.side(start, end)
		if where > 0 {
			break
		}
		if where == 0 {
			if !namedOnly || child.IsNamed() {
				found = child
			}
			node, i = child, -1
		}
	}
	return found
}

// nodeAtByte returns the smallest node from n down that contains the byte. At the end of n
// there is no byte, so it returns the last node that ends there.
func (n *Node) nodeAtByte(offset uint32, namedOnly bool) *Node {
	if n == nil || offset < n.StartByte() || offset > n.EndByte() {
		return nil
	}
	if offset == n.EndByte() {
		return n.lastNodeTo(offset, namedOnly)
	}
	found := n.descendantAt(bytePlace(offset, offset+1), namedOnly)
	if namedOnly && !found.IsNamed() {
		return nil // C returns n in this case
	}
	return found
}

// lastNodeTo returns the last node, from n down, that ends at the byte where n ends.
func (n *Node) lastNodeTo(end uint32, namedOnly bool) *Node {
	for i := n.ChildCount() - 1; i >= 0; i-- {
		child := n.Child(i)
		if child == nil || child.EndByte() < end {
			break
		}
		if found := child.lastNodeTo(end, namedOnly); found != nil {
			return found
		}
	}
	if namedOnly && !n.IsNamed() {
		return nil
	}
	return n
}

// DescendantForByteRange returns the smallest descendant covering [startByte, endByte], as
// C's ts_node_descendant_for_byte_range does. For an empty range that can be a larger node
// than the one NodeAtByte returns.
func (n *Node) DescendantForByteRange(startByte, endByte uint32) *Node {
	return n.descendantAt(bytePlace(startByte, endByte), false)
}

// NodeAtByte returns the smallest descendant that contains byteOffset.
func (n *Node) NodeAtByte(byteOffset uint32) *Node {
	return n.nodeAtByte(byteOffset, false)
}

// NamedDescendantForByteRange is like DescendantForByteRange for named nodes.
func (n *Node) NamedDescendantForByteRange(startByte, endByte uint32) *Node {
	return n.descendantAt(bytePlace(startByte, endByte), true)
}

// NamedNodeAtByte returns the smallest named descendant that contains byteOffset.
func (n *Node) NamedNodeAtByte(byteOffset uint32) *Node {
	return n.nodeAtByte(byteOffset, true)
}

// DescendantForPointRange is like DescendantForByteRange for the range [startPoint, endPoint].
func (n *Node) DescendantForPointRange(startPoint, endPoint Point) *Node {
	return n.descendantAt(pointPlace(startPoint, endPoint), false)
}

// NamedDescendantForPointRange is like DescendantForPointRange for named nodes.
func (n *Node) NamedDescendantForPointRange(startPoint, endPoint Point) *Node {
	return n.descendantAt(pointPlace(startPoint, endPoint), true)
}

func newSyntheticLeafNode(sym Symbol, named bool, startByte, endByte uint32, startPoint, endPoint Point) *Node {
	s := &syntheticNode{
		symbol:     sym,
		startByte:  startByte,
		endByte:    endByte,
		startPoint: startPoint,
		endPoint:   endPoint,
		childIndex: -1,
	}
	if named {
		s.flags |= nodeFlagNamed
	}
	if sym == errorSymbol {
		s.flags |= nodeFlagHasError
	}
	return &Node{owner: newSyntheticOwner(s)}
}

func newSyntheticParentNode(sym Symbol, named bool, children []*Node, fieldIDs []FieldID, productionID uint16) *Node {
	if len(children) > 0 {
		hasNil := false
		for _, c := range children {
			if c == nil {
				hasNil = true
				break
			}
		}
		if hasNil {
			filtered := make([]*Node, 0, len(children))
			var filteredFields []FieldID
			if len(fieldIDs) > 0 {
				filteredFields = make([]FieldID, 0, len(fieldIDs))
			}
			for i, c := range children {
				if c == nil {
					continue
				}
				filtered = append(filtered, c)
				if i < len(fieldIDs) {
					filteredFields = append(filteredFields, fieldIDs[i])
				}
			}
			children = filtered
			fieldIDs = filteredFields
		}
	}
	s := &syntheticNode{
		symbol:       sym,
		productionID: productionID,
		children:     children,
		fieldIDs:     fieldIDs,
		childIndex:   -1,
	}
	if named {
		s.flags |= nodeFlagNamed
	}
	if sym == errorSymbol {
		s.flags |= nodeFlagHasError
	}
	n := &Node{owner: newSyntheticOwner(s)}
	if len(children) > 0 {
		s.startByte = children[0].StartByte()
		s.startPoint = children[0].StartPoint()
		s.endByte = children[len(children)-1].EndByte()
		s.endPoint = children[len(children)-1].EndPoint()
		for i, c := range children {
			c.val.Ordinal = uint32(i)
			if c.owner != nil && c.owner.synthetic != nil {
				c.owner.synthetic.parent = n
				c.owner.synthetic.childIndex = int32(i)
			}
			if c.HasError() || c.IsError() {
				s.flags |= nodeFlagHasError
			}
			if cs := c.StartByte(); cs < s.startByte {
				s.startByte = cs
				s.startPoint = c.StartPoint()
			}
			if ce := c.EndByte(); ce > s.endByte {
				s.endByte = ce
				s.endPoint = c.EndPoint()
			}
		}
	}
	return n
}

// Tree holds a complete syntax tree along with its source text and language.
// Tree is safe for concurrent reads after construction. Edit and Release are
// not safe for concurrent use.
type Tree struct {
	root           *Node
	owner          *treeOwner
	language       *Language
	parseRuntime   *ParseRuntime
	utf16Map       *utf16SourceMap
	source         []byte
	edits          []InputEdit
	includedRanges []Range
	// extraHandles counts logical handles from unchanged incremental
	// results sharing this tree; accessed atomically (see
	// retainUnchangedIncrementalResult). Saturation is 65535.
	extraHandles   uint32
	sourceEncoding InputEncoding
	released       bool
}

const maxRetainedTreeEditCap = 8
const maxTreeExtraHandles = 65535

func markPublishedRootError(root *Node) {
	if root == nil || !root.IsError() {
		return
	}
	if o := root.owner; o != nil {
		if o.synthetic != nil {
			if o.synthetic.flags&nodeFlagHasError == 0 {
				o.synthetic.flags |= nodeFlagHasError
			}
		} else if root == o.root && !o.rootForceHasError.Load() && (!o.isLiveCore() || !o.rd.HasError(*root.core())) {
			o.rootForceHasError.Store(true)
		}
	}
}

// NewTree creates a new Tree.
//
// Deprecated: NewTree wraps a hand-built pointer tree. Parse source with a Parser to get a Tree instead.
func NewTree(root *Node, source []byte, lang *Language) *Tree {
	markPublishedRootError(root)
	return &Tree{
		root:           root,
		source:         source,
		sourceEncoding: InputEncodingUTF8,
		language:       lang,
		parseRuntime:   acquireParseRuntime(),
	}
}

func reusableTreeEditScratch(edits []InputEdit) []InputEdit {
	if cap(edits) == 0 || cap(edits) > maxRetainedTreeEditCap {
		return nil
	}
	return edits[:0]
}

// Release releases core storage owned by this tree.
// After Release, the tree should be treated as invalid and not reused.
func (t *Tree) Release() {
	if t == nil || t.released {
		return
	}
	// Drop one logical handle at a time without racing concurrent
	// retains; a saturated count is never decremented.
	for {
		handles := atomic.LoadUint32(&t.extraHandles)
		if handles == 0 {
			break
		}
		if handles >= maxTreeExtraHandles {
			return
		}
		if atomic.CompareAndSwapUint32(&t.extraHandles, handles, handles-1) {
			return
		}
	}
	t.released = true
	edits := reusableTreeEditScratch(t.edits)
	if t.owner != nil {
		t.owner.release()
		t.owner = nil
	}
	t.root = nil
	t.source = nil
	t.sourceEncoding = InputEncodingUTF8
	// Drop only this tree's pointer: the map's current-document state
	// belongs to other trees sharing the map and must not be cleared.
	t.utf16Map = nil
	t.language = nil
	t.edits = edits
	if rt := t.parseRuntime; rt != nil {
		t.parseRuntime = nil
		releaseParseRuntime(rt)
	}
	t.includedRanges = nil
}

func (t *Tree) retainUnchangedIncrementalResult() *Tree {
	if t == nil {
		return t
	}
	// Concurrent unchanged results retain the same tree; CAS so no
	// increment is lost, stopping at saturation. Release is not called
	// concurrently with retain (see the Tree contract).
	for !t.released {
		handles := atomic.LoadUint32(&t.extraHandles)
		if handles >= maxTreeExtraHandles {
			break
		}
		if atomic.CompareAndSwapUint32(&t.extraHandles, handles, handles+1) {
			break
		}
	}
	return t
}

// RootNode returns the tree's root node. Returns nil for a nil tree.
func (t *Tree) RootNode() *Node {
	if t == nil {
		return nil
	}
	return t.root
}

// RootNodeWithOffset returns a copy of the root node with all spans shifted by
// the provided byte and point offsets.
func (t *Tree) RootNodeWithOffset(offsetBytes uint32, offsetExtent Point) *Node {
	if t == nil || t.root == nil {
		return nil
	}
	if offsetBytes == 0 && offsetExtent == (Point{}) {
		return t.root
	}
	offset := &treeOffset{byteDelta: offsetBytes, point: offsetExtent}
	if t.owner == nil {
		return cloneSyntheticSubtree(t.root, offset)
	}
	o := t.owner.copy()
	if o == nil {
		return nil
	}
	if first := o.offset; first != nil {
		offset.byteDelta, offset.point = first.byteDelta+offsetBytes, offset.applyPoint(first.point)
	}
	o.offset = offset
	o.broken = true // the places in the core tree are not those in the text, so no parse can use it
	ccoreViewConversions[ccoreViewConvOffsetRoot].Add(1)
	return o.root
}

// copy returns an owner of the same core tree with nodes of its own. It returns nil if the
// tree is released.
func (o *treeOwner) copy() *treeOwner {
	if !o.isLiveCore() {
		return nil
	}
	ct := o.ct.Copy()
	if ct == nil {
		return nil
	}
	c := &treeOwner{
		ct:         ct,
		rd:         ccore.NewNodeReader(ct.Reader(), o.rd.T),
		tables:     o.tables,
		binding:    o.binding,
		lang:       o.lang,
		edits:      o.edits,
		curLen:     o.curLen,
		budget:     o.budget,
		offset:     o.offset,
		broken:     o.broken,
		fromStream: o.fromStream,
	}
	c.rootForceHasError.Store(o.rootForceHasError.Load())
	c.root = &Node{owner: c, val: c.rd.RootNode(ct.Root())}
	markPublishedRootError(c.root)
	return c
}

func cloneSyntheticSubtree(root *Node, off *treeOffset) *Node {
	if root == nil {
		return nil
	}
	var oldToNew map[*Node]*Node
	type lookupPair struct {
		src map[FieldID]*Node
		dst *syntheticNode
	}
	var pendingLookups []lookupPair
	cloneOne := func(src *Node) *Node {
		s := &syntheticNode{childIndex: -1}
		if src.owner != nil && src.owner.synthetic != nil {
			*s = *src.owner.synthetic
			s.children = nil
			s.fieldLookup = nil
			if len(src.owner.synthetic.fieldIDs) > 0 {
				s.fieldIDs = append([]FieldID(nil), src.owner.synthetic.fieldIDs...)
			}
			if len(src.owner.synthetic.cursorFields) > 0 {
				s.cursorFields = append([]FieldID(nil), src.owner.synthetic.cursorFields...)
			}
			if len(src.owner.synthetic.queryStops) > 0 {
				s.queryStops = append([]uint32(nil), src.owner.synthetic.queryStops...)
			}
			if len(src.owner.synthetic.fieldLookup) > 0 {
				pendingLookups = append(pendingLookups, lookupPair{src: src.owner.synthetic.fieldLookup, dst: s})
			}
			s.childIndex = -1
		}
		if off != nil {
			s.startByte = off.applyByte(s.startByte)
			s.endByte = off.applyByte(s.endByte)
			s.startPoint = off.applyPoint(s.startPoint)
			s.endPoint = off.applyPoint(s.endPoint)
			s.flags |= nodeFlagHasOffset
		}
		nw := &Node{owner: newSyntheticOwner(s)}
		if len(pendingLookups) > 0 || (src.owner != nil && src.owner.synthetic != nil && len(src.owner.synthetic.fieldLookup) > 0) {
			if oldToNew == nil {
				oldToNew = make(map[*Node]*Node, 16)
			}
			oldToNew[src] = nw
		}
		return nw
	}
	type pair struct{ old, nw *Node }
	newRoot := cloneOne(root)
	stack := []pair{{old: root, nw: newRoot}}
	for len(stack) > 0 {
		last := len(stack) - 1
		p := stack[last]
		stack = stack[:last]
		if oldToNew != nil {
			oldToNew[p.old] = p.nw
		}
		var oldKids []*Node
		if p.old.owner != nil && p.old.owner.synthetic != nil {
			oldKids = p.old.owner.synthetic.children
		}
		if len(oldKids) == 0 {
			continue
		}
		kids := make([]*Node, len(oldKids))
		p.nw.owner.synthetic.children = kids
		for i, oc := range oldKids {
			if oc == nil {
				continue
			}
			nc := cloneOne(oc)
			nc.owner.synthetic.parent = p.nw
			nc.val.Ordinal = uint32(i)
			nc.owner.synthetic.childIndex = int32(i)
			kids[i] = nc
			stack = append(stack, pair{old: oc, nw: nc})
		}
	}
	if len(pendingLookups) > 0 {
		// Ensure every node is mapped even if pendingLookups became non-empty mid-walk.
		if len(oldToNew) == 0 {
			oldToNew = make(map[*Node]*Node, 16)
		}
		if _, ok := oldToNew[root]; !ok {
			remapStack := []pair{{old: root, nw: newRoot}}
			for len(remapStack) > 0 {
				last := len(remapStack) - 1
				p := remapStack[last]
				remapStack = remapStack[:last]
				oldToNew[p.old] = p.nw
				if p.old.owner != nil && p.old.owner.synthetic != nil && p.nw.owner != nil && p.nw.owner.synthetic != nil {
					okids := p.old.owner.synthetic.children
					nkids := p.nw.owner.synthetic.children
					for i := 0; i < len(okids) && i < len(nkids); i++ {
						if okids[i] != nil && nkids[i] != nil {
							remapStack = append(remapStack, pair{old: okids[i], nw: nkids[i]})
						}
					}
				}
			}
		}
		for _, lp := range pendingLookups {
			m := make(map[FieldID]*Node, len(lp.src))
			for fid, target := range lp.src {
				if target == nil {
					m[fid] = nil
				} else if mapped, ok := oldToNew[target]; ok {
					m[fid] = mapped
				}
			}
			lp.dst.fieldLookup = m
		}
	}
	return newRoot
}

// Source returns the original source text. Returns nil for a nil tree.
func (t *Tree) Source() []byte {
	if t == nil {
		return nil
	}
	return t.source
}

// SourceEncoding returns the encoding used by the caller that produced this tree.
func (t *Tree) SourceEncoding() InputEncoding {
	if t == nil {
		return InputEncodingUTF8
	}
	return t.sourceEncoding
}

// SourceUTF16 returns the original UTF-16 source for trees produced by ParseUTF16.
func (t *Tree) SourceUTF16() []uint16 {
	if t == nil || t.sourceEncoding != InputEncodingUTF16 || t.utf16Map == nil {
		return nil
	}
	return t.utf16Map.source
}

// UTF16OffsetForByte converts a parser UTF-8 byte offset to a UTF-16 code-unit offset.
func (t *Tree) UTF16OffsetForByte(offset uint32) (uint32, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return 0, false
	}
	return sourceMap.byteToUTF16Unit(offset)
}

// UTF8ByteForUTF16Offset converts a UTF-16 code-unit offset to a UTF-8 byte offset.
func (t *Tree) UTF8ByteForUTF16Offset(offset uint32) (uint32, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return 0, false
	}
	return sourceMap.utf16UnitToByte(offset)
}

// UTF16PointForByte converts a parser UTF-8 byte offset to a UTF-16 point.
func (t *Tree) UTF16PointForByte(offset uint32) (Point, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return Point{}, false
	}
	return sourceMap.pointForByte(offset)
}

// UTF16RangeForNode returns a node range in UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForNode(n *Node) (UTF16Range, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return UTF16Range{}, false
	}
	return sourceMap.rangeForNode(n)
}

// UTF16RangeForByteRange converts a canonical UTF-8 byte range into UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForByteRange(startByte, endByte uint32) (UTF16Range, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return UTF16Range{}, false
	}
	return sourceMap.rangeForByteRange(startByte, endByte)
}

// UTF16RangeForRange converts a canonical UTF-8 Range into UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForRange(r Range) (UTF16Range, bool) {
	return t.UTF16RangeForByteRange(r.StartByte, r.EndByte)
}

func (t *Tree) descendantForUTF16Range(startCodeUnit, endCodeUnit uint32, namedOnly bool) *Node {
	if t == nil || t.root == nil || endCodeUnit < startCodeUnit {
		return nil
	}
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return nil
	}
	startByte, ok := sourceMap.utf16UnitToByte(startCodeUnit)
	if !ok {
		return nil
	}
	endByte, ok := sourceMap.utf16UnitToByte(endCodeUnit)
	if !ok {
		return nil
	}
	return t.root.descendantAt(bytePlace(startByte, endByte), namedOnly)
}

// DescendantForUTF16Range returns the smallest descendant covering the UTF-16 range.
func (t *Tree) DescendantForUTF16Range(startCodeUnit, endCodeUnit uint32) *Node {
	return t.descendantForUTF16Range(startCodeUnit, endCodeUnit, false)
}

// NamedDescendantForUTF16Range returns the smallest named descendant covering the UTF-16 range.
func (t *Tree) NamedDescendantForUTF16Range(startCodeUnit, endCodeUnit uint32) *Node {
	return t.descendantForUTF16Range(startCodeUnit, endCodeUnit, true)
}

// UTF16SourceForNode returns the original UTF-16 code units covered by n.
// It slices only a flat source stored on the current-document map: a
// layered map published by EditUTF16 retains no flat source (only its
// base and inserted segment), so it fails closed instead of slicing
// the pre-edit source with post-edit coordinates.
func (t *Tree) UTF16SourceForNode(n *Node) ([]uint16, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil || t.sourceEncoding != InputEncodingUTF16 || sourceMap.isLayered() {
		return nil, false
	}
	rng, ok := sourceMap.rangeForNode(n)
	if !ok || rng.EndCodeUnit < rng.StartCodeUnit {
		return nil, false
	}
	source := sourceMap.source
	if uint64(rng.EndCodeUnit) > uint64(len(source)) {
		return nil, false
	}
	return source[int(rng.StartCodeUnit):int(rng.EndCodeUnit)], true
}

// Language returns the language used to parse this tree.
func (t *Tree) Language() *Language {
	if t == nil {
		return nil
	}
	return t.language
}

// WriteDOT writes a DOT graph representation of this tree to w.
func (t *Tree) WriteDOT(w io.Writer, lang *Language) error {
	if w == nil {
		return fmt.Errorf("tree: nil writer")
	}
	if t == nil || t.root == nil {
		_, err := io.WriteString(w, "digraph gotreesitter {\n}\n")
		return err
	}

	type dotItem struct {
		node *Node
		id   int
	}

	if _, err := io.WriteString(w, "digraph gotreesitter {\n"); err != nil {
		return err
	}

	nextID := 1
	stack := []dotItem{{node: t.root, id: 0}}
	for len(stack) > 0 {
		last := len(stack) - 1
		item := stack[last]
		stack = stack[:last]
		n := item.node
		if n == nil {
			continue
		}

		label := fmt.Sprintf("%s [%d,%d)", n.Type(lang), n.StartByte(), n.EndByte())
		if _, err := fmt.Fprintf(w, "  n%d [label=%q];\n", item.id, label); err != nil {
			return err
		}

		childCount := n.ChildCount()
		for i := 0; i < childCount; i++ {
			child := n.Child(i)
			if child == nil {
				continue
			}
			childID := nextID
			nextID++
			if _, err := fmt.Fprintf(w, "  n%d -> n%d;\n", item.id, childID); err != nil {
				return err
			}
			stack = append(stack, dotItem{node: child, id: childID})
		}
	}

	_, err := io.WriteString(w, "}\n")
	return err
}

// DOT returns a DOT graph representation of this tree.
func (t *Tree) DOT(lang *Language) string {
	var b strings.Builder
	_ = t.WriteDOT(&b, lang)
	return b.String()
}

// Copy returns an independent copy of this tree.
func (t *Tree) Copy() *Tree {
	if t == nil {
		return nil
	}
	root, owner := t.root, t.owner
	switch {
	case owner != nil:
		if owner = owner.copy(); owner == nil {
			return nil
		}
		root = owner.root
		ccoreViewTrees.Add(1)
		ccoreCount(&ccoreViewsMade, 1)
	case root != nil:
		root = cloneSyntheticSubtree(root, nil)
	}
	out := &Tree{
		root:           root,
		owner:          owner,
		source:         t.source,
		sourceEncoding: t.sourceEncoding,
		language:       t.language,
		parseRuntime:   acquireParseRuntime(),
		edits:          slices.Clone(t.edits),
	}
	*out.parseRuntime = *t.rawParseRuntime()
	out.setIncludedRanges(t.includedRanges)
	if t.utf16Map != nil {
		// The copy shares the coordinates, which nobody writes, and has its own record of
		// which are current. So an edit of one tree leaves the other alone.
		holder := *t.utf16Map
		holder.currentPrivate = true
		out.utf16Map = &holder
	}
	return out
}

// ParseStopReason reports why parsing terminated.
func (t *Tree) ParseStopReason() ParseStopReason {
	if t == nil {
		return ParseStopNone
	}
	return t.rawParseStopReason()
}

// NodeAtByte returns the smallest root descendant that contains byteOffset.
func (t *Tree) NodeAtByte(byteOffset uint32) *Node {
	if t == nil {
		return nil
	}
	return t.RootNode().NodeAtByte(byteOffset)
}

// NamedNodeAtByte returns the smallest named root descendant that contains byteOffset.
func (t *Tree) NamedNodeAtByte(byteOffset uint32) *Node {
	if t == nil {
		return nil
	}
	return t.RootNode().NamedNodeAtByte(byteOffset)
}

// ParseStoppedEarly reports whether parsing hit an early-stop condition.
func (t *Tree) ParseStoppedEarly() bool {
	if t == nil {
		return false
	}
	return t.rawParseStoppedEarly()
}

func (t *Tree) rawParseStopReason() ParseStopReason {
	if t == nil || t.parseRuntime == nil || t.parseRuntime.StopReason == "" {
		return ParseStopNone
	}
	return t.parseRuntime.StopReason
}

func (t *Tree) rawParseStoppedEarly() bool {
	switch t.rawParseStopReason() {
	case ParseStopAcceptedPrefix, ParseStopIterationLimit, ParseStopNodeLimit, ParseStopMemoryBudget, ParseStopTokenSourceEOF, ParseStopTimeout, ParseStopCancelled:
		return true
	default:
		return false
	}
}

// ParseRuntime returns parser-loop diagnostics captured when this tree was built.
func (t *Tree) ParseRuntime() ParseRuntime {
	if t == nil {
		return ParseRuntime{StopReason: ParseStopNone}
	}
	out := *t.rawParseRuntime()
	if out.StopReason == "" {
		out.StopReason = ParseStopNone
	}
	return out
}

func (t *Tree) rawParseRuntime() *ParseRuntime {
	if t == nil {
		return nil
	}
	if t.parseRuntime == nil {
		return &parseRuntimeNone
	}
	return t.parseRuntime
}

func (t *Tree) ensureParseRuntime() *ParseRuntime {
	if t == nil {
		return nil
	}
	if t.parseRuntime == nil {
		t.parseRuntime = acquireParseRuntime()
	}
	return t.parseRuntime
}

func (t *Tree) setParseRuntime(rt ParseRuntime) {
	if t == nil {
		return
	}
	if rt.StopReason == "" {
		rt.StopReason = ParseStopNone
	}
	*t.ensureParseRuntime() = rt
}

func (t *Tree) setIncludedRanges(ranges []Range) {
	if t == nil {
		return
	}
	if len(ranges) == 0 {
		t.includedRanges = nil
		return
	}
	t.includedRanges = append(t.includedRanges[:0], ranges...)
}

func (t *Tree) setParseStopReason(reason ParseStopReason) {
	if t == nil || reason == "" {
		return
	}
	rt := *t.rawParseRuntime()
	rt.StopReason = reason
	t.setParseRuntime(rt)
}

// InputEdit describes one edit: new text replaced the bytes from StartByte to OldEndByte of the old
// source, and it goes from StartByte to NewEndByte in the new source. The three points are the
// positions of the same three bytes.
type InputEdit struct {
	StartByte   uint32
	OldEndByte  uint32
	NewEndByte  uint32
	StartPoint  Point
	OldEndPoint Point
	NewEndPoint Point
}

// utf16CurrentMap returns the map for the current document, or nil when the tree has none or it is stale.
func (t *Tree) utf16CurrentMap() *utf16SourceMap {
	if t == nil || t.utf16Map == nil || t.utf16Map.currentStale {
		return nil
	}
	return t.utf16EditSourceMap()
}

// utf16EditSourceMap returns the map for the current (post-edit)
// document: the map published by the latest EditUTF16, or the
// original-source map before any such edit.
func (t *Tree) utf16EditSourceMap() *utf16SourceMap {
	if t == nil || t.utf16Map == nil {
		return nil
	}
	if t.utf16Map.current != nil {
		return t.utf16Map.current
	}
	return t.utf16Map
}

// privatizeUTF16Map clones the holder before a mutation when other
// trees may share this tree's map, so updating current/currentStale
// affects only this tree.
func (t *Tree) privatizeUTF16Map() {
	if t == nil || t.utf16Map == nil || t.utf16Map.currentPrivate {
		return
	}
	holder := *t.utf16Map
	holder.currentPrivate = true
	t.utf16Map = &holder
}

// InputEditForUTF16 converts a UTF-16 code-unit edit into the parser's internal
// UTF-8 byte-coordinate edit.
func (t *Tree) InputEditForUTF16(edit UTF16Edit, newSource []uint16) (InputEdit, bool) {
	if t == nil || t.utf16Map == nil || t.utf16Map.currentStale {
		return InputEdit{}, false
	}
	if edit.OldEndCodeUnit < edit.StartCodeUnit || edit.NewEndCodeUnit < edit.StartCodeUnit {
		return InputEdit{}, false
	}
	if !utf16Boundary(newSource, edit.StartCodeUnit) || !utf16Boundary(newSource, edit.NewEndCodeUnit) {
		return InputEdit{}, false
	}
	sourceMap := t.utf16EditSourceMap()
	startByte, ok := sourceMap.utf16UnitToByte(edit.StartCodeUnit)
	if !ok {
		return InputEdit{}, false
	}
	oldEndByte, ok := sourceMap.utf16UnitToByte(edit.OldEndCodeUnit)
	if !ok {
		return InputEdit{}, false
	}
	replacementByteLen, replacementPoint, ok := measureUTF16AsUTF8(newSource[edit.StartCodeUnit:edit.NewEndCodeUnit])
	if !ok {
		return InputEdit{}, false
	}
	if uint64(startByte)+uint64(replacementByteLen) > math.MaxUint32 {
		return InputEdit{}, false
	}
	newEndByte := startByte + replacementByteLen
	startPoint, ok := sourceMap.pointForUTF8Byte(startByte)
	if !ok {
		return InputEdit{}, false
	}
	oldEndPoint, ok := sourceMap.pointForUTF8Byte(oldEndByte)
	if !ok {
		return InputEdit{}, false
	}
	newEndPoint, ok := addPointDeltaChecked(startPoint, replacementPoint)
	if !ok {
		return InputEdit{}, false
	}
	return InputEdit{
		StartByte:   startByte,
		OldEndByte:  oldEndByte,
		NewEndByte:  newEndByte,
		StartPoint:  startPoint,
		OldEndPoint: oldEndPoint,
		NewEndPoint: newEndPoint,
	}, true
}

// EditUTF16 records a UTF-16 code-unit edit on a UTF-16 tree.
func (t *Tree) EditUTF16(edit UTF16Edit, newSource []uint16) bool {
	inputEdit, ok := t.InputEditForUTF16(edit, newSource)
	if !ok {
		return false
	}
	// Bound recursion through earlier edits. A flat map retains its
	// source, so give it an owned snapshot of the caller's buffer.
	base := t.utf16EditSourceMap()
	var nextMap *utf16SourceMap
	var err error
	if base.depth >= maxUTF16MapDepth {
		_, nextMap, err = encodeUTF16ToUTF8WithMapChecked(append([]uint16(nil), newSource...))
	} else {
		nextMap, err = layeredUTF16SourceMap(base, edit, inputEdit, newSource[edit.StartCodeUnit:edit.NewEndCodeUnit])
	}
	if err != nil {
		return false
	}
	t.Edit(inputEdit)
	// Edit marks the UTF-16 map stale; publish the map for newSource
	// only after the edit is recorded, so a failed conversion above
	// leaves every tree field and edit record unchanged.
	t.utf16Map.current = nextMap
	t.utf16Map.currentStale = false
	return true
}

func subtractPointDelta(a, b Point) Point {
	if a.Row > b.Row {
		return Point{Row: a.Row - b.Row, Column: a.Column}
	}
	column := uint32(0)
	if a.Column >= b.Column {
		column = a.Column - b.Column
	}
	return Point{Column: column}
}

func (t *Tree) editIncludedRanges(edit InputEdit) {
	if t == nil {
		return
	}
	for i := range t.includedRanges {
		range_ := &t.includedRanges[i]
		if range_.EndByte >= edit.OldEndByte {
			if range_.EndByte != ^uint32(0) {
				range_.EndByte = edit.NewEndByte + (range_.EndByte - edit.OldEndByte)
				range_.EndPoint = addPointDelta(edit.NewEndPoint,
					subtractPointDelta(range_.EndPoint, edit.OldEndPoint))
				if range_.EndByte < edit.NewEndByte {
					range_.EndByte = ^uint32(0)
					range_.EndPoint = Point{Row: ^uint32(0), Column: ^uint32(0)}
				}
			}
		} else if range_.EndByte > edit.StartByte {
			range_.EndByte = edit.StartByte
			range_.EndPoint = edit.StartPoint
		}
		if range_.StartByte >= edit.OldEndByte {
			range_.StartByte = edit.NewEndByte + (range_.StartByte - edit.OldEndByte)
			range_.StartPoint = addPointDelta(edit.NewEndPoint,
				subtractPointDelta(range_.StartPoint, edit.OldEndPoint))
			if range_.StartByte < edit.NewEndByte {
				range_.StartByte = ^uint32(0)
				range_.StartPoint = Point{Row: ^uint32(0), Column: ^uint32(0)}
			}
		} else if range_.StartByte > edit.StartByte {
			range_.StartByte = edit.StartByte
			range_.StartPoint = edit.StartPoint
		}
	}
}

// Edit tells the tree about an edit of its text. Call it for each edit before
// ParseIncremental. The nodes of the tree, also those that the caller holds, move with
// the text.
//
// An edit may reach past the end of the text, as in C. An edit that ends before it starts,
// or that makes the text longer than 4 GiB, is recorded but does not move the nodes, and
// the next parse does not use the tree.
func (t *Tree) Edit(edit InputEdit) {
	if t == nil {
		return
	}
	if t.utf16Map != nil {
		// A raw byte edit is not reflected in the UTF-16 coordinate
		// map; reject later UTF-16 conversions until EditUTF16 (which
		// publishes a fresh map after calling Edit) or a new parse
		// supplies current coordinates.
		t.privatizeUTF16Map()
		t.utf16Map.currentStale = true
		t.utf16Map.current = nil
	}
	t.edits = append(t.edits, edit)
	t.editIncludedRanges(edit)
	t.owner.edit(edit)
}

// Edits returns the pending edits recorded on this tree.
func (t *Tree) Edits() []InputEdit {
	if t == nil {
		return nil
	}
	return t.edits
}

// ChangedRanges converts this tree's recorded edits into changed source ranges.
func (t *Tree) ChangedRanges() []Range {
	if t == nil || len(t.edits) == 0 {
		return nil
	}
	ranges := make([]Range, 0, len(t.edits))
	for _, e := range t.edits {
		for i := range ranges {
			shiftChangedRangeForEdit(&ranges[i], e)
		}
		ranges = append(ranges, Range{
			StartByte:  e.StartByte,
			EndByte:    e.NewEndByte,
			StartPoint: e.StartPoint,
			EndPoint:   e.NewEndPoint,
		})
	}
	return coalesceRanges(ranges)
}

func shiftChangedRangeForEdit(r *Range, edit InputEdit) {
	if edit.StartByte >= r.EndByte {
		return
	}
	byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
	rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
	if edit.OldEndByte <= r.StartByte {
		r.StartByte = addUint32Delta(r.StartByte, byteDelta)
		r.StartPoint = shiftPointAfterEdit(r.StartPoint, edit, rowDelta)
		r.EndByte = addUint32Delta(r.EndByte, byteDelta)
		r.EndPoint = shiftPointAfterEdit(r.EndPoint, edit, rowDelta)
		return
	}
	if edit.StartByte < r.StartByte {
		r.StartByte = edit.StartByte
		r.StartPoint = edit.StartPoint
	}
	if edit.OldEndByte >= r.EndByte {
		r.EndByte = edit.NewEndByte
		r.EndPoint = edit.NewEndPoint
	} else {
		r.EndByte = addUint32Delta(r.EndByte, byteDelta)
		r.EndPoint = shiftPointAfterEdit(r.EndPoint, edit, rowDelta)
	}
}

func rangesOverlapOrTouch(a, b Range) bool {
	return !(a.EndByte < b.StartByte || b.EndByte < a.StartByte)
}

func coalesceRanges(in []Range) []Range {
	if len(in) <= 1 {
		return in
	}
	sort.Slice(in, func(i, j int) bool {
		if in[i].StartByte != in[j].StartByte {
			return in[i].StartByte < in[j].StartByte
		}
		return in[i].EndByte < in[j].EndByte
	})
	out := make([]Range, 0, len(in))
	current := in[0]
	for i := 1; i < len(in); i++ {
		r := in[i]
		if rangesOverlapOrTouch(current, r) {
			if r.StartByte < current.StartByte {
				current.StartByte = r.StartByte
				current.StartPoint = r.StartPoint
			}
			if r.EndByte > current.EndByte {
				current.EndByte = r.EndByte
				current.EndPoint = r.EndPoint
			}
			continue
		}
		out = append(out, current)
		current = r
	}
	out = append(out, current)
	return out
}

func addUint32Delta(value uint32, delta int64) uint32 {
	next := int64(value) + delta
	if next < 0 {
		return 0
	}
	if next > int64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(next)
}

func shiftPointAfterEdit(p Point, edit InputEdit, rowDelta int64) Point {
	if p.Row < edit.OldEndPoint.Row {
		return p
	}
	if p.Row > edit.OldEndPoint.Row {
		p.Row = addUint32Delta(p.Row, rowDelta)
		return p
	}
	p.Row = addUint32Delta(p.Row, rowDelta)
	columnDelta := uint32(0)
	if p.Column >= edit.OldEndPoint.Column {
		columnDelta = p.Column - edit.OldEndPoint.Column
	}
	p.Column = addUint32Delta(edit.NewEndPoint.Column, int64(columnDelta))
	return p
}

// coreDiffNode identifies one core record in one tree for the
// header-free structural diff below: owner supplies the reader, val is
// the core node value. No public Node is interned for these.
type coreDiffNode struct {
	owner *treeOwner
	val   ccore.Node
}

func coreDiffRoot(t *Tree) (coreDiffNode, bool) {
	if t == nil || t.owner == nil {
		return coreDiffNode{}, false
	}
	o := t.owner
	if !o.canUseDirectCore() || o.broken {
		return coreDiffNode{}, false
	}
	root := o.root
	if root == nil {
		root = t.root
	}
	if root == nil || root.owner != o || root.core().H == 0 {
		return coreDiffNode{}, false
	}
	return coreDiffNode{owner: o, val: *root.core()}, true
}

func (n coreDiffNode) range_() Range { return n.owner.valueRange(n.val) }

// coreDiffVisitHook, when non-nil, is called by (*coreDiffChildren).read
// with the number of visible children read. It is nil in production (one
// predictable branch) and installed only by tests in this package that
// measure core-diff sibling visits; such tests must not run in parallel
// with other tests that diff.
var coreDiffVisitHook func(n int)

// coreDiffChildren reuses the two visible child lists across parent pairs.
// Stack entries copy node values, so later reads can overwrite the buffers.
type coreDiffChildren struct {
	left, right []ccore.Node
}

func (c *coreDiffChildren) read(a, b coreDiffNode) bool {
	c.left = a.owner.rd.Children(a.val, c.left[:0])
	c.right = b.owner.rd.Children(b.val, c.right[:0])
	if coreDiffVisitHook != nil {
		coreDiffVisitHook(len(c.left) + len(c.right))
	}
	return uint32(len(c.left)) == a.childCount() && uint32(len(c.right)) == b.childCount()
}

// coreDiffNodePair is one old/new node pair on a structurally-equal work stack.
type coreDiffNodePair struct{ a, b coreDiffNode }

// coreDiffLevel holds the reusable buffers for one call depth: the child
// lists being scanned and the work stack consuming them.
type coreDiffLevel struct {
	children coreDiffChildren
	stack    []coreDiffNodePair
}

// coreDiffScratch carries reusable buffers down one coreDiffChangedRanges
// call, indexed by call depth, so a nested comparison never overwrites the
// child lists its caller is still scanning and compared siblings allocate
// no fresh buffers.
type coreDiffScratch struct {
	levels []coreDiffLevel
}

func (s *coreDiffScratch) levelAt(depth int) *coreDiffLevel {
	for len(s.levels) <= depth {
		s.levels = append(s.levels, coreDiffLevel{})
	}
	return &s.levels[depth]
}

func (n coreDiffNode) childCount() uint32 { return n.owner.rd.ChildCount(n.val) }

// coreDiffChangedRanges runs the structural pair rules of diffNodes,
// diffChildLists and nodesStructurallyEqual directly on core records,
// so comparing two unedited core trees interns no public Node. It
// declines (ok=false) for trees that were made by hand or released.
func coreDiffChangedRanges(oldTree, newTree *Tree) ([]Range, bool) {
	if oldTree == newTree {
		return nil, true
	}
	oldRoot, ok := coreDiffRoot(oldTree)
	if !ok {
		return nil, false
	}
	newRoot, ok := coreDiffRoot(newTree)
	if !ok {
		return nil, false
	}
	var ranges []Range
	var scratch coreDiffScratch
	diffCoreNodes(oldRoot, newRoot, &ranges, &scratch, 0)
	return coalesceRanges(ranges), true
}

func addChangedRangeCore(oldNode, newNode coreDiffNode, ranges *[]Range) {
	oldRange := oldNode.range_()
	newRange := newNode.range_()
	startByte := min(oldRange.StartByte, newRange.StartByte)
	endByte := max(oldRange.EndByte, newRange.EndByte)
	startPoint := oldRange.StartPoint
	endPoint := newRange.EndPoint
	if newRange.StartByte < oldRange.StartByte {
		startPoint = newRange.StartPoint
	}
	if oldRange.EndByte > newRange.EndByte {
		endPoint = oldRange.EndPoint
	}
	*ranges = append(*ranges, Range{
		StartByte:  startByte,
		EndByte:    endByte,
		StartPoint: startPoint,
		EndPoint:   endPoint,
	})
}

func diffCoreNodes(oldNode, newNode coreDiffNode, ranges *[]Range, scratch *coreDiffScratch, depth int) {
	type nodePair struct{ oldNode, newNode coreDiffNode }
	stack := []nodePair{{oldNode, newNode}}
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		oldNode, newNode := pair.oldNode, pair.newNode
		if oldNode.owner == newNode.owner && oldNode.val == newNode.val {
			continue
		}
		if oldNode.owner.rd.Symbol(oldNode.val) != newNode.owner.rd.Symbol(newNode.val) {
			addChangedRangeCore(oldNode, newNode, ranges)
			continue
		}
		oldCount := oldNode.childCount()
		if oldCount != newNode.childCount() {
			diffCoreChildLists(oldNode, newNode, ranges, scratch, depth+1)
			continue
		}
		if oldCount == 0 {
			oldRange := oldNode.range_()
			newRange := newNode.range_()
			if oldRange.StartByte != newRange.StartByte || oldRange.EndByte != newRange.EndByte ||
				oldNode.owner.rd.HasChanges(oldNode.val) || newNode.owner.rd.HasChanges(newNode.val) {
				addChangedRangeCore(oldNode, newNode, ranges)
			}
			continue
		}
		children := &scratch.levelAt(depth).children
		if !children.read(oldNode, newNode) {
			addChangedRangeCore(oldNode, newNode, ranges)
			continue
		}
		for i := len(children.left) - 1; i >= 0; i-- {
			stack = append(stack, nodePair{
				coreDiffNode{oldNode.owner, children.left[i]},
				coreDiffNode{newNode.owner, children.right[i]},
			})
		}
	}
}

func diffCoreChildLists(oldNode, newNode coreDiffNode, ranges *[]Range, scratch *coreDiffScratch, depth int) {
	children := &scratch.levelAt(depth).children
	if !children.read(oldNode, newNode) {
		addChangedRangeCore(oldNode, newNode, ranges)
		return
	}
	// The child lists are copied into locals: the nested equalities may
	// grow the scratch levels, and they must not disturb this scan.
	left, right := children.left, children.right
	oldCount, newCount := len(left), len(right)
	limit := min(oldCount, newCount)
	structurallyEqualAt := func(oldIdx, newIdx int) bool {
		return nodesCoreStructurallyEqual(
			coreDiffNode{oldNode.owner, left[oldIdx]},
			coreDiffNode{newNode.owner, right[newIdx]},
			scratch, depth+1,
		)
	}
	prefix := 0
	for prefix < limit && structurallyEqualAt(prefix, prefix) {
		prefix++
	}
	suffix := 0
	for suffix < limit-prefix && structurallyEqualAt(oldCount-1-suffix, newCount-1-suffix) {
		suffix++
	}
	if prefix == 0 && suffix == 0 {
		addChangedRangeCore(oldNode, newNode, ranges)
		return
	}
	var span *Range
	widen := func(n coreDiffNode) {
		r := n.range_()
		if span == nil {
			span = &r
			return
		}
		if r.StartByte < span.StartByte {
			span.StartByte, span.StartPoint = r.StartByte, r.StartPoint
		}
		if r.EndByte > span.EndByte {
			span.EndByte, span.EndPoint = r.EndByte, r.EndPoint
		}
	}
	for _, child := range left[prefix : oldCount-suffix] {
		widen(coreDiffNode{oldNode.owner, child})
	}
	for _, child := range right[prefix : newCount-suffix] {
		widen(coreDiffNode{newNode.owner, child})
	}
	if span != nil {
		*ranges = append(*ranges, *span)
	}
}

func nodesCoreShallowlyEqual(a, b coreDiffNode) bool {
	if a.owner.rd.Symbol(a.val) != b.owner.rd.Symbol(b.val) {
		return false
	}
	ar := a.range_()
	br := b.range_()
	return ar.StartByte == br.StartByte && ar.EndByte == br.EndByte &&
		a.childCount() == b.childCount()
}

func nodesCoreStructurallyEqual(a, b coreDiffNode, scratch *coreDiffScratch, depth int) bool {
	level := scratch.levelAt(depth)
	children := &level.children
	stack := append(level.stack[:0], coreDiffNodePair{a, b})
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if pair.a.owner == pair.b.owner && pair.a.val == pair.b.val {
			continue
		}
		if !nodesCoreShallowlyEqual(pair.a, pair.b) {
			level.stack = stack[:0]
			return false
		}
		count := pair.a.childCount()
		if count == 0 {
			if pair.a.owner.rd.HasChanges(pair.a.val) || pair.b.owner.rd.HasChanges(pair.b.val) {
				level.stack = stack[:0]
				return false
			}
			continue
		}
		if !children.read(pair.a, pair.b) {
			level.stack = stack[:0]
			return false
		}
		for i := len(children.left) - 1; i >= 0; i-- {
			stack = append(stack, coreDiffNodePair{
				coreDiffNode{pair.a.owner, children.left[i]},
				coreDiffNode{pair.b.owner, children.right[i]},
			})
		}
	}
	level.stack = stack[:0]
	return true
}

// DiffChangedRanges compares two syntax trees and returns the minimal
// ranges where syntactic structure differs. When the old tree carries
// recorded edits, the core route is used: it ports
// ts_tree_get_changed_ranges (C/tree.c:114), whose iterator_compare
// (C/get_changed_ranges.c:348) may skip equal-size, unmarked subtrees.
// That skip is only sound under the C contract for that function --
// the old tree was edited with every edit the new source contains and
// the new tree parsed from it (or from that source). Two independently
// parsed trees share no such edit history: with no edits recorded on
// the old tree, clear HasChanges flags prove nothing about the new
// tree's descendants, so the structural comparison below walks them.
func DiffChangedRanges(oldTree, newTree *Tree) []Range {
	if oldTree == nil || newTree == nil {
		return nil
	}
	if len(oldTree.edits) != 0 {
		if ranges, ok := ccoreDiffChangedRanges(oldTree, newTree); ok {
			return ranges
		}
	}
	if ranges, ok := coreDiffChangedRanges(oldTree, newTree); ok {
		return ranges
	}
	oldRoot := oldTree.RootNode()
	newRoot := newTree.RootNode()
	if oldRoot == nil || newRoot == nil {
		return nil
	}
	var ranges []Range
	diffNodes(oldRoot, newRoot, &ranges)
	return coalesceRanges(ranges)
}

func diffNodes(oldNode, newNode *Node, ranges *[]Range) {
	// Walk pairs iteratively in a single pass. Independent clean trees
	// share no history, so a shallow match (or two clear HasChanges
	// flags) never proves a subtree unchanged: nonleaves always descend
	// to their children, and only identical pointers short-circuit.
	// Cf. C/get_changed_ranges.c:471-484, which descends by history.
	type nodePair struct{ oldNode, newNode *Node }
	stack := []nodePair{{oldNode, newNode}}
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		oldNode, newNode := pair.oldNode, pair.newNode
		if oldNode == newNode {
			continue
		}
		if oldNode == nil || newNode == nil {
			addChangedRange(oldNode, newNode, ranges)
			continue
		}
		if oldNode.typeSymbol() != newNode.typeSymbol() {
			addChangedRange(oldNode, newNode, ranges)
			continue
		}
		if oldNode.ChildCount() != newNode.ChildCount() {
			diffChildLists(oldNode, newNode, ranges)
			continue
		}
		if oldNode.ChildCount() == 0 {
			if oldNode.StartByte() != newNode.StartByte() || oldNode.EndByte() != newNode.EndByte() ||
				oldNode.HasChanges() || newNode.HasChanges() {
				addChangedRange(oldNode, newNode, ranges)
			}
			continue
		}
		for i := oldNode.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, nodePair{oldNode.Child(i), newNode.Child(i)})
		}
	}
}

func diffChildLists(oldNode, newNode *Node, ranges *[]Range) {
	oldCount, newCount := oldNode.ChildCount(), newNode.ChildCount()
	limit := min(oldCount, newCount)
	prefix := 0
	for prefix < limit && nodesStructurallyEqual(oldNode.Child(prefix), newNode.Child(prefix)) {
		prefix++
	}
	suffix := 0
	for suffix < limit-prefix && nodesStructurallyEqual(oldNode.Child(oldCount-1-suffix), newNode.Child(newCount-1-suffix)) {
		suffix++
	}
	if prefix == 0 && suffix == 0 {
		addChangedRange(oldNode, newNode, ranges)
		return
	}
	var span *Range
	widen := func(n *Node) {
		r := Range{StartByte: n.StartByte(), EndByte: n.EndByte(), StartPoint: n.StartPoint(), EndPoint: n.EndPoint()}
		if span == nil {
			span = &r
			return
		}
		if r.StartByte < span.StartByte {
			span.StartByte, span.StartPoint = r.StartByte, r.StartPoint
		}
		if r.EndByte > span.EndByte {
			span.EndByte, span.EndPoint = r.EndByte, r.EndPoint
		}
	}
	for i := prefix; i < oldCount-suffix; i++ {
		widen(oldNode.Child(i))
	}
	for i := prefix; i < newCount-suffix; i++ {
		widen(newNode.Child(i))
	}
	if span != nil {
		*ranges = append(*ranges, *span)
	}
}

func nodesShallowlyEqual(a, b *Node) bool {
	return a.typeSymbol() == b.typeSymbol() &&
		a.StartByte() == b.StartByte() && a.EndByte() == b.EndByte() &&
		a.ChildCount() == b.ChildCount()
}

// nodesStructurallyEqual reports genuine subtree equality for use in
// diffChildLists trimming: identical pointers match immediately,
// matching leaves must also be clean on both sides, and matching
// nonleaves must have structurally equal children. Two clear
// HasChanges flags on nonleaves alone never prove equality.
func nodesStructurallyEqual(a, b *Node) bool {
	type nodePair struct{ a, b *Node }
	stack := []nodePair{{a, b}}
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if pair.a == pair.b {
			continue
		}
		if pair.a == nil || pair.b == nil {
			return false
		}
		if !nodesShallowlyEqual(pair.a, pair.b) {
			return false
		}
		if pair.a.ChildCount() == 0 {
			if pair.a.HasChanges() || pair.b.HasChanges() {
				return false
			}
			continue
		}
		for i := pair.a.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, nodePair{pair.a.Child(i), pair.b.Child(i)})
		}
	}
	return true
}

func addChangedRange(oldNode, newNode *Node, ranges *[]Range) {
	startByte := min(oldNode.StartByte(), newNode.StartByte())
	endByte := max(oldNode.EndByte(), newNode.EndByte())
	startPoint := oldNode.StartPoint()
	endPoint := newNode.EndPoint()
	if newNode.StartByte() < oldNode.StartByte() {
		startPoint = newNode.StartPoint()
	}
	if oldNode.EndByte() > newNode.EndByte() {
		endPoint = oldNode.EndPoint()
	}
	*ranges = append(*ranges, Range{
		StartByte:  startByte,
		EndByte:    endByte,
		StartPoint: startPoint,
		EndPoint:   endPoint,
	})
}

const ccorePublishBaseBytes = int64(unsafe.Sizeof(treeOwner{})) + int64(unsafe.Sizeof(Node{})) + int64(unsafe.Sizeof(Tree{}))
