//go:build !grammar_subset || grammar_subset_wolfram

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the wolfram grammar.
const (
	wolframTokComment = 0
	wolframTokenCount = 1
)

// wolframDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped wolfram.bin assigns to each external, in wolframTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var wolframDefaultSymTable = [wolframTokenCount]gotreesitter.Symbol{
	68, // comment
}

// wolframExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (wolframTok* order).
var wolframExternalScannerSpec = ExternalScannerSpec{
	Language:       "wolfram",
	UpstreamRepo:   "https://github.com/bostick/tree-sitter-wolfram",
	UpstreamCommit: "63ebdac6f040d9082d3d8fa88be96ce24549adc5",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "4f016cba1e48033a7254875584ee1277c58bd70d16d754f74b5150d576f7836e"},
		{Path: "src/scanner.cc", SHA256: "2f4c4a75382ca4629ba781691fc639a9bde4fafdb7f8989c23cbb4de3ec7bfa1"},
	},
	Externals: []string{
		"comment",
	},
}

func registerWolframScanner() {
	RegisterExternalScannerSpec(wolframExternalScannerSpec)
	// Checked against the pinned C++ scanner (cgo_harness scandiff); stateless, no mode.
	scanmode.RegisterScanner(WolframExternalScanner{}, nil, func(v any) (any, []byte, bool) {
		s := v.(WolframExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(WolframExternalScanner), right.(WolframExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// WolframExternalScanner handles nestable (* *) comments for Wolfram/Mathematica.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type WolframExternalScanner struct {
	symbols         [wolframTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers wolfram's external symbols.
func (WolframExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := WolframExternalScanner{symbols: wolframDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, wolframExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s WolframExternalScanner) symbolTable() *[wolframTokenCount]gotreesitter.Symbol {
	if s.symbols == ([wolframTokenCount]gotreesitter.Symbol{}) {
		return &wolframDefaultSymTable
	}
	return &s.symbols
}

func (WolframExternalScanner) Create() any                           { return nil }
func (WolframExternalScanner) Destroy(payload any)                   {}
func (WolframExternalScanner) Serialize(payload any, buf []byte) int { return 0 }
func (WolframExternalScanner) Deserialize(payload any, buf []byte)   {}

// Scan ports Scanner::scan and Scanner::scan_comment (C/src/scanner.cc:21-98).
func (sc WolframExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, _ []bool) bool {
	syms := sc.symbolTable()

	// C/src/scanner.cc:77-79 skips C-locale iswspace and ignores valid_symbols.
	for wolframIsSpace(lexer.Lookahead()) {
		lexer.Advance(true)
	}
	if lexer.Lookahead() != '(' {
		return false
	}
	lexer.Advance(false)
	if lexer.Lookahead() != '*' {
		return false
	}
	lexer.Advance(false)

	// C/src/scanner.cc:21-73: scan nested (* ... *) until depth reaches 0.
	// Note: case '(' increments depth when lookahead is '*' without advancing
	// past '*', and case '*' only advances past ')' when depth reaches 0.
	depth := 1
	for !lexer.EOF() {
		switch lexer.Lookahead() {
		case '*':
			lexer.Advance(false)
			if lexer.Lookahead() == ')' {
				depth--
				if depth == 0 {
					lexer.SetResultSymbol(syms[wolframTokComment])
					lexer.Advance(false)
					lexer.MarkEnd()
					return true
				}
			}
		case '(':
			lexer.Advance(false)
			if lexer.Lookahead() == '*' {
				depth++
			}
		default:
			lexer.Advance(false)
		}
	}
	return false
}

// wolframIsSpace mirrors C-locale iswspace (C/src/scanner.cc:77).
func wolframIsSpace(ch rune) bool {
	return ch == ' ' || (ch >= '\t' && ch <= '\r')
}
