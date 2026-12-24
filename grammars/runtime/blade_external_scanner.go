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
	scanmode.RegisterScanner(bladeExternalScanner{}, (*bladeState)(nil), func(v any) (any, []byte, bool) {
		s := v.(bladeExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(bladeExternalScanner), right.(bladeExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

type bladeState struct {
	ctags                []htmlCTag
	checkpointIncomplete bool
}

func (s *bladeState) CheckpointIncomplete() bool { return s.checkpointIncomplete }

// bladeExternalScanner handles HTML tag tracking for Blade templates.
type bladeExternalScanner struct {
	symbols         [bladeTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers blade's external symbols.
func (bladeExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := bladeExternalScanner{symbols: bladeDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, bladeExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (bladeExternalScanner) Create() any         { return &bladeState{} }
func (bladeExternalScanner) Destroy(payload any) {}

func (bladeExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*bladeState)
	n, complete := bladeSerializeC(s.ctags, buf)
	s.checkpointIncomplete = !complete
	return n
}

func (bladeExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*bladeState)
	s.ctags = bladeDeserializeC(s.ctags, buf)
}

// PreservesStateOnScanFailure holds because the tag stack changes only right before Scan
// returns true.
func (bladeExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (s bladeExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	st := payload.(*bladeState)

	validSymbols = validByToken(validSymbols, s.externalToToken, bladeTokenCount)
	return bladeScanC(st, lexer, validSymbols, s.symbolTable())
}

func (s bladeExternalScanner) symbolTable() *[bladeTokenCount]gotreesitter.Symbol {
	if s.symbols == ([bladeTokenCount]gotreesitter.Symbol{}) {
		return &bladeDefaultSymTable
	}
	return &s.symbols
}
