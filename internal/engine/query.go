package engine

import (
	"fmt"
	"regexp"
	"slices"
	"sync"

	"github.com/odvcencio/gotreesitter/internal/query"
)

// Query holds compiled patterns parsed from a tree-sitter .scm query file.
// It can be executed against a syntax tree to find matching nodes and
// return captured names.
//
// Query is safe for concurrent calls to Execute, ExecuteInto, ExecuteNode, and
// Exec after construction. Each goroutine must use its own QueryCursor and any
// ExecuteInto destination slice must remain caller-owned. The mutating methods
// DisableCapture and DisablePattern are NOT safe to call concurrently with
// execution (or with each other); call them before sharing the Query.
type Query struct {
	patterns []Pattern
	captures []string // capture name by index
	strings  []string // string literals by index

	disabledPatternIdx  map[int]struct{}
	disabledCaptureName map[string]struct{}

	source       string
	lang         *Language
	coreOnce     sync.Once
	coreQuery    *query.Query
	coreMeta     []corePatternMeta
	coreArmPreds []coreArmPredGroup
	coreOK       bool
}

// Pattern is a single top-level S-expression pattern in a query.
type Pattern struct {
	startByte  uint32
	endByte    uint32
	steps      []QueryStep
	predicates []QueryPredicate
}

// QueryStep is one matching instruction within a pattern.
type QueryStep struct {
	symbol Symbol  // node type to match, or 0 for wildcard
	field  FieldID // required field on parent, or 0
	// supertype, when set, requires the node to sit under that hidden
	// supertype (Node.hasSupertype). A supertype node pattern compiles to a
	// wildcard step with supertype set, and `super/sub` keeps symbol = sub,
	// as in the C query parser.
	supertype       Symbol
	absentFields    []FieldID       // fields that must be absent on this node
	captureIDs      []int           // all captures in declaration order
	groupCaptureIDs []int           // outer captures attached to a synthetic grouped-sibling root
	isNamed         bool            // whether we expect a named node
	depth           int             // nesting depth (0 = top-level node in pattern)
	quantifier      queryQuantifier // ?, *, + (default: exactly one)
	anchorBefore    bool            // '.' before this step (first child / immediate sibling)
	anchorAfter     bool            // '.' after this step (last child)
	synthetic       bool            // true for grouping roots that do not correspond to a query node
	// For alternation steps, alternatives lists the alternative symbols
	// that can match at this position. If non-nil, symbol is ignored.
	alternatives []alternativeSymbol
	// textMatch is for string literal matching ("func", "return", etc.).
	// When non-empty, we match anonymous nodes whose symbol name equals this.
	textMatch string
	// isMissing marks a step compiled from the special "MISSING" node
	// pattern ((MISSING), (MISSING kind), or (MISSING "token")). Such a
	// step only matches nodes for which Node.IsMissing() is true, in
	// addition to any symbol/textMatch constraint carried above.
	isMissing bool
}

type queryQuantifier uint8

const (
	queryQuantifierOne queryQuantifier = iota
	queryQuantifierZeroOrOne
	queryQuantifierZeroOrMore
	queryQuantifierOneOrMore
)

type queryPredicateType uint8

const (
	predicateEq queryPredicateType = iota
	predicateNotEq
	predicateMatch
	predicateNotMatch
	predicateAnyOf
	predicateNotAnyOf
	predicateLuaMatch
	predicateHasAncestor
	predicateNotHasAncestor
	predicateHasParent
	predicateNotHasParent
	predicateIs
	predicateIsNot
	predicateSet
	predicateOffset
	predicateAnyEq
	predicateAnyNotEq
	predicateAnyMatch
	predicateAnyNotMatch
	predicateSelectAdjacent
	predicateStrip
	predicateCount      // #count? @cap op value
	predicateIsExported // #is-exported? @cap
)

// QueryPredicate is a post-match constraint attached to a pattern.
// Supported forms:
//   - (#eq? @a @b)
//   - (#eq? @a "literal")
//   - (#not-eq? @a @b)
//   - (#not-eq? @a "literal")
//   - (#match? @a "regex")
//   - (#not-match? @a "regex")
//   - (#lua-match? @a "lua-pattern")
//   - (#not-lua-match? @a "lua-pattern")
//   - (#contains? @a "text")
//   - (#not-contains? @a "text")
//   - (#any-of? @a "v1" "v2" ...)
//   - (#not-any-of? @a "v1" "v2" ...)
//   - (#any-eq? @a "literal"), (#any-eq? @a @b)
//   - (#any-not-eq? @a "literal"), (#any-not-eq? @a @b)
//   - (#any-match? @a "regex")
//   - (#any-not-match? @a "regex")
//   - (#has-ancestor? @a type ...)
//   - (#not-has-ancestor? @a type ...)
//   - (#has-parent? @a type ...)
//   - (#not-has-parent? @a type ...)
//   - (#is? ...), (#is-not? ...)
//   - (#set! key value), (#set! @a key value), (#offset! @cap ...)
//   - (#count? @a op value)       -- op: >, <, >=, <=, ==, !=
//   - (#is-exported? @a)
type QueryPredicate struct {
	kind queryPredicateType

	leftCapture  string
	rightCapture string // optional for #eq? / #not-eq?
	// optional property/name token for #is? / #is-not?.
	property   string
	literal    string // literal or regex source
	values     []string
	regex      *regexp.Regexp
	offset     [4]int // #offset! start_row start_col end_row end_col
	countOp    string // for #count?: ">", "<", ">=", "<=", "==", "!="
	countValue int    // for #count?

	allowMissing bool // true when scoped under a child pattern that may match zero times
}

// QueryPropertyPredicate is host-consumable metadata for an inert #is? or
// #is-not? predicate. Property is the queried property name, Capture is the
// optional capture name without its leading '@', and Positive distinguishes
// #is? from #is-not?. Property predicates do not filter query matches.
type QueryPropertyPredicate struct {
	Property string
	Capture  string
	Positive bool
}

// PropertyPredicate exposes p when it represents #is? or #is-not? metadata.
// Other predicate kinds return ok=false.
func (p QueryPredicate) PropertyPredicate() (property QueryPropertyPredicate, ok bool) {
	switch p.kind {
	case predicateIs:
		return QueryPropertyPredicate{Property: p.property, Capture: p.leftCapture, Positive: true}, true
	case predicateIsNot:
		return QueryPropertyPredicate{Property: p.property, Capture: p.leftCapture, Positive: false}, true
	default:
		return QueryPropertyPredicate{}, false
	}
}

// alternativeSymbol is one branch of an alternation like [(true) (false)].
type alternativeSymbol struct {
	symbol    Symbol
	isNamed   bool
	isMissing bool
	// supertype mirrors QueryStep.supertype for a branch.
	supertype Symbol
	// field constrains this branch to a child with the given parent field ID.
	// It is only evaluated when the alternation step is matched as a child.
	field FieldID
	// textMatch for string alternatives like "func"
	textMatch  string
	captureIDs []int
	// steps/predicates represent a complex branch like
	// [(function_declaration name: (identifier) @name) ...].
	steps      []QueryStep
	predicates []QueryPredicate
}

// QueryMatch represents a successful pattern match with its captures.
type QueryMatch struct {
	PatternIndex int
	Captures     []QueryCapture
}

// QueryCapture is a single captured node within a match.
type QueryCapture struct {
	CaptureName string
	Node        *Node
	// override is what a directive replaced; nil for most captures.
	override *captureOverride
}

// captureOverride holds what the #strip! and #offset! directives replace in a capture.
type captureOverride struct {
	text                 string // when not empty, the text of the capture
	hasRange             bool   // the range below replaces that of the node
	startByte, endByte   uint32
	startPoint, endPoint Point
}

// Text returns the effective text for this capture. If TextOverride is set
// (e.g. by the #strip! directive), it is returned. Otherwise, if the
// #offset! directive adjusted the capture's range, the source text for that
// adjusted range is returned. Otherwise the node's own source text is
// returned.
func (c QueryCapture) Text(source []byte) string {
	if o := c.override; o != nil {
		if o.text != "" {
			return o.text
		}
		if o.hasRange {
			if source == nil || o.endByte < o.startByte || uint64(o.endByte) > uint64(len(source)) {
				return ""
			}
			return string(source[o.startByte:o.endByte])
		}
	}
	if c.Node == nil {
		return ""
	}
	return c.Node.Text(source)
}

// ByteRange returns the effective start and end byte offsets for this
// capture. If the #offset! directive adjusted the capture, the adjusted
// range is returned; otherwise the underlying node's own byte range is
// returned.
func (c QueryCapture) ByteRange() (start, end uint32) {
	if o := c.override; o != nil && o.hasRange {
		return o.startByte, o.endByte
	}
	if c.Node == nil {
		return 0, 0
	}
	return c.Node.StartByte(), c.Node.EndByte()
}

// PointRange returns the effective start and end point for this capture, the
// same way ByteRange returns byte offsets.
func (c QueryCapture) PointRange() (start, end Point) {
	if o := c.override; o != nil && o.hasRange {
		return o.startPoint, o.endPoint
	}
	if c.Node == nil {
		return Point{}, Point{}
	}
	return c.Node.StartPoint(), c.Node.EndPoint()
}

