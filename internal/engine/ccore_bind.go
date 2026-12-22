package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"reflect"
	"runtime/metrics"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// Adapter between this package and internal/ccore. It registers its configuration
// with internal/ccore/bind and serves parses through the public parser for both
// certified built-in blobs and custom/grammargen/hand-built languages. A language
// the core cannot serve is refused in ccore.NewParser (internal/ccore/validate.go)
// for the initial state, the state, token and symbol counts, the lex modes and
// the keyword capture symbol.

// The mutex protects language-owned caches.
// It does not retain languages after their callers release them.
var ccoreTablesMu sync.Mutex

type ccoreBinding struct{ _ byte }

var (
	errCcoreBindNotReady = errors.New("ccore: parser bind did not complete")
	errCcoreScannerProbe = errors.New("gotreesitter: external scanner probe panic")
)

type ccoreLanguageTables struct {
	token             *ccoreBinding
	configHash        [32]byte
	err               error
	bindOnce          sync.Once
	bindErr           error
	streamBase        *ccore.Tables
	streamPool        sync.Pool
	streamBindErr     error
	scannerValidated  atomic.Bool
	rootOnly          []string
	pool              sync.Pool
	owner             *Language
	base              *ccore.Tables
	nodes             *ccore.NodeTables
	queryLang         *query.Language
	superByBit        [32]uint16
	hasSupers         bool
	scanner           ExternalScanner
	scannerType       reflect.Type
	scannerKey        []byte
	scannerRegistered bool
	scannerPresent    bool
	scannerError      string
}

// ccoreLanguageTablesForLocked must be called with ccoreTablesMu held.
func ccoreLanguageTablesForLocked(lang *Language) *ccoreLanguageTables {
	var scanner ExternalScanner
	var scannerType reflect.Type
	var key []byte
	var registered bool
	var reason string
	rawSC := lang.externalScannerRaw()
	present := rawSC != nil
	if present {
		scanner, scannerType, key, registered, reason = ccoreScannerSnapshotInfo(lang.externalScanner())
	}
	c := lang.ccoreTables
	if c == nil || c.owner != lang || c.scannerPresent != present || c.scannerRegistered != registered ||
		c.scannerType != scannerType || c.scannerError != reason || !bytes.Equal(c.scannerKey, key) ||
		(present && !registered && reason == "" && !ccoreScannerMatches(c, rawSC)) {
		c = &ccoreLanguageTables{
			owner: lang, base: buildCcoreTables(lang),
			scanner: scanner, scannerType: scannerType, scannerKey: key,
			scannerRegistered: registered, scannerPresent: present, scannerError: reason,
		}
		c.token = &ccoreBinding{}
		c.configHash, c.err = ccoreConfigHashWithTables(lang, c.base)
		if c.scannerError != "" {
			c.err = errors.New(c.scannerError)
		}
		c.rootOnly = ccoreRootOnlyFields(lang)
		c.nodes = ccoreNodeTablesForLocked(lang, c)
		lang.ccoreTables = c
	}
	return c
}

// The action kinds of internal/ccore must equal the root's.
var (
	_ [ccore.ActionShift - uint8(ParseActionShift)]struct{}
	_ [uint8(ParseActionShift) - ccore.ActionShift]struct{}
	_ [ccore.ActionReduce - uint8(ParseActionReduce)]struct{}
	_ [uint8(ParseActionReduce) - ccore.ActionReduce]struct{}
	_ [ccore.ActionAccept - uint8(ParseActionAccept)]struct{}
	_ [uint8(ParseActionAccept) - ccore.ActionAccept]struct{}
	_ [ccore.ActionRecover - uint8(ParseActionRecover)]struct{}
	_ [uint8(ParseActionRecover) - ccore.ActionRecover]struct{}
)

func ccoreTablesFor(lang *Language) *ccore.Tables {
	ccoreTablesMu.Lock()
	defer ccoreTablesMu.Unlock()
	return ccoreLanguageTablesForLocked(lang).base
}

func ccoreLanguageTablesFor(lang *Language) *ccoreLanguageTables {
	ccoreTablesMu.Lock()
	defer ccoreTablesMu.Unlock()
	st := lang.ccoreTables
	if st == nil || st.owner != lang || !ccoreScannerMatches(st, lang.externalScannerRaw()) {
		st = ccoreLanguageTablesForLocked(lang)
	}
	return st
}

func ccoreNodeTablesForBinding(lang *Language, st *ccoreLanguageTables) *ccore.NodeTables {
	ccoreTablesMu.Lock()
	defer ccoreTablesMu.Unlock()
	return ccoreNodeTablesForLocked(lang, st)
}

// The ASCII table markers of internal/ccore must equal the root's.
var (
	_ [lexAsciiNoMatch - ccore.LexAsciiNoMatch]struct{}
	_ [ccore.LexAsciiNoMatch - lexAsciiNoMatch]struct{}
	_ [lexAsciiSkipBit - ccore.LexAsciiSkipBit]struct{}
	_ [ccore.LexAsciiSkipBit - lexAsciiSkipBit]struct{}
)

// ccoreLexStates converts the root's lex states once per language, packing
// all transitions into one contiguous slab.
type lexTransKey struct {
	ptr *LexTransition
	n   int
}

func ccoreLexStates(in []LexState, endStates []bool) []ccore.LexDFAState {
	out := make([]ccore.LexDFAState, len(in))
	if len(in) == 0 {
		return out
	}
	seenCount := make(map[lexTransKey]struct{}, min(len(in), 64))
	totalTrans := 0
	for i := range in {
		ts := in[i].Transitions
		if len(ts) == 0 {
			continue
		}
		key := lexTransKey{ptr: &ts[0], n: len(ts)}
		if _, ok := seenCount[key]; !ok {
			seenCount[key] = struct{}{}
			totalTrans += len(ts)
		}
	}
	var pool []ccore.LexTrans
	if totalTrans > 0 {
		pool = make([]ccore.LexTrans, 0, totalTrans)
	}
	converted := make(map[lexTransKey][]ccore.LexTrans, len(seenCount))
	for i := range in {
		st := &in[i]
		o := ccore.LexDFAState{
			AcceptToken: ccore.Symbol(st.AcceptToken), AcceptPriority: st.AcceptPriority,
			Skip: st.Skip, AcceptEOF: st.AcceptEOF, Default: int32(st.Default), EOF: int32(st.EOF),
		}
		o.AcceptEnd = i < len(endStates) && endStates[i]
		if ts := st.Transitions; len(ts) != 0 {
			key := lexTransKey{ptr: &ts[0], n: len(ts)}
			if shared, ok := converted[key]; ok {
				o.Trans = shared
			} else {
				start := len(pool)
				for _, tr := range ts {
					pool = append(pool, ccore.LexTrans{Lo: tr.Lo, Hi: tr.Hi, Next: int32(tr.NextState), Skip: tr.Skip})
				}
				shared = pool[start:len(pool):len(pool)]
				converted[key] = shared
				o.Trans = shared
			}
		}
		out[i] = o
	}
	return out
}

const (
	ccoreSmallTokenDenseThreshold   = 8
	ccoreCompactSmallTokenThreshold = 12
	ccoreCompactSmallTokenMinTokens = 512
)

func ccoreDenseLimit(lang *Language) int {
	if lang.largeStateCount() > 0 {
		return int(lang.largeStateCount())
	}
	return len(lang.parseTable())
}

func ccoreSmallDenseLookupSymbolLimit(lang *Language) int {
	if lang == nil {
		return 0
	}
	limit := int(lang.tokenCount())
	if lang.generatedByGrammargen() && lang.symbolCount() > lang.tokenCount() {
		limit = int(lang.symbolCount())
	}
	return limit
}

func sortSmallPairs(pairs []ccore.SmallPair) {
	if len(pairs) <= 1 {
		return
	}
	sorted := true
	for i := 1; i < len(pairs); i++ {
		if pairs[i].Sym < pairs[i-1].Sym {
			sorted = false
			break
		}
	}
	if sorted {
		return
	}
	if len(pairs) <= 24 {
		for i := 1; i < len(pairs); i++ {
			cur := pairs[i]
			j := i - 1
			for j >= 0 && pairs[j].Sym > cur.Sym {
				pairs[j+1] = pairs[j]
				j--
			}
			pairs[j+1] = cur
		}
		return
	}
	slices.SortStableFunc(pairs, func(a, b ccore.SmallPair) int {
		if a.Sym < b.Sym {
			return -1
		}
		if a.Sym > b.Sym {
			return 1
		}
		return 0
	})
}

// buildCcoreSmallTables derives dense token rows and sorted overflow pairs for
// small parse states directly from lang's compressed table without constructing
// a legacy Parser or branching on lang.Name (D6).
func buildCcoreSmallTables(lang *Language) (smallTokenLookup [][]uint16, smallLookup [][]ccore.SmallPair) {
	if lang == nil || len(lang.smallParseTableMap()) == 0 || len(lang.smallParseTable()) == 0 {
		return nil, nil
	}
	sptMap := lang.smallParseTableMap()
	table := lang.smallParseTable()
	nStates := len(sptMap)
	hasTokens := lang.tokenCount() > 0

	tokenSpans := make([][2]int, nStates)
	pairSpans := make([][2]int, nStates)
	var tokenSlab []uint16
	var pairPool []ccore.SmallPair
	var statePairs []ccore.SmallPair
	seenOffset := make(map[uint32]int, min(nStates, 256))

	appendStatePairs := func(smallIdx int, pairs []ccore.SmallPair) {
		if len(pairs) == 0 {
			return
		}
		sortSmallPairs(pairs)
		start := len(pairPool)
		pairPool = append(pairPool, pairs...)
		pairSpans[smallIdx] = [2]int{start, len(pairs)}
	}

	collectAllPairs := func(offset uint32) ([]ccore.SmallPair, bool) {
		statePairs = statePairs[:0]
		pos := int(offset)
		groupCount := table[pos]
		pos++
		for i := uint16(0); i < groupCount; i++ {
			if pos+1 >= len(table) {
				return nil, true
			}
			val := table[pos]
			symbolCount := table[pos+1]
			pos += 2
			for j := uint16(0); j < symbolCount; j++ {
				if pos >= len(table) {
					break
				}
				statePairs = append(statePairs, ccore.SmallPair{Sym: table[pos], Val: val})
				pos++
			}
		}
		return statePairs, false
	}

	if !hasTokens {
		for smallIdx, offset := range sptMap {
			if uint64(offset) >= uint64(len(table)) {
				continue
			}
			if prev, ok := seenOffset[offset]; ok {
				pairSpans[smallIdx] = pairSpans[prev]
				continue
			}
			seenOffset[offset] = smallIdx
			if pairs, truncated := collectAllPairs(offset); !truncated {
				appendStatePairs(smallIdx, pairs)
			}
		}
	} else if int(lang.tokenCount()) > ccoreCompactSmallTokenMinTokens {
		// Compact dense rows (trimmed to maxSym+1) keep memory bounded for
		// high-token-count grammars without inspecting lang.Name.
		tokenCount := int(lang.tokenCount())
		threshold := ccoreCompactSmallTokenThreshold
		seen := make([]int, tokenCount)
		for smallIdx, offset := range sptMap {
			// Go-only guard: compare before narrowing; int(offset) wraps on 32-bit.
			if uint64(offset) >= uint64(len(table)) {
				continue
			}
			if prev, ok := seenOffset[offset]; ok {
				tokenSpans[smallIdx] = tokenSpans[prev]
				pairSpans[smallIdx] = pairSpans[prev]
				continue
			}
			seenOffset[offset] = smallIdx
			pos := int(offset)
			groupCount := table[pos]
			pos++
			used := 0
			maxSym := -1
			seenStamp := smallIdx + 1
			countPos := pos
			truncated := false
			for i := uint16(0); i < groupCount; i++ {
				if countPos+1 >= len(table) {
					truncated = true
					break
				}
				symbolCount := table[countPos+1]
				countPos += 2
				for j := uint16(0); j < symbolCount; j++ {
					if countPos >= len(table) {
						break
					}
					sym := int(table[countPos])
					if sym >= 0 && sym < tokenCount && seen[sym] != seenStamp {
						seen[sym] = seenStamp
						used++
						if sym > maxSym {
							maxSym = sym
						}
					}
					countPos++
				}
			}
			if used > threshold {
				rowLen := maxSym + 1
				rowStart := len(tokenSlab)
				if cap(tokenSlab)-rowStart < rowLen {
					newCap := cap(tokenSlab) * 2
					if newCap < rowStart+rowLen {
						newCap = max(rowStart+rowLen, 4096)
					}
					grown := make([]uint16, rowStart+rowLen, newCap)
					copy(grown, tokenSlab)
					tokenSlab = grown
				} else {
					tokenSlab = tokenSlab[:rowStart+rowLen]
				}
				row := tokenSlab[rowStart : rowStart+rowLen]
				tokenSpans[smallIdx] = [2]int{rowStart, rowLen}
				statePairs = statePairs[:0]
				for i := uint16(0); i < groupCount; i++ {
					if pos+1 >= len(table) {
						break
					}
					val := table[pos]
					symbolCount := table[pos+1]
					pos += 2
					for j := uint16(0); j < symbolCount; j++ {
						if pos >= len(table) {
							break
						}
						sym := table[pos]
						if int(sym) < rowLen {
							row[sym] = val
						} else if !truncated {
							statePairs = append(statePairs, ccore.SmallPair{Sym: sym, Val: val})
						}
						pos++
					}
				}
				if !truncated {
					appendStatePairs(smallIdx, statePairs)
				}
			} else if !truncated {
				statePairs = statePairs[:0]
				for i := uint16(0); i < groupCount; i++ {
					if pos+1 >= len(table) {
						break
					}
					val := table[pos]
					symbolCount := table[pos+1]
					pos += 2
					for j := uint16(0); j < symbolCount; j++ {
						if pos >= len(table) {
							break
						}
						statePairs = append(statePairs, ccore.SmallPair{Sym: table[pos], Val: val})
						pos++
					}
				}
				appendStatePairs(smallIdx, statePairs)
			}
		}
	} else {
		threshold := ccoreSmallTokenDenseThreshold
		if lang.generatedByGrammargen() {
			threshold = 0
		}
		symbolLimit := ccoreSmallDenseLookupSymbolLimit(lang)
		if symbolLimit <= 0 {
			for smallIdx, offset := range sptMap {
				if uint64(offset) >= uint64(len(table)) {
					continue
				}
				if prev, ok := seenOffset[offset]; ok {
					pairSpans[smallIdx] = pairSpans[prev]
					continue
				}
				seenOffset[offset] = smallIdx
				if pairs, truncated := collectAllPairs(offset); !truncated {
					appendStatePairs(smallIdx, pairs)
				}
			}
		} else {
			scratch := make([]uint16, symbolLimit)
			touched := make([]int, 0, 64)
			for smallIdx, offset := range sptMap {
				// Go-only guard: compare before narrowing; int(offset) wraps on 32-bit.
				if uint64(offset) >= uint64(len(table)) {
					continue
				}
				if prev, ok := seenOffset[offset]; ok {
					tokenSpans[smallIdx] = tokenSpans[prev]
					pairSpans[smallIdx] = pairSpans[prev]
					continue
				}
				seenOffset[offset] = smallIdx
				pos := int(offset)
				groupCount := table[pos]
				pos++
				used := 0
				truncated := false
				touched = touched[:0]
				statePairs = statePairs[:0]
				for i := uint16(0); i < groupCount; i++ {
					if pos+1 >= len(table) {
						truncated = true
						break
					}
					val := table[pos]
					symbolCount := table[pos+1]
					pos += 2
					for j := uint16(0); j < symbolCount; j++ {
						if pos >= len(table) {
							break
						}
						sym := table[pos]
						if int(sym) < symbolLimit {
							if scratch[sym] == 0 {
								used++
								if val != 0 {
									touched = append(touched, int(sym))
								}
							}
							scratch[sym] = val
						} else {
							statePairs = append(statePairs, ccore.SmallPair{Sym: sym, Val: val})
						}
						pos++
					}
				}
				if used > threshold {
					rowStart := len(tokenSlab)
					if cap(tokenSlab)-rowStart < symbolLimit {
						newCap := cap(tokenSlab) * 2
						if newCap < rowStart+symbolLimit {
							newCap = max(rowStart+symbolLimit, 4096)
						}
						grown := make([]uint16, rowStart+symbolLimit, newCap)
						copy(grown, tokenSlab)
						tokenSlab = grown
					} else {
						tokenSlab = tokenSlab[:rowStart+symbolLimit]
					}
					copy(tokenSlab[rowStart:rowStart+symbolLimit], scratch)
					tokenSpans[smallIdx] = [2]int{rowStart, symbolLimit}
					if !truncated {
						appendStatePairs(smallIdx, statePairs)
					}
				} else if !truncated {
					if pairs, _ := collectAllPairs(offset); len(pairs) > 0 {
						appendStatePairs(smallIdx, pairs)
					}
				}
				for _, idx := range touched {
					scratch[idx] = 0
				}
			}
		}
	}

	if hasTokens {
		smallTokenLookup = make([][]uint16, nStates)
		for i, sp := range tokenSpans {
			if sp[1] > 0 {
				smallTokenLookup[i] = tokenSlab[sp[0] : sp[0]+sp[1] : sp[0]+sp[1]]
			}
		}
	}
	smallLookup = make([][]ccore.SmallPair, nStates)
	for i, sp := range pairSpans {
		if sp[1] > 0 {
			smallLookup[i] = pairPool[sp[0] : sp[0]+sp[1] : sp[0]+sp[1]]
		}
	}
	return smallTokenLookup, smallLookup
}

func buildCcoreTables(lang *Language) *ccore.Tables {
	if lang == nil {
		return &ccore.Tables{}
	}
	smallTokenLookup, smallLookup := buildCcoreSmallTables(lang)
	t := &ccore.Tables{
		TokenCount:             lang.tokenCount(),
		StateCount:             lang.stateCount(),
		InitialState:           uint32(lang.initialState()),
		DenseLimit:             ccoreDenseLimit(lang),
		SmallBase:              int(lang.largeStateCount()),
		Dense:                  lang.parseTable(),
		SmallMap:               lang.smallParseTableMap(),
		Small:                  lang.smallParseTable(),
		SmallTokenLookup:       smallTokenLookup,
		SmallLookup:            smallLookup,
		Names:                  lang.symbolNames(),
		KeywordCapture:         ccore.Symbol(lang.keywordCaptureToken()),
		MaxReservedWordSetSize: lang.maxReservedWordSetSize(),
		ExternalLexStates:      lang.externalLexStates(),
	}
	t.LexStates = ccoreLexStates(lang.lexStates(), lang.lexerEndStates)
	for _, imm := range lang.immediateTokens() {
		if imm {
			t.ImmediateTokens = append([]bool(nil), lang.immediateTokens()...)
			break
		}
	}
	if len(lang.keywordLexStates()) != 0 {
		t.KeywordLexStates = ccoreLexStates(lang.keywordLexStates(), nil)
	}
	if n := lang.lenLargeStateGotos(); n > 0 {
		t.LargeStateGotos = make(map[uint64]uint32, n)
		lang.iterLargeStateGotos(func(k uint64, v StateID) bool {
			t.LargeStateGotos[k] = uint32(v)
			return true
		})
	}
	total := 0
	for i := range lang.parseActions() {
		total += len(lang.parseActions()[i].Actions)
	}
	flat := make([]ccore.Action, 0, total)
	t.Actions = make([]ccore.ActionEntry, len(lang.parseActions()))
	for i := range lang.parseActions() {
		e := &lang.parseActions()[i]
		start := len(flat)
		for _, a := range e.Actions {
			flat = append(flat, ccore.Action{
				Type: uint8(a.Type), State: uint32(a.State), Symbol: ccore.Symbol(a.Symbol),
				ChildCount: a.ChildCount, DynamicPrecedence: a.DynamicPrecedence,
				ProductionID: a.ProductionID, Extra: a.Extra, Repetition: a.Repetition,
			})
		}
		t.Actions[i] = ccore.ActionEntry{Reusable: e.Reusable, Actions: flat[start:len(flat):len(flat)]}
	}
	// The after-whitespace lex states are root-only fields: C's TSLexerMode
	// (runtime 0.27.1) has none, but the core does read them when lexing
	// (internal/ccore/lexer.go picks the lex automaton from
	// afterWhitespaceIndex()). They are copied so that the tables file the
	// golden test writes (internal/ccore/testdata/tables) stays the same
	// bytes, and a language that sets them is certified only when its
	// certificate lists AfterWhitespaceLexState in Checked as checked
	// against pinned C.
	t.LexModes = make([]ccore.LexMode, len(lang.lexModes()))
	for i, m := range lang.lexModes() {
		t.LexModes[i] = ccore.LexMode{
			LexState: m.LexState, ExternalLexState: m.ExternalLexState, ReservedWordSetID: m.ReservedWordSetID,
			AfterWhitespaceLexState: m.AfterWhitespaceLexState, LexStateID: m.LexStateID,
			AfterWhitespaceLexStateID: m.AfterWhitespaceLexStateID, Index: m.LexStateIndex(),
		}
	}
	t.Meta = make([]ccore.SymbolMeta, len(lang.symbolMetadata()))
	for i, m := range lang.symbolMetadata() {
		t.Meta[i] = ccore.SymbolMeta{Visible: m.Visible, Named: m.Named}
	}
	t.Alias = make([][]ccore.Symbol, len(lang.aliasSequences()))
	for i, seq := range lang.aliasSequences() {
		if seq == nil {
			continue
		}
		row := make([]ccore.Symbol, len(seq))
		for j, s := range seq {
			row[j] = ccore.Symbol(s)
		}
		t.Alias[i] = row
	}
	t.ReservedWords = make([]ccore.Symbol, len(lang.reservedWords()))
	for i, s := range lang.reservedWords() {
		t.ReservedWords[i] = ccore.Symbol(s)
	}
	t.ExternalSymbols = make([]ccore.Symbol, len(lang.externalSymbols()))
	for i, s := range lang.externalSymbols() {
		t.ExternalSymbols[i] = ccore.Symbol(s)
	}
	t.Prepare()
	return t
}

// ccoreNodeTablesFor builds, once per language, the field maps and supertype
// bits that the node readers of internal/ccore use.
func ccoreNodeTablesFor(lang *Language) *ccore.NodeTables {
	ccoreTablesMu.Lock()
	defer ccoreTablesMu.Unlock()
	c := ccoreLanguageTablesForLocked(lang)
	return ccoreNodeTablesForLocked(lang, c)
}

func ccoreNodeTablesForLocked(lang *Language, c *ccoreLanguageTables) *ccore.NodeTables {
	if c.nodes != nil {
		return c.nodes
	}
	t := &ccore.NodeTables{Base: c.base, SymbolCount: lang.symbolCount(), FieldSlices: append([][2]uint16(nil), lang.fieldMapSlices()...)}
	t.FieldEntries = make([]ccore.FieldEntry, len(lang.fieldMapEntries()))
	for i, e := range lang.fieldMapEntries() {
		t.FieldEntries[i] = ccore.FieldEntry{FieldID: uint16(e.FieldID), ChildIndex: e.ChildIndex, Inherited: e.Inherited}
	}
	t.SuperBit = make([]uint32, len(lang.symbolNames()))
	for i := range t.SuperBit {
		t.SuperBit[i] = lang.supertypeBit(Symbol(i))
	}
	c.nodes = t
	return t
}

// ccoreBuildConfig constructs a ccore.Config with a fresh per-parser scanner
// hook. When tables declare external symbols without an attached scanner, it
// installs ccoreNoopScannerHook matching C tree-sitter (C/parser.c:653).
func ccoreBuildConfig(tables *ccore.Tables, nodes *ccore.NodeTables, scanner ExternalScanner) (ccore.Config, error) {
	cfg := ccore.Config{Tables: tables, Nodes: nodes}
	if scanner != nil {
		sc, err := newCcoreExtScanner(scanner)
		if err != nil {
			return ccore.Config{}, err
		}
		cfg.Scanner = sc.hook()
	} else if tables != nil && len(tables.ExternalSymbols) > 0 {
		cfg.Scanner = ccoreNoopScannerHook()
	}
	return cfg, nil
}

// ccoreConfig returns the ccore configuration of a language. Each call gets
// its own scanner hook, so that parsers do not share scanner state.
func ccoreConfig(lang *Language) (ccore.Config, error) {
	tables, nodes, scanner, reason := func() (*ccore.Tables, *ccore.NodeTables, ExternalScanner, string) {
		ccoreTablesMu.Lock()
		defer ccoreTablesMu.Unlock()
		c := ccoreLanguageTablesForLocked(lang)
		return c.base, ccoreNodeTablesForLocked(lang, c), c.scanner, c.scannerError
	}()
	if reason != "" {
		return ccore.Config{}, errors.New(reason)
	}
	return ccoreBuildConfig(tables, nodes, scanner)
}

// ccoreBindConfig is bind.Adapter.Config.
func ccoreBindConfig(lang any) (ccore.Config, error) {
	l, ok := lang.(*Language)
	if !ok || l == nil {
		return ccore.Config{}, fmt.Errorf("ccore: want a non-nil *Language, got %T", lang)
	}
	return ccoreConfig(l)
}

// ccoreBindCheckTables is bind.Adapter.CheckTables: it compares the ccore
// Tables of lang with the language's own tables for every state and symbol. It
// returns the number of pairs checked and the number that differ (action index
// or goto).
func ccoreBindCheckTables(lang any) (checked, differ int, err error) {
	l, ok := lang.(*Language)
	if !ok || l == nil {
		return 0, 0, fmt.Errorf("ccore: want a non-nil *Language, got %T", lang)
	}
	t := ccoreTablesFor(l)
	states := int(l.stateCount())
	if states == 0 {
		states = len(l.parseTable()) + len(l.smallParseTableMap())
	}
	row := make([]uint16, l.symbolCount())
	for s := 0; s < states; s++ {
		l.readTableRow(StateID(s), row)
		for sym, cell := range row {
			checked++
			if t.ActionIndex(uint32(s), ccore.Symbol(sym)) != cell ||
				t.Goto(uint32(s), ccore.Symbol(sym)) != uint32(l.gotoTarget(StateID(s), Symbol(sym), cell)) {
				differ++
			}
		}
	}
	return checked, differ, nil
}

func init() {
	ccoreViewsOn.Store(true)
}

// configSum is a 256-bit checksum of 64-bit words. A word enters one of four lanes in
// steps that can be undone, so one changed word always changes the sum. It finds a
// language that was changed after it was loaded. It does not withstand a caller who looks
// for a collision; that caller could as well change the tables after the comparison.
type configSum struct {
	lanes [4]uint64
	words uint64
}

func (c *configSum) u(v uint64) {
	lane := &c.lanes[c.words&3]
	*lane = bits.RotateLeft64((*lane^v)*0x9e3779b97f4a7c15, 29)
	c.words++
}

func (c *configSum) b(v bool) {
	if v {
		c.u(1)
	} else {
		c.u(0)
	}
}

func (c *configSum) s(v string) {
	c.u(uint64(len(v)))
	for ; len(v) >= 8; v = v[8:] {
		c.u(uint64(v[0]) | uint64(v[1])<<8 | uint64(v[2])<<16 | uint64(v[3])<<24 |
			uint64(v[4])<<32 | uint64(v[5])<<40 | uint64(v[6])<<48 | uint64(v[7])<<56)
	}
	var last uint64
	for i := range len(v) {
		last |= uint64(v[i]) << (8 * i)
	}
	c.u(last)
}

func (c *configSum) row(v []uint16) {
	c.u(uint64(len(v)))
	for len(v) >= 4 && c.words&3 != 0 {
		c.u(uint64(v[0]) | uint64(v[1])<<16 | uint64(v[2])<<32 | uint64(v[3])<<48)
		v = v[4:]
	}
	if len(v) >= 16 {
		const mul = 0x9e3779b97f4a7c15
		l0, l1, l2, l3 := c.lanes[0], c.lanes[1], c.lanes[2], c.lanes[3]
		n := len(v) &^ 15
		words := c.words
		for i := 0; i < n; i += 16 {
			w0 := uint64(v[i]) | uint64(v[i+1])<<16 | uint64(v[i+2])<<32 | uint64(v[i+3])<<48
			w1 := uint64(v[i+4]) | uint64(v[i+5])<<16 | uint64(v[i+6])<<32 | uint64(v[i+7])<<48
			w2 := uint64(v[i+8]) | uint64(v[i+9])<<16 | uint64(v[i+10])<<32 | uint64(v[i+11])<<48
			w3 := uint64(v[i+12]) | uint64(v[i+13])<<16 | uint64(v[i+14])<<32 | uint64(v[i+15])<<48
			l0 = bits.RotateLeft64((l0^w0)*mul, 29)
			l1 = bits.RotateLeft64((l1^w1)*mul, 29)
			l2 = bits.RotateLeft64((l2^w2)*mul, 29)
			l3 = bits.RotateLeft64((l3^w3)*mul, 29)
			words += 4
		}
		c.lanes[0], c.lanes[1], c.lanes[2], c.lanes[3] = l0, l1, l2, l3
		c.words = words
		v = v[n:]
	}
	for ; len(v) >= 4; v = v[4:] {
		c.u(uint64(v[0]) | uint64(v[1])<<16 | uint64(v[2])<<32 | uint64(v[3])<<48)
	}
	var last uint64
	for i, x := range v {
		last |= uint64(x) << (16 * i)
	}
	c.u(last)
}

type uint16RowKey struct {
	ptr *uint16
	n   int
}

type smallPairRowKey struct {
	ptr *ccore.SmallPair
	n   int
}

func hashLexTransitions(ts []LexTransition) [4]uint64 {
	const mul = 0x9e3779b97f4a7c15
	var l0, l1, l2, l3 uint64
	i := 0
	for ; i+1 < len(ts); i += 2 {
		t0, t1 := ts[i], ts[i+1]
		l0 = bits.RotateLeft64((l0^(uint64(uint32(t0.Lo))|uint64(uint32(t0.Hi))<<32))*mul, 29)
		l1 = bits.RotateLeft64((l1^(uint64(t0.NextState)<<1|bit(t0.Skip, 0)))*mul, 29)
		l2 = bits.RotateLeft64((l2^(uint64(uint32(t1.Lo))|uint64(uint32(t1.Hi))<<32))*mul, 29)
		l3 = bits.RotateLeft64((l3^(uint64(t1.NextState)<<1|bit(t1.Skip, 0)))*mul, 29)
	}
	if i < len(ts) {
		t0 := ts[i]
		l0 = bits.RotateLeft64((l0^(uint64(uint32(t0.Lo))|uint64(uint32(t0.Hi))<<32))*mul, 29)
		l1 = bits.RotateLeft64((l1^(uint64(t0.NextState)<<1|bit(t0.Skip, 0)))*mul, 29)
	}
	words := uint64(len(ts)) * 2
	return [4]uint64{
		bits.RotateLeft64((l0^words)*mul, 29),
		bits.RotateLeft64((l1^words)*mul, 29),
		bits.RotateLeft64((l2^words)*mul, 29),
		bits.RotateLeft64((l3^words)*mul, 29),
	}
}

func hashUint16Row(row []uint16) [4]uint64 {
	var s configSum
	s.row(row)
	const mul = 0x9e3779b97f4a7c15
	words := s.words
	return [4]uint64{
		bits.RotateLeft64((s.lanes[0]^words)*mul, 29),
		bits.RotateLeft64((s.lanes[1]^words)*mul, 29),
		bits.RotateLeft64((s.lanes[2]^words)*mul, 29),
		bits.RotateLeft64((s.lanes[3]^words)*mul, 29),
	}
}

func hashSmallPairs(row []ccore.SmallPair) [4]uint64 {
	const mul = 0x9e3779b97f4a7c15
	var l0, l1, l2, l3 uint64
	i := 0
	for ; i+3 < len(row); i += 4 {
		p0, p1, p2, p3 := row[i], row[i+1], row[i+2], row[i+3]
		l0 = bits.RotateLeft64((l0^(uint64(p0.Sym)|uint64(p0.Val)<<16))*mul, 29)
		l1 = bits.RotateLeft64((l1^(uint64(p1.Sym)|uint64(p1.Val)<<16))*mul, 29)
		l2 = bits.RotateLeft64((l2^(uint64(p2.Sym)|uint64(p2.Val)<<16))*mul, 29)
		l3 = bits.RotateLeft64((l3^(uint64(p3.Sym)|uint64(p3.Val)<<16))*mul, 29)
	}
	if i < len(row) {
		p := row[i]
		l0 = bits.RotateLeft64((l0^(uint64(p.Sym)|uint64(p.Val)<<16))*mul, 29)
		i++
	}
	if i < len(row) {
		p := row[i]
		l1 = bits.RotateLeft64((l1^(uint64(p.Sym)|uint64(p.Val)<<16))*mul, 29)
		i++
	}
	if i < len(row) {
		p := row[i]
		l2 = bits.RotateLeft64((l2^(uint64(p.Sym)|uint64(p.Val)<<16))*mul, 29)
	}
	words := uint64(len(row))
	return [4]uint64{
		bits.RotateLeft64((l0^words)*mul, 29),
		bits.RotateLeft64((l1^words)*mul, 29),
		bits.RotateLeft64((l2^words)*mul, 29),
		bits.RotateLeft64((l3^words)*mul, 29),
	}
}

func (c *configSum) flags(v []bool) {
	c.u(uint64(len(v)))
	var word uint64
	for i, x := range v {
		if x {
			word |= 1 << (i & 63)
		}
		if i&63 == 63 {
			c.u(word)
			word = 0
		}
	}
	c.u(word)
}

func (c *configSum) sum() (out [32]byte) {
	for range c.lanes {
		c.u(c.words)
	}
	for i, lane := range c.lanes {
		lane = (lane ^ lane>>32) * 0x9e3779b97f4a7c15
		binary.LittleEndian.PutUint64(out[8*i:], lane^lane>>29)
	}
	return out
}

func bit(v bool, shift int) uint64 {
	if v {
		return 1 << shift
	}
	return 0
}

// ccoreConfigHash is the checksum of the language tables and the registered scanner
// chain: slices enter with their lengths, and map keys in order.
func ccoreConfigHash(l *Language) ([32]byte, error) {
	return ccoreConfigHashWithTables(l, ccoreTablesFor(l))
}

func ccoreConfigHashWithTables(l *Language, t *ccore.Tables) ([32]byte, error) {
	w := &configSum{}
	w.s("counts")
	layoutFallback, hasLayoutFallback := l.layoutFallbackLexState()
	for _, v := range []uint32{l.symbolCount(), l.tokenCount(), l.externalTokenCount(), l.stateCount(), l.largeStateCount(), l.fieldCount(), l.productionIDCount(), uint32(l.initialState()), uint32(l.keywordCaptureToken()), uint32(l.maxReservedWordSetSize()), uint32(layoutFallback)} {
		w.u(uint64(v))
	}
	w.b(hasLayoutFallback)
	w.s("names")
	w.u(uint64(len(l.symbolNames())))
	for _, n := range l.symbolNames() {
		w.s(n)
	}
	w.s("metadata")
	w.u(uint64(len(l.symbolMetadata())))
	for _, m := range l.symbolMetadata() {
		w.s(m.SymbolName)
		w.u(bit(m.Visible, 0) | bit(m.Named, 1) | bit(m.Supertype, 2) | bit(m.GeneratedRepeatAux, 3))
	}
	w.s("dense")
	w.u(uint64(len(l.parseTable())))
	for _, row := range l.parseTable() {
		w.row(row)
	}
	w.s("small")
	w.row(l.smallParseTable())
	w.u(uint64(len(l.smallParseTableMap())))
	for _, v := range l.smallParseTableMap() {
		w.u(uint64(v))
	}
	w.s("actions")
	w.u(uint64(len(l.parseActions())))
	for _, e := range l.parseActions() {
		w.u(uint64(len(e.Actions))<<1 | bit(e.Reusable, 0))
		for _, a := range e.Actions {
			w.u(uint64(a.State) | uint64(a.Symbol)<<32 | uint64(a.Type)<<48 | uint64(a.ChildCount)<<56)
			w.u(uint64(uint16(a.DynamicPrecedence)) | uint64(a.ProductionID)<<16 |
				bit(a.Extra, 32) | bit(a.ExtraChain, 33) | bit(a.Repetition, 34))
		}
	}
	w.s("gotos")
	keys := make([]uint64, 0, l.lenLargeStateGotos())
	l.iterLargeStateGotos(func(k uint64, _ StateID) bool {
		keys = append(keys, k)
		return true
	})
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	w.u(uint64(len(keys)))
	for _, k := range keys {
		w.u(k)
		v, _ := l.lookupLargeStateGotoKey(k)
		w.u(uint64(v))
	}
	w.s("lexmodes")
	w.u(uint64(len(l.lexModes())))
	for _, m := range l.lexModes() {
		w.u(uint64(m.LexState) | uint64(m.ExternalLexState)<<16 | uint64(m.ReservedWordSetID)<<32 | uint64(m.AfterWhitespaceLexState)<<48)
		w.u(uint64(m.LexStateID) | uint64(m.AfterWhitespaceLexStateID)<<32)
	}
	transHash := make(map[lexTransKey][4]uint64, min(len(l.lexStates()), 64))
	for pass, states := range [][]LexState{l.lexStates(), l.keywordLexStates()} {
		w.s("lexstates")
		w.u(uint64(pass))
		w.u(uint64(len(states)))
		for _, st := range states {
			w.u(uint64(st.AcceptToken) | uint64(uint16(st.AcceptPriority))<<16 | bit(st.Skip, 32) | bit(st.AcceptEOF, 33))
			w.u(uint64(st.Default))
			w.u(uint64(st.EOF))
			w.u(uint64(len(st.Transitions)))
			if len(st.Transitions) > 2 {
				key := lexTransKey{ptr: &st.Transitions[0], n: len(st.Transitions)}
				h, ok := transHash[key]
				if !ok {
					h = hashLexTransitions(st.Transitions)
					transHash[key] = h
				}
				w.u(h[0])
				w.u(h[1])
				w.u(h[2])
				w.u(h[3])
			} else {
				for _, t := range st.Transitions {
					w.u(uint64(uint32(t.Lo)) | uint64(uint32(t.Hi))<<32)
					w.u(uint64(t.NextState)<<1 | bit(t.Skip, 0))
				}
			}
		}
	}
	var endStates bool
	for i, st := range t.LexStates {
		if st.AcceptEnd {
			if !endStates {
				w.s("builtin-end")
				endStates = true
			}
			w.u(uint64(i))
		}
	}
	w.s("fields")
	w.u(uint64(len(l.fieldMapSlices())))
	for _, sl := range l.fieldMapSlices() {
		w.u(uint64(sl[0]))
		w.u(uint64(sl[1]))
	}
	w.u(uint64(len(l.fieldMapEntries())))
	for _, e := range l.fieldMapEntries() {
		w.u(uint64(e.FieldID))
		w.u(uint64(e.ChildIndex))
		w.b(e.Inherited)
	}
	w.u(uint64(len(l.fieldNames())))
	for _, n := range l.fieldNames() {
		w.s(n)
	}
	w.s("alias")
	w.u(uint64(len(l.aliasSequences())))
	for _, seq := range l.aliasSequences() {
		w.b(seq == nil)
		w.u(uint64(len(seq)))
		for _, s := range seq {
			w.u(uint64(s))
		}
	}
	w.s("symbols")
	for _, v := range [][]Symbol{l.reservedWords(), l.supertypeSymbols(), l.supertypeMapEntries(), l.externalSymbols()} {
		w.u(uint64(len(v)))
		for _, s := range v {
			w.u(uint64(s))
		}
	}
	w.u(uint64(len(l.supertypeMapSlices())))
	for _, sl := range l.supertypeMapSlices() {
		w.u(uint64(sl[0]))
		w.u(uint64(sl[1]))
	}
	w.s("external")
	w.u(uint64(len(l.externalLexStates())))
	for _, row := range l.externalLexStates() {
		w.flags(row)
	}
	w.flags(l.immediateTokens())
	w.flags(l.zeroWidthTokens())
	// The rows that the core reads for small states depend on more of the language than
	// the fields above, for example on who built it. They are hashed as built, so the
	// hash covers what the core reads and not only the inputs listed here.
	w.s("derived")
	w.u(uint64(t.DenseLimit))
	w.u(uint64(t.SmallBase))
	w.u(uint64(len(t.SmallTokenLookup)))
	tokRowHash := make(map[uint16RowKey][4]uint64, min(len(t.SmallTokenLookup), 64))
	for _, row := range t.SmallTokenLookup {
		if len(row) > 4 {
			w.u(uint64(len(row)))
			key := uint16RowKey{ptr: &row[0], n: len(row)}
			h, ok := tokRowHash[key]
			if !ok {
				h = hashUint16Row(row)
				tokRowHash[key] = h
			}
			w.u(h[0])
			w.u(h[1])
			w.u(h[2])
			w.u(h[3])
		} else {
			w.row(row)
		}
	}
	w.u(uint64(len(t.SmallLookup)))
	pairRowHash := make(map[smallPairRowKey][4]uint64, min(len(t.SmallLookup), 64))
	for _, row := range t.SmallLookup {
		w.u(uint64(len(row)))
		if len(row) > 4 {
			key := smallPairRowKey{ptr: &row[0], n: len(row)}
			h, ok := pairRowHash[key]
			if !ok {
				h = hashSmallPairs(row)
				pairRowHash[key] = h
			}
			w.u(h[0])
			w.u(h[1])
			w.u(h[2])
			w.u(h[3])
		} else {
			for _, pr := range row {
				w.u(uint64(pr.Sym) | uint64(pr.Val)<<16)
			}
		}
	}
	w.s("scanner")
	var scannerType string
	var key []byte
	if l.externalScannerRaw() != nil {
		_, typ, snapshot, reason := ccoreScannerSnapshot(l.externalScanner())
		if reason != "" {
			return [32]byte{}, errors.New(reason)
		}
		scannerType, key = typ.String(), snapshot
	}
	w.s(scannerType)
	w.s(string(key))
	return w.sum(), nil
}

// ccoreBindConfigHash is bind.Adapter.ConfigHash.
func ccoreBindConfigHash(lang any) ([32]byte, error) {
	l, ok := lang.(*Language)
	if !ok || l == nil {
		return [32]byte{}, fmt.Errorf("ccore: want a non-nil *Language, got %T", lang)
	}
	return ccoreConfigHash(l)
}

// ccoreRootOnlyFields names the root-only Language fields that this
// language sets. The core reads two of them when lexing:
// internal/ccore/lexer.go picks the after-whitespace lex automaton from
// afterWhitespaceIndex() (LexMode.AfterWhitespaceLexState /
// AfterWhitespaceLexStateID) and reads Tables.ImmediateTokens. It does
// not read ZeroWidthTokens or LayoutFallbackLexState: internal/ccore
// defines no such Tables fields, and those names occur there only in
// certificate bookkeeping (the Checked field documented in
// internal/ccore/certgen and the records in internal/ccore/certified),
// not in any lexing code. A language that sets
// any of these fields is certified only when its certificate explicitly
// lists the field in Checked as checked against pinned C (internal/ccore/
// certgen, export_test.go); a field that is set but not listed is declined.
func ccoreRootOnlyFields(l *Language) []string {
	var out []string
	anyTrue := func(v []bool) bool {
		for _, b := range v {
			if b {
				return true
			}
		}
		return false
	}
	if anyTrue(l.immediateTokens()) {
		out = append(out, "ImmediateTokens")
	}
	if anyTrue(l.zeroWidthTokens()) {
		out = append(out, "ZeroWidthTokens")
	}
	if _, hasLayoutFallback := l.layoutFallbackLexState(); hasLayoutFallback {
		out = append(out, "LayoutFallbackLexState")
	}
	for _, m := range l.lexModes() {
		if m.AfterWhitespaceLexState != 0 || m.AfterWhitespaceLexStateID != 0 {
			out = append(out, "AfterWhitespaceLexState")
			break
		}
	}
	return out
}

// The mode bits of a certificate. They equal internal/ccore/certgen.
const (
	ccoreModeFresh    = certified.Fresh
	ccoreModeRecover  = certified.Recover
	ccoreModeScan     = certified.Scan
	ccoreModeIncr     = certified.Incr
	ccoreModeRanges   = certified.Ranges
	ccoreModeErrReuse = certified.ErrReuse
)

// ccoreTestParserHook is test-only (nil in production): it is called with a
// core parser just before a parse (before true) and after it, when the parser
// goes back to the pool (before false), so a test can make one parse stop or
// panic and reset the parser afterwards.
var ccoreTestParserHook atomic.Pointer[func(cp *ccore.Parser, before bool)]

// ccoreUnset reports whether the core currently has no certificates.
func ccoreUnset() bool {
	return !certified.EverActive() || (len(certified.Blobs) == 0 && certified.Current() == nil)
}

// ccoreRouteEnabled reports whether p can serve parses through internal/ccore.
func (p *Parser) ccoreRouteEnabled() bool {
	return p != nil && p.language != nil
}

// ccoreBlobCertified reports whether the language's blob is in the generated
// certificate list. The list does not change after start, so the answer is kept
// on the language and a later call is one atomic load.
func (l *Language) ccoreBlobCertified() bool {
	switch atomic.LoadUint32(&l.ccoreCertState) {
	case 1:
		return false
	case 2:
		return true
	}
	state := uint32(1)
	if len(certified.Blobs) != 0 {
		if sha, ok := l.GrammarBlobSHA256(); ok {
			if _, ok := certified.Blobs[sha]; ok {
				state = 2
			}
		}
	}
	atomic.StoreUint32(&l.ccoreCertState, state)
	return state == 2
}

// ccoreSource says what produces the tokens of a request: the lexer the core
// has itself (the built-in DFA), a scan provider that the certificate lists
// and that the request qualified (a table-backed provider, which the core calls
// in place of its automaton walk), or an ordinary caller TokenSource stream
// served through internal/ccore's TokenStream seam.
type ccoreSource uint8

const (
	ccoreSourceStream   ccoreSource = iota // a caller's TokenSource stream
	ccoreSourceDFA                         // the built-in DFA
	ccoreSourceProvider                    // a qualified scan provider
)

// Decline reasons. Each is counted in ccoreDeclines.
const (
	ccoreDeclNotCertified = iota
	ccoreDeclNoBinding
	ccoreDeclModeMissing
	ccoreDeclRootOnlyField
	ccoreDeclIncludedRanges
	ccoreDeclObserver
	ccoreDeclWorkLimits
	ccoreDeclInternalParser
	ccoreDeclStopDeadline
	ccoreDeclStopCancelled
	ccoreDeclStopMemory
	ccoreDeclCoreStop
	ccoreDeclPanic
	ccoreDeclScannerChanged
	ccoreDeclDepthLimit
	ccoreDeclConfigChanged
	ccoreDeclScannerRefused
	ccoreDeclProviderNotGranted
	ccoreDeclScannerCheckpoint
	ccoreDeclCount
)

var ccoreDeclineNames = [ccoreDeclCount]string{
	"not_certified", "no_binding", "mode_missing", "root_only_field", "included_ranges", "observer",
	"work_limits", "internal_parser", "stop_deadline", "stop_cancelled", "stop_memory_budget", "core_stop", "panic",
	"scanner_changed", "depth_limit", "config_changed", "scanner_refused", "provider_not_granted", "scanner_checkpoint_incomplete",
}

var (
	ccoreDeclines       [ccoreDeclCount]atomic.Int64
	ccoreServedFresh    atomic.Int64
	ccoreCreatedRecords atomic.Int64
	// Scans that a provider answered for the core, summed over the requests it served.
	ccoreProviderScans atomic.Int64
	// Nanoseconds spent in the core parse and in the conversion (read by the
	// timing test through export_test.go).
	ccoreParseNanos, ccoreConvertNanos, ccoreEditNanos, ccoreCheckNanos atomic.Int64
)

func ccoreRouteCreatedRecords() int64 { return ccoreCreatedRecords.Load() }

func ccoreDecline(reason int) { ccoreDeclines[reason].Add(1) }

func ccoreRouteCounters() (map[string]int64, int64, int64) {
	out := make(map[string]int64)
	for i := range ccoreDeclines {
		if v := ccoreDeclines[i].Load(); v != 0 {
			out[ccoreDeclineNames[i]] = v
		}
	}
	return out, ccoreServedFresh.Load(), ccoreServedIncr.Load()
}

func ccoreRouteIncrFallbacks() map[string]int64 {
	out := make(map[string]int64)
	for i := range ccoreIncrFallbacks {
		if v := ccoreIncrFallbacks[i].Load(); v != 0 {
			out[ccoreIncrFallbackNames[i]] = v
		}
	}
	return out
}

func ccoreBindRootOnlyFields(lang any) []string {
	if l, ok := lang.(*Language); ok && l != nil {
		return ccoreRootOnlyFields(l)
	}
	return nil
}

func ccoreRouteNanos(reset bool) (parse, convert, edit, check int64) {
	if reset {
		return ccoreParseNanos.Swap(0), ccoreConvertNanos.Swap(0), ccoreEditNanos.Swap(0), ccoreCheckNanos.Swap(0)
	}
	return ccoreParseNanos.Load(), ccoreConvertNanos.Load(), ccoreEditNanos.Load(), ccoreCheckNanos.Load()
}

func ccoreRouteLimits(lang any, sourceLen int, softOff bool) (budget, ceiling int64, hooked bool) {
	l, ok := lang.(*Language)
	if !ok || l == nil {
		return 0, 0, false
	}
	p := NewParser(l)
	if softOff {
		p.SetMemoryBudgetBytes(-1)
	}
	lim := p.ccoreLimitsFor(sourceLen)
	return lim.budget, lim.ceiling, lim.active()
}

func nowNanos() int64 { return time.Now().UnixNano() }

// ccoreAdmission is the answer of ccoreAdmitProvider: the language state, the blob hash
// and the modes the blob is certified for.
type ccoreAdmission struct {
	shortcut certified.ShortcutPolicy
	st       *ccoreLanguageTables
	sha      [32]byte
	modes    uint8
	binding  *ccoreBinding // the identity of the binding this request qualified with
	// providers are the scan providers the blob's certificates grant, by identity;
	// provider is the one this request asks the core to use ("" for the core's own walk).
	providers []string
	provider  string
}

func (a *ccoreAdmission) grants(id string) bool {
	for _, p := range a.providers {
		if p == id {
			return true
		}
	}
	return false
}

// ccoreScannerIdentity names the scanner a certificate was checked with. The
// identity is the concrete type name of the scanner value: a certificate holds
// for that type, and the configuration hash binds the same name. The hash also
// covers the scanner's receiver configuration (ccore_scanner.go's
// ccoreScannerSnapshot: the registered snapshot callback's key, encoding the
// receiver's configuration fields). It does not cover
// what a closure captured, a channel, or the state of a lock or of a Language the
// scanner refers to: a scanner that depends on those is outside what a certificate
// authenticates. The route reaches the scanner only through this function.
func ccoreScannerIdentity(sc any) string {
	raw := unwrapAnyScanner(sc)
	if raw == nil {
		return ""
	}
	return reflect.TypeOf(raw).String() // the same text as %T, without an allocation
}

func ccoreScannerType(sc any) string {
	if sc == nil {
		return ""
	}
	return ccoreScannerIdentity(sc)
}

// ccoreFieldsChecked reports whether every root-only field the language sets
// is among the fields a certificate lists as compared with pinned C.
func ccoreFieldsChecked(set []string, checked func(string) bool) bool {
	for _, f := range set {
		if !checked(f) {
			return false
		}
	}
	return true
}

// ccoreLogSink returns the core's log receiver for the parser's logger, or nil
// when the parser has none. C types its log lines: those the lexer writes
// (TSLogTypeLex, C/lexer.c:10-24 and :372) are lex lines, every other line a
// parse line (TSLogTypeParse, C/parser.c:22).
func (p *Parser) ccoreLogSink() func(string) {
	logger := p.logger
	if logger == nil {
		return nil
	}
	return func(msg string) {
		kind := ParserLogParse
		if strings.HasPrefix(msg, "lex_") || strings.HasPrefix(msg, "skip") || strings.HasPrefix(msg, "consume") {
			kind = ParserLogLex
		}
		logger(kind, msg)
	}
}

// ccoreAdmitQuiet checks admission before running a DFA/provider parse and
// returns the applicable modes or the reason the request cannot use the core.
func (p *Parser) ccoreAdmitQuiet() (ccoreAdmission, int, bool) {
	a, reason, ok, _ := p.ccoreAdmitQuietForErr(false)
	return a, reason, ok
}

