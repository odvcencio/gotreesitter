//go:build !grammar_subset || grammar_subset_foam

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the foam grammar. This is the external index
// (the position of the token in the grammar's `externals: [...]` list),
// which is exactly what tree-sitter's `valid_symbols` array and C's
// result_symbol enum are indexed by. The external index is stable across a
// blob regen as long as the externals list itself does not reorder;
// concrete numeric gotreesitter.Symbol IDs are NOT stable (they shift
// whenever the grammar's total symbol count changes), so this scanner
// never hardcodes them -- see foamDefaultSymTable below.
const (
	foamTokIdentifier = 0 // "identifier"
	foamTokBoolean    = 1 // "boolean"
	foamTokEOF        = 2 // "_eof"
	foamTokenCount    = 3
)

// foamDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped foam.bin assigns to each external, in foamTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var foamDefaultSymTable = [foamTokenCount]gotreesitter.Symbol{
	35, // identifier
	36, // boolean
	37, // _eof
}

// foamExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (foamTok* order).
var foamExternalScannerSpec = ExternalScannerSpec{
	Language:       "foam",
	UpstreamRepo:   "https://github.com/FoamScience/tree-sitter-foam",
	UpstreamCommit: "472c24f11a547820327fb1be565bcfff98ea96a4",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "553538422e6f0d33c69b695fd4322ad6d51f134206aca6ef5b5bdd92252dce5d"},
		{Path: "src/scanner.c", SHA256: "71ebd7e89f57905784e2d0f0a8f179aadb3c66eea9d923b83eef059ae2ae1223"},
	},
	Externals: []string{
		"identifier",
		"boolean",
		"_eof",
	},
}

func init() {
	RegisterExternalScannerSpec(foamExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls); no mode.
	scanmode.RegisterScanner(FoamExternalScanner{}, nil, false, func(v any) (any, []byte, bool) {
		s := v.(FoamExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(FoamExternalScanner), right.(FoamExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// FoamExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-foam.
//
// This is a Go port of the C external scanner from tree-sitter-foam
// (https://github.com/FoamScience/tree-sitter-foam). The scanner handles:
//   - identifier: OpenFOAM identifiers (keyword names, paths, etc.)
//   - boolean: "on", "off", "true", "false"
//   - _eof: end-of-file marker
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type FoamExternalScanner struct {
	symbols         [foamTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers foam's external symbols.
func (FoamExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := FoamExternalScanner{symbols: foamDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, foamExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s FoamExternalScanner) symbolTable() *[foamTokenCount]gotreesitter.Symbol {
	if s.symbols == ([foamTokenCount]gotreesitter.Symbol{}) {
		return &foamDefaultSymTable
	}
	return &s.symbols
}

func (FoamExternalScanner) Create() any                           { return nil }
func (FoamExternalScanner) Destroy(payload any)                   {}
func (FoamExternalScanner) Serialize(payload any, buf []byte) int { return 0 }
func (FoamExternalScanner) Deserialize(payload any, buf []byte)   {}
func (FoamExternalScanner) SupportsIncrementalReuse() bool        { return true }
func (FoamExternalScanner) ExternalScannerIsStateless() bool      { return true }
func (FoamExternalScanner) PreservesStateOnScanFailure() bool     { return true }

// Scan ports tree_sitter_foam_external_scanner_scan (C/src/scanner.c:64-125).
func (sc FoamExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [foamTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < foamTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	syms := sc.symbolTable()

	// C/src/scanner.c:69-71: skip C-locale whitespace while not NUL.
	for cIsSpace(lexer.Lookahead()) && lexer.Lookahead() != 0 {
		lexer.Advance(true)
	}

	// C/src/scanner.c:73-79: identifier start or EOF (EOF emits END_OF_FILE
	// unconditionally without checking valid_symbols or calling mark_end).
	ch := lexer.Lookahead()
	if !cIsAlpha(ch) && ch != '_' {
		if scanmode.AtEOF(lexer) {
			lexer.SetResultSymbol(syms[foamTokEOF])
			return true
		}
		return false
	}

	// C/src/scanner.c:81-118: scan identifier/boolean.
	var currentIdent [6]byte
	nestingLevel := int32(0)
	currentIdent[0] = byte(ch)
	lexer.Advance(false)

	idx := 1
	for {
		if scanmode.AtEOF(lexer) {
			break
		}
		ch = lexer.Lookahead()

		// C/src/scanner.c:93-96: stop on non-identifier char at nesting level 0.
		if isFoamNonIdentChar(ch) && nestingLevel == 0 {
			lexer.MarkEnd()
			break
		}
		// C/src/scanner.c:97-105: track balanced parens; stop on unmatched ')'.
		if ch == '(' {
			nestingLevel++
		} else if ch == ')' {
			nestingLevel--
			if nestingLevel == -1 {
				lexer.MarkEnd()
				break
			}
		}

		// C/src/scanner.c:107-116: append low byte up to 5 bytes and check
		// strcmp against boolean_values; matches immediately without checking
		// following bytes or valid_symbols[BOOLEAN].
		if idx < 5 {
			currentIdent[idx] = byte(ch)
			idx++
			if foamMatchesCStringBoolean(currentIdent[:]) {
				lexer.Advance(false)
				lexer.SetResultSymbol(syms[foamTokBoolean])
				return true
			}
		}

		lexer.Advance(false)
	}

	// C/src/scanner.c:120-124.
	if foamValid(validSymbols, foamTokIdentifier) {
		lexer.SetResultSymbol(syms[foamTokIdentifier])
		return true
	}

	return false
}

// foamValid checks if the external token at the given index is valid.
func foamValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}

// isFoamNonIdentChar returns true for characters that cannot appear in a foam
// identifier (matching C/src/scanner.c:34-56 non_identifier_char).
func isFoamNonIdentChar(ch rune) bool {
	switch ch {
	case '"', '\'', ';', '$', '#', ' ',
		'{', '}', '[', ']',
		'\t', '\n', '\r', '\f', '\x0b', 0:
		return true
	}
	return false
}

// foamMatchesCStringBoolean matches C's strcmp(current_ident, boolean_values[j]) == 0
// (C/src/scanner.c:110), stopping at the first NUL byte in buf.
func foamMatchesCStringBoolean(buf []byte) bool {
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	switch string(buf[:n]) {
	case "on", "off", "true", "false":
		return true
	default:
		return false
	}
}
