package gotreesitter

import "slices"

// queryNodeReader is the compile-time-specialized syntax-tree seam used by
// the non-streaming matcher. N and C are value types selected by the caller;
// concrete readers must not manufacture public *Node proxies for other tree
// backings.
//
// The type parameter keeps the hot matcher monomorphic. This is intentionally
// not a stored interface: reader calls do not box nodes while walking a tree.
type queryNodeReader[N comparable, C any] interface {
	IsNil(N) bool
	Symbol(N) Symbol
	IsNamed(N) bool
	IsMissing(N) bool
	// SupertypeMask returns the node\'s recorded hidden-supertype bits (see
	// Node.supertypeMask); a store without that record returns 0.
	SupertypeMask(N) uint32
	Type(N, *Language) string
	StartByte(N) uint32
	EndByte(N) uint32
	Text(N, []byte) string
	Parent(N) (N, bool)
	ChildCount(N) int
	Child(N, int) (N, bool)
	ChildNamed(N, int) (bool, bool)
	ChildCanMatch(*Query, *QueryStep, N, int, *Language) bool
	ChildHasField(N, int, FieldID, *Language) bool
	// childCanHaveLaterSiblingsWithField is can_have_later_siblings_with_this_field of
	// C's tree cursor for the child (C/tree_cursor.c:506-621); true when the reader cannot tell.
	childCanHaveLaterSiblingsWithField(N, int) bool
	HasChildWithField(N, FieldID, *Language) bool

	NewCapture(string, N) C
	CaptureName(C) string
	CaptureNode(C) N
	CaptureTextOverride(C) string
	SetCaptureTextOverride(*C, string)
	// CaptureRangeOverride returns the capture's #offset!-adjusted byte and
	// point range, and whether one has been set. See SetCaptureRangeOverride.
	CaptureRangeOverride(C) (startByte, endByte uint32, startPoint, endPoint Point, ok bool)
	// SetCaptureRangeOverride records an #offset!-adjusted range on the
	// capture, so downstream consumers report the adjusted range instead of
	// the underlying node's own (immutable) range.
	SetCaptureRangeOverride(*C, uint32, uint32, Point, Point)
}

// queryValueCapture is the compact-consumer capture representation. It keeps
// the reader's node value directly and therefore never requires a public Node
// proxy. Readers for alternate immutable stores can use this type unchanged.
type queryValueCapture[N comparable] struct {
	Name         string
	Node         N
	TextOverride string
	// HasRangeOverride, when true, means the four fields below replace the
	// node's own byte and point range. See QueryCapture's equivalent fields.
	HasRangeOverride   bool
	StartByteOverride  uint32
	EndByteOverride    uint32
	StartPointOverride Point
	EndPointOverride   Point
}

type queryReaderMatch[C any] struct {
	PatternIndex int
	Captures     []C
}

type queryReaderWorkItem[N comparable] struct {
	node     N
	parent   N
	childIdx int
	post     bool
}

