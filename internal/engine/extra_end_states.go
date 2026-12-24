package engine

import "slices"

const noLookaheadLexState = ^uint32(0)

// markExtraEndStates gives the states at the end of a non-terminal extra, such as a
// comment with a rule of its own, the lexer state that C gives them: none,
// (TSStateId)(-1). There the parser reduces without reading a token. Files that ts2go
// wrote say lexer state 0 instead; a file with one mark has them all.
//
// HEURISTIC: such a file does not name these states, but tree-sitter's generator
// leaves a trace (build_parse_table.rs, add_actions). If the grammar has a non-terminal
// extra, every other state has the extra's first token as an action and the extra as
// a goto to itself. So the start state shows whether there is such an extra, and then a
// state that has an entry for "end" and for nothing else is at the end of one.
func markExtraEndStates(f *LanguageFields) {
	const start = 1
	modes, rows, tokens := f.LexModes, f.ParseTable, int(f.TokenCount)
	if len(rows) <= start || len(rows[start]) < tokens || !slices.Contains(rows[start][tokens:], start) {
		return
	}
	if slices.ContainsFunc(modes, func(m LexMode) bool { return m.LexStateIndex() == noLookaheadLexState }) {
		return
	}
	table, state := f.SmallParseTable, int(f.LargeStateCount)
	for _, pos := range f.SmallParseTableMap {
		// A row has the number of its groups, then the value, size and symbols of each.
		row := table[pos:]
		if len(row) > 3 && state < len(modes) && [3]uint16{row[0], row[2], row[3]} == [3]uint16{1, 1, 0} {
			modes[state].SetLexStateIndex(noLookaheadLexState)
		}
		state++
	}
}
