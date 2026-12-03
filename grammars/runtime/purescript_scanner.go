//go:build !grammar_subset || grammar_subset_purescript

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the PureScript grammar.
// Must match the order of external symbols in the generated PureScript grammar.
const (
	psTokSemicolon = 0  // _layout_semicolon
	psTokStart     = 1  // _layout_start
	psTokEnd       = 2  // _layout_end
	psTokDot       = 3  // _dot
	psTokWhere     = 4  // where
	psTokTyconsym  = 5  // type_operator
	psTokComment   = 6  // comment
	psTokComma     = 7  // comma
	psTokAtsign    = 8  // @
	psTokEquals    = 9  // =
	psTokBar       = 10 // |
	psTokIn        = 11 // in
	psTokIndent    = 12 // _token1 (dummy indent symbol)
	psTokEmpty     = 13 // empty_file
	psTokFail      = 14 // internal failure sentinel (not a real token)

	// psTokenCount is the number of externals bound from the blob; psTokFail
	// is scanner-internal and has no external symbol.
	psTokenCount = 14
)

// psDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped purescript.bin assigns to each external, in external index
// order. It exists only as a pre-bind fallback (and as an independent value
// to compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var psDefaultSymTable = [psTokenCount]gotreesitter.Symbol{
	72, // _layout_semicolon
	73, // _layout_start
	74, // _layout_end
	75, // _dot
	76, // where
	77, // _tyconsym
	78, // comment
	79, // comma
	33, // @
	32, // =
	28, // |
	51, // in
	71, // \n
	80, // empty_file
}

// psExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i.
var psExternalScannerSpec = ExternalScannerSpec{
	Language:       "purescript",
	UpstreamRepo:   "https://github.com/postsolar/tree-sitter-purescript",
	UpstreamCommit: "f541f95ffd6852fbbe88636317c613285bc105af",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "26dc238d878f516ea53376ec6e9a0c0ab87d63dd268a68acf293d941b3bfabe2"},
		{Path: "src/scanner.c", SHA256: "819914162317e5714253296f4dae278240d570b2ba39ef687a154277c5baea47"},
	},
	Externals: []string{
		"_layout_semicolon",
		"_layout_start",
		"_layout_end",
		"_dot",
		"where",
		"_tyconsym",
		"comment",
		"comma",
		"@",
		"=",
		"|",
		"in",
		"\\n",
		"empty_file",
	},
}

func registerPurescriptScanner() {
	RegisterExternalScannerSpec(psExternalScannerSpec)
	scanmode.RegisterScanner(PurescriptExternalScanner{}, (*psScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(PurescriptExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(PurescriptExternalScanner), right.(PurescriptExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// psScannerState holds the indent stack for the PureScript external scanner.
// The stack tracks layout indentation levels. Each entry is a column number (uint16).
type psScannerState struct {
	indents              []uint16
	checkpointIncomplete bool
}

// CheckpointIncomplete reports whether the last exact Serialize call had to
// drop the indent stack because it exceeded the 1024-byte tree-sitter limit.
func (s *psScannerState) CheckpointIncomplete() bool {
	return s != nil && s.checkpointIncomplete
}

// psResult is a scanner result analogous to the C scanner's Result struct.
// finished=true means the scanner has made a decision.
// sym=psTokFail means failure; any other sym means success with that token.
type psResult struct {
	sym      int
	finished bool
}

var psResCont = psResult{sym: psTokFail, finished: false}
var psResFail = psResult{sym: psTokFail, finished: true}

func psResFinish(sym int) psResult {
	return psResult{sym: sym, finished: true}
}

// PurescriptExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-purescript.
//
// This is a Go port of the C external scanner from tree-sitter-purescript
// (https://github.com/purerl/tree-sitter-purescript). The scanner handles
// layout-sensitive indentation for PureScript's offside rule, tracking an
// indent stack and emitting layout tokens (semicolons, starts, ends), as
// well as qualified module dots, comments, and various keyword tokens.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still emitted a stale hardcoded ID would
// silently produce the wrong (but still structurally valid) node type
// instead of failing loudly.
type PurescriptExternalScanner struct {
	symbols         [psTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers purescript's external symbols.
func (PurescriptExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := PurescriptExternalScanner{symbols: psDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, psExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s PurescriptExternalScanner) symbolTable() *[psTokenCount]gotreesitter.Symbol {
	if s.symbols == ([psTokenCount]gotreesitter.Symbol{}) {
		return &psDefaultSymTable
	}
	return &s.symbols
}

func (PurescriptExternalScanner) Create() any {
	return &psScannerState{}
}

func (PurescriptExternalScanner) Destroy(payload any) {}

func (PurescriptExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*psScannerState)
	n, ok := psSerializeExact(s.indents, buf)
	s.checkpointIncomplete = !ok
	return n
}

func (PurescriptExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*psScannerState)
	s.checkpointIncomplete = false
	s.indents = psDeserializeExact(s.indents, buf)
}

func (sc PurescriptExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [psTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < psTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	s := payload.(*psScannerState)
	return psScanExact(&s.indents, lexer, validSymbols, sc.symbolTable())
}
