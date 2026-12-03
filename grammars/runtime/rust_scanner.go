//go:build !grammar_subset || grammar_subset_rust

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the rust grammar.
// NOTE: index 1 (string_close) was introduced in tree-sitter-rust 0.24.2
// (upstream commit b3e615d) as part of string literal error-recovery fix.
const (
	rustTokStringContent       = 0  // "string_content"
	rustTokStringClose         = 1  // "string_close" (closing `"` of string literal)
	rustTokRawStringStart      = 2  // "_raw_string_literal_start"
	rustTokRawStringContent    = 3  // "string_content" (raw variant)
	rustTokRawStringEnd        = 4  // "_raw_string_literal_end"
	rustTokFloatLiteral        = 5  // "float_literal"
	rustTokOuterDocMarker      = 6  // "outer_doc_comment_marker"
	rustTokInnerDocMarker      = 7  // "inner_doc_comment_marker"
	rustTokBlockCommentContent = 8  // "_block_comment_content"
	rustTokDocComment          = 9  // "doc_comment"
	rustTokErrorSentinel       = 10 // "_error_sentinel"
)

// Concrete symbol IDs from the generated rust grammar ExternalSymbols.
// (Symbol 147 = string_close alias `"`, inserted between string_content and
// _raw_string_literal_start; all downstream symbols shift by +1.)
const (
	rustSymStringContent       gotreesitter.Symbol = 146
	rustSymStringClose         gotreesitter.Symbol = 147
	rustSymRawStringStart      gotreesitter.Symbol = 148
	rustSymRawStringContent    gotreesitter.Symbol = 149
	rustSymRawStringEnd        gotreesitter.Symbol = 150
	rustSymFloatLiteral        gotreesitter.Symbol = 151
	rustSymOuterDocMarker      gotreesitter.Symbol = 152
	rustSymInnerDocMarker      gotreesitter.Symbol = 153
	rustSymBlockCommentContent gotreesitter.Symbol = 154
	rustSymDocComment          gotreesitter.Symbol = 155
	rustSymErrorSentinel       gotreesitter.Symbol = 156
)

const rustTokenCount = rustTokErrorSentinel + 1

var rustDefaultSymTable = [rustTokenCount]gotreesitter.Symbol{
	rustTokStringContent:       rustSymStringContent,
	rustTokStringClose:         rustSymStringClose,
	rustTokRawStringStart:      rustSymRawStringStart,
	rustTokRawStringContent:    rustSymRawStringContent,
	rustTokRawStringEnd:        rustSymRawStringEnd,
	rustTokFloatLiteral:        rustSymFloatLiteral,
	rustTokOuterDocMarker:      rustSymOuterDocMarker,
	rustTokInnerDocMarker:      rustSymInnerDocMarker,
	rustTokBlockCommentContent: rustSymBlockCommentContent,
	rustTokDocComment:          rustSymDocComment,
	rustTokErrorSentinel:       rustSymErrorSentinel,
}

// rustExternalScannerSpec records the upstream scanner-source contract for
// this port. Externals uses the rule names from grammar.json, in order. The
// blob shows display names for some of them (such as `"`), so binding logs
// drift for those; the positional binding is unaffected.
var rustExternalScannerSpec = ExternalScannerSpec{
	Language:       "rust",
	UpstreamRepo:   "https://github.com/tree-sitter/tree-sitter-rust",
	UpstreamCommit: "77a3747266f4d621d0757825e6b11edcbf991ca5",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "b0f58f41f5461fa141bb98d81fe8abece3056cff979c4068a2e6cddee5aa0663"},
		{Path: "src/scanner.c", SHA256: "9609a2f92dbb7c32bc056fd8fb94e5478428f04496696aa08b048a9b66caf283"},
	},
	Externals: []string{
		"string_content",
		"string_close",
		"_raw_string_literal_start",
		"raw_string_literal_content",
		"_raw_string_literal_end",
		"float_literal",
		"_outer_block_doc_comment_marker",
		"_inner_block_doc_comment_marker",
		"_block_comment_content",
		"_line_doc_content",
		"_error_sentinel",
	},
}

func registerRustScanner() {
	RegisterExternalScannerSpec(rustExternalScannerSpec)
	scanmode.RegisterScanner(RustExternalScanner{}, (*rustScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(RustExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(RustExternalScanner), right.(RustExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// rustScannerState holds the opening hash count for raw string literals.
type rustScannerState struct {
	openingHashCount uint8
}

// RustExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-rust.
//
// This is a Go port of the C external scanner from tree-sitter/tree-sitter-rust.
// The scanner handles 10 external tokens:
//   - String content (regular string escape sequences)
//   - Raw string literals (r#"..."# with hash counting for start/content/end)
//   - Float literals (disambiguation from integer + method call)
//   - Block comment content (nested /* */ comments)
//   - Doc comments (/// and //!)
//   - Outer/inner doc comment markers
//   - Error sentinel for error recovery detection
type RustExternalScanner struct {
	symbols         [rustTokenCount]gotreesitter.Symbol
	externalToToken []int
}

func (RustExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := RustExternalScanner{symbols: rustDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, rustExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s RustExternalScanner) symbolTable() *[rustTokenCount]gotreesitter.Symbol {
	if s.symbols == ([rustTokenCount]gotreesitter.Symbol{}) {
		return &rustDefaultSymTable
	}
	return &s.symbols
}

func (s RustExternalScanner) remapValidSymbols(validSymbols []bool, semanticValid *[rustTokenCount]bool) []bool {
	if len(s.externalToToken) == 0 {
		return validSymbols
	}
	*semanticValid = [rustTokenCount]bool{}
	for externalIdx, valid := range validSymbols {
		if !valid || externalIdx >= len(s.externalToToken) {
			continue
		}
		tokenIdx := s.externalToToken[externalIdx]
		if tokenIdx >= 0 && tokenIdx < rustTokenCount {
			semanticValid[tokenIdx] = true
		}
	}
	return semanticValid[:]
}

func (RustExternalScanner) Create() any {
	return &rustScannerState{}
}

func (RustExternalScanner) Destroy(payload any) {}

func (RustExternalScanner) Serialize(payload any, buf []byte) int {
	state := payload.(*rustScannerState)
	if len(buf) < 1 {
		return 0
	}
	buf[0] = state.openingHashCount
	return 1
}

func (RustExternalScanner) Deserialize(payload any, buf []byte) {
	state := payload.(*rustScannerState)
	state.openingHashCount = 0
	if len(buf) == 1 {
		state.openingHashCount = buf[0]
	}
}

// SupportsIncrementalReuse reports that the Rust scanner can restore its
// complete serialized state at a reused subtree boundary.
func (RustExternalScanner) SupportsIncrementalReuse() bool { return true }

// UsesExternalScannerCheckpoints requires reuse to authenticate the raw-string
// hash count before it resumes scanning after a reused subtree.
func (RustExternalScanner) UsesExternalScannerCheckpoints() bool { return true }

func (scanner RustExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	return scanner.scanC(payload, lexer, validSymbols)
}

// blockCommentState tracks the state machine for nested block comment parsing.
type blockCommentState int

const (
	bcLeftForwardSlash blockCommentState = iota
	bcLeftAsterisk
	bcContinuing
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func rustValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}
