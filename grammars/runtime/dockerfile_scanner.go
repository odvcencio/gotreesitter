//go:build !grammar_subset || grammar_subset_dockerfile

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/internal/scanfast"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the dockerfile grammar. This is the external
// index (the position of the token in the grammar's `externals: [...]`
// list), which is exactly what tree-sitter's `valid_symbols` array and
// C's result_symbol enum are indexed by. The external index is stable
// across a blob regen as long as the externals list itself does not
// reorder; concrete numeric gotreesitter.Symbol IDs are NOT stable (they
// shift whenever the grammar's total symbol count changes), so this
// scanner never hardcodes them -- see dockerfileDefaultSymTable below.
const (
	dockerfileTokMarker        = 0 // "heredoc_marker"
	dockerfileTokLine          = 1 // "heredoc_line"
	dockerfileTokEnd           = 2 // "heredoc_end"
	dockerfileTokNL            = 3 // "heredoc_nl", displays as "_heredoc_nl"
	dockerfileTokErrorSentinel = 4 // "error_sentinel"
	dockerfileTokenCount       = 5
)

// dockerfileDefaultSymTable records the concrete gotreesitter.Symbol IDs
// the currently shipped dockerfile.bin assigns to each external, in
// dockerfileTok* order. It exists only as a pre-bind fallback (and as an
// independent value to compare a real bind against in tests);
// ExternalScannerForLanguage below overwrites it with values read from
// the actual loaded Language at bind time, which is what the scanner
// must do to survive a future blob regen that renumbers absolute symbol
// IDs without touching the externals list order.
var dockerfileDefaultSymTable = [dockerfileTokenCount]gotreesitter.Symbol{
	82, // heredoc_marker
	83, // heredoc_line
	84, // heredoc_end
	85, // heredoc_nl (displays as "_heredoc_nl")
	86, // error_sentinel
}

// dockerfileExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i
// (dockerfileTok* order).
var dockerfileExternalScannerSpec = ExternalScannerSpec{
	Language:       "dockerfile",
	UpstreamRepo:   "https://github.com/camdencheek/tree-sitter-dockerfile",
	UpstreamCommit: "971acdd908568b4531b0ba28a445bf0bb720aba5",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "c7248d23cd9f143958eb25829a7447a864bf7751791ca56660354b04513b4ac8"},
		{Path: "src/scanner.c", SHA256: "1080c2eb2ac41f102974e009cb62f644d9d638dd2468d0a700674d07d346fde7"},
	},
	Externals: []string{
		"heredoc_marker",
		"heredoc_line",
		"heredoc_end",
		"heredoc_nl",
		"error_sentinel",
	},
}

