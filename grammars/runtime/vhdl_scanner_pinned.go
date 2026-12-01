//go:build !grammar_subset || grammar_subset_vhdl

package grammarruntime

import (
	"encoding/binary"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// The C-faithful mode of the VHDL scanner ports tree-sitter-vhdl
// (a09b8dc58b59) src/scanner.c, src/TokenTree.inc, and src/TokenType.inc
// step by step.

func (s *vhdlScannerState) pinnedInDirective() bool { return s.rawPinned[0] != 0 }
func (s *vhdlScannerState) setPinnedInDirective(v bool) {
	if v {
		s.rawPinned[0] = 1
	} else {
		s.rawPinned[0] = 0
	}
}

func (s *vhdlScannerState) pinnedBlockComment() bool { return s.rawPinned[1] != 0 }
func (s *vhdlScannerState) setPinnedBlockComment(v bool) {
	if v {
		s.rawPinned[1] = 1
	} else {
		s.rawPinned[1] = 0
	}
}

func (s *vhdlScannerState) pinnedBitStringBase() int32 {
	return int32(binary.LittleEndian.Uint32(s.rawPinned[4:8]))
}
func (s *vhdlScannerState) setPinnedBitStringBase(v int32) {
	binary.LittleEndian.PutUint32(s.rawPinned[4:8], uint32(v))
}

func (s *vhdlScannerState) pinnedBase() int32 {
	return int32(binary.LittleEndian.Uint32(s.rawPinned[8:12]))
}
func (s *vhdlScannerState) setPinnedBase(v int32) {
	binary.LittleEndian.PutUint32(s.rawPinned[8:12], uint32(v))
}

// vhdlSerializePinnedC ports tree_sitter_vhdl_external_scanner_serialize
// (C/src/scanner.c:92-96): copies the 12-byte ScannerTag struct verbatim.
func vhdlSerializePinnedC(s *vhdlScannerState, buf []byte) int {
	if len(buf) < len(s.rawPinned) {
		return 0
	}
	copy(buf, s.rawPinned[:])
	return len(s.rawPinned)
}

// vhdlDeserializePinnedC ports tree_sitter_vhdl_external_scanner_deserialize
// (C/src/scanner.c:99-102): copies up to 12 bytes without zeroing trailing
// bytes when length < 12.
func vhdlDeserializePinnedC(s *vhdlScannerState, buf []byte) {
	n := len(buf)
	if n > len(s.rawPinned) {
		n = len(s.rawPinned)
	}
	copy(s.rawPinned[:n], buf[:n])
}

// vhdlLowercasePinnedC ports lowercase (C/src/TokenTree.inc:226-231).
func vhdlLowercasePinnedC(ch int32) int32 {
	if ch >= 'A' && ch <= 'Z' {
		return ch + ('a' - 'A')
	}
	return ch
}

// vhdlAdvancePinnedC ports advance (C/src/TokenTree.inc:234-238).
func vhdlAdvancePinnedC(lexer *gotreesitter.ExternalLexer) int32 {
	lexer.Advance(false)
	return vhdlLowercasePinnedC(scanmode.CLookahead(lexer))
}

// vhdlIsWhitespacePinnedC ports is_whitespace (C/src/scanner.c:105-109).
func vhdlIsWhitespacePinnedC(ch int32) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r'
}

// vhdlSkipWhitespacePinnedC ports skip_whitespace (C/src/scanner.c:112-125).
func vhdlSkipWhitespacePinnedC(lexer *gotreesitter.ExternalLexer, skipNewline, discard bool) {
	if skipNewline {
		for vhdlIsWhitespacePinnedC(scanmode.CLookahead(lexer)) {
			lexer.Advance(discard)
		}
	} else {
		for {
			la := scanmode.CLookahead(lexer)
			if la != ' ' && la != '\t' {
				break
			}
			lexer.Advance(discard)
		}
	}
}

