package engine

import (
	"io"
	"sync"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// ExternalScanner is the engine-internal external scanner interface.
// Its Scan method accepts *scanner.Lexer directly; root's host bridge adapts
// public gotreesitter.ExternalScanner values with zero allocations via an
// offset-0 pointer conversion on ExternalLexer.
type ExternalScanner interface {
	Create() any
	Destroy(payload any)
	Serialize(payload any, buf []byte) int
	Deserialize(payload any, buf []byte)
	Scan(payload any, lexer *scanner.Lexer, validSymbols []bool) bool
}

// HostExternalScanner is implemented by root's zero-allocation adapter around
// a public gotreesitter.ExternalScanner so scanmode.Lookup, Snapshot,
// SameConfig, and custom-scanner equality observe the exact concrete scanner
// value registered or supplied by the caller.
type HostExternalScanner interface {
	ExternalScanner
	UnwrapHostScanner() any
}

// ExternalScannerState holds serialized state for an external scanner between
// incremental parse runs.
type ExternalScannerState struct {
	Data []byte
}

// RunExternalScanner invokes the language's external scanner if present.
func RunExternalScanner(lang *Language, payload any, lexer *scanner.Lexer, validSymbols []bool) bool {
	if lang == nil {
		return false
	}
	sc := lang.externalScanner()
	if sc == nil {
		return false
	}
	return sc.Scan(payload, lexer, validSymbols)
}

// LanguageFields defines the caller-owned exported fields of Language in their
// exact canonical gob wire order. Root's cmd/facadegen reads this type via
// go/ast and go/types to emit gotreesitter.Language and its host accessors.
// Standalone internal/engine unit tests may also construct *Language values
// backed directly by a *LanguageFields via NewLanguage.
type LanguageFields struct {
	LanguageName                   string
	GeneratedByGrammargen          bool
	LanguageVersion                uint32
	SymbolCount                    uint32
	TokenCount                     uint32
	ExternalTokenCount             uint32
	StateCount                     uint32
	LargeStateCount                uint32
	FieldCount                     uint32
	ProductionIDCount              uint32
	SymbolNames                    []string
	SymbolMetadata                 []SymbolMetadata
	FieldNames                     []string
	ParseTable                     [][]uint16
	SmallParseTable                []uint16
	SmallParseTableMap             []uint32
	ParseActions                   []ParseActionEntry
	LargeStateGotos                map[uint64]StateID
	LexModes                       []LexMode
	LexStates                      []LexState
	KeywordLexStates               []LexState
	KeywordCaptureToken            Symbol
	LayoutFallbackLexState         uint16
	HasLayoutFallbackLexState      bool
	FieldMapSlices                 [][2]uint16
	FieldMapEntries                []FieldMapEntry
	AliasSequences                 [][]Symbol
	ProductionSignatures           []ProductionSignature
	PrimaryStateIDs                []StateID
	ReservedWords                  []Symbol
	MaxReservedWordSetSize         uint16
	SupertypeSymbols               []Symbol
	SupertypeMapSlices             [][2]uint16
	SupertypeMapEntries            []Symbol
	HiddenChoicePassthroughSymbols []bool
	Metadata                       LanguageMetadata
	ExternalScanner                ExternalScanner
	ExternalSymbols                []Symbol
	ImmediateTokens                []bool
	ZeroWidthTokens                []bool
	ExternalLexStates              [][]bool
	InitialState                   StateID
	NonTerminalAliasMap            [][]Symbol
}

// LanguageHost provides live read/write access to caller-owned fields of a
// root *gotreesitter.Language without copying sync.Once state or detaching
// caller-mutable fields such as ExternalScanner. Root registers one singleton
// LanguageHost in init().
type LanguageHost struct {
	LanguageName                   func(host unsafe.Pointer) string
	GeneratedByGrammargen          func(host unsafe.Pointer) bool
	LanguageVersion                func(host unsafe.Pointer) uint32
	SymbolCount                    func(host unsafe.Pointer) uint32
	TokenCount                     func(host unsafe.Pointer) uint32
	ExternalTokenCount             func(host unsafe.Pointer) uint32
	StateCount                     func(host unsafe.Pointer) uint32
	LargeStateCount                func(host unsafe.Pointer) uint32
	FieldCount                     func(host unsafe.Pointer) uint32
	ProductionIDCount              func(host unsafe.Pointer) uint32
	SymbolNames                    func(host unsafe.Pointer) []string
	SymbolMetadata                 func(host unsafe.Pointer) []SymbolMetadata
	FieldNames                     func(host unsafe.Pointer) []string
	ParseTable                     func(host unsafe.Pointer) [][]uint16
	SmallParseTable                func(host unsafe.Pointer) []uint16
	SmallParseTableMap             func(host unsafe.Pointer) []uint32
	ParseActions                   func(host unsafe.Pointer) []ParseActionEntry
	LookupLargeStateGoto           func(host unsafe.Pointer, key uint64) (StateID, bool)
	LenLargeStateGotos             func(host unsafe.Pointer) int
	IterLargeStateGotos            func(host unsafe.Pointer, fn func(uint64, StateID) bool)
	SetLargeStateGotos             func(host unsafe.Pointer, m map[uint64]StateID)
	LexModes                       func(host unsafe.Pointer) []LexMode
	LexStates                      func(host unsafe.Pointer) []LexState
	KeywordLexStates               func(host unsafe.Pointer) []LexState
	KeywordCaptureToken            func(host unsafe.Pointer) Symbol
	LayoutFallbackLexState         func(host unsafe.Pointer) (uint16, bool)
	FieldMapSlices                 func(host unsafe.Pointer) [][2]uint16
	FieldMapEntries                func(host unsafe.Pointer) []FieldMapEntry
	AliasSequences                 func(host unsafe.Pointer) [][]Symbol
	ProductionSignatures           func(host unsafe.Pointer) []ProductionSignature
	PrimaryStateIDs                func(host unsafe.Pointer) []StateID
	ReservedWords                  func(host unsafe.Pointer) []Symbol
	MaxReservedWordSetSize         func(host unsafe.Pointer) uint16
	SupertypeSymbols               func(host unsafe.Pointer) []Symbol
	SupertypeMapSlices             func(host unsafe.Pointer) [][2]uint16
	SupertypeMapEntries            func(host unsafe.Pointer) []Symbol
	HiddenChoicePassthroughSymbols func(host unsafe.Pointer) []bool
	Metadata                       func(host unsafe.Pointer) LanguageMetadata
	ExternalScannerRaw             func(host unsafe.Pointer) any
	ExternalSymbols                func(host unsafe.Pointer) []Symbol
	ImmediateTokens                func(host unsafe.Pointer) []bool
	ZeroWidthTokens                func(host unsafe.Pointer) []bool
	ExternalLexStates              func(host unsafe.Pointer) [][]bool
	SetExternalLexStates           func(host unsafe.Pointer, rows [][]bool)
	InitialState                   func(host unsafe.Pointer) StateID
	NonTerminalAliasMap            func(host unsafe.Pointer) [][]Symbol

	WrapExternalScanner   func(raw any) ExternalScanner
	UnwrapExternalScanner func(sc ExternalScanner) any
	UnwrapLanguage        func(v any) *Language
	EncodeGob             func(host unsafe.Pointer, w io.Writer, stripLargeStateGotos bool) error
	EncodeFieldsGob       func(f *LanguageFields, w io.Writer) error
	DecodeGob             func(r io.Reader) (*Language, error)
	HostSizeof            func() int64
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

func currentLanguageHost() *LanguageHost {
	return langHost
}

// NewLanguage constructs a standalone *Language backed directly by fields.
// Primarily used by internal/engine tests and standalone LoadLanguage.
func NewLanguage(fields *LanguageFields) *Language {
	if fields == nil {
		fields = &LanguageFields{}
	}
	return &Language{standalone: fields}
}

// StandaloneFields returns the backing *LanguageFields of a standalone
// *Language (creating one lazily if needed). Only valid when HostPtr() == nil.
func (l *Language) StandaloneFields() *LanguageFields {
	if l == nil {
		return nil
	}
	if l.standalone == nil {
		l.standalone = &LanguageFields{}
	}
	return l.standalone
}

// BindHost marks this embedded Language engine state as bound to its enclosing
// caller-owned *gotreesitter.Language (which embeds engine.Language at offset 0).
func (l *Language) BindHost() {
	if l == nil || l.hasHost.Load() {
		return
	}
	l.hasHost.Store(true)
}

// HostPtr returns the enclosing *gotreesitter.Language pointer, or nil for a
// standalone engine.Language. Because gotreesitter.Language embeds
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
	if h, ok := sc.(HostExternalScanner); ok {
		return h.UnwrapHostScanner()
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
	if l != nil && l.standalone != nil {
		return l.standalone.LanguageName
	}
	return ""
}

func (l *Language) generatedByGrammargen() bool {
	if p := l.hostPtr(); p != nil {
		return langHost.GeneratedByGrammargen(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.GeneratedByGrammargen
	}
	return false
}

func (l *Language) languageVersion() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.LanguageVersion(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.LanguageVersion
	}
	return 0
}

func (l *Language) symbolCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.SymbolCount(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SymbolCount
	}
	return 0
}

func (l *Language) tokenCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.TokenCount(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.TokenCount
	}
	return 0
}

