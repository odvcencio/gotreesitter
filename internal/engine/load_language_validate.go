package engine

import "fmt"

// maxSaneLanguageTableCount bounds every count field on a decoded Language
// (SymbolCount, TokenCount, StateCount, and friends). It is set far above the
// largest shipped grammar (COBOL, ~67K states as of v0.43.1) so it only ever
// rejects a corrupted or adversarial count, never a legitimate large grammar.
const maxSaneLanguageTableCount = 4_000_000

// maxOrdinarySymbolCount is the largest number of ordinary (zero-based)
// grammar symbols representable in the Symbol domain. Symbol 65535 is the
// built-in error symbol and 65534 is reserved for error repetition
// (C/language.h:11), so an ordinary table has at most 65534 entries.
const maxOrdinarySymbolCount = 65534

// validateDecodedLanguage performs structural sanity checks on a Language
// freshly gob-decoded from an untrusted grammar blob. LoadLanguage calls it
// before returning, so a malformed or adversarial blob fails to load with a
// clear error instead of reaching the lexer or parser later with an index
// that runs past the end of the table it indexes into -- which panics,
// because the hot parse and lex loops trust a Language's internal table
// consistency and mostly do not re-check it themselves.
//
// The checks are deliberately conservative: every shipped grammar blob must
// pass them (see TestValidateDecodedLanguageAcceptsAllShippedBlobs), so they
// verify only the index bounds that later table lookups rely on, not
// grammar-specific semantics.
func validateDecodedLanguage(lang *Language) error {
	if lang == nil {
		return fmt.Errorf("validate language: nil language")
	}
	if err := validateLanguageCountFields(lang); err != nil {
		return err
	}
	if err := validateLanguageSymbolTables(lang); err != nil {
		return err
	}
	if err := validateLanguageLexTables(lang); err != nil {
		return err
	}
	if err := validateLanguageParseTables(lang); err != nil {
		return err
	}
	return nil
}

func validateLanguageCountFields(lang *Language) error {
	counts := []struct {
		name  string
		value uint32
	}{
		{"SymbolCount", lang.symbolCount()},
		{"TokenCount", lang.tokenCount()},
		{"ExternalTokenCount", lang.externalTokenCount()},
		{"StateCount", lang.stateCount()},
		{"LargeStateCount", lang.largeStateCount()},
		{"FieldCount", lang.fieldCount()},
		{"ProductionIDCount", lang.productionIDCount()},
	}
	if lang.symbolCount() > maxOrdinarySymbolCount {
		return fmt.Errorf("validate language: SymbolCount = %d exceeds the maximum ordinary symbol count of %d", lang.symbolCount(), maxOrdinarySymbolCount)
	}
	if lang.tokenCount() > maxOrdinarySymbolCount {
		return fmt.Errorf("validate language: TokenCount = %d exceeds the maximum ordinary symbol count of %d", lang.tokenCount(), maxOrdinarySymbolCount)
	}
	if len(lang.symbolNames()) > maxOrdinarySymbolCount {
		return fmt.Errorf("validate language: SymbolNames has %d entries, exceeding the maximum ordinary symbol count of %d", len(lang.symbolNames()), maxOrdinarySymbolCount)
	}
	if len(lang.symbolMetadata()) > maxOrdinarySymbolCount {
		return fmt.Errorf("validate language: SymbolMetadata has %d entries, exceeding the maximum ordinary symbol count of %d", len(lang.symbolMetadata()), maxOrdinarySymbolCount)
	}
	for _, c := range counts {
		if c.value > maxSaneLanguageTableCount {
			return fmt.Errorf("validate language: %s = %d exceeds the sane limit of %d", c.name, c.value, maxSaneLanguageTableCount)
		}
	}
	if lang.symbolCount() > 0 && lang.tokenCount() > lang.symbolCount() {
		return fmt.Errorf("validate language: TokenCount (%d) exceeds SymbolCount (%d)", lang.tokenCount(), lang.symbolCount())
	}
	if lang.stateCount() > 0 && lang.largeStateCount() > lang.stateCount() {
		return fmt.Errorf("validate language: LargeStateCount (%d) exceeds StateCount (%d)", lang.largeStateCount(), lang.stateCount())
	}
	return nil
}

func validateLanguageSymbolTables(lang *Language) error {
	symbolCount := int(lang.symbolCount())
	if len(lang.symbolNames()) > 0 && len(lang.symbolNames()) < symbolCount {
		return fmt.Errorf("validate language: SymbolNames has %d entries, shorter than SymbolCount %d", len(lang.symbolNames()), symbolCount)
	}
	if len(lang.symbolMetadata()) > 0 && len(lang.symbolMetadata()) < symbolCount {
		return fmt.Errorf("validate language: SymbolMetadata has %d entries, shorter than SymbolCount %d", len(lang.symbolMetadata()), symbolCount)
	}
	for i, sym := range lang.externalSymbols() {
		if symbolCount > 0 && int(sym) >= symbolCount {
			return fmt.Errorf("validate language: ExternalSymbols[%d] = %d is outside SymbolCount %d", i, sym, symbolCount)
		}
	}
	for i, sym := range lang.supertypeSymbols() {
		if symbolCount > 0 && int(sym) >= symbolCount {
			return fmt.Errorf("validate language: SupertypeSymbols[%d] = %d is outside SymbolCount %d", i, sym, symbolCount)
		}
	}
	for i, sym := range lang.reservedWords() {
		if symbolCount > 0 && sym != 0 && int(sym) >= symbolCount {
			return fmt.Errorf("validate language: ReservedWords[%d] = %d is outside SymbolCount %d", i, sym, symbolCount)
		}
	}
	// Alias sequences can legitimately name "virtual" alias symbols beyond
	// SymbolCount: ts2go's extractor (cmd/ts2go/extract.go) appends AliasCount
	// extra entries to SymbolNames/SymbolMetadata past the real symbol range
	// and lets AliasSequences reference that extended range. The runtime does
	// not carry AliasCount separately, so the widest available name/metadata
	// table is the real bound here, not SymbolCount.
	aliasCeiling := symbolCount
	if n := len(lang.symbolNames()); n > aliasCeiling {
		aliasCeiling = n
	}
	if n := len(lang.symbolMetadata()); n > aliasCeiling {
		aliasCeiling = n
	}
	if aliasCeiling > maxOrdinarySymbolCount {
		return fmt.Errorf("validate language: symbol+alias range %d exceeds the maximum ordinary symbol count of %d", aliasCeiling, maxOrdinarySymbolCount)
	}
	for i, row := range lang.aliasSequences() {
		for j, sym := range row {
			if sym != 0 && int(sym) >= aliasCeiling {
				return fmt.Errorf("validate language: AliasSequences[%d][%d] = %d is outside the symbol+alias range %d", i, j, sym, aliasCeiling)
			}
		}
	}
	return nil
}

func validateLanguageLexTables(lang *Language) error {
	stateCount := int(lang.stateCount())
	if stateCount > 0 && len(lang.lexModes()) > 0 && stateCount > len(lang.lexModes()) {
		return fmt.Errorf("validate language: StateCount (%d) exceeds LexModes length (%d)", stateCount, len(lang.lexModes()))
	}

	numLexStates := len(lang.lexStates())
	for i, mode := range lang.lexModes() {
		if numLexStates > 0 {
			if idx := mode.LexStateIndex(); idx != ^uint32(0) && int(idx) >= numLexStates {
				return fmt.Errorf("validate language: LexModes[%d] references lex state %d, outside LexStates (len %d)", i, idx, numLexStates)
			}
			// AfterWhitespaceLexState==0 means "same as LexState", not a
			// literal index into LexStates -- see LexMode's doc comment.
			if idx := mode.AfterWhitespaceLexStateIndex(); idx != ^uint32(0) && idx != 0 && int(idx) >= numLexStates {
				return fmt.Errorf("validate language: LexModes[%d] references after-whitespace lex state %d, outside LexStates (len %d)", i, idx, numLexStates)
			}
		}
		if len(lang.externalLexStates()) > 0 && int(mode.ExternalLexState) >= len(lang.externalLexStates()) {
			return fmt.Errorf("validate language: LexModes[%d] references ExternalLexStates row %d, outside table (len %d)", i, mode.ExternalLexState, len(lang.externalLexStates()))
		}
	}

	symbolCount := uint64(lang.symbolCount())
	validateLexStateSlice := func(label string, states []LexState) error {
		n := len(states)
		var validated map[lexListKey]struct{}
		for i, ls := range states {
			if symbolCount > 0 && ls.AcceptToken != 0 && uint64(ls.AcceptToken) >= symbolCount {
				return fmt.Errorf("validate language: %s[%d].AcceptToken %d is outside SymbolCount %d", label, i, ls.AcceptToken, symbolCount)
			}
			if ls.Default >= 0 && ls.Default >= n {
				return fmt.Errorf("validate language: %s[%d].Default %d is outside %s (len %d)", label, i, ls.Default, label, n)
			}
			if ls.EOF >= 0 && ls.EOF >= n {
				return fmt.Errorf("validate language: %s[%d].EOF %d is outside %s (len %d)", label, i, ls.EOF, label, n)
			}
			if len(ls.Transitions) > 2 {
				if validated == nil {
					validated = make(map[lexListKey]struct{}, min(n, 64))
				}
				key := lexListKey{&ls.Transitions[0], len(ls.Transitions)}
				if _, ok := validated[key]; ok {
					continue
				}
				for j := range ls.Transitions {
					if ls.Transitions[j].NextState >= n {
						return fmt.Errorf("validate language: %s[%d].Transitions[%d].NextState %d is outside %s (len %d)", label, i, j, ls.Transitions[j].NextState, label, n)
					}
				}
				validated[key] = struct{}{}
				continue
			}
			for j := range ls.Transitions {
				if ls.Transitions[j].NextState >= n {
					return fmt.Errorf("validate language: %s[%d].Transitions[%d].NextState %d is outside %s (len %d)", label, i, j, ls.Transitions[j].NextState, label, n)
				}
			}
		}
		return nil
	}
	if err := validateLexStateSlice("LexStates", lang.lexStates()); err != nil {
		return err
	}
	if err := validateLexStateSlice("KeywordLexStates", lang.keywordLexStates()); err != nil {
		return err
	}
	if kwTok := lang.keywordCaptureToken(); symbolCount > 0 && kwTok != 0 && uint64(kwTok) >= symbolCount {
		return fmt.Errorf("validate language: KeywordCaptureToken %d is outside SymbolCount %d", kwTok, symbolCount)
	}
	return nil
}

