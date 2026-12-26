//go:build !grammar_subset || grammar_subset_nushell

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the nushell grammar. This is the external
// index (the position of the token in the grammar's `externals: [...]`
// list), which is exactly what tree-sitter's `valid_symbols` array and
// C's result_symbol enum are indexed by. The external index is stable
// across a blob regen as long as the externals list itself does not
// reorder; concrete numeric gotreesitter.Symbol IDs are NOT stable (they
// shift whenever the grammar's total symbol count changes), so this
// scanner never hardcodes them -- see nushellDefaultSymTable below.
const (
	nushellTokRawStringBegin   = 0
	nushellTokRawStringContent = 1
	nushellTokRawStringEnd     = 2
	nushellTokenCount          = 3
)

// nushellDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped nushell.bin assigns to each external, in nushellTok*
// order. It exists only as a pre-bind fallback (and as an independent
// value to compare a real bind against in tests); ExternalScannerForLanguage
// below overwrites it with values read from the actual loaded Language at
// bind time, which is what the scanner must do to survive a future blob
// regen that renumbers absolute symbol IDs without touching the externals
// list order.
var nushellDefaultSymTable = [nushellTokenCount]gotreesitter.Symbol{
	269, // raw_string_begin
	270, // raw_string_content, displays as "string_content"
	271, // raw_string_end
}

// nushellExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (nushellTok* order).
var nushellExternalScannerSpec = ExternalScannerSpec{
	Language:       "nushell",
	UpstreamRepo:   "https://github.com/nushell/tree-sitter-nu",
	UpstreamCommit: "bb3f533e5792260291945e1f329e1f0a779def6e",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "403c490bb985fc6b0b771d5c033a3b2ed89e64e88b39887cd1485c51000531cd"},
		{Path: "src/scanner.c", SHA256: "a010ea852dbea82325d84d9d0b29e815c1226df1732badaea30c007cd3742da8"},
	},
	Externals: []string{
		"raw_string_begin",
		"raw_string_content",
		"raw_string_end",
	},
}

func registerNushellScanner() {
	RegisterExternalScannerSpec(nushellExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls).
	scanmode.RegisterScanner(nushellExternalScanner{}, (*nushellScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(nushellExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(nushellExternalScanner), right.(nushellExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// nushellScannerState holds the raw string hash level.
type nushellScannerState struct {
	level uint8
}

// nushellExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-nu.
//
// This is a Go port of the C external scanner from tree-sitter-nu
// (https://github.com/nushell/tree-sitter-nu). The scanner handles:
//   - raw_string_begin: r#'  (with variable # count)
//   - string_content: content between raw string delimiters
//   - raw_string_end: '#  closing delimiter
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type nushellExternalScanner struct {
	symbols         [nushellTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers nushell's external symbols.
func (nushellExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := nushellExternalScanner{symbols: nushellDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, nushellExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s nushellExternalScanner) symbolTable() *[nushellTokenCount]gotreesitter.Symbol {
	if s.symbols == ([nushellTokenCount]gotreesitter.Symbol{}) {
		return &nushellDefaultSymTable
	}
	return &s.symbols
}

func (nushellExternalScanner) Create() any {
	return &nushellScannerState{level: 0}
}

func (nushellExternalScanner) Destroy(payload any) {}

func (nushellExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*nushellScannerState)
	if len(buf) >= 1 {
		buf[0] = s.level
		return 1
	}
	return 0
}

func (nushellExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*nushellScannerState)
	s.level = 0
	if len(buf) == 1 {
		s.level = buf[0]
	}
}

// PreservesStateOnScanFailure is true because level is only written immediately
// before returning true in raw_string_begin and raw_string_end.
func (nushellExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (sc nushellExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	validSymbols = validByToken(validSymbols, sc.externalToToken, nushellTokenCount)
	syms := sc.symbolTable()

	s := payload.(*nushellScannerState)

	// scanner.c:116-118 returns when valid_symbols[ERROR_SENTINEL] is set. The grammar has only three
	// external tokens, so C reads the first entry of the next row there. That entry is set only
	// behind the row of error recovery, in which all three tokens are valid.
	if nushellValid(validSymbols, nushellTokRawStringBegin) && nushellValid(validSymbols, nushellTokRawStringContent) &&
		nushellValid(validSymbols, nushellTokRawStringEnd) {
		return false
	}

	// RAW_STRING_BEGIN: r#+'
	if nushellValid(validSymbols, nushellTokRawStringBegin) && s.level == 0 {
		// Skip whitespace
		for cIsSpace(lexer.Lookahead()) && !lexer.EOF() {
			lexer.Advance(true)
		}

		if lexer.Lookahead() != 'r' {
			return false
		}
		lexer.Advance(false)

		var level uint8
		for lexer.Lookahead() == '#' && !lexer.EOF() {
			lexer.Advance(false)
			level++
		}

		if lexer.Lookahead() == '\'' {
			lexer.Advance(false)
			s.level = level
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[nushellTokRawStringBegin])
			return true
		}
		return false
	}

	// RAW_STRING_CONTENT: everything up to the closing '#+
	if nushellValid(validSymbols, nushellTokRawStringContent) && s.level != 0 {
		for !lexer.EOF() {
			lexer.MarkEnd()
			lexer.Advance(false)
			// Count consecutive '#' after current char
			var hashCount uint8
			for lexer.Lookahead() == '#' && !lexer.EOF() {
				lexer.Advance(false)
				hashCount++
			}
			if hashCount == s.level {
				lexer.SetResultSymbol(syms[nushellTokRawStringContent])
				return true
			}
		}
		return false
	}

	// RAW_STRING_END: '#+  (closing delimiter)
	if nushellValid(validSymbols, nushellTokRawStringEnd) && s.level != 0 && lexer.Lookahead() == '\'' {
		lexer.Advance(false) // consume '
		remaining := s.level
		for remaining > 0 {
			lexer.Advance(false) // consume #
			remaining--
		}
		s.level = 0
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[nushellTokRawStringEnd])
		return true
	}

	return false
}

func nushellValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}