// vhdlBoundedTokenPinnedC ports bounded_token (C/src/scanner.c:128-141).
func vhdlBoundedTokenPinnedC(lexer *gotreesitter.ExternalLexer, bound int32) bool {
	for !scanmode.AtEOF(lexer) {
		if scanmode.CLookahead(lexer) == bound {
			lexer.Advance(false)
			lexer.MarkEnd()
			if scanmode.CLookahead(lexer) != bound {
				return true
			}
		}
		la := scanmode.CLookahead(lexer)
		if la == '\r' || la == '\n' {
			return false
		}
		lexer.Advance(false)
	}
	return false
}

// vhdlIsLetterOrDigitPinnedC ports is_letter_or_digit (C/src/scanner.c:144-148).
func vhdlIsLetterOrDigitPinnedC(la int32) bool {
	return (la >= 'a' && la <= 'z') || (la >= '0' && la <= '9')
}

// vhdlFinishIdentifierPinnedC ports finish_identifier (C/src/scanner.c:151-168).
func vhdlFinishIdentifierPinnedC(lexer *gotreesitter.ExternalLexer, expectLetter bool) bool {
	lookahead := vhdlLowercasePinnedC(scanmode.CLookahead(lexer))
	result := false

	if expectLetter {
		if !vhdlIsLetterOrDigitPinnedC(lookahead) {
			return false
		}
	}

	for !scanmode.AtEOF(lexer) {
		lexer.MarkEnd()
		if lookahead == '_' {
			lookahead = vhdlAdvancePinnedC(lexer)
		}
		if !vhdlIsLetterOrDigitPinnedC(lookahead) {
			return result
		}
		lookahead = vhdlAdvancePinnedC(lexer)
		result = true
	}
	return result
}

// vhdlIsSpecialValuePinnedC ports is_special_value (C/src/scanner.c:171-185).
func vhdlIsSpecialValuePinnedC(v int32) bool {
	switch v {
	case 'u', 'x', 'z', 'w', 'l', 'h', '-':
		return true
	default:
		return false
	}
}

// vhdlBinaryStringLiteralPinnedC ports binary_string_literal (C/src/scanner.c:188-200).
func vhdlBinaryStringLiteralPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	for !scanmode.AtEOF(lexer) {
		if scanmode.CLookahead(lexer) == '_' {
			lexer.Advance(false)
		}
		la := scanmode.CLookahead(lexer)
		if (la < '0' || la > '1') && !vhdlIsSpecialValuePinnedC(vhdlLowercasePinnedC(la)) {
			break
		}
		lexer.Advance(false)
	}
	if scanmode.CLookahead(lexer) != '"' {
		return false
	}
	lexer.Advance(false)
	lexer.MarkEnd()
	return true
}

// vhdlOctalStringLiteralPinnedC ports octal_string_literal (C/src/scanner.c:203-215).
func vhdlOctalStringLiteralPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	for !scanmode.AtEOF(lexer) {
		if scanmode.CLookahead(lexer) == '_' {
			lexer.Advance(false)
		}
		la := scanmode.CLookahead(lexer)
		if (la < '0' || la > '7') && !vhdlIsSpecialValuePinnedC(vhdlLowercasePinnedC(la)) {
			break
		}
		lexer.Advance(false)
	}
	if scanmode.CLookahead(lexer) != '"' {
		return false
	}
	lexer.Advance(false)
	lexer.MarkEnd()
	return true
}

// vhdlDecimalStringLiteralPinnedC ports decimal_string_literal (C/src/scanner.c:218-230).
func vhdlDecimalStringLiteralPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	for !scanmode.AtEOF(lexer) {
		if scanmode.CLookahead(lexer) == '_' {
			lexer.Advance(false)
		}
		la := scanmode.CLookahead(lexer)
		if (la < '0' || la > '9') && !vhdlIsSpecialValuePinnedC(vhdlLowercasePinnedC(la)) {
			break
		}
		lexer.Advance(false)
	}
	if scanmode.CLookahead(lexer) != '"' {
		return false
	}
	lexer.Advance(false)
	lexer.MarkEnd()
	return true
}

// vhdlIsHexDigitPinnedC ports is_hex_digit (C/src/scanner.c:233-238).
func vhdlIsHexDigitPinnedC(ch int32) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
}

// vhdlHexStringLiteralPinnedC ports hex_string_literal (C/src/scanner.c:241-253).
func vhdlHexStringLiteralPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	for !scanmode.AtEOF(lexer) {
		if scanmode.CLookahead(lexer) == '_' {
			lexer.Advance(false)
		}
		la := scanmode.CLookahead(lexer)
		if !vhdlIsHexDigitPinnedC(la) && !vhdlIsSpecialValuePinnedC(vhdlLowercasePinnedC(la)) {
			break
		}
		lexer.Advance(false)
	}
	if scanmode.CLookahead(lexer) != '"' {
		return false
	}
	lexer.Advance(false)
	lexer.MarkEnd()
	return true
}

// vhdlFinishStringLiteralPinnedC ports finish_string_literal (C/src/scanner.c:256-267).
func vhdlFinishStringLiteralPinnedC(lexer *gotreesitter.ExternalLexer, baseType int32) bool {
	switch int(baseType) {
	case vhdlBASE_SPECIFIER_BINARY:
		return vhdlBinaryStringLiteralPinnedC(lexer)
	case vhdlBASE_SPECIFIER_OCTAL:
		return vhdlOctalStringLiteralPinnedC(lexer)
	case vhdlBASE_SPECIFIER_DECIMAL:
		return vhdlDecimalStringLiteralPinnedC(lexer)
	case vhdlBASE_SPECIFIER_HEX:
		return vhdlHexStringLiteralPinnedC(lexer)
	default:
		return false
	}
}

// vhdlFinishLineCommentPinnedC ports finish_line_comment (C/src/scanner.c:270-281).
func vhdlFinishLineCommentPinnedC(lexer *gotreesitter.ExternalLexer) {
	for !scanmode.AtEOF(lexer) {
		la := scanmode.CLookahead(lexer)
		if la == '\r' || la == '\n' {
			lexer.Advance(false)
			lexer.MarkEnd()
			return
		}
		lexer.Advance(false)
	}
	lexer.MarkEnd()
}

// vhdlFinishBlockCommentPinnedC ports finish_block_comment (C/src/scanner.c:284-300).
func vhdlFinishBlockCommentPinnedC(lexer *gotreesitter.ExternalLexer) {
	for !scanmode.AtEOF(lexer) {
		la := scanmode.CLookahead(lexer)
		if la == '*' {
			lexer.Advance(false)
			if scanmode.CLookahead(lexer) == '/' {
				return
			}
			lexer.MarkEnd()
		} else if vhdlIsWhitespacePinnedC(la) {
			lexer.Advance(false)
		} else {
			lexer.Advance(false)
			lexer.MarkEnd()
		}
	}
}

// vhdlFinishBlockCommentEndPinnedC ports finish_block_comment_end (C/src/scanner.c:303-318).
func vhdlFinishBlockCommentEndPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	for !scanmode.AtEOF(lexer) {
		if scanmode.CLookahead(lexer) == '*' {
			lexer.Advance(false)
			if scanmode.CLookahead(lexer) == '/' {
				lexer.Advance(false)
				lexer.MarkEnd()
				return true
			}
		} else {
			lexer.Advance(false)
		}
	}
	return false
}

// vhdlFinishCommentContentPinnedC ports finish_comment_content (C/src/scanner.c:321-326).
func vhdlFinishCommentContentPinnedC(lexer *gotreesitter.ExternalLexer, isBlock bool) {
	lexer.MarkEnd()
	if isBlock {
		vhdlFinishBlockCommentPinnedC(lexer)
	} else {
		vhdlFinishLineCommentPinnedC(lexer)
	}
}

// vhdlParseIntegerPinnedC ports parse_integer (C/src/scanner.c:338-351).
func vhdlParseIntegerPinnedC(lexer *gotreesitter.ExternalLexer) int32 {
	var result int32
	for !scanmode.AtEOF(lexer) {
		lexer.MarkEnd()
		if scanmode.CLookahead(lexer) == '_' {
			lexer.Advance(false)
		}
		la := scanmode.CLookahead(lexer)
		if la < '0' || la > '9' {
			return result
		}
		result = result*10 + (la - '0')
		lexer.Advance(false)
	}
	return result
}

