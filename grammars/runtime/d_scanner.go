//go:build !grammar_subset || grammar_subset_d

package grammarruntime

import (
	"unicode"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the D grammar, in the same order as
// tree-sitter-d's grammar.json "externals" array.
const (
	dTokDirective     = iota // "directive"
	dTokIntLiteral           // "int_literal"
	dTokFloatLiteral         // "float_literal"
	dTokString               // "_string"
	dTokNotIn                // "not_in"
	dTokNotIs                // "not_is"
	dTokAfterEof             // "_after_eof"
	dTokErrorSentinel        // "error_sentinel"
	dTokenCount              // sentinel
)

// dDefaultSymTable holds the concrete symbol IDs for the d grammar blob
// pinned in grammars/languages.lock. It is a fallback default only: a
// scanner bound to a specific *gotreesitter.Language through
// ExternalScannerForLanguage always uses that Language's own ExternalSymbols,
// read positionally through bindExternalScannerSpec. Grammar symbol IDs shift
// whenever the pinned blob regenerates, so a hardcoded absolute ID used
// directly (instead of through this per-instance binding) silently mismatches
// the next time the grammar's rule set changes shape.
var dDefaultSymTable = [dTokenCount]gotreesitter.Symbol{
	221, // directive
	222, // int_literal
	223, // float_literal
	224, // _string
	225, // not_in
	226, // not_is
	227, // _after_eof
	228, // error_sentinel
}

// dExternalScannerSpec records the upstream scanner-source contract this port
// tracks.
var dExternalScannerSpec = ExternalScannerSpec{
	Language:       "d",
	UpstreamRepo:   "https://github.com/gdamore/tree-sitter-d",
	UpstreamCommit: "64f27931b4e6fdd75af1102c79bacbca68a8dacc",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "84f2b3a70beea3a42bdde6d1478521e753e7f78630c9857a10d4e5bdc526a117"},
		{Path: "src/scanner.c", SHA256: "7cb10b786db2487cb6e5b84bfdb2d4d9dfe4fc99fd8264a3181e7bc2068e953a"},
	},
	Externals: []string{
		"directive",
		"int_literal",
		"float_literal",
		"_string",
		"not_in",
		"not_is",
		"_after_eof",
		"error_sentinel",
	},
}

