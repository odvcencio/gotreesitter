//go:build cgo && treesitter_c_parity

package cgoharness

// D18 #6 C-lex-log replay gate: extract the exact leaf token stream produced by
// pinned C for representative grammars (json, python, c, typescript), replay it
// through gotreesitter.Parser.ParseWithTokenSource as an ordinary caller
// TokenSource (not table-v1), and assert exact visible-tree and subtree-record
// equality with pinned C plus fail-closed detection when a token is corrupted.

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type cReplayTokenSource struct {
	tokens []g.Token
	eof    g.Token
	idx    int
	nexts  int
	closes int
}

func (s *cReplayTokenSource) Next() g.Token {
	s.nexts++
	if s.idx < len(s.tokens) {
		tok := s.tokens[s.idx]
		s.idx++
		return tok
	}
	return s.eof
}

func (s *cReplayTokenSource) SkipToByte(offset uint32) g.Token {
	for s.idx < len(s.tokens) && s.tokens[s.idx].EndByte < offset {
		s.idx++
	}
	return s.Next()
}

func (s *cReplayTokenSource) Close() {
	s.closes++
}

type ccoreRecLen struct {
	bytes, row, col uint32
}

func parseRecLen(s string) (ccoreRecLen, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return ccoreRecLen{}, fmt.Errorf("bad length %q", s)
	}
	b, err := strconv.ParseUint(parts[0], 10, 32)
	if err != nil {
		return ccoreRecLen{}, err
	}
	r, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return ccoreRecLen{}, err
	}
	c, err := strconv.ParseUint(parts[2], 10, 32)
	if err != nil {
		return ccoreRecLen{}, err
	}
	return ccoreRecLen{bytes: uint32(b), row: uint32(r), col: uint32(c)}, nil
}

func addRecLen(a, b ccoreRecLen) ccoreRecLen {
	out := ccoreRecLen{bytes: a.bytes + b.bytes}
	if b.row == 0 {
		out.row = a.row
		out.col = a.col + b.col
	} else {
		out.row = a.row + b.row
		out.col = b.col
	}
	return out
}

// extractCLeafStream dumps pinned C's subtree records and reconstructs the
// exact sequence of leaf tokens (in pre-order, with exact byte/point spans,
// external-token bit, and missing bit) plus the EOF token at root end.
func extractCLeafStream(t testing.TB, cTree *sitter.Tree, src []byte) (tokens []g.Token, eof g.Token, cLines []string) {
	t.Helper()
	dumpPath := filepath.Join(t.TempDir(), "c_records.txt")
	_, lineCount, rc := corecords.Hash(cTree, dumpPath)
	if rc != 0 || lineCount == 0 {
		t.Fatalf("corecords.Hash failed: rc=%d lines=%d", rc, lineCount)
	}
	cLines = ccoreRecRead(dumpPath)
	if uint64(len(cLines)) != lineCount {
		t.Fatalf("read %d record lines, want %d", len(cLines), lineCount)
	}
	var pos ccoreRecLen
	for i, line := range cLines {
		f := ccoreRecFields(line)
		n, err := strconv.ParseUint(f["n"], 10, 32)
		if err != nil {
			t.Fatalf("line %d: bad child count %q: %v", i, f["n"], err)
		}
		if n != 0 {
			continue
		}
		sym, err := strconv.ParseUint(f["sym"], 10, 16)
		if err != nil {
			t.Fatalf("line %d: bad sym %q: %v", i, f["sym"], err)
		}
		pad, err := parseRecLen(f["pad"])
		if err != nil {
			t.Fatalf("line %d: bad pad: %v", i, err)
		}
		size, err := parseRecLen(f["size"])
		if err != nil {
			t.Fatalf("line %d: bad size: %v", i, err)
		}
		start := addRecLen(pos, pad)
		end := addRecLen(start, size)
		pos = end
		// Root-only empty tree (e.g. empty input with zero leaves) has sym == 0
		// or a visible root node with n=0; only emit genuine leaf tokens (sym != 0
		// or error/missing tokens, skipping synthetic root-level empty EOF nodes).
		if i == 0 && size.bytes == 0 && pad.bytes == 0 && f["vis"] == "1" && f["miss"] != "1" {
			continue
		}
		var text string
		if int(start.bytes) <= int(end.bytes) && int(end.bytes) <= len(src) {
			text = string(src[start.bytes:end.bytes])
		}
		tokens = append(tokens, g.Token{
			Symbol:               g.Symbol(sym),
			Text:                 text,
			StartByte:            start.bytes,
			EndByte:              end.bytes,
			StartPoint:           g.Point{Row: start.row, Column: start.col},
			EndPoint:             g.Point{Row: end.row, Column: end.col},
			Missing:              f["miss"] == "1",
			ExternalScannerToken: f["ext"] == "1",
		})
	}
	eofPos := pos
	if int(eofPos.bytes) < len(src) {
		// Trailing whitespace/EOF padding beyond the last non-EOF leaf.
		rootF := ccoreRecFields(cLines[0])
		rPad, err1 := parseRecLen(rootF["pad"])
		rSize, err2 := parseRecLen(rootF["size"])
		if err1 == nil && err2 == nil {
			rootEnd := addRecLen(rPad, rSize)
			if rootEnd.bytes > eofPos.bytes {
				eofPos = rootEnd
			}
		}
	}
	eof = g.Token{
		Symbol:     0,
		StartByte:  eofPos.bytes,
		EndByte:    eofPos.bytes,
		StartPoint: g.Point{Row: eofPos.row, Column: eofPos.col},
		EndPoint:   g.Point{Row: eofPos.row, Column: eofPos.col},
	}
	return tokens, eof, cLines
}

// structuralRecordKeys are every subtree-record field determined by the parser
// tables, grammar rules, and token spans (everything except lexer-private
// metadata la/kw/extchg/col and inline storage bit inl, which are not part of
// the exported gotreesitter.Token struct).
var structuralRecordKeys = []string{
	"d", "sym", "vis", "named", "extra", "chg", "miss", "fl", "fr", "ext",
	"st", "pad", "size", "cost", "n",
	"vc", "nc", "vd", "dp", "rd", "prod", "fls", "flst",
}

// streamReplayCacheEvidence is the explicit proof a zero-width st difference
// needs before C/parser.c:703-720 (ts_parser__get_cached_token) can excuse it:
// the cached token's byte index must equal the current lookup position, its
// parse state must be the C line's st, and the external scanner state must be
// proven equal. Absence of any part is missing evidence, not a cache hit.
type streamReplayCacheEvidence struct {
	Present            bool
	CacheByteIndex     uint32
	LookupPosition     uint32
	CacheSymbol        uint32
	LeafSymbol         uint32
	CacheParseState    uint32
	CacheIsKeyword     bool
	CacheZeroWidth     bool
	ExternalStateEqual bool
}

