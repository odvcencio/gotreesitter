//go:build !grammar_subset || grammar_subset_typescript

package grammarruntime

import gotreesitter "github.com/odvcencio/gotreesitter"

// External token indexes for the typescript grammar.
const (
	tsTokAutoSemicolon   = 0
	tsTokTemplateChars   = 1
	tsTokTernaryQmark    = 2
	tsTokHtmlComment     = 3
	tsTokLogicalOr       = 4
	tsTokEscapeSequence  = 5
	tsTokRegexPattern    = 6
	tsTokJsxText         = 7
	tsTokFuncSigAutoSemi = 8
	tsTokErrorRecovery   = 9
	tsTokenCount         = 10
)

// Concrete symbol IDs from the checked-in TypeScript grammar ExternalSymbols.
// These are DEFAULTS only: the fallback entries in tsDefaultSymTable, used
// as-is if Scan is ever invoked on a scanner value that was never bound to a
// Language (should not happen in production; see ExternalScannerForLanguage).
// ExternalScannerForLanguage binds the real per-Language symbols
// POSITIONALLY (by external index, via bindExternalScannerSymbolNames), not
// by these absolute IDs, so a grammargen-regenerated typescript blob -- which
// emits the same 10 externals in the same order but under different absolute
// Symbol numbering once the automaton grows or shrinks -- still lexes
// correctly instead of silently mistyping every external scan result. See
// bindExternalScannerSymbolNames for why positional (not absolute-ID or
// by-name) binding is required; the same pattern is used by the
// javascript/kotlin/python/swift/dart/rust/hcl scanners.
const (
	tsSymAutoSemicolon   gotreesitter.Symbol = 161
	tsSymTemplateChars   gotreesitter.Symbol = 162
	tsSymTernaryQmark    gotreesitter.Symbol = 163
	tsSymHtmlComment     gotreesitter.Symbol = 164
	tsSymLogicalOr       gotreesitter.Symbol = 72
	tsSymEscapeSequence  gotreesitter.Symbol = 103
	tsSymRegexPattern    gotreesitter.Symbol = 108
	tsSymJsxText         gotreesitter.Symbol = 165
	tsSymFuncSigAutoSemi gotreesitter.Symbol = 166
	tsSymErrorRecovery   gotreesitter.Symbol = 167
)

// tsDefaultSymTable mirrors the tsTok* index order above.
var tsDefaultSymTable = [tsTokenCount]gotreesitter.Symbol{
	tsTokAutoSemicolon:   tsSymAutoSemicolon,
	tsTokTemplateChars:   tsSymTemplateChars,
	tsTokTernaryQmark:    tsSymTernaryQmark,
	tsTokHtmlComment:     tsSymHtmlComment,
	tsTokLogicalOr:       tsSymLogicalOr,
	tsTokEscapeSequence:  tsSymEscapeSequence,
	tsTokRegexPattern:    tsSymRegexPattern,
	tsTokJsxText:         tsSymJsxText,
	tsTokFuncSigAutoSemi: tsSymFuncSigAutoSemi,
	tsTokErrorRecovery:   tsSymErrorRecovery,
}

// tsExternalScannerSpec records the upstream scanner-source contract for this
// port. Externals lists the typescript grammar's external tokens in
// declaration order (matching the tsTok* indexes above and the language's
// ExternalSymbols order). ExternalScannerForLanguage binds this scanner's
// token slots to a Language's external symbols positionally through it, the
// same pattern used by the javascript/kotlin/python/swift/dart/rust/hcl
// scanners. See bindExternalScannerSymbolNames for why positional (not
// absolute-ID or by-name) binding is required. The per-grammar scanner.c is
// a thin shim; common/scanner.h holds the scanner logic.
var tsExternalScannerSpec = ExternalScannerSpec{
	Language:       "typescript",
	UpstreamRepo:   "https://github.com/tree-sitter/tree-sitter-typescript",
	UpstreamCommit: "75b3874edb2dc714fb1fd77a32013d0f8699989f",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "typescript/src/grammar.json", SHA256: "99dc4b95424dff47c89acb50d5d3f25b081b07eaff43994b7881dccd4186b214"},
		{Path: "typescript/src/scanner.c", SHA256: "9125013b42cb888379d9be909f1d73dfb75a37626c2cdbf4122718a2b431a6d3"},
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

