//go:build !grammar_subset || grammar_subset_crystal

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// ---------------------------------------------------------------------------
// Token indexes (validSymbols indices) — must match ExternalSymbols order from
// the compiled Crystal grammar binary.
//
// This is the external index (the position of the token in the grammar's
// `externals: [...]` list), which is exactly what tree-sitter's
// `valid_symbols` array and C's result_symbol enum are indexed by. The
// external index is stable across a blob regen as long as the externals
// list itself does not reorder; concrete numeric gotreesitter.Symbol IDs are
// NOT stable (they shift whenever the grammar's total symbol count changes),
// so this scanner never hardcodes them -- see cryDefaultSymTable below.
//
// The compiled grammar binary has 55 external symbols. Some tokens present in
// the full grammar.js (START_OF_SYMBOL, UNQUOTED_SYMBOL_CONTENT,
// TYPE_FIELD_COLON, COMMAND_LITERAL_START, COMMAND_LITERAL_END, all MACRO_*
// tokens, START_OF_MACRO_VAR_EXPS) are not present in this binary and are
// therefore omitted. Two token names below (cryTokPointerStar,
// cryTokUnaryStar) disagree with the upstream rule names at the same index
// (_unary_star, _binary_star respectively, per cryExternalScannerSpec.Externals
// below); this is a pre-existing naming quirk in this hand port, not fixed
// here since positional binding does not depend on the name matching.
// ---------------------------------------------------------------------------
const (
	cryTokLineBreak             = iota // 0
	cryTokLineContinuation             // 1
	cryTokStartOfBraceBlock            // 2
	cryTokStartOfHashOrTuple           // 3
	cryTokStartOfNamedTuple            // 4
	cryTokStartOfTupleType             // 5
	cryTokStartOfNamedTupleType        // 6
	cryTokStartOfIndexOperator         // 7
	cryTokEndOfWithExpression          // 8
	cryTokUnaryPlus                    // 9
	cryTokUnaryMinus                   // 10
	cryTokBinaryPlus                   // 11
	cryTokBinaryMinus                  // 12
	cryTokUnaryWrappingPlus            // 13
	cryTokUnaryWrappingMinus           // 14
	cryTokBinaryWrappingPlus           // 15
	cryTokBinaryWrappingMinus          // 16
	cryTokPointerStar                  // 17
	cryTokUnaryStar                    // 18
	// NOTE: BINARY_STAR is not in the binary grammar (merged/removed)
	cryTokUnaryDoubleStar        // 19
	cryTokBinaryDoubleStar       // 20
	cryTokBlockAmpersand         // 21
	cryTokBinaryAmpersand        // 22
	cryTokBeginlessRangeOperator // 23
	cryTokRegexStart             // 24
	cryTokBinarySlash            // 25
	cryTokBinaryDoubleSlash      // 26
	cryTokRegularIfKeyword       // 27
	cryTokModifierIfKeyword      // 28
	cryTokRegularUnlessKeyword   // 29
	cryTokModifierUnlessKeyword  // 30
	cryTokRegularRescueKeyword   // 31
	cryTokModifierRescueKeyword  // 32
	cryTokRegularEnsureKeyword   // 33
	cryTokModifierEnsureKeyword  // 34
	cryTokModuloOperator         // 35
	// NOTE: START_OF_SYMBOL, UNQUOTED_SYMBOL_CONTENT, TYPE_FIELD_COLON not in binary
	cryTokStringLiteralStart      // 36
	cryTokDelimitedStringContents // 37
	cryTokStringLiteralEnd        // 38
	// NOTE: COMMAND_LITERAL_START, COMMAND_LITERAL_END not in binary
	cryTokStringPercentLiteralStart      // 39
	cryTokCommandPercentLiteralStart     // 40
	cryTokStringArrayPercentLiteralStart // 41
	cryTokSymbolArrayPercentLiteralStart // 42
	cryTokRegexPercentLiteralStart       // 43
	cryTokPercentLiteralEnd              // 44
	cryTokDelimitedArrayElementStart     // 45
	cryTokDelimitedArrayElementEnd       // 46
	cryTokHeredocStart                   // 47
	cryTokHeredocBodyStart               // 48
	cryTokHeredocContent                 // 49
	cryTokHeredocEnd                     // 50
	cryTokRegexModifier                  // 51
	// NOTE: MACRO_* tokens not in binary
	cryTokStartOfParenlessArgs // 52
	cryTokEndOfRange           // 53
	// NOTE: START_OF_MACRO_VAR_EXPS not in binary
	cryTokErrorRecovery // 54
	cryTokenCount       = 55
)

// cryDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped crystal.bin assigns to each external, in cryTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var cryDefaultSymTable = [cryTokenCount]gotreesitter.Symbol{
	151, // _line_break
	152, // _line_continuation
	153, // _start_of_brace_block, displays as "{"
	154, // _start_of_hash_or_tuple, displays as "{"
	155, // _start_of_named_tuple, displays as "{"
	156, // _start_of_tuple_type, displays as "{"
	157, // _start_of_named_tuple_type, displays as "{"
	158, // _start_of_index_operator, displays as "["
	159, // _end_of_with_expression
	160, // unary_plus, displays as "+"
	161, // unary_minus, displays as "-"
	162, // binary_plus, displays as "operator"
	163, // binary_minus, displays as "operator"
	164, // unary_wrapping_plus, displays as "operator"
	165, // unary_wrapping_minus, displays as "operator"
	166, // binary_wrapping_plus, displays as "operator"
	167, // binary_wrapping_minus, displays as "operator"
	168, // _unary_star, displays as "*"
	169, // _binary_star, displays as "operator"
	170, // _unary_double_star, displays as "**"
	171, // _binary_double_star, displays as "operator"
	172, // _block_ampersand, displays as "&"
	173, // binary_ampersand, displays as "operator"
	174, // _beginless_range_operator, displays as "operator"
	175, // _regex_start, displays as "/"
	176, // _binary_slash, displays as "operator"
	177, // _binary_double_slash, displays as "operator"
	178, // _regular_if_keyword, displays as "if"
	179, // _modifier_if_keyword, displays as "if"
	180, // _regular_unless_keyword, displays as "unless"
	181, // _modifier_unless_keyword, displays as "unless"
	182, // _regular_rescue_keyword, displays as "rescue"
	183, // _modifier_rescue_keyword, displays as "rescue"
	184, // _regular_ensure_keyword, displays as "ensure"
	185, // _modifier_ensure_keyword, displays as "ensure"
	186, // _modulo_operator, displays as "operator"
	187, // _string_literal_start
	188, // _delimited_string_contents
	189, // _string_literal_end
	190, // _string_percent_literal_start
	191, // _command_percent_literal_start
	192, // _string_array_percent_literal_start
	193, // _symbol_array_percent_literal_start
	194, // _regex_percent_literal_start
	195, // _percent_literal_end
	196, // _delimited_array_element_start
	197, // _delimited_array_element_end
	198, // heredoc_start
	199, // _heredoc_body_start
	200, // heredoc_content
	201, // heredoc_end
	202, // regex_modifier
	203, // _start_of_parenless_args
	204, // _end_of_range
	205, // _error_recovery
}

// cryExternalScannerSpec records the source contract for this hand-written
// port, so updater tooling can tell a grammar-only upstream change apart
// from one that also touches the external scanner or its token list. Its
// Externals list is also the binding source for ExternalScannerForLanguage:
// index i here is scanner token index i (cryTok* order), and matches the
// upstream grammar.json `externals: [...]` rule names exactly (including the
// two that disagree with this file's cryTok* constant names -- see the
// comment above the token index block).
var cryExternalScannerSpec = ExternalScannerSpec{
	Language:       "crystal",
	UpstreamRepo:   "https://github.com/keidax/tree-sitter-crystal",
	UpstreamCommit: "51ad1411de9414b4600227553bb70953c352a627",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "23dc840697fe4d5957edc4e999b35833a1be770595094b421959c8f5eceae404"},
		{Path: "src/scanner.c", SHA256: "94957acd83eee22ec06233e9103d23c9f5f2a241f1780dc1204dab4e06f15205"},
	},
	Externals: []string{
		"_line_break",
		"_line_continuation",
		"_start_of_brace_block",
		"_start_of_hash_or_tuple",
		"_start_of_named_tuple",
		"_start_of_tuple_type",
		"_start_of_named_tuple_type",
		"_start_of_index_operator",
		"_end_of_with_expression",
		"unary_plus",
		"unary_minus",
		"binary_plus",
		"binary_minus",
		"unary_wrapping_plus",
		"unary_wrapping_minus",
		"binary_wrapping_plus",
		"binary_wrapping_minus",
		"_unary_star",
		"_binary_star",
		"_unary_double_star",
		"_binary_double_star",
		"_block_ampersand",
		"binary_ampersand",
		"_beginless_range_operator",
		"_regex_start",
		"_binary_slash",
		"_binary_double_slash",
		"_regular_if_keyword",
		"_modifier_if_keyword",
		"_regular_unless_keyword",
		"_modifier_unless_keyword",
		"_regular_rescue_keyword",
		"_modifier_rescue_keyword",
		"_regular_ensure_keyword",
		"_modifier_ensure_keyword",
		"_modulo_operator",
		"_string_literal_start",
		"_delimited_string_contents",
		"_string_literal_end",
		"_string_percent_literal_start",
		"_command_percent_literal_start",
		"_string_array_percent_literal_start",
		"_symbol_array_percent_literal_start",
		"_regex_percent_literal_start",
		"_percent_literal_end",
		"_delimited_array_element_start",
		"_delimited_array_element_end",
		"heredoc_start",
		"_heredoc_body_start",
		"heredoc_content",
		"heredoc_end",
		"regex_modifier",
		"_start_of_parenless_args",
		"_end_of_range",
		"_error_recovery",
	},
}

