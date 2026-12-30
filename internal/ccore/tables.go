package ccore

// Tables is the language data the core reads. The root adapter builds one per
// language (ccore_bind.go); lookups are plain slice reads with no interface
// and no error return. Slices of basic types are shared with the language;
// the action, lex-mode and alias tables are converted once.
//
// Ports of C/language.c and C/language.h (runtime 0.27.1):
//   ts_language_lookup, ts_language_table_entry, ts_language_next_state,
//   ts_language_has_actions, ts_language_is_reserved_word,
//   ts_language_symbol_metadata, ts_language_symbol_name,
//   ts_language_lookaheads (ts_lookahead_iterator__next).
// The action-index and goto lookups return what the tables of the loaded language
// hold (bind.CheckTables); the cgo_harness test TestCcoreTables checks that.

// SmallPair is one (symbol, value) pair of a small state's sparse lookup.
type SmallPair struct{ Sym, Val uint16 }

// Parse action kinds, in the root package's order.
const (
	ActionShift uint8 = iota
	ActionReduce
	ActionAccept
	ActionRecover
)

// Action is one parse action (C TSParseAction).
// Exported field order is preserved for JSON golden compatibility.
type Action struct {
	Type              uint8
	State             uint32
	Symbol            Symbol
	ChildCount        uint8
	DynamicPrecedence int16
	ProductionID      uint16
	Extra             bool
	Repetition        bool
}

const (
	actionKindUnprepared uint8 = iota
	actionKindEmpty
	actionKindSingleShift
	actionKindSingleReduce
	actionKindRepeatReduce
	actionKindOther
)

// ActionEntry is the group of actions for one (state, symbol) pair.
type ActionEntry struct {
	Reusable bool
	fastKind uint8
	// OrigFirstIsShift and OrigFirstShiftState keep the first action of an
	// entry that prepareActions reordered, for Goto. They are exported so a
	// prepared table keeps them through a JSON round trip; a table that was
	// not reordered (every C table) leaves them out of the JSON.
	OrigFirstIsShift    bool   `json:",omitempty"`
	OrigFirstShiftState uint32 `json:",omitempty"`
	Actions             []Action
	first               Action
}

// LexMode is C's TSLexerMode. Index is the DFA start state the lex walk
// takes (the root's LexMode.LexStateIndex); it is a function of the other
// fields, so struct equality keeps the meaning C gives to mode equality.
type LexMode struct {
	LexState                  uint16
	ExternalLexState          uint16
	ReservedWordSetID         uint16
	AfterWhitespaceLexState   uint16
	LexStateID                uint32
	AfterWhitespaceLexStateID uint32
	Index                     uint32
}

func (m LexMode) afterWhitespaceIndex() uint32 {
	if m.AfterWhitespaceLexStateID != 0 {
		return m.AfterWhitespaceLexStateID
	}
	return uint32(m.AfterWhitespaceLexState)
}

// SymbolMeta is C's TSSymbolMetadata (the fields the core reads).
type SymbolMeta struct{ Visible, Named bool }

// Tables holds one language's parse tables and symbol data.
type Tables struct {
	TokenCount   uint32
	StateCount   uint32
	InitialState uint32
	DenseLimit   int
	SmallBase    int

	Dense            [][]uint16 // [state][symbol] -> action index
	SmallMap         []uint32   // small state -> offset into Small
	Small            []uint16   // compressed sparse table
	SmallTokenLookup [][]uint16 // derived dense rows of small states (may be nil)
	SmallLookup      [][]SmallPair
	LargeStateGotos  map[uint64]uint32 // key: state<<32 | symbol

	Actions  []ActionEntry
	LexModes []LexMode
	Meta     []SymbolMeta
	Names    []string
	Alias    [][]Symbol // [production id][structural child] -> alias symbol

	KeywordCapture         Symbol
	ReservedWords          []Symbol
	MaxReservedWordSetSize uint16

	// The lex automata (lexdfa.go). The ASCII tables are an optional speed-up
	// derived from the transitions; the walk gives the same answer without them.
	LexStates         []LexDFAState
	LexAscii          [][128]int32 `json:"-"`
	LexAscii16        [][128]int16 `json:"-"`
	KeywordLexStates  []LexDFAState
	KeywordLexAscii   [][128]int32 `json:"-"`
	KeywordLexAscii16 [][128]int16 `json:"-"`

	ExternalSymbols   []Symbol // external token index -> symbol
	ExternalLexStates [][]bool // valid-symbol rows; empty: derived from the action table
	ImmediateTokens   []bool   `json:"ImmediateTokens,omitempty"` // grammargen token.immediate() bitmask; nil for C blobs

	// Precomputed compact views built by Prepare/BuildAscii (json:"-").
	extraNonterminals  []bool      `json:"-"` // nonterminal symbols reduced with Action.Extra (grammargen extra chains)
	prodHasAlias       []bool      `json:"-"` // productionID has at least one non-zero symbol in Alias[productionID]
	hiddenAlias        bool        `json:"-"` // an alias in Alias is a symbol that is not visible (no generated grammar has one)
	versionCap         int         `json:"-"` // max live GLR versions in condense (C maxVersionCount=6; wider only for grammargen multi-shift entries)
	burstTable         []uint16    `json:"-"`
	burstActMeta       []uint64    `json:"-"` // per action index: packed symbol, childCount, metaFlags, fragile, eligible, productionID, dynPrec
	leafMetaFlags      [256]uint64 `json:"-"` // precomputed inlInline|inlVisible|inlNamed for symbol IDs < 256
	heapMetaFlags      [256]uint16 `json:"-"` // precomputed heapVisible|heapNamed for symbol IDs < 256
	flatTable          []uint16    `json:"-"` // flat [state*flatCols+sym] when StateCount*cols <= flatTableMaxEntries
	flatStates         uint32      `json:"-"`
	flatCols           uint32      `json:"-"`
	rowTable           [][]uint16  `json:"-"` // unified dense/small-token rows by state (zero-copy)
	rowTableComplete   bool        `json:"-"` // true when rowTable holds every Dense and SmallTokenLookup row
	smallPairFlat      []SmallPair `json:"-"`
	smallPairSpan      [][2]uint32 `json:"-"`
	smallGotoSpan      [][2]uint32 `json:"-"` // subspan of smallPairFlat with Sym >= TokenCount
	lexStates          []lexState  `json:"-"`
	kwLexStates        []lexState  `json:"-"`
	kwAsciiStartSimple bool        `json:"-"`
	kwEndOnly          bool        `json:"-"`
	lexLayoutSettled   bool        `json:"-"` // Prepare has set lexLayoutSensitive
	lexLayoutSensitive bool        `json:"-"` // see findLexLayoutSensitive
}

// BuildAscii derives the compact ASCII fast-path tables and flattened lookup
// views from the exported slices (a table read from a file has none).
func (t *Tables) BuildAscii() {
	t.Prepare()
}

// Prepare builds the contiguous flat lookup views (Dense, SmallLookup), the
// compact lex states and the 16-bit ASCII fast-path tables once per language
// binding. Call before sharing *Tables across concurrent parsers.
func (t *Tables) Prepare() {
	t.lexLayoutSensitive, t.lexLayoutSettled = t.findLexLayoutSensitive(), true
	t.prepareMetaFlags()
	t.prepareActions()
	t.lexStates = flattenLexStates(t.LexStates)
	t.LexAscii16 = BuildLexAscii16(t.LexStates)
	if t.LexAscii16 != nil {
		t.LexAscii = nil
		computeLexSelfFlags(t.lexStates, t.LexAscii16)
	} else if len(t.LexStates) != 0 {
		t.LexAscii = BuildLexAscii(t.LexStates)
	} else {
		t.LexAscii = nil
	}
	t.kwLexStates = nil
	t.KeywordLexAscii16 = nil
	t.KeywordLexAscii = nil
	t.kwAsciiStartSimple = false
	t.kwEndOnly = keywordAcceptsEndOnly(t.KeywordLexStates)
	if len(t.KeywordLexStates) != 0 {
		t.kwLexStates = flattenLexStates(t.KeywordLexStates)
		t.KeywordLexAscii16 = BuildLexAscii16(t.KeywordLexStates)
		if t.KeywordLexAscii16 == nil {
			t.KeywordLexAscii = BuildLexAscii(t.KeywordLexStates)
		} else if len(t.kwLexStates) > 0 &&
			t.kwLexStates[0].acceptToken == 0 &&
			t.kwLexStates[0].flags == 0 &&
			t.kwLexStates[0].def < 0 {
			t.kwAsciiStartSimple = true
		}
	}
	t.flattenParseTables()
}

func computeLexSelfFlags(states []lexState, ascii [][128]int16) {
	n := len(states)
	if len(ascii) < n {
		n = len(ascii)
	}
	for s := 0; s < n; s++ {
		row := &ascii[s]
		want := int16(s)
		ident := row['_'] == want
		if ident {
			for c := byte('0'); c <= '9'; c++ {
				if row[c] != want {
					ident = false
					break
				}
			}
		}
		if ident {
			for c := byte('A'); c <= 'Z'; c++ {
				if row[c] != want {
					ident = false
					break
				}
			}
		}
		if ident {
			for c := byte('a'); c <= 'z'; c++ {
				if row[c] != want {
					ident = false
					break
				}
			}
		}
		if ident {
			states[s].flags |= lexFlagSelfIdent
		}
		if row[' '] == want && row['\t'] == want && row['\n'] == want && row['\r'] == want {
			states[s].flags |= lexFlagSelfSpaces
		}
		wantSkip := int16(s) | lexAscii16SkipBit
		if states[s].acceptToken == 0 && states[s].flags&(lexFlagSkip|lexFlagAcceptEnd) == 0 &&
			row[' '] == wantSkip && row['\t'] == wantSkip && row['\n'] == wantSkip && row['\r'] == wantSkip {
			states[s].flags |= lexFlagSelfSkipSpaces
		}
	}
}

func (t *Tables) prepareMetaFlags() {
	var leaf [256]uint64
	var heap [256]uint16
	n := len(t.Meta)
	if n > 256 {
		n = 256
	}
	for s := 0; s < 256; s++ {
		f := inlInline
		var h uint16
		if s < n {
			m := t.Meta[s]
			if m.Visible {
				f |= inlVisible
				h |= heapVisible
			}
			if m.Named {
				f |= inlNamed
				h |= heapNamed
			}
		}
		leaf[s] = f
		heap[s] = h
	}
	t.leafMetaFlags = leaf
	t.heapMetaFlags = heap
}

// findLexLayoutSensitive reports whether lexing can depend on preceding
// whitespace layout: an immediate token, or a lex mode with an
// after-whitespace automaton (through LexMode.afterWhitespaceIndex, in
// either of its representations). It walks one lex mode per parse state, so
// Prepare keeps the answer.
func (t *Tables) findLexLayoutSensitive() bool {
	for _, imm := range t.ImmediateTokens {
		if imm {
			return true
		}
	}
	for _, m := range t.LexModes {
		if m.afterWhitespaceIndex() != 0 {
			return true
		}
	}
	return false
}

func (t *Tables) prepareActions() {
	var extraNT []bool
	var prodHasAlias []bool
	hiddenAlias := false
	for pid := 1; pid < len(t.Alias); pid++ {
		for _, sym := range t.Alias[pid] {
			if sym != 0 {
				if len(prodHasAlias) == 0 {
					prodHasAlias = make([]bool, len(t.Alias))
				}
				prodHasAlias[pid] = true
				if sym != symError && (int(sym) >= len(t.Meta) || !t.Meta[sym].Visible) {
					hiddenAlias = true
				}
			}
		}
	}
	t.prodHasAlias, t.hiddenAlias = prodHasAlias, hiddenAlias
	maxEntryShifts := 0
	for i := range t.Actions {
		e := &t.Actions[i]
		// C's action loop executes reductions before shifts so the shift
		// keeps the earlier GLR version and wins select_earlier ties.
		// grammargen blobs without CCompatibleParseActions can emit shifts
		// before reductions; stably move shifts to the end of multi-action
		// shift/reduce entries without touching entries that contain Accept or
		// Recover (a no-op for all C-imported tables).
		if len(e.Actions) > 1 {
			shiftCount := 0
			needsOrder := false
			onlyShiftReduce := true
			for j := range e.Actions {
				switch e.Actions[j].Type {
				case ActionShift:
					shiftCount++
				case ActionReduce:
					if shiftCount > 0 {
						needsOrder = true
					}
				default:
					onlyShiftReduce = false
				}
			}
			// Only move a single shift after reductions. Moving multiple
			// shifts to the end puts earlier shifts behind competing GLR
			// reductions where they can be dropped if reductions exhaust the
			// parser's fork budget.
			if onlyShiftReduce && needsOrder && shiftCount == 1 {
				if e.Actions[0].Type == ActionShift {
					e.OrigFirstIsShift = true
					e.OrigFirstShiftState = e.Actions[0].State
				}
				for j := 1; j < len(e.Actions); j++ {
					if e.Actions[j].Type != ActionShift {
						a := e.Actions[j]
						k := j
						for k > 0 && e.Actions[k-1].Type == ActionShift {
							e.Actions[k] = e.Actions[k-1]
							k--
						}
						e.Actions[k] = a
					}
				}
			}
		}
		e.first = Action{}
		shifts := 0
		for j := range e.Actions {
			a := e.Actions[j]
			if a.Type == ActionShift && !a.Repetition {
				shifts++
			}
			if a.Type == ActionReduce && a.Extra && uint32(a.Symbol) >= t.TokenCount {
				if len(extraNT) <= int(a.Symbol) {
					grown := make([]bool, int(a.Symbol)+1)
					copy(grown, extraNT)
					extraNT = grown
				}
				extraNT[a.Symbol] = true
			}
		}
		if shifts > maxEntryShifts {
			maxEntryShifts = shifts
		}
		switch len(e.Actions) {
		case 0:
			e.fastKind = actionKindEmpty
		case 1:
			a := e.Actions[0]
			if a.Type == ActionShift && !a.Repetition {
				e.fastKind = actionKindSingleShift
				e.first = a
			} else if a.Type == ActionReduce {
				e.fastKind = actionKindSingleReduce
				e.first = a
			} else {
				e.fastKind = actionKindOther
			}
		case 2:
			a0, a1 := e.Actions[0], e.Actions[1]
			if a0.Type == ActionReduce && a1.Type == ActionShift && a1.Repetition {
				e.fastKind = actionKindRepeatReduce
				e.first = a0
			} else if a1.Type == ActionReduce && a0.Type == ActionShift && a0.Repetition {
				e.fastKind = actionKindRepeatReduce
				e.first = a1
			} else {
				e.fastKind = actionKindOther
			}
		default:
			e.fastKind = actionKindOther
		}
	}
	t.extraNonterminals = extraNT
	if maxEntryShifts > 1 {
		vcap := maxEntryShifts * maxEntryShifts
		if vcap < maxVersionCount {
			vcap = maxVersionCount
		}
		if vcap > 64 {
			vcap = 64
		}
		t.versionCap = vcap
	} else {
		t.versionCap = maxVersionCount
	}
}

func (t *Tables) maxVersions() int {
	if t != nil && t.versionCap > maxVersionCount {
		return t.versionCap
	}
	return maxVersionCount
}

func (t *Tables) hasNonZeroAlias(productionID uint16) bool {
	return t != nil && int(productionID) < len(t.prodHasAlias) && t.prodHasAlias[productionID]
}

const flatTableMaxEntries = 393216 // 768 KiB cap per language