// streamReplayLeafSnapshot records one C leaf's cache-relevant identity while
// compareStreamSubtreeRecords walks the records in pre-order.
type streamReplayLeafSnapshot struct {
	symbolKnown        bool
	symbol             uint64
	stateKnown         bool
	state              uint64
	keywordKnown       bool
	keyword            bool
	externalKnown      bool
	external           bool
	extchgKnown        bool
	extchgChanged      bool
	sizeZero           bool
	padZero            bool
	sizeKnown          bool
	padKnown           bool
	lookupByte         uint32
	endByte            uint32
	evidenceKnown      bool
	lastExternalBefore int
}

func streamReplayFieldUint(f map[string]string, key string) (uint64, bool) {
	v, ok := f[key]
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(v, 10, 64)
	return n, err == nil
}

func streamReplayFieldBool(f map[string]string, key string) (bool, bool) {
	switch f[key] {
	case "0":
		return false, true
	case "1":
		return true, true
	}
	return false, false
}

func streamReplaySnapshotLeaf(line string, lineIdx int, posBefore uint32, lastExternalBefore int) streamReplayLeafSnapshot {
	f := ccoreRecFields(line)
	snap := streamReplayLeafSnapshot{lastExternalBefore: lastExternalBefore}
	snap.symbol, snap.symbolKnown = streamReplayFieldUint(f, "sym")
	snap.state, snap.stateKnown = streamReplayFieldUint(f, "st")
	snap.keyword, snap.keywordKnown = streamReplayFieldBool(f, "kw")
	snap.external, snap.externalKnown = streamReplayFieldBool(f, "ext")
	snap.extchgChanged, snap.extchgKnown = streamReplayFieldBool(f, "extchg")
	pad, padErr := parseRecLen(f["pad"])
	snap.padKnown = padErr == nil && f["pad"] != ""
	if snap.padKnown {
		snap.padZero = pad.bytes == 0 && pad.row == 0 && pad.col == 0
	}
	size, sizeErr := parseRecLen(f["size"])
	snap.sizeKnown = sizeErr == nil && f["size"] != ""
	if snap.sizeKnown {
		snap.sizeZero = size.bytes == 0 && size.row == 0 && size.col == 0
	}
	if snap.padKnown {
		snap.lookupByte = posBefore
	}
	if snap.padKnown && snap.sizeKnown {
		snap.endByte = posBefore + pad.bytes + size.bytes
	} else {
		snap.endByte = posBefore
	}
	snap.evidenceKnown = snap.symbolKnown && snap.stateKnown && snap.keywordKnown &&
		snap.externalKnown && snap.extchgKnown && snap.padKnown && snap.sizeKnown
	return snap
}

// streamReplayActionIndex mirrors the dense/small parse-table lookup the
// engine uses, so the action count for (state, symbol) is read from the
// actual table rather than inferred.
func streamReplayActionIndex(gl *g.Language, state, sym int) uint16 {
	denseLimit := int(langtables.Fields(gl).LargeStateCount)
	if denseLimit == 0 {
		denseLimit = len(langtables.Fields(gl).ParseTable)
	}
	if state < denseLimit {
		if state < 0 || state >= len(langtables.Fields(gl).ParseTable) {
			return 0
		}
		row := langtables.Fields(gl).ParseTable[state]
		if sym < 0 || sym >= len(row) {
			return 0
		}
		return row[sym]
	}
	smallIdx := state - int(langtables.Fields(gl).LargeStateCount)
	if smallIdx < 0 || smallIdx >= len(langtables.Fields(gl).SmallParseTableMap) {
		return 0
	}
	offset := langtables.Fields(gl).SmallParseTableMap[smallIdx]
	table := langtables.Fields(gl).SmallParseTable
	if int(offset) >= len(table) {
		return 0
	}
	pos := int(offset) + 1
	groupCount := table[offset]
	for i := uint16(0); i < groupCount; i++ {
		if pos+1 >= len(table) {
			return 0
		}
		sectionValue := table[pos]
		symbolCount := table[pos+1]
		pos += 2
		for j := uint16(0); j < symbolCount; j++ {
			if pos >= len(table) {
				return 0
			}
			if table[pos] == uint16(sym) {
				return sectionValue
			}
			pos++
		}
	}
	return 0
}

func streamReplayTableEntry(gl *g.Language, state, sym uint32) (count int, reusable bool, ok bool) {
	idx := streamReplayActionIndex(gl, int(state), int(sym))
	if idx == 0 {
		return 0, false, true
	}
	if int(idx) >= len(langtables.Fields(gl).ParseActions) {
		return 0, false, false
	}
	entry := langtables.Fields(gl).ParseActions[idx]
	return len(entry.Actions), entry.Reusable, true
}

// streamReplayLexModeEqual compares only the fields of C's TSLexerMode
// (lex_state, external_lex_state, reserved_word_set_id), the struct memcmp'ed
// at C/parser.c:470-503.
func streamReplayLexModeEqual(a, b engine.LexMode) bool {
	return a.LexStateIndex() == b.LexStateIndex() &&
		a.ExternalLexState == b.ExternalLexState &&
		a.ReservedWordSetID == b.ReservedWordSetID
}

// streamReplayCacheReuseProven ports C/parser.c:703-720 plus
// ts_parser__can_reuse_first_leaf at C/parser.c:470-503: the cached token is
// reusable in the current state only when the lookup position and external
// scanner state match, the current lex mode is not the no-lookahead mode, and
// either the action table has an entry for (state, symbol) with equal lex
// modes (subject to the keyword-capture restriction) or the reusable fallback
// applies. Empty non-END tokens never pass the fallback.
func streamReplayCacheReuseProven(gl *g.Language, ev streamReplayCacheEvidence, cState, gState uint64) bool {
	if gl == nil || !ev.Present || !ev.ExternalStateEqual {
		return false
	}
	if ev.CacheByteIndex != ev.LookupPosition || ev.CacheSymbol != ev.LeafSymbol || !ev.CacheZeroWidth {
		return false
	}
	if uint64(ev.CacheParseState) != cState {
		return false
	}
	if int(cState) >= len(langtables.Fields(gl).LexModes) || int(gState) >= len(langtables.Fields(gl).LexModes) {
		return false
	}
	leafMode := langtables.Fields(gl).LexModes[cState]
	currentMode := langtables.Fields(gl).LexModes[gState]
	if currentMode.LexStateIndex() == ^uint32(0) {
		return false
	}
	count, reusable, ok := streamReplayTableEntry(gl, uint32(gState), ev.LeafSymbol)
	if !ok {
		return false
	}
	if count > 0 && streamReplayLexModeEqual(leafMode, currentMode) &&
		(ev.LeafSymbol != uint32(langtables.Fields(gl).KeywordCaptureToken) ||
			(!ev.CacheIsKeyword && uint64(ev.CacheParseState) == gState)) {
		return true
	}
	if ev.CacheZeroWidth && ev.LeafSymbol != 0 {
		return false
	}
	return currentMode.ExternalLexState == 0 && reusable
}

// compareStreamSubtreeRecords compares pinned C's subtree records with Go
// core's CompactRecords line-by-line on every structural/parser-state field.
//
// A st-only difference on a zero-width leaf is excused only with explicit
// cache evidence (see streamReplayCacheEvidence): the previous C leaf must be
// the cached token (same symbol, zero size, its lookup position before
// padding equal to this leaf's lookup position, its parse state equal to the
// C line's st), the external scanner history must prove state equality, and
// streamReplayCacheReuseProven must hold for the actual action table and
// keyword restriction. A superficially cache-like difference without that
// proof is a structural difference, counted separately as suspected.
func compareStreamSubtreeRecords(gl *g.Language, cLines, gLines []string) (diffLines, zwCacheStDiffs, suspectedCacheStDiffs int, firstDiff string) {
	if len(cLines) != len(gLines) {
		return 1, 0, 0, fmt.Sprintf("line count c=%d go=%d", len(cLines), len(gLines))
	}
	var prevLeaf streamReplayLeafSnapshot
	havePrev := false
	var leafPos uint32
	lastExternal := -1
	for i := range cLines {
		cf := ccoreRecFields(cLines[i])
		isLeaf := cf["n"] == "0"
		var snap streamReplayLeafSnapshot
		if isLeaf {
			snap = streamReplaySnapshotLeaf(cLines[i], i, leafPos, lastExternal)
		}
		if cLines[i] == gLines[i] {
			if isLeaf {
				prevLeaf, havePrev = snap, true
				leafPos = snap.endByte
				if snap.externalKnown && snap.external {
					lastExternal = i
				}
			}
			continue
		}
		gf := ccoreRecFields(gLines[i])
		var bad []string
		for _, k := range structuralRecordKeys {
			if cf[k] != gf[k] {
				bad = append(bad, fmt.Sprintf("%s:c=%s/go=%s", k, cf[k], gf[k]))
			}
		}
		proven := false
		suspectedNote := ""
		if len(bad) == 1 && strings.HasPrefix(bad[0], "st:") && isLeaf && gf["n"] == "0" &&
			cf["size"] == "0,0,0" && cf["pad"] == "0,0,0" && havePrev {
			cSt, err1 := strconv.ParseUint(cf["st"], 10, 16)
			gSt, err2 := strconv.ParseUint(gf["st"], 10, 16)
			superficial := gl != nil && err1 == nil && err2 == nil && prevLeaf.sizeZero &&
				prevLeaf.symbolKnown && snap.symbolKnown && prevLeaf.symbol == snap.symbol &&
				int(cSt) < len(langtables.Fields(gl).LexModes) && int(gSt) < len(langtables.Fields(gl).LexModes) &&
				streamReplayLexModeEqual(langtables.Fields(gl).LexModes[cSt], langtables.Fields(gl).LexModes[gSt])
			if superficial {
				externalEqual := false
				if prevLeaf.externalKnown {
					if prevLeaf.external {
						// The cached token's last external token precedes the
						// previous leaf; equality holds only when that leaf's
						// scan left the external scanner state unchanged.
						externalEqual = prevLeaf.extchgKnown && !prevLeaf.extchgChanged
					} else {
						externalEqual = prevLeaf.lastExternalBefore == snap.lastExternalBefore
					}
				}
				ev := streamReplayCacheEvidence{
					Present:            prevLeaf.evidenceKnown && snap.evidenceKnown,
					CacheByteIndex:     prevLeaf.lookupByte,
					LookupPosition:     snap.lookupByte,
					CacheSymbol:        uint32(prevLeaf.symbol),
					LeafSymbol:         uint32(snap.symbol),
					CacheParseState:    uint32(prevLeaf.state),
					CacheIsKeyword:     prevLeaf.keyword,
					CacheZeroWidth:     prevLeaf.sizeZero,
					ExternalStateEqual: externalEqual,
				}
				if streamReplayCacheReuseProven(gl, ev, cSt, gSt) {
					proven = true
					zwCacheStDiffs++
				} else {
					suspectedCacheStDiffs++
					suspectedNote = " (suspected zero-width cache reuse without proof)"
				}
			}
		}
		if len(bad) > 0 && !proven {
			diffLines++
			if firstDiff == "" {
				firstDiff = fmt.Sprintf("line %d (%s)%s\n  C: %s\n  G: %s", i, strings.Join(bad, ","), suspectedNote, cLines[i], gLines[i])
			}
		}
		if isLeaf {
			prevLeaf, havePrev = snap, true
			leafPos = snap.endByte
			if snap.externalKnown && snap.external {
				lastExternal = i
			}
		}
	}
	return diffLines, zwCacheStDiffs, suspectedCacheStDiffs, firstDiff
}

// --- A9-34: completion accounting -------------------------------------------
//
// A comparison is counted only after the child that ran it exits cleanly and
// prints its completion marker (A9-01). Filtered, skipped, failed and
// marker-less children contribute zero.

var streamReplayRequiredCases = []string{"r4_sample", "no_final_newline", "empty"}

type streamReplayOutcome int

const (
	streamReplayOutcomeCompleted streamReplayOutcome = iota
	streamReplayOutcomeFailed
	streamReplayOutcomeSkipped
	streamReplayOutcomeFiltered
	streamReplayOutcomeMissingMarker
)

type streamReplayCompletionTracker struct {
	completed  map[string]map[string]bool
	attempted  map[string]map[string]bool
	corruption map[string]bool
}

func newStreamReplayCompletionTracker() *streamReplayCompletionTracker {
	return &streamReplayCompletionTracker{
		completed:  map[string]map[string]bool{},
		attempted:  map[string]map[string]bool{},
		corruption: map[string]bool{},
	}
}

func streamReplayCaseSet(names []string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

func (tr *streamReplayCompletionTracker) recordAttempt(lang, caseName string) {
	m := tr.attempted[lang]
	if m == nil {
		m = map[string]bool{}
		tr.attempted[lang] = m
	}
	m[caseName] = true
}

// recordResult counts a case only for a verified completed outcome and only
// once per fixture.
func (tr *streamReplayCompletionTracker) recordResult(lang, caseName string, outcome streamReplayOutcome) bool {
	if outcome != streamReplayOutcomeCompleted || !streamReplayCaseSet(streamReplayRequiredCases)[caseName] {
		return false
	}
	m := tr.completed[lang]
	if m == nil {
		m = map[string]bool{}
		tr.completed[lang] = m
	}
	if m[caseName] {
		return false
	}
	m[caseName] = true
	return true
}

// recordCorruption counts a corruption check only after both required
// rejection observations (visible-tree digest and subtree records) succeed.
func (tr *streamReplayCompletionTracker) recordCorruption(lang string, digestDetected, recordsDetected bool) bool {
	if !digestDetected || !recordsDetected || tr.corruption[lang] {
		return false
	}
	tr.corruption[lang] = true
	return true
}

func (tr *streamReplayCompletionTracker) corruptionCount() int { return len(tr.corruption) }

func (tr *streamReplayCompletionTracker) count(lang string) int { return len(tr.completed[lang]) }

func (tr *streamReplayCompletionTracker) total() int {
	n := 0
	for _, m := range tr.completed {
		n += len(m)
	}
	return n
}

func (tr *streamReplayCompletionTracker) missing(lang string) []string {
	var out []string
	for _, c := range streamReplayRequiredCases {
		if !tr.completed[lang][c] {
			out = append(out, c)
		}
	}
	return out
}

func (tr *streamReplayCompletionTracker) complete(lang string) bool {
	return len(tr.missing(lang)) == 0
}

// scoped reports an intentionally scoped diagnostic invocation: some cases
// were attempted for the language, but not the full required set, so no
// complete language verdict may be claimed.
func (tr *streamReplayCompletionTracker) scoped(lang string) bool {
	n := len(tr.attempted[lang])
	return n > 0 && n < len(streamReplayRequiredCases)
}

// --- A9-01: timed replay operations run in a child process ------------------
//
// A goroutine timeout cannot stop native execution and leaves the timed-out
// operation using a parser owned by the parent test. Each timed replay instead
// re-executes this test binary with a private child-mode environment; the
// child creates, configures, parses with and closes its own C parser and
// trees, and every assertion runs in the child's own test goroutine. The
// parent kills and joins the child when the setup limit (before the ready
// marker) or the operation limit (after it) expires (2033-7).

const (
	streamReplayChildEnv     = "GOTREESITTER_STREAM_REPLAY_CHILD"
	streamReplayChildModeEnv = "GOTREESITTER_STREAM_REPLAY_CHILD_MODE"
	streamReplayChildCaseEnv = "GOTREESITTER_STREAM_REPLAY_CHILD_CASE"

	streamReplayModeReplay          = "replay"
	streamReplayModeCorruption      = "corruption"
	streamReplayModeOK              = "synthetic-ok"
	streamReplayModeFail            = "synthetic-fail"
	streamReplayModeBlock           = "synthetic-block"
	streamReplayModeNoMarker        = "synthetic-no-marker"
	streamReplayModeSlowReady       = "synthetic-slow-ready"
	streamReplayReadyPrefix         = "STREAMREPLAYCHILD_READY"
	streamReplayChildTestName       = "TestStreamReplayChildProcess"
	streamReplayTimedOperationLimit = 15 * time.Second
	streamReplaySetupLimit          = 3 * time.Minute
)

func streamReplaySyntheticMarker(caseID string) string {
	return "STREAMREPLAYCHILD_COMPLETE case=" + caseID
}

// streamReplayMarkReady prints the ready marker after child setup
// (grammar load and parser configuration), starting the operation limit.
func streamReplayMarkReady(caseID string) {
	fmt.Println(streamReplayReadyPrefix + " case=" + caseID)
}

func streamReplayReplayMarker(lang, caseName string) string {
	return fmt.Sprintf("CCSTREAMREPLAY_COMPLETE lang=%s case=%s", lang, caseName)
}

func streamReplayCorruptionMarker(lang string) string {
	return fmt.Sprintf("CCSTREAMCORRUPT_COMPLETE lang=%s", lang)
}

func streamReplayOutputHasMarker(output, marker string) bool {
	return marker != "" && strings.Contains(output, marker)
}

// streamReplaySpawnGuard refuses to spawn a child from child mode, so a child
// can never recursively spawn another child.
func streamReplaySpawnGuard() error {
	if os.Getenv(streamReplayChildEnv) != "" {
		return fmt.Errorf("stream replay child mode must not recursively spawn a child")
	}
	return nil
}

type streamReplayRunResult struct {
	output   string
	err      error
	ready    bool
	timedOut bool
}

func runStreamReplaySubprocess(timeout time.Duration, mode, caseID string) streamReplayRunResult {
	if err := streamReplaySpawnGuard(); err != nil {
		return streamReplayRunResult{err: err}
	}
	exe, err := os.Executable()
	if err != nil {
		return streamReplayRunResult{err: fmt.Errorf("stream replay test binary: %w", err)}
	}
	cmd := exec.Command(exe,
		"-test.run=^"+streamReplayChildTestName+"$",
		"-test.count=1")
	cmd.Env = append(os.Environ(),
		streamReplayChildEnv+"=1",
		streamReplayChildModeEnv+"="+mode,
		streamReplayChildCaseEnv+"="+caseID)
	outR, outW, err := os.Pipe()
	if err != nil {
		return streamReplayRunResult{err: fmt.Errorf("stream replay pipe: %w", err)}
	}
	cmd.Stdout = outW
	cmd.Stderr = outW
	if err := cmd.Start(); err != nil {
		outW.Close()
		outR.Close()
		return streamReplayRunResult{err: fmt.Errorf("stream replay child start: %w", err)}
	}
	outW.Close()
	linesCh := make(chan string, 8192)
	go func() {
		defer close(linesCh)
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			linesCh <- sc.Text()
		}
	}()
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	var lines []string
	ready := false
	var waitErr error
	haveWait := false
	timedOut := false
	// Setup (grammar load/build in the child) gets its own longer limit;
	// the operation limit starts only at the ready marker (2033-7).
	setupTimer := time.NewTimer(streamReplaySetupLimit)
	defer setupTimer.Stop()
	var opTimer *time.Timer
	var opC <-chan time.Time
	drainCh := linesCh
	openCh := linesCh
	for !haveWait {
		select {
		case line, ok := <-openCh:
			if !ok {
				openCh = nil
				continue
			}
			if strings.HasPrefix(line, streamReplayReadyPrefix) && !ready {
				ready = true
				setupTimer.Stop()
				opTimer = time.NewTimer(timeout)
				opC = opTimer.C
			}
			lines = append(lines, line)
		case err := <-waitCh:
			waitErr, haveWait = err, true
		case <-setupTimer.C:
			timedOut = true
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
		case <-opC:
			timedOut = true
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
		}
	}
	if opTimer != nil {
		opTimer.Stop()
	}
	for line := range drainCh {
		if strings.HasPrefix(line, streamReplayReadyPrefix) {
			ready = true
		}
		lines = append(lines, line)
	}
	outR.Close()
	return streamReplayRunResult{
		output:   strings.Join(lines, "\n") + "\n",
		err:      waitErr,
		ready:    ready,
		timedOut: timedOut,
	}
}

// runStreamReplayTimed runs one timed replay in a child process and requires
// clean exit plus the case's completion marker. The completion recording in
// the parent happens only after this returns (A9-34).
func runStreamReplayTimed(t *testing.T, timeout time.Duration, mode, caseID, marker string) string {
	t.Helper()
	if err := streamReplaySpawnGuard(); err != nil {
		t.Fatal(err)
	}
	res := runStreamReplaySubprocess(timeout, mode, caseID)
	if res.err != nil {
		t.Fatalf("stream replay child mode=%s case=%s failed: %v\noutput:\n%s", mode, caseID, res.err, res.output)
	}
	if !streamReplayOutputHasMarker(res.output, marker) {
		t.Fatalf("stream replay child mode=%s case=%s missing completion marker %q\noutput:\n%s", mode, caseID, marker, res.output)
	}
	return res.output
}

// echoStreamReplayChildLines re-emits the child's CCS* evidence lines on the
// parent's stdout, preserving the assertion inventory a log consumer sees.
func echoStreamReplayChildLines(output string) {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "CCSTREAM") {
			fmt.Println(line)
		}
	}
}

// TestStreamReplayChildProcess is the child-mode entry point. The parent
// re-executes the test binary with -test.run selecting only this test and a
// private GOTREESITTER_STREAM_REPLAY_CHILD* environment; without it this test
// skips. All real work (owning its C parser and trees, every assertion) runs
// here, in this test's own goroutine.
func TestStreamReplayChildProcess(t *testing.T) {
	if os.Getenv(streamReplayChildEnv) == "" {
		t.Skip("stream replay child helper; spawned by the parent replay tests")
	}
	mode := os.Getenv(streamReplayChildModeEnv)
	caseID := os.Getenv(streamReplayChildCaseEnv)
	switch mode {
	case streamReplayModeOK:
		fmt.Printf("%s\n", streamReplaySyntheticMarker(caseID))
	case streamReplayModeNoMarker:
		fmt.Printf("STREAMREPLAYCHILD_NO_MARKER case=%s\n", caseID)
	case streamReplayModeFail:
		t.Fatalf("controlled stream replay failure case=%s", caseID)
	case streamReplayModeBlock:
		fmt.Fprintf(os.Stdout, "%s case=%s\n", streamReplayReadyPrefix, caseID)
		<-make(chan struct{})
	case streamReplayModeSlowReady:
		time.Sleep(3 * time.Second)
		fmt.Println(streamReplayReadyPrefix + " case=" + caseID)
		fmt.Println(streamReplaySyntheticMarker(caseID))
	case streamReplayModeReplay:
		langName, caseName, ok := strings.Cut(caseID, "/")
		if !ok || langName == "" || caseName == "" {
			t.Fatalf("stream replay child case %q, want <language>/<case>", caseID)
		}
		runStreamReplayCaseChild(t, langName, caseName)
	case streamReplayModeCorruption:
		runStreamReplayCorruptionChild(t, caseID)
	default:
		t.Fatalf("unknown stream replay child mode %q case=%s", mode, caseID)
	}
}

func streamReplayCaseSource(t *testing.T, langName, caseName string) []byte {
	t.Helper()
	sample := ccoreManifestSample(t, langName)
	switch caseName {
	case "r4_sample":
		return sample
	case "no_final_newline":
		return bytes.TrimRight(sample, "\r\n")
	case "empty":
		return []byte{}
	default:
		t.Fatalf("unknown stream replay case %q for %s", caseName, langName)
		return nil
	}
}

// runStreamReplayCaseChild is one timed replay, run entirely in the child:
// it creates, configures, parses with and closes its own pinned-C parser and
// trees, then prints the completion marker only after every assertion passes.
func runStreamReplayCaseChild(t *testing.T, langName, caseName string) {
	t.Helper()
	defer bindtest.NormalizeNames(false)
	bindtest.NormalizeNames(langName != "json")

	gl, cl := ccoreLanguages(t, langName)
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}
	streamReplayMarkReady(langName + "/" + caseName)

	src := streamReplayCaseSource(t, langName, caseName)
	cTree := cp.Parse(src, nil)
	if cTree == nil {
		t.Fatalf("%s/%s: pinned C returned nil tree", langName, caseName)
	}
	defer cTree.Close()

	tokens, eof, cLines := extractCLeafStream(t, cTree, src)
	ts := &cReplayTokenSource{tokens: tokens, eof: eof}

	_, freshBefore, incrBefore := bind.RouteCounters()
	parser := g.NewParser(gl)
	tree, err := parser.ParseWithTokenSourceStrict(src, ts)
	if err != nil || tree == nil {
		t.Fatalf("%s/%s: ParseWithTokenSourceStrict failed: tree=%v err=%v", langName, caseName, tree, err)
	}
	defer tree.Release()
	declAfter, freshAfter, incrAfter := bind.RouteCounters()

	if freshAfter-freshBefore != 1 || incrAfter-incrBefore != 0 {
		t.Fatalf("%s/%s: core did not serve stream parse exclusively: freshDelta=%d incrDelta=%d declines=%v",
			langName, caseName, freshAfter-freshBefore, incrAfter-incrBefore, declAfter)
	}
	if ts.nexts == 0 || ts.closes != 1 {
		t.Fatalf("%s/%s: stream calls nexts=%d closes=%d, want >0 and 1", langName, caseName, ts.nexts, ts.closes)
	}

	var goBuf bytes.Buffer
	_, goRows := bind.CompactRecords(tree, &goBuf)
	if goRows == 0 {
		t.Fatalf("%s/%s: returned tree is not backed by internal/ccore (CompactRecords rows=0)", langName, caseName)
	}
	gLines := strings.Split(strings.TrimSuffix(goBuf.String(), "\n"), "\n")

	cDigest := ccoreCDigest(cTree)
	gDigest := ccoreLegacyDigest(tree, gl)
	if gDigest != cDigest {
		t.Fatalf("%s/%s: visible-tree digest differs from pinned C: go=%s c=%s", langName, caseName, gDigest, cDigest)
	}
	if len(src) > 0 {
		fc := ccoreCompareFields(gl, tree.RootNode(), tree, cTree.RootNode())
		if fc.steps == 0 || fc.lookupDiffs != 0 || fc.stepDiffs != 0 {
			t.Fatalf("%s/%s: field parity differs from C: steps=%d lookupDiffs=%d stepDiffs=%d firstLookup=%q firstCursor=%q",
				langName, caseName, fc.steps, fc.lookupDiffs, fc.stepDiffs, fc.firstLookup, fc.firstCursor)
		}
	}

	diffLines, zwCacheStDiffs, suspectedCacheStDiffs, firstDiff := compareStreamSubtreeRecords(gl, cLines, gLines)
	if diffLines != 0 {
		t.Fatalf("%s/%s: subtree records differ from pinned C on %d lines (c=%d go=%d): %s",
			langName, caseName, diffLines, len(cLines), len(gLines), firstDiff)
	}

	fmt.Printf("CCSTREAMREPLAY lang=%s case=%s bytes=%d tokens=%d nexts=%d records=%d zw_cache_st_diffs=%d suspected_cache_st_diffs=%d digest_equal=true records_equal=true\n",
		langName, caseName, len(src), len(tokens), ts.nexts, len(gLines), zwCacheStDiffs, suspectedCacheStDiffs)
	// Completion marker: printed only after the final required assertion.
	fmt.Printf("%s\n", streamReplayReplayMarker(langName, caseName))
}