func registerDScanner() {
	RegisterExternalScannerSpec(dExternalScannerSpec)
	// Qualified against the pinned C scanner.
	scanmode.RegisterScanner(DExternalScanner{}, nil, func(value any) (any, []byte, bool) {
		scanner := value.(DExternalScanner)
		scanner.externalToToken = append([]int(nil), scanner.externalToToken...)
		return scanner, scannerKey(scanner.symbols[:], scanner.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(DExternalScanner), right.(DExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// DExternalScanner handles external tokens for the D grammar.
// Ported from tree-sitter-d/src/scanner.c.
type DExternalScanner struct {
	symbols         [dTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds this scanner's token slots to lang's
// concrete external symbol IDs so Scan reports the IDs the parser table
// actually expects, instead of IDs frozen at some earlier grammar revision.
func (DExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := DExternalScanner{symbols: dDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, dExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (DExternalScanner) Create() any                           { return nil }
func (DExternalScanner) Destroy(payload any)                   {}
func (DExternalScanner) Serialize(payload any, buf []byte) int { return 0 }
func (DExternalScanner) Deserialize(payload any, buf []byte)   {}

// The scanner carries no payload and derives every result from local
// lookahead plus validSymbols, so every incremental boundary is quiescent and
// failed scans cannot mutate persistent state.
func (DExternalScanner) SupportsIncrementalReuse() bool    { return true }
func (DExternalScanner) ExternalScannerIsStateless() bool  { return true }
func (DExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (s DExternalScanner) symbolTable() *[dTokenCount]gotreesitter.Symbol {
	if s.symbols == ([dTokenCount]gotreesitter.Symbol{}) {
		return &dDefaultSymTable
	}
	return &s.symbols
}

// remapValidSymbols translates the parser's external-index-space validSymbols
// slice into this scanner's token-index space via externalToToken, matching
// the pattern used by the other positionally bound scanners in this package
// (see ocaml_scanner.go, csharp_scanner.go).
func (s DExternalScanner) remapValidSymbols(validSymbols []bool, semanticValid *[dTokenCount]bool) []bool {
	if len(s.externalToToken) == 0 {
		return validSymbols
	}
	*semanticValid = [dTokenCount]bool{}
	for externalIdx, valid := range validSymbols {
		if !valid || externalIdx >= len(s.externalToToken) {
			continue
		}
		tokenIdx := s.externalToToken[externalIdx]
		if tokenIdx >= 0 && tokenIdx < dTokenCount {
			semanticValid[tokenIdx] = true
		}
	}
	return semanticValid[:]
}

func (s DExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	var semanticValid [dTokenCount]bool
	validSymbols = s.remapValidSymbols(validSymbols, &semanticValid)
	symbols := s.symbolTable()

	c := lexer.Lookahead()
	startOfLine := lexer.Column() == 0

	// After-EOF token: consume all remaining input.
	if dValid(validSymbols, dTokAfterEof) && !dValid(validSymbols, dTokErrorSentinel) {
		for lexer.Lookahead() != 0 {
			lexer.Advance(true)
		}
		lexer.MarkEnd()
		lexer.SetResultSymbol(symbols[dTokAfterEof])
		return true
	}

	// Skip whitespace.
	for dIsScannerSpace(c) && c != 0 {
		if dIsEOL(c) {
			startOfLine = true
		}
		lexer.Advance(true)
		c = lexer.Lookahead()
	}

	// Directive: # at start of line.
	if c == '#' && startOfLine {
		return dMatchDirective(lexer, validSymbols, symbols)
	}

	if lexer.Lookahead() == 0 { // EOF after whitespace
		return false
	}

	// Number literals.
	if c == '.' || (c >= '0' && c <= '9') {
		return dMatchNumber(lexer, validSymbols, symbols)
	}

	// !in and !is operators.
	if c == '!' {
		return dMatchNotInIs(lexer, validSymbols, symbols)
	}

	// Delimited string: q"..."
	if c == 'q' && dValid(validSymbols, dTokString) {
		return dMatchQString(lexer, symbols)
	}

	return false
}

func dIsEOL(c rune) bool {
	return c == '\n' || c == '\r' || c == 0x2028 || c == 0x2029
}

// tree-sitter-d src/scanner.c:515-522 uses C-locale whitespace.
func dIsScannerSpace(c rune) bool {
	return c == ' ' || c >= '\t' && c <= '\r' || dIsEOL(c)
}

func dMatchDirective(lexer *gotreesitter.ExternalLexer, valid []bool, symbols *[dTokenCount]gotreesitter.Symbol) bool {
	if !dValid(valid, dTokDirective) {
		return false
	}
	// Consume '#'
	lexer.Advance(false)
	c := lexer.Lookahead()
	if c == '!' {
		return false
	}
	// Skip spaces (not newlines)
	for dIsScannerSpace(c) && c != 0 {
		if dIsEOL(c) {
			return false
		}
		lexer.Advance(false)
		c = lexer.Lookahead()
	}
	// Consume to end of line
	for !dIsEOL(c) && c != 0 {
		lexer.Advance(false)
		c = lexer.Lookahead()
	}
	// Consume newline
	lexer.Advance(false)
	lexer.MarkEnd()
	lexer.SetResultSymbol(symbols[dTokDirective])
	return true
}

// tree-sitter-d src/scanner.c:380-391 distinguishes a decoder error from
// a decoded replacement character when choosing a numeric suffix.
func dNumberLookahead(lexer *gotreesitter.ExternalLexer) rune {
	return rune(scanmode.CLookahead(lexer))
}

func dMatchNumber(lexer *gotreesitter.ExternalLexer, valid []bool, symbols *[dTokenCount]gotreesitter.Symbol) bool {
	c := dNumberLookahead(lexer)
	isHex := false
	isBin := false
	hasDot := false
	hasDigit := false
	inExp := false

	if c == '.' {
		lexer.Advance(false)
		c = dNumberLookahead(lexer)
		if c < '0' || c > '9' {
			return false
		}
		hasDot = true
	} else if c == '0' {
		lexer.Advance(false)
		c = dNumberLookahead(lexer)
		switch c {
		case 'b', 'B':
			isBin = true
			lexer.Advance(false)
		case 'x', 'X':
			isHex = true
			lexer.Advance(false)
		default:
			hasDigit = true
		}
	}

	if !dValid(valid, dTokIntLiteral) && !dValid(valid, dTokFloatLiteral) {
		return false
	}

	done := false
	for dNumberLookahead(lexer) != 0 && !done {
		c = dNumberLookahead(lexer)
		if c > 0x7f || unicode.IsSpace(c) || c == ';' {
			break
		}
		if isBin && (c == '0' || c == '1') {
			lexer.Advance(false)
			lexer.MarkEnd()
			hasDigit = true
			continue
		}
		if (c >= '0' && c <= '9') || (isHex && !inExp && dIsXDigit(c)) {
			lexer.Advance(false)
			lexer.MarkEnd()
			hasDigit = true
			continue
		}

		switch c {
		case '.':
			if !hasDigit || hasDot || inExp || isBin {
				lexer.MarkEnd()
				done = true
				break
			}
			lexer.MarkEnd()
			lexer.Advance(false)
			c = dNumberLookahead(lexer)
			if (c >= '0' && c <= '9') || (isHex && dIsXDigit(c)) {
				hasDot = true
				continue
			}
			if dIsAlphaNum(c) || c == '_' || c == '.' || (c > 0x7f && !dIsEOL(c)) {
				lexer.SetResultSymbol(symbols[dTokIntLiteral])
				return dValid(valid, dTokIntLiteral)
			}
			lexer.SetResultSymbol(symbols[dTokFloatLiteral])
			lexer.MarkEnd()
			return dValid(valid, dTokFloatLiteral)

		case '_':
			lexer.Advance(false)
			continue

		case 'e', 'E', 'p', 'P':
			if inExp || isBin {
				return false
			}
			if isHex && (c == 'e' || c == 'E') {
				return false
			}
			if !isHex && (c == 'p' || c == 'P') {
				return false
			}
			lexer.Advance(false)
			c = dNumberLookahead(lexer)
			if c == '+' || c == '-' {
				lexer.Advance(false)
			}
			hasDigit = false
			inExp = true
			continue

		default:
			done = true
		}
	}

	if !hasDigit {
		return false
	}
	return dMatchNumberSuffix(lexer, valid, hasDot || inExp, symbols)
}

func dMatchNumberSuffix(lexer *gotreesitter.ExternalLexer, valid []bool, isFloat bool, symbols *[dTokenCount]gotreesitter.Symbol) bool {
	seenL := false
	seenI := false
	seenU := false
	seenF := false
	tok := 0 // 0=unset, dTokIntLiteral or dTokFloatLiteral
	done := false

	for dNumberLookahead(lexer) != 0 && !done {
		c := dNumberLookahead(lexer)
		switch c {
		case 'u', 'U':
			if seenU || seenI || seenF || isFloat {
				return false
			}
			seenU = true
			tok = dTokIntLiteral
		case 'f', 'F':
			if seenU || seenF || seenI {
				return false
			}
			seenF = true
			tok = dTokFloatLiteral
		case 'i':
			if seenI || seenU {
				return false
			}
			tok = dTokFloatLiteral
			seenI = true
		case 'L':
			if seenL || seenF || seenI {
				return false
			}
			seenL = true
		default:
			done = true
		}
		if !done {
			lexer.Advance(false)
		}
	}

	c := dNumberLookahead(lexer)
	if dIsAlphaNum(c) || (c > 0x7f && !dIsEOL(c)) {
		return false
	}
	if isFloat {
		tok = dTokFloatLiteral
	}
	if dValid(valid, dTokIntLiteral) && tok != dTokFloatLiteral {
		lexer.SetResultSymbol(symbols[dTokIntLiteral])
		lexer.MarkEnd()
		return true
	}
	if dValid(valid, dTokFloatLiteral) && tok != dTokIntLiteral {
		lexer.SetResultSymbol(symbols[dTokFloatLiteral])
		lexer.MarkEnd()
		return true
	}
	return false
}

// tree-sitter-d src/scanner.c:432-473 checks the selected token before
// consuming its last letter and uses the C-locale word boundary.
func dMatchNotInIs(lexer *gotreesitter.ExternalLexer, valid []bool, symbols *[dTokenCount]gotreesitter.Symbol) bool {
	if !dValid(valid, dTokNotIn) && !dValid(valid, dTokNotIs) {
		return false
	}
	// Consume '!'
	lexer.Advance(false)
	// Skip whitespace
	for c := lexer.Lookahead(); c != 0; c = lexer.Lookahead() {
		if !dIsScannerSpace(c) {
			break
		}
		lexer.Advance(false)
	}

	if lexer.Lookahead() != 'i' {
		return false
	}
	lexer.Advance(false)
	var token int
	switch lexer.Lookahead() {
	case 'n':
		token = dTokNotIn
	case 's':
		token = dTokNotIs
	default:
		return false
	}
	if !dValid(valid, token) {
		return false
	}
	lexer.Advance(false)
	// Must not be followed by alphanumeric. Use the C-decoded lookahead:
	// a malformed byte is -1 (TS_DECODE_ERROR), not U+FFFD, so it fails
	// both conditions below, while a valid U+FFFD is > 0x7f and rejected.
	// C/src/scanner.c:466-470; see also dNumberLookahead.
	c := rune(scanmode.CLookahead(lexer))
	if dIsAlphaNum(c) || (c > 0x7f && !dIsEOL(c)) {
		return false
	}
	lexer.MarkEnd()
	lexer.SetResultSymbol(symbols[token])
	return true
}

// tree-sitter-d src/scanner.c:545-566 dispatches on the opener after q",
// and :45-56 (match_string_suffix) consumes at most one c, d or w suffix.
// The opener is the C-decoded lookahead (C/src/scanner.c:551,565): a
// malformed byte is -1, distinct from a genuine U+FFFD.
func dMatchQString(lexer *gotreesitter.ExternalLexer, symbols *[dTokenCount]gotreesitter.Symbol) bool {
	// Consume 'q'
	lexer.Advance(false)
	if lexer.Lookahead() != '"' {
		return false
	}
	lexer.Advance(false)
	switch opener := rune(scanmode.CLookahead(lexer)); opener {
	case '(':
		return dMatchDelimitedString(lexer, '(', ')', symbols)
	case '[':
		return dMatchDelimitedString(lexer, '[', ']', symbols)
	case '{':
		return dMatchDelimitedString(lexer, '{', '}', symbols)
	case '<':
		return dMatchDelimitedString(lexer, '<', '>', symbols)
	default:
		if dIsAlphaNum(opener) || opener == '_' {
			return dMatchHeredocString(lexer, symbols)
		}
		// Non-nesting delimited string: zero nesting opener, actual closer.
		return dMatchDelimitedString(lexer, 0, opener, symbols)
	}
}

// dMatchStringSuffix ports tree-sitter-d src/scanner.c:45-56: consume at
// most one c, d or w suffix, then mark the end regardless.
func dMatchStringSuffix(lexer *gotreesitter.ExternalLexer) {
	c := lexer.Lookahead()
	if c == 'c' || c == 'd' || c == 'w' {
		lexer.Advance(false)
	}
	lexer.MarkEnd()
}

// dMatchDelimitedString ports tree-sitter-d src/scanner.c:58-90.
// nest counts nested paired openers. first defers termination until after
// the first content character, so an empty paired string is rejected. A
// closing candidate not followed by a quote retries without advancing again.
// Delimiter comparisons use the C-decoded lookahead
// (C/src/scanner.c:65,70,75): a malformed byte is -1, not U+FFFD.
func dMatchDelimitedString(lexer *gotreesitter.ExternalLexer, start, end rune, symbols *[dTokenCount]gotreesitter.Symbol) bool {
	nest := 0
	first := true
	lexer.Advance(false) // skip opener
	for c := rune(scanmode.CLookahead(lexer)); c != 0; c = rune(scanmode.CLookahead(lexer)) {
		if c == start && start != 0 {
			nest++
		}
		if c == end {
			if nest > 0 {
				nest--
			} else if !first {
				lexer.Advance(false)
				if rune(scanmode.CLookahead(lexer)) != '"' {
					continue
				}
				lexer.Advance(false)
				lexer.SetResultSymbol(symbols[dTokString])
				dMatchStringSuffix(lexer)
				return true
			}
		}
		first = false
		lexer.Advance(false)
	}
	return false
}

// dMatchHeredocString ports tree-sitter-d src/scanner.c:93-157.
// The fixed-size array mirrors C's identifier buffer: the collection loop
// is bounded by element count (256), not by a byte size, so a long
// delimiter cannot overflow it (CWE-787, C/src/scanner.c:98-102). A
// delimiter still continuing at 256 characters is rejected outright.
func dMatchHeredocString(lexer *gotreesitter.ExternalLexer, symbols *[dTokenCount]gotreesitter.Symbol) bool {
	const dHeredocDelimMax = 256
	var identifier [dHeredocDelimMax + 1]rune // plus the closing quote
	i := 0
	// Get the delimiter. Collection stops at a line ending or at any
	// non-identifier character; C does not require an immediate newline.
	for i < dHeredocDelimMax {
		c := lexer.Lookahead()
		if dIsEOL(c) || !dIsIdentChar(c) {
			break
		}
		identifier[i] = c
		i++
		lexer.Advance(false)
	}
	if i == 0 {
		return false
	}
	c := lexer.Lookahead()
	if i == dHeredocDelimMax && !dIsEOL(c) && dIsIdentChar(c) {
		return false
	}
	identifier[i] = '"'
	i++

	for lexer.Lookahead() != 0 {
		c := lexer.Lookahead()
		for !dIsEOL(c) && c != 0 {
			lexer.Advance(false)
			c = lexer.Lookahead()
		}
		lexer.Advance(false) // advance past the newline

		j := 0
		for j < i {
			c = lexer.Lookahead()
			if c == 0 || c != identifier[j] {
				break
			}
			lexer.Advance(false)
			j++
		}
		// Test the completed match immediately, even when the current
		// lookahead is 0 at EOF (C/src/scanner.c:149-154).
		if j == i {
			dMatchStringSuffix(lexer)
			lexer.SetResultSymbol(symbols[dTokString])
			return true
		}
	}
	return false
}

func dIsIdentChar(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func dIsXDigit(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func dIsAlphaNum(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func dValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }
