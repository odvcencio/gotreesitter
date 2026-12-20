//go:build !grammar_subset || grammar_subset_pug

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the pug grammar. This is the external
// index (the position of the token in the grammar's `externals: [...]`
// list), which is exactly what tree-sitter's `valid_symbols` array and
// C's result_symbol enum are indexed by. The external index is stable
// across a blob regen as long as the externals list itself does not
// reorder; concrete numeric gotreesitter.Symbol IDs are NOT stable (they
// shift whenever the grammar's total symbol count changes), so this
// scanner never hardcodes them -- see pugDefaultSymTable below.
const (
	pugTokNewline = 0
	pugTokIndent  = 1
	pugTokDedent  = 2
	pugTokenCount = 3
)

// pugDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped pug.bin assigns to each external, in pugTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var pugDefaultSymTable = [pugTokenCount]gotreesitter.Symbol{
	78, // _newline
	79, // _indent
	80, // _dedent
}

// pugExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (pugTok* order).
var pugExternalScannerSpec = ExternalScannerSpec{
	Language:       "pug",
	UpstreamRepo:   "https://github.com/zealot128/tree-sitter-pug",
	UpstreamCommit: "13e9195370172c86a8b88184cc358b23b677cc46",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "a9659eb4b4897de58691cb0da1b758cdd48408e23d9352aa712f295676ca1b57"},
		{Path: "src/scanner.c", SHA256: "88f11aa66335973f7fc8ac293048b72fcc893d752acc18d7a1145ab422af9716"},
	},
	Externals: []string{
		"_newline",
		"_indent",
		"_dedent",
	},
}

func registerPugScanner() {
	RegisterExternalScannerSpec(pugExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls).
	scanmode.RegisterScanner(PugExternalScanner{}, (*pugState)(nil), func(v any) (any, []byte, bool) {
		s := v.(PugExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(PugExternalScanner), right.(PugExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// pugState tracks indent stack for Pug parsing.
type pugState struct {
	indents                 []uint16
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the pinned C serialization limit or output buffer.
func (s *pugState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// PugExternalScanner handles newline/indent/dedent for Pug templates.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type PugExternalScanner struct {
	symbols         [pugTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers pug's external symbols.
func (PugExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := PugExternalScanner{symbols: pugDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, pugExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s PugExternalScanner) symbolTable() *[pugTokenCount]gotreesitter.Symbol {
	if s.symbols == ([pugTokenCount]gotreesitter.Symbol{}) {
		return &pugDefaultSymTable
	}
	return &s.symbols
}

func (PugExternalScanner) Create() any {
	return &pugState{indents: []uint16{0}}
}

func (PugExternalScanner) Destroy(payload any) {}

// Serialize mirrors tree-sitter-pug src/scanner.c:61-74, capping serialized
// indent bytes at TREE_SITTER_SERIALIZATION_BUFFER_SIZE (1024).
func (PugExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*pugState)
	s.serializationIncomplete = false
	limit := len(buf)
	if limit > 1024 {
		limit = 1024
	}
	if len(s.indents) > 1 && len(s.indents)-1 > limit {
		s.serializationIncomplete = true
	}
	n := 0
	for i := 1; i < len(s.indents) && n < limit; i++ {
		if s.indents[i] > 0xFF {
			s.serializationIncomplete = true
		}
		buf[n] = byte(s.indents[i])
		n++
	}
	return n
}

// Deserialize mirrors tree-sitter-pug src/scanner.c:76-89.
func (PugExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*pugState)
	s.serializationIncomplete = false
	s.indents = s.indents[:0]
	s.indents = append(s.indents, 0)
	for i := 0; i < len(buf); i++ {
		s.indents = append(s.indents, uint16(buf[i]))
	}
}

// Scan mirrors tree-sitter-pug src/scanner.c:98-143.
func (sc PugExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [pugTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < pugTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	syms := sc.symbolTable()

	s := payload.(*pugState)

	// src/scanner.c:101-108: NEWLINE skips '\n' without calling mark_end.
	if lexer.Lookahead() == '\n' {
		if pugValid(validSymbols, pugTokNewline) {
			lexer.Advance(true)
			lexer.SetResultSymbol(syms[pugTokNewline])
			return true
		}
		return false
	}

	// src/scanner.c:110-140: INDENT/DEDENT only at column 0 with non-zero lookahead.
	if lexer.Lookahead() != 0 && lexer.Column() == 0 {
		indentLen := uint32(0)

		// Indent tokens are zero width (src/scanner.c:114).
		lexer.MarkEnd()

		for {
			if lexer.Lookahead() == ' ' {
				indentLen++
				lexer.Advance(true)
			} else if lexer.Lookahead() == '\t' {
				indentLen += 8
				lexer.Advance(true)
			} else {
				break
			}
		}

		back := uint32(0)
		if len(s.indents) > 0 {
			back = uint32(s.indents[len(s.indents)-1])
		}
		if indentLen > back && pugValid(validSymbols, pugTokIndent) {
			s.indents = append(s.indents, uint16(indentLen))
			lexer.SetResultSymbol(syms[pugTokIndent])
			return true
		}
		if indentLen < back && pugValid(validSymbols, pugTokDedent) {
			s.indents = s.indents[:len(s.indents)-1]
			lexer.SetResultSymbol(syms[pugTokDedent])
			return true
		}
	}

	return false
}

func pugValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }
