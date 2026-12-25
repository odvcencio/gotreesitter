package query

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	maxStepCaptureCount  = 3 // MAX_STEP_CAPTURE_COUNT (C/query.c:27)
	maxNegatedFieldCount = 8 // MAX_NEGATED_FIELD_COUNT (C/query.c:28)
)

// ErrorKind identifies the kind of query compilation error (C TSQueryError).
type ErrorKind string

const (
	ErrorSyntax    ErrorKind = "syntax"
	ErrorNodeType  ErrorKind = "node_type"
	ErrorField     ErrorKind = "field"
	ErrorCapture   ErrorKind = "capture"
	ErrorPredicate ErrorKind = "predicate"
	ErrorStructure ErrorKind = "structure"
	ErrorLanguage  ErrorKind = "language"
)

// CompileError describes why Compile rejected a query source.
type CompileError struct {
	Kind   ErrorKind
	Offset uint32
	// Message says what is wrong if C does not report the error: C hangs, stops on an
	// assertion, or accepts a query that does not do what it says.
	Message string
}

// Error formats the error as "query compile error (<kind>) at byte <offset>".
// The offset is a byte offset into the query source.
func (e *CompileError) Error() string {
	text := fmt.Sprintf("query compile error (%s) at byte %d", e.Kind, e.Offset)
	if e.Message != "" {
		text += ": " + e.Message
	}
	return text
}

// Verdict returns the L2 verdict record for this compile error.
func (e *CompileError) Verdict() Verdict {
	return Verdict{Accepted: false, ErrorKind: string(e.Kind), ErrorOffset: e.Offset}
}

// Describe words the error for the author of source. The two errors for unknown names say only
// the name, because programs look for it there.
func (e *CompileError) Describe(source string) error {
	at := min(int(e.Offset), len(source))
	text := e.Message
	switch {
	case e.Kind == ErrorNodeType:
		return fmt.Errorf(`query: unknown node type "%s"`, nameAt(source, at))
	case e.Kind == ErrorField:
		return fmt.Errorf(`query: unknown field name "%s"`, nameAt(source, at))
	case e.Kind == ErrorLanguage:
		return errors.New("query: the ABI version of the language is not supported")
	case text != "":
	case e.Kind == ErrorCapture:
		text = "predicate references undefined capture @" + nameAt(source, at)
	case e.Kind == ErrorStructure:
		text = "impossible pattern"
	case at == len(source):
		text = "unexpected end"
	default:
		text = "syntax error"
	}
	line, column := Position(source, at)
	if rest, _, _ := strings.Cut(source[at:], "\n"); rest != "" {
		return fmt.Errorf("query: %s at line %d, column %d: %.40s", text, line, column, rest)
	}
	return fmt.Errorf("query: %s at line %d, column %d", text, line, column)
}

// Position returns the line and the column of a byte of source, counted from 1.
func Position(source string, at int) (line, column int) {
	before := source[:at]
	return strings.Count(before, "\n") + 1, at - strings.LastIndexByte(before, '\n')
}

// nameAt returns the name that starts at a byte of source, or the text of the string that does.
func nameAt(source string, at int) string {
	rest := source[at:]
	if at == 0 || source[at-1] != '"' {
		end := strings.IndexFunc(rest, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_-.", r)
		})
		if end < 0 {
			end = len(rest)
		}
		return rest[:end]
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\\' {
			i++
		} else if rest[i] == '"' {
			return rest[:i]
		}
	}
	return rest
}

// CompileOptions configures CompileWithOptions.
type CompileOptions struct {
	// AllowImpossiblePatterns accepts patterns that C's parse-table analysis
	// rejects as structurally impossible, marking their steps fallible as when
	// C's analysis aborts (C/query.c:1965-1979). The default (false) matches
	// pinned C's ts_query_new exactly.
	AllowImpossiblePatterns bool
	// CheckSupertypeSubtypes runs the table-free ABI-15 supertype-child check
	// (C/query.c:1703-1738) even when AllowImpossiblePatterns skips the
	// parse-table analysis.
	CheckSupertypeSubtypes bool
	// AllowUnknownNames accepts node types and fields that the language does not have. No
	// node matches a step that asks for one. C reports an error.
	AllowUnknownNames bool
	// RefuseMisplacedPredicates reports a predicate that C accepts but that does not do what
	// its place says; see misplacedPredicate.
	RefuseMisplacedPredicates bool
	// KeepNestedBranches lets every branch match in an alternation that starts a branch of
	// another one, such as (b) in [[(a) (b)] (c)]. C forgets all but the first.
	KeepNestedBranches bool
}

// PredicateStepType is C TSQueryPredicateStepType.
type PredicateStepType uint8

const (
	PredicateStepDone PredicateStepType = iota
	PredicateStepCapture
	PredicateStepString
)

// PredicateStep is C TSQueryPredicateStep.
type PredicateStep struct {
	Type    PredicateStepType
	ValueID uint32
}

// rawQuantifier is C TSQuantifier.
type rawQuantifier uint8

const (
	rawQuantifierZero rawQuantifier = iota
	rawQuantifierZeroOrOne
	rawQuantifierZeroOrMore
	rawQuantifierOne
	rawQuantifierOneOrMore
)

func (q rawQuantifier) toQuantifier() Quantifier {
	switch q {
	case rawQuantifierZero:
		return QuantifierZero
	case rawQuantifierZeroOrOne:
		return QuantifierZeroOrOne
	case rawQuantifierZeroOrMore:
		return QuantifierZeroOrMore
	case rawQuantifierOne:
		return QuantifierOne
	case rawQuantifierOneOrMore:
		return QuantifierOneOrMore
	default:
		return QuantifierZero
	}
}

// queryStep is C QueryStep (C/query.c:104-123).
type queryStep struct {
	symbol                  uint16
	supertypeSymbol         uint16
	field                   uint16
	captureIDs              [maxStepCaptureCount]uint16
	depth                   uint16
	alternativeIndex        uint16
	negatedFieldListID      uint16
	isNamed                 bool
	isImmediate             bool
	isLastChild             bool
	isPassThrough           bool
	isDeadEnd               bool
	isInsideAlternation     bool
	containsCaptures        bool
	rootPatternGuaranteed   bool
	parentPatternGuaranteed bool
	isMissing               bool
	alternativeIsSkip       bool
}

// patternEntry is C PatternEntry (C/query.c:160-164).
type patternEntry struct {
	stepIndex    uint16
	patternIndex uint16
	isRooted     bool
	start        startKind // not in C; indexPatterns sets it
}

// startKind says what it takes to start a match of a pattern at a node.
type startKind uint8

const (
	// startState adds a state, which goes on from there.
	startState startKind = iota
	// startTwin is startState for a pattern that can share the states of an earlier one.
	startTwin
	// matchNode tests the step. If the node passes, the match is complete.
	matchNode
	// matchSymbol is matchNode for a step that asks for nothing but the symbol.
	matchSymbol
)

// queryPattern is C QueryPattern (C/query.c:166-172).
type queryPattern struct {
	stepsOffset          uint32
	stepsLength          uint32
	predicateStepsOffset uint32
	predicateStepsLength uint32
	startByte            uint32
	endByte              uint32
	isNonLocal           bool
}

// stepOffset is C StepOffset (C/query.c:174-177).
type stepOffset struct {
	byteOffset uint32
	stepIndex  uint16
}

// symbolTable is C SymbolTable (C/query.c:139-142).
type symbolTable struct {
	names    []string
	byStr    map[string]uint16
	overflow bool
}

func newSymbolTable() symbolTable {
	return symbolTable{byStr: make(map[string]uint16)}
}

// idForName is C symbol_table_id_for_name (C/query.c:923-936).
func (t *symbolTable) idForName(name string) int {
	if id, ok := t.byStr[name]; ok {
		return int(id)
	}
	return -1
}

// insertName is C symbol_table_insert_name (C/query.c:948-964).
func (t *symbolTable) insertName(name string) uint16 {
	if id, ok := t.byStr[name]; ok {
		return id
	}
	if len(t.names) >= math.MaxUint16 {
		t.overflow = true
		return math.MaxUint16
	}
	id := uint16(len(t.names))
	t.names = append(t.names, name)
	t.byStr[name] = id
	return id
}

// Query is a compiled tree query (C TSQuery, C/query.c:310-324).
// Once compiled (and after any DisableCapture / DisablePattern calls), a Query
// is immutable and safe to execute concurrently from multiple Cursors.
type Query struct {
	captures                          symbolTable
	predicateValues                   symbolTable
	captureQuantifiers                [][]rawQuantifier
	steps                             []queryStep
	patternMap                        []patternEntry
	predicateSteps                    []PredicateStep
	patterns                          []queryPattern
	stepOffsets                       []stepOffset
	negatedFields                     []uint16
	repeatSymbolsWithRootlessPatterns []uint16            // read it through repeatsRootless
	analysis                          *queryAnalysisState // nil if the analysis is complete
	language                          *Language
	wildcardRootPatternCount          uint16
	hasSkippedWildcardRoot            bool        // a pattern starts at the children of its wildcard root
	hasSupertypeStep                  bool        // a step asks for a supertype
	twins                             [][]twin    // [pattern] -> the later patterns that can share its states; nil if none can
	patternRanges                     [][2]uint32 // [symbol] -> where its entries in patternMap start and end; see indexPatterns
	// Compile-time scratch, cleared when compilation ends; none of it is
	// part of the compiled plan.
	// repeatSteps lists the repeat pass-through steps of the pattern being
	// built, in creation order: ascending step index, which is the source
	// order of their '+' and '*'.
	repeatSteps []repeatStepInfo
	cycleColor  []uint8
	cycleStack  []cycleFrame
	overflow    bool // a count exceeded uint16 storage; CompileWithOptions reports it
	// problem is the Message of the error that parsePattern returns.
	problem string
	// branches lists the branches of alternations in the pattern being built that hold a
	// predicate.
	branches []branchPredicates
	// zeroStepEndOffset/zeroStepEndSet record the start of the most
	// recent parsePattern invocation that emitted no step and reached
	// the suffix check; compile-time scratch for error offsets.
	zeroStepEndOffset uint32
	zeroStepEndSet    bool
	unknownNames      bool // CompileOptions.AllowUnknownNames
	keepNested        bool // CompileOptions.KeepNestedBranches
	// cycleCheckWork counts the steps findEpsilonCycle has examined. It is
	// kept after compilation so tests can prove the check is linear.
	cycleCheckWork uint64

	// textPredicates holds the standard text predicates of each pattern, once
	// SatisfiesTextPredicates has asked for them.
	textPredicatesOnce sync.Once
	textPredicates     [][]textPredicate
}

/**********
 * Stream (C/query.c:368-440)
 **********/

type stream struct {
	source   string
	pos      int
	next     rune
	nextSize int
}

// newStream is C stream_new (C/query.c:396-405).
func newStream(source string) stream {
	s := stream{source: source}
	s.advance()
	return s
}

// advance is C stream_advance (C/query.c:369-386).
func (s *stream) advance() bool {
	s.pos += s.nextSize
	if s.pos < len(s.source) {
		r, size := utf8.DecodeRuneInString(s.source[s.pos:])
		if size > 0 {
			s.next = r
			s.nextSize = size
			return true
		}
	}
	s.nextSize = 0
	s.next = 0
	return false
}

// reset is C stream_reset (C/query.c:390-394).
func (s *stream) reset(pos int) {
	s.pos = pos
	s.nextSize = 0
	s.advance()
}

// skipWhitespace is C stream_skip_whitespace (C/query.c:407-421).
func (s *stream) skipWhitespace() {
	for {
		if unicode.IsSpace(s.next) {
			s.advance()
		} else if s.next == ';' {
			s.advance()
			for s.next != 0 && s.next != '\n' {
				if !s.advance() {
					break
				}
			}
		} else {
			break
		}
	}
}

// isIdentStart is C stream_is_ident_start (C/query.c:423-425).
func (s *stream) isIdentStart() bool {
	return unicode.IsLetter(s.next) || unicode.IsDigit(s.next) || s.next == '_' || s.next == '-'
}

// scanIdentifier is C stream_scan_identifier (C/query.c:427-436).
func (s *stream) scanIdentifier() {
	for {
		s.advance()
		if !(unicode.IsLetter(s.next) || unicode.IsDigit(s.next) || s.next == '_' || s.next == '-' || s.next == '.') {
			break
		}
	}
}

// offset is C stream_offset (C/query.c:438-440).
func (s *stream) offset() uint32 {
	return uint32(s.pos)
}

/**************
 * Quantifiers (C/query.c:654-905)
 **************/

// quantifierMul is C quantifier_mul (C/query.c:654-701).
func quantifierMul(left, right rawQuantifier) rawQuantifier {
	switch left {
	case rawQuantifierZero:
		return rawQuantifierZero
	case rawQuantifierZeroOrOne:
		switch right {
		case rawQuantifierZero:
			return rawQuantifierZero
		case rawQuantifierZeroOrOne, rawQuantifierOne:
			return rawQuantifierZeroOrOne
		case rawQuantifierZeroOrMore, rawQuantifierOneOrMore:
			return rawQuantifierZeroOrMore
		}
	case rawQuantifierZeroOrMore:
		if right == rawQuantifierZero {
			return rawQuantifierZero
		}
		return rawQuantifierZeroOrMore
	case rawQuantifierOne:
		return right
	case rawQuantifierOneOrMore:
		switch right {
		case rawQuantifierZero:
			return rawQuantifierZero
		case rawQuantifierZeroOrOne, rawQuantifierZeroOrMore:
			return rawQuantifierZeroOrMore
		case rawQuantifierOne, rawQuantifierOneOrMore:
			return rawQuantifierOneOrMore
		}
	}
	return rawQuantifierZero
}

// quantifierJoin is C quantifier_join (C/query.c:703-762).
func quantifierJoin(left, right rawQuantifier) rawQuantifier {
	switch left {
	case rawQuantifierZero:
		switch right {
		case rawQuantifierZero:
			return rawQuantifierZero
		case rawQuantifierZeroOrOne, rawQuantifierOne:
			return rawQuantifierZeroOrOne
		case rawQuantifierZeroOrMore, rawQuantifierOneOrMore:
			return rawQuantifierZeroOrMore
		}
	case rawQuantifierZeroOrOne:
		switch right {
		case rawQuantifierZero, rawQuantifierZeroOrOne, rawQuantifierOne:
			return rawQuantifierZeroOrOne
		case rawQuantifierZeroOrMore, rawQuantifierOneOrMore:
			return rawQuantifierZeroOrMore
		}
	case rawQuantifierZeroOrMore:
		return rawQuantifierZeroOrMore
	case rawQuantifierOne:
		switch right {
		case rawQuantifierZero, rawQuantifierZeroOrOne:
			return rawQuantifierZeroOrOne
		case rawQuantifierZeroOrMore:
			return rawQuantifierZeroOrMore
		case rawQuantifierOne:
			return rawQuantifierOne
		case rawQuantifierOneOrMore:
			return rawQuantifierOneOrMore
		}
	case rawQuantifierOneOrMore:
		switch right {
		case rawQuantifierZero, rawQuantifierZeroOrOne, rawQuantifierZeroOrMore:
			return rawQuantifierZeroOrMore
		case rawQuantifierOne, rawQuantifierOneOrMore:
			return rawQuantifierOneOrMore
		}
	}
	return rawQuantifierZero
}

// quantifierAdd is C quantifier_add (C/query.c:764-811).
func quantifierAdd(left, right rawQuantifier) rawQuantifier {
	switch left {
	case rawQuantifierZero:
		return right
	case rawQuantifierZeroOrOne:
		switch right {
		case rawQuantifierZero:
			return rawQuantifierZeroOrOne
		case rawQuantifierZeroOrOne, rawQuantifierZeroOrMore:
			return rawQuantifierZeroOrMore
		case rawQuantifierOne, rawQuantifierOneOrMore:
			return rawQuantifierOneOrMore
		}
	case rawQuantifierZeroOrMore:
		switch right {
		case rawQuantifierZero, rawQuantifierZeroOrOne, rawQuantifierZeroOrMore:
			return rawQuantifierZeroOrMore
		case rawQuantifierOne, rawQuantifierOneOrMore:
			return rawQuantifierOneOrMore
		}
	case rawQuantifierOne:
		if right == rawQuantifierZero {
			return rawQuantifierOne
		}
		return rawQuantifierOneOrMore
	case rawQuantifierOneOrMore:
		return rawQuantifierOneOrMore
	}
	return rawQuantifierZero
}

type captureQuantifiers []rawQuantifier

// growTo extends cq to n entries, each new entry rawQuantifierZero, as C's
// array_grow_by does in capture_quantifiers_add_for_id (C/query.c:855-857),
// capture_quantifiers_add_all (C/query.c:867-868) and
// capture_quantifiers_join_all (C/query.c:893-894), its other callers. It
// avoids append(s, make(...)...): the compiler lowers that form without a
// temporary only when it does not instrument the build, so under -race it
// allocated id+1 entries per capture and made compilation allocate
// quadratically in the number of captures.
func (cq *captureQuantifiers) growTo(n int) {
	old := len(*cq)
	if old >= n {
		return
	}
	if cap(*cq) < n {
		grown := make(captureQuantifiers, n, max(n, 2*cap(*cq)))
		copy(grown, *cq)
		*cq = grown
		return
	}
	*cq = (*cq)[:n]
	clear((*cq)[old:n])
}

func (cq *captureQuantifiers) replace(other captureQuantifiers) {
	*cq = append((*cq)[:0], other...)
}

func (cq *captureQuantifiers) addForID(id uint16, q rawQuantifier) {
	cq.growTo(int(id) + 1)
	(*cq)[id] = quantifierAdd((*cq)[id], q)
}

func (cq *captureQuantifiers) addAll(other captureQuantifiers) {
	cq.growTo(len(other))
	for id, q := range other {
		(*cq)[id] = quantifierAdd((*cq)[id], q)
	}
}

func (cq *captureQuantifiers) mul(q rawQuantifier) {
	for id := range *cq {
		(*cq)[id] = quantifierMul((*cq)[id], q)
	}
}

func (cq *captureQuantifiers) joinAll(other captureQuantifiers) {
	cq.growTo(len(other))
	for id, q := range other {
		(*cq)[id] = quantifierJoin((*cq)[id], q)
	}
	for id := len(other); id < len(*cq); id++ {
		(*cq)[id] = quantifierJoin((*cq)[id], rawQuantifierZero)
	}
}

/************
 * QueryStep helpers (C/query.c:970-1009)
 ************/

// newQueryStep is C query_step__new (C/query.c:970-985).
func newQueryStep(symbol uint16, depth uint16, isImmediate bool) queryStep {
	return queryStep{
		symbol:           symbol,
		depth:            depth,
		alternativeIndex: NoStep,
		isImmediate:      isImmediate,
		captureIDs:       [maxStepCaptureCount]uint16{NoStep, NoStep, NoStep},
	}
}

// addCapture is C query_step__add_capture (C/query.c:987-994).
func (s *queryStep) addCapture(captureID uint16) {
	for i := 0; i < maxStepCaptureCount; i++ {
		if s.captureIDs[i] == NoStep {
			s.captureIDs[i] = captureID
			break
		}
	}
}

// removeCapture is C query_step__remove_capture (C/query.c:996-1009).
func (s *queryStep) removeCapture(captureID uint16) {
	for i := 0; i < maxStepCaptureCount; i++ {
		if s.captureIDs[i] == captureID {
			s.captureIDs[i] = NoStep
			for i+1 < maxStepCaptureCount {
				if s.captureIDs[i+1] == NoStep {
					break
				}
				s.captureIDs[i] = s.captureIDs[i+1]
				s.captureIDs[i+1] = NoStep
				i++
			}
			break
		}
	}
}

/**************
 * Pattern Map (C/query.c:1241-1306)
 **************/

// patternMapSearch is C ts_query__pattern_map_search (C/query.c:1241-1277).
func (q *Query) patternMapSearch(needle uint16) (uint32, bool) {
	baseIndex := uint32(q.wildcardRootPatternCount)
	size := uint32(len(q.patternMap)) - baseIndex
	if size == 0 {
		return baseIndex, false
	}
	for size > 1 {
		halfSize := size / 2
		midIndex := baseIndex + halfSize
		midSymbol := q.steps[q.patternMap[midIndex].stepIndex].symbol
		if needle > midSymbol {
			baseIndex = midIndex
		}
		size -= halfSize
	}
	symbol := q.steps[q.patternMap[baseIndex].stepIndex].symbol
	if needle > symbol {
		baseIndex++
		if int(baseIndex) < len(q.patternMap) {
			symbol = q.steps[q.patternMap[baseIndex].stepIndex].symbol
		}
	}
	return baseIndex, needle == symbol
}

// indexPatterns prepares what the matching loop reads for every node. It must run
// after the last change to steps and patternMap.
func (q *Query) indexPatterns() {
	q.hasSupertypeStep = false
	for i := range q.steps {
		if q.steps[i].supertypeSymbol != 0 {
			q.hasSupertypeStep = true
			break
		}
	}
	q.setStartKinds()
	first := min(int(q.wildcardRootPatternCount), len(q.patternMap))
	symbols := 0 // without the sentinels at the top of the range, which patternMapSearch finds
	for _, entry := range q.patternMap[first:] {
		if symbol := q.steps[entry.stepIndex].symbol; symbol < SymNeverMatch {
			symbols = max(symbols, int(symbol)+1)
		}
	}
	q.patternRanges = make([][2]uint32, symbols)
	for i := first; i < len(q.patternMap); {
		symbol, end := q.steps[q.patternMap[i].stepIndex].symbol, q.patternsEnd(i)
		if int(symbol) < symbols && q.patternRanges[symbol][1] == 0 {
			q.patternRanges[symbol] = [2]uint32{uint32(i), uint32(end)}
		}
		i = end
	}
}

// patternsEnd returns the end of the entries in patternMap that have the symbol of entry i.
func (q *Query) patternsEnd(i int) int {
	symbol := q.steps[q.patternMap[i].stepIndex].symbol
	for i++; i < len(q.patternMap) && q.steps[q.patternMap[i].stepIndex].symbol == symbol; i++ {
	}
	return i
}

// patternsFor returns the patterns whose first step has symbol, in order.
func (q *Query) patternsFor(symbol uint16) []patternEntry {
	if int(symbol) < len(q.patternRanges) {
		found := q.patternRanges[symbol]
		return q.patternMap[found[0]:found[1]]
	}
	if symbol < SymNeverMatch {
		return nil
	}
	i, found := q.patternMapSearch(symbol)
	if !found {
		return nil
	}
	return q.patternMap[i:q.patternsEnd(int(i))]
}

// setStartKinds finds the patterns of one node, and those that are a choice between
// single nodes. A state for such a pattern ends at the node where it starts. So if no two
// entries of the pattern accept one node, no other state can compete with it there
// (C/query.c:4525-4600), and a match needs no state.
func (q *Query) setStartKinds() {
	if len(q.steps) > math.MaxUint16 {
		return // the indexes of steps wrap, as in C: leave this to the states
	}
	type use struct {
		entries          int
		wildcard, states bool
	}
	uses := make([]use, len(q.patterns))
	for i := range q.patternMap {
		entry := &q.patternMap[i]
		symbol, u := q.steps[entry.stepIndex].symbol, &uses[entry.patternIndex]
		u.entries++
		u.wildcard = u.wildcard || symbol == wildcardSymbol
		if i > 0 { // the map is in the order of symbols, then of patterns
			last := &q.patternMap[i-1]
			u.states = u.states || last.patternIndex == entry.patternIndex && q.steps[last.stepIndex].symbol == symbol
		}
		u.states = u.states || !q.endsAfter(int(entry.stepIndex))
	}
	for i := range q.patternMap {
		entry := &q.patternMap[i]
		step, u := &q.steps[entry.stepIndex], &uses[entry.patternIndex]
		switch {
		case u.states || u.wildcard && u.entries > 1:
			entry.start = startState
		case step.symbol == wildcardSymbol || step.symbol == SymNeverMatch || !entry.isRooted || step.isMissing ||
			step.isLastChild || step.supertypeSymbol != 0 || step.field != 0 || step.negatedFieldListID != 0:
			entry.start = matchNode
		default:
			entry.start = matchSymbol
		}
	}
	q.findTwins(func(pattern uint16) int { return uses[pattern].entries })
}

// endsAfter reports whether a match that starts at a step is complete once that step
// has matched.
func (q *Query) endsAfter(index int) bool {
	step := &q.steps[index]
	if step.depth != 0 || step.isPassThrough || step.isDeadEnd || index+1 >= len(q.steps) {
		return false
	}
	next := &q.steps[index+1]
	for hops := 0; next.isDeadEnd && next.alternativeIndex != NoStep; hops++ {
		if hops == len(q.steps) {
			return false // a cycle
		}
		next = &q.steps[next.alternativeIndex]
	}
	return next.depth == DoneDepth && next.alternativeIndex == NoStep && !next.isPassThrough
}

// patternMapInsert is C ts_query__pattern_map_insert (C/query.c:1281-1306).
func (q *Query) patternMapInsert(symbol uint16, newEntry patternEntry) {
	index, _ := q.patternMapSearch(symbol)
	for int(index) < len(q.patternMap) {
		entry := &q.patternMap[index]
		if q.steps[entry.stepIndex].symbol == symbol && entry.patternIndex < newEntry.patternIndex {
			index++
		} else {
			break
		}
	}
	q.patternMap = append(q.patternMap, patternEntry{})
	copy(q.patternMap[index+1:], q.patternMap[index:])
	q.patternMap[index] = newEntry
}

/*******************
 * Pattern Compiler (C/query.c:2180-3211)
 *******************/

// Messages of errors that C does not report.
const (
	repeatsNothing = "repetition of a pattern that can match nothing"
	tooLarge       = "the query has too many different names"
)

type parseErr int

const (
	parseErrNone       parseErr = 0
	parseErrParentDone parseErr = -1 // PARENT_DONE (C/query.c:354)
	parseErrSyntax     parseErr = 1
	parseErrNodeType   parseErr = 2
	parseErrField      parseErr = 3
	parseErrCapture    parseErr = 4
	parseErrStructure  parseErr = 5
)

func (e parseErr) errorKind() ErrorKind {
	switch e {
	case parseErrSyntax, parseErrParentDone:
		return ErrorSyntax
	case parseErrNodeType:
		return ErrorNodeType
	case parseErrField:
		return ErrorField
	case parseErrCapture:
		return ErrorCapture
	case parseErrStructure:
		return ErrorStructure
	default:
		return ErrorSyntax
	}
}

// hasOverflow reports ID/list counts that no longer fit uint16. Step and
// pattern indexes intentionally wrap modulo 65536 as in C (see the
// step-limit tests), so they are not overflow here.
func (q *Query) hasOverflow() bool {
	return q.overflow ||
		q.captures.overflow || q.predicateValues.overflow ||
		len(q.captures.names) > math.MaxUint16 ||
		len(q.predicateValues.names) > math.MaxUint16 ||
		len(q.negatedFields) > math.MaxUint16
}

// addNegatedFields is C ts_query__add_negated_fields (C/query.c:2180-2230).
func (q *Query) addNegatedFields(stepIndex uint16, fieldIDs []uint16) {
	if len(q.negatedFields) > math.MaxUint16 {
		q.overflow = true
		return
	}
	step := &q.steps[stepIndex]
	failedMatch := false
	matchCount := 0
	startI := 0
	for i, existing := range q.negatedFields {
		if existing == 0 {
			if matchCount == len(fieldIDs) {
				step.negatedFieldListID = uint16(startI)
				return
			}
			startI = i + 1
			matchCount = 0
			failedMatch = false
		} else if matchCount < len(fieldIDs) && existing == fieldIDs[matchCount] && !failedMatch {
			matchCount++
		} else {
			matchCount = 0
			failedMatch = true
		}
	}
	step.negatedFieldListID = uint16(len(q.negatedFields))
	q.negatedFields = append(q.negatedFields, fieldIDs...)
	q.negatedFields = append(q.negatedFields, 0)
}

// parseStringLiteral is C ts_query__parse_string_literal (C/query.c:2232-2283).
func parseStringLiteral(st *stream, buf *[]byte) parseErr {
	stringStart := st.pos
	if st.next != '"' {
		return parseErrSyntax
	}
	st.advance()
	prevPos := st.pos

	isEscaped := false
	*buf = (*buf)[:0]
	for {
		if isEscaped {
			isEscaped = false
			switch st.next {
			case 'n':
				*buf = append(*buf, '\n')
			case 'r':
				*buf = append(*buf, '\r')
			case 't':
				*buf = append(*buf, '\t')
			case '0':
				*buf = append(*buf, 0)
			default:
				*buf = append(*buf, st.source[st.pos:st.pos+st.nextSize]...)
			}
			prevPos = st.pos + st.nextSize
		} else {
			switch st.next {
			case '\\':
				*buf = append(*buf, st.source[prevPos:st.pos]...)
				prevPos = st.pos + 1
				isEscaped = true
			case '"':
				*buf = append(*buf, st.source[prevPos:st.pos]...)
				st.advance()
				return parseErrNone
			case '\n':
				st.reset(stringStart)
				return parseErrSyntax
			}
		}
		if !st.advance() {
			st.reset(stringStart)
			return parseErrSyntax
		}
	}
}

// parsePredicate is C ts_query__parse_predicate (C/query.c:2291-2391).
func (q *Query) parsePredicate(st *stream, strBuf *[]byte) parseErr {
	if !st.isIdentStart() {
		return parseErrSyntax
	}
	nameStart := st.pos
	st.scanIdentifier()
	if st.next != '?' && st.next != '!' {
		return parseErrSyntax
	}
	st.advance()
	id := q.predicateValues.insertName(st.source[nameStart:st.pos])
	if q.predicateValues.overflow {
		return parseErrSyntax
	}
	q.predicateSteps = append(q.predicateSteps, PredicateStep{
		Type:    PredicateStepString,
		ValueID: uint32(id),
	})
	st.skipWhitespace()

	for {
		if st.next == ')' {
			st.advance()
			st.skipWhitespace()
			q.predicateSteps = append(q.predicateSteps, PredicateStep{
				Type:    PredicateStepDone,
				ValueID: 0,
			})
			break
		} else if st.next == '@' {
			st.advance()
			if !st.isIdentStart() {
				return parseErrSyntax
			}
			capStart := st.pos
			st.scanIdentifier()
			capName := st.source[capStart:st.pos]
			capID := q.captures.idForName(capName)
			if capID == -1 {
				st.reset(capStart)
				return parseErrCapture
			}
			q.predicateSteps = append(q.predicateSteps, PredicateStep{
				Type:    PredicateStepCapture,
				ValueID: uint32(capID),
			})
		} else if st.next == '"' {
			if e := parseStringLiteral(st, strBuf); e != parseErrNone {
				return e
			}
			valID := q.predicateValues.insertName(string(*strBuf))
			if q.predicateValues.overflow {
				return parseErrSyntax
			}
			q.predicateSteps = append(q.predicateSteps, PredicateStep{
				Type:    PredicateStepString,
				ValueID: uint32(valID),
			})
		} else if st.isIdentStart() {
			symStart := st.pos
			st.scanIdentifier()
			valID := q.predicateValues.insertName(st.source[symStart:st.pos])
			if q.predicateValues.overflow {
				return parseErrSyntax
			}
			q.predicateSteps = append(q.predicateSteps, PredicateStep{
				Type:    PredicateStepString,
				ValueID: uint32(valID),
			})
		} else {
			return parseErrSyntax
		}
		st.skipWhitespace()
	}
	return parseErrNone
}

// repeatStepInfo describes one repeat pass-through step.
type repeatStepInfo struct {
	stepIndex  int    // index of the repeat step, not truncated to uint16
	startIndex int    // index its loop-back targets, not truncated
	byteOffset uint32 // source offset of its '+' or '*'
}

// cycleFrame is one frame of findEpsilonCycle's depth-first search.
type cycleFrame struct {
	step int32
	edge uint8
}

// lookupSymbol is Language.symbolForName. If the language does not have the name and may
// lack names, it returns SymNeverMatch.
func (q *Query) lookupSymbol(name string, named bool) uint16 {
	symbol := q.language.symbolForName(name, named)
	if symbol == 0 && q.unknownNames {
		return SymNeverMatch
	}
	return symbol
}

// repeatOrdinal returns the position in q.repeatSteps of the repeat step
// at stepIndex, or -1.
func (q *Query) repeatOrdinal(stepIndex int) int {
	lo, hi := 0, len(q.repeatSteps)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if q.repeatSteps[mid].stepIndex < stepIndex {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(q.repeatSteps) && q.repeatSteps[lo].stepIndex == stepIndex {
		return lo
	}
	return -1
}

// loopBackRepeat returns the position in q.repeatSteps of the repeat step
// at stepIndex when target, its stored alternative, is still its own
// loop-back, or -1. A C walk that follows that link returns to a step it
// has already visited and never ends. Any other equal-or-lower alternative
// is an index that wrapped above 65535 steps (stored indexes are uint16,
// as in C), not a loop.
func (q *Query) loopBackRepeat(stepIndex int, target uint16) int {
	if !q.steps[stepIndex].isPassThrough {
		return -1
	}
	ord := q.repeatOrdinal(stepIndex)
	if ord < 0 || q.repeatSteps[ord].startIndex != int(target) {
		return -1
	}
	return ord
}

// epsilonSuccessors returns the steps that a cursor state at step cur
// moves or forks to without consuming a node, or -1 for none. It mirrors
// the cursor (expandAlternatives; C/query.c:4436-4478): a dead-end step
// jumps to its alternative; a pass-through step forks to its alternative
// and advances to cur+1; any other step that has an alternative forks to
// it. alternativeIsSkip adds no edge: the cursor uses it only for anchors.
func (q *Query) epsilonSuccessors(cur int) (int, int) {
	step := &q.steps[cur]
	if step.alternativeIndex == NoStep {
		return -1, -1
	}
	alt := int(step.alternativeIndex)
	if step.isDeadEnd {
		return alt, -1
	}
	if step.isPassThrough {
		return alt, cur + 1
	}
	return alt, -1
}

// findEpsilonCycle reports whether steps[lo:hi] contain a cycle made only
// of epsilonSuccessors edges. A cursor state that enters such a cycle
// forks forever without consuming a node. It returns the lowest step on
// the found cycle whose edge goes to an equal or lower index: the repeat
// step whose loop-back closes the cycle. Edges that leave [lo, hi) are
// ignored. Each step is examined at most twice (one scan, one visit).
// This is a Go guard; pinned C has no such check.
func (q *Query) findEpsilonCycle(lo, hi int) (int, bool) {
	if lo < 0 {
		lo = 0
	}
	if hi > len(q.steps) {
		hi = len(q.steps)
	}
	if lo >= hi {
		return 0, false
	}
	// A cycle needs an edge to an equal or lower index.
	hasBackEdge := false
	for i := lo; i < hi; i++ {
		q.cycleCheckWork++
		a, b := q.epsilonSuccessors(i)
		if (a >= lo && a <= i) || (b >= lo && b <= i) {
			hasBackEdge = true
			break
		}
	}
	if !hasBackEdge {
		return 0, false
	}
	n := hi - lo
	if cap(q.cycleColor) < n {
		q.cycleColor = make([]uint8, n)
	}
	color := q.cycleColor[:n] // 0 unvisited, 1 on the stack, 2 finished
	clear(color)
	stack := q.cycleStack[:0]
	closing, found := -1, false
search:
	for root := lo; root < hi; root++ {
		if color[root-lo] != 0 {
			continue
		}
		color[root-lo] = 1
		q.cycleCheckWork++
		stack = append(stack, cycleFrame{step: int32(root)})
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			cur := int(top.step)
			if top.edge >= 2 {
				color[cur-lo] = 2
				stack = stack[:len(stack)-1]
				continue
			}
			a, b := q.epsilonSuccessors(cur)
			next := a
			if top.edge == 1 {
				next = b
			}
			top.edge++
			if next < lo || next >= hi {
				continue
			}
			switch color[next-lo] {
			case 0:
				color[next-lo] = 1
				q.cycleCheckWork++
				stack = append(stack, cycleFrame{step: int32(next)})
			case 1:
				// The cycle is the stack from next's frame to the top,
				// closed by the edge cur -> next.
				succ := next
				for i := len(stack) - 1; i >= 0; i-- {
					x := int(stack[i].step)
					if succ <= x && (closing < 0 || x < closing) {
						closing = x
					}
					if x == next {
						break
					}
					succ = x
				}
				found = true
				break search
			}
		}
	}
	q.cycleStack = stack[:0]
	return closing, found
}

// parsePattern is C ts_query__parse_pattern (C/query.c:2399-3021).
func (q *Query) parsePattern(
	st *stream,
	depth uint16,
	isImmediate bool,
	isInsideAlternation bool,
	cq *captureQuantifiers,
	strBuf *[]byte,
) parseErr {
	if st.next == 0 {
		return parseErrSyntax
	}
	if st.next == ')' || st.next == ']' {
		return parseErrParentDone
	}

	startingStepIndex := len(q.steps)
	patternStartOffset := st.offset()

	if len(q.stepOffsets) == 0 || int(q.stepOffsets[len(q.stepOffsets)-1].stepIndex) != startingStepIndex {
		q.stepOffsets = append(q.stepOffsets, stepOffset{
			stepIndex:  uint16(startingStepIndex),
			byteOffset: st.offset(),
		})
	}

	switch {
	// Alternation: [...] (C/query.c:2424-2481)
	case st.next == '[':
		st.advance()
		st.skipWhitespace()

		var branchStepIndices []int
		var branchCQ captureQuantifiers
		for {
			startIndex, startPredicate := len(q.steps), len(q.predicateSteps)
			armStartOffset := st.offset()
			e := q.parsePattern(st, depth, isImmediate, true, &branchCQ, strBuf)
			if e == parseErrParentDone {
				if st.next == ']' && len(branchStepIndices) > 0 {
					st.advance()
					break
				}
				e = parseErrSyntax
			}
			if e != parseErrNone {
				return e
			}
			if len(q.steps) == startIndex {
				// An arm without a node, a predicate, has no step to link below.
				q.problem = "a predicate cannot be a branch of an alternation"
				st.reset(int(armStartOffset))
				return parseErrSyntax
			}
			if len(q.predicateSteps) > startPredicate {
				q.branches = append(q.branches, branchPredicates{
					offset:     armStartOffset,
					steps:      [2]int{startIndex, len(q.steps)},
					predicates: [2]int{startPredicate, len(q.predicateSteps)},
				})
			}
			if startIndex == startingStepIndex {
				cq.replace(branchCQ)
			} else {
				cq.joinAll(branchCQ)
			}
			branchStepIndices = append(branchStepIndices, startIndex)
			q.steps = append(q.steps, newQueryStep(0, depth, false))
			branchCQ = branchCQ[:0]
		}
		q.steps = q.steps[:len(q.steps)-1]

		for i := 0; i < len(branchStepIndices)-1; i++ {
			nextStepIdx := branchStepIndices[i+1]
			stepIdx := q.lastNestedBranch(branchStepIndices[i], nextStepIdx-1)
			q.steps[stepIdx].alternativeIndex = uint16(nextStepIdx)
			endStep := &q.steps[nextStepIdx-1]
			endStep.alternativeIndex = uint16(len(q.steps))
			endStep.isDeadEnd = true
		}

	// Open parenthesis: grouped sequence, predicate, or named node (C/query.c:2487-2812)
	case st.next == '(':
		st.advance()
		st.skipWhitespace()

		// Grouped sequence (C/query.c:2492-2535)
		if st.next == '(' || st.next == '"' || st.next == '[' {
			childIsImmediate := isImmediate
			var childCQ captureQuantifiers
			for {
				if st.next == '.' {
					anchorStart := st.pos
					childIsImmediate = true
					st.advance()
					st.skipWhitespace()
					if st.next == ')' {
						st.reset(anchorStart)
						return parseErrSyntax
					}
				}
				e := q.parsePattern(st, depth, childIsImmediate, isInsideAlternation, &childCQ, strBuf)
				if e == parseErrParentDone {
					if st.next == ')' {
						st.advance()
						break
					}
					e = parseErrSyntax
				}
				if e != parseErrNone {
					return e
				}
				cq.addAll(childCQ)
				childCQ = childCQ[:0]
				childIsImmediate = false
			}
		} else if st.next == '.' || st.next == '#' {
			// Predicate (C/query.c:2538-2541)
			st.advance()
			return q.parsePredicate(st, strBuf)
		} else {
			// Named node, (_), (MISSING ...), (supertype/subtype ...) (C/query.c:2544-2811)
			var symbol uint16
			isMissing := false
			nodeNameStart := st.pos

			if st.isIdentStart() {
				st.scanIdentifier()
				nodeName := st.source[nodeNameStart:st.pos]
				switch nodeName {
				case "_":
					symbol = wildcardSymbol
				case "MISSING":
					isMissing = true
					st.skipWhitespace()
					if st.isIdentStart() {
						missingStart := st.pos
						st.scanIdentifier()
						missingName := st.source[missingStart:st.pos]
						symbol = q.lookupSymbol(missingName, true)
						if symbol == 0 {
							st.reset(missingStart)
							return parseErrNodeType
						}
					} else if st.next == '"' {
						strStart := st.pos
						if e := parseStringLiteral(st, strBuf); e != parseErrNone {
							return e
						}
						symbol = q.lookupSymbol(string(*strBuf), false)
						if symbol == 0 {
							st.reset(strStart + 1)
							return parseErrNodeType
						}
					} else if st.next == ')' {
						symbol = wildcardSymbol
					} else {
						st.reset(st.pos)
						return parseErrSyntax
					}
				default:
					symbol = q.lookupSymbol(nodeName, true)
					if symbol == 0 {
						st.reset(nodeNameStart)
						return parseErrNodeType
					}
				}
			} else {
				return parseErrSyntax
			}

			q.steps = append(q.steps, newQueryStep(symbol, depth, isImmediate))
			step := &q.steps[len(q.steps)-1]
			if q.language.symbolMetadata(symbol).Supertype {
				step.supertypeSymbol = step.symbol
				step.symbol = wildcardSymbol
			}
			if isMissing {
				step.isMissing = true
			}
			if symbol == wildcardSymbol {
				step.isNamed = true
			}

			// Supertype/subtype syntax (C/query.c:2635-2696)
			if st.next == '/' {
				if step.supertypeSymbol == 0 && !q.unknownNames {
					st.reset(nodeNameStart - 1)
					return parseErrStructure
				}
				st.advance()
				subtypeStart := st.pos
				if st.isIdentStart() {
					st.scanIdentifier()
					step.symbol = q.lookupSymbol(st.source[subtypeStart:st.pos], true)
				} else if st.next == '"' {
					if e := parseStringLiteral(st, strBuf); e != parseErrNone {
						return e
					}
					step.symbol = q.lookupSymbol(string(*strBuf), false)
				} else {
					return parseErrSyntax
				}
				if step.symbol == 0 {
					st.reset(subtypeStart)
					return parseErrNodeType
				}
				if step.supertypeSymbol == 0 || q.language.hasSupertypeMap() &&
					!slices.Contains(q.language.subtypes(step.supertypeSymbol), step.symbol) {
					if !q.unknownNames {
						st.reset(nodeNameStart - 1)
						return parseErrStructure
					}
					step.symbol = SymNeverMatch
				}
			}

			st.skipWhitespace()

			// Child patterns (C/query.c:2700-2810)
			childIsImmediate := false
			var lastChildStepIndex uint16
			var negatedFieldIDs [maxNegatedFieldCount]uint16
			negatedFieldCount := 0
			var childCQ captureQuantifiers
			for {
				// Negated field assertion (C/query.c:2708-2738)
				if st.next == '!' {
					st.advance()
					st.skipWhitespace()
					if !st.isIdentStart() {
						return parseErrSyntax
					}
					fieldStart := st.pos
					st.scanIdentifier()
					fieldName := st.source[fieldStart:st.pos]
					st.skipWhitespace()

					fieldID := q.language.fieldIDForName(fieldName)
					if fieldID == 0 {
						if q.unknownNames {
							continue // no node has the field
						}
						st.pos = fieldStart
						return parseErrField
					}
					if negatedFieldCount < maxNegatedFieldCount {
						negatedFieldIDs[negatedFieldCount] = fieldID
						negatedFieldCount++
					}
					continue
				}

				// Sibling anchor (C/query.c:2741-2745)
				if st.next == '.' {
					childIsImmediate = true
					st.advance()
					st.skipWhitespace()
				}

				stepIndex := len(q.steps)
				e := q.parsePattern(st, depth+1, childIsImmediate, isInsideAlternation, &childCQ, strBuf)
				if stepIndex == len(q.steps) {
					stepIndex--
				}
				if e == parseErrParentDone {
					if st.next == ')' {
						if childIsImmediate {
							if lastChildStepIndex == 0 {
								return parseErrSyntax
							}
							if int(lastChildStepIndex) >= len(q.steps) {
								return parseErrSyntax
							}
							anchorIdx := int(lastChildStepIndex)
							for {
								q.steps[anchorIdx].isLastChild = true
								nextAlt := q.steps[anchorIdx].alternativeIndex
								if nextAlt == NoStep || int(nextAlt) >= len(q.steps) {
									break
								}
								if int(nextAlt) <= anchorIdx {
									if ord := q.loopBackRepeat(anchorIdx, nextAlt); ord >= 0 {
										// C/query.c:2775-2781 follows this loop-back forever.
										q.problem = repeatsNothing
										st.reset(int(q.repeatSteps[ord].byteOffset))
										return parseErrStructure
									}
									break
								}
								anchorIdx = int(nextAlt)
							}
						}
						if negatedFieldCount > 0 {
							q.addNegatedFields(uint16(startingStepIndex), negatedFieldIDs[:negatedFieldCount])
						}
						st.advance()
						break
					}
					e = parseErrSyntax
				}
				if e != parseErrNone {
					return e
				}

				cq.addAll(childCQ)
				// C/query.c:2757-2808 sets this unconditionally, including
				// after stepIndex-- for a child that emitted no step.
				lastChildStepIndex = uint16(stepIndex)
				childIsImmediate = false
				childCQ = childCQ[:0]
			}
		}

	// Unnamed wildcard: _ (C/query.c:2815-2821)
	case st.next == '_':
		st.advance()
		st.skipWhitespace()
		q.steps = append(q.steps, newQueryStep(wildcardSymbol, depth, isImmediate))

	// Anonymous leaf node: "..." (C/query.c:2824-2841)
	case st.next == '"':
		strStart := st.pos
		if e := parseStringLiteral(st, strBuf); e != parseErrNone {
			return e
		}
		symbol := q.lookupSymbol(string(*strBuf), false)
		if symbol == 0 {
			st.reset(strStart + 1)
			return parseErrNodeType
		}
		q.steps = append(q.steps, newQueryStep(symbol, depth, isImmediate))

	// Field-prefixed pattern: field: ... (C/query.c:2844-2903)
	case st.isIdentStart():
		fieldStart := st.pos
		st.scanIdentifier()
		fieldName := st.source[fieldStart:st.pos]
		st.skipWhitespace()
		if st.next != ':' {
			st.reset(fieldStart)
			return parseErrSyntax
		}
		st.advance()
		st.skipWhitespace()

		var fieldCQ captureQuantifiers
		q.zeroStepEndSet = false
		if e := q.parsePattern(st, depth, isImmediate, isInsideAlternation, &fieldCQ, strBuf); e != parseErrNone {
			if e == parseErrParentDone {
				e = parseErrSyntax
			}
			return e
		}

		fieldID := q.language.fieldIDForName(fieldName)
		if fieldID == 0 {
			if !q.unknownNames {
				st.pos = fieldStart
				return parseErrField
			}
			fieldID = SymNeverMatch // no node has the field
		}
		if len(q.steps) == startingStepIndex {
			// C/query.c:2888-2900 indexes steps[startingStepIndex]
			// unconditionally here; with no inner step that is out of
			// bounds in C, so Go reports the inner pattern's start
			// (or the field name for direct predicate syntax, which
			// returns early and never reaches the suffix check).
			if q.zeroStepEndSet {
				st.reset(int(q.zeroStepEndOffset))
			} else {
				st.reset(fieldStart)
			}
			return parseErrSyntax
		}

		stepIdx := startingStepIndex
		for {
			step := &q.steps[stepIdx]
			step.field = fieldID
			if step.alternativeIndex != NoStep && int(step.alternativeIndex) > stepIdx && int(step.alternativeIndex) < len(q.steps) {
				stepIdx = int(step.alternativeIndex)
			} else {
				break
			}
		}

		cq.addAll(fieldCQ)

	default:
		return parseErrSyntax
	}

	st.skipWhitespace()

	if len(q.steps) == startingStepIndex {
		q.zeroStepEndOffset = patternStartOffset
		q.zeroStepEndSet = true
		// This invocation emitted no matching step (for example a group
		// containing only predicates). Predicate syntax itself returns
		// early above and remains valid inside a real pattern. A bare
		// zero-step expression is accepted as in C (it becomes the
		// pattern's DONE step), but a capture or quantifier suffix
		// would index the missing step, so reject it there.
		switch st.next {
		case '+', '*', '?', '@':
			q.problem = "a predicate cannot be captured or repeated"
			st.reset(int(patternStartOffset))
			return parseErrSyntax
		}
		return parseErrNone
	}

	// Suffix modifiers: +, *, ?, @capture (C/query.c:2911-2977)
	quantifier := rawQuantifierOne
	repeatOffset := st.offset()
	repeatSeen := false
	for {
		switch st.next {
		case '+':
			if !repeatSeen {
				repeatOffset = st.offset()
				repeatSeen = true
			}
			quantifier = quantifierJoin(rawQuantifierOneOrMore, quantifier)
			st.advance()
			st.skipWhitespace()
		case '*':
			if !repeatSeen {
				repeatOffset = st.offset()
				repeatSeen = true
			}
			quantifier = quantifierJoin(rawQuantifierZeroOrMore, quantifier)
			st.advance()
			st.skipWhitespace()
		case '?':
			quantifier = quantifierJoin(rawQuantifierZeroOrOne, quantifier)
			st.advance()
			st.skipWhitespace()
		case '@':
			st.advance()
			if !st.isIdentStart() {
				return parseErrSyntax
			}
			capStart := st.pos
			st.scanIdentifier()
			capName := st.source[capStart:st.pos]
			st.skipWhitespace()

			capID := q.captures.insertName(capName)
			if q.captures.overflow {
				return parseErrSyntax
			}
			cq.addForID(capID, rawQuantifierOne)

			stepIdx := startingStepIndex
			for {
				step := &q.steps[stepIdx]
				step.addCapture(capID)
				if step.alternativeIndex != NoStep && int(step.alternativeIndex) > stepIdx && int(step.alternativeIndex) < len(q.steps) {
					stepIdx = int(step.alternativeIndex)
				} else {
					break
				}
			}
		default:
			goto doneSuffixes
		}
	}
doneSuffixes:

	// Emit quantifier pass-through / skip links (C/query.c:2979-3018)
	switch quantifier {
	case rawQuantifierOneOrMore:
		repeatStep := newQueryStep(wildcardSymbol, depth, false)
		repeatStep.isInsideAlternation = isInsideAlternation
		repeatStep.alternativeIndex = uint16(startingStepIndex)
		repeatStep.isPassThrough = true
		q.steps = append(q.steps, repeatStep)
		q.repeatSteps = append(q.repeatSteps, repeatStepInfo{stepIndex: len(q.steps) - 1, startIndex: startingStepIndex, byteOffset: repeatOffset})
	case rawQuantifierZeroOrMore:
		repeatStep := newQueryStep(wildcardSymbol, depth, false)
		repeatStep.isInsideAlternation = isInsideAlternation
		repeatStep.alternativeIndex = uint16(startingStepIndex)
		repeatStep.isPassThrough = true
		q.steps = append(q.steps, repeatStep)
		q.repeatSteps = append(q.repeatSteps, repeatStepInfo{stepIndex: len(q.steps) - 1, startIndex: startingStepIndex, byteOffset: repeatOffset})

		tailIdx := startingStepIndex
		for {
			nextAlt := q.steps[tailIdx].alternativeIndex
			if nextAlt == NoStep || int(nextAlt) >= len(q.steps)-1 {
				break
			}
			if int(nextAlt) <= tailIdx {
				if ord := q.loopBackRepeat(tailIdx, nextAlt); ord >= 0 {
					// C/query.c:3000-3002 follows this repeat step's
					// loop-back forever. Go guard: reject at its quantifier.
					q.problem = repeatsNothing
					st.reset(int(q.repeatSteps[ord].byteOffset))
					return parseErrStructure
				}
				break // an index that wrapped above 65535 steps: stop here
			}
			tailIdx = int(nextAlt)
		}
		q.steps[tailIdx].alternativeIndex = uint16(len(q.steps))
		q.steps[tailIdx].alternativeIsSkip = true
	case rawQuantifierZeroOrOne:
		tailIdx := startingStepIndex
		for {
			nextAlt := q.steps[tailIdx].alternativeIndex
			if nextAlt == NoStep || int(nextAlt) >= len(q.steps) {
				break
			}
			if int(nextAlt) <= tailIdx {
				if ord := q.loopBackRepeat(tailIdx, nextAlt); ord >= 0 {
					// C/query.c:3008-3010 follows this repeat step's
					// loop-back forever. Go guard: reject at its quantifier.
					q.problem = repeatsNothing
					st.reset(int(q.repeatSteps[ord].byteOffset))
					return parseErrStructure
				}
				break // an index that wrapped above 65535 steps: stop here
			}
			tailIdx = int(nextAlt)
		}
		q.steps[tailIdx].alternativeIndex = uint16(len(q.steps))
		q.steps[tailIdx].alternativeIsSkip = true
	}

	cq.mul(quantifier)
	return parseErrNone
}

// Compile compiles source against lang using pinned C's exact validation rules
// (C ts_query_new, C/query.c:3023-3211).
func Compile(lang *Language, source string) (*Query, *CompileError) {
	return CompileWithOptions(lang, source, CompileOptions{})
}

// CompileWithOptions compiles source against lang with optional behavior flags
// (C ts_query_new, C/query.c:3023-3211).
func CompileWithOptions(lang *Language, source string, opts CompileOptions) (*Query, *CompileError) {
	if !lang.compatibleVersion() {
		return nil, &CompileError{Kind: ErrorLanguage}
	}
	lang.ensureInit()

	q := &Query{
		captures:        newSymbolTable(),
		predicateValues: newSymbolTable(),
		negatedFields:   []uint16{0},
		language:        lang,
		unknownNames:    opts.AllowUnknownNames,
		keepNested:      opts.KeepNestedBranches,
	}

	var strBuf []byte
	st := newStream(source)
	st.skipWhitespace()
	for st.pos < len(st.source) {
		patternIndex := uint32(len(q.patterns))
		startStepIndex := uint32(len(q.steps))
		startPredicateStepIndex := uint32(len(q.predicateSteps))
		q.patterns = append(q.patterns, queryPattern{
			stepsOffset:          startStepIndex,
			predicateStepsOffset: startPredicateStepIndex,
			startByte:            st.offset(),
		})
		var cq captureQuantifiers
		q.repeatSteps, q.branches = q.repeatSteps[:0], q.branches[:0]
		e := q.parsePattern(&st, 0, false, false, &cq, &strBuf)
		q.steps = append(q.steps, newQueryStep(0, DoneDepth, false))

		pat := &q.patterns[len(q.patterns)-1]
		pat.stepsLength = uint32(len(q.steps)) - startStepIndex
		pat.predicateStepsLength = uint32(len(q.predicateSteps)) - startPredicateStepIndex
		pat.endByte = st.offset()

		if e != parseErrNone {
			return nil, &CompileError{Kind: e.errorKind(), Offset: st.offset(), Message: q.problem}
		}
		if q.hasOverflow() {
			return nil, &CompileError{Kind: ErrorSyntax, Offset: st.offset(), Message: tooLarge}
		}
		if opts.RefuseMisplacedPredicates {
			if err := q.misplacedPredicate(); err != nil {
				return nil, err
			}
		}

		q.captureQuantifiers = append(q.captureQuantifiers, cq)

		// Pattern map population + wildcard-root skip (C/query.c:3094-3145).
		// C/query.c:3136-3143 follows the root alternative unconditionally.
		// Go guards, which claim no C rejection:
		// (1) A step's own alternative must move forward. An equal or lower
		//     index is either a repeat step's loop-back, which C follows
		//     forever (rejected at its quantifier), or an index that wrapped
		//     above 65535 steps (the walk stops).
		// (2) The jump to a saved wildcard-root alternative may go backward
		//     (C/query.c:3139-3141), but each jump target must be greater
		//     than the previous one; otherwise the walk stops. Below 65536
		//     steps the walk moves forward between jumps and a wildcard
		//     root's alternative lies after the root, so every walk that
		//     ends in C satisfies this rule and loses no entry.
		wildcardRootAlt := NoStep
		curStart := startStepIndex
		lastWildcardJump := int64(-1)
		for {
			if int(curStart) >= len(q.steps) {
				return nil, &CompileError{Kind: ErrorStructure, Offset: pat.startByte}
			}
			step := &q.steps[curStart]
			if step.symbol == wildcardSymbol && step.depth == 0 && step.field == 0 && int(curStart+1) < len(q.steps) {
				secondStep := &q.steps[curStart+1]
				if secondStep.symbol != wildcardSymbol && secondStep.depth == 1 && !secondStep.isImmediate {
					wildcardRootAlt = step.alternativeIndex
					curStart++
					step = secondStep
					q.hasSkippedWildcardRoot = true
				}
			}

			startDepth := step.depth
			isRooted := startDepth == 0
			for si := curStart + 1; int(si) < len(q.steps); si++ {
				childStep := &q.steps[si]
				if childStep.isDeadEnd {
					break
				}
				if childStep.depth == startDepth {
					isRooted = false
					break
				}
			}

			if q.hasOverflow() {
				return nil, &CompileError{Kind: ErrorSyntax, Offset: pat.startByte, Message: tooLarge}
			}
			q.patternMapInsert(step.symbol, patternEntry{
				stepIndex:    uint16(curStart),
				patternIndex: uint16(patternIndex),
				isRooted:     isRooted,
			})
			if step.symbol == wildcardSymbol {
				q.wildcardRootPatternCount++
			}

			if step.alternativeIndex != NoStep {
				nextStart := uint32(step.alternativeIndex)
				if nextStart <= curStart {
					if ord := q.loopBackRepeat(int(curStart), step.alternativeIndex); ord >= 0 {
						// C/query.c:3137-3138 follows this loop-back forever.
						return nil, &CompileError{Kind: ErrorStructure, Offset: q.repeatSteps[ord].byteOffset, Message: repeatsNothing}
					}
					break
				}
				curStart = nextStart
			} else if wildcardRootAlt != NoStep {
				nextStart := uint32(wildcardRootAlt)
				if int64(nextStart) <= lastWildcardJump {
					break
				}
				lastWildcardJump = int64(nextStart)
				curStart = nextStart
				wildcardRootAlt = NoStep
			} else {
				break
			}
		}

		// Fix up quantifier loop-backs inside alternations (C/query.c:3155-3192).
		patStart := pat.stepsOffset
		patEnd := patStart + pat.stepsLength - 1 // exclude DONE
		for i := patStart; i < patEnd; i++ {
			s := &q.steps[i]
			if !s.isPassThrough || !s.isInsideAlternation || s.alternativeIndex == NoStep || uint32(s.alternativeIndex) >= i {
				continue
			}
			targetIdx := uint32(s.alternativeIndex)
			lastIdx := uint32(q.lastNestedBranch(int(targetIdx), int(i)))
			lastAlt := q.steps[lastIdx].alternativeIndex
			if lastAlt == NoStep || uint32(lastAlt) <= lastIdx || uint32(lastAlt) >= patEnd {
				continue
			}

			s.alternativeIndex = uint16(len(q.steps))
			for more := true; more; {
				copied := q.steps[targetIdx]
				redirect := newQueryStep(0, copied.depth, false)
				redirect.isDeadEnd = true
				redirect.alternativeIndex = uint16(targetIdx + 1)

				more = targetIdx != lastIdx
				targetIdx = uint32(copied.alternativeIndex)
				copied.alternativeIndex = NoStep
				if more {
					copied.alternativeIndex = uint16(len(q.steps) + 2)
				}
				q.steps = append(q.steps, copied, redirect)
			}
		}
		// Reject a pattern whose final step graph lets a cursor state loop
		// without consuming a node. This runs after alternation linking,
		// the '*' tail walk and the fixup above, which remove the cycles
		// C's construction removes. Go guard; pinned C has no such check.
		if closing, cyclic := q.findEpsilonCycle(int(pat.stepsOffset), len(q.steps)); cyclic {
			offset := pat.startByte
			if ord := q.repeatOrdinal(closing); ord >= 0 {
				offset = q.repeatSteps[ord].byteOffset
			}
			return nil, &CompileError{Kind: ErrorStructure, Offset: offset, Message: repeatsNothing}
		}
	}

	if q.hasOverflow() {
		return nil, &CompileError{Kind: ErrorSyntax, Offset: uint32(len(source)), Message: tooLarge}
	}
	q.repeatSteps = nil
	q.branches = nil
	q.zeroStepEndSet = false
	q.cycleColor = nil
	q.cycleStack = nil
	if opts.AllowImpossiblePatterns {
		if errOffset, ok := q.analyzeLater(opts.CheckSupertypeSubtypes); !ok {
			return nil, &CompileError{Kind: ErrorStructure, Offset: errOffset}
		}
	} else if errOffset, ok := q.analyzePatterns(); !ok {
		return nil, &CompileError{Kind: ErrorStructure, Offset: errOffset}
	}
	q.indexPatterns()
	return q, nil
}