// Range returns this capture's effective range as a Range value. It composes
// ByteRange and PointRange, so it honors a range adjusted by the #offset!
// directive the same way both do. Callers that only need the resulting
// Range value, such as an outline or a tags consumer, use this instead of
// reading the range off the underlying node.
func (c QueryCapture) Range() Range {
	startByte, endByte := c.ByteRange()
	startPoint, endPoint := c.PointRange()
	return Range{StartByte: startByte, EndByte: endByte, StartPoint: startPoint, EndPoint: endPoint}
}

// UTF16Range returns this capture's effective range in UTF-16 code-unit
// coordinates for trees produced by UTF-16 parse APIs. It honors a range
// adjusted by the #offset! directive the same way ByteRange does.
func (c QueryCapture) UTF16Range(tree *Tree) (UTF16Range, bool) {
	if o := c.override; o != nil && o.hasRange {
		if tree == nil {
			return UTF16Range{}, false
		}
		return tree.UTF16RangeForByteRange(o.startByte, o.endByte)
	}
	if c.Node == nil {
		return UTF16Range{}, false
	}
	return tree.UTF16RangeForNode(c.Node)
}

type queryUnknownNodeTypeError struct {
	name string
}

func (e queryUnknownNodeTypeError) Error() string {
	return fmt.Sprintf("query: unknown node type %q", e.name)
}

// QueryCursor incrementally walks a node subtree and yields matches one by one.
// It is the streaming counterpart to Query.Execute and avoids materializing all
// matches up front.
// QueryCursor is not safe for concurrent use.
type QueryCursor struct {
	query  *Query
	lang   *Language
	source []byte

	hasByteRange bool
	startByte    uint32
	endByte      uint32

	hasPointRange bool
	startPoint    Point
	endPoint      Point

	// What SetContainingByteRange and SetContainingPointRange got: start and end. The zero
	// value is the whole text.
	containingBytes  [2]uint32
	containingPoints [2]query.Point

	// captureStarted is true once NextCapture has run since the last
	// NextMatch; NextMatch then removes the matches it started.
	captureStarted bool
	// captureMatchIDEnd is one past the largest core match id that
	// NextCapture has counted against the match limit. Core ids grow by
	// one each time NextCapture or NextMatch first returns a match
	// (C/query.c:4677, 4832), so a larger id is a new match.
	captureMatchIDEnd uint32
	// predOK caches the last match whose predicates passed, keyed by id,
	// state serial and capture count. Copies of a state share the match
	// id and can hold different captures, so id and count alone do not
	// identify a capture list. The serial does: it is unique to one state
	// for the cursor run, and a state's capture list only grows by append
	// while the state lives, so the same serial and count always hold the
	// same captures.
	predOKID     uint32
	predOKSerial uint64
	predOKLen    int
	predOKValid  bool
	// captureScratch and directiveScratch are reused per capture.
	captureScratch   []QueryCapture
	directiveScratch directiveCaptureScratch

	matchLimit        uint32
	matchCount        uint32
	limitProbePending bool
	didExceedMatchLim bool

	workBudget         int
	workBudgetExplicit bool

	hasMaxStartDepth bool
	maxStartDepth    uint32

	coreOwner      *treeOwner
	coreStartNode  *Node
	coreQuery      *query.Query
	coreMeta       []corePatternMeta
	coreArmPreds   []coreArmPredGroup
	coreCursor     *query.Cursor
	coreNodeCursor *rootNodeQueryCursor
	coreNodes      captureNodes
	coreCapSlab    []QueryCapture
	coreInitDone   bool
	coreActive     bool

	done bool
}

type queryExecBuffer struct {
	matches        []QueryMatch
	coreCursor     *query.Cursor
	coreNodeCursor *rootNodeQueryCursor
}

// NewQuery compiles query source (tree-sitter .scm format) against a language.
// It returns an error if the query syntax is invalid or references unknown
// node types or field names.
//
// NewQuery is a thin call to NewQueryWithOptions with no options; its
// signature and behavior are unchanged from before NewQueryWithOptions
// existed. See NewQueryWithOptions to opt into WithStrictPatternValidation.
func NewQuery(source string, lang *Language) (*Query, error) {
	return NewQueryWithOptions(source, lang)
}

// NewQueryWithOptions compiles query source the same way NewQuery does, plus
// any QueryOptions. opts is empty in every existing call site through
// NewQuery and defaults to NewQuery's exact behavior; see
// WithStrictPatternValidation for the one option currently defined.
func NewQueryWithOptions(source string, lang *Language, opts ...QueryOption) (*Query, error) {
	var cfg queryCompileOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	p := &queryParser{
		input: source,
		lang:  lang,
		q: &Query{
			captures: []string{},
			source:   source,
			lang:     lang,
		},
	}
	if err := p.parse(); err != nil {
		return nil, err
	}
	if cfg.strictPatternValidation {
		if issues := ValidateQueryPatterns(lang, p.q); len(issues) > 0 {
			return nil, fmt.Errorf("%s", issues[0].String())
		}
	}
	return p.q, nil
}

