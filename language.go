// Package gotreesitter implements a pure Go tree-sitter runtime.
//
// This file defines the core data structures that mirror tree-sitter's
// TSLanguage C struct and related types. They form the foundation on
// which the lexer, parser, query engine, and syntax tree are built.
package gotreesitter

import (
	"fmt"
	"slices"
	"sync"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/lexrun"
)

// Symbol is a grammar symbol ID (terminal or nonterminal).
type Symbol uint16

// StateID is a parser state index. uint32 supports grammars with >65K states
// (e.g. COBOL with 67K states from 1071 rules).
type StateID uint32

// FieldID is a named field index.
type FieldID uint16

// ParseActionType identifies the kind of parse action.
type ParseActionType uint8

const (
	ParseActionShift ParseActionType = iota
	ParseActionReduce
	ParseActionAccept
	ParseActionRecover
)

const (
	// RuntimeLanguageVersion is the maximum tree-sitter language version this
	// runtime is known to support.
	RuntimeLanguageVersion uint32 = 15
	// MinCompatibleLanguageVersion is the minimum accepted language version.
	MinCompatibleLanguageVersion uint32 = 13
)

// ParseAction is a single parser action from the parse table.
type ParseAction struct {
	Type              ParseActionType
	State             StateID // target state (shift/recover)
	Symbol            Symbol  // reduced symbol (reduce)
	ChildCount        uint8   // children consumed (reduce)
	DynamicPrecedence int16   // precedence (reduce)
	ProductionID      uint16  // which production (reduce)
	Extra             bool    // is this an extra token (shift)
	ExtraChain        bool    // does this shift enter a nonterminal extra chain
	Repetition        bool    // is this a repetition (shift)
}

// ParseActionEntry is a group of actions for a (state, symbol) pair.
type ParseActionEntry struct {
	Reusable bool
	Actions  []ParseAction
}

// LexState is one state in the table-driven lexer DFA.
type LexState struct {
	AcceptToken    Symbol // 0 unless this state accepts a non-end token
	AcceptPriority int16  // lower = higher priority (0 for ts2go blobs = longest-match)
	Skip           bool   // true if accepted chars are whitespace
	AcceptEOF      bool   // true if this state accepts the end token at end of input
	Default        int    // default next state (-1 if none)
	EOF            int    // state on EOF (-1 if none)
	Transitions    []LexTransition
}

// LexerStateAcceptsEndBeforeEOF reports whether a main lexer state accepts
// builtin end unconditionally.
func (l *Language) LexerStateAcceptsEndBeforeEOF(index int) bool {
	return l != nil && uint(index) < uint(len(l.lexerEndStates)) && l.lexerEndStates[index]
}

// SetLexerEndStates sets unconditional builtin end acceptance for the given
// main lexer states. Call it before the language is used to parse.
func (l *Language) SetLexerEndStates(indices []uint32) error {
	if len(indices) == 0 {
		l.lexerEndStates = nil
		return nil
	}
	marked := make([]bool, len(l.LexStates))
	for _, index := range indices {
		if uint64(index) >= uint64(len(l.LexStates)) {
			return fmt.Errorf("lexer end state %d outside LexStates", index)
		}
		state := &l.LexStates[index]
		if state.AcceptToken != 0 || state.Skip || state.AcceptEOF || marked[index] {
			return fmt.Errorf("lexer end state %d already has an acceptance", index)
		}
		marked[index] = true
	}
	l.lexerEndStates = marked
	return nil
}

// LexTransition maps a character range to a next state.
type LexTransition struct {
	Lo, Hi    rune // inclusive character range
	NextState int
	// Skip mirrors tree-sitter's SKIP(state): consume the matched rune
	// and continue lexing while resetting token start.
	Skip bool
}

// LexMode maps a parser state to its lexer configuration.
type LexMode struct {
	LexState                  uint16
	ExternalLexState          uint16
	ReservedWordSetID         uint16
	AfterWhitespaceLexState   uint16 // DFA start state to use after whitespace (0 = same as LexState)
	LexStateID                uint32 // widened DFA start state for grammargen tables with >64K lexer states
	AfterWhitespaceLexStateID uint32
}

// LexStateIndex returns the DFA start state for this lex mode. Older grammar
// blobs only populate the uint16 LexState field; grammargen-generated tables
// can populate LexStateID when the DFA table exceeds 64K states.
func (m LexMode) LexStateIndex() uint32 {
	if m.LexStateID != 0 {
		return m.LexStateID
	}
	if m.LexState == ^uint16(0) {
		return ^uint32(0)
	}
	return uint32(m.LexState)
}

// AfterWhitespaceLexStateIndex returns the alternate DFA start state used
// after whitespace, or zero when the primary lex state should be used.
func (m LexMode) AfterWhitespaceLexStateIndex() uint32 {
	if m.AfterWhitespaceLexStateID != 0 {
		return m.AfterWhitespaceLexStateID
	}
	if m.AfterWhitespaceLexState == ^uint16(0) {
		return ^uint32(0)
	}
	return uint32(m.AfterWhitespaceLexState)
}

func (m *LexMode) SetLexStateIndex(idx uint32) {
	if m == nil {
		return
	}
	m.LexStateID = idx
	if idx == ^uint32(0) {
		m.LexState = ^uint16(0)
		return
	}
	m.LexState = uint16(idx)
}

func (m *LexMode) SetAfterWhitespaceLexStateIndex(idx uint32) {
	if m == nil {
		return
	}
	m.AfterWhitespaceLexStateID = idx
	if idx == ^uint32(0) {
		m.AfterWhitespaceLexState = ^uint16(0)
		return
	}
	m.AfterWhitespaceLexState = uint16(idx)
}

// LanguageMetadata holds the grammar's semantic version (ABI 15+).
type LanguageMetadata struct {
	MajorVersion uint8
	MinorVersion uint8
	PatchVersion uint8
}

// SymbolMetadata holds display information about a symbol.
type SymbolMetadata struct {
	Name               string
	Visible            bool
	Named              bool
	Supertype          bool
	GeneratedRepeatAux bool
}

// FieldMapEntry maps a child index to a field name.
type FieldMapEntry struct {
	FieldID    FieldID
	ChildIndex uint8
	Inherited  bool
}

// ProductionSignature records the raw RHS symbols for a grammar production.
// It is generated by grammargen, where the normalized grammar still has RHS
// structure. Legacy ts2go blobs leave this empty.
type ProductionSignature struct {
	LHS          Symbol
	ProductionID uint16
	RHS          []Symbol
}

// ExternalScanner is the interface for language-specific external scanners.
// Languages like Python and JavaScript need these for indent tracking,
// template literals, regex vs division, etc.
//
// The value returned by Create must be accepted by Destroy/Serialize/
// Deserialize/Scan for that scanner implementation. Most scanners use a
// concrete payload pointer type and will panic on mismatched payload types.
type ExternalScanner interface {
	Create() any
	Destroy(payload any)
	Serialize(payload any, buf []byte) int
	Deserialize(payload any, buf []byte)
	Scan(payload any, lexer *ExternalLexer, validSymbols []bool) bool
}

// Language holds all data needed to parse a specific language.
// It mirrors tree-sitter's TSLanguage C struct, translated into
// idiomatic Go types with slice-based tables instead of raw pointers.
type Language struct {
	Name string
	// GeneratedByGrammargen is true for languages assembled by grammargen at
	// runtime rather than decoded from a checked-in ts2go blob.
	GeneratedByGrammargen bool

	// LanguageVersion is the tree-sitter language ABI version.
	// A value of 0 means "unknown/unspecified" and is treated as compatible.
	LanguageVersion uint32

	// Counts
	SymbolCount        uint32
	TokenCount         uint32
	ExternalTokenCount uint32
	StateCount         uint32
	LargeStateCount    uint32
	FieldCount         uint32
	ProductionIDCount  uint32

	// Symbol metadata
	SymbolNames    []string
	SymbolMetadata []SymbolMetadata
	FieldNames     []string // index 0 is ""

	// Parse tables
	ParseTable         [][]uint16 // dense: [state][symbol] -> action index
	SmallParseTable    []uint16   // compressed sparse table
	SmallParseTableMap []uint32   // state -> offset into SmallParseTable
	ParseActions       []ParseActionEntry
	// LargeStateGotos stores nonterminal GOTO targets that do not fit in the
	// uint16 parse-table cells used by tree-sitter C tables. Keys are
	// uint64(state)<<32 | uint64(symbol). Terminal actions must never live here.
	//
	// This is the only exported map field on Language, which matters for blob
	// serialization: gob's map codec iterates via reflect's randomized
	// MapRange, so blob encoders never gob-encode this field directly when
	// it's non-empty (today, only c_sharp populates it). See
	// large_state_gotos_trailer.go for the deterministic encode/decode path.
	LargeStateGotos map[uint64]StateID

	// Lex tables
	LexModes            []LexMode
	LexStates           []LexState // main lexer DFA
	KeywordLexStates    []LexState // keyword lexer DFA (optional)
	KeywordCaptureToken Symbol
	// LayoutFallbackLexState is an optional broad DFA start state used only in
	// layout-entry parser states. It lets the runtime avoid skipping over
	// zero-width external layout markers before the layout scanner fires.
	LayoutFallbackLexState    uint16
	HasLayoutFallbackLexState bool

	// Field mapping
	FieldMapSlices  [][2]uint16 // [production_id] -> (index, length)
	FieldMapEntries []FieldMapEntry

	// Alias sequences
	AliasSequences [][]Symbol // [production_id][child_index] -> alias symbol

	// ProductionSignatures records LHS/RHS shape for grammargen productions.
	// It is separate from ProductionID because ProductionID is deliberately
	// compacted by field/alias pattern and is not a unique RHS identity.
	ProductionSignatures []ProductionSignature

	// Primary state IDs (for table dedup)
	PrimaryStateIDs []StateID

	// ABI 15: Reserved words — flat array indexed by
	// (reserved_word_set_id * MaxReservedWordSetSize + i), terminated by 0.
	ReservedWords          []Symbol
	MaxReservedWordSetSize uint16

	// ABI 15: Supertype hierarchy
	SupertypeSymbols    []Symbol
	SupertypeMapSlices  [][2]uint16 // [supertype_symbol] -> (index, length)
	SupertypeMapEntries []Symbol

	// HiddenChoicePassthroughSymbols marks generated hidden nonterminals whose
	// productions are only neutral single-symbol pass-throughs.
	HiddenChoicePassthroughSymbols []bool

	// ABI 15: Grammar semantic version
	Metadata LanguageMetadata

	// External scanner (nil if not needed)
	ExternalScanner ExternalScanner
	ExternalSymbols []Symbol // external token index -> symbol
	// grammarBlobSHA256 identifies the exact compressed grammar bytes that
	// produced this Language. Keep it private so blob encoding stays stable.
	grammarBlobSHA256      [32]byte
	grammarBlobSHA256Valid bool
	// ccoreCertState caches whether the blob has a certificate of the generated
	// list: 0 not yet asked, 1 no, 2 yes. It is read and written atomically.
	ccoreCertState uint32
	// blobInfo records the version header LoadLanguage found (or did not
	// find) on the blob that produced this Language. See BlobInfo and
	// LanguageBlobInfo in language_blob_version_header.go.
	blobInfo LanguageBlobInfo
	// Versioned lexer metadata, kept outside LexState and the gob payload.
	lexerEndStates []bool
	// ImmediateTokens is a bitmask of symbol IDs that are token.immediate() tokens.
	// When the lexer matches one of these after consuming whitespace, the match
	// should be rejected — immediate tokens must match at the original position.
	// nil means no immediate tokens (common for ts2go grammars).
	ImmediateTokens []bool
	// ZeroWidthTokens is a bitmask of symbol IDs whose DFA terminal pattern can
	// intentionally match empty input. nil means this information is unavailable,
	// which preserves historical lexer behavior for ts2go blobs.
	ZeroWidthTokens []bool

	// ExternalLexStates maps external lex state IDs (from LexMode.ExternalLexState)
	// to a boolean slice indicating which external tokens are valid. Row 0 is
	// always all-false (no external tokens valid). When non-nil, this table is
	// used instead of parse-action-table probing to compute validSymbols for the
	// external scanner, matching C tree-sitter's ts_external_scanner_states.
	ExternalLexStates [][]bool

	// InitialState is the parser's start state. In tree-sitter grammars
	// this is always 1 (state 0 is reserved for error recovery). For
	// hand-built grammars it defaults to 0.
	InitialState StateID

	// Lazily-built lookup maps for O(1) name resolution.
	symbolNameMap            map[string]Symbol
	symbolNameNamedMap       map[symbolNameNamedKey]Symbol
	visibleSymbolNameMap     map[symbolNameNamedKey]Symbol
	tokenSymbolNameMap       map[string][]Symbol
	publicSymbolMap          []Symbol // internal symbol → canonical public symbol
	publicNamedSymbolMap     []Symbol // internal symbol -> canonical public named symbol
	publicAnonymousSymbolMap []Symbol // internal symbol -> canonical public anonymous symbol
	fieldNameMap             map[string]FieldID

	supertypeBits       []uint32          // symbol -> provenance mask bit; 0 when not a supertype
	queryNamedSymbolMap map[string]Symbol // query node type -> canonical named symbol (visible or supertype)

	symbolMapOnce sync.Once
	fieldMapOnce  sync.Once

	// ASCII fast-path for the lexer DFA. lexAsciiTable[stateID][byte] encodes
	// the result of the transition scan for ASCII input (bytes 0x00–0x7F).
	// Bit 31 set = skip transition; bits 30–0 = next state (0x7FFF_FFFF = no match).
	lexAsciiTable        [][128]int32
	lexAsciiOnce         sync.Once
	keywordLexAsciiTable [][128]int32
	keywordLexAsciiOnce  sync.Once
	lexModeStarts        []lexModeStart
	lexModeStartOnce     sync.Once
	keywordPrefilter     keywordLexPrefilter
	keywordPrefilterOnce sync.Once

	// ccoreTables is protected by ccoreTablesMu. The owner check prevents
	// use of wrappers belonging to a different Language.
	ccoreTables *ccoreLanguageTables

	// parserDerivedOnce memoizes the per-language parser tables used by
	// Parser.lookupActionIndex / lookupGoto.
	parserDerivedOnce sync.Once
	parserDerived     *parserDerivedTables

	// NonTerminalAliasMap mirrors tree-sitter C's ts_non_terminal_alias_map.
	// Rows are indexed by nonterminal symbol and contain aliases that require
	// preserving the wrapper during alias-bearing reductions.
	NonTerminalAliasMap [][]Symbol
}

