package engine

const noLookaheadLexState = ^uint32(0)

// RepairNoLookaheadLexModes marks parser states as no-lookahead when they only
// need EOF-triggered reductions plus external/trivia handling. Tree-sitter's C
// runtime uses these states to reduce before lexing the next real token.
func RepairNoLookaheadLexModes(lang *Language) {
	if lang == nil || len(lang.lexModes()) == 0 || len(lang.parseActions()) == 0 {
		return
	}
	if lang.tokenCount() > maxOrdinarySymbolCount || lang.symbolCount() > maxOrdinarySymbolCount {
		return
	}

	externalSet := make(map[Symbol]struct{}, len(lang.externalSymbols()))
	for _, sym := range lang.externalSymbols() {
		externalSet[sym] = struct{}{}
	}

	for state := 0; state < len(lang.lexModes()) && state < int(lang.stateCount()); state++ {
		if lang.lexModes()[state].LexStateIndex() == noLookaheadLexState {
			continue
		}

		eofIdx := lookupRepairActionIndex(lang, StateID(state), 0)
		if eofIdx == 0 || int(eofIdx) >= len(lang.parseActions()) {
			continue
		}
		eofEntry := lang.parseActions()[eofIdx]
		if len(eofEntry.Actions) == 0 {
			continue
		}

		allReduce := true
		for _, act := range eofEntry.Actions {
			if act.Type != ParseActionReduce {
				allReduce = false
				break
			}
		}
		if !allReduce {
			continue
		}

		needsRealLookahead := false
		for sym32 := uint32(1); sym32 < lang.tokenCount(); sym32++ {
			sym := Symbol(sym32)
			if _, ok := externalSet[sym]; ok {
				continue
			}
			idx := lookupRepairActionIndex(lang, StateID(state), sym)
			if idx == 0 || int(idx) >= len(lang.parseActions()) {
				continue
			}
			if repairEntryIsTriviaOnly(lang.parseActions()[idx]) {
				continue
			}
			needsRealLookahead = true
			break
		}

		if !needsRealLookahead {
			lang.lexModes()[state].SetLexStateIndex(noLookaheadLexState)
		}
	}
}

func repairEntryIsTriviaOnly(entry ParseActionEntry) bool {
	if len(entry.Actions) == 0 {
		return false
	}
	for _, act := range entry.Actions {
		if !act.Extra && !act.ExtraChain {
			return false
		}
	}
	return true
}

func lookupRepairActionIndex(lang *Language, state StateID, sym Symbol) uint16 {
	if lang == nil {
		return 0
	}

	denseLimit := languageDenseLimit(lang)
	if int(state) < denseLimit {
		if int(state) >= len(lang.parseTable()) {
			return 0
		}
		row := lang.parseTable()[state]
		if int(sym) >= len(row) {
			return 0
		}
		return row[sym]
	}

	smallIdx := int(state) - int(lang.largeStateCount())
	if smallIdx < 0 || smallIdx >= len(lang.smallParseTableMap()) {
		return 0
	}
	table := lang.smallParseTable()
	offset := lang.smallParseTableMap()[smallIdx]
	if int(offset) >= len(table) {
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
			if Symbol(table[pos]) == sym {
				return sectionValue
			}
			pos++
		}
	}
	return 0
}
