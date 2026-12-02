package gotreesitter

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// Range is a span of source text.
type Range struct {
	StartByte  uint32
	EndByte    uint32
	StartPoint Point
	EndPoint   Point
}

type rawShapeRef uint32

type nodeFieldMetadata struct {
	ids     []FieldID
	sources []uint8
}

const (
	fieldSourceNone uint8 = iota
	fieldSourceDirect
	fieldSourceInherited
)

// Node is a syntax tree node.
type Node struct {
	// Layout is performance-sensitive. Keep TestNodeLayoutSizeBudget updated
	// when changing field order or adding fields.
	children          []*Node
	fieldMetadata     *nodeFieldMetadata
	parent            *Node
	ownerArena        *nodeArena
	startPoint        Point
	endPoint          Point
	startByte         uint32
	endByte           uint32
	parseState        StateID // parser state after this node was pushed
	preGotoState      StateID // parser state before goto (state exposed after popping children)
	equivVersion      uint32
	dynamicPrecedence int32
	childIndex        int32
	rawShape          rawShapeRef
	symbol            Symbol
	productionID      uint16
	flags             nodeFlags
	errorRankCache    uint8
	subtreeHeight     uint8
}

func (n *Node) fieldIDs() []FieldID {
	if n == nil || n.fieldMetadata == nil {
		return nil
	}
	return n.fieldMetadata.ids
}

func (n *Node) fieldSources() []uint8 {
	if n == nil || n.fieldMetadata == nil {
		return nil
	}
	return n.fieldMetadata.sources
}

func (n *Node) setFieldMetadata(ids []FieldID, sources []uint8) {
	if n == nil {
		return
	}
	if ids == nil && sources == nil {
		n.fieldMetadata = nil
		return
	}
	n.fieldMetadata = &nodeFieldMetadata{ids: ids, sources: sources}
}

func (n *Node) setFieldIDs(ids []FieldID) {
	if n == nil {
		return
	}
	n.setFieldMetadata(ids, n.fieldSources())
}

func (n *Node) clearFieldMetadata() {
	if n != nil {
		n.fieldMetadata = nil
	}
}

func (n *Node) supertypeMask() uint32 {
	if views := nodeViews(n); views != nil {
		return views.supertype(n)
	}
	if n == nil || n.ownerArena == nil {
		return 0
	}
	return n.ownerArena.nodeSupertypeMask(n)
}

func (n *Node) dependsOnColumn() bool {
	if n == nil || n.ownerArena == nil || n.ownerArena.dependsOnColumnRecords == 0 {
		return false
	}
	return n.dependsOnColumnRecorded()
}

//go:noinline
func (n *Node) dependsOnColumnRecorded() bool {
	return n.ownerArena.nodeDependsOnColumnBit(n)
}

func (n *Node) setDependsOnColumn(arena *nodeArena, depends bool) {
	if n == nil || arena == nil || n.ownerArena != arena {
		return
	}
	arena.setNodeDependsOnColumnBit(n, depends)
}

func (n *Node) addSupertypeMask(arena *nodeArena, mask uint32) {
	if n == nil || arena == nil || mask == 0 {
		return
	}
	arena.setNodeSupertypeMask(n, n.supertypeMask()|mask)
}

func (n *Node) hasSupertype(lang *Language, supertype Symbol) bool {
	bit := lang.supertypeBit(supertype)
	return bit != 0 && n.supertypeMask()&bit != 0
}

type nodeFlags uint16

const (
	nodeFlagNamed nodeFlags = 1 << iota
	nodeFlagExtra
	nodeFlagMissing
	nodeFlagHasError
	nodeFlagDirty
	nodeFlagExternalScannerToken
)

func (n *Node) hasFlag(flag nodeFlags) bool {
	return n != nil && n.flags&flag != 0
}

func (n *Node) setFlag(flag nodeFlags, enabled bool) {
	if enabled {
		n.flags |= flag
	} else {
		n.flags &^= flag
	}
}

func (n *Node) isNamed() bool                { return n.hasFlag(nodeFlagNamed) }
func (n *Node) setNamed(v bool)              { n.setFlag(nodeFlagNamed, v) }
func (n *Node) isExtra() bool                { return n.hasFlag(nodeFlagExtra) }
func (n *Node) setExtra(v bool)              { n.setFlag(nodeFlagExtra, v) }
func (n *Node) isMissing() bool              { return n.hasFlag(nodeFlagMissing) }
func (n *Node) setMissing(v bool)            { n.setFlag(nodeFlagMissing, v) }
func (n *Node) hasError() bool               { return n.hasFlag(nodeFlagHasError) }
func (n *Node) setHasError(v bool)           { n.setFlag(nodeFlagHasError, v) }
func (n *Node) isExternalScannerToken() bool { return n.hasFlag(nodeFlagExternalScannerToken) }
func (n *Node) setExternalScannerToken(v bool) {
	n.setFlag(nodeFlagExternalScannerToken, v)
}

func (n *Node) dirty() bool {
	return n.hasFlag(nodeFlagDirty)
}

func (n *Node) setDirty(v bool) {
	if n == nil {
		return
	}
	n.setFlag(nodeFlagDirty, v)
}

func defaultFieldSourcesInArena(arena *nodeArena, fieldIDs []FieldID) []uint8 {
	if len(fieldIDs) == 0 {
		return nil
	}
	var out []uint8
	if arena != nil {
		out = arena.allocFieldSourceSlice(len(fieldIDs))
	} else {
		out = make([]uint8, len(fieldIDs))
	}
	for i, fid := range fieldIDs {
		if fid != 0 {
			out[i] = fieldSourceDirect
		}
	}
	return out
}

func setNodeRootLink(n *Node) {
	if n == nil {
		return
	}
	n.parent = nil
	n.childIndex = -1
}

func setNodeParentLink(child, parent *Node, index int) {
	if child == nil {
		return
	}
	child.parent = parent
	child.childIndex = int32(index)
}

func nodeParentLink(n *Node) (*Node, int, bool) {
	if n == nil {
		return nil, -1, false
	}
	if views := nodeViews(n); views != nil {
		return views.parent(n)
	}
	if n.parent == nil {
		return nil, -1, false
	}
	if n.childIndex >= 0 {
		return n.parent, int(n.childIndex), true
	}
	return n.parent, -1, false
}

func nodeEditRoot(n *Node) *Node {
	if n == nil {
		return nil
	}
	root := n
	for {
		parent, _, _ := nodeParentLink(root)
		if parent == nil {
			return root
		}
		root = parent
	}
}

type materializeReason uint8

const (
	materializeForParentAPI materializeReason = iota
	materializeForQuery
	materializeForCursor
	materializeForEdit
)

type stackEntry struct {
	node *Node
}

func stackEntryHasNode(entry stackEntry) bool       { return entry.node != nil }
func stackEntryNode(entry stackEntry) *Node         { return entry.node }
func stackEntryNodeSymbol(entry stackEntry) Symbol  { return entry.node.symbol }
func stackEntryNodeIsNamed(entry stackEntry) bool   { return entry.node.isNamed() }
func stackEntryNodeIsMissing(entry stackEntry) bool { return entry.node.isMissing() }
func stackEntryNodeStartByte(entry stackEntry) uint32 {
	return entry.node.startByte
}
func stackEntryNodeEndByte(entry stackEntry) uint32 {
	return entry.node.endByte
}
func stackEntryNodeStartPoint(entry stackEntry) Point {
	return entry.node.startPoint
}
func stackEntryNodeEndPoint(entry stackEntry) Point {
	return entry.node.endPoint
}
func stackEntryNodeChildCount(entry stackEntry) int {
	return nodeChildCountNoMaterialize(entry.node)
}

func nodeChildCount(n *Node) int {
	return nodeChildCountNoMaterialize(n)
}

func nodeChildCountNoMaterialize(n *Node) int {
	if n == nil {
		return 0
	}
	if views := nodeViews(n); views != nil {
		return views.childCount(n)
	}
	return len(n.children)
}

func nodeChildAtForReason(n *Node, i int, _ materializeReason) *Node {
	if n == nil || i < 0 {
		return nil
	}
	if views := nodeViews(n); views != nil {
		return views.child(n, i)
	}
	if i >= len(n.children) {
		return nil
	}
	return n.children[i]
}

func nodeChildrenForReason(n *Node, _ materializeReason) []*Node {
	if n == nil {
		return nil
	}
	if views := nodeViews(n); views != nil {
		return views.children(n)
	}
	return n.children
}

func nodeChildEntryAtNoMaterialize(n *Node, i int) (stackEntry, bool) {
	child := nodeChildAtForReason(n, i, materializeForParentAPI)
	if child == nil {
		return stackEntry{}, false
	}
	return stackEntry{node: child}, true
}

func nodeFieldIDAt(n *Node, i int) FieldID {
	if n == nil || i < 0 {
		return 0
	}
	if v, ok := nodeViews(n).(nodeFieldBacking); ok {
		return v.fieldIDAt(n, i)
	}
	fieldIDs := n.fieldIDs()
	if i >= len(fieldIDs) {
		return 0
	}
	return fieldIDs[i]
}

// ParseStopReason reports why parsing terminated.
type ParseStopReason string

const (
	ParseStopNone               ParseStopReason = "none"
	ParseStopAccepted           ParseStopReason = "accepted"
	ParseStopAcceptedPrefix     ParseStopReason = "accepted_prefix"
	ParseStopNoStacksAlive      ParseStopReason = "no_stacks_alive"
	ParseStopTokenSourceEOF     ParseStopReason = "token_source_eof"
	ParseStopTimeout            ParseStopReason = "timeout"
	ParseStopCancelled          ParseStopReason = "cancelled"
	ParseStopIterationLimit     ParseStopReason = "iteration_limit"
	ParseStopStackDepthLimit    ParseStopReason = "stack_depth_limit"
	ParseStopNodeLimit          ParseStopReason = "node_limit"
	ParseStopMemoryBudget       ParseStopReason = "memory_budget"
	ParseStopReuseBudget        ParseStopReason = "reuse_budget"
	ParseStopInvariantViolation ParseStopReason = "invariant_violation"
)