func (t *Tables) flattenParseTables() {
	t.flatTable, t.burstTable, t.burstActMeta = nil, nil, nil
	t.flatStates, t.flatCols = 0, 0
	t.rowTable = nil
	t.rowTableComplete = false
	t.smallPairFlat, t.smallPairSpan, t.smallGotoSpan = nil, nil, nil

	denseRows := len(t.Dense)
	if t.DenseLimit >= 0 && t.DenseLimit < denseRows {
		denseRows = t.DenseLimit
	} else if t.DenseLimit < 0 {
		denseRows = 0
	}
	smallRows := len(t.SmallTokenLookup)
	if len(t.SmallMap) < smallRows {
		smallRows = len(t.SmallMap)
	}
	complete := true
	// Go-only guard: a small base out of range would size the cache from it;
	// leave the small rows out and let validation return ErrSmallBase.
	if t.SmallBase < 0 || int64(t.SmallBase)+int64(smallRows) > int64(t.StateCount) {
		if smallRows > 0 {
			complete = false
		}
		smallRows = 0
	}
	rowCount := denseRows
	if smallRows > 0 && t.SmallBase+smallRows > rowCount {
		rowCount = t.SmallBase + smallRows
	}
	if rowCount > 0 {
		rows := make([][]uint16, rowCount)
		for s := 0; s < denseRows; s++ {
			if row := t.Dense[s]; len(row) > 0 {
				if len(row) <= int(symErrorRepeat) {
					rows[s] = row
				} else {
					complete = false
				}
			}
		}
		for smallIdx := 0; smallIdx < smallRows; smallIdx++ {
			s := t.SmallBase + smallIdx
			if s < 0 || s < t.DenseLimit || s >= rowCount {
				if len(t.SmallTokenLookup[smallIdx]) > 0 {
					complete = false
				}
				continue
			}
			if row := t.SmallTokenLookup[smallIdx]; len(row) > 0 {
				if len(row) <= int(symErrorRepeat) {
					rows[s] = row
				} else {
					complete = false
				}
			}
		}
		t.rowTable = rows
	}
	t.rowTableComplete = complete

	if len(t.SmallLookup) > 0 {
		var base []SmallPair
		contiguous := true
		totalPairs := 0
		for _, pairs := range t.SmallLookup {
			if len(pairs) == 0 {
				continue
			}
			if base == nil {
				base = pairs
			} else if contiguous && (totalPairs+len(pairs) > cap(base) ||
				&pairs[0] != &base[:totalPairs+1][totalPairs]) {
				contiguous = false
			}
			totalPairs += len(pairs)
		}
		if totalPairs > 0 {
			var flat []SmallPair
			if contiguous && base != nil {
				flat = base[:totalPairs]
			} else {
				flat = make([]SmallPair, 0, totalPairs)
			}
			spans := make([][2]uint32, len(t.SmallLookup))
			var gotoSpans [][2]uint32
			wantGoto := t.TokenCount > 0 && t.TokenCount <= 0xffff && len(t.SmallMap) > 0
			gotoLen := len(t.SmallLookup)
			if len(t.SmallMap) < gotoLen {
				gotoLen = len(t.SmallMap)
			}
			if wantGoto {
				gotoSpans = make([][2]uint32, gotoLen)
			}
			tokLimit := uint16(t.TokenCount)
			off := uint32(0)
			for i, pairs := range t.SmallLookup {
				n := uint32(len(pairs))
				if n == 0 {
					continue
				}
				if !contiguous {
					flat = append(flat, pairs...)
				}
				spans[i] = [2]uint32{off, n}
				if wantGoto && i < gotoLen {
					// pairs is sorted by Sym (lookupSmallPairs requires it);
					// find the contiguous suffix with Sym >= TokenCount.
					first := len(pairs)
					for j, pr := range pairs {
						if pr.Sym >= tokLimit {
							first = j
							break
						}
					}
					if first < len(pairs) {
						gotoSpans[i] = [2]uint32{off + uint32(first), n - uint32(first)}
					}
				}
				off += n
			}
			t.smallPairFlat = flat
			t.smallPairSpan = spans
			t.smallGotoSpan = gotoSpans
		}
	}

	if t.StateCount > 0 {
		var cols uint32
		symCount := uint32(len(t.Meta))
		if symCount < t.TokenCount {
			symCount = t.TokenCount
		}
		if symCount > 0 && symCount <= uint32(symErrorRepeat) && uint64(t.StateCount)*uint64(symCount) <= flatTableMaxEntries {
			cols = symCount
		} else if t.TokenCount > 0 && t.TokenCount <= uint32(symErrorRepeat) && uint64(t.StateCount)*uint64(t.TokenCount) <= flatTableMaxEntries {
			cols = t.TokenCount
		}
		if cols > 0 {
			flat := t.makeFlatTable(cols)
			for s := uint32(0); s < t.StateCount; s++ {
				dst := flat[int(s)*int(cols) : int(s+1)*int(cols)]
				if int(s) < t.DenseLimit {
					if int(s) < len(t.Dense) {
						copy(dst, t.Dense[s])
					}
					continue
				}
				smallIdx := int(s) - t.SmallBase
				if uint(smallIdx) >= uint(len(t.SmallMap)) {
					continue
				}
				tokLen := 0
				if smallIdx < len(t.SmallTokenLookup) {
					row := t.SmallTokenLookup[smallIdx]
					tokLen = len(row)
					copy(dst, row)
				}
				if smallIdx < len(t.smallPairSpan) && t.smallPairSpan[smallIdx][1] > 0 {
					sp := t.smallPairSpan[smallIdx]
					for _, pr := range t.smallPairFlat[sp[0] : sp[0]+sp[1]] {
						if int(pr.Sym) >= tokLen && uint32(pr.Sym) < cols && dst[pr.Sym] == 0 {
							dst[pr.Sym] = pr.Val
						}
					}
					continue
				}
				offset := t.SmallMap[smallIdx]
				table := t.Small
				// Go-only guard: compare unsigned so a large offset cannot wrap negative on 32-bit builds.
				if uint64(offset) >= uint64(len(table)) {
					continue
				}
				groupCount := table[offset]
				pos := int(offset) + 1
				for g := uint16(0); g < groupCount; g++ {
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
						if int(sym) >= tokLen && uint32(sym) < cols && dst[sym] == 0 {
							dst[sym] = val
						}
						pos++
					}
				}
			}
			t.flatTable = flat
			t.flatStates = t.StateCount
			t.flatCols = cols
		}
	}
}

// BuildLexAscii16 derives the compact 16-bit ASCII fast-path table when every
// state index fits in 0..32766 (bit 15 holds SKIP; 0x7fff marks no match).
// Returns nil when states is empty or any transition target exceeds 32766.
func BuildLexAscii16(states []LexDFAState) [][128]int16 {
	if len(states) == 0 || len(states) > lexAscii16MaxStates {
		return nil
	}
	var empty [128]int16
	for c := range empty {
		empty[c] = lexAscii16NoMatch
	}
	tbl := make([][128]int16, len(states))
	for i := range states {
		ts := states[i].Trans
		for k := range ts {
			if next := ts[k].Next; (next < 0 || next >= lexAscii16MaxStates) && len(ts[k].asciiRanges()) != 0 {
				return nil
			}
		}
		tbl[i] = empty
		fillLexAscii(&tbl[i], ts, lexAscii16NoMatch, lexAscii16SkipBit)
	}
	return tbl
}

// flattenLexStates builds the compact states of a scan.
func flattenLexStates(states []LexDFAState) []lexState {
	if len(states) == 0 {
		return nil
	}
	out := make([]lexState, len(states))
	best := int16(32767)
	for i := range states {
		best = min(best, states[i].AcceptPriority)
	}
	for i := range states {
		st := &states[i]
		var fl uint8
		if st.Skip {
			fl |= lexFlagSkip
		}
		if st.AcceptEOF {
			fl |= lexFlagAcceptEOF
		}
		if st.AcceptEnd {
			fl |= lexFlagAcceptEnd
		}
		if st.AcceptToken != 0 && fl == 0 && st.Default < 0 && st.AcceptPriority == best {
			fl |= lexFlagLineAccept
		}
		end := ccNulNext(st)
		if end < 0 {
			end = st.Default
		}
		wf, ws0, ws1 := computeLexWideSelfLoop(int32(i), st, end)
		out[i] = lexState{
			def:            st.Default,
			eof:            st.EOF,
			end:            end,
			acceptToken:    st.AcceptToken,
			acceptPriority: st.AcceptPriority,
			flags:          fl,
			wideFlags:      wf,
			wideStop0:      ws0,
			wideStop1:      ws1,
		}
	}
	return out
}

func lookupSmallPairs(pairs []SmallPair, target uint16) uint16 {
	if len(pairs) <= 8 {
		for i := 0; i < len(pairs); i++ {
			if pairs[i].Sym == target {
				return pairs[i].Val
			}
			if pairs[i].Sym > target {
				return 0
			}
		}
		return 0
	}
	lo, hi := 0, len(pairs)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if pairs[mid].Sym < target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(pairs) && pairs[lo].Sym == target {
		return pairs[lo].Val
	}
	return 0
}

// ActionIndex returns the action index for (state, symbol), or 0.
func (t *Tables) ActionIndex(state uint32, sym Symbol) uint16 {
	if state < t.flatStates && uint32(sym) < t.flatCols {
		return t.flatTable[state*t.flatCols+uint32(sym)]
	}
	// Go-only guard: C's TSStateId is uint16 (C/parser.h:17), so C cannot receive such a state; on 32-bit targets int(state) would go negative.
	if uint(state) < uint(len(t.rowTable)) {
		if row := t.rowTable[state]; int(sym) < len(row) {
			return row[sym]
		}
	}
	return t.actionIndexSlow(state, sym)
}