// runStreamReplayCorruptionChild is one timed corruption check, run entirely
// in the child with its own C parser. The completion marker is printed only
// after both required rejection observations (digest and subtree records).
func runStreamReplayCorruptionChild(t *testing.T, langName string) {
	t.Helper()
	defer bindtest.NormalizeNames(false)
	bindtest.NormalizeNames(langName != "json")

	gl, cl := ccoreLanguages(t, langName)
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}
	streamReplayMarkReady(langName)

	src := ccoreManifestSample(t, langName)
	cTree := cp.Parse(src, nil)
	if cTree == nil {
		t.Fatalf("%s: pinned C returned nil tree", langName)
	}
	defer cTree.Close()

	tokens, eof, cLines := extractCLeafStream(t, cTree, src)
	if len(tokens) < 3 {
		t.Fatalf("%s: need at least 3 tokens to corrupt, got %d", langName, len(tokens))
	}

	corruptIdx := len(tokens) / 2
	origSym := tokens[corruptIdx].Symbol
	var badSym g.Symbol
	for s := g.Symbol(1); uint32(s) < gl.TokenCount; s++ {
		if s != origSym && int(s) < len(gl.SymbolNames) && gl.SymbolNames[s] != "" {
			badSym = s
			break
		}
	}
	if badSym == 0 {
		t.Fatalf("%s: could not find alternate terminal symbol", langName)
	}
	corrupted := append([]g.Token(nil), tokens...)
	corrupted[corruptIdx].Symbol = badSym

	ts := &cReplayTokenSource{tokens: corrupted, eof: eof}
	_, freshBefore, incrBefore := bind.RouteCounters()
	tree, err := g.NewParser(gl).ParseWithTokenSource(src, ts)
	if err != nil || tree == nil {
		t.Fatalf("%s: corrupted stream parse failed: tree=%v err=%v", langName, tree, err)
	}
	defer tree.Release()
	_, freshAfter, incrAfter := bind.RouteCounters()

	if freshAfter-freshBefore != 1 || incrAfter-incrBefore != 0 {
		t.Fatalf("%s: core did not serve corrupted stream: freshDelta=%d incrDelta=%d",
			langName, freshAfter-freshBefore, incrAfter-incrBefore)
	}
	if ts.nexts == 0 || ts.closes != 1 {
		t.Fatalf("%s: corrupted stream calls nexts=%d closes=%d", langName, ts.nexts, ts.closes)
	}

	var goBuf bytes.Buffer
	_, goRows := bind.CompactRecords(tree, &goBuf)
	if goRows == 0 {
		t.Fatalf("%s: corrupted stream tree not backed by core", langName)
	}
	gLines := strings.Split(strings.TrimSuffix(goBuf.String(), "\n"), "\n")

	cDigest := ccoreCDigest(cTree)
	gDigest := ccoreLegacyDigest(tree, gl)
	if gDigest == cDigest {
		t.Fatalf("%s: corrupted token at index %d (%d -> %d) was NOT detected by visible-tree digest (core ignored caller stream?)",
			langName, corruptIdx, origSym, badSym)
	}
	diffLines, _, _, _ := compareStreamSubtreeRecords(gl, cLines, gLines)
	if diffLines == 0 {
		t.Fatalf("%s: corrupted token at index %d (%d -> %d) was NOT detected by subtree-record check",
			langName, corruptIdx, origSym, badSym)
	}
	fmt.Printf("CCSTREAMCORRUPT lang=%s idx=%d orig=%d bad=%d record_diffs=%d detected=true\n",
		langName, corruptIdx, origSym, badSym, diffLines)
	// Completion marker: printed only after both rejection observations.
	fmt.Printf("%s\n", streamReplayCorruptionMarker(langName))
}

func TestCcoreStreamReplayMatchesPinnedC(t *testing.T) {
	if os.Getenv(streamReplayChildEnv) != "" {
		t.Skip("stream replay parent test does not run in child mode")
	}
	langs := []string{"json", "python", "c", "typescript"}
	tracker := newStreamReplayCompletionTracker()
	for _, langName := range langs {
		t.Run(langName, func(t *testing.T) {
			// Warm the grammar in the parent so the cache-on path stays
			// fast; cache-off children still build under the setup limit.
			ccoreLanguages(t, langName)
			for _, caseName := range streamReplayRequiredCases {
				t.Run(caseName, func(t *testing.T) {
					tracker.recordAttempt(langName, caseName)
					caseID := langName + "/" + caseName
					output := runStreamReplayTimed(t, streamReplayTimedOperationLimit, streamReplayModeReplay, caseID, streamReplayReplayMarker(langName, caseName))
					echoStreamReplayChildLines(output)
					// Completion is recorded only here: in the parent, after
					// the child's clean exit and verified completion marker,
					// which the child prints after its final assertion.
					tracker.recordResult(langName, caseName, streamReplayOutcomeCompleted)
				})
			}
			checkedLang := tracker.count(langName)
			ccoreRequirePositive(t, langName, checkedLang)
			if tracker.complete(langName) {
				ccoreCount("TestCcoreStreamReplayMatchesPinnedC", langName, checkedLang)
			} else if tracker.scoped(langName) {
				// Intentionally scoped diagnostic invocation (for example a
				// single-case -run filter): report what actually completed
				// without claiming a complete language verdict.
				fmt.Printf("CCSTREAMREPLAY_SCOPED lang=%s completed=%d missing=%s verdict=incomplete-scoped\n",
					langName, checkedLang, strings.Join(tracker.missing(langName), ","))
				ccoreCount("TestCcoreStreamReplayMatchesPinnedC", langName, checkedLang)
			} else {
				t.Fatalf("stream replay incomplete for %s: completed=%d missing=%s", langName, checkedLang, strings.Join(tracker.missing(langName), ","))
			}
		})
	}
	checkedTotal := tracker.total()
	ccoreRequirePositive(t, "all", checkedTotal)
	ccoreCount("TestCcoreStreamReplayMatchesPinnedC", "all", checkedTotal)
}

func TestCcoreStreamReplayFailsClosedOnCorruptedToken(t *testing.T) {
	if os.Getenv(streamReplayChildEnv) != "" {
		t.Skip("stream replay parent test does not run in child mode")
	}
	langs := []string{"json", "c"}
	tracker := newStreamReplayCompletionTracker()
	for _, langName := range langs {
		t.Run(langName, func(t *testing.T) {
			// Warm the grammar in the parent (see the replay test).
			ccoreLanguages(t, langName)
			output := runStreamReplayTimed(t, streamReplayTimedOperationLimit, streamReplayModeCorruption, langName, streamReplayCorruptionMarker(langName))
			echoStreamReplayChildLines(output)
			// The child's marker is printed only after both required
			// rejection observations succeed (digest differs and subtree
			// records differ); only then is completion recorded.
			tracker.recordCorruption(langName, true, true)
		})
	}
	checked := tracker.corruptionCount()
	ccoreRequirePositive(t, "corrupted", checked)
	ccoreCount("TestCcoreStreamReplayFailsClosedOnCorruptedToken", "corrupted", checked)
}

// --- A9-01 regression: timed replay operations run in a child process. ---

func TestStreamReplayTimeoutOwnsParser(t *testing.T) {
	if os.Getenv(streamReplayChildEnv) != "" {
		t.Skip("parent-side isolation test")
	}
	// Normal completion is observed through the pipe and carries its marker.
	res := runStreamReplaySubprocess(10*time.Second, streamReplayModeOK, "synthetic/ok")
	if res.err != nil {
		t.Fatalf("synthetic-ok child failed: %v\noutput:\n%s", res.err, res.output)
	}
	if !streamReplayOutputHasMarker(res.output, streamReplaySyntheticMarker("synthetic/ok")) {
		t.Fatalf("synthetic-ok child missing completion marker\noutput:\n%s", res.output)
	}
	// A controlled failure propagates instead of being lost in a goroutine.
	res = runStreamReplaySubprocess(10*time.Second, streamReplayModeFail, "synthetic/fail")
	if res.err == nil {
		t.Fatalf("synthetic-fail child unexpectedly succeeded\noutput:\n%s", res.output)
	}
	if !strings.Contains(res.output, "controlled stream replay failure") {
		t.Fatalf("synthetic-fail output lacks the controlled failure\noutput:\n%s", res.output)
	}
	// A child that exits cleanly without completing comparisons must fail
	// parent-side marker verification.
	res = runStreamReplaySubprocess(10*time.Second, streamReplayModeNoMarker, "synthetic/no-marker")
	if res.err != nil {
		t.Fatalf("synthetic-no-marker child errored instead of exiting cleanly: %v\noutput:\n%s", res.err, res.output)
	}
	if streamReplayOutputHasMarker(res.output, streamReplaySyntheticMarker("synthetic/no-marker")) {
		t.Fatalf("synthetic-no-marker child unexpectedly carried a completion marker\noutput:\n%s", res.output)
	}
	// Blocking child: readiness arrives through the pipe (no sleep), the
	// parent cancels, joins the process, and only then proceeds.
	start := time.Now()
	res = runStreamReplaySubprocess(2*time.Second, streamReplayModeBlock, "synthetic/block")
	if !res.ready {
		t.Fatalf("blocked child never signalled readiness through the pipe\noutput:\n%s", res.output)
	}
	if !res.timedOut {
		t.Fatalf("blocked child was not terminated by the timeout: err=%v\noutput:\n%s", res.err, res.output)
	}
	if streamReplayOutputHasMarker(res.output, streamReplaySyntheticMarker("synthetic/block")) {
		t.Fatalf("blocked child carried a completion marker\noutput:\n%s", res.output)
	}
	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Fatalf("blocked child was not joined promptly after termination: %v", elapsed)
	}
	// Slow-ready child (2033-7): setup takes longer than the 2s operation
	// limit, but the operation limit starts only at the ready marker, so
	// the child completes and is not timed out.
	res = runStreamReplaySubprocess(2*time.Second, streamReplayModeSlowReady, "synthetic/slow-ready")
	if res.err != nil || res.timedOut || !res.ready {
		t.Fatalf("slow-ready child: err=%v timedOut=%t ready=%t\noutput:\n%s", res.err, res.timedOut, res.ready, res.output)
	}
	// Parent proceeds cleanly afterwards: a fresh child completes normally.
	res = runStreamReplaySubprocess(10*time.Second, streamReplayModeOK, "synthetic/ok-after-block")
	if res.err != nil || !streamReplayOutputHasMarker(res.output, streamReplaySyntheticMarker("synthetic/ok-after-block")) {
		t.Fatalf("post-block child did not complete: err=%v\noutput:\n%s", res.err, res.output)
	}
	// Child mode must not recursively spawn another child.
	if err := os.Setenv(streamReplayChildEnv, "1"); err != nil {
		t.Fatal(err)
	}
	guardErr := streamReplaySpawnGuard()
	if err := os.Unsetenv(streamReplayChildEnv); err != nil {
		t.Fatal(err)
	}
	if guardErr == nil {
		t.Fatal("stream replay spawn guard allowed spawning from child mode")
	}
}

// --- A9-33 regression: zero-width cache exception requires explicit proof. ---

func streamReplayTestRecord(sym, st int, pad, size, kw, ext, extchg string) string {
	return fmt.Sprintf("d=1 inl=0 sym=%d vis=1 named=1 extra=0 chg=0 miss=0 kw=%s fl=0 fr=0 ext=%s extchg=%s col=0 st=%d pad=%s size=%s la=0 cost=0 n=0", sym, kw, ext, extchg, st, pad, size)
}

func streamReplayTestRoot() string {
	return "d=0 inl=0 sym=1 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0 pad=0,0,0 size=0,0,0 la=0 cost=0 n=2"
}

// streamReplayTestLanguage builds a synthetic grammar: states 1, 2 and 3 share
// lex mode {5}; state 2 has an action for symbol 7 unless present==false.
func streamReplayTestLanguage(sym int, present bool, keywordCapture g.Symbol) *g.Language {
	actionIdx := uint16(0)
	actions := []engine.ParseActionEntry{{}}
	if present {
		actionIdx = 1
		actions = append(actions, engine.ParseActionEntry{Actions: []engine.ParseAction{{Type: engine.ParseActionShift}}})
	}
	row2 := make([]uint16, 10)
	row2[sym] = actionIdx
	return langtables.New(&engine.LanguageFields{
		LexModes: []engine.LexMode{
			{LexState: 0},
			{LexState: 5},
			{LexState: 5},
			{LexState: 5},
		},
		LargeStateCount:     4,
		ParseTable:          [][]uint16{{}, {}, row2, {}},
		ParseActions:        actions,
		KeywordCaptureToken: engine.Symbol(keywordCapture),
		TokenCount:          10,
		SymbolCount:         12,
		StateCount:          4,
	})
}

func TestStreamReplayZeroWidthCacheEvidence(t *testing.T) {
	const sym = 7
	zero := "0,0,0"
	cases := []struct {
		name          string
		glFor         func() *g.Language
		prev, currC   string
		wantDiffs     int
		wantExcused   int
		wantSuspected int
	}{
		{
			name:      "proven valid cache hit",
			glFor:     func() *g.Language { return streamReplayTestLanguage(sym, true, 0) },
			prev:      streamReplayTestRecord(sym, 1, zero, zero, "0", "0", "0"),
			currC:     streamReplayTestRecord(sym, 1, zero, zero, "0", "0", "0"),
			wantDiffs: 0, wantExcused: 1, wantSuspected: 0,
		},
		{
			name:      "previous padded leaf",
			glFor:     func() *g.Language { return streamReplayTestLanguage(sym, true, 0) },
			prev:      streamReplayTestRecord(sym, 1, "5,0,5", zero, "0", "0", "0"),
			currC:     streamReplayTestRecord(sym, 1, zero, zero, "0", "0", "0"),
			wantDiffs: 1, wantExcused: 0, wantSuspected: 1,
		},
		{
			name:      "changed scanner history",
			glFor:     func() *g.Language { return streamReplayTestLanguage(sym, true, 0) },
			prev:      streamReplayTestRecord(sym, 1, zero, zero, "0", "1", "1"),
			currC:     streamReplayTestRecord(sym, 1, zero, zero, "0", "1", "1"),
			wantDiffs: 1, wantExcused: 0, wantSuspected: 1,
		},
		{
			name:      "incorrect prior state",
			glFor:     func() *g.Language { return streamReplayTestLanguage(sym, true, 0) },
			prev:      streamReplayTestRecord(sym, 3, zero, zero, "0", "0", "0"),
			currC:     streamReplayTestRecord(sym, 1, zero, zero, "0", "0", "0"),
			wantDiffs: 1, wantExcused: 0, wantSuspected: 1,
		},
		{
			name:      "absent action",
			glFor:     func() *g.Language { return streamReplayTestLanguage(sym, false, 0) },
			prev:      streamReplayTestRecord(sym, 1, zero, zero, "0", "0", "0"),
			currC:     streamReplayTestRecord(sym, 1, zero, zero, "0", "0", "0"),
			wantDiffs: 1, wantExcused: 0, wantSuspected: 1,
		},
		{
			name:      "inappropriate keyword reuse",
			glFor:     func() *g.Language { return streamReplayTestLanguage(sym, true, g.Symbol(sym)) },
			prev:      streamReplayTestRecord(sym, 1, zero, zero, "1", "0", "0"),
			currC:     streamReplayTestRecord(sym, 1, zero, zero, "1", "0", "0"),
			wantDiffs: 1, wantExcused: 0, wantSuspected: 1,
		},
		{
			name:      "missing evidence",
			glFor:     func() *g.Language { return streamReplayTestLanguage(sym, true, 0) },
			prev:      "d=1 inl=0 sym=7 vis=1 named=1 extra=0 chg=0 miss=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1 pad=0,0,0 size=0,0,0 la=0 cost=0 n=0",
			currC:     streamReplayTestRecord(sym, 1, zero, zero, "0", "0", "0"),
			wantDiffs: 1, wantExcused: 0, wantSuspected: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cLines := []string{streamReplayTestRoot(), tc.prev, tc.currC}
			gCurr := streamReplayTestRecord(sym, 2, zero, zero, "0", "0", "0")
			if strings.Contains(tc.name, "keyword") {
				gCurr = streamReplayTestRecord(sym, 2, zero, zero, "1", "0", "0")
			}
			if strings.Contains(tc.name, "scanner") {
				gCurr = streamReplayTestRecord(sym, 2, zero, zero, "0", "1", "1")
			}
			gLines := []string{streamReplayTestRoot(), tc.prev, gCurr}
			diffs, excused, suspected, first := compareStreamSubtreeRecords(tc.glFor(), cLines, gLines)
			if diffs != tc.wantDiffs || excused != tc.wantExcused || suspected != tc.wantSuspected {
				t.Fatalf("compare: diffs=%d excused=%d suspected=%d want diffs=%d excused=%d suspected=%d first=%q", diffs, excused, suspected, tc.wantDiffs, tc.wantExcused, tc.wantSuspected, first)
			}
			if tc.wantDiffs > 0 && first == "" {
				t.Fatal("structural difference reported without a first-difference diagnostic")
			}
		})
	}
}

// --- A9-34 regression: only verified completed comparisons are counted. ---

func TestStreamReplayCompletionAccounting(t *testing.T) {
	tr := newStreamReplayCompletionTracker()
	if tr.count("json") != 0 || tr.total() != 0 || tr.complete("json") {
		t.Fatalf("empty tracker claims coverage: count=%d total=%d complete=%v", tr.count("json"), tr.total(), tr.complete("json"))
	}
	if got := tr.missing("json"); len(got) != len(streamReplayRequiredCases) {
		t.Fatalf("empty tracker missing=%v, want all %d fixtures", got, len(streamReplayRequiredCases))
	}
	// Filtered, skipped, failed and marker-less children contribute zero.
	tr.recordResult("json", "r4_sample", streamReplayOutcomeFiltered)
	tr.recordResult("json", "empty", streamReplayOutcomeSkipped)
	tr.recordResult("json", "no_final_newline", streamReplayOutcomeFailed)
	tr.recordResult("json", "r4_sample", streamReplayOutcomeMissingMarker)
	if tr.count("json") != 0 || tr.total() != 0 {
		t.Fatalf("non-completed results counted: count=%d total=%d", tr.count("json"), tr.total())
	}
	tr.recordAttempt("json", "r4_sample")
	if tr.count("json") != 0 {
		t.Fatalf("attempt alone counted as completion: count=%d", tr.count("json"))
	}
	if !tr.scoped("json") {
		t.Fatal("single-case attempt was not recognised as a scoped diagnostic invocation")
	}
	// One verified completion: count follows successes, verdict stays partial.
	if !tr.recordResult("json", "r4_sample", streamReplayOutcomeCompleted) {
		t.Fatal("verified completion was not recorded")
	}
	if tr.count("json") != 1 || tr.total() != 1 || tr.complete("json") {
		t.Fatalf("after one completion: count=%d total=%d complete=%v", tr.count("json"), tr.total(), tr.complete("json"))
	}
	if got := tr.missing("json"); len(got) != 2 {
		t.Fatalf("after one completion missing=%v, want 2", got)
	}
	// Duplicate completion of the same fixture must not double-count.
	if tr.recordResult("json", "r4_sample", streamReplayOutcomeCompleted) {
		t.Fatal("duplicate completion was counted twice")
	}
	tr.recordAttempt("json", "no_final_newline")
	tr.recordAttempt("json", "empty")
	tr.recordResult("json", "no_final_newline", streamReplayOutcomeCompleted)
	tr.recordResult("json", "empty", streamReplayOutcomeCompleted)
	if tr.count("json") != 3 || tr.total() != 3 || !tr.complete("json") || tr.scoped("json") {
		t.Fatalf("complete set: count=%d total=%d complete=%v scoped=%v missing=%v", tr.count("json"), tr.total(), tr.complete("json"), tr.scoped("json"), tr.missing("json"))
	}
	if got := tr.missing("json"); len(got) != 0 {
		t.Fatalf("complete set missing=%v, want none", got)
	}
	// Corruption completion requires both rejection observations.
	tr2 := newStreamReplayCompletionTracker()
	tr2.recordCorruption("json", true, false)
	tr2.recordCorruption("c", false, true)
	tr2.recordCorruption("python", false, false)
	if tr2.corruptionCount() != 0 {
		t.Fatalf("partial corruption observations counted: %d", tr2.corruptionCount())
	}
	if !tr2.recordCorruption("json", true, true) || tr2.corruptionCount() != 1 {
		t.Fatalf("both corruption observations not counted: %d", tr2.corruptionCount())
	}
	if tr2.recordCorruption("json", true, true) || tr2.corruptionCount() != 1 {
		t.Fatalf("duplicate corruption completion counted twice: %d", tr2.corruptionCount())
	}
}