// ParseRuntime captures parser-loop diagnostics for a completed tree.
type ParseRuntime struct {
	StopReason                   ParseStopReason
	RetryStopReason              ParseStopReason
	IncrementalOldTreeReuseRoute bool
	SourceLen                    uint32
	ExpectedEOFByte              uint32
	RootEndByte                  uint32
	Truncated                    bool
	TokenSourceEOFEarly          bool
	TokensConsumed               uint64
	LastTokenEndByte             uint32
	LastTokenSymbol              Symbol
	LastTokenWasEOF              bool
	IterationLimit               int
	NodeLimit                    int
	MemoryBudgetBytes            int64
	MemoryBudgetStopSource       string
	RuntimeHeapGrowthBytes       uint64
	RuntimeSysGrowthBytes        uint64
	Iterations                   int
	NodesAllocated               int
	ArenaBytesAllocated          int64
	MaxStacksSeen                int
	SingleStackTokens            uint64
	MultiStackTokens             uint64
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

// Symbol returns the node's grammar symbol. Returns 0 for a nil node.
func (n *Node) Symbol() Symbol {
	if n == nil {
		return 0
	}
	return n.symbol
}

// ParseState returns the parser state associated with this node. Returns 0
// for a nil node.
func (n *Node) ParseState() StateID {
	if n == nil {
		return 0
	}
	if a := n.ownerArena; a != nil && a.ccore != nil {
		return ccoreNextParseState(a.ccore.tables, n)
	}
	return n.parseState
}

// PreGotoState returns the parse state recorded for this node. Returns 0 for
// a nil node or a fragile node without a state.
func (n *Node) PreGotoState() StateID {
	if n == nil {
		return 0
	}
	if n.preGotoState == ccoreStateNone && n.ownerArena != nil && n.ownerArena.ccore != nil {
		return 0
	}
	return n.preGotoState
}

// IsNamed reports whether this is a named node. Returns false for a nil node.
func (n *Node) IsNamed() bool { return n != nil && n.isNamed() }

// IsExtra reports whether this node was marked as extra syntax.
func (n *Node) IsExtra() bool { return n != nil && n.isExtra() }

// IsMissing reports whether this node was inserted by error recovery.
func (n *Node) IsMissing() bool { return n != nil && n.isMissing() }

// IsError reports whether this node is an explicit error node.
func (n *Node) IsError() bool { return n != nil && n.symbol == errorSymbol }

// HasError reports whether this node or any descendant contains a parse error.
func (n *Node) HasError() bool { return n != nil && n.hasError() }

// HasErrorOrMissing reports whether this node or a descendant contains an
// ERROR or MISSING node.
func (n *Node) HasErrorOrMissing() bool {
	if n == nil {
		return false
	}
	if n.hasError() || n.IsError() || n.IsMissing() {
		return true
	}

	var local [64]*Node
	stack := local[:0]
	stack = append(stack, n)
	for len(stack) > 0 {
		last := len(stack) - 1
		current := stack[last]
		stack = stack[:last]
		count := nodeChildCountNoMaterialize(current)
		for i := 0; i < count; i++ {
			child := nodeChildAtForReason(current, i, materializeForParentAPI)
			if child == nil {
				continue
			}
			if child.hasError() || child.IsError() || child.IsMissing() {
				return true
			}
			stack = append(stack, child)
		}
	}
	return false
}

// HasChanges reports whether this node was marked dirty by Tree.Edit.
func (n *Node) HasChanges() bool { return n.dirty() }

// StartByte returns the byte offset where this node begins.
func (n *Node) StartByte() uint32 {
	if n == nil {
		return 0
	}
	return n.startByte
}

// EndByte returns the byte offset where this node ends (exclusive).
func (n *Node) EndByte() uint32 {
	if n == nil {
		return 0
	}
	return n.endByte
}

// StartPoint returns the row/column position where this node begins.
func (n *Node) StartPoint() Point {
	if n == nil {
		return Point{}
	}
	return n.startPoint
}

// EndPoint returns the row/column position where this node ends.
func (n *Node) EndPoint() Point {
	if n == nil {
		return Point{}
	}
	return n.endPoint
}

// Range returns the full span of this node as a Range.
func (n *Node) Range() Range {
	if n == nil {
		return Range{}
	}
	return Range{
		StartByte:  n.startByte,
		EndByte:    n.endByte,
		StartPoint: n.startPoint,
		EndPoint:   n.endPoint,
	}
}

// Parent returns this node's parent, or nil if it is the root.
func (n *Node) Parent() *Node {
	if n == nil {
		return nil
	}
	parent, _, _ := nodeParentLink(n)
	return parent
}

// ChildCount returns the number of children (both named and anonymous).
func (n *Node) ChildCount() int { return nodeChildCount(n) }

// Child returns the i-th child, or nil if i is out of range.
func (n *Node) Child(i int) *Node {
	return nodeChildAtForReason(n, i, materializeForParentAPI)
}

// NextSibling returns the next sibling node, or nil when this is the last child
// or has no parent.
func (n *Node) NextSibling() *Node {
	if n == nil {
		return nil
	}
	parent, index, ok := nodeParentLink(n)
	if parent == nil {
		return nil
	}
	childCount := nodeChildCountNoMaterialize(parent)
	if ok && index >= 0 && index < childCount && nodeChildAtForReason(parent, index, materializeForParentAPI) == n {
		if index+1 < childCount {
			return nodeChildAtForReason(parent, index+1, materializeForParentAPI)
		}
		return nil
	}
	for i := 0; i < childCount; i++ {
		if nodeChildAtForReason(parent, i, materializeForParentAPI) != n {
			continue
		}
		if i+1 < childCount {
			return nodeChildAtForReason(parent, i+1, materializeForParentAPI)
		}
		return nil
	}
	return nil
}

// PrevSibling returns the previous sibling node, or nil when this is the first
// child or has no parent.
func (n *Node) PrevSibling() *Node {
	if n == nil {
		return nil
	}
	parent, index, ok := nodeParentLink(n)
	if parent == nil {
		return nil
	}
	childCount := nodeChildCountNoMaterialize(parent)
	if ok && index >= 0 && index < childCount && nodeChildAtForReason(parent, index, materializeForParentAPI) == n {
		if index > 0 {
			return nodeChildAtForReason(parent, index-1, materializeForParentAPI)
		}
		return nil
	}
	for i := 0; i < childCount; i++ {
		if nodeChildAtForReason(parent, i, materializeForParentAPI) != n {
			continue
		}
		if i > 0 {
			return nodeChildAtForReason(parent, i-1, materializeForParentAPI)
		}
		return nil
	}
	return nil
}

// NamedChildCount returns the number of named children.
func (n *Node) NamedChildCount() int {
	if views := nodeViews(n); views != nil {
		return views.namedChildCount(n)
	}
	count := 0
	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		entry, ok := nodeChildEntryAtNoMaterialize(n, i)
		if ok && stackEntryNodeIsNamed(entry) {
			count++
		}
	}
	return count
}

// NamedChild returns the i-th named child (skipping anonymous children),
// or nil if i is out of range.
func (n *Node) NamedChild(i int) *Node {
	if views := nodeViews(n); views != nil {
		return views.namedChild(n, i)
	}
	if i < 0 {
		return nil
	}
	count := 0
	childCount := nodeChildCountNoMaterialize(n)
	for childIndex := 0; childIndex < childCount; childIndex++ {
		entry, ok := nodeChildEntryAtNoMaterialize(n, childIndex)
		if !ok || !stackEntryNodeIsNamed(entry) {
			continue
		}
		if count == i {
			return nodeChildAtForReason(n, childIndex, materializeForParentAPI)
		}
		count++
	}
	return nil
}

// ChildByFieldName returns the first child assigned to the given field name,
// or nil if no child has that field.
func (n *Node) ChildByFieldName(name string, lang *Language) *Node {
	if n == nil {
		return nil
	}
	fid, ok := lang.FieldByName(name)
	if !ok || fid == 0 {
		return nil
	}

	if a := n.ownerArena; a != nil && a.ccore != nil {
		if v, ok := nodeViews(n).(nodeFieldBacking); ok {
			return v.childByField(n, fid)
		}
		if path, found, ok := a.ccore.lookupChild(n, fid); ok {
			if !found {
				return nil
			}
			cur := n
			for _, i := range path {
				if cur = nodeChildAtForReason(cur, int(i), materializeForParentAPI); cur == nil {
					return nil
				}
			}
			return cur
		}
	}
	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		if nodeFieldIDAt(n, i) == fid {
			return nodeChildAtForReason(n, i, materializeForParentAPI)
		}
	}
	return nil
}

// FieldNameForChild returns the field name assigned to the i-th child,
// or an empty string when no field is assigned.
func (n *Node) FieldNameForChild(i int, lang *Language) string {
	if n == nil || lang == nil || i < 0 || i >= nodeChildCountNoMaterialize(n) {
		return ""
	}
	fid := nodeFieldIDAt(n, i)
	if fid == 0 || int(fid) >= len(lang.FieldNames) {
		return ""
	}
	return lang.FieldNames[fid]
}

// Children returns a slice of all children.
func (n *Node) Children() []*Node { return nodeChildrenForReason(n, materializeForParentAPI) }

// SExpr returns a tree-sitter-style S-expression for this node.
func (n *Node) SExpr(lang *Language) string {
	if n == nil || lang == nil {
		return ""
	}
	if !n.IsNamed() && !n.IsError() {
		return ""
	}
	var b strings.Builder
	b.Grow(sexprGrowHint(n.startByte, n.endByte))
	sexprWrite(n, lang, &b)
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

func sexprWrite(n *Node, lang *Language, b *strings.Builder) {
	if n == nil || (!n.IsNamed() && !n.IsError()) {
		return
	}
	name := n.Type(lang)
	b.WriteByte('(')
	b.WriteString(name)

	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		entry, ok := nodeChildEntryAtNoMaterialize(n, i)
		if !ok || (!stackEntryNodeIsNamed(entry) && stackEntryNodeSymbol(entry) != errorSymbol) {
			continue
		}
		child := nodeChildAtForReason(n, i, materializeForParentAPI)
		if child == nil {
			continue
		}
		b.WriteByte(' ')
		sexprWrite(child, lang, b)
	}

	b.WriteByte(')')
}

// Text returns the source text covered by this node.
func (n *Node) Text(source []byte) string {
	if n == nil {
		return ""
	}
	start := int(n.startByte)
	end := int(n.endByte)
	if end < start || start > len(source) || end > len(source) {
		return ""
	}
	return string(source[start:end])
}

