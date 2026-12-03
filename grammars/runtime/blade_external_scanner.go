//go:build !grammar_subset || grammar_subset_blade

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the Blade grammar. This is the external index
// (the position of the token in the grammar's `externals: [...]` list),
// which is exactly what tree-sitter's `valid_symbols` array and C's
// result_symbol enum are indexed by. The external index is stable across a
// blob regen as long as the externals list itself does not reorder;
// concrete numeric gotreesitter.Symbol IDs are NOT stable (they shift
// whenever the grammar's total symbol count changes), so this scanner never
// hardcodes them -- see bladeDefaultSymTable below.
const (
	bladeTokStartTagName        = 0
	bladeTokScriptStartTagName  = 1
	bladeTokStyleStartTagName   = 2
	bladeTokEndTagName          = 3
	bladeTokErroneousEndTagName = 4
	bladeTokSelfClosingTagDelim = 5
	bladeTokImplicitEndTag      = 6
	bladeTokRawText             = 7
	bladeTokComment             = 8
	bladeTokenCount             = 9
)

// bladeDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped blade.bin assigns to each external, in bladeTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var bladeDefaultSymTable = [bladeTokenCount]gotreesitter.Symbol{
	172, // _start_tag_name (display: tag_name)
	173, // _script_start_tag_name (display: tag_name)
	174, // _style_start_tag_name (display: tag_name)
	175, // _end_tag_name (display: tag_name)
	176, // erroneous_end_tag_name
	6,   // /> (self-closing tag delimiter, a literal-string external)
	177, // _implicit_end_tag
	178, // raw_text
	12,  // comment
}

// bladeExternalScannerSpec records the source contract for this hand-written
// port, so updater tooling can tell a grammar-only upstream change apart
// from one that also touches the external scanner or its token list. Its
// Externals list is also the binding source for ExternalScannerForLanguage:
// index i here is scanner token index i (bladeTok* order). Several entries
// display as "tag_name" on the loaded Language because the grammar aliases
// all four tag-name externals to the same visible node type; that is a
// known, benign display-name collapse, not ordering drift.
var bladeExternalScannerSpec = ExternalScannerSpec{
	Language:       "blade",
	UpstreamRepo:   "https://github.com/EmranMR/tree-sitter-blade",
	UpstreamCommit: "b5291d1ba207a8ebb8383b2ecb8a8a6535210a50",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "d03b14c9c99ef3b47c1f527e12b6346ee45b114dcd9d9966f91f3d891546ecb9"},
		{Path: "src/scanner.c", SHA256: "8f7e3a669525be515f31df420ec71ff0bbd9453e73e2f170be6e59a42dd8f953"},
	},
	Externals: []string{
		"_start_tag_name",
		"_script_start_tag_name",
		"_style_start_tag_name",
		"_end_tag_name",
		"erroneous_end_tag_name",
		"/>",
		"_implicit_end_tag",
		"raw_text",
		"comment",
	},
}

func registerBladeScanner() {
	RegisterExternalScannerSpec(bladeExternalScannerSpec)
	scanmode.RegisterScanner(BladeExternalScanner{}, (*bladeState)(nil), func(v any) (any, []byte, bool) {
		s := v.(BladeExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(BladeExternalScanner), right.(BladeExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

type bladeState struct {
	ctags              []htmlCTag
	checkpointComplete bool
}

func (s *bladeState) CheckpointIncomplete() bool { return !s.checkpointComplete }

// BladeExternalScanner handles HTML tag tracking for Blade templates.
type BladeExternalScanner struct {
	symbols         [bladeTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers blade's external symbols.
func (BladeExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := BladeExternalScanner{symbols: bladeDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, bladeExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (BladeExternalScanner) Create() any         { return &bladeState{} }
func (BladeExternalScanner) Destroy(payload any) {}

func (BladeExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*bladeState)
	n, complete := bladeSerializeC(s.ctags, buf)
	s.checkpointComplete = complete
	return n
}

func (BladeExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*bladeState)
	s.ctags = bladeDeserializeC(buf)
}

func (s BladeExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	st := payload.(*bladeState)

	if len(s.externalToToken) > 0 {
		var semanticValid [bladeTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(s.externalToToken) {
				continue
			}
			tokenIdx := s.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < bladeTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	return bladeScanC(st, lexer, validSymbols, s.symbolTable())
}

func (s BladeExternalScanner) symbolTable() *[bladeTokenCount]gotreesitter.Symbol {
	if s.symbols == ([bladeTokenCount]gotreesitter.Symbol{}) {
		return &bladeDefaultSymTable
	}
	return &s.symbols
}
