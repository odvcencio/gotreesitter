//go:build !grammar_subset || grammar_subset_arduino || grammar_subset_cpp || grammar_subset_cuda || grammar_subset_hlsl

package grammarruntime

import (
	"unicode"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// rawStringState stores the delimiter for C++ R"delimiter(...)delimiter" raw strings.
// Shared by cuda, arduino, and hlsl scanners.
type rawStringState struct {
	delimiter []rune
}

const maxRawStringDelimiterLen = 16

func rawStringCreate() any { return &rawStringState{} }

func rawStringSerialize(payload any, buf []byte) int {
	s := payload.(*rawStringState)
	n := 0
	for _, r := range s.delimiter {
		if n+4 > len(buf) {
			break
		}
		// Store as UTF-8
		size := runeLen(r)
		encodeRune(buf[n:], r)
		n += size
	}
	return n
}

func rawStringDeserialize(payload any, buf []byte) {
	s := payload.(*rawStringState)
	s.delimiter = s.delimiter[:0]
	i := 0
	for i < len(buf) {
		r, size := decodeRune(buf[i:])
		if size == 0 {
			break
		}
		s.delimiter = append(s.delimiter, r)
		i += size
	}
}

func rawStringScan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool, tokDelim, tokContent int, symDelim, symContent gotreesitter.Symbol) bool {
	delimValid := rawStringValid(validSymbols, tokDelim)
	contentValid := rawStringValid(validSymbols, tokContent)

	// Error recovery
	if delimValid && contentValid {
		return false
	}

	s := payload.(*rawStringState)

	if delimValid {
		if !scanRawStringDelimiter(s, lexer) {
			return false
		}
		lexer.SetResultSymbol(symDelim)
		return true
	}

	if contentValid {
		if !scanRawStringContent(s, lexer) {
			return false
		}
		lexer.SetResultSymbol(symContent)
		return true
	}

	return false
}

func scanRawStringDelimiter(s *rawStringState, lexer *gotreesitter.ExternalLexer) bool {
	if len(s.delimiter) > 0 {
		// Closing delimiter: must match opening
		for _, r := range s.delimiter {
			if lexer.Lookahead() != r {
				return false
			}
			lexer.Advance(false)
		}
		s.delimiter = s.delimiter[:0]
		lexer.MarkEnd()
		return true
	}

	// Opening delimiter: record d-char-sequence up to (
	s.delimiter = s.delimiter[:0]
	for {
		ch := lexer.Lookahead()
		if len(s.delimiter) >= maxRawStringDelimiterLen || ch == 0 || ch == '\\' || unicode.IsSpace(ch) {
			return false
		}
		if ch == '(' {
			if len(s.delimiter) > 0 {
				lexer.MarkEnd()
				return true
			}
			return false
		}
		s.delimiter = append(s.delimiter, ch)
		lexer.Advance(false)
	}
}

func scanRawStringContent(s *rawStringState, lexer *gotreesitter.ExternalLexer) bool {
	delimIdx := -1
	for {
		if lexer.Lookahead() == 0 {
			lexer.MarkEnd()
			return true
		}

		if delimIdx >= 0 {
			if delimIdx == len(s.delimiter) {
				if lexer.Lookahead() == '"' {
					return true
				}
				delimIdx = -1
			} else {
				if lexer.Lookahead() == s.delimiter[delimIdx] {
					delimIdx++
				} else {
					delimIdx = -1
				}
			}
		}

		if delimIdx == -1 && lexer.Lookahead() == ')' {
			lexer.MarkEnd()
			delimIdx = 0
		}

		lexer.Advance(false)
	}
}

func rawStringValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }

// rawStringSerializePinnedC ports tree_sitter_{cuda,hlsl}_external_scanner_serialize
// (C/src/scanner.c:125-133): writes delimiter_length * 4 bytes, each delimiter
// character as a little-endian 4-byte wchar_t, and nothing for an empty delimiter.
func rawStringSerializePinnedC(s *rawStringState, buf []byte) int {
	n := 0
	for _, r := range s.delimiter {
		if n+4 > len(buf) {
			break
		}
		u := uint32(int32(r))
		buf[n], buf[n+1], buf[n+2], buf[n+3] = byte(u), byte(u>>8), byte(u>>16), byte(u>>24)
		n += 4
	}
	return n
}

// rawStringDeserializePinnedC ports tree_sitter_{cuda,hlsl}_external_scanner_deserialize
// (C/src/scanner.c:135-143): sets delimiter_length = length / 4 and restores up
// to MAX_DELIMITER_LENGTH (16) little-endian 4-byte wchar_t entries.
func rawStringDeserializePinnedC(s *rawStringState, buf []byte) {
	n := len(buf) / 4
	if n > maxRawStringDelimiterLen {
		n = maxRawStringDelimiterLen
	}
	s.delimiter = s.delimiter[:0]
	for i := 0; i < n; i++ {
		u := uint32(buf[4*i]) | uint32(buf[4*i+1])<<8 | uint32(buf[4*i+2])<<16 | uint32(buf[4*i+3])<<24
		s.delimiter = append(s.delimiter, rune(int32(u)))
	}
}

// rawStringIsSpacePinnedC mirrors C-locale iswspace (C/src/scanner.c:45).
func rawStringIsSpacePinnedC(c int32) bool {
	return c == ' ' || (c >= '\t' && c <= '\r')
}

// rawStringScanPinnedC ports tree_sitter_{cuda,hlsl}_external_scanner_scan
// (C/src/scanner.c:103-123).
func rawStringScanPinnedC(s *rawStringState, lexer *gotreesitter.ExternalLexer, valid []bool, tokDelim, tokContent int, symDelim, symContent gotreesitter.Symbol) bool {
	delimValid := rawStringValid(valid, tokDelim)
	contentValid := rawStringValid(valid, tokContent)
	if delimValid && contentValid { // C/src/scanner.c:106-109 error recovery
		return false
	}
	if delimValid { // C/src/scanner.c:112-115
		lexer.SetResultSymbol(symDelim)
		return rawStringScanDelimiterPinnedC(s, lexer)
	}
	if contentValid { // C/src/scanner.c:117-120
		lexer.SetResultSymbol(symContent)
		return rawStringScanContentPinnedC(s, lexer)
	}
	return false
}

// rawStringScanDelimiterPinnedC ports scan_raw_string_delimiter
// (C/src/scanner.c:26-56). It never calls mark_end, so the token ends at the
// cursor. A failed opening scan retains characters read so far (:43-55).
func rawStringScanDelimiterPinnedC(s *rawStringState, lexer *gotreesitter.ExternalLexer) bool {
	if len(s.delimiter) > 0 { // C/src/scanner.c:27
		for _, d := range s.delimiter {
			if scanmode.CLookahead(lexer) != int32(d) { // C/src/scanner.c:32
				return false
			}
			lexer.Advance(false)
		}
		s.delimiter = s.delimiter[:0] // C/src/scanner.c:37 reset
		return true
	}
	for { // C/src/scanner.c:43
		la := scanmode.CLookahead(lexer)
		if len(s.delimiter) >= maxRawStringDelimiterLen || scanmode.AtEOF(lexer) || la == '\\' || rawStringIsSpacePinnedC(la) { // C/src/scanner.c:44-45
			return false
		}
		if la == '(' { // C/src/scanner.c:48
			return len(s.delimiter) > 0 // C/src/scanner.c:51
		}
		s.delimiter = append(s.delimiter, rune(la)) // C/src/scanner.c:53
		lexer.Advance(false)
	}
}

// rawStringScanContentPinnedC ports scan_raw_string_content
// (C/src/scanner.c:59-95).
func rawStringScanContentPinnedC(s *rawStringState, lexer *gotreesitter.ExternalLexer) bool {
	idx := -1
	for { // C/src/scanner.c:62
		if scanmode.AtEOF(lexer) { // C/src/scanner.c:66
			lexer.MarkEnd()
			return true
		}
		la := scanmode.CLookahead(lexer)
		if idx >= 0 { // C/src/scanner.c:71
			if idx == len(s.delimiter) { // C/src/scanner.c:72
				if la == '"' { // C/src/scanner.c:73
					return true
				}
				idx = -1
			} else if la == int32(s.delimiter[idx]) { // C/src/scanner.c:78
				idx++
			} else {
				idx = -1
			}
		}
		if idx == -1 && la == ')' { // C/src/scanner.c:86
			lexer.MarkEnd()
			idx = 0
		}
		lexer.Advance(false) // C/src/scanner.c:93
	}
}

// Simple UTF-8 helpers to avoid importing "unicode/utf8" (keep binary small).

func runeLen(r rune) int {
	switch {
	case r < 0x80:
		return 1
	case r < 0x800:
		return 2
	case r < 0x10000:
		return 3
	default:
		return 4
	}
}

func encodeRune(buf []byte, r rune) {
	switch {
	case r < 0x80:
		buf[0] = byte(r)
	case r < 0x800:
		buf[0] = byte(0xC0 | (r >> 6))
		buf[1] = byte(0x80 | (r & 0x3F))
	case r < 0x10000:
		buf[0] = byte(0xE0 | (r >> 12))
		buf[1] = byte(0x80 | ((r >> 6) & 0x3F))
		buf[2] = byte(0x80 | (r & 0x3F))
	default:
		buf[0] = byte(0xF0 | (r >> 18))
		buf[1] = byte(0x80 | ((r >> 12) & 0x3F))
		buf[2] = byte(0x80 | ((r >> 6) & 0x3F))
		buf[3] = byte(0x80 | (r & 0x3F))
	}
}

func decodeRune(buf []byte) (rune, int) {
	if len(buf) == 0 {
		return 0, 0
	}
	b := buf[0]
	switch {
	case b < 0x80:
		return rune(b), 1
	case b < 0xE0:
		if len(buf) < 2 {
			return 0, 0
		}
		return rune(b&0x1F)<<6 | rune(buf[1]&0x3F), 2
	case b < 0xF0:
		if len(buf) < 3 {
			return 0, 0
		}
		return rune(b&0x0F)<<12 | rune(buf[1]&0x3F)<<6 | rune(buf[2]&0x3F), 3
	default:
		if len(buf) < 4 {
			return 0, 0
		}
		return rune(b&0x07)<<18 | rune(buf[1]&0x3F)<<12 | rune(buf[2]&0x3F)<<6 | rune(buf[3]&0x3F), 4
	}
}
