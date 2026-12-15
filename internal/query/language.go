package query

import (
	"math"
	"sync"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

const (
	// Built-in symbol IDs matching tree-sitter C (C/parser.h, C/language.h:11).
	symError       uint16 = 0xFFFF // ts_builtin_sym_error
	symErrorRepeat uint16 = 0xFFFE // ts_builtin_sym_error_repeat
	SymNeverMatch  uint16 = 0xFFFD // sentinel for lowered unmatchable steps
	wildcardSymbol uint16 = 0      // WILDCARD_SYMBOL (C/query.c:358)

	// ABI version thresholds matching C/language.h:13-14.
	languageVersionMin               uint32 = 13
	languageVersionWithPrimaryStates uint32 = 14
	languageVersionWithReservedWords uint32 = 15
	languageVersionMax               uint32 = 15
)

// SymbolMetadata holds the per-symbol flags query compilation, analysis, and
// cursor execution read (C TSSymbolMetadata).
type SymbolMetadata struct {
	Visible   bool
	Named     bool
	Supertype bool
}

// FieldEntry is one entry of a production's field map (C TSFieldMapEntry).
type FieldEntry = ccore.FieldEntry

// Language holds the immutable language tables that query compilation,
// analysis, and execution read (C TSLanguage).
//
// Callers may share one *Language across queries and goroutines. Query-independent
// lookup maps and parse-table analysis subgraphs are lazily built and cached on
// the Language value.
type Language struct {
	// ABIVersion is the tree-sitter language ABI version. Zero means unspecified
	// (treated as compatible; supertype map checks run when SupertypeMapSlices
	// is populated).
	ABIVersion uint32

	// SymbolCount is the grammar's declared symbol count (excluding alias-only
	// symbols, C TSLanguage.symbol_count). Zero falls back to len(SymbolNames).
	SymbolCount uint32
	TokenCount  uint32
	StateCount  uint32
	FieldCount  uint32

	SymbolNames    []string
	SymbolMetadata []SymbolMetadata
	FieldNames     []string // index 0 is ""

	// PublicSymbolMap maps each internal symbol to its canonical public symbol
	// (C TSLanguage.public_symbol_map). If nil, it is derived from SymbolNames
	// and SymbolMetadata on first use.
	PublicSymbolMap []uint16

	// NonTerminalAliasMap mirrors C ts_non_terminal_alias_map: for a nonterminal
	// symbol that can be aliased to multiple display symbols, lists its possible
	// symbols.
	NonTerminalAliasMap [][]uint16

	// AliasSequences maps [production_id][structural_child_index] -> alias symbol
	// (C ts_language_alias_sequence).
	AliasSequences [][]uint16

	// FieldMapSlices and FieldMapEntries hold per-production field maps
	// (C ts_language_field_map).
	FieldMapSlices  [][2]uint16
	FieldMapEntries []FieldEntry

	// PrimaryStateIDs maps each parse state to its canonical primary state
	// (C TSLanguage.primary_state_ids). If empty, every state is primary.
	PrimaryStateIDs []uint32

	// SupertypeMapSlices and SupertypeMapEntries map each supertype symbol to
	// its valid subtype symbols (C ts_language_subtypes).
	SupertypeMapSlices  [][2]uint16
	SupertypeMapEntries []uint16

	// Tables provides the parse tables for pattern analysis
	// (C ts_language_lookaheads). When nil, parse-table analysis cannot run.
	Tables *ccore.Tables

	initOnce     sync.Once
	publicMap    []uint16
	fieldByName  map[string]uint16
	symbolByName map[publicSymKey]uint16

	analysisCacheOnce sync.Once
	analysisCache     *languageAnalysisCache
}

func (l *Language) ensureInit() {
	l.initOnce.Do(func() {
		total := len(l.SymbolNames)
		if len(l.PublicSymbolMap) >= total {
			l.publicMap = l.PublicSymbolMap
		} else {
			l.publicMap = derivePublicSymbolMap(l.SymbolNames, l.SymbolMetadata)
		}
		l.fieldByName = make(map[string]uint16, len(l.FieldNames))
		for i := 1; i < len(l.FieldNames); i++ {
			if name := l.FieldNames[i]; name != "" {
				if _, exists := l.fieldByName[name]; !exists {
					l.fieldByName[name] = uint16(i)
				}
			}
		}
		l.symbolByName = make(map[publicSymKey]uint16, total)
		for i := 0; i < total && i <= math.MaxUint16; i++ {
			if m := l.symbolMetadata(uint16(i)); m.Visible || m.Supertype {
				key := publicSymKey{name: l.SymbolNames[i], named: m.Named}
				if _, exists := l.symbolByName[key]; !exists {
					// publicMap[i] is publicSymbol(i) without re-entering ensureInit.
					pub := uint16(i)
					if int(pub) < len(l.publicMap) {
						pub = l.publicMap[pub]
					}
					l.symbolByName[key] = pub
				}
			}
		}
	})
}

type publicSymKey struct {
	name  string
	named bool
}

// derivePublicSymbolMap mirrors tree-sitter's ts_symbol_map
// (C TSLanguage.public_symbol_map): visible and supertype symbols that share a
// display name and namedness map to the lowest-numbered such symbol; hidden
// non-supertype symbols map to themselves.
func derivePublicSymbolMap(names []string, meta []SymbolMetadata) []uint16 {
	out := make([]uint16, len(names))
	first := make(map[publicSymKey]uint16, len(names))
	for i, name := range names {
		sym := uint16(i)
		out[i] = sym
		if name == "" || i >= len(meta) {
			continue
		}
		m := meta[i]
		if !m.Visible && !m.Supertype {
			continue
		}
		key := publicSymKey{name: name, named: m.Named}
		if prev, ok := first[key]; ok {
			out[i] = prev
		} else {
			first[key] = sym
		}
	}
	return out
}

func (l *Language) totalSymbolCount() uint32 {
	return uint32(len(l.SymbolNames))
}

func (l *Language) grammarSymbolCount() uint32 {
	if l.SymbolCount > 0 {
		return l.SymbolCount
	}
	return uint32(len(l.SymbolNames))
}

func (l *Language) stateCount() uint32 {
	if l.StateCount > 0 {
		return l.StateCount
	}
	if l.Tables != nil {
		return l.Tables.StateCount
	}
	return 0
}

func (l *Language) tokenCount() uint32 {
	if l.TokenCount > 0 {
		return l.TokenCount
	}
	if l.Tables != nil {
		return l.Tables.TokenCount
	}
	return 0
}

func (l *Language) fieldCount() uint32 {
	if l.FieldCount > 0 {
		return l.FieldCount
	}
	if len(l.FieldNames) > 1 {
		return uint32(len(l.FieldNames) - 1)
	}
	return 0
}

func (l *Language) compatibleVersion() bool {
	if l == nil {
		return false
	}
	if l.ABIVersion == 0 {
		return true
	}
	return l.ABIVersion >= languageVersionMin && l.ABIVersion <= languageVersionMax
}

func (l *Language) hasSupertypeMap() bool {
	if l.ABIVersion != 0 {
		return l.ABIVersion >= languageVersionWithReservedWords
	}
	return len(l.SupertypeMapSlices) > 0
}

// symbolMetadata is C ts_language_symbol_metadata (C/language.c:215).
func (l *Language) symbolMetadata(sym uint16) SymbolMetadata {
	switch sym {
	case symError:
		return SymbolMetadata{Visible: true, Named: true}
	case symErrorRepeat:
		return SymbolMetadata{}
	}
	if int(sym) < len(l.SymbolMetadata) {
		return l.SymbolMetadata[sym]
	}
	return SymbolMetadata{}
}

// PublicSymbol is C ts_language_public_symbol (C/language.c:228).
func (l *Language) PublicSymbol(sym uint16) uint16 {
	return l.publicSymbol(sym)
}

// publicSymbol is C ts_language_public_symbol (C/language.c:228).
func (l *Language) publicSymbol(sym uint16) uint16 {
	if sym == symError {
		return sym
	}
	l.ensureInit()
	if int(sym) < len(l.publicMap) {
		return l.publicMap[sym]
	}
	return sym
}

// symbolName is C ts_language_symbol_name (C/language.c:263).
func (l *Language) symbolName(sym uint16) string {
	switch sym {
	case symError:
		return "ERROR"
	case symErrorRepeat:
		return "_ERROR"
	}
	if int(sym) < len(l.SymbolNames) {
		return l.SymbolNames[sym]
	}
	return ""
}

// symbolForName is C ts_language_symbol_for_name (C/language.c:278).
func (l *Language) symbolForName(name string, isNamed bool) uint16 {
	if isNamed && name == "ERROR" {
		return symError
	}
	l.ensureInit()
	return l.symbolByName[publicSymKey{name: name, named: isNamed}]
}

// fieldNameForID is C ts_language_field_name_for_id (C/language.c:313).
func (l *Language) fieldNameForID(id uint16) string {
	count := l.fieldCount()
	if count > 0 && uint32(id) <= count && int(id) < len(l.FieldNames) {
		return l.FieldNames[id]
	}
	return ""
}

// fieldIDForName is C ts_language_field_id_for_name (C/language.c:325).
func (l *Language) fieldIDForName(name string) uint16 {
	l.ensureInit()
	return l.fieldByName[name]
}

// subtypes is C ts_language_subtypes (C/language.c:127).
func (l *Language) subtypes(supertype uint16) []uint16 {
	if !l.hasSupertypeMap() ||
		uint32(supertype) >= l.totalSymbolCount() ||
		!l.symbolMetadata(supertype).Supertype ||
		int(supertype) >= len(l.SupertypeMapSlices) {
		return nil
	}
	sl := l.SupertypeMapSlices[supertype]
	end := int(sl[0]) + int(sl[1])
	if end > len(l.SupertypeMapEntries) {
		return nil
	}
	return l.SupertypeMapEntries[sl[0]:end]
}

// stateIsPrimary is C ts_language_state_is_primary (C/language.h:202).
func (l *Language) stateIsPrimary(state uint32) bool {
	if l.ABIVersion != 0 && l.ABIVersion < languageVersionWithPrimaryStates {
		return true
	}
	if int(state) < len(l.PrimaryStateIDs) {
		return state == l.PrimaryStateIDs[state]
	}
	return true
}

// aliasAt is C ts_language_alias_at (C/language.h:233).
func (l *Language) aliasAt(prodID uint16, childIndex uint32) uint16 {
	if prodID == 0 || int(prodID) >= len(l.AliasSequences) {
		return 0
	}
	seq := l.AliasSequences[prodID]
	if int(childIndex) >= len(seq) {
		return 0
	}
	return seq[childIndex]
}

// fieldMap is C ts_language_field_map (C/language.h:243).
func (l *Language) fieldMap(prodID uint16) []FieldEntry {
	if l.fieldCount() == 0 || int(prodID) >= len(l.FieldMapSlices) {
		return nil
	}
	sl := l.FieldMapSlices[prodID]
	end := int(sl[0]) + int(sl[1])
	if end > len(l.FieldMapEntries) {
		return nil
	}
	return l.FieldMapEntries[sl[0]:end]
}

// aliasesForSymbol is C ts_language_aliases_for_symbol (C/language.h:260).
func (l *Language) aliasesForSymbol(orig uint16, fallback *[1]uint16) []uint16 {
	if int(orig) < len(l.NonTerminalAliasMap) && len(l.NonTerminalAliasMap[orig]) > 0 {
		return l.NonTerminalAliasMap[orig]
	}
	fallback[0] = l.publicSymbol(orig)
	return fallback[:]
}

// forEachLookahead is C ts_language_lookaheads + ts_lookahead_iterator__next
// (C/language.h:118-198). For each valid symbol in state (in C's exact table
// order), it calls visit with either terminal actions (nextState == 0) or a
// non-terminal goto state (actions == nil). For a non-terminal, a wide goto
// entry in LargeStateGotos is used first when present. Without a wide table,
// a zero initial state permits decoding through the action table: the first
// action's target is used if the index is valid and the first action is a
// shift; otherwise the raw value is kept.
func (l *Language) forEachLookahead(state uint32, visit func(sym uint16, actions []ccore.Action, nextState uint32)) {
	t := l.Tables
	if t == nil {
		return
	}
	tokenCount := l.tokenCount()
	symLimit := int(l.grammarSymbolCount())
	emit := func(sym uint16, val uint16) {
		if uint32(sym) < tokenCount {
			if int(val) < len(t.Actions) {
				visit(sym, t.Actions[val].Actions, 0)
			}
			return
		}
		next := uint32(val)
		if len(t.LargeStateGotos) != 0 {
			if wide := t.LargeStateGotos[uint64(state)<<32|uint64(sym)]; wide != 0 {
				next = wide
			}
		} else if t.InitialState == 0 && int(val) < len(t.Actions) {
			if actions := t.Actions[val].Actions; len(actions) > 0 && actions[0].Type == ccore.ActionShift {
				next = actions[0].State
			}
		}
		if next != 0 {
			visit(sym, nil, next)
		}
	}

	if int(state) < t.DenseLimit {
		if int(state) >= len(t.Dense) {
			return
		}
		row := t.Dense[state]
		limit := len(row)
		if symLimit > 0 && symLimit < limit {
			limit = symLimit
		}
		for sym := 0; sym < limit; sym++ {
			if val := row[sym]; val != 0 {
				emit(uint16(sym), val)
			}
		}
		return
	}
	idx := int(state) - t.SmallBase
	if idx < 0 || idx >= len(t.SmallMap) {
		return
	}
	table := t.Small
	pos := int(t.SmallMap[idx])
	if pos >= len(table) {
		return
	}
	groups := int(table[pos])
	pos++
	for g := 0; g < groups && pos+1 < len(table); g++ {
		val := table[pos]
		count := int(table[pos+1])
		pos += 2
		for k := 0; k < count && pos < len(table); k++ {
			sym := table[pos]
			pos++
			if val != 0 {
				emit(sym, val)
			}
		}
	}
}
