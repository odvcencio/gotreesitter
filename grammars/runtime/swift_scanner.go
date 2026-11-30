//go:build !grammar_subset || grammar_subset_swift

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// This file ports tree-sitter-swift's external scanner, src/scanner.c at the
// pinned commit of grammars/languages.lock (alex-pinkus/tree-sitter-swift
// 0.7.4, 171fa3bc3432). Each function names its C function as "C/scanner.c:
// line", and keeps the C control flow: the order of the checks, the swap-remove
// that thins the candidate operators, the fall-through of the terminator
// switch, and the state that the scanner keeps (the number of hashes of the
// raw string it is in, and nothing else).
//
// Two places read the C library. iswspace and iswalnum are read in the C
// locale, as the pinned oracle runs them (the harness never calls setlocale):
// they accept ASCII only. DIRECTIVES[dir][str_idx] in C reads past the end of a
// string literal when the input ends inside a directive name (C/scanner.c:
// 841-865); the port treats every byte past the terminator as a mismatch.

// External token indexes of the Swift grammar (C/scanner.c:9-44; the order of
// the grammar's externals).
const (
	swtTokBlockComment              = iota // 0 BLOCK_COMMENT
	swtTokRawStrPart                       // 1
	swtTokRawStrContinuingIndicator        // 2
	swtTokRawStrEndPart                    // 3
	swtTokImplicitSemi                     // 4
	swtTokExplicitSemi                     // 5
	swtTokArrowOperator                    // 6
	swtTokDotOperator                      // 7
	swtTokConjunctionOperator              // 8
	swtTokDisjunctionOperator              // 9
	swtTokNilCoalescingOperator            // 10
	swtTokDoubleOptional                   // 11
	swtTokEqualSign                        // 12
	swtTokEqEq                             // 13
	swtTokPlusThenWs                       // 14
	swtTokMinusThenWs                      // 15
	swtTokBang                             // 16
	swtTokThrowsKeyword                    // 17
	swtTokRethrowsKeyword                  // 18
	swtTokDefaultKeyword                   // 19
	swtTokWhereKeyword                     // 20
	swtTokElseKeyword                      // 21
	swtTokCatchKeyword                     // 22
	swtTokAsKeyword                        // 23
	swtTokAsQuest                          // 24
	swtTokAsBang                           // 25
	swtTokAsyncKeyword                     // 26
	swtTokCustomOperator                   // 27
	swtTokHashSymbol                       // 28
	swtTokDirectiveIf                      // 29
	swtTokDirectiveElseif                  // 30
	swtTokDirectiveElse                    // 31
	swtTokDirectiveEndif                   // 32
	swtTokFakeTryBang                      // 33
	swtTokenCount                          // 34 TOKEN_COUNT
)

// swtFirstExternalSymbol is the symbol id of the first external token in the
// shipped blob (222 tokens, 34 of them external). It is the default for a
// scanner that no Language bound; ExternalScannerForLanguage binds the real
// ids through the external symbol list.
const swtFirstExternalSymbol gotreesitter.Symbol = 188

// swtDefaultSymTable maps token indexes to the symbol ids of the shipped blob.
var swtDefaultSymTable = func() (t [swtTokenCount]gotreesitter.Symbol) {
	for i := range t {
		t[i] = swtFirstExternalSymbol + gotreesitter.Symbol(i)
	}
	return t
}()

var swiftExternalScannerSpec = ExternalScannerSpec{
	Language:       "swift",
	UpstreamRepo:   "https://github.com/alex-pinkus/tree-sitter-swift",
	UpstreamCommit: "171fa3bc343233fe07f5e17205aaada33d778825",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "d53a541b8aab32c84138a1be8360a9ad2f6e6a6823a79e69c7cc8b957ebbcdb1"},
		{Path: "src/scanner.c", SHA256: "b0abca0bb8d9e34da210ef0fac14f67c4fb40cb2625c4e51bd42ea80ac59d1b1"},
	},
	Externals: []string{
		"multiline_comment",
		"raw_str_part",
		"raw_str_continuing_indicator",
		"raw_str_end_part",
		"_implicit_semi",
		"_explicit_semi",
		"_arrow_operator_custom",
		"_dot_custom",
		"_conjunction_operator_custom",
		"_disjunction_operator_custom",
		"_nil_coalescing_operator_custom",
		"_double_optional_custom",
		"_eq_custom",
		"_eq_eq_custom",
		"_plus_then_ws",
		"_minus_then_ws",
		"_bang_custom",
		"_throws_keyword",
		"_rethrows_keyword",
		"default_keyword",
		"where_keyword",
		"else",
		"catch_keyword",
		"_as_custom",
		"_as_quest_custom",
		"_as_bang_custom",
		"_async_keyword_custom",
		"_custom_operator",
		"_hash_symbol_custom",
		"_directive_if",
		"_directive_elseif",
		"_directive_else",
		"_directive_endif",
		"_fake_try_bang",
	},
}

