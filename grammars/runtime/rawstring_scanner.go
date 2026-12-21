//go:build !grammar_subset || grammar_subset_arduino || grammar_subset_cpp || grammar_subset_cuda || grammar_subset_hlsl

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// rawStringState stores the delimiter for C++ R"delimiter(...)delimiter" raw strings.
// Shared by cpp, arduino, cuda, and hlsl scanners.
type rawStringState struct {
	delimiter               []rune
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the pinned C serialization limit or output buffer.
func (s *rawStringState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

const maxRawStringDelimiterLen = 16

func rawStringValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }

// rawStringSerializePinnedC ports tree_sitter_{cpp,arduino,cuda,hlsl}_external_scanner_serialize
// (C/src/scanner.c:122-133): writes delimiter_length * 4 bytes, each delimiter
// character as a little-endian 4-byte wchar_t, and nothing for an empty delimiter.
func rawStringSerializePinnedC(s *rawStringState, buf []byte) int {
	s.serializationIncomplete = false
	if len(s.delimiter) > maxRawStringDelimiterLen || len(s.delimiter)*4 > len(buf) {
		s.serializationIncomplete = true
	}
	n := 0
	for _, r := range s.delimiter {
		if n+4 > len(buf) {
			s.serializationIncomplete = true
			break
		}
		u := uint32(int32(r))
		buf[n], buf[n+1], buf[n+2], buf[n+3] = byte(u), byte(u>>8), byte(u>>16), byte(u>>24)
		n += 4
	}
	return n
}

// rawStringDeserializePinnedC ports tree_sitter_{cpp,arduino,cuda,hlsl}_external_scanner_deserialize
// (C/src/scanner.c:132-143): sets delimiter_length = length / 4 and restores up
// to MAX_DELIMITER_LENGTH (16) little-endian 4-byte wchar_t entries.
func rawStringDeserializePinnedC(s *rawStringState, buf []byte) {
	s.serializationIncomplete = false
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

// rawStringScanPinnedC ports tree_sitter_{cpp,arduino,cuda,hlsl}_external_scanner_scan
// (C/src/scanner.c:101-123).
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
// (C/src/scanner.c:26-57). It never calls mark_end, so the token ends at the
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
// (C/src/scanner.c:59-96).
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