// vhdlParseDecimalExponentPinnedC ports parse_decimal_exponent (C/src/scanner.c:354-363).
func vhdlParseDecimalExponentPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	lexer.Advance(false)
	la := scanmode.CLookahead(lexer)
	if la == '+' || la == '-' {
		lexer.Advance(false)
		la = scanmode.CLookahead(lexer)
	}
	if la < '0' || la > '9' {
		return false
	}
	vhdlParseIntegerPinnedC(lexer)
	return true
}

// vhdlParseDecimalFractionPinnedC ports parse_decimal_fraction (C/src/scanner.c:366-377).
func vhdlParseDecimalFractionPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	lexer.Advance(false)
	la := scanmode.CLookahead(lexer)
	if la < '0' || la > '9' {
		return false
	}
	vhdlParseIntegerPinnedC(lexer)
	la = scanmode.CLookahead(lexer)
	if la == 'e' || la == 'E' {
		return vhdlParseDecimalExponentPinnedC(lexer)
	}
	return true
}

// vhdlToDigitPinnedC ports to_digit (C/src/scanner.c:380-386).
func vhdlToDigitPinnedC(ch int32) int32 {
	if ch >= '0' && ch <= '9' {
		return ch - '0'
	}
	if ch >= 'a' && ch <= 'z' {
		return ch - 'a' + 10
	}
	if ch >= 'A' && ch <= 'Z' {
		return ch - 'A' + 10
	}
	return -1
}

// vhdlBasedIntegerPinnedC ports based_integer (C/src/scanner.c:389-400).
func vhdlBasedIntegerPinnedC(lexer *gotreesitter.ExternalLexer, base int32) bool {
	for !scanmode.AtEOF(lexer) {
		lexer.MarkEnd()
		if scanmode.CLookahead(lexer) == '_' {
			lexer.Advance(false)
		}
		digit := vhdlToDigitPinnedC(scanmode.CLookahead(lexer))
		if digit < 0 {
			return true
		}
		if digit >= base {
			return false
		}
		lexer.Advance(false)
	}
	return true
}

// vhdlParseBaseLiteralPinnedC ports parse_base_literal (C/src/scanner.c:403-421).
func vhdlParseBaseLiteralPinnedC(lexer *gotreesitter.ExternalLexer, base int32, syms *[vhdlTokenCount]gotreesitter.Symbol) bool {
	lexer.Advance(false)
	lexer.SetResultSymbol(syms[vhdlTOKEN_BASED_INTEGER])

	if !vhdlBasedIntegerPinnedC(lexer, base) {
		return false
	}
	if scanmode.CLookahead(lexer) == '.' {
		lexer.Advance(false)
		lexer.SetResultSymbol(syms[vhdlTOKEN_BASED_FLOAT])
		if !vhdlBasedIntegerPinnedC(lexer, base) {
			return false
		}
	}
	if scanmode.CLookahead(lexer) != '#' {
		return false
	}
	lexer.Advance(false)
	lexer.MarkEnd()
	la := scanmode.CLookahead(lexer)
	if la == 'e' || la == 'E' {
		return vhdlParseDecimalExponentPinnedC(lexer)
	}
	return true
}

// vhdlParseDigitBasedLiteralPinnedC ports parse_digit_based_literal (C/src/scanner.c:424-465).
func vhdlParseDigitBasedLiteralPinnedC(s *vhdlScannerState, lexer *gotreesitter.ExternalLexer, syms *[vhdlTokenCount]gotreesitter.Symbol) bool {
	lexer.SetResultSymbol(syms[vhdlTOKEN_DECIMAL_INTEGER])

	s.setPinnedBase(vhdlParseIntegerPinnedC(lexer))

	switch vhdlLowercasePinnedC(scanmode.CLookahead(lexer)) {
	case '.':
		lexer.SetResultSymbol(syms[vhdlTOKEN_DECIMAL_FLOAT])
		return vhdlParseDecimalFractionPinnedC(lexer)
	case 'e':
		return vhdlParseDecimalExponentPinnedC(lexer)
	case '#':
		lexer.SetResultSymbol(syms[vhdlTOKEN_BASED_BASE])
		return true
	case 'b', 'o', 'd', 'x':
		lexer.Advance(false)
		if scanmode.CLookahead(lexer) != '"' {
			return true
		}
		lexer.SetResultSymbol(syms[vhdlTOKEN_BIT_STRING_LENGTH])
		return true
	case 'u', 's':
		switch vhdlAdvancePinnedC(lexer) {
		case 'b', 'o', 'x':
		default:
			return true
		}
		lexer.Advance(false)
		if scanmode.CLookahead(lexer) != '"' {
			return true
		}
		lexer.SetResultSymbol(syms[vhdlTOKEN_BIT_STRING_LENGTH])
		return true
	default:
		return true
	}
}

// vhdlGraphicCharactersPinnedC ports graphic_characters (C/src/scanner.c:468-481).
func vhdlGraphicCharactersPinnedC(lexer *gotreesitter.ExternalLexer) bool {
	la := scanmode.CLookahead(lexer)
	if la == '\n' || la == '\r' {
		return false
	}
	for !scanmode.AtEOF(lexer) {
		la = scanmode.CLookahead(lexer)
		if la == ' ' || la == '\t' || la == '\n' || la == '\r' {
			return true
		}
		lexer.Advance(false)
	}
	return false
}

// vhdlTrieMatchPinnedC ports token_tree_match (C/src/TokenTree.inc:241-263).
func vhdlTrieMatchPinnedC(t *vhdlTrie, lexer *gotreesitter.ExternalLexer) []int {
	lookahead := vhdlLowercasePinnedC(scanmode.CLookahead(lexer))
	var types []int
	node := t.root

	for node != nil && !scanmode.AtEOF(lexer) {
		if lookahead < 0 {
			break
		}
		child, ok := node.children[rune(lookahead)]
		if !ok {
			break
		}
		lookahead = vhdlAdvancePinnedC(lexer)
		if len(child.types) > 0 {
			lexer.MarkEnd()
		}
		types = child.types
		node = child
	}
	return types
}

// vhdlCanBeIdentifierPinnedC ports can_be_identifier (C/src/TokenType.inc:204-213).
func vhdlCanBeIdentifierPinnedC(inDirective bool, tt int) bool {
	if inDirective {
		return vhdlCanStartIdentifier(tt)
	}
	return tt == vhdlIDENTIFIER ||
		(tt >= vhdlDIRECTIVE_BODY && tt <= vhdlDIRECTIVE_WARNING) ||
		(tt > vhdlTOKEN_END_MARKER && tt < vhdlERROR_SENTINEL)
}

