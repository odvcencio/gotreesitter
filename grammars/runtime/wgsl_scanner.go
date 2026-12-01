//go:build !grammar_subset || grammar_subset_wgsl

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the wgsl grammar.
const (
	wgslTokBlockComment = 0
	wgslTokenCount      = 1
)

// wgslDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped wgsl.bin assigns to each external, in wgslTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var wgslDefaultSymTable = [wgslTokenCount]gotreesitter.Symbol{
	135, // block_comment
}

// wgslExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (wgslTok* order).
var wgslExternalScannerSpec = ExternalScannerSpec{
	Language:       "wgsl",
	UpstreamRepo:   "https://github.com/szebniok/tree-sitter-wgsl",
	UpstreamCommit: "40259f3c77ea856841a4e0c4c807705f3e4a2b65",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "d953f97c338e3998c229cc145ac8f4a5d711383416282748fec567073d67aefc"},
		{Path: "src/scanner.c", SHA256: "3abd8bbe927f047de74c1b1016a80dbaaff17d181263eedace58bf4f90a6b7b6"},
	},
	Externals: []string{
		"block_comment",
	},
}

func init() {
	RegisterExternalScannerSpec(wgslExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls,
	// seeds 1 and 2 and hostile=off) with the C-faithful mode on.
	scanmode.RegisterScanner(WgslExternalScanner{}, (*scanmode.Flag)(nil), true, func(v any) (any, []byte, bool) {
		s := v.(WgslExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(WgslExternalScanner), right.(WgslExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// WgslExternalScanner handles nestable /* */ block comments for WGSL.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type WgslExternalScanner struct {
	symbols         [wgslTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers wgsl's external symbols.
func (WgslExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := WgslExternalScanner{symbols: wgslDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, wgslExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s WgslExternalScanner) symbolTable() *[wgslTokenCount]gotreesitter.Symbol {
	if s.symbols == ([wgslTokenCount]gotreesitter.Symbol{}) {
		return &wgslDefaultSymTable
	}
	return &s.symbols
}

func (WgslExternalScanner) Create() any                           { return &scanmode.Flag{} }
func (WgslExternalScanner) Destroy(payload any)                   {}
func (WgslExternalScanner) Serialize(payload any, buf []byte) int { return 0 }
func (WgslExternalScanner) Deserialize(payload any, buf []byte)   {}

// The scanner carries no persistent scanner state (payload carries only the
// C-faithful mode flag) and derives every result from local lookahead plus
// validSymbols, so every incremental boundary is quiescent and failed scans
// cannot mutate persistent state.
func (WgslExternalScanner) SupportsIncrementalReuse() bool    { return true }
func (WgslExternalScanner) ExternalScannerIsStateless() bool  { return true }
func (WgslExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (sc WgslExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [wgslTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < wgslTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	syms := sc.symbolTable()

	if scanmode.Of(payload) {
		return wgslScanPinnedC(lexer, syms[wgslTokBlockComment])
	}

	if !wgslValid(validSymbols, wgslTokBlockComment) {
		return false
	}

	// Mirror C scanner: skip leading whitespace before the comment opener so
	// the external token may be recognized at any position the parser offers
	// it (indented comments, comments following a token + space, a second
	// comment after `/* a */ `, etc.). C advances with skip=true so the
	// skipped whitespace is excluded from the token span.
	for wgslIsSpace(lexer.Lookahead()) {
		lexer.Advance(true)
	}

	if lexer.Lookahead() != '/' {
		return false
	}
	lexer.Advance(false)

	if lexer.Lookahead() != '*' {
		return false
	}
	lexer.Advance(false)

	// Nestable /* */ comment. Byte-faithful port of the C state machine:
	// on '/' followed by '*' the depth increases; on '*' followed by '/' the
	// depth decreases, and reaching depth 0 emits the token. End-of-input
	// before closing returns false (no token) so an unterminated comment is
	// surfaced as an error, exactly as the C scanner does.
	commentDepth := 1
	for {
		ch := lexer.Lookahead()
		switch {
		case ch == '/':
			lexer.Advance(false)
			if lexer.Lookahead() == '*' {
				lexer.Advance(false)
				commentDepth++
			}
		case ch == '*':
			lexer.Advance(false)
			if lexer.Lookahead() == '/' {
				lexer.Advance(false)
				commentDepth--
				if commentDepth == 0 {
					lexer.SetResultSymbol(syms[wgslTokBlockComment])
					return true
				}
			}
		case ch == 0:
			// End of input reached before the comment closed.
			return false
		default:
			lexer.Advance(false)
		}
	}
}

// wgslScanPinnedC ports tree_sitter_wgsl_external_scanner_scan
// (C/src/scanner.c:27-73). C never inspects valid_symbols: it unconditionally
// skips C-locale whitespace (:32-34), matches nestable /* ... */ comments
// (:36-66), and stops at lexer->eof (:67-68) rather than NUL bytes.
func wgslScanPinnedC(lexer *gotreesitter.ExternalLexer, symBlockComment gotreesitter.Symbol) bool {
	for wgslIsSpaceInt32(scanmode.CLookahead(lexer)) { // C/src/scanner.c:32-34
		lexer.Advance(true)
	}

	if scanmode.CLookahead(lexer) != '/' { // C/src/scanner.c:36-38
		return false
	}
	lexer.Advance(false) // C/src/scanner.c:39

	if scanmode.CLookahead(lexer) != '*' { // C/src/scanner.c:41-43
		return false
	}
	lexer.Advance(false) // C/src/scanner.c:44

	commentDepth := uint32(1) // C/src/scanner.c:46
	for {                     // C/src/scanner.c:47
		ch := scanmode.CLookahead(lexer)
		if ch == '/' { // C/src/scanner.c:48
			lexer.Advance(false)
			if scanmode.CLookahead(lexer) == '*' { // C/src/scanner.c:51
				lexer.Advance(false)
				commentDepth++
			}
		} else if ch == '*' { // C/src/scanner.c:55
			lexer.Advance(false)
			if scanmode.CLookahead(lexer) == '/' { // C/src/scanner.c:58
				lexer.Advance(false)
				commentDepth--
				if commentDepth == 0 { // C/src/scanner.c:62
					lexer.SetResultSymbol(symBlockComment)
					return true
				}
			}
		} else if scanmode.AtEOF(lexer) { // C/src/scanner.c:67
			return false
		} else { // C/src/scanner.c:69
			lexer.Advance(false)
		}
	}
}

// wgslIsSpaceInt32 mirrors C-locale iswspace (C/src/scanner.c:32).
func wgslIsSpaceInt32(c int32) bool {
	return c == ' ' || (c >= '\t' && c <= '\r')
}

func wgslValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }

// wgslIsSpace mirrors C's iswspace for the ASCII whitespace the WGSL scanner
// skips before a block comment opener.
func wgslIsSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	default:
		return false
	}
}
