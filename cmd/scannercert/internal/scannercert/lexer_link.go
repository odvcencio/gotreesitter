package scannercert

import (
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// newLexer builds the lexer the parser builds before a scan.
func newLexer(source []byte, pos int, row, column uint32) *gts.ExternalLexer {
	return scanner.NewHostLexer[*gts.ExternalLexer](source, pos, row, column)
}

// lexerToken returns the token a scan left in the lexer and whether the
// scanner set a result symbol. It has no side effects.
func lexerToken(l *gts.ExternalLexer) (scanner.ScanResult, bool) {
	return scanner.ResultOf(l)
}

// lexerOrigin returns the source and the cursor of a lexer without side
// effects (no Lookahead or Column calls).
func lexerOrigin(l *gts.ExternalLexer) (source []byte, pos int, row, column uint32) {
	s := scanner.SnapshotOf(l)
	return s.Source, s.Pos, s.Point.Row, s.Point.Column
}
