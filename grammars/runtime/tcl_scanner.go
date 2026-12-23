//go:build !grammar_subset || grammar_subset_tcl

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the tcl grammar.
const (
	tclTokConcat    = 0
	tclTokImmediate = 1
	tclTokenCount   = 2
)

// tclDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped tcl.bin assigns to each external, in tclTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var tclDefaultSymTable = [tclTokenCount]gotreesitter.Symbol{
	67, // _concat
	68, // _immediate
}

// tclExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (tclTok* order).
var tclExternalScannerSpec = ExternalScannerSpec{
	Language:       "tcl",
	UpstreamRepo:   "https://github.com/tree-sitter-grammars/tree-sitter-tcl",
	UpstreamCommit: "8f11ac7206a54ed11210491cee1e0657e2962c47",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "b782cf3ad24196740c8c80b18ddd59ebd7b903dab562e17bceb80f1f344e9c4d"},
		{Path: "src/scanner.c", SHA256: "3481bf00ba93ac1b77a0416ec97fdccfbd2008e0e3fd2f6eacfec827e376ff79"},
	},
	Externals: []string{
		"_concat",
		"_immediate",
	},
}

func registerTclScanner() {
	RegisterExternalScannerSpec(tclExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls).
	scanmode.RegisterScanner(tclExternalScanner{}, nil, func(v any) (any, []byte, bool) {
		s := v.(tclExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(tclExternalScanner), right.(tclExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// tclExternalScanner handles concatenation detection for Tcl.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type tclExternalScanner struct {
	symbols         [tclTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers tcl's external symbols.
func (tclExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := tclExternalScanner{symbols: tclDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, tclExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s tclExternalScanner) symbolTable() *[tclTokenCount]gotreesitter.Symbol {
	if s.symbols == ([tclTokenCount]gotreesitter.Symbol{}) {
		return &tclDefaultSymTable
	}
	return &s.symbols
}

func (tclExternalScanner) Create() any                           { return nil }
func (tclExternalScanner) Destroy(payload any)                   {}
func (tclExternalScanner) Serialize(payload any, buf []byte) int { return 0 }
func (tclExternalScanner) Deserialize(payload any, buf []byte)   {}

// The scanner carries no payload and derives every result from local
// lookahead plus validSymbols, so every incremental boundary is quiescent and
// failed scans cannot mutate persistent state.
func (tclExternalScanner) SupportsIncrementalReuse() bool    { return true }
func (tclExternalScanner) ExternalScannerIsStateless() bool  { return true }
func (tclExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (sc tclExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	validSymbols = validByToken(validSymbols, sc.externalToToken, tclTokenCount)
	syms := sc.symbolTable()

	ch := lexer.Lookahead()

	if tclValid(validSymbols, tclTokImmediate) && !cIsSpace(ch) {
		lexer.SetResultSymbol(syms[tclTokImmediate])
		return false
	}

	if tclValid(validSymbols, tclTokConcat) &&
		!cIsSpace(ch) &&
		ch != ')' && ch != ':' && ch != '}' && ch != ']' {
		lexer.SetResultSymbol(syms[tclTokConcat])
		return true
	}

	return false
}

func tclValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }
