//go:build !grammar_subset || grammar_subset_sql

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the SQL grammar (DerekStride/tree-sitter-sql).
const (
	sqlTokDollarTagStart = 0 // "_dollar_quoted_string_tag" — opening $tag$
	sqlTokContent        = 1 // "content" — body between tags
	sqlTokDollarTagEnd   = 2 // "_dollar_quoted_string_end_tag" — closing $tag$
	sqlTokenCount        = 3
)

// sqlDefaultSymTable records the symbols that the shipped sql.bin assigns to the externals, in
// sqlTok* order. Only a scanner that is not bound to a Language uses it.
var sqlDefaultSymTable = [sqlTokenCount]gotreesitter.Symbol{
	285, // _dollar_quoted_string_tag
	286, // content
	287, // _dollar_quoted_string_end_tag
}

// C saves the scanner as one "started" byte and the tag, and gives up when the
// tag and that byte would not fit in TREE_SITTER_SERIALIZATION_BUFFER_SIZE (1024)
// bytes (scanner.cc:29). A tag of more than 1022 bytes is still accepted by Scan;
// Serialize returns zero for it, so reuse fails closed at that boundary.
const (
	sqlSerializationBufferSize = 1024
	sqlMaxDollarTagBytes       = sqlSerializationBufferSize - 2
)

const (
	sqlExternalScannerUpstreamRepo    = "https://github.com/m-novikov/tree-sitter-sql"
	sqlExternalScannerUpstreamCommit  = "587f30d184b058450be2a2330878210c5f33b3f9"
	sqlExternalScannerGrammarSHA256   = "42f011860137175a5a0cb820d1a694e5ccca1d17f226729ff6a4e886910cde1c"
	sqlExternalScannerSourceSHA256    = "d437ad9f517d7a1f4248ccd05abe58370b5040c0037c877dab1f0aefeaa04af6"
	sqlExternalScannerIdentityVersion = "gotreesitter/sql-external-scanner/v1"
	sqlExternalScannerSemantics       = "state=started-byte+tag;empty=0;scan=tag-content-end;failure=preserve;max-tag=1022;mode=alpha-tags"
)

var sqlExternalScannerSpec = ExternalScannerSpec{
	Language:       "sql",
	UpstreamRepo:   sqlExternalScannerUpstreamRepo,
	UpstreamCommit: sqlExternalScannerUpstreamCommit,
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: sqlExternalScannerGrammarSHA256},
		{Path: "src/scanner.cc", SHA256: sqlExternalScannerSourceSHA256},
	},
	Externals: []string{
		"_dollar_quoted_string_tag",
		"_dollar_quoted_string_content",
		"_dollar_quoted_string_end_tag",
	},
}

func registerSqlScanner() {
	RegisterExternalScannerSpec(sqlExternalScannerSpec)
	// Checked against the pinned C scanner (cgo_harness scandiff, 200,000 calls):
	// C reads tag names of ASCII letters only (scanner.cc:81).
	scanmode.RegisterScanner(sqlExternalScanner{}, (*sqlScannerState)(nil), func(v any) (any, []byte, bool) {
		s := v.(sqlExternalScanner)
		key := append([]byte{0}, s.grammarBlobSHA256[:]...)
		if s.grammarIdentityPresent {
			key[0] = 1
		}
		return s, key, true
	}, func(left, right any) bool {
		return left.(sqlExternalScanner) == right.(sqlExternalScanner)
	})
}

// sqlScannerState is the state of the C scanner: whether a dollar-quoted string
// is open (scanner.cc:18) and the last tag read (scanner.cc:16). As in C, the tag
// stays after the closing tag has ended the string (scanner.cc:119); it matters
// only while started is true.
type sqlScannerState struct {
	started                 bool
	tag                     []byte
	serializationIncomplete bool
}

// CheckpointIncomplete reports whether the last Serialize call omitted state or
// exceeded the pinned C serialization limit or output buffer.
func (s *sqlScannerState) CheckpointIncomplete() bool {
	return s != nil && s.serializationIncomplete
}

// sqlExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-sql.
//
// This is a Go port of the C external scanner from DerekStride/tree-sitter-sql.
// The scanner handles PostgreSQL dollar-quoted strings: $tag$..content..$tag$.
// It uses state to remember the opening tag so the closing tag can be matched.
//
// symbols holds the symbol of each token in the Language that this scanner is bound to
// (see ExternalScannerForLanguage).
type sqlExternalScanner struct {
	symbols                [sqlTokenCount]gotreesitter.Symbol
	grammarBlobSHA256      [32]byte
	grammarIdentityPresent bool
}

// ExternalScannerForLanguage binds the scanner's tokens to the external symbols of the
// language by position, and SQL identity to the exact compressed blob.
// A language without that identity keeps the scanner functional but fails
// closed at the identity-aware incremental reuse boundary.
func (sqlExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	scanner := sqlExternalScanner{symbols: sqlDefaultSymTable}
	if lang != nil {
		copy(scanner.symbols[:], lang.ExternalSymbols)
		if sum, ok := lang.GrammarBlobSHA256(); ok {
			scanner.grammarBlobSHA256 = sum
			scanner.grammarIdentityPresent = true
		}
	}
	return scanner
}

func (s sqlExternalScanner) symbolTable() *[sqlTokenCount]gotreesitter.Symbol {
	if s.symbols == ([sqlTokenCount]gotreesitter.Symbol{}) {
		return &sqlDefaultSymTable
	}
	return &s.symbols
}

func (sqlExternalScanner) Create() any {
	return &sqlScannerState{}
}

func (sqlExternalScanner) Destroy(payload any) {}

func (sqlExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*sqlScannerState)
	s.serializationIncomplete = false
	n := len(s.tag) + 1
	// scanner.cc:29
	if n >= sqlSerializationBufferSize || n > len(buf) {
		s.serializationIncomplete = true
		return 0
	}
	// scanner.cc:30-32: the started byte, then the tag with no terminator.
	buf[0] = 0
	if s.started {
		buf[0] = 1
	}
	copy(buf[1:], s.tag)
	return n
}

func (sqlExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*sqlScannerState)
	s.serializationIncomplete = false
	// scanner.cc:36-38
	if len(buf) == 0 {
		s.started = false
		s.tag = s.tag[:0]
		return
	}
	// scanner.cc:40-41: any non-zero first byte is started; the rest is the tag,
	// whatever bytes it holds.
	s.started = buf[0] != 0
	s.tag = append(s.tag[:0], buf[1:]...)
}

// SupportsIncrementalReuse certifies the SQL scanner for subtree reuse. Its
// only state is the active dollar-quote tag. Serialize/Deserialize encode every
// representable state bijectively (including an explicit empty marker); an
// oversized tag returns no checkpoint and therefore fails closed for reuse
// while remaining valid during full parsing. Failed scans preserve state, and
// the runtime restores recorded start/end checkpoints around reused nodes.
func (sqlExternalScanner) SupportsIncrementalReuse() bool { return true }

func (sqlExternalScanner) UsesExternalScannerCheckpoints() bool { return true }

func (sqlExternalScanner) PreservesStateOnScanFailure() bool { return true }

func (sc sqlExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	s := payload.(*sqlScannerState)
	syms := sc.symbolTable()

	// scanner.cc:109: start tag. C writes the tag it read into its state even when
	// the scan fails (scanner.cc:73), but then started stays false and nothing reads
	// the tag, and the parser restores the saved state before the next scan; the port
	// leaves the state alone on failure, which no scan can tell apart.
	if sqlValid(validSymbols, sqlTokDollarTagStart) && !s.started {
		var tagBuf [64]byte
		tag, ok := scanSqlDollarTagInto(lexer, true, tagBuf[:0])
		if !ok {
			return false
		}
		s.tag = append(s.tag[:0], tag...)
		s.started = true
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[sqlTokDollarTagStart])
		return true
	}

	// scanner.cc:113: content, up to the full matching tag.
	if sqlValid(validSymbols, sqlTokContent) && s.started {
		return scanSqlDollarContent(lexer, s.tag, syms[sqlTokContent])
	}

	// scanner.cc:117: end tag.
	if sqlValid(validSymbols, sqlTokDollarTagEnd) && s.started {
		if !scanSqlDollarEndTag(lexer, s.tag) {
			return false
		}
		// scanner.cc:119-120: started ends, the tag stays.
		s.started = false
		lexer.MarkEnd()
		lexer.SetResultSymbol(syms[sqlTokDollarTagEnd])
		return true
	}

	return false
}

// scanSqlDollarTag scans a $identifier$ or $$ tag and returns the full tag
// string (including the $ delimiters). Returns ("", false) if the current
// position doesn't start a valid dollar tag (scanner.cc:70-94).
func scanSqlDollarTag(lexer *gotreesitter.ExternalLexer, skipWhitespace bool) (string, bool) {
	var tagBuf [64]byte
	tag, ok := scanSqlDollarTagInto(lexer, skipWhitespace, tagBuf[:0])
	if !ok {
		return "", false
	}
	return string(tag), true
}

func scanSqlDollarTagInto(lexer *gotreesitter.ExternalLexer, skipWhitespace bool, dst []byte) ([]byte, bool) {
	if skipWhitespace {
		// scanner.cc:71
		for sqlIsScannerWhitespace(cLookahead(lexer)) {
			lexer.Advance(true)
		}
	}
	if cLookahead(lexer) != '$' {
		return nil, false
	}
	lexer.Advance(false)

	tag := append(dst[:0], '$')
	// scanner.cc:81: ASCII letters only.
	for {
		ch := cLookahead(lexer)
		if !isSqlASCIILetter(ch) {
			break
		}
		tag = append(tag, byte(ch))
		lexer.Advance(false)
	}

	// scanner.cc:86
	if cLookahead(lexer) != '$' {
		return nil, false
	}
	lexer.Advance(false)
	tag = append(tag, '$')
	return tag, true
}

// scanSqlDollarContent scans the body of a dollar-quoted string (scanner.cc:45-68):
// content ends only before the full matching tag. A NUL byte and the end of input
// both end it without a token (scanner.cc:51). The tag is compared as C does,
// against its chars (signed bytes): an empty tag reads as NUL and never matches
// (scanner.cc:53), so the scan runs to the end.
func scanSqlDollarContent(lexer *gotreesitter.ExternalLexer, tag []byte, contentSym gotreesitter.Symbol) bool {
	pos := 0
	lexer.SetResultSymbol(contentSym)
	lexer.MarkEnd()
	for {
		ch := cLookahead(lexer)
		if ch == 0 {
			return false
		}
		if pos < len(tag) && ch == int32(int8(tag[pos])) {
			if pos == len(tag)-1 {
				return true
			}
			if pos == 0 {
				lexer.SetResultSymbol(contentSym)
				lexer.MarkEnd()
			}
			pos++
			lexer.Advance(false)
			continue
		}
		if pos != 0 {
			pos = 0
			continue
		}
		lexer.Advance(false)
	}
}

// scanSqlDollarEndTag reads as many characters as the tag has bytes, stopping at
// NUL or the end of input, and reports whether they are the tag (scanner.cc:96-106).
// C appends each lookahead to a string of chars, which keeps its low eight bits,
// and counts characters, not bytes. An empty tag matches with nothing read.
func scanSqlDollarEndTag(lexer *gotreesitter.ExternalLexer, tag []byte) bool {
	match := true
	for i := 0; i < len(tag); i++ {
		ch := cLookahead(lexer)
		if ch == 0 {
			return false
		}
		if byte(ch) != tag[i] {
			match = false
		}
		lexer.Advance(false)
	}
	return match
}

func isSqlASCIILetter(ch int32) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

// sqlIsScannerWhitespace is iswspace in the C locale (scanner.cc:71): ASCII space,
// tab, line feed, vertical tab, form feed and carriage return.
func sqlIsScannerWhitespace(ch int32) bool {
	return ch == ' ' || (ch >= '\t' && ch <= '\r')
}

func sqlValid(validSymbols []bool, idx int) bool {
	return idx >= 0 && idx < len(validSymbols) && validSymbols[idx]
}
