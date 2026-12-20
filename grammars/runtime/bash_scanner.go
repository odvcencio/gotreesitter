//go:build !grammar_subset || grammar_subset_bash

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the Bash grammar. This is the external index
// (the position of the token in the grammar's `externals: [...]` list),
// which is exactly what tree-sitter's `valid_symbols` array and C's
// result_symbol enum are indexed by. The external index is stable across a
// blob regen as long as the externals list itself does not reorder;
// concrete numeric gotreesitter.Symbol IDs are NOT stable (they shift
// whenever the grammar's total symbol count changes), so this scanner never
// hardcodes them -- see bshDefaultSymTable below.
const (
	bshTokHeredocStart             = 0
	bshTokSimpleHeredocBody        = 1
	bshTokHeredocBodyBeginning     = 2
	bshTokHeredocContent           = 3
	bshTokHeredocEnd               = 4
	bshTokFileDescriptor           = 5
	bshTokEmptyValue               = 6
	bshTokConcat                   = 7
	bshTokVariableName             = 8
	bshTokTestOperator             = 9
	bshTokRegex                    = 10
	bshTokRegexNoSlash             = 11
	bshTokRegexNoSpace             = 12
	bshTokExpansionWord            = 13
	bshTokExtglobPattern           = 14
	bshTokBareDollar               = 15
	bshTokBraceStart               = 16
	bshTokImmediateDoubleHash      = 17
	bshTokExternalExpansionSymHash = 18
	bshTokExternalExpansionSymBang = 19
	bshTokExternalExpansionSymEq   = 20
	bshTokClosingBrace             = 21
	bshTokClosingBracket           = 22
	bshTokHeredocArrow             = 23
	bshTokHeredocArrowDash         = 24
	bshTokNewline                  = 25
	bshTokOpeningParen             = 26
	bshTokEsac                     = 27
	bshTokErrorRecovery            = 28
	bshTokenCount                  = 29
)

// bshDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped bash.bin assigns to each external, in bshTok* order. It
// exists only as a pre-bind fallback (and as an independent value to compare
// a real bind against in tests); ExternalScannerForLanguage below overwrites
// it with values read from the actual loaded Language at bind time, which is
// what the scanner must do to survive a future blob regen that renumbers
// absolute symbol IDs without touching the externals list order.
//
// The first 21 externals (heredoc_start .. _external_expansion_sym_equal)
// are hidden/named symbols the grammar allocates in one contiguous run
// (152-172); the next six (closing_brace .. esac) are literal-string or
// pattern externals sharing a Symbol ID with every other occurrence of the
// same literal elsewhere in the grammar, so their IDs are scattered, exactly
// like blade's "/>" external. __error_recovery is its own hidden symbol.
var bshDefaultSymTable = [bshTokenCount]gotreesitter.Symbol{
	152, // heredoc_start
	153, // simple_heredoc_body
	154, // _heredoc_body_beginning
	155, // heredoc_content
	156, // heredoc_end
	157, // file_descriptor
	158, // _empty_value
	159, // _concat
	160, // variable_name
	161, // test_operator
	162, // regex
	163, // _regex_no_slash
	164, // _regex_no_space
	165, // _expansion_word
	166, // extglob_pattern
	167, // _bare_dollar
	168, // _brace_start
	169, // _immediate_double_hash
	170, // _external_expansion_sym_hash
	171, // _external_expansion_sym_bang
	172, // _external_expansion_sym_equal
	111, // "}" (closing brace)
	67,  // "]" (closing bracket)
	36,  // "<<" (heredoc arrow)
	85,  // "<<-" (heredoc arrow dash)
	86,  // "\n" (newline)
	44,  // "(" (opening paren)
	57,  // "esac"
	173, // __error_recovery
}

// bshExternalScannerSpec records the source contract for this hand-written
// port, so updater tooling can tell a grammar-only upstream change apart
// from one that also touches the external scanner or its token list. Its
// Externals list is also the binding source for ExternalScannerForLanguage:
// index i here is scanner token index i (bshTok* order).
var bshExternalScannerSpec = ExternalScannerSpec{
	Language:       "bash",
	UpstreamRepo:   "https://github.com/tree-sitter/tree-sitter-bash",
	UpstreamCommit: "a06c2e4415e9bc0346c6b86d401879ffb44058f7",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "6c14f325170826cbc6c523ff5c2aeaa46f24bbff3a6e5eadb4533d9838fe3d81"},
		{Path: "src/scanner.c", SHA256: "7cc25d70626f8939b35ecd504bf724e2001b817412aa29bceb4c4955a91558a9"},
	},
	Externals: []string{
		"heredoc_start",
		"simple_heredoc_body",
		"_heredoc_body_beginning",
		"heredoc_content",
		"heredoc_end",
		"file_descriptor",
		"_empty_value",
		"_concat",
		"variable_name",
		"test_operator",
		"regex",
		"_regex_no_slash",
		"_regex_no_space",
		"_expansion_word",
		"extglob_pattern",
		"_bare_dollar",
		"_brace_start",
		"_immediate_double_hash",
		"_external_expansion_sym_hash",
		"_external_expansion_sym_bang",
		"_external_expansion_sym_equal",
		"}",
		"]",
		"<<",
		"<<-",
		"\n",
		"(",
		"esac",
		"__error_recovery",
	},
}

func registerBashScanner() {
	RegisterExternalScannerSpec(bshExternalScannerSpec)
	scanmode.RegisterScanner(BashExternalScanner{}, (*bshState)(nil), func(v any) (any, []byte, bool) {
		s := v.(BashExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(BashExternalScanner), right.(BashExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// bshHeredoc tracks a single pending heredoc.
type bshHeredoc struct {
	isRaw              bool
	started            bool
	allowsIndent       bool
	delimiter          []byte
	currentLeadingWord []byte
}

func (h *bshHeredoc) reset() {
	h.isRaw = false
	h.started = false
	h.allowsIndent = false
	h.delimiter = h.delimiter[:0]
}

// bshState holds scanner state across parse calls.
type bshState struct {
	lastGlobParenDepth      uint8
	extWasInDoubleQuote     bool
	extSawOutsideQuote      bool
	heredocs                []bshHeredoc
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the pinned C serialization limit or output buffer.
func (s *bshState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// BashExternalScanner implements gotreesitter.ExternalScanner for the Bash
// grammar.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type BashExternalScanner struct {
	symbols         [bshTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers bash's external symbols.
func (BashExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := BashExternalScanner{symbols: bshDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, bshExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s BashExternalScanner) symbolTable() *[bshTokenCount]gotreesitter.Symbol {
	if s.symbols == ([bshTokenCount]gotreesitter.Symbol{}) {
		return &bshDefaultSymTable
	}
	return &s.symbols
}

func (BashExternalScanner) Create() any {
	return &bshState{}
}

func (BashExternalScanner) Destroy(payload any) {}

func (BashExternalScanner) Serialize(payload any, buf []byte) int {
	return bshSerializeC(payload.(*bshState), buf)
}

func (BashExternalScanner) Deserialize(payload any, buf []byte) {
	bshDeserializeC(payload.(*bshState), buf)
}

func (s BashExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	state := payload.(*bshState)
	if len(s.externalToToken) > 0 {
		var semanticValid [bshTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(s.externalToToken) {
				continue
			}
			tokenIdx := s.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < bshTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	return bshScanC(state, lexer, validSymbols, s.symbolTable())
}

func bshBytesEqual(a, b []byte) bool {
	// Both are NUL-terminated from the C convention. Compare up to NUL.
	la := len(a)
	lb := len(b)
	// Find effective length (up to first NUL).
	for i := 0; i < la; i++ {
		if a[i] == 0 {
			la = i
			break
		}
	}
	for i := 0; i < lb; i++ {
		if b[i] == 0 {
			lb = i
			break
		}
	}
	if la != lb {
		return false
	}
	for i := 0; i < la; i++ {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
