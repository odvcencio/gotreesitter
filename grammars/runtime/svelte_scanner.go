//go:build !grammar_subset || grammar_subset_svelte

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the Svelte grammar. This is the external
// index (the position of the token in the grammar's `externals: [...]`
// list), which is exactly what tree-sitter's `valid_symbols` array and C's
// result_symbol enum are indexed by. The external index is stable across a
// blob regen as long as the externals list itself does not reorder;
// concrete numeric gotreesitter.Symbol IDs are NOT stable (they shift
// whenever the grammar's total symbol count changes), so this scanner
// never hardcodes them -- see svelteDefaultSymTable below.
const (
	svelteTokStartTagName             = 0  // tag_name (start)
	svelteTokScriptStartTagName       = 1  // tag_name (script)
	svelteTokStyleStartTagName        = 2  // tag_name (style)
	svelteTokEndTagName               = 3  // tag_name (end)
	svelteTokErroneousEndTagName      = 4  // erroneous_end_tag_name
	svelteTokSelfClosingTagDelim      = 5  // />
	svelteTokImplicitEndTag           = 6  // _implicit_end_tag
	svelteTokRawText                  = 7  // raw_text
	svelteTokComment                  = 8  // comment
	svelteTokSvelteRawText            = 9  // svelte_raw_text (first variant)
	svelteTokSvelteRawTextEach        = 10 // svelte_raw_text (each variant)
	svelteTokSvelteRawTextSnippetArgs = 11 // svelte_raw_text (snippet arguments)
	svelteTokAt                       = 12 // @
	svelteTokHash                     = 13 // #
	svelteTokSlash                    = 14 // /
	svelteTokColon                    = 15 // :
	svelteTokenCount                  = 16
)

// svelteDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped svelte.bin assigns to each external, in svelteTok*
// order. It exists only as a pre-bind fallback (and as an independent value
// to compare a real bind against in tests); ExternalScannerForLanguage
// below overwrites it with values read from the actual loaded Language at
// bind time, which is what the scanner must do to survive a future blob
// regen that renumbers absolute symbol IDs without touching the externals
// list order. The four tag_name variants (start/script/style/end) each
// alias to the same visible "tag_name" node type; the four sigil externals
// (/>, @, #, /, :) each share a Symbol ID with every other occurrence of
// that literal elsewhere in the grammar, exactly like blade's "/>" external.
var svelteDefaultSymTable = [svelteTokenCount]gotreesitter.Symbol{
	41, // _start_tag_name (display: tag_name)
	42, // _script_start_tag_name (display: tag_name)
	43, // _style_start_tag_name (display: tag_name)
	44, // _end_tag_name (display: tag_name)
	45, // erroneous_end_tag_name
	6,  // "/>" (display: "/>")
	46, // _implicit_end_tag
	47, // raw_text
	48, // comment
	49, // svelte_raw_text
	50, // svelte_raw_text_each (display: svelte_raw_text)
	51, // svelte_raw_text_snippet_arguments (display: svelte_raw_text)
	36, // "@" (display: "@")
	17, // "#" (display: "#")
	24, // "/" (display: "/")
	21, // ":" (display: ":")
}

// svelteExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (svelteTok* order).
var svelteExternalScannerSpec = ExternalScannerSpec{
	Language:       "svelte",
	UpstreamRepo:   "https://github.com/tree-sitter-grammars/tree-sitter-svelte",
	UpstreamCommit: "ae5199db47757f785e43a14b332118a5474de1a2",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "3d968be73671924e39680bd68790b76937b5002688d5cec5e243d70780f510a5"},
		{Path: "src/scanner.c", SHA256: "878988200a5e2c77cc822cc0a2c69f4fc593ba76a734a6a36b9370d7501b09ce"},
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
		"svelte_raw_text",
		"svelte_raw_text_each",
		"svelte_raw_text_snippet_arguments",
		"@",
		"#",
		"/",
		":",
	},
}

func registerSvelteScanner() {
	RegisterExternalScannerSpec(svelteExternalScannerSpec)
	scanmode.RegisterScanner(SvelteExternalScanner{}, (*svelteState)(nil), func(v any) (any, []byte, bool) {
		s := v.(SvelteExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(SvelteExternalScanner), right.(SvelteExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

type svelteState struct {
	ctags              []htmlCTag
	checkpointComplete bool
}

func (s *svelteState) CheckpointIncomplete() bool { return !s.checkpointComplete }

// SvelteExternalScanner handles HTML tag tracking plus Svelte-specific
// raw text scanning (for expression blocks like {#each}, {@html}, etc.)
// and special sigil characters (@, #, /, :).
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type SvelteExternalScanner struct {
	symbols         [svelteTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers svelte's external symbols.
func (SvelteExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := SvelteExternalScanner{symbols: svelteDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, svelteExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s SvelteExternalScanner) symbolTable() *[svelteTokenCount]gotreesitter.Symbol {
	if s.symbols == ([svelteTokenCount]gotreesitter.Symbol{}) {
		return &svelteDefaultSymTable
	}
	return &s.symbols
}

func (SvelteExternalScanner) Create() any { return &svelteState{} }
func (SvelteExternalScanner) Destroy(any) {}

func (SvelteExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*svelteState)
	n, complete := htmlSerializeC(s.ctags, buf)
	s.checkpointComplete = complete
	return n
}

func (SvelteExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*svelteState)
	s.ctags = htmlDeserializeC(buf)
}

// SupportsIncrementalReuse certifies the scanner's state for changed edits: the saved state is
// the exact tag stack (scanner.c serialize), and a scan changes it only on success.
func (SvelteExternalScanner) SupportsIncrementalReuse() bool { return true }

// SupportsIncrementalReuseFromErrorTree remains closed until recovery ownership is certified
// independently of the scanner's exact state proof.
func (SvelteExternalScanner) SupportsIncrementalReuseFromErrorTree() bool { return false }

// UsesExternalScannerCheckpoints selects exact tag-stack checkpoints.
func (SvelteExternalScanner) UsesExternalScannerCheckpoints() bool { return true }

// SupportsCheckpointedNonLeafReuse is false because implicit end-tag scanner transitions can be
// hidden from the materialized tree, so parent checkpoints cannot prove the exact state at every
// composite boundary.
func (SvelteExternalScanner) SupportsCheckpointedNonLeafReuse() bool { return false }

// PreservesStateOnScanFailure holds because the tag stack changes only on the successful
// implicit-end, self-closing, start-tag and end-tag routes.
func (SvelteExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (s SvelteExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	state := payload.(*svelteState)

	if len(s.externalToToken) > 0 {
		var semanticValid [svelteTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(s.externalToToken) {
				continue
			}
			tokenIdx := s.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < svelteTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	return svelteScanC(&state.ctags, lexer, validSymbols, s.symbolTable())
}