func registerTypescriptScanner() {
	RegisterExternalScannerSpec(tsExternalScannerSpec)
}

// TypeScriptExternalScanner handles automatic semicolons, template strings,
// JSX text, ternary question marks, and HTML comments for TypeScript.
type TypeScriptExternalScanner struct {
	symbols         [tsTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds this scanner's token slots to lang's
// external symbols positionally (external index i -> scanner token i), so
// Scan resolves result symbols through the bound table instead of the
// hardcoded absolute IDs above. Required whenever the attached Language did
// not come from the exact blob those absolute IDs were pinned against (e.g.
// a grammargen regeneration that shifts the automaton's overall symbol
// numbering) -- see bindExternalScannerSymbolNames.
func (TypeScriptExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := TypeScriptExternalScanner{symbols: tsDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, tsExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (TypeScriptExternalScanner) Create() any                           { return nil }
func (TypeScriptExternalScanner) Destroy(payload any)                   {}
func (TypeScriptExternalScanner) Serialize(payload any, buf []byte) int { return 0 }
func (TypeScriptExternalScanner) Deserialize(payload any, buf []byte)   {}
func (TypeScriptExternalScanner) SupportsIncrementalReuse() bool        { return true }

// Scan uses only forward lookahead and the valid-symbol mask. It carries no
// payload, including across failed scans, so every boundary is quiescent.
func (TypeScriptExternalScanner) SupportsStatelessReadDependencies() bool { return true }

// All ASCII digits follow identical branches, including failed speculative scans.
// Grammar bindings change symbols and masks, not character classification.
func (TypeScriptExternalScanner) ExternalScannerASCIIEquivalenceClass(b byte) uint8 {
	if b >= '0' && b <= '9' {
		return 1
	}
	return 0
}

// symbolTable returns the per-Language-bound result-symbol table, falling
// back to the pinned defaults when Scan is invoked on an unbound scanner
// value (s.symbols is still its zero value).
func (s TypeScriptExternalScanner) symbolTable() *[tsTokenCount]gotreesitter.Symbol {
	if s.symbols == ([tsTokenCount]gotreesitter.Symbol{}) {
		return &tsDefaultSymTable
	}
	return &s.symbols
}

// remapValidSymbols translates a Language-external-indexed validSymbols
// slice into scanner-token-indexed space via s.externalToToken. When the
// Language's external count and order agree with tsExternalScannerSpec.Externals (the
// common case), externalToToken is the identity permutation and this is a
// copy; it only diverges when a future grammar version adds, removes, or
// reorders an external token relative to tsExternalScannerSpec.Externals.
func (s TypeScriptExternalScanner) remapValidSymbols(validSymbols []bool, semanticValid *[tsTokenCount]bool) []bool {
	if len(s.externalToToken) == 0 {
		return validSymbols
	}
	*semanticValid = [tsTokenCount]bool{}
	for externalIdx, valid := range validSymbols {
		if !valid || externalIdx >= len(s.externalToToken) {
			continue
		}
		tokenIdx := s.externalToToken[externalIdx]
		if tokenIdx >= 0 && tokenIdx < tsTokenCount {
			semanticValid[tokenIdx] = true
		}
	}
	return semanticValid[:]
}

func (s TypeScriptExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	var semanticValid [tsTokenCount]bool
	validSymbols = s.remapValidSymbols(validSymbols, &semanticValid)
	return s.scanC(lexer, validSymbols, s.symbolTable())
}

func tsScanTemplateChars(lexer *gotreesitter.ExternalLexer, symbols *[tsTokenCount]gotreesitter.Symbol) bool {
	lexer.SetResultSymbol(symbols[tsTokTemplateChars])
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

func tsValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }
