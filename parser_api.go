package gotreesitter

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/sched"
)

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

type recoveryParseMode uint8

const (
	recoveryParseLegacy recoveryParseMode = iota
	recoveryParseInitialOnly
)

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

func shouldNormalizeIncrementalReturnedTree(tree, oldTree *Tree) bool {
	if tree == nil {
		return false
	}
	if tree.rawParseStoppedEarly() {
		return false
	}
	if oldTree == nil {
		return true
	}
	return rawRootOrNil(tree) != rawRootOrNil(oldTree)
}

func (p *Parser) normalizeReturnedIncrementalTree(tree, oldTree *Tree, source []byte) {
	if !shouldNormalizeIncrementalReturnedTree(tree, oldTree) {
		markStoppedEarlyTreeHasError(tree)
		return
	}
	if compactRecoverEOFRootSpanPreserved(tree) {
		return
	}
	if tree.hasDeferredResultCompatibility() {
		finalizeDeferredReturnedTreeTruncation(tree, source)
		return
	}
	if !tree.resultCompatibilityApplied {
		ranges := p.incrementalResultCompatibilityRanges(tree)
		reason := p.normalizeReturnedTree(rawRootOrNil(tree), source, ranges)
		tree.restoreOmittedRootError()
		if parseStopReasonIsTerminal(reason) {
			tree.setParseStopReason(reason)
			return
		}
		tree.resultCompatibilityApplied = true
	}
	finalizeReturnedTreeRootSpan(tree, source)
}

// incrementalResultCompatibilityRanges returns the reparsed byte spans that
// range-limit result normalization for an incremental reparse, or nil when the
// tree's language is not proven eligible for range-limiting. It is called ONLY
// from the incremental normalization path, so a fresh parse never computes a
// range and its full-tree normalization is byte-identical to before.
func (p *Parser) incrementalResultCompatibilityRanges(tree *Tree) []Range {
	if p == nil || p.language == nil || tree == nil || p.forceFullResultNormalizationWalk || !languageUsesRangeLimitedResultCompatibility(p.language) {
		return nil
	}
	return incrementalReparsedTopLevelRanges(rawRootOrNil(tree), tree.arena, len(tree.borrowedArena) > 0)
}

func shouldNormalizeReturnedTree(tree *Tree) bool {
	return tree != nil && !tree.rawParseStoppedEarly()
}

func (p *Parser) normalizeReturnedTreeForParse(tree *Tree, source []byte) {
	if !shouldNormalizeReturnedTree(tree) {
		markStoppedEarlyTreeHasError(tree)
		return
	}
	if compactRecoverEOFRootSpanPreserved(tree) {
		return
	}
	if tree.hasDeferredResultCompatibility() {
		finalizeDeferredReturnedTreeTruncation(tree, source)
		return
	}
	// COBOL recovery can change the root after internal normalization.
	// Other language normalizers are not safe to repeat on every erroring root.
	if !tree.resultCompatibilityApplied ||
		(p.language != nil && p.language.Name == "cobol" && rawRootStillHasError(tree)) {
		reason := p.normalizeReturnedTree(rawRootOrNil(tree), source, nil)
		tree.restoreOmittedRootError()
		if parseStopReasonIsTerminal(reason) {
			tree.setParseStopReason(reason)
			return
		}
		tree.resultCompatibilityApplied = true
	}
	finalizeReturnedTreeRootSpan(tree, source)
}

// rawRootStillHasError reads the current root, not a cached error summary.
func rawRootStillHasError(tree *Tree) bool {
	root := rawRootOrNil(tree)
	return root != nil && root.hasError()
}

// finalizeDeferredReturnedTreeTruncation enforces the silent-truncation contract
// for a returned tree whose result-compatibility normalization is deferred
// (typescript/tsx via shouldDeferResultCompatibility -- see that function for
// the exact, current, test-ratcheted set; this comment named a third
// language, ini, that shouldDeferResultCompatibility no longer defers).
// finalizeReturnedTreeRootSpan
// is skipped for these trees, so without this a truncated typescript parse
// (checker.ts / dom.generated.d.ts) returns a SILENT prefix-only program root
// (root.HasError()==false, ParseStoppedEarly()==false). The deferred trees
// already carry a correct rt.Truncated (recordParseRuntimeRootStats computes it,
// trivia tail included); only the consumer-visible HasError signal is missing.
// Clean deferred trees (rt.Truncated==false, the common typescript path) are
// untouched and keep their lazy compat.
func finalizeDeferredReturnedTreeTruncation(tree *Tree, _ []byte) {
	if tree == nil || !tree.rawParseRuntime().Truncated {
		return
	}
	// Flush the deferred compat normalization first (only for the rare truncated
	// case) so the HasError mark lands on the final normalized root and cannot be
	// dropped if a normalizer rebuilds the root. ensureResultCompatibility joins
	// the tree's one-shot deferred-finalization boundary.
	tree.ensureResultCompatibility()
	markTruncatedTreeHasError(*tree.rawParseRuntime(), rawRootOrNil(tree))
	if tree.rawParseStopReason() == ParseStopAccepted {
		tree.setParseStopReason(ParseStopAcceptedPrefix)
	}
}

const (
	forestIncrementalReuseUnsupportedReason            = "old tree was built by GSS forest fast path"
	ccoreIncrementalReuseUnsupportedReason             = "old tree was built by the certified core and is reparsed fresh by the legacy engine"
	compactIncrementalReuseUnsupportedReason           = "old tree was compact-materialized without a scanner-quiescence proof"
	checkpointedScannerPrefixFrontierUnsupportedReason = "external_scanner_prefix_frontier_unproven"
)

const forestRecoveryFallbackReuseReason = "forest_recovery_fallback"

func oldTreeDisablesIncrementalReuse(oldTree *Tree) bool {
	return oldTree != nil && oldTree.incrementalReuseDisabled
}

// recoverEOFRootPublished identifies any tree — compact-materialized or
// classic-GLR — whose root is the bare recover_eof ERROR root a producer
// published unwrapped. It does not require tree.compactMaterialized: the
// classic GLR C-recovery port (cRecoverEOFAccept, parser_recover_c.go) sets
// nodeFlagCompactRecoverEOF on its published root but never sets
// compactMaterialized, so a compactMaterialized-gated check never
// recognizes it. This superseded compactRecoverEOFTreeMarked (removed;
// its only production callers now use this predicate, and its one
// remaining test caller inlines the compactMaterialized-gated check
// directly — parsercore_phase0_owned_recovery_materialize_test.go).
// compactRecoverEOFRootSpanPreserved stays tied to compactMaterialized on
// purpose: it protects a compact-only raw-span guarantee the classic
// pipeline does not share.
func recoverEOFRootPublished(tree *Tree) bool {
	return tree != nil && tree.root != nil && tree.root.symbol == errorSymbol &&
		tree.root.hasFlag(nodeFlagCompactRecoverEOF)
}

const (
	compactIncrementalReuseReplayUnsupportedReason = "old tree was compact-materialized without a table-replay proof"
	compactIncrementalReuseTreeUnsupportedReason   = "old tree was compact-materialized with an unproven visible node"
)

// Clause codes for Tree.incrementalReuseUnsupportedClause.
const (
	compactIncrementalReuseClauseScanner uint8 = iota
	compactIncrementalReuseClauseReplay
	compactIncrementalReuseClauseTree
)

func incrementalReuseUnsupportedReasonForTree(oldTree *Tree) string {
	if oldTree.ccoreStateOf() != nil {
		return ccoreIncrementalReuseUnsupportedReason
	}
	if oldTree != nil && oldTree.compactMaterialized {
		switch oldTree.incrementalReuseUnsupportedClause {
		case compactIncrementalReuseClauseReplay:
			return compactIncrementalReuseReplayUnsupportedReason
		case compactIncrementalReuseClauseTree:
			return compactIncrementalReuseTreeUnsupportedReason
		}
		return compactIncrementalReuseUnsupportedReason
	}
	return forestIncrementalReuseUnsupportedReason
}

// checkpointedScannerPrefixFrontierUnproven reports the smallest prefix case
// that a prefix-sensitive scanner cannot transfer safely. A clean
// predecessor gives the parser a known frontier; an edit before the second
// top-level child does not. Keep the check generic across checkpointed
// tree producers, and leave other certified scanners on their existing reuse
// contracts. Compact trees need this early guard as well: their exact scanner
// snapshots do not prove reduction ownership, and waiting for reuseCursor
// would walk every compact candidate before rejecting it. source is the
// edited source; the sole-child exception accepts one horizontal-padding edit
// only when its old and new spans remain at a line start.
func checkpointedScannerPrefixFrontierUnproven(source []byte, oldTree *Tree) bool {
	if oldTree == nil || !languageUsesExternalScannerCheckpoints(oldTree.language) ||
		!languageRequiresExternalScannerPrefixFrontierProof(oldTree.language) ||
		len(oldTree.edits) == 0 || oldTree.root == nil {
		return false
	}
	if oldTree.root.HasError() && !languageSupportsIncrementalReuseFromErrorTree(oldTree.language) {
		return false
	}
	childCount := nodeChildCountNoMaterialize(oldTree.root)
	foundFirst := false
	foundSecond := false
	boundary := uint32(0)
	for index := 0; index < childCount; index++ {
		entry, ok := nodeChildEntryAtNoMaterialize(oldTree.root, index)
		if !ok || !stackEntryHasNode(entry) || stackEntryNodeIsExtra(entry) {
			continue
		}
		if !foundFirst {
			foundFirst = true
			continue
		}
		boundary = stackEntryNodeStartByte(entry)
		foundSecond = true
		break
	}
	if !foundFirst {
		return false
	}
	if !foundSecond {
		// With no later sibling, a single edit that changes only horizontal
		// padding at a line start cannot cross a later top-level reduction.
		// Scanner checkpoints and the normal node-state gates still guard reuse
		// inside the sole child. Keep all other sole-child edits conservative.
		if len(oldTree.edits) == 1 && checkpointedScannerSoleChildPaddingEdit(oldTree.Source(), source, oldTree.edits[0]) {
			return false
		}
		boundary = oldTree.root.endByte
	}
	for editIndex := len(oldTree.edits) - 1; editIndex >= 0; editIndex-- {
		edit := oldTree.edits[editIndex]
		// Map the boundary from the coordinate space after this edit back to
		// the space before it. An edit that reaches the boundary is unsafe.
		boundaryBefore := boundary
		switch {
		case boundary < edit.StartByte:
			// The edit starts after the frontier. The frontier is unchanged.
		case boundary >= edit.NewEndByte:
			delta := int64(edit.OldEndByte) - int64(edit.NewEndByte)
			mapped := int64(boundary) + delta
			if mapped < 0 {
				mapped = 0
			} else if mapped > int64(^uint32(0)) {
				mapped = int64(^uint32(0))
			}
			boundaryBefore = uint32(mapped)
		default:
			return true
		}
		if edit.StartByte <= boundaryBefore {
			return true
		}
		boundary = boundaryBefore
	}
	return false
}

// checkpointedScannerSoleChildPaddingEdit recognizes the only edit that can
// move a sole child's indentation frontier without changing a token's bytes.
// Keep the proof narrow: a later newline, comment, or token change remains on
// the conservative fallback path.
func checkpointedScannerSoleChildPaddingEdit(oldSource, newSource []byte, edit InputEdit) bool {
	if edit.StartByte > edit.OldEndByte || int(edit.OldEndByte) > len(oldSource) {
		return false
	}
	if edit.NewEndByte < edit.StartByte || int(edit.NewEndByte) > len(newSource) {
		return false
	}
	start := int(edit.StartByte)
	end := int(edit.OldEndByte)
	for _, b := range oldSource[start:end] {
		if b != ' ' && b != '\t' {
			return false
		}
	}
	for _, b := range newSource[start:int(edit.NewEndByte)] {
		if b != ' ' && b != '\t' {
			return false
		}
	}
	lineStart := start
	for lineStart > 0 && oldSource[lineStart-1] != '\n' {
		lineStart--
	}
	for _, b := range oldSource[lineStart:start] {
		if b != ' ' && b != '\t' {
			return false
		}
	}
	return true
}

// Authenticate the edited leaf and earlier lexical dependencies before reuse.
func (p *Parser) tryTokenInvariantReuseWithDFA(source []byte, oldTree *Tree, timing *incrementalParseTiming) (*Tree, bool) {
	if oldTreeDisablesIncrementalReuse(oldTree) {
		return nil, false
	}
	if _, _, ok := p.tokenInvariantLeafEditCandidate(source, oldTree); !ok {
		return nil, false
	}
	if p.checkDFALexer() != nil {
		return nil, false
	}
	prevFactory := p.reparseFactory
	p.reparseFactory = nil
	defer func() {
		p.reparseFactory = prevFactory
	}()
	ts := p.acquireParserDFATokenSource(source)
	defer ts.Close()
	tree, ok := p.tryTokenInvariantLeafEdit(source, oldTree, p.wrapIncludedRanges(ts), timing)
	if !ok {
		return nil, false
	}
	p.normalizeReturnedIncrementalTree(tree, oldTree, source)
	return tree, true
}

func (p *Parser) tryTokenInvariantReuseForDisabledOldTree(source []byte, oldTree *Tree, timing *incrementalParseTiming) (*Tree, bool) {
	if !oldTreeDisablesIncrementalReuse(oldTree) {
		return nil, false
	}
	if p == nil || p.language == nil {
		return nil, false
	}
	if !p.disabledOldTreeTokenInvariantLeafAllowed(source, oldTree) {
		return nil, false
	}
	if p.checkDFALexer() != nil {
		return nil, false
	}
	prevFactory := p.reparseFactory
	p.reparseFactory = nil
	defer func() {
		p.reparseFactory = prevFactory
	}()
	ts := p.acquireParserDFATokenSource(source)
	defer ts.Close()
	tree, ok := p.tryTokenInvariantLeafEdit(source, oldTree, p.wrapIncludedRanges(ts), timing)
	if !ok {
		return nil, false
	}
	p.normalizeReturnedIncrementalTree(tree, oldTree, source)
	return tree, true
}

func (p *Parser) disabledOldTreeTokenInvariantLeafAllowed(source []byte, oldTree *Tree) bool {
	if st := oldTree.ccoreStateOf(); st != nil && st.viewOrigin {
		return false
	}
	root, edit, ok := p.tokenInvariantLeafEditCandidate(source, oldTree)
	if !ok {
		return false
	}
	node := oldTree.lastEditedLeaf
	if node == nil || !node.containsByteRange(edit.StartByte, edit.OldEndByte) {
		// Incremental reuse needs the fully-contained (nil-on-miss) semantics,
		// not the C-faithful public walk (which returns the node itself on a
		// miss). Use the contained helper so this fast path is unchanged.
		node = root.descendantForByteRangeContained(edit.StartByte, edit.OldEndByte, false)
	}
	if p.canReuseLanguageTextInvariantNode(source, oldTree, node, edit) {
		return true
	}
	if !tokenInvariantLeafReusable(node) {
		return false
	}
	if oldTree.compactMaterialized {
		// Replayed parser state alone is not an external-scanner proof. A fresh
		// DFA source starts with a fresh scanner payload, so a stateful scanner
		// may only enter the one-leaf re-authentication path when that leaf owns
		// a checkpoint the scanner-aware rescan will restore and verify. A
		// stateless scanner is proven quiescent at every boundary. Everything
		// else fails closed rather than treating preGotoState as scanner state.
		return node.preGotoState != 0 && compactLeafScannerReauthenticationProven(p.language, node)
	}
	switch p.language.Name {
	case "go":
		return true
	case "css", "scss":
		return cssDisabledTreeTokenInvariantLeafAllowed(oldTree, node)
	case "c_sharp":
		return csharpDisabledTreeTokenInvariantLeafAllowed(p.language, node, oldTree.source, source)
	default:
		return false
	}
}

// compactLeafScannerReauthenticationProven reports whether a compact,
// reuse-disabled tree may re-authenticate one edited leaf without reviving
// general subtree reuse. The decision is based on scanner proof class, never a
// language-name allowlist:
//
//   - a proven-stateless scanner has no payload to restore;
//   - an undecided scanner must carry the leaf's serialized checkpoint, which
//     scanDFALeafTokenWithExternalCheckpoint restores and verifies; and
//   - a refuted scanner (for example Python's indentation/delimiter scanner)
//     cannot make this route safe until it has a stronger proof, so it declines.
//
// The checkpoint test deliberately happens before creating a fresh DFA source:
// without it, that source would begin with Create() state and could scan a leaf
// under a parser state that looks authenticated but a scanner state that is not.
func compactLeafScannerReauthenticationProven(lang *Language, leaf *Node) bool {
	switch classifyExternalScannerQuiescence(lang) {
	case scannerQuiescenceProven:
		return true
	case scannerQuiescenceUnknown:
		_, ok := externalScannerCheckpointForNode(leaf)
		return ok
	default:
		return false
	}
}

// compactLeafScannerCheckpointRequired identifies the proof class whose leaf
// scan must authenticate a recorded external-scanner checkpoint. Proven
// stateless scanners use the ordinary scanner-free path; refuted scanners are
// rejected by compactLeafScannerReauthenticationProven before this is queried.
func compactLeafScannerCheckpointRequired(lang *Language) bool {
	return classifyExternalScannerQuiescence(lang) == scannerQuiescenceUnknown
}

func cssDisabledTreeTokenInvariantLeafAllowed(oldTree *Tree, leaf *Node) bool {
	return oldTree != nil && oldTree.forestFastPath && tokenInvariantLeafReusable(leaf)
}

func csharpDisabledTreeTokenInvariantLeafAllowed(lang *Language, leaf *Node, oldSource, newSource []byte) bool {
	switch leaf.Type(lang) {
	case "integer_literal", "real_literal":
		return true
	case "identifier":
		return csharpTokenInvariantIdentifierText(oldSource, leaf) &&
			csharpTokenInvariantIdentifierText(newSource, leaf)
	default:
		return false
	}
}

func csharpTokenInvariantIdentifierText(source []byte, leaf *Node) bool {
	if leaf == nil || leaf.startByte >= leaf.endByte || int(leaf.endByte) > len(source) {
		return false
	}
	text := source[leaf.startByte:leaf.endByte]
	if !csharpSimpleIdentifierBytes(text) {
		return false
	}
	return !csharpTokenInvariantIdentifierKeyword(string(text))
}

func csharpSimpleIdentifierBytes(text []byte) bool {
	if len(text) == 0 {
		return false
	}
	if !csharpIdentifierStartByte(text[0]) {
		return false
	}
	for _, b := range text[1:] {
		if !csharpIdentifierContinueByte(b) {
			return false
		}
	}
	return true
}

func csharpTokenInvariantIdentifierKeyword(text string) bool {
	switch text {
	case "abstract", "add", "alias", "as", "ascending", "async", "await", "base",
		"bool", "break", "by", "byte", "case", "catch", "char", "checked",
		"class", "const", "continue", "decimal", "default", "delegate",
		"descending", "do", "double", "dynamic", "else", "enum", "equals",
		"event", "explicit", "extern", "false", "file", "finally", "fixed",
		"float", "for", "foreach", "from", "get", "global", "goto", "group",
		"if", "implicit", "in", "init", "int", "interface", "internal", "into",
		"is", "join", "let", "lock", "long", "namespace", "new", "notnull",
		"null", "object", "on", "operator", "orderby", "out", "override",
		"params", "partial", "private", "protected", "public", "readonly",
		"record", "ref", "remove", "return", "sbyte", "scoped", "sealed",
		"select", "set", "short", "sizeof", "stackalloc", "static", "string",
		"struct", "switch", "this", "throw", "true", "try", "typeof", "uint",
		"ulong", "unchecked", "unsafe", "ushort", "using", "var", "virtual",
		"void", "volatile", "when", "where", "while", "with", "yield":
		return true
	default:
		return false
	}
}

func freshParseFallbackTiming(start time.Time, tree *Tree, reason string) incrementalParseTiming {
	var timing incrementalParseTiming
	timing.recordFreshFallback(tree, time.Since(start).Nanoseconds(), reason)
	return timing
}

func profileForestRecoveryFallback(timing *incrementalParseTiming, tree *Tree, elapsed time.Duration) IncrementalParseProfile {
	if timing == nil {
		return IncrementalParseProfile{}
	}
	if tree == nil {
		return timing.toProfile()
	}
	timing.recordFreshFallback(tree, elapsed.Nanoseconds(), forestRecoveryFallbackReuseReason)
	return timing.toProfile()
}

func (p *Parser) normalizeReturnedTree(root *Node, source []byte, incrementalRanges []Range) ParseStopReason {
	if p == nil || p.language == nil || root == nil || p.noResultCompatibilityBenchmarkOnly {
		return ParseStopNone
	}
	if reason := p.parseStopReasonNow(); parseStopReasonIsTerminal(reason) {
		return reason
	}
	normalizeResultCompatibility(root, source, p, incrementalRanges)
	return p.parseStopReasonNow()
}

func finalizeReturnedTreeRootSpan(tree *Tree, source []byte) {
	if tree == nil {
		return
	}
	if compactRecoverEOFRootSpanPreserved(tree) {
		return
	}
	root := rawRootOrNil(tree)
	if root == nil {
		return
	}
	continuationEscape := languageLineContinuationEscapeByte(tree.language)
	rt := *tree.rawParseRuntime()
	if rt.StopReason == ParseStopAccepted {
		extendRootToAcceptedCleanTail(root, source, rt.ExpectedEOFByte, tree.includedRanges, continuationEscape)
	}
	rt.RootEndByte = root.endByte
	rt.Truncated = rt.ExpectedEOFByte > root.endByte
	if rt.Truncated && parserTailAllowsCleanAcceptance(source, root.endByte, rt.ExpectedEOFByte, tree.includedRanges, continuationEscape) {
		rt.Truncated = false
	}
	if rt.Truncated && rt.StopReason == ParseStopAccepted {
		rt.StopReason = ParseStopAcceptedPrefix
	}
	markTruncatedTreeHasError(rt, root)
	tree.setParseRuntime(rt)
}

// compactRecoverEOFRootSpanPreserved identifies the one compact result whose
// raw C root intentionally ends before a clean source tail. The shape is
// deliberately exact: ordinary compact ERROR roots and edited trees do not
// bypass the normal root-span finalizer.
func compactRecoverEOFRootSpanPreserved(tree *Tree) bool {
	if tree == nil || !tree.compactMaterialized || tree.language == nil ||
		!tree.language.CompactRecoverEOFCertified || tree.root == nil ||
		!tree.root.IsError() || !tree.root.HasError() ||
		!tree.root.hasFlag(nodeFlagCompactRecoverEOF) {
		return false
	}
	rt := tree.rawParseRuntime()
	return rt.StopReason == ParseStopAccepted && rt.LastTokenWasEOF &&
		rt.ExpectedEOFByte > rt.RootEndByte &&
		rt.LastTokenEndByte == rt.ExpectedEOFByte
}

// markTruncatedTreeHasError repairs the wave2b SILENT-TRUNCATION contract: a
// returned tree whose root does not span the input (rt.Truncated, a real
// non-trivia tail) MUST carry a reliable, consumer-visible error signal. C's
// recovery guarantees its returned tree always spans the input and reports
// HasError() for these inputs (the C-oracle confirms every one of the 14 known
// members has a full-span C root; 7 are ERROR-bearing). When our GLR frontier
// dies mid-file (ParseStopNoStacksAlive) after the live stack already reduced to
// a clean start symbol, we return a prefix-only root with hasError=false and
// ParseStoppedEarly()==false — the swallowed-error class (crystal string.cr,
// typescript checker.ts / dom.generated.d.ts; the _pydecimal.py family). The
// tree is definitionally erroneous (real source past root.EndByte was dropped),
// so surface root.HasError()==true. The tree is left honestly TRUNCATED (root
// span unchanged, rt.Truncated preserved) — matching the established contract
// that a non-clean tail is never silently extended
// (TestFinalizeReturnedTreeRootSpanDoesNotExtendNonCleanTail); making the whole
// span cover the input is the GLR/dispatch layer's job (siblings), not the
// result-reporting layer's.
//
// Only ever SETS the flag (never clears): a truncated tree that already
// reports HasError (11 of the 14 members) is untouched. Trivia-only tails
// already cleared rt.Truncated above. A hard budget abort (node_limit /
// iteration_limit / stack_depth_limit / reuse_budget / token_source_eof)
// reaches this same finalizer through markStoppedEarlyTreeHasError, so it
// gets the identical mark instead of a silently clean truncated root. A
// timeout, cancellation, memory-budget, or invariant-violation stop never
// needs it: finalizeTree (parser.go) already replaces that tree with a
// whole-source ERROR leaf before rt.Truncated is computed, so its root
// always spans the input and rt.Truncated is already false.
func markTruncatedTreeHasError(rt ParseRuntime, root *Node) {
	if !rt.Truncated || root == nil || root.hasError() {
		return
	}
	root.setHasError(true)
}

// markStoppedEarlyTreeHasError applies the markTruncatedTreeHasError contract
// to a tree whose ParseStoppedEarly() is true. These trees skip
// normalizeReturnedTree and finalizeReturnedTreeRootSpan (running the
// compat-normalization tail on a deliberately incomplete parse is unsafe),
// but the parser loop already recorded an accurate rt.Truncated and root span
// before returning (recordParseRuntimeRootStats, parser.go), so the mark can
// apply directly without recomputing either. Call this from every returned-
// tree finalize path that skips normalization because ParseStoppedEarly() is
// true, so a stopped-early tree never silently reports HasError()==false over
// a dropped source tail.
func markStoppedEarlyTreeHasError(tree *Tree) {
	if tree == nil {
		return
	}
	markTruncatedTreeHasError(*tree.rawParseRuntime(), rawRootOrNil(tree))
}

func extendRootToAcceptedCleanTail(root *Node, source []byte, expectedEOFByte uint32, included []Range, continuationEscape byte) bool {
	if root == nil || expectedEOFByte <= root.endByte {
		return false
	}
	if !parserTailAllowsCleanAcceptance(source, root.endByte, expectedEOFByte, included, continuationEscape) {
		return false
	}
	extendNodeEndToByte(root, source, expectedEOFByte)
	return root.endByte >= expectedEOFByte
}

func extendNodeEndToByte(n *Node, source []byte, endByte uint32) {
	if n == nil || endByte <= n.endByte || int(endByte) > len(source) {
		return
	}
	n.endPoint = advancePointByBytes(n.endPoint, source[n.endByte:endByte])
	n.endByte = endByte
}

func (p *Parser) dfaReparseFactory() TokenSourceFactory {
	if p == nil || p.language == nil || len(p.language.LexStates) == 0 {
		return nil
	}
	return func(source []byte) (TokenSource, error) {
		return p.newDFAReparseTokenSource(source), nil
	}
}

func (p *Parser) newDFAReparseTokenSource(source []byte) TokenSource {
	if p == nil || p.language == nil || len(p.language.LexStates) == 0 {
		return nil
	}
	lexer := NewLexer(p.language.LexStates, source)
	return newDFATokenSourceDirectWithCRecovery(lexer, p.language, p.lookupActionIndexFunc(), p.hasKeywordState, p.externalValidByState, p.externalValidMaskByState, p.errorCostCompetitionEnabled())
}

// acquireParserDFATokenSource returns a pooled dfaTokenSource wired to p's
// language tables, reusing the pooled source's retained lexer so steady-state
// parses allocate neither a token source nor a lexer. The caller must Close()
// the returned source (Close returns it to the pool), and its lifetime must
// not extend past that Close. Returns nil when p has no DFA lex tables.
func (p *Parser) acquireParserDFATokenSource(source []byte) *dfaTokenSource {
	if p == nil || p.language == nil || len(p.language.LexStates) == 0 {
		return nil
	}
	return acquireDFATokenSourceReusingLexer(source, p.language, p.lookupActionIndexFunc(), p.hasKeywordState, p.externalValidByState, p.externalValidMaskByState, p.errorCostCompetitionEnabled())
}

// acquireParserDFATokenSourceWithErrorRuns is acquireParserDFATokenSource
// with the lexer's error-run detection (NextWithErrorRuns instead of Next;
// see nextTokenForLexState) forced on regardless of production's own
// errorCostCompetitionEnabled gate. B3 stage S3's native compact recovery
// needs the shared token source to report a genuinely unlexable byte run as
// its own errorSymbol token (mirroring C's skipped-error lexing) rather than
// the plain lexer's silent skip -- the same error-run machinery production's
// C-recovery port relies on, admitted here independently of whether
// production's own cost-model competition happens to be enabled by default
// for this grammar (html's CRecoveryCostCompetitionEnabledByDefault is
// false; CompactStrategy2ErrorRegionCertified is a separate, compact-only
// capability -- design section 7, per-engine certification).
func (p *Parser) acquireParserDFATokenSourceWithErrorRuns(source []byte, forceErrorRuns bool) *dfaTokenSource {
	if p == nil || p.language == nil || len(p.language.LexStates) == 0 {
		return nil
	}
	return acquireDFATokenSourceReusingLexer(source, p.language, p.lookupActionIndexFunc(), p.hasKeywordState, p.externalValidByState, p.externalValidMaskByState, p.errorCostCompetitionEnabled() || forceErrorRuns)
}

func (p *Parser) tokenSourceReparseFactory(ts TokenSource) TokenSourceFactory {
	ts = unwrapCoreScanTokenSource(ts) // the present engine sees the fallback's own interfaces
	if rebuilder, ok := ts.(TokenSourceRebuilder); ok {
		return func(source []byte) (TokenSource, error) {
			return rebuilder.RebuildTokenSource(source, p.language)
		}
	}
	return nil
}

func (p *Parser) parseForRecovery(source []byte) (*Tree, error) {
	return p.parseForRecoveryWithMode(source, recoveryParseLegacy)
}

// parseForRecoveryInitialOnly runs one production recovery parse without the
// retry ladder. It is for a caller that can reject its result safely.
func (p *Parser) parseForRecoveryInitialOnly(source []byte) (*Tree, error) {
	return p.parseForRecoveryWithMode(source, recoveryParseInitialOnly)
}

// parseForRecoveryInitialOnlyOrLegacy runs the initial-only probe first. It
// returns that tree only when accept confirms it. Otherwise it releases the
// probe and runs the unchanged legacy recovery parse.
func (p *Parser) parseForRecoveryInitialOnlyOrLegacy(source []byte, accept func(*Tree) bool) (*Tree, error) {
	initial, initialErr := p.parseForRecoveryInitialOnly(source)
	p.recordRecoveryProbeInitial(p.recoveryParserRetryPasses())
	if initialErr == nil && initial != nil && accept != nil && accept(initial) {
		p.recordRecoveryProbeInitialAccepted()
		return initial, nil
	}
	if initial != nil {
		initial.Release()
	}
	// Do not let the rejected initial-only attempt seed the legacy retry.
	// Return the recovery parser so the snippet reset scrubs transient state.
	p.clearRecoveryParser()

	legacy, legacyErr := p.parseForRecovery(source)
	p.recordRecoveryProbeLegacyFallback(p.recoveryParserRetryPasses())
	return legacy, legacyErr
}

func (p *Parser) parseForRecoveryWithMode(source []byte, mode recoveryParseMode) (*Tree, error) {
	if p == nil || p.language == nil {
		return nil, ErrNoLanguage
	}
	if reason := p.activeParseStopReason(); parseStopReasonIsActive(reason) {
		return nil, &ParseStoppedEarlyError{Reason: reason}
	}
	parser := p.recoveryParser
	if parser == nil || parser.language != p.language {
		if parser != nil {
			releaseSnippetParser(parser)
		}
		parser = acquireSnippetParser(p.language)
		if parser == nil {
			return nil, ErrNoLanguage
		}
		p.recoveryParser = parser
	}
	parser.skipRecoveryReparse = true
	previousInitialOnly := parser.recoveryInitialOnly
	parser.recoveryInitialOnly = mode == recoveryParseInitialOnly
	defer func() {
		parser.recoveryInitialOnly = previousInitialOnly
	}()
	parser.timeoutMicros = p.remainingTimeoutMicros()
	parser.cancellationFlag = p.cancellationFlag
	parser.parseWorkLimits = p.parseWorkLimits
	if p.reparseFactory != nil {
		ts, err := p.reparseFactory(source)
		if err != nil {
			return nil, err
		}
		tree, err := parser.ParseWithTokenSource(source, ts)
		if tree != nil && parseStopReasonIsActive(tree.rawParseStopReason()) {
			p.markActiveParseStopped(tree.rawParseStopReason())
		}
		return tree, err
	}
	tree, err := parser.Parse(source)
	if tree != nil && parseStopReasonIsActive(tree.rawParseStopReason()) {
		p.markActiveParseStopped(tree.rawParseStopReason())
	}
	return tree, err
}

func (p *Parser) recoveryParserRetryPasses() uint64 {
	if p == nil || p.recoveryParser == nil || p.recoveryParser.fullParseRetryPassesTaken <= 0 {
		return 0
	}
	return uint64(p.recoveryParser.fullParseRetryPassesTaken)
}

func (p *Parser) clearRecoveryParser() {
	if p == nil || p.recoveryParser == nil {
		return
	}
	releaseSnippetParser(p.recoveryParser)
	p.recoveryParser = nil
}

func (p *Parser) borrowCompatibilityArena(arena *nodeArena) {
	if p == nil || arena == nil {
		return
	}
	for _, existing := range p.compatibilityBorrowedArenas {
		if existing == arena {
			return
		}
	}
	arena.Retain()
	p.compatibilityBorrowedArenas = append(p.compatibilityBorrowedArenas, arena)
}

func (p *Parser) borrowCompatibilityTreeArenas(tree *Tree) {
	if p == nil || tree == nil {
		return
	}
	p.borrowCompatibilityArena(tree.arena)
	for _, arena := range tree.borrowedArena {
		p.borrowCompatibilityArena(arena)
	}
}

func (p *Parser) takeCompatibilityBorrowedArenas() []*nodeArena {
	if p == nil || len(p.compatibilityBorrowedArenas) == 0 {
		return nil
	}
	out := p.compatibilityBorrowedArenas
	p.compatibilityBorrowedArenas = nil
	return out
}

func (p *Parser) releaseCompatibilityBorrowedArenas() {
	if p == nil || len(p.compatibilityBorrowedArenas) == 0 {
		return
	}
	for _, arena := range p.compatibilityBorrowedArenas {
		if arena != nil {
			arena.Release()
		}
	}
	clear(p.compatibilityBorrowedArenas)
	p.compatibilityBorrowedArenas = nil
}

// parseWithSnippetParser runs a recovery snippet parse. timeoutMicros is
// optional so callers can inherit a parent parser timeout when needed.
func parseWithSnippetParser(lang *Language, source []byte, timeoutMicros ...uint64) (*Tree, error) {
	return parseWithSnippetParserInheriting(lang, source, nil, timeoutMicros...)
}

func parseWithSnippetParserInheriting(lang *Language, source []byte, parent *Parser, timeoutMicros ...uint64) (*Tree, error) {
	parser := acquireSnippetParser(lang)
	if parser == nil {
		return nil, ErrNoLanguage
	}
	defer releaseSnippetParser(parser)
	if parent != nil {
		parser.timeoutMicros = parent.remainingTimeoutMicros()
		parser.cancellationFlag = parent.cancellationFlag
		parser.parseWorkLimits = parent.parseWorkLimits
		if reason := parent.activeParseStopReason(); parseStopReasonIsActive(reason) {
			parser.parseStoppedReason = reason
			parser.parseBudgetDepth = 1
		}
	}
	if parent == nil && len(timeoutMicros) > 0 && timeoutMicros[0] > 0 {
		parser.timeoutMicros = timeoutMicros[0]
	}
	tree, err := parser.Parse(source)
	if parent != nil && tree != nil && parseStopReasonIsActive(tree.rawParseStopReason()) {
		parent.markActiveParseStopped(tree.rawParseStopReason())
	}
	return tree, err
}

// parseSnippetRootWithOffset parses source[start:end] with a snippet parser
// that inherits parent's limits. It returns a new copy of the snippet root,
// shifted to start. The copy owns its own small arena, so the caller may keep,
// clone or change its nodes.
//
// Result normalization runs on every pass of the parent's retry ladder, and
// each pass would parse the same snippet again through the snippet parser's
// own retry ladder. Inside one parent parse operation, the snippet result
// depends only on the language and the snippet bytes. The parent therefore
// keeps a zero-offset copy of each finished snippet root until the operation
// ends. Later calls clone that copy instead of parsing again. A stopped
// snippet parse, or a parent that has stopped, bypasses the memo. The memo
// holds at most len(source) snippet bytes, so it retains no more than about
// one compact copy of the input.
func parseSnippetRootWithOffset(lang *Language, source []byte, start, end uint32, parent *Parser) (*Node, bool) {
	if lang == nil || end <= start || int(end) > len(source) {
		return nil, false
	}
	snippet := source[start:end]
	startPoint := advancePointByBytes(Point{}, source[:start])
	memoActive := parent != nil && parent.cNodeMemoOperationDepth > 0 &&
		!parseStopReasonIsActive(parent.activeParseStopReason())
	if memoActive {
		if cold := parent.forestDeclineMemo; cold != nil && cold.snippetRootMemoLang == lang {
			if root := cold.snippetRootMemo[string(snippet)]; root != nil {
				return cloneTreeNodesWithOffset(root, start, startPoint), true
			}
		}
	}
	tree, err := parseWithSnippetParserInheriting(lang, snippet, parent)
	if tree == nil {
		return nil, false
	}
	defer tree.Release()
	root := tree.RootNode()
	if err != nil || root == nil {
		return nil, false
	}
	if memoActive && !parseStopReasonIsActive(tree.rawParseStopReason()) &&
		!parseStopReasonIsActive(parent.activeParseStopReason()) {
		cold := parent.ensureParserColdState()
		if cold.snippetRootMemoLang == nil {
			cold.snippetRootMemoLang = lang
		}
		if cold.snippetRootMemoLang == lang && cold.snippetRootMemoBytes+len(snippet) <= len(source) {
			if cold.snippetRootMemo == nil {
				cold.snippetRootMemo = make(map[string]*Node)
			}
			cold.snippetRootMemo[string(snippet)] = cloneTreeNodesWithOffset(root, 0, Point{})
			cold.snippetRootMemoBytes += len(snippet)
		}
	}
	return cloneTreeNodesWithOffset(root, start, startPoint), true
}

// clearSnippetRootMemo drops the snippet roots that parseSnippetRootWithOffset
// kept for the parse operation that just ended.
func (p *Parser) clearSnippetRootMemo() {
	if p == nil || p.forestDeclineMemo == nil {
		return
	}
	cold := p.forestDeclineMemo
	clear(cold.snippetRootMemo)
	cold.snippetRootMemoLang = nil
	cold.snippetRootMemoBytes = 0
}

type closeableTokenSource interface {
	Close()
}

// classifyCoreScanTokenSource is the one place that decides how a token-source
// request enters the core route. It runs after the source is built and checked.
// It returns the source the present engine must run with (the fallback of a
// trusted wrapper, otherwise ts itself), the factory with wrapper results
// removed, whether the request is marked (the source is the trusted wrapper,
// bound to this parser's language and to source), and whether it is qualified
// (marked, and the language's certificate lists the table-backed provider). A
// request that is not qualified stays on the present engine, and the source is
// never consumed by this check. A marked request that is not qualified is one
// the core declines: the caller counts it with ccoreCountProviderDecline where
// the core would have been asked.
func (p *Parser) classifyCoreScanTokenSource(source []byte, ts TokenSource, factory TokenSourceFactory) (_ TokenSource, _ TokenSourceFactory, marked, qualified bool) {
	t, ok := ts.(*coreScanTokenSource)
	if !ok || t == nil {
		return ts, unwrapCoreScanFactory(factory), false, false
	}
	factory = unwrapCoreScanFactory(factory)
	if t.lang != p.language || !sameSourceBytes(t.src, source) {
		return t.fallback, factory, false, false
	}
	return t.fallback, factory, true, p.ccoreTableProviderQualified()
}

func manageTokenSourceLifetime(ts TokenSource) func() {
	closer, ok := ts.(closeableTokenSource)
	if !ok {
		return func() {}
	}
	return closer.Close
}

// parseWithTokenSource stamps the retry stop signal of the operation on its result.
func (p *Parser) parseWithTokenSource(source []byte, ts TokenSource, reparseFactory TokenSourceFactory) (tree *Tree, err error) {
	p.retryCutBegin()
	defer func() { p.retryCutEnd(tree) }()
	return p.parseWithTokenSourceRun(source, ts, reparseFactory)
}

func (p *Parser) parseWithTokenSourceRun(source []byte, ts TokenSource, reparseFactory TokenSourceFactory) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if ts == nil {
		return nil, ErrNoTokenSource
	}
	ts, reparseFactory, marked, qualified := p.classifyCoreScanTokenSource(source, ts, reparseFactory)
	// Phase-3 dual-route admission switch (admission_switch.go). This entry
	// point honors the switch, but a caller-supplied token source is never
	// eligible: the compact candidate route reproduces the production DFA token
	// stream and cannot honor arbitrary tokens, so this always declines and
	// runs production. The seam stays here so the policy is enforced in one
	// place for every fresh full-parse entry point. The timeout scope opens
	// first so that both routes share one deadline.
	endSharedParseBudget := p.enterParseBudget()
	defer endSharedParseBudget()
	if qualified && !p.recoveryInitialOnly {
		// A qualified scan provider: the core serves the request with its own
		// provider and never calls the source. The source is still closed once.
		if tree, ok := p.ccoreFullParseProvider(source, ccoreTableProvider); ok {
			manageTokenSourceLifetime(ts)()
			return tree, nil
		}
	} else {
		allowStream := !marked
		if marked {
			allowStream = p.ccoreCountProviderDecline()
		}
		if allowStream && !p.recoveryInitialOnly {
			if tree, ok := p.ccoreFullParseStream(source, ts); ok {
				manageTokenSourceLifetime(ts)()
				return tree, nil
			}
		}
	}
	if !p.recoveryInitialOnly {
		if tree, ok := p.attemptAdmissionCandidateFullParse(source, nil, false); ok {
			return tree, nil
		}
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	p.fullParseRetryPassesTaken = 0
	p.releaseCompatibilityBorrowedArenas()
	p.clearRecoveryParser()
	defer p.clearRecoveryParser()
	releaseTS := manageTokenSourceLifetime(ts)
	defer releaseTS()
	prevFactory := p.reparseFactory
	p.reparseFactory = reparseFactory
	defer func() {
		p.reparseFactory = prevFactory
	}()
	deterministicExternalConflicts := fullParseUsesDeterministicExternalConflicts(p.language)
	initialMaxStacks := fullParseInitialMaxStacks(p.language, p.maxConflictWidth, source)
	workCountSetNextParseAttempt("initial_full", "fresh_token_source_full_parse")
	tree := p.parseInternal(source, p.wrapIncludedRanges(ts), nil, nil, arenaClassFull, nil, initialMaxStacks, 0, 0, deterministicExternalConflicts)
	if observe := p.retryPassObserverFunc(); observe != nil {
		observe(p, "first_pass")
	}
	if !p.recoveryInitialOnly && tree != nil && tree.rawParseEligibleForFreshRetryLadder() {
		tree = p.freshRetryLadderStep(source, ts, initialMaxStacks, deterministicExternalConflicts, tree)
		if tree != nil && !tree.rawParseStoppedEarly() && shouldRepeatExternalScannerFullParse(p.language, tree) {
			tree = p.freshRetryLadderStep(source, ts, initialMaxStacks, deterministicExternalConflicts, tree)
		}
	}
	p.normalizeReturnedTreeForParse(tree, source)
	if !p.recoveryInitialOnly {
		tree, _ = p.maybeReplaceRecoveredTokenSourceTreeWithForest(source, tree, ts)
	}
	return tree, nil
}

// parseIncrementalWithTokenSource stamps the retry stop signal of the operation on its result.
func (p *Parser) parseIncrementalWithTokenSource(source []byte, oldTree *Tree, ts TokenSource, reparseFactory TokenSourceFactory) (tree *Tree, err error) {
	p.retryCutBegin()
	defer func() { p.retryCutEnd(tree) }()
	return p.parseIncrementalWithTokenSourceRun(source, oldTree, ts, reparseFactory)
}

