//go:build !grammar_subset || grammar_subset_typst

package grammarruntime

import (
	"encoding/binary"
	"unsafe"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the Typst grammar.
// Must match the order of external symbols in the generated Typst grammar.
const (
	typstTokIndent         = 0  // _indent
	typstTokDedent         = 1  // _dedent
	typstTokRedent         = 2  // _redent
	typstTokLineStartCheck = 3  // _line_start_check
	typstTokContent        = 4  // [ (content block open)
	typstTokStrong         = 5  // * (strong markup open)
	typstTokEmph           = 6  // _ (emph markup open)
	typstTokBarrier        = 7  // _barrier
	typstTokBracket        = 8  // text (bracket)
	typstTokSection        = 9  // _token_section
	typstTokTermination    = 10 // _termination
	typstTokInlinedItemEnd = 11 // end (inlined item end)
	typstTokInlinedStmtEnd = 12 // end (inlined stmt end)
	typstTokBlockedExprEnd = 13 // sep (blocked expr end)
	typstTokMathLetter     = 14 // letter
	typstTokMathIdent      = 15 // ident
	typstTokMathFrac       = 16 // /
	typstTokMathGroupEnd   = 17 // )
	typstTokElse           = 18 // else
	typstTokUnit           = 19 // _token_unit
	typstTokURL            = 20 // _token_url
	typstTokItem           = 21 // - (list item)
	typstTokTerm           = 22 // / (term)
	typstTokHead1          = 23 // =
	typstTokHead2          = 24 // ==
	typstTokHead3          = 25 // ===
	typstTokHead4          = 26 // ====
	typstTokHead5          = 27 // =====
	typstTokHeadP          = 28 // ====== (6+)
	typstTokStringBlob     = 29 // _token_string_blob
	typstTokRawSpanBlob    = 30 // blob (raw span)
	typstTokRawBlckLdlm    = 31 // ``` (raw block left delimiter)
	typstTokRawBlckRdlm    = 32 // ``` (raw block right delimiter)
	typstTokRawBlckBlob    = 33 // blob (raw block)
	typstTokRawLang        = 34 // ident (raw language)
	typstTokIdentifier     = 35 // _token_identifier
	typstTokLabel          = 36 // _token_label
	typstTokAntiMarkup     = 37 // _token_anti_markup
	typstTokComment        = 38 // comment
	typstTokSpace          = 39 // _sp
	typstTokImmediateSet   = 40 // _immediate
	typstTokImmediateParen = 41 // _immediate_paren
	typstTokImmediateBrack = 42 // _immediate_brack
	typstTokImmediateIdent = 43 // _immediate_ident
	typstTokImmMathCall    = 44 // _immediate_math_call
	typstTokImmMathApply   = 45 // _immediate_math_apply
	typstTokImmMathField   = 46 // _immediate_math_field
	typstTokImmMathPrime   = 47 // _immediate_math_prime
	typstTokRecovery       = 48 // _recovery
	typstTokenCount        = 49
)

// typstDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped typst.bin assigns to each external, in typstTok* order.
// It exists only as a pre-bind fallback (and as an independent value to
// compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var typstDefaultSymTable = [typstTokenCount]gotreesitter.Symbol{
	74,  // _indent
	75,  // _dedent
	76,  // _redent
	77,  // _line_start_check
	78,  // _token_content
	79,  // _token_strong
	80,  // _token_emph
	81,  // _barrier
	82,  // _token_bracket
	83,  // _token_section
	84,  // _termination
	85,  // _token_inlined_item_end
	86,  // _token_inlined_stmt_end
	87,  // _token_blocked_expr_end
	88,  // _token_math_letter
	89,  // _token_math_ident
	90,  // _token_math_frac
	91,  // _token_math_group_end
	92,  // _token_else
	93,  // _token_unit
	94,  // _token_url
	95,  // _token_item
	96,  // _token_term
	97,  // _token_head_1
	98,  // _token_head_2
	99,  // _token_head_3
	100, // _token_head_4
	101, // _token_head_5
	102, // _token_head_p
	103, // _token_string_blob
	104, // _token_raw_span_blob
	105, // _token_raw_blck_ldlm
	106, // _token_raw_blck_rdlm
	107, // _token_raw_blck_blob
	108, // _token_raw_lang
	109, // _token_identifier
	110, // _token_label
	111, // _token_anti_markup
	112, // comment
	113, // _sp
	114, // _immediate
	115, // _immediate_paren
	116, // _immediate_brack
	117, // _immediate_ident
	118, // _immediate_math_call
	119, // _immediate_math_apply
	120, // _immediate_math_field
	121, // _immediate_math_prime
	122, // _recovery
}

// typstExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (typstTok* order).
var typstExternalScannerSpec = ExternalScannerSpec{
	Language:       "typst",
	UpstreamRepo:   "https://github.com/uben0/tree-sitter-typst",
	UpstreamCommit: "46cf4ded12ee974a70bf8457263b67ad7ee0379d",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "78db2229c7f6a99f2eb51f3a9879b98187949ccd85ef9cd9a36f7e09ef6390d0"},
		{Path: "src/scanner.c", SHA256: "6cf56d645765bcbde5ae487240a6411f3e5f8f0d76553792568827c733caf95d"},
	},
	Externals: []string{
		"_indent",
		"_dedent",
		"_redent",
		"_line_start_check",
		"_token_content",
		"_token_strong",
		"_token_emph",
		"_barrier",
		"_token_bracket",
		"_token_section",
		"_termination",
		"_token_inlined_item_end",
		"_token_inlined_stmt_end",
		"_token_blocked_expr_end",
		"_token_math_letter",
		"_token_math_ident",
		"_token_math_frac",
		"_token_math_group_end",
		"_token_else",
		"_token_unit",
		"_token_url",
		"_token_item",
		"_token_term",
		"_token_head_1",
		"_token_head_2",
		"_token_head_3",
		"_token_head_4",
		"_token_head_5",
		"_token_head_p",
		"_token_string_blob",
		"_token_raw_span_blob",
		"_token_raw_blck_ldlm",
		"_token_raw_blck_rdlm",
		"_token_raw_blck_blob",
		"_token_raw_lang",
		"_token_identifier",
		"_token_label",
		"_token_anti_markup",
		"comment",
		"_sp",
		"_immediate",
		"_immediate_paren",
		"_immediate_brack",
		"_immediate_ident",
		"_immediate_math_call",
		"_immediate_math_apply",
		"_immediate_math_field",
		"_immediate_math_prime",
		"_recovery",
	},
}

func registerTypstScanner() {
	RegisterExternalScannerSpec(typstExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff).
	scanmode.RegisterScanner(TypstExternalScanner{}, (*typstScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(TypstExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(TypstExternalScanner), right.(TypstExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// Container types for the Typst scanner's container stack.
const (
	typstContainerContent = 0
	typstContainerStrong  = 1
	typstContainerEmph    = 2
	typstContainerBarrier = 3
	typstContainerBracket = 4
	typstContainerSection = 5
	// Any value >= typstContainerSection is a section; the difference from
	// typstContainerSection is the heading level.
)

// Termination result from scanner_termination.
const (
	typstTermNone      = 0
	typstTermInclusive = 1
	typstTermExclusive = 2
)

// typstScannerState holds scanner state between tokens.
type typstScannerState struct {
	indentation  []uint32
	containers   []uint32
	worker       []uint32 // transient: used during URL parsing only
	immediate    bool
	headingLevel uint8
	lineStart               bool
	rawLevel                uint8
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the output buffer.
func (s *typstScannerState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

func (s *typstScannerState) redent(col uint32) {
	if len(s.indentation) == 0 {
		return
	}
	s.indentation[len(s.indentation)-1] = col
}

func (s *typstScannerState) dedent() {
	if len(s.indentation) == 0 {
		return
	}
	s.indentation = s.indentation[:len(s.indentation)-1]
}

func (s *typstScannerState) indent(col uint32) {
	s.indentation = append(s.indentation, col)
}

func (s *typstScannerState) containerAt(at int) uint32 {
	idx := len(s.containers) - 1 - at
	if idx < 0 || idx >= len(s.containers) {
		return 0
	}
	return s.containers[idx]
}

func (s *typstScannerState) containerPush(c uint32) {
	s.containers = append(s.containers, c)
}

func (s *typstScannerState) containerPop() {
	if len(s.containers) == 0 {
		return
	}
	s.containers = s.containers[:len(s.containers)-1]
}

func (s *typstScannerState) termination(lexer *gotreesitter.ExternalLexer, valid []bool, at int) int {
	if len(s.containers) == at {
		// no container (C/src/scanner.c:245-248)
		if lexer.EOF() {
			return typstTermExclusive
		}
		return typstTermNone
	}
	container := s.containerAt(at)

	// For non-bracket and non-content containers, ] is exclusive termination.
	switch container {
	case typstContainerBracket, typstContainerContent:
		// no early ] check
	default:
		if lexer.Lookahead() == ']' {
			return typstTermExclusive
		}
	}

	switch container {
	case typstContainerBracket:
		if lexer.EOF() {
			return typstTermExclusive
		}
		if lexer.Lookahead() == ']' {
			return typstTermInclusive
		}
		if len(s.containers) > 1 && s.termination(lexer, valid, at+1) != typstTermNone {
			return typstTermExclusive
		}
		return typstTermNone

	case typstContainerContent:
		if lexer.Lookahead() == ']' {
			return typstTermInclusive
		}
		return typstTermNone

	case typstContainerStrong:
		if lexer.Lookahead() == '*' {
			return typstTermInclusive
		}
		return typstTermNone

	case typstContainerEmph:
		if lexer.Lookahead() == '_' {
			return typstTermInclusive
		}
		return typstTermNone

	case typstContainerBarrier:
		if lexer.Lookahead() == ']' {
			return typstTermExclusive
		}
		if typstIsLB(lexer.Lookahead()) {
			return typstTermExclusive
		}
		if lexer.EOF() {
			return typstTermExclusive
		}
		if len(s.containers) > 1+at {
			parentIdx := len(s.containers) - 2 - at
			if parentIdx >= 0 && parentIdx < len(s.containers) {
				parent := s.containers[parentIdx]
				switch parent {
				case typstContainerEmph, typstContainerStrong:
					// inside emph or strong, a new line is mandatory
					return typstTermNone
				case typstContainerBarrier:
					return typstTermNone
				case typstContainerContent:
					if lexer.Lookahead() == ']' {
						return typstTermExclusive
					}
					return typstTermNone
				}
			}
		}
		return typstTermNone

	default:
		// CONTAINER_SECTION or above
		if len(s.containers) > 1 && s.termination(lexer, valid, at+1) != typstTermNone {
			return typstTermExclusive
		}
		if lexer.EOF() {
			return typstTermExclusive
		}
		if lexer.Lookahead() == ']' {
			return typstTermExclusive
		}
		return typstTermNone
	}
}

// TypstExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-typst.
//
// This is a Go port of the C external scanner from tree-sitter-typst
// (https://github.com/Enter-tainer/tree-sitter-typst). The scanner handles 49
// external tokens including indentation tracking, content/strong/emph containers,
// raw blocks, comments, headings, list items, math mode, and more.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type TypstExternalScanner struct {
	symbols         [typstTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers typst's external symbols.
func (TypstExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := TypstExternalScanner{symbols: typstDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, typstExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s TypstExternalScanner) symbolTable() *[typstTokenCount]gotreesitter.Symbol {
	if s.symbols == ([typstTokenCount]gotreesitter.Symbol{}) {
		return &typstDefaultSymTable
	}
	return &s.symbols
}

const typstSizeTBytes = int(unsafe.Sizeof(uintptr(0)))

// Create returns the initial Typst scanner state with baseline indent 0
// (matching C/src/scanner.c:383 after empty deserialize, needed by the legacy
// engine which starts directly from Create without calling Deserialize(nil)).
func (TypstExternalScanner) Create() any {
	return &typstScannerState{indentation: []uint32{0}}
}

func (TypstExternalScanner) Destroy(payload any) {}

// Serialize ports tree_sitter_typst_external_scanner_serialize (C/src/scanner.c:345-358)
// and vec_u32_serialize (C/src/scanner.c:179-189) using native size_t length prefixes.
func (TypstExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*typstScannerState)
	s.serializationIncomplete = false
	need := 2*typstSizeTBytes + (len(s.indentation)+len(s.containers))*4 + 4
	if need > len(buf) {
		s.serializationIncomplete = true
		return 0
	}
	written := 0
	written += typstSerializeVecU32(s.indentation, buf[written:])
	written += typstSerializeVecU32(s.containers, buf[written:])

	if s.immediate {
		buf[written] = 1
	} else {
		buf[written] = 0
	}
	written++
	buf[written] = s.headingLevel
	written++
	if s.lineStart {
		buf[written] = 1
	} else {
		buf[written] = 0
	}
	written++
	buf[written] = s.rawLevel
	written++

	return written
}

// Deserialize ports tree_sitter_typst_external_scanner_deserialize (C/src/scanner.c:360-385)
// with bounds checks so truncated or malformed buffers reset cleanly instead of panicking.
func (TypstExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*typstScannerState)
	s.serializationIncomplete = false
	s.indentation = s.indentation[:0]
	s.containers = s.containers[:0]
	s.worker = s.worker[:0]
	s.immediate = false
	s.headingLevel = 0
	s.lineStart = false
	s.rawLevel = 0

	if len(buf) == 0 {
		s.indentation = append(s.indentation, 0)
		return
	}

	read := 0
	indent, n, ok := typstDeserializeVecU32(buf[read:])
	if !ok {
		return
	}
	read += n

	containers, n, ok := typstDeserializeVecU32(buf[read:])
	if !ok {
		return
	}
	read += n

	if read+4 > len(buf) {
		return
	}
	s.indentation = indent
	s.containers = containers
	s.immediate = buf[read] != 0
	read++
	s.headingLevel = buf[read]
	read++
	s.lineStart = buf[read] != 0
	read++
	s.rawLevel = buf[read]
}

// typstSerializeVecU32 ports vec_u32_serialize (C/src/scanner.c:179-189).
func typstSerializeVecU32(vec []uint32, buf []byte) int {
	if len(buf) < typstSizeTBytes {
		return 0
	}
	if typstSizeTBytes == 8 {
		binary.NativeEndian.PutUint64(buf[:8], uint64(len(vec)))
	} else {
		binary.NativeEndian.PutUint32(buf[:4], uint32(len(vec)))
	}
	written := typstSizeTBytes

	for _, v := range vec {
		if written+4 > len(buf) {
			break
		}
		binary.NativeEndian.PutUint32(buf[written:written+4], v)
		written += 4
	}
	return written
}

// typstDeserializeVecU32 ports vec_u32_deserialize (C/src/scanner.c:190-205)
// with bounds checking.
func typstDeserializeVecU32(buf []byte) ([]uint32, int, bool) {
	if len(buf) < typstSizeTBytes {
		return nil, 0, false
	}
	var l uint64
	if typstSizeTBytes == 8 {
		l = binary.NativeEndian.Uint64(buf[:8])
	} else {
		l = uint64(binary.NativeEndian.Uint32(buf[:4]))
	}
	read := typstSizeTBytes
	if l > uint64(len(buf)-read)/4 {
		return nil, 0, false
	}
	vec := make([]uint32, int(l))
	for i := range vec {
		vec[i] = binary.NativeEndian.Uint32(buf[read : read+4])
		read += 4
	}
	return vec, read, true
}

// ---------------------------------------------------------------------------
// Unicode helpers
// ---------------------------------------------------------------------------

// typstIsSP matches the C scanner's is_sp function: space, tab, and Unicode
// space characters (excluding line breaks).
func typstIsSP(c rune) bool {
	return c == ' ' || c == '\t' ||
		c == 0x1680 ||
		(c >= 0x2000 && c <= 0x200a) ||
		c == 0x202f ||
		c == 0x205f ||
		c == 0x3000
}

// typstIsLB matches the C scanner's is_lb function: newline and Unicode line
// break characters.
func typstIsLB(c rune) bool {
	return c == '\n' || c == '\r' || c == '\v' || c == '\f' ||
		c == 0x85 || c == 0x2028 || c == 0x2029
}

// typstIsIDStart ports is_id_start (C/src/scanner.c:135, src/unicode.h).
func typstIsIDStart(c rune) bool {
	return typstUnicodeClass(typstUCDXIDStart, c)
}

// typstIsIDContinue ports is_id_continue (C/src/scanner.c:136, src/unicode.h).
func typstIsIDContinue(c rune) bool {
	return typstUnicodeClass(typstUCDXIDContinue, c)
}

// typstIsWordPart ports is_word_part (C/src/scanner.c:137, src/unicode.h).
func typstIsWordPart(c rune) bool {
	return typstUnicodeClass(typstUCDInWord, c)
}

// ---------------------------------------------------------------------------
// Helper
// ---------------------------------------------------------------------------

func typstValid(valid []bool, idx int) bool {
	return idx >= 0 && idx < len(valid) && valid[idx]
}

// ---------------------------------------------------------------------------
// Comment and space parsing
// ---------------------------------------------------------------------------

// typstParseComment attempts to parse a // or /* */ comment.
// Returns true if a comment token was produced.
func typstParseComment(s *typstScannerState, lexer *gotreesitter.ExternalLexer, sym gotreesitter.Symbol) bool {
	if lexer.Lookahead() != '/' {
		return false
	}
	lexer.Advance(false)

	if lexer.Lookahead() == '/' {
		// Line comment (C/src/scanner.c:390-397)
		lexer.Advance(false)
		for !lexer.EOF() && !typstIsLB(lexer.Lookahead()) {
			lexer.Advance(false)
		}
		s.immediate = false
		lexer.MarkEnd()
		lexer.SetResultSymbol(sym)
		return true
	}

	if lexer.Lookahead() == '*' {
		// Block comment (nestable, C/src/scanner.c:398-420)
		lexer.Advance(false)
		level := 0
		for !lexer.EOF() {
			if lexer.Lookahead() == '*' {
				lexer.Advance(false)
				if lexer.Lookahead() == '/' {
					lexer.Advance(false)
					if level == 0 {
						break
					}
					level--
				}
			} else if lexer.Lookahead() == '/' {
				lexer.Advance(false)
				if lexer.Lookahead() == '*' {
					lexer.Advance(false)
					level++
				}
			} else {
				lexer.Advance(false)
			}
		}
		s.immediate = false
		lexer.MarkEnd()
		lexer.SetResultSymbol(sym)
		return true
	}

	return false
}

// typstParseSpace attempts to parse whitespace (non-line-break).
// Returns true if a space token was produced.
func typstParseSpace(s *typstScannerState, lexer *gotreesitter.ExternalLexer, sym gotreesitter.Symbol) bool {
	if !typstIsSP(lexer.Lookahead()) {
		return false
	}
	lexer.Advance(false)
	for typstIsSP(lexer.Lookahead()) {
		lexer.Advance(false)
	}
	s.immediate = false
	lexer.MarkEnd()
	lexer.SetResultSymbol(sym)
	return true
}

// ---------------------------------------------------------------------------
// Scan
// ---------------------------------------------------------------------------

func (sc TypstExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [typstTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < typstTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	syms := sc.symbolTable()

	s := payload.(*typstScannerState)
	lexer.MarkEnd()

	if typstValid(validSymbols, typstTokRecovery) {
		// The external scanner doesn't try any recovery.
		lexer.SetResultSymbol(syms[typstTokRecovery])
		return true
	}

	// IMMEDIATE_SET must be before SPACE and COMMENT
	if typstValid(validSymbols, typstTokImmediateSet) {
		s.immediate = true
		lexer.SetResultSymbol(syms[typstTokImmediateSet])
		return true
	}

	// IDENTIFIER
	if typstValid(validSymbols, typstTokIdentifier) && (typstIsIDStart(lexer.Lookahead()) || lexer.Lookahead() == '_') {
		lexer.Advance(false)
		for typstIsIDContinue(lexer.Lookahead()) || lexer.Lookahead() == '-' {
			lexer.Advance(false)
		}
		s.immediate = true
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokIdentifier])
		return true
	}

	// LABEL
	if typstValid(validSymbols, typstTokLabel) && (typstIsIDContinue(lexer.Lookahead()) || lexer.Lookahead() == '-') {
		lexer.Advance(false)
		lexer.MarkEnd()
		for typstIsIDContinue(lexer.Lookahead()) || lexer.Lookahead() == '-' || lexer.Lookahead() == '.' || lexer.Lookahead() == ':' {
			upTo := lexer.Lookahead() != '.' && lexer.Lookahead() != ':'
			lexer.Advance(false)
			if upTo {
				lexer.MarkEnd()
			}
		}
		s.immediate = true
		lexer.SetResultSymbol(syms[typstTokLabel])
		return true
	}

	// RAW_SPAN_BLOB (C/src/scanner.c:488-493)
	if typstValid(validSymbols, typstTokRawSpanBlob) {
		for lexer.Lookahead() != '`' && !lexer.EOF() {
			lexer.Advance(false)
		}
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokRawSpanBlob])
		return true
	}

	// RAW_LANG
	if typstValid(validSymbols, typstTokRawLang) && (lexer.Lookahead() == '_' || typstIsIDStart(lexer.Lookahead())) {
		lexer.Advance(false)
		for lexer.Lookahead() == '-' || typstIsIDContinue(lexer.Lookahead()) {
			lexer.Advance(false)
		}
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokRawLang])
		return true
	}

	// RAW_BLCK_LDLM (raw block left delimiter: ``` or more)
	if typstValid(validSymbols, typstTokRawBlckLdlm) && lexer.Lookahead() == '`' {
		lexer.Advance(false)
		if lexer.Lookahead() != '`' {
			return false
		}
		lexer.Advance(false)
		if lexer.Lookahead() != '`' {
			return false
		}
		lexer.Advance(false)
		level := uint8(3)
		for lexer.Lookahead() == '`' {
			lexer.Advance(false)
			level++
		}
		s.rawLevel = level
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokRawBlckLdlm])
		return true
	}

	// RAW_BLCK_BLOB (C/src/scanner.c:518-534)
	if typstValid(validSymbols, typstTokRawBlckBlob) {
		for !lexer.EOF() {
			level := uint8(0)
			for lexer.Lookahead() == '`' {
				lexer.Advance(false)
				level++
				if level == s.rawLevel {
					lexer.SetResultSymbol(syms[typstTokRawBlckBlob])
					return true
				}
			}
			lexer.Advance(false)
			lexer.MarkEnd()
		}
		return false
	}

	// RAW_BLCK_RDLM (raw block right delimiter)
	if typstValid(validSymbols, typstTokRawBlckRdlm) {
		for i := uint8(0); i < s.rawLevel; i++ {
			if lexer.Lookahead() != '`' {
				return false
			}
			lexer.Advance(false)
		}
		s.rawLevel = 0
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokRawBlckRdlm])
		return true
	}

	// URL
	if typstValid(validSymbols, typstTokURL) {
		s.worker = s.worker[:0]
		const urlBrack = 0
		const urlParen = 1
		for {
			c := lexer.Lookahead()
			wLen := len(s.worker)
			if (c >= 'a' && c <= 'z') ||
				(c >= 'A' && c <= 'Z') ||
				(c >= '0' && c <= '9') ||
				c == '!' || c == '#' || c == '$' || c == '%' ||
				c == '&' || c == '*' || c == '+' || c == ',' ||
				c == '-' || c == '.' || c == '/' || c == ':' ||
				c == ';' || c == '=' || c == '?' || c == '@' ||
				c == '_' || c == '~' || c == '\'' {
				lexer.Advance(false)
				continue
			} else if c == '[' {
				s.worker = append(s.worker, urlBrack)
				lexer.Advance(false)
				continue
			} else if c == '(' {
				s.worker = append(s.worker, urlParen)
				lexer.Advance(false)
				continue
			} else if c == ']' && wLen > 0 && s.worker[wLen-1] == urlBrack {
				s.worker = s.worker[:wLen-1]
				lexer.Advance(false)
				continue
			} else if c == ')' && wLen > 0 && s.worker[wLen-1] == urlParen {
				s.worker = s.worker[:wLen-1]
				lexer.Advance(false)
				continue
			} else {
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokURL])
				return true
			}
		}
	}

	// TERMINATION: end of strong, emph, content, item line, term line, heading line
	if typstValid(validSymbols, typstTokTermination) {
		term := s.termination(lexer, validSymbols, 0)
		switch term {
		case typstTermInclusive:
			lexer.Advance(false)
			lexer.MarkEnd()
			if s.containerAt(0) != typstContainerBracket {
				s.dedent()
			}
			s.containerPop()
			lexer.SetResultSymbol(syms[typstTokTermination])
			return true
		case typstTermExclusive:
			s.containerPop()
			lexer.SetResultSymbol(syms[typstTokTermination])
			return true
		}
	}

	// STRING_BLOB (must be before SPACE and COMMENT, C/src/scanner.c:612-617)
	if typstValid(validSymbols, typstTokStringBlob) {
		if !lexer.EOF() && lexer.Lookahead() != '\\' && lexer.Lookahead() != '"' {
			lexer.Advance(false)
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokStringBlob])
			return true
		}
	}

	// UNIT (suffix to number literal)
	if typstValid(validSymbols, typstTokUnit) && s.immediate {
		if lexer.Lookahead() == '%' {
			lexer.Advance(false)
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokUnit])
			return true
		}
		if lexer.Lookahead() >= 'a' && lexer.Lookahead() <= 'z' {
			lexer.Advance(false)
			for lexer.Lookahead() >= 'a' && lexer.Lookahead() <= 'z' {
				lexer.Advance(false)
			}
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokUnit])
			return true
		}
	}

	// INLINED_ITEM_END (complex multi-branch token)
	if typstValid(validSymbols, typstTokInlinedItemEnd) {
		if s.immediate {
			if typstValid(validSymbols, typstTokImmediateBrack) && lexer.Lookahead() == '[' {
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokImmediateBrack])
				return true
			}
			if typstValid(validSymbols, typstTokImmediateParen) && lexer.Lookahead() == '(' {
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokImmediateParen])
				return true
			}
		}
		if typstValid(validSymbols, typstTokElse) {
			if typstParseSpace(s, lexer, syms[typstTokSpace]) {
				return true
			}
			if typstParseComment(s, lexer, syms[typstTokComment]) {
				return true
			}
			if lexer.Lookahead() != 'e' {
				lexer.SetResultSymbol(syms[typstTokInlinedItemEnd])
				return true
			}
			lexer.Advance(false)
			if lexer.Lookahead() != 'l' {
				lexer.SetResultSymbol(syms[typstTokInlinedItemEnd])
				return true
			}
			lexer.Advance(false)
			if lexer.Lookahead() != 's' {
				lexer.SetResultSymbol(syms[typstTokInlinedItemEnd])
				return true
			}
			lexer.Advance(false)
			if lexer.Lookahead() != 'e' {
				lexer.SetResultSymbol(syms[typstTokInlinedItemEnd])
				return true
			}
			lexer.Advance(false)
			if !typstIsIDContinue(lexer.Lookahead()) && lexer.Lookahead() != '-' {
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokElse])
				return true
			}
			lexer.SetResultSymbol(syms[typstTokInlinedItemEnd])
			return true
		}

		if lexer.Lookahead() == '.' {
			lexer.Advance(false)
			if lexer.Lookahead() == '_' {
				// Test 361 and 362
				lexer.Advance(false)
				if typstIsIDContinue(lexer.Lookahead()) || lexer.Lookahead() == '-' {
					return false
				}
			} else if typstIsIDStart(lexer.Lookahead()) {
				return false
			}
			lexer.SetResultSymbol(syms[typstTokInlinedItemEnd])
			return true
		}

		if lexer.Lookahead() == ';' {
			lexer.Advance(false)
			lexer.MarkEnd()
		}

		lexer.SetResultSymbol(syms[typstTokInlinedItemEnd])
		return true
	}

	// SPACE
	if typstParseSpace(s, lexer, syms[typstTokSpace]) {
		return true
	}

	// COMMENT via '/' prefix
	if lexer.Lookahead() == '/' {
		column := lexer.Column()

		// COMMENT
		if typstParseComment(s, lexer, syms[typstTokComment]) {
			return true
		}

		// MATH_FRAC
		if typstValid(validSymbols, typstTokMathFrac) {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokMathFrac])
			return true
		}

		if typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) {
			if typstValid(validSymbols, typstTokLineStartCheck) {
				lexer.SetResultSymbol(syms[typstTokLineStartCheck])
				s.lineStart = true
				return true
			}
			if typstValid(validSymbols, typstTokTerm) && s.lineStart {
				s.lineStart = false
				s.redent(column)
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokTerm])
				return true
			}
		}
	}

	// LINE_START_CHECK (C/src/scanner.c:731-768)
	if typstValid(validSymbols, typstTokLineStartCheck) {
		if lexer.Lookahead() == '=' {
			for lexer.Lookahead() == '=' {
				lexer.Advance(false)
			}
			if typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) || lexer.EOF() {
				s.lineStart = true
			}
		} else if lexer.Lookahead() == '-' || lexer.Lookahead() == '+' {
			lexer.Advance(false)
			if typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) || lexer.EOF() {
				s.lineStart = true
			}
		} else if lexer.Lookahead() >= '0' && lexer.Lookahead() <= '9' {
			for lexer.Lookahead() >= '0' && lexer.Lookahead() <= '9' {
				lexer.Advance(false)
			}
			if lexer.Lookahead() == '.' {
				lexer.Advance(false)
				if typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) || lexer.EOF() {
					s.lineStart = true
				}
			}
		}
		lexer.SetResultSymbol(syms[typstTokLineStartCheck])
		return true
	}

	// IMMEDIATE tokens (must be after SPACE and COMMENT)
	if s.immediate {
		if typstValid(validSymbols, typstTokImmediateBrack) && lexer.Lookahead() == '[' {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokImmediateBrack])
			return true
		}
		if typstValid(validSymbols, typstTokImmediateParen) && lexer.Lookahead() == '(' {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokImmediateParen])
			return true
		}
		if typstValid(validSymbols, typstTokImmediateIdent) && (typstIsIDStart(lexer.Lookahead()) || lexer.Lookahead() == '_') {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokImmediateIdent])
			return true
		}
		if typstValid(validSymbols, typstTokImmMathCall) && lexer.Lookahead() == '(' {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokImmMathCall])
			return true
		}
		if typstValid(validSymbols, typstTokImmMathApply) && (lexer.Lookahead() == '(' || lexer.Lookahead() == '[' || lexer.Lookahead() == '{') {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokImmMathApply])
			return true
		}
		if typstValid(validSymbols, typstTokImmMathPrime) && lexer.Lookahead() == '\'' {
			lexer.Advance(false)
			for lexer.Lookahead() == '\'' {
				lexer.Advance(false)
			}
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokImmMathPrime])
			return true
		}
		if typstValid(validSymbols, typstTokImmMathField) && lexer.Lookahead() == '.' {
			lexer.Advance(false)
			if typstIsIDStart(lexer.Lookahead()) {
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokImmMathField])
				return true
			}
			return false
		}
	}

	// SECTION
	if typstValid(validSymbols, typstTokSection) {
		s.containerPush(uint32(typstContainerSection) + uint32(s.headingLevel))
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokSection])
		return true
	}

	// BARRIER
	if typstValid(validSymbols, typstTokBarrier) {
		s.containerPush(typstContainerBarrier)
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokBarrier])
		return true
	}

	// CONTENT [
	if typstValid(validSymbols, typstTokContent) && lexer.Lookahead() == '[' {
		lexer.Advance(false)
		s.indent(0)
		s.containerPush(typstContainerContent)
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokContent])
		return true
	}

	// STRONG *
	if typstValid(validSymbols, typstTokStrong) && lexer.Lookahead() == '*' {
		lexer.Advance(false)
		s.indent(0)
		s.containerPush(typstContainerStrong)
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokStrong])
		return true
	}

	// EMPH _
	if typstValid(validSymbols, typstTokEmph) && lexer.Lookahead() == '_' {
		lexer.Advance(false)
		s.indent(0)
		s.containerPush(typstContainerEmph)
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokEmph])
		return true
	}

	// BRACKET [
	if typstValid(validSymbols, typstTokBracket) && lexer.Lookahead() == '[' {
		lexer.Advance(false)
		s.containerPush(typstContainerBracket)
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokBracket])
		return true
	}

	// HEADINGS (=, ==, ===, etc.)
	if s.lineStart && typstValid(validSymbols, typstTokHead1) && lexer.Lookahead() == '=' {
		lexer.Advance(false)
		count := 1
		for lexer.Lookahead() == '=' {
			lexer.Advance(false)
			count++
		}
		if typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) || lexer.EOF() {
			// Check if we need to terminate a section first.
			if len(s.containers) > 0 && s.containerAt(0) >= typstContainerSection {
				level := int(s.containerAt(0)) - typstContainerSection
				if count <= level {
					s.containerPop()
					lexer.SetResultSymbol(syms[typstTokTermination])
					return true
				}
			}
			s.headingLevel = uint8(count)
			s.lineStart = false
			var sym gotreesitter.Symbol
			switch count {
			case 1:
				sym = syms[typstTokHead1]
			case 2:
				sym = syms[typstTokHead2]
			case 3:
				sym = syms[typstTokHead3]
			case 4:
				sym = syms[typstTokHead4]
			case 5:
				sym = syms[typstTokHead5]
			default:
				sym = syms[typstTokHeadP]
			}
			lexer.MarkEnd()
			lexer.SetResultSymbol(sym)
			return true
		}
		return false
	}

	// ITEM (- or + or 1.)
	if s.lineStart && typstValid(validSymbols, typstTokItem) {
		if lexer.Lookahead() == '-' || lexer.Lookahead() == '+' {
			column := lexer.Column()
			lexer.Advance(false)
			if typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) || lexer.EOF() {
				s.lineStart = false
				s.redent(column)
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokItem])
				return true
			}
			return false
		}
		if lexer.Lookahead() >= '0' && lexer.Lookahead() <= '9' {
			column := lexer.Column()
			lexer.Advance(false)
			for lexer.Lookahead() >= '0' && lexer.Lookahead() <= '9' {
				lexer.Advance(false)
			}
			if lexer.Lookahead() == '.' {
				lexer.Advance(false)
				if typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) || lexer.EOF() {
					s.lineStart = false
					s.redent(column)
					lexer.MarkEnd()
					lexer.SetResultSymbol(syms[typstTokItem])
					return true
				}
			}
			return false
		}
	}

	// ANTI_MARKUP
	if typstValid(validSymbols, typstTokAntiMarkup) && typstIsWordPart(lexer.Lookahead()) {
		lexer.Advance(false)
		if lexer.Lookahead() != '_' && lexer.Lookahead() != '*' {
			return false
		}
		lexer.Advance(false)
		if !typstIsWordPart(lexer.Lookahead()) {
			return false
		}
		lexer.Advance(false)
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokAntiMarkup])
		return true
	}

	// MATH_IDENT / MATH_LETTER
	if typstValid(validSymbols, typstTokMathIdent) && typstIsIDStart(lexer.Lookahead()) {
		lexer.Advance(false)
		if typstValid(validSymbols, typstTokMathLetter) && (lexer.Lookahead() == '_' || !typstIsIDContinue(lexer.Lookahead())) {
			s.immediate = true
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokMathLetter])
			return true
		}
		for lexer.Lookahead() != '_' && typstIsIDContinue(lexer.Lookahead()) {
			lexer.Advance(false)
		}
		s.immediate = true
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[typstTokMathIdent])
		return true
	}

	// MATH_GROUP_END
	if typstValid(validSymbols, typstTokMathGroupEnd) {
		if lexer.Lookahead() == ')' || lexer.Lookahead() == ']' || lexer.Lookahead() == '}' {
			lexer.Advance(false)
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokMathGroupEnd])
			return true
		}
		if lexer.Lookahead() == '$' {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokMathGroupEnd])
			return true
		}
		if lexer.Lookahead() == '|' {
			lexer.Advance(false)
			if lexer.Lookahead() != ']' {
				return false
			}
			lexer.Advance(false)
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokMathGroupEnd])
			return true
		}
	}

	// ELSE (standalone, not in INLINED_ITEM_END context)
	if typstValid(validSymbols, typstTokElse) {
		if typstValid(validSymbols, typstTokBlockedExprEnd) {
			lexer.SetResultSymbol(syms[typstTokBlockedExprEnd])
			for typstIsSP(lexer.Lookahead()) || typstIsLB(lexer.Lookahead()) {
				lexer.Advance(false)
			}
			if lexer.Lookahead() != 'e' {
				return true
			}
			lexer.Advance(false)
			if lexer.Lookahead() != 'l' {
				return true
			}
			lexer.Advance(false)
			if lexer.Lookahead() != 's' {
				return true
			}
			lexer.Advance(false)
			if lexer.Lookahead() != 'e' {
				return true
			}
			lexer.Advance(false)
			if lexer.Lookahead() == '[' || lexer.Lookahead() == '{' || lexer.Lookahead() == '/' || typstIsSP(lexer.Lookahead()) {
				lexer.MarkEnd()
				lexer.SetResultSymbol(syms[typstTokElse])
				return true
			}
			return true
		}
		// standalone else
		if lexer.Lookahead() != 'e' {
			return false
		}
		lexer.Advance(false)
		if lexer.Lookahead() != 'l' {
			return false
		}
		lexer.Advance(false)
		if lexer.Lookahead() != 's' {
			return false
		}
		lexer.Advance(false)
		if lexer.Lookahead() != 'e' {
			return false
		}
		lexer.Advance(false)
		if lexer.Lookahead() == '[' || lexer.Lookahead() == '{' || lexer.Lookahead() == '/' || typstIsSP(lexer.Lookahead()) {
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokElse])
			return true
		}
		return false
	}

	// BLOCKED_EXPR_END (without ELSE)
	if typstValid(validSymbols, typstTokBlockedExprEnd) {
		if lexer.Lookahead() == '}' {
			lexer.SetResultSymbol(syms[typstTokBlockedExprEnd])
			return true
		}
		if lexer.Lookahead() == ';' {
			lexer.Advance(false)
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokBlockedExprEnd])
			return true
		}
		if typstIsLB(lexer.Lookahead()) {
			lexer.MarkEnd()
			lexer.Advance(false)
			for typstIsLB(lexer.Lookahead()) || typstIsSP(lexer.Lookahead()) {
				lexer.Advance(false)
			}
			if lexer.Lookahead() == '.' {
				return false
			}
			lexer.SetResultSymbol(syms[typstTokBlockedExprEnd])
			return true
		}
		return false
	}

	// INLINED_STMT_END
	if typstValid(validSymbols, typstTokInlinedStmtEnd) {
		for typstIsSP(lexer.Lookahead()) {
			lexer.Advance(false)
		}
		if lexer.Lookahead() == ';' {
			lexer.Advance(false)
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[typstTokInlinedStmtEnd])
			return true
		}
		if lexer.EOF() || lexer.Lookahead() == ']' {
			lexer.SetResultSymbol(syms[typstTokInlinedStmtEnd])
			return true
		}
		if typstIsLB(lexer.Lookahead()) {
			lexer.SetResultSymbol(syms[typstTokInlinedStmtEnd])
			return true
		}
		return false
	}

	// INDENT / DEDENT
	if typstValid(validSymbols, typstTokIndent) || typstValid(validSymbols, typstTokDedent) {
		for typstIsLB(lexer.Lookahead()) || typstIsSP(lexer.Lookahead()) {
			lexer.Advance(false)
		}

		// when a container terminates
		if s.termination(lexer, validSymbols, 0) != typstTermNone {
			if typstValid(validSymbols, typstTokDedent) {
				s.dedent()
				lexer.SetResultSymbol(syms[typstTokDedent])
				return true
			}
			return false
		}

		column := lexer.Column()
		if len(s.indentation) == 0 {
			return false
		}

		if lexer.Lookahead() == ']' {
			if typstValid(validSymbols, typstTokDedent) {
				s.dedent()
				lexer.SetResultSymbol(syms[typstTokDedent])
				return true
			}
			return false
		}

		indentation := s.indentation[len(s.indentation)-1]

		// indent
		if column > indentation {
			if typstValid(validSymbols, typstTokIndent) {
				s.indent(column)
				lexer.SetResultSymbol(syms[typstTokIndent])
				return true
			}
			return false
		}

		// dedent or redent
		if column < indentation {
			// redent check
			if len(s.indentation) > 1 && typstValid(validSymbols, typstTokRedent) {
				if column > s.indentation[len(s.indentation)-2] {
					s.redent(column)
					lexer.SetResultSymbol(syms[typstTokRedent])
					return true
				}
			}
			// dedent
			if typstValid(validSymbols, typstTokDedent) {
				s.dedent()
				lexer.SetResultSymbol(syms[typstTokDedent])
				return true
			}
			return false
		}

		return false
	}

	return false
}
