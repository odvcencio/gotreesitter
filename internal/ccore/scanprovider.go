package ccore

// A scan provider answers the main lex scan of Parser.scan (the generated
// ts_lex of the grammar) in place of the automaton walk. Everything else in
// C/parser.c ts_parser__lex stays in the core: the lex mode of the parse state,
// the external scanner, the error-mode retry, the error skip, the keyword
// automaton, the token cache and the leaf construction. A parse with no
// provider bound walks the automaton as before and allocates nothing for it.

// ScanProvider answers one scan request. Scan takes what scanDFA takes (the
// lex state, the byte position, and the row and column of that position) and
// returns what it returns: whether a token was accepted, the token with its raw
// symbol (keyword promotion is the core's), its spans and LookaheadEnd, and in
// fail the position where a failed attempt began and where it ended. A
// successful early builtin end sets Token.BuiltinEnd so symbol 0 is
// distinguishable from skipped whitespace. A
// provider reads the bytes of the source the parse was given. It must give the
// same answer for the same request, whatever it was asked before.
type ScanProvider interface {
	Scan(lexState uint32, pos int, row, col uint32, out *Token, fail *[2]Length) bool
}

// RangedScanProvider is a scan provider that can read selected input ranges.
// The cursor is already positioned in a range. AtEnd distinguishes a physical
// end token from a skipped run, both of which can use symbol zero.
type RangedScanProvider interface {
	ScanProvider
	ScanIncluded(lexState uint32, cursor ScannerCursor, out *Token, fail *[2]Length) (accepted, atEnd bool)
}

// TableScanID names the table-backed provider.
const TableScanID = "table-v1"

// TableScan is the table-backed scan provider: it runs the automaton walk on
// the lex tables, so its answers equal the walk's by construction. It counts
// its calls, so a test can show that the core asked it.
type TableScan struct {
	states    []LexDFAState
	ascii     [][128]int32
	flat      []lexState
	trans     []LexTrans
	ascii16   [][128]int16
	immediate []bool
	src       []byte
	calls     int
}

// NewTableScan returns a table-backed provider over the main lex tables of t
// and the bytes src.
func NewTableScan(t *Tables, src []byte) *TableScan {
	return &TableScan{
		states:    t.LexStates,
		ascii:     t.LexAscii,
		flat:      t.lexStates,
		trans:     t.lexTrans,
		ascii16:   t.LexAscii16,
		immediate: t.ImmediateTokens,
		src:       src,
	}
}

// Identity is the name a certificate lists for this provider.
func (s *TableScan) Identity() string { return TableScanID }

// Calls is the number of scans the provider answered.
func (s *TableScan) Calls() int { return s.calls }

// Scan implements ScanProvider.
func (s *TableScan) Scan(lexState uint32, pos int, row, col uint32, out *Token, fail *[2]Length) bool {
	return s.scanWithImmediate(lexState, pos, row, col, false, out, fail)
}

func (s *TableScan) scanWithImmediate(lexState uint32, pos int, row, col uint32, disallowImmediate bool, out *Token, fail *[2]Length) bool {
	s.calls++
	if len(s.flat) != 0 && len(s.ascii16) == len(s.flat) {
		return scanDFA16WithImmediate(s.flat, s.trans, s.ascii16, s.src, lexState, pos, row, col, s.immediate, disallowImmediate, out, fail)
	}
	return scanDFAWithImmediate(s.states, s.ascii, s.src, lexState, pos, row, col, s.immediate, disallowImmediate, out, fail)
}

// ScanIncluded implements RangedScanProvider.
func (s *TableScan) ScanIncluded(lexState uint32, cursor ScannerCursor, out *Token, fail *[2]Length) (bool, bool) {
	return s.scanIncludedWithImmediate(lexState, cursor, cursor.pos.bytes, false, out, fail)
}

func (s *TableScan) scanIncludedWithImmediate(lexState uint32, cursor ScannerCursor, origStartBytes uint32, disallowImmediate bool, out *Token, fail *[2]Length) (bool, bool) {
	s.calls++
	return scanIncludedDFAWithImmediate(s.states, s.ascii, s.ascii16, &cursor.includedCursor, lexState, origStartBytes, s.immediate, disallowImmediate, out, fail)
}

// StreamToken is one pre-tokenized token supplied by a caller TokenStream.
// Padding is computed by the core as lenSub(start, headPos) and size as
// lenSub(end, start), matching C/parser.c:648-655.
type StreamToken struct {
	Token
	Missing         bool // synthetic missing leaf (C/subtree.c ts_subtree_new_missing_leaf)
	NoLookahead     bool // synthetic no-lookahead marker (C lex_state == 0xFFFF)
	External        bool // token produced by an external scanner
	Keyword         bool // token produced by keyword promotion (C/parser.c:1764)
	DependsOnColumn bool // token depended on column (C Lexer.did_get_column)
	Error           bool // explicit error leaf (symError)
}

// TokenStream supplies pre-tokenized tokens to Parser in place of the
// grammar's internal DFA, external scanner, keyword promotion, and error-skip
// lexing (C/parser.c:505 ts_parser__lex).
//
// NextToken is called at the current stack version's parseState (0 in error
// recovery), active GLR head states (non-empty when multiple versions are
// live), byte/point start position, and per-version monotonic token index
// cursor. Implementations wrapping a forward-only stream buffer emitted
// non-EOF tokens by cursor so GLR splits, backtracking, and error recovery
// observe consistent tokens at the same cursor without losing tokens or
// looping. Returning false stops the parse (for example on timeout,
// cancellation, or budget refusal).
type TokenStream interface {
	NextToken(parseState uint16, glrStates []uint16, start Length, cursor uint32, out *StreamToken) bool
}

// TokenStreamFunc adapts a function to TokenStream so adapters in the root
// package do not need to export a method on an unexported struct type.
type TokenStreamFunc func(parseState uint16, glrStates []uint16, start Length, cursor uint32, out *StreamToken) bool

// NextToken implements TokenStream.
func (f TokenStreamFunc) NextToken(parseState uint16, glrStates []uint16, start Length, cursor uint32, out *StreamToken) bool {
	return f(parseState, glrStates, start, cursor, out)
}
