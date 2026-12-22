//go:build !grammar_subset || grammar_subset_java

package grammarruntime

import (
	"bytes"
	"fmt"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/coresource"
	"github.com/odvcencio/gotreesitter/internal/engine"
)

// JavaTokenSource is a lexer bridge for tree-sitter-java.
type JavaTokenSource struct {
	src  []byte
	lang *gotreesitter.Language
	cur  sourceCursor

	done    bool
	pending []gotreesitter.Token

	state     gotreesitter.StateID
	glrStates []gotreesitter.StateID

	eofSymbol gotreesitter.Symbol

	identifierSymbol             gotreesitter.Symbol
	decimalIntegerSymbol         gotreesitter.Symbol
	hexIntegerSymbol             gotreesitter.Symbol
	octalIntegerSymbol           gotreesitter.Symbol
	binaryIntegerSymbol          gotreesitter.Symbol
	decimalFloatSymbol           gotreesitter.Symbol
	hexFloatSymbol               gotreesitter.Symbol
	lineCommentSymbol            gotreesitter.Symbol
	blockCommentSymbol           gotreesitter.Symbol
	quoteSymbol                  gotreesitter.Symbol
	textBlockQuoteSymbol         gotreesitter.Symbol
	stringFragmentSymbol         gotreesitter.Symbol
	multilineStringFragmentToken gotreesitter.Symbol
	escapeSymbol                 gotreesitter.Symbol
	charLiteralSymbol            gotreesitter.Symbol
	booleanTypeSymbol            gotreesitter.Symbol
	voidTypeSymbol               gotreesitter.Symbol
	nullLiteralSymbol            gotreesitter.Symbol
	underscorePatternSymbol      gotreesitter.Symbol

	keywordSymbols map[string]gotreesitter.Symbol
	literalSymbols map[string]gotreesitter.Symbol
	maxLiteralLen  int
}

type javaLexerTables struct {
	keywordSymbols map[string]gotreesitter.Symbol
	literalSymbols map[string]gotreesitter.Symbol
	maxLiteralLen  int
}

type javaLexerTablesKey struct{}

// NewJavaTokenSource creates a token source for Java source text.
func NewJavaTokenSource(src []byte, lang *gotreesitter.Language) (*JavaTokenSource, error) {
	if lang == nil {
		return nil, fmt.Errorf("java lexer: language is nil")
	}

	ts := &JavaTokenSource{
		src:  src,
		lang: lang,
		cur:  newSourceCursor(src),
	}

	tl := newTokenLookup(lang, "java")
	ts.identifierSymbol = tl.require("identifier")
	ts.decimalIntegerSymbol = tl.require("decimal_integer_literal")
	ts.hexIntegerSymbol = tl.optional("hex_integer_literal")
	ts.octalIntegerSymbol = tl.optional("octal_integer_literal")
	ts.binaryIntegerSymbol = tl.optional("binary_integer_literal")
	ts.decimalFloatSymbol = tl.optional("decimal_floating_point_literal")
	ts.hexFloatSymbol = tl.optional("hex_floating_point_literal")
	ts.lineCommentSymbol = tl.optional("line_comment")
	ts.blockCommentSymbol = tl.optional("block_comment")
	ts.quoteSymbol = tl.optional("\"")
	ts.textBlockQuoteSymbol = tl.optional("\"\"\"")
	ts.stringFragmentSymbol = tl.optional("string_fragment")
	ts.multilineStringFragmentToken = tl.optional("_multiline_string_fragment_token1", "_multiline_string_fragment_token2")
	ts.escapeSymbol = tl.optional("escape_sequence", "_escape_sequence_token1")
	ts.charLiteralSymbol = tl.optional("character_literal")
	ts.booleanTypeSymbol = tl.optional("boolean_type")
	ts.voidTypeSymbol = tl.optional("void_type")
	ts.nullLiteralSymbol = tl.optional("null_literal")
	ts.underscorePatternSymbol = tl.optional("underscore_pattern")

	if ts.eofSymbol, _ = lang.SymbolByName("end"); ts.eofSymbol == 0 {
		ts.eofSymbol = 0
	}

	ts.buildSymbolTables()

	if err := tl.err(); err != nil {
		return nil, err
	}
	return ts, nil
}

// NewJavaTokenSourceOrEOF returns a Java token source, or EOF-only fallback if
// symbol setup fails. A source that was set up is returned marked for the core
// scan provider (internal/coresource): the parser may serve the
// request with the core when the Java certificate lists the provider, and
// otherwise runs this source unchanged. The EOF-only fallback is returned as it
// is.
func NewJavaTokenSourceOrEOF(src []byte, lang *gotreesitter.Language) gotreesitter.TokenSource {
	ts, err := NewJavaTokenSource(src, lang)
	if err != nil {
		return tokenSourceInitError{sourceLen: uint32(len(src))}
	}
	marked, _ := coresource.Mark(ts, lang, src).(gotreesitter.TokenSource)
	if marked == nil {
		return ts
	}
	return marked
}

// RebuildTokenSource supplies an independent stream for fresh recovery checks.
func (ts *JavaTokenSource) RebuildTokenSource(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
	if lang == nil {
		lang = ts.lang
	}
	return NewJavaTokenSource(src, lang)
}

// EOFExtraTokenAppendInvariant authenticates growth inside an existing EOF
// line comment. commentToken reads its body without consulting parser state.
// Earlier contextual probes stop at the unchanged first slash; backward probes
// run only before this final token, so none can observe the appended byte.
func (ts *JavaTokenSource) EOFExtraTokenAppendInvariant(oldSource, source []byte, symbol uint16, start uint32) bool {
	if ts == nil || ts.lineCommentSymbol == 0 || symbol != uint16(ts.lineCommentSymbol) ||
		uint64(start)+2 > uint64(len(oldSource)) || uint64(start)+2 > uint64(len(source)) ||
		!bytes.Equal(ts.src, source) || !bytes.HasPrefix(oldSource[start:], []byte("//")) {
		return false
	}
	return !bytes.ContainsAny(oldSource[start:], "\r\n") && !bytes.ContainsAny(source[start:], "\r\n")
}

// EOFExtraTokenProofID identifies this lexer's keyword and close-angle policy.
// An embedded wrapper must explicitly opt in; promoted methods cannot prove
// the wrapper preserves this lexer's token election.
func (ts *JavaTokenSource) EOFExtraTokenProofID(language any) uint8 {
	lang, ok := language.(*gotreesitter.Language)
	if ts == nil || !ok || lang == nil || lang != ts.lang {
		return 0
	}
	return 1
}

// EOFExtraTokenBackendMatches binds the proof to the actual token source.
// Embedding promotes proof methods even when a wrapper overrides Next, so
// preserving wrappers must explicitly authenticate themselves.
func (ts *JavaTokenSource) EOFExtraTokenBackendMatches(backend any) bool {
	actual, ok := backend.(*JavaTokenSource)
	return ts != nil && ok && actual == ts
}

// Reset reinitializes this token source for a new source buffer.
func (ts *JavaTokenSource) Reset(src []byte) {
	ts.src = src
	ts.cur = newSourceCursor(src)
	ts.done = false
	ts.pending = ts.pending[:0]
	ts.state = 0
	ts.glrStates = ts.glrStates[:0]
}

// SupportsIncrementalReuse reports that JavaTokenSource preserves stable token
// boundaries across edits and supports deterministic SkipToByte behavior.
func (ts *JavaTokenSource) SupportsIncrementalReuse() bool {
	return true
}

// SetParserState lets the parser drive contextual keyword tokenization.
func (ts *JavaTokenSource) SetParserState(state gotreesitter.StateID) {
	ts.state = state
}

// SetGLRStates lets the token source consider all active GLR branches when
// deciding whether a contextual keyword is valid.
func (ts *JavaTokenSource) SetGLRStates(states []gotreesitter.StateID) {
	if len(states) == 0 {
		ts.glrStates = ts.glrStates[:0]
		return
	}
	if cap(ts.glrStates) < len(states) {
		ts.glrStates = make([]gotreesitter.StateID, len(states))
	} else {
		ts.glrStates = ts.glrStates[:len(states)]
	}
	copy(ts.glrStates, states)
}

func (ts *JavaTokenSource) Next() gotreesitter.Token {
	if len(ts.pending) > 0 {
		tok := ts.pending[0]
		ts.pending = ts.pending[1:]
		return tok
	}
	if ts.done {
		return ts.eofToken()
	}

	for {
		ts.cur.skipWhitespace()
		if ts.cur.eof() {
			ts.done = true
			return ts.eofToken()
		}

		if tok, ok := ts.commentToken(); ok {
			if tok.Symbol == 0 {
				continue
			}
			return tok
		}
		if tok, ok := ts.textBlockStringToken(); ok {
			return tok
		}
		if tok, ok := ts.stringToken(); ok {
			return tok
		}
		if tok, ok := ts.charToken(); ok {
			return tok
		}

		b := ts.cur.peekByte()
		if isJavaIdentStart(b) {
			return ts.identifierOrKeywordToken()
		}
		if isASCIIDigit(b) {
			return ts.numberToken()
		}
		if tok, ok := ts.literalToken(); ok {
			return tok
		}

		// Unknown byte: consume one rune and continue.
		ts.cur.advanceRune()
	}
}

func (ts *JavaTokenSource) SkipToByte(offset uint32) gotreesitter.Token {
	target := int(offset)
	if target < 0 {
		target = 0
	}
	if target > len(ts.src) {
		target = len(ts.src)
	}

	// scanDelimitedBody and textBlockStringToken lex string/char/text-block
	// bodies eagerly: the opening-delimiter Next() call that enters them
	// advances ts.cur past the WHOLE body in one pass and queues every
	// remaining piece (content fragments, escape sequences, the closing
	// delimiter) in ts.pending. ts.cur.offset can therefore sit well ahead of
	// any of those pieces' own start bytes.
	//
	// Incremental reuse resumes lexing at a reused leaf's end byte, and a
	// reused leaf is often exactly one of those already-queued pieces (for
	// example a string-fragment run the edit never touched). Before this
	// check, that target landed behind ts.cur.offset, took the "skip
	// backward" branch below, and unconditionally cleared ts.pending -- so
	// the still-valid escape-sequence/closing-delimiter tokens for that
	// literal were discarded and top-level dispatch resumed mid-literal with
	// no idea it was inside one, misreading its remaining bytes as ordinary
	// source (see grammars/runtime/c_lexer.go's identical CTokenSource fix,
	// issue #454 §6, for the mechanism in full).
	//
	// The already-queued pending tokens are exact re-derivations of this
	// literal's tail (scanDelimitedBody/textBlockStringToken never depend on
	// anything past the literal's own bytes), so resuming from within them is
	// always sound: drop any pending token that finishes at or before target
	// and, when the next one starts exactly there, return it directly instead
	// of re-lexing.
	if len(ts.pending) > 0 && target <= ts.cur.offset {
		if tok, ok := ts.resumePendingAt(target); ok {
			return tok
		}
	}

	ts.pending = nil
	ts.done = false

	if target < ts.cur.offset {
		ts.cur = newSourceCursor(ts.src)
	}
	for ts.cur.offset < target {
		ts.cur.advanceRune()
	}
	if ts.cur.eof() {
		ts.done = true
		return ts.eofToken()
	}
	return ts.Next()
}

// resumePendingAt drops queued pending tokens that end at or before target
// and, when the remaining queue's head starts exactly at target, returns it.
// ok is false when no pending token boundary matches target exactly, and the
// caller must fall back to the ordinary reset-and-relex path; pending token
// boundaries always come from this same lexer's own scan of these bytes, so
// an exact match is the expected case whenever target is a reused leaf's
// recorded end byte inside the still-queued span.
func (ts *JavaTokenSource) resumePendingAt(target int) (gotreesitter.Token, bool) {
	for len(ts.pending) > 0 && int(ts.pending[0].EndByte) <= target {
		ts.pending = ts.pending[1:]
	}
	if len(ts.pending) == 0 || int(ts.pending[0].StartByte) != target {
		return gotreesitter.Token{}, false
	}
	tok := ts.pending[0]
	ts.pending = ts.pending[1:]
	return tok, true
}

func (ts *JavaTokenSource) buildSymbolTables() {
	if cached, ok := engine.LanguageCacheLoad(ts.lang, javaLexerTablesKey{}); ok {
		ts.applyLexerTables(cached.(*javaLexerTables))
		return
	}

	keywordSymbols := make(map[string]gotreesitter.Symbol)
	literalSymbols := make(map[string]gotreesitter.Symbol)
	maxLiteralLen := 0

	limit := int(ts.lang.TokenCount)
	if limit > len(ts.lang.SymbolNames) {
		limit = len(ts.lang.SymbolNames)
	}
	literalEscapes := make(map[string]int)

	for i := 0; i < limit; i++ {
		name := ts.lang.SymbolNames[i]
		if name == "" || name == "end" {
			continue
		}
		sym := gotreesitter.Symbol(i)

		switch name {
		case "identifier", "decimal_integer_literal", "hex_integer_literal", "octal_integer_literal", "binary_integer_literal", "decimal_floating_point_literal", "hex_floating_point_literal", "line_comment", "block_comment", "string_fragment", "escape_sequence", "character_literal", "boolean_type", "void_type", "null_literal", "underscore_pattern":
			continue
		}
		if isSyntheticTokenName(name) {
			continue
		}

		if isTokenNameWord(name) {
			if _, exists := keywordSymbols[name]; !exists {
				keywordSymbols[name] = sym
			}
			continue
		}

		lexeme := normalizeTokenLexeme(name)
		if lexeme == "" {
			continue
		}
		escapes := tokenNameEscapeCount(name)
		if prev, exists := literalEscapes[lexeme]; exists && prev <= escapes {
			continue
		}
		literalSymbols[lexeme] = sym
		literalEscapes[lexeme] = escapes
		if len(lexeme) > maxLiteralLen {
			maxLiteralLen = len(lexeme)
		}
	}

	tables := &javaLexerTables{
		keywordSymbols: keywordSymbols,
		literalSymbols: literalSymbols,
		maxLiteralLen:  maxLiteralLen,
	}
	if actual, loaded := engine.LanguageCacheLoadOrStore(ts.lang, javaLexerTablesKey{}, tables); loaded {
		ts.applyLexerTables(actual.(*javaLexerTables))
		return
	}
	ts.applyLexerTables(tables)
}

func (ts *JavaTokenSource) applyLexerTables(tables *javaLexerTables) {
	if tables == nil {
		return
	}
	ts.keywordSymbols = tables.keywordSymbols
	ts.literalSymbols = tables.literalSymbols
	ts.maxLiteralLen = tables.maxLiteralLen
}

func (ts *JavaTokenSource) commentToken() (gotreesitter.Token, bool) {
	if ts.cur.offset+1 >= len(ts.src) || ts.src[ts.cur.offset] != '/' {
		return gotreesitter.Token{}, false
	}
	next := ts.src[ts.cur.offset+1]
	if next != '/' && next != '*' {
		return gotreesitter.Token{}, false
	}

	start := ts.cur.offset
	startPt := ts.cur.point()
	ts.cur.advanceByte()
	ts.cur.advanceByte()

	var sym gotreesitter.Symbol
	if next == '/' {
		sym = ts.lineCommentSymbol
		for !ts.cur.eof() && ts.cur.peekByte() != '\n' {
			ts.cur.advanceRune()
		}
	} else {
		sym = ts.blockCommentSymbol
		for !ts.cur.eof() {
			if ts.cur.peekByte() == '*' && ts.cur.offset+1 < len(ts.src) && ts.src[ts.cur.offset+1] == '/' {
				ts.cur.advanceByte()
				ts.cur.advanceByte()
				break
			}
			ts.cur.advanceRune()
		}
	}
	if sym == 0 {
		if ts.blockCommentSymbol != 0 {
			sym = ts.blockCommentSymbol
		} else {
			sym = ts.lineCommentSymbol
		}
	}
	if sym == 0 {
		return gotreesitter.Token{Symbol: 0}, true
	}
	return makeToken(sym, ts.src, start, ts.cur.offset, startPt, ts.cur.point()), true
}

func (ts *JavaTokenSource) textBlockStringToken() (gotreesitter.Token, bool) {
	if ts.textBlockQuoteSymbol == 0 || !ts.cur.matchLiteralAtCurrent("\"\"\"") {
		return gotreesitter.Token{}, false
	}

	start := ts.cur.offset
	startPt := ts.cur.point()
	ts.cur.advanceBytes(3)
	openTok := makeToken(ts.textBlockQuoteSymbol, ts.src, start, ts.cur.offset, startPt, ts.cur.point())

	fragmentSym := ts.multilineStringFragmentToken
	if fragmentSym == 0 {
		fragmentSym = ts.stringFragmentSymbol
	}

	segStart := ts.cur.offset
	segStartPt := ts.cur.point()
	for !ts.cur.eof() {
		if ts.cur.matchLiteralAtCurrent("\"\"\"") {
			if fragmentSym != 0 && segStart < ts.cur.offset {
				ts.pending = append(ts.pending, makeToken(fragmentSym, ts.src, segStart, ts.cur.offset, segStartPt, ts.cur.point()))
			}
			closeStart := ts.cur.offset
			closePt := ts.cur.point()
			ts.cur.advanceBytes(3)
			ts.pending = append(ts.pending, makeToken(ts.textBlockQuoteSymbol, ts.src, closeStart, ts.cur.offset, closePt, ts.cur.point()))
			return openTok, true
		}
		if ts.cur.peekByte() == '\\' && ts.escapeSymbol != 0 {
			if fragmentSym != 0 && segStart < ts.cur.offset {
				ts.pending = append(ts.pending, makeToken(fragmentSym, ts.src, segStart, ts.cur.offset, segStartPt, ts.cur.point()))
			}
			escStart := ts.cur.offset
			escStartPt := ts.cur.point()
			ts.cur.advanceByte()
			if !ts.cur.eof() {
				ts.cur.advanceRune()
			}
			ts.pending = append(ts.pending, makeToken(ts.escapeSymbol, ts.src, escStart, ts.cur.offset, escStartPt, ts.cur.point()))
			segStart = ts.cur.offset
			segStartPt = ts.cur.point()
			continue
		}
		ts.cur.advanceRune()
	}

	if fragmentSym != 0 && segStart < ts.cur.offset {
		ts.pending = append(ts.pending, makeToken(fragmentSym, ts.src, segStart, ts.cur.offset, segStartPt, ts.cur.point()))
	}
	return openTok, true
}