func init() {
	RegisterExternalScannerSpec(swiftExternalScannerSpec)
	scanmode.RegisterScanner(SwiftExternalScanner{}, (*swtScannerState)(nil), true, func(v any) (any, []byte, bool) {
		s := v.(SwiftExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(SwiftExternalScanner), right.(SwiftExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// ---------- tables (C/scanner.c:46-229) ----------

const swtOperatorCount = 20 // OPERATOR_COUNT, C/scanner.c:46

// Operator indexes (C/scanner.c:49-90, enum OperatorIndex).
const (
	swtOpArrow = iota
	swtOpDot
	swtOpConjunction
	swtOpDisjunction
	swtOpNilCoalescing
	swtOpEqualSign
	swtOpEquality
	swtOpPlusThenWhitespace
	swtOpMinusThenWhitespace
	swtOpBang
	swtOpThrows
	swtOpRethrows
	swtOpDefault
	swtOpWhere
	swtOpElse
	swtOpCatch
	swtOpAs
	swtOpAsQuestion
	swtOpAsBang
	swtOpAsync
)

// swtOperators is OPERATORS, C/scanner.c:92-113.
var swtOperators = [swtOperatorCount]string{
	"->", ".", "&&", "||", "??", "=", "==", "+", "-", "!",
	"throws", "rethrows", "default", "where", "else", "catch", "as", "as?", "as!", "async",
}

// Illegal terminator groups (C/scanner.c:115-120, enum IllegalTerminatorGroup).
const (
	swtAlphanumeric = iota
	swtOperatorSymbols
	swtOperatorOrDot
	swtNonWhitespace
)

// swtOpIllegalTerminators is OP_ILLEGAL_TERMINATORS, C/scanner.c:122-143.
var swtOpIllegalTerminators = [swtOperatorCount]int{
	swtOperatorSymbols, // ->
	swtOperatorOrDot,   // .
	swtOperatorSymbols, // &&
	swtOperatorSymbols, // ||
	swtOperatorSymbols, // ??
	swtOperatorSymbols, // =
	swtOperatorSymbols, // ==
	swtNonWhitespace,   // +
	swtNonWhitespace,   // -
	swtOperatorSymbols, // !
	swtAlphanumeric,    // throws
	swtAlphanumeric,    // rethrows
	swtAlphanumeric,    // default
	swtAlphanumeric,    // where
	swtAlphanumeric,    // else
	swtAlphanumeric,    // catch
	swtAlphanumeric,    // as
	swtOperatorSymbols, // as?
	swtOperatorSymbols, // as!
	swtAlphanumeric,    // async
}

// swtOpSymbols is OP_SYMBOLS, C/scanner.c:145-166.
var swtOpSymbols = [swtOperatorCount]int{
	swtTokArrowOperator, swtTokDotOperator, swtTokConjunctionOperator, swtTokDisjunctionOperator,
	swtTokNilCoalescingOperator, swtTokEqualSign, swtTokEqEq, swtTokPlusThenWs, swtTokMinusThenWs, swtTokBang,
	swtTokThrowsKeyword, swtTokRethrowsKeyword, swtTokDefaultKeyword, swtTokWhereKeyword, swtTokElseKeyword,
	swtTokCatchKeyword, swtTokAsKeyword, swtTokAsQuest, swtTokAsBang, swtTokAsyncKeyword,
}

// swtOpSymbolSuppressor is OP_SYMBOL_SUPPRESSOR, C/scanner.c:168-189: a bit
// per token whose validity suppresses the operator. Only BANG has one.
var swtOpSymbolSuppressor = [swtOperatorCount]uint64{
	swtOpBang: 1 << swtTokFakeTryBang,
}

const swtReservedOpCount = 31 // RESERVED_OP_COUNT, C/scanner.c:191

// swtReservedOps is RESERVED_OPS, C/scanner.c:193-225.
var swtReservedOps = [swtReservedOpCount]string{
	"/", "=", "-", "+", "!", "*", "%", "<", ">", "&", "|", "^", "?", "~", ".", "..", "->",
	"/*", "*/", "+=", "-=", "*=", "/=", "%=", ">>", "<<", "++", "--", "===", "...", "..<",
}

// swtIsCrossSemiToken is is_cross_semi_token, C/scanner.c:227-250.
func swtIsCrossSemiToken(op int) bool {
	switch op {
	case swtTokArrowOperator, swtTokDotOperator, swtTokEqualSign, swtTokEqEq, swtTokPlusThenWs, swtTokMinusThenWs,
		swtTokThrowsKeyword, swtTokRethrowsKeyword, swtTokDefaultKeyword, swtTokWhereKeyword, swtTokElseKeyword,
		swtTokCatchKeyword, swtTokAsKeyword, swtTokAsQuest, swtTokAsBang, swtTokAsyncKeyword, swtTokCustomOperator:
		return true
	}
	return false
}

// swtNonConsumingCrossSemiChars is NON_CONSUMING_CROSS_SEMI_CHARS,
// C/scanner.c:252-255.
var swtNonConsumingCrossSemiChars = [8]rune{'?', ':', '{', '&', '|', '^', '<', '>'}

// Parse directives (C/scanner.c:266-273, enum ParseDirective).
const (
	swtContinueParsingNothingFound = iota
	swtContinueParsingTokenFound
	swtContinueParsingSlashConsumed
	swtStopParsingNothingFound
	swtStopParsingTokenFound
	swtStopParsingEndOfFile
)

// ---------- scanner state (C/scanner.c:275-322) ----------

// swtScannerState is struct ScannerState.
type swtScannerState struct {
	scanmode.Flag
	ongoingRawStrHashCount uint32
}

// SwiftExternalScanner is the Go port of tree-sitter-swift's external scanner.
type SwiftExternalScanner struct {
	symbols         [swtTokenCount]gotreesitter.Symbol
	externalToToken []int
}

func (SwiftExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := SwiftExternalScanner{symbols: swtDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, swiftExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

// Create is tree_sitter_swift_external_scanner_create, C/scanner.c:282-289.
func (SwiftExternalScanner) Create() any { return &swtScannerState{} }

func (SwiftExternalScanner) Destroy(payload any) {}

// Serialize is tree_sitter_swift_external_scanner_serialize,
// C/scanner.c:299-307: the hash count, four bytes, most significant first. A
// buffer under four bytes gets nothing (the runtime's buffer is far larger).
func (SwiftExternalScanner) Serialize(payload any, buf []byte) int {
	if len(buf) < 4 {
		return 0
	}
	hashCount := payload.(*swtScannerState).ongoingRawStrHashCount
	buf[0] = byte(hashCount >> 24)
	buf[1] = byte(hashCount >> 16)
	buf[2] = byte(hashCount >> 8)
	buf[3] = byte(hashCount)
	return 4
}

// Deserialize is tree_sitter_swift_external_scanner_deserialize,
// C/scanner.c:309-327. A buffer under four bytes leaves C state as it is.
// The public scanner resets on an empty snapshot and restores all count bits.
//
// C casts each byte of a `const char *` to uint32_t before it shifts, so a byte
// of 0x80 or more sets every bit above its own position when `char` is signed
// (Linux on x86-64, the platform of the pinned oracle; Linux on arm64 has an
// unsigned `char` and reads the bytes as they are). A hash count of 128 or more
// therefore comes back changed from its serialized form in C-faithful mode.
func (SwiftExternalScanner) Deserialize(payload any, buf []byte) {
	state := payload.(*swtScannerState)
	if len(buf) < 4 {
		if !state.On() {
			state.ongoingRawStrHashCount = 0
		}
		return
	}
	if !state.On() {
		state.ongoingRawStrHashCount = uint32(buf[0])<<24 | uint32(buf[1])<<16 | uint32(buf[2])<<8 | uint32(buf[3])
		return
	}
	signed := func(b byte) uint32 { return uint32(int32(int8(b))) }
	state.ongoingRawStrHashCount = signed(buf[0])<<24 | signed(buf[1])<<16 | signed(buf[2])<<8 | signed(buf[3])
}

// UsesExternalScannerCheckpoints holds: the serialized state is the one value
// that the scanner keeps (C/scanner.c:275-277), and a payload is always four
// bytes, so the empty state is not an empty payload.
func (SwiftExternalScanner) UsesExternalScannerCheckpoints() bool { return true }

// SupportsIncrementalReuse certifies the scanner's state for changed edits:
// the whole state is the hash count, and the checkpoint holds it.
func (SwiftExternalScanner) SupportsIncrementalReuse() bool { return true }

// SupportsIncrementalReuseFromErrorTree stays closed until Swift's recovery
// ownership is certified independently of the scanner's exact state proof.
func (SwiftExternalScanner) SupportsIncrementalReuseFromErrorTree() bool { return false }

// PreservesStateOnScanFailure holds: the state changes only on the two
// returns that report a raw string part (C/scanner.c:925, 932), never on a
// failed scan.
func (SwiftExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (s SwiftExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(s.externalToToken) > 0 {
		var semanticValid [swtTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(s.externalToToken) {
				continue
			}
			tokenIdx := s.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < swtTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	if len(validSymbols) < swtTokenCount {
		var padded [swtTokenCount]bool
		copy(padded[:], validSymbols)
		validSymbols = padded[:]
	}
	return swtScan(payload.(*swtScannerState), lexer, validSymbols, s.symbolTable())
}

func (s SwiftExternalScanner) symbolTable() *[swtTokenCount]gotreesitter.Symbol {
	if s.symbols == ([swtTokenCount]gotreesitter.Symbol{}) {
		return &swtDefaultSymTable
	}
	return &s.symbols
}

// ---------- character classes ----------

// swtIsWSpace is iswspace in the C locale: ASCII white space.
func swtIsWSpace(c rune) bool {
	return c == ' ' || (c >= '\t' && c <= '\r')
}

// swtIsWAlnum is iswalnum in the C locale: ASCII letters and digits.
func swtIsWAlnum(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// swtShouldTreatAsWspace is should_treat_as_wspace, C/scanner.c:333-335.
func swtShouldTreatAsWspace(c rune) bool {
	return swtIsWSpace(c) || c == ';'
}

// swtCharAt is s[i] of a C string: the byte at i, or 0 at the terminator.
func swtCharAt(s string, i int) rune {
	if i < len(s) {
		return rune(s[i])
	}
	return 0
}

// swtAnyReservedOps is any_reserved_ops, C/scanner.c:337-345.
func swtAnyReservedOps(encountered *[swtReservedOpCount]uint8) bool {
	for _, e := range encountered {
		if e == 2 {
			return true
		}
	}
	return false
}

// swtIsLegalCustomOperator is is_legal_custom_operator, C/scanner.c:347-423.
func swtIsLegalCustomOperator(charIdx int, firstChar, curChar rune) bool {
	isFirstChar := charIdx == 0
	switch curChar {
	case '=', '-', '+', '!', '%', '<', '>', '&', '|', '^', '?', '~':
		return true
	case '.':
		// Grammar allows `.` for any operator that starts with `.`
		return isFirstChar || firstChar == '.'
	case '*', '/':
		// `/*` and `//` can't be the start of an operator since they start comments
		return charIdx != 1 || firstChar != '/'
	default:
		if (curChar >= 0x00A1 && curChar <= 0x00A7) ||
			curChar == 0x00A9 ||
			curChar == 0x00AB ||
			curChar == 0x00AC ||
			curChar == 0x00AE ||
			(curChar >= 0x00B0 && curChar <= 0x00B1) ||
			curChar == 0x00B6 ||
			curChar == 0x00BB ||
			curChar == 0x00BF ||
			curChar == 0x00D7 ||
			curChar == 0x00F7 ||
			(curChar >= 0x2016 && curChar <= 0x2017) ||
			(curChar >= 0x2020 && curChar <= 0x2027) ||
			(curChar >= 0x2030 && curChar <= 0x203E) ||
			(curChar >= 0x2041 && curChar <= 0x2053) ||
			(curChar >= 0x2055 && curChar <= 0x205E) ||
			(curChar >= 0x2190 && curChar <= 0x23FF) ||
			(curChar >= 0x2500 && curChar <= 0x2775) ||
			(curChar >= 0x2794 && curChar <= 0x2BFF) ||
			(curChar >= 0x2E00 && curChar <= 0x2E7F) ||
			(curChar >= 0x3001 && curChar <= 0x3003) ||
			(curChar >= 0x3008 && curChar <= 0x3020) ||
			curChar == 0x3030 {
			return true
		} else if (curChar >= 0x0300 && curChar <= 0x036F) ||
			(curChar >= 0x1DC0 && curChar <= 0x1DFF) ||
			(curChar >= 0x20D0 && curChar <= 0x20FF) ||
			(curChar >= 0xFE00 && curChar <= 0xFE0F) ||
			(curChar >= 0xFE20 && curChar <= 0xFE2F) ||
			(curChar >= 0xE0100 && curChar <= 0xE01EF) {
			return !isFirstChar
		}
		return false
	}
}

// swtCollectFixedOperatorCandidates is collect_fixed_operator_candidates,
// C/scanner.c:425-540. It returns the candidates in C's order.
func swtCollectFixedOperatorCandidates(character rune, valid []bool, candidates *[4]uint8) uint32 {
	var count uint32
	add := func(op int) {
		candidates[count] = uint8(op)
		count++
	}
	switch character {
	case '-':
		if valid[swtTokArrowOperator] {
			add(swtOpArrow)
		}
		if valid[swtTokMinusThenWs] {
			add(swtOpMinusThenWhitespace)
		}
	case '.':
		if valid[swtTokDotOperator] {
			add(swtOpDot)
		}
	case '&':
		if valid[swtTokConjunctionOperator] {
			add(swtOpConjunction)
		}
	case '|':
		if valid[swtTokDisjunctionOperator] {
			add(swtOpDisjunction)
		}
	case '?':
		if valid[swtTokNilCoalescingOperator] || valid[swtTokDoubleOptional] {
			add(swtOpNilCoalescing)
		}
	case '=':
		if valid[swtTokEqualSign] {
			add(swtOpEqualSign)
		}
		if valid[swtTokEqEq] {
			add(swtOpEquality)
		}
	case '+':
		if valid[swtTokPlusThenWs] {
			add(swtOpPlusThenWhitespace)
		}
	case '!':
		if valid[swtTokBang] {
			add(swtOpBang)
		}
	case 't':
		if valid[swtTokThrowsKeyword] {
			add(swtOpThrows)
		}
	case 'r':
		if valid[swtTokRethrowsKeyword] {
			add(swtOpRethrows)
		}
	case 'd':
		if valid[swtTokDefaultKeyword] {
			add(swtOpDefault)
		}
	case 'w':
		if valid[swtTokWhereKeyword] {
			add(swtOpWhere)
		}
	case 'e':
		if valid[swtTokElseKeyword] {
			add(swtOpElse)
		}
	case 'c':
		if valid[swtTokCatchKeyword] {
			add(swtOpCatch)
		}
	case 'a':
		if valid[swtTokAsKeyword] {
			add(swtOpAs)
		}
		if valid[swtTokAsQuest] {
			add(swtOpAsQuestion)
		}
		if valid[swtTokAsBang] {
			add(swtOpAsBang)
		}
		if valid[swtTokAsyncKeyword] {
			add(swtOpAsync)
		}
	}
	return count
}

// swtEatOperators is eat_operators, C/scanner.c:542-760. It returns whether it
// found a token and which one.
func swtEatOperators(lexer *gotreesitter.ExternalLexer, valid []bool, markEnd, tokenIsImmediate bool, priorChar rune) (bool, int) {
	firstChar := priorChar
	if priorChar == 0 {
		firstChar = lexer.Lookahead()
	}
	possibleCustomOperator := valid[swtTokCustomOperator] && swtIsLegalCustomOperator(0, firstChar, firstChar)
	var possibleOperators [4]uint8
	possibleOperatorCount := swtCollectFixedOperatorCandidates(firstChar, valid, &possibleOperators)
	if possibleOperatorCount == 0 && !possibleCustomOperator {
		return false, 0
	}

	var reservedOperators [swtReservedOpCount]uint8
	if possibleCustomOperator {
		for opIdx := 0; opIdx < swtReservedOpCount; opIdx++ {
			if swtCharAt(swtReservedOps[opIdx], 0) == firstChar {
				reservedOperators[opIdx] = 1
			}
		}
	}

	lastExaminedChar := firstChar

	strIdx := 0
	if priorChar != 0 {
		strIdx = 1
	}
	fullMatch := -1
	for {
		candidateIdx := uint32(0)
		for candidateIdx < possibleOperatorCount {
			opIdx := int(possibleOperators[candidateIdx])

			if swtCharAt(swtOperators[opIdx], strIdx) == 0 {
				// Make sure that the operator is allowed to have the next character as its lookahead.
				illegalTerminators := swtOpIllegalTerminators[opIdx]
				la := lexer.Lookahead()
				// C/scanner.c:597-633: a switch whose cases fall through; a `break`
				// leaves the switch with the operator rejected.
				rejected := false
				switch la {
				case '/', '=', '-', '+', '!', '*', '%', '<', '>', '&', '|', '^', '?', '~':
					if illegalTerminators == swtOperatorSymbols {
						rejected = true
						break
					}
					fallthrough
				case '.':
					if !rejected && illegalTerminators == swtOperatorOrDot {
						rejected = true
						break
					}
					fallthrough
				default:
					if !rejected {
						if swtIsWAlnum(la) && illegalTerminators == swtAlphanumeric {
							break
						}
						if !swtIsWSpace(la) && illegalTerminators == swtNonWhitespace {
							break
						}
						fullMatch = opIdx
						if markEnd {
							lexer.MarkEnd()
						}
					}
				}

				possibleOperatorCount--
				possibleOperators[candidateIdx] = possibleOperators[possibleOperatorCount]
				continue
			}

			if swtCharAt(swtOperators[opIdx], strIdx) != lexer.Lookahead() {
				possibleOperatorCount--
				possibleOperators[candidateIdx] = possibleOperators[possibleOperatorCount]
				continue
			}

			candidateIdx++
		}

		if possibleCustomOperator {
			la := lexer.Lookahead()
			for opIdx := 0; opIdx < swtReservedOpCount; opIdx++ {
				if reservedOperators[opIdx] == 0 {
					continue
				}
				if swtCharAt(swtReservedOps[opIdx], strIdx) == 0 {
					reservedOperators[opIdx] = 0
					continue
				}
				if swtCharAt(swtReservedOps[opIdx], strIdx) != la {
					reservedOperators[opIdx] = 0
					continue
				}
				if swtCharAt(swtReservedOps[opIdx], strIdx+1) == 0 {
					reservedOperators[opIdx] = 2
					continue
				}
			}
		}

		possibleCustomOperator = possibleCustomOperator && swtIsLegalCustomOperator(strIdx, firstChar, lexer.Lookahead())

		encounteredOps := possibleOperatorCount
		if encounteredOps == 0 {
			if !possibleCustomOperator {
				break
			} else if markEnd && fullMatch == -1 {
				lexer.MarkEnd()
			}
		}

		lastExaminedChar = lexer.Lookahead()
		lexer.Advance(false)
		strIdx++

		if encounteredOps == 0 && !swtIsLegalCustomOperator(strIdx, firstChar, lexer.Lookahead()) {
			break
		}
	}

	if fullMatch != -1 {
		// We have a match -- first see if that match has a symbol that suppresses it. For example, in `try!`, we do not
		// want to emit the `!` as a symbol in our scanner, because we want the parser to have the chance to parse it as
		// an immediate token.
		suppressingSymbols := swtOpSymbolSuppressor[fullMatch]
		if suppressingSymbols != 0 {
			for suppressor := uint64(0); suppressor < swtTokenCount; suppressor++ {
				if suppressingSymbols&(1<<suppressor) == 0 {
					continue
				}
				// The suppressing symbol is valid in this position, so skip it.
				if valid[suppressor] {
					return false, 0
				}
			}
		}
		matchedSymbol := swtOpSymbols[fullMatch]
		if matchedSymbol == swtTokNilCoalescingOperator && valid[swtTokDoubleOptional] {
			if !tokenIsImmediate && !valid[swtTokNilCoalescingOperator] {
				return false, 0
			}
			if tokenIsImmediate {
				matchedSymbol = swtTokDoubleOptional
			} else {
				matchedSymbol = swtTokNilCoalescingOperator
			}
		}
		return true, matchedSymbol
	}

	if possibleCustomOperator && !swtAnyReservedOps(&reservedOperators) {
		if (lastExaminedChar != '<' || swtIsWSpace(lexer.Lookahead())) && markEnd {
			lexer.MarkEnd()
		}
		return true, swtTokCustomOperator
	}

	return false, 0
}

// swtEatComment is eat_comment, C/scanner.c:762-826.
func swtEatComment(lexer *gotreesitter.ExternalLexer, markEnd bool) (directive int, symbol int) {
	if lexer.Lookahead() != '/' {
		return swtContinueParsingNothingFound, 0
	}

	lexer.Advance(false)

	if lexer.Lookahead() != '*' {
		return swtContinueParsingSlashConsumed, 0
	}

	lexer.Advance(false)

	afterStar := false
	nestingDepth := 1
	for {
		switch lexer.Lookahead() {
		case 0:
			return swtStopParsingEndOfFile, 0
		case '*':
			lexer.Advance(false)
			afterStar = true
		case '/':
			if afterStar {
				lexer.Advance(false)
				afterStar = false
				nestingDepth--
				if nestingDepth == 0 {
					if markEnd {
						lexer.MarkEnd()
					}
					return swtStopParsingTokenFound, swtTokBlockComment
				}
			} else {
				lexer.Advance(false)
				afterStar = false
				if lexer.Lookahead() == '*' {
					nestingDepth++
					lexer.Advance(false)
				}
			}
		default:
			lexer.Advance(false)
			afterStar = false
		}
	}
}

// swtEatWhitespace is eat_whitespace, C/scanner.c:828-987.
func swtEatWhitespace(lexer *gotreesitter.ExternalLexer, valid []bool) (directive int, symbol int) {
	wsDirective := swtContinueParsingNothingFound
	semiIsValid := valid[swtTokImplicitSemi] && valid[swtTokExplicitSemi]
	var lookahead rune
	for {
		lookahead = lexer.Lookahead()
		if !swtShouldTreatAsWspace(lookahead) {
			break
		}
		if lookahead == ';' {
			if semiIsValid {
				wsDirective = swtStopParsingTokenFound
				lexer.Advance(false)
			}

			break
		}

		lexer.Advance(true)

		lexer.MarkEnd()

		if wsDirective == swtContinueParsingNothingFound && (lookahead == '\n' || lookahead == '\r') {
			wsDirective = swtContinueParsingTokenFound
		}
	}

	anyComment := swtContinueParsingNothingFound
	if wsDirective == swtContinueParsingTokenFound && lookahead == '/' {
		hasSeenSingleComment := false
		for lexer.Lookahead() == '/' {
			// It's possible that this is a comment - start an exploratory mission to find out, and if it is, look for what
			// comes after it. We care about what comes after it for the purpose of suppressing the newline.
			var multilineCommentResult int
			anyComment, multilineCommentResult = swtEatComment(lexer, false)
			if anyComment == swtStopParsingTokenFound {
				// This is a multiline comment. This scanner should be parsing those, so we might want to bail out and
				// emit it instead. However, we only want to do that if we haven't advanced through a _single_ line
				// comment on the way - otherwise that will get lumped into this.
				if !hasSeenSingleComment {
					lexer.MarkEnd()
					return swtStopParsingTokenFound, multilineCommentResult
				}
			} else if anyComment == swtStopParsingEndOfFile {
				return swtStopParsingEndOfFile, 0
			} else if anyComment == swtContinueParsingSlashConsumed {
				// We accidentally ate a slash -- we should actually bail out, say we saw nothing, and let the next pass
				// take it from after the newline.
				return swtContinueParsingSlashConsumed, 0
			} else if lexer.Lookahead() == '/' {
				// There wasn't a multiline comment, which we know means that the comment parser ate its `/` and then
				// bailed out. If it had seen anything comment-like after that first `/` it would have continued going
				// and eventually had a well-formed comment or an EOF. Thus, if we're currently looking at a `/`, it's
				// the second one of those and it means we have a single-line comment.
				hasSeenSingleComment = true
				for lexer.Lookahead() != '\n' && lexer.Lookahead() != 0 {
					lexer.Advance(true)
				}
			} else if swtIsWSpace(lexer.Lookahead()) {
				// We didn't see any type of comment - in fact, we saw an operator that we don't normally treat as an
				// operator. Still, this is a reason to stop parsing.
				return swtStopParsingNothingFound, 0
			}

			// If we skipped through some comment, we're at whitespace now, so advance.
			for swtIsWSpace(lexer.Lookahead()) {
				anyComment = swtContinueParsingNothingFound // We're advancing, so clear out the comment
				lexer.Advance(true)
			}
		}

		sawOperator, _ := swtEatOperators(lexer, valid, false, false, 0)
		if sawOperator {
			// The operator we saw should suppress the newline, so bail out.
			return swtStopParsingNothingFound, 0
		}
		// Promote the implicit newline to an explicit one so we don't check for operators again.
		symbol = swtTokImplicitSemi
		wsDirective = swtStopParsingTokenFound
	}

	// Let's consume operators that can live after a "semicolon" style newline. Before we do that, though, we want to
	// check for a set of characters that we do not consume, but that still suppress the semi.
	if wsDirective == swtContinueParsingTokenFound {
		for _, c := range swtNonConsumingCrossSemiChars {
			if c == lookahead {
				return swtContinueParsingNothingFound, symbol
			}
		}
	}

	if semiIsValid && wsDirective != swtContinueParsingNothingFound {
		// If the upcoming token is a compiler directive that is valid in this parse state, prefer emitting the
		// directive over an implicit semicolon (C/scanner.c:949-961).
		directiveIsValid := valid[swtTokDirectiveIf] || valid[swtTokDirectiveElseif] ||
			valid[swtTokDirectiveElse] || valid[swtTokDirectiveEndif]
		if lookahead == '#' && directiveIsValid {
			return swtContinueParsingNothingFound, symbol
		}

		if lookahead == ';' {
			symbol = swtTokExplicitSemi
		} else {
			symbol = swtTokImplicitSemi
		}
		return wsDirective, symbol
	}

	return swtContinueParsingNothingFound, symbol
}

// swtDirectives is DIRECTIVES, C/scanner.c:991-996; swtDirectiveSymbols is
// DIRECTIVE_SYMBOLS, C/scanner.c:998-1003.
var swtDirectives = [4]string{"if", "elseif", "else", "endif"}

var swtDirectiveSymbols = [4]int{swtTokDirectiveIf, swtTokDirectiveElseif, swtTokDirectiveElse, swtTokDirectiveEndif}

// swtFindPossibleCompilerDirective is find_possible_compiler_directive,
// C/scanner.c:1005-1052. C reads DIRECTIVES[dir][str_idx] past a string's
// terminator when the input ends inside a name; the port reads -2 there, which
// no lookahead equals, so the candidate drops at its first byte past the end.
func swtFindPossibleCompilerDirective(lexer *gotreesitter.ExternalLexer) int {
	var possibleDirectives [4]bool
	for i := range possibleDirectives {
		possibleDirectives[i] = true
	}

	strIdx := 0
	fullMatch := -1
	for {
		for dirIdx := 0; dirIdx < 4; dirIdx++ {
			if !possibleDirectives[dirIdx] {
				continue
			}

			var expectedChar rune
			if strIdx > len(swtDirectives[dirIdx]) {
				expectedChar = -2
			} else {
				expectedChar = swtCharAt(swtDirectives[dirIdx], strIdx)
			}
			if expectedChar == 0 {
				fullMatch = dirIdx
				lexer.MarkEnd()
			}

			if expectedChar != lexer.Lookahead() {
				possibleDirectives[dirIdx] = false
				continue
			}
		}

		matchCount := 0
		for dirIdx := 0; dirIdx < 4; dirIdx++ {
			if possibleDirectives[dirIdx] {
				matchCount++
			}
		}

		if matchCount == 0 {
			break
		}

		lexer.Advance(false)
		strIdx++
	}

	if fullMatch == -1 {
		// No compiler directive found, so just match the starting symbol
		return swtTokHashSymbol
	}

	return swtDirectiveSymbols[fullMatch]
}

// swtEatRawStrPart is eat_raw_str_part, C/scanner.c:1054-1163.
func swtEatRawStrPart(state *swtScannerState, lexer *gotreesitter.ExternalLexer, valid []bool) (bool, int) {
	hashCount := state.ongoingRawStrHashCount
	if !valid[swtTokRawStrPart] {
		return false, 0
	} else if hashCount == 0 {
		// If this is a raw_str_part, it's the first one - look for hashes
		for lexer.Lookahead() == '#' {
			hashCount++
			lexer.Advance(false)
		}

		if hashCount == 0 {
			return false, 0
		}

		if lexer.Lookahead() == '"' {
			lexer.Advance(false)
		} else if hashCount == 1 {
			lexer.MarkEnd()
			return true, swtFindPossibleCompilerDirective(lexer)
		} else {
			return false, 0
		}
	} else if valid[swtTokRawStrContinuingIndicator] {
		// This is the end of an interpolation - now it's another raw_str_part. This is a synthetic marker to tell us
		// that the grammar just consumed a `(` symbol to close a raw interpolation (since we don't want to fire on
		// every `(` in existence). We don't have anything to do except continue.
	} else {
		return false, 0
	}

	// We're in a state where anything other than `hash_count` hash symbols in a row should be eaten and is part of a
	// string. The last character _before_ the hashes will tell us what happens next. We do not consume every character
	// we visit: if we see a `\#(` with the appropriate number of hash symbols, we end _before_ that sequence.
	for lexer.Lookahead() != 0 {
		lastChar := uint8(0) // uint8_t last_char: C keeps the low byte of the lookahead
		lexer.MarkEnd()      // We always want to parse thru the start of the string so far
		// Advance through anything that isn't a hash symbol, because we want to count those.
		for lexer.Lookahead() != '#' && lexer.Lookahead() != 0 {
			lastChar = uint8(lexer.Lookahead())
			lexer.Advance(false)
			if lastChar != '\\' || lexer.Lookahead() == '\\' {
				// Mark a new end, but only if we didn't just advance past a `\` symbol, since we don't want to consume
				// it. Exception: a `\` right after another `\` is consumed (a literal `\` followed by an escape).
				lexer.MarkEnd()
			}
		}

		// We hit at least one hash - count them and see if they match.
		currentHashCount := uint32(0)
		for lexer.Lookahead() == '#' && currentHashCount < hashCount {
			currentHashCount++
			lexer.Advance(false)
		}

		// If we saw exactly the right number of hashes, one of three things is true: we are interpolating into this
		// string, the string just ended, or these were just hash characters.
		if currentHashCount == hashCount {
			if lastChar == '\\' && lexer.Lookahead() == '(' {
				// Interpolation case! Don't consume those chars; they get saved for grammar.js.
				state.ongoingRawStrHashCount = hashCount
				return true, swtTokRawStrPart
			} else if lastChar == '"' {
				// The string is finished! Mark the end here, on the very last hash symbol.
				lexer.MarkEnd()
				state.ongoingRawStrHashCount = 0
				return true, swtTokRawStrEndPart
			}
			// Nothing special happened - let the string continue.
		}
	}

	return false, 0
}

// swtScan is tree_sitter_swift_external_scanner_scan, C/scanner.c:1165-1235.
func swtScan(state *swtScannerState, lexer *gotreesitter.ExternalLexer, valid []bool, symbols *[swtTokenCount]gotreesitter.Symbol) bool {
	result := func(tok int) bool {
		lexer.SetResultSymbol(symbols[tok])
		return true
	}

	// Consume any whitespace at the start.
	tokenIsImmediate := !swtShouldTreatAsWspace(lexer.Lookahead())
	wsDirective, wsResult := swtEatWhitespace(lexer, valid)
	if wsDirective == swtStopParsingTokenFound {
		return result(wsResult)
	}

	if wsDirective == swtStopParsingNothingFound || wsDirective == swtStopParsingEndOfFile {
		return false
	}

	hasWsResult := wsDirective == swtContinueParsingTokenFound

	// Now consume comments (before custom operators so that those aren't treated as comments)
	comment, commentResult := wsDirective, 0
	if wsDirective != swtContinueParsingSlashConsumed {
		comment, commentResult = swtEatComment(lexer, true)
	}
	if comment == swtStopParsingTokenFound {
		lexer.MarkEnd()
		return result(commentResult)
	}

	if comment == swtStopParsingEndOfFile {
		return false
	}
	// Now consume any operators that might cause our whitespace to be suppressed.
	var priorChar rune
	if comment == swtContinueParsingSlashConsumed {
		priorChar = '/'
	}
	sawOperator, operatorResult := swtEatOperators(lexer, valid, !hasWsResult, tokenIsImmediate, priorChar)

	if sawOperator && (!hasWsResult || swtIsCrossSemiToken(operatorResult)) {
		lexer.SetResultSymbol(symbols[operatorResult])
		if hasWsResult {
			lexer.MarkEnd()
		}
		return true
	}

	if hasWsResult {
		// Don't `mark_end`, since we may have advanced through some operators.
		return result(wsResult)
	}

	// NOTE: this will consume any `#` characters it sees, even if it does not find a result. Keep it at the end so that
	// it doesn't interfere with special literals or selectors!
	if sawRawStrPart, rawStrResult := swtEatRawStrPart(state, lexer, valid); sawRawStrPart {
		return result(rawStrResult)
	}

	return false
}
