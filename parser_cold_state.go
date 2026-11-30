package gotreesitter

import "github.com/odvcencio/gotreesitter/internal/ccore"

// parserColdState shares the Parser's existing lazy sidecar slot between
// uncommon features. It preserves the hot Parser layout for ordinary parses.
type parserColdState struct {
	forestDeclineMemoState
	// retryPassObserver is a test seam; it is nil in production.
	retryPassObserver               func(p *Parser, logicalRung string)
	cNodeMemoRetainedCache          []cNodeMemoCacheEntry
	pendingForkStackReserve         []glrStack
	pendingFrontierForkStackReserve []glrStack
	cNodeMemoCollisions             uint64
	// Retokenized paused heads own their lookahead until condense resumes them.
	// Keep these uncommon tokens outside every hot stack version.
	cPausedLookaheads map[*gssNode]Token
	recoveryRuntime   recoveryRuntimeTelemetry
	// memoryBudgetBytes is the SetMemoryBudgetBytes value. Zero keeps the
	// default budget. A negative value turns the per-parse budget off.
	memoryBudgetBytes int64
	// Hidden verification keeps routing but emits no public admission event.
	admissionCountersSuppressed bool
	// ccoreRouteSuppressed prevents a second core attempt within a reparse.
	ccoreRouteSuppressed int
	ccoreIncluded        []ccore.Range
	// progress is the SetProgressCallback value. progressOps and progressOffset are the
	// present engine's cadence and position (the core keeps its own).
	progress       func(ParseState) bool
	progressOps    int
	progressOffset uint32
	// Nonadvancing stateless markers require C recovery ordering and GSS paths.
	crecoveryEmptyExternal bool
	admissionConvergedWork [3]uint64
	// snippetRootMemo maps snippet bytes to a zero-offset copy of the snippet
	// root for the current parse operation (parseSnippetRootWithOffset).
	snippetRootMemo      map[string]*Node
	snippetRootMemoLang  *Language
	snippetRootMemoBytes int
}

// progressCallback returns the progress callback, or nil. The fields live in the cold state
// so that the parser's hot layout is unchanged.
func (p *Parser) progressCallback() func(ParseState) bool {
	if p == nil || p.forestDeclineMemo == nil {
		return nil
	}
	return p.forestDeclineMemo.progress
}