func (p *Parser) ccoreAdmitQuietForErr(forStream bool) (ccoreAdmission, int, bool, error) {
	var a ccoreAdmission
	lang := p.language
	if lang == nil {
		return a, ccoreDeclNotCertified, false, ErrNoLanguage
	}
	sha, hasSHA := lang.GrammarBlobSHA256()
	a.sha = sha
	if len(p.included) > 0 && len(p.ccoreIncludedRanges()) < len(p.included) {
		return a, ccoreDeclIncludedRanges, false, errors.New("gotreesitter: included ranges could not be normalized for core")
	}
	var cert certified.Cert
	hasCert := false
	if hasSHA {
		cert, hasCert = certified.Blobs[sha]
	}
	tcert := certified.Current()
	excludedByTest := false
	if tcert != nil && hasSHA && tcert.Excluded[sha] {
		tcert = nil
		excludedByTest = true
	}
	if excludedByTest && !hasCert {
		return a, ccoreDeclNotCertified, false, errors.New("gotreesitter: language excluded by test certification")
	}
	st := ccoreLanguageTablesFor(lang)
	if st.err != nil {
		if st.scannerError != "" {
			return a, ccoreDeclScannerRefused, false, st.err
		}
		return a, ccoreDeclNoBinding, false, st.err
	}
	if err := st.checkBind(lang, forStream); err != nil {
		if errors.Is(err, errCcoreScannerProbe) {
			return a, ccoreDeclPanic, false, err
		}
		return a, ccoreDeclNoBinding, false, err
	}
	a.st = st
	var have uint8
	rootBad, scannerBad, configBad := false, false, false
	if hasCert {
		switch {
		case st.scannerPresent && !st.scannerRegistered:
			scannerBad = true
		case ccoreScannerType(lang.externalScannerRaw()) != cert.Scanner:
			scannerBad = true
		case st.configHash != cert.Config:
			configBad = true
		case !ccoreFieldsChecked(st.rootOnly, func(f string) bool {
			for _, c := range cert.Checked {
				if c == f {
					return true
				}
			}
			return false
		}):
			rootBad = true
		default:
			have = cert.Modes
			a.providers = cert.Providers
			a.shortcut = cert.Shortcut
		}
	}
	if tcert != nil {
		if ccoreFieldsChecked(st.rootOnly, func(f string) bool { return tcert.Checked[f] }) {
			have |= tcert.Modes
			if len(tcert.Providers) != 0 {
				a.providers = append(append([]string(nil), a.providers...), tcert.Providers...)
			}
		} else {
			rootBad = true
		}
	}
	if have == 0 && tcert == nil {
		// All languages (built-in, custom, grammargen, hand-built, and modified
		// copies) run on internal/ccore (Q1). Without a certificate proving the
		// incremental reuse invariant (D8), Incr and ErrReuse stay off so
		// incremental edits fall back safely to core:fresh (incr_not_certified).
		have = ccoreModeFresh | ccoreModeRecover | ccoreModeScan | ccoreModeRanges
		a.shortcut = certified.ShortcutOrdinary
	}
	if have == 0 {
		switch {
		case scannerBad:
			return a, ccoreDeclScannerChanged, false, errors.New("gotreesitter: external scanner changed from certificate")
		case configBad:
			return a, ccoreDeclConfigChanged, false, errors.New("gotreesitter: language configuration changed from certificate")
		case rootBad:
			return a, ccoreDeclRootOnlyField, false, errors.New("gotreesitter: unchecked root-only language field")
		}
		return a, ccoreDeclNotCertified, false, errors.New("gotreesitter: language not certified")
	}
	need := ccoreModeFresh | ccoreModeRecover
	if lang.externalScannerRaw() != nil {
		need |= ccoreModeScan
	}
	if have&need != need {
		return a, ccoreDeclModeMissing, false, errors.New("gotreesitter: required parse mode missing")
	}
	if len(p.included) > 0 && have&ccoreModeRanges == 0 {
		return a, ccoreDeclIncludedRanges, false, errors.New("gotreesitter: included ranges mode missing")
	}
	a.modes = have
	a.binding = st.token
	return a, 0, true, nil
}

// ccoreAdmitProvider is ccoreAdmitQuiet that counts the decline reason.
func (p *Parser) ccoreAdmitProvider(id string) (ccoreAdmission, bool) {
	a, ok, _ := p.ccoreAdmitProviderForErr(id, false)
	return a, ok
}

func (p *Parser) ccoreAdmitProviderForErr(id string, forStream bool) (ccoreAdmission, bool, error) {
	a, reason, ok, err := p.ccoreAdmitQuietForErr(forStream)
	if ok && id != "" {
		if a.grants(id) {
			a.provider = id
		} else {
			ok, reason, err = false, ccoreDeclProviderNotGranted, nil
		}
	}
	if !ok {
		ccoreDecline(reason)
	}
	return a, ok, err
}

// ccoreTableProvider is the identity of the table-backed scan provider, as a
// certificate lists it.
const ccoreTableProvider = ccore.TableScanID

// ccoreTableProviderQualifiedErr reports whether the core can serve a request
// carrying ccoreTableProvider, propagating scanner probe panics and scanner
// refusals immediately instead of swallowing them for retry.
func (p *Parser) ccoreTableProviderQualifiedErr() (bool, error) {
	if !p.ccoreRouteEnabled() {
		return false, nil
	}
	a, reason, ok, err := p.ccoreAdmitQuietForErr(false)
	if !ok {
		if reason == ccoreDeclPanic || reason == ccoreDeclScannerRefused {
			ccoreDecline(reason)
			return false, err
		}
		return false, nil
	}
	return a.grants(ccoreTableProvider), nil
}

// ccoreProviderQualified reports whether the core would serve a request that
// carries the scan provider id.
func (p *Parser) ccoreProviderQualified(id string) bool {
	if !p.ccoreRouteEnabled() {
		return false
	}
	a, _, ok := p.ccoreAdmitQuiet()
	return ok && a.grants(id)
}

// ccoreCountProviderDecline counts why a marked table-backed provider source
// fell back to the stream seam.
func (p *Parser) ccoreCountProviderDecline() bool {
	if !p.ccoreRouteEnabled() {
		return false
	}
	a, reason, ok := p.ccoreAdmitQuiet()
	if ok {
		if a.grants(ccoreTableProvider) {
			return false
		}
		ccoreDecline(ccoreDeclProviderNotGranted)
		return true
	}
	ccoreDecline(reason)
	return false
}

// buildCcoreStreamFallbackTables creates a stream-only copy of base when a
// minimal hand-built Language omits LexModes or LexStates (or ExternalScanner)
// because callers parse it exclusively through ParseWithTokenSource.
func buildCcoreStreamFallbackTables(base *ccore.Tables, dropExternal bool) *ccore.Tables {
	if base == nil || base.InitialState != 1 || base.StateCount == 0 || base.StateCount > 65535 {
		return nil
	}
	sb := *base
	if len(sb.LexModes) < int(sb.StateCount) {
		modes := make([]ccore.LexMode, sb.StateCount)
		copy(modes, sb.LexModes)
		sb.LexModes = modes
	}
	if len(sb.LexStates) == 0 {
		sb.LexStates = []ccore.LexDFAState{{Default: -1, EOF: -1}}
	}
	if dropExternal && len(sb.ExternalSymbols) != 0 {
		sb.ExternalSymbols = nil
		sb.ExternalLexStates = nil
	}
	sb.Prepare()
	return &sb
}

// validateTables validates pure immutable language tables once per binding
// inside bindOnce.Do without invoking any user scanner callbacks (so a
// re-entrant or panicking scanner Create/Destroy can neither deadlock nor
// poison bindOnce).
func (st *ccoreLanguageTables) validateTables(lang *Language) {
	st.bindOnce.Do(func() {
		st.bindErr = errCcoreBindNotReady
		st.streamBindErr = errCcoreBindNotReady
		nodes := ccoreNodeTablesForBinding(lang, st)
		cfg := ccore.Config{Tables: st.base, Nodes: nodes}
		if len(st.base.ExternalSymbols) > 0 {
			cfg.Scanner = ccoreNoopScannerHook()
		}
		cp, err := ccore.NewParser(cfg)
		if err == nil {
			st.bindErr = nil
			st.streamBindErr = nil
			if st.scanner == nil {
				st.pool.Put(cp)
			}
			return
		}
		st.bindErr = err
		st.streamBindErr = err
		if !errors.Is(err, ccore.ErrNoLexAutomaton) && !errors.Is(err, ccore.ErrLexModesShort) && !errors.Is(err, ccore.ErrScannerMissing) {
			return
		}
		sb := buildCcoreStreamFallbackTables(st.base, st.scanner == nil)
		if sb == nil {
			return
		}
		scfg := ccore.Config{Tables: sb, Nodes: nodes}
		if len(sb.ExternalSymbols) > 0 {
			scfg.Scanner = ccoreNoopScannerHook()
		}
		if scp, serr := ccore.NewParser(scfg); serr == nil {
			st.streamBase = sb
			st.streamBindErr = nil
			if st.scanner == nil {
				st.streamPool.Put(scp)
			}
		}
	})
}

// probeScanner runs the one-time user scanner probe outside bindOnce.Do with
// panic recovery so a panicking Create/Destroy callback never escapes public
// parse entry points (including pre-reparse unchanged checks and table-v1
// classification) or poisons table initialization.
func (st *ccoreLanguageTables) probeScanner(lang *Language, tables *ccore.Tables) (cp *ccore.Parser, err error) {
	defer func() {
		if r := recover(); r != nil {
			cp = nil
			err = fmt.Errorf("%w: %v", errCcoreScannerProbe, r)
		}
	}()
	cfg, err := ccoreBuildConfig(tables, ccoreNodeTablesForBinding(lang, st), st.scanner)
	if err != nil {
		return nil, err
	}
	return ccore.NewParser(cfg)
}

// checkBind validates immutable tables once per language binding and probes
// user external scanners outside bindOnce.Do so panics or synchronous re-entry
// in scanner callbacks never poison or deadlock table initialization.
func (st *ccoreLanguageTables) checkBind(lang *Language, forStream bool) error {
	st.validateTables(lang)
	var tables *ccore.Tables
	if forStream {
		if st.streamBindErr != nil {
			return st.streamBindErr
		}
		tables = st.streamBase
		if tables == nil {
			tables = st.base
		}
	} else {
		if st.bindErr != nil {
			return st.bindErr
		}
		tables = st.base
	}
	if st.scanner != nil && !st.scannerValidated.Load() {
		cp, err := st.probeScanner(lang, tables)
		if err != nil {
			return err
		}
		if forStream && st.streamBase != nil {
			st.streamPool.Put(cp)
		} else {
			st.pool.Put(cp)
		}
		st.scannerValidated.Store(true)
	}
	return nil
}

// ccoreParser takes a core parser of the language from its pool. Each public
// Parser that runs gets a parser (and a scanner hook) of its own: a parser is
// out of the pool while it parses.
func (st *ccoreLanguageTables) get(lang *Language) (*ccore.Parser, error) {
	if cp, ok := st.pool.Get().(*ccore.Parser); ok {
		return cp, nil
	}
	cfg, err := ccoreBuildConfig(st.base, ccoreNodeTablesForBinding(lang, st), st.scanner)
	if err != nil {
		return nil, err
	}
	return ccore.NewParser(cfg)
}

func (st *ccoreLanguageTables) getForStream(lang *Language) (*ccore.Parser, error) {
	if st.streamBase == nil {
		return st.get(lang)
	}
	if cp, ok := st.streamPool.Get().(*ccore.Parser); ok {
		return cp, nil
	}
	cfg, err := ccoreBuildConfig(st.streamBase, ccoreNodeTablesForBinding(lang, st), st.scanner)
	if err != nil {
		return nil, err
	}
	return ccore.NewParser(cfg)
}

// ccoreLimits are the limits of one request: the soft memory budget, the hard
// ceiling, and whether a timeout or cancellation flag is set.
//
// The soft budget is checked against the core's own accounting, which is
// deterministic: the same input stops at the same place every time. The hard
// ceiling is not: it uses the present engine's heap-growth backstop
// (enterRuntimeMemoryBudget, runtimeMemoryBudgetStopReason), with its source
// size rules, so memory the core does not account for (an external scanner's
// allocations, for example) is seen too.
type ccoreLimits struct {
	budget, ceiling int64
	deadline        bool // a timeout or a cancellation flag is set
}

func (p *Parser) ccoreLimitsFor(sourceLen int) ccoreLimits {
	return ccoreLimits{
		budget:   parseMemoryBudgetForParser(p, sourceLen),
		ceiling:  parseMemoryHardCeilingBytesForParse(p, sourceLen),
		deadline: p.needsParseBudget(),
	}
}

// active reports whether anything limits the parse: a timeout or cancellation
// flag, or a memory budget or hard ceiling. The values are the ones the
// present engine uses (the default budget scaled by the source length, the
// value of GOT_PARSE_MEMORY_BUDGET_MB, SetMemoryBudgetBytes, and the hard
// ceiling of GOT_PARSE_MEMORY_HARD_CEILING_MB, which defaults to 2048 MiB), so
// a parse the core serves stops under the same limits and with the same stop
// reason. Only a parser with every limit switched off runs without the
// progress hook.
func (l ccoreLimits) active() bool { return l.budget > 0 || l.ceiling > 0 || l.deadline }

var ccoreMetricSamplesPool = sync.Pool{
	New: func() any {
		return &[2]metrics.Sample{
			{Name: "/memory/classes/heap/objects:bytes"},
			{Name: "/memory/classes/total:bytes"},
		}
	},
}

// ccoreReadRuntimeHeapAndSys reads live Go heap object bytes and mapped runtime
// bytes via runtime/metrics (the same counters as MemStats.HeapAlloc and
// MemStats.Sys) without runtime.ReadMemStats's stop-the-world pause.
func ccoreReadRuntimeHeapAndSys() (heapAlloc, sys uint64) {
	samples := ccoreMetricSamplesPool.Get().(*[2]metrics.Sample)
	metrics.Read(samples[:])
	if samples[0].Value.Kind() == metrics.KindUint64 {
		heapAlloc = samples[0].Value.Uint64()
	}
	if samples[1].Value.Kind() == metrics.KindUint64 {
		sys = samples[1].Value.Uint64()
	}
	ccoreMetricSamplesPool.Put(samples)
	return heapAlloc, sys
}

// ccoreEnterRuntimeMemoryBudget arms the hard-ceiling heap-growth backstop for
// a core parse using runtime/metrics instead of stop-the-world ReadMemStats.
func (p *Parser) ccoreEnterRuntimeMemoryBudget(bytes int64, sourceLen int) runtimeMemoryBudgetRestore {
	softEnabled := runtimeMemoryBudgetEnabled(p, bytes, sourceLen)
	hardEnabled := runtimeMemoryHardCeilingEnabled(p, sourceLen)
	if p == nil || (!softEnabled && !hardEnabled) {
		return runtimeMemoryBudgetRestore{}
	}
	hardCeiling := int64(0)
	if hardEnabled {
		hardCeiling = parseMemoryHardCeilingBytesForParse(p, sourceLen)
	}
	restore := runtimeMemoryBudgetRestore{
		parser:       p,
		budget:       p.parseRuntimeMemoryBudgetBytes,
		baseline:     p.parseRuntimeMemoryBaselineBytes,
		baselineSys:  p.parseRuntimeMemoryBaselineSys,
		poll:         p.parseRuntimeMemoryPoll,
		volumeAtPoll: p.parseRuntimeMemoryVolumeAtPoll,
		hardCeiling:  p.parseRuntimeMemoryHardCeilingBytes,
	}
	heapAlloc, sys := ccoreReadRuntimeHeapAndSys()
	if softEnabled {
		p.parseRuntimeMemoryBudgetBytes = bytes
	} else {
		p.parseRuntimeMemoryBudgetBytes = 0
	}
	p.parseRuntimeMemoryBaselineBytes = heapAlloc
	p.parseRuntimeMemoryBaselineSys = sys
	p.parseRuntimeMemoryPoll = 0
	p.parseRuntimeMemoryVolumeAtPoll = 0
	p.parseRuntimeMemoryHardCeilingBytes = hardCeiling
	return restore
}

func (p *Parser) ccoreRuntimeMemoryBudgetStopReason(volumeBytes uint64) ParseStopReason {
	if p == nil || (p.parseRuntimeMemoryBudgetBytes <= 0 && p.parseRuntimeMemoryHardCeilingBytes <= 0) {
		return ParseStopNone
	}
	p.parseRuntimeMemoryPoll++
	forced := runtimeMemoryVolumeForcesPoll(volumeBytes, p.parseRuntimeMemoryVolumeAtPoll)
	if !forced && p.parseRuntimeMemoryPoll&runtimeMemoryPollMask(p.parseRuntimeMemoryBudgetBytes) != 0 {
		return ParseStopNone
	}
	p.parseRuntimeMemoryVolumeAtPoll = volumeBytes
	return p.ccoreRuntimeMemoryBudgetStopReasonNow()
}

func (p *Parser) ccoreRuntimeMemoryBudgetStopReasonNow() ParseStopReason {
	if p == nil || p.parseRuntimeMemoryHardCeilingBytes <= 0 {
		return ParseStopNone
	}
	heapAlloc, sys := ccoreReadRuntimeHeapAndSys()
	heapGrowth := runtimeMemoryGrowth(heapAlloc, p.parseRuntimeMemoryBaselineBytes)
	sysGrowth := runtimeMemoryGrowth(sys, p.parseRuntimeMemoryBaselineSys)
	if ceiling := p.parseRuntimeMemoryHardCeilingBytes; ceiling > 0 && heapGrowth >= uint64(ceiling) {
		return p.noteRuntimeMemoryBudgetStop(parseMemoryBudgetStopSourceHardCeiling, heapGrowth, sysGrowth)
	}
	return ParseStopNone
}

// ccorePoll is the one stop test: the soft memory budget against the
// footprint, then the heap-growth backstop of the hard ceiling (sampled via
// runtime/metrics when external callbacks can allocate outside the ledger, or
// checked directly against the ledger footprint for pure-DFA core parses),
// then the deadline and the cancellation flag.
//
// now asks for a real heap sample (ccoreRuntimeMemoryBudgetStopReasonNow)
// instead of the sampled check. The route asks once, after the conversion and
// before it publishes a tree, so that a parse with few polls (one large scanner
// token, say) cannot end with the heap above the ceiling without the route
// having looked.
func (p *Parser) ccorePoll(l ccoreLimits, footprint uint64, now bool) ParseStopReason {
	if l.budget > 0 && footprint >= uint64(l.budget) {
		return p.noteMemoryBudgetStop(parseMemoryBudgetStopSourceArena)
	}
	if l.ceiling > 0 {
		if p.parseRuntimeMemoryHardCeilingBytes > 0 {
			var r ParseStopReason
			if now {
				r = p.ccoreRuntimeMemoryBudgetStopReasonNow()
			} else {
				r = p.ccoreRuntimeMemoryBudgetStopReason(footprint)
			}
			if r != ParseStopNone {
				return r
			}
		} else if footprint >= uint64(l.ceiling) {
			return p.noteRuntimeMemoryBudgetStop(parseMemoryBudgetStopSourceHardCeiling, footprint, 0)
		}
	}
	if l.deadline {
		return p.activeParseStopReason()
	}
	return ParseStopNone
}

func ccoreStopDecline(r ParseStopReason) {
	switch r {
	case ParseStopTimeout:
		ccoreDecline(ccoreDeclStopDeadline)
	case ParseStopCancelled:
		ccoreDecline(ccoreDeclStopCancelled)
	case ParseStopMemoryBudget:
		ccoreDecline(ccoreDeclStopMemory)
	default:
		ccoreDecline(ccoreDeclCoreStop)
	}
}

// ccorePoolKeepBytes bounds what a pooled core parser keeps: a parser whose
// buffers and store pages hold more than this after a request is dropped
// instead of pooled.
const ccorePoolKeepBytes = 32 << 20

// ccoreTestAccountHook is test-only (nil in production): when a request ends it
// receives the ledger's Base (the capacity the request started with), its Alloc
// (every array made for it since) and the bytes the conversion reserved for the
// public arena.
var ccoreTestAccountHook atomic.Pointer[func(base, alloc, arenaCharged, arenaHeld int64)]

// ccoreTestScanEvery is test-only (0 in production): when set it replaces the number
// of scanner callbacks between two forced limit checks (a cost measurement switches the
// check off with a very large value).
var ccoreTestScanEvery atomic.Int64

// ccoreTestPollHook is test-only (nil in production): it receives every
// (total, sample) pair the route's limit check sees, in order, and whether the
// public tree is being built (the core's parse has ended).
var ccoreTestPollHook atomic.Pointer[func(total int64, sample bool, converting bool)]

// ccoreTestReduceCheck is test-only (false in production): when set, every core parser a
// request leases compares each linear reduction with the general walk (a difference panics).
var ccoreTestReduceCheck atomic.Bool

// ccoreTestConvertHook is test-only (nil in production): it is called every
// 1024 nodes of a conversion with the node count, so a test can make it panic.
var ccoreTestConvertHook atomic.Pointer[func(count int)]

// ccoreMaxDepth bounds legacy depth probes; unified trees are iterative.
const ccoreMaxDepth = 20000

// ccoreConvEnd records publication storage charged against the ledger.
// Tests read it through ccoreTestAccountHook.
type ccoreConvEnd struct {
	arenaCharged int64
	arenaHeld    int64
}

// ccoreStateNone is C's TS_TREE_STATE_NONE sentinel for a fragile node without a parse state.
const ccoreStateNone = StateID(65535)

// ccoreOwnerOf returns the core treeOwner of t, or nil for non-core/borrowed trees.
func (t *Tree) ccoreOwnerOf() *treeOwner {
	if t == nil || t.owner == nil || t.owner.synthetic != nil {
		return nil
	}
	return t.owner
}

// ccoreTablesOf returns the core tables of t, or nil for a non-core tree.
func (t *Tree) ccoreTablesOf() *ccore.Tables {
	if o := t.ccoreOwnerOf(); o != nil {
		return o.tables
	}
	return nil
}

// ccoreLink returns the core tree owned by t, or nil when t has none.
func (t *Tree) ccoreLink() *ccore.Tree {
	if o := t.ccoreOwnerOf(); o != nil {
		return o.ct
	}
	return nil
}

// ccoreDiffChangedRanges calls the port of ts_tree_get_changed_ranges
// (C/tree.c:114) directly on the core trees without creating public nodes.
func ccoreDiffChangedRanges(oldTree, newTree *Tree) ([]Range, bool) {
	old, next := oldTree.ccoreOwnerOf(), newTree.ccoreOwnerOf()
	if old == nil || next == nil || old.tables == nil || old.tables != next.tables ||
		old.broken || next.broken || old.overlay != nil || next.overlay != nil ||
		old.offset != nil || next.offset != nil ||
		old.edits != len(oldTree.edits) || next.edits != len(newTree.edits) {
		return nil, false
	}
	ranges, ok := ccore.ChangedRanges(old.ct, next.ct, old.tables,
		ccoreRangesOf(oldTree.includedRanges), ccoreRangesOf(newTree.includedRanges))
	if len(ranges) == 0 {
		return nil, ok
	}
	out := make([]Range, len(ranges))
	for i, r := range ranges {
		out[i] = Range{
			StartByte: r.StartByte, EndByte: r.EndByte,
			StartPoint: Point{Row: r.StartRow, Column: r.StartCol},
			EndPoint:   Point{Row: r.EndRow, Column: r.EndCol},
		}
	}
	return out, true
}

func ccoreRangesOf(ranges []Range) []ccore.Range {
	if len(ranges) == 0 {
		return nil
	}
	out := make([]ccore.Range, len(ranges))
	for i, r := range ranges {
		out[i] = ccore.Range{
			StartByte: r.StartByte, EndByte: r.EndByte,
			StartRow: r.StartPoint.Row, StartCol: r.StartPoint.Column,
			EndRow: r.EndPoint.Row, EndCol: r.EndPoint.Column,
		}
	}
	return out
}

// ccoreRoot is the core root of the public tree after the edits carried so far;
// ok is false when the tree has no usable core tree.
func (t *Tree) ccoreRoot() (root ccore.Handle, ok bool) {
	ct := t.ccoreLink()
	if ct == nil || ct.Released() {
		return 0, false
	}
	return ct.Root(), true
}

func (p *Parser) ccoreRun(adm ccoreAdmission, source []byte, old *ccore.Tree) (tree *Tree, ok bool, redo bool, runErr error) {
	return p.ccoreRunWithStream(adm, source, old, nil)
}

func (p *Parser) ccoreRunWithStream(adm ccoreAdmission, source []byte, old *ccore.Tree, stream *ccoreStreamAdapter) (tree *Tree, ok bool, redo bool, runErr error) {
	st, blob := adm.st, adm.sha
	lang := p.language
	var cp *ccore.Parser
	var err error
	if stream != nil {
		cp, err = st.getForStream(lang)
	} else {
		cp, err = st.get(lang)
	}
	if err != nil {
		ccoreDecline(ccoreDeclNoBinding)
		return nil, false, false, err
	}
	keep := true // the parser may go back to the pool
	stopped := ParseStopNone
	converting := false
	defer func() {
		if r := recover(); r != nil {
			tree, ok, redo, keep = nil, false, false, false
			ccoreDecline(ccoreDeclPanic)
			runErr = fmt.Errorf("gotreesitter: parse panic: %v", r)
		}
		func() {
			defer func() { _ = recover() }() // a scanner that panics again while closing
			cp.Ledger().SetPoll(nil)
			cp.FinishScanner()
		}()
		if stopped == ParseStopMemoryBudget || cp.BufferBytes() > ccorePoolKeepBytes {
			keep = false
		}
		if keep {
			cp.Reset() // the arena is reset before the call returns
			if h := ccoreTestParserHook.Load(); h != nil {
				(*h)(cp, false)
			}
			if stream != nil && st.streamBase != nil {
				st.streamPool.Put(cp)
			} else {
				st.pool.Put(cp)
			}
		}
	}()
	if sink := p.ccoreLogSink(); sink != nil {
		cp.SetLogger(sink)
		defer cp.SetLogger(nil) // a pooled parser keeps no consumer's logger
	}
	if obs := p.ambiguityProfile.Observer(); obs != nil {
		cp.SetAmbiguityObserver(obs)
		defer cp.SetAmbiguityObserver(nil) // a pooled parser keeps no consumer's profile
	}
	if cb := p.progressCallback(); cb != nil {
		// C's progress callback (C/parser.c:1590-1597). A true answer stops the parse
		// as a raised cancellation flag does: the stop is marked on the parser and the
		// core returns an empty stopped tree directly.
		cp.SetProgress(func(offset uint32, hasError bool) bool {
			if cb(ParseState{CurrentByteOffset: offset, HasError: hasError}) {
				p.markActiveParseStopped(ParseStopCancelled)
				stopped = ParseStopCancelled
				return true
			}
			return false
		})
		defer cp.SetProgress(nil)
	}
	if p.parseWorkLimits.configured() {
		cp.SetWorkLimits(ccore.WorkLimits{
			IterationLimit: p.parseWorkLimits.IterationLimit,
			NodeLimit:      p.parseWorkLimits.NodeLimit,
		})
		defer cp.SetWorkLimits(ccore.WorkLimits{})
	}
	cp.SetReduceCheck(ccoreTestReduceCheck.Load())
	// An explicit certificate can cover shortcut reuse independently of
	// the fresh forest route. Historical certificates retain their route.
	shortcutQualified := adm.modes&certified.Incr != 0 &&
		(adm.shortcut == certified.ShortcutTokenStable ||
			adm.shortcut == certified.ShortcutTokenStableLength ||
			adm.shortcut == certified.ShortcutDefault && adm.modes&certified.Forest == 0)
	lengthShortcutQualified := adm.modes&certified.Incr != 0 && adm.shortcut == certified.ShortcutTokenStableLength
	shortcutEnabled := !ccoreTestShortcutOff.Load()
	cp.SetShortcut(stream == nil && shortcutEnabled && shortcutQualified)
	cp.SetLengthShortcut(stream == nil && shortcutEnabled && lengthShortcutQualified)
	if h := ccoreTestParserHook.Load(); h != nil {
		(*h)(cp, true)
	}
	lim := p.ccoreLimitsFor(len(source))
	if lim.active() {
		prevMemDiag := p.parseMemoryBudgetDiag
		prevMemDiagActive := p.parseMemoryBudgetDiagActive
		p.parseMemoryBudgetDiag = parseMemoryBudgetDiagnostic{}
		p.parseMemoryBudgetDiagActive = true
		defer func() {
			p.parseMemoryBudgetDiag = prevMemDiag
			p.parseMemoryBudgetDiagActive = prevMemDiagActive
		}()
		// Pure-DFA core parses with no external callbacks account for every
		// allocation on the shared ledger, so the hard ceiling is checked
		// directly against the ledger footprint without sampling process heap
		// metrics. When an external scanner, observer, or scan provider can
		// allocate outside the ledger, arm the non-STW runtime/metrics heap
		// backstop so unaccounted heap growth still trips the hard ceiling.
		if st.scanner != nil || p.logger != nil || p.progressCallback() != nil || p.ambiguityProfile != nil || adm.provider != "" || stream != nil {
			restoreHeap := p.ccoreEnterRuntimeMemoryBudget(lim.budget, len(source))
			defer restoreHeap.restore()
		}
		// One ledger serves the core and the conversion: every array either allocates
		// is reserved in it before it is made, and this closure is the one limit check.
		cp.Ledger().SetPoll(func(total int64, sample bool) bool {
			if h := ccoreTestPollHook.Load(); h != nil {
				(*h)(total, sample, converting)
			}
			if r := p.ccorePoll(lim, uint64(total), sample); r != ParseStopNone {
				stopped = r
				return false
			}
			return true
		})
		// Between two forced heap samples at most as many scanner callbacks run as the
		// present engine lets dispatches run between two of its own samples.
		every := int(runtimeMemoryPollMask(lim.budget)) + 1
		if o := ccoreTestScanEvery.Load(); o != 0 {
			every = int(o)
		}
		cp.SetScanCheckEvery(every)
	}
	t0 := nowNanos()
	var scan ccore.ScanProvider // nil: the core walks its own automaton
	var tableScan *ccore.TableScan
	var ct *ccore.Tree
	var stop string
	var resultErr bool
	if stream != nil {
		stream.led = cp.Ledger()
		if lim.deadline {
			stream.checkStop = func() bool {
				if r := p.activeParseStopReason(); r != ParseStopNone {
					stopped = r
					return true
				}
				return false
			}
		}
		ct, stop = cp.ParseWithIncludedStream(source, p.ccoreIncludedRanges(), ccore.TokenStreamFunc(stream.nextToken))
	} else {
		if adm.provider == ccore.TableScanID {
			tableScan = ccore.NewTableScan(st.base, source)
			scan = tableScan
		}
		ct, stop, resultErr = ccoreParseCore(cp, old, source, scan, p.ccoreIncludedRanges(), adm.modes&ccoreModeErrReuse != 0)
	}
	if tableScan != nil {
		ccoreProviderScans.Add(int64(tableScan.Calls()))
	}
	t1 := nowNanos()
	ccoreParseNanos.Add(t1 - t0)
	ccoreCreatedRecords.Add(int64(cp.CreatedRecords()))
	retained := false // the public tree keeps ct; every other exit releases it
	defer func() {
		if ct != nil && !retained {
			ct.Release()
		}
	}()
	if stop != "" || ct == nil || ct.Root() == 0 {
		if stopped != ParseStopNone {
			return p.ccoreStoppedTree(source, lang, st, stopped, lim, p.included, cp), true, false, nil
		} else if stop == ccore.StopIterationLimit {
			return p.ccoreStoppedTree(source, lang, st, ParseStopIterationLimit, lim, p.included, cp), true, false, nil
		} else if stop == ccore.StopNodeLimit {
			return p.ccoreStoppedTree(source, lang, st, ParseStopNodeLimit, lim, p.included, cp), true, false, nil
		} else if stop == ccore.StopScannerCheckpoint {
			ccoreDecline(ccoreDeclScannerCheckpoint)
		} else {
			ccoreDecline(ccoreDeclCoreStop)
		}
		if stop != "" {
			return nil, false, false, fmt.Errorf("gotreesitter: core parse stopped: %s", stop)
		}
		return nil, false, false, errors.New("gotreesitter: core parse did not complete")
	}

	if resultErr {
		ccoreIncrFallback(ccoreIncrResultError)
		return nil, false, true, nil
	}

	// The parser's arena and buffers stay live while the public tree is built; the
	// conversion reserves its own arrays in the same ledger, on top of the core's.
	var end ccoreConvEnd
	converting = true
	var included []Range
	if len(p.included) > 0 {
		var ok bool
		included, ok = ccore.Make[Range](cp.Ledger(), len(p.included))
		if !ok {
			if stopped != ParseStopNone {
				return p.ccoreStoppedTree(source, lang, st, stopped, lim, p.included, cp), true, false, nil
			}
			ccoreStopDecline(stopped)
			return nil, false, false, errors.New("gotreesitter: core parse did not complete")
		}
		copy(included, p.included)
	}
	_ = blob
	built := ccorePublishTree(ct, source, lang, st, cp.Ledger(), &end)
	ccoreConvertNanos.Add(nowNanos() - t1)
	if h := ccoreTestAccountHook.Load(); h != nil {
		(*h)(cp.Ledger().Base, cp.Ledger().Alloc, end.arenaCharged, end.arenaHeld)
	}
	if built == nil {
		if stopped != ParseStopNone {
			return p.ccoreStoppedTree(source, lang, st, stopped, lim, p.included, cp), true, false, nil
		}
		ccoreStopDecline(stopped)
		return nil, false, false, errors.New("gotreesitter: core parse did not complete")
	}
	retained = true
	built.includedRanges = included
	if cp.ShortcutTaken() {
		ccoreShortcutReparses.Add(1)
	}
	built.owner.budget = lim.budget
	built.owner.incremental = old != nil
	built.owner.fromStream = stream != nil
	built.owner.reusedNodes, built.owner.reusedBytes, _ = cp.ReuseStats()
	rt := built.ensureParseRuntime()
	rt.StopReason = ParseStopAccepted
	rt.SourceLen = uint32(len(source))
	rt.ExpectedEOFByte = uint32(len(source))
	if n := len(included); n != 0 {
		rt.ExpectedEOFByte = included[n-1].EndByte
	}
	if root := built.root; root != nil {
		rt.RootEndByte = root.EndByte()
	}
	rt.IncrementalOldTreeReuseRoute = old != nil
	rt.MemoryBudgetBytes = lim.budget
	rt.Iterations = cp.Operations()
	if p.parseWorkLimits.configured() {
		rt.IterationLimit = p.parseWorkLimits.IterationLimit
		rt.NodeLimit = p.parseWorkLimits.NodeLimit
	}
	rt.MaxStacksSeen = cp.MaxVersions()
	rt.TokensConsumed = uint64(cp.Tokens())
	rt.MultiStackTokens = uint64(cp.MultiTokens())
	rt.MultiStackIterations = cp.MultiOperations()
	rt.SingleStackTokens = rt.TokensConsumed - rt.MultiStackTokens
	if stream != nil {
		rt.LastTokenEndByte = stream.lastEndByte
		rt.LastTokenSymbol = stream.lastSymbol
		rt.LastTokenWasEOF = stream.lastWasEOF
		rt.TokenSourceEOFEarly = stream.eofEarly
		if stream.eofEarly && rt.StopReason == ParseStopAccepted {
			rt.StopReason = ParseStopTokenSourceEOF
		}
		rt.Truncated = rt.RootEndByte < rt.ExpectedEOFByte
		if rt.Truncated && !stream.eofEarly && parserTailAllowsCleanAcceptance(source, rt.RootEndByte, rt.ExpectedEOFByte, included) {
			rt.Truncated = false
		}
	} else if cp.ScannedBuiltinEnd() {
		rt.Truncated = rt.RootEndByte < rt.ExpectedEOFByte
		if rt.Truncated && rt.StopReason == ParseStopAccepted {
			rt.StopReason = ParseStopAcceptedPrefix
		}
		markTruncatedTreeHasError(*rt, built.root)
	} else if cp.AcceptedNonEOF() {
		rt.Truncated = rt.RootEndByte < rt.ExpectedEOFByte
		if rt.Truncated && parserTailAllowsCleanAcceptance(source, rt.RootEndByte, rt.ExpectedEOFByte, included) {
			rt.Truncated = false
		}
		if rt.Truncated && rt.StopReason == ParseStopAccepted {
			rt.StopReason = ParseStopAcceptedPrefix
		}
		markTruncatedTreeHasError(*rt, built.root)
	}
	return built, true, false, nil
}

// ccoreStoppedTree returns an empty ERROR tree backed by an immutable static
// core record for a parse stopped early by timeout, cancellation, progress
// callback, memory budget, depth limit, or work limit. C returns NULL on a
// stop (C/parser.c:1581-1597); the public Go API returns a non-nil Tree whose
// ParseStopReason and ParseStoppedEarly report the stop and whose ERROR root
// covers zero bytes.
func (p *Parser) ccoreStoppedTree(source []byte, lang *Language, st *ccoreLanguageTables, reason ParseStopReason, lim ccoreLimits, included []Range, cp *ccore.Parser) *Tree {
	ct := ccore.NewStoppedTree()
	nt := st.nodes
	if nt == nil {
		nt = ccoreNodeTablesForBinding(lang, st)
	}
	rd := ccore.NewNodeReader(ct.Reader(), nt)
	owner := &treeOwner{
		ct:      ct,
		rd:      rd,
		tables:  st.base,
		binding: st.token,
		lang:    lang,
		curLen:  int64(len(source)),
		budget:  lim.budget,
		broken:  true,
	}
	owner.rootForceHasError.Store(true)
	root := &Node{
		owner: owner,
		val:   rd.RootNode(ct.Root()),
	}
	owner.root = root
	owner.made.Store(1)
	var ranges []Range
	if len(included) > 0 {
		ranges = append([]Range(nil), included...)
	}
	t := &Tree{
		root:           root,
		owner:          owner,
		source:         source,
		sourceEncoding: InputEncodingUTF8,
		language:       lang,
		includedRanges: ranges,
		parseRuntime:   acquireParseRuntime(),
	}
	rt := t.parseRuntime
	rt.StopReason = reason
	rt.SourceLen = uint32(len(source))
	rt.ExpectedEOFByte = uint32(len(source))
	if n := len(ranges); n != 0 {
		rt.ExpectedEOFByte = ranges[n-1].EndByte
	}
	rt.RootEndByte = 0
	rt.Truncated = rt.ExpectedEOFByte > 0
	rt.MemoryBudgetBytes = lim.budget
	if reason == ParseStopMemoryBudget {
		if p != nil && p.parseMemoryBudgetDiag.source != "" {
			rt.MemoryBudgetStopSource = p.parseMemoryBudgetDiag.source
			rt.RuntimeHeapGrowthBytes = p.parseMemoryBudgetDiag.runtimeHeapGrowthBytes
			rt.RuntimeSysGrowthBytes = p.parseMemoryBudgetDiag.runtimeSysGrowthBytes
		} else {
			rt.MemoryBudgetStopSource = parseMemoryBudgetStopSourceArena
		}
		if rt.MemoryBudgetStopSource == parseMemoryBudgetStopSourceArena {
			var footprint int64
			if cp != nil {
				footprint = cp.Ledger().Base + cp.Ledger().Alloc
			}
			if lim.budget > 0 && footprint < lim.budget {
				footprint = lim.budget
			}
			rt.ArenaBytesAllocated = footprint
		}
	}
	if p != nil && p.parseWorkLimits.configured() {
		rt.IterationLimit = p.parseWorkLimits.IterationLimit
		rt.NodeLimit = p.parseWorkLimits.NodeLimit
	}
	if cp != nil {
		rt.Iterations = cp.Operations()
		rt.NodesAllocated = cp.CreatedRecords()
		rt.MaxStacksSeen = cp.MaxVersions()
		rt.TokensConsumed = uint64(cp.Tokens())
		rt.MultiStackTokens = uint64(cp.MultiTokens())
		rt.MultiStackIterations = cp.MultiOperations()
		rt.SingleStackTokens = rt.TokensConsumed - rt.MultiStackTokens
	}
	return t
}

// ccoreFullParseErr serves a fresh DFA parse through internal/ccore.
func (p *Parser) ccoreFullParseErr(source []byte) (*Tree, error) {
	tree, _, err := p.ccoreFullParseProviderErr(source, "")
	return tree, err
}

// ccoreFullParseProviderErr serves a fresh parse using an optional scan provider.
func (p *Parser) ccoreFullParseProviderErr(source []byte, provider string) (tree *Tree, ok bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			tree, ok = nil, false
			ccoreDecline(ccoreDeclPanic)
			err = fmt.Errorf("gotreesitter: parse panic: %v", r)
		}
	}()
	adm, admitted, admitErr := p.ccoreAdmitProviderForErr(provider, false)
	if !admitted {
		return nil, false, admitErr
	}
	var runErr error
	tree, ok, _, runErr = p.ccoreRun(adm, source, nil)
	if ok {
		ccoreServedFresh.Add(1)
		return tree, true, nil
	}
	if runErr != nil {
		return nil, false, runErr
	}
	return nil, false, errors.New("gotreesitter: core parse did not complete")
}

// ccoreFullParseStreamErr serves a fresh parse from an ordinary caller TokenSource
// through internal/ccore's TokenStream seam.
func (p *Parser) ccoreFullParseStreamErr(source []byte, ts TokenSource) (tree *Tree, err error) {
	if ts == nil {
		return nil, ErrNoTokenSource
	}
	defer func() {
		if r := recover(); r != nil {
			tree = nil
			ccoreDecline(ccoreDeclPanic)
			err = fmt.Errorf("gotreesitter: stream parse panic: %v", r)
		}
	}()
	adm, admitted, admitErr := p.ccoreAdmitProviderForErr("", true)
	if !admitted {
		if admitErr != nil {
			return nil, admitErr
		}
		return nil, errors.New("gotreesitter: core stream parse declined")
	}
	stream := newCcoreStreamAdapter(p.wrapIncludedRanges(ts), source, p.included)
	var ok bool
	var runErr error
	tree, ok, _, runErr = p.ccoreRunWithStream(adm, source, nil, stream)
	if ok {
		ccoreServedFresh.Add(1)
		return tree, nil
	}
	if runErr != nil {
		return nil, runErr
	}
	return nil, errors.New("gotreesitter: core stream parse did not complete")
}

// ccoreUnchangedTreeAllowed is the full decision for a reparse without edits.
func (p *Parser) ccoreUnchangedTreeAllowed(oldTree *Tree, usingProductionDFA bool) (bool, error) {
	if usingProductionDFA {
		return p.ccoreUnchangedTreeAllowedFor(oldTree, ccoreSourceDFA)
	}
	return p.ccoreUnchangedTreeAllowedFor(oldTree, ccoreSourceStream)
}

// ccoreTreeAbortedEarly reports whether t stopped early due to an abort
// (timeout, cancellation, progress callback, memory/reuse budget, or work
// limit) rather than completing a deterministic C-parity parse whose root ends
// before EOF (ParseStopAcceptedPrefix).
func ccoreTreeAbortedEarly(t *Tree) bool {
	return t != nil && t.rawParseStoppedEarly() && t.rawParseStopReason() != ParseStopAcceptedPrefix
}

// ccoreUnchangedTreeAllowedFor is ccoreUnchangedTreeAllowed for a kind of token producer.
func (p *Parser) ccoreUnchangedTreeAllowedFor(oldTree *Tree, kind ccoreSource) (bool, error) {
	if kind == ccoreSourceStream {
		return false, nil
	}
	if ccoreTreeAbortedEarly(oldTree) {
		return false, nil
	}
	st := oldTree.ccoreOwnerOf()
	if st == nil || st.fromStream || st.broken || st.subtreeRooted || st.overlay != nil || st.offset != nil {
		return false, nil
	}
	adm, reason, ok, err := p.ccoreAdmitQuietForErr(false)
	if !ok {
		if reason == ccoreDeclPanic || reason == ccoreDeclScannerRefused {
			ccoreDecline(reason)
			return false, err
		}
		return false, nil
	}
	if adm.st.scannerPresent && !adm.st.scannerRegistered {
		return false, nil
	}
	if st.binding != adm.binding {
		return false, nil
	}
	if len(p.included) > 0 && (st.ct == nil || !slices.Equal(st.ct.IncludedRanges(), p.ccoreIncludedRanges())) {
		return false, nil
	}
	return true, nil
}

// ccoreParseCore parses with an optional old core tree.
func ccoreParseCore(cp *ccore.Parser, old *ccore.Tree, source []byte, scan ccore.ScanProvider, included []ccore.Range, errReuse bool) (ct *ccore.Tree, stop string, resultErr bool) {
	if len(included) != 0 {
		ct, stop = cp.ParseWithIncludedScan(source, old, included, scan)
	} else {
		ct, stop = cp.ParseWithScan(source, old, scan)
	}
	if stop != "" || ct == nil || ct.Root() == 0 {
		return ct, stop, false
	}
	// Without the ErrReuse mode an incremental result with an error is not kept: a
	// fresh parse decides. With it the result stands, as in C (C/parser.c:2128
	// ts_parser_parse returns the incremental tree whatever its error cost).
	return ct, "", !errReuse && old != nil && ct.Reader().ErrorCost(ct.Root()) > 0
}

// ccoreEditsDescribe reports whether the edits, applied in order to oldSrc,
// can give newSrc: the final length matches, and every stretch of the old text
// that no edit replaced is equal, byte for byte, in the new text (the prefix,
// each gap between two edits, and the suffix). It keeps a wrong edit list (or an
// edit that never reached the tree, such as Node.Edit) from reaching the core,
// which trusts the caller as C does, and a change between two edits from hiding
// behind the outer window of the list.
//
// The edits are in the order they were made, each in the coordinates of the text
// the earlier ones left. The text is kept as a list of segments, each either a
// stretch of the old text (with its offset there) or text an edit wrote; an edit
// cuts the list at its two ends and puts one written segment in place of the
// cut-out part. Edits that overlap (one reaches text that an earlier one wrote; an edit
// that only touches it, ending where the other starts, does not) are not described. A
// list longer than ccoreMaxDescribedEdits is not described.
func ccoreEditsDescribe(oldSrc, newSrc []byte, edits []InputEdit) bool {
	if len(edits) > ccoreMaxDescribedEdits {
		return false
	}
	type seg struct {
		old    bool
		off, n int64 // offset in oldSrc (old segments) and length
	}
	// Two fixed arrays, swapped for every edit: an edit adds at most two segments (the cut
	// splits one segment in two, and the written text is one more), so the list never holds more
	// than 2*len(edits)+1. Nothing is allocated, so the check needs no memory accounting.
	var bufA, bufB [2*ccoreMaxDescribedEdits + 3]seg
	segs, out := bufA[:0], bufB[:0]
	n0 := int64(len(oldSrc))
	segs = segs[:1]
	segs[0] = seg{old: true, off: 0, n: n0}
	total := n0
	for _, e := range edits {
		s, oe, ne := int64(e.StartByte), int64(e.OldEndByte), int64(e.NewEndByte)
		if s > oe || s > ne || oe > total {
			return false
		}
		out = out[:0]
		pos := int64(0)
		inserted := false
		put := func() {
			if !inserted {
				inserted = true
				if ne > s {
					out = out[:len(out)+1]
					out[len(out)-1] = seg{n: ne - s}
				}
			}
		}
		for _, g := range segs {
			gs, ge := pos, pos+g.n
			pos = ge
			switch {
			case ge <= s: // wholly before the edit
				out = out[:len(out)+1]
				out[len(out)-1] = g
			case gs >= oe: // wholly after it
				put()
				out = out[:len(out)+1]
				out[len(out)-1] = g
			default: // cut by the edit: keep what lies before s and after oe
				if !g.old { // the edit reaches text that an earlier edit wrote: overlapping edits are not described
					return false
				}
				if gs < s {
					left := g
					left.n = s - gs
					out = out[:len(out)+1]
					out[len(out)-1] = left
				}
				put()
				if ge > oe {
					right := g
					if g.old {
						right.off += oe - gs
					}
					right.n = ge - oe
					out = out[:len(out)+1]
					out[len(out)-1] = right
				}
			}
		}
		put() // an edit at the very end
		segs, out = out, segs
		total += ne - oe
	}
	if total != int64(len(newSrc)) {
		return false
	}
	pos := int64(0)
	for _, g := range segs {
		if g.old && !bytes.Equal(oldSrc[g.off:g.off+g.n], newSrc[pos:pos+g.n]) {
			return false
		}
		pos += g.n
	}
	return true
}

// ccoreMaxDescribedEdits bounds the work and the fixed arrays of ccoreEditsDescribe
// (quadratic in the number of edits); a longer list is answered by a fresh parse.
const ccoreMaxDescribedEdits = 64

// Reasons for which a reparse that the core serves is a fresh core parse.
const (
	ccoreIncrNotCertified    = iota // the blob's certificate lacks the incr mode
	ccoreIncrForeign                // the old tree has no core tree: made by another engine
	ccoreIncrReleased               // the old public tree or its core tree is released
	ccoreIncrOtherBinding           // the core tree was made with another binding (scanner, tables) than this request's
	ccoreIncrOtherLanguage          // the old tree belongs to another language
	ccoreIncrEditsNotCarried        // an edit of the public tree did not reach the core tree
	ccoreIncrEditMismatch           // the recorded edits do not turn the old source into the new source
	ccoreIncrOldHasError            // the core tree has an error (C's error cost above zero)
	ccoreIncrResultError            // the incremental result has an error: a fresh parse decides
	ccoreIncrEncoding               // the old tree's source is not UTF-8
	ccoreIncrWorkLimits             // explicit ParseWorkLimits require a fresh work schedule
	ccoreIncrCount
)

var ccoreIncrFallbackNames = [ccoreIncrCount]string{
	"incr_not_certified", "old_tree_foreign", "old_tree_released", "old_other_binding", "old_other_language",
	"edits_not_carried", "edit_mismatch", "old_has_error", "result_has_error", "old_encoding", "configured_work_limits",
}

var (
	ccoreIncrFallbacks [ccoreIncrCount]atomic.Int64
	ccoreServedIncr    atomic.Int64 // reparses the core served incrementally
)

func ccoreIncrFallback(reason int) { ccoreIncrFallbacks[reason].Add(1) }

// ccoreOldFor takes the old public tree's link, its recorded
// edits and the new source, and returns the core tree the reparse may read, or a reason for
// which the reparse is a fresh core parse.
func (p *Parser) ccoreOldFor(adm ccoreAdmission, old *Tree, source []byte) (*ccore.Tree, int) {
	if p.parseWorkLimits.configured() {
		return nil, ccoreIncrWorkLimits
	}
	if adm.modes&certified.Incr == 0 || (adm.st.scannerPresent && !adm.st.scannerRegistered) {
		return nil, ccoreIncrNotCertified
	}
	if old == nil || old.released {
		return nil, ccoreIncrReleased
	}
	if len(old.includedRanges) > 0 && adm.modes&ccoreModeRanges == 0 {
		return nil, ccoreIncrNotCertified
	}
	st := old.ccoreOwnerOf()
	if st == nil || st.ct == nil {
		return nil, ccoreIncrForeign
	}
	switch {
	case st.fromStream:
		return nil, ccoreIncrForeign
	case old.language != p.language:
		return nil, ccoreIncrOtherLanguage
	case st.binding != adm.binding || st.tables != adm.st.base:
		return nil, ccoreIncrOtherBinding
	case st.ct.Released():
		return nil, ccoreIncrReleased
	case old.sourceEncoding != InputEncodingUTF8:
		return nil, ccoreIncrEncoding
	case st.broken || st.subtreeRooted || st.edits != len(old.edits):
		return nil, ccoreIncrEditsNotCarried
	case !ccoreEditsDescribe(old.source, source, old.edits):
		return nil, ccoreIncrEditMismatch
	}
	// "Has an error" is C's test: the error cost of the stored root is above zero
	// (ts_subtree_error_cost(root) > 0, the same value that sets HasError).
	// With the ErrReuse mode the old tree is used whatever its error cost, as in
	// C (C/parser.c:2163-2165 resets the reusable node at the root of any old tree;
	// ts_parser__reuse_node, C/parser.c:753, refuses only the subtrees that have
	// changes, are errors, are missing or are fragile, and descends into them).
	if rd := st.ct.Reader(); adm.modes&ccoreModeErrReuse == 0 && rd.ErrorCost(st.ct.Root()) > 0 {
		return nil, ccoreIncrOldHasError
	}
	return st.ct, -1
}

// normalizeCcoreIncludedRanges prepares ranges for internal/ccore while
// preserving contiguous boundaries (r.StartByte == cur.EndByte), matching
// C/lexer.c:478-504 ts_lexer_set_included_ranges so external scanners see
// ts_lexer_is_at_included_range_start at contiguous boundaries. Empty ranges
// are dropped to stay consistent with p.included; unsorted or strictly
// overlapping ranges are sorted and merged so core range validation succeeds.
func normalizeCcoreIncludedRanges(ranges []Range) []Range {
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
		if r.StartByte < cur.EndByte {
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

func (p *Parser) ccoreIncludedMatches(ranges []Range) bool {
	cur := p.ccoreIncludedRanges()
	if len(cur) != len(ranges) {
		return false
	}
	for i, r := range ranges {
		c := cur[i]
		if c.StartByte != r.StartByte || c.EndByte != r.EndByte ||
			c.StartRow != r.StartPoint.Row || c.StartCol != r.StartPoint.Column ||
			c.EndRow != r.EndPoint.Row || c.EndCol != r.EndPoint.Column {
			return false
		}
	}
	return true
}

// setCcoreIncludedRanges translates the ranges at configuration time,
// preserving contiguous boundaries for C parity. A parse can borrow them
// without allocating an adapter slice.
func (p *Parser) setCcoreIncludedRanges(ranges []Range) {
	ranges = normalizeCcoreIncludedRanges(ranges)
	if len(ranges) == 0 {
		p.ccoreIncluded = nil
		return
	}
	out := make([]ccore.Range, len(ranges))
	for i, r := range ranges {
		out[i] = ccore.Range{StartByte: r.StartByte, EndByte: r.EndByte,
			StartRow: r.StartPoint.Row, StartCol: r.StartPoint.Column,
			EndRow: r.EndPoint.Row, EndCol: r.EndPoint.Column}
	}
	p.ccoreIncluded = out
}

func (p *Parser) ccoreIncludedRanges() []ccore.Range {
	if len(p.included) != 0 {
		return p.ccoreIncluded
	}
	return nil
}

// ccoreEditOf is a public edit as the core's edit.
func ccoreEditOf(edit InputEdit) ccore.Edit {
	return ccore.Edit{
		StartByte: edit.StartByte, OldEndByte: edit.OldEndByte, NewEndByte: edit.NewEndByte,
		StartRow: edit.StartPoint.Row, StartCol: edit.StartPoint.Column,
		OldEndRow: edit.OldEndPoint.Row, OldEndCol: edit.OldEndPoint.Column,
		NewEndRow: edit.NewEndPoint.Row, NewEndCol: edit.NewEndPoint.Column,
	}
}

// ccoreEditRepresentable reports whether edit is valid against curLen and
// leaves a resulting byte length representable as a core uint32 span.
func ccoreEditRepresentable(edit InputEdit, curLen int64) (int64, bool) {
	if edit.StartByte > edit.OldEndByte || edit.StartByte > edit.NewEndByte || int64(edit.OldEndByte) > curLen {
		return 0, false
	}
	nextLen := curLen + int64(edit.NewEndByte) - int64(edit.OldEndByte)
	if nextLen < 0 || nextLen > math.MaxUint32 {
		return 0, false
	}
	return nextLen, true
}

// ccoreEdit forwards a public edit to its linked core tree.
func (t *Tree) ccoreEdit(edit InputEdit) bool {
	st := t.ccoreOwnerOf()
	if st == nil || st.ct == nil || st.broken || st.subtreeRooted {
		return false
	}
	started := nowNanos()
	defer func() { ccoreEditNanos.Add(nowNanos() - started) }()
	nextLen, ok := ccoreEditRepresentable(edit, st.curLen)
	if !ok {
		st.broken = true
		return false
	}
	ok = false
	defer func() {
		if r := recover(); r != nil {
			st.broken = true
		}
	}()
	ce := ccoreEditOf(edit)
	if st.budget > 0 {
		// The pages the edit claims are charged against the budget of the request that
		// built the tree, before they are claimed. A refusal poisons the core tree's store
		// (the store's rule for a failed edit: its next parse is a fresh parse in a new
		// store) and leaves its root as it was; the link is marked broken, so the next
		// reparse of the public tree is a fresh parse by the core (edits_not_carried), not
		// an incremental one. The public tree stays readable.
		var led ccore.Ledger
		budget := st.budget
		led.SetPoll(func(total int64, _ bool) bool { return total < budget })
		if !led.Begin(int64(st.ct.PageBytes())) || !st.ct.EditWithin(ce, &led) {
			st.broken = true
			return false
		}
	} else {
		st.ct.Edit(ce)
	}
	st.edits++
	st.curLen = nextLen
	ok = true
	return ok
}

// ccoreReparseErr serves a reparse request for oldTree through internal/ccore.
func (p *Parser) ccoreReparseErr(source []byte, old *Tree) (*Tree, error) {
	tree, _, err := p.ccoreReparseProviderErr(source, old, "")
	return tree, err
}

// ccoreReparseProviderErr is ccoreReparseErr for a request that asks the core to
// use the scan provider id ("" for the core's own walk).
func (p *Parser) ccoreReparseProviderErr(source []byte, old *Tree, provider string) (tree *Tree, ok bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			tree, ok = nil, false
			ccoreDecline(ccoreDeclPanic)
			err = fmt.Errorf("gotreesitter: reparse panic: %v", r)
		}
	}()
	adm, admitted, admitErr := p.ccoreAdmitProviderForErr(provider, false)
	if !admitted {
		return nil, false, admitErr
	}
	checkStart := nowNanos()
	oldCT, reason := p.ccoreOldFor(adm, old, source)
	ccoreCheckNanos.Add(nowNanos() - checkStart)
	if oldCT != nil {
		tree, ok, redo, runErr := p.ccoreRun(adm, source, oldCT)
		if ok {
			if ccoreTreeAbortedEarly(tree) {
				ccoreServedFresh.Add(1)
				return tree, true, nil
			}
			ccoreServedIncr.Add(1)
			return tree, true, nil
		}
		if !redo {
			if runErr != nil {
				return nil, false, runErr
			}
			return nil, false, errors.New("gotreesitter: core reparse did not complete")
		}
	} else {
		ccoreIncrFallback(reason)
	}
	var runErr error
	tree, ok, _, runErr = p.ccoreRun(adm, source, nil)
	if ok {
		ccoreServedFresh.Add(1)
		return tree, true, nil
	}
	if runErr != nil {
		return nil, false, runErr
	}
	return nil, false, errors.New("gotreesitter: core reparse did not complete")
}