func (t *Tables) actionIndexSlow(state uint32, sym Symbol) uint16 {
	// Go-only guard: C's TSStateId is uint16 (C/parser.h:17), so C cannot receive such a state; on 32-bit targets int(state) would go negative.
	if t.DenseLimit > 0 && uint(state) < uint(t.DenseLimit) {
		// Go-only guard: C's TSStateId is uint16 (C/parser.h:17), so C cannot receive such a state; on 32-bit targets int(state) would go negative.
		if uint(state) < uint(len(t.Dense)) {
			if row := t.Dense[state]; int(sym) < len(row) {
				return row[sym]
			}
		}
		return 0
	}
	// Go-only guard: C's TSStateId is uint16 (C/parser.h:17), so C cannot receive such a state; on 32-bit targets int(state) would go negative.
	if int(state) < 0 {
		return 0
	}
	smallIdx := int(state) - t.SmallBase
	if uint(smallIdx) >= uint(len(t.SmallMap)) {
		return 0
	}
	if smallIdx < len(t.SmallTokenLookup) {
		if row := t.SmallTokenLookup[smallIdx]; int(sym) < len(row) {
			return row[sym]
		}
	}
	if smallIdx < len(t.smallPairSpan) {
		if sp := t.smallPairSpan[smallIdx]; sp[1] > 0 {
			return lookupSmallPairs(t.smallPairFlat[sp[0]:sp[0]+sp[1]], uint16(sym))
		}
	} else if smallIdx < len(t.SmallLookup) {
		pairs := t.SmallLookup[smallIdx]
		if len(pairs) > 0 {
			return lookupSmallPairs(pairs, uint16(sym))
		}
	}
	offset := t.SmallMap[smallIdx]
	table := t.Small
	// Go-only guard: compare before narrowing; int(offset) wraps on 32-bit.
	if uint64(offset) >= uint64(len(table)) {
		return 0
	}
	groupCount := table[offset]
	pos := int(offset) + 1
	for i := uint16(0); i < groupCount; i++ {
		if pos+1 >= len(table) {
			break
		}
		sectionValue := table[pos]
		symbolCount := table[pos+1]
		pos += 2
		for j := uint16(0); j < symbolCount; j++ {
			if pos >= len(table) {
				break
			}
			if table[pos] == uint16(sym) {
				return sectionValue
			}
			pos++
		}
	}
	return 0
}

// Goto is the root's lookupGoto: the goto target of a nonterminal.
func (t *Tables) Goto(state uint32, sym Symbol) uint32 {
	if t.TokenCount > 0 && uint32(sym) >= t.TokenCount {
		if len(t.LargeStateGotos) != 0 {
			if target := t.LargeStateGotos[uint64(state)<<32|uint64(sym)]; target != 0 {
				return target
			}
		}
		if t.StateCount > 0 && t.InitialState > 0 {
			if state < t.flatStates && uint32(sym) < t.flatCols {
				return uint32(t.flatTable[state*t.flatCols+uint32(sym)])
			}
			// Go-only guard: C's TSStateId is uint16 (C/parser.h:17), so C cannot receive such a state; on 32-bit targets int(state) would go negative.
			if uint(state) < uint(len(t.rowTable)) {
				if row := t.rowTable[state]; int(sym) < len(row) {
					return uint32(row[sym])
				}
			}
			// Go-only guard: C's TSStateId is uint16 (C/parser.h:17), so C cannot receive such a state; on 32-bit targets int(state) would go negative.
			if t.rowTableComplete && int(state) >= 0 && int(state) >= t.DenseLimit {
				if smallIdx := int(state) - t.SmallBase; uint(smallIdx) < uint(len(t.smallGotoSpan)) {
					if sp := t.smallGotoSpan[smallIdx]; sp[1] > 0 {
						return uint32(lookupSmallPairs(t.smallPairFlat[sp[0]:sp[0]+sp[1]], uint16(sym)))
					}
					if t.smallPairSpan[smallIdx][1] > 0 {
						return 0
					}
				}
			}
		}
	}
	raw := t.ActionIndex(state, sym)
	if raw == 0 {
		return 0
	}
	if t.TokenCount > 0 && uint32(sym) >= t.TokenCount && t.StateCount > 0 && t.InitialState > 0 {
		return uint32(raw)
	}
	if int(raw) < len(t.Actions) {
		entry := &t.Actions[raw]
		if entry.OrigFirstIsShift {
			return entry.OrigFirstShiftState
		}
		if len(entry.Actions) > 0 && entry.Actions[0].Type == ActionShift {
			return entry.Actions[0].State
		}
	}
	return 0
}

var emptyActionEntry = ActionEntry{fastKind: actionKindEmpty}

func (p *Parser) tableEntry(state uint16, sym Symbol) *ActionEntry { // C/language.c ts_language_table_entry
	t := p.t
	if uint32(state) < t.flatStates && uint32(sym) < t.flatCols {
		if idx := t.flatTable[uint32(state)*t.flatCols+uint32(sym)]; int(idx) < len(t.Actions) {
			return &t.Actions[idx]
		}
		return &emptyActionEntry
	}
	if int(state) < len(t.rowTable) {
		if row := t.rowTable[state]; int(sym) < len(row) {
			if idx := row[sym]; int(idx) < len(t.Actions) {
				return &t.Actions[idx]
			}
			return &emptyActionEntry
		}
	}
	return p.tableEntrySlow(state, sym)
}

func (p *Parser) tableEntrySlow(state uint16, sym Symbol) *ActionEntry {
	if sym == symError || sym == symErrorRepeat {
		return &emptyActionEntry
	}
	t := p.t
	if t.rowTableComplete && int(state) >= t.DenseLimit {
		if smallIdx := int(state) - t.SmallBase; uint(smallIdx) < uint(len(t.smallPairSpan)) && smallIdx < len(t.SmallMap) {
			if sp := t.smallPairSpan[smallIdx]; sp[1] > 0 {
				idx := lookupSmallPairs(t.smallPairFlat[sp[0]:sp[0]+sp[1]], uint16(sym))
				if int(idx) < len(t.Actions) {
					return &t.Actions[idx]
				}
				return &emptyActionEntry
			}
		}
	}
	idx := t.actionIndexSlow(uint32(state), sym)
	if int(idx) >= len(t.Actions) {
		return &emptyActionEntry
	}
	return &t.Actions[idx]
}

func (p *Parser) nextState(state uint16, sym Symbol) uint16 { // C/language.h ts_language_next_state
	if sym == symError || sym == symErrorRepeat {
		return 0
	}
	if uint32(sym) < p.t.TokenCount {
		e := p.tableEntry(state, sym)
		if n := len(e.Actions); n > 0 {
			a := e.Actions[n-1]
			if a.Type == ActionShift {
				if a.Extra {
					return state
				}
				return uint16(a.State)
			}
		}
		return 0
	}
	g := uint16(p.t.Goto(uint32(state), sym))
	if g == 0 && int(sym) < len(p.t.extraNonterminals) && p.t.extraNonterminals[sym] {
		return state
	}
	return g
}

func (p *Parser) hasActions(state uint16, sym Symbol) bool { // C/language.h ts_language_has_actions
	return p.t.ActionIndex(uint32(state), sym) != 0
}

func (p *Parser) isReserved(state uint16, sym Symbol) bool { // C/language.h ts_language_is_reserved_word
	if int(state) >= len(p.t.LexModes) {
		return false
	}
	set := uint64(p.t.LexModes[state].ReservedWordSetID)
	if set == 0 {
		return false
	}
	// The product of two 16-bit values needs 32 bits; int is 32 bits on some
	// targets, so the index is computed in uint64 and bounded by the table.
	n := uint64(p.t.MaxReservedWordSetSize)
	start, words := set*n, uint64(len(p.t.ReservedWords))
	for i := start; i < start+n && i < words; i++ {
		if p.t.ReservedWords[i] == sym {
			return true
		}
		if p.t.ReservedWords[i] == 0 {
			break
		}
	}
	return false
}

func (p *Parser) meta(sym Symbol) (visible, named bool) { // C/language.c ts_language_symbol_metadata
	switch sym {
	case symError:
		return true, true
	case symErrorRepeat:
		return false, false
	}
	if int(sym) < len(p.t.Meta) {
		m := p.t.Meta[sym]
		return m.Visible, m.Named
	}
	return false, false
}

func (p *Parser) symName(sym Symbol) string { // C/language.c ts_language_symbol_name
	switch sym {
	case symError:
		return "ERROR"
	case symErrorRepeat:
		return "_ERROR"
	}
	if int(sym) < len(p.t.Names) {
		return p.t.Names[sym]
	}
	return ""
}

// C/language.h:224 ts_language_alias_sequence: production_id 0 has no alias sequence.
func (p *Parser) aliasSeq(productionID uint16) []Symbol {
	if productionID != 0 && int(productionID) < len(p.t.Alias) {
		return p.t.Alias[productionID]
	}
	return nil
}

// forEachLookahead is C/language.h ts_language_lookaheads with
// ts_lookahead_iterator__next: the symbols with an entry in a state, in
// table order, with their table value.
func (p *Parser) forEachLookahead(state uint16, visit func(sym Symbol, value uint16)) {
	t := p.t
	if int(state) < t.DenseLimit {
		if int(state) >= len(t.Dense) {
			return
		}
		row := t.Dense[state]
		for sym := range row {
			if row[sym] != 0 {
				visit(Symbol(sym), row[sym])
			}
		}
		return
	}
	idx := int(state) - t.SmallBase
	if idx < 0 || idx >= len(t.SmallMap) {
		return
	}
	table := t.Small
	// Go-only guard: compare before narrowing; int(offset) wraps on 32-bit.
	if uint64(t.SmallMap[idx]) >= uint64(len(table)) {
		return
	}
	pos := int(t.SmallMap[idx])
	groups := int(table[pos])
	pos++
	for g := 0; g < groups && pos+1 < len(table); g++ {
		value, count := table[pos], int(table[pos+1])
		pos += 2
		for k := 0; k < count && pos < len(table); k++ {
			visit(Symbol(table[pos]), value)
			pos++
		}
	}
}

// NextState is C ts_language_next_state: the next state for a state and a
// symbol (a goto for a non-terminal; for a token the shift target when the last
// action of the table entry is a shift, the same state for an extra, otherwise 0;
// 0 for the error symbols).
func (t *Tables) NextState(state uint16, sym Symbol) uint16 {
	return (&Parser{t: t}).nextState(state, sym)
}