// lastNestedBranch returns the first step of the last branch if an alternation starts at step
// start and ends before step end, with CompileOptions.KeepNestedBranches. Otherwise it returns
// start: C links the next branch of the outer alternation there and so replaces the link to
// the second inner branch.
func (q *Query) lastNestedBranch(start, end int) int {
	for q.keepNested {
		next := int(q.steps[start].alternativeIndex)
		if next <= start || next >= end || !q.steps[next-1].isDeadEnd {
			break
		}
		start = next
	}
	return start
}

// branchPredicates is a branch of an alternation that holds predicates.
type branchPredicates struct {
	offset     uint32 // of the branch in the source
	steps      [2]int // where its steps start and end
	predicates [2]int // where its predicate steps start and end
}

// misplacedPredicate returns an error if the last pattern has a predicate that does not do
// what its place says:
//
//   - One that follows a pattern, outside its parentheses. C makes it a pattern of its own,
//     which matches every node, and does not filter the pattern before it.
//   - One in a branch of an alternation, for a capture that the pattern has outside that
//     branch too. C applies every predicate to the whole match, so this one also filters what
//     the other branches match.
func (q *Query) misplacedPredicate() *CompileError {
	last := len(q.patterns) - 1
	pattern := &q.patterns[last]
	if pattern.stepsLength == 1 && last > 0 && q.patterns[last-1].stepsLength > 1 {
		name := q.StringValueForID(q.predicateSteps[pattern.predicateStepsOffset].ValueID)
		return &CompileError{Kind: ErrorPredicate, Offset: pattern.startByte, Message: fmt.Sprintf(
			"#%s must be inside the parentheses of its pattern: ((pattern) (#%s ...))", name, name)}
	}
	for _, branch := range q.branches {
		name := ""
		for i := branch.predicates[0]; i < branch.predicates[1]; i++ {
			value := q.predicateSteps[i]
			if name == "" {
				name = q.StringValueForID(value.ValueID)
			}
			switch {
			case value.Type == PredicateStepDone:
				name = ""
			case value.Type == PredicateStepCapture &&
				(hasCapture(q.steps[pattern.stepsOffset:branch.steps[0]], uint16(value.ValueID)) ||
					hasCapture(q.steps[branch.steps[1]:], uint16(value.ValueID))):
				return &CompileError{Kind: ErrorPredicate, Offset: branch.offset, Message: fmt.Sprintf(
					"#%s in this branch would also apply to the @%s outside it; write one pattern for each branch, or use another capture name",
					name, q.CaptureNameForID(value.ValueID))}
			}
		}
	}
	return nil
}

func hasCapture(steps []queryStep, id uint16) bool {
	for i := range steps {
		if slices.Contains(steps[i].captureIDs[:], id) {
			return true
		}
	}
	return false
}

/*******************
 * Public Query API (C/query.c:3268-3420)
 *******************/

// Language returns the language the query was compiled for.
func (q *Query) Language() *Language { return q.language }

// PatternCount is C ts_query_pattern_count (C/query.c:3268).
func (q *Query) PatternCount() uint32 { return uint32(len(q.patterns)) }

// CaptureCount is C ts_query_capture_count (C/query.c:3272).
func (q *Query) CaptureCount() uint32 { return uint32(len(q.captures.names)) }

// StringCount is C ts_query_string_count (C/query.c:3276).
func (q *Query) StringCount() uint32 { return uint32(len(q.predicateValues.names)) }

// CaptureNameForID is C ts_query_capture_name_for_id (C/query.c:3280).
func (q *Query) CaptureNameForID(index uint32) string {
	if int(index) < len(q.captures.names) {
		return q.captures.names[index]
	}
	return ""
}

// CaptureQuantifierForID is C ts_query_capture_quantifier_for_id (C/query.c:3288).
func (q *Query) CaptureQuantifierForID(patternIndex, captureIndex uint32) Quantifier {
	if int(patternIndex) >= len(q.captureQuantifiers) {
		return QuantifierZero
	}
	cq := q.captureQuantifiers[patternIndex]
	if int(captureIndex) >= len(cq) {
		return QuantifierZero
	}
	return cq[captureIndex].toQuantifier()
}

// StringValueForID is C ts_query_string_value_for_id (C/query.c:3297).
func (q *Query) StringValueForID(index uint32) string {
	if int(index) < len(q.predicateValues.names) {
		return q.predicateValues.names[index]
	}
	return ""
}

// PredicatesForPattern is C ts_query_predicates_for_pattern (C/query.c:3305).
func (q *Query) PredicatesForPattern(patternIndex uint32) []PredicateStep {
	if int(patternIndex) >= len(q.patterns) {
		return nil
	}
	p := &q.patterns[patternIndex]
	if p.predicateStepsLength == 0 {
		return nil
	}
	return q.predicateSteps[p.predicateStepsOffset : p.predicateStepsOffset+p.predicateStepsLength]
}

// PatternStartByte is C ts_query_start_byte_for_pattern (C/query.c:3316).
func (q *Query) PatternStartByte(patternIndex uint32) uint32 {
	return q.patterns[patternIndex].startByte
}

// PatternEndByte is C ts_query_end_byte_for_pattern (C/query.c:3323).
func (q *Query) PatternEndByte(patternIndex uint32) uint32 {
	return q.patterns[patternIndex].endByte
}

// IsPatternRooted is C ts_query_is_pattern_rooted (C/query.c:3330-3341).
func (q *Query) IsPatternRooted(patternIndex uint32) bool {
	for i := range q.patternMap {
		if uint32(q.patternMap[i].patternIndex) == patternIndex && !q.patternMap[i].isRooted {
			return false
		}
	}
	return true
}

// IsPatternNonLocal is C ts_query_is_pattern_non_local (C/query.c:3343-3352).
func (q *Query) IsPatternNonLocal(patternIndex uint32) bool {
	if int(patternIndex) < len(q.patterns) {
		q.ensureRootless()
		return q.patterns[patternIndex].isNonLocal
	}
	return false
}

// IsPatternGuaranteedAtStep is C ts_query_is_pattern_guaranteed_at_step (C/query.c:3354-3369).
func (q *Query) IsPatternGuaranteedAtStep(byteOffset uint32) bool {
	stepIndex := ^uint32(0)
	for _, so := range q.stepOffsets {
		if so.byteOffset > byteOffset {
			break
		}
		stepIndex = uint32(so.stepIndex)
	}
	if uint64(stepIndex) < uint64(len(q.steps)) {
		pattern := 0
		for pattern+1 < len(q.patterns) && q.patterns[pattern+1].stepsOffset <= stepIndex {
			pattern++
		}
		return q.rootGuaranteed(uint16(pattern), uint16(stepIndex))
	}
	return false
}

// DisableCapture is C ts_query_disable_capture (C/query.c:3391-3405).
func (q *Query) DisableCapture(name string) {
	id := q.captures.idForName(name)
	if id != -1 {
		target := uint16(id)
		for i := range q.steps {
			q.steps[i].removeCapture(target)
		}
		q.indexPatterns()
	}
}

// DisablePattern is C ts_query_disable_pattern (C/query.c:3407-3420).
func (q *Query) DisablePattern(patternIndex uint32) {
	w := 0
	origWildcardCount := int(q.wildcardRootPatternCount)
	for i := range q.patternMap {
		if uint32(q.patternMap[i].patternIndex) == patternIndex {
			if i < origWildcardCount {
				q.wildcardRootPatternCount--
			}
			continue
		}
		q.patternMap[w] = q.patternMap[i]
		w++
	}
	q.patternMap = q.patternMap[:w]
	q.indexPatterns()
}

/*******************
 * L1 / L2 Oracle Record Builders
 *******************/

func (q *Query) symbolRecord(id uint16) Symbol {
	return Symbol{ID: id, Name: q.language.symbolName(id)}
}

func (q *Query) fieldRecord(id uint16) Symbol {
	return Symbol{ID: id, Name: q.language.fieldNameForID(id)}
}

// StepRecords returns the L1 records matching pinned C's query_steps.patch
// output (cgo_harness/query_corpus_test.go:pinnedStepRecords).
func (q *Query) StepRecords() []string {
	var out []string
	for i, name := range q.captures.names {
		out = append(out, CaptureName{ID: i, Name: name}.String())
	}
	for p := uint32(0); p < q.PatternCount(); p++ {
		for c := uint32(0); c < q.CaptureCount(); c++ {
			quant := q.CaptureQuantifierForID(p, c)
			if quant != QuantifierZero {
				out = append(out, CaptureQuantifier{Pattern: int(p), Capture: int(c), Quantifier: quant}.String())
			}
		}
	}
	for i, p := range q.patterns {
		out = append(out, Pattern{
			Index:      i,
			StepOffset: p.stepsOffset,
			StepCount:  p.stepsLength,
			StartByte:  p.startByte,
			EndByte:    p.endByte,
		}.String())
	}
	for i, e := range q.patternMap {
		out = append(out, PatternEntry{
			Index:   i,
			Step:    int(e.stepIndex),
			Pattern: int(e.patternIndex),
			Rooted:  e.isRooted,
		}.String())
	}
	for i := range q.steps {
		s := &q.steps[i]
		rec := Step{
			Index:             i,
			Depth:             s.depth,
			Symbol:            q.symbolRecord(s.symbol),
			AlternativeIndex:  s.alternativeIndex,
			Named:             s.isNamed,
			Immediate:         s.isImmediate,
			LastChild:         s.isLastChild,
			PassThrough:       s.isPassThrough,
			DeadEnd:           s.isDeadEnd,
			InsideAlternation: s.isInsideAlternation,
			Missing:           s.isMissing,
			AlternativeIsSkip: s.alternativeIsSkip,
		}
		if s.supertypeSymbol != 0 {
			rec.Supertype = q.symbolRecord(s.supertypeSymbol)
		}
		if s.field != 0 {
			rec.Field = q.fieldRecord(s.field)
		}
		for _, id := range s.captureIDs {
			if id != NoStep {
				rec.CaptureIDs = append(rec.CaptureIDs, id)
			}
		}
		if s.negatedFieldListID != 0 {
			for j := int(s.negatedFieldListID); j < len(q.negatedFields) && q.negatedFields[j] != 0; j++ {
				rec.NegatedFields = append(rec.NegatedFields, q.fieldRecord(q.negatedFields[j]))
			}
		}
		out = append(out, rec.String())
	}
	for _, o := range q.stepOffsets {
		out = append(out, StepOffset{ByteOffset: o.byteOffset, Step: int(o.stepIndex)}.String())
	}
	return out
}

// AnalysisRecords returns the L2 records matching pinned C's output
// (cgo_harness/query_corpus_test.go:pinnedAnalysisRecords), prefixed with
// the `accept` verdict.
func (q *Query) AnalysisRecords() []string {
	q.ensureAnalyzed()
	out := []string{Verdict{Accepted: true}.String()}
	for p := uint32(0); p < q.PatternCount(); p++ {
		out = append(out, PatternAnalysis{
			Pattern:  int(p),
			Rooted:   q.IsPatternRooted(p),
			NonLocal: q.IsPatternNonLocal(p),
		}.String())
	}
	for i := range q.steps {
		s := &q.steps[i]
		out = append(out, StepAnalysis{
			Step:                    i,
			ContainsCaptures:        s.containsCaptures,
			RootPatternGuaranteed:   s.rootPatternGuaranteed,
			ParentPatternGuaranteed: s.parentPatternGuaranteed,
		}.String())
	}
	for _, sym := range q.repeatSymbolsWithRootlessPatterns {
		out = append(out, RepeatSymbol{Symbol: q.symbolRecord(sym)}.String())
	}
	return out
}