type symbolNameNamedKey struct {
	name  string
	named bool
}

type keywordLexPrefilter struct {
	allowAll bool
	hasAny   bool
	first    [4]uint64
	lengths  [4]uint64
}

type lexModeStart struct {
	lexState                uint32
	afterWhitespaceLexState uint32
}

const lexAsciiNoMatch = lexrun.NoMatch
const lexAsciiSkipBit = lexrun.SkipBit // bit 31

// LexAsciiTable returns the pre-built ASCII fast-path transition table for the
// main lexer DFA. The table is built once per Language. Entry format:
//
//	bit 31 set  → skip transition (consume and reset token start)
//	bits 0-30   → next state ID (lexAsciiNoMatch if no transition)
func (l *Language) LexAsciiTable() [][128]int32 {
	if l == nil {
		return nil
	}
	l.lexAsciiOnce.Do(func() {
		l.lexAsciiTable = buildLexAsciiTable(l.LexStates)
	})
	return l.lexAsciiTable
}

// KeywordLexAsciiTable returns the ASCII fast-path table for the keyword lexer DFA.
func (l *Language) KeywordLexAsciiTable() [][128]int32 {
	if l == nil || len(l.KeywordLexStates) == 0 {
		return nil
	}
	l.keywordLexAsciiOnce.Do(func() {
		l.keywordLexAsciiTable = buildLexAsciiTable(l.KeywordLexStates)
	})
	return l.keywordLexAsciiTable
}

func (l *Language) keywordLexCouldMatch(source []byte, start, end int) bool {
	if l == nil || len(l.KeywordLexStates) == 0 {
		return true
	}
	l.keywordPrefilterOnce.Do(func() {
		l.keywordPrefilter = l.buildKeywordLexPrefilter()
	})
	filter := l.keywordPrefilter
	if filter.allowAll {
		return true
	}
	if !filter.hasAny || start < 0 || end <= start || end > len(source) {
		return false
	}
	n := end - start
	if n >= 256 {
		return false
	}
	if filter.lengths[n/64]&(uint64(1)<<uint(n%64)) == 0 {
		return false
	}
	first := source[start]
	return filter.first[first/64]&(uint64(1)<<uint(first%64)) != 0
}

func (l *Language) buildKeywordLexPrefilter() keywordLexPrefilter {
	if l == nil || len(l.KeywordLexStates) == 0 {
		return keywordLexPrefilter{allowAll: true}
	}
	// Derive the first-character and accepted-length sets directly from the
	// keyword lex DFA rather than from symbol names. Keyword literals are not
	// always equal to their symbol names (e.g. bass maps the literal "_" to the
	// "ignore" symbol), so a name-based prefilter would wrongly reject the
	// literal and block keyword promotion. The keyword DFA, which actually
	// recognizes the literals, is the authoritative source.
	//
	// The DFA always starts at state 0 (see lexKeywordSource). We BFS by depth:
	// the byte ranges leaving state 0 give the valid first characters, and the
	// depth at which any accept state is reached gives a valid length. If the
	// DFA uses constructs we cannot bound conservatively (default transitions,
	// non-ASCII ranges), fall back to allowAll so we never produce a false
	// negative.
	states := l.KeywordLexStates
	const maxLen = 255
	var filter keywordLexPrefilter

	type frame struct {
		state int
		depth int
	}
	visited := make(map[frame]bool)
	queue := []frame{{state: 0, depth: 0}}
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if f.state < 0 || f.state >= len(states) {
			return keywordLexPrefilter{allowAll: true}
		}
		if visited[f] {
			continue
		}
		visited[f] = true
		if f.depth > maxLen {
			return keywordLexPrefilter{allowAll: true}
		}

		st := states[f.state]
		if st.AcceptToken != 0 && f.depth > 0 {
			filter.hasAny = true
			filter.lengths[f.depth/64] |= uint64(1) << uint(f.depth%64)
		}
		// A default transition can be taken by any byte, which would make the
		// first-character set unbounded; bail out conservatively.
		if st.Default >= 0 {
			return keywordLexPrefilter{allowAll: true}
		}
		for _, tr := range st.Transitions {
			if tr.NextState < 0 {
				continue
			}
			if tr.Lo < 0 || tr.Hi > 0x7F || tr.Hi < tr.Lo {
				// Non-ASCII (or malformed) ranges cannot be represented in the
				// 256-bit first set without risking a false negative.
				return keywordLexPrefilter{allowAll: true}
			}
			if f.depth == 0 {
				for c := tr.Lo; c <= tr.Hi; c++ {
					filter.first[c/64] |= uint64(1) << uint(c%64)
				}
			}
			queue = append(queue, frame{state: tr.NextState, depth: f.depth + 1})
		}
	}
	if !filter.hasAny {
		return keywordLexPrefilter{allowAll: true}
	}
	return filter
}

func (l *Language) LexModeStarts() []lexModeStart {
	if l == nil || len(l.LexModes) == 0 {
		return nil
	}
	l.lexModeStartOnce.Do(func() {
		starts := make([]lexModeStart, len(l.LexModes))
		for i, mode := range l.LexModes {
			starts[i] = lexModeStart{
				lexState:                mode.LexStateIndex(),
				afterWhitespaceLexState: mode.AfterWhitespaceLexStateIndex(),
			}
		}
		l.lexModeStarts = starts
	})
	return l.lexModeStarts
}

func buildLexAsciiTable(states []LexState) [][128]int32 {
	tbl := make([][128]int32, len(states))
	for si := range states {
		row := &tbl[si]
		for c := 0; c < 128; c++ {
			row[c] = lexAsciiNoMatch
		}
		remaining := 128
		for ti := range states[si].Transitions {
			if remaining == 0 {
				break
			}
			tr := &states[si].Transitions[ti]
			if tr.Hi < 0 || tr.Lo >= 128 {
				continue
			}
			lo := tr.Lo
			if lo < 0 {
				lo = 0
			}
			hi := tr.Hi
			if hi > 127 {
				hi = 127
			}
			v := int32(tr.NextState)
			if tr.Skip {
				v |= lexAsciiSkipBit
			}
			for c := int(lo); c <= int(hi); c++ {
				if row[c] == lexAsciiNoMatch {
					row[c] = v
					remaining--
				}
			}
		}
	}
	return tbl
}

// Version returns the tree-sitter language ABI version.
func (l *Language) Version() uint32 {
	if l == nil {
		return 0
	}
	return l.LanguageVersion
}

// GrammarBlobSHA256 returns the exact compressed grammar blob identity: the
// SHA-256 of the bytes LoadLanguage was called with. It is the mechanism for
// pinning a grammar: a consumer that needs a specific blob's exact behavior
// (rather than "whichever blob this build happens to embed") should record
// this hash alongside the release it certified against and compare it after
// every embed/vendor update, so a silent grammar swap — same file name,
// different bytes — fails a check instead of changing behavior unnoticed.
// See also BlobInfo for the blob's declared generator and version metadata,
// which is a weaker, informational signal: two different blobs can carry the
// same declared version, but never the same SHA-256.
func (l *Language) GrammarBlobSHA256() ([32]byte, bool) {
	if l == nil || !l.grammarBlobSHA256Valid {
		return [32]byte{}, false
	}
	return l.grammarBlobSHA256, true
}

// BlobInfo returns the version metadata LoadLanguage recorded when it loaded
// this Language. The zero value (HasHeader == false) means either the blob
// predates the version header, came from a producer that does not write one,
// or this Language was never loaded through LoadLanguage at all (e.g. a
// static ts2go source-generated Language, or an in-memory grammargen
// Language that was never round-tripped through a blob). LoadLanguage still
// loads a headerless blob for compatibility; callers that want a stronger
// guarantee can check HasHeader and warn or reject.
func (l *Language) BlobInfo() LanguageBlobInfo {
	if l == nil {
		return LanguageBlobInfo{}
	}
	return l.blobInfo
}

// CompatibleWithRuntime reports whether this language can be parsed by the
// current runtime version. Unspecified versions (0) are treated as compatible.
func (l *Language) CompatibleWithRuntime() bool {
	v := l.Version()
	if v == 0 {
		return true
	}
	return v >= MinCompatibleLanguageVersion && v <= RuntimeLanguageVersion
}

// Size returns an approximate number of bytes retained by the decoded language
// tables and lazily-built lookup caches. It is intended for diagnostics and
// cache policy decisions, not as an exact Go heap accounting API.
func (l *Language) Size() int64 {
	if l == nil {
		return 0
	}
	size := int64(unsafe.Sizeof(*l))
	size += languageStringBytes(l.Name)
	size += languageStringsSize(l.SymbolNames)
	size += languageSliceSize(l.SymbolMetadata)
	size += languageStringsSize(l.FieldNames)
	size += languageTable2DUint16Size(l.ParseTable)
	size += languageSliceSize(l.SmallParseTable)
	size += languageSliceSize(l.SmallParseTableMap)
	size += languageParseActionsSize(l.ParseActions)
	size += languageStateIDMapSize(l.LargeStateGotos)
	size += languageLexStatesSize(l.LexStates)
	size += languageSliceSize(l.lexerEndStates)
	size += languageLexStatesSize(l.KeywordLexStates)
	size += languageSliceSize(l.LexModes)
	size += languageSliceSize(l.FieldMapSlices)
	size += languageSliceSize(l.FieldMapEntries)
	size += languageSymbolTable2DSize(l.AliasSequences)
	size += languageSymbolTable2DSize(l.NonTerminalAliasMap)
	size += languageSliceSize(l.PrimaryStateIDs)
	size += languageSliceSize(l.ReservedWords)
	size += languageSliceSize(l.SupertypeSymbols)
	size += languageSliceSize(l.SupertypeMapSlices)
	size += languageSliceSize(l.SupertypeMapEntries)
	size += languageSliceSize(l.ExternalSymbols)
	size += languageSliceSize(l.ImmediateTokens)
	size += languageSliceSize(l.ZeroWidthTokens)
	size += languageBoolTable2DSize(l.ExternalLexStates)
	size += languageSymbolMapSize(l.symbolNameMap)
	size += languageSymbolNamedMapSize(l.symbolNameNamedMap)
	size += languageSymbolNamedMapSize(l.visibleSymbolNameMap)
	size += languageTokenSymbolMapSize(l.tokenSymbolNameMap)
	size += languageSliceSize(l.publicSymbolMap)
	size += languageSliceSize(l.publicNamedSymbolMap)
	size += languageSliceSize(l.publicAnonymousSymbolMap)
	size += languageFieldMapSize(l.fieldNameMap)
	size += languageSliceSize(l.lexAsciiTable)
	size += languageSliceSize(l.keywordLexAsciiTable)
	size += languageSliceSize(l.lexModeStarts)
	return size
}

func languageStringBytes(s string) int64 {
	return int64(len(s))
}

func languageSliceSize[T any](s []T) int64 {
	var zero T
	return int64(cap(s)) * int64(unsafe.Sizeof(zero))
}

func languageStringsSize(ss []string) int64 {
	size := languageSliceSize(ss)
	for _, s := range ss {
		size += languageStringBytes(s)
	}
	return size
}

func languageTable2DUint16Size(table [][]uint16) int64 {
	size := languageSliceSize(table)
	for _, row := range table {
		size += languageSliceSize(row)
	}
	return size
}

func languageSymbolTable2DSize(table [][]Symbol) int64 {
	size := languageSliceSize(table)
	for _, row := range table {
		size += languageSliceSize(row)
	}
	return size
}

func languageBoolTable2DSize(table [][]bool) int64 {
	size := languageSliceSize(table)
	for _, row := range table {
		size += languageSliceSize(row)
	}
	return size
}

func languageParseActionsSize(actions []ParseActionEntry) int64 {
	size := languageSliceSize(actions)
	for _, entry := range actions {
		size += languageSliceSize(entry.Actions)
	}
	return size
}

func languageStateIDMapSize(m map[uint64]StateID) int64 {
	return int64(len(m)) * int64(unsafe.Sizeof(uint64(0))+unsafe.Sizeof(StateID(0)))
}

func languageLexStatesSize(states []LexState) int64 {
	size := languageSliceSize(states)
	for _, state := range states {
		size += languageSliceSize(state.Transitions)
	}
	return size
}

func languageSymbolMapSize(m map[string]Symbol) int64 {
	size := int64(0)
	for k := range m {
		size += languageStringBytes(k) + int64(unsafe.Sizeof(Symbol(0)))
	}
	return size
}

func languageSymbolNamedMapSize(m map[symbolNameNamedKey]Symbol) int64 {
	size := int64(0)
	for k := range m {
		size += languageStringBytes(k.name) + int64(unsafe.Sizeof(k.named)) + int64(unsafe.Sizeof(Symbol(0)))
	}
	return size
}

func languageTokenSymbolMapSize(m map[string][]Symbol) int64 {
	size := int64(0)
	for k, syms := range m {
		size += languageStringBytes(k) + languageSliceSize(syms)
	}
	return size
}

func languageFieldMapSize(m map[string]FieldID) int64 {
	size := int64(0)
	for k := range m {
		size += languageStringBytes(k) + int64(unsafe.Sizeof(FieldID(0)))
	}
	return size
}

// SymbolByName returns the symbol ID for a given name, or (0, false) if not found.
// The "_" wildcard returns (0, true) as a special case.
// Builds an internal map on first call for O(1) subsequent lookups.
func (l *Language) SymbolByName(name string) (Symbol, bool) {
	if name == "_" {
		return 0, true
	}
	l.buildSymbolMaps()
	sym, ok := l.symbolNameMap[name]
	return sym, ok
}

func (l *Language) symbolByNameAndNamed(name string, named bool) (Symbol, bool) {
	if name == "_" {
		return 0, true
	}
	l.buildSymbolMaps()
	sym, ok := l.symbolNameNamedMap[symbolNameNamedKey{name: name, named: named}]
	return sym, ok
}

func (l *Language) visibleSymbolByNameAndNamed(name string, named bool) (Symbol, bool) {
	if name == "_" {
		return 0, true
	}
	l.buildSymbolMaps()
	sym, ok := l.visibleSymbolNameMap[symbolNameNamedKey{name: name, named: named}]
	return sym, ok
}

func (l *Language) symbolByNamePreferNamed(name string) (Symbol, bool) {
	if sym, ok := l.symbolByNameAndNamed(name, true); ok {
		return sym, true
	}
	return l.SymbolByName(name)
}

// TokenSymbolsByName returns all terminal token symbols whose display name
// matches name. The returned symbols are in grammar order.
func (l *Language) TokenSymbolsByName(name string) []Symbol {
	l.buildSymbolMaps()
	return l.tokenSymbolNameMap[name]
}

// PublicSymbol maps an internal symbol to its canonical public form.
// Multiple internal symbols may share the same visible name (e.g.
// HTML's _start_tag_name and _end_tag_name both display as "tag_name").
// PublicSymbol returns the first symbol with that name, matching what
// SymbolByName returns. This ensures query patterns compiled with
// SymbolByName match nodes regardless of which alias produced them.
func (l *Language) PublicSymbol(sym Symbol) Symbol {
	if l == nil {
		return sym
	}
	l.buildSymbolMaps()
	if int(sym) < len(l.publicSymbolMap) {
		return l.publicSymbolMap[sym]
	}
	return sym
}

// PublicSymbolForNamedness maps an internal symbol to the canonical public
// symbol with the same display name and requested namedness. This lets query
// matching distinguish named nodes from anonymous tokens that share text.
func (l *Language) PublicSymbolForNamedness(sym Symbol, named bool) Symbol {
	if l == nil {
		return sym
	}
	l.buildSymbolMaps()
	idx := int(sym)
	if idx < 0 || idx >= len(l.SymbolNames) {
		return sym
	}
	if named {
		if idx < len(l.publicNamedSymbolMap) {
			return l.publicNamedSymbolMap[idx]
		}
		return sym
	}
	if idx < len(l.publicAnonymousSymbolMap) {
		return l.publicAnonymousSymbolMap[idx]
	}
	return sym
}

func (l *Language) buildSymbolMaps() {
	l.symbolMapOnce.Do(func() {
		l.buildSupertypeBits()
		l.symbolNameMap = make(map[string]Symbol, len(l.SymbolNames))
		l.symbolNameNamedMap = make(map[symbolNameNamedKey]Symbol, len(l.SymbolNames))
		l.queryNamedSymbolMap = make(map[string]Symbol, len(l.SymbolNames))
		l.visibleSymbolNameMap = make(map[symbolNameNamedKey]Symbol, len(l.SymbolNames))
		l.tokenSymbolNameMap = make(map[string][]Symbol)
		l.publicSymbolMap = make([]Symbol, len(l.SymbolNames))
		l.publicNamedSymbolMap = make([]Symbol, len(l.SymbolNames))
		l.publicAnonymousSymbolMap = make([]Symbol, len(l.SymbolNames))

		tokenCount := int(l.TokenCount)
		if tokenCount > len(l.SymbolNames) {
			tokenCount = len(l.SymbolNames)
		}

		for i, sn := range l.SymbolNames {
			sym := Symbol(i)
			if sn == "" {
				l.publicSymbolMap[i] = sym
				l.publicNamedSymbolMap[i] = sym
				l.publicAnonymousSymbolMap[i] = sym
				continue
			}
			// Keep the first match so duplicate names remain deterministic.
			if _, exists := l.symbolNameMap[sn]; !exists {
				l.symbolNameMap[sn] = sym
			}
			named := false
			if i < len(l.SymbolMetadata) {
				named = l.SymbolMetadata[i].Named
			}
			key := symbolNameNamedKey{name: sn, named: named}
			if _, exists := l.symbolNameNamedMap[key]; !exists {
				l.symbolNameNamedMap[key] = sym
			}
			if named && i < len(l.SymbolMetadata) && (l.SymbolMetadata[i].Visible || l.SymbolMetadata[i].Supertype) {
				if _, exists := l.queryNamedSymbolMap[sn]; !exists {
					l.queryNamedSymbolMap[sn] = sym
				}
			}
			if i < len(l.SymbolMetadata) && l.SymbolMetadata[i].Visible {
				if _, exists := l.visibleSymbolNameMap[key]; !exists {
					l.visibleSymbolNameMap[key] = sym
				}
			}
			if i < tokenCount {
				l.tokenSymbolNameMap[sn] = append(l.tokenSymbolNameMap[sn], sym)
			}
		}
		for i, sn := range l.SymbolNames {
			sym := Symbol(i)
			if sn == "" {
				l.publicSymbolMap[i] = sym
				l.publicNamedSymbolMap[i] = sym
				l.publicAnonymousSymbolMap[i] = sym
				continue
			}
			l.publicSymbolMap[i] = l.symbolNameMap[sn]
			if namedSym, exists := l.symbolNameNamedMap[symbolNameNamedKey{name: sn, named: true}]; exists {
				l.publicNamedSymbolMap[i] = namedSym
			} else {
				l.publicNamedSymbolMap[i] = l.symbolNameMap[sn]
			}
			if anonSym, exists := l.symbolNameNamedMap[symbolNameNamedKey{name: sn, named: false}]; exists {
				l.publicAnonymousSymbolMap[i] = anonSym
			} else {
				l.publicAnonymousSymbolMap[i] = l.symbolNameMap[sn]
			}
		}
	})
}

// supertypeBit returns the bit that stands for sym in a node's supertype
// mask: one bit per supertype symbol in symbol order, or 0 when sym is not
// a supertype or its ordinal does not fit the 32-bit mask.
func (l *Language) supertypeBit(sym Symbol) uint32 {
	if l == nil {
		return 0
	}
	l.buildSymbolMaps()
	if int(sym) >= len(l.supertypeBits) {
		return 0
	}
	return l.supertypeBits[sym]
}

// QuerySymbolByName resolves a node type the way a query pattern does. It
// follows ts_language_symbol_for_name for a named lookup: the first symbol,
// in symbol order, that is visible or a supertype, is named, and has that
// name. Hidden non-supertype rules and anonymous tokens are not query node
// types. The result is the canonical public symbol for that name.
func (l *Language) QuerySymbolByName(name string) (Symbol, bool) {
	return l.querySymbolByName(name)
}

func (l *Language) querySymbolByName(name string) (Symbol, bool) {
	if l == nil {
		return 0, false
	}
	l.buildSymbolMaps()
	sym, ok := l.queryNamedSymbolMap[name]
	if !ok {
		return 0, false
	}
	if int(sym) < len(l.publicNamedSymbolMap) {
		return l.publicNamedSymbolMap[sym], true
	}
	return sym, true
}

// symbolIsSupertype reports whether sym is a supertype in the sense the C
// query compiler uses: the symbol metadata carries the supertype flag. The
// ABI 15 supertype list is a subset of those symbols; grammars generated at
// an older ABI carry the flag without the list.
func (l *Language) symbolIsSupertype(sym Symbol) bool {
	if l == nil {
		return false
	}
	if int(sym) < len(l.SymbolMetadata) && l.SymbolMetadata[sym].Supertype {
		return true
	}
	return l.IsSupertype(sym)
}

// buildSupertypeBits assigns one mask bit per supertype symbol, in symbol
// order. A grammar with more than 32 supertypes (none shipped today; the
// largest has 28) records no provenance for the excess.
func (l *Language) buildSupertypeBits() {
	bits := make([]uint32, len(l.SymbolNames))
	ordinal := 0
	for i := range bits {
		sym := Symbol(i)
		if !((i < len(l.SymbolMetadata) && l.SymbolMetadata[i].Supertype) || slices.Contains(l.SupertypeSymbols, sym)) {
			continue
		}
		if ordinal < 32 {
			bits[i] = 1 << uint(ordinal)
		}
		ordinal++
	}
	l.supertypeBits = bits
}

// IsSupertype reports whether sym is a supertype symbol.
func (l *Language) IsSupertype(sym Symbol) bool {
	if l == nil {
		return false
	}
	return slices.Contains(l.SupertypeSymbols, sym)
}

// supertypeHasSubtype reports whether sub is listed in the ABI 15 supertype
// map of super, comparing canonical public symbols as the query compiler
// resolves them.
func (l *Language) supertypeHasSubtype(super, sub Symbol) bool {
	for _, candidate := range l.SupertypeChildren(super) {
		if candidate == sub {
			return true
		}
		if int(candidate) < len(l.publicNamedSymbolMap) && l.publicNamedSymbolMap[candidate] == sub {
			return true
		}
	}
	return false
}

// SupertypeChildren returns the subtype symbols for a given supertype.
// Returns nil if sym is not a supertype or has no entries.
func (l *Language) SupertypeChildren(sym Symbol) []Symbol {
	if l == nil {
		return nil
	}
	idx := int(sym)
	if idx >= len(l.SupertypeMapSlices) {
		return nil
	}
	slice := l.SupertypeMapSlices[idx]
	start, length := int(slice[0]), int(slice[1])
	if length == 0 {
		return nil
	}
	if start+length > len(l.SupertypeMapEntries) {
		return nil
	}
	return l.SupertypeMapEntries[start : start+length]
}

// FieldByName returns the field ID for a given name, or (0, false) if not
// found. Returns (0, false) for a nil Language. Builds an internal map on
// first call for O(1) subsequent lookups.
func (l *Language) FieldByName(name string) (FieldID, bool) {
	if l == nil {
		return 0, false
	}
	l.fieldMapOnce.Do(func() {
		l.fieldNameMap = make(map[string]FieldID, len(l.FieldNames))
		for i, fn := range l.FieldNames {
			if fn != "" {
				l.fieldNameMap[fn] = FieldID(i)
			}
		}
	})
	fid, ok := l.fieldNameMap[name]
	return fid, ok
}
