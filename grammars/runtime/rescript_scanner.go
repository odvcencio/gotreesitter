//go:build !grammar_subset || grammar_subset_rescript

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the rescript grammar.
const (
	rescriptTokNewline           = 0  // _newline
	rescriptTokComment           = 1  // comment (line comment)
	rescriptTokNewlineAndComment = 2  // comment (block comment / newline+comment)
	rescriptTokQuote             = 3  // "
	rescriptTokBacktick          = 4  // `
	rescriptTokTemplateChars     = 5  // _template_chars
	rescriptTokLParen            = 6  // _lparen
	rescriptTokRParen            = 7  // _rparen
	rescriptTokListConstructor   = 8  // _list_constructor
	rescriptTokDictConstructor   = 9  // dict
	rescriptTokDecorator         = 10 // decorator_identifier (with parens)
	rescriptTokDecoratorInline   = 11 // decorator_identifier (inline)
	rescriptTokenCount           = 12
)

// rescriptDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped rescript.bin assigns to each external, in rescriptTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var rescriptDefaultSymTable = [rescriptTokenCount]gotreesitter.Symbol{
	105, // _newline
	106, // comment
	107, // _newline_and_comment
	94,  // "
	98,  // `
	108, // _template_chars
	109, // _lparen
	110, // _rparen
	111, // _list_constructor
	112, // _dict_constructor
	113, // _decorator
	114, // _decorator_inline
}

// rescriptExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (rescriptTok* order).
var rescriptExternalScannerSpec = ExternalScannerSpec{
	Language:       "rescript",
	UpstreamRepo:   "https://github.com/rescript-lang/tree-sitter-rescript",
	UpstreamCommit: "43c2f1f35024918d415dc933d4cc534d6419fedf",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "79a50bb34056a546241fa3bb5216d67fa984a2f128f8eae0e7acac99ad97afd8"},
		{Path: "src/scanner.c", SHA256: "3f9d63d5dff0a78dd6e266eac55eb000aad714884cefd640b4e300313b32cf69"},
	},
	Externals: []string{
		"_newline",
		"comment",
		"_newline_and_comment",
		"\"",
		"`",
		"_template_chars",
		"_lparen",
		"_rparen",
		"_list_constructor",
		"_dict_constructor",
		"_decorator",
		"_decorator_inline",
	},
}