func validateLanguageParseTables(lang *Language) error {
	symbolCount := int(lang.symbolCount())
	tokenCount := int(lang.tokenCount())
	stateCount := int(lang.stateCount())
	numActions := len(lang.parseActions())

	// encoding/gob and encoding/json write a Language without its tables.
	if rows := len(lang.parseTable()) + len(lang.smallParseTableMap()); rows != stateCount {
		return fmt.Errorf("validate language: %d rows of parse tables for %d states; write the file with EncodeLanguageBlob", rows, stateCount)
	}

	validateCell := func(sym int, val uint16) error {
		if val == 0 || symbolCount == 0 {
			return nil
		}
		if sym < 0 || sym >= symbolCount {
			return fmt.Errorf("parse table symbol %d is outside SymbolCount %d", sym, symbolCount)
		}
		if sym < tokenCount {
			if int(val) >= numActions {
				return fmt.Errorf("parse table terminal action index %d is outside ParseActions (len %d)", val, numActions)
			}
			return nil
		}
		if stateCount > 0 && int(val) >= stateCount {
			return fmt.Errorf("parse table goto state %d is outside StateCount %d", val, stateCount)
		}
		return nil
	}

	// symbolsFor returns the range of symbols whose cells can hold val, so that a loop
	// calls validateCell for the others only.
	symbolsFor := func(val uint16) (lo, hi int) {
		hi = symbolCount
		if int(val) >= numActions {
			lo = tokenCount
		}
		if stateCount > 0 && int(val) >= stateCount {
			hi = min(hi, tokenCount)
		}
		return lo, hi
	}

	if symbolCount > 0 {
		termLimit := max(0, min(tokenCount, symbolCount))
		for si, row := range lang.parseTable() {
			tEnd := min(len(row), termLimit)
			for sym, val := range row[:tEnd] {
				if val != 0 && int(val) >= numActions {
					return fmt.Errorf("validate language: %w (ParseTable state %d)", validateCell(sym, val), si)
				}
			}
			if stateCount > 0 && len(row) > tEnd {
				gEnd := min(len(row), symbolCount)
				for off, val := range row[tEnd:gEnd] {
					if val != 0 && int(val) >= stateCount {
						return fmt.Errorf("validate language: %w (ParseTable state %d)", validateCell(tEnd+off, val), si)
					}
				}
			}
			if len(row) > symbolCount {
				for off, val := range row[symbolCount:] {
					if val != 0 {
						return fmt.Errorf("validate language: %w (ParseTable state %d)", validateCell(symbolCount+off, val), si)
					}
				}
			}
		}
	}

	if len(lang.smallParseTableMap()) > 0 {
		table := lang.smallParseTable()
		if len(table) == 0 {
			return fmt.Errorf("validate language: SmallParseTableMap has %d entries but SmallParseTable is empty", len(lang.smallParseTableMap()))
		}
		// States can share a row. Then all rows together may hold no more than a table can, or a
		// file of some hundred bytes would take gigabytes when the parser expands the rows.
		entries, limit := 0, max(len(table), maxSaneLanguageTableCount)
		for si, offset := range lang.smallParseTableMap() {
			pos := int(offset)
			if pos < 0 || pos >= len(table) {
				return fmt.Errorf("validate language: SmallParseTableMap[%d] offset %d is outside SmallParseTable (len %d)", si, pos, len(table))
			}
			groupCount := int(table[pos])
			pos++
			for i := 0; i < groupCount; i++ {
				if pos+1 >= len(table) {
					return fmt.Errorf("validate language: SmallParseTable group header at offset %d is truncated", pos)
				}
				val := table[pos]
				n := int(table[pos+1])
				pos += 2
				if entries += 2 + n; entries > limit {
					return fmt.Errorf("validate language: the rows of the states hold more than %d entries", limit)
				}
				if n < 0 || pos+n > len(table) {
					return fmt.Errorf("validate language: SmallParseTable group symbols at offset %d are truncated", pos)
				}
				if val == 0 || n == 0 || symbolCount == 0 {
					pos += n
					continue
				}
				lo, hi := symbolsFor(val)
				if lo == 0 && hi <= 0xFFFF {
					hi16 := uint16(hi)
					for _, sym := range table[pos : pos+n] {
						if sym >= hi16 {
							if err := validateCell(int(sym), val); err != nil {
								return fmt.Errorf("validate language: %w (SmallParseTableMap[%d])", err, si)
							}
						}
					}
				} else {
					for _, sym := range table[pos : pos+n] {
						if int(sym) >= lo && int(sym) < hi {
							continue
						}
						if err := validateCell(int(sym), val); err != nil {
							return fmt.Errorf("validate language: %w (SmallParseTableMap[%d])", err, si)
						}
					}
				}
				pos += n
			}
		}
	}

	if stateCount > 0 {
		for key, target := range lang.largeStateGotos() {
			state := int(key >> 32)
			sym := int(uint32(key))
			if state < 0 || state >= stateCount {
				return fmt.Errorf("validate language: LargeStateGotos source state %d is outside StateCount %d", state, stateCount)
			}
			if symbolCount > 0 && (sym < 0 || sym >= symbolCount) {
				return fmt.Errorf("validate language: LargeStateGotos symbol %d is outside SymbolCount %d", sym, symbolCount)
			}
			if target != 0 && uint64(target) >= uint64(stateCount) {
				return fmt.Errorf("validate language: LargeStateGotos target state %d is outside StateCount %d", target, stateCount)
			}
		}
	}

	symMetaLen := len(lang.symbolMetadata())
	symNamesLen := len(lang.symbolNames())
	for ai, entry := range lang.parseActions() {
		for _, action := range entry.Actions {
			switch action.Type {
			case ParseActionShift, ParseActionRecover:
				if stateCount > 0 && uint64(action.State) >= uint64(stateCount) {
					return fmt.Errorf("validate language: ParseActions[%d] shift/recover target state %d is outside StateCount %d", ai, action.State, stateCount)
				}
			case ParseActionReduce:
				if symbolCount > 0 && int(action.Symbol) >= symbolCount {
					return fmt.Errorf("validate language: ParseActions[%d] reduce symbol %d is outside SymbolCount %d", ai, action.Symbol, symbolCount)
				}
				if symMetaLen > 0 && int(action.Symbol) >= symMetaLen {
					return fmt.Errorf("validate language: ParseActions[%d] reduce symbol %d is outside SymbolMetadata (len %d)", ai, action.Symbol, symMetaLen)
				}
				if symNamesLen > 0 && int(action.Symbol) >= symNamesLen {
					return fmt.Errorf("validate language: ParseActions[%d] reduce symbol %d is outside SymbolNames (len %d)", ai, action.Symbol, symNamesLen)
				}
			case ParseActionAccept:
			default:
				return fmt.Errorf("validate language: ParseActions[%d] has an unsupported action type %d", ai, action.Type)
			}
		}
	}

	return nil
}
