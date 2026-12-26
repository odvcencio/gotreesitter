//go:build !grammar_subset || grammar_subset_hcl

package grammarruntime

import (
	"encoding/binary"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the HCL grammar.
const (
	hclTokQuotedTemplateStart        = 0
	hclTokQuotedTemplateEnd          = 1
	hclTokTemplateLiteralChunk       = 2
	hclTokTemplateInterpolationStart = 3
	hclTokTemplateInterpolationEnd   = 4
	hclTokTemplateDirectiveStart     = 5
	hclTokTemplateDirectiveEnd       = 6
	hclTokHeredocIdentifier          = 7
	hclTokenCount                    = hclTokHeredocIdentifier + 1
)

// Default/fallback symbol IDs, matching the checked-in ts2go HCL grammar blob's
// ExternalSymbols. These are used only for a zero-value hclExternalScanner (no
// bound Language). ExternalScannerForLanguage below binds the real per-Language
// symbols POSITIONALLY (by external index, via bindExternalScannerSymbolNames),
// not by these absolute IDs, so a future grammargen-generated hcl blob — which
// emits the same 8 externals in the same order but under different absolute
// Symbol numbering — still lexes correctly instead of silently mistyping every
// external token.
const (
	hclSymQuotedTemplateStart        gotreesitter.Symbol = 48
	hclSymQuotedTemplateEnd          gotreesitter.Symbol = 49
	hclSymTemplateLiteralChunk       gotreesitter.Symbol = 50
	hclSymTemplateInterpolationStart gotreesitter.Symbol = 51
	hclSymTemplateInterpolationEnd   gotreesitter.Symbol = 52
	hclSymTemplateDirectiveStart     gotreesitter.Symbol = 53
	hclSymTemplateDirectiveEnd       gotreesitter.Symbol = 54
	hclSymHeredocIdentifier          gotreesitter.Symbol = 55
)

var hclDefaultSymTable = [hclTokenCount]gotreesitter.Symbol{
	hclTokQuotedTemplateStart:        hclSymQuotedTemplateStart,
	hclTokQuotedTemplateEnd:          hclSymQuotedTemplateEnd,
	hclTokTemplateLiteralChunk:       hclSymTemplateLiteralChunk,
	hclTokTemplateInterpolationStart: hclSymTemplateInterpolationStart,
	hclTokTemplateInterpolationEnd:   hclSymTemplateInterpolationEnd,
	hclTokTemplateDirectiveStart:     hclSymTemplateDirectiveStart,
	hclTokTemplateDirectiveEnd:       hclSymTemplateDirectiveEnd,
	hclTokHeredocIdentifier:          hclSymHeredocIdentifier,
}

// hclExternalScannerSpec records the upstream scanner-source contract for this
// port. Externals lists the HCL grammar's external tokens in scanner
// token-index order (matching upstream tree-sitter-hcl's `externals: [...]`
// order). ExternalScannerForLanguage binds this scanner's token slots to a
// Language's ExternalSymbols positionally through it. See
// bindExternalScannerSymbolNames for why positional (not absolute-ID or
// by-name) binding is required.
var hclExternalScannerSpec = ExternalScannerSpec{
	Language:       "hcl",
	UpstreamRepo:   "https://github.com/tree-sitter-grammars/tree-sitter-hcl",
	UpstreamCommit: "64ad62785d442eb4d45df3a1764962dafd5bc98b",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "81b66a3a20a60d1f46c699d3a9d5d05e7d3b160eea0bd8b2d41d3c921608ba98"},
		{Path: "src/scanner.c", SHA256: "846b6e63d4b352c6cf9de1255ca100100e52b1a3f8a7b9805c501bbc83d41966"},
	},
	Externals: []string{
		"quoted_template_start",
		"quoted_template_end",
		"_template_literal_chunk",
		"template_interpolation_start",
		"template_interpolation_end",
		"template_directive_start",
		"template_directive_end",
		"heredoc_identifier",
	},
}

func registerHclScannerSpec() {
	RegisterExternalScannerSpec(hclExternalScannerSpec)
}

// hclContextType identifies the kind of template context being tracked.
type hclContextType uint32

const (
	hclCtxTemplateInterpolation hclContextType = iota
	hclCtxTemplateDirective
	hclCtxQuotedTemplate
	hclCtxHeredocTemplate
)

// hclContext represents one frame on the context stack.
type hclContext struct {
	ctxType           hclContextType
	heredocIdentifier []byte // non-empty only when ctxType == hclCtxHeredocTemplate
}

