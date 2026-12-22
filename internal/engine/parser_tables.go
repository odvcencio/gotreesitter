package engine

// readTableRow reads the parse-table row of a state from the language's own tables into
// row, which has a cell for each symbol. The core reads rows that buildCcoreTables
// derives from the same tables; ccoreBindCheckTables compares the two.
func (l *Language) readTableRow(state StateID, row []uint16) {
	clear(row)
	if int(state) < languageDenseLimit(l) {
		if int(state) < len(l.parseTable()) {
			copy(row, l.parseTable()[state])
		}
		return
	}
	smallIdx := int(state) - int(l.largeStateCount())
	if smallIdx < 0 || smallIdx >= len(l.smallParseTableMap()) {
		return
	}
	table := l.smallParseTable()
	pos := int(l.smallParseTableMap()[smallIdx])
	if pos < 0 || pos >= len(table) {
		return
	}
	groups := table[pos]
	for pos++; groups > 0 && pos+1 < len(table); groups-- {
		value, symbols := table[pos], table[pos+2:]
		symbols = symbols[:min(int(table[pos+1]), len(symbols))]
		for _, sym := range symbols {
			// As in C, the first group that lists a symbol decides.
			if int(sym) < len(row) && row[sym] == 0 {
				row[sym] = value
			}
		}
		pos += 2 + len(symbols)
	}
}

func largeStateGotoKey(state StateID, sym Symbol) uint64 {
	return uint64(state)<<32 | uint64(sym)
}

// gotoTarget returns the state that a symbol leads to, given its cell in the row of a
// state, or 0 if it leads to none.
func (l *Language) gotoTarget(state StateID, sym Symbol, cell uint16) StateID {
	nonterminal := l.tokenCount() > 0 && uint32(sym) >= l.tokenCount()
	if nonterminal && l.lenLargeStateGotos() > 0 {
		if target, _ := l.lookupLargeStateGotoKey(largeStateGotoKey(state, sym)); target != 0 {
			return target
		}
	}
	if cell == 0 {
		return 0
	}
	// The cell of a nonterminal is the state itself in tables that ts2go makes, which
	// always set InitialState to 1. In hand-built tables, where it defaults to 0, it is
	// an action index like that of a terminal.
	if nonterminal && l.stateCount() > 0 && l.initialState() > 0 {
		return StateID(cell)
	}
	if int(cell) < len(l.parseActions()) {
		if actions := l.parseActions()[cell].Actions; len(actions) > 0 && actions[0].Type == ParseActionShift {
			return actions[0].State
		}
	}
	return 0
}

// languageDenseLimit returns the number of states with a dense row in ParseTable. Do not
// derive it again anywhere else: two copies can drift.
func languageDenseLimit(l *Language) int {
	if l.largeStateCount() > 0 {
		return int(l.largeStateCount())
	}
	return len(l.parseTable())
}