// makeFlatTable packs the deterministic subset of C/language.h ts_language_next_state
// and C/parser.c:505 ts_parser__lex. Offsets are shared with lr_burst. The
// parse rows are the ordinary flat table, with no second retained copy.
func (t *Tables) makeFlatTable(cols uint32) []uint16 {
	n := int(t.StateCount) * int(cols)
	if t.StateCount == 0 || t.StateCount > 2046 || cols > 256 ||
		cols < t.TokenCount || t.TokenCount == 0 || t.InitialState == 0 ||
		len(t.LargeStateGotos) != 0 || len(t.ImmediateTokens) != 0 ||
		len(t.LexAscii16) == 0 || len(t.lexStates) != len(t.LexAscii16) ||
		(len(t.KeywordLexStates) != 0 && !t.kwAsciiStartSimple) {
		return make([]uint16, n)
	}
	// Keep lexer rows aligned for a shift by seven in lr_burst.
	// The high two bits of an encoded step are flags.
	const rows = 2048 + 8192
	first := (rows + n + 127) / 128
	kw := first + len(t.LexAscii16)
	end := kw + len(t.KeywordLexAscii16)
	// The shared backing array, including both DFA copies, must fit
	// the existing 768 KiB bound. That also keeps row IDs below 1<<14.
	if end*128 > flatTableMaxEntries || len(t.kwLexStates) != len(t.KeywordLexAscii16) {
		return make([]uint16, n)
	}
	a := make([]uint16, end*128)
	a[0], a[1], a[2048] = uint16(kw), uint16(cols), uint16(t.StateCount)
	// A zero row stops before nativeLex must call the external scanner,
	// even when the preceding token was a pure DFA shift.
	for s, m := range t.LexModes {
		if s != 0 && s < int(t.StateCount) && m.ExternalLexState == 0 && m.LexState != 0xffff && m.afterWhitespaceIndex() == 0 && m.Index < uint32(len(t.LexAscii16)) {
			a[2+s] = uint16(first) + uint16(m.Index)
		}
	}
	// Zero means return to Go. Keep the action index for replay so a
	// repeat reduction retains its fragility flags (C/parser.c:937).
	actLen := min(8192, len(t.Actions))
	actMeta := make([]uint64, actLen)
	for i := range t.Actions[:actLen] {
		e := &t.Actions[i]
		f := e.first
		if i == 0 || f.Extra {
			continue
		}
		switch e.fastKind {
		case actionKindSingleShift:
			if f.State < t.StateCount {
				a[2048+i] = uint16(f.State)
			}
		case actionKindSingleReduce, actionKindRepeatReduce:
			if uint32(f.Symbol) >= t.TokenCount && uint32(f.Symbol) < cols && f.ChildCount <= 8 {
				a[2048+i] = 0x8000 | uint16(f.ChildCount)<<8 | uint16(f.Symbol)
				if f.ChildCount >= 1 && f.Symbol != symError && f.Symbol != symErrorRepeat {
					var mf uint64
					if int(f.Symbol) < len(t.Meta) {
						m := t.Meta[f.Symbol]
						if m.Visible {
							mf |= 1
						}
						if m.Named {
							mf |= 2
						}
					}
					var aliasMask uint64
					aliasOK := true
					if f.ProductionID != 0 && int(f.ProductionID) < len(t.Alias) {
						al := t.Alias[f.ProductionID]
						for k := 0; k < int(f.ChildCount) && k < len(al); k++ {
							if sym := al[k]; sym != 0 {
								if int(sym) >= len(t.Meta) || !t.Meta[sym].Visible || !t.Meta[sym].Named {
									aliasOK = false
									break
								}
								aliasMask |= 1 << uint(k)
							}
						}
						// Keep aliased repeat spines (childCount>=2, hidden LHS) on Go
						// so heapRepeatSpineAlias is preserved without extra flags.
						if aliasMask != 0 && f.ChildCount >= 2 && mf == 0 {
							aliasOK = false
						}
					}
					if aliasOK {
						var frag uint64
						if e.fastKind == actionKindRepeatReduce {
							frag = 1
						}
						actMeta[i] = uint64(f.Symbol) |
							uint64(f.ChildCount)<<16 |
							mf<<20 |
							frag<<22 |
							1<<23 |
							aliasMask<<24 |
							uint64(f.ProductionID)<<32 |
							uint64(uint16(f.DynamicPrecedence))<<48
					}
				}
			}
		}
	}
	for s, row := range t.LexAscii16 {
		st := t.lexStates[s]
		accept := uint16(0x8000)
		if st.flags&lexFlagLineAccept != 0 && uint32(st.acceptToken) < t.TokenCount {
			accept |= uint16(st.acceptToken)
			if st.acceptToken == t.KeywordCapture && len(t.KeywordLexStates) != 0 {
				accept |= 0x4000
			}
		}
		for c, v := range row {
			step := uint16(0x8000)
			target := int(v & 0x7fff)
			if v == lexAscii16NoMatch {
				step = accept
			} else if target < len(t.LexAscii16) {
				step = uint16(first + target)
				if v < 0 {
					step |= 0x4000
				}
			}
			a[(first+s)*128+c] = step
		}
	}
	// An earlier keyword accept can set the keyword bit even on a prefix.
	// Leave such paths, skips, defaults and special accepts to nativeLex.
	for s, row := range t.KeywordLexAscii16 {
		st := t.kwLexStates[s]
		for c, v := range row {
			step := uint16(0xffff)
			if v == lexAscii16NoMatch && st.def < 0 {
				if st.acceptToken == 0 && st.flags == 0 {
					step = 0x8000
				} else if st.flags&lexFlagLineAccept != 0 && uint32(st.acceptToken) < t.TokenCount {
					step = 0x8000 | uint16(st.acceptToken)
				}
			} else if st.acceptToken == 0 && st.flags == 0 && v >= 0 && int(v) < len(t.KeywordLexAscii16) {
				step = uint16(kw + int(v))
			}
			a[(kw+s)*128+c] = step
		}
	}
	t.burstTable = a
	t.burstActMeta = actMeta
	return a[rows : rows+n : rows+n]
}