// hclState holds scanner state across parse calls.
type hclState struct {
	contextStack            []hclContext
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the pinned C serialization limit or output buffer.
func (s *hclState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// space is C-locale iswspace: the six ASCII whitespace characters
// (tree-sitter-hcl src/scanner.c:198, :237, :337).
func (s *hclState) space(ch rune) bool {
	return cIsSpace(ch)
}

func (s *hclState) back() *hclContext {
	return &s.contextStack[len(s.contextStack)-1]
}

func (s *hclState) push(ctx hclContext) {
	s.contextStack = append(s.contextStack, ctx)
}

func (s *hclState) pushType(ct hclContextType) {
	var id []byte
	if n := len(s.contextStack); n < cap(s.contextStack) {
		id = s.contextStack[:n+1][n].heredocIdentifier[:0]
	}
	s.contextStack = append(s.contextStack, hclContext{
		ctxType:           ct,
		heredocIdentifier: id,
	})
}

func (s *hclState) pop() {
	s.contextStack = s.contextStack[:len(s.contextStack)-1]
}

func (s *hclState) inContextType(ct hclContextType) bool {
	if len(s.contextStack) == 0 {
		return false
	}
	return s.back().ctxType == ct
}

func (s *hclState) inQuotedContext() bool        { return s.inContextType(hclCtxQuotedTemplate) }
func (s *hclState) inHeredocContext() bool       { return s.inContextType(hclCtxHeredocTemplate) }
func (s *hclState) inTemplateContext() bool      { return s.inQuotedContext() || s.inHeredocContext() }
func (s *hclState) inInterpolationContext() bool { return s.inContextType(hclCtxTemplateInterpolation) }
func (s *hclState) inDirectiveContext() bool     { return s.inContextType(hclCtxTemplateDirective) }

// hclExternalScanner implements gotreesitter.ExternalScanner for the HCL grammar.
type hclExternalScanner struct {
	symbols         [hclTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds this scanner's token slots to lang's external
// symbols positionally (external index i -> scanner token i), so Scan resolves
// result symbols through the bound table instead of hardcoded absolute IDs.
func (hclExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := hclExternalScanner{symbols: hclDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, hclExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (hclExternalScanner) Create() any         { return &hclState{} }
func (hclExternalScanner) Destroy(payload any) {}

func (scanner hclExternalScanner) symbolTable() *[hclTokenCount]gotreesitter.Symbol {
	if scanner.symbols == ([hclTokenCount]gotreesitter.Symbol{}) {
		return &hclDefaultSymTable
	}
	return &scanner.symbols
}

// hclCharMax is CHAR_MAX of a signed char: 127. The C scanner tests context counts and
// identifier lengths against CHAR_MAX (tree-sitter-hcl src/scanner.c:126 and :137). Under the
// mode the reference is the C scanner compiled with signed char (see internal/scanmode), so
// it is 127 on every target; with the mode off it is main's 127 too.
const hclCharMax = 127

// hclSerializationBufferSize is TREE_SITTER_SERIALIZATION_BUFFER_SIZE.
const hclSerializationBufferSize = 1024

func (hclExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*hclState)
	s.serializationIncomplete = false
	if len(s.contextStack) > hclCharMax {
		s.serializationIncomplete = true
		return 0
	}

	size := 0
	// Write context stack length as uint32 (little-endian on every target: the layout of the reference, internal/scanmode).
	if size+4 > len(buf) {
		s.serializationIncomplete = true
		return 0
	}
	binary.LittleEndian.PutUint32(buf[size:], uint32(len(s.contextStack)))
	size += 4

	for i := range s.contextStack {
		ctx := &s.contextStack[i]
		idLen := len(ctx.heredocIdentifier)
		if idLen > hclCharMax {
			s.serializationIncomplete = true
			return 0
		}
		// Need space for: uint32 type + uint32 idLen + id bytes.
		needed := 4 + 4 + idLen
		// C gives up when the state would reach the serialization buffer size
		// of 1024 bytes, so a state of exactly 1024 bytes is refused too
		// (tree-sitter-hcl src/scanner.c:134-136). The limit is C's constant,
		// not the length of buf.
		if size+needed >= hclSerializationBufferSize || size+needed > len(buf) {
			s.serializationIncomplete = true
			return 0
		}
		binary.LittleEndian.PutUint32(buf[size:], uint32(ctx.ctxType))
		size += 4
		binary.LittleEndian.PutUint32(buf[size:], uint32(idLen))
		size += 4
		copy(buf[size:], ctx.heredocIdentifier)
		size += idLen
	}
	return size
}

func (hclExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*hclState)
	s.serializationIncomplete = false
	s.contextStack = s.contextStack[:0]

	if len(buf) == 0 {
		return
	}

	size := 0
	if size+4 > len(buf) {
		return
	}
	stackLen := binary.LittleEndian.Uint32(buf[size:])
	size += 4

	for j := uint32(0); j < stackLen; j++ {
		if size+4 > len(buf) {
			return
		}
		ctxType := hclContextType(binary.LittleEndian.Uint32(buf[size:]))
		size += 4

		if size+4 > len(buf) {
			return
		}
		idLen := binary.LittleEndian.Uint32(buf[size:])
		size += 4

		n := len(s.contextStack)
		var id []byte
		if n < cap(s.contextStack) {
			id = s.contextStack[:n+1][n].heredocIdentifier[:0]
		}
		if idLen > 0 {
			if size+int(idLen) > len(buf) {
				return
			}
			if cap(id) >= int(idLen) {
				id = id[:int(idLen)]
			} else {
				id = make([]byte, idLen)
			}
			copy(id, buf[size:size+int(idLen)])
			size += int(idLen)
		}
		s.contextStack = append(s.contextStack, hclContext{
			ctxType:           ctxType,
			heredocIdentifier: id,
		})
	}
}

// PreservesStateOnScanFailure is true because Deserialize resets contextStack
// (including empty buffers) and Scan pushes/pops only immediately before
// returning true.
func (hclExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (scanner hclExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	s := payload.(*hclState)

	validSymbols = validByToken(validSymbols, scanner.externalToToken, hclTokenCount)
	symbols := scanner.symbolTable()

	// Skip whitespace, tracking whether a newline was seen.
	hasLeadingNewline := false
	for s.space(lexer.Lookahead()) {
		if lexer.Lookahead() == '\n' {
			hasLeadingNewline = true
		}
		lexer.Advance(true)
	}

	if lexer.Lookahead() == 0 {
		return false
	}

	// ---- Quoted template context ----
	if hclValid(validSymbols, hclTokQuotedTemplateStart) && !s.inQuotedContext() && lexer.Lookahead() == '"' {
		s.pushType(hclCtxQuotedTemplate)
		lexer.Advance(false)
		lexer.SetResultSymbol(symbols[hclTokQuotedTemplateStart])
		return true
	}
	if hclValid(validSymbols, hclTokQuotedTemplateEnd) && s.inQuotedContext() && lexer.Lookahead() == '"' {
		s.pop()
		lexer.Advance(false)
		lexer.SetResultSymbol(symbols[hclTokQuotedTemplateEnd])
		return true
	}

	// ---- Template interpolation ----
	if hclValid(validSymbols, hclTokTemplateInterpolationStart) &&
		hclValid(validSymbols, hclTokTemplateLiteralChunk) &&
		!s.inInterpolationContext() && lexer.Lookahead() == '$' {

		lexer.Advance(false)
		if lexer.Lookahead() == '{' {
			s.pushType(hclCtxTemplateInterpolation)
			lexer.Advance(false)
			lexer.SetResultSymbol(symbols[hclTokTemplateInterpolationStart])
			return true
		}
		// Escape sequence: $${ becomes literal chunk
		if lexer.Lookahead() == '$' {
			lexer.Advance(false)
			if lexer.Lookahead() == '{' {
				lexer.Advance(false)
				lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
				return true
			}
		}
		lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
		return true
	}
	if hclValid(validSymbols, hclTokTemplateInterpolationEnd) && s.inInterpolationContext() && lexer.Lookahead() == '}' {
		s.pop()
		lexer.Advance(false)
		lexer.SetResultSymbol(symbols[hclTokTemplateInterpolationEnd])
		return true
	}

	// ---- Template directive ----
	if hclValid(validSymbols, hclTokTemplateDirectiveStart) &&
		hclValid(validSymbols, hclTokTemplateLiteralChunk) &&
		!s.inDirectiveContext() && lexer.Lookahead() == '%' {

		lexer.Advance(false)
		if lexer.Lookahead() == '{' {
			s.pushType(hclCtxTemplateDirective)
			lexer.Advance(false)
			lexer.SetResultSymbol(symbols[hclTokTemplateDirectiveStart])
			return true
		}
		// Escape sequence: %%{ becomes literal chunk
		if lexer.Lookahead() == '%' {
			lexer.Advance(false)
			if lexer.Lookahead() == '{' {
				lexer.Advance(false)
				lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
				return true
			}
		}
		lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
		return true
	}
	if hclValid(validSymbols, hclTokTemplateDirectiveEnd) && s.inDirectiveContext() && lexer.Lookahead() == '}' {
		s.pop()
		lexer.Advance(false)
		lexer.SetResultSymbol(symbols[hclTokTemplateDirectiveEnd])
		return true
	}

	// ---- Heredoc identifier ----
	if hclValid(validSymbols, hclTokHeredocIdentifier) && !s.inHeredocContext() {
		// Scan a new heredoc identifier.
		var identBuf [64]byte
		ident := identBuf[:0]
		for s.identChar(lexer.Lookahead()) {
			ident = append(ident, byte(lexer.Lookahead()))
			lexer.Advance(false)
		}
		var dst []byte
		if n := len(s.contextStack); n < cap(s.contextStack) {
			dst = s.contextStack[:n+1][n].heredocIdentifier[:0]
		}
		if cap(dst) >= len(ident) {
			dst = dst[:len(ident)]
		} else {
			dst = make([]byte, len(ident))
		}
		copy(dst, ident)
		s.push(hclContext{
			ctxType:           hclCtxHeredocTemplate,
			heredocIdentifier: dst,
		})
		lexer.SetResultSymbol(symbols[hclTokHeredocIdentifier])
		return true
	}
	if hclValid(validSymbols, hclTokHeredocIdentifier) && s.inHeredocContext() && hasLeadingNewline {
		expected := s.back().heredocIdentifier
		for i := 0; i < len(expected); i++ {
			if lexer.Lookahead() == rune(expected[i]) {
				lexer.Advance(false)
			} else {
				lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
				return true
			}
		}
		// Check if the identifier is on a line of its own.
		lexer.MarkEnd()
		for s.space(lexer.Lookahead()) && lexer.Lookahead() != '\n' {
			lexer.Advance(false)
		}
		if lexer.Lookahead() == '\n' {
			s.pop()
			lexer.SetResultSymbol(symbols[hclTokHeredocIdentifier])
			return true
		}
		lexer.Advance(false)
		lexer.MarkEnd()
		lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
		return true
	}

	// ---- Template literal chunks ----

	// Handle escape sequences in quoted template context.
	if hclValid(validSymbols, hclTokTemplateLiteralChunk) && s.inQuotedContext() {
		if lexer.Lookahead() == '\\' {
			lexer.Advance(false)
			switch lexer.Lookahead() {
			case '"', 'n', 'r', 't', '\\':
				lexer.Advance(false)
				lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
				return true
			case 'u':
				for i := 0; i < 4; i++ {
					lexer.Advance(false)
					if !hclIsHexDigit(lexer.Lookahead()) {
						return false
					}
				}
				lexer.Advance(false)
				lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
				return true
			case 'U':
				for i := 0; i < 8; i++ {
					lexer.Advance(false)
					if !hclIsHexDigit(lexer.Lookahead()) {
						return false
					}
				}
				lexer.Advance(false)
				lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
				return true
			default:
				return false
			}
		}
	}

	// Handle all other characters in template contexts.
	if hclValid(validSymbols, hclTokTemplateLiteralChunk) && s.inTemplateContext() {
		lexer.Advance(false)
		lexer.SetResultSymbol(symbols[hclTokTemplateLiteralChunk])
		return true
	}

	return false
}

// hclValid checks whether a token index is valid in the current parse state.
func hclValid(vs []bool, i int) bool { return i < len(vs) && vs[i] }

// identChar reports whether ch may be part of an HCL heredoc identifier
// (C-locale iswalnum, ASCII only, plus '_' and '-'; tree-sitter-hcl src/scanner.c:315).
func (s *hclState) identChar(ch rune) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || ch == '-'
}

// hclIsHexDigit returns true for hexadecimal digit characters.
func hclIsHexDigit(ch rune) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
}

func registerHclScanMode() {
	scanmode.RegisterScanner(hclExternalScanner{}, (*hclState)(nil), func(v any) (any, []byte, bool) {
		s := v.(hclExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(hclExternalScanner), right.(hclExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}
