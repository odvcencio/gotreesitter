//go:build !grammar_subset || grammar_subset_tsx

package grammarruntime

import gotreesitter "github.com/odvcencio/gotreesitter"

// External token indexes for the tsx grammar.
const (
	tsxTokAutoSemicolon   = 0
	tsxTokTemplateChars   = 1
	tsxTokTernaryQmark    = 2
	tsxTokHtmlComment     = 3
	tsxTokLogicalOr       = 4
	tsxTokEscapeSequence  = 5
	tsxTokRegexPattern    = 6
	tsxTokJsxText         = 7
	tsxTokFuncSigAutoSemi = 8
	tsxTokErrorRecovery   = 9
	tsxTokenCount         = 10
)

// Concrete symbol IDs from the checked-in TSX grammar ExternalSymbols. These
// are DEFAULTS only: the fallback entries in tsxDefaultSymTable, used as-is
// if Scan is ever invoked on a scanner value that was never bound to a
// Language (should not happen in production; see ExternalScannerForLanguage).
// ExternalScannerForLanguage binds the real per-Language symbols
// POSITIONALLY (by external index, via bindExternalScannerSymbolNames), not
// by these absolute IDs, so a grammargen-regenerated tsx blob -- which emits
// the same 10 externals in the same order but under different absolute
// Symbol numbering once the automaton grows or shrinks -- still lexes
// correctly instead of silently mistyping every external scan result. See
// bindExternalScannerSymbolNames for why positional (not absolute-ID or
// by-name) binding is required; the same pattern is used by the
// javascript/typescript/kotlin/python/swift/dart/rust/hcl scanners.
const (
	tsxSymAutoSemicolon   gotreesitter.Symbol = 167
	tsxSymTemplateChars   gotreesitter.Symbol = 168
	tsxSymTernaryQmark    gotreesitter.Symbol = 169
	tsxSymHtmlComment     gotreesitter.Symbol = 170
	tsxSymLogicalOr       gotreesitter.Symbol = 81
	tsxSymEscapeSequence  gotreesitter.Symbol = 109
	tsxSymRegexPattern    gotreesitter.Symbol = 114
	tsxSymJsxText         gotreesitter.Symbol = 171
	tsxSymFuncSigAutoSemi gotreesitter.Symbol = 172
	tsxSymErrorRecovery   gotreesitter.Symbol = 173
)

// tsxDefaultSymTable mirrors the tsxTok* index order above.
var tsxDefaultSymTable = [tsxTokenCount]gotreesitter.Symbol{
	tsxTokAutoSemicolon:   tsxSymAutoSemicolon,
	tsxTokTemplateChars:   tsxSymTemplateChars,
	tsxTokTernaryQmark:    tsxSymTernaryQmark,
	tsxTokHtmlComment:     tsxSymHtmlComment,
	tsxTokLogicalOr:       tsxSymLogicalOr,
	tsxTokEscapeSequence:  tsxSymEscapeSequence,
	tsxTokRegexPattern:    tsxSymRegexPattern,
	tsxTokJsxText:         tsxSymJsxText,
	tsxTokFuncSigAutoSemi: tsxSymFuncSigAutoSemi,
	tsxTokErrorRecovery:   tsxSymErrorRecovery,
}

// tsxExternalScannerSpec records the upstream scanner-source contract for this
// port. Externals lists the tsx grammar's external tokens in declaration
// order (matching the tsxTok* indexes above and the language's
// ExternalSymbols order). ExternalScannerForLanguage binds this scanner's
// token slots to a Language's external symbols positionally through it, the
// same pattern used by the javascript/typescript/kotlin/python/swift/dart/
// rust/hcl scanners. See bindExternalScannerSymbolNames for why positional
// (not absolute-ID or by-name) binding is required. The per-grammar
// scanner.c is a thin shim; common/scanner.h holds the scanner logic.
var tsxExternalScannerSpec = ExternalScannerSpec{
	Language:       "tsx",
	UpstreamRepo:   "https://github.com/tree-sitter/tree-sitter-typescript",
	UpstreamCommit: "75b3874edb2dc714fb1fd77a32013d0f8699989f",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "tsx/src/grammar.json", SHA256: "f98a7830b67be266c9e9effb673a5fc154ad6aa26f87f7c6d4a9191e09d8b357"},
		{Path: "tsx/src/scanner.c", SHA256: "d563cd30b2f39718c9ae4292795c5ce03a2ad01954ba3a86ef84c2781a736673"},
		{Path: "common/scanner.h", SHA256: "da66ef2bd14a3f7ea743e25ba068c6c9aae2c3509db200ff80c4a0e6116e564c"},
	},
	Externals: []string{
		"_automatic_semicolon",
		"_template_chars",
		"_ternary_qmark",
		"html_comment",
		"||",
		"escape_sequence",
		"regex_pattern",
		"jsx_text",
		"_function_signature_automatic_semicolon",
		"__error_recovery",
	},
}

func registerTsxScanner() {
	RegisterExternalScannerSpec(tsxExternalScannerSpec)
}

// TsxExternalScanner handles automatic semicolons, template strings,
// JSX text, ternary question marks, and HTML comments for TSX.
type TsxExternalScanner struct {
	symbols         [tsxTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds this scanner's token slots to lang's
// external symbols positionally (external index i -> scanner token i), so
// Scan resolves result symbols through the bound table instead of the
// hardcoded absolute IDs above. Required whenever the attached Language did
// not come from the exact blob those absolute IDs were pinned against (e.g.
// a grammargen regeneration that shifts the automaton's overall symbol
// numbering) -- see bindExternalScannerSymbolNames.
func (TsxExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := TsxExternalScanner{symbols: tsxDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, tsxExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (TsxExternalScanner) Create() any                           { return nil }
func (TsxExternalScanner) Destroy(payload any)                   {}
func (TsxExternalScanner) Serialize(payload any, buf []byte) int { return 0 }
func (TsxExternalScanner) Deserialize(payload any, buf []byte)   {}
func (TsxExternalScanner) SupportsIncrementalReuse() bool        { return true }

// Scan is stateless and reads source through forward lexer operations. Failed
// probes participate in the same read history as successful tokens.
func (TsxExternalScanner) SupportsLargeStatelessReadDependencies() bool { return true }

// symbolTable returns the per-Language-bound result-symbol table, falling
// back to the pinned defaults when Scan is invoked on an unbound scanner
// value (s.symbols is still its zero value).
func (s TsxExternalScanner) symbolTable() *[tsxTokenCount]gotreesitter.Symbol {
	if s.symbols == ([tsxTokenCount]gotreesitter.Symbol{}) {
		return &tsxDefaultSymTable
	}
	return &s.symbols
}

// remapValidSymbols translates a Language-external-indexed validSymbols
// slice into scanner-token-indexed space via s.externalToToken. When the
// Language's external count and order agree with tsxExternalScannerSpec.Externals (the
// common case), externalToToken is the identity permutation and this is a
// copy; it only diverges when a future grammar version adds, removes, or
// reorders an external token relative to tsxExternalScannerSpec.Externals.
func (s TsxExternalScanner) remapValidSymbols(validSymbols []bool, semanticValid *[tsxTokenCount]bool) []bool {
	if len(s.externalToToken) == 0 {
		return validSymbols
	}
	*semanticValid = [tsxTokenCount]bool{}
	for externalIdx, valid := range validSymbols {
		if !valid || externalIdx >= len(s.externalToToken) {
			continue
		}
		tokenIdx := s.externalToToken[externalIdx]
		if tokenIdx >= 0 && tokenIdx < tsxTokenCount {
			semanticValid[tokenIdx] = true
		}
	}
	return semanticValid[:]
}

func (s TsxExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	var semanticValid [tsxTokenCount]bool
	validSymbols = s.remapValidSymbols(validSymbols, &semanticValid)
	return s.scanC(lexer, validSymbols, s.symbolTable())
}

func tsxScanTemplateChars(lexer *gotreesitter.ExternalLexer, symbols *[tsxTokenCount]gotreesitter.Symbol) bool {
	lexer.SetResultSymbol(symbols[tsxTokTemplateChars])
	hasContent := false
	for {
		lexer.MarkEnd()
		switch lexer.Lookahead() {
		case '`':
			return hasContent
		case 0:
			return false
		case '$':
			lexer.Advance(false)
			if lexer.Lookahead() == '{' {
				return hasContent
			}
			// The '$' was consumed and is not the start of a substitution, so it
			// counts as fragment content. C's scan_template_chars sets
			// has_content = true via the for-loop post-statement on every
			// iteration after the first, so the surviving '$' must mark content.
			hasContent = true
		case '\\':
			return hasContent
		default:
			lexer.Advance(false)
			hasContent = true
		}
	}
}

// tsxScanHTMLCharacterReference reports whether the lexer, positioned at
// '&', is looking at a complete html_character_reference as defined in
// grammargen/tsx_grammar.go:
//
//	&(#([xX][0-9a-fA-F]{1,6}|[0-9]{1,5})|[A-Za-z]{1,30});
//
// It always consumes at least the '&'. Callers that get false must treat
// everything the lexer consumed as literal JSX text: none of it can start
// any other token.
func tsxScanHTMLCharacterReference(lexer *gotreesitter.ExternalLexer) bool {
	lexer.Advance(false) // '&'
	if lexer.Lookahead() == '#' {
		lexer.Advance(false)
		if lexer.Lookahead() == 'x' || lexer.Lookahead() == 'X' {
			lexer.Advance(false)
			n := 0
			for isTsxHexDigit(lexer.Lookahead()) && n < 6 {
				lexer.Advance(false)
				n++
			}
			if n == 0 || lexer.Lookahead() != ';' {
				return false
			}
			lexer.Advance(false)
			return true
		}
		n := 0
		for isTsxASCIIDigit(lexer.Lookahead()) && n < 5 {
			lexer.Advance(false)
			n++
		}
		if n == 0 || lexer.Lookahead() != ';' {
			return false
		}
		lexer.Advance(false)
		return true
	}
	n := 0
	for isTsxASCIILetter(lexer.Lookahead()) && n < 30 {
		lexer.Advance(false)
		n++
	}
	if n == 0 || lexer.Lookahead() != ';' {
		return false
	}
	lexer.Advance(false)
	return true
}

func isTsxASCIIDigit(r rune) bool { return r >= '0' && r <= '9' }

func isTsxASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isTsxHexDigit(r rune) bool {
	return isTsxASCIIDigit(r) || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func tsxValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }
