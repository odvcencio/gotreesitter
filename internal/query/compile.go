package query

import (
	"fmt"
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
}

// Error formats the error as "query compile error (<kind>) at byte <offset>".
// The offset is a byte offset into the query source.
func (e *CompileError) Error() string {
	return fmt.Sprintf("query compile error (%s) at byte %d", e.Kind, e.Offset)
}

// Verdict returns the L2 verdict record for this compile error.
func (e *CompileError) Verdict() Verdict {
	return Verdict{Accepted: false, ErrorKind: string(e.Kind), ErrorOffset: e.Offset}
}

// CompileOptions configures CompileWithOptions.
type CompileOptions struct {
	// AllowImpossiblePatterns accepts patterns that C's parse-table analysis
	// rejects as structurally impossible, marking their steps fallible as when
	// C's analysis aborts (C/query.c:1965-1979). The default (false) matches
	// pinned C's ts_query_new exactly.
	AllowImpossiblePatterns bool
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
	armPredID               uint16 // 1-based branch-predicate check ID for lowered alternations; 0 otherwise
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
}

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
	names []string
	byStr map[string]uint16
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
	repeatSymbolsWithRootlessPatterns []uint16
	language                          *Language
	wildcardRootPatternCount          uint16
	hasSkippedWildcardRoot            bool
	// nullableArmEnds is compile-time scratch recording, for each
	// alternation arm start step that can match empty, its arm-end
	// step index. It is cleared before analysis; it is not part of
	// the compiled plan and keeps queryStep at C's 32-byte width.
	nullableArmEnds map[int]int

	// zeroPathCache memoizes stepRangeHasZeroConsumptionPath results by
	// step range. It is cleared whenever a step field the traversal
	// reads, or nullableArmEnds, changes, so a cached result is only
	// reused for unchanged ranges (for example the identical ranges
	// produced by nested single-arm alternations).
	zeroPathCache map[zeroPathRange]bool
	// zeroPathVisited holds generation stamps indexed by absolute step
	// index and zeroPathStack is the traversal stack; both are reused
	// across checks and grow only to the largest range seen.
	zeroPathVisited []uint32
	zeroPathGen     uint32
	zeroPathStack   []int

	// Compiled standard text predicates per pattern (lazily built on first use).
	textPredicates [][]textPredicate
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

func (cq *captureQuantifiers) replace(other captureQuantifiers) {
	*cq = append((*cq)[:0], other...)
}

func (cq *captureQuantifiers) addForID(id uint16, q rawQuantifier) {
	if len(*cq) <= int(id) {
		grown := make([]rawQuantifier, int(id)+1)
		copy(grown, *cq)
		*cq = grown
	}
	(*cq)[id] = quantifierAdd((*cq)[id], q)
}

func (cq *captureQuantifiers) addAll(other captureQuantifiers) {
	if len(*cq) < len(other) {
		grown := make([]rawQuantifier, len(other))
		copy(grown, *cq)
		*cq = grown
	}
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
	if len(*cq) < len(other) {
		grown := make([]rawQuantifier, len(other))
		copy(grown, *cq)
		*cq = grown
	}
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

// addNegatedFields is C ts_query__add_negated_fields (C/query.c:2180-2230).
func (q *Query) addNegatedFields(stepIndex uint16, fieldIDs []uint16) {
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
			q.predicateSteps = append(q.predicateSteps, PredicateStep{
				Type:    PredicateStepString,
				ValueID: uint32(valID),
			})
		} else if st.isIdentStart() {
			symStart := st.pos
			st.scanIdentifier()
			valID := q.predicateValues.insertName(st.source[symStart:st.pos])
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

type zeroPathRange struct {
	start int
	end   int
}

// invalidateZeroPathCache drops memoized zero-consumption results.
// Callers must invoke it whenever a step field the traversal reads
// (alternativeIndex, alternativeIsSkip, isPassThrough, armPredID) or
// nullableArmEnds changes.
func (q *Query) invalidateZeroPathCache() {
	q.zeroPathCache = nil
}

// stepRangeHasZeroConsumptionPath reports whether steps[start:end] can be
// traversed from start to end without consuming a node. It follows only
// forward alternative links (skip links and alternation choices, stored
// as alternative_index by C/query.c:2980-3015), the sequential exit from a
// pass-through repeat step, the sequential bypass of a step whose
// alternative is a skip link, and recorded nullable alternation arm
// exits (nullableArmEnds). A concrete matching step consumes its node
// and blocks the path. This Go guard rejects nullable repetition that
// would form an executable epsilon cycle; the pinned C code contains the
// analogous links with no such guard, so it claims no C rejection.
func (q *Query) stepRangeHasZeroConsumptionPath(start, end int) bool {
	if start >= end {
		return true
	}
	if start < 0 || end > len(q.steps) {
		return false
	}
	key := zeroPathRange{start: start, end: end}
	if result, ok := q.zeroPathCache[key]; ok {
		return result
	}
	if end >= len(q.zeroPathVisited) {
		size := len(q.zeroPathVisited) * 2
		if size < end+1 {
			size = end + 1
		}
		visited := make([]uint32, size)
		copy(visited, q.zeroPathVisited)
		q.zeroPathVisited = visited
	}
	q.zeroPathGen++
	if q.zeroPathGen == 0 {
		clear(q.zeroPathVisited)
		q.zeroPathGen = 1
	}
	gen := q.zeroPathGen
	visited := q.zeroPathVisited
	stack := q.zeroPathStack[:0]
	visited[start] = gen
	stack = append(stack, start)
	result := false
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == end {
			result = true
			break
		}
		step := &q.steps[cur]
		if step.alternativeIndex != NoStep {
			alt := int(step.alternativeIndex)
			if alt > cur && alt <= end && visited[alt] != gen {
				visited[alt] = gen
				stack = append(stack, alt)
			}
		}
		if alt, ok := q.nullableArmEnds[cur]; ok {
			if alt > cur && alt <= end && visited[alt] != gen {
				visited[alt] = gen
				stack = append(stack, alt)
			}
		}
		if step.alternativeIsSkip || step.isPassThrough || step.armPredID != 0 {
			next := cur + 1
			if next <= end && visited[next] != gen {
				visited[next] = gen
				stack = append(stack, next)
			}
		}
	}
	q.zeroPathStack = stack
	if q.zeroPathCache == nil {
		q.zeroPathCache = make(map[zeroPathRange]bool)
	}
	q.zeroPathCache[key] = result
	return result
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
			startIndex := len(q.steps)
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
				// An alternation arm that emitted no matching step (for
				// example a predicate-only arm) has no step to link below.
				st.reset(int(armStartOffset))
				return parseErrSyntax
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

		// Record each arm's nullability before the linking below
		// replaces its alternative_index: a multi-step optional arm
		// (for example ((number) (string))?) otherwise loses its
		// skip destination, and the zero-consumption check for an
		// enclosing '+'/'*' would miss the empty match (C/query.c:
		// 2424-2481 contains the analogous linking with no guard).
		// The recorded exit is the arm-end placeholder step, whose
		// own alternative link leads past the alternation, so the
		// check carries the arm through enclosing sequences and
		// repetitions.
		for i, armStart := range branchStepIndices {
			armEnd := len(q.steps)
			if i+1 < len(branchStepIndices) {
				armEnd = branchStepIndices[i+1] - 1
			}
			// An identical range already recorded by an enclosed
			// single-arm alternation needs no new traversal.
			if recordedEnd, ok := q.nullableArmEnds[armStart]; ok && recordedEnd == armEnd {
				continue
			}
			armCanMatchEmpty := false
			for si := armStart; si < armEnd; si++ {
				astep := &q.steps[si]
				if astep.alternativeIsSkip || astep.isPassThrough || astep.armPredID != 0 {
					armCanMatchEmpty = true
					break
				}
				if _, ok := q.nullableArmEnds[si]; ok {
					armCanMatchEmpty = true
					break
				}
			}
			if armCanMatchEmpty && q.stepRangeHasZeroConsumptionPath(armStart, armEnd) {
				if q.nullableArmEnds == nil {
					q.nullableArmEnds = make(map[int]int)
				}
				q.nullableArmEnds[armStart] = armEnd
				q.invalidateZeroPathCache()
			}
		}

		for i := 0; i < len(branchStepIndices)-1; i++ {
			stepIdx := branchStepIndices[i]
			nextStepIdx := branchStepIndices[i+1]
			q.steps[stepIdx].alternativeIndex = uint16(nextStepIdx)
			endStep := &q.steps[nextStepIdx-1]
			endStep.alternativeIndex = uint16(len(q.steps))
			endStep.isDeadEnd = true
			q.invalidateZeroPathCache()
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
						symbol = q.language.symbolForName(missingName, true)
						if symbol == 0 {
							st.reset(missingStart)
							return parseErrNodeType
						}
					} else if st.next == '"' {
						strStart := st.pos
						if e := parseStringLiteral(st, strBuf); e != parseErrNone {
							return e
						}
						symbol = q.language.symbolForName(string(*strBuf), false)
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
					symbol = q.language.symbolForName(nodeName, true)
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
				if step.supertypeSymbol == 0 {
					st.reset(nodeNameStart - 1)
					return parseErrStructure
				}
				st.advance()
				subtypeStart := st.pos
				if st.isIdentStart() {
					st.scanIdentifier()
					step.symbol = q.language.symbolForName(st.source[subtypeStart:st.pos], true)
				} else if st.next == '"' {
					if e := parseStringLiteral(st, strBuf); e != parseErrNone {
						return e
					}
					step.symbol = q.language.symbolForName(string(*strBuf), false)
				} else {
					return parseErrSyntax
				}
				if step.symbol == 0 {
					st.reset(subtypeStart)
					return parseErrNodeType
				}
				if q.language.hasSupertypeMap() {
					subtypes := q.language.subtypes(step.supertypeSymbol)
					valid := false
					for _, sub := range subtypes {
						if sub == step.symbol {
							valid = true
							break
						}
					}
					if !valid {
						st.reset(nodeNameStart - 1)
						return parseErrStructure
					}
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
								if nextAlt == NoStep || int(nextAlt) <= anchorIdx || int(nextAlt) >= len(q.steps) {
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
		symbol := q.language.symbolForName(string(*strBuf), false)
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
		if e := q.parsePattern(st, depth, isImmediate, isInsideAlternation, &fieldCQ, strBuf); e != parseErrNone {
			if e == parseErrParentDone {
				e = parseErrSyntax
			}
			return e
		}

		fieldID := q.language.fieldIDForName(fieldName)
		if fieldID == 0 {
			st.pos = fieldStart
			return parseErrField
		}
		if len(q.steps) == startingStepIndex {
			st.reset(fieldStart)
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
		// This invocation emitted no matching step (for example a group
		// containing only predicates). Predicate syntax itself returns
		// early above and remains valid inside a real pattern; here the
		// group is used as a matching expression, so reject it before
		// the capture and quantifier suffixes index a missing step.
		st.reset(int(patternStartOffset))
		return parseErrSyntax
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

	// Reject '+'/'*' around a nullable body before creating the repeat
	// pass-through step: its back edge to startingStepIndex would form a
	// zero-consumption cycle. Construction positions stay in wide int
	// locals; stored alternative_index keeps C's uint16 width.
	if (quantifier == rawQuantifierOneOrMore || quantifier == rawQuantifierZeroOrMore) &&
		q.stepRangeHasZeroConsumptionPath(startingStepIndex, len(q.steps)) {
		st.reset(int(repeatOffset))
		return parseErrStructure
	}

	// Emit quantifier pass-through / skip links (C/query.c:2979-3018)
	switch quantifier {
	case rawQuantifierOneOrMore:
		repeatStep := newQueryStep(wildcardSymbol, depth, false)
		repeatStep.isInsideAlternation = isInsideAlternation
		repeatStep.alternativeIndex = uint16(startingStepIndex)
		repeatStep.isPassThrough = true
		q.steps = append(q.steps, repeatStep)
	case rawQuantifierZeroOrMore:
		repeatStep := newQueryStep(wildcardSymbol, depth, false)
		repeatStep.isInsideAlternation = isInsideAlternation
		repeatStep.alternativeIndex = uint16(startingStepIndex)
		repeatStep.isPassThrough = true
		q.steps = append(q.steps, repeatStep)

		tailIdx := startingStepIndex
		for {
			nextAlt := q.steps[tailIdx].alternativeIndex
			if nextAlt == NoStep || int(nextAlt) <= tailIdx || int(nextAlt) >= len(q.steps)-1 {
				break
			}
			tailIdx = int(nextAlt)
		}
		q.steps[tailIdx].alternativeIndex = uint16(len(q.steps))
		q.steps[tailIdx].alternativeIsSkip = true
		q.invalidateZeroPathCache()
	case rawQuantifierZeroOrOne:
		tailIdx := startingStepIndex
		for {
			nextAlt := q.steps[tailIdx].alternativeIndex
			if nextAlt == NoStep || int(nextAlt) <= tailIdx || int(nextAlt) >= len(q.steps) {
				break
			}
			tailIdx = int(nextAlt)
		}
		q.steps[tailIdx].alternativeIndex = uint16(len(q.steps))
		q.steps[tailIdx].alternativeIsSkip = true
		q.invalidateZeroPathCache()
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
		return nil, &CompileError{Kind: ErrorLanguage, Offset: 0}
	}
	lang.ensureInit()

	q := &Query{
		captures:        newSymbolTable(),
		predicateValues: newSymbolTable(),
		negatedFields:   []uint16{0},
		language:        lang,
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
		e := q.parsePattern(&st, 0, false, false, &cq, &strBuf)
		q.steps = append(q.steps, newQueryStep(0, DoneDepth, false))

		pat := &q.patterns[len(q.patterns)-1]
		pat.stepsLength = uint32(len(q.steps)) - startStepIndex
		pat.predicateStepsLength = uint32(len(q.predicateSteps)) - startPredicateStepIndex
		pat.endByte = st.offset()

		if e != parseErrNone {
			return nil, &CompileError{Kind: e.errorKind(), Offset: st.offset()}
		}
		if pat.stepsLength == 1 {
			// Only the DONE step was appended: a predicate-only top-level
			// pattern emitted no matching step.
			return nil, &CompileError{Kind: ErrorSyntax, Offset: pat.startByte}
		}

		q.captureQuantifiers = append(q.captureQuantifiers, cq)

		// Pattern map population + wildcard-root skip (C/query.c:3094-3145).
		// C/query.c:3137-3143 follows the root alternative unconditionally;
		// this Go guard bounds the walk by the pattern's wide step count
		// and requires forward progress (other than the uint16 wrap above
		// 65535 steps, where stored indexes already wrap as in C).
		wildcardRootAlt := NoStep
		curStart := startStepIndex
		patternMapIterations := 0
		for {
			patternMapIterations++
			if patternMapIterations > int(pat.stepsLength)+2 || int(curStart) >= len(q.steps) {
				return nil, &CompileError{Kind: ErrorStructure, Offset: pat.startByte}
			}
			step := &q.steps[curStart]
			if step.symbol == wildcardSymbol && step.depth == 0 && step.field == 0 && int(curStart+1) < len(q.steps) {
				secondStep := &q.steps[curStart+1]
				if secondStep.symbol != wildcardSymbol && secondStep.depth == 1 && !secondStep.isImmediate {
					wildcardRootAlt = step.alternativeIndex
					curStart++
					step = secondStep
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
					if curStart >= 65536 {
						break
					}
					return nil, &CompileError{Kind: ErrorStructure, Offset: pat.startByte}
				}
				curStart = nextStart
			} else if wildcardRootAlt != NoStep {
				nextStart := uint32(wildcardRootAlt)
				if nextStart <= curStart {
					if curStart >= 65536 {
						break
					}
					return nil, &CompileError{Kind: ErrorStructure, Offset: pat.startByte}
				}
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
			target := q.steps[targetIdx]
			targetAlt := target.alternativeIndex
			if targetAlt == NoStep || uint32(targetAlt) <= targetIdx || uint32(targetAlt) >= patEnd {
				continue
			}

			copyIdx := uint32(len(q.steps))
			copied := target
			copied.alternativeIndex = NoStep
			q.steps = append(q.steps, copied)

			redirect := newQueryStep(0, target.depth, false)
			redirect.isDeadEnd = true
			redirect.alternativeIndex = uint16(targetIdx + 1)
			q.steps = append(q.steps, redirect)

			q.steps[i].alternativeIndex = uint16(copyIdx)
			q.invalidateZeroPathCache()
		}
	}

	q.nullableArmEnds = nil

	q.zeroPathCache = nil
	q.zeroPathVisited = nil
	q.zeroPathStack = nil
	q.zeroPathGen = 0
	if errOffset, ok := q.analyzePatterns(opts.AllowImpossiblePatterns); !ok {
		return nil, &CompileError{Kind: ErrorStructure, Offset: errOffset}
	}

	q.compileTextPredicates()
	return q, nil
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
	p := q.patterns[patternIndex]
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
	if int(stepIndex) < len(q.steps) {
		return q.steps[stepIndex].rootPatternGuaranteed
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