// executeQueryWithReader is the sole non-streaming matcher traversal. dst and
// worklist are caller-owned reusable buffers; returned captures hold reader
// value nodes directly.
//
// scratch holds the buffers that reorder a pattern's matches when they need
// it; it is allocated on first use and returned, so callers that run queries
// repeatedly can keep it. It may be nil.
func executeQueryWithReader[N comparable, C any, R queryNodeReader[N, C]](q *Query, root N, lang *Language, source []byte, reader R, dst []queryReaderMatch[C], worklist []queryReaderWorkItem[N], scratch *queryOrderScratch[N, C]) ([]queryReaderMatch[C], []queryReaderWorkItem[N], *queryOrderScratch[N, C]) {
	dst = dst[:0]
	worklist = worklist[:0]
	if q == nil || lang == nil || reader.IsNil(root) {
		return dst, worklist, scratch
	}
	if q.rootCandidatesBySymbol == nil && q.rootFallbackCandidates == nil {
		q.buildRootPatternIndex()
	}
	worklist = append(worklist, queryReaderWorkItem[N]{node: root, childIdx: -1})
	for len(worklist) > 0 {
		last := len(worklist) - 1
		item := worklist[last]
		worklist = worklist[:last]
		node := item.node
		if reader.IsNil(node) {
			continue
		}
		if item.post {
			candidates := q.postorderPatternCandidates(lang.PublicSymbolForNamedness(reader.Symbol(node), reader.IsNamed(node)))
			candidates = mergePatternIndexLists(q.rootRepetitionPostPatterns, candidates)
			for _, patternIndex := range candidates {
				if q.isPatternDisabled(patternIndex) {
					continue
				}
				pattern := &q.patterns[patternIndex]
				budget := newQueryMatchBudget(defaultQueryMatchWorkBudget)
				var captureSets [][]C
				if pattern.steps[0].quantifier == queryQuantifierZeroOrMore || pattern.steps[0].quantifier == queryQuantifierOneOrMore {
					captureSets = matchPatternPostorderAllWithReader(q, pattern, node, item.parent, item.childIdx, lang, source, budget, reader)
				} else {
					captureSets, scratch = matchPatternAllWithReader(q, pattern, node, lang, source, budget, scratch, reader)
				}
				for _, captures := range captureSets {
					dst = append(dst, queryReaderMatch[C]{PatternIndex: patternIndex, Captures: captures})
				}
			}
			continue
		}
		if q.hasPostorderPatterns() {
			worklist = append(worklist, queryReaderWorkItem[N]{node: node, parent: item.parent, childIdx: item.childIdx, post: true})
		}
		for index := reader.ChildCount(node) - 1; index >= 0; index-- {
			child, ok := reader.Child(node, index)
			if ok {
				worklist = append(worklist, queryReaderWorkItem[N]{node: child, parent: node, childIdx: index})
			}
		}
		for _, patternIndex := range q.rootPatternCandidates(lang.PublicSymbolForNamedness(reader.Symbol(node), reader.IsNamed(node))) {
			if q.isPatternDisabled(patternIndex) {
				continue
			}
			pattern := &q.patterns[patternIndex]
			var captures [][]C
			captures, scratch = matchPatternAllWithReader(q, pattern, node, lang, source, newQueryMatchBudget(defaultQueryMatchWorkBudget), scratch, reader)
			for _, set := range captures {
				dst = append(dst, queryReaderMatch[C]{PatternIndex: patternIndex, Captures: set})
			}
		}
	}
	return dst, worklist, scratch
}

// publicQueryReader preserves the public Node/QueryCapture representation as
// one concrete specialization of the shared matcher.
type publicQueryReader struct{}

func (publicQueryReader) IsNil(node *Node) bool                  { return node == nil }
func (publicQueryReader) Symbol(node *Node) Symbol               { return node.Symbol() }
func (publicQueryReader) IsNamed(node *Node) bool                { return node.IsNamed() }
func (publicQueryReader) SupertypeMask(node *Node) uint32        { return node.supertypeMask() }
func (publicQueryReader) IsMissing(node *Node) bool              { return node.IsMissing() }
func (publicQueryReader) Type(node *Node, lang *Language) string { return node.Type(lang) }
func (publicQueryReader) StartByte(node *Node) uint32            { return node.StartByte() }
func (publicQueryReader) EndByte(node *Node) uint32              { return node.EndByte() }
func (publicQueryReader) Text(node *Node, source []byte) string  { return node.Text(source) }
func (publicQueryReader) Parent(node *Node) (*Node, bool) {
	if node == nil {
		return nil, false
	}
	parent := node.Parent()
	return parent, parent != nil
}
func (publicQueryReader) ChildCount(node *Node) int {
	return nodeChildCountNoMaterialize(node)
}
func (publicQueryReader) Child(node *Node, index int) (*Node, bool) {
	entry, ok := nodeChildEntryAtNoMaterialize(node, index)
	if !ok {
		return nil, false
	}
	if child := stackEntryNode(entry); child != nil {
		return child, true
	}
	child := nodeChildAtForReason(node, index, materializeForQuery)
	return child, child != nil
}
func (publicQueryReader) ChildNamed(node *Node, index int) (bool, bool) {
	entry, ok := nodeChildEntryAtNoMaterialize(node, index)
	return ok && stackEntryNodeIsNamed(entry), ok
}
func (publicQueryReader) ChildCanMatch(q *Query, step *QueryStep, parent *Node, index int, lang *Language) bool {
	entry, ok := nodeChildEntryAtNoMaterialize(parent, index)
	return ok && q.stackEntryCanMatchStep(step, entry, lang)
}
func (publicQueryReader) ChildHasField(parent *Node, index int, field FieldID, lang *Language) bool {
	if field == 0 {
		return true
	}
	if parent == nil || lang == nil || int(field) <= 0 || int(field) >= len(lang.FieldNames) {
		return false
	}
	name := lang.FieldNames[field]
	if a := parent.ownerArena; a != nil && a.ccore != nil { // a tree built by internal/ccore: C's query engine reads the cursor's field
		if v, ok := nodeViews(parent).(nodeFieldBacking); ok {
			return name != "" && v.cursorFieldAt(parent, index) == field
		}
		if fid, ok := a.ccore.cursorField(parent, index); ok {
			return name != "" && fid == field
		}
	}
	return name != "" && parent.FieldNameForChild(index, lang) == name
}