func registerCrystalScanner() {
	RegisterExternalScannerSpec(cryExternalScannerSpec)
	scanmode.RegisterScanner(CrystalExternalScanner{}, (*cryScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(CrystalExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(CrystalExternalScanner), right.(CrystalExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// ---------------------------------------------------------------------------
// Literal types (for percent / string / heredoc literals)
// ---------------------------------------------------------------------------
const (
	cryLitString      = 0
	cryLitStringNoEsc = 1
	cryLitCommand     = 2
	cryLitStringArray = 3
	cryLitSymbolArray = 4
	cryLitRegex       = 5
)

const (
	cryLookaheadUnknown    = 0
	cryLookaheadType       = 1
	cryLookaheadNamedTuple = 2
)

// ---------------------------------------------------------------------------
// State types
// ---------------------------------------------------------------------------

const cryMaxLiteralCount = 16
const cryMaxHeredocCount = 16
const cryHeredocBufferSize = 512
const cryMaxHeredocWordSize = 255

type cryPercentLiteral struct {
	openingChar  byte
	closingChar  byte
	nestingLevel byte
	litType      byte
}

type cryHeredoc struct {
	allowEscapes bool
	started      bool
	identifier   []byte // UTF-8 encoded
}

type cryScannerState struct {
	checkpointComplete    bool
	hasLeadingWhitespace  bool
	previousLineContinued bool

	// Nested delimited literals (percent strings, strings, etc.)
	literals []cryPercentLiteral

	// Queue of heredocs
	heredocs []cryHeredoc
}

// ---------------------------------------------------------------------------
// CrystalExternalScanner
// ---------------------------------------------------------------------------

// CrystalExternalScanner implements gotreesitter.ExternalScanner for
// tree-sitter-crystal.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type CrystalExternalScanner struct {
	symbols         [cryTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers crystal's external symbols.
func (CrystalExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := CrystalExternalScanner{symbols: cryDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, cryExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s CrystalExternalScanner) symbolTable() *[cryTokenCount]gotreesitter.Symbol {
	if s.symbols == ([cryTokenCount]gotreesitter.Symbol{}) {
		return &cryDefaultSymTable
	}
	return &s.symbols
}

func (CrystalExternalScanner) Create() any {
	return &cryScannerState{}
}

func (CrystalExternalScanner) Destroy(payload any) {}

func (s *cryScannerState) CheckpointIncomplete() bool { return !s.checkpointComplete }

func (CrystalExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*cryScannerState)
	n, complete := crySerializeExact(s, buf)
	s.checkpointComplete = complete
	return n
}

func (CrystalExternalScanner) Deserialize(payload any, buf []byte) {
	cryDeserializeExact(payload.(*cryScannerState), buf)
}

func (sc CrystalExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	s := payload.(*cryScannerState)
	if len(sc.externalToToken) > 0 {
		var semanticValid [cryTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < cryTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	return cryScanExact(s, lexer, validSymbols, sc.symbolTable())
}

func boolToByte(b bool) byte {
	if b {
		return 1
	}
	return 0
}