// vhdlScanPinnedC ports tree_sitter_vhdl_external_scanner_scan (C/src/scanner.c:484-727).
func vhdlScanPinnedC(s *vhdlScannerState, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[vhdlTokenCount]gotreesitter.Symbol) bool {
	if !vhdlValid(validSymbols, vhdlERROR_SENTINEL) && vhdlValid(validSymbols, vhdlTOKEN_COMMENT_CONTENT) { // :498
		vhdlFinishCommentContentPinnedC(lexer, s.pinnedBlockComment())
		lexer.SetResultSymbol(syms[vhdlTOKEN_COMMENT_CONTENT])
		return true
	} else if !vhdlValid(validSymbols, vhdlERROR_SENTINEL) && vhdlValid(validSymbols, vhdlTOKEN_BLOCK_COMMENT_END) { // :504
		if vhdlFinishBlockCommentEndPinnedC(lexer) {
			lexer.SetResultSymbol(syms[vhdlTOKEN_BLOCK_COMMENT_END])
			return true
		}
		return false
	}

	vhdlSkipWhitespacePinnedC(lexer, !s.pinnedInDirective(), true) // :514

	if vhdlValid(validSymbols, vhdlEND_OF_FILE) && scanmode.AtEOF(lexer) { // :516
		lexer.SetResultSymbol(syms[vhdlEND_OF_FILE])
		return true
	} else if vhdlValid(validSymbols, vhdlIDENTIFIER) && scanmode.CLookahead(lexer) == '\\' { // :521
		lexer.Advance(false)
		if !vhdlBoundedTokenPinnedC(lexer, '\\') {
			return false
		}
		lexer.SetResultSymbol(syms[vhdlIDENTIFIER])
		return true
	} else if (vhdlValid(validSymbols, vhdlTOKEN_CHARACTER_LITERAL) ||
		vhdlValid(validSymbols, vhdlLIBRARY_CONSTANT_STD_LOGIC)) && scanmode.CLookahead(lexer) == '\'' { // :528
		lookahead := vhdlAdvancePinnedC(lexer)
		lexer.SetResultSymbol(syms[vhdlTOKEN_CHARACTER_LITERAL])
		if lookahead == '0' || lookahead == '1' || vhdlIsSpecialValuePinnedC(lookahead) {
			if vhdlValid(validSymbols, vhdlLIBRARY_CONSTANT_STD_LOGIC) {
				lexer.SetResultSymbol(syms[vhdlLIBRARY_CONSTANT_STD_LOGIC])
			}
		}
		if scanmode.AtEOF(lexer) {
			return false
		}
		lexer.Advance(false)
		if scanmode.CLookahead(lexer) != '\'' {
			return false
		}
		lexer.Advance(false)
		return true
	} else if la := scanmode.CLookahead(lexer); la >= '0' && la <= '9' { // :544
		if !vhdlMayStartWithDigit(validSymbols) {
			return false
		}
		return vhdlParseDigitBasedLiteralPinnedC(s, lexer, syms)
	} else if !vhdlValid(validSymbols, vhdlERROR_SENTINEL) && vhdlValid(validSymbols, vhdlTOKEN_BIT_STRING_VALUE) { // :550
		if scanmode.CLookahead(lexer) == '"' {
			lexer.Advance(false)
			lexer.SetResultSymbol(syms[vhdlTOKEN_BIT_STRING_VALUE])
			if vhdlFinishStringLiteralPinnedC(lexer, s.pinnedBitStringBase()) {
				return true
			}
		}
		return false
	} else if !vhdlValid(validSymbols, vhdlERROR_SENTINEL) &&
		(vhdlValid(validSymbols, vhdlTOKEN_BASED_INTEGER) || vhdlValid(validSymbols, vhdlTOKEN_BASED_FLOAT)) { // :562
		if scanmode.CLookahead(lexer) == '#' {
			if vhdlParseBaseLiteralPinnedC(lexer, s.pinnedBase(), syms) {
				return true
			}
		}
		return false
	} else if !vhdlValid(validSymbols, vhdlERROR_SENTINEL) && vhdlValid(validSymbols, vhdlDIRECTIVE_BODY) && vhdlGraphicCharactersPinnedC(lexer) { // :573
		lexer.SetResultSymbol(syms[vhdlDIRECTIVE_BODY])
		return true
	}

	la := scanmode.CLookahead(lexer)
	firstCharIsLetter := (la >= 'a' && la <= 'z') || (la >= 'A' && la <= 'Z') // :579
	firstCharIsDoubleQuote := la == '"'                                       // :582

	types := vhdlTrieMatchPinnedC(vhdlTrieForScanner(), lexer) // :584

	if len(types) == 0 && firstCharIsLetter { // :586
		lexer.MarkEnd()
		vhdlFinishIdentifierPinnedC(lexer, false)
		lexer.SetResultSymbol(syms[vhdlIDENTIFIER])
		return vhdlValid(validSymbols, vhdlIDENTIFIER)
	}

	if len(types) == 0 && firstCharIsDoubleQuote { // :600
		if !vhdlBoundedTokenPinnedC(lexer, '"') {
			return false
		}
		lexer.SetResultSymbol(syms[vhdlTOKEN_STRING_LITERAL])
		return vhdlValid(validSymbols, vhdlTOKEN_STRING_LITERAL)
	}

	foundCanBeIdentifier := false
	foundCannotBeIdentifier := false

	for idx := 0; idx < len(types); idx++ { // :610
		tt := types[idx]
		if tt == vhdlLINE_COMMENT_START { // :611
			if vhdlValid(validSymbols, vhdlTOKEN_LINE_COMMENT_START) {
				s.setPinnedBlockComment(false)
				vhdlSkipWhitespacePinnedC(lexer, false, false)
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[vhdlTOKEN_LINE_COMMENT_START])
				return true
			}
			return false
		} else if tt == vhdlBLOCK_COMMENT_START { // :623
			if vhdlValid(validSymbols, vhdlTOKEN_BLOCK_COMMENT_START) {
				s.setPinnedBlockComment(true)
				vhdlSkipWhitespacePinnedC(lexer, true, false)
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[vhdlTOKEN_BLOCK_COMMENT_START])
				return true
			}
			return false
		} else if vhdlCanStartIdentifier(tt) &&
			vhdlFinishIdentifierPinnedC(lexer, tt == vhdlIDENTIFIER_EXPECTING_LETTER) { // :635
			lexer.SetResultSymbol(syms[vhdlIDENTIFIER])
			return true
		} else if vhdlIsBaseSpecifier(tt) { // :641
			if scanmode.CLookahead(lexer) == '"' {
				s.setPinnedBitStringBase(int32(tt))
				lexer.SetResultSymbol(syms[vhdlTOKEN_BIT_STRING_BASE])
				return true
			} else if idx == len(types)-1 {
				vhdlFinishIdentifierPinnedC(lexer, false)
				lexer.SetResultSymbol(syms[vhdlIDENTIFIER])
				return true
			}
		} else if tt == vhdlLIBRARY_CONSTANT_CHARACTER && scanmode.CLookahead(lexer) == '"' { // :654
			// Could be a bit-string base; continue walking types.
		} else if tt == vhdlTOKEN_OPERATOR_SYMBOL || tt == vhdlTOKEN_STRING_LITERAL_STD_LOGIC { // :658
			if scanmode.CLookahead(lexer) == '"' {
				if vhdlValid(validSymbols, vhdlTOKEN_STRING_LITERAL) {
					lexer.Advance(false)
					if !vhdlBoundedTokenPinnedC(lexer, '"') {
						return false
					}
					lexer.SetResultSymbol(syms[vhdlTOKEN_STRING_LITERAL])
					return true
				}
				return false
			} else if vhdlValid(validSymbols, tt) {
				lexer.SetResultSymbol(syms[tt])
				return true
			} else if idx == len(types)-1 && vhdlValid(validSymbols, vhdlTOKEN_STRING_LITERAL) {
				lexer.SetResultSymbol(syms[vhdlTOKEN_STRING_LITERAL])
				return true
			}
		} else if tt == vhdlSTRING_LITERAL_STD_LOGIC_START { // :681
			if vhdlValid(validSymbols, vhdlTOKEN_STRING_LITERAL_STD_LOGIC) && vhdlBinaryStringLiteralPinnedC(lexer) {
				if scanmode.CLookahead(lexer) != '"' {
					lexer.SetResultSymbol(syms[vhdlTOKEN_STRING_LITERAL_STD_LOGIC])
					return vhdlValid(validSymbols, vhdlTOKEN_STRING_LITERAL_STD_LOGIC)
				}
				lexer.Advance(false)
			}
			if vhdlValid(validSymbols, vhdlTOKEN_STRING_LITERAL) && vhdlBoundedTokenPinnedC(lexer, '"') {
				lexer.SetResultSymbol(syms[vhdlTOKEN_STRING_LITERAL])
				return vhdlValid(validSymbols, vhdlTOKEN_STRING_LITERAL)
			}
			return false
		} else if tt < vhdlERROR_SENTINEL && vhdlValid(validSymbols, tt) { // :700
			lexer.SetResultSymbol(syms[tt])
			if s.pinnedInDirective() {
				s.setPinnedInDirective(tt != vhdlDIRECTIVE_NEWLINE)
			} else {
				s.setPinnedInDirective(tt == vhdlDELIMITER_GRAVE_ACCENT)
			}
			return true
		} else if vhdlCanBeIdentifierPinnedC(s.pinnedInDirective(), tt) { // :712
			foundCanBeIdentifier = true
		} else {
			foundCannotBeIdentifier = true
		}
	}

	if vhdlValid(validSymbols, vhdlIDENTIFIER) && foundCanBeIdentifier && !foundCannotBeIdentifier { // :719
		lexer.SetResultSymbol(syms[vhdlIDENTIFIER])
		return true
	}
	return false
}