// queryChildCanHaveLaterSiblingsWithField is the can_have_later_siblings_with_this_field
// answer of C's tree cursor for the i-th child (C/tree_cursor.c:506-621). It is true for a
// tree the core did not build: only the core knows the hidden levels the answer reads.
func queryChildCanHaveLaterSiblingsWithField(parent *Node, index int) bool {
	if parent == nil || index < 0 {
		return true
	}
	if a := parent.ownerArena; a != nil && a.ccore != nil {
		if v := ccoreViewsOf(parent); v != nil {
			return v.cursorLaterAt(parent, index)
		}
		if e := a.ccore.extras[parent]; e != nil {
			_, stopped := slices.BinarySearch(e.queryStops, uint32(index))
			return !stopped
		}
	}
	return true
}

func (publicQueryReader) childCanHaveLaterSiblingsWithField(parent *Node, index int) bool {
	return queryChildCanHaveLaterSiblingsWithField(parent, index)
}

func (r publicQueryReader) HasChildWithField(parent *Node, field FieldID, lang *Language) bool {
	if parent == nil {
		return false
	}
	if a := parent.ownerArena; a != nil && a.ccore != nil { // C answers an absent-field constraint with ts_node_child_by_field_id
		if v, ok := nodeViews(parent).(nodeFieldBacking); ok {
			return v.childByField(parent, field) != nil
		}
		if _, found, ok := a.ccore.lookupChild(parent, field); ok {
			return found
		}
	}
	for index := 0; index < r.ChildCount(parent); index++ {
		if r.ChildHasField(parent, index, field, lang) {
			return true
		}
	}
	return false
}
func (publicQueryReader) NewCapture(name string, node *Node) QueryCapture {
	return QueryCapture{Name: name, Node: node}
}
func (publicQueryReader) CaptureName(capture QueryCapture) string { return capture.Name }
func (publicQueryReader) CaptureNode(capture QueryCapture) *Node  { return capture.Node }
func (publicQueryReader) CaptureTextOverride(capture QueryCapture) string {
	return capture.TextOverride
}
func (publicQueryReader) SetCaptureTextOverride(capture *QueryCapture, text string) {
	capture.TextOverride = text
}
func (publicQueryReader) CaptureRangeOverride(capture QueryCapture) (uint32, uint32, Point, Point, bool) {
	if !capture.hasRangeOverride {
		return 0, 0, Point{}, Point{}, false
	}
	return capture.startByteOverride, capture.endByteOverride, capture.startPointOverride, capture.endPointOverride, true
}
func (publicQueryReader) SetCaptureRangeOverride(capture *QueryCapture, startByte, endByte uint32, startPoint, endPoint Point) {
	capture.hasRangeOverride = true
	capture.startByteOverride = startByte
	capture.endByteOverride = endByte
	capture.startPointOverride = startPoint
	capture.endPointOverride = endPoint
}
