package engine

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/diag"
)

// Parser holds the language tables and per-parse configuration for parsing
// source bytes into syntax trees. A Parser is not safe for concurrent use;
// use ParserPool or one Parser per goroutine.
type Parser struct {
	language         *Language
	denseLimit       int
	smallBase        int
	smallTokenLookup [][]uint16
	smallLookup      [][]smallActionPair

	logger            ParserLogger
	hostLogger        any
	timeoutMicros     uint64
	cancellationFlag  *uint32
	memoryBudgetBytes int64
	parseWorkLimits   ParseWorkLimits
	progress          func(ParseState) bool
	ambiguityProfile  *diag.AmbiguityProfile

	included      []Range
	ccoreIncluded []ccore.Range

	parseBudgetDepth       int
	parseDeadline          time.Time
	parseStoppedReason     ParseStopReason
	activeParseStopCheckFn parseStopCheck

	parseRuntimeMemoryBudgetBytes      int64
	parseRuntimeMemoryBaselineBytes    uint64
	parseRuntimeMemoryBaselineSys      uint64
	parseRuntimeMemoryPoll             uint64
	parseRuntimeMemoryVolumeAtPoll     uint64
	parseRuntimeMemoryHardCeilingBytes int64
	parseMemoryBudgetDiag              parseMemoryBudgetDiagnostic
	parseMemoryBudgetDiagActive        bool
}

// NewParser creates a Parser configured for lang.
func NewParser(lang *Language) *Parser {
	p := &Parser{language: lang}
	p.activeParseStopCheckFn = p.activeParseStopReason
	if lang != nil {
		p.denseLimit = languageDenseLimit(lang)
		p.smallBase = int(lang.largeStateCount())
		derived := lang.acquireParserDerivedTables()
		p.smallTokenLookup = derived.smallTokenLookup
		p.smallLookup = derived.smallLookup
	}
	return p
}

// IncrementalParseProfile reports runtime attribution for an incremental parse.
type IncrementalParseProfile struct {
	ReuseCursorNanos       int64
	ReparseNanos           int64
	ReusedSubtrees         uint64
	ReusedBytes            uint64
	NewNodesAllocated      uint64
	ReuseUnsupported       bool
	ReuseUnsupportedReason string
	OldTreeReuseRoute      bool
	MaxStacksSeen          int
	StopReason             ParseStopReason
	TokensConsumed         uint64
	LastTokenEndByte       uint32
	ExpectedEOFByte        uint32
	ArenaBytesAllocated    int64
	SingleStackTokens      uint64
	MultiStackTokens       uint64
	MultiStackIterations   uint64
}

type parseConfig struct {
	oldTree     *Tree
	tokenSource TokenSource
	profiling   bool
}

// ParseStoppedEarlyError reports a parse that returned a tree but stopped
// before accepting the input. The returned tree is still available to callers
// that want diagnostics or partial output.
type ParseStoppedEarlyError struct {
	Reason  ParseStopReason
	Runtime ParseRuntime
}

// Error returns "parse stopped before accepting input: <reason>", where the
// reason is Reason, or ParseStopNone when Reason is empty. A nil receiver
// returns the text of ErrParseStoppedEarly alone.
func (e *ParseStoppedEarlyError) Error() string {
	if e == nil {
		return ErrParseStoppedEarly.Error()
	}
	reason := e.Reason
	if reason == "" {
		reason = ParseStopNone
	}
	return fmt.Sprintf("%s: %s", ErrParseStoppedEarly, reason)
}

// Is reports whether target is ErrParseStoppedEarly, so errors.Is matches any
// ParseStoppedEarlyError against that sentinel. It does not match a particular
// stop reason; read Reason (for example through errors.As) to tell them apart.
func (e *ParseStoppedEarlyError) Is(target error) bool {
	return target == ErrParseStoppedEarly
}

func parseStoppedEarlyError(tree *Tree) error {
	if tree == nil || !tree.ParseStoppedEarly() {
		return nil
	}
	rt := tree.ParseRuntime()
	reason := rt.StopReason
	if reason == "" {
		reason = tree.ParseStopReason()
	}
	return &ParseStoppedEarlyError{
		Reason:  reason,
		Runtime: rt,
	}
}

func strictParseResult(tree *Tree, err error) (*Tree, error) {
	if err != nil {
		return tree, err
	}
	if stoppedErr := parseStoppedEarlyError(tree); stoppedErr != nil {
		return tree, stoppedErr
	}
	return tree, nil
}

// TokenSourceFactory builds a token source for parser source bytes.
type TokenSourceFactory func(source []byte) (TokenSource, error)

// ParserLogType categorizes parser log messages.
type ParserLogType uint8

const (
	// ParserLogParse emits parser-loop lifecycle and control-flow logs.
	ParserLogParse ParserLogType = iota
	// ParserLogLex emits token-source and token-consumption logs.
	ParserLogLex
)

// ParserLogger receives parser debug logs when configured via SetLogger.
type ParserLogger func(kind ParserLogType, message string)

// ParseOption configures ParseWith behavior.
type ParseOption func(*parseConfig)

// ParseWorkLimits overrides deterministic parser-loop limits for one Parser.
// A zero or negative field keeps the default for that field. Positive values
// replace the thresholds reported in ParseRuntime.
// An edited incremental parse uses the fresh work schedule so its result and
// stop match a fresh parse. Unchanged reparses keep their zero-work path.
// They do not count total operation work or allocated bytes.
// Node checks occur between steps, so a step can exceed a threshold.
//
// These limits count parser work and do not depend on wall-clock time. A
// timeout, cancellation request, memory budget, or invariant failure can still
// stop a parse before a configured work limit.
type ParseWorkLimits struct {
	// IterationLimit bounds the number of parser operations.
	IterationLimit int
	// NodeLimit bounds subtree records allocated during a parse.
	NodeLimit int
}

func normalizeParseWorkLimits(limits ParseWorkLimits) ParseWorkLimits {
	if limits.IterationLimit < 0 {
		limits.IterationLimit = 0
	}
	if limits.NodeLimit < 0 {
		limits.NodeLimit = 0
	}
	return limits
}

func (limits ParseWorkLimits) configured() bool {
	return limits.IterationLimit > 0 || limits.NodeLimit > 0
}

// WithOldTree enables incremental parsing against an edited prior tree.
func WithOldTree(oldTree *Tree) ParseOption {
	return func(c *parseConfig) {
		c.oldTree = oldTree
	}
}

// WithTokenSource provides a custom token source for parsing.
func WithTokenSource(ts TokenSource) ParseOption {
	return func(c *parseConfig) {
		c.tokenSource = ts
	}
}

// WithProfiling enables incremental parse attribution in ParseResult.Profile.
func WithProfiling() ParseOption {
	return func(c *parseConfig) {
		c.profiling = true
	}
}

// ParseResult is returned by ParseWith.
type ParseResult struct {
	Tree *Tree
	// Profile is populated only when ParseWith uses WithProfiling for
	// incremental parsing.
	Profile IncrementalParseProfile
	// ProfileAvailable reports whether Profile contains attribution data.
	ProfileAvailable bool
}

// Language returns the parser's configured language.
func (p *Parser) Language() *Language {
	if p == nil {
		return nil
	}
	return p.language
}

// SetLogger installs a parser debug logger. Pass nil to disable logging.
func (p *Parser) SetLogger(logger ParserLogger) {
	if p == nil {
		return
	}
	p.hostLogger = nil
	p.logger = logger
}

// SetHostLogger installs both the engine logger callback and its original host
// callback value so root's Logger/SetLogger round-trips without growing a
// nested forwarding closure chain.
func (p *Parser) SetHostLogger(host any, logger ParserLogger) {
	if p == nil {
		return
	}
	p.hostLogger = host
	p.logger = logger
}

// HostLogger returns the original host logger installed via SetHostLogger, or
// nil if no host logger is set.
func (p *Parser) HostLogger() any {
	if p == nil {
		return nil
	}
	return p.hostLogger
}

// Logger returns the currently configured parser debug logger.
func (p *Parser) Logger() ParserLogger {
	if p == nil {
		return nil
	}
	return p.logger
}

// ParseState is what the progress callback receives, as C's TSParseState
// (C/api.h:96-100).
type ParseState struct {
	// CurrentByteOffset is the byte offset of the stack version being advanced.
	CurrentByteOffset uint32
	// HasError reports that every stack version is in error (C/parser.c:1481).
	HasError bool
}

// SetProgressCallback sets C's progress callback (TSParseOptions.progress_callback,
// C/api.h:104). The parser calls it about once per 100 parse operations (C/parser.c:81)
// with the state of the parse. If it returns true the parse stops with
// ParseStopCancelled, as when the cancellation flag is raised. Pass nil to remove
// the callback. The callback runs on the parsing goroutine and must not call the parser.
func (p *Parser) SetProgressCallback(cb func(ParseState) bool) {
	if p == nil {
		return
	}
	p.progress = cb
}

func (p *Parser) progressCallback() func(ParseState) bool {
	if p == nil {
		return nil
	}
	return p.progress
}

// SetTimeoutMicros configures a per-parse timeout in microseconds. A value of 0
// disables timeout checks. Parse methods return a tree and nil error on timeout,
// with tree.ParseStopReason() == ParseStopTimeout and tree.ParseStoppedEarly() true.
// Use ParseStrict or another strict parse method to treat early stops as errors.
func (p *Parser) SetTimeoutMicros(timeoutMicros uint64) {
	if p == nil {
		return
	}
	p.timeoutMicros = timeoutMicros
}

// TimeoutMicros returns the parser timeout in microseconds.
func (p *Parser) TimeoutMicros() uint64 {
	if p == nil {
		return 0
	}
	return p.timeoutMicros
}

// SetMemoryBudgetBytes sets a fixed per-parse memory budget for later parse
// calls.
//
//   - A positive value sets a fixed budget.
//   - Zero restores the default budget (larger of 512 MiB and 512 B/input byte).
//   - A negative value turns the per-parse budget off.
//
// The process-heap ceiling still stops a runaway parse (larger of 2 GiB and
// twice the budget; GOT_PARSE_MEMORY_HARD_CEILING_MB sets a fixed ceiling).
func (p *Parser) SetMemoryBudgetBytes(bytes int64) {
	if p == nil {
		return
	}
	if bytes < 0 {
		bytes = -1
	}
	p.memoryBudgetBytes = bytes
}

// MemoryBudgetBytes returns the value set by SetMemoryBudgetBytes. Zero means
// the default budget. A negative value means the per-parse budget is off.
func (p *Parser) MemoryBudgetBytes() int64 {
	if p == nil {
		return 0
	}
	return p.memoryBudgetBytes
}

// SetParseWorkLimits sets deterministic limits for later parse calls. Use a
// zero-value ParseWorkLimits to restore all source-derived defaults.
func (p *Parser) SetParseWorkLimits(limits ParseWorkLimits) {
	if p == nil {
		return
	}
	p.parseWorkLimits = normalizeParseWorkLimits(limits)
}

// ParseWorkLimits returns the parser's configured deterministic work limits.
// Zero fields use source-derived defaults.
func (p *Parser) ParseWorkLimits() ParseWorkLimits {
	if p == nil {
		return ParseWorkLimits{}
	}
	return p.parseWorkLimits
}

// SetCancellationFlag configures a caller-owned cancellation flag.
// Parsing stops when the pointed value becomes non-zero.
func (p *Parser) SetCancellationFlag(flag *uint32) {
	if p == nil {
		return
	}
	p.cancellationFlag = flag
}

// CancellationFlag returns the parser's current cancellation flag pointer.
func (p *Parser) CancellationFlag() *uint32 {
	if p == nil {
		return nil
	}
	return p.cancellationFlag
}

// SetIncludedRanges configures parser include ranges.
// Tokens outside these ranges are skipped.
func (p *Parser) SetIncludedRanges(ranges []Range) {
	if p == nil {
		return
	}
	if len(ranges) == 0 {
		if len(p.included) == 0 && len(p.ccoreIncluded) == 0 {
			return
		}
		p.included = nil
		p.ccoreIncluded = nil
		return
	}
	if len(p.included) > 0 && p.ccoreIncludedMatches(ranges) {
		return
	}
	p.included = normalizeIncludedRanges(ranges)
	p.setCcoreIncludedRanges(ranges)
}

// SetIncludedUTF16Ranges configures parser include ranges from UTF-16
// code-unit ranges. Internal parser points are derived from source as UTF-8
// columns.
func (p *Parser) SetIncludedUTF16Ranges(source []uint16, ranges []UTF16Range) bool {
	converted, ok := IncludedRangesForUTF16(source, ranges)
	if !ok {
		return false
	}
	p.SetIncludedRanges(converted)
	return true
}

// SetIncludedUTF16ByteRanges configures parser include ranges from
// endian-specific UTF-16 bytes.
func (p *Parser) SetIncludedUTF16ByteRanges(source []byte, order UTF16ByteOrder, ranges []UTF16Range) error {
	converted, err := IncludedRangesForUTF16Bytes(source, order, ranges)
	if err != nil {
		return err
	}
	p.SetIncludedRanges(converted)
	return nil
}

// IncludedRanges returns a copy of the configured include ranges.
func (p *Parser) IncludedRanges() []Range {
	if p == nil || len(p.included) == 0 {
		return nil
	}
	out := make([]Range, len(p.included))
	copy(out, p.included)
	return out
}

// TokenSource provides tokens to the parser.
type TokenSource interface {
	// Next returns the next token. It should skip whitespace and comments
	// as appropriate for the language. Returns a zero-Symbol token at EOF.
	Next() Token
}

// TokenSourceRebuilder is an optional extension for token sources that can
// build a fresh equivalent token source for another source buffer.
type TokenSourceRebuilder interface {
	RebuildTokenSource(source []byte, lang *Language) (TokenSource, error)
}

// ByteSkippableTokenSource can jump to a byte offset and return the first
// token at or after that position.
type ByteSkippableTokenSource interface {
	TokenSource
	SkipToByte(offset uint32) Token
}

// PointSkippableTokenSource extends ByteSkippableTokenSource with a hint-based
// skip that avoids recomputing row/column from byte offset.
type PointSkippableTokenSource interface {
	ByteSkippableTokenSource
	SkipToByteWithPoint(offset uint32, pt Point) Token
}

// IncrementalReuseTokenSource is an opt-in marker for custom token sources
// that declare incremental reuse compatibility.
type IncrementalReuseTokenSource interface {
	TokenSource
	SupportsIncrementalReuse() bool
}

type parserStateTokenSource interface {
	SetParserState(state StateID)
	SetGLRStates(states []StateID)
}

type closeableTokenSource interface {
	Close()
}

type resettableTokenSource interface {
	Reset(source []byte)
}

type includedRangeAwareTokenSource interface {
	setIncludedRanges([]Range) bool
}

// errorSymbol is the well-known symbol ID used for error nodes.
const errorSymbol = Symbol(65535)

// ErrNoLanguage is returned when a Parser has no language configured.
var ErrNoLanguage = errors.New("parser has no language configured")

// ErrParseStoppedEarly is matched by ParseStoppedEarlyError when a strict parse
// returns a partial tree.
var ErrParseStoppedEarly = errors.New("parse stopped before accepting input")

// ErrNoTokenSourceFactory is returned when a factory-based parse is called
// without a token source factory.
var ErrNoTokenSourceFactory = errors.New("parser has no token source factory")

// ErrNoTokenSource is returned when a token-source parse is called without a
// token source.
var ErrNoTokenSource = errors.New("parser has no token source")

func (p *Parser) checkLanguageCompatible() error {
	if p == nil || p.language == nil {
		return ErrNoLanguage
	}
	if !p.language.CompatibleWithRuntime() {
		return fmt.Errorf("language version %d incompatible with parser", p.language.languageVersion())
	}
	return nil
}

func (p *Parser) checkDFALexer() error {
	if p == nil || p.language == nil || len(p.language.lexStates()) == 0 {
		return fmt.Errorf("no DFA lexer available for language (use ParseWithTokenSource instead)")
	}
	return nil
}

func closeTokenSource(ts TokenSource) {
	tsClose(ts)
}

func (p *Parser) classifyCoreScanTokenSource(source []byte, ts TokenSource, factory TokenSourceFactory) (_ TokenSource, _ TokenSourceFactory, marked, qualified bool, err error) {
	t, ok := ts.(*coreScanTokenSource)
	if !ok || t == nil {
		return ts, unwrapCoreScanFactory(factory), false, false, nil
	}
	factory = unwrapCoreScanFactory(factory)
	if t.lang != p.language || !sameSourceBytes(t.src, source) {
		return t.fallback, factory, false, false, nil
	}
	q, err := p.ccoreTableProviderQualifiedErr()
	return t.fallback, factory, true, q, err
}

// Parse tokenizes and parses source using the built-in DFA lexer, returning
// a syntax tree.
//
//go:noinline
func (p *Parser) Parse(source []byte) (*Tree, error) {
	return p.parse(source)
}

func (p *Parser) parse(source []byte) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if err := p.checkDFALexer(); err != nil {
		return nil, err
	}
	endBudget := p.enterParseBudget()
	defer endBudget()
	return p.ccoreFullParseErr(source)
}

// ParseStrict is like Parse, but returns ErrParseStoppedEarly when parsing
// returns a partial tree.
//
//go:noinline
func (p *Parser) ParseStrict(source []byte) (*Tree, error) {
	return strictParseResult(p.parse(source))
}

// ParseUTF16 parses UTF-16 code units by encoding them to UTF-8 and retaining
// bidirectional coordinate mapping metadata on the returned tree.
//
//go:noinline
func (p *Parser) ParseUTF16(source []uint16) (*Tree, error) {
	return p.parseUTF16(source)
}

func (p *Parser) parseUTF16(source []uint16) (*Tree, error) {
	utf8Source, sourceMap, err := encodeUTF16ToUTF8WithMapChecked(source)
	if err != nil {
		return nil, err
	}
	tree, err := p.parse(utf8Source)
	if err != nil {
		return nil, err
	}
	attachUTF16Source(tree, source, sourceMap)
	return tree, nil
}

// ParseUTF16Bytes parses UTF-16 source encoded as bytes with an explicit byte
// order.
//
//go:noinline
func (p *Parser) ParseUTF16Bytes(source []byte, order UTF16ByteOrder) (*Tree, error) {
	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	return p.parseUTF16(units)
}

// ParseUTF16WithTokenSourceFactory parses UTF-16 source using a token source
// built from the parser's canonical UTF-8 source view.
//
//go:noinline
func (p *Parser) ParseUTF16WithTokenSourceFactory(source []uint16, factory TokenSourceFactory) (*Tree, error) {
	return p.parseUTF16WithTokenSourceFactory(source, factory)
}

func (p *Parser) parseUTF16WithTokenSourceFactory(source []uint16, factory TokenSourceFactory) (*Tree, error) {
	utf8Source, sourceMap, err := encodeUTF16ToUTF8WithMapChecked(source)
	if err != nil {
		return nil, err
	}
	tree, err := p.parseWithTokenSourceFactory(utf8Source, factory)
	if err != nil {
		return nil, err
	}
	attachUTF16Source(tree, source, sourceMap)
	return tree, nil
}

// ParseUTF16BytesWithTokenSourceFactory parses UTF-16 bytes using a token
// source built from the parser's canonical UTF-8 source view.
//
//go:noinline
func (p *Parser) ParseUTF16BytesWithTokenSourceFactory(source []byte, order UTF16ByteOrder, factory TokenSourceFactory) (*Tree, error) {
	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	return p.parseUTF16WithTokenSourceFactory(units, factory)
}

// ParseWithTokenSource parses source using a custom token source.
//
//go:noinline
func (p *Parser) ParseWithTokenSource(source []byte, ts TokenSource) (*Tree, error) {
	return p.parseWithTokenSource(source, ts)
}

func (p *Parser) parseWithTokenSource(source []byte, ts TokenSource) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if ts == nil {
		return nil, ErrNoTokenSource
	}
	defer closeTokenSource(ts)
	ts, _, marked, qualified, err := p.classifyCoreScanTokenSource(source, ts, nil)
	if err != nil {
		return nil, err
	}
	endBudget := p.enterParseBudget()
	defer endBudget()
	if qualified {
		if tree, ok, err := p.ccoreFullParseProviderErr(source, ccoreTableProvider); ok || err != nil {
			return tree, err
		}
	} else if marked {
		p.ccoreCountProviderDecline()
	}
	return p.ccoreFullParseStreamErr(source, ts)
}

// ParseWithTokenSourceStrict is like ParseWithTokenSource, but returns
// ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseWithTokenSourceStrict(source []byte, ts TokenSource) (*Tree, error) {
	return strictParseResult(p.parseWithTokenSource(source, ts))
}

// ParseWithTokenSourceFactory parses source using a freshly built custom token
// source.
//
//go:noinline
func (p *Parser) ParseWithTokenSourceFactory(source []byte, factory TokenSourceFactory) (*Tree, error) {
	return p.parseWithTokenSourceFactory(source, factory)
}

func (p *Parser) parseWithTokenSourceFactory(source []byte, factory TokenSourceFactory) (*Tree, error) {
	if factory == nil {
		return nil, ErrNoTokenSourceFactory
	}
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	ts, err := factory(source)
	if err != nil {
		return nil, err
	}
	return p.parseWithTokenSource(source, ts)
}

// ParseWithTokenSourceFactoryStrict is like ParseWithTokenSourceFactory, but
// returns ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseWithTokenSourceFactoryStrict(source []byte, factory TokenSourceFactory) (*Tree, error) {
	return strictParseResult(p.parseWithTokenSourceFactory(source, factory))
}

// ParseIncremental re-parses source after edits were applied to oldTree.
// It reuses unchanged subtrees from the old tree for better performance.
// Call oldTree.Edit() for each edit before calling this method.
//
//go:noinline
func (p *Parser) ParseIncremental(source []byte, oldTree *Tree) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) {
		allowed, err := p.ccoreUnchangedTreeAllowed(oldTree, true)
		if err != nil {
			return nil, err
		}
		if allowed {
			return oldTree.retainUnchangedIncrementalResult(), nil
		}
	}
	return p.parseIncrementalChangedSource(source, oldTree)
}

func (p *Parser) parseIncremental(source []byte, oldTree *Tree) (*Tree, error) {
	return p.parseIncrementalAllowUnchanged(source, oldTree, true)
}

// parseIncrementalAllowUnchanged is parseIncremental with the unchanged
// fast path gated on allowUnchanged. UTF-16 entry points pass false
// unless the old tree already is a UTF-16 tree for exactly these units,
// so a retained shared old tree is never written by attachUTF16Source.
func (p *Parser) parseIncrementalAllowUnchanged(source []byte, oldTree *Tree, allowUnchanged bool) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if allowUnchanged && canReuseUnchangedTree(source, oldTree, p.language, p.included) {
		allowed, err := p.ccoreUnchangedTreeAllowed(oldTree, true)
		if err != nil {
			return nil, err
		}
		if allowed {
			return oldTree.retainUnchangedIncrementalResult(), nil
		}
	}
	return p.parseIncrementalChangedSource(source, oldTree)
}

func (p *Parser) parseIncrementalChangedSource(source []byte, oldTree *Tree) (*Tree, error) {
	if err := p.checkDFALexer(); err != nil {
		return nil, err
	}
	if oldTree == nil {
		return p.parse(source)
	}
	endBudget := p.enterParseBudget()
	defer endBudget()
	return p.ccoreReparseErr(source, oldTree)
}

// ParseIncrementalStrict is like ParseIncremental, but returns
// ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseIncrementalStrict(source []byte, oldTree *Tree) (*Tree, error) {
	return strictParseResult(p.parseIncremental(source, oldTree))
}

// ParseIncrementalUTF16 re-parses UTF-16 source after edits were applied to
// oldTree.
//
//go:noinline
func (p *Parser) ParseIncrementalUTF16(source []uint16, oldTree *Tree) (*Tree, error) {
	return p.parseIncrementalUTF16(source, oldTree)
}

// canReuseUnchangedUTF16Tree reports whether the unchanged fast path may
// return oldTree itself for a UTF-16 reparse: the old tree must already
// be a UTF-16 tree whose map describes exactly these units (no pending
// EditUTF16 layer, which would make the map's source the original rather
// than the current document), and the byte-level unchanged conditions
// must hold. A UTF-8 old tree, a missing map, or different units with
// the same UTF-8 (for example a lone surrogate against U+FFFD) decline,
// so the shared old tree is never the one attachUTF16Source writes.
func canReuseUnchangedUTF16Tree(source []byte, oldTree *Tree, lang *Language, included []Range, units []uint16) bool {
	if oldTree == nil || oldTree.sourceEncoding != InputEncodingUTF16 || oldTree.utf16Map == nil ||
		oldTree.utf16Map.currentStale || oldTree.utf16Map.current != nil {
		return false
	}
	if !equalUTF16Units(oldTree.utf16Map.source, units) {
		return false
	}
	return canReuseUnchangedTree(source, oldTree, lang, included)
}

func equalUTF16Units(a, b []uint16) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (p *Parser) parseIncrementalUTF16(source []uint16, oldTree *Tree) (*Tree, error) {
	utf8Source, sourceMap, err := encodeUTF16ToUTF8WithMapChecked(source)
	if err != nil {
		return nil, err
	}
	allowUnchanged := canReuseUnchangedUTF16Tree(utf8Source, oldTree, p.language, p.included, source)
	tree, err := p.parseIncrementalAllowUnchanged(utf8Source, oldTree, allowUnchanged)
	if err != nil {
		return nil, err
	}
	if tree != oldTree {
		attachUTF16Source(tree, source, sourceMap)
	}
	return tree, nil
}

// ParseIncrementalUTF16Bytes re-parses UTF-16 bytes after edits were applied
// to oldTree.
//
//go:noinline
func (p *Parser) ParseIncrementalUTF16Bytes(source []byte, oldTree *Tree, order UTF16ByteOrder) (*Tree, error) {
	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	return p.parseIncrementalUTF16(units, oldTree)
}

// ParseIncrementalUTF16WithTokenSourceFactory re-parses UTF-16 source using a
// token source built from the parser's canonical UTF-8 source view.
//
//go:noinline
func (p *Parser) ParseIncrementalUTF16WithTokenSourceFactory(source []uint16, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	return p.parseIncrementalUTF16WithTokenSourceFactory(source, oldTree, factory)
}

func (p *Parser) parseIncrementalUTF16WithTokenSourceFactory(source []uint16, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	utf8Source, sourceMap, err := encodeUTF16ToUTF8WithMapChecked(source)
	if err != nil {
		return nil, err
	}
	allowUnchanged := canReuseUnchangedUTF16Tree(utf8Source, oldTree, p.language, p.included, source)
	tree, err := p.parseIncrementalWithTokenSourceFactoryAllowUnchanged(utf8Source, oldTree, factory, allowUnchanged)
	if err != nil {
		return nil, err
	}
	if tree != oldTree {
		attachUTF16Source(tree, source, sourceMap)
	}
	return tree, nil
}

// ParseIncrementalUTF16BytesWithTokenSourceFactory re-parses UTF-16 bytes using
// a token source built from the parser's canonical UTF-8 source view.
//
//go:noinline
func (p *Parser) ParseIncrementalUTF16BytesWithTokenSourceFactory(source []byte, oldTree *Tree, order UTF16ByteOrder, factory TokenSourceFactory) (*Tree, error) {
	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	return p.parseIncrementalUTF16WithTokenSourceFactory(units, oldTree, factory)
}

// ParseIncrementalWithTokenSource is like ParseIncremental but uses a custom
// token source.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSource(source []byte, oldTree *Tree, ts TokenSource) (*Tree, error) {
	return p.parseIncrementalWithTokenSource(source, oldTree, ts)
}

func (p *Parser) parseIncrementalWithTokenSource(source []byte, oldTree *Tree, ts TokenSource) (*Tree, error) {
	return p.parseIncrementalWithTokenSourceAllowUnchanged(source, oldTree, ts, true)
}

func (p *Parser) parseIncrementalWithTokenSourceAllowUnchanged(source []byte, oldTree *Tree, ts TokenSource, allowUnchanged bool) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if ts == nil {
		return nil, ErrNoTokenSource
	}
	defer closeTokenSource(ts)
	ts, _, marked, qualified, err := p.classifyCoreScanTokenSource(source, ts, nil)
	if err != nil {
		return nil, err
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	if allowUnchanged && qualified && canReuseUnchangedTree(source, oldTree, p.language, p.included) {
		allowed, err := p.ccoreUnchangedTreeAllowedFor(oldTree, ccoreSourceProvider)
		if err != nil {
			return nil, err
		}
		if allowed {
			return oldTree.retainUnchangedIncrementalResult(), nil
		}
	}
	endBudget := p.enterParseBudget()
	defer endBudget()
	if qualified {
		if tree, ok, err := p.ccoreReparseProviderErr(source, oldTree, ccoreTableProvider); ok || err != nil {
			return tree, err
		}
	} else if marked {
		p.ccoreCountProviderDecline()
	}
	return p.ccoreFullParseStreamErr(source, ts)
}

// ParseIncrementalWithTokenSourceStrict is like ParseIncrementalWithTokenSource,
// but returns ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceStrict(source []byte, oldTree *Tree, ts TokenSource) (*Tree, error) {
	return strictParseResult(p.parseIncrementalWithTokenSource(source, oldTree, ts))
}

// ParseIncrementalWithTokenSourceFactory is like ParseWithTokenSourceFactory
// for an edited old tree.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceFactory(source []byte, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	return p.parseIncrementalWithTokenSourceFactory(source, oldTree, factory)
}

func (p *Parser) parseIncrementalWithTokenSourceFactory(source []byte, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	return p.parseIncrementalWithTokenSourceFactoryAllowUnchanged(source, oldTree, factory, true)
}

func (p *Parser) parseIncrementalWithTokenSourceFactoryAllowUnchanged(source []byte, oldTree *Tree, factory TokenSourceFactory, allowUnchanged bool) (*Tree, error) {
	if factory == nil {
		return nil, ErrNoTokenSourceFactory
	}
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	ts, err := factory(source)
	if err != nil {
		return nil, err
	}
	return p.parseIncrementalWithTokenSourceAllowUnchanged(source, oldTree, ts, allowUnchanged)
}

// ParseIncrementalWithTokenSourceFactoryStrict is like
// ParseIncrementalWithTokenSourceFactory, but returns ErrParseStoppedEarly when
// parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceFactoryStrict(source []byte, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	return strictParseResult(p.parseIncrementalWithTokenSourceFactory(source, oldTree, factory))
}

func attachUTF16Source(tree *Tree, _ []uint16, sourceMap *utf16SourceMap) {
	if tree == nil {
		return
	}
	tree.sourceEncoding = InputEncodingUTF16
	tree.utf16Map = sourceMap
}

// ParseIncrementalProfiled is like ParseIncremental and also returns runtime
// attribution for incremental reuse work vs parse/rebuild work.
//
//go:noinline
func (p *Parser) ParseIncrementalProfiled(source []byte, oldTree *Tree) (*Tree, IncrementalParseProfile, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) {
		allowed, err := p.ccoreUnchangedTreeAllowed(oldTree, true)
		if err != nil {
			return nil, IncrementalParseProfile{}, err
		}
		if allowed {
			return oldTree.retainUnchangedIncrementalResult(), IncrementalParseProfile{}, nil
		}
	}
	return p.parseIncrementalProfiledChangedSource(source, oldTree)
}

func (p *Parser) parseIncrementalProfiled(source []byte, oldTree *Tree) (*Tree, IncrementalParseProfile, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) {
		allowed, err := p.ccoreUnchangedTreeAllowed(oldTree, true)
		if err != nil {
			return nil, IncrementalParseProfile{}, err
		}
		if allowed {
			return oldTree.retainUnchangedIncrementalResult(), IncrementalParseProfile{}, nil
		}
	}
	return p.parseIncrementalProfiledChangedSource(source, oldTree)
}

func (p *Parser) parseIncrementalProfiledChangedSource(source []byte, oldTree *Tree) (*Tree, IncrementalParseProfile, error) {
	if err := p.checkDFALexer(); err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	started := time.Now()
	if oldTree == nil {
		tree, err := p.parse(source)
		if err != nil {
			return nil, IncrementalParseProfile{}, err
		}
		return tree, ccoreFreshProfile(tree, started, "nil_old_tree"), nil
	}
	endBudget := p.enterParseBudget()
	defer endBudget()
	tree, err := p.ccoreReparseErr(source, oldTree)
	if err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	return tree, p.ccoreServedProfile(tree, oldTree, source, started), nil
}

// ParseIncrementalWithTokenSourceProfiled is like ParseIncrementalWithTokenSource
// and also returns runtime attribution for incremental reuse work vs parse/rebuild work.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceProfiled(source []byte, oldTree *Tree, ts TokenSource) (*Tree, IncrementalParseProfile, error) {
	return p.parseIncrementalWithTokenSourceProfiled(source, oldTree, ts)
}

func (p *Parser) parseIncrementalWithTokenSourceProfiled(source []byte, oldTree *Tree, ts TokenSource) (*Tree, IncrementalParseProfile, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	if ts == nil {
		return nil, IncrementalParseProfile{}, ErrNoTokenSource
	}
	defer closeTokenSource(ts)
	ts, _, marked, qualified, err := p.classifyCoreScanTokenSource(source, ts, nil)
	if err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	if qualified && canReuseUnchangedTree(source, oldTree, p.language, p.included) {
		allowed, err := p.ccoreUnchangedTreeAllowedFor(oldTree, ccoreSourceProvider)
		if err != nil {
			return nil, IncrementalParseProfile{}, err
		}
		if allowed {
			return oldTree.retainUnchangedIncrementalResult(), IncrementalParseProfile{}, nil
		}
	}
	endBudget := p.enterParseBudget()
	defer endBudget()
	started := time.Now()
	if qualified {
		tree, ok, err := p.ccoreReparseProviderErr(source, oldTree, ccoreTableProvider)
		if err != nil {
			return nil, IncrementalParseProfile{}, err
		}
		if ok {
			return tree, p.ccoreServedProfile(tree, oldTree, source, started), nil
		}
	} else if marked {
		p.ccoreCountProviderDecline()
	}
	tree, err := p.ccoreFullParseStreamErr(source, ts)
	if err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	return tree, p.ccoreServedProfile(tree, oldTree, source, started), nil
}

func ccoreProfileFromRuntime(rt ParseRuntime, elapsed time.Duration) IncrementalParseProfile {
	nanos := elapsed.Nanoseconds()
	if nanos < 0 {
		nanos = 0
	}
	return IncrementalParseProfile{
		ReparseNanos:        nanos,
		NewNodesAllocated:   uint64(max(rt.NodesAllocated, 0)),
		MaxStacksSeen:       rt.MaxStacksSeen,
		StopReason:          rt.StopReason,
		TokensConsumed:      rt.TokensConsumed,
		LastTokenEndByte:    rt.LastTokenEndByte,
		ExpectedEOFByte:     rt.ExpectedEOFByte,
		ArenaBytesAllocated: rt.ArenaBytesAllocated,
		SingleStackTokens:    rt.SingleStackTokens,
		MultiStackTokens:     rt.MultiStackTokens,
		MultiStackIterations: rt.MultiStackIterations,
	}
}

func ccoreFreshProfile(tree *Tree, started time.Time, reason string) IncrementalParseProfile {
	var rt ParseRuntime
	if tree != nil {
		rt = *tree.rawParseRuntime()
	}
	p := ccoreProfileFromRuntime(rt, time.Since(started))
	p.ReuseUnsupported = true
	p.ReuseUnsupportedReason = reason
	return p
}

func (p *Parser) ccoreServedProfile(tree, oldTree *Tree, source []byte, started time.Time) IncrementalParseProfile {
	if st := tree.ccoreOwnerOf(); st != nil && st.incremental {
		prof := ccoreProfileFromRuntime(*tree.rawParseRuntime(), time.Since(started))
		prof.OldTreeReuseRoute = true
		prof.ReusedSubtrees = uint64(st.reusedNodes)
		prof.ReusedBytes = st.reusedBytes
		return prof
	}
	reason := "ccore_fresh"
	if p.parseWorkLimits.configured() {
		reason = "configured_work_limits"
	} else if oldTree != nil && oldTree.language == p.language && len(oldTree.edits) == 0 && len(oldTree.source) != len(source) {
		reason = incrementalMissingEditForLengthChangeReason
	} else if oldTree != nil && !includedRangesMatchTree(oldTree, p.included) {
		reason = incrementalIncludedRangesChangedReason
	}
	return ccoreFreshProfile(tree, started, reason)
}

// ParseWith parses source using option-based configuration.
//
//go:noinline
func (p *Parser) ParseWith(source []byte, opts ...ParseOption) (ParseResult, error) {
	return p.parseWith(source, newParseConfig(opts))
}