// Type returns the node's type name from the language.
func (n *Node) Type(lang *Language) string {
	if n == nil || lang == nil {
		return ""
	}
	if n.symbol == errorSymbol {
		return "ERROR"
	}
	if int(n.symbol) < len(lang.SymbolNames) {
		return unescapePunctuationSymbolName(lang.SymbolNames[n.symbol])
	}
	return ""
}

func unescapePunctuationSymbolName(name string) string {
	if !strings.Contains(name, `\?`) {
		return name
	}
	return strings.ReplaceAll(name, `\?`, `?`)
}

func pointLessThan(a, b Point) bool {
	if a.Row != b.Row {
		return a.Row < b.Row
	}
	return a.Column < b.Column
}

func pointLessOrEqual(a, b Point) bool {
	if a.Row != b.Row {
		return a.Row < b.Row
	}
	return a.Column <= b.Column
}

func (n *Node) containsByteRange(startByte, endByte uint32) bool {
	return startByte >= n.startByte && endByte <= n.endByte
}

func stackEntryContainsByteRange(entry stackEntry, startByte, endByte uint32) bool {
	return startByte >= stackEntryNodeStartByte(entry) && endByte <= stackEntryNodeEndByte(entry)
}

func (n *Node) descendantForByteRange(startByte, endByte uint32, namedOnly bool) *Node {
	if n == nil || endByte < startByte {
		return nil
	}
	node := n
	lastRelevant := n
	for {
		descended := false
		childCount := nodeChildCountNoMaterialize(node)
		for i := 0; i < childCount; i++ {
			entry, ok := nodeChildEntryAtNoMaterialize(node, i)
			if !ok {
				continue
			}
			childStart := stackEntryNodeStartByte(entry)
			childEnd := stackEntryNodeEndByte(entry)
			if childEnd < endByte {
				continue
			}
			if childStart == childEnd {
				if childEnd < startByte {
					continue
				}
			} else if childEnd <= startByte {
				continue
			}
			if childStart > startByte {
				break
			}
			child := nodeChildAtForReason(node, i, materializeForParentAPI)
			if child == nil {
				continue
			}
			node = child
			if !namedOnly || child.isNamed() {
				lastRelevant = child
			}
			descended = true
			break
		}
		if !descended {
			break
		}
	}
	return lastRelevant
}

func (n *Node) descendantForByteRangeContained(startByte, endByte uint32, namedOnly bool) *Node {
	if n == nil || endByte < startByte || !n.containsByteRange(startByte, endByte) {
		return nil
	}
	var deepest *Node
	if !namedOnly || n.isNamed() {
		deepest = n
	}
	childCount := nodeChildCountNoMaterialize(n)
	for i := 0; i < childCount; i++ {
		entry, ok := nodeChildEntryAtNoMaterialize(n, i)
		if !ok || !stackEntryContainsByteRange(entry, startByte, endByte) {
			continue
		}
		child := nodeChildAtForReason(n, i, materializeForParentAPI)
		if child == nil || !child.containsByteRange(startByte, endByte) {
			continue
		}
		if d := child.descendantForByteRangeContained(startByte, endByte, namedOnly); d != nil {
			deepest = d
		}
	}
	return deepest
}

func (n *Node) descendantForPointRange(startPoint, endPoint Point, namedOnly bool) *Node {
	if n == nil || pointLessThan(endPoint, startPoint) {
		return nil
	}
	node := n
	lastRelevant := n
	for {
		descended := false
		childCount := nodeChildCountNoMaterialize(node)
		for i := 0; i < childCount; i++ {
			entry, ok := nodeChildEntryAtNoMaterialize(node, i)
			if !ok {
				continue
			}
			childStart := stackEntryNodeStartPoint(entry)
			childEnd := stackEntryNodeEndPoint(entry)
			if pointLessThan(childEnd, endPoint) {
				continue
			}
			if childStart == childEnd {
				if pointLessThan(childEnd, startPoint) {
					continue
				}
			} else if pointLessOrEqual(childEnd, startPoint) {
				continue
			}
			if pointGreaterThan(childStart, startPoint) {
				break
			}
			child := nodeChildAtForReason(node, i, materializeForParentAPI)
			if child == nil {
				continue
			}
			node = child
			if !namedOnly || child.isNamed() {
				lastRelevant = child
			}
			descended = true
			break
		}
		if !descended {
			break
		}
	}
	return lastRelevant
}

// DescendantForByteRange returns the smallest descendant covering [startByte, endByte].
func (n *Node) DescendantForByteRange(startByte, endByte uint32) *Node {
	return n.descendantForByteRange(startByte, endByte, false)
}

// NodeAtByte returns the smallest descendant that contains byteOffset.
func (n *Node) NodeAtByte(byteOffset uint32) *Node {
	if n == nil || byteOffset < n.startByte || byteOffset > n.endByte {
		return nil
	}
	endByte := byteOffset
	if byteOffset < n.endByte {
		endByte = byteOffset + 1
	}
	return n.descendantForByteRangeContained(byteOffset, endByte, false)
}

// NamedDescendantForByteRange returns the smallest named descendant covering [startByte, endByte].
func (n *Node) NamedDescendantForByteRange(startByte, endByte uint32) *Node {
	return n.descendantForByteRange(startByte, endByte, true)
}

// NamedNodeAtByte returns the smallest named descendant that contains byteOffset.
func (n *Node) NamedNodeAtByte(byteOffset uint32) *Node {
	if n == nil || byteOffset < n.startByte || byteOffset > n.endByte {
		return nil
	}
	endByte := byteOffset
	if byteOffset < n.endByte {
		endByte = byteOffset + 1
	}
	return n.descendantForByteRangeContained(byteOffset, endByte, true)
}

// DescendantForPointRange returns the smallest descendant covering [startPoint, endPoint].
func (n *Node) DescendantForPointRange(startPoint, endPoint Point) *Node {
	return n.descendantForPointRange(startPoint, endPoint, false)
}

// NamedDescendantForPointRange returns the smallest named descendant covering [startPoint, endPoint].
func (n *Node) NamedDescendantForPointRange(startPoint, endPoint Point) *Node {
	return n.descendantForPointRange(startPoint, endPoint, true)
}

func newLeafNodeInArena(arena *nodeArena, sym Symbol, named bool, startByte, endByte uint32, startPoint, endPoint Point) *Node {
	n := arena.allocNodeFast()
	*n = Node{
		symbol:     sym,
		startByte:  startByte,
		endByte:    endByte,
		startPoint: startPoint,
		endPoint:   endPoint,
		childIndex: -1,
		ownerArena: arena,
	}
	n.setNamed(named)
	if sym == errorSymbol {
		n.setHasError(true)
	}
	return n
}

func newParentNodeInArena(arena *nodeArena, sym Symbol, named bool, children []*Node, fieldIDs []FieldID, productionID uint16) *Node {
	n := arena.allocNodeFast()
	*n = Node{
		symbol:       sym,
		productionID: productionID,
		childIndex:   -1,
		ownerArena:   arena,
	}
	n.setNamed(named)
	if sym == errorSymbol {
		n.setHasError(true)
	}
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
	if len(children) > 0 {
		n.children = children
		n.startByte = children[0].startByte
		n.startPoint = children[0].startPoint
		n.endByte = children[len(children)-1].endByte
		n.endPoint = children[len(children)-1].endPoint
		for i, c := range children {
			setNodeParentLink(c, n, i)
			if c.hasError() || c.IsError() {
				n.setHasError(true)
			}
			if c.startByte < n.startByte {
				n.startByte = c.startByte
				n.startPoint = c.startPoint
			}
			if c.endByte > n.endByte {
				n.endByte = c.endByte
				n.endPoint = c.endPoint
			}
		}
	}
	if len(fieldIDs) > 0 {
		n.setFieldMetadata(fieldIDs, defaultFieldSourcesInArena(arena, fieldIDs))
	}
	return n
}

// Tree holds a complete syntax tree along with its source text and language.
// Tree is safe for concurrent reads after construction. Edit and Release are
// not safe for concurrent use.
type Tree struct {
	root           *Node
	source         []byte
	sourceEncoding InputEncoding
	sourceUTF16    []uint16
	utf16Map       *utf16SourceMap
	language       *Language
	edits          []InputEdit
	arena          *nodeArena
	parseRuntime   *ParseRuntime
	includedRanges []Range
	released       bool
	extraHandles   uint16
}

const maxRetainedTreeEditCap = 8
const maxTreeExtraHandles = ^uint16(0)

func markPublishedRootError(root *Node) {
	if root != nil && root.IsError() {
		root.setHasError(true)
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

// Release decrements arena references held by this tree.
// After Release, the tree should be treated as invalid and not reused.
func (t *Tree) Release() {
	if t == nil || t.released {
		return
	}
	if t.extraHandles != 0 {
		if t.extraHandles != maxTreeExtraHandles {
			t.extraHandles--
		}
		return
	}
	t.released = true
	edits := reusableTreeEditScratch(t.edits)
	if t.arena != nil {
		t.arena.Release()
		t.arena = nil
	}
	t.root = nil
	t.source = nil
	t.sourceEncoding = InputEncodingUTF8
	t.sourceUTF16 = nil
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
	if t != nil && !t.released && t.extraHandles != maxTreeExtraHandles {
		t.extraHandles++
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
	return t.rootNodeWithOffsetMode(offsetBytes, offsetExtent, true)
}

func (t *Tree) rootNodeWithOffsetMode(offsetBytes uint32, offsetExtent Point, followPointAdd bool) *Node {
	if views := nodeViews(t.root); views != nil {
		cp := views.copyTree(t)
		if cp == nil {
			return nil
		}
		defer cp.Release()
		ccoreMaterializeForReason(cp.root, ccoreViewConvOffsetRoot)
		return cloneTreeNodesWithOffsetMode(cp.root, offsetBytes, offsetExtent, followPointAdd)
	}
	return cloneTreeNodesWithOffsetMode(t.root, offsetBytes, offsetExtent, followPointAdd)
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
	if t == nil || t.sourceEncoding != InputEncodingUTF16 {
		return nil
	}
	return t.sourceUTF16
}

// UTF16OffsetForByte converts a parser UTF-8 byte offset to a UTF-16 code-unit offset.
func (t *Tree) UTF16OffsetForByte(offset uint32) (uint32, bool) {
	if t == nil || t.utf16Map == nil {
		return 0, false
	}
	return t.utf16Map.byteToUTF16Unit(offset)
}

// UTF8ByteForUTF16Offset converts a UTF-16 code-unit offset to a UTF-8 byte offset.
func (t *Tree) UTF8ByteForUTF16Offset(offset uint32) (uint32, bool) {
	if t == nil || t.utf16Map == nil {
		return 0, false
	}
	return t.utf16Map.utf16UnitToByte(offset)
}

// UTF16PointForByte converts a parser UTF-8 byte offset to a UTF-16 point.
func (t *Tree) UTF16PointForByte(offset uint32) (Point, bool) {
	if t == nil || t.utf16Map == nil {
		return Point{}, false
	}
	return t.utf16Map.pointForByte(offset)
}

// UTF16RangeForNode returns a node range in UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForNode(n *Node) (UTF16Range, bool) {
	if t == nil || t.utf16Map == nil {
		return UTF16Range{}, false
	}
	return t.utf16Map.rangeForNode(n)
}

// UTF16RangeForByteRange converts a canonical UTF-8 byte range into UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForByteRange(startByte, endByte uint32) (UTF16Range, bool) {
	if t == nil || t.utf16Map == nil {
		return UTF16Range{}, false
	}
	return t.utf16Map.rangeForByteRange(startByte, endByte)
}

// UTF16RangeForRange converts a canonical UTF-8 Range into UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForRange(r Range) (UTF16Range, bool) {
	return t.UTF16RangeForByteRange(r.StartByte, r.EndByte)
}

