package engine

// Point is a position in the source text. Row and Column count from 0. Column counts bytes, or
// UTF-16 code units where the function or the type says so.
type Point struct {
	Row    uint32
	Column uint32
}

// Token is a token that a TokenSource gives to the parser.
type Token struct {
	// Text is for the TokenSource itself. The parser does not read it.
	Text      string
	StartByte uint32
	// EndByte is the byte after the token.
	EndByte    uint32
	StartPoint Point
	EndPoint   Point
	// Symbol is the token of the Language. 0 is the end of the text.
	Symbol Symbol
	// Missing marks a token that the text does not have and that the TokenSource adds. The tree gets a
	// MISSING node for it.
	Missing bool
	// NoLookahead marks a synthetic EOF used to force EOF-table reductions
	// without consuming input, matching tree-sitter's lex_state = -1.
	NoLookahead bool
	// ExternalScannerToken marks tokens produced by an external scanner.
	ExternalScannerToken bool
}