func (ts *JavaTokenSource) stringToken() (gotreesitter.Token, bool) {
	if ts.quoteSymbol == 0 || ts.cur.peekByte() != '"' {
		return gotreesitter.Token{}, false
	}

	start := ts.cur.offset
	startPt := ts.cur.point()
	ts.cur.advanceByte()
	openTok := makeToken(ts.quoteSymbol, ts.src, start, ts.cur.offset, startPt, ts.cur.point())

	ts.scanDelimitedBody('"', ts.stringFragmentSymbol, ts.escapeSymbol, ts.quoteSymbol)
	return openTok, true
}

func (ts *JavaTokenSource) charToken() (gotreesitter.Token, bool) {
	if ts.charLiteralSymbol == 0 || ts.cur.peekByte() != '\'' {
		return gotreesitter.Token{}, false
	}

	start := ts.cur.offset
	startPt := ts.cur.point()
	ts.cur.advanceByte()
	for !ts.cur.eof() {
		if ts.cur.peekByte() == '\\' {
			ts.cur.advanceByte()
			if !ts.cur.eof() {
				ts.cur.advanceRune()
			}
			continue
		}
		if ts.cur.peekByte() == '\'' {
			ts.cur.advanceByte()
			break
		}
		ts.cur.advanceRune()
	}
	return makeToken(ts.charLiteralSymbol, ts.src, start, ts.cur.offset, startPt, ts.cur.point()), true
}

func (ts *JavaTokenSource) scanDelimitedBody(close byte, fragmentSym, escapeSym, closeSym gotreesitter.Symbol) {
	segStart := ts.cur.offset
	segStartPt := ts.cur.point()

	for !ts.cur.eof() {
		ch := ts.cur.peekByte()
		if ch == close {
			if fragmentSym != 0 && segStart < ts.cur.offset {
				ts.pending = append(ts.pending, makeToken(fragmentSym, ts.src, segStart, ts.cur.offset, segStartPt, ts.cur.point()))
			}
			closeStart := ts.cur.offset
			closeStartPt := ts.cur.point()
			ts.cur.advanceByte()
			if closeSym != 0 {
				ts.pending = append(ts.pending, makeToken(closeSym, ts.src, closeStart, ts.cur.offset, closeStartPt, ts.cur.point()))
			}
			return
		}
		if ch == '\\' {
			if fragmentSym != 0 && segStart < ts.cur.offset {
				ts.pending = append(ts.pending, makeToken(fragmentSym, ts.src, segStart, ts.cur.offset, segStartPt, ts.cur.point()))
			}
			escStart := ts.cur.offset
			escStartPt := ts.cur.point()
			ts.cur.advanceByte()
			if !ts.cur.eof() {
				if ts.cur.peekByte() == 'u' {
					ts.cur.advanceByte()
					for !ts.cur.eof() && ts.cur.peekByte() == 'u' {
						ts.cur.advanceByte()
					}
					for i := 0; i < 4 && !ts.cur.eof() && isASCIIHex(ts.cur.peekByte()); i++ {
						ts.cur.advanceByte()
					}
				} else {
					ts.cur.advanceRune()
				}
			}
			if escapeSym != 0 {
				ts.pending = append(ts.pending, makeToken(escapeSym, ts.src, escStart, ts.cur.offset, escStartPt, ts.cur.point()))
			}
			segStart = ts.cur.offset
			segStartPt = ts.cur.point()
			continue
		}
		ts.cur.advanceRune()
	}

	if fragmentSym != 0 && segStart < ts.cur.offset {
		ts.pending = append(ts.pending, makeToken(fragmentSym, ts.src, segStart, ts.cur.offset, segStartPt, ts.cur.point()))
	}
}

func (ts *JavaTokenSource) identifierOrKeywordToken() gotreesitter.Token {
	start := ts.cur.offset
	startPt := ts.cur.point()
	ts.cur.advanceByte()
	for !ts.cur.eof() && isJavaIdentPart(ts.cur.peekByte()) {
		ts.cur.advanceByte()
	}

	text := string(ts.src[start:ts.cur.offset])
	sym := ts.identifierSymbol
	if text == "_" && ts.underscorePatternSymbol != 0 && ts.hasActionForSymbol(ts.underscorePatternSymbol) {
		sym = ts.underscorePatternSymbol
	}
	if text == "non" {
		if tok, ok := ts.compoundContextualKeywordToken(start, startPt); ok {
			return tok
		}
	}

	switch text {
	case "boolean":
		if ts.booleanTypeSymbol != 0 {
			sym = ts.booleanTypeSymbol
		}
	case "void":
		if ts.voidTypeSymbol != 0 {
			sym = ts.voidTypeSymbol
		}
	case "null":
		if ts.nullLiteralSymbol != 0 {
			sym = ts.nullLiteralSymbol
		}
	default:
		if kw, ok := ts.keywordSymbols[text]; ok {
			if ts.shouldPromoteKeyword(text, kw, ts.identifierSymbol) {
				sym = kw
			}
		}
	}

	return makeToken(sym, ts.src, start, ts.cur.offset, startPt, ts.cur.point())
}