// Lazy public nodes for a tree of internal/ccore.
//
// A parse builds a public Tree whose root is the only Node. Every other Node is
// made when a caller first reaches it, and its parent keeps it, so a node has
// one Node for the life of its tree (treeOwner, tree.go). Tree.Edit changes the
// core tree and leaves the Nodes alone; each is brought up to date when it is
// next read (Node.core).

// ccoreViewsOn controls lazy node views; tests can turn them off.
var ccoreViewsOn atomic.Bool

var ccoreTestShortcutOff atomic.Bool
var ccoreShortcutReparses atomic.Int64

// Reasons for a whole-tree conversion of a view tree, counted in ccoreViewConversions.
const (
	ccoreViewConvEditWithViews = iota // Tree.Edit with a view below the root
	ccoreViewConvNodeEdit             // Node.Edit
	ccoreViewConvAdopt                // a view adopted into a hand-built tree
	ccoreViewConvOffsetRoot           // RootNodeWithOffset
	ccoreViewConvTest                 // asked by a test
	ccoreViewConvOther                // any other caller of materialize
	ccoreViewConvCount
)

var ccoreViewConvNames = [ccoreViewConvCount]string{"tree_edit_with_views", "node_edit", "adopt", "offset_root", "test", "other"}

var (
	ccoreViewConversions [ccoreViewConvCount]atomic.Int64
	ccoreViewsMade       atomic.Int64 // headers made by views of all trees
	ccoreViewTrees       atomic.Int64 // view trees built
	ccoreViewRootEdits   atomic.Int64 // Tree.Edit calls served by the root header alone
	ccoreViewSparseEdits atomic.Int64 // Tree.Edit calls that left nodes below the root stale
	ccoreViewSparseMoved atomic.Int64 // stale nodes that a read brought up to date
	ccoreTestSparseOff   atomic.Bool  // tests: Tree.Edit with nodes below the root takes the overlay
)

// ccorePublishTree publishes a core parse result as a lean Tree whose root is
// a single Node backed directly by ct, without converting the tree.
// The Tree owns ct.
func ccorePublishTree(ct *ccore.Tree, src []byte, lang *Language, st *ccoreLanguageTables, led *ccore.Ledger, end *ccoreConvEnd) *Tree {
	if h := ccoreTestConvertHook.Load(); h != nil {
		(*h)(1)
	}
	if led.Active() {
		if !led.Reserve(ccorePublishBaseBytes) {
			return nil
		}
		end.arenaCharged = ccorePublishBaseBytes
		end.arenaHeld = ccorePublishBaseBytes
		if !led.Check(true) {
			return nil
		}
	} else if end != nil {
		end.arenaHeld = ccorePublishBaseBytes
	}
	nt := st.nodes
	if nt == nil {
		nt = ccoreNodeTablesForBinding(lang, st)
	}
	rd := ccore.NewNodeReader(ct.Reader(), nt)
	owner := &treeOwner{
		ct:      ct,
		rd:      rd,
		tables:  st.base,
		binding: st.token,
		lang:    lang,
		curLen:  int64(len(src)),
	}
	root := &Node{
		owner: owner,
		val:   rd.RootNode(ct.Root()),
	}
	owner.root = root
	owner.made.Store(1)
	markPublishedRootError(root)
	t := &Tree{
		root:           root,
		owner:          owner,
		source:         src,
		sourceEncoding: InputEncodingUTF8,
		language:       lang,
		parseRuntime:   acquireParseRuntime(),
	}
	t.parseRuntime.NodesAllocated = 1
	t.parseRuntime.ArenaBytesAllocated = ccorePublishBaseBytes
	ccoreViewTrees.Add(1)
	ccoreViewsMade.Add(1)
	return t
}

// copyForTree implements Tree.Copy for an owned core-backed tree: one retain of
// the core tree cell and a new root Node with an independent occurrence cache.
func (o *treeOwner) copyForTree(t *Tree) *Tree {
	if !o.isLiveCore() || t.released {
		return nil
	}
	ct := o.ct.Copy()
	if ct == nil {
		return nil
	}
	rd := ccore.NewNodeReader(ct.Reader(), o.rd.T)
	newOwner := &treeOwner{
		ct:            ct,
		rd:            rd,
		tables:        o.tables,
		binding:       o.binding,
		lang:          o.lang,
		edits:         o.edits,
		curLen:        o.curLen,
		budget:        o.budget,
		subtreeRooted: o.subtreeRooted || (t.root != nil && t.root != o.root),
		broken:        o.broken,
		fromStream:    o.fromStream,
		offset:        o.offset,
	}
	if o.rootForceHasError.Load() && (t.root == nil || t.root == o.root) {
		newOwner.rootForceHasError.Store(true)
	}
	var rootVal ccore.Node
	if !newOwner.subtreeRooted {
		rootVal = rd.RootNode(ct.Root())
	} else if t.root != nil {
		rootVal = *t.root.core()
		rootVal.Ordinal = 0
	}
	newRoot := &Node{
		owner: newOwner,
		val:   rootVal,
	}
	newOwner.root = newRoot
	newOwner.made.Store(1)
	if o.overlay != nil {
		o.overlay.mu.RLock()
		ops := append([]overlayOp(nil), o.overlay.ops...)
		hadOff := o.overlay.hasOffset
		o.overlay.mu.RUnlock()
		ov := newOwner.ensureOverlay()
		ov.hasOffset = hadOff
		ov.ops = make([]overlayOp, 0, len(ops))
		for _, op := range ops {
			ov.ops = append(ov.ops, op)
			applyOverlayOpToRoot(ov.root, op, ov.extendAtEndBoundary)
		}
	}
	markPublishedRootError(newRoot)
	out := &Tree{
		root:           newRoot,
		owner:          newOwner,
		source:         t.source,
		sourceEncoding: t.sourceEncoding,
		utf16Map:       t.utf16Map,
		language:       t.language,
		parseRuntime:   acquireParseRuntime(),
	}
	*out.parseRuntime = *t.rawParseRuntime()
	out.setIncludedRanges(t.includedRanges)
	if len(t.edits) > 0 {
		out.edits = make([]InputEdit, len(t.edits))
		copy(out.edits, t.edits)
	}
	ccoreViewTrees.Add(1)
	ccoreViewsMade.Add(1)
	return out
}

// copyForBorrowedTree implements Tree.Copy for a NewTree wrapper borrowing a
// core-backed node (either root or subtree). The copy owns its retained cell.
func (o *treeOwner) copyForBorrowedTree(t *Tree) *Tree {
	if !o.isLiveCore() || t.root == nil || t.root.core().H == 0 {
		return nil
	}
	if o.overlay != nil && t.root != o.root {
		// Subtree borrowed from an overlay-edited tree: snapshot effective spans.
		out := &Tree{
			source:         t.source,
			sourceEncoding: t.sourceEncoding,
			utf16Map:       t.utf16Map,
			language:       t.language,
			parseRuntime:   acquireParseRuntime(),
		}
		*out.parseRuntime = *t.rawParseRuntime()
		out.setIncludedRanges(t.includedRanges)
		if len(t.edits) > 0 {
			out.edits = make([]InputEdit, len(t.edits))
			copy(out.edits, t.edits)
		}
		out.root = snapshotNodeToSynthetic(t.root)
		return out
	}
	ct := o.ct.Copy()
	if ct == nil {
		return nil
	}
	rd := ccore.NewNodeReader(ct.Reader(), o.rd.T)
	subtreeRooted := o.subtreeRooted || t.root != o.root
	newOwner := &treeOwner{
		ct:            ct,
		rd:            rd,
		tables:        o.tables,
		binding:       o.binding,
		lang:          o.lang,
		curLen:        o.curLen,
		budget:        o.budget,
		subtreeRooted: subtreeRooted,
		broken:        true,
		offset:        o.offset,
	}
	if t.root == o.root && o.rootForceHasError.Load() {
		newOwner.rootForceHasError.Store(true)
	}
	rootVal := *t.root.core()
	if !subtreeRooted {
		rootVal = rd.RootNode(ct.Root())
	} else {
		rootVal.Ordinal = 0
	}
	newRoot := &Node{
		owner: newOwner,
		val:   rootVal,
	}
	newOwner.root = newRoot
	newOwner.made.Store(1)
	if o.overlay != nil {
		o.overlay.mu.RLock()
		ops := append([]overlayOp(nil), o.overlay.ops...)
		hadOff := o.overlay.hasOffset
		o.overlay.mu.RUnlock()
		ov := newOwner.ensureOverlay()
		ov.hasOffset = hadOff
		ov.ops = make([]overlayOp, 0, len(ops))
		for _, op := range ops {
			ov.ops = append(ov.ops, op)
			applyOverlayOpToRoot(ov.root, op, ov.extendAtEndBoundary)
		}
	}
	markPublishedRootError(newRoot)
	out := &Tree{
		root:           newRoot,
		owner:          newOwner,
		source:         t.source,
		sourceEncoding: t.sourceEncoding,
		utf16Map:       t.utf16Map,
		language:       t.language,
		parseRuntime:   acquireParseRuntime(),
	}
	*out.parseRuntime = *t.rawParseRuntime()
	out.setIncludedRanges(t.includedRanges)
	if len(t.edits) > 0 {
		out.edits = make([]InputEdit, len(t.edits))
		copy(out.edits, t.edits)
	}
	ccoreViewTrees.Add(1)
	ccoreViewsMade.Add(1)
	return out
}

type syntheticFieldWork struct {
	val ccore.Node
	n   *Node
}

// populateSyntheticFieldLookups computes FieldPath overrides bottom-up where C
// ts_node_child_by_field_id differs from direct-child fieldIDs (inherited fields
// into visible/hidden subtrees).
func populateSyntheticFieldLookups(rd ccore.NodeReader, post []syntheticFieldWork) {
	if rd.S == nil || rd.T == nil {
		return
	}
	for i := len(post) - 1; i >= 0; i-- {
		cur := post[i]
		s := cur.n.owner.synthetic
		prod := rd.S.ProductionID(cur.val.H)
		var cand [16]FieldID
		cands := cand[:0]
		addCand := func(f FieldID) {
			if f == 0 {
				return
			}
			for _, x := range cands {
				if x == f {
					return
				}
			}
			cands = append(cands, f)
		}
		if int(prod) < len(rd.T.FieldSlices) {
			sl := rd.T.FieldSlices[prod]
			if end := int(sl[0]) + int(sl[1]); end <= len(rd.T.FieldEntries) {
				for _, e := range rd.T.FieldEntries[sl[0]:end] {
					addCand(FieldID(e.FieldID))
				}
			}
		}
		for _, f := range s.fieldIDs {
			addCand(f)
		}
		for _, fid := range cands {
			var direct *Node
			for ci, f := range s.fieldIDs {
				if f == fid && ci < len(s.children) {
					direct = s.children[ci]
					break
				}
			}
			var want *Node
			if path, ok := rd.FieldPath(cur.val, uint16(fid)); ok {
				target := cur.n
				for _, step := range path {
					target = target.Child(int(step))
					if target == nil {
						break
					}
				}
				want = target
			}
			if want != direct {
				if s.fieldLookup == nil {
					s.fieldLookup = make(map[FieldID]*Node, 2)
				}
				s.fieldLookup[fid] = want
			}
		}
	}
}

func snapshotNodeToSynthetic(root *Node) *Node {
	if root == nil {
		return nil
	}
	srcOwner := root.owner
	liveCore := srcOwner != nil && srcOwner.isLiveCore()
	hasOff := liveCore && (srcOwner.offset != nil || (srcOwner.overlay != nil && srcOwner.overlay.hasOffset))
	makeOne := func(src *Node) *Node {
		rng := src.Range()
		s := &syntheticNode{
			symbol:       src.Symbol(),
			startByte:    rng.StartByte,
			endByte:      rng.EndByte,
			startPoint:   rng.StartPoint,
			endPoint:     rng.EndPoint,
			parseState:   src.ParseState(),
			preGotoState: src.PreGotoState(),
			supertype:    src.supertypeMask(),
			childIndex:   -1,
		}
		if src.IsNamed() {
			s.flags |= nodeFlagNamed
		}
		if src.IsExtra() {
			s.flags |= nodeFlagExtra
		}
		if src.IsMissing() {
			s.flags |= nodeFlagMissing
		}
		if src.HasError() {
			s.flags |= nodeFlagHasError
		}
		if src.HasChanges() {
			s.flags |= nodeFlagDirty
		}
		if liveCore && src.core().H != 0 {
			s.flags |= nodeFlagExtendAtEndBoundary
			if srcOwner.rd.S.DependsOnColumn(src.core().H) {
				s.flags |= nodeFlagDependsOnColumn
			}
		}
		if hasOff {
			s.flags |= nodeFlagHasOffset
		}
		return &Node{owner: newSyntheticOwner(s)}
	}
	type pair struct{ old, nw *Node }
	newRoot := makeOne(root)
	stack := []pair{{old: root, nw: newRoot}}
	var post []syntheticFieldWork
	for len(stack) > 0 {
		last := len(stack) - 1
		p := stack[last]
		stack = stack[:last]
		count := p.old.ChildCount()
		if count == 0 {
			continue
		}
		if liveCore && p.old.core().H != 0 {
			post = append(post, syntheticFieldWork{val: *p.old.core(), n: p.nw})
		}
		kids := make([]*Node, count)
		var fids []FieldID
		var cfids []FieldID
		var stops []uint32
		anyField := false
		anyCursorDiff := false
		for i := 0; i < count; i++ {
			oc := p.old.Child(i)
			nc := makeOne(oc)
			nc.parent = p.nw
			nc.ord = uint32(i)
			nc.owner.synthetic.childIndex = int32(i)
			kids[i] = nc
			f := nodeFieldIDAt(p.old, i)
			cf := nodeCursorFieldAt(p.old, i)
			if f != 0 {
				anyField = true
			}
			if cf != f {
				anyCursorDiff = true
			}
			if anyField {
				if fids == nil {
					fids = make([]FieldID, count)
				}
				fids[i] = f
			}
			if anyCursorDiff {
				if cfids == nil {
					cfids = make([]FieldID, count)
					if fids != nil {
						copy(cfids, fids[:i])
					}
				}
				cfids[i] = cf
			}
			if liveCore && p.old.core().H != 0 {
				if later, ok := srcOwner.rd.CanHaveLaterSiblingsWithThisField(*p.old.core(), uint32(i)); ok && !later {
					stops = append(stops, uint32(i))
				}
			}
		}
		if anyCursorDiff {
			for i := 0; i < count; i++ {
				cfids[i] = nodeCursorFieldAt(p.old, i)
			}
		}
		p.nw.owner.synthetic.children = kids
		p.nw.owner.synthetic.fieldIDs = fids
		p.nw.owner.synthetic.cursorFields = cfids
		p.nw.owner.synthetic.queryStops = stops
		for i := count - 1; i >= 0; i-- {
			stack = append(stack, pair{old: p.old.Child(i), nw: kids[i]})
		}
	}
	if liveCore && len(post) > 0 {
		populateSyntheticFieldLookups(srcOwner.rd, post)
	}
	return newRoot
}

func (o *treeOwner) retainedBytes() uint64 {
	if o == nil {
		return 0
	}
	o.mu.Lock()
	total := uint64(ccorePublishBaseBytes) + o.nodeBytes
	o.mu.Unlock()
	if ov := o.overlay; ov != nil {
		ov.mu.RLock()
		total += uint64(unsafe.Sizeof(treeEditOverlay{})) + uint64(cap(ov.ops))*uint64(unsafe.Sizeof(overlayOp{}))
		if ov.root != nil {
			var ovStack [32]*overlayNodeState
			walk := append(ovStack[:0], ov.root)
			for len(walk) > 0 {
				st := walk[len(walk)-1]
				walk = walk[:len(walk)-1]
				total += uint64(unsafe.Sizeof(overlayNodeState{}))
				if len(st.kids) > 0 {
					walk = append(walk, st.kids...)
				}
			}
		}
		ov.mu.RUnlock()
	}
	return total
}

func (o *treeOwner) refreshRoot() {
	if o == nil || o.root == nil || o.ct == nil || o.rd.S == nil || o.subtreeRooted {
		return
	}
	c := o.rd.RootNode(o.ct.Root())
	if c.Null() {
		return
	}
	o.root.val, o.root.edits = c, o.nodeEdits
}

// ccoreDirectOwnerOf returns n's owner when direct core reads (ccore.NodeReader)
// are valid without an edit overlay or coordinate offset.
func ccoreDirectOwnerOf(n *Node) *treeOwner {
	if n == nil || n.owner == nil || !n.owner.canUseDirectCore() {
		return nil
	}
	return n.owner
}

// ccoreSetViewsOn is bind.Adapter.ViewsOn. Unified lean core-backed nodes are
// always enabled after eager conversion removal.
func ccoreSetViewsOn(_ bool) (prev bool) { return true }

// ccoreViewCounters is bind.Adapter.ViewCounters.
func ccoreViewCounters() (trees, made int64, conversions map[string]int64) {
	conversions = map[string]int64{}
	for i := range ccoreViewConversions {
		if v := ccoreViewConversions[i].Load(); v != 0 {
			conversions[ccoreViewConvNames[i]] = v
		}
	}
	if v := ccoreViewRootEdits.Load(); v != 0 {
		conversions["root_only_edits"] = v // not a conversion: the edits that needed none
	}
	if v := ccoreShortcutReparses.Load(); v != 0 {
		conversions["shortcut_reparses"] = v
	}
	if v := ccoreViewSparseEdits.Load(); v != 0 {
		conversions["sparse_edits"] = v // not a conversion: the edits that left existing nodes to be refreshed
		conversions["sparse_refreshed"] = ccoreViewSparseMoved.Load()
	}
	return ccoreViewTrees.Load(), ccoreViewsMade.Load(), conversions
}

var errNoTokenSourceRebuilder = errors.New("token source cannot rebuild")

// coreScanTokenSource is the trusted wrapper that NewCoreScanTokenSource
// returns. It marks a token source as one whose lexing the core can reproduce
// with a certified scan provider (the table-backed provider of internal/ccore,
// "table-v1"), bound to one language and one source buffer.
//
// The parser recognizes only this exact concrete pointer type. A type that
// embeds it, or wraps the interface value, is an ordinary stream. Before the
// present engine runs, the parser takes the wrapper off and passes the
// fallback unchanged, so every optional interface of the fallback behaves as it
// does without the wrapper. A request that the core serves never calls the
// fallback's Next.
type coreScanTokenSource struct {
	fallback TokenSource
	lang     *Language
	src      []byte
}

// newCoreScanTokenSource returns fallback marked as a token source whose
// lexing equals the core's table-backed scan provider for lang over src. Parser
// methods recognize the mark and may serve the request with the core when the
// language's certificate lists the provider and the request is for the same
// language and the same source bytes (the same slice start and length). In every
// other case the fallback runs on the present engine, as it would without the
// mark; a request for the same language and bytes that the core declines is
// counted with its reason (ccoreCountProviderDecline). The library that mints
// the mark states that fallback produces the token stream of lang's own lexer
// for src; the parser does not check it.
//
// The returned value delegates Next and its other methods to fallback. A nil
// fallback gives nil.
func newCoreScanTokenSource(fallback TokenSource, lang *Language, src []byte) TokenSource {
	if fallback == nil {
		return nil
	}
	if t, ok := fallback.(*coreScanTokenSource); ok && t != nil {
		fallback = t.fallback
	}
	return &coreScanTokenSource{fallback: fallback, lang: lang, src: src}
}

// Next delegates to the fallback.
func (t *coreScanTokenSource) Next() Token { return t.fallback.Next() }

// Close closes the fallback when it can be closed.
func (t *coreScanTokenSource) Close() {
	tsClose(t.fallback)
}

func (t *coreScanTokenSource) Reset(source []byte) {
	tsReset(t.fallback, source)
}

func (t *coreScanTokenSource) SetParserState(state StateID) {
	tsSetParserState(t.fallback, state)
}

func (t *coreScanTokenSource) SetGLRStates(states []StateID) {
	tsSetGLRStates(t.fallback, states)
}

func (t *coreScanTokenSource) SkipToByte(offset uint32) Token {
	if s, ok := tsByteSkipper(t.fallback); ok {
		return s.SkipToByte(offset)
	}
	return Token{}
}

func (t *coreScanTokenSource) SupportsIncrementalReuse() bool {
	res, ok := tsSupportsIncrementalReuse(t.fallback)
	return ok && res
}

func (t *coreScanTokenSource) RebuildTokenSource(source []byte, lang *Language) (TokenSource, error) {
	return tsRebuild(t.fallback, source, lang)
}

// unwrapCoreScanTokenSource returns the fallback of a trusted wrapper, or ts.
func unwrapCoreScanTokenSource(ts TokenSource) TokenSource {
	if t, ok := ts.(*coreScanTokenSource); ok && t != nil {
		return t.fallback
	}
	return ts
}

// unwrapCoreScanFactory makes a factory give the fallback of a trusted wrapper
// in place of the wrapper, so that a reparse the present engine runs from the
// factory sees the same source as it does without the wrapper.
func unwrapCoreScanFactory(f TokenSourceFactory) TokenSourceFactory {
	if f == nil {
		return nil
	}
	return func(source []byte) (TokenSource, error) {
		ts, err := f(source)
		return unwrapCoreScanTokenSource(ts), err
	}
}

// sameSourceBytes reports whether a and b are the same buffer: the same start
// and the same length.
func sameSourceBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

const (
	ccoreMaxConsecutiveZeroWidthStreamTokens = 1024
	ccoreMaxConsecutiveDroppedStreamTokens   = 1024
)

// ccoreStreamAdapter bridges an ordinary caller TokenSource onto
// internal/ccore's TokenStream interface. Non-EOF tokens emitted by ts.Next()
// are buffered by monotonic token cursor so GLR splits, backtracking, and
// error recovery observe consistent tokens at the same cursor without losing
// tokens or looping on zero-width or out-of-order streams.
type ccoreStreamAdapter struct {
	ts              TokenSource
	stateful        interface{ SetParserState(StateID) }
	glrStateful     interface{ SetGLRStates([]StateID) }
	seekable        ByteSkippableTokenSource
	supportsSkip    bool
	src             []byte
	expectedEOFByte uint32
	led             *ccore.Ledger
	checkStop       func() bool

	buf           []ccore.StreamToken
	glrScratch    []StateID
	done          bool
	eofTok        ccore.StreamToken
	eofEarly      bool
	highWaterByte uint32
	samePosZero   int

	seekPos   uint32
	seekDone  bool
	seekZero  int
	seekZByte uint32

	ptByte uint32
	pt     Point

	lastEndByte uint32
	lastSymbol  Symbol
	lastWasEOF  bool
}

func newCcoreStreamAdapter(ts TokenSource, src []byte, included []Range) *ccoreStreamAdapter {
	expectedEOF := uint32(len(src))
	if n := len(included); n != 0 {
		expectedEOF = included[n-1].EndByte
	}
	stateful, _ := tsStateSetter(ts)
	glrStateful, _ := tsGLRStateSetter(ts)
	seekable, _ := tsByteSkipper(ts)
	supportsSkip, _ := tsSupportsIncrementalReuse(ts)
	return &ccoreStreamAdapter{
		ts:              ts,
		stateful:        stateful,
		glrStateful:     glrStateful,
		seekable:        seekable,
		supportsSkip:    supportsSkip,
		src:             src,
		expectedEOFByte: expectedEOF,
	}
}

func (s *ccoreStreamAdapter) pointAt(offset uint32) Point {
	if offset > uint32(len(s.src)) {
		offset = uint32(len(s.src))
	}
	if offset < s.ptByte {
		s.ptByte = 0
		s.pt = Point{}
	}
	for s.ptByte < offset {
		if s.src[s.ptByte] == '\n' {
			s.pt.Row++
			s.pt.Column = 0
		} else {
			s.pt.Column++
		}
		s.ptByte++
	}
	return s.pt
}

func (s *ccoreStreamAdapter) finishAtHighWater() bool {
	eofByte := s.highWaterByte
	if eofByte > s.expectedEOFByte {
		eofByte = s.expectedEOFByte
	}
	eofPt := s.pointAt(eofByte)
	s.done = true
	s.eofTok = ccore.StreamToken{
		Token: ccore.Token{
			Symbol:       0,
			StartByte:    eofByte,
			EndByte:      eofByte,
			StartRow:     eofPt.Row,
			StartCol:     eofPt.Column,
			EndRow:       eofPt.Row,
			EndCol:       eofPt.Column,
			LookaheadEnd: eofByte + 1,
		},
	}
	if eofByte < s.expectedEOFByte {
		s.eofEarly = true
	}
	s.lastEndByte = eofByte
	s.lastSymbol = 0
	s.lastWasEOF = true
	return true
}

// zeroWidthBailoutEOF ends a stream of zero-width tokens with a synthetic EOF
// at startAt. It records the same state as the EOF path in nextStatefulSeekable
// so that a bailout before expectedEOFByte sets eofEarly and is not reported
// as an accepted parse.
func (s *ccoreStreamAdapter) zeroWidthBailoutEOF(startAt uint32, out *ccore.StreamToken) {
	eofPt := s.pointAt(startAt)
	s.seekPos = startAt
	s.seekDone = true
	if startAt < s.expectedEOFByte {
		s.eofEarly = true
	}
	s.lastEndByte = startAt
	s.lastSymbol = 0
	s.lastWasEOF = true
	*out = ccore.StreamToken{
		Token: ccore.Token{
			Symbol: 0, StartByte: startAt, EndByte: startAt,
			StartRow: eofPt.Row, StartCol: eofPt.Column,
			EndRow: eofPt.Row, EndCol: eofPt.Column,
			LookaheadEnd: startAt + 1,
		},
	}
}

func (s *ccoreStreamAdapter) pullOne(parseState uint16, glrStates []uint16) bool {
	dropped := 0
	srcLen := uint32(len(s.src))
	for {
		if s.checkStop != nil && s.checkStop() {
			return false
		}
		if s.glrStateful != nil {
			if len(glrStates) > 1 {
				if cap(s.glrScratch) < len(glrStates) {
					if s.led != nil && s.led.Active() {
						var ok bool
						s.glrScratch, ok = ccore.Make[StateID](s.led, len(glrStates))
						if !ok {
							return false
						}
					} else {
						s.glrScratch = make([]StateID, len(glrStates))
					}
				} else {
					s.glrScratch = s.glrScratch[:len(glrStates)]
				}
				for i, st := range glrStates {
					s.glrScratch[i] = StateID(st)
				}
				s.glrStateful.SetGLRStates(s.glrScratch)
			} else {
				s.glrStateful.SetGLRStates(nil)
			}
		}
		if s.stateful != nil {
			s.stateful.SetParserState(StateID(parseState))
		}
		tok := s.ts.Next()
		if s.checkStop != nil && s.checkStop() {
			return false
		}
		if tok.NoLookahead {
			// internal/ccore handles mode.LexState == 0xFFFF natively
			// (C/parser.c:510-514); skip synthetic NoLookahead markers emitted
			// by legacy TokenSources so they never trigger spurious EOF reduces
			// in ordinary parse states, while keeping a bound for termination.
			s.samePosZero++
			if s.samePosZero > ccoreMaxConsecutiveZeroWidthStreamTokens {
				return s.finishAtHighWater()
			}
			continue
		}
		if tok.Symbol == 0 && !tok.Missing {
			eofByte := tok.EndByte
			if eofByte < tok.StartByte {
				eofByte = tok.StartByte
			}
			if eofByte > s.expectedEOFByte {
				eofByte = s.expectedEOFByte
			}
			if eofByte < s.highWaterByte {
				eofByte = s.highWaterByte
			}
			eofPt := tok.EndPoint
			if eofByte != tok.EndByte || (eofByte > 0 && eofPt == (Point{})) {
				eofPt = s.pointAt(eofByte)
			}
			s.done = true
			s.eofTok = ccore.StreamToken{
				Token: ccore.Token{
					Symbol:       0,
					StartByte:    eofByte,
					EndByte:      eofByte,
					StartRow:     eofPt.Row,
					StartCol:     eofPt.Column,
					EndRow:       eofPt.Row,
					EndCol:       eofPt.Column,
					LookaheadEnd: eofByte + 1,
				},
			}
			if eofByte < s.expectedEOFByte {
				s.eofEarly = true
			}
			s.lastEndByte = eofByte
			s.lastSymbol = 0
			s.lastWasEOF = true
			return true
		}

		startByte, endByte := tok.StartByte, tok.EndByte
		if startByte > srcLen {
			startByte = srcLen
		}
		if endByte > srcLen {
			endByte = srcLen
		}
		if endByte < startByte {
			endByte = startByte
		}
		if !tok.NoLookahead && startByte < s.highWaterByte {
			dropped++
			if dropped > ccoreMaxConsecutiveDroppedStreamTokens {
				return s.finishAtHighWater()
			}
			continue
		}
		if tok.NoLookahead || endByte == startByte {
			if tok.NoLookahead || startByte == s.highWaterByte {
				s.samePosZero++
				if s.samePosZero > ccoreMaxConsecutiveZeroWidthStreamTokens {
					return s.finishAtHighWater()
				}
			} else {
				s.samePosZero = 1
			}
		} else {
			s.samePosZero = 0
		}

		startPt, endPt := tok.StartPoint, tok.EndPoint
		if startByte != tok.StartByte || (startByte > 0 && startPt == (Point{})) {
			startPt = s.pointAt(startByte)
		}
		if endByte != tok.EndByte || (endByte > 0 && endPt == (Point{})) {
			endPt = s.pointAt(endByte)
		}
		if endByte == startByte {
			endPt = startPt
		}

		st := ccore.StreamToken{
			Token: ccore.Token{
				Symbol:       ccore.Symbol(tok.Symbol),
				StartByte:    startByte,
				EndByte:      endByte,
				StartRow:     startPt.Row,
				StartCol:     startPt.Column,
				EndRow:       endPt.Row,
				EndCol:       endPt.Column,
				LookaheadEnd: tok.lexerLookaheadEndByte,
			},
			Missing:         tok.Missing,
			NoLookahead:     tok.NoLookahead,
			External:        tok.ExternalScannerToken,
			Keyword:         tok.isKeyword(),
			DependsOnColumn: tok.dependsOnColumn(),
			Error:           tok.Symbol == errorSymbol,
		}
		if !tok.NoLookahead && endByte > s.highWaterByte {
			s.highWaterByte = endByte
		}
		if s.led != nil && s.led.Active() {
			var ok bool
			s.buf, ok = ccore.Push(s.led, s.buf, st)
			if !ok {
				return false
			}
		} else {
			s.buf = append(s.buf, st)
		}
		s.lastEndByte = endByte
		s.lastSymbol = tok.Symbol
		s.lastWasEOF = false
		return true
	}
}

func (s *ccoreStreamAdapter) setStreamStates(parseState uint16, glrStates []uint16) bool {
	if s.glrStateful != nil {
		if len(glrStates) > 1 {
			if cap(s.glrScratch) < len(glrStates) {
				if s.led != nil && s.led.Active() {
					var ok bool
					s.glrScratch, ok = ccore.Make[StateID](s.led, len(glrStates))
					if !ok {
						return false
					}
				} else {
					s.glrScratch = make([]StateID, len(glrStates))
				}
			} else {
				s.glrScratch = s.glrScratch[:len(glrStates)]
			}
			for i, st := range glrStates {
				s.glrScratch[i] = StateID(st)
			}
			s.glrStateful.SetGLRStates(s.glrScratch)
		} else {
			s.glrStateful.SetGLRStates(nil)
		}
	}
	if s.stateful != nil {
		s.stateful.SetParserState(StateID(parseState))
	}
	return true
}

func (s *ccoreStreamAdapter) nextStatefulSeekable(parseState uint16, glrStates []uint16, start ccore.Length, out *ccore.StreamToken) bool {
	srcLen := uint32(len(s.src))
	startAt := start.Bytes()
	if startAt > srcLen {
		startAt = srcLen
	}
	for {
		if s.checkStop != nil && s.checkStop() {
			return false
		}
		if !s.setStreamStates(parseState, glrStates) {
			return false
		}
		var tok Token
		if startAt == s.seekPos && !s.seekDone {
			tok = s.ts.Next()
		} else {
			tok = s.seekable.SkipToByte(startAt)
		}
		if s.checkStop != nil && s.checkStop() {
			return false
		}
		if tok.NoLookahead {
			if startAt == s.seekZByte {
				s.seekZero++
			} else {
				s.seekZByte = startAt
				s.seekZero = 1
			}
			if s.seekZero > ccoreMaxConsecutiveZeroWidthStreamTokens {
				s.zeroWidthBailoutEOF(startAt, out)
				return true
			}
			continue
		}
		if tok.Symbol == 0 && !tok.Missing {
			eofByte := tok.EndByte
			if eofByte < tok.StartByte {
				eofByte = tok.StartByte
			}
			if eofByte > s.expectedEOFByte {
				eofByte = s.expectedEOFByte
			}
			if eofByte < startAt {
				eofByte = startAt
			}
			eofPt := tok.EndPoint
			if eofByte != tok.EndByte || (eofByte > 0 && eofPt == (Point{})) {
				eofPt = s.pointAt(eofByte)
			}
			s.seekPos = eofByte
			s.seekDone = true
			if eofByte < s.expectedEOFByte {
				s.eofEarly = true
			}
			s.lastEndByte = eofByte
			s.lastSymbol = 0
			s.lastWasEOF = true
			*out = ccore.StreamToken{
				Token: ccore.Token{
					Symbol: 0, StartByte: eofByte, EndByte: eofByte,
					StartRow: eofPt.Row, StartCol: eofPt.Column,
					EndRow: eofPt.Row, EndCol: eofPt.Column,
					LookaheadEnd: eofByte + 1,
				},
			}
			return true
		}
		startByte, endByte := tok.StartByte, tok.EndByte
		if startByte > srcLen {
			startByte = srcLen
		}
		if endByte > srcLen {
			endByte = srcLen
		}
		if endByte < startByte {
			endByte = startByte
		}
		if endByte == startByte {
			if startByte == s.seekZByte {
				s.seekZero++
			} else {
				s.seekZByte = startByte
				s.seekZero = 1
			}
			if s.seekZero > ccoreMaxConsecutiveZeroWidthStreamTokens {
				s.zeroWidthBailoutEOF(startAt, out)
				return true
			}
		} else {
			s.seekZero = 0
		}
		startPt, endPt := tok.StartPoint, tok.EndPoint
		if startByte != tok.StartByte || (startByte > 0 && startPt == (Point{})) {
			startPt = s.pointAt(startByte)
		}
		if endByte != tok.EndByte || (endByte > 0 && endPt == (Point{})) {
			endPt = s.pointAt(endByte)
		}
		if endByte == startByte {
			endPt = startPt
		}
		s.seekPos = endByte
		s.seekDone = false
		s.lastEndByte = endByte
		s.lastSymbol = tok.Symbol
		s.lastWasEOF = false
		*out = ccore.StreamToken{
			Token: ccore.Token{
				Symbol:       ccore.Symbol(tok.Symbol),
				StartByte:    startByte,
				EndByte:      endByte,
				StartRow:     startPt.Row,
				StartCol:     startPt.Column,
				EndRow:       endPt.Row,
				EndCol:       endPt.Column,
				LookaheadEnd: tok.lexerLookaheadEndByte,
			},
			Missing:         tok.Missing,
			NoLookahead:     tok.NoLookahead,
			External:        tok.ExternalScannerToken,
			Keyword:         tok.isKeyword(),
			DependsOnColumn: tok.dependsOnColumn(),
			Error:           tok.Symbol == errorSymbol,
		}
		return true
	}
}

// nextToken serves ccore.TokenStream via ccore.TokenStreamFunc so no exported
// method lands on a root type in the v1layout API snapshots.
func (s *ccoreStreamAdapter) nextToken(parseState uint16, glrStates []uint16, start ccore.Length, cursor uint32, out *ccore.StreamToken) bool {
	if s.checkStop != nil && s.checkStop() {
		return false
	}
	if s.stateful != nil && s.seekable != nil && s.supportsSkip {
		return s.nextStatefulSeekable(parseState, glrStates, start, out)
	}
	for int(cursor) >= len(s.buf) && !s.done {
		if !s.pullOne(parseState, glrStates) {
			return false
		}
	}
	if int(cursor) < len(s.buf) {
		*out = s.buf[cursor]
		return true
	}
	eof := s.eofTok
	if eof.StartByte < start.Bytes() {
		eof.StartByte, eof.EndByte = start.Bytes(), start.Bytes()
		eof.StartRow, eof.StartCol = start.Row(), start.Col()
		eof.EndRow, eof.EndCol = start.Row(), start.Col()
	}
	if eof.EndByte < s.expectedEOFByte {
		s.eofEarly = true
	}
	s.lastEndByte = eof.EndByte
	s.lastSymbol = 0
	s.lastWasEOF = true
	*out = eof
	return true
}

// ccoreCompactRecords exposes the stored records to the internal equality harness.
func ccoreCompactRecords(value any, w io.Writer) (hash, rows uint64) {
	t, ok := value.(*Tree)
	if !ok || t == nil {
		return 0, 0
	}
	o := t.ccoreOwnerOf()
	if o == nil || !o.canUseDirectCore() || o.subtreeRooted {
		return 0, 0
	}
	ct := o.ct
	if ct == nil || ct.Released() {
		return 0, 0
	}
	var cp *ccore.Parser
	var err error
	if cfg, cfgErr := ccoreConfig(t.language); cfgErr == nil {
		cp, err = ccore.NewParser(cfg)
	} else {
		err = cfgErr
	}
	if err != nil {
		if t.language == nil {
			return 0, 0
		}
		st := ccoreLanguageTablesFor(t.language)
		if st == nil || st.checkBind(t.language, true) != nil {
			return 0, 0
		}
		cp, err = st.getForStream(t.language)
		if err != nil {
			return 0, 0
		}
		defer func() {
			if st.streamBase != nil {
				st.streamPool.Put(cp)
			} else {
				st.pool.Put(cp)
			}
		}()
		return cp.Records(ct, w)
	}
	defer cp.FinishScanner()
	return cp.Records(ct, w)
}

// ---------------------------------------------------------------------------
// Public Query / QueryCursor / Highlighter routing over internal/query
// ---------------------------------------------------------------------------

// ccoreQueryLanguageFor builds and caches the immutable *query.Language view of
// lang once per *Language, sharing ccoreTablesFor(lang) so pattern analysis
// subgraphs are computed at most once per language.
func ccoreQueryLanguageFor(lang *Language) (*query.Language, [32]uint16, bool) {
	if lang == nil {
		return nil, [32]uint16{}, false
	}
	ccoreTablesMu.Lock()
	defer ccoreTablesMu.Unlock()
	c := ccoreLanguageTablesForLocked(lang)
	if c.queryLang != nil &&
		len(c.queryLang.FieldNames) == len(lang.fieldNames()) &&
		len(c.queryLang.FieldMapEntries) == len(lang.fieldMapEntries()) {
		return c.queryLang, c.superByBit, c.hasSupers
	}
	meta := make([]query.SymbolMetadata, len(lang.symbolMetadata()))
	for i, m := range lang.symbolMetadata() {
		meta[i] = query.SymbolMetadata{
			Visible:   m.Visible,
			Named:     m.Named,
			Supertype: m.Supertype || slices.Contains(lang.supertypeSymbols(), Symbol(i)),
		}
	}
	var ntAlias [][]uint16
	if len(lang.nonTerminalAliasMap()) > 0 {
		ntAlias = make([][]uint16, len(lang.nonTerminalAliasMap()))
		for i, row := range lang.nonTerminalAliasMap() {
			if len(row) == 0 {
				continue
			}
			r := make([]uint16, len(row))
			for j, s := range row {
				r[j] = uint16(s)
			}
			ntAlias[i] = r
		}
	}
	var aliasSeq [][]uint16
	if len(lang.aliasSequences()) > 0 {
		aliasSeq = make([][]uint16, len(lang.aliasSequences()))
		for i, row := range lang.aliasSequences() {
			if len(row) == 0 {
				continue
			}
			r := make([]uint16, len(row))
			for j, s := range row {
				r[j] = uint16(s)
			}
			aliasSeq[i] = r
		}
	}
	fieldEntries := make([]query.FieldEntry, len(lang.fieldMapEntries()))
	for i, e := range lang.fieldMapEntries() {
		fieldEntries[i] = query.FieldEntry{
			FieldID:    uint16(e.FieldID),
			ChildIndex: e.ChildIndex,
			Inherited:  e.Inherited,
		}
	}
	var primary []uint32
	if len(lang.primaryStateIDs()) > 0 {
		primary = make([]uint32, len(lang.primaryStateIDs()))
		for i, s := range lang.primaryStateIDs() {
			primary[i] = uint32(s)
		}
	}
	var superEntries []uint16
	if len(lang.supertypeMapEntries()) > 0 {
		superEntries = make([]uint16, len(lang.supertypeMapEntries()))
		for i, s := range lang.supertypeMapEntries() {
			superEntries[i] = uint16(s)
		}
	}
	symbolNames := lang.symbolNames()
	for i, name := range lang.symbolNames() {
		if strings.Contains(name, `\?`) {
			symbolNames = make([]string, len(lang.symbolNames()))
			copy(symbolNames, lang.symbolNames()[:i])
			for j := i; j < len(lang.symbolNames()); j++ {
				symbolNames[j] = unescapePunctuationSymbolName(lang.symbolNames()[j])
			}
			break
		}
	}
	ql := &query.Language{
		ABIVersion:          lang.languageVersion(),
		SymbolCount:         lang.symbolCount(),
		TokenCount:          lang.tokenCount(),
		StateCount:          lang.stateCount(),
		FieldCount:          lang.fieldCount(),
		SymbolNames:         symbolNames,
		SymbolMetadata:      meta,
		FieldNames:          lang.fieldNames(),
		NonTerminalAliasMap: ntAlias,
		AliasSequences:      aliasSeq,
		FieldMapSlices:      lang.fieldMapSlices(),
		FieldMapEntries:     fieldEntries,
		PrimaryStateIDs:     primary,
		SupertypeMapSlices:  lang.supertypeMapSlices(),
		SupertypeMapEntries: superEntries,
		Tables:              c.base,
	}
	var superByBit [32]uint16
	hasSupers := false
	ordinal := 0
	for i := range lang.symbolNames() {
		sym := Symbol(i)
		if !((i < len(lang.symbolMetadata()) && lang.symbolMetadata()[i].Supertype) || slices.Contains(lang.supertypeSymbols(), sym)) {
			continue
		}
		if ordinal < 32 {
			superByBit[ordinal] = ql.PublicSymbol(uint16(i))
			hasSupers = true
		}
		ordinal++
	}
	c.queryLang = ql
	c.superByBit = superByBit
	c.hasSupers = hasSupers
	return ql, superByBit, hasSupers
}

type corePatternMeta struct {
	hasNonNodePredicates bool
	hasNodePredicates    bool
	hasDirectives        bool
	predCaptureIDs       [][2]uint16
}

type coreArmPredGroup struct {
	preds           []QueryPredicate
	predCaptureIDs  [][2]uint16
	hasNonNodePreds bool
	hasNodePreds    bool
}

func lowerQueryQuantifier(q queryQuantifier) query.LowerQuantifier {
	switch q {
	case queryQuantifierZeroOrOne:
		return query.LowerQuantifierZeroOrOne
	case queryQuantifierZeroOrMore:
		return query.LowerQuantifierZeroOrMore
	case queryQuantifierOneOrMore:
		return query.LowerQuantifierOneOrMore
	default:
		return query.LowerQuantifierOne
	}
}

func buildCorePredMeta(preds []QueryPredicate, lookupCap func(string) uint16) (meta corePatternMeta, predCapIDs []uint16) {
	if len(preds) == 0 {
		return corePatternMeta{}, nil
	}
	meta.predCaptureIDs = make([][2]uint16, len(preds))
	for j, pred := range preds {
		lID := lookupCap(pred.leftCapture)
		rID := lookupCap(pred.rightCapture)
		meta.predCaptureIDs[j] = [2]uint16{lID, rID}
		if lID != query.NoStep {
			predCapIDs = append(predCapIDs, lID)
		}
		if rID != query.NoStep {
			predCapIDs = append(predCapIDs, rID)
		}
		switch pred.kind {
		case predicateIs, predicateIsNot, predicateSet:
		case predicateOffset, predicateSelectAdjacent, predicateStrip:
			meta.hasDirectives = true
		case predicateHasAncestor, predicateNotHasAncestor, predicateHasParent, predicateNotHasParent:
			meta.hasNodePredicates = true
		default:
			meta.hasNonNodePredicates = true
		}
	}
	return meta, predCapIDs
}

func remapSymbolForLanguage(srcLang, dstLang *Language, sym Symbol, isNamed bool) uint16 {
	if sym == 0 {
		return 0
	}
	if sym == errorSymbol {
		return uint16(errorSymbol)
	}
	if srcLang == nil || dstLang == nil || int(sym) >= len(srcLang.symbolNames()) {
		return query.SymNeverMatch
	}
	name := srcLang.symbolNames()[sym]
	if name == "" {
		return query.SymNeverMatch
	}
	if len(dstLang.symbolMetadata()) == 0 {
		if dstSym, ok := dstLang.SymbolByName(name); ok {
			return uint16(dstSym)
		}
		return query.SymNeverMatch
	}
	fallback := uint16(0)
	for i, dstName := range dstLang.symbolNames() {
		if dstName != name || i >= len(dstLang.symbolMetadata()) {
			continue
		}
		m := dstLang.symbolMetadata()[i]
		if m.Named != isNamed {
			continue
		}
		if m.Visible || m.Supertype {
			return uint16(i)
		}
		if fallback == 0 {
			fallback = uint16(i)
		}
	}
	if fallback != 0 {
		return fallback
	}
	return query.SymNeverMatch
}

func remapSupertypeForLanguage(srcLang, dstLang *Language, super Symbol) (uint16, bool) {
	if super == 0 {
		return 0, true
	}
	if srcLang == nil || dstLang == nil || int(super) >= len(srcLang.symbolNames()) {
		return 0, false
	}
	name := srcLang.symbolNames()[super]
	if name == "" {
		return 0, false
	}
	for i, dstName := range dstLang.symbolNames() {
		if dstName != name {
			continue
		}
		isSuper := (i < len(dstLang.symbolMetadata()) && dstLang.symbolMetadata()[i].Supertype) ||
			slices.Contains(dstLang.supertypeSymbols(), Symbol(i))
		if isSuper {
			return uint16(i), true
		}
	}
	return 0, false
}

func remapFieldForLanguage(srcLang, dstLang *Language, fid FieldID) (uint16, bool) {
	if fid == 0 {
		return 0, true
	}
	if srcLang == nil || dstLang == nil || int(fid) >= len(srcLang.fieldNames()) {
		return 0, false
	}
	name := srcLang.fieldNames()[fid]
	if name == "" {
		return 0, false
	}
	if dstFID, ok := dstLang.FieldByName(name); ok {
		return uint16(dstFID), true
	}
	return 0, false
}

func lowerQuerySteps(steps []QueryStep, srcLang, dstLang *Language, lookupCap func(string) uint16, armPreds *[]coreArmPredGroup) []query.LowerStep {
	if len(steps) == 0 {
		return nil
	}
	remap := srcLang != nil && dstLang != nil && srcLang != dstLang
	out := make([]query.LowerStep, len(steps))
	for i := range steps {
		st := &steps[i]
		ls := query.LowerStep{
			Symbol:       uint16(st.symbol),
			Supertype:    uint16(st.supertype),
			Field:        uint16(st.field),
			IsNamed:      st.isNamed,
			IsMissing:    st.isMissing,
			Depth:        st.depth,
			Quantifier:   lowerQueryQuantifier(st.quantifier),
			AnchorBefore: st.anchorBefore,
			AnchorAfter:  st.anchorAfter,
			Synthetic:    st.synthetic,
			TextMatch:    st.textMatch,
		}
		if remap {
			if !st.synthetic && len(st.alternatives) == 0 {
				if st.textMatch == "" {
					ls.Symbol = remapSymbolForLanguage(srcLang, dstLang, st.symbol, st.isNamed)
				}
				if st.supertype != 0 {
					if sup, ok := remapSupertypeForLanguage(srcLang, dstLang, st.supertype); ok {
						ls.Supertype = sup
					} else {
						ls.Symbol = query.SymNeverMatch
						ls.Supertype = 0
						ls.TextMatch = ""
					}
				}
				if st.field != 0 {
					if fid, ok := remapFieldForLanguage(srcLang, dstLang, st.field); ok {
						ls.Field = fid
					} else {
						ls.Symbol = query.SymNeverMatch
						ls.Field = 0
						ls.TextMatch = ""
					}
				}
			} else if st.field != 0 {
				if fid, ok := remapFieldForLanguage(srcLang, dstLang, st.field); ok {
					ls.Field = fid
				} else {
					ls.Field = query.SymNeverMatch
				}
			}
		}
		if len(st.absentFields) > 0 {
			if remap {
				for _, f := range st.absentFields {
					if fid, ok := remapFieldForLanguage(srcLang, dstLang, f); ok {
						ls.AbsentFields = append(ls.AbsentFields, fid)
					}
				}
			} else {
				ls.AbsentFields = make([]uint16, len(st.absentFields))
				for j, f := range st.absentFields {
					ls.AbsentFields[j] = uint16(f)
				}
			}
		}
		if len(st.captureIDs) > 0 {
			ls.CaptureIDs = make([]uint16, len(st.captureIDs))
			for j, id := range st.captureIDs {
				ls.CaptureIDs[j] = uint16(id)
			}
		}
		if len(st.groupCaptureIDs) > 0 {
			ls.GroupCaptureIDs = make([]uint16, len(st.groupCaptureIDs))
			for j, id := range st.groupCaptureIDs {
				ls.GroupCaptureIDs[j] = uint16(id)
			}
		}
		if len(st.alternatives) > 0 {
			ls.Alternatives = make([]query.LowerAlternative, len(st.alternatives))
			for j := range st.alternatives {
				alt := &st.alternatives[j]
				la := query.LowerAlternative{
					Symbol:    uint16(alt.symbol),
					Supertype: uint16(alt.supertype),
					Field:     uint16(alt.field),
					IsNamed:   alt.isNamed,
					IsMissing: alt.isMissing,
					TextMatch: alt.textMatch,
				}
				if len(alt.captureIDs) > 0 {
					la.CaptureIDs = make([]uint16, len(alt.captureIDs))
					for k, id := range alt.captureIDs {
						la.CaptureIDs[k] = uint16(id)
					}
				}
				if len(alt.steps) > 0 {
					la.Steps = lowerQuerySteps(alt.steps, srcLang, dstLang, lookupCap, armPreds)
					if remap && alt.field != 0 {
						if fid, ok := remapFieldForLanguage(srcLang, dstLang, alt.field); ok {
							la.Field = fid
						} else {
							la.Field = query.SymNeverMatch
						}
					}
				} else if remap {
					if alt.textMatch == "" {
						la.Symbol = remapSymbolForLanguage(srcLang, dstLang, alt.symbol, alt.isNamed)
					}
					if alt.supertype != 0 {
						if sup, ok := remapSupertypeForLanguage(srcLang, dstLang, alt.supertype); ok {
							la.Supertype = sup
						} else {
							la.Symbol = query.SymNeverMatch
							la.Supertype = 0
							la.TextMatch = ""
						}
					}
					if alt.field != 0 {
						if fid, ok := remapFieldForLanguage(srcLang, dstLang, alt.field); ok {
							la.Field = fid
						} else {
							la.Symbol = query.SymNeverMatch
							la.Field = 0
							la.TextMatch = ""
						}
					}
				}
				if predicatesCanRejectMatch(alt.predicates) {
					m, _ := buildCorePredMeta(alt.predicates, lookupCap)
					*armPreds = append(*armPreds, coreArmPredGroup{
						preds:           alt.predicates,
						predCaptureIDs:  m.predCaptureIDs,
						hasNonNodePreds: m.hasNonNodePredicates,
						hasNodePreds:    m.hasNodePredicates,
					})
					la.ArmPredID = uint16(len(*armPreds))
				}
				ls.Alternatives[j] = la
			}
		}
		out[i] = ls
	}
	return out
}

