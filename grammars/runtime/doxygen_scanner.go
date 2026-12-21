//go:build !grammar_subset || grammar_subset_doxygen

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the doxygen grammar. This is the external index
// (the position of the token in the grammar's `externals: [...]` list),
// which is exactly what tree-sitter's `valid_symbols` array and C's
// result_symbol enum are indexed by. The external index is stable across a
// blob regen as long as the externals list itself does not reorder;
// concrete numeric gotreesitter.Symbol IDs are NOT stable (they shift
// whenever the grammar's total symbol count changes), so this scanner never
// hardcodes them -- see doxygenDefaultSymTable and the symbols field on
// DoxygenExternalScanner below.
//
// Ported from pinned upstream C/src/scanner.c (enum TokenType, lines 7-13).
const (
	doxygenTokBriefText         = iota // BRIEF_TEXT ("brief_text")
	doxygenTokCodeBlockStart           // CODE_BLOCK_START ("code_block_start")
	doxygenTokCodeBlockLanguage        // CODE_BLOCK_LANGUAGE ("code_block_language")
	doxygenTokCodeBlockContent         // CODE_BLOCK_CONTENT ("code_block_content")
	doxygenTokCodeBlockEnd             // CODE_BLOCK_END ("code_block_end")
	doxygenTokenCount
)

// doxygenDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped doxygen.bin assigns to each external, in doxygenTok*
// order. It exists only as a pre-bind fallback (and as an independent value
// to compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var doxygenDefaultSymTable = [doxygenTokenCount]gotreesitter.Symbol{
	doxygenTokBriefText:         42,
	doxygenTokCodeBlockStart:    43,
	doxygenTokCodeBlockLanguage: 44,
	doxygenTokCodeBlockContent:  45,
	doxygenTokCodeBlockEnd:      46,
}

// doxygenExternalScannerSpec records the source contract this port tracks.
// Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (doxygenTok* order), matching upstream tree-sitter-doxygen's
// `externals: [...]` order.
var doxygenExternalScannerSpec = ExternalScannerSpec{
	Language:       "doxygen",
	UpstreamRepo:   "https://github.com/amaanq/tree-sitter-doxygen",
	UpstreamCommit: "ccd998f378c3f9345ea4eeb223f56d7b84d16687",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "5857b46fba80170d8ca04203f59a4f1a0b30e5854d78544e9c7f7b60a6f318ee"},
		{Path: "src/scanner.c", SHA256: "eab636d396f4a4e2680a0f019de0cb0a6d8f9ebb3ce70845c3d6cb663ac09b8c"},
	},
	Externals: []string{
		"brief_text",
		"code_block_start",
		"code_block_language",
		"code_block_content",
		"code_block_end",
	},
}