func newParseConfig(opts []ParseOption) parseConfig {
	var cfg parseConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func (p *Parser) parseWith(source []byte, cfg parseConfig) (ParseResult, error) {
	if cfg.profiling {
		if cfg.oldTree != nil {
			if cfg.tokenSource != nil {
				tree, profile, err := p.parseIncrementalWithTokenSourceProfiled(source, cfg.oldTree, cfg.tokenSource)
				return ParseResult{Tree: tree, Profile: profile, ProfileAvailable: true}, err
			}
			tree, profile, err := p.parseIncrementalProfiled(source, cfg.oldTree)
			return ParseResult{Tree: tree, Profile: profile, ProfileAvailable: true}, err
		}
		if cfg.tokenSource != nil {
			tree, err := p.parseWithTokenSource(source, cfg.tokenSource)
			return ParseResult{Tree: tree, ProfileAvailable: false}, err
		}
		tree, err := p.parse(source)
		return ParseResult{Tree: tree, ProfileAvailable: false}, err
	}

	if cfg.oldTree != nil {
		if cfg.tokenSource != nil {
			tree, err := p.parseIncrementalWithTokenSource(source, cfg.oldTree, cfg.tokenSource)
			return ParseResult{Tree: tree, ProfileAvailable: false}, err
		}
		tree, err := p.parseIncremental(source, cfg.oldTree)
		return ParseResult{Tree: tree, ProfileAvailable: false}, err
	}

	if cfg.tokenSource != nil {
		tree, err := p.parseWithTokenSource(source, cfg.tokenSource)
		return ParseResult{Tree: tree, ProfileAvailable: false}, err
	}
	tree, err := p.parse(source)
	return ParseResult{Tree: tree, ProfileAvailable: false}, err
}

// ParseWithStrict is like ParseWith, but returns ErrParseStoppedEarly when
// parsing returns a partial tree. The ParseResult still carries that tree.
//
//go:noinline
func (p *Parser) ParseWithStrict(source []byte, opts ...ParseOption) (ParseResult, error) {
	result, err := p.parseWith(source, newParseConfig(opts))
	if err != nil {
		return result, err
	}
	if stoppedErr := parseStoppedEarlyError(result.Tree); stoppedErr != nil {
		return result, stoppedErr
	}
	return result, nil
}

const (
	incrementalIncludedRangesChangedReason      = "included_ranges_changed"
	incrementalMissingEditForLengthChangeReason = "missing_edit_for_length_change"
)

func canReuseUnchangedTree(source []byte, oldTree *Tree, lang *Language, included []Range) bool {
	if oldTree == nil || oldTree.language != lang || len(oldTree.edits) != 0 {
		return false
	}
	if (len(oldTree.includedRanges) != 0 || len(included) != 0) && !includedRangesMatchTree(oldTree, included) {
		return false
	}
	oldSource := oldTree.source
	if len(oldSource) != len(source) {
		return false
	}
	if len(source) == 0 {
		return true
	}
	if &oldSource[0] == &source[0] {
		return true
	}
	return bytes.Equal(oldSource, source)
}

func allRangesEmpty(ranges []Range) bool {
	for _, r := range ranges {
		if r.EndByte > r.StartByte {
			return false
		}
	}
	return true
}

func includedRangesMatchTree(oldTree *Tree, included []Range) bool {
	var old []Range
	if oldTree != nil {
		old = oldTree.includedRanges
	}
	if len(old) != 0 && len(included) == 0 && allRangesEmpty(old) {
		return false
	}
	i, j := 0, 0
	for {
		for i < len(old) && old[i].EndByte <= old[i].StartByte {
			i++
		}
		for j < len(included) && included[j].EndByte <= included[j].StartByte {
			j++
		}
		if i == len(old) || j == len(included) {
			return i == len(old) && j == len(included)
		}
		if old[i] != included[j] {
			return false
		}
		i++
		j++
	}
}

func markTruncatedTreeHasError(rt ParseRuntime, root *Node) {
	if root == nil || !rt.Truncated {
		return
	}
	root.setHasError(true)
}

func bytesAreParserPadding(source []byte, start, end uint32) bool {
	if uint64(end) > uint64(len(source)) {
		return false
	}
	for i := start; i < end; i++ {
		switch source[i] {
		case ' ', '\t', '\r', '\n', '\f', '\v':
			continue
		case '\\':
			next := i + 1
			if next < end && source[next] == '\n' {
				i = next
				continue
			}
			if next < end && next+1 < end && source[next] == '\r' && source[next+1] == '\n' {
				i = next + 1
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

func parserTailAllowsCleanAcceptance(source []byte, start, end uint32, included []Range) bool {
	if start >= end {
		return true
	}
	if uint64(end) > uint64(len(source)) {
		return false
	}
	if len(included) == 0 {
		return bytesAreParserPadding(source, start, end)
	}
	for _, r := range included {
		if r.EndByte <= start {
			continue
		}
		if r.StartByte >= end {
			break
		}
		overlapStart := max(start, r.StartByte)
		overlapEnd := min(end, r.EndByte)
		if overlapStart < overlapEnd && !bytesAreParserPadding(source, overlapStart, overlapEnd) {
			return false
		}
	}
	return true
}

func normalizeIncludedRanges(ranges []Range) []Range {
	if len(ranges) == 0 {
		return nil
	}
	tmp := make([]Range, 0, len(ranges))
	for _, r := range ranges {
		if r.EndByte <= r.StartByte {
			continue
		}
		tmp = append(tmp, r)
	}
	if len(tmp) == 0 {
		return nil
	}
	sort.Slice(tmp, func(i, j int) bool {
		if tmp[i].StartByte != tmp[j].StartByte {
			return tmp[i].StartByte < tmp[j].StartByte
		}
		return tmp[i].EndByte < tmp[j].EndByte
	})
	out := make([]Range, 0, len(tmp))
	cur := tmp[0]
	for i := 1; i < len(tmp); i++ {
		r := tmp[i]
		if r.StartByte <= cur.EndByte {
			if r.EndByte > cur.EndByte {
				cur.EndByte = r.EndByte
				cur.EndPoint = r.EndPoint
			}
			continue
		}
		out = append(out, cur)
		cur = r
	}
	out = append(out, cur)
	return out
}

func (p *Parser) wrapIncludedRanges(ts TokenSource) TokenSource {
	if p == nil || ts == nil {
		return ts
	}
	if aware, ok := ts.(includedRangeAwareTokenSource); ok && aware.setIncludedRanges(p.included) {
		return ts
	}
	if len(p.included) == 0 {
		return ts
	}
	return newIncludedRangeTokenSource(ts, p.included)
}

type includedRangeTokenSource struct {
	base   TokenSource
	ranges []Range
	idx    int
}

func newIncludedRangeTokenSource(base TokenSource, ranges []Range) TokenSource {
	if base == nil || len(ranges) == 0 {
		return base
	}
	ranges = normalizeIncludedRanges(ranges)
	if len(ranges) == 0 {
		return base
	}
	return &includedRangeTokenSource{base: base, ranges: ranges}
}

func (s *includedRangeTokenSource) SetParserState(state StateID) {
	tsSetParserState(s.base, state)
}

func (s *includedRangeTokenSource) SetGLRStates(states []StateID) {
	tsSetGLRStates(s.base, states)
}

func (s *includedRangeTokenSource) Reset(source []byte) {
	if s == nil {
		return
	}
	s.idx = 0
	tsReset(s.base, source)
}

func (s *includedRangeTokenSource) Close() {
	if s == nil || s.base == nil {
		return
	}
	tsClose(s.base)
}

func (s *includedRangeTokenSource) Next() Token {
	return s.filterToken(Token{}, false)
}

func (s *includedRangeTokenSource) SkipToByte(offset uint32) Token {
	if skipper, ok := tsByteSkipper(s.base); ok {
		return s.filterToken(skipper.SkipToByte(offset), true)
	}
	for {
		tok := s.Next()
		if tok.Symbol == 0 || tok.StartByte >= offset {
			return tok
		}
	}
}

func (s *includedRangeTokenSource) SkipToByteWithPoint(offset uint32, pt Point) Token {
	if skipper, ok := tsPointSkipper(s.base); ok {
		return s.filterToken(skipper.SkipToByteWithPoint(offset, pt), true)
	}
	return s.SkipToByte(offset)
}

func (s *includedRangeTokenSource) filterToken(tok Token, hasToken bool) Token {
	for {
		if !hasToken {
			tok = s.base.Next()
		}
		hasToken = false

		if tok.Symbol == 0 {
			return tok
		}
		if !s.advanceToMatchingRange(tok) {
			return Token{
				StartByte:  tok.EndByte,
				EndByte:    tok.EndByte,
				StartPoint: tok.EndPoint,
				EndPoint:   tok.EndPoint,
			}
		}

		r := s.ranges[s.idx]
		if tok.StartByte < r.StartByte && tok.EndByte <= r.StartByte {
			if skipper, ok := tsByteSkipper(s.base); ok {
				tok = skipper.SkipToByte(r.StartByte)
				hasToken = true
			}
			continue
		}
		if tok.StartByte < r.StartByte {
			if skipper, ok := tsByteSkipper(s.base); ok {
				tok = skipper.SkipToByte(r.StartByte)
				hasToken = true
				continue
			}
			return tok
		}
		if tok.EndByte <= r.StartByte {
			if skipper, ok := tsByteSkipper(s.base); ok {
				tok = skipper.SkipToByte(r.StartByte)
				hasToken = true
			}
			continue
		}
		if tok.StartByte >= r.EndByte {
			s.idx++
			hasToken = true
			continue
		}
		return tok
	}
}

func (s *includedRangeTokenSource) advanceToMatchingRange(tok Token) bool {
	for s.idx < len(s.ranges) && tok.StartByte >= s.ranges[s.idx].EndByte {
		s.idx++
	}
	return s.idx < len(s.ranges)
}