// Execute runs the query against a syntax tree and returns all matches.
func (q *Query) Execute(tree *Tree) []QueryMatch {
	if tree == nil {
		return nil
	}
	return q.executeNode(tree.RootNode(), tree.Language(), tree.Source())
}

// ExecuteInto runs the query against a syntax tree, appending matches into
// dst and returning the updated slice. Callers can pre-allocate or reuse dst
// across calls to eliminate the per-call slice allocation from Execute.
//
// Example:
//
//	var buf []QueryMatch
//	for _, tree := range trees {
//	    buf = q.ExecuteInto(tree, buf[:0])
//	    process(buf)
//	}
func (q *Query) ExecuteInto(tree *Tree, dst []QueryMatch) []QueryMatch {
	if tree == nil {
		return dst
	}
	return q.executeNodeInto(tree.RootNode(), tree.Language(), tree.Source(), dst)
}

// ExecuteNode runs the query starting from a specific node.
//
// source is required for text predicates (like #eq? / #match?); pass the
// originating source bytes for correct predicate evaluation.
func (q *Query) ExecuteNode(node *Node, lang *Language, source []byte) []QueryMatch {
	return q.executeNode(node, lang, source)
}

// defaultQueryMatchWorkBudget bounds the steps of the attempt to match one pattern at one node.
// It is far above what any sensible pattern needs on a node with fewer than 64 children, and
// ends an exponential search within a few milliseconds.
const defaultQueryMatchWorkBudget = 1_000_000

// Exec creates a streaming cursor over matches rooted at node.
func (q *Query) Exec(node *Node, lang *Language, source []byte) *QueryCursor {
	c := &QueryCursor{
		query:         q,
		lang:          lang,
		source:        source,
		workBudget:    defaultQueryMatchWorkBudget,
		coreStartNode: node,
	}
	if node != nil {
		if o := ccoreDirectOwnerOf(node); o != nil && o.lang == lang {
			c.coreOwner = o
		}
	}
	return c
}

// SetByteRange restricts matches to nodes that intersect [startByte, endByte).
// As in tree-sitter C, endByte == 0 is the unbounded-end sentinel.
func (c *QueryCursor) SetByteRange(startByte, endByte uint32) {
	if endByte == 0 {
		endByte = ^uint32(0)
	}
	c.setByteRangeExact(startByte, endByte)
}

// setByteRangeExact stores an exact half-open byte range. Unlike the public C-
// compatible setter, a zero end remains zero; the UTF-16 adapter needs this to
// represent an actual empty range at the beginning of a document.
func (c *QueryCursor) setByteRangeExact(startByte, endByte uint32) bool {
	if c == nil || endByte < startByte {
		return false
	}
	c.hasByteRange = true
	c.startByte = startByte
	c.endByte = endByte
	if c.coreCursor != nil {
		c.coreCursor.SetByteRangeExact(startByte, endByte)
	}
	if c.coreNodeCursor != nil {
		c.coreNodeCursor.SetByteRangeExact(startByte, endByte)
	}
	return true
}

func pointRangeEndSentinel(endPoint Point) Point {
	if endPoint == (Point{}) {
		return Point{Row: ^uint32(0), Column: ^uint32(0)}
	}
	return endPoint
}

func (c *QueryCursor) setPointRangeExact(startPoint, endPoint Point) bool {
	if c == nil || pointLessThan(endPoint, startPoint) {
		return false
	}
	c.hasPointRange = true
	c.startPoint = startPoint
	c.endPoint = endPoint
	if c.coreCursor != nil {
		c.coreCursor.SetPointRangeExact(
			query.Point{Row: startPoint.Row, Column: startPoint.Column},
			query.Point{Row: endPoint.Row, Column: endPoint.Column},
		)
	}
	if c.coreNodeCursor != nil {
		c.coreNodeCursor.SetPointRangeExact(
			query.Point{Row: startPoint.Row, Column: startPoint.Column},
			query.Point{Row: endPoint.Row, Column: endPoint.Column},
		)
	}
	return true
}

// SetUTF16Range restricts matches to nodes that intersect the given UTF-16
// code-unit range. tree must have been produced by a UTF-16 parse API.
func (c *QueryCursor) SetUTF16Range(tree *Tree, startCodeUnit, endCodeUnit uint32) bool {
	if c == nil || tree == nil || endCodeUnit < startCodeUnit {
		return false
	}
	startByte, ok := tree.UTF8ByteForUTF16Offset(startCodeUnit)
	if !ok {
		return false
	}
	endByte, ok := tree.UTF8ByteForUTF16Offset(endCodeUnit)
	if !ok {
		return false
	}
	return c.setByteRangeExact(startByte, endByte)
}

// SetPointRange restricts matches to nodes that intersect [startPoint, endPoint).
// As in tree-sitter C, an all-zero end point is the unbounded-end sentinel.
func (c *QueryCursor) SetPointRange(startPoint, endPoint Point) {
	c.setPointRangeExact(startPoint, pointRangeEndSentinel(endPoint))
}

// SetContainingByteRange restricts matches to those that lie in [startByte, endByte) with all
// their nodes. SetByteRange only asks that a match touches its range. The two work together: to
// find what touches line 5000 without looking at a match that is longer than some hundred lines,
// set lines 4500 to 5500 here. An endByte of 0 stands for the end of the text. If the range ends
// before it starts, SetContainingByteRange returns false and changes nothing.
func (c *QueryCursor) SetContainingByteRange(startByte, endByte uint32) bool {
	if c == nil || endByte != 0 && endByte < startByte {
		return false
	}
	c.containingBytes = [2]uint32{startByte, endByte}
	if c.coreCursor != nil {
		c.coreCursor.SetContainingByteRange(startByte, endByte)
	}
	if c.coreNodeCursor != nil {
		c.coreNodeCursor.SetContainingByteRange(startByte, endByte)
	}
	return true
}

// SetContainingPointRange is SetContainingByteRange for the range [startPoint, endPoint). An
// endPoint of row 0 and column 0 stands for the end of the text.
func (c *QueryCursor) SetContainingPointRange(startPoint, endPoint Point) bool {
	if c == nil || endPoint != (Point{}) && pointLessThan(endPoint, startPoint) {
		return false
	}
	c.containingPoints = [2]query.Point{{Row: startPoint.Row, Column: startPoint.Column}, {Row: endPoint.Row, Column: endPoint.Column}}
	if c.coreCursor != nil {
		c.coreCursor.SetContainingPointRange(c.containingPoints[0], c.containingPoints[1])
	}
	if c.coreNodeCursor != nil {
		c.coreNodeCursor.SetContainingPointRange(c.containingPoints[0], c.containingPoints[1])
	}
	return true
}

// SetMatchLimit sets the maximum number of matches this cursor can return.
// A limit of 0 means unlimited.
func (c *QueryCursor) SetMatchLimit(limit uint32) {
	if c == nil {
		return
	}
	c.matchLimit = limit
	c.didExceedMatchLim = false
	c.limitProbePending = limit > 0 && c.matchCount >= limit
}

// DidExceedMatchLimit reports whether query execution had additional matches
// beyond the configured match limit.
func (c *QueryCursor) DidExceedMatchLimit() bool {
	if c == nil {
		return false
	}
	return c.didExceedMatchLim
}

// SetMatchWorkBudget bounds the number of enumeration steps the matcher may
// take per (pattern,node) attempt, guarding against pathological O(2^n)
// queries. A limit of 0 means unlimited. The default is defaultQueryMatchWorkBudget.
// On exhaustion the cursor returns bounded partial results and DidExceedMatchLimit
// reports true, mirroring C tree-sitter's over-limit behavior.
func (c *QueryCursor) SetMatchWorkBudget(limit int) {
	if c == nil {
		return
	}
	c.workBudget = limit
	c.workBudgetExplicit = true
	if c.coreCursor != nil {
		c.coreCursor.SetAttemptWorkBudget(0)
		if limit > 0 {
			c.coreCursor.SetWorkBudget(uint64(limit))
		} else {
			c.coreCursor.SetWorkBudget(0)
		}
	}
	if c.coreNodeCursor != nil {
		c.coreNodeCursor.SetAttemptWorkBudget(0)
		if limit > 0 {
			c.coreNodeCursor.SetWorkBudget(uint64(limit))
		} else {
			c.coreNodeCursor.SetWorkBudget(0)
		}
	}
}

// SetMaxStartDepth limits the depth at which new matches can begin.
// Depth 0 means only the starting node passed to Exec.
func (c *QueryCursor) SetMaxStartDepth(depth uint32) {
	if c == nil {
		return
	}
	c.hasMaxStartDepth = true
	c.maxStartDepth = depth
	if c.coreCursor != nil {
		c.coreCursor.SetMaxStartDepth(depth)
	}
	if c.coreNodeCursor != nil {
		c.coreNodeCursor.SetMaxStartDepth(depth)
	}
}

func (q *Query) executeNode(root *Node, lang *Language, source []byte) []QueryMatch {
	if root == nil || lang == nil {
		return nil
	}
	var buf queryExecBuffer
	return q.executeNodeIntoBuffer(root, lang, source, &buf)
}

func (q *Query) executeNodeInto(root *Node, lang *Language, source []byte, dst []QueryMatch) []QueryMatch {
	if q == nil || root == nil || lang == nil {
		return dst
	}
	if root.owner != nil && root.owner.released.Load() {
		return dst
	}
	if o := ccoreDirectOwnerOf(root); o != nil && o.lang == lang {
		if result, _, ok := o.executeQueryWithCursor(q, root, lang, source, dst, nil); ok {
			return result
		}
	}
	result, _, _ := q.executeNodesWithCursor(root, lang, source, dst, nil)
	return result
}

func (q *Query) executeNodeIntoBuffer(root *Node, lang *Language, source []byte, buf *queryExecBuffer) []QueryMatch {
	if buf == nil {
		return q.executeNode(root, lang, source)
	}
	buf.matches = buf.matches[:0]
	if q == nil || root == nil || lang == nil {
		return buf.matches
	}
	if root.owner != nil && root.owner.released.Load() {
		return buf.matches
	}
	if o := ccoreDirectOwnerOf(root); o != nil && o.lang == lang {
		var ok bool
		if buf.matches, buf.coreCursor, ok = o.executeQueryWithCursor(q, root, lang, source, buf.matches, buf.coreCursor); ok {
			return buf.matches
		}
	}
	matches, nc, _ := q.executeNodesWithCursor(root, lang, source, buf.matches, buf.coreNodeCursor)
	buf.matches = matches
	buf.coreNodeCursor = nc
	return matches
}

// filterDisabledCaptures drops captures whose name DisableCapture removed
// from a finished match's captures, after predicates and directives have
// already evaluated the full set. DisableCapture's doc comment promises
// matching is unchanged; this keeps that promise by filtering only the
// returned output, not the captures predicates see while matching runs.
func (q *Query) filterDisabledCaptures(captures []QueryCapture) []QueryCapture {
	if len(q.disabledCaptureName) == 0 || len(captures) == 0 {
		return captures
	}
	out := captures[:0]
	for _, capture := range captures {
		if !q.isCaptureDisabled(capture.CaptureName) {
			out = append(out, capture)
		}
	}
	return out
}

// NextMatch yields the next query match from the cursor.
func (c *QueryCursor) NextMatch() (QueryMatch, bool) {
	if c == nil || c.done || c.query == nil || c.lang == nil {
		return QueryMatch{}, false
	}

	// If callers mix NextCapture and NextMatch, NextMatch skips every match
	// that NextCapture has returned a capture from. C's next_match would
	// return such a match again with all its captures (C/query.c:4652-4694).
	if c.captureStarted {
		c.captureStarted = false
		if c.coreCursor != nil {
			c.coreCursor.RemoveStartedMatches()
		}
		if c.coreNodeCursor != nil {
			c.coreNodeCursor.RemoveStartedMatches()
		}
	}

	if c.matchLimit == 0 {
		return c.nextMatchRaw()
	}

	if c.matchCount < c.matchLimit {
		m, ok := c.nextMatchRaw()
		if !ok {
			return QueryMatch{}, false
		}
		c.matchCount++
		if c.matchCount == c.matchLimit {
			c.limitProbePending = true
		}
		return m, true
	}

	if c.limitProbePending {
		_, ok := c.nextMatchRaw()
		if ok {
			c.didExceedMatchLim = true
		}
		c.limitProbePending = false
	}
	c.done = true
	return QueryMatch{}, false
}

func (c *QueryCursor) nextMatchRaw() (QueryMatch, bool) {
	if c == nil || c.done || c.query == nil || c.lang == nil {
		return QueryMatch{}, false
	}
	if !c.coreInitDone {
		if !c.initCore() {
			c.done = true
			return QueryMatch{}, false
		}
	}
	if !c.coreActive {
		c.done = true
		return QueryMatch{}, false
	}
	return c.nextMatchCore()
}

// NextCapture yields the next capture in document order across all matches.
// The order is by the start byte of the capture, then by pattern index, as
// C ts_query_cursor_next_capture does (C/query.c:4736-4872).
// Predicates are checked on the captures the match holds when a capture is
// returned. A match that fails is dropped. Captures of it that were already
// returned stay returned. So NextCapture can drop a match that NextMatch
// returns.
// Captures outside the cursor's range are skipped.
// One node can be returned more than once: each match that captures it
// returns it, including matches that never finish. Matches that split
// from one match after the node was returned share that return, so a
// node can also come back fewer times than NextMatch matches hold it.
// A call to NextMatch after NextCapture skips the matches NextCapture
// started. This differs from C.
// SetMatchLimit counts each match once, on its first capture that passes
// the predicates. This count happens even if that capture is then dropped
// by a directive or disabled. The stream ends at the first capture of the
// match after the limit.
func (c *QueryCursor) NextCapture() (QueryCapture, bool) {
	if c == nil || c.done || c.query == nil || c.lang == nil {
		return QueryCapture{}, false
	}
	if !c.coreInitDone && !c.initCore() {
		c.done = true
		return QueryCapture{}, false
	}
	if !c.coreActive {
		c.done = true
		return QueryCapture{}, false
	}
	c.captureStarted = true
	for {
		capture, matchID, dropped, ok := c.nextCaptureCore()
		if !ok {
			return QueryCapture{}, false
		}
		if matchID >= c.captureMatchIDEnd {
			if c.matchLimit > 0 && c.matchCount >= c.matchLimit {
				c.didExceedMatchLim = true
				c.limitProbePending = false
				c.done = true
				return QueryCapture{}, false
			}
			c.matchCount++
			if c.matchLimit > 0 && c.matchCount == c.matchLimit {
				c.limitProbePending = true
			}
			c.captureMatchIDEnd = matchID + 1
		}
		if dropped {
			continue
		}
		if c.query.isCaptureDisabled(capture.CaptureName) {
			continue
		}
		return capture, true
	}
}

// predicatesPassedFor reports whether the last predicate check that passed
// was for the state with this id and serial holding n captures. Id and
// count alone are not enough, because copies share an id and can hold
// different captures at the same count. The serial identifies the state,
// and its capture list only grows by append while it lives, so a hit has
// checked exactly these captures.
func (c *QueryCursor) predicatesPassedFor(id uint32, serial uint64, n int) bool {
	return c.predOKValid && c.predOKID == id && c.predOKSerial == serial && c.predOKLen == n
}

func (c *QueryCursor) notePredicatesPassed(id uint32, serial uint64, n int) {
	c.predOKID, c.predOKSerial, c.predOKLen, c.predOKValid = id, serial, n, true
}

// PatternCount returns the number of patterns in the query.
func (q *Query) PatternCount() int {
	return len(q.patterns)
}

// CaptureCount returns the number of unique capture names in this query.
func (q *Query) CaptureCount() uint32 {
	if q == nil {
		return 0
	}
	return uint32(len(q.captures))
}

// CaptureNames returns the list of unique capture names used in the query.
func (q *Query) CaptureNames() []string {
	return slices.Clone(q.captures)
}

// CaptureNameForID returns the capture name for the given capture id.
func (q *Query) CaptureNameForID(id uint32) (string, bool) {
	if q == nil || int(id) >= len(q.captures) {
		return "", false
	}
	return q.captures[id], true
}

// StringCount returns the number of unique string literals in this query.
func (q *Query) StringCount() uint32 {
	if q == nil {
		return 0
	}
	return uint32(len(q.strings))
}

// StringValueForID returns the string literal for the given string id.
func (q *Query) StringValueForID(id uint32) (string, bool) {
	if q == nil || int(id) >= len(q.strings) {
		return "", false
	}
	return q.strings[id], true
}

// StartByteForPattern returns the query-source start byte for patternIndex.
func (q *Query) StartByteForPattern(patternIndex uint32) (uint32, bool) {
	if q == nil {
		return 0, false
	}
	idx := int(patternIndex)
	if idx < 0 || idx >= len(q.patterns) {
		return 0, false
	}
	return q.patterns[idx].startByte, true
}

// EndByteForPattern returns the query-source end byte for patternIndex.
func (q *Query) EndByteForPattern(patternIndex uint32) (uint32, bool) {
	if q == nil {
		return 0, false
	}
	idx := int(patternIndex)
	if idx < 0 || idx >= len(q.patterns) {
		return 0, false
	}
	return q.patterns[idx].endByte, true
}

// PredicatesForPattern returns a copy of predicates attached to patternIndex.
func (q *Query) PredicatesForPattern(patternIndex uint32) ([]QueryPredicate, bool) {
	if q == nil {
		return nil, false
	}
	idx := int(patternIndex)
	if idx < 0 || idx >= len(q.patterns) {
		return nil, false
	}
	preds := q.patterns[idx].predicates
	if len(preds) == 0 {
		return nil, true
	}
	out := make([]QueryPredicate, len(preds))
	copy(out, preds)
	return out, true
}

// PropertyPredicatesForPattern returns the #is? and #is-not? metadata attached
// to patternIndex in source order. A valid pattern with no property predicates
// returns an empty slice and ok=true.
func (q *Query) PropertyPredicatesForPattern(patternIndex uint32) ([]QueryPropertyPredicate, bool) {
	predicates, ok := q.PredicatesForPattern(patternIndex)
	if !ok {
		return nil, false
	}
	var properties []QueryPropertyPredicate
	for _, predicate := range predicates {
		if property, isProperty := predicate.PropertyPredicate(); isProperty {
			properties = append(properties, property)
		}
	}
	return properties, true
}

// IsPatternRooted reports whether the pattern has exactly one root step at
// depth 0 and that step is not quantified. Quantified roots span siblings.
// Rooted patterns start matching from a single concrete root.
func (q *Query) IsPatternRooted(patternIndex uint32) bool {
	if q == nil {
		return false
	}
	idx := int(patternIndex)
	if idx < 0 || idx >= len(q.patterns) {
		return false
	}
	steps := q.patterns[idx].steps
	if len(steps) == 0 {
		return false
	}
	rootCount := 0
	for _, step := range steps {
		if step.depth == 0 {
			rootCount++
		}
	}
	return rootCount == 1 && steps[0].quantifier == queryQuantifierOne
}

// IsPatternNonLocal reports whether the pattern can begin at multiple roots.
func (q *Query) IsPatternNonLocal(patternIndex uint32) bool {
	return !q.IsPatternRooted(patternIndex)
}

// StepIsDefinite reports whether a pattern step matches a definite symbol
// (i.e. not wildcard).
func (q *Query) StepIsDefinite(patternIndex uint32, stepIndex uint32) bool {
	if q == nil {
		return false
	}
	pi := int(patternIndex)
	if pi < 0 || pi >= len(q.patterns) {
		return false
	}
	si := int(stepIndex)
	steps := q.patterns[pi].steps
	if si < 0 || si >= len(steps) {
		return false
	}
	step := steps[si]
	if step.symbol == 0 {
		return false
	}
	if len(step.alternatives) > 0 {
		for _, alt := range step.alternatives {
			if alt.symbol == 0 || alt.textMatch != "" {
				return false
			}
		}
	}
	return true
}

// IsPatternGuaranteedAtStep reports whether all steps through stepIndex are
// definite and non-quantified.
func (q *Query) IsPatternGuaranteedAtStep(patternIndex uint32, stepIndex uint32) bool {
	if q == nil {
		return false
	}
	pi := int(patternIndex)
	if pi < 0 || pi >= len(q.patterns) {
		return false
	}
	si := int(stepIndex)
	steps := q.patterns[pi].steps
	if si < 0 || si >= len(steps) {
		return false
	}
	for i := 0; i <= si; i++ {
		step := steps[i]
		if step.quantifier != queryQuantifierOne {
			return false
		}
		if !q.StepIsDefinite(patternIndex, uint32(i)) {
			return false
		}
	}
	return true
}

// DisableCapture removes captures with the given name from future query
// results. Matching behavior is unchanged; only returned captures are filtered.
func (q *Query) DisableCapture(name string) {
	if q == nil || name == "" {
		return
	}
	if q.disabledCaptureName == nil {
		q.disabledCaptureName = make(map[string]struct{})
	}
	q.disabledCaptureName[name] = struct{}{}
}

// DisablePattern disables a pattern by index.
func (q *Query) DisablePattern(patternIndex uint32) {
	if q == nil {
		return
	}
	idx := int(patternIndex)
	if idx < 0 || idx >= len(q.patterns) {
		return
	}
	if q.disabledPatternIdx == nil {
		q.disabledPatternIdx = make(map[int]struct{})
	}
	q.disabledPatternIdx[idx] = struct{}{}
	if q.coreQuery != nil {
		q.coreQuery.DisablePattern(patternIndex)
	}
}

func (q *Query) isCaptureDisabled(name string) bool {
	if q == nil || q.disabledCaptureName == nil {
		return false
	}
	_, disabled := q.disabledCaptureName[name]
	return disabled
}

func (q *Query) isPatternDisabled(patternIndex int) bool {
	if q == nil || q.disabledPatternIdx == nil {
		return false
	}
	_, disabled := q.disabledPatternIdx[patternIndex]
	return disabled
}

// SetValues returns the values of the #set! directive with the given key for a
// match's pattern, or nil if not present. When a pattern sets the same key more
// than once, the last directive wins, as in highlight priorities and in
// tree-sitter's JavaScript binding. A directive that names a capture,
// (#set! @capture key value), sets nothing for the match. This is used by
// InjectionParser to read injection.language metadata.
func (m QueryMatch) SetValues(q *Query, key string) []string {
	if set := m.setDirective(q, key); set != nil {
		return set.values
	}
	return nil
}

func (m QueryMatch) setDirective(q *Query, key string) *QueryPredicate {
	if q == nil || m.PatternIndex < 0 || m.PatternIndex >= len(q.patterns) {
		return nil
	}
	preds := q.patterns[m.PatternIndex].predicates
	for i := len(preds) - 1; i >= 0; i-- {
		if preds[i].kind == predicateSet && preds[i].leftCapture == "" && preds[i].literal == key {
			return &preds[i]
		}
	}
	return nil
}

// --------------------------------------------------------------------------
// S-expression parser
// --------------------------------------------------------------------------

// queryParser parses tree-sitter .scm query files into a Query.
