// Package gotreesitter implements a pure Go tree-sitter runtime.
//
// This file defines the core data structures that mirror tree-sitter's
// TSLanguage C struct and related types. They form the foundation on
// which the lexer, parser, query engine, and syntax tree are built.
package engine

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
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

// LexerStateAcceptsEndBeforeEOF reports whether a state of the main lexer accepts
// the end token at any place in the text.
func (f *LanguageFields) LexerStateAcceptsEndBeforeEOF(state int) bool {
	return state >= 0 && state < len(f.LexerEndStates) && f.LexerEndStates[state]
}

// SetLexerEndStates sets the states of the main lexer that accept the end token
// at any place in the text, not only at its end (LexState.AcceptEOF).
func (f *LanguageFields) SetLexerEndStates(states []uint32) error {
	f.LexerEndStates = nil
	if len(states) == 0 {
		return nil
	}
	marked := make([]bool, len(f.LexStates))
	for _, i := range states {
		if uint64(i) >= uint64(len(marked)) {
			return fmt.Errorf("lexer end state %d outside LexStates", i)
		}
		if marked[i] {
			return fmt.Errorf("lexer end state %d twice", i)
		}
		marked[i] = true
	}
	f.LexerEndStates = marked
	_, err := f.lexerEndStateList()
	return err
}

// lexerEndStateList returns the states that LexerEndStates marks.
func (f *LanguageFields) lexerEndStateList() ([]uint32, error) {
	var list []uint32
	for i, marked := range f.LexerEndStates {
		if !marked {
			continue
		}
		if i >= len(f.LexStates) {
			return nil, fmt.Errorf("lexer end state %d outside LexStates", i)
		}
		if s := &f.LexStates[i]; s.AcceptToken != 0 || s.Skip || s.AcceptEOF {
			return nil, fmt.Errorf("lexer end state %d already has an acceptance", i)
		}
		list = append(list, uint32(i))
	}
	return list, nil
}