func (l *Language) externalTokenCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalTokenCount(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ExternalTokenCount
	}
	return 0
}

func (l *Language) stateCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.StateCount(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.StateCount
	}
	return 0
}

func (l *Language) largeStateCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.LargeStateCount(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.LargeStateCount
	}
	return 0
}

func (l *Language) fieldCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.FieldCount(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.FieldCount
	}
	return 0
}

func (l *Language) productionIDCount() uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.ProductionIDCount(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ProductionIDCount
	}
	return 0
}

func (l *Language) symbolNames() []string {
	if p := l.hostPtr(); p != nil {
		return langHost.SymbolNames(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SymbolNames
	}
	return nil
}

func (l *Language) symbolMetadata() []SymbolMetadata {
	if p := l.hostPtr(); p != nil {
		return langHost.SymbolMetadata(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SymbolMetadata
	}
	return nil
}

func (l *Language) fieldNames() []string {
	if p := l.hostPtr(); p != nil {
		return langHost.FieldNames(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.FieldNames
	}
	return nil
}

func (l *Language) parseTable() [][]uint16 {
	if p := l.hostPtr(); p != nil {
		return langHost.ParseTable(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ParseTable
	}
	return nil
}

func (l *Language) smallParseTable() []uint16 {
	if p := l.hostPtr(); p != nil {
		return langHost.SmallParseTable(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SmallParseTable
	}
	return nil
}

func (l *Language) smallParseTableMap() []uint32 {
	if p := l.hostPtr(); p != nil {
		return langHost.SmallParseTableMap(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SmallParseTableMap
	}
	return nil
}

func (l *Language) parseActions() []ParseActionEntry {
	if p := l.hostPtr(); p != nil {
		return langHost.ParseActions(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ParseActions
	}
	return nil
}

func (l *Language) lookupLargeStateGotoKey(key uint64) (StateID, bool) {
	if p := l.hostPtr(); p != nil {
		return langHost.LookupLargeStateGoto(p, key)
	}
	if l != nil && l.standalone != nil {
		v, ok := l.standalone.LargeStateGotos[key]
		return v, ok
	}
	return 0, false
}

func (l *Language) lenLargeStateGotos() int {
	if p := l.hostPtr(); p != nil {
		return langHost.LenLargeStateGotos(p)
	}
	if l != nil && l.standalone != nil {
		return len(l.standalone.LargeStateGotos)
	}
	return 0
}

func (l *Language) iterLargeStateGotos(fn func(uint64, StateID) bool) {
	if p := l.hostPtr(); p != nil {
		langHost.IterLargeStateGotos(p, fn)
		return
	}
	if l != nil && l.standalone != nil {
		for k, v := range l.standalone.LargeStateGotos {
			if !fn(k, v) {
				return
			}
		}
	}
}

func (l *Language) copyLargeStateGotos() map[uint64]StateID {
	n := l.lenLargeStateGotos()
	if n == 0 {
		return nil
	}
	if p := l.hostPtr(); p == nil && l != nil && l.standalone != nil {
		return l.standalone.LargeStateGotos
	}
	out := make(map[uint64]StateID, n)
	l.iterLargeStateGotos(func(k uint64, v StateID) bool {
		out[k] = v
		return true
	})
	return out
}

func (l *Language) setLargeStateGotos(m map[uint64]StateID) {
	if p := l.hostPtr(); p != nil {
		langHost.SetLargeStateGotos(p, m)
		return
	}
	if l != nil {
		l.StandaloneFields().LargeStateGotos = m
	}
}

func (l *Language) lexModes() []LexMode {
	if p := l.hostPtr(); p != nil {
		return langHost.LexModes(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.LexModes
	}
	return nil
}

func (l *Language) lexStates() []LexState {
	if p := l.hostPtr(); p != nil {
		return langHost.LexStates(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.LexStates
	}
	return nil
}

func (l *Language) keywordLexStates() []LexState {
	if p := l.hostPtr(); p != nil {
		return langHost.KeywordLexStates(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.KeywordLexStates
	}
	return nil
}

func (l *Language) keywordCaptureToken() Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.KeywordCaptureToken(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.KeywordCaptureToken
	}
	return 0
}

func (l *Language) layoutFallbackLexState() (uint16, bool) {
	if p := l.hostPtr(); p != nil {
		return langHost.LayoutFallbackLexState(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.LayoutFallbackLexState, l.standalone.HasLayoutFallbackLexState
	}
	return 0, false
}

func (l *Language) fieldMapSlices() [][2]uint16 {
	if p := l.hostPtr(); p != nil {
		return langHost.FieldMapSlices(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.FieldMapSlices
	}
	return nil
}

func (l *Language) fieldMapEntries() []FieldMapEntry {
	if p := l.hostPtr(); p != nil {
		return langHost.FieldMapEntries(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.FieldMapEntries
	}
	return nil
}

func (l *Language) aliasSequences() [][]Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.AliasSequences(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.AliasSequences
	}
	return nil
}

func (l *Language) productionSignatures() []ProductionSignature {
	if p := l.hostPtr(); p != nil {
		return langHost.ProductionSignatures(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ProductionSignatures
	}
	return nil
}

func (l *Language) primaryStateIDs() []StateID {
	if p := l.hostPtr(); p != nil {
		return langHost.PrimaryStateIDs(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.PrimaryStateIDs
	}
	return nil
}

func (l *Language) reservedWords() []Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.ReservedWords(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ReservedWords
	}
	return nil
}

func (l *Language) maxReservedWordSetSize() uint16 {
	if p := l.hostPtr(); p != nil {
		return langHost.MaxReservedWordSetSize(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.MaxReservedWordSetSize
	}
	return 0
}

func (l *Language) supertypeSymbols() []Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.SupertypeSymbols(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SupertypeSymbols
	}
	return nil
}

func (l *Language) supertypeMapSlices() [][2]uint16 {
	if p := l.hostPtr(); p != nil {
		return langHost.SupertypeMapSlices(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SupertypeMapSlices
	}
	return nil
}

func (l *Language) supertypeMapEntries() []Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.SupertypeMapEntries(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.SupertypeMapEntries
	}
	return nil
}

func (l *Language) hiddenChoicePassthroughSymbols() []bool {
	if p := l.hostPtr(); p != nil {
		return langHost.HiddenChoicePassthroughSymbols(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.HiddenChoicePassthroughSymbols
	}
	return nil
}

func (l *Language) metadata() LanguageMetadata {
	if p := l.hostPtr(); p != nil {
		return langHost.Metadata(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.Metadata
	}
	return LanguageMetadata{}
}

func (l *Language) externalScannerRaw() any {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalScannerRaw(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ExternalScanner
	}
	return nil
}

func (l *Language) externalScanner() ExternalScanner {
	if p := l.hostPtr(); p != nil {
		raw := langHost.ExternalScannerRaw(p)
		if raw == nil {
			return nil
		}
		return langHost.WrapExternalScanner(raw)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ExternalScanner
	}
	return nil
}

func (l *Language) externalSymbols() []Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalSymbols(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ExternalSymbols
	}
	return nil
}

func (l *Language) immediateTokens() []bool {
	if p := l.hostPtr(); p != nil {
		return langHost.ImmediateTokens(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ImmediateTokens
	}
	return nil
}

func (l *Language) zeroWidthTokens() []bool {
	if p := l.hostPtr(); p != nil {
		return langHost.ZeroWidthTokens(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ZeroWidthTokens
	}
	return nil
}

func (l *Language) externalLexStates() [][]bool {
	if p := l.hostPtr(); p != nil {
		return langHost.ExternalLexStates(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.ExternalLexStates
	}
	return nil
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

func (l *Language) initialState() StateID {
	if p := l.hostPtr(); p != nil {
		return langHost.InitialState(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.InitialState
	}
	return 0
}

func (l *Language) nonTerminalAliasMap() [][]Symbol {
	if p := l.hostPtr(); p != nil {
		return langHost.NonTerminalAliasMap(p)
	}
	if l != nil && l.standalone != nil {
		return l.standalone.NonTerminalAliasMap
	}
	return nil
}

func (l *Language) sameLanguage(other *Language) bool {
	if l == other {
		return true
	}
	if l == nil || other == nil {
		return false
	}
	a, b := l.langName(), other.langName()
	return a != "" && a == b
}