func (t *Tree) descendantForUTF16Range(startCodeUnit, endCodeUnit uint32, namedOnly bool) *Node {
	if t == nil || t.utf16Map == nil || t.root == nil || endCodeUnit < startCodeUnit {
		return nil
	}
	startByte, ok := t.utf16Map.utf16UnitToByte(startCodeUnit)
	if !ok {
		return nil
	}
	endByte, ok := t.utf16Map.utf16UnitToByte(endCodeUnit)
	if !ok {
		return nil
	}
	return t.root.descendantForByteRange(startByte, endByte, namedOnly)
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
func (t *Tree) UTF16SourceForNode(n *Node) ([]uint16, bool) {
	rng, ok := t.UTF16RangeForNode(n)
	if !ok || rng.EndCodeUnit < rng.StartCodeUnit {
		return nil, false
	}
	source := t.SourceUTF16()
	start := int(rng.StartCodeUnit)
	end := int(rng.EndCodeUnit)
	if start > len(source) || end > len(source) {
		return nil, false
	}
	return source[start:end], true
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

		childCount := nodeChildCountNoMaterialize(n)
		for i := 0; i < childCount; i++ {
			child := nodeChildAtForReason(n, i, materializeForParentAPI)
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
	if views := nodeViews(t.root); views != nil {
		return views.copyTree(t)
	}

	out := &Tree{
		source:         t.source,
		sourceEncoding: t.sourceEncoding,
		sourceUTF16:    t.sourceUTF16,
		utf16Map:       t.utf16Map,
		language:       t.language,
		parseRuntime:   acquireParseRuntime(),
	}
	*out.parseRuntime = *t.rawParseRuntime()
	out.setIncludedRanges(t.includedRanges)
	if len(t.edits) > 0 {
		out.edits = make([]InputEdit, len(t.edits))
		copy(out.edits, t.edits)
	}
	if t.root == nil {
		return out
	}

	class := arenaClassIncremental
	if t.arena != nil {
		class = t.arena.class
	}
	arena := acquireNodeArena(class)
	if st := t.ccoreStateOf(); st != nil {
		forgetArenaCheckout(arena)
		arena.ccore = st.forTreeCopy()
	}
	out.root = cloneTreeNodesIntoArena(t.root, arena)
	out.arena = arena
	return out
}

func cloneTreeNodesIntoArena(root *Node, arena *nodeArena) *Node {
	if root == nil {
		return nil
	}
	if arena == nil {
		return cloneTreeNodesWithOffset(root, 0, Point{})
	}
	type clonePair struct {
		old *Node
		new *Node
	}
	cloneNode := func(src *Node) *Node {
		dst := arena.allocNodeFast()
		cloneNodeHeaderInto(dst, src, arena, nil)
		return dst
	}
	newRoot := cloneNode(root)
	stack := []clonePair{{old: root, new: newRoot}}
	for len(stack) > 0 {
		last := len(stack) - 1
		pair := stack[last]
		stack = stack[:last]
		oldNode := pair.old
		newNode := pair.new
		cloneNodeFieldMetadataInto(newNode, oldNode, arena)
		if n := len(oldNode.children); n > 0 {
			children := arena.allocNodeSlice(n)
			newNode.children = children
			for i := 0; i < n; i++ {
				oldChild := oldNode.children[i]
				if oldChild == nil {
					continue
				}
				newChild := cloneNode(oldChild)
				newChild.parent = newNode
				newChild.childIndex = int32(i)
				children[i] = newChild
				stack = append(stack, clonePair{old: oldChild, new: newChild})
			}
		}
	}
	return newRoot
}

type cloneOffset struct {
	byteDelta      uint32
	point          Point
	baseRow        uint32
	followPointAdd bool
}

func cloneTreeNodesWithOffset(root *Node, offsetBytes uint32, offsetExtent Point) *Node {
	return cloneTreeNodesWithOffsetMode(root, offsetBytes, offsetExtent, false)
}

func cloneTreeNodesWithOffsetMode(root *Node, offsetBytes uint32, offsetExtent Point, followPointAdd bool) *Node {
	if root == nil {
		return nil
	}
	arena := newNodeArena(arenaClassIncremental)
	if root.ownerArena != nil {
		arena.ccore = root.ownerArena.ccore.forCopy()
	}
	offset := &cloneOffset{
		byteDelta:      offsetBytes,
		point:          offsetExtent,
		baseRow:        root.startPoint.Row,
		followPointAdd: followPointAdd,
	}
	type clonePair struct {
		old *Node
		new *Node
	}
	cloneNode := func(src *Node) *Node {
		dst := arena.allocNodeFast()
		cloneNodeHeaderInto(dst, src, arena, offset)
		return dst
	}
	newRoot := cloneNode(root)
	stack := []clonePair{{old: root, new: newRoot}}
	for len(stack) > 0 {
		last := len(stack) - 1
		pair := stack[last]
		stack = stack[:last]
		oldNode := pair.old
		newNode := pair.new
		cloneNodeFieldMetadataInto(newNode, oldNode, arena)
		if n := len(oldNode.children); n > 0 {
			children := arena.allocNodeSlice(n)
			newNode.children = children
			for i := 0; i < n; i++ {
				oldChild := oldNode.children[i]
				if oldChild == nil {
					continue
				}
				newChild := cloneNode(oldChild)
				newChild.parent = newNode
				newChild.childIndex = int32(i)
				children[i] = newChild
				stack = append(stack, clonePair{old: oldChild, new: newChild})
			}
		}
	}
	return newRoot
}

func cloneNodeHeaderInto(dst, src *Node, arena *nodeArena, offset *cloneOffset) {
	*dst = *src
	dst.errorRankCache = 0
	if offset != nil {
		dst.startByte = offset.offsetByte(src.startByte)
		dst.endByte = offset.offsetByte(src.endByte)
		dst.startPoint = offset.offsetPoint(src.startPoint)
		dst.endPoint = offset.offsetPoint(src.endPoint)
	}
	dst.children = nil
	dst.clearFieldMetadata()
	dst.parent = nil
	dst.childIndex = -1
	dst.ownerArena = arena
	if mask := src.supertypeMask(); mask != 0 && arena != nil {
		arena.setNodeSupertypeMask(dst, mask)
	}
	if arena != nil && src.dependsOnColumn() {
		arena.setNodeDependsOnColumnBit(dst, true)
	}
	if arena != nil && arena.ccore != nil && src.ownerArena != nil && src.ownerArena.ccore != nil {
		arena.ccore.cloneExtra(dst, src.ownerArena.ccore, src)
	}
}

func (o *cloneOffset) offsetByte(b uint32) uint32 {
	if o.followPointAdd {
		return b + o.byteDelta
	}
	return addUint32Delta(b, int64(o.byteDelta))
}

func (o *cloneOffset) offsetPoint(p Point) Point {
	if o == nil {
		return p
	}
	originalRow := p.Row
	if o.followPointAdd {
		p.Row += o.point.Row
		if originalRow == 0 {
			p.Column += o.point.Column
		}
		return p
	}
	p.Row = addUint32Delta(p.Row, int64(o.point.Row))
	if o.point.Row == 0 || originalRow == o.baseRow {
		p.Column = addUint32Delta(p.Column, int64(o.point.Column))
	}
	return p
}

func cloneNodeFieldMetadataInto(dst, src *Node, arena *nodeArena) {
	if dst == nil || src == nil {
		return
	}
	if src.fieldMetadata == nil {
		dst.clearFieldMetadata()
		return
	}
	fieldIDs := cloneFieldIDsIntoArena(arena, src.fieldMetadata.ids)
	fieldSources := cloneFieldSourcesIntoArena(arena, src.fieldMetadata.sources)
	dst.setFieldMetadata(fieldIDs, fieldSources)
}

func cloneFieldIDsIntoArena(arena *nodeArena, src []FieldID) []FieldID {
	if src == nil {
		return nil
	}
	if len(src) == 0 {
		return []FieldID{}
	}
	dst := arena.allocFieldIDSlice(len(src))
	copy(dst, src)
	return dst
}

func cloneFieldSourcesIntoArena(arena *nodeArena, src []uint8) []uint8 {
	if src == nil {
		return nil
	}
	if len(src) == 0 {
		return []uint8{}
	}
	dst := arena.allocFieldSourceSlice(len(src))
	copy(dst, src)
	return dst
}

// ParseStopReason reports why parsing terminated.
func (t *Tree) ParseStopReason() ParseStopReason {
	if t == nil {
		return ParseStopNone
	}
	return t.rawParseStopReason()
}

// RetryStopReason reports whether a timeout or cancellation cut retry work short.
func (t *Tree) RetryStopReason() ParseStopReason {
	if t == nil || t.parseRuntime == nil || t.parseRuntime.RetryStopReason == "" {
		return ParseStopNone
	}
	return t.parseRuntime.RetryStopReason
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
	case ParseStopAcceptedPrefix, ParseStopIterationLimit, ParseStopStackDepthLimit, ParseStopNodeLimit, ParseStopMemoryBudget, ParseStopReuseBudget, ParseStopTokenSourceEOF, ParseStopTimeout, ParseStopCancelled, ParseStopInvariantViolation:
		return true
	default:
		return false
	}
}

// ParseRuntime returns parser-loop diagnostics captured when this tree was built.
func (t *Tree) ParseRuntime() ParseRuntime {
	if t == nil {
		return ParseRuntime{StopReason: ParseStopNone, RetryStopReason: ParseStopNone}
	}
	out := *t.rawParseRuntime()
	if out.StopReason == "" {
		out.StopReason = ParseStopNone
	}
	if out.RetryStopReason == "" {
		out.RetryStopReason = ParseStopNone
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

// InputEdit describes a single edit to the source text.
type InputEdit struct {
	StartByte   uint32
	OldEndByte  uint32
	NewEndByte  uint32
	StartPoint  Point
	OldEndPoint Point
	NewEndPoint Point
}

// InputEditForUTF16 converts a UTF-16 code-unit edit into the parser's internal
// UTF-8 byte-coordinate edit.
func (t *Tree) InputEditForUTF16(edit UTF16Edit, newSource []uint16) (InputEdit, bool) {
	if t == nil || t.utf16Map == nil {
		return InputEdit{}, false
	}
	if edit.OldEndCodeUnit < edit.StartCodeUnit || edit.NewEndCodeUnit < edit.StartCodeUnit {
		return InputEdit{}, false
	}
	if !utf16Boundary(newSource, edit.StartCodeUnit) || !utf16Boundary(newSource, edit.NewEndCodeUnit) {
		return InputEdit{}, false
	}
	startByte, ok := t.utf16Map.utf16UnitToByte(edit.StartCodeUnit)
	if !ok {
		return InputEdit{}, false
	}
	oldEndByte, ok := t.utf16Map.utf16UnitToByte(edit.OldEndCodeUnit)
	if !ok {
		return InputEdit{}, false
	}
	replacementByteLen, replacementPoint := measureUTF16AsUTF8(newSource[edit.StartCodeUnit:edit.NewEndCodeUnit])
	if replacementByteLen > ^uint32(0)-startByte {
		return InputEdit{}, false
	}
	newEndByte := startByte + replacementByteLen
	startPoint, ok := t.utf16Map.pointForUTF8Byte(startByte)
	if !ok {
		return InputEdit{}, false
	}
	oldEndPoint, ok := t.utf16Map.pointForUTF8Byte(oldEndByte)
	if !ok {
		return InputEdit{}, false
	}
	newEndPoint := addPointDelta(startPoint, replacementPoint)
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
	t.Edit(inputEdit)
	return true
}

// Edit adjusts this node's byte/point span for a source edit.
func (n *Node) Edit(edit InputEdit) {
	if n == nil || inputEditIsNoop(edit) {
		return
	}
	if views := nodeViews(n); views != nil {
		if v, ok := views.(*ccoreViews); ok {
			v.materializeFor(ccoreViewConvNodeEdit)
			v.arena.ccore.releaseCore()
		} else {
			views.materialize()
		}
	} else if n.ownerArena != nil && n.ownerArena.ccore != nil {
		n.ownerArena.ccore.releaseCore()
	}
	if root := nodeEditRoot(n); root != nil {
		editNode(root, edit)
	}
}

func inputEditIsNoop(edit InputEdit) bool {
	return edit.StartByte == edit.OldEndByte &&
		edit.OldEndByte == edit.NewEndByte &&
		edit.StartPoint == edit.OldEndPoint &&
		edit.OldEndPoint == edit.NewEndPoint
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

func inputEditIsSingleByteReplacement(edit InputEdit) bool {
	return edit.NewEndByte == edit.OldEndByte &&
		edit.OldEndByte > edit.StartByte &&
		edit.OldEndByte-edit.StartByte == 1 &&
		edit.NewEndPoint == edit.OldEndPoint
}

// Edit records an edit on this tree. Call this before ParseIncremental to
// inform the parser which regions changed.
func (t *Tree) Edit(edit InputEdit) {
	if t == nil {
		return
	}
	if views := nodeViews(t.root); views != nil {
		if v, ok := views.(*ccoreViews); ok {
			rootOnly := v.onlyRoot() && t.ccoreEdit(edit)
			if rootOnly {
				v.refreshRoot()
				ccoreViewRootEdits.Add(1)
			}
			if rootOnly || t.ccoreEditSparse(v, edit) {
				t.edits = append(t.edits, edit)
				t.editIncludedRanges(edit)
				return
			}
			v.materializeFor(ccoreViewConvEditWithViews)
		} else {
			views.materialize()
		}
	}
	if t.arena != nil && t.arena.ccore != nil {
		t.ccoreEdit(edit)
	}
	t.edits = append(t.edits, edit)
	t.editIncludedRanges(edit)
	if t.root != nil {
		if inputEditIsSingleByteReplacement(edit) {
			editNodeSingleByteReplacement(t.root, edit)
			return
		}
		byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
		rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
		hasTailShift := byteDelta != 0 || edit.NewEndPoint != edit.OldEndPoint
		var shiftScratch []*Node
		editNodeWithDelta(t.root, edit, byteDelta, rowDelta, hasTailShift, &shiftScratch)
	}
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

func editNode(n *Node, edit InputEdit) {
	byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
	rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
	hasTailShift := byteDelta != 0 || edit.NewEndPoint != edit.OldEndPoint
	var shiftScratch []*Node
	editNodeWithDelta(n, edit, byteDelta, rowDelta, hasTailShift, &shiftScratch)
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

type editColumnRule struct {
	parentDependsOnColumn bool
	columnShifted         bool
	parentStartRow        uint32
	editOldEndRow         uint32
}

func (r editColumnRule) active() bool {
	return r.parentDependsOnColumn || r.columnShifted
}

func (r editColumnRule) breaksAt(childDependsOnColumn bool, childLeftRow uint32) bool {
	if r.parentDependsOnColumn && childLeftRow <= r.parentStartRow {
		return false
	}
	if childDependsOnColumn && r.columnShifted && childLeftRow <= r.editOldEndRow {
		return false
	}
	return true
}

func editShiftsTextAfterIt(edit InputEdit) bool {
	return edit.NewEndByte != edit.OldEndByte || edit.NewEndPoint != edit.OldEndPoint
}

func markColumnDependentSubtreeChanged(n *Node) {
	if n == nil {
		return
	}
	n.setDirty(true)
	if len(n.children) == 0 {
		return
	}
	parentDependsOnColumn := n.dependsOnColumn()
	prevEndRow := n.startPoint.Row
	for i, c := range n.children {
		if c == nil {
			continue
		}
		if i > 0 && (!parentDependsOnColumn || prevEndRow > n.startPoint.Row) {
			break
		}
		endRow := c.endPoint.Row
		markColumnDependentSubtreeChanged(c)
		prevEndRow = endRow
	}
}

func editNodeSingleByteReplacement(n *Node, edit InputEdit) {
	if n.endByte <= edit.StartByte || n.startByte >= edit.OldEndByte {
		return
	}
	n.setDirty(true)
	rule := editColumnRule{
		parentDependsOnColumn: n.dependsOnColumn(),
		columnShifted:         editShiftsTextAfterIt(edit),
		parentStartRow:        n.startPoint.Row,
		editOldEndRow:         edit.OldEndPoint.Row,
	}
	prevEndRow := n.startPoint.Row
	for _, child := range n.children {
		childLeftRow := prevEndRow
		prevEndRow = child.endPoint.Row
		if child.endByte <= edit.StartByte {
			continue
		}
		if child.startByte >= edit.OldEndByte {
			if !rule.active() || rule.breaksAt(child.dependsOnColumn(), childLeftRow) {
				break
			}
			markColumnDependentSubtreeChanged(child)
			continue
		}
		editNodeSingleByteReplacement(child, edit)
	}
}

func editNodeWithDelta(n *Node, edit InputEdit, byteDelta, rowDelta int64, hasTailShift bool, shiftScratch *[]*Node) {
	if n.endByte < edit.StartByte && !n.hasError() && !n.isMissing() {
		return
	}
	if n.endByte <= edit.StartByte && !(hasTailShift && n.endByte == edit.StartByte && n.ownerArena != nil) {
		return
	}
	if n.startByte >= edit.OldEndByte {
		if !hasTailShift {
			return
		}
		n.startByte = addUint32Delta(n.startByte, byteDelta)
		n.endByte = addUint32Delta(n.endByte, byteDelta)
		n.startPoint = shiftPointAfterEdit(n.startPoint, edit, rowDelta)
		n.endPoint = shiftPointAfterEdit(n.endPoint, edit, rowDelta)
		shiftSubtreeAfterEdit(n.children, edit, byteDelta, rowDelta, shiftScratch)
		return
	}

	n.setDirty(true)
	if n.startByte > edit.StartByte {
		n.startByte = edit.NewEndByte
		n.startPoint = edit.NewEndPoint
	}
	if n.endByte <= edit.OldEndByte {
		n.endByte = edit.NewEndByte
		n.endPoint = edit.NewEndPoint
	} else {
		n.endByte = addUint32Delta(n.endByte, byteDelta)
		n.endPoint = shiftPointAfterEdit(n.endPoint, edit, rowDelta)
	}

	rule := editColumnRule{
		parentDependsOnColumn: n.dependsOnColumn(),
		columnShifted:         hasTailShift,
		parentStartRow:        n.startPoint.Row,
		editOldEndRow:         edit.OldEndPoint.Row,
	}
	prevEndRow := n.startPoint.Row
	for _, c := range n.children {
		childLeftRow := prevEndRow
		prevEndRow = c.endPoint.Row
		if c.endByte <= edit.StartByte && !(hasTailShift && c.endByte == edit.StartByte && c.ownerArena != nil) {
			continue
		}
		if c.startByte >= edit.OldEndByte {
			invalidate := rule.active() && !rule.breaksAt(c.dependsOnColumn(), childLeftRow)
			if !invalidate && !hasTailShift {
				break
			}
			shiftSubtreeNodeAfterEdit(c, edit, byteDelta, rowDelta, shiftScratch)
			if invalidate {
				markColumnDependentSubtreeChanged(c)
			}
			continue
		}
		editNodeWithDelta(c, edit, byteDelta, rowDelta, hasTailShift, shiftScratch)
	}
}

func shiftSubtreeAfterEdit(roots []*Node, edit InputEdit, byteDelta, rowDelta int64, shiftScratch *[]*Node) {
	if len(roots) == 0 {
		return
	}
	var stack []*Node
	if shiftScratch != nil {
		stack = (*shiftScratch)[:0]
	}
	stack = append(stack, roots...)
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n.startByte = addUint32Delta(n.startByte, byteDelta)
		n.endByte = addUint32Delta(n.endByte, byteDelta)
		n.startPoint = shiftPointAfterEdit(n.startPoint, edit, rowDelta)
		n.endPoint = shiftPointAfterEdit(n.endPoint, edit, rowDelta)
		stack = append(stack, n.children...)
	}
	if shiftScratch != nil {
		*shiftScratch = stack[:0]
	}
}

func shiftSubtreeNodeAfterEdit(root *Node, edit InputEdit, byteDelta, rowDelta int64, shiftScratch *[]*Node) {
	if root == nil {
		return
	}
	var roots [1]*Node
	roots[0] = root
	shiftSubtreeAfterEdit(roots[:], edit, byteDelta, rowDelta, shiftScratch)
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

// DiffChangedRanges compares two syntax trees and returns the minimal
// ranges where syntactic structure differs.
func DiffChangedRanges(oldTree, newTree *Tree) []Range {
	if oldTree == nil || newTree == nil {
		return nil
	}
	if ranges, ok := ccoreDiffChangedRanges(oldTree, newTree); ok {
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
	if nodesStructurallyEqual(oldNode, newNode) {
		return
	}
	if oldNode.Symbol() != newNode.Symbol() {
		addChangedRange(oldNode, newNode, ranges)
		return
	}
	if oldNode.ChildCount() != newNode.ChildCount() {
		diffChildLists(oldNode, newNode, ranges)
		return
	}
	if oldNode.ChildCount() == 0 {
		addChangedRange(oldNode, newNode, ranges)
		return
	}
	for i := 0; i < oldNode.ChildCount(); i++ {
		diffNodes(oldNode.Child(i), newNode.Child(i), ranges)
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

func nodesStructurallyEqual(a, b *Node) bool {
	if a.Symbol() != b.Symbol() {
		return false
	}
	if a.StartByte() != b.StartByte() || a.EndByte() != b.EndByte() {
		return false
	}
	if a.ChildCount() != b.ChildCount() {
		return false
	}
	return !a.HasChanges() && !b.HasChanges()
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

// ============================================================================
// Minimal nodeArena slab allocator (retained for ccoreViews & ccoreConv until
// PR-RC-9 unifies public *Node directly on internal/ccore handles).
// ============================================================================

const (
	incrementalArenaSlab = 16 * 1024
	fullParseArenaSlab   = 2 * 1024 * 1024
	minArenaNodeCap      = 64

	incrementalChildSliceCap = 2 * 1024
	fullChildSliceCap        = 64 * 1024
	incrementalFieldSliceCap = 2 * 1024
	fullFieldSliceCap        = 64 * 1024

	maxRetainedIncrementalNodeBytes  = 256 * 1024
	maxRetainedFullNodeBytes         = 64 * 1024 * 1024
	maxRetainedFullOverflowNodeBytes = 64 * 1024 * 1024
	maxRetainedIncrementalSliceCap   = 32 * 1024
	maxRetainedFullSliceCap          = 512 * 1024
	maxRetainedFullArenaBytes        = 128 * 1024 * 1024
	maxOverflowSlabGrowthBytes       = 8 * 1024 * 1024
)

type arenaClass uint8

const (
	arenaClassIncremental arenaClass = iota
	arenaClassFull
)

type nodeSlab struct {
	data            []Node
	supertypes      []uint8
	dependsOnColumn []uint64
	used            int
}

type childSliceSlab struct {
	data []*Node
	used int
}

type fieldSliceSlab struct {
	data []FieldID
	used int
}

type fieldSourceSliceSlab struct {
	data []uint8
	used int
}

type nodeArena struct {
	views                  nodeViewBacking
	viewArena              bool
	viewNodeLimit          int
	ccore                  *ccoreArenaState
	class                  arenaClass
	nodes                  []Node
	used                   int
	refs                   atomic.Int32
	allocatedBytes         int64
	nodeSlabs              []nodeSlab
	nodeSlabCursor         int
	childSlabs             []childSliceSlab
	childSlabCursor        int
	fieldSlabs             []fieldSliceSlab
	fieldSlabCursor        int
	fieldSourceSlabs       []fieldSourceSliceSlab
	fieldSourceSlabCursor  int
	supertypeSets          []uint32
	nodeSupertypes         []uint8
	nodeDependsOnColumn    []uint64
	dependsOnColumnRecords uint64
}

type nodeArenaPool struct {
	mu      sync.Mutex
	class   arenaClass
	maxSize int
	free    []*nodeArena
}

var (
	incrementalArenaPool = nodeArenaPool{class: arenaClassIncremental, maxSize: 8}
	fullArenaPool        = nodeArenaPool{class: arenaClassFull, maxSize: 4}
	nodeViewArenaPool    = nodeArenaPool{class: arenaClassFull, maxSize: 4}
)

func (p *nodeArenaPool) forgetCheckedOut(a *nodeArena) {
	p.mu.Lock()
	defer p.mu.Unlock()
	free := p.free[:cap(p.free)]
	for i := len(p.free); i < len(free); i++ {
		if free[i] == a {
			free[i] = nil
		}
	}
}

func (p *nodeArenaPool) discard(a *nodeArena) {
	if a == nil {
		return
	}
	p.mu.Lock()
	all := p.free[:cap(p.free)]
	for i := len(p.free); i < len(all); i++ {
		if all[i] == a {
			all[i] = nil
		}
	}
	p.mu.Unlock()
}

func (p *nodeArenaPool) drain() {
	p.mu.Lock()
	clear(p.free[:cap(p.free)])
	p.free = p.free[:0]
	p.mu.Unlock()
}

func drainArenaPools() {
	incrementalArenaPool.drain()
	fullArenaPool.drain()
	nodeViewArenaPool.drain()
	drainNodeViewBackings()
}

func forgetArenaCheckout(a *nodeArena) {
	if a == nil {
		return
	}
	if a.class == arenaClassIncremental {
		incrementalArenaPool.forgetCheckedOut(a)
	} else {
		fullArenaPool.forgetCheckedOut(a)
	}
}

func nodeBytesForCap(n int) int64 {
	if n <= 0 {
		return 0
	}
	return int64(n) * int64(unsafe.Sizeof(Node{}))
}

func childSliceBytesForCap(n int) int64 {
	if n <= 0 {
		return 0
	}
	return int64(n) * int64(unsafe.Sizeof((*Node)(nil)))
}

func fieldSliceBytesForCap(n int) int64 {
	if n <= 0 {
		return 0
	}
	return int64(n) * int64(unsafe.Sizeof(FieldID(0)))
}

func fieldSourceSliceBytesForCap(n int) int64 {
	if n <= 0 {
		return 0
	}
	return int64(n)
}

func nodeCapacityForClass(class arenaClass) int {
	if class == arenaClassFull {
		return max(minArenaNodeCap, fullParseArenaSlab/int(unsafe.Sizeof(Node{})))
	}
	return max(minArenaNodeCap, incrementalArenaSlab/int(unsafe.Sizeof(Node{})))
}

func defaultChildSliceCap(class arenaClass) int {
	if class == arenaClassFull {
		return fullChildSliceCap
	}
	return incrementalChildSliceCap
}

func defaultFieldSliceCap(class arenaClass) int {
	if class == arenaClassFull {
		return fullFieldSliceCap
	}
	return incrementalFieldSliceCap
}

func boundedNextSlabCap(lastCap, minReq, elemSize int) int {
	if elemSize <= 0 {
		elemSize = 1
	}
	doubled := lastCap * 2
	if doubled < minReq {
		doubled = minReq
	}
	ceiling := max(maxOverflowSlabGrowthBytes/elemSize, minReq)
	if doubled > ceiling {
		return ceiling
	}
	return doubled
}

func newNodeArena(class arenaClass) *nodeArena {
	childCap := fullChildSliceCap
	fieldCap := fullFieldSliceCap
	fieldSourceCap := fullFieldSliceCap
	if class == arenaClassIncremental {
		childCap = incrementalChildSliceCap
		fieldCap = incrementalFieldSliceCap
		fieldSourceCap = incrementalFieldSliceCap
	}
	a := &nodeArena{
		class:            class,
		nodes:            make([]Node, nodeCapacityForClass(class)),
		childSlabs:       []childSliceSlab{{data: make([]*Node, childCap)}},
		fieldSlabs:       []fieldSliceSlab{{data: make([]FieldID, fieldCap)}},
		fieldSourceSlabs: []fieldSourceSliceSlab{{data: make([]uint8, fieldSourceCap)}},
	}
	a.refs.Store(1)
	a.recomputeAllocatedBytes()
	return a
}

func acquireNodeArena(class arenaClass) *nodeArena {
	pool := &incrementalArenaPool
	if class == arenaClassFull {
		pool = &fullArenaPool
	}
	pool.mu.Lock()
	var arena *nodeArena
	if n := len(pool.free); n != 0 {
		arena = pool.free[n-1]
		pool.free = pool.free[:n-1]
	}
	pool.mu.Unlock()
	if arena == nil {
		return newNodeArena(class)
	}
	arena.refs.Store(1)
	return arena
}

func acquireNodeViewArena() *nodeArena {
	p := &nodeViewArenaPool
	p.mu.Lock()
	var arena *nodeArena
	if n := len(p.free); n != 0 {
		arena = p.free[n-1]
		p.free = p.free[:n-1]
	}
	p.mu.Unlock()
	if arena == nil {
		arena = &nodeArena{class: arenaClassFull, viewArena: true, nodes: make([]Node, minArenaNodeCap)}
		arena.recomputeAllocatedBytes()
	}
	arena.refs.Store(1)
	arena.viewNodeLimit = 0
	return arena
}

func arenaAllocatedVolume(a *nodeArena) uint64 {
	if a == nil || a.allocatedBytes <= 0 {
		return 0
	}
	return uint64(a.allocatedBytes)
}

func (a *nodeArena) recomputeAllocatedBytes() {
	if a == nil {
		return
	}
	total := nodeBytesForCap(len(a.nodes))
	for i := range a.nodeSlabs {
		total += nodeBytesForCap(len(a.nodeSlabs[i].data))
	}
	for i := range a.childSlabs {
		total += childSliceBytesForCap(len(a.childSlabs[i].data))
	}
	for i := range a.fieldSlabs {
		total += fieldSliceBytesForCap(len(a.fieldSlabs[i].data))
	}
	for i := range a.fieldSourceSlabs {
		total += fieldSourceSliceBytesForCap(len(a.fieldSourceSlabs[i].data))
	}
	a.allocatedBytes = total
}

func (a *nodeArena) Release() {
	if a == nil {
		return
	}
	if a.refs.Add(-1) != 0 {
		return
	}
	if a.ccore != nil {
		a.ccore.releaseCore()
		a.ccore = nil
	}
	if a.views != nil {
		v := a.views
		a.views = nil
		v.release()
	}
	if len(a.nodes) < minArenaNodeCap {
		return
	}
	if a.class == arenaClassFull && a.allocatedBytes > maxRetainedFullArenaBytes {
		if a.viewArena {
			nodeViewArenaPool.discard(a)
		} else {
			fullArenaPool.discard(a)
		}
		return
	}
	a.reset()
	pool := &incrementalArenaPool
	if a.viewArena {
		pool = &nodeViewArenaPool
	} else if a.class == arenaClassFull {
		pool = &fullArenaPool
	}
	pool.mu.Lock()
	if len(pool.free) < pool.maxSize {
		pool.free = append(pool.free, a)
	}
	pool.mu.Unlock()
}

func (a *nodeArena) reset() {
	a.resetNodeSupertypes()
	a.resetNodeDependsOnColumn()
	clear(a.nodes[:min(a.used, len(a.nodes))])
	a.used = 0
	for i := range a.nodeSlabs {
		s := &a.nodeSlabs[i]
		clear(s.data[:min(s.used, len(s.data))])
		s.used = 0
	}
	if a.viewArena {
		limit := maxRetainedNodeViewBackingBytes / int(unsafe.Sizeof(Node{}))
		retained, keep := 0, 0
		for i := range a.nodeSlabs {
			c := len(a.nodeSlabs[i].data)
			if retained+c > limit {
				break
			}
			retained += c
			keep = i + 1
		}
		clear(a.nodeSlabs[keep:])
		a.nodeSlabs = a.nodeSlabs[:keep]
	} else if a.class == arenaClassFull {
		limit := maxRetainedFullOverflowNodeBytes / int(unsafe.Sizeof(Node{}))
		retained, keep := 0, 0
		for i := range a.nodeSlabs {
			c := len(a.nodeSlabs[i].data)
			if retained+c > limit {
				break
			}
			retained += c
			keep = i + 1
		}
		clear(a.nodeSlabs[keep:])
		a.nodeSlabs = a.nodeSlabs[:keep]
	} else if len(a.nodeSlabs) > 2 {
		clear(a.nodeSlabs[2:])
		a.nodeSlabs = a.nodeSlabs[:2]
	}
	a.nodeSlabCursor = 0

	sliceCap := maxRetainedIncrementalSliceCap
	if a.class == arenaClassFull {
		sliceCap = maxRetainedFullSliceCap
	}
	for i := range a.childSlabs {
		s := &a.childSlabs[i]
		clear(s.data[:min(s.used, len(s.data))])
		s.used = 0
	}
	keepChild := 0
	for i := range a.childSlabs {
		if len(a.childSlabs[i].data) > sliceCap {
			break
		}
		keepChild = i + 1
	}
	clear(a.childSlabs[keepChild:])
	a.childSlabs = a.childSlabs[:keepChild]
	a.childSlabCursor = 0

	for i := range a.fieldSlabs {
		s := &a.fieldSlabs[i]
		clear(s.data[:min(s.used, len(s.data))])
		s.used = 0
	}
	keepField := 0
	for i := range a.fieldSlabs {
		if len(a.fieldSlabs[i].data) > sliceCap {
			break
		}
		keepField = i + 1
	}
	clear(a.fieldSlabs[keepField:])
	a.fieldSlabs = a.fieldSlabs[:keepField]
	a.fieldSlabCursor = 0

	for i := range a.fieldSourceSlabs {
		s := &a.fieldSourceSlabs[i]
		clear(s.data[:min(s.used, len(s.data))])
		s.used = 0
	}
	keepSrc := 0
	for i := range a.fieldSourceSlabs {
		if len(a.fieldSourceSlabs[i].data) > sliceCap {
			break
		}
		keepSrc = i + 1
	}
	clear(a.fieldSourceSlabs[keepSrc:])
	a.fieldSourceSlabs = a.fieldSourceSlabs[:keepSrc]
	a.fieldSourceSlabCursor = 0
	if !a.viewArena {
		if len(a.childSlabs) == 0 {
			a.childSlabs = []childSliceSlab{{data: make([]*Node, defaultChildSliceCap(a.class))}}
		}
		if len(a.fieldSlabs) == 0 {
			a.fieldSlabs = []fieldSliceSlab{{data: make([]FieldID, defaultFieldSliceCap(a.class))}}
		}
		if len(a.fieldSourceSlabs) == 0 {
			a.fieldSourceSlabs = []fieldSourceSliceSlab{{data: make([]uint8, defaultFieldSliceCap(a.class))}}
		}
	}
	a.recomputeAllocatedBytes()
}

func (a *nodeArena) allocNodeFast() *Node {
	if a == nil {
		return &Node{childIndex: -1}
	}
	if a.used < len(a.nodes) {
		n := &a.nodes[a.used]
		a.used++
		n.ownerArena = a
		return n
	}
	return a.allocNodeSlow()
}

func (a *nodeArena) allocNodeSlow() *Node {
	if len(a.nodeSlabs) == 0 {
		capN := max(nodeCapacityForClass(a.class), minArenaNodeCap)
		if a.viewArena {
			capN = minArenaNodeCap
			if remaining := a.viewNodeLimit - a.used; remaining > 0 {
				capN = min(capN, remaining)
			}
		}
		a.nodeSlabs = append(a.nodeSlabs, nodeSlab{data: make([]Node, capN)})
		a.allocatedBytes += nodeBytesForCap(capN)
		a.nodeSlabCursor = 0
	}
	if a.nodeSlabCursor < 0 || a.nodeSlabCursor >= len(a.nodeSlabs) {
		a.nodeSlabCursor = 0
	}
	for i := a.nodeSlabCursor; ; i++ {
		if i >= len(a.nodeSlabs) {
			lastCap := len(a.nodeSlabs[len(a.nodeSlabs)-1].data)
			capN := boundedNextSlabCap(lastCap, minArenaNodeCap, int(unsafe.Sizeof(Node{})))
			if a.viewArena {
				if remaining := a.viewNodeLimit - a.used; remaining > 0 {
					capN = min(capN, remaining)
				}
			}
			a.nodeSlabs = append(a.nodeSlabs, nodeSlab{data: make([]Node, capN)})
			a.allocatedBytes += nodeBytesForCap(capN)
		}
		slab := &a.nodeSlabs[i]
		if slab.used >= len(slab.data) {
			continue
		}
		n := &slab.data[slab.used]
		slab.used++
		a.used++
		a.nodeSlabCursor = i
		n.ownerArena = a
		return n
	}
}

func (a *nodeArena) allocNodeSlice(n int) []*Node {
	if n <= 0 {
		return nil
	}
	if a == nil {
		return make([]*Node, n)
	}
	defCap := defaultChildSliceCap(a.class)
	if len(a.childSlabs) == 0 {
		a.childSlabs = append(a.childSlabs, childSliceSlab{data: make([]*Node, defCap)})
		a.allocatedBytes += childSliceBytesForCap(defCap)
		a.childSlabCursor = 0
	}
	if a.childSlabCursor < 0 || a.childSlabCursor >= len(a.childSlabs) {
		a.childSlabCursor = 0
	}
	for i := a.childSlabCursor; i < len(a.childSlabs); i++ {
		slab := &a.childSlabs[i]
		if len(slab.data)-slab.used >= n {
			start := slab.used
			slab.used += n
			a.childSlabCursor = i
			return slab.data[start : start+n : start+n]
		}
	}
	capN := max(defCap, n)
	a.childSlabs = append(a.childSlabs, childSliceSlab{data: make([]*Node, capN)})
	a.allocatedBytes += childSliceBytesForCap(capN)
	idx := len(a.childSlabs) - 1
	slab := &a.childSlabs[idx]
	slab.used = n
	a.childSlabCursor = idx
	return slab.data[0:n:n]
}

func (a *nodeArena) allocFieldIDSlice(n int) []FieldID {
	if n <= 0 {
		return nil
	}
	if a == nil {
		return make([]FieldID, n)
	}
	defCap := defaultFieldSliceCap(a.class)
	if len(a.fieldSlabs) == 0 {
		a.fieldSlabs = append(a.fieldSlabs, fieldSliceSlab{data: make([]FieldID, defCap)})
		a.allocatedBytes += fieldSliceBytesForCap(defCap)
		a.fieldSlabCursor = 0
	}
	if a.fieldSlabCursor < 0 || a.fieldSlabCursor >= len(a.fieldSlabs) {
		a.fieldSlabCursor = 0
	}
	for i := a.fieldSlabCursor; i < len(a.fieldSlabs); i++ {
		slab := &a.fieldSlabs[i]
		if len(slab.data)-slab.used >= n {
			start := slab.used
			slab.used += n
			a.fieldSlabCursor = i
			return slab.data[start : start+n : start+n]
		}
	}
	capN := max(defCap, n)
	a.fieldSlabs = append(a.fieldSlabs, fieldSliceSlab{data: make([]FieldID, capN)})
	a.allocatedBytes += fieldSliceBytesForCap(capN)
	idx := len(a.fieldSlabs) - 1
	slab := &a.fieldSlabs[idx]
	slab.used = n
	a.fieldSlabCursor = idx
	return slab.data[0:n:n]
}

func (a *nodeArena) allocFieldSourceSlice(n int) []uint8 {
	if n <= 0 {
		return nil
	}
	if a == nil {
		return make([]uint8, n)
	}
	defCap := defaultFieldSliceCap(a.class)
	if len(a.fieldSourceSlabs) == 0 {
		a.fieldSourceSlabs = append(a.fieldSourceSlabs, fieldSourceSliceSlab{data: make([]uint8, defCap)})
		a.allocatedBytes += fieldSourceSliceBytesForCap(defCap)
		a.fieldSourceSlabCursor = 0
	}
	if a.fieldSourceSlabCursor < 0 || a.fieldSourceSlabCursor >= len(a.fieldSourceSlabs) {
		a.fieldSourceSlabCursor = 0
	}
	for i := a.fieldSourceSlabCursor; i < len(a.fieldSourceSlabs); i++ {
		slab := &a.fieldSourceSlabs[i]
		if len(slab.data)-slab.used >= n {
			start := slab.used
			slab.used += n
			a.fieldSourceSlabCursor = i
			return slab.data[start : start+n : start+n]
		}
	}
	capN := max(defCap, n)
	a.fieldSourceSlabs = append(a.fieldSourceSlabs, fieldSourceSliceSlab{data: make([]uint8, capN)})
	a.allocatedBytes += fieldSourceSliceBytesForCap(capN)
	idx := len(a.fieldSourceSlabs) - 1
	slab := &a.fieldSourceSlabs[idx]
	slab.used = n
	a.fieldSourceSlabCursor = idx
	return slab.data[0:n:n]
}

func (a *nodeArena) resetNodeSupertypes() {
	if a == nil {
		return
	}
	a.supertypeSets = a.supertypeSets[:0]
	if len(a.nodeSupertypes) != 0 {
		clear(a.nodeSupertypes[:min(a.used, len(a.nodeSupertypes))])
	}
	for i := range a.nodeSlabs {
		slab := &a.nodeSlabs[i]
		if len(slab.supertypes) != 0 {
			clear(slab.supertypes[:min(slab.used, len(slab.supertypes))])
		}
	}
}

func (a *nodeArena) nodeSupertypeSlot(n *Node, write bool) *uint8 {
	if a == nil || n == nil {
		return nil
	}
	const nodeSize = unsafe.Sizeof(Node{})
	target := uintptr(unsafe.Pointer(n))
	if len(a.nodes) != 0 {
		base := uintptr(unsafe.Pointer(&a.nodes[0]))
		if target >= base && target < base+uintptr(len(a.nodes))*nodeSize {
			idx := int((target - base) / nodeSize)
			if len(a.nodeSupertypes) < len(a.nodes) {
				if !write {
					return nil
				}
				grown := make([]uint8, len(a.nodes))
				copy(grown, a.nodeSupertypes)
				a.nodeSupertypes = grown
			}
			return &a.nodeSupertypes[idx]
		}
	}
	for i := range a.nodeSlabs {
		slab := &a.nodeSlabs[i]
		if len(slab.data) == 0 {
			continue
		}
		base := uintptr(unsafe.Pointer(&slab.data[0]))
		if target < base || target >= base+uintptr(len(slab.data))*nodeSize {
			continue
		}
		idx := int((target - base) / nodeSize)
		if len(slab.supertypes) < len(slab.data) {
			if !write {
				return nil
			}
			grown := make([]uint8, len(slab.data))
			copy(grown, slab.supertypes)
			slab.supertypes = grown
		}
		return &slab.supertypes[idx]
	}
	return nil
}

func (a *nodeArena) nodeSupertypeMask(n *Node) uint32 {
	slot := a.nodeSupertypeSlot(n, false)
	if slot == nil {
		return 0
	}
	return a.supertypeSetMask(*slot)
}

func (a *nodeArena) setNodeSupertypeMask(n *Node, mask uint32) {
	slot := a.nodeSupertypeSlot(n, true)
	if slot == nil {
		return
	}
	*slot = a.internSupertypeSet(mask)
}

func (a *nodeArena) internSupertypeSet(mask uint32) uint8 {
	if a == nil || mask == 0 {
		return 0
	}
	for i, existing := range a.supertypeSets {
		if existing == mask {
			return uint8(i + 1)
		}
	}
	if len(a.supertypeSets) >= 255 {
		return 0
	}
	a.supertypeSets = append(a.supertypeSets, mask)
	return uint8(len(a.supertypeSets))
}

func (a *nodeArena) supertypeSetMask(index uint8) uint32 {
	if a == nil || index == 0 || int(index) > len(a.supertypeSets) {
		return 0
	}
	return a.supertypeSets[index-1]
}

func dependsOnColumnWords(count int) int {
	return (count + 63) / 64
}

func (a *nodeArena) resetNodeDependsOnColumn() {
	if a == nil {
		return
	}
	a.dependsOnColumnRecords = 0
	if len(a.nodeDependsOnColumn) != 0 {
		clear(a.nodeDependsOnColumn)
	}
	for i := range a.nodeSlabs {
		slab := &a.nodeSlabs[i]
		if len(slab.dependsOnColumn) != 0 {
			clear(slab.dependsOnColumn)
		}
	}
}

func (a *nodeArena) nodeDependsOnColumnSlot(n *Node, write bool) (*uint64, uint64) {
	if a == nil || n == nil {
		return nil, 0
	}
	const nodeSize = unsafe.Sizeof(Node{})
	target := uintptr(unsafe.Pointer(n))
	if len(a.nodes) != 0 {
		base := uintptr(unsafe.Pointer(&a.nodes[0]))
		if target >= base && target < base+uintptr(len(a.nodes))*nodeSize {
			idx := int((target - base) / nodeSize)
			words := dependsOnColumnWords(len(a.nodes))
			if len(a.nodeDependsOnColumn) < words {
				if !write {
					return nil, 0
				}
				grown := make([]uint64, words)
				copy(grown, a.nodeDependsOnColumn)
				a.nodeDependsOnColumn = grown
			}
			return &a.nodeDependsOnColumn[idx/64], uint64(1) << uint(idx%64)
		}
	}
	for i := range a.nodeSlabs {
		slab := &a.nodeSlabs[i]
		if len(slab.data) == 0 {
			continue
		}
		base := uintptr(unsafe.Pointer(&slab.data[0]))
		if target < base || target >= base+uintptr(len(slab.data))*nodeSize {
			continue
		}
		idx := int((target - base) / nodeSize)
		words := dependsOnColumnWords(len(slab.data))
		if len(slab.dependsOnColumn) < words {
			if !write {
				return nil, 0
			}
			grown := make([]uint64, words)
			copy(grown, slab.dependsOnColumn)
			slab.dependsOnColumn = grown
		}
		return &slab.dependsOnColumn[idx/64], uint64(1) << uint(idx%64)
	}
	return nil, 0
}

func (a *nodeArena) nodeDependsOnColumnBit(n *Node) bool {
	word, mask := a.nodeDependsOnColumnSlot(n, false)
	if word == nil {
		return false
	}
	return *word&mask != 0
}

func (a *nodeArena) setNodeDependsOnColumnBit(n *Node, depends bool) {
	if a == nil {
		return
	}
	if !depends && a.dependsOnColumnRecords == 0 {
		return
	}
	word, mask := a.nodeDependsOnColumnSlot(n, depends)
	if word == nil {
		return
	}
	if depends {
		if *word&mask == 0 {
			*word |= mask
			a.dependsOnColumnRecords++
		}
		return
	}
	*word &^= mask
}

// ============================================================================
// Lazy nodeViewBacking hooks
// ============================================================================

var nodeViewBackingPool struct {
	sync.Mutex
	free []nodeViewBacking
}

const maxRetainedNodeViewBackingBytes = 4 << 20
const compactViewChildIndex = -2

func takeNodeViewBacking() nodeViewBacking {
	nodeViewBackingPool.Lock()
	defer nodeViewBackingPool.Unlock()
	n := len(nodeViewBackingPool.free)
	if n == 0 {
		return nil
	}
	v := nodeViewBackingPool.free[n-1]
	nodeViewBackingPool.free[n-1] = nil
	nodeViewBackingPool.free = nodeViewBackingPool.free[:n-1]
	return v
}

func recycleNodeViewBacking(v nodeViewBacking) {
	if v.retainedBytes() > maxRetainedNodeViewBackingBytes {
		return
	}
	nodeViewBackingPool.Lock()
	defer nodeViewBackingPool.Unlock()
	if len(nodeViewBackingPool.free) < 4 {
		nodeViewBackingPool.free = append(nodeViewBackingPool.free, v)
	}
}

func drainNodeViewBackings() {
	nodeViewBackingPool.Lock()
	clear(nodeViewBackingPool.free[:cap(nodeViewBackingPool.free)])
	nodeViewBackingPool.free = nodeViewBackingPool.free[:0]
	nodeViewBackingPool.Unlock()
}

func reserveNodeViewMaterialization(a *nodeArena, count int) {
	remaining := count - len(a.nodes)
	for i := range a.nodeSlabs {
		remaining -= len(a.nodeSlabs[i].data)
	}
	ceiling := maxOverflowSlabGrowthBytes / int(nodeBytesForCap(1))
	for remaining > 0 {
		capacity := min(remaining, ceiling)
		a.nodeSlabs = append(a.nodeSlabs, nodeSlab{data: make([]Node, capacity)})
		a.allocatedBytes += nodeBytesForCap(capacity)
		remaining -= capacity
	}
}

type nodeViewBacking interface {
	childCount(*Node) int
	namedChildCount(*Node) int
	namedChild(*Node, int) *Node
	child(*Node, int) *Node
	children(*Node) []*Node
	parent(*Node) (*Node, int, bool)
	supertype(*Node) uint32
	equalTree(*Node, *Node, *Language) bool
	copyTree(*Tree) *Tree
	retainedBytes() uint64
	materialize()
	release()
}

func nodeViews(n *Node) nodeViewBacking {
	if n == nil || n.childIndex != compactViewChildIndex || n.ownerArena == nil {
		return nil
	}
	return n.ownerArena.views
}

func materializeNodeViews(n *Node) {
	if views := nodeViews(n); views != nil {
		views.materialize()
	}
}
