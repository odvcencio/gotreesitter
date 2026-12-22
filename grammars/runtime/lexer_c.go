package grammarruntime

import (
	"unsafe"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// The ports read two things from the lexer that gotreesitter.ExternalLexer does not show. They take
// them through the lexer's own type, because a call through an interface moves everything that the
// caller's scan state points to onto the heap, once per scan.

// cLookahead is C's lexer->lookahead: the code point, 0 at the end or for a NUL byte, and -1
// (TS_DECODE_ERROR) for a byte that is not valid UTF-8, where ExternalLexer.Lookahead returns U+FFFD.
func cLookahead(lexer *gotreesitter.ExternalLexer) int32 {
	return coreLexer(lexer).CLookahead()
}

// cAtRangeStart is C's lexer->is_at_included_range_start: whether the cursor is at the first byte of
// an included range. Without included ranges that is byte 0 of an input that is not empty.
func cAtRangeStart(lexer *gotreesitter.ExternalLexer) bool {
	return coreLexer(lexer).AtRangeStart()
}

// coreLexer returns the lexer inside lexer. An ExternalLexer is a struct with one field, a
// scanner.Lexer; external.go fails to compile when that changes.
func coreLexer(lexer *gotreesitter.ExternalLexer) *scanner.Lexer {
	return (*scanner.Lexer)(unsafe.Pointer(lexer))
}

// validByToken returns the row of valid externals in the order of the port's count tokens.
// externalToToken is the port's binding: nil when the grammar has the port's externals in the port's
// order, as every shipped grammar has. The row belongs to the grammar and must not be changed.
func validByToken(valid []bool, externalToToken []int, count int) []bool {
	if externalToToken == nil && len(valid) >= count {
		return valid[:count:count]
	}
	byToken := make([]bool, count)
	if externalToToken == nil {
		copy(byToken, valid)
		return byToken
	}
	for external, ok := range valid {
		if !ok || external >= len(externalToToken) {
			continue
		}
		if token := externalToToken[external]; token >= 0 && token < count {
			byToken[token] = true
		}
	}
	return byToken
}