func registerDockerfileScanner() {
	RegisterExternalScannerSpec(dockerfileExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls).
	scanmode.RegisterScanner(dockerfileExternalScanner{}, (*dockerfileScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(dockerfileExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(dockerfileExternalScanner), right.(dockerfileExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

const dockerfileMaxHeredocs = 10

// dockerfileScannerState manages the heredoc delimiter stack.
type dockerfileScannerState struct {
	inHeredoc               bool
	stripping               bool                         // <<- mode (strip leading tabs)
	heredocs                [dockerfileMaxHeredocs][]byte // stack of delimiter buffers
	heredocCount            int
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the output buffer.
func (s *dockerfileScannerState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// dockerfileExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-dockerfile.
//
// This is a Go port of the C external scanner from camdencheek/tree-sitter-dockerfile.
// The scanner manages Dockerfile heredoc syntax (<<MARKER / <<-MARKER) with a stack
// of up to 10 delimiter strings and handles:
//   - heredoc_marker: the <<[-]DELIM opening
//   - heredoc_line: content lines within a heredoc
//   - heredoc_end: the closing delimiter line
//   - heredoc_nl (displays as "_heredoc_nl"): newlines within heredoc context
//   - error_sentinel: error recovery bail-out
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still called SetResultSymbol with a stale
// hardcoded ID would silently emit the wrong (but still structurally valid)
// node type instead of failing loudly.
type dockerfileExternalScanner struct {
	symbols         [dockerfileTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers dockerfile's external symbols.
func (dockerfileExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := dockerfileExternalScanner{symbols: dockerfileDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, dockerfileExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s dockerfileExternalScanner) symbolTable() *[dockerfileTokenCount]gotreesitter.Symbol {
	if s.symbols == ([dockerfileTokenCount]gotreesitter.Symbol{}) {
		return &dockerfileDefaultSymTable
	}
	return &s.symbols
}

func (dockerfileExternalScanner) Create() any {
	return &dockerfileScannerState{}
}

func (dockerfileExternalScanner) Destroy(payload any) {}

func (dockerfileExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*dockerfileScannerState)
	s.serializationIncomplete = false
	if len(buf) < 2 {
		s.serializationIncomplete = true
		return 0
	}
	pos := 0
	if s.inHeredoc {
		buf[pos] = 1
	} else {
		buf[pos] = 0
	}
	pos++
	if s.stripping {
		buf[pos] = 1
	} else {
		buf[pos] = 0
	}
	pos++

	// Write heredoc delimiters as null-terminated strings.
	for i := 0; i < s.heredocCount; i++ {
		delim := s.heredocs[i]
		dlen := len(delim) + 1 // include null terminator
		if pos+dlen+1 > len(buf) {
			s.serializationIncomplete = true
			break
		}
		copy(buf[pos:], delim)
		pos += len(delim)
		buf[pos] = 0
		pos++
	}

	// Double-null terminator to mark end of list.
	if pos < len(buf) {
		buf[pos] = 0
		pos++
	} else {
		s.serializationIncomplete = true
	}
	return pos
}

func (dockerfileExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*dockerfileScannerState)
	s.serializationIncomplete = false
	s.inHeredoc = false
	s.stripping = false
	s.heredocCount = 0

	if len(buf) == 0 {
		return
	}
	if len(buf) < 2 {
		return
	}

	pos := 0
	s.inHeredoc = buf[pos] != 0
	pos++
	s.stripping = buf[pos] != 0
	pos++

	// Read null-terminated delimiter strings until double-null.
	for pos < len(buf) && s.heredocCount < dockerfileMaxHeredocs {
		// Find end of this string.
		start := pos
		for pos < len(buf) && buf[pos] != 0 {
			pos++
		}
		if pos == start {
			break // empty string = end of list
		}
		dlen := pos - start
		dst := s.heredocs[s.heredocCount][:0]
		if cap(dst) >= dlen {
			dst = dst[:dlen]
		} else {
			dst = make([]byte, dlen)
		}
		copy(dst, buf[start:pos])
		s.heredocs[s.heredocCount] = dst
		s.heredocCount++
		if pos < len(buf) {
			pos++ // skip null terminator
		}
	}
}

func (sc dockerfileExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	s := payload.(*dockerfileScannerState)

	validSymbols = validByToken(validSymbols, sc.externalToToken, dockerfileTokenCount)
	syms := sc.symbolTable()

	// Error sentinel dispatches based on current state.
	if dockerfileValid(validSymbols, dockerfileTokErrorSentinel) {
		if s.inHeredoc {
			return dockerfileScanContent(s, lexer, validSymbols, syms)
		}
		return dockerfileScanMarker(s, lexer, syms)
	}

	// Heredoc newline.
	if dockerfileValid(validSymbols, dockerfileTokNL) {
		if s.heredocCount > 0 && lexer.Lookahead() == '\n' {
			lexer.Advance(false)
			lexer.MarkEnd()
			lexer.SetResultSymbol(syms[dockerfileTokNL])
			return true
		}
	}

	// Heredoc marker.
	if dockerfileValid(validSymbols, dockerfileTokMarker) {
		return dockerfileScanMarker(s, lexer, syms)
	}

	// Heredoc content.
	if dockerfileValid(validSymbols, dockerfileTokLine) || dockerfileValid(validSymbols, dockerfileTokEnd) {
		return dockerfileScanContent(s, lexer, validSymbols, syms)
	}

	return false
}

// dockerfileSkipWhitespace mirrors C src/scanner.c:112-116.
func dockerfileSkipWhitespace(lexer *gotreesitter.ExternalLexer) {
	for lexer.Lookahead() != 0 && lexer.Lookahead() != '\n' && cIsSpace(lexer.Lookahead()) {
		lexer.Advance(true)
	}
}

// dockerfileScanMarker follows C src/scanner.c:118-204.
func dockerfileScanMarker(s *dockerfileScannerState, lexer *gotreesitter.ExternalLexer, syms *[dockerfileTokenCount]gotreesitter.Symbol) bool {
	dockerfileSkipWhitespace(lexer)
	if lexer.Lookahead() != '<' {
		return false
	}
	lexer.Advance(false)
	if lexer.Lookahead() != '<' {
		return false
	}
	lexer.Advance(false)
	stripping := false
	if lexer.Lookahead() == '-' {
		stripping = true
		lexer.Advance(false)
	}
	var quote rune
	if lexer.Lookahead() == '"' || lexer.Lookahead() == '\'' {
		quote = lexer.Lookahead()
		lexer.Advance(false)
	}
	var delimBuf [64]byte
	delim := delimBuf[:1]
	delim[0] = ' '
	if stripping {
		delim[0] = '-'
	}
	overflow := false
	for lexer.Lookahead() != 0 && (quote != 0 && lexer.Lookahead() != quote || quote == 0 && !cIsSpace(lexer.Lookahead())) {
		if lexer.Lookahead() == '\\' {
			lexer.Advance(false)
			if lexer.Lookahead() == 0 {
				return false
			}
		}
		if !overflow {
			delim = append(delim, byte(cLookahead(lexer)))
		}
		lexer.Advance(false)
		if len(delim) >= 510 {
			overflow = true
		}
	}
	if quote != 0 {
		if lexer.Lookahead() != quote {
			return false
		}
		lexer.Advance(false)
	}
	if !overflow && s.heredocCount < dockerfileMaxHeredocs {
		if s.heredocCount == 0 {
			s.stripping = stripping
		}
		// C keeps the delimiter as a C string (src/scanner.c:55 strlen, :234
		// the end test), so it ends at the first zero byte. A character whose
		// low byte is zero, such as U+0100, puts one there.
		if i := scanfast.ScanUntilAny2(delim, 0, 0); i < len(delim) {
			delim = delim[:i]
		}
		dst := s.heredocs[s.heredocCount][:0]
		if cap(dst) >= len(delim) {
			dst = dst[:len(delim)]
		} else {
			dst = make([]byte, len(delim))
		}
		copy(dst, delim)
		s.heredocs[s.heredocCount] = dst
		s.heredocCount++
	}
	lexer.SetResultSymbol(syms[dockerfileTokMarker])
	return true
}

// dockerfileScanContent follows C src/scanner.c:206-281.
func dockerfileScanContent(s *dockerfileScannerState, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[dockerfileTokenCount]gotreesitter.Symbol) bool {
	if s.heredocCount == 0 {
		s.inHeredoc = false
		return false
	}
	s.inHeredoc = true
	if s.stripping {
		dockerfileSkipWhitespace(lexer)
	}
	if dockerfileValid(validSymbols, dockerfileTokEnd) {
		delim := s.heredocs[0]
		i := 1
		for i < len(delim) && lexer.Lookahead() != 0 && cLookahead(lexer) == int32(int8(delim[i])) {
			lexer.Advance(false)
			i++
		}
		if i == len(delim) {
			lexer.SetResultSymbol(syms[dockerfileTokEnd])
			popped := s.heredocs[0][:0]
			last := s.heredocCount - 1
			for j := 0; j < last; j++ {
				s.heredocs[j] = s.heredocs[j+1]
			}
			s.heredocs[last] = popped
			s.heredocCount = last
			if s.heredocCount > 0 {
				s.stripping = s.heredocs[0][0] == '-'
			} else {
				s.inHeredoc = false
			}
			return true
		}
	}
	if !dockerfileValid(validSymbols, dockerfileTokLine) {
		return false
	}
	lexer.SetResultSymbol(syms[dockerfileTokLine])
	for {
		switch lexer.Lookahead() {
		case 0:
			if lexer.EOF() {
				s.inHeredoc = false
				return true
			}
			lexer.Advance(false)
		case '\n':
			return true
		default:
			lexer.Advance(false)
		}
	}
}

func dockerfileValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}
