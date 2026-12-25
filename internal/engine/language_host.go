package engine

import (
	"sync"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// In the facade, Scan takes an *ExternalLexer. The bridge converts the pointer without an
// allocation, because the *scanner.Lexer stands at offset 0 of an ExternalLexer.

// ExternalScanner reads the external tokens of a grammar, as the scanner.c of a C grammar does.
// docs/external-scanners.md shows how to write one.
type ExternalScanner interface {
	// Create returns the state of a scanner at the start of a text. The other methods get it as
	// payload.
	Create() any
	// Destroy ends the use of a state.
	Destroy(payload any)
	// Serialize writes the state into buf, which has 1024 bytes, and returns how many bytes it used.
	Serialize(payload any, buf []byte) int
	// Deserialize sets the state to what Serialize wrote. An empty buf is the state at the start of
	// a text.
	Deserialize(payload any, buf []byte)
	// Scan looks for an external token at the position of lexer. validSymbols[i] tells whether the
	// parser can use token i there. When Scan finds one, it gives Language.ExternalSymbols[i] to
	// lexer.SetResultSymbol and returns true.
	Scan(payload any, lexer *scanner.Lexer, validSymbols []bool) bool
}

// LanguageFields holds a language as its builder or its grammar file gives it.
// cmd/facadegen makes gotreesitter.Language from it, with the fields that its
// list publicLanguageFields names. The other ones are the tables, whose layout
// can change: outside the engine, internal/langtables reads and makes them.
type LanguageFields struct {
	// LanguageName is the name of the language, such as "go".
	LanguageName          string
	GeneratedByGrammargen bool
	// LanguageVersion is the ABI version of the grammar.
	LanguageVersion uint32
	// SymbolCount is the number of symbols without the aliases. The first TokenCount of them are the
	// tokens.
	SymbolCount uint32
	TokenCount  uint32
	// ExternalTokenCount is the number of tokens that the ExternalScanner reads.
	ExternalTokenCount uint32
	// StateCount is the number of parse states.
	StateCount      uint32
	LargeStateCount uint32
	// FieldCount is the number of fields. They are numbered from 1.
	FieldCount        uint32
	ProductionIDCount uint32
	// SymbolNames has the name of each symbol. Symbol 0 is the end of the text. The aliases follow
	// after SymbolCount.
	SymbolNames []string
	// SymbolMetadata has the kind of each symbol, in the order of SymbolNames.
	SymbolMetadata []SymbolMetadata
	// FieldNames has the name of each field. FieldNames[0] is empty. A grammar without fields has
	// no names at all.
	FieldNames                []string
	ParseTable                [][]uint16
	SmallParseTable           []uint16
	SmallParseTableMap        []uint32
	ParseActions              []ParseActionEntry
	LargeStateGotos           map[uint64]StateID
	LexModes                  []LexMode
	LexStates                 []LexState
	KeywordLexStates          []LexState
	KeywordCaptureToken       Symbol
	LayoutFallbackLexState    uint16
	HasLayoutFallbackLexState bool
	FieldMapSlices            [][2]uint16
	FieldMapEntries           []FieldMapEntry
	AliasSequences            [][]Symbol
	ProductionSignatures      []ProductionSignature
	PrimaryStateIDs           []StateID
	ReservedWords             []Symbol
	MaxReservedWordSetSize    uint16
	// SupertypeSymbols lists the symbols that stand for a group of others, such as "expression".
	// Grammars below version 15 do not have this list: there, look at SymbolMetadata.Supertype.
	SupertypeSymbols               []Symbol
	SupertypeMapSlices             [][2]uint16
	SupertypeMapEntries            []Symbol
	HiddenChoicePassthroughSymbols []bool
	// Metadata is the version of the grammar.
	Metadata LanguageMetadata
	// ExternalScanner reads the tokens that the tables cannot describe. LoadLanguage leaves it nil:
	// set it before the first parse, or use grammars.LoadLanguage.
	ExternalScanner ExternalScanner
	// ExternalSymbols has the symbol of each external token, for ExternalLexer.SetResultSymbol.
	ExternalSymbols []Symbol
	ImmediateTokens []bool
	ZeroWidthTokens []bool
	// ExternalLexStates tells which external tokens are possible in each state of the scanner. A row
	// of it is the argument validSymbols of ExternalScanner.Scan.
	ExternalLexStates   [][]bool
	InitialState        StateID
	NonTerminalAliasMap [][]Symbol
	LexerEndStates      []bool // see SetLexerEndStates
}

// LanguageHost reads the fields that gotreesitter.Language has too. A program
// can change them there, for example ExternalScanner, so the engine does not
// keep a copy. Root registers one LanguageHost in init().
type LanguageHost struct {
	LanguageName         func(host unsafe.Pointer) string
	LanguageVersion      func(host unsafe.Pointer) uint32
	SymbolCount          func(host unsafe.Pointer) uint32
	TokenCount           func(host unsafe.Pointer) uint32
	ExternalTokenCount   func(host unsafe.Pointer) uint32
	StateCount           func(host unsafe.Pointer) uint32
	FieldCount           func(host unsafe.Pointer) uint32
	SymbolNames          func(host unsafe.Pointer) []string
	SymbolMetadata       func(host unsafe.Pointer) []SymbolMetadata
	FieldNames           func(host unsafe.Pointer) []string
	SupertypeSymbols     func(host unsafe.Pointer) []Symbol
	Metadata             func(host unsafe.Pointer) LanguageMetadata
	ExternalScannerRaw   func(host unsafe.Pointer) any
	ExternalSymbols      func(host unsafe.Pointer) []Symbol
	ExternalLexStates    func(host unsafe.Pointer) [][]bool
	SetExternalLexStates func(host unsafe.Pointer, rows [][]bool)

	WrapExternalScanner   func(raw any) ExternalScanner
	UnwrapExternalScanner func(sc ExternalScanner) any
	UnwrapLanguage        func(v any) *Language
	NewHostLanguage       func(f *LanguageFields) *Language
	HostSizeof            func() int64

	// UnwrapScanner takes the host's wrapper off a scanner, of either package. It has to
	// name the types of its wrappers: every reparse calls it, and for an assertion to an
	// interface the Go runtime allocates at some of the calls.
	UnwrapScanner func(sc any) (inner any, ok bool)
}

var (
	langHostMu sync.Mutex
	langHost   *LanguageHost
)

// RegisterLanguageHost installs root's live Language field host once in init.
func RegisterLanguageHost(h LanguageHost) {
	langHostMu.Lock()
	defer langHostMu.Unlock()
	if langHost != nil {
		panic("engine: RegisterLanguageHost called twice")
	}
	copyHost := h
	langHost = &copyHost
}

// NewLanguage makes a language without a host from f, which it keeps.
func NewLanguage(f *LanguageFields) *Language {
	return &Language{fields: f}
}

// NewHostedLanguage makes a language from f: the language of a new
// gotreesitter.Language, or in a program without that package one without a host.
func NewHostedLanguage(f *LanguageFields) *Language {
	if langHost != nil {
		return langHost.NewHostLanguage(f)
	}
	return NewLanguage(f)
}

// SetFields sets the fields of a language without a host, or the tables of one
// with a host. Call it before the language is used.
func (l *Language) SetFields(f *LanguageFields) { l.fields = f }

// StandaloneFields returns the fields of a language without a host, which the
// caller can change before the language is used.
func (l *Language) StandaloneFields() *LanguageFields {
	if l == nil {
		return nil
	}
	if l.fields == nil {
		l.fields = &LanguageFields{}
	}
	return l.fields
}

var noFields LanguageFields

// tables returns the fields of l for reading. With a host, only the tables are
// right in them: the other fields have accessors that ask the host.
func (l *Language) tables() *LanguageFields {
	if l == nil || l.fields == nil {
		return &noFields
	}
	return l.fields
}

// Fields returns a copy of the fields of l as they are now. The slices in it
// are those of l.
func (l *Language) Fields() *LanguageFields {
	f := *l.tables()
	f.LanguageName = l.langName()
	f.LanguageVersion = l.languageVersion()
	f.SymbolCount = l.symbolCount()
	f.TokenCount = l.tokenCount()
	f.ExternalTokenCount = l.externalTokenCount()
	f.StateCount = l.stateCount()
	f.FieldCount = l.fieldCount()
	f.SymbolNames = l.symbolNames()
	f.SymbolMetadata = l.symbolMetadata()
	f.FieldNames = l.fieldNames()
	f.SupertypeSymbols = l.supertypeSymbols()
	f.Metadata = l.metadata()
	f.ExternalScanner = l.externalScanner()
	f.ExternalSymbols = l.externalSymbols()
	f.ExternalLexStates = l.externalLexStates()
	return &f
}

// BindHost marks this embedded Language engine state as bound to its enclosing
// caller-owned *gotreesitter.Language (which embeds engine.Language at offset 0).
func (l *Language) BindHost() {
	if l == nil || l.hasHost.Load() {
		return
	}
	l.hasHost.Store(true)
}

// HostPtr returns the enclosing *gotreesitter.Language pointer, or nil for an
// engine.Language without a host. Because gotreesitter.Language embeds
// engine.Language at offset 0 (asserted at compile time in language.go),
// unsafe.Pointer(l) is the exact enclosing *gotreesitter.Language address with
// zero pointer arithmetic and full reflect.DeepEqual value equality.
func (l *Language) HostPtr() unsafe.Pointer {
	if l == nil || !l.hasHost.Load() {
		return nil
	}
	return unsafe.Pointer(l)
}

// UnwrapHostLanguage converts a root *gotreesitter.Language (or *engine.Language)
// passed as any into its *engine.Language.
func UnwrapHostLanguage(v any) *Language {
	if v == nil {
		return nil
	}
	if l, ok := v.(*Language); ok {
		return l
	}
	if langHost != nil && langHost.UnwrapLanguage != nil {
		return langHost.UnwrapLanguage(v)
	}
	return nil
}

// WrapHostScanner adapts a host scanner (gotreesitter.ExternalScanner) or
// engine.ExternalScanner into an engine.ExternalScanner.
func WrapHostScanner(v any) ExternalScanner {
	if v == nil {
		return nil
	}
	if sc, ok := v.(ExternalScanner); ok {
		return sc
	}
	if langHost != nil && langHost.WrapExternalScanner != nil {
		return langHost.WrapExternalScanner(v)
	}
	return nil
}

// UnwrapHostScanner returns the host scanner (gotreesitter.ExternalScanner)
// representation of sc.
func UnwrapHostScanner(sc ExternalScanner) any {
	if sc == nil {
		return nil
	}
	if langHost != nil && langHost.UnwrapExternalScanner != nil {
		return langHost.UnwrapExternalScanner(sc)
	}
	return sc
}

func (l *Language) hostPtr() unsafe.Pointer {
	return l.HostPtr()
}

func (l *Language) langName() string {
	if p := l.hostPtr(); p != nil {
		return langHost.LanguageName(p)
	}
	return l.tables().LanguageName
}

func (l *Language) languageVersion() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.LanguageVersion(p)
	}
	return l.tables().LanguageVersion
}

func (l *Language) symbolCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.SymbolCount(p)
	}
	return l.tables().SymbolCount
}

func (l *Language) tokenCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.TokenCount(p)
	}
	return l.tables().TokenCount
}

func (l *Language) externalTokenCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalTokenCount(p)
	}
	return l.tables().ExternalTokenCount
}

func (l *Language) stateCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.StateCount(p)
	}
	return l.tables().StateCount
}

func (l *Language) fieldCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.FieldCount(p)
	}
	return l.tables().FieldCount
}

func (l *Language) symbolNames() []string {
	if p := l.hostPtr(); p != nil {
		return langHost.SymbolNames(p)
	}
	return l.tables().SymbolNames
}

func (l *Language) symbolMetadata() []SymbolMetadata {
	if p := l.hostPtr(); p != nil {
		return langHost.SymbolMetadata(p)
	}
	return l.tables().SymbolMetadata
}

func (l *Language) fieldNames() []string {
	if p := l.hostPtr(); p != nil {
		return langHost.FieldNames(p)
	}
	return l.tables().FieldNames
}

func (l *Language) supertypeSymbols() []Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.SupertypeSymbols(p)
	}
	return l.tables().SupertypeSymbols
}

func (l *Language) metadata() LanguageMetadata {
	if p := l.hostPtr(); p != nil {
		return langHost.Metadata(p)
	}
	return l.tables().Metadata
}

func (l *Language) externalScannerRaw() any {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalScannerRaw(p)
	}
	return l.tables().ExternalScanner
}

func (l *Language) externalScanner() ExternalScanner {
	if p := l.hostPtr(); p != nil {
		raw := langHost.ExternalScannerRaw(p)
		if raw == nil {
			return nil
		}
		return langHost.WrapExternalScanner(raw)
	}
	return l.tables().ExternalScanner
}

func (l *Language) externalSymbols() []Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalSymbols(p)
	}
	return l.tables().ExternalSymbols
}

func (l *Language) externalLexStates() [][]bool {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalLexStates(p)
	}
	return l.tables().ExternalLexStates
}

func (l *Language) setExternalLexStates(rows [][]bool) {
	if p := l.hostPtr(); p != nil {
		langHost.SetExternalLexStates(p, rows)
		return
	}
	if l != nil {
		l.StandaloneFields().ExternalLexStates = rows
	}
}

func (l *Language) generatedByGrammargen() bool         { return l.tables().GeneratedByGrammargen }
func (l *Language) largeStateCount() uint32             { return l.tables().LargeStateCount }
func (l *Language) productionIDCount() uint32           { return l.tables().ProductionIDCount }
func (l *Language) parseTable() [][]uint16              { return l.tables().ParseTable }
func (l *Language) smallParseTable() []uint16           { return l.tables().SmallParseTable }
func (l *Language) smallParseTableMap() []uint32        { return l.tables().SmallParseTableMap }
func (l *Language) parseActions() []ParseActionEntry    { return l.tables().ParseActions }
func (l *Language) largeStateGotos() map[uint64]StateID { return l.tables().LargeStateGotos }
func (l *Language) lexModes() []LexMode                 { return l.tables().LexModes }
func (l *Language) lexStates() []LexState               { return l.tables().LexStates }
func (l *Language) keywordLexStates() []LexState        { return l.tables().KeywordLexStates }
func (l *Language) keywordCaptureToken() Symbol         { return l.tables().KeywordCaptureToken }
func (l *Language) layoutFallbackLexState() (uint16, bool) {
	return l.tables().LayoutFallbackLexState, l.tables().HasLayoutFallbackLexState
}
func (l *Language) fieldMapSlices() [][2]uint16      { return l.tables().FieldMapSlices }
func (l *Language) fieldMapEntries() []FieldMapEntry { return l.tables().FieldMapEntries }
func (l *Language) aliasSequences() [][]Symbol       { return l.tables().AliasSequences }
func (l *Language) productionSignatures() []ProductionSignature {
	return l.tables().ProductionSignatures
}
func (l *Language) primaryStateIDs() []StateID      { return l.tables().PrimaryStateIDs }
func (l *Language) reservedWords() []Symbol         { return l.tables().ReservedWords }
func (l *Language) maxReservedWordSetSize() uint16  { return l.tables().MaxReservedWordSetSize }
func (l *Language) supertypeMapSlices() [][2]uint16 { return l.tables().SupertypeMapSlices }
func (l *Language) supertypeMapEntries() []Symbol   { return l.tables().SupertypeMapEntries }
func (l *Language) hiddenChoicePassthroughSymbols() []bool {
	return l.tables().HiddenChoicePassthroughSymbols
}
func (l *Language) immediateTokens() []bool         { return l.tables().ImmediateTokens }
func (l *Language) zeroWidthTokens() []bool         { return l.tables().ZeroWidthTokens }
func (l *Language) initialState() StateID           { return l.tables().InitialState }
func (l *Language) nonTerminalAliasMap() [][]Symbol { return l.tables().NonTerminalAliasMap }
func (l *Language) lexerEndStates() []bool          { return l.tables().LexerEndStates }
