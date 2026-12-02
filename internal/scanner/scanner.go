// Package scanner provides the pure-stdlib external-scanner lexer engine,
// included-range cursor interface, and host bridge helpers.
//
// This package is a leaf dependency that imports only the Go standard library.
// The root gotreesitter package defines public Symbol, Point, ExternalLexer,
// and ExternalScanner types (preserving exact public API and reflect/gob type
// identity) and delegates ExternalLexer's implementation to scanner.Lexer.
package scanner

// Symbol is a grammar symbol ID (terminal or nonterminal).
type Symbol uint16

// Point is a row/column position in source text.
type Point struct {
	Row    uint32
	Column uint32
}

// RangeCursor navigates non-contiguous included ranges for a Lexer without
// exposing parser-internal cursor storage to the scanner leaf.
//
// Implementations may cache the last cursor position, but every method taking
// (pos, pt) must locate that position independently so value copies of
// ExternalLexer restored by scanners remain valid.
type RangeCursor interface {
	// AtSelectedEnd reports whether bytePos has reached the end of the last
	// included range.
	AtSelectedEnd(bytePos uint32) bool
	// AtRangeStart reports whether (pos, pt) sits at the start of an included
	// range (C's lexer->is_at_included_range_start).
	AtRangeStart(pos uint32, pt Point) bool
	// MarkEndFrom returns the token end position corresponding to marking at
	// (pos, pt) — when sitting at the start of a subsequent range, C records
	// the preceding range's end.
	MarkEndFrom(pos uint32, pt Point) (endPos uint32, endPt Point)
	// AdvanceFrom locates (pos, pt), consumes one code point, skips across any
	// gap to the next included range, and returns the decoded rune, its width
	// in bytes (excluding any skipped gap), and the updated cursor position.
	AdvanceFrom(pos uint32, pt Point) (r rune, width uint32, nextPos uint32, nextPt Point)
	// Seek positions the cursor at (pos, pt) (moving into the next range when
	// needed) and returns the resolved position and whether the cursor is at EOF.
	Seek(pos uint32, pt Point) (atPos uint32, atPt Point, eof bool)
	// Advance consumes one code point from the cursor's current position,
	// returning the decoded rune, its width in bytes, the updated position, and
	// whether the updated cursor is at EOF.
	Advance() (r rune, width uint32, nextPos uint32, nextPt Point, eof bool)
}

// ScanResult holds the token produced by a Lexer scan attempt.
type ScanResult struct {
	Symbol           Symbol
	Text             []byte
	StartByte        uint32
	EndByte          uint32
	StartPoint       Point
	EndPoint         Point
	LookaheadEndByte uint32
	DependsOnColumn  bool
}

// LexerState is a side-effect-free snapshot of a Lexer's cursor and result
// bookkeeping, used by engine hooks, scanner certification, and tests.
type LexerState struct {
	Source           []byte
	StartPos         int
	Pos              int
	EndPos           int
	StartPoint       Point
	Point            Point
	EndPoint         Point
	ResultSymbol     Symbol
	HasResult        bool
	EndMarked        bool
	DidGetColumn     bool
	LookaheadEndByte uint32
	HasRangeCursor   bool
}

var (
	hostNewLexer func(source []byte, pos int, row, col uint32) any
	hostRawLexer func(lexer any) *Lexer
)

// RegisterHost installs the root package's host-lexer constructor and
// unwrapper once during init. Internal scanner tests, scanner certification,
// and scanmode probes use this bridge instead of go:linkname or reflection.
func RegisterHost(
	newLexer func(source []byte, pos int, row, col uint32) any,
	unwrap func(lexer any) *Lexer,
) {
	if newLexer == nil || unwrap == nil {
		panic("scanner: RegisterHost requires non-nil callbacks")
	}
	if hostNewLexer != nil || hostRawLexer != nil {
		panic("scanner: RegisterHost called twice")
	}
	hostNewLexer = newLexer
	hostRawLexer = unwrap
}

// NewHostLexer constructs a root host lexer (for example *gotreesitter.ExternalLexer)
// initialized at (pos, row, col). The root package registers the constructor in init.
func NewHostLexer[T any](source []byte, pos int, row, col uint32) T {
	if hostNewLexer == nil {
		panic("scanner: host lexer constructor not registered (root package not linked)")
	}
	return hostNewLexer(source, pos, row, col).(T)
}

// UnwrapHostLexer returns the underlying *Lexer of a *Lexer or registered host
// lexer value, or nil if v is neither or is a typed nil.
func UnwrapHostLexer(v any) *Lexer {
	if l, ok := v.(*Lexer); ok {
		return l
	}
	if hostRawLexer != nil {
		return hostRawLexer(v)
	}
	return nil
}

// ResultOf extracts the token recorded in a *Lexer or registered host lexer.
// Calling ResultOf has no side effects.
func ResultOf(lexer any) (ScanResult, bool) {
	return UnwrapHostLexer(lexer).Result()
}

// SnapshotOf returns a side-effect-free snapshot of a *Lexer or registered host
// lexer without triggering lazy Column computation or altering bookkeeping.
func SnapshotOf(lexer any) LexerState {
	return UnwrapHostLexer(lexer).Snapshot()
}

// LookaheadEndByteOf returns the lookahead frontier byte at the cursor of a
// *Lexer or registered host lexer.
func LookaheadEndByteOf(lexer any) uint32 {
	return UnwrapHostLexer(lexer).LookaheadEndByte()
}
