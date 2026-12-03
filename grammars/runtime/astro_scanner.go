//go:build !grammar_subset || grammar_subset_astro

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the Astro grammar (ext[i] positions). This is
// the external index (the position of the token in the grammar's
// `externals: [...]` list), which is exactly what tree-sitter's
// `valid_symbols` array and C's result_symbol enum are indexed by. The
// external index is stable across a blob regen as long as the externals
// list itself does not reorder; concrete numeric gotreesitter.Symbol IDs
// are NOT stable (they shift whenever the grammar's total symbol count
// changes), so this scanner never hardcodes them -- see
// astroDefaultSymTable below.
const (
	astroTokStartTagName         = 0  // START_TAG_NAME
	astroTokScriptStartTagName   = 1  // SCRIPT_START_TAG_NAME
	astroTokStyleStartTagName    = 2  // STYLE_START_TAG_NAME
	astroTokEndTagName           = 3  // END_TAG_NAME
	astroTokErroneousEndTagName  = 4  // ERRONEOUS_END_TAG_NAME
	astroTokSelfClosingTagDelim  = 5  // />
	astroTokImplicitEndTag       = 6  // IMPLICIT_END_TAG
	astroTokRawText              = 7  // RAW_TEXT
	astroTokComment              = 8  // COMMENT
	astroTokInterpolationStart   = 9  // {
	astroTokInterpolationEnd     = 10 // }
	astroTokFrontmatterJSBlock   = 11 // FRONTMATTER_JS_BLOCK
	astroTokAttributeJSExpr      = 12 // ATTRIBUTE_JS_EXPR
	astroTokAttributeBacktickStr = 13 // ATTRIBUTE_BACKTICK_STRING
	astroTokPermissibleText      = 14 // PERMISSIBLE_TEXT
	astroTokFragmentTagDelim     = 15 // > (fragment)
	astroTokenCount              = 16
)

// astroDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped astro.bin assigns to each external, in astroTok*
// order. It exists only as a pre-bind fallback (and as an independent
// value to compare a real bind against in tests); ExternalScannerForLanguage
// below overwrites it with values read from the actual loaded Language at
// bind time, which is what the scanner must do to survive a future blob
// regen that renumbers absolute symbol IDs without touching the externals
// list order. The three tag_name start variants and the end tag_name each
// alias to a shared "tag_name" node type, and the self-closing-tag
// delimiter shares a Symbol ID with every other occurrence of "/>"
// elsewhere in the grammar, exactly like blade's "/>" external.
var astroDefaultSymTable = [astroTokenCount]gotreesitter.Symbol{
	21, // _start_tag_name (display: tag_name)
	22, // _script_start_tag_name (display: tag_name)
	23, // _style_start_tag_name (display: tag_name)
	24, // _end_tag_name (display: tag_name)
	25, // erroneous_end_tag_name
	6,  // "/>" (display: "/>")
	26, // _implicit_end_tag
	27, // raw_text
	28, // comment
	29, // _html_interpolation_start
	30, // _html_interpolation_end
	31, // frontmatter_js_block
	32, // attribute_js_expr
	33, // attribute_backtick_string
	34, // permissible_text
	35, // _fragment_tag_delim
}

// astroExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (astroTok* order).
var astroExternalScannerSpec = ExternalScannerSpec{
	Language:       "astro",
	UpstreamRepo:   "https://github.com/virchau13/tree-sitter-astro",
	UpstreamCommit: "213f6e6973d9b456c6e50e86f19f66877e7ef0ee",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "ff7427dcba7238584b9043d57a198760e135720f2e00403e96d3934fcefb37e3"},
		{Path: "src/scanner.c", SHA256: "9d7233e8ecdf695c849eb7c48c724ec8b26f06bc1543f499cc0ae95e28df6817"},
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
		"_html_interpolation_start",
		"_html_interpolation_end",
		"frontmatter_js_block",
		"attribute_js_expr",
		"attribute_backtick_string",
		"permissible_text",
		"_fragment_tag_delim",
	},
}

func registerAstroScanner() {
	RegisterExternalScannerSpec(astroExternalScannerSpec)
	scanmode.RegisterScanner(AstroExternalScanner{}, (*astroState)(nil), func(v any) (any, []byte, bool) {
		s := v.(AstroExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(AstroExternalScanner), right.(AstroExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

type astroState struct {
	exactTags          []astroExactTag
	checkpointComplete bool
}

func (s *astroState) CheckpointIncomplete() bool { return !s.checkpointComplete }

// AstroExternalScanner handles Astro-specific external scanning:
// HTML tag tracking, fragment tags, frontmatter, JS expressions,
// backtick strings, interpolation, and permissible text.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type AstroExternalScanner struct {
	symbols         [astroTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers astro's external symbols.
func (AstroExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := AstroExternalScanner{symbols: astroDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, astroExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s AstroExternalScanner) symbolTable() *[astroTokenCount]gotreesitter.Symbol {
	if s.symbols == ([astroTokenCount]gotreesitter.Symbol{}) {
		return &astroDefaultSymTable
	}
	return &s.symbols
}

func (AstroExternalScanner) Create() any { return &astroState{} }
func (AstroExternalScanner) Destroy(any) {}

func (AstroExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*astroState)
	n, complete := astroSerializeExact(s.exactTags, buf)
	s.checkpointComplete = complete
	return n
}

func (AstroExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*astroState)
	s.exactTags = astroDeserializeExact(buf)
}

func (s AstroExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	state := payload.(*astroState)

	if len(s.externalToToken) > 0 {
		var semanticValid [astroTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(s.externalToToken) {
				continue
			}
			tokenIdx := s.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < astroTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	return astroScanExact(&state.exactTags, lexer, validSymbols, s.symbolTable())
}

func astroIsASCIIAlpha(ch rune) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}