// LexTransition maps characters to a next state. Lo and Hi are the first and
// the last of them. In a language that LoadLanguage returned, a transition can
// have several ranges with gaps between them. LexState.PlainTransitions
// returns one transition for each range. The ranges are not in a public field:
// write a loaded language with EncodeLanguageBlob, because encoding/gob would
// leave them out.
type LexTransition struct {
	Lo, Hi    rune
	NextState int
	// Skip mirrors tree-sitter's SKIP(state): consume the matched rune
	// and continue lexing while resetting token start.
	Skip bool
	set  *[]struct{ Lo, Hi rune } // the ranges, if there are several: a ccore.LexSet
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

// SetLexStateIndex sets the DFA start state of this lex mode. It stores idx in
// LexStateID and stores the low 16 bits of idx in LexState; the value
// ^uint32(0) (no state) stores ^uint16(0) in LexState. It does nothing on a
// nil receiver.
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

// SetAfterWhitespaceLexStateIndex sets the DFA start state that this lex mode
// uses after whitespace. It stores idx in AfterWhitespaceLexStateID and stores
// the low 16 bits of idx in AfterWhitespaceLexState; the value ^uint32(0)
// stores ^uint16(0) in AfterWhitespaceLexState. It does nothing on a nil
// receiver.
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

// LanguageMetadata is the version of the grammar, such as 0.25.1. It is zero in a grammar for an ABI
// below 15.
type LanguageMetadata struct {
	MajorVersion uint8
	MinorVersion uint8
	PatchVersion uint8
}

// SymbolMetadata tells what kind of symbol a symbol is.
type SymbolMetadata struct {
	// SymbolName is the name of its nodes.
	SymbolName string
	// Visible reports whether it has nodes in the tree. The children of other symbols go to the node
	// above.
	Visible bool
	// Named is true for a rule or a named token, such as "identifier", and false for a text of the
	// grammar, such as "(".
	Named bool
	// Supertype reports whether it stands for a group of other symbols, such as "expression".
	Supertype bool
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

// Language is the grammar of one language: the names of its symbols and fields,
// and the tables that a Parser reads. The package grammars has one for each
// built-in language, LoadLanguage reads one from a grammar file, and grammargen
// builds one from a grammar. Change its fields, such as ExternalScanner, only
// before the first parse.
type Language struct {
	// This struct is the first field of gotreesitter.Language, its host. hasHost
	// is true then: unsafe.Pointer(l) is the host, and the engine reads the fields
	// that the host has through LanguageHost. It does not store a pointer to the
	// host, so that reflect.DeepEqual finds two equal languages equal. In tests of
	// this package a language has no host, and fields has everything.
	hasHost atomic.Bool
	fields  *LanguageFields // the tables, and without a host the other fields too

	grammarBlobSHA256      [32]byte
	grammarBlobSHA256Valid bool
	ccoreCertState         uint32
	blobInfo               LanguageBlobInfo

	symbolNameMap            map[string]Symbol             // the first symbol of a name
	nodeSymbolMap            map[symbolNameNamedKey]Symbol // the first one that nodes can have
	tokenSymbolNameMap       map[string][]Symbol
	publicSymbolMap          []Symbol
	symbolNameNamedMap       map[symbolNameNamedKey]Symbol
	publicNamedSymbolMap     []Symbol
	publicAnonymousSymbolMap []Symbol
	fieldNameMap             map[string]FieldID

	supertypeBits []uint32

	symbolMapOnce sync.Once
	fieldMapOnce  sync.Once

	// cacheMu guards publication of the lazy lookup caches above against
	// diagnostic observers such as Size, which do not participate in those
	// sync.Once instances. Builders hold the write lock while
	// publishing/populating those fields; Size holds the read lock while
	// measuring them. Ordinary lookup paths synchronize through their
	// sync.Once and do not take cacheMu.
	cacheMu sync.RWMutex

	ccoreTables *ccoreLanguageTables
	queryView   *ccoreQueryView

	lexerTables atomic.Pointer[[]languageLexerTableEntry]
}

type languageLexerTableEntry struct {
	key any
	val any
}

type symbolNameNamedKey struct {
	name  string
	named bool
}

// Version returns the tree-sitter language ABI version.
func (l *Language) Version() uint32 {
	if l == nil {
		return 0
	}
	return l.languageVersion()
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
	if l.hostPtr() != nil && langHost != nil && langHost.HostSizeof != nil {
		size = langHost.HostSizeof()
	}
	size += languageStringBytes(l.langName())
	size += languageStringsSize(l.symbolNames())
	size += languageSliceSize(l.symbolMetadata())
	size += languageStringsSize(l.fieldNames())
	size += languageTable2DUint16Size(l.parseTable())
	size += languageSliceSize(l.smallParseTable())
	size += languageSliceSize(l.smallParseTableMap())
	size += languageParseActionsSize(l.parseActions())
	size += int64(len(l.largeStateGotos())) * int64(unsafe.Sizeof(uint64(0))+unsafe.Sizeof(StateID(0)))
	size += languageLexStatesSize(l.lexStates())
	size += languageSliceSize(l.lexerEndStates())
	size += languageLexStatesSize(l.keywordLexStates())
	size += languageSliceSize(l.lexModes())
	size += languageSliceSize(l.fieldMapSlices())
	size += languageSliceSize(l.fieldMapEntries())
	size += languageSymbolTable2DSize(l.aliasSequences())
	size += languageSymbolTable2DSize(l.nonTerminalAliasMap())
	size += languageSliceSize(l.primaryStateIDs())
	size += languageSliceSize(l.reservedWords())
	size += languageSliceSize(l.supertypeSymbols())
	size += languageSliceSize(l.supertypeMapSlices())
	size += languageSliceSize(l.supertypeMapEntries())
	size += languageSliceSize(l.externalSymbols())
	size += languageSliceSize(l.immediateTokens())
	size += languageSliceSize(l.zeroWidthTokens())
	size += languageBoolTable2DSize(l.externalLexStates())
	l.cacheMu.RLock()
	size += languageSymbolMapSize(l.symbolNameMap)
	size += languageSymbolNamedMapSize(l.nodeSymbolMap)
	size += languageSymbolNamedMapSize(l.symbolNameNamedMap)
	size += languageTokenSymbolMapSize(l.tokenSymbolNameMap)
	size += languageSliceSize(l.publicSymbolMap)
	size += languageSliceSize(l.publicNamedSymbolMap)
	size += languageSliceSize(l.publicAnonymousSymbolMap)
	size += languageFieldMapSize(l.fieldNameMap)
	l.cacheMu.RUnlock()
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

func languageLexStatesSize(states []LexState) int64 {
	size := languageSliceSize(states)
	lists := make(map[*LexTransition]bool)
	sets := make(map[*ccore.LexSet]bool)
	for _, state := range states {
		ts := state.Transitions
		if len(ts) == 0 || lists[&ts[0]] {
			continue
		}
		lists[&ts[0]] = true
		size += languageSliceSize(ts)
		for _, t := range coreLexTrans(ts) {
			if s := t.Set; s != nil && !sets[s] {
				sets[s] = true
				size += int64(unsafe.Sizeof(*s)) + languageSliceSize(s.Ranges)
			}
		}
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

// SymbolForName returns the symbol of the nodes with a type: Node.Symbol of such a node is
// equal to it. named says whether it is a named node type, such as identifier, or a token,
// such as "if". The named type ERROR is the symbol of the nodes for syntax errors. If no node
// can have the type, SymbolForName returns 0 and false.
//
// It gives the answers of C's ts_language_symbol_for_name (C/language.c:278).
func (l *Language) SymbolForName(name string, named bool) (Symbol, bool) {
	if l == nil {
		return 0, false
	}
	if named && name == "ERROR" {
		return errorSymbol, true
	}
	l.buildSymbolMaps()
	sym, ok := l.nodeSymbolMap[symbolNameNamedKey{name: name, named: named}]
	return sym, ok
}

// SymbolByName returns the symbol with a name: SymbolForName(name, true) if there is a named
// node type of that name, else SymbolForName(name, false). It finds hidden symbols too, such
// as rules that start with an underscore, but only if no node type has the name.
func (l *Language) SymbolByName(name string) (Symbol, bool) {
	sym, ok := l.SymbolForName(name, true)
	if !ok {
		sym, ok = l.SymbolForName(name, false)
	}
	if !ok && l != nil {
		sym, ok = l.symbolNameMap[name]
	}
	return sym, ok
}

// TokenSymbolsByName returns all terminal token symbols whose display name
// matches name. The returned symbols are in grammar order.
func (l *Language) TokenSymbolsByName(name string) []Symbol {
	l.buildSymbolMaps()
	return l.tokenSymbolNameMap[name]
}

// PublicSymbol is C's ts_language_public_symbol (C/language.c:228). Several symbols of a
// grammar can stand for one node type: in HTML the names of start and end tags are both a
// tag_name. All of them have the same public symbol, the one that SymbolForName returns.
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
	if idx < 0 || idx >= len(l.symbolNames()) {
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
		l.cacheMu.Lock()
		defer l.cacheMu.Unlock()
		l.buildSupertypeBits()
		l.symbolNameMap = make(map[string]Symbol, len(l.symbolNames()))
		l.symbolNameNamedMap = make(map[symbolNameNamedKey]Symbol, len(l.symbolNames()))
		l.nodeSymbolMap = make(map[symbolNameNamedKey]Symbol, len(l.symbolNames()))
		l.tokenSymbolNameMap = make(map[string][]Symbol)
		l.publicSymbolMap = make([]Symbol, len(l.symbolNames()))
		l.publicNamedSymbolMap = make([]Symbol, len(l.symbolNames()))
		l.publicAnonymousSymbolMap = make([]Symbol, len(l.symbolNames()))

		tokenCount := int(l.tokenCount())
		if tokenCount > len(l.symbolNames()) {
			tokenCount = len(l.symbolNames())
		}

		for i, sn := range l.symbolNames() {
			sym := Symbol(i)
			l.publicSymbolMap[i] = sym
			if l.isNodeSymbol(sym) {
				key := symbolNameNamedKey{name: sn, named: l.symbolMetadata()[i].Named}
				if _, exists := l.nodeSymbolMap[key]; !exists {
					l.nodeSymbolMap[key] = sym
				}
				l.publicSymbolMap[i] = l.nodeSymbolMap[key]
			}
			if sn == "" {
				l.publicNamedSymbolMap[i] = sym
				l.publicAnonymousSymbolMap[i] = sym
				continue
			}
			// Keep the first match so duplicate names remain deterministic.
			if _, exists := l.symbolNameMap[sn]; !exists {
				l.symbolNameMap[sn] = sym
			}
			named := false
			if i < len(l.symbolMetadata()) {
				named = l.symbolMetadata()[i].Named
			}
			key := symbolNameNamedKey{name: sn, named: named}
			if _, exists := l.symbolNameNamedMap[key]; !exists {
				l.symbolNameNamedMap[key] = sym
			}
			if i < tokenCount {
				l.tokenSymbolNameMap[sn] = append(l.tokenSymbolNameMap[sn], sym)
			}
		}
		for i, sn := range l.symbolNames() {
			if sn == "" {
				continue
			}
			if l.isNodeSymbol(Symbol(i)) && l.symbolMetadata()[i].Named {
				// Not the first symbol of the name: that can be a hidden rule.
				l.publicNamedSymbolMap[i] = l.publicSymbolMap[i]
			} else if namedSym, exists := l.symbolNameNamedMap[symbolNameNamedKey{name: sn, named: true}]; exists {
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

// isNodeSymbol reports whether nodes can have sym as their type, or a query can name it: it is
// visible or a supertype. A hidden rule can have the name of such a symbol. Every grammar
// calls symbol 0 "end", and Prolog has a node of that name too.
func (l *Language) isNodeSymbol(sym Symbol) bool {
	if int(sym) >= len(l.symbolMetadata()) {
		return false
	}
	meta := l.symbolMetadata()[sym]
	return meta.Visible || meta.Supertype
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

func (l *Language) querySymbolByName(name string) (Symbol, bool) {
	return l.SymbolForName(name, true)
}

// buildSupertypeBits assigns one mask bit per supertype symbol, in symbol
// order. A grammar with more than 32 supertypes (none shipped today; the
// largest has 28) records no provenance for the excess.
func (l *Language) buildSupertypeBits() {
	bits := make([]uint32, len(l.symbolNames()))
	ordinal := 0
	for i := range bits {
		sym := Symbol(i)
		if !((i < len(l.symbolMetadata()) && l.symbolMetadata()[i].Supertype) || slices.Contains(l.supertypeSymbols(), sym)) {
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
	return slices.Contains(l.supertypeSymbols(), sym)
}

// SupertypeChildren returns the subtype symbols for a given supertype.
// Returns nil if sym is not a supertype or has no entries.
func (l *Language) SupertypeChildren(sym Symbol) []Symbol {
	if l == nil {
		return nil
	}
	idx := int(sym)
	if idx >= len(l.supertypeMapSlices()) {
		return nil
	}
	slice := l.supertypeMapSlices()[idx]
	start, length := int(slice[0]), int(slice[1])
	if length == 0 {
		return nil
	}
	if start+length > len(l.supertypeMapEntries()) {
		return nil
	}
	return l.supertypeMapEntries()[start : start+length]
}

// FieldByName returns the field ID for a given name, or (0, false) if not
// found. Returns (0, false) for a nil Language. Builds an internal map on
// first call for O(1) subsequent lookups.
func (l *Language) FieldByName(name string) (FieldID, bool) {
	if l == nil {
		return 0, false
	}
	l.fieldMapOnce.Do(func() {
		l.cacheMu.Lock()
		defer l.cacheMu.Unlock()
		l.fieldNameMap = make(map[string]FieldID, len(l.fieldNames()))
		for i, fn := range l.fieldNames() {
			if fn != "" {
				l.fieldNameMap[fn] = FieldID(i)
			}
		}
	})
	fid, ok := l.fieldNameMap[name]
	return fid, ok
}

// LanguageCacheLoad returns the cached value stored under key on lang, if any.
// Storing per-language derived tables on the Language itself ties their
// lifetime to the Language instead of a process-global map, so unloading or
// purging a Language frees both the Language and its derived tables.
func LanguageCacheLoad(lang any, key any) (any, bool) {
	l := UnwrapHostLanguage(lang)
	if l == nil {
		return nil, false
	}
	entries := l.lexerTables.Load()
	if entries == nil {
		return nil, false
	}
	for _, e := range *entries {
		if e.key == key {
			return e.val, true
		}
	}
	return nil, false
}

// LanguageCacheLoadOrStore returns the existing value stored under key on lang
// if present; otherwise it stores val under key on lang and returns (val, false).
// It uses lock-free reads via atomic.Pointer and copy-on-write updates under
// cacheMu, so it works on Go 1.22+ and TinyGo without global maps or weak pointers.
func LanguageCacheLoadOrStore(lang any, key any, val any) (any, bool) {
	l := UnwrapHostLanguage(lang)
	if l == nil {
		return val, false
	}
	if entries := l.lexerTables.Load(); entries != nil {
		for _, e := range *entries {
			if e.key == key {
				return e.val, true
			}
		}
	}
	l.cacheMu.Lock()
	defer l.cacheMu.Unlock()
	if entries := l.lexerTables.Load(); entries != nil {
		for _, e := range *entries {
			if e.key == key {
				return e.val, true
			}
		}
		next := make([]languageLexerTableEntry, len(*entries)+1)
		copy(next, *entries)
		next[len(*entries)] = languageLexerTableEntry{key: key, val: val}
		l.lexerTables.Store(&next)
		return val, false
	}
	next := []languageLexerTableEntry{{key: key, val: val}}
	l.lexerTables.Store(&next)
	return val, false
}