func registerDoxygenScanner() {
	RegisterExternalScannerSpec(doxygenExternalScannerSpec)
	scanmode.RegisterScanner(DoxygenExternalScanner{}, (*doxygenState)(nil), func(v any) (any, []byte, bool) {
		s := v.(DoxygenExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(DoxygenExternalScanner), right.(DoxygenExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// doxygenState mirrors struct Scanner (C/src/scanner.c:15-18).
type doxygenState struct {
	codeblockDelimiterLength uint32
	codeblockStartColumn     uint32
	serializationIncomplete  bool
}

// CheckpointIncomplete reports whether the last Serialize call could not retain
// full state in the pinned C signed-char two-byte wire format.
func (s *doxygenState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// DoxygenExternalScanner implements gotreesitter.ExternalScanner for
// tree-sitter-doxygen (C/src/scanner.c:1-238).
type DoxygenExternalScanner struct {
	symbols         [doxygenTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds this scanner's token slots to lang's
// concrete external symbol IDs so Scan reports the IDs the parser table
// actually expects, instead of IDs frozen at some earlier grammar revision.
func (DoxygenExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := DoxygenExternalScanner{symbols: doxygenDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, doxygenExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

// Create allocates zero-initialized scanner state (C/src/scanner.c:230-233).
func (DoxygenExternalScanner) Create() any { return &doxygenState{} }

// Destroy releases scanner state (C/src/scanner.c:235-238).
func (DoxygenExternalScanner) Destroy(payload any) {}

// Serialize writes the delimiter length and start column when both fit in one
// byte, or returns 0 otherwise (C/src/scanner.c:24-34).
func (DoxygenExternalScanner) Serialize(payload any, buf []byte) int {
	st, ok := payload.(*doxygenState)
	if !ok || st == nil {
		return 0
	}
	st.serializationIncomplete = false
	if st.codeblockStartColumn > 127 || st.codeblockDelimiterLength > 127 {
		st.serializationIncomplete = true
	}
	if st.codeblockStartColumn > 255 || st.codeblockDelimiterLength > 255 {
		return 0
	}
	if len(buf) < 2 {
		st.serializationIncomplete = true
		return 0
	}
	buf[0] = byte(st.codeblockDelimiterLength)
	buf[1] = byte(st.codeblockStartColumn)
	return 2
}

// Deserialize restores the two-byte scanner state (C/src/scanner.c:36-49).
// C casts signed char buffer[i] to uint32_t (compiled with -fsigned-char),
// leaves the state untouched when length == 0, and aborts on any length other
// than 0 or 2 (unreachable from Serialize).
func (DoxygenExternalScanner) Deserialize(payload any, data []byte) {
	st, ok := payload.(*doxygenState)
	if !ok || st == nil {
		return
	}
	st.serializationIncomplete = false
	if len(data) == 2 {
		st.codeblockDelimiterLength = uint32(int32(int8(data[0])))
		st.codeblockStartColumn = uint32(int32(int8(data[1])))
	}
}

func (s DoxygenExternalScanner) symbolTable() *[doxygenTokenCount]gotreesitter.Symbol {
	if s.symbols == ([doxygenTokenCount]gotreesitter.Symbol{}) {
		return &doxygenDefaultSymTable
	}
	return &s.symbols
}

// remapValidSymbols translates the parser's external-index-space validSymbols
// slice into this scanner's token-index space via externalToToken.
func (s DoxygenExternalScanner) remapValidSymbols(validSymbols []bool, semanticValid *[doxygenTokenCount]bool) []bool {
	if len(s.externalToToken) == 0 {
		return validSymbols
	}
	*semanticValid = [doxygenTokenCount]bool{}
	for externalIdx, valid := range validSymbols {
		if !valid || externalIdx >= len(s.externalToToken) {
			continue
		}
		tokenIdx := s.externalToToken[externalIdx]
		if tokenIdx >= 0 && tokenIdx < doxygenTokenCount {
			semanticValid[tokenIdx] = true
		}
	}
	return semanticValid[:]
}

// doxygenIsSpaceC matches C's iswspace in the C locale (C/src/scanner.c:58,93,108,142,157).
func doxygenIsSpaceC(c int32) bool {
	return c == ' ' || (c >= '\t' && c <= '\r')
}

// doxygenIsAlphaC matches C's isalpha in the C locale (C/src/scanner.c:125).
func doxygenIsAlphaC(c int32) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// doxygenIsAlnumC matches C's isalnum in the C locale (C/src/scanner.c:135,136).
func doxygenIsAlnumC(c int32) bool {
	return doxygenIsAlphaC(c) || (c >= '0' && c <= '9')
}

// Scan implements tree_sitter_doxygen_external_scanner_scan (C/src/scanner.c:51-228).
func (s DoxygenExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	st, ok := payload.(*doxygenState)
	if !ok || st == nil {
		st = &doxygenState{}
	}

	var semanticValid [doxygenTokenCount]bool
	validSymbols = s.remapValidSymbols(validSymbols, &semanticValid)
	symbols := s.symbolTable()

	isValid := func(idx int) bool {
		return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
	}

	// C/src/scanner.c:54-105
	if isValid(doxygenTokBriefText) && !isValid(doxygenTokCodeBlockLanguage) {
		var columnStart uint32
		advancedOnce := false

		for {
			la := scanmode.CLookahead(lexer)
			if !(doxygenIsSpaceC(la) || la == '*') || la == '\n' || scanmode.AtEOF(lexer) {
				break
			}
			lexer.Advance(true)
		}

		if scanmode.CLookahead(lexer) == '\n' || scanmode.AtEOF(lexer) {
			return false
		}

		columnStart = lexer.GetColumn()

		for {
			// content: (C/src/scanner.c:69-82)
			for {
				la := scanmode.CLookahead(lexer)
				if la == '\n' || scanmode.AtEOF(lexer) || la == '\\' {
					break
				}
				advancedOnce = true
				if la == '*' {
					lexer.MarkEnd()
					lexer.Advance(false)
					if scanmode.CLookahead(lexer) == '/' {
						lexer.SetResultSymbol(symbols[doxygenTokBriefText])
						return advancedOnce
					}
				} else {
					lexer.Advance(false)
				}
			}

			// C/src/scanner.c:84-86
			if scanmode.AtEOF(lexer) {
				return false
			}

			// C/src/scanner.c:88-95
			lexer.MarkEnd()
			lexer.Advance(false)

			for {
				la := scanmode.CLookahead(lexer)
				if la == '\n' || scanmode.AtEOF(lexer) || !(doxygenIsSpaceC(la) || la == '/' || la == '*') {
					break
				}
				lexer.Advance(false)
			}

			// C/src/scanner.c:97-104
			if !scanmode.AtEOF(lexer) && lexer.GetColumn() == columnStart {
				continue
			}
			if advancedOnce {
				lexer.SetResultSymbol(symbols[doxygenTokBriefText])
				return true
			}
			return false
		}
	}

	// C/src/scanner.c:107-133
	if isValid(doxygenTokCodeBlockStart) {
		for doxygenIsSpaceC(scanmode.CLookahead(lexer)) && !scanmode.AtEOF(lexer) {
			lexer.Advance(true)
		}

		if scanmode.AtEOF(lexer) {
			return false
		}

		if scanmode.CLookahead(lexer) == '`' {
			st.codeblockStartColumn = lexer.GetColumn()
			lexer.Advance(false)
			st.codeblockDelimiterLength = 1

			for scanmode.CLookahead(lexer) == '`' {
				lexer.Advance(false)
				st.codeblockDelimiterLength++
			}
			if doxygenIsAlphaC(scanmode.CLookahead(lexer)) {
				lexer.MarkEnd()
				lexer.SetResultSymbol(symbols[doxygenTokCodeBlockStart])
				return true
			}
		}

		return false
	}

	// C/src/scanner.c:135-148
	if isValid(doxygenTokCodeBlockLanguage) && doxygenIsAlnumC(scanmode.CLookahead(lexer)) {
		for doxygenIsAlnumC(scanmode.CLookahead(lexer)) {
			lexer.Advance(false)
		}

		lexer.MarkEnd()

		for {
			la := scanmode.CLookahead(lexer)
			if !doxygenIsSpaceC(la) || la == '\n' {
				break
			}
			lexer.Advance(false)
		}

		lexer.SetResultSymbol(symbols[doxygenTokCodeBlockLanguage])
		la := scanmode.CLookahead(lexer)
		return la == '\n' || la == '}'
	}

	// C/src/scanner.c:150-206
	if isValid(doxygenTokCodeBlockContent) {
		// C/src/scanner.c:152-154: optional language
		if scanmode.CLookahead(lexer) == '{' {
			return false
		}

		// C/src/scanner.c:157-162: skip ws and newline before block
		for doxygenIsSpaceC(scanmode.CLookahead(lexer)) {
			lexer.Advance(true)
			if scanmode.CLookahead(lexer) == '\n' {
				break
			}
		}

		// C/src/scanner.c:164-166
		for {
			la := scanmode.CLookahead(lexer)
			if la == '`' || la == '@' || scanmode.AtEOF(lexer) {
				break
			}
			lexer.Advance(false)
		}

		// C/src/scanner.c:168-170
		if scanmode.AtEOF(lexer) {
			return false
		}

		// C/src/scanner.c:172-186
		if scanmode.CLookahead(lexer) == '`' && lexer.GetColumn() == st.codeblockStartColumn {
			lexer.MarkEnd()
			lexer.Advance(false)
			colCount := uint32(1)

			for scanmode.CLookahead(lexer) == '`' {
				lexer.Advance(false)
				colCount++
			}

			if colCount == st.codeblockDelimiterLength {
				lexer.SetResultSymbol(symbols[doxygenTokCodeBlockContent])
				return true
			}
		}

		// C/src/scanner.c:188-203 (separate if, not else-if, matching C)
		if scanmode.CLookahead(lexer) == '@' {
			lexer.MarkEnd()
			lexer.Advance(false)
			const remainder = "endcode"

			for i := 0; i < len(remainder); i++ {
				if scanmode.CLookahead(lexer) != int32(remainder[i]) {
					return false
				}
				lexer.Advance(false)
			}

			lexer.SetResultSymbol(symbols[doxygenTokCodeBlockContent])
			return true
		}

		return false
	}

	// C/src/scanner.c:208-225
	if isValid(doxygenTokCodeBlockEnd) {
		if scanmode.CLookahead(lexer) == '`' {
			lexer.Advance(false)
			colCount := uint32(1)

			for scanmode.CLookahead(lexer) == '`' {
				lexer.Advance(false)
				colCount++
			}

			if colCount == st.codeblockDelimiterLength {
				lexer.SetResultSymbol(symbols[doxygenTokCodeBlockEnd])
				return true
			}
		}

		return false
	}

	return false
}
