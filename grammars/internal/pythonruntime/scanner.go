package pythonruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"slices"
)

// External token indexes must match the generated Python grammar ExternalSymbols order.
const (
	pyTokNewline = iota
	pyTokIndent
	pyTokDedent
	pyTokStringStart
	pyTokStringContent
	pyTokEscapeInterpolation
	pyTokStringEnd
	pyTokComment
	pyTokCloseBracket
	pyTokCloseParen
	pyTokCloseBrace
	pyTokExcept
	pyTokenCount
)

// Concrete symbol IDs from the checked-in Python grammar ExternalSymbols.
const (
	pySymNewline             gotreesitter.Symbol = 101
	pySymIndent              gotreesitter.Symbol = 102
	pySymDedent              gotreesitter.Symbol = 103
	pySymStringStart         gotreesitter.Symbol = 104
	pySymStringContent       gotreesitter.Symbol = 105
	pySymEscapeInterpolation gotreesitter.Symbol = 106
	pySymStringEnd           gotreesitter.Symbol = 107
	pySymComment             gotreesitter.Symbol = 99
	pySymCloseBracket        gotreesitter.Symbol = 47
	pySymCloseParen          gotreesitter.Symbol = 8
	pySymCloseBrace          gotreesitter.Symbol = 53
	pySymExcept              gotreesitter.Symbol = 33
)

var pyDefaultSymTable = [pyTokenCount]gotreesitter.Symbol{
	pySymNewline,
	pySymIndent,
	pySymDedent,
	pySymStringStart,
	pySymStringContent,
	pySymEscapeInterpolation,
	pySymStringEnd,
	pySymComment,
	pySymCloseBracket,
	pySymCloseParen,
	pySymCloseBrace,
	pySymExcept,
}

type PythonExternalScanner struct {
	symbols         [pyTokenCount]gotreesitter.Symbol
	externalToToken []int
	identityMap     bool
}

func isIdentityMapping(m []int) bool {
	if len(m) != pyTokenCount {
		return false
	}
	for i, v := range m {
		if v != i {
			return false
		}
	}
	return true
}

// Snapshot copies scanner configuration and returns the parts used to identify it.
func Snapshot(s PythonExternalScanner) (PythonExternalScanner, []gotreesitter.Symbol, []int) {
	s.externalToToken = append([]int(nil), s.externalToToken...)
	return s, s.symbols[:], s.externalToToken
}

// SameConfiguration compares the fields represented by Snapshot's key.
func SameConfiguration(a, b PythonExternalScanner) bool {
	return a.symbols == b.symbols && slices.Equal(a.externalToToken, b.externalToToken)
}

func (PythonExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	return Bind(lang, bindExternalSymbols)
}

// Bind uses the caller's positional binder and preserves its diagnostics.
func Bind(lang *gotreesitter.Language, bind func(*gotreesitter.Language, func(int, gotreesitter.Symbol)) []int) PythonExternalScanner {
	s := PythonExternalScanner{symbols: pyDefaultSymTable}
	s.externalToToken = bind(lang, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	s.identityMap = isIdentityMapping(s.externalToToken)
	return s
}

func bindExternalSymbols(lang *gotreesitter.Language, setSymbol func(int, gotreesitter.Symbol)) []int {
	if lang == nil {
		return nil
	}
	externalToToken := make([]int, len(lang.ExternalSymbols))
	for i := range externalToToken {
		externalToToken[i] = -1
	}
	bindCount := len(externalToToken)
	if pyTokenCount < bindCount {
		bindCount = pyTokenCount
	}
	for i := 0; i < bindCount; i++ {
		setSymbol(i, lang.ExternalSymbols[i])
		externalToToken[i] = i
	}
	return externalToToken
}

func (PythonExternalScanner) Create() any {
	return &State{
		Indents: []uint16{0},
	}
}

func (PythonExternalScanner) Destroy(payload any) {}

func (PythonExternalScanner) Serialize(payload any, buf []byte) int {
	return SerializeState(payload.(*State), buf)
}

func (PythonExternalScanner) Deserialize(payload any, buf []byte) {
	DeserializeState(payload.(*State), buf)
}

// SupportsIncrementalReuse enables checkpoint-authenticated subtree reuse.
// Python serializes its indentation and string-delimiter state in the pinned C
// layout. Checkpoints report incomplete serialization when that layout loses
// state (python scanner.c:364-390), so reuse is accepted only after the live
// scanner matches its start checkpoint and restores its end checkpoint.
func (PythonExternalScanner) SupportsIncrementalReuse() bool { return true }

func (PythonExternalScanner) UsesExternalScannerCheckpoints() bool { return true }

func (PythonExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (p PythonExternalScanner) symbolTable() *[pyTokenCount]gotreesitter.Symbol {
	if p.symbols[0] == 0 && p.symbols == ([pyTokenCount]gotreesitter.Symbol{}) {
		return &pyDefaultSymTable
	}
	return &p.symbols
}

func pyValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}

func (p PythonExternalScanner) remapValidSymbols(validSymbols []bool, semanticValid *[pyTokenCount]bool) []bool {
	if len(p.externalToToken) == 0 {
		return validSymbols
	}
	*semanticValid = [pyTokenCount]bool{}
	for externalIdx, valid := range validSymbols {
		if !valid || externalIdx >= len(p.externalToToken) {
			continue
		}
		tokenIdx := p.externalToToken[externalIdx]
		if tokenIdx >= 0 && tokenIdx < pyTokenCount {
			semanticValid[tokenIdx] = true
		}
	}
	return semanticValid[:]
}

func (p PythonExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	s := payload.(*State)
	if len(s.Indents) == 0 {
		s.Indents = append(s.Indents, 0)
	}
	symbols := p.symbolTable()
	if len(p.externalToToken) > 0 && !p.identityMap {
		var semanticValid [pyTokenCount]bool
		validSymbols = p.remapValidSymbols(validSymbols, &semanticValid)
	}

	errorRecoveryMode := pyValid(validSymbols, pyTokStringContent) && pyValid(validSymbols, pyTokIndent)
	withinBrackets := pyValid(validSymbols, pyTokCloseBrace) || pyValid(validSymbols, pyTokCloseParen) || pyValid(validSymbols, pyTokCloseBracket)

	advancedOnce := false
	la := lexer.Lookahead()
	if pyValid(validSymbols, pyTokEscapeInterpolation) && len(s.Delimiters) > 0 &&
		(la == '{' || la == '}') && !errorRecoveryMode {
		delimiter := s.Delimiters[len(s.Delimiters)-1]
		if delimiter.IsFormat() {
			lexer.MarkEnd()
			isLeftBrace := la == '{'
			lexer.Advance(false)
			advancedOnce = true
			la = lexer.Lookahead()
			if (la == '{' && isLeftBrace) || (la == '}' && !isLeftBrace) {
				lexer.Advance(false)
				lexer.MarkEnd()
				lexer.SetResultSymbol(symbols[pyTokEscapeInterpolation])
				return true
			}
			return false
		}
	}

	if pyValid(validSymbols, pyTokStringContent) && len(s.Delimiters) > 0 && !errorRecoveryMode {
		delimiter := s.Delimiters[len(s.Delimiters)-1]
		EndChar := delimiter.EndChar()
		hasContent := advancedOnce

		for {
			ch := lexer.Lookahead()
			if ch == 0 {
				break
			}
			if (advancedOnce || ch == '{' || ch == '}') && delimiter.IsFormat() {
				lexer.MarkEnd()
				lexer.SetResultSymbol(symbols[pyTokStringContent])
				return hasContent
			}

			if ch == '\\' {
				if delimiter.IsRaw() {
					lexer.Advance(false)
					ch = lexer.Lookahead()
					if ch == EndChar || ch == '\\' {
						lexer.Advance(false)
						ch = lexer.Lookahead()
					}
					if ch == '\r' {
						lexer.Advance(false)
						if lexer.Lookahead() == '\n' {
							lexer.Advance(false)
						}
					} else if ch == '\n' {
						lexer.Advance(false)
					}
					continue
				}

				if delimiter.IsBytes() {
					lexer.MarkEnd()
					lexer.Advance(false)
					ch = lexer.Lookahead()
					if ch == 'N' || ch == 'u' || ch == 'U' {
						lexer.Advance(false)
					} else {
						lexer.SetResultSymbol(symbols[pyTokStringContent])
						return hasContent
					}
				} else {
					lexer.MarkEnd()
					lexer.SetResultSymbol(symbols[pyTokStringContent])
					return hasContent
				}
			} else if ch == EndChar {
				if delimiter.IsTriple() {
					lexer.MarkEnd()
					lexer.Advance(false)
					if lexer.Lookahead() == EndChar {
						lexer.Advance(false)
						if lexer.Lookahead() == EndChar {
							if hasContent {
								lexer.SetResultSymbol(symbols[pyTokStringContent])
							} else {
								lexer.Advance(false)
								lexer.MarkEnd()
								s.Delimiters = s.Delimiters[:len(s.Delimiters)-1]
								lexer.SetResultSymbol(symbols[pyTokStringEnd])
								s.InsideInterpolatedString = false
							}
							return true
						}
						lexer.MarkEnd()
						lexer.SetResultSymbol(symbols[pyTokStringContent])
						return true
					}
					lexer.MarkEnd()
					lexer.SetResultSymbol(symbols[pyTokStringContent])
					return true
				}

				if hasContent {
					lexer.SetResultSymbol(symbols[pyTokStringContent])
				} else {
					lexer.Advance(false)
					s.Delimiters = s.Delimiters[:len(s.Delimiters)-1]
					lexer.SetResultSymbol(symbols[pyTokStringEnd])
					s.InsideInterpolatedString = false
				}
				lexer.MarkEnd()
				return true
			} else if ch == '\n' && hasContent && !delimiter.IsTriple() {
				return false
			}

			lexer.Advance(false)
			hasContent = true
		}
	}

	lexer.MarkEnd()

	foundEndOfLine := false
	var indentLength uint16
	firstCommentIndentLength := int32(-1)

	for {
		switch ch := lexer.Lookahead(); ch {
		case '\n':
			foundEndOfLine = true
			indentLength = 0
			lexer.Advance(true)
		case ' ':
			indentLength += uint16(lexer.AdvanceSpaces(true))
		case '\r', '\f':
			indentLength = 0
			lexer.Advance(true)
		case '\t':
			indentLength += 8
			lexer.Advance(true)
		case '#':
			if pyValid(validSymbols, pyTokIndent) || pyValid(validSymbols, pyTokDedent) || pyValid(validSymbols, pyTokNewline) || pyValid(validSymbols, pyTokExcept) {
				if !foundEndOfLine {
					return false
				}
				if firstCommentIndentLength == -1 {
					firstCommentIndentLength = int32(indentLength)
				}
				// C stops the comment at a NUL byte (scanner.c:243-246).
				for {
					c := lexer.Lookahead()
					if c == 0 || c == '\n' {
						break
					}
					lexer.Advance(true)
				}
				lexer.Advance(true)
				indentLength = 0
				continue
			}
			goto afterIndentLoop
		case '\\':
			lexer.Advance(true)
			c := lexer.Lookahead()
			if c == '\r' {
				lexer.Advance(true)
				c = lexer.Lookahead()
			}
			if c == '\n' || (c == 0 && lexer.EOF()) {
				lexer.Advance(true)
			} else {
				return false
			}
		case 0:
			if !lexer.EOF() {
				goto afterIndentLoop // a NUL byte is not the end of the input (lexer->eof)
			}
			indentLength = 0
			foundEndOfLine = true
			goto afterIndentLoop
		default:
			goto afterIndentLoop
		}
	}

afterIndentLoop:
	if foundEndOfLine {
		currentIndent := s.Indents[len(s.Indents)-1]

		if pyValid(validSymbols, pyTokIndent) && indentLength > currentIndent {
			s.Indents = append(s.Indents, indentLength)
			lexer.SetResultSymbol(symbols[pyTokIndent])
			return true
		}

		afterLA := lexer.Lookahead()
		nextTokIsStringStart := afterLA == '"' || afterLA == '\'' || afterLA == '`'
		if (pyValid(validSymbols, pyTokDedent) ||
			(!pyValid(validSymbols, pyTokNewline) && !(pyValid(validSymbols, pyTokStringStart) && nextTokIsStringStart) && !withinBrackets)) &&
			indentLength < currentIndent &&
			!s.InsideInterpolatedString &&
			firstCommentIndentLength < int32(currentIndent) {
			s.Indents = s.Indents[:len(s.Indents)-1]
			lexer.SetResultSymbol(symbols[pyTokDedent])
			return true
		}

		if pyValid(validSymbols, pyTokNewline) && !errorRecoveryMode {
			lexer.SetResultSymbol(symbols[pyTokNewline])
			return true
		}
	}

	if firstCommentIndentLength == -1 && pyValid(validSymbols, pyTokStringStart) {
		var delimiter Delimiter
		hasFlags := false

		for {
			ch := lexer.Lookahead()
			if ch == 0 {
				break
			}
			switch ch {
			case 'f', 'F', 't', 'T':
				delimiter |= DelimiterFormat
			case 'r', 'R':
				delimiter |= DelimiterRaw
			case 'b', 'B':
				delimiter |= DelimiterBytes
			case 'u', 'U':
				// accepted prefix, no scanner flag
			default:
				goto afterFlags
			}
			hasFlags = true
			lexer.Advance(false)
		}

	afterFlags:
		switch lexer.Lookahead() {
		case '`':
			delimiter |= DelimiterBackQuote
			lexer.Advance(false)
			lexer.MarkEnd()
		case '\'':
			delimiter |= DelimiterSingleQuote
			lexer.Advance(false)
			lexer.MarkEnd()
			if lexer.Lookahead() == '\'' {
				lexer.Advance(false)
				if lexer.Lookahead() == '\'' {
					lexer.Advance(false)
					lexer.MarkEnd()
					delimiter |= DelimiterTriple
				}
			}
		case '"':
			delimiter |= DelimiterDoubleQuote
			lexer.Advance(false)
			lexer.MarkEnd()
			if lexer.Lookahead() == '"' {
				lexer.Advance(false)
				if lexer.Lookahead() == '"' {
					lexer.Advance(false)
					lexer.MarkEnd()
					delimiter |= DelimiterTriple
				}
			}
		}

		if delimiter.EndChar() != 0 {
			s.Delimiters = append(s.Delimiters, delimiter)
			lexer.SetResultSymbol(symbols[pyTokStringStart])
			s.InsideInterpolatedString = delimiter.IsFormat()
			return true
		}
		if hasFlags {
			return false
		}
	}

	return false
}