func init() {
	RegisterExternalScannerSpec(rescriptExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls) with the
	// C-faithful mode on, on the safe-state runs (HOSTILE=off and HOSTILE=trunc): the pinned
	// C scanner corrupts its own heap on a forged saved state longer than sizeof(ScannerState)
	// (8 bytes) via unbounded memcpy(state, buffer, n_bytes) (src/scanner.c:46-48).
	scanmode.RegisterScanner(RescriptExternalScanner{}, (*rescriptState)(nil), true, func(v any) (any, []byte, bool) {
		s := v.(RescriptExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(RescriptExternalScanner), right.(RescriptExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// rescriptStateSize is sizeof(ScannerState) in tree-sitter-rescript
// src/scanner.c:20-25 (int32 parens_nesting, 3 bools, 1 byte trailing padding).
const rescriptStateSize = 8

// rescriptState holds the mutable scanner state that persists across calls
// via serialize/deserialize.
type rescriptState struct {
	parensNesting int32
	inQuotes      byte
	inBackticks   byte
	eofReported   byte
	pad           byte // struct padding byte copied by C memcpy (C-faithful mode only)
	scanmode.Flag      // C-faithful mode, set by the core adapter
}

// RescriptExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-rescript.
//
// This is a Go port of the C external scanner from rescript-lang/tree-sitter-rescript.
// The scanner handles 12 external tokens: newlines (with statement-termination
// semantics), line and block comments, template string characters, string
// delimiters (" and `), parenthesis nesting, list/dict constructors, and
// decorator identifiers.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type RescriptExternalScanner struct {
	symbols         [rescriptTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers rescript's external symbols.
func (RescriptExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := RescriptExternalScanner{symbols: rescriptDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, rescriptExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s RescriptExternalScanner) symbolTable() *[rescriptTokenCount]gotreesitter.Symbol {
	if s.symbols == ([rescriptTokenCount]gotreesitter.Symbol{}) {
		return &rescriptDefaultSymTable
	}
	return &s.symbols
}

func (RescriptExternalScanner) Create() any {
	return &rescriptState{}
}

func (RescriptExternalScanner) Destroy(payload any) {}

// Serialize mirrors tree-sitter-rescript src/scanner.c:41-44 in C-faithful mode
// (sizeof(ScannerState)==8 with raw bool bytes and struct padding), and keeps
// the 7-byte encoding in legacy mode.
func (RescriptExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*rescriptState)
	size := 7
	if s.On() {
		size = rescriptStateSize
	}
	if len(buf) < size {
		return 0
	}
	// Encode parensNesting as 4 bytes (little-endian).
	buf[0] = byte(s.parensNesting)
	buf[1] = byte(s.parensNesting >> 8)
	buf[2] = byte(s.parensNesting >> 16)
	buf[3] = byte(s.parensNesting >> 24)
	if s.On() {
		buf[4] = s.inQuotes
		buf[5] = s.inBackticks
		buf[6] = s.eofReported
		buf[7] = s.pad
		return rescriptStateSize
	}
	buf[4] = rescriptBoolByte(s.inQuotes != 0)
	buf[5] = rescriptBoolByte(s.inBackticks != 0)
	buf[6] = rescriptBoolByte(s.eofReported != 0)
	return 7
}

// Deserialize mirrors tree-sitter-rescript src/scanner.c:46-48 in C-faithful
// mode: memcpy(state, buffer, n_bytes) overwrites only the first min(len, 8)
// bytes and leaves the rest untouched (including on len==0). Legacy mode resets
// on snapshots shorter than 7 bytes per docs/external-scanners.md.
func (RescriptExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*rescriptState)
	if s.On() {
		n := len(buf)
		if n > rescriptStateSize {
			n = rescriptStateSize
		}
		var raw [rescriptStateSize]byte
		raw[0] = byte(s.parensNesting)
		raw[1] = byte(s.parensNesting >> 8)
		raw[2] = byte(s.parensNesting >> 16)
		raw[3] = byte(s.parensNesting >> 24)
		raw[4] = s.inQuotes
		raw[5] = s.inBackticks
		raw[6] = s.eofReported
		raw[7] = s.pad
		copy(raw[:n], buf[:n])
		s.parensNesting = int32(raw[0]) | int32(raw[1])<<8 | int32(raw[2])<<16 | int32(raw[3])<<24
		s.inQuotes = raw[4]
		s.inBackticks = raw[5]
		s.eofReported = raw[6]
		s.pad = raw[7]
		return
	}
	if len(buf) < 7 {
		*s = rescriptState{Flag: s.Flag}
		return
	}
	s.parensNesting = int32(buf[0]) | int32(buf[1])<<8 | int32(buf[2])<<16 | int32(buf[3])<<24
	s.inQuotes = rescriptBoolByte(buf[4] != 0)
	s.inBackticks = rescriptBoolByte(buf[5] != 0)
	s.eofReported = rescriptBoolByte(buf[6] != 0)
	s.pad = 0
}

func (sc RescriptExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [rescriptTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < rescriptTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	syms := sc.symbolTable()

	s := payload.(*rescriptState)
	inString := s.inQuotes != 0 || s.inBackticks != 0

	// Skip inline whitespace (space/tab) unless inside a string (src/scanner.c:157-159).
	for !inString && rescriptIsInlineWhitespace(lexer.Lookahead()) {
		lexer.Advance(true)
	}

	// Template characters: consume content inside backtick strings (src/scanner.c:161-185).
	if rescriptValid(validSymbols, rescriptTokTemplateChars) {
		lexer.SetResultSymbol(syms[rescriptTokTemplateChars])
		hasContent := false
		for {
			lexer.MarkEnd()
			switch lexer.Lookahead() {
			case '`':
				s.inBackticks = 0
				return hasContent
			case 0: // '\0' or EOF (src/scanner.c:169)
				return false
			case '$':
				lexer.Advance(false)
				ch := scanmode.CLookahead(lexer)
				if ch == '{' || rescriptIsIdentifierStart(ch) {
					return hasContent
				}
			case '\\':
				return hasContent
			default:
				lexer.Advance(false)
			}
			hasContent = true
		}
	}

	// EOF newline: if a source file is missing EOL at EOF, report a synthetic
	// newline once so the last statement can terminate (src/scanner.c:192-196).
	if rescriptValid(validSymbols, rescriptTokNewline) && scanmode.AtEOF(lexer) && s.eofReported == 0 {
		lexer.SetResultSymbol(syms[rescriptTokNewline])
		s.eofReported = 1
		return true
	}

	// Newline handling with statement-termination semantics (src/scanner.c:208-281).
	if rescriptValid(validSymbols, rescriptTokNewline) && lexer.Lookahead() == '\n' {
		lexer.SetResultSymbol(syms[rescriptTokNewline])
		lexer.Advance(true)
		lexer.MarkEnd()

		hasComment := rescriptScanWhitespaceAndComments(lexer)
		if hasComment && rescriptValid(validSymbols, rescriptTokNewlineAndComment) {
			lexer.SetResultSymbol(syms[rescriptTokNewlineAndComment])
			lexer.MarkEnd()
		}

		inMultilineStatement := false
		switch lexer.Lookahead() {
		case '-':
			// Ignore new lines before pipe operator (->)
			lexer.Advance(false)
			if lexer.Lookahead() == '>' {
				inMultilineStatement = true
			}
		case '|':
			// Ignore new lines before variant declarations and switch matches
			inMultilineStatement = true
		case '?', ':':
			// Ignore new lines before potential ternaries
			inMultilineStatement = true
		case '}':
			// Do not report new lines before block/switch closings
			inMultilineStatement = true
		case 'a':
			// Check for 'and' keyword
			lexer.Advance(false)
			if lexer.Lookahead() == 'n' {
				lexer.Advance(false)
				if lexer.Lookahead() == 'd' {
					inMultilineStatement = true
				}
			}
		case 'e':
			// Check for 'else' keyword
			lexer.Advance(false)
			if lexer.Lookahead() == 'l' {
				lexer.Advance(false)
				if lexer.Lookahead() == 's' {
					lexer.Advance(false)
					if lexer.Lookahead() == 'e' {
						inMultilineStatement = true
					}
				}
			}
		case 'w':
			// Check for 'with' keyword
			lexer.Advance(false)
			if lexer.Lookahead() == 'i' {
				lexer.Advance(false)
				if lexer.Lookahead() == 't' {
					lexer.Advance(false)
					if lexer.Lookahead() == 'h' {
						inMultilineStatement = true
					}
				}
			}
		}

		if inMultilineStatement {
			if hasComment && rescriptValid(validSymbols, rescriptTokComment) {
				lexer.SetResultSymbol(syms[rescriptTokComment])
				return true
			}
		} else {
			return true
		}
	}

	// Skip whitespace outside strings before remaining checks (src/scanner.c:283-285).
	if !inString {
		rescriptScanWhitespace(lexer, true)
	}

	// Comment: line or block (src/scanner.c:287-295).
	if rescriptValid(validSymbols, rescriptTokComment) && lexer.Lookahead() == '/' && !inString {
		lexer.SetResultSymbol(syms[rescriptTokComment])
		if rescriptScanComment(lexer) {
			lexer.MarkEnd()
			return true
		}
		return false
	}

	// Double-quote: toggle in_quotes state (src/scanner.c:297-303).
	if rescriptValid(validSymbols, rescriptTokQuote) && lexer.Lookahead() == '"' {
		s.inQuotes = rescriptBoolByte(s.inQuotes == 0)
		lexer.SetResultSymbol(syms[rescriptTokQuote])
		lexer.Advance(false)
		lexer.MarkEnd()
		return true
	}

	// Backtick: toggle in_backticks state (src/scanner.c:305-311).
	if rescriptValid(validSymbols, rescriptTokBacktick) && lexer.Lookahead() == '`' {
		s.inBackticks = rescriptBoolByte(s.inBackticks == 0)
		lexer.SetResultSymbol(syms[rescriptTokBacktick])
		lexer.Advance(false)
		lexer.MarkEnd()
		return true
	}

	// Left parenthesis (src/scanner.c:313-319).
	if rescriptValid(validSymbols, rescriptTokLParen) && lexer.Lookahead() == '(' {
		s.parensNesting++
		lexer.SetResultSymbol(syms[rescriptTokLParen])
		lexer.Advance(false)
		lexer.MarkEnd()
		return true
	}

	// Right parenthesis (src/scanner.c:321-327).
	if rescriptValid(validSymbols, rescriptTokRParen) && lexer.Lookahead() == ')' {
		s.parensNesting--
		lexer.SetResultSymbol(syms[rescriptTokRParen])
		lexer.Advance(false)
		lexer.MarkEnd()
		return true
	}

	// List constructor: "list{" (src/scanner.c:329-347).
	if rescriptValid(validSymbols, rescriptTokListConstructor) {
		lexer.SetResultSymbol(syms[rescriptTokListConstructor])
		if lexer.Lookahead() == 'l' {
			lexer.Advance(false)
			if lexer.Lookahead() == 'i' {
				lexer.Advance(false)
				if lexer.Lookahead() == 's' {
					lexer.Advance(false)
					if lexer.Lookahead() == 't' {
						lexer.Advance(false)
						if lexer.Lookahead() == '{' {
							lexer.MarkEnd()
							return true
						}
					}
				}
			}
		}
	}

	// Dict constructor: "dict{" (src/scanner.c:349-367).
	if rescriptValid(validSymbols, rescriptTokDictConstructor) {
		lexer.SetResultSymbol(syms[rescriptTokDictConstructor])
		if lexer.Lookahead() == 'd' {
			lexer.Advance(false)
			if lexer.Lookahead() == 'i' {
				lexer.Advance(false)
				if lexer.Lookahead() == 'c' {
					lexer.Advance(false)
					if lexer.Lookahead() == 't' {
						lexer.Advance(false)
						if lexer.Lookahead() == '{' {
							lexer.MarkEnd()
							return true
						}
					}
				}
			}
		}
	}

	// Decorator identifiers: @identifier or @@identifier (src/scanner.c:369-420).
	if rescriptValid(validSymbols, rescriptTokDecorator) &&
		rescriptValid(validSymbols, rescriptTokDecoratorInline) &&
		lexer.Lookahead() == '@' {
		lexer.Advance(false)
		if lexer.Lookahead() == '@' {
			lexer.Advance(false)
		}

		if rescriptIsDecoratorStart(scanmode.CLookahead(lexer)) {
			lexer.Advance(false)

			// Check for quoted decorator: @foo"..." (src/scanner.c:378-398).
			if lexer.Lookahead() == '"' {
				lexer.Advance(false)
				for lexer.Lookahead() != '"' {
					lexer.Advance(false)
					if scanmode.AtEOF(lexer) {
						return false
					}
				}
				lexer.Advance(false)
				if rescriptIsWhitespace(scanmode.CLookahead(lexer)) {
					lexer.SetResultSymbol(syms[rescriptTokDecoratorInline])
					lexer.MarkEnd()
					return true
				}
				if lexer.Lookahead() == '(' {
					lexer.SetResultSymbol(syms[rescriptTokDecorator])
					lexer.MarkEnd()
					return true
				}
				return false
			}

			// Non-quoted decorator identifier (src/scanner.c:400-417).
			for rescriptIsDecoratorIdentifier(scanmode.CLookahead(lexer)) {
				lexer.Advance(false)
				if scanmode.AtEOF(lexer) {
					return false
				}
			}

			if rescriptIsWhitespace(scanmode.CLookahead(lexer)) {
				lexer.SetResultSymbol(syms[rescriptTokDecoratorInline])
				lexer.MarkEnd()
				return true
			}

			if lexer.Lookahead() == '(' {
				lexer.SetResultSymbol(syms[rescriptTokDecorator])
				lexer.MarkEnd()
				return true
			}
		}
		return false
	}

	// Fall-through: advance one character, skipping if C-locale whitespace (src/scanner.c:422).
	lexer.Advance(cIsSpace(lexer.Lookahead()))
	return false
}

// ---------------------------------------------------------------------------
// Comment scanning
// ---------------------------------------------------------------------------

// rescriptScanMultilineComment consumes a nested block comment (/* ... */).
// Mirrors tree-sitter-rescript src/scanner.c:79-105.
func rescriptScanMultilineComment(lexer *gotreesitter.ExternalLexer) {
	level := 1
	lexer.Advance(false) // consume '*'
	for level > 0 && !scanmode.AtEOF(lexer) {
		switch lexer.Lookahead() {
		case '/':
			lexer.Advance(false)
			if lexer.Lookahead() == '*' {
				level++
			} else {
				continue
			}
		case '*':
			lexer.Advance(false)
			if lexer.Lookahead() == '/' {
				level--
			} else {
				continue
			}
		default:
			// default case not in C; we just fall through to the advance below
		}
		lexer.Advance(false)
	}
}

// rescriptScanComment attempts to consume a line (//) or block (/* */) comment.
// Mirrors tree-sitter-rescript src/scanner.c:107-129.
func rescriptScanComment(lexer *gotreesitter.ExternalLexer) bool {
	if lexer.Lookahead() != '/' {
		return false
	}
	lexer.Advance(false) // consume '/'
	switch lexer.Lookahead() {
	case '/':
		// Single-line comment (src/scanner.c:115-117).
		for {
			lexer.Advance(false)
			if lexer.Lookahead() == '\n' || scanmode.AtEOF(lexer) {
				break
			}
		}
		return true
	case '*':
		// Multi-line comment.
		rescriptScanMultilineComment(lexer)
		return true
	default:
		return false
	}
}

// rescriptScanWhitespace consumes C-locale whitespace (src/scanner.c:73-77).
func rescriptScanWhitespace(lexer *gotreesitter.ExternalLexer, skip bool) {
	for cIsSpace(lexer.Lookahead()) && !scanmode.AtEOF(lexer) {
		lexer.Advance(skip)
	}
}

// rescriptScanWhitespaceAndComments skips whitespace and comments (src/scanner.c:131-147).
func rescriptScanWhitespaceAndComments(lexer *gotreesitter.ExternalLexer) bool {
	hasComments := false
	for !scanmode.AtEOF(lexer) {
		// Once a comment is found, the subsequent whitespace should not be
		// marked as skipped to keep the correct range of the comment node.
		skipWhitespace := !hasComments
		rescriptScanWhitespace(lexer, skipWhitespace)
		if rescriptScanComment(lexer) {
			hasComments = true
		} else {
			break
		}
	}
	return hasComments
}

// ---------------------------------------------------------------------------
// Character classification helpers (src/scanner.c:53-71)
// Note: C takes char (truncating int32 lookahead to its low byte) for the
// four helpers below, while is_inline_whitespace takes int32_t.
// ---------------------------------------------------------------------------

func rescriptIsInlineWhitespace(ch rune) bool {
	return ch == ' ' || ch == '\t'
}

func rescriptIsIdentifierStart(ch int32) bool {
	c := byte(ch)
	return c == '_' || (c >= 'a' && c <= 'z')
}

func rescriptIsDecoratorStart(ch int32) bool {
	c := byte(ch)
	return c == '_' || c == '\\' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func rescriptIsDecoratorIdentifier(ch int32) bool {
	c := byte(ch)
	return c == '_' || c == '.' || c == '\'' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9')
}

func rescriptIsWhitespace(ch int32) bool {
	c := byte(ch)
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func rescriptBoolByte(b bool) byte {
	if b {
		return 1
	}
	return 0
}

func rescriptValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}