func (q *Query) buildCorePlan(lang *Language) (*query.Query, []corePatternMeta, []coreArmPredGroup, bool) {
	if q == nil || lang == nil {
		return nil, nil, nil, false
	}
	qLang, _, _ := ccoreQueryLanguageFor(lang)
	if qLang == nil {
		return nil, nil, nil, false
	}
	capByName := make(map[string]uint16, len(q.captures))
	for id, name := range q.captures {
		capByName[name] = uint16(id)
	}
	lookupCap := func(name string) uint16 {
		if name == "" {
			return query.NoStep
		}
		if id, ok := capByName[name]; ok {
			return id
		}
		return query.NoStep
	}
	meta := make([]corePatternMeta, len(q.patterns))
	lowerPats := make([]query.LowerPattern, len(q.patterns))
	var armPreds []coreArmPredGroup
	for pi := range q.patterns {
		pat := &q.patterns[pi]
		m, predCapIDs := buildCorePredMeta(pat.predicates, lookupCap)
		meta[pi] = m
		lowerPats[pi] = query.LowerPattern{
			StartByte:      pat.startByte,
			EndByte:        pat.endByte,
			Steps:          lowerQuerySteps(pat.steps, q.lang, lang, lookupCap, &armPreds),
			PredCaptureIDs: predCapIDs,
		}
	}
	cq := query.BuildFromAST(qLang, q.captures, lowerPats)
	for pi := range q.disabledPatternIdx {
		cq.DisablePattern(uint32(pi))
	}
	return cq, meta, armPreds, true
}

// ensureCorePlan lazily lowers q's public AST into an executable *query.Query
// for lang. Queries compiled against lang cache the lowered plan once via
// coreOnce so NewQuery pays zero lowering overhead in compile-only workloads.
func (q *Query) ensureCorePlan(lang *Language) (*query.Query, []corePatternMeta, []coreArmPredGroup, bool) {
	if q == nil || lang == nil {
		return nil, nil, nil, false
	}
	if q.lang != nil && q.lang != lang {
		return q.buildCorePlan(lang)
	}
	q.coreOnce.Do(func() {
		cq, meta, armPreds, ok := q.buildCorePlan(lang)
		if !ok {
			return
		}
		q.coreQuery = cq
		q.coreMeta = meta
		q.coreArmPreds = armPreds
		q.coreOK = true
	})
	if !q.coreOK {
		return nil, nil, nil, false
	}
	return q.coreQuery, q.coreMeta, q.coreArmPreds, true
}

// coreCaptureSlice returns the text of a capture, or nil if source is too short.
func coreCaptureSlice(c *query.NodeCapture, source []byte) []byte {
	if c.EndByte < c.StartByte || uint64(c.EndByte) > uint64(len(source)) {
		return nil
	}
	return source[c.StartByte:c.EndByte]
}

// coreMatchesNonNodePredicatesList evaluates every non-ancestor predicate in
// preds directly over core captures and source bytes with zero *Node or
// string allocations, matching query_predicates.go exactly. Text-predicate
// semantics match tree-sitter CLI v0.27.1 (lib/binding_rust/lib.rs,
// satisfies_text_predicates): every-node predicates pass vacuously on zero
// bound nodes, and #any-* string predicates fall through to true when no
// node satisfies them.
func (q *Query) coreMatchesNonNodePredicatesList(preds []QueryPredicate, ids [][2]uint16, caps []query.NodeCapture, source []byte) bool {
	for idx := range preds {
		pred := &preds[idx]
		leftID, rightID := ids[idx][0], ids[idx][1]
		switch pred.kind {
		case predicateIs, predicateIsNot, predicateSet, predicateOffset, predicateSelectAdjacent, predicateStrip,
			predicateHasAncestor, predicateNotHasAncestor, predicateHasParent, predicateNotHasParent:
			continue
		case predicateEq, predicateNotEq, predicateAnyEq, predicateAnyNotEq:
			positive := pred.kind == predicateEq || pred.kind == predicateAnyEq
			matchAll := pred.kind == predicateEq || pred.kind == predicateNotEq
			if source == nil {
				if !pred.allowMissing {
					return false
				}
				continue
			}
			if pred.rightCapture != "" {
				if !ccorePairEqPredicate(caps, leftID, rightID, positive, matchAll, source) {
					return false
				}
				continue
			}
			found := false
			ok := true // CLI v0.27.1: #any-* fall through to true; every-node scanned below may clear it
			for i := range caps {
				if caps[i].Index != leftID {
					continue
				}
				found = true
				eq := string(coreCaptureSlice(&caps[i], source)) == pred.literal
				if (eq == positive) != matchAll {
					ok = !matchAll
					break
				}
			}
			if !found {
				ok = true // zero bound nodes satisfy text predicates (CLI v0.27.1)
			}
			if !ok {
				return false
			}
		case predicateMatch, predicateLuaMatch, predicateNotMatch, predicateAnyMatch, predicateAnyNotMatch:
			positive := pred.kind != predicateNotMatch && pred.kind != predicateAnyNotMatch
			matchAll := pred.kind == predicateMatch || pred.kind == predicateLuaMatch || pred.kind == predicateNotMatch
			if source == nil {
				if !pred.allowMissing {
					return false
				}
				continue
			}
			found := false
			ok := true // CLI v0.27.1: #any-* fall through to true; every-node scanned below may clear it
			for i := range caps {
				if caps[i].Index != leftID {
					continue
				}
				found = true
				matched := pred.regex != nil && pred.regex.Match(coreCaptureSlice(&caps[i], source))
				if (matched == positive) != matchAll {
					ok = !matchAll
					break
				}
			}
			if !found {
				ok = true // zero bound nodes satisfy text predicates (CLI v0.27.1)
			}
			if !ok {
				return false
			}
		case predicateAnyOf, predicateNotAnyOf:
			positive := pred.kind == predicateAnyOf
			if source == nil {
				if !pred.allowMissing {
					return false
				}
				continue
			}
			found := false
			ok := true
			for i := range caps {
				if caps[i].Index != leftID {
					continue
				}
				found = true
				s := coreCaptureSlice(&caps[i], source)
				inList := false
				for _, v := range pred.values {
					if string(s) == v {
						inList = true
						break
					}
				}
				if inList != positive {
					ok = false
					break
				}
			}
			if !found {
				ok = true // zero bound nodes satisfy text predicates (CLI v0.27.1)
			}
			if !ok {
				return false
			}
		case predicateCount:
			count := 0
			for i := range caps {
				if caps[i].Index == leftID {
					count++
				}
			}
			var ok bool
			switch pred.countOp {
			case ">":
				ok = count > pred.countValue
			case "<":
				ok = count < pred.countValue
			case ">=":
				ok = count >= pred.countValue
			case "<=":
				ok = count <= pred.countValue
			case "==":
				ok = count == pred.countValue
			case "!=":
				ok = count != pred.countValue
			}
			if !ok {
				return false
			}
		case predicateIsExported:
			if source == nil {
				return false
			}
			exported := false
			for i := range caps {
				if caps[i].Index != leftID {
					continue
				}
				s := coreCaptureSlice(&caps[i], source)
				if len(s) > 0 {
					r, _ := utf8.DecodeRune(s)
					exported = r != utf8.RuneError && unicode.IsUpper(r)
				}
				break
			}
			if !exported {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func ccorePairEqPredicate(caps []query.NodeCapture, leftID, rightID uint16, positive, matchAll bool, source []byte) bool {
	i, j := 0, 0
	for {
		for i < len(caps) && caps[i].Index != leftID {
			i++
		}
		for j < len(caps) && caps[j].Index != rightID {
			j++
		}
		// CLI v0.27.1: pairwise scan succeeds when both lists end
		// together, including both empty ([[],[]]); one-sided empty fails.
		if i >= len(caps) || j >= len(caps) {
			return i >= len(caps) && j >= len(caps)
		}
		eq := bytes.Equal(coreCaptureSlice(&caps[i], source), coreCaptureSlice(&caps[j], source))
		if eq != positive && matchAll {
			return false
		}
		if eq == positive && !matchAll {
			return true
		}
		i++
		j++
	}
}

// captureNodes finds the Node of each capture of one query run. The query cursor keeps
// it with the captured node, so that every capture of a node gives the same Node, and
// takes the owner's lock at most once.
type captureNodes struct {
	o     *treeOwner
	cur   *query.Cursor
	start *Node // the node that the query ran on
}

// node returns the Node of a capture. It makes only that node and its ancestors, from
// what the query cursor recorded.
func (c *captureNodes) node(ref query.NodeRef) *Node {
	if n := c.known(ref); n != nil {
		return n
	}
	made := int64(0)
	c.o.mu.Lock()
	n := c.makeLocked(ref, &made)
	c.o.mu.Unlock()
	ccoreViewsMade.Add(made)
	return n
}

// known returns the Node of a capture if this run has asked for it before.
func (c *captureNodes) known(ref query.NodeRef) *Node {
	if ref == 0 {
		return c.start
	}
	n, _ := c.cur.Kept(ref).Ref.(*Node)
	return n
}

func (c *captureNodes) makeLocked(ref query.NodeRef, made *int64) *Node {
	if n := c.known(ref); n != nil {
		return n
	}
	kept := c.cur.Kept(ref)
	n, isNew := c.o.internLocked(kept.Node, c.makeLocked(query.NodeRef(kept.Parent), made))
	if isNew {
		*made++
	}
	kept.Ref = n
	return n
}

// appendTo appends the captures of one match to dst with their Nodes.
func (c *captureNodes) appendTo(dst []QueryCapture, cq *query.Query, captures []query.NodeCapture) []QueryCapture {
	made, locked := int64(0), false
	for i := range captures {
		n := c.known(captures[i].Node)
		if n == nil {
			if !locked {
				c.o.mu.Lock()
				locked = true
			}
			n = c.makeLocked(captures[i].Node, &made)
		}
		dst = append(dst, QueryCapture{CaptureName: cq.CaptureNameForID(uint32(captures[i].Index)), Node: n})
	}
	if locked {
		c.o.mu.Unlock()
		ccoreViewsMade.Add(made)
	}
	return dst
}

func installOwnerArmPredFilter(
	cur *query.Cursor,
	o *treeOwner,
	q *Query,
	cq *query.Query,
	armPreds []coreArmPredGroup,
	startNode *Node,
	lang *Language,
	source []byte,
) {
	if len(armPreds) == 0 {
		return
	}
	var armCaps []QueryCapture
	nodes := captureNodes{o: o, cur: cur, start: startNode}
	cur.SetArmPredicateFilter(func(armID uint16, caps []query.NodeCapture) bool {
		idx := int(armID) - 1
		if idx < 0 || idx >= len(armPreds) {
			return true
		}
		grp := &armPreds[idx]
		if grp.hasNonNodePreds && !q.coreMatchesNonNodePredicatesList(grp.preds, grp.predCaptureIDs, caps, source) {
			return false
		}
		if grp.hasNodePreds {
			armCaps = nodes.appendTo(armCaps[:0], cq, caps)
			return q.matchesPredicates(grp.preds, armCaps, lang, source)
		}
		return true
	})
}

func installNodeArmPredFilter(
	nc *rootNodeQueryCursor,
	q *Query,
	cq *query.Query,
	armPreds []coreArmPredGroup,
	lang *Language,
	source []byte,
) {
	if len(armPreds) == 0 {
		return
	}
	var armCaps []QueryCapture
	nc.SetArmPredicateFilter(func(armID uint16, caps []query.GenericCapture[*Node]) bool {
		idx := int(armID) - 1
		if idx < 0 || idx >= len(armPreds) {
			return true
		}
		grp := &armPreds[idx]
		armCaps = armCaps[:0]
		for _, capItem := range caps {
			armCaps = append(armCaps, QueryCapture{
				CaptureName: cq.CaptureNameForID(uint32(capItem.Index)),
				Node:        capItem.Node,
			})
		}
		return q.matchesPredicates(grp.preds, armCaps, lang, source)
	})
}

func (o *treeOwner) executeQueryWithCursor(
	q *Query,
	root *Node,
	lang *Language,
	source []byte,
	dst []QueryMatch,
	cur *query.Cursor,
) ([]QueryMatch, *query.Cursor, bool) {
	if !o.canUseDirectCore() || o.lang != lang || root == nil || root.core().H == 0 {
		return dst, cur, false
	}
	cq, metaList, armPreds, ok := q.ensureCorePlan(lang)
	if !ok {
		return dst, cur, false
	}
	startVal := *root.core()
	if cur == nil {
		cur = query.NewCursor()
	}
	cur.Exec(cq, o.rd, startVal)

	nodes := captureNodes{o: o, cur: cur, start: root}
	if len(armPreds) > 0 {
		installOwnerArmPredFilter(cur, o, q, cq, armPreds, root, lang, source)
	}

	var capSlab []QueryCapture
	hasDisabledCaps := len(q.disabledCaptureName) > 0

	for {
		nm, ok := cur.NextMatch()
		if !ok {
			break
		}
		pi := int(nm.PatternIndex)
		if q.isPatternDisabled(pi) {
			continue
		}
		meta := &metaList[pi]
		if meta.hasNonNodePredicates {
			if !q.coreMatchesNonNodePredicatesList(q.patterns[pi].predicates, meta.predCaptureIDs, nm.Captures, source) {
				continue
			}
		}

		need := len(nm.Captures)
		var caps []QueryCapture
		start := len(capSlab)
		if need > 0 {
			if len(capSlab)+need > cap(capSlab) {
				allocSize := max(need, 256)
				capSlab = make([]QueryCapture, 0, allocSize)
				start = 0
			}
			capSlab = nodes.appendTo(capSlab, cq, nm.Captures)
			caps = capSlab[start:len(capSlab):len(capSlab)]
		}

		if meta.hasNodePredicates && !q.matchesPredicates(q.patterns[pi].predicates, caps, lang, source) {
			capSlab = capSlab[:start]
			continue
		}
		if meta.hasDirectives {
			caps = q.applyDirectives(q.patterns[pi].predicates, caps, source)
		}
		if hasDisabledCaps {
			caps = q.filterDisabledCaptures(caps)
		}
		dst = append(dst, QueryMatch{
			PatternIndex: pi,
			Captures:     caps,
		})
	}
	return dst, cur, true
}

// highlightMatches streams highlight ranges directly from internal/query over
// o.rd without allocating any *Node headers for patterns that do not use
// ancestor predicates or capture directives.
func (o *treeOwner) highlightMatches(
	q *Query,
	root *Node,
	lang *Language,
	source []byte,
	cur *query.Cursor,
	tiers *highlightTiers,
	patternBase int,
) (*query.Cursor, bool) {
	if !o.canUseDirectCore() || o.lang != lang || root == nil || root.core().H == 0 {
		return cur, false
	}
	cq, metaList, armPreds, ok := q.ensureCorePlan(lang)
	if !ok {
		return cur, false
	}
	startVal := *root.core()
	if cur == nil {
		cur = query.NewCursor()
	}
	cur.Exec(cq, o.rd, startVal)

	priorities := highlightPatternPriorities(q)
	hasDisabledCaps := len(q.disabledCaptureName) > 0
	nodes := captureNodes{o: o, cur: cur, start: root}
	if len(armPreds) > 0 {
		installOwnerArmPredFilter(cur, o, q, cq, armPreds, root, lang, source)
	}
	var scratchCaps []QueryCapture

	for {
		nm, ok := cur.NextMatch()
		if !ok {
			break
		}
		pi := int(nm.PatternIndex)
		if q.isPatternDisabled(pi) {
			continue
		}
		meta := &metaList[pi]
		if meta.hasNonNodePredicates {
			if !q.coreMatchesNonNodePredicatesList(q.patterns[pi].predicates, meta.predCaptureIDs, nm.Captures, source) {
				continue
			}
		}
		priority := int32(defaultHighlightPriority)
		if priorities != nil {
			priority = priorities[pi]
		}
		if !meta.hasNodePredicates && !meta.hasDirectives {
			for _, c := range nm.Captures {
				name := cq.CaptureNameForID(uint32(c.Index))
				if hasDisabledCaps && q.isCaptureDisabled(name) {
					continue
				}
				if c.EndByte <= c.StartByte {
					continue
				}
				tiers.add(priority, HighlightRange{
					StartByte:    c.StartByte,
					EndByte:      c.EndByte,
					Capture:      name,
					PatternIndex: patternBase + pi,
				})
			}
			continue
		}

		scratchCaps = nodes.appendTo(scratchCaps[:0], cq, nm.Captures)
		caps := scratchCaps
		if meta.hasNodePredicates && !q.matchesPredicates(q.patterns[pi].predicates, caps, lang, source) {
			continue
		}
		if meta.hasDirectives {
			caps = q.applyDirectives(q.patterns[pi].predicates, caps, source)
		}
		if hasDisabledCaps {
			caps = q.filterDisabledCaptures(caps)
		}
		for _, c := range caps {
			startByte, endByte := c.ByteRange()
			if endByte <= startByte {
				continue
			}
			tiers.add(priority, HighlightRange{
				StartByte:    startByte,
				EndByte:      endByte,
				Capture:      c.CaptureName,
				PatternIndex: patternBase + pi,
			})
		}
	}
	return cur, true
}

// ---------------------------------------------------------------------------
// Generic internal/query TreeCursor[*Node] adapter for overlay/offset/synthetic trees
// ---------------------------------------------------------------------------

type rootNodeCursorFrame struct {
	node     *Node
	childIdx int
}

type rootNodeTreeCursor struct {
	lang       *Language
	qLang      *query.Language
	superByBit [32]uint16
	hasSupers  bool
	stack      []rootNodeCursorFrame
}

var _ query.TreeCursor[*Node] = (*rootNodeTreeCursor)(nil)

func (tc *rootNodeTreeCursor) reset(lang *Language, qLang *query.Language, superByBit [32]uint16, hasSupers bool, start *Node) {
	tc.lang = lang
	tc.qLang = qLang
	tc.superByBit = superByBit
	tc.hasSupers = hasSupers
	if cap(tc.stack) < 64 {
		tc.stack = make([]rootNodeCursorFrame, 0, 64)
	} else {
		clear(tc.stack)
		tc.stack = tc.stack[:0]
	}
	if start != nil {
		tc.stack = append(tc.stack, rootNodeCursorFrame{node: start, childIdx: -1})
	}
}

func (tc *rootNodeTreeCursor) node() *Node { return tc.stack[len(tc.stack)-1].node }

// parent returns the parent of the current node, or nil at the start node.
func (tc *rootNodeTreeCursor) parent() *Node {
	if tc.AtStart() {
		return nil
	}
	return tc.stack[len(tc.stack)-2].node
}

func (tc *rootNodeTreeCursor) AtStart() bool { return len(tc.stack) < 2 }

func (tc *rootNodeTreeCursor) Start(v *query.NodeView) {
	n := tc.node()
	*v = query.NodeView{
		StartByte: n.StartByte(), EndByte: n.EndByte(), Symbol: ccore.Symbol(tc.symbol(n)),
		Named: n.IsNamed(), Missing: n.IsMissing(), Children: n.ChildCount() != 0,
		Odd: true, // an overlay or a caller can give a node any extent
	}
}

func (tc *rootNodeTreeCursor) Down(v *query.NodeView) query.TreeStep {
	top := tc.node()
	if top.ChildCount() == 0 {
		return query.TreeStepNone
	}
	child := top.Child(0)
	if child == nil {
		return query.TreeStepNone
	}
	tc.stack = append(tc.stack, rootNodeCursorFrame{node: child, childIdx: 0})
	tc.Start(v)
	return query.TreeStepVisible
}

func (tc *rootNodeTreeCursor) Next(v *query.NodeView) query.TreeStep {
	parent := tc.parent()
	if parent == nil {
		return query.TreeStepNone
	}
	cur := &tc.stack[len(tc.stack)-1]
	if cur.childIdx+1 < parent.ChildCount() {
		if next := parent.Child(cur.childIdx + 1); next != nil {
			cur.node = next
			cur.childIdx++
			tc.Start(v)
			return query.TreeStepVisible
		}
	}
	*cur = rootNodeCursorFrame{}
	tc.stack = tc.stack[:len(tc.stack)-1]
	v.StartByte = parent.StartByte()
	return query.TreeStepParent
}

func nodeCursorFieldAt(parent *Node, childIdx int) FieldID {
	if parent == nil || parent.owner == nil || childIdx < 0 {
		return 0
	}
	o := parent.owner
	if s := o.synthetic; s != nil {
		if len(s.cursorFields) > 0 {
			if childIdx >= len(s.cursorFields) {
				return 0
			}
			return s.cursorFields[childIdx]
		}
		if childIdx >= len(s.fieldIDs) {
			return 0
		}
		return s.fieldIDs[childIdx]
	}
	if !o.isLiveCore() || parent.core().H == 0 || uint64(childIdx) >= 1<<32 {
		return 0
	}
	if cached := parent.kid(uint32(childIdx)); cached != nil {
		return FieldID(cached.core().CField)
	}
	k, ok := o.rd.Child(*parent.core(), uint32(childIdx))
	if !ok {
		return 0
	}
	return FieldID(k.CField)
}

func nodeHasChildWithField(n *Node, fid FieldID) bool {
	if n == nil || n.owner == nil || fid == 0 {
		return false
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		if s.fieldLookup != nil {
			if target, present := s.fieldLookup[fid]; present {
				return target != nil
			}
		}
		for i := 0; i < len(s.children) && i < len(s.fieldIDs); i++ {
			if s.fieldIDs[i] == fid {
				return true
			}
		}
		return false
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	_, found := o.rd.FieldPath(*n.core(), uint16(fid))
	return found
}

func (tc *rootNodeTreeCursor) Status(status *query.NodeStatus, supertypes bool) {
	*status = query.NodeStatus{Supertypes: status.Supertypes[:0]}
	cur := tc.stack[len(tc.stack)-1]
	if supertypes && tc.hasSupers {
		mask := cur.node.supertypeMask()
		for mask != 0 {
			bit := bits.TrailingZeros32(mask)
			mask &= mask - 1
			if sym := tc.superByBit[bit]; sym != 0 {
				status.Supertypes = append(status.Supertypes, sym)
			}
		}
	}
	parent := tc.parent()
	if parent == nil {
		return
	}
	fid := nodeCursorFieldAt(parent, cur.childIdx)
	status.FieldID = uint16(fid)

	count := parent.ChildCount()
	if cur.childIdx+1 < count {
		status.HasLaterSiblings = true
		checkLaterField := fid != 0 && queryChildCanHaveLaterSiblingsWithField(parent, cur.childIdx)
		for j := cur.childIdx + 1; j < count; j++ {
			if !status.HasLaterNamedSiblings {
				sib := parent.Child(j)
				if sib != nil && sib.IsNamed() {
					status.HasLaterNamedSiblings = true
				}
			}
			if checkLaterField && !status.CanHaveLaterSiblingsWithThisField {
				if nodeCursorFieldAt(parent, j) == fid {
					status.CanHaveLaterSiblingsWithThisField = true
				}
			}
			if status.HasLaterNamedSiblings && (!checkLaterField || status.CanHaveLaterSiblingsWithThisField) {
				break
			}
		}
	}
}

func (tc *rootNodeTreeCursor) symbol(n *Node) uint16 {
	if n.IsError() {
		return uint16(errorSymbol)
	}
	sym := n.Symbol()
	if int(sym) < len(tc.lang.symbolMetadata()) && tc.lang.symbolMetadata()[sym].Named != n.IsNamed() {
		if pub := tc.lang.PublicSymbolForNamedness(sym, n.IsNamed()); int(pub) < len(tc.lang.symbolMetadata()) && tc.lang.symbolMetadata()[pub].Named == n.IsNamed() {
			return uint16(pub)
		}
		return query.SymNeverMatch
	}
	return tc.qLang.PublicSymbol(uint16(sym))
}

func (tc *rootNodeTreeCursor) ParentIsError() bool {
	parent := tc.parent()
	return parent != nil && tc.symbol(parent) == uint16(errorSymbol)
}

func (tc *rootNodeTreeCursor) Ranges(node, parent *query.NodeRange) bool {
	extent := func(n *Node) query.NodeRange {
		return query.NodeRange{
			StartPoint: tc.NodeStartPoint(n), EndPoint: tc.NodeEndPoint(n), StartByte: n.StartByte(), EndByte: n.EndByte(),
		}
	}
	*node, *parent = extent(tc.node()), query.NodeRange{}
	if tc.AtStart() {
		return false
	}
	*parent = extent(tc.parent())
	return true
}

func (tc *rootNodeTreeCursor) HasChildWithField(fieldID uint16) bool {
	return nodeHasChildWithField(tc.node(), FieldID(fieldID))
}

func (tc *rootNodeTreeCursor) Capture() *Node { return tc.node() }

func (tc *rootNodeTreeCursor) CaptureParent() (n *Node, startByte, endByte uint32) {
	n = tc.parent()
	return n, n.StartByte(), n.EndByte()
}

// Forget has nothing to drop: the tree holds the nodes.
func (tc *rootNodeTreeCursor) Forget([][]query.GenericCapture[*Node]) int { return 0 }

func (tc *rootNodeTreeCursor) SameNode(a, b *Node) bool { return a == b }

func (tc *rootNodeTreeCursor) NodeStartPoint(n *Node) query.Point {
	p := n.StartPoint()
	return query.Point{Row: p.Row, Column: p.Column}
}

func (tc *rootNodeTreeCursor) NodeEndPoint(n *Node) query.Point {
	p := n.EndPoint()
	return query.Point{Row: p.Row, Column: p.Column}
}

func (tc *rootNodeTreeCursor) NodeType(n *Node) string { return n.Type(tc.lang) }

func (tc *rootNodeTreeCursor) NodeIsNamed(n *Node) bool { return n.IsNamed() }

type rootNodeQueryCursor struct {
	query.GenericCursor[*Node, *rootNodeTreeCursor]
	tc rootNodeTreeCursor
}

func newRootNodeQueryCursor() *rootNodeQueryCursor {
	return &rootNodeQueryCursor{
		GenericCursor: *query.NewGenericCursor[*Node, *rootNodeTreeCursor](),
	}
}

func (nc *rootNodeQueryCursor) exec(cq *query.Query, lang *Language, qLang *query.Language, superByBit [32]uint16, hasSupers bool, start *Node) {
	nc.tc.reset(lang, qLang, superByBit, hasSupers, start)
	nc.GenericCursor.Exec(cq, &nc.tc, start == nil)
}

func (q *Query) executeNodesWithCursor(
	root *Node,
	lang *Language,
	source []byte,
	dst []QueryMatch,
	nc *rootNodeQueryCursor,
) ([]QueryMatch, *rootNodeQueryCursor, bool) {
	if root == nil || lang == nil {
		return dst, nc, false
	}
	cq, metaList, armPreds, ok := q.ensureCorePlan(lang)
	if !ok {
		return dst, nc, false
	}
	qLang, superByBit, hasSupers := ccoreQueryLanguageFor(lang)
	if qLang == nil {
		return dst, nc, false
	}
	if nc == nil {
		nc = newRootNodeQueryCursor()
	}
	nc.exec(cq, lang, qLang, superByBit, hasSupers, root)
	installNodeArmPredFilter(nc, q, cq, armPreds, lang, source)

	var capSlab []QueryCapture
	hasDisabledCaps := len(q.disabledCaptureName) > 0

	for {
		nm, ok := nc.NextMatch()
		if !ok {
			break
		}
		pi := int(nm.PatternIndex)
		if q.isPatternDisabled(pi) {
			continue
		}
		meta := &metaList[pi]
		need := len(nm.Captures)
		var caps []QueryCapture
		start := len(capSlab)
		if need > 0 {
			if len(capSlab)+need > cap(capSlab) {
				capSlab = make([]QueryCapture, 0, max(need, 256))
				start = 0
			}
			for _, c := range nm.Captures {
				capSlab = append(capSlab, QueryCapture{
					CaptureName: cq.CaptureNameForID(uint32(c.Index)),
					Node:        c.Node,
				})
			}
			caps = capSlab[start:len(capSlab):len(capSlab)]
		}
		if (meta.hasNonNodePredicates || meta.hasNodePredicates) && !q.matchesPredicates(q.patterns[pi].predicates, caps, lang, source) {
			capSlab = capSlab[:start]
			continue
		}
		if meta.hasDirectives {
			caps = q.applyDirectives(q.patterns[pi].predicates, caps, source)
		}
		if hasDisabledCaps {
			caps = q.filterDisabledCaptures(caps)
		}
		dst = append(dst, QueryMatch{
			PatternIndex: pi,
			Captures:     caps,
		})
	}
	return dst, nc, true
}

// initCore lazily binds c to internal/query on the first NextMatch call so all
// SetByteRange / SetPointRange / SetMaxStartDepth / SetMatchWorkBudget calls
// applied after Query.Exec take effect before Exec.
func (c *QueryCursor) initCore() bool {
	if c.coreInitDone {
		return c.coreActive
	}
	c.coreInitDone = true
	if c.coreStartNode == nil {
		c.done = true
		return false
	}
	if c.coreStartNode.owner != nil && c.coreStartNode.owner.released.Load() {
		c.done = true
		return false
	}
	cq, metaList, armPreds, ok := c.query.ensureCorePlan(c.lang)
	if !ok {
		c.done = true
		return false
	}

	if o := c.coreOwner; o != nil && o.canUseDirectCore() && o.lang == c.lang && c.coreStartNode.core().H != 0 {
		startVal := *c.coreStartNode.core()
		cur := query.NewCursor()
		if c.hasByteRange {
			cur.SetByteRangeExact(c.startByte, c.endByte)
		}
		if c.hasPointRange {
			cur.SetPointRangeExact(
				query.Point{Row: c.startPoint.Row, Column: c.startPoint.Column},
				query.Point{Row: c.endPoint.Row, Column: c.endPoint.Column},
			)
		}
		if c.hasMaxStartDepth {
			cur.SetMaxStartDepth(c.maxStartDepth)
		}
		if c.workBudget > 0 {
			if c.workBudgetExplicit {
				cur.SetWorkBudget(uint64(c.workBudget))
			} else {
				cur.SetAttemptWorkBudget(uint64(c.workBudget))
			}
		}
		cur.Exec(cq, o.rd, startVal)
		if len(armPreds) > 0 {
			installOwnerArmPredFilter(cur, o, c.query, cq, armPreds, c.coreStartNode, c.lang, c.source)
		}
		c.coreNodes = captureNodes{o: o, cur: cur, start: c.coreStartNode}
		c.coreQuery = cq
		c.coreMeta = metaList
		c.coreArmPreds = armPreds
		c.coreCursor = cur
		c.coreActive = true
		return true
	}

	qLang, superByBit, hasSupers := ccoreQueryLanguageFor(c.lang)
	if qLang == nil {
		c.done = true
		return false
	}
	nc := newRootNodeQueryCursor()
	if c.hasByteRange {
		nc.SetByteRangeExact(c.startByte, c.endByte)
	}
	if c.hasPointRange {
		nc.SetPointRangeExact(
			query.Point{Row: c.startPoint.Row, Column: c.startPoint.Column},
			query.Point{Row: c.endPoint.Row, Column: c.endPoint.Column},
		)
	}
	if c.hasMaxStartDepth {
		nc.SetMaxStartDepth(c.maxStartDepth)
	}
	if c.workBudget > 0 {
		if c.workBudgetExplicit {
			nc.SetWorkBudget(uint64(c.workBudget))
		} else {
			nc.SetAttemptWorkBudget(uint64(c.workBudget))
		}
	}
	nc.exec(cq, c.lang, qLang, superByBit, hasSupers, c.coreStartNode)
	installNodeArmPredFilter(nc, c.query, cq, armPreds, c.lang, c.source)
	c.coreOwner = nil
	c.coreQuery = cq
	c.coreMeta = metaList
	c.coreArmPreds = armPreds
	c.coreNodeCursor = nc
	c.coreActive = true
	return true
}

func (c *QueryCursor) nextMatchCore() (QueryMatch, bool) {
	if c.coreNodeCursor != nil {
		return c.nextMatchCoreNode()
	}
	q := c.query
	o := c.coreOwner
	cq := c.coreQuery
	cur := c.coreCursor
	if o == nil || !o.canUseDirectCore() {
		c.done = true
		return QueryMatch{}, false
	}
	hasDisabledCaps := len(q.disabledCaptureName) > 0

	for {
		nm, ok := cur.NextMatch()
		if !ok {
			if cur.DidExceedMatchLimit() {
				c.didExceedMatchLim = true
			}
			c.done = true
			return QueryMatch{}, false
		}
		pi := int(nm.PatternIndex)
		if q.isPatternDisabled(pi) {
			continue
		}
		meta := &c.coreMeta[pi]
		if meta.hasNonNodePredicates {
			if !q.coreMatchesNonNodePredicatesList(q.patterns[pi].predicates, meta.predCaptureIDs, nm.Captures, c.source) {
				continue
			}
		}

		need := len(nm.Captures)
		var caps []QueryCapture
		start := len(c.coreCapSlab)
		if need > 0 {
			if len(c.coreCapSlab)+need > cap(c.coreCapSlab) {
				c.coreCapSlab = make([]QueryCapture, 0, max(need, 64))
				start = 0
			}
			c.coreCapSlab = c.coreNodes.appendTo(c.coreCapSlab, cq, nm.Captures)
			caps = c.coreCapSlab[start:len(c.coreCapSlab):len(c.coreCapSlab)]
		}

		if meta.hasNodePredicates && !q.matchesPredicates(q.patterns[pi].predicates, caps, c.lang, c.source) {
			c.coreCapSlab = c.coreCapSlab[:start]
			continue
		}
		if meta.hasDirectives {
			caps = q.applyDirectives(q.patterns[pi].predicates, caps, c.source)
		}
		if hasDisabledCaps {
			caps = q.filterDisabledCaptures(caps)
		}
		return QueryMatch{
			PatternIndex: pi,
			Captures:     caps,
		}, true
	}
}

func (c *QueryCursor) nextMatchCoreNode() (QueryMatch, bool) {
	q := c.query
	cq := c.coreQuery
	nc := c.coreNodeCursor
	hasDisabledCaps := len(q.disabledCaptureName) > 0

	for {
		nm, ok := nc.NextMatch()
		if !ok {
			if nc.DidExceedMatchLimit() {
				c.didExceedMatchLim = true
			}
			c.done = true
			return QueryMatch{}, false
		}
		pi := int(nm.PatternIndex)
		if q.isPatternDisabled(pi) {
			continue
		}
		meta := &c.coreMeta[pi]
		need := len(nm.Captures)
		var caps []QueryCapture
		start := len(c.coreCapSlab)
		if need > 0 {
			if len(c.coreCapSlab)+need > cap(c.coreCapSlab) {
				c.coreCapSlab = make([]QueryCapture, 0, max(need, 64))
				start = 0
			}
			for _, capItem := range nm.Captures {
				c.coreCapSlab = append(c.coreCapSlab, QueryCapture{
					CaptureName: cq.CaptureNameForID(uint32(capItem.Index)),
					Node:        capItem.Node,
				})
			}
			caps = c.coreCapSlab[start:len(c.coreCapSlab):len(c.coreCapSlab)]
		}
		if (meta.hasNonNodePredicates || meta.hasNodePredicates) && !q.matchesPredicates(q.patterns[pi].predicates, caps, c.lang, c.source) {
			c.coreCapSlab = c.coreCapSlab[:start]
			continue
		}
		if meta.hasDirectives {
			caps = q.applyDirectives(q.patterns[pi].predicates, caps, c.source)
		}
		if hasDisabledCaps {
			caps = q.filterDisabledCaptures(caps)
		}
		return QueryMatch{
			PatternIndex: pi,
			Captures:     caps,
		}, true
	}
}

// nextCaptureCore returns the next capture from the direct core cursor, in
// C ts_query_cursor_next_capture order (C/query.c:4736-4872), with the id of
// its match. It is the capture-order counterpart of nextMatchCore: it drops a
// disabled pattern's match and a match whose predicates fail with
// RemoveMatch (C/query.c:4696-4734), as the C bindings do
// (cgo_harness/internal/coracle/query.go:1034-1053), and applies directives.
// Predicates see the captures the match holds when the capture is returned.
// The third result reports a capture that a directive dropped after its
// predicates passed, so the caller can count its match before skipping it.
func (c *QueryCursor) nextCaptureCore() (QueryCapture, uint32, bool, bool) {
	if c.coreNodeCursor != nil {
		return c.nextCaptureCoreNode()
	}
	q := c.query
	o := c.coreOwner
	cq := c.coreQuery
	cur := c.coreCursor
	if o == nil || !o.canUseDirectCore() {
		c.done = true
		return QueryCapture{}, 0, false, false
	}
	for {
		nm, idx, ok := cur.NextCapture()
		if !ok {
			if cur.DidExceedMatchLimit() {
				c.didExceedMatchLim = true
			}
			c.done = true
			return QueryCapture{}, 0, false, false
		}
		pi := int(nm.PatternIndex)
		if q.isPatternDisabled(pi) {
			cur.RemoveMatch(nm.ID)
			continue
		}
		meta := &c.coreMeta[pi]
		preds := q.patterns[pi].predicates
		checked := c.predicatesPassedFor(nm.ID, nm.StateSerial, len(nm.Captures))
		if meta.hasNonNodePredicates && !checked &&
			!q.coreMatchesNonNodePredicatesList(preds, meta.predCaptureIDs, nm.Captures, c.source) {
			cur.RemoveMatch(nm.ID)
			continue
		}
		if !meta.hasDirectives && (!meta.hasNodePredicates || checked) {
			if meta.hasNonNodePredicates && !checked {
				c.notePredicatesPassed(nm.ID, nm.StateSerial, len(nm.Captures))
			}
			src := nm.Captures[idx]
			return QueryCapture{
				CaptureName: cq.CaptureNameForID(uint32(src.Index)),
				Node:        c.coreNodes.node(src.Node),
			}, nm.ID, false, true
		}
		if meta.hasDirectives && !directivesNeedWholeList(preds) && (!meta.hasNodePredicates || checked) {
			if (meta.hasNonNodePredicates || meta.hasNodePredicates) && !checked {
				c.notePredicatesPassed(nm.ID, nm.StateSerial, len(nm.Captures))
			}
			src := nm.Captures[idx]
			single := QueryCapture{
				CaptureName: cq.CaptureNameForID(uint32(src.Index)),
				Node:        c.coreNodes.node(src.Node),
			}
			var adjacent func(rightCapture string, left QueryCapture) bool
			if hasSelectAdjacentFor(preds, single.CaptureName) {
				adjacent = func(rightCapture string, left QueryCapture) bool {
					if left.Node == nil {
						return false
					}
					start, end := left.Node.StartByte(), left.Node.EndByte()
					for _, anchorCap := range nm.Captures {
						if cq.CaptureNameForID(uint32(anchorCap.Index)) != rightCapture {
							continue
						}
						anchorNode := c.coreNodes.node(anchorCap.Node)
						if anchorNode == nil {
							continue
						}
						if end == anchorNode.StartByte() || start == anchorNode.EndByte() {
							return true
						}
					}
					return false
				}
			}
			capture, kept := q.directiveCaptureAtOne(preds, single, c.source, &c.directiveScratch, adjacent)
			if !kept {
				return QueryCapture{}, nm.ID, true, true
			}
			return capture, nm.ID, false, true
		}
		caps := c.coreNodes.appendTo(c.captureScratch[:0], cq, nm.Captures)
		c.captureScratch = caps
		if meta.hasNodePredicates && !checked && !q.matchesPredicates(preds, caps, c.lang, c.source) {
			cur.RemoveMatch(nm.ID)
			continue
		}
		if (meta.hasNonNodePredicates || meta.hasNodePredicates) && !checked {
			c.notePredicatesPassed(nm.ID, nm.StateSerial, len(nm.Captures))
		}
		if !meta.hasDirectives {
			return caps[idx], nm.ID, false, true
		}
		if !directivesNeedWholeList(preds) {
			single := caps[idx]
			var adjacent func(rightCapture string, left QueryCapture) bool
			if hasSelectAdjacentFor(preds, single.CaptureName) {
				adjacent = func(rightCapture string, left QueryCapture) bool {
					return adjacentToCaptureNamed(left, rightCapture, caps)
				}
			}
			capture, kept := q.directiveCaptureAtOne(preds, single, c.source, &c.directiveScratch, adjacent)
			if !kept {
				return QueryCapture{}, nm.ID, true, true
			}
			return capture, nm.ID, false, true
		}
		capture, kept := q.directiveCaptureAt(preds, caps, int(idx), c.source, &c.directiveScratch)
		if !kept {
			return QueryCapture{}, nm.ID, true, true
		}
		return capture, nm.ID, false, true
	}
}

// nextCaptureCoreNode is nextCaptureCore for the *Node root cursor, the
// capture-order counterpart of nextMatchCoreNode.
func (c *QueryCursor) nextCaptureCoreNode() (QueryCapture, uint32, bool, bool) {
	q := c.query
	cq := c.coreQuery
	nc := c.coreNodeCursor
	for {
		nm, idx, ok := nc.NextCapture()
		if !ok {
			if nc.DidExceedMatchLimit() {
				c.didExceedMatchLim = true
			}
			c.done = true
			return QueryCapture{}, 0, false, false
		}
		pi := int(nm.PatternIndex)
		if q.isPatternDisabled(pi) {
			nc.RemoveMatch(nm.ID)
			continue
		}
		meta := &c.coreMeta[pi]
		preds := q.patterns[pi].predicates
		checked := c.predicatesPassedFor(nm.ID, nm.StateSerial, len(nm.Captures))
		hasPredicates := meta.hasNonNodePredicates || meta.hasNodePredicates
		if !meta.hasNonNodePredicates && !meta.hasNodePredicates && !meta.hasDirectives {
			src := nm.Captures[idx]
			return QueryCapture{CaptureName: cq.CaptureNameForID(uint32(src.Index)), Node: src.Node}, nm.ID, false, true
		}
		if !meta.hasDirectives && (!hasPredicates || checked) {
			src := nm.Captures[idx]
			return QueryCapture{CaptureName: cq.CaptureNameForID(uint32(src.Index)), Node: src.Node}, nm.ID, false, true
		}
		if meta.hasDirectives && !directivesNeedWholeList(preds) && (!hasPredicates || checked) {
			src := nm.Captures[idx]
			single := QueryCapture{CaptureName: cq.CaptureNameForID(uint32(src.Index)), Node: src.Node}
			var adjacent func(rightCapture string, left QueryCapture) bool
			if hasSelectAdjacentFor(preds, single.CaptureName) {
				adjacent = func(rightCapture string, left QueryCapture) bool {
					if left.Node == nil {
						return false
					}
					start, end := left.Node.StartByte(), left.Node.EndByte()
					for _, anchorCap := range nm.Captures {
						if cq.CaptureNameForID(uint32(anchorCap.Index)) != rightCapture || anchorCap.Node == nil {
							continue
						}
						if end == anchorCap.Node.StartByte() || start == anchorCap.Node.EndByte() {
							return true
						}
					}
					return false
				}
			}
			capture, kept := q.directiveCaptureAtOne(preds, single, c.source, &c.directiveScratch, adjacent)
			if !kept {
				return QueryCapture{}, nm.ID, true, true
			}
			return capture, nm.ID, false, true
		}
		caps := c.captureScratch[:0]
		for _, capItem := range nm.Captures {
			caps = append(caps, QueryCapture{CaptureName: cq.CaptureNameForID(uint32(capItem.Index)), Node: capItem.Node})
		}
		c.captureScratch = caps
		if hasPredicates && !checked {
			if !q.matchesPredicates(preds, caps, c.lang, c.source) {
				nc.RemoveMatch(nm.ID)
				continue
			}
			c.notePredicatesPassed(nm.ID, nm.StateSerial, len(nm.Captures))
		}
		if !meta.hasDirectives {
			return caps[idx], nm.ID, false, true
		}
		if !directivesNeedWholeList(preds) {
			single := caps[idx]
			var adjacent func(rightCapture string, left QueryCapture) bool
			if hasSelectAdjacentFor(preds, single.CaptureName) {
				adjacent = func(rightCapture string, left QueryCapture) bool {
					return adjacentToCaptureNamed(left, rightCapture, caps)
				}
			}
			capture, kept := q.directiveCaptureAtOne(preds, single, c.source, &c.directiveScratch, adjacent)
			if !kept {
				return QueryCapture{}, nm.ID, true, true
			}
			return capture, nm.ID, false, true
		}
		capture, kept := q.directiveCaptureAt(preds, caps, int(idx), c.source, &c.directiveScratch)
		if !kept {
			return QueryCapture{}, nm.ID, true, true
		}
		return capture, nm.ID, false, true
	}
}

// ---------------------------------------------------------------------------
// Direct ccore.NodeReader consumer helpers (zero public *Node header creation)
// ---------------------------------------------------------------------------

// directCoreTreeRoot returns the live core reader, root header, and start
// occurrence value for tree when it is eligible for direct core reads (no
// overlay, offset, synthetic backing, release, or language mismatch).
func directCoreTreeRoot(tree *Tree) (ccore.NodeReader, *Node, ccore.Node, bool) {
	if tree == nil {
		return ccore.NodeReader{}, nil, ccore.Node{}, false
	}
	root := tree.RootNode()
	lang := tree.Language()
	if root == nil || lang == nil {
		return ccore.NodeReader{}, nil, ccore.Node{}, false
	}
	o := ccoreDirectOwnerOf(root)
	if o == nil || o.lang != lang || root.core().H == 0 {
		return ccore.NodeReader{}, nil, ccore.Node{}, false
	}
	return o.rd, root, *root.core(), true
}

// coreNodeText mirrors Node.Text(source) exactly: an out-of-range span yields "".
func coreNodeText(rd ccore.NodeReader, n ccore.Node, source []byte) string {
	if n.Null() {
		return ""
	}
	startByte, endByte := rd.StartByte(n), rd.EndByte(n)
	// Compare in uint64 before converting to int: on a 32-bit platform
	// int(x) of a large uint32 is negative and would pass a <= len check.
	if endByte < startByte || uint64(startByte) > uint64(len(source)) || uint64(endByte) > uint64(len(source)) {
		return ""
	}
	return string(source[int(startByte):int(endByte)])
}

// coreNodeType mirrors Node.Type(lang) directly over rd.
func coreNodeType(rd ccore.NodeReader, n ccore.Node, lang *Language) string {
	if n.Null() || lang == nil {
		return ""
	}
	return symbolTypeName(Symbol(rd.Symbol(n)), lang)
}

// coreNodeRange returns the canonical UTF-8 byte/point range of n over rd.
func coreNodeRange(rd ccore.NodeReader, n ccore.Node) Range {
	if n.Null() {
		return Range{}
	}
	end := rd.End(n)
	return Range{
		StartByte:  n.Start.Bytes(),
		EndByte:    end.Bytes(),
		StartPoint: Point{Row: n.Start.Row(), Column: n.Start.Col()},
		EndPoint:   Point{Row: end.Row(), Column: end.Col()},
	}
}

// coreChildByFieldID mirrors Node.ChildByFieldName using ccore.NodeReader.ChildByFieldID
// so direct and hidden/inherited fields resolve identically without interning *Node headers.
func coreChildByFieldID(rd ccore.NodeReader, n ccore.Node, fid FieldID) (ccore.Node, bool) {
	if n.Null() || fid == 0 {
		return ccore.Node{}, false
	}
	return rd.ChildByFieldID(n, uint16(fid))
}

func coreChildByFieldName(rd ccore.NodeReader, n ccore.Node, name string, lang *Language) (ccore.Node, bool) {
	if n.Null() || lang == nil {
		return ccore.Node{}, false
	}
	fid, ok := lang.FieldByName(name)
	if !ok || fid == 0 {
		return ccore.Node{}, false
	}
	return coreChildByFieldID(rd, n, fid)
}

func walkCoreTree(rd ccore.NodeReader, root ccore.Node, visit func(ccore.Node) bool) {
	rd.WalkVisible(root, func(n ccore.Node, _ int) bool {
		return visit(n)
	})
}

func firstDescendantByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, types ...string) (ccore.Node, bool) {
	if n.Null() {
		return ccore.Node{}, false
	}
	var found ccore.Node
	foundOK := false
	rd.WalkVisible(n, func(cur ccore.Node, _ int) bool {
		if foundOK {
			return false
		}
		typ := coreNodeType(rd, cur, lang)
		for _, want := range types {
			if typ == want {
				found = cur
				foundOK = true
				return false
			}
		}
		return true
	})
	return found, foundOK
}

func firstDescendantTextCore(rd ccore.NodeReader, n ccore.Node, lang *Language, source []byte, types ...string) string {
	if child, ok := firstDescendantByTypeCore(rd, n, lang, types...); ok {
		return coreNodeText(rd, child, source)
	}
	return ""
}

func lastDescendantByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, types ...string) (ccore.Node, bool) {
	if n.Null() {
		return ccore.Node{}, false
	}
	var found ccore.Node
	foundOK := false
	rd.WalkVisible(n, func(cur ccore.Node, _ int) bool {
		typ := coreNodeType(rd, cur, lang)
		for _, want := range types {
			if typ == want {
				found = cur
				foundOK = true
				break
			}
		}
		return true
	})
	return found, foundOK
}

func collectDescendantsByTypeCore(rd ccore.NodeReader, n ccore.Node, lang *Language, typ string) []ccore.Node {
	if n.Null() {
		return nil
	}
	var out []ccore.Node
	rd.WalkVisible(n, func(cur ccore.Node, _ int) bool {
		if coreNodeType(rd, cur, lang) == typ {
			out = append(out, cur)
		}
		return true
	})
	return out
}

var coreQueryCursorPool = sync.Pool{
	New: func() any {
		return query.NewCursor()
	},
}

func acquireCoreQueryCursor() *query.Cursor {
	return coreQueryCursorPool.Get().(*query.Cursor)
}

func releaseCoreQueryCursor(cur *query.Cursor) {
	if cur == nil {
		return
	}
	cur.ClearTree()
	coreQueryCursorPool.Put(cur)
}

func coreNodeMatchesAnyType(rd ccore.NodeReader, n ccore.Node, names []string, lang *Language) bool {
	if n.Null() || lang == nil {
		return false
	}
	if typeNameMatchesAny(coreNodeType(rd, n, lang), names) {
		return true
	}
	internal := Symbol(rd.Symbol(n))
	public := lang.PublicSymbol(internal)
	for _, name := range names {
		if nodeSymbolMatchesTypeName(internal, public, name, lang) {
			return true
		}
	}
	return false
}

// coreMatchesNodePredicatesList evaluates #has-parent?, #not-has-parent?,
// #has-ancestor?, and #not-has-ancestor? directly over core value captures
// from the nodes the cursor kept, without interning any public *Node headers.
func (q *Query) coreMatchesNodePredicatesList(
	preds []QueryPredicate,
	ids [][2]uint16,
	caps []query.NodeCapture,
	cur *query.Cursor,
	rd ccore.NodeReader,
	startNode *Node,
	lang *Language,
) bool {
	for idx := range preds {
		pred := &preds[idx]
		var parentOnly, negated bool
		switch pred.kind {
		case predicateHasParent:
			parentOnly = true
		case predicateNotHasParent:
			parentOnly = true
			negated = true
		case predicateHasAncestor:
		case predicateNotHasAncestor:
			negated = true
		default:
			continue
		}
		leftID := ids[idx][0]
		found, matched := false, false
		for i := range caps {
			if caps[i].Index != leftID {
				continue
			}
			found = true
			if matched = coreHasAncestor(cur, caps[i].Node, pred.values, parentOnly, rd, startNode, lang); matched {
				break
			}
		}
		if !(found && (matched != negated)) {
			return false
		}
	}
	return true
}

// coreHasAncestor reports whether an ancestor of a captured node has one of the types,
// or with parentOnly whether its parent has. The start node of the query and the nodes
// above it count too.
func coreHasAncestor(cur *query.Cursor, ref query.NodeRef, types []string, parentOnly bool, rd ccore.NodeReader, startNode *Node, lang *Language) bool {
	for ref != 0 {
		ref = query.NodeRef(cur.Kept(ref).Parent)
		if coreNodeMatchesAnyType(rd, cur.Kept(ref).Node, types, lang) {
			return true
		}
		if parentOnly {
			return false
		}
	}
	if startNode == nil {
		return false
	}
	for p := startNode.parent; p != nil; p = p.Parent() {
		if nodeTypeMatchesAnyWithReader(p, types, lang, publicQueryReader{}) {
			return true
		}
		if parentOnly {
			return false
		}
	}
	return false
}

// installCoreValueArmPredFilter evaluates arm-local alternation predicates
// directly over value captures without interning any public *Node headers.
func installCoreValueArmPredFilter(
	cur *query.Cursor,
	rd ccore.NodeReader,
	q *Query,
	armPreds []coreArmPredGroup,
	startNode *Node,
	lang *Language,
	source []byte,
) {
	if len(armPreds) == 0 {
		return
	}
	cur.SetArmPredicateFilter(func(armID uint16, caps []query.NodeCapture) bool {
		idx := int(armID) - 1
		if idx < 0 || idx >= len(armPreds) {
			return true
		}
		grp := &armPreds[idx]
		if grp.hasNonNodePreds && !q.coreMatchesNonNodePredicatesList(grp.preds, grp.predCaptureIDs, caps, source) {
			return false
		}
		if grp.hasNodePreds && !q.coreMatchesNodePredicatesList(grp.preds, grp.predCaptureIDs, caps, cur, rd, startNode, lang) {
			return false
		}
		return true
	})
}
