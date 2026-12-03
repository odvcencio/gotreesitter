//go:build !grammar_subset || grammar_subset_vue

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the Vue grammar.
const (
	vueTokStartTagName         = 0
	vueTokScriptStartTagName   = 1
	vueTokStyleStartTagName    = 2
	vueTokEndTagName           = 3
	vueTokErroneousEndTagName  = 4
	vueTokSelfClosingTagDelim  = 5
	vueTokImplicitEndTag       = 6
	vueTokRawText              = 7
	vueTokComment              = 8
	vueTokTemplateStartTagName = 9
	vueTokTextFragment         = 10
	vueTokInterpolationText    = 11
	vueTokenCount              = 12
)

// vueDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped vue.bin assigns to each external, in vueTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var vueDefaultSymTable = [vueTokenCount]gotreesitter.Symbol{
	30, // _start_tag_name
	31, // _script_start_tag_name
	32, // _style_start_tag_name
	33, // _end_tag_name
	34, // erroneous_end_tag_name
	6,  // />
	35, // _implicit_end_tag
	36, // raw_text
	37, // comment
	38, // _template_start_tag_name
	39, // _text_fragment
	40, // _interpolation_text
}

// vueExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (vueTok* order).
var vueExternalScannerSpec = ExternalScannerSpec{
	Language:       "vue",
	UpstreamRepo:   "https://github.com/tree-sitter-grammars/tree-sitter-vue",
	UpstreamCommit: "ce8011a414fdf8091f4e4071752efc376f4afb08",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "a83f1d8208d5c0206fec0078cd62bc051b44d630f403f759a6236260f39dd604"},
		{Path: "src/scanner.c", SHA256: "9c2147fe2de1ede71f3ef5fd3ba54d12dbb6c2f71bce5735358fdbd4f8d19a32"},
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
		"_template_start_tag_name",
		"_text_fragment",
		"_interpolation_text",
	},
}

func registerVueScanner() {
	RegisterExternalScannerSpec(vueExternalScannerSpec)
	scanmode.RegisterScanner(VueExternalScanner{}, (*vueState)(nil), func(v any) (any, []byte, bool) {
		s := v.(VueExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(VueExternalScanner), right.(VueExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

type vueState struct {
	ctags              []htmlCTag
	checkpointComplete bool
}

func (s *vueState) CheckpointIncomplete() bool { return !s.checkpointComplete }

// VueExternalScanner handles HTML tag tracking plus Vue-specific text fragments and interpolation.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type VueExternalScanner struct {
	symbols         [vueTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers vue's external symbols.
func (VueExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := VueExternalScanner{symbols: vueDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, vueExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s VueExternalScanner) symbolTable() *[vueTokenCount]gotreesitter.Symbol {
	if s.symbols == ([vueTokenCount]gotreesitter.Symbol{}) {
		return &vueDefaultSymTable
	}
	return &s.symbols
}

func (VueExternalScanner) Create() any         { return &vueState{} }
func (VueExternalScanner) Destroy(payload any) {}

func (VueExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*vueState)
	n, complete := htmlSerializeC(s.ctags, buf)
	s.checkpointComplete = complete
	return n
}

func (VueExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*vueState)
	s.ctags = htmlDeserializeC(buf)
}

// SupportsIncrementalReuse certifies the scanner's state for changed edits: the saved state is
// the exact tag stack (scanner.c serialize), and a scan changes it only on success.
func (VueExternalScanner) SupportsIncrementalReuse() bool { return true }

// SupportsIncrementalReuseFromErrorTree remains closed until recovery ownership is certified
// independently of the scanner's exact state proof.
func (VueExternalScanner) SupportsIncrementalReuseFromErrorTree() bool { return false }

// UsesExternalScannerCheckpoints selects exact tag-stack checkpoints.
func (VueExternalScanner) UsesExternalScannerCheckpoints() bool { return true }

// SupportsCheckpointedNonLeafReuse is false because implicit end-tag scanner transitions can be
// hidden from the materialized tree, so parent checkpoints cannot prove the exact state at every
// composite boundary.
func (VueExternalScanner) SupportsCheckpointedNonLeafReuse() bool { return false }

// PreservesStateOnScanFailure holds because the tag stack changes only on the successful
// implicit-end, self-closing, start-tag and end-tag routes.
func (VueExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (sc VueExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [vueTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < vueTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	s := payload.(*vueState)
	return vueScanC(&s.ctags, lexer, validSymbols, sc.symbolTable())
}