func (ts *JavaTokenSource) compoundContextualKeywordToken(start int, startPt gotreesitter.Point) (gotreesitter.Token, bool) {
	const nonSealed = "non-sealed"
	if start+len(nonSealed) > len(ts.src) || string(ts.src[start:start+len(nonSealed)]) != nonSealed {
		return gotreesitter.Token{}, false
	}
	if !hasWordBoundaryAfter(ts.src, start+len(nonSealed)) {
		return gotreesitter.Token{}, false
	}
	kw, ok := ts.keywordSymbols[nonSealed]
	if !ok || !ts.shouldPromoteKeyword(nonSealed, kw, ts.identifierSymbol) {
		return gotreesitter.Token{}, false
	}
	ts.cur.advanceBytes(len(nonSealed) - len("non"))
	return makeToken(kw, ts.src, start, ts.cur.offset, startPt, ts.cur.point()), true
}

func (ts *JavaTokenSource) shouldPromoteKeyword(text string, keywordSym, identifierSym gotreesitter.Symbol) bool {
	if keywordSym == 0 {
		return false
	}
	kwHasAction := ts.hasActionForSymbol(keywordSym)
	idHasAction := ts.hasActionForSymbol(identifierSym)
	if text == "permits" {
		if ts.looksLikePermitsClause() {
			return kwHasAction
		}
		return kwHasAction && !idHasAction
	}
	if !kwHasAction && idHasAction {
		return false
	}
	return true
}

func (ts *JavaTokenSource) looksLikePermitsClause() bool {
	end := ts.cur.offset - len("permits")
	if end < 0 {
		return false
	}
	start := end
	for start > 0 {
		switch ts.src[start-1] {
		case '{', '}', ';':
			goto found
		default:
			start--
		}
	}
found:
	seenSealed := false
	seenDecl := false
	for i := start; i < end; {
		b := ts.src[i]
		if !isJavaIdentStart(b) {
			i++
			continue
		}
		wordStart := i
		i++
		for i < end && isJavaIdentPart(ts.src[i]) {
			i++
		}
		word := string(ts.src[wordStart:i])
		switch word {
		case "sealed":
			seenSealed = true
		case "class", "interface":
			seenDecl = true
		}
	}
	return seenSealed && seenDecl
}

func (ts *JavaTokenSource) hasActionForSymbol(sym gotreesitter.Symbol) bool {
	if sym == 0 {
		return false
	}
	if ts.lookupActionIndex(ts.state, sym) != 0 {
		return true
	}
	for _, state := range ts.glrStates {
		if ts.lookupActionIndex(state, sym) != 0 {
			return true
		}
	}
	return false
}

func (ts *JavaTokenSource) lookupActionIndex(state gotreesitter.StateID, sym gotreesitter.Symbol) uint16 {
	if ts == nil || ts.lang == nil {
		return 0
	}
	denseLimit := len(ts.lang.ParseTable)
	smallBase := 0
	if ts.lang.LargeStateCount > 0 {
		denseLimit = int(ts.lang.LargeStateCount)
		smallBase = int(ts.lang.LargeStateCount)
	}
	if int(state) < denseLimit {
		if int(state) >= len(ts.lang.ParseTable) {
			return 0
		}
		row := ts.lang.ParseTable[state]
		if int(sym) >= len(row) {
			return 0
		}
		return row[sym]
	}

	smallIdx := int(state) - smallBase
	if smallIdx < 0 || smallIdx >= len(ts.lang.SmallParseTableMap) {
		return 0
	}
	offset := ts.lang.SmallParseTableMap[smallIdx]
	table := ts.lang.SmallParseTable
	if int(offset) >= len(table) {
		return 0
	}
	groupCount := table[offset]
	pos := int(offset) + 1
	for i := uint16(0); i < groupCount; i++ {
		if pos+1 >= len(table) {
			return 0
		}
		sectionValue := table[pos]
		symbolCount := table[pos+1]
		pos += 2
		for j := uint16(0); j < symbolCount; j++ {
			if pos >= len(table) {
				return 0
			}
			if table[pos] == uint16(sym) {
				return sectionValue
			}
			pos++
		}
	}
	return 0
}

func (ts *JavaTokenSource) numberToken() gotreesitter.Token {
	start := ts.cur.offset
	startPt := ts.cur.point()

	isHex := false
	isBinary := false
	isOctal := false
	isFloat := false
	isHexFloat := false
	sawEightOrNine := false
	var intEndRollback *sourceCursor

	if ts.cur.peekByte() == '0' && ts.cur.offset+1 < len(ts.src) {
		next := ts.src[ts.cur.offset+1]
		switch next {
		case 'x', 'X':
			// A prefix with no digit is not a literal (the grammar's regexes
			// do not match it): emit the leading 0 and leave x/b to the
			// identifier rule.
			afterZero := ts.cur
			afterZero.advanceByte()
			isHex = true
			ts.cur.advanceByte()
			ts.cur.advanceByte()
			hexDigits := 0
			// HEX_DIGITS is sep1(hex+, '_') in the pinned grammar: an
			// underscore joins the literal only between two hex digits,
			// so 0x1_ ends at the 1 and 0x_1 has no hex digits at all.
			for !ts.cur.eof() {
				c := ts.cur.peekByte()
				if isASCIIHex(c) {
					hexDigits++
					ts.cur.advanceByte()
					continue
				}
				if c == '_' && hexDigits > 0 && ts.cur.offset+1 < len(ts.src) && isASCIIHex(ts.src[ts.cur.offset+1]) {
					ts.cur.advanceByte()
					continue
				}
				break
			}
			intDigits := hexDigits
			beforeFraction := ts.cur
			if !ts.cur.eof() && ts.cur.peekByte() == '.' {
				isFloat = true
				isHexFloat = true
				ts.cur.advanceByte()
				for !ts.cur.eof() && (isASCIIHex(ts.cur.peekByte()) || ts.cur.peekByte() == '_') {
					if ts.cur.peekByte() != '_' {
						hexDigits++
					}
					ts.cur.advanceByte()
				}
			}
			if hexDigits == 0 {
				ts.cur = afterZero
				isHex, isFloat, isHexFloat = false, false, false
				break
			}
			sawExponent := false
			if !ts.cur.eof() && (ts.cur.peekByte() == 'p' || ts.cur.peekByte() == 'P') {
				beforeExponent := ts.cur
				ts.cur.advanceByte()
				if !ts.cur.eof() && (ts.cur.peekByte() == '+' || ts.cur.peekByte() == '-') {
					ts.cur.advanceByte()
				}
				expDigits := 0
				for !ts.cur.eof() && (isASCIIDigit(ts.cur.peekByte()) || ts.cur.peekByte() == '_') {
					if ts.cur.peekByte() != '_' {
						expDigits++
					}
					ts.cur.advanceByte()
				}
				if expDigits > 0 {
					sawExponent = true
					isFloat = true
					isHexFloat = true
				} else {
					ts.cur = beforeExponent
				}
			}
			if !sawExponent {
				// A hexadecimal float needs its p exponent; without one
				// only the integer part is a literal. With no integer
				// digits there is none, so emit just the leading 0.
				if intDigits == 0 {
					ts.cur = afterZero
					isHex = false
				} else if isHexFloat {
					ts.cur = beforeFraction
				}
				isFloat = false
				isHexFloat = false
			}
		case 'b', 'B':
			afterZero := ts.cur
			afterZero.advanceByte()
			isBinary = true
			ts.cur.advanceByte()
			ts.cur.advanceByte()
			binDigits := 0
			// Binary digits are sep1([01]+, '_') in the pinned grammar:
			// an underscore joins the literal only between two binary
			// digits, so 0b1_ ends at the 1 and 0b_1 has no digits.
			for !ts.cur.eof() {
				c := ts.cur.peekByte()
				if c == '0' || c == '1' {
					binDigits++
					ts.cur.advanceByte()
					continue
				}
				if c == '_' && binDigits > 0 && ts.cur.offset+1 < len(ts.src) && (ts.src[ts.cur.offset+1] == '0' || ts.src[ts.cur.offset+1] == '1') {
					ts.cur.advanceByte()
					continue
				}
				break
			}
			if binDigits == 0 {
				ts.cur = afterZero
				isBinary = false
			}
		default:
			isOctal = true
			// Octal is '0' sep1([0-7]+, '_') and decimal DIGITS is just
			// '0', so an underscore right after the leading zero (0_7,
			// 0_1__2) ends the integer token at the zero. The float
			// int part DECIMAL_DIGITS (sep1(digits, '_')) can be longer
			// (0_7.5), so scan that first and roll back to the integer
			// end when no float follows.
			afterZero := ts.cur
			afterZero.advanceByte()
			digits := 0
			for !ts.cur.eof() {
				c := ts.cur.peekByte()
				if isASCIIDigit(c) {
					if c == '8' || c == '9' {
						sawEightOrNine = true
					}
					digits++
					ts.cur.advanceByte()
					continue
				}
				if c == '_' && digits > 0 && ts.cur.offset+1 < len(ts.src) && isASCIIDigit(ts.src[ts.cur.offset+1]) {
					ts.cur.advanceByte()
					continue
				}
				break
			}
			// Integer end: digit groups after the leading zero joined
			// by a single '_'. Digit groups keep the existing 8/9
			// whole-token decimal fallback via sawEightOrNine.
			intEnd := start + 1
			j := start + 1
			for j < len(ts.src) && isASCIIDigit(ts.src[j]) {
				j++
			}
			if j > start+1 {
				intEnd = j
				for j < len(ts.src) && ts.src[j] == '_' && j+1 < len(ts.src) && isASCIIDigit(ts.src[j+1]) {
					j++
					for j < len(ts.src) && isASCIIDigit(ts.src[j]) {
						j++
					}
					intEnd = j
				}
			}
			rollback := afterZero
			rollback.advanceBytes(intEnd - (start + 1))
			intEndRollback = &rollback
		}
	} else {
		// DIGITS is [1-9] optional(seq(optional('_'),
		// sep1(digits, /_+/))) in the pinned grammar, so 1__2 ends
		// at the 1 while 12__3 and 1_2__3 are single literals.
		// A lone '0' here is the whole DIGITS.
		if ts.cur.peekByte() == '0' {
			ts.cur.advanceByte()
		} else {
			ts.cur.advanceByte()
			i := ts.cur.offset
			j := i
			if j < len(ts.src) && ts.src[j] == '_' {
				j++
			}
			k := j
			for k < len(ts.src) && isASCIIDigit(ts.src[k]) {
				k++
			}
			if k > j {
				end := k
				for {
					m := end
					for m < len(ts.src) && ts.src[m] == '_' {
						m++
					}
					if m == end {
						break
					}
					n := m
					for n < len(ts.src) && isASCIIDigit(ts.src[n]) {
						n++
					}
					if n == m {
						break
					}
					end = n
				}
				ts.cur.advanceBytes(end - i)
			}
		}
	}

	if !isHex && !isBinary {
		if !ts.cur.eof() && ts.cur.peekByte() == '.' {
			// Avoid consuming ".." / "..." as a number suffix.
			if ts.cur.offset+1 >= len(ts.src) || ts.src[ts.cur.offset+1] != '.' {
				isFloat = true
				isOctal = false
				ts.cur.advanceByte()
				for !ts.cur.eof() && (isASCIIDigit(ts.cur.peekByte()) || ts.cur.peekByte() == '_') {
					ts.cur.advanceByte()
				}
			}
		}
		if !ts.cur.eof() && (ts.cur.peekByte() == 'e' || ts.cur.peekByte() == 'E') {
			beforeExponent := ts.cur
			ts.cur.advanceByte()
			if !ts.cur.eof() && (ts.cur.peekByte() == '+' || ts.cur.peekByte() == '-') {
				ts.cur.advanceByte()
			}
			expDigits := 0
			for !ts.cur.eof() && (isASCIIDigit(ts.cur.peekByte()) || ts.cur.peekByte() == '_') {
				if ts.cur.peekByte() != '_' {
					expDigits++
				}
				ts.cur.advanceByte()
			}
			if expDigits > 0 {
				isFloat = true
				isOctal = false
			} else {
				// An exponent needs a digit: leave the e for the next token.
				ts.cur = beforeExponent
			}
		}
	}

	if intEndRollback != nil && !isFloat {
		ts.cur = *intEndRollback
	}

	digitsEnd := ts.cur.offset
	if !ts.cur.eof() {
		suffix := ts.cur.peekByte()
		switch suffix {
		case 'f', 'F', 'd', 'D':
			// A float suffix is valid on decimal and hex floating literals
			// only. Hex integers consume f and d as digits, and a binary
			// literal takes no float suffix.
			if !isBinary && !isHex || isHexFloat {
				isFloat = true
				ts.cur.advanceByte()
			}
		case 'l', 'L':
			if !isHexFloat {
				ts.cur.advanceByte()
			}
		}
	}

	if isOctal && sawEightOrNine {
		isOctal = false
	}

	sym := ts.decimalIntegerSymbol
	switch {
	case isFloat && isHexFloat:
		sym = firstNonZeroSymbol(ts.hexFloatSymbol, ts.decimalFloatSymbol, ts.decimalIntegerSymbol)
	case isFloat:
		sym = firstNonZeroSymbol(ts.decimalFloatSymbol, ts.decimalIntegerSymbol)
	case isHex:
		sym = firstNonZeroSymbol(ts.hexIntegerSymbol, ts.decimalIntegerSymbol)
	case isBinary:
		sym = firstNonZeroSymbol(ts.binaryIntegerSymbol, ts.decimalIntegerSymbol)
	case isOctal && digitsEnd-start > 1:
		sym = firstNonZeroSymbol(ts.octalIntegerSymbol, ts.decimalIntegerSymbol)
	}

	return makeToken(sym, ts.src, start, ts.cur.offset, startPt, ts.cur.point())
}

func (ts *JavaTokenSource) literalToken() (gotreesitter.Token, bool) {
	if ts.cur.peekByte() == '>' {
		if tok, ok := ts.modeTerminatedCloseAngle(); ok {
			return tok, true
		}
	}
	sym, n := ts.matchLiteral()
	if sym == 0 {
		return gotreesitter.Token{}, false
	}
	start := ts.cur.offset
	startPt := ts.cur.point()
	if n >= 2 && start+n <= len(ts.src) && isJavaCompactCloseAngleLiteral(ts.src[start:start+n]) {
		if tok := ts.lexCompactCloseAngle(start, n); tok.Symbol != 0 {
			ts.cur.advanceBytes(int(tok.EndByte))
			return makeToken(tok.Symbol, ts.src, start, ts.cur.offset, startPt, ts.cur.point()), true
		}
		if tok, ok := ts.compactCloseAngleToken(start, startPt, sym); ok {
			return tok, true
		}
	}
	ts.cur.advanceBytes(n)
	return makeToken(sym, ts.src, start, ts.cur.offset, startPt, ts.cur.point()), true
}

func isJavaCompactCloseAngleLiteral(lit []byte) bool {
	if len(lit) < 2 {
		return false
	}
	for _, b := range lit {
		if b != '>' {
			return false
		}
	}
	return true
}

// A single > wins as soon as the exact primary DFA cannot take the
// following > or =. At that point no later byte can extend this token.
func (ts *JavaTokenSource) modeTerminatedCloseAngle() (gotreesitter.Token, bool) {
	start := ts.cur.offset
	state, ok := ts.compactCloseLexMode()
	if !ok {
		return gotreesitter.Token{}, false
	}
	st := &ts.lang.LexStates[state]
	dest, skip := javaLexTransition(st, '>')
	if skip || dest < 0 || dest >= len(ts.lang.LexStates) {
		return gotreesitter.Token{}, false
	}
	after := &ts.lang.LexStates[dest]
	gt := ts.literalSymbols[">"]
	if gt == 0 || after.Skip || after.AcceptToken != gt {
		return gotreesitter.Token{}, false
	}
	if start+1 >= len(ts.src) {
		return gotreesitter.Token{}, false
	}
	second := ts.src[start+1]
	if second != '>' && second != '=' {
		return gotreesitter.Token{}, false
	}
	next, _ := javaLexTransition(after, rune(second))
	if next >= 0 {
		return gotreesitter.Token{}, false
	}
	point := ts.cur.point()
	ts.cur.advanceByte()
	return makeToken(gt, ts.src, start, ts.cur.offset, point, ts.cur.point()), true
}

// Match the ordered character transitions and non-skipping default used by Lexer.
func javaLexTransition(st *gotreesitter.LexState, r rune) (int, bool) {
	for _, tr := range st.Transitions {
		if r >= tr.Lo && r <= tr.Hi {
			if tr.NextState >= 0 {
				return tr.NextState, tr.Skip
			}
			break
		}
	}
	return st.Default, false
}

func (ts *JavaTokenSource) compactCloseLexMode() (uint32, bool) {
	modes := ts.lang.LexModes
	if ts.state == 0 || int(ts.state) >= len(modes) {
		return 0, false
	}
	mode := modes[ts.state]
	lexState := mode.LexStateIndex()
	afterWhitespace := mode.AfterWhitespaceLexStateIndex()
	if uint64(lexState) >= uint64(len(ts.lang.LexStates)) ||
		(afterWhitespace != 0 && afterWhitespace != lexState) {
		return 0, false
	}

	return lexState, true
}

// lexCompactCloseAngle checks the grammar lexer for the primary parser state.
func (ts *JavaTokenSource) lexCompactCloseAngle(start, width int) gotreesitter.Token {
	lexState, ok := ts.compactCloseLexMode()
	if !ok {
		return gotreesitter.Token{}
	}

	run := ts.src[start : start+width]
	lexer := gotreesitter.NewLexer(ts.lang.LexStates, run)
	tok := lexer.Next(lexState)
	if tok.Symbol == 0 || tok.StartByte != 0 || tok.EndByte == 0 ||
		ts.literalSymbols[string(run[:tok.EndByte])] != tok.Symbol {
		return gotreesitter.Token{}
	}
	return tok
}

func (ts *JavaTokenSource) compactCloseAngleToken(start int, startPt gotreesitter.Point, compactSym gotreesitter.Symbol) (gotreesitter.Token, bool) {
	gtSym, ok := ts.literalSymbols[">"]
	if !ok || gtSym == 0 {
		return gotreesitter.Token{}, false
	}
	if !ts.shouldSplitCompactCloseAngleToken(start, gtSym, compactSym) {
		return gotreesitter.Token{}, false
	}
	ts.cur.advanceBytes(1)
	return makeToken(gtSym, ts.src, start, ts.cur.offset, startPt, ts.cur.point()), true
}

func (ts *JavaTokenSource) shouldSplitCompactCloseAngleToken(start int, gtSym, shiftSym gotreesitter.Symbol) bool {
	if !ts.hasUnclosedAngleBefore(start) {
		return false
	}
	if !ts.hasActionForSymbol(gtSym) {
		return false
	}
	if !ts.hasActionForSymbol(shiftSym) {
		return true
	}
	gtSpec := ts.activeActionSpecificity(gtSym)
	shiftSpec := ts.activeActionSpecificity(shiftSym)
	if gtSpec > shiftSpec {
		return true
	}
	if gtSpec < shiftSpec {
		return false
	}
	next := ts.nextNonSpaceByte(start + 2)
	switch next {
	case 0, '(', ')', '[', ']', '{', '}', ',', '.', ';', ':', '?':
		return true
	default:
		return isJavaIdentStart(next) && ts.hasUnclosedAngleBefore(start)
	}
}

func (ts *JavaTokenSource) activeActionSpecificity(sym gotreesitter.Symbol) int {
	type actionStats struct {
		maxDyn     int
		totalDyn   int
		maxActions int
		totalActs  int
		supporting int
	}
	stats := actionStats{}
	visit := func(state gotreesitter.StateID) {
		idx := ts.lookupActionIndex(state, sym)
		if idx == 0 || ts.lang == nil || int(idx) >= len(ts.lang.ParseActions) {
			return
		}
		actions := ts.lang.ParseActions[idx].Actions
		if len(actions) == 0 {
			return
		}
		stats.supporting++
		if len(actions) > stats.maxActions {
			stats.maxActions = len(actions)
		}
		stats.totalActs += len(actions)
		for _, act := range actions {
			dyn := int(act.DynamicPrecedence)
			if dyn > stats.maxDyn {
				stats.maxDyn = dyn
			}
			stats.totalDyn += dyn
		}
	}
	visit(ts.state)
	for i, state := range ts.glrStates {
		if state == ts.state || ts.priorGLRState(i, state) {
			continue
		}
		visit(state)
	}
	return (((stats.maxDyn*1024)+stats.totalDyn)*1024 + stats.maxActions*64 + stats.totalActs*4 + stats.supporting)
}

func (ts *JavaTokenSource) priorGLRState(limit int, state gotreesitter.StateID) bool {
	for i := 0; i < limit && i < len(ts.glrStates); i++ {
		if ts.glrStates[i] == state {
			return true
		}
	}
	return false
}

func (ts *JavaTokenSource) nextNonSpaceByte(pos int) byte {
	for pos < len(ts.src) {
		switch ts.src[pos] {
		case ' ', '\t', '\n', '\r':
			pos++
			continue
		default:
			return ts.src[pos]
		}
	}
	return 0
}

func (ts *JavaTokenSource) hasUnclosedAngleBefore(pos int) bool {
	depth := 0
	for i := pos - 1; i >= 0; i-- {
		switch ts.src[i] {
		case ';', '{', '}', '(', ')':
			return depth > 0
		case '>':
			depth--
		case '<':
			depth++
			if depth > 0 {
				return true
			}
		}
	}
	return depth > 0
}

func (ts *JavaTokenSource) matchLiteral() (gotreesitter.Symbol, int) {
	remaining := len(ts.src) - ts.cur.offset
	maxN := ts.maxLiteralLen
	if maxN > remaining {
		maxN = remaining
	}

	for n := maxN; n >= 1; n-- {
		lex := string(ts.src[ts.cur.offset : ts.cur.offset+n])
		sym, ok := ts.literalSymbols[lex]
		if !ok {
			continue
		}
		if lexemeNeedsBoundary(lex) && !hasWordBoundaryAfter(ts.src, ts.cur.offset+n) {
			continue
		}
		return sym, n
	}
	return 0, 0
}

func (ts *JavaTokenSource) eofToken() gotreesitter.Token {
	n := uint32(len(ts.src))
	pt := ts.cur.point()
	return gotreesitter.Token{
		Symbol:     ts.eofSymbol,
		StartByte:  n,
		EndByte:    n,
		StartPoint: pt,
		EndPoint:   pt,
	}
}

func isJavaIdentStart(b byte) bool {
	return isASCIIAlpha(b) || b == '_' || b == '$'
}

func isJavaIdentPart(b byte) bool {
	return isJavaIdentStart(b) || isASCIIDigit(b)
}