func (p *Parser) parseIncrementalWithTokenSourceRun(source []byte, oldTree *Tree, ts TokenSource, reparseFactory TokenSourceFactory) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if ts == nil {
		return nil, ErrNoTokenSource
	}
	ts, reparseFactory, marked, qualified := p.classifyCoreScanTokenSource(source, ts, reparseFactory)
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	releaseTS := manageTokenSourceLifetime(ts)
	defer releaseTS()
	kind := ccoreSourceStream
	if qualified {
		kind = ccoreSourceProvider
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) && (p.ccoreNeverServes() || !certified.EverActive() || p.ccoreUnchangedTreeAllowedFor(oldTree, kind)) {
		return oldTree.retainUnchangedIncrementalResult(), nil
	}
	if reparseFactory == nil {
		reparseFactory = p.tokenSourceReparseFactory(ts)
	}
	if qualified {
		endBudget := p.enterParseBudget() // one budget scope for the core attempt and the fallback
		defer endBudget()
		if tree, ok := p.ccoreReparseProvider(source, oldTree, ccoreTableProvider); ok {
			return tree, nil
		}
	} else {
		allowStream := !marked
		if marked {
			allowStream = p.ccoreCountProviderDecline()
		}
		if allowStream && !p.recoveryInitialOnly {
			endBudget := p.enterParseBudget()
			defer endBudget()
			if tree, ok := p.ccoreReparseStream(source, oldTree, ts); ok {
				return tree, nil
			}
		}
	}
	return p.parseIncrementalWithTokenSourceChanged(source, oldTree, ts, reparseFactory)
}

func (p *Parser) parseIncrementalWithTokenSourceChanged(source []byte, oldTree *Tree, ts TokenSource, reparseFactory TokenSourceFactory) (*Tree, error) {
	endParseBudget := p.enterParseBudget()
	defer endParseBudget()
	p.fullParseRetryPassesTaken = 0
	prevFactory := p.reparseFactory
	p.reparseFactory = reparseFactory
	defer func() {
		p.reparseFactory = prevFactory
	}()
	tree, err := p.parseIncrementalInternal(source, oldTree, p.wrapIncludedRanges(ts), nil)
	if err != nil {
		return nil, err
	}
	// Never hand oldTree to the retry helper: it releases the losing tree,
	// and oldTree is owned by the caller.
	if initialMaxStacks := fullParseInitialMaxStacks(p.language, p.maxConflictWidth, source); tree != oldTree && shouldRetryIncrementalParseAsFull(tree, len(source), initialMaxStacks) {
		tree = p.retryIncrementalParseAsFullWithTokenSource(source, ts, initialMaxStacks, tree, nil)
	}
	// A separate, narrower fail-closed floor for ParseStopMemoryBudget: see
	// shouldRetryIncrementalMemoryBudgetAsPlainFull (issue #454).
	if tree != oldTree && shouldRetryIncrementalMemoryBudgetAsPlainFull(tree, len(source)) {
		tree = p.retryIncrementalMemoryBudgetAsPlainFullWithTokenSource(source, ts, tree, nil)
	}
	p.normalizeReturnedIncrementalTree(tree, oldTree, source)
	tree, _ = p.maybeReplaceRecoveredTokenSourceTreeWithForest(source, tree, ts)
	return tree, nil
}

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
	// IterationLimit bounds the number of parser iterations (core operations
	// on certified grammars).
	IterationLimit int
	// StackDepthLimit bounds the primary stack depth on the legacy parser.
	//
	// Deprecated: StackDepthLimit has no effect on certified grammars served by
	// the core and will be removed in v1; use SetMemoryBudgetBytes,
	// IterationLimit, or NodeLimit instead.
	StackDepthLimit int
	// NodeLimit bounds nodes allocated during a parse (subtree records on
	// certified grammars).
	NodeLimit int
}

func normalizeParseWorkLimits(limits ParseWorkLimits) ParseWorkLimits {
	if limits.IterationLimit < 0 {
		limits.IterationLimit = 0
	}
	if limits.StackDepthLimit < 0 {
		limits.StackDepthLimit = 0
	}
	if limits.NodeLimit < 0 {
		limits.NodeLimit = 0
	}
	return limits
}

func (limits ParseWorkLimits) configured() bool {
	return limits.IterationLimit > 0 || limits.StackDepthLimit > 0 || limits.NodeLimit > 0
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

// SetGLRTrace enables verbose GLR stack tracing to stdout on the legacy parser
// (debug only).
//
// Deprecated: Use SetLogger instead. On certified grammars served by the core,
// SetGLRTrace has no effect and will be removed in v1.
func (p *Parser) SetGLRTrace(enabled bool) {
	if p == nil {
		return
	}
	p.glrTrace = enabled
}

// SetAmbiguityProfile installs an optional diagnostic ambiguity profile.
// The profile receives parser state/lookahead/action counters for GLR-heavy
// benchmark runs (fed through a read-only hook on certified grammars served by
// the core). Pass nil to disable profiling.
func (p *Parser) SetAmbiguityProfile(profile *AmbiguityProfile) {
	if p == nil {
		return
	}
	p.ambiguityProfile = profile
}

// SetCompactCertificationTelemetry records compact frontier and derivation
// peaks in ParseRuntime. Enable it only for certification runs.
func (p *Parser) SetCompactCertificationTelemetry(enabled bool) {
	if p == nil {
		return
	}
	p.compactCertificationTelemetry = enabled
}

// SetLogger installs a parser debug logger. Pass nil to disable logging.
func (p *Parser) SetLogger(logger ParserLogger) {
	if p == nil {
		return
	}
	p.logger = logger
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
	// CurrentByteOffset is the byte offset the parse has reached. On a grammar served
	// by the C-faithful core it is the position of the stack version being advanced,
	// as in C. On the present engine it is the start of the lookahead at the last check.
	CurrentByteOffset uint32
	// HasError reports that every stack version is in error (C parse_state.has_error,
	// C/parser.c:1481). The present engine always reports false.
	HasError bool
}

// SetProgressCallback sets C's progress callback (TSParseOptions.progress_callback,
// C/api.h:104). The parser calls it about once per 100 parse operations (C/parser.c:81)
// with the state of the parse. If it returns true the parse stops with
// ParseStopCancelled, as when the cancellation flag is raised; the returned tree is
// the partial tree of a cancelled parse, and a stop that fires keeps that meaning
// until v1 changes it for all stops. Pass nil to remove the callback. The callback runs on the
// parsing goroutine and must not call the parser.
func (p *Parser) SetProgressCallback(cb func(ParseState) bool) {
	if p == nil {
		return
	}
	if cb == nil {
		if p.forestDeclineMemo != nil {
			p.forestDeclineMemo.progress = nil
		}
		return
	}
	p.ensureParserColdState().progress = cb
}

// SetTimeoutMicros configures a per-parse timeout in microseconds. A value of 0
// disables timeout checks. Parse methods preserve tree-sitter's partial-tree
// behavior on timeout: they return a tree and nil error, with
// tree.ParseStopReason() == ParseStopTimeout and tree.ParseStoppedEarly() true.
// Use ParseStrict or another strict parse method to treat early stops as errors.
//
// The timeout also covers the error-recovery retry passes that follow the first
// pass. If it expires during that work, the parse returns the best tree found
// so far with the stop reason of the pass that produced it (usually
// ParseStopAccepted), and that tree can differ from the tree of a parse without
// a timeout. Check tree.RetryStopReason(): it is ParseStopTimeout when the
// timeout kept the parser from finishing its retry and fallback work.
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
// calls. The budget bounds the node arena and parser scratch memory of one
// parse.
//
// The default budget grows with the input. It is the larger of 512 MiB and
// 512 bytes for each input byte, so a valid input does not need a larger
// budget. Use this method to cap parser memory, for example in a service with
// a memory limit.
//
//   - A positive value sets a fixed budget.
//   - Zero restores the default budget.
//   - A negative value turns the per-parse budget off.
//
// The process-heap ceiling still stops a runaway parse. It is the larger of
// 2 GiB and twice the budget. GOT_PARSE_MEMORY_HARD_CEILING_MB sets a fixed
// ceiling instead.
//
// A parse stopped by the budget returns a partial tree and nil error. Its
// ParseStopReason is ParseStopMemoryBudget. Use a strict parse method to
// receive a ParseStoppedEarlyError instead.
func (p *Parser) SetMemoryBudgetBytes(bytes int64) {
	if p == nil {
		return
	}
	if bytes < 0 {
		bytes = -1
	}
	if bytes == 0 && p.forestDeclineMemo == nil {
		return
	}
	p.ensureParserColdState().memoryBudgetBytes = bytes
}

// MemoryBudgetBytes returns the value set by SetMemoryBudgetBytes. Zero means
// the default budget. A negative value means the per-parse budget is off.
func (p *Parser) MemoryBudgetBytes() int64 {
	if p == nil || p.forestDeclineMemo == nil {
		return 0
	}
	return p.forestDeclineMemo.memoryBudgetBytes
}

// SetParseWorkLimits sets deterministic limits for later parse calls. Use a
// zero-value ParseWorkLimits to restore all source-derived defaults.
//
// A parse stopped by a configured limit returns a partial tree and nil error.
// Inspect Tree.ParseStopReason, or use a strict parse method to receive a
// ParseStoppedEarlyError.
func (p *Parser) SetParseWorkLimits(limits ParseWorkLimits) {
	if p == nil {
		return
	}
	limits = normalizeParseWorkLimits(limits)
	if p.parseWorkLimits == limits {
		return
	}
	p.parseWorkLimits = limits
	// Eligibility keeps explicit-limit parses on production so no speculative
	// work precedes the configured bound.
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
		if len(p.included) == 0 && len(p.ccoreIncludedRanges()) == 0 {
			return
		}
		p.included = nil
		p.setCcoreIncludedRanges(nil)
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

// TokenSource provides tokens to the parser. This interface abstracts over
// different lexer implementations: the built-in DFA lexer (for hand-built
// grammars) or custom bridges like GoTokenSource (for real grammars where
// we can't extract the C lexer DFA).
type TokenSource interface {
	// Next returns the next token. It should skip whitespace and comments
	// as appropriate for the language. Returns a zero-Symbol token at EOF.
	Next() Token
}

// TokenSourceRebuilder is an optional extension for token sources that can
// build a fresh equivalent token source for another source buffer. Result
// normalization uses this to reparse isolated fragments with the same lexer
// backend as the original parse.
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
// skip that avoids recomputing row/column from byte offset. During incremental
// parsing the reused node already carries its endpoint, so passing it directly
// eliminates the O(n) offset-to-point scan.
type PointSkippableTokenSource interface {
	ByteSkippableTokenSource
	SkipToByteWithPoint(offset uint32, pt Point) Token
}

// tokenSourceRelexer is an internal parser-loop extension for token sources
// that can re-read a token from its original start after parser state changes.
type tokenSourceRelexer interface {
	CanRelexFromTokenStart(tok Token) bool
	RelexFromTokenStart(tok Token) (Token, bool)
}

// IncrementalReuseTokenSource is an opt-in marker for custom token sources
// that are safe for incremental subtree reuse. Implementations must provide
// stable token boundaries across edits and support deterministic SkipToByte*
// behavior so reused-tree fast-forwarding remains correct.
// General subtree reuse also needs a TokenSourceFactory or TokenSourceRebuilder
// to verify recovery against fresh parsing. Unproven edits take the fresh path
// when that verification stream is unavailable.
type IncrementalReuseTokenSource interface {
	TokenSource
	SupportsIncrementalReuse() bool
}

// errorTreeIncrementalReuseTokenSource is an additional opt-in for token
// sources that can safely reuse subtrees from a previous parse containing
// errors. Ordinary incremental-reuse support alone does not guarantee that
// parser recovery choices remain stable across edits.
type errorTreeIncrementalReuseTokenSource interface {
	SupportsIncrementalReuseFromErrorTree() bool
}

// incrementalReuseUnsupportedReasoner is an optional token-source extension
// used by wrappers to preserve the concrete reason an underlying source
// declined incremental reuse. Wrappers should delegate the reason instead of
// replacing it with a generic wrapper-level refusal.
type incrementalReuseUnsupportedReasoner interface {
	IncrementalReuseUnsupportedReason() string
}

// forestRecoveryFallbackEligible marks a token source whose clean forest
// result can replace its recovered result.
type forestRecoveryFallbackEligible interface {
	SupportsForestRecoveryFallback() bool
}

type parserStateTokenSource interface {
	SetParserState(state StateID)
	// SetGLRStates provides all active GLR stack states so the token source
	// can compute valid external symbols as the union across all stacks.
	// This is critical for grammars with external scanners and GLR conflicts.
	SetGLRStates(states []StateID)
}

// errorModeLexingTokenSource is implemented by token sources that honor
// SetParserState(0) with C-equivalent ERROR-state lexing (LexModes[0], the
// most permissive mode). The faithful C recovery port uses it to know whether
// a token lexed while every live stack was absorbing already carries the
// error-mode identity C's ts_parser__lex would produce (see
// cRecoverElectionLookaheadSymbol).
type errorModeLexingTokenSource interface {
	lexesErrorModeAtErrorState() bool
}

// stackEntry is a single parser LR-stack entry. The hot path stores real
// public tree nodes directly; compact parse modes can tag the same 16-byte slot
// as a noTreeNode, compact leaf, or pending-parent payload.
type stackEntry struct {
	node  unsafe.Pointer
	state StateID
	kind  uint32
}

// errorSymbol is the well-known symbol ID used for error nodes.
const errorSymbol = Symbol(65535)

// Every exported parse method of Parser builds one internal/sched request and
// calls sched.Parse, which runs the method's body. The methods are marked
// //go:noinline, so a caller keeps one real call into the parse body, as it
// had before the seam. When these methods inlined into their callers, the
// caller code changed and BenchmarkGoParseIncrementalSingleByteEditDFA ran
// slower. TestPublicParseMethodsCallSchedParse checks both rules.
//
// ParseIncremental and ParseIncrementalProfiled return an unchanged old tree
// before they build a request, because no engine runs on that path. Building
// the request there slowed BenchmarkGoParseIncrementalNoEditDFA.

// Parse tokenizes and parses source using the built-in DFA lexer, returning
// a syntax tree. This works for hand-built grammars that provide LexStates.
// For real grammars that need a custom lexer, use ParseWithTokenSource.
// If the input is empty, the returned tree's root depends on the grammar:
// some grammars return a nil root, others return a non-nil, zero-width root
// (for example, JSON returns a zero-width document node for empty input).
// Check Tree.RootNode() for nil before use; do not assume either shape.
//
//go:noinline
func (p *Parser) Parse(source []byte) (*Tree, error) {
	return sched.Parse(p.schedCall(0, nil), func(sched.Request) (*Tree, error) {
		return p.parse(source)
	})
}

// parse runs Parse after the engine seam.
// parse stamps the retry stop signal of the operation on its result.
func (p *Parser) parse(source []byte) (tree *Tree, err error) {
	p.retryCutBegin()
	defer func() { p.retryCutEnd(tree) }()
	return p.parseRun(source)
}

func (p *Parser) parseRun(source []byte) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if err := p.checkDFALexer(); err != nil {
		return nil, err
	}
	// Open the timeout scope before the compact attempt. The compact route and
	// the production fallback then share one deadline. The scope does not
	// start a recovery operation, so a compact-route return keeps its memo
	// accounting.
	endSharedParseBudget := p.enterParseBudget()
	defer endSharedParseBudget()
	// A request the core admits is served by the core before any shortcut of the
	// present engine (the HTTP comment run below is one) can answer it. With no
	// certificate nothing changes: ccoreFirstFresh returns at once.
	if !ccoreUnset() {
		if tree, ok := p.ccoreFirstFresh(source); ok {
			return tree, nil
		}
	}
	if tree, ok := p.parseHTTPCommentRun(source); ok {
		return tree, nil
	}
	// Phase-3 dual-route admission switch (admission_switch.go). A fresh full
	// parse on the production DFA lexer is the one shape the compact candidate
	// route can reproduce. When the switch is on and the candidate route
	// accepts this input, return its tree; otherwise fall through to production
	// (the fallback counter records the decline).
	if !p.recoveryInitialOnly {
		if tree, ok := p.attemptAdmissionCandidateFullParse(source, nil, true); ok {
			return tree, nil
		}
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	p.fullParseRetryPassesTaken = 0
	progress := newParseProgressTelemetry(p, len(source), uint32(len(source)), time.Now())
	if progress.enabled {
		progress.emit(time.Now(), "parse_entry", 0, 0, Token{}, false, nil, 0, 0, 0, true, 0, 0, "")
		defer progress.emit(time.Now(), "parse_return", 0, 0, Token{}, false, nil, 0, 0, 0, false, 0, 0, "")
	}
	// GSS-forest fast path for languages whose production GLR parse blows up on
	// deep stack-equivalence (e.g. bash). Returns nil to fall back to the
	// production parser on any failure, error, or truncation. Off unless
	// GOT_GLR_FOREST is set; see tryForestFastPath.
	if progress.enabled {
		progress.emit(time.Now(), "forest_fast_path_begin", 0, 0, Token{}, false, nil, 0, 0, 0, true, 0, 0, "")
	}
	if !p.recoveryInitialOnly {
		if tree := p.tryForestFastPath(source); tree != nil {
			if progress.enabled {
				progress.emit(time.Now(), "forest_fast_path_end", 0, 0, Token{}, false, nil, 0, 0, 0, false, 0, 0, "used=true")
			}
			return tree, nil
		}
	}
	if progress.enabled {
		progress.emit(time.Now(), "forest_fast_path_end", 0, 0, Token{}, false, nil, 0, 0, 0, true, 0, 0, "used=false")
	}
	endParseBudget := p.enterParseBudget()
	defer endParseBudget()
	p.releaseCompatibilityBorrowedArenas()
	p.clearRecoveryParser()
	defer p.clearRecoveryParser()
	prevFactory := p.reparseFactory
	if p.noResultCompatibilityBenchmarkOnly {
		p.reparseFactory = nil
	} else {
		p.reparseFactory = p.dfaReparseFactory()
	}
	defer func() {
		p.reparseFactory = prevFactory
	}()
	if progress.enabled {
		progress.emit(time.Now(), "token_source_setup_begin", 0, 0, Token{}, false, nil, 0, 0, 0, true, 0, 0, "")
	}
	ts := p.acquireParserDFATokenSource(source)
	if progress.enabled {
		progress.emit(time.Now(), "token_source_setup_end", 0, 0, Token{}, false, nil, 0, 0, 0, true, 0, 0, "")
	}
	if p.noTreeBenchmarkOnly && !p.noTreeCheckpointBenchmarkOnly {
		ts.usesExternalCheckpoints = false
	}
	defer ts.Close()
	deterministicExternalConflicts := fullParseUsesDeterministicExternalConflicts(p.language)
	initialMaxStacks := fullParseInitialMaxStacks(p.language, p.maxConflictWidth, source)
	if progress.enabled {
		progress.emit(time.Now(), "parse_internal_begin", 0, 0, Token{}, false, nil, 0, 0, 0, true, 0, 0, fmt.Sprintf("initial_max_stacks=%d deterministic_external_conflicts=%t", initialMaxStacks, deterministicExternalConflicts))
	}
	workCountSetNextParseAttempt("initial_full", "fresh_dfa_full_parse")
	tree := p.parseInternal(source, p.wrapIncludedRanges(ts), nil, nil, arenaClassFull, nil, initialMaxStacks, 0, 0, deterministicExternalConflicts)
	if observe := p.retryPassObserverFunc(); observe != nil {
		observe(p, "first_pass")
	}
	if progress.enabled {
		progress.emit(time.Now(), "parse_internal_end", 0, 0, Token{}, false, nil, 0, 0, 0, false, 0, 0, "")
	}
	if !p.noTreeBenchmarkOnly {
		if progress.enabled {
			progress.emit(time.Now(), "retry_begin", 0, 0, Token{}, false, nil, 0, 0, 0, false, 0, 0, "")
		}
		if !p.recoveryInitialOnly && tree != nil && tree.rawParseEligibleForFreshRetryLadder() {
			tree = p.freshRetryLadderStep(source, nil, initialMaxStacks, deterministicExternalConflicts, tree)
			if tree != nil && !tree.rawParseStoppedEarly() && shouldRepeatExternalScannerFullParse(p.language, tree) {
				tree = p.freshRetryLadderStep(source, nil, initialMaxStacks, deterministicExternalConflicts, tree)
			}
		}
		if progress.enabled {
			progress.emit(time.Now(), "retry_end", 0, 0, Token{}, false, nil, 0, 0, 0, false, 0, 0, "")
		}
		p.normalizeReturnedTreeForParse(tree, source)
		if !p.recoveryInitialOnly {
			tree = p.resolveCRecoverySwallowedError(source, tree)
			tree, _ = p.maybeReplaceRecoveredTreeWithForest(source, tree)
		}
		tree = p.maybeCompactReturnedFullTree(tree, source)
	}
	return tree, nil
}

// resolveCRecoverySwallowedError is a language-agnostic safety net for a
// defect class in the faithful C error-recovery port (parser_recover_c.go):
// for a confirmed set of inputs (java/php/gomod malformed-input regressions;
// see parser_resync_recovery_test.go and
// grammars/php_parse_regression_test.go,
// grammars/gomod_parse_regression_test.go) the GLR engine's condense-step
// cost competition (ts_parser__compare_versions) can select a final result
// whose lineage discarded C-recovery-owned content in favor of a marker-free
// sibling, or that itself created a real ERROR node and was never
// re-validated by another cost competition — see cRecoveryDroppedErrorForClean
// and cRecoveryUnvalidatedMarker. The real tree-sitter C oracle (verified
// against the exact pinned grammar commits in grammars/languages.lock) never
// produces such a marker-free result from a version that needed recovery:
// every path out of ts_parser__handle_error/ts_parser__recover
// (recover_to_state, skip_token, recover_eof, missing-token insertion) wraps
// something in ERROR or MISSING. When that happens and it is the last thing
// standing between the parse and a clean result, HasError() silently goes
// false for genuinely malformed input.
//
// The check is deliberately narrow and cannot invent new errors or regress
// existing passing results:
//   - It fires only when the SELECTED result's own lineage carries the
//     signal (CRecoveryDroppedErrorForClean, set exclusively in
//     buildResultFromGLR for the stack that is actually returned — never for
//     a drop or fork that happened on some other, discarded lineage
//     elsewhere in the parse) AND the resulting tree is nonetheless
//     completely clean. Ordinary "recovered cleanly, nothing left over"
//     results (eds, ledger, authzed, dart, ...) never carry the signal.
//   - Even then, it only adopts the resync-based fallback's verdict if the
//     fallback itself completed normally (no timeout/cancellation/truncation)
//     and its own disagreement stays small in absolute byte size — see
//     crecoverySwallowedErrorMaxFallbackErrorBytes.
//
// In that specific combination this re-parses with the C-recovery gate
// disabled for this Parser instance (matching GOT_C_RECOVERY=0, i.e. the
// resync-based engine path that predates the C-recovery default-enablement)
// and adopts that result only if it actually reports an error; otherwise the
// original, C-recovery-produced tree is kept unchanged.
//
// Scope note: this guarantees HasError() correctness only, not tree shape.
// The adopted resync fallback can be structurally coarser than what a true,
// local C-recovery fix would have produced (e.g. the java fixture's adopted
// tree unwinds much of the method body into top-level ERROR nodes, where the
// real tree-sitter C oracle produces a narrow (ERROR (type_identifier))) —
// resync's whole-span ERROR-wrap heuristic (tryOpportunisticTopLevelResyncRecovery)
// is coarser than C-recovery's local cost competition by design. Fixing that
// shape gap would require a true local fix inside the C-recovery port itself,
// which this safety net does not attempt.
func (p *Parser) resolveCRecoverySwallowedError(source []byte, tree *Tree) *Tree {
	if p == nil || tree == nil {
		return tree
	}
	if !p.errorCostCompetitionEnabled() {
		return tree
	}
	if p.crecoverySwallowedErrorCheckActive {
		return tree
	}
	if tree.rawParseStoppedEarly() {
		return tree
	}
	// Read the signal from the tree's OWN captured ParseRuntime, not the live
	// p.crecoveryEnteredErrorState/p.crecoveryDroppedErrorForClean parser
	// fields: parseInternal can run more than once per Parse() call (DFA
	// retries — see retryFullParseWithDFA), and a discarded retry attempt
	// would otherwise leak its recovery history into this check even though
	// it has nothing to do with the tree actually being returned.
	rt := *tree.rawParseRuntime()
	if !rt.CRecoveryEnteredErrorState || !rt.CRecoveryDroppedErrorForClean {
		// Either this tree never itself hit ts_parser__handle_error, or
		// recovery resolved cleanly without the selected lineage ever
		// discarding recovery-owned content for a marker-free sibling.
		// Nothing to double-check.
		return tree
	}
	root := rawRootOrNil(tree)
	if root == nil || root.HasError() {
		return tree
	}

	// defer (not a plain post-call restore) so a panic inside the fallback
	// Parse call can never leave this Parser instance permanently stuck with
	// C-recovery disabled.
	prevGate := p.errorCostCompetition
	prevCheckActive := p.crecoverySwallowedErrorCheckActive
	defer func() {
		p.errorCostCompetition = prevGate
		p.crecoverySwallowedErrorCheckActive = prevCheckActive
	}()
	p.errorCostCompetition = false
	p.crecoverySwallowedErrorCheckActive = true
	// This reparse is a production-only correctness oracle (the resync engine
	// with C-recovery disabled): keep it off the compact candidate route.
	defer p.suppressAdmissionCandidateRoute()()
	// The fallback is a nested parse of the same operation: it does not reset
	// the signal, and its retry passes add to it.
	fallback, err := p.parse(source)
	if err != nil || fallback == nil {
		return tree
	}
	markCRecoverySwallowedErrorFallbackAttempted(tree)
	// A caller-shared timeout/cancellation can trip while the (slower)
	// resync fallback is running. Adopting a truncated fallback tree with
	// err == nil would be worse than the swallowed-error bug this safety net
	// exists to fix, so reject it outright and keep the original result.
	if reason := p.activeParseStopReason(); fallback.rawParseStoppedEarly() || parseStopReasonIsActive(reason) {
		// Record the fallback's own timeout or cancellation when it has one.
		// Otherwise record the shared stop only when the fallback was not
		// already rejected for an independent reason (for example a node limit).
		if own := fallback.rawParseStopReason(); parseStopReasonIsActive(own) {
			p.noteRetryCut(own)
		} else if !fallback.rawParseStoppedEarly() {
			p.noteRetryCut(reason)
		}
		fallback.Release()
		return tree
	}
	fallbackRoot := rawRootOrNil(fallback)
	if fallbackRoot == nil || !fallbackRoot.HasError() {
		// The resync-based path agrees the input is clean (or itself
		// couldn't build a root); keep the original C-recovery result.
		fallback.Release()
		return tree
	}
	// The resync-based path disagrees, but resync is a coarser, whole-span
	// ERROR-wrap heuristic (see tryOpportunisticTopLevelResyncRecovery) that
	// is known to sometimes unwind a large, otherwise-locally-recoverable
	// span into one ERROR instead of the narrow local recovery C-recovery's
	// cost competition would have produced — exactly why C-recovery owns
	// these dead ends by default for highly ambiguous grammars (kotlin's
	// generic-vs-comparison forks are the confirmed example: resync there
	// also disagrees, but by unwinding hundreds of bytes of a legitimately
	// valid, deeply nested lambda expression). Only trust resync's verdict
	// when its own ERROR/MISSING content stays small in absolute size: the
	// confirmed defect-class fixtures (java/php/gomod) all fit within a few
	// dozen bytes — a single malformed token or directive — while resync's
	// destructive whole-span unwinds run into the hundreds of bytes. A
	// fraction-of-source threshold does not separate these (java's own
	// malformed method body is itself a large fraction of its short test
	// source), so this is deliberately an absolute bound.
	if errorByteCoverage(fallbackRoot) > crecoverySwallowedErrorMaxFallbackErrorBytes {
		fallback.Release()
		return tree
	}
	markCRecoverySwallowedErrorFallbackAttempted(fallback)
	tree.Release()
	return fallback
}

// markCRecoverySwallowedErrorFallbackAttempted stamps t's ParseRuntime with
// CRecoverySwallowedErrorFallbackAttempted=true. Diagnostic bookkeeping only;
// see the field doc comment in tree.go.
func markCRecoverySwallowedErrorFallbackAttempted(t *Tree) {
	if t == nil {
		return
	}
	rt := *t.rawParseRuntime()
	rt.CRecoverySwallowedErrorFallbackAttempted = true
	t.setParseRuntime(rt)
}

// crecoverySwallowedErrorMaxFallbackErrorBytes bounds how many source bytes
// the resync fallback's own ERROR/MISSING content may cover before
// resolveCRecoverySwallowedError distrusts it as too coarse to adopt. Tuned
// against the confirmed defect-class fixtures — java 44 bytes, gomod 5 bytes,
// php 1 byte (a zero-width MISSING plus its immediate span) — versus the
// confirmed destructive resync unwind on ambiguous kotlin input (285 bytes on
// a 371-byte source). Kept well below that gap.
const crecoverySwallowedErrorMaxFallbackErrorBytes = 128

// errorByteCoverage returns the number of source bytes covered by the
// outermost ERROR/MISSING nodes under root (children of an ERROR/MISSING
// node are not double-counted; their span is already included).
func errorByteCoverage(root *Node) uint32 {
	if root == nil {
		return 0
	}
	var covered uint32
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil {
			return
		}
		if n.IsError() || n.IsMissing() {
			span := n.EndByte() - n.StartByte()
			covered += span
			return
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
	return covered
}

// ParseStrict is like Parse, but returns ErrParseStoppedEarly when parsing
// returns a partial tree due to timeout, cancellation, token-source EOF, or a
// parser safety limit. The partial tree is returned alongside the error.
//
//go:noinline
func (p *Parser) ParseStrict(source []byte) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Strict, nil), func(sched.Request) (*Tree, error) {
		return strictParseResult(p.parse(source))
	})
}

// ParseNoTreeBenchmarkOnly parses source while suppressing parent/child tree
// materialization in reduce actions. It is intended only for parser-loop
// performance experiments; the returned tree is not API-compatible.
//
//go:noinline
func (p *Parser) ParseNoTreeBenchmarkOnly(source []byte) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Measurement, nil), func(sched.Request) (*Tree, error) {
		return p.parseNoTreeBenchmarkOnly(source)
	})
}

func (p *Parser) parseNoTreeBenchmarkOnly(source []byte) (*Tree, error) {
	if p == nil {
		return nil, ErrNoLanguage
	}
	prev := p.noTreeBenchmarkOnly
	prevCheckpoints := p.noTreeCheckpointBenchmarkOnly
	p.noTreeBenchmarkOnly = true
	p.noTreeCheckpointBenchmarkOnly = false
	defer func() {
		p.noTreeBenchmarkOnly = prev
		p.noTreeCheckpointBenchmarkOnly = prevCheckpoints
	}()
	// These are production-loop measurement modes: keep them off the compact
	// candidate route so a switched-on default cannot skew the attribution.
	defer p.suppressAdmissionCandidateRoute()()
	return p.parse(source)
}

// ParseNoTreeWithExternalCheckpointsBenchmarkOnly parses source while
// suppressing parent/child tree materialization in reduce actions but keeping
// external-scanner checkpoint capture enabled. It is intended only for parser
// performance attribution; the returned tree is not API-compatible.
//
//go:noinline
func (p *Parser) ParseNoTreeWithExternalCheckpointsBenchmarkOnly(source []byte) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Measurement, nil), func(sched.Request) (*Tree, error) {
		return p.parseNoTreeWithExternalCheckpointsBenchmarkOnly(source)
	})
}

func (p *Parser) parseNoTreeWithExternalCheckpointsBenchmarkOnly(source []byte) (*Tree, error) {
	if p == nil {
		return nil, ErrNoLanguage
	}
	prevNoTree := p.noTreeBenchmarkOnly
	prevCheckpoints := p.noTreeCheckpointBenchmarkOnly
	p.noTreeBenchmarkOnly = true
	p.noTreeCheckpointBenchmarkOnly = true
	defer func() {
		p.noTreeBenchmarkOnly = prevNoTree
		p.noTreeCheckpointBenchmarkOnly = prevCheckpoints
	}()
	// Production-loop measurement mode: keep it off the compact candidate route.
	defer p.suppressAdmissionCandidateRoute()()
	return p.parse(source)
}

// ParseNoResultCompatibilityBenchmarkOnly parses source while suppressing
// language-specific result compatibility rewrites while preserving result-tree
// materialization. Other diagnostic materialization strategies may still key
// off this mode, so it is not a pure compatibility-only A/B. It is intended
// only for performance attribution; the returned tree is not API-compatible.
//
//go:noinline
func (p *Parser) ParseNoResultCompatibilityBenchmarkOnly(source []byte) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Measurement, nil), func(sched.Request) (*Tree, error) {
		return p.parseNoResultCompatibilityBenchmarkOnly(source)
	})
}

func (p *Parser) parseNoResultCompatibilityBenchmarkOnly(source []byte) (*Tree, error) {
	if p == nil {
		return nil, ErrNoLanguage
	}
	prevNoResult := p.noResultCompatibilityBenchmarkOnly
	p.noResultCompatibilityBenchmarkOnly = true
	defer func() {
		p.noResultCompatibilityBenchmarkOnly = prevNoResult
	}()
	// Production-loop measurement mode: keep it off the compact candidate route.
	defer p.suppressAdmissionCandidateRoute()()
	return p.parse(source)
}

// ParseUTF16 parses UTF-16 source represented as Go UTF-16 code units.
//
// The parser core uses a canonical UTF-8 view internally so existing byte-based
// APIs remain unchanged. The returned tree retains the original UTF-16 source
// and can convert node ranges back to UTF-16 code-unit coordinates.
//
//go:noinline
func (p *Parser) ParseUTF16(source []uint16) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.UTF16, nil), func(sched.Request) (*Tree, error) {
		return p.parseUTF16(source)
	})
}

func (p *Parser) parseUTF16(source []uint16) (*Tree, error) {
	utf8Source, sourceMap := encodeUTF16ToUTF8WithMap(source)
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
	return sched.Parse(p.schedCall(sched.UTF16, nil), func(sched.Request) (*Tree, error) {
		return p.parseUTF16Bytes(source, order)
	})
}

func (p *Parser) parseUTF16Bytes(source []byte, order UTF16ByteOrder) (*Tree, error) {
	p.resetRecoveryRuntimeTelemetryDetailed()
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
	return sched.Parse(p.schedCall(sched.UTF16|sched.TokenSource, nil), func(sched.Request) (*Tree, error) {
		return p.parseUTF16WithTokenSourceFactory(source, factory)
	})
}

func (p *Parser) parseUTF16WithTokenSourceFactory(source []uint16, factory TokenSourceFactory) (*Tree, error) {
	utf8Source, sourceMap := encodeUTF16ToUTF8WithMap(source)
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
	return sched.Parse(p.schedCall(sched.UTF16|sched.TokenSource, nil), func(sched.Request) (*Tree, error) {
		return p.parseUTF16BytesWithTokenSourceFactory(source, order, factory)
	})
}

func (p *Parser) parseUTF16BytesWithTokenSourceFactory(source []byte, order UTF16ByteOrder, factory TokenSourceFactory) (*Tree, error) {
	p.resetRecoveryRuntimeTelemetryDetailed()
	units, err := DecodeUTF16Bytes(source, order)
	if err != nil {
		return nil, err
	}
	return p.parseUTF16WithTokenSourceFactory(units, factory)
}

// ParseWithTokenSource parses source using a custom token source.
// This is used for real grammars where the lexer DFA isn't available
// as data tables (e.g., Go grammar using go/scanner as a bridge).
//
//go:noinline
func (p *Parser) ParseWithTokenSource(source []byte, ts TokenSource) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.TokenSource, nil), func(sched.Request) (*Tree, error) {
		return p.parseWithTokenSource(source, ts, p.tokenSourceReparseFactory(ts))
	})
}

// ParseWithTokenSourceStrict is like ParseWithTokenSource, but returns
// ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseWithTokenSourceStrict(source []byte, ts TokenSource) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.TokenSource|sched.Strict, nil), func(sched.Request) (*Tree, error) {
		return strictParseResult(p.parseWithTokenSource(source, ts, p.tokenSourceReparseFactory(ts)))
	})
}

// ParseWithTokenSourceFactory parses source using a freshly built custom token
// source. The factory is also retained for recovery reparses.
//
//go:noinline
func (p *Parser) ParseWithTokenSourceFactory(source []byte, factory TokenSourceFactory) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.TokenSource, nil), func(sched.Request) (*Tree, error) {
		return p.parseWithTokenSourceFactory(source, factory)
	})
}

func (p *Parser) parseWithTokenSourceFactory(source []byte, factory TokenSourceFactory) (*Tree, error) {
	p.resetRecoveryRuntimeTelemetryDetailed()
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
	return p.parseWithTokenSource(source, ts, factory)
}

// ParseWithTokenSourceFactoryStrict is like ParseWithTokenSourceFactory, but
// returns ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseWithTokenSourceFactoryStrict(source []byte, factory TokenSourceFactory) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.TokenSource|sched.Strict, nil), func(sched.Request) (*Tree, error) {
		return strictParseResult(p.parseWithTokenSourceFactory(source, factory))
	})
}

// ParseIncremental re-parses source after edits were applied to oldTree.
// It reuses unchanged subtrees from the old tree for better performance.
// Call oldTree.Edit() for each edit before calling this method.
//
// A caller that skips Tree.Edit is only safe when source is unchanged or
// stays the same length as oldTree's own source. Passing a different-length
// source with no recorded edit falls back to an ordinary fresh parse instead
// of an error, matching every other case where this method decides oldTree
// cannot be trusted for reuse (a language or included-ranges mismatch, for
// example); it does not attempt to guess which edit was skipped.
//
// Release the returned tree and oldTree once each. When source and oldTree
// are unchanged, the method returns oldTree itself and adds a handle to it,
// so releasing oldTree does not invalidate the result.
//
// The new tree can share nodes with oldTree. The call updates the parent
// links of shared nodes, so do not read oldTree from another goroutine during
// the call. After the call, read the returned tree instead of oldTree.
//
// Whether nodes are shared depends on the engine, so do not use pointer
// equality of *Node values between the two trees to find unchanged subtrees.
// A tree built by the certified core shares none: every node of the new tree
// is a new value, as in the C runtime's node API. To find what stayed the
// same, compare symbol, byte range and child count at the same position, or
// use DiffChangedRanges.
//
//go:noinline
func (p *Parser) ParseIncremental(source []byte, oldTree *Tree) (*Tree, error) {
	// A reparse of unchanged source returns oldTree before any engine runs,
	// so it builds no request. See the comment above Parse.
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) && (p.ccoreNeverServes() || !certified.EverActive() || p.ccoreUnchangedTreeAllowed(oldTree, true)) {
		return oldTree.retainUnchangedIncrementalResult(), nil
	}
	return sched.Parse(p.schedCall(sched.Incremental, oldTree), func(sched.Request) (*Tree, error) {
		return p.parseIncrementalChangedSource(source, oldTree)
	})
}

// parseIncremental runs ParseIncremental for callers inside this package.
func (p *Parser) parseIncremental(source []byte, oldTree *Tree) (*Tree, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, err
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) && (p.ccoreNeverServes() || !certified.EverActive() || p.ccoreUnchangedTreeAllowed(oldTree, true)) {
		return oldTree.retainUnchangedIncrementalResult(), nil
	}
	return p.parseIncrementalChangedSource(source, oldTree)
}

// Appending replaces the EOF lookahead that justified the old reductions.
// Legacy reuse of that boundary is not proven equivalent to the fresh compact
// route, including when earlier session steps returned a legacy tree.
func (p *Parser) incrementalAppendRequiresFreshParse(oldTree *Tree) bool {
	if oldTree == nil || oldTree.language != p.language || len(oldTree.edits) != 1 {
		return false
	}
	edit := oldTree.edits[0]
	return edit.StartByte == uint32(len(oldTree.source)) &&
		edit.OldEndByte == edit.StartByte && edit.NewEndByte > edit.OldEndByte &&
		p.admissionCandidateFullParseEligible(nil, true)
}

// parseIncrementalChangedSource runs the part of ParseIncremental that
// parses: the source differs from oldTree's source.
// parseIncrementalChangedSource stamps the retry stop signal of the operation on its result.
func (p *Parser) parseIncrementalChangedSource(source []byte, oldTree *Tree) (tree *Tree, err error) {
	p.retryCutBegin()
	defer func() { p.retryCutEnd(tree) }()
	return p.parseIncrementalChangedSourceRun(source, oldTree)
}

func (p *Parser) parseIncrementalChangedSourceRun(source []byte, oldTree *Tree) (*Tree, error) {
	if !ccoreUnset() && p.ccoreEligibleForReparse(ccoreSourceDFA, oldTree) { // Eligible reparses use the core when admitted.
		if oldTree == nil {
			return p.parse(source)
		}
		endBudget := p.enterParseBudget() // one budget scope for the attempt and the fallback
		defer endBudget()
		if tree, ok := p.ccoreReparse(source, oldTree); ok {
			return tree, nil
		}
		cold := p.ensureParserColdState()
		cold.ccoreRouteSuppressed++
		defer func() { cold.ccoreRouteSuppressed-- }()
	}
	if oldTree != nil && len(oldTree.edits) == 1 &&
		oldTree.edits[0].StartByte == uint32(len(oldTree.source)) &&
		p.incrementalAppendRequiresFreshParse(oldTree) {
		return p.parse(source)
	}
	if p.admissionCandidateFullParseEligible(nil, true) {
		defer p.suppressAdmissionCandidateCounters()()
	}
	// A scanner that cannot reuse old syntax needs the caller's fresh route.
	// The legacy fallback below suppresses candidate admission, which can
	// otherwise select a different recovery tree from Parse (D8).
	if oldTree != nil && oldTree.language == p.language &&
		!languageSupportsIncrementalReuse(p.language) && p.admissionCandidateFullParseEligible(nil, true) {
		return p.parse(source)
	}
	// An error-bearing old tree cannot be reused when its external scanner
	// declines recovery state. The incremental fallback suppresses the candidate
	// route and can then recover differently from a fresh parse of these bytes.
	// Use the fresh route here so both parse entry points choose the same tree.
	if oldTree != nil && oldTree.language == p.language &&
		!languageSupportsIncrementalReuseFromErrorTree(p.language) &&
		oldTree.RootNode() != nil && oldTree.RootNode().HasError() {
		return p.parse(source)
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	tree, reason, recoveryDeclined := p.attemptCompactIncrementalParse(source, oldTree, nil)
	if tree != nil {
		return tree, nil
	}
	if tree = p.attemptCompactIncrementalRecoveryFullParse(source, oldTree, reason, recoveryDeclined, nil); tree != nil {
		return tree, nil
	}
	tree, err := p.parseIncrementalChanged(source, oldTree)
	// Scanner checkpoints prove token state, not recovery ownership. When the
	// scanner has not certified error-tree reuse, a newly recovered result must
	// use the same fresh route as Parse, even when the old tree was clean.
	if err == nil && tree != nil && tree != oldTree &&
		!languageSupportsIncrementalReuseFromErrorTree(p.language) &&
		p.admissionCandidateFullParseEligible(nil, true) && tree.RootNode().HasError() {
		tree.Release()
		tree, err = p.parse(source)
	}
	if tree != nil && tree != oldTree {
		tree.ensureParseRuntime().CompactIncrementalFallbackReason = reason
	}
	return tree, err
}

func (p *Parser) parseIncrementalChanged(source []byte, oldTree *Tree) (*Tree, error) {
	endParseBudget := p.enterParseBudget()
	defer endParseBudget()
	// The compact attempt has declined. Keep this fallback on the legacy engine.
	defer p.suppressAdmissionCandidateRoute()()
	p.fullParseRetryPassesTaken = 0
	if oldTree != nil && oldTree.language != p.language {
		return p.parse(source)
	}
	if oldTree != nil && !includedRangesMatchTree(oldTree, p.included) {
		return p.parse(source)
	}
	if oldTreeDisablesIncrementalReuse(oldTree) {
		if tree, ok := p.tryTokenInvariantReuseForDisabledOldTree(source, oldTree, nil); ok {
			return tree, nil
		}
		if oldTree == nil || !oldTree.compactMaterialized {
			return p.parse(source)
		}
		// A compact tree needs the incremental token-source fallback below so
		// scanner refusal and full-reparse work retain normal attribution.
	}
	if checkpointedScannerPrefixFrontierUnproven(source, oldTree) {
		if tree, ok := p.tryTokenInvariantReuseWithDFA(source, oldTree, nil); ok {
			return tree, nil
		}
		return p.parse(source)
	}
	if err := p.checkDFALexer(); err != nil {
		return nil, err
	}
	prevFactory := p.reparseFactory
	p.reparseFactory = nil
	defer func() {
		p.reparseFactory = prevFactory
	}()
	ts := p.acquireParserDFATokenSource(source)
	defer ts.Close()
	tree, err := p.parseIncrementalInternalWithMergePerKeyOverride(source, oldTree, p.wrapIncludedRanges(ts), nil, 0, true)
	if err != nil {
		return nil, err
	}
	tree, err = p.retryIncrementalAcceptedErrorWithDFA(source, oldTree, tree, nil)
	if err != nil {
		return nil, err
	}
	if tree != nil && tree != oldTree && tree.RootNode() != nil && tree.RootNode().HasError() {
		runtime := tree.ParseRuntime()
		if runtime.IncrementalAcceptedErrorRetryAttempts != 0 && !runtime.IncrementalAcceptedErrorRetryAdopted && runtime.PeakStackDepth >= 1<<12 {
			// An incremental parse whose stack reached the 4,096-entry fork-depth
			// boundary can return an accepted-error tree after a rejected retry,
			// while a fresh parse of the same bytes returns a clean tree (issue
			// #454, make files with about 4,096 rules or more typed at the end).
			// That result has no proof of parity with a fresh parse, so rebuild it
			// with a full parse before publishing (D8: incremental equals fresh).
			full, fullErr := p.parse(source)
			if fullErr != nil {
				tree.Release()
				return nil, fullErr
			}
			if full != nil {
				tree.Release()
				tree = full
			}
		}
	}
	// Never hand oldTree to the retry helper: it releases the losing tree, and
	// oldTree is owned by the caller. Fail-closed floor (issue #454): an
	// incremental attempt that tripped an abnormal stop (no-stacks-alive,
	// node-limit, or a wide-stack accepted error) has not produced a
	// validated parse of the edited text and must not be published as-is --
	// see shouldRetryIncrementalParseAsFull.
	if initialMaxStacks := fullParseInitialMaxStacks(p.language, p.maxConflictWidth, source); tree != oldTree && shouldRetryIncrementalParseAsFull(tree, len(source), initialMaxStacks) {
		tree = p.retryIncrementalParseAsFullWithDFA(source, initialMaxStacks, tree, nil)
	}
	// A separate, narrower fail-closed floor for ParseStopMemoryBudget: see
	// shouldRetryIncrementalMemoryBudgetAsPlainFull for why this cannot share
	// the ladder above.
	if tree != oldTree && shouldRetryIncrementalMemoryBudgetAsPlainFull(tree, len(source)) {
		tree = p.retryIncrementalMemoryBudgetAsPlainFullWithDFA(source, tree, nil)
	}
	p.normalizeReturnedIncrementalTree(tree, oldTree, source)
	tree, _ = p.maybeReplaceRecoveredTreeWithForest(source, tree)
	return tree, nil
}

func (p *Parser) retryIncrementalAcceptedErrorWithDFA(source []byte, oldTree, tree *Tree, timing *incrementalParseTiming) (*Tree, error) {
	if oldTree == nil || tree == nil || tree == oldTree {
		return tree, nil
	}
	var verifyErr error
	pendingRetry := incrementalAcceptedErrorBaseMergeCap(p, tree, source) != 0
	tree = p.retryIncrementalAcceptedErrorWithBaseMergeCap(source, tree, timing, func(maxMergePerKeyOverride int, retryTiming *incrementalParseTiming) *Tree {
		retryTS := p.acquireParserDFATokenSource(source)
		defer retryTS.Close()
		result, err := p.parseIncrementalInternalWithMergePerKeyOverride(
			source,
			oldTree,
			p.wrapIncludedRanges(retryTS),
			retryTiming,
			maxMergePerKeyOverride,
			true,
		)
		verifyErr = err
		return result
	})
	if verifyErr != nil {
		tree.Release()
		return nil, verifyErr
	}
	if pendingRetry && tree != nil && !tree.hasCertifiedIncrementalReuse() && tree.RootNode() != nil && tree.RootNode().HasError() {
		// A rejected retry can leave the first, unverified error tree selected.
		// Authenticate that selected result after the retry has settled.
		verifyTS := p.acquireParserDFATokenSource(source)
		defer verifyTS.Close()
		return p.verifyIncrementalFreshResult(source, oldTree, p.wrapIncludedRanges(verifyTS), tree, timing)
	}
	return tree, nil
}

// ParseIncrementalStrict is like ParseIncremental, but returns
// ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseIncrementalStrict(source []byte, oldTree *Tree) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Incremental|sched.Strict, oldTree), func(sched.Request) (*Tree, error) {
		return strictParseResult(p.parseIncremental(source, oldTree))
	})
}

// ParseIncrementalUTF16 re-parses UTF-16 source after edits were applied to
// oldTree. oldTree should have been produced by ParseUTF16, and UTF-16 edits
// can be recorded with Tree.EditUTF16.
//
//go:noinline
func (p *Parser) ParseIncrementalUTF16(source []uint16, oldTree *Tree) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Incremental|sched.UTF16, oldTree), func(sched.Request) (*Tree, error) {
		return p.parseIncrementalUTF16(source, oldTree)
	})
}

func (p *Parser) parseIncrementalUTF16(source []uint16, oldTree *Tree) (*Tree, error) {
	utf8Source, sourceMap := encodeUTF16ToUTF8WithMap(source)
	tree, err := p.parseIncremental(utf8Source, oldTree)
	if err != nil {
		return nil, err
	}
	attachUTF16Source(tree, source, sourceMap)
	return tree, nil
}

// ParseIncrementalUTF16Bytes re-parses UTF-16 bytes after edits were applied
// to oldTree.
//
//go:noinline
func (p *Parser) ParseIncrementalUTF16Bytes(source []byte, oldTree *Tree, order UTF16ByteOrder) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Incremental|sched.UTF16, oldTree), func(sched.Request) (*Tree, error) {
		return p.parseIncrementalUTF16Bytes(source, oldTree, order)
	})
}

func (p *Parser) parseIncrementalUTF16Bytes(source []byte, oldTree *Tree, order UTF16ByteOrder) (*Tree, error) {
	p.resetRecoveryRuntimeTelemetryDetailed()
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
	return sched.Parse(p.schedCall(sched.Incremental|sched.UTF16|sched.TokenSource, oldTree), func(sched.Request) (*Tree, error) {
		return p.parseIncrementalUTF16WithTokenSourceFactory(source, oldTree, factory)
	})
}

func (p *Parser) parseIncrementalUTF16WithTokenSourceFactory(source []uint16, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	utf8Source, sourceMap := encodeUTF16ToUTF8WithMap(source)
	tree, err := p.parseIncrementalWithTokenSourceFactory(utf8Source, oldTree, factory)
	if err != nil {
		return nil, err
	}
	attachUTF16Source(tree, source, sourceMap)
	return tree, nil
}

// ParseIncrementalUTF16BytesWithTokenSourceFactory re-parses UTF-16 bytes using
// a token source built from the parser's canonical UTF-8 source view.
//
//go:noinline
func (p *Parser) ParseIncrementalUTF16BytesWithTokenSourceFactory(source []byte, oldTree *Tree, order UTF16ByteOrder, factory TokenSourceFactory) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Incremental|sched.UTF16|sched.TokenSource, oldTree), func(sched.Request) (*Tree, error) {
		return p.parseIncrementalUTF16BytesWithTokenSourceFactory(source, oldTree, order, factory)
	})
}

func (p *Parser) parseIncrementalUTF16BytesWithTokenSourceFactory(source []byte, oldTree *Tree, order UTF16ByteOrder, factory TokenSourceFactory) (*Tree, error) {
	p.resetRecoveryRuntimeTelemetryDetailed()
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
	return sched.Parse(p.schedCall(sched.Incremental|sched.TokenSource, oldTree), func(sched.Request) (*Tree, error) {
		return p.parseIncrementalWithTokenSource(source, oldTree, ts, nil)
	})
}

// ParseIncrementalWithTokenSourceStrict is like ParseIncrementalWithTokenSource,
// but returns ErrParseStoppedEarly when parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceStrict(source []byte, oldTree *Tree, ts TokenSource) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Incremental|sched.TokenSource|sched.Strict, oldTree), func(sched.Request) (*Tree, error) {
		return strictParseResult(p.parseIncrementalWithTokenSource(source, oldTree, ts, nil))
	})
}

// ParseIncrementalWithTokenSourceFactory is like ParseWithTokenSourceFactory
// for an edited old tree.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceFactory(source []byte, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Incremental|sched.TokenSource, oldTree), func(sched.Request) (*Tree, error) {
		return p.parseIncrementalWithTokenSourceFactory(source, oldTree, factory)
	})
}

func (p *Parser) parseIncrementalWithTokenSourceFactory(source []byte, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	p.resetRecoveryRuntimeTelemetryDetailed()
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
	return p.parseIncrementalWithTokenSource(source, oldTree, ts, factory)
}

// ParseIncrementalWithTokenSourceFactoryStrict is like
// ParseIncrementalWithTokenSourceFactory, but returns ErrParseStoppedEarly when
// parsing returns a partial tree.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceFactoryStrict(source []byte, oldTree *Tree, factory TokenSourceFactory) (*Tree, error) {
	return sched.Parse(p.schedCall(sched.Incremental|sched.TokenSource|sched.Strict, oldTree), func(sched.Request) (*Tree, error) {
		return strictParseResult(p.parseIncrementalWithTokenSourceFactory(source, oldTree, factory))
	})
}

func attachUTF16Source(tree *Tree, source []uint16, sourceMap *utf16SourceMap) {
	if tree == nil {
		return
	}
	tree.sourceEncoding = InputEncodingUTF16
	tree.sourceUTF16 = source
	tree.utf16Map = sourceMap
}

// ParseIncrementalProfiled is like ParseIncremental and also returns runtime
// attribution for incremental reuse work vs parse/rebuild work.
//
//go:noinline
func (p *Parser) ParseIncrementalProfiled(source []byte, oldTree *Tree) (*Tree, IncrementalParseProfile, error) {
	// A reparse of unchanged source returns oldTree before any engine runs,
	// so it builds no request. See the comment above Parse.
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) && (p.ccoreNeverServes() || !certified.EverActive() || p.ccoreUnchangedTreeAllowed(oldTree, true)) {
		return oldTree.retainUnchangedIncrementalResult(), IncrementalParseProfile{}, nil
	}
	result, err := sched.Parse(p.schedCall(sched.Incremental|sched.Profiling, oldTree), func(sched.Request) (profiledParseResult, error) {
		tree, profile, err := p.parseIncrementalProfiledChangedSource(source, oldTree)
		return profiledParseResult{tree: tree, profile: profile}, err
	})
	return result.tree, result.profile, err
}

// profiledParseResult carries the tree and profile of a profiled parse
// through sched.Parse.
type profiledParseResult struct {
	tree    *Tree
	profile IncrementalParseProfile
}

func (p *Parser) parseIncrementalProfiled(source []byte, oldTree *Tree) (*Tree, IncrementalParseProfile, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) && (p.ccoreNeverServes() || !certified.EverActive() || p.ccoreUnchangedTreeAllowed(oldTree, true)) {
		return oldTree.retainUnchangedIncrementalResult(), IncrementalParseProfile{}, nil
	}
	return p.parseIncrementalProfiledChangedSource(source, oldTree)
}

// parseIncrementalProfiledChangedSource runs the part of
// ParseIncrementalProfiled that parses: the source differs from oldTree's
// source.
// parseIncrementalProfiledChangedSource stamps the retry stop signal of the operation on its result.
func (p *Parser) parseIncrementalProfiledChangedSource(source []byte, oldTree *Tree) (tree *Tree, profile IncrementalParseProfile, err error) {
	p.retryCutBegin()
	defer func() { p.retryCutEnd(tree) }()
	return p.parseIncrementalProfiledChangedSourceRun(source, oldTree)
}

func (p *Parser) parseIncrementalProfiledChangedSourceRun(source []byte, oldTree *Tree) (*Tree, IncrementalParseProfile, error) {
	if !ccoreUnset() && p.ccoreEligibleForReparse(ccoreSourceDFA, oldTree) { // as in parseIncrementalChangedSource
		if oldTree == nil {
			started := time.Now()
			tree, err := p.parse(source)
			timing := freshParseFallbackTiming(started, tree, "nil_old_tree")
			return tree, timing.toProfile(), err
		}
		endBudget := p.enterParseBudget()
		defer endBudget()
		started := time.Now()
		if tree, ok := p.ccoreReparse(source, oldTree); ok {
			return tree, p.ccoreServedProfile(tree, oldTree, source, started), nil
		}
		cold := p.ensureParserColdState()
		cold.ccoreRouteSuppressed++
		defer func() { cold.ccoreRouteSuppressed-- }()
	}
	if oldTree != nil && len(oldTree.edits) == 1 &&
		oldTree.edits[0].StartByte == uint32(len(oldTree.source)) &&
		p.incrementalAppendRequiresFreshParse(oldTree) {
		started := time.Now()
		tree, err := p.parse(source)
		timing := freshParseFallbackTiming(started, tree, "eof_append_fresh")
		return tree, timing.toProfile(), err
	}
	if p.admissionCandidateFullParseEligible(nil, true) {
		defer p.suppressAdmissionCandidateCounters()()
	}
	if oldTree != nil && oldTree.language == p.language &&
		!languageSupportsIncrementalReuse(p.language) && p.admissionCandidateFullParseEligible(nil, true) {
		started := time.Now()
		tree, err := p.parse(source)
		timing := freshParseFallbackTiming(started, tree, "external_scanner_unsupported")
		return tree, timing.toProfile(), err
	}
	// Mirror the unprofiled entry: a scanner's clean-boundary certificate
	// cannot authorize reuse of an error-bearing old tree on either route.
	if oldTree != nil && oldTree.language == p.language &&
		!languageSupportsIncrementalReuseFromErrorTree(p.language) &&
		oldTree.RootNode() != nil && oldTree.RootNode().HasError() {
		started := time.Now()
		tree, err := p.parse(source)
		timing := freshParseFallbackTiming(started, tree, "external_scanner_error_tree_unsupported")
		return tree, timing.toProfile(), err
	}
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	var compactTiming incrementalParseTiming
	tree, reason, recoveryDeclined := p.attemptCompactIncrementalParse(source, oldTree, &compactTiming)
	if tree != nil {
		return tree, compactTiming.toProfile(), nil
	}
	fallbackStarted := time.Now()
	if tree = p.attemptCompactIncrementalRecoveryFullParse(source, oldTree, reason, recoveryDeclined, &compactTiming); tree != nil {
		fallbackTiming := freshParseFallbackTiming(fallbackStarted, tree, "compact_incremental_full_recovery")
		fallbackTiming.addAttempt(&compactTiming)
		return tree, fallbackTiming.toProfile(), nil
	}
	tree, timing, err := p.parseIncrementalChangedProfiled(source, oldTree)
	// Match the unprofiled entry point's fresh recovery route and charge both
	// the discarded incremental attempt and the fresh result.
	if err == nil && tree != nil && tree != oldTree &&
		!languageSupportsIncrementalReuseFromErrorTree(p.language) &&
		p.admissionCandidateFullParseEligible(nil, true) && tree.RootNode().HasError() {
		tree.Release()
		started := time.Now()
		tree, err = p.parse(source)
		timing.recordFreshFallback(tree, time.Since(started).Nanoseconds(), "external_scanner_error_tree_unsupported")
	}
	timing.addAttempt(&compactTiming)
	if tree != nil && tree != oldTree {
		tree.ensureParseRuntime().CompactIncrementalFallbackReason = reason
	}
	return tree, timing.toProfile(), err
}

func (p *Parser) parseIncrementalChangedProfiled(source []byte, oldTree *Tree) (*Tree, incrementalParseTiming, error) {
	endParseBudget := p.enterParseBudget()
	defer endParseBudget()
	// The compact attempt has declined. Keep this fallback on the legacy engine.
	defer p.suppressAdmissionCandidateRoute()()
	p.fullParseRetryPassesTaken = 0
	if oldTree != nil && oldTree.language != p.language {
		start := time.Now()
		tree, err := p.parse(source)
		return tree, freshParseFallbackTiming(start, tree, "old_tree_language_mismatch"), err
	}
	if oldTree != nil && !includedRangesMatchTree(oldTree, p.included) {
		start := time.Now()
		tree, err := p.parse(source)
		return tree, freshParseFallbackTiming(start, tree, incrementalIncludedRangesChangedReason), err
	}
	if oldTreeDisablesIncrementalReuse(oldTree) {
		timing := &incrementalParseTiming{}
		if tree, ok := p.tryTokenInvariantReuseForDisabledOldTree(source, oldTree, timing); ok {
			return tree, *timing, nil
		}
		if oldTree == nil || !oldTree.compactMaterialized {
			start := time.Now()
			tree, err := p.parse(source)
			return tree, freshParseFallbackTiming(start, tree, incrementalReuseUnsupportedReasonForTree(oldTree)), err
		}
		// Continue through the token-source path so a compact-tree decline keeps
		// the same scanner reason and work attribution as an ordinary fallback.
	}
	if checkpointedScannerPrefixFrontierUnproven(source, oldTree) {
		timing := &incrementalParseTiming{}
		if tree, ok := p.tryTokenInvariantReuseWithDFA(source, oldTree, timing); ok {
			return tree, *timing, nil
		}
		start := time.Now()
		tree, err := p.parse(source)
		return tree, freshParseFallbackTiming(start, tree, checkpointedScannerPrefixFrontierUnsupportedReason), err
	}
	if err := p.checkDFALexer(); err != nil {
		return nil, incrementalParseTiming{}, err
	}
	prevFactory := p.reparseFactory
	p.reparseFactory = nil
	defer func() {
		p.reparseFactory = prevFactory
	}()
	ts := p.acquireParserDFATokenSource(source)
	defer ts.Close()
	timing := &incrementalParseTiming{}
	tree, err := p.parseIncrementalInternalWithMergePerKeyOverride(source, oldTree, p.wrapIncludedRanges(ts), timing, 0, true)
	if err != nil {
		return nil, incrementalParseTiming{}, err
	}
	tree, err = p.retryIncrementalAcceptedErrorWithDFA(source, oldTree, tree, timing)
	if err != nil {
		return nil, incrementalParseTiming{}, err
	}
	// See parseIncrementalChanged's identical guards: an incremental attempt
	// that tripped an abnormal stop reason has not produced a validated parse
	// of the edited text and must not be published as-is (issue #454).
	if initialMaxStacks := fullParseInitialMaxStacks(p.language, p.maxConflictWidth, source); tree != oldTree && shouldRetryIncrementalParseAsFull(tree, len(source), initialMaxStacks) {
		tree = p.retryIncrementalParseAsFullWithDFA(source, initialMaxStacks, tree, timing)
	}
	if tree != oldTree && shouldRetryIncrementalMemoryBudgetAsPlainFull(tree, len(source)) {
		tree = p.retryIncrementalMemoryBudgetAsPlainFullWithDFA(source, tree, timing)
	}
	p.normalizeReturnedIncrementalTree(tree, oldTree, source)
	forestStart := time.Now()
	tree, forestRepaired := p.maybeReplaceRecoveredTreeWithForest(source, tree)
	if forestRepaired {
		timing.recordFreshFallback(tree, time.Since(forestStart).Nanoseconds(), forestRecoveryFallbackReuseReason)
	}
	return tree, *timing, nil
}

// ParseIncrementalWithTokenSourceProfiled is like ParseIncrementalWithTokenSource
// and also returns runtime attribution for incremental reuse work vs parse/rebuild work.
//
//go:noinline
func (p *Parser) ParseIncrementalWithTokenSourceProfiled(source []byte, oldTree *Tree, ts TokenSource) (*Tree, IncrementalParseProfile, error) {
	result, err := sched.Parse(p.schedCall(sched.Incremental|sched.TokenSource|sched.Profiling, oldTree), func(sched.Request) (profiledParseResult, error) {
		tree, profile, err := p.parseIncrementalWithTokenSourceProfiled(source, oldTree, ts)
		return profiledParseResult{tree: tree, profile: profile}, err
	})
	return result.tree, result.profile, err
}

func (p *Parser) parseIncrementalWithTokenSourceProfiled(source []byte, oldTree *Tree, ts TokenSource) (*Tree, IncrementalParseProfile, error) {
	if err := p.checkLanguageCompatible(); err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	ts, _, marked, qualified := p.classifyCoreScanTokenSource(source, ts, nil)
	operationBudget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(operationBudget)
	releaseTS := manageTokenSourceLifetime(ts)
	defer releaseTS()
	kind := ccoreSourceStream
	if qualified {
		kind = ccoreSourceProvider
	}
	if canReuseUnchangedTree(source, oldTree, p.language, p.included) && (p.ccoreNeverServes() || !certified.EverActive() || p.ccoreUnchangedTreeAllowedFor(oldTree, kind)) {
		return oldTree.retainUnchangedIncrementalResult(), IncrementalParseProfile{}, nil
	}
	if qualified {
		endBudget := p.enterParseBudget()
		defer endBudget()
		started := time.Now()
		if tree, ok := p.ccoreReparseProvider(source, oldTree, ccoreTableProvider); ok {
			return tree, p.ccoreServedProfile(tree, oldTree, source, started), nil
		}
	} else {
		allowStream := !marked
		if marked {
			allowStream = p.ccoreCountProviderDecline()
		}
		if allowStream && !p.recoveryInitialOnly && ts != nil {
			endBudget := p.enterParseBudget()
			defer endBudget()
			started := time.Now()
			if tree, ok := p.ccoreReparseStream(source, oldTree, ts); ok {
				return tree, p.ccoreServedProfile(tree, oldTree, source, started), nil
			}
		}
	}
	return p.parseIncrementalWithTokenSourceChangedProfiled(source, oldTree, ts)
}

// ccoreServedProfile is the profile of a reparse that the core served, as the
// profiled entry for the built-in DFA reports it.
func (p *Parser) ccoreServedProfile(tree, oldTree *Tree, source []byte, started time.Time) IncrementalParseProfile {
	if st := tree.ccoreStateOf(); st != nil && st.incremental {
		timing := incrementalParseTimingFromRuntime(*tree.rawParseRuntime())
		timing.totalNanos = time.Since(started).Nanoseconds()
		timing.oldTreeReuseRoute = true
		timing.reusedSubtrees = uint64(st.reusedNodes)
		timing.reusedBytes = st.reusedBytes
		return timing.toProfile()
	}
	reason := "ccore_fresh"
	if p.parseWorkLimits.configured() {
		reason = "configured_work_limits"
	} else if oldTree != nil && oldTree.language == p.language && len(oldTree.edits) == 0 && len(oldTree.source) != len(source) {
		reason = incrementalMissingEditForLengthChangeReason
	}
	timing := freshParseFallbackTiming(started, tree, reason)
	return timing.toProfile()
}

// parseIncrementalWithTokenSourceChangedProfiled stamps the retry stop signal of the operation on its result.
func (p *Parser) parseIncrementalWithTokenSourceChangedProfiled(source []byte, oldTree *Tree, ts TokenSource) (tree *Tree, profile IncrementalParseProfile, err error) {
	p.retryCutBegin()
	defer func() { p.retryCutEnd(tree) }()
	return p.parseIncrementalWithTokenSourceChangedProfiledRun(source, oldTree, ts)
}

func (p *Parser) parseIncrementalWithTokenSourceChangedProfiledRun(source []byte, oldTree *Tree, ts TokenSource) (*Tree, IncrementalParseProfile, error) {
	endParseBudget := p.enterParseBudget()
	defer endParseBudget()
	p.fullParseRetryPassesTaken = 0
	prevFactory := p.reparseFactory
	p.reparseFactory = p.tokenSourceReparseFactory(ts)
	defer func() {
		p.reparseFactory = prevFactory
	}()
	timing := &incrementalParseTiming{}
	tree, err := p.parseIncrementalInternal(source, oldTree, p.wrapIncludedRanges(ts), timing)
	if err != nil {
		return nil, IncrementalParseProfile{}, err
	}
	// Never hand oldTree to the retry helper: it releases the losing tree,
	// and oldTree is owned by the caller.
	if initialMaxStacks := fullParseInitialMaxStacks(p.language, p.maxConflictWidth, source); tree != oldTree && shouldRetryIncrementalParseAsFull(tree, len(source), initialMaxStacks) {
		tree = p.retryIncrementalParseAsFullWithTokenSource(source, ts, initialMaxStacks, tree, timing)
	}
	// A separate, narrower fail-closed floor for ParseStopMemoryBudget: see
	// shouldRetryIncrementalMemoryBudgetAsPlainFull (issue #454).
	if tree != oldTree && shouldRetryIncrementalMemoryBudgetAsPlainFull(tree, len(source)) {
		tree = p.retryIncrementalMemoryBudgetAsPlainFullWithTokenSource(source, ts, tree, timing)
	}
	p.normalizeReturnedIncrementalTree(tree, oldTree, source)
	forestStart := time.Now()
	tree, forestRepaired := p.maybeReplaceRecoveredTokenSourceTreeWithForest(source, tree, ts)
	if forestRepaired {
		return tree, profileForestRecoveryFallback(timing, tree, time.Since(forestStart)), nil
	}
	return tree, timing.toProfile(), nil
}

// ParseWith parses source using option-based configuration.
//
//go:noinline
func (p *Parser) ParseWith(source []byte, opts ...ParseOption) (ParseResult, error) {
	cfg := newParseConfig(opts)
	return sched.Parse(p.schedCall(cfg.schedModes(), cfg.oldTree), func(sched.Request) (ParseResult, error) {
		return p.parseWith(source, cfg)
	})
}

// newParseConfig applies opts in order and skips nil options.
func newParseConfig(opts []ParseOption) parseConfig {
	var cfg parseConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// schedModes returns the request modes that cfg selects. A full parse
// ignores profiling, so profiling adds a mode only with an old tree.
func (cfg parseConfig) schedModes() sched.Mode {
	var modes sched.Mode
	if cfg.oldTree != nil {
		modes |= sched.Incremental
		if cfg.profiling {
			modes |= sched.Profiling
		}
	}
	if cfg.tokenSource != nil {
		modes |= sched.TokenSource
	}
	return modes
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
		// Full parses do not currently expose attribution data.
		if cfg.tokenSource != nil {
			tree, err := p.parseWithTokenSource(source, cfg.tokenSource, p.tokenSourceReparseFactory(cfg.tokenSource))
			return ParseResult{Tree: tree, ProfileAvailable: false}, err
		}
		tree, err := p.parse(source)
		return ParseResult{Tree: tree, ProfileAvailable: false}, err
	}

	if cfg.oldTree != nil {
		if cfg.tokenSource != nil {
			tree, err := p.parseIncrementalWithTokenSource(source, cfg.oldTree, cfg.tokenSource, p.tokenSourceReparseFactory(cfg.tokenSource))
			return ParseResult{Tree: tree, ProfileAvailable: false}, err
		}
		tree, err := p.parseIncremental(source, cfg.oldTree)
		return ParseResult{Tree: tree, ProfileAvailable: false}, err
	}

	if cfg.tokenSource != nil {
		tree, err := p.parseWithTokenSource(source, cfg.tokenSource, p.tokenSourceReparseFactory(cfg.tokenSource))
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
	cfg := newParseConfig(opts)
	return sched.Parse(p.schedCall(cfg.schedModes()|sched.Strict, cfg.oldTree), func(sched.Request) (ParseResult, error) {
		result, err := p.parseWith(source, cfg)
		if err != nil {
			return result, err
		}
		if stoppedErr := parseStoppedEarlyError(result.Tree); stoppedErr != nil {
			return result, stoppedErr
		}
		return result, nil
	})
}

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

// checkLanguageCompatible returns an error if the parser's language is nil or
// incompatible with the runtime.
func (p *Parser) checkLanguageCompatible() error {
	p.resetRecoveryRuntimeTelemetryDetailed()
	if p.language == nil {
		return ErrNoLanguage
	}
	if !p.language.CompatibleWithRuntime() {
		return fmt.Errorf("language version %d incompatible with parser", p.language.LanguageVersion)
	}
	return nil
}

// checkDFALexer returns an error if the parser's language has no DFA lexer tables.
func (p *Parser) checkDFALexer() error {
	if p.language == nil || len(p.language.LexStates) == 0 {
		return fmt.Errorf("no DFA lexer available for language (use ParseWithTokenSource instead)")
	}
	return nil
}
