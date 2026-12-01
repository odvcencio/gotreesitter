//go:build !grammar_subset || grammar_subset_purescript

package grammarruntime

import (
	"unicode"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// External token indexes for the PureScript grammar.
// Must match the order of external symbols in the generated PureScript grammar.
const (
	psTokSemicolon = 0  // _layout_semicolon
	psTokStart     = 1  // _layout_start
	psTokEnd       = 2  // _layout_end
	psTokDot       = 3  // _dot
	psTokWhere     = 4  // where
	psTokTyconsym  = 5  // type_operator
	psTokComment   = 6  // comment
	psTokComma     = 7  // comma
	psTokAtsign    = 8  // @
	psTokEquals    = 9  // =
	psTokBar       = 10 // |
	psTokIn        = 11 // in
	psTokIndent    = 12 // _token1 (dummy indent symbol)
	psTokEmpty     = 13 // empty_file
	psTokFail      = 14 // internal failure sentinel (not a real token)

	// psTokenCount is the number of externals bound from the blob; psTokFail
	// is scanner-internal and has no external symbol.
	psTokenCount = 14
)

// psDefaultSymTable records the concrete gotreesitter.Symbol IDs the
// currently shipped purescript.bin assigns to each external, in external index
// order. It exists only as a pre-bind fallback (and as an independent value
// to compare a real bind against in tests); ExternalScannerForLanguage below
// overwrites it with values read from the actual loaded Language at bind
// time, which is what the scanner must do to survive a future blob regen
// that renumbers absolute symbol IDs without touching the externals list
// order.
var psDefaultSymTable = [psTokenCount]gotreesitter.Symbol{
	72, // _layout_semicolon
	73, // _layout_start
	74, // _layout_end
	75, // _dot
	76, // where
	77, // _tyconsym
	78, // comment
	79, // comma
	33, // @
	32, // =
	28, // |
	51, // in
	71, // \n
	80, // empty_file
}

// psExternalScannerSpec records the source contract for this
// hand-written port, so updater tooling can tell a grammar-only upstream
// change apart from one that also touches the external scanner or its
// token list. Its Externals list is also the binding source for
// ExternalScannerForLanguage: index i here is scanner token index i.
var psExternalScannerSpec = ExternalScannerSpec{
	Language:       "purescript",
	UpstreamRepo:   "https://github.com/postsolar/tree-sitter-purescript",
	UpstreamCommit: "f541f95ffd6852fbbe88636317c613285bc105af",
	SourceFiles: []ExternalScannerSourceFile{
		{Path: "src/grammar.json", SHA256: "26dc238d878f516ea53376ec6e9a0c0ab87d63dd268a68acf293d941b3bfabe2"},
		{Path: "src/scanner.c", SHA256: "819914162317e5714253296f4dae278240d570b2ba39ef687a154277c5baea47"},
	},
	Externals: []string{
		"_layout_semicolon",
		"_layout_start",
		"_layout_end",
		"_dot",
		"where",
		"_tyconsym",
		"comment",
		"comma",
		"@",
		"=",
		"|",
		"in",
		"\\n",
		"empty_file",
	},
}

func init() {
	RegisterExternalScannerSpec(psExternalScannerSpec)
	scanmode.RegisterScanner(PurescriptExternalScanner{}, (*psScannerState)(nil), true, func(v any) (any, []byte, bool) {
		s := v.(PurescriptExternalScanner)
		s.externalToToken = append([]int(nil), s.externalToToken...)
		return s, scannerKey(s.symbols[:], s.externalToToken), true
	}, func(left, right any) bool {
		a, b := left.(PurescriptExternalScanner), right.(PurescriptExternalScanner)
		return scannerConfigEqual(a.symbols[:], b.symbols[:], a.externalToToken, b.externalToToken)
	})
}

// psScannerState holds the indent stack for the PureScript external scanner.
// The stack tracks layout indentation levels. Each entry is a column number (uint16).
type psScannerState struct {
	scanmode.Flag
	indents              []uint16
	checkpointIncomplete bool
}

// CheckpointIncomplete reports whether the last exact Serialize call had to
// drop the indent stack because it exceeded the 1024-byte tree-sitter limit.
func (s *psScannerState) CheckpointIncomplete() bool {
	return s != nil && s.checkpointIncomplete
}

func (s *psScannerState) push(indent uint16) {
	s.indents = append(s.indents, indent)
}

func (s *psScannerState) pop() {
	if len(s.indents) > 0 {
		s.indents = s.indents[:len(s.indents)-1]
	}
}

func (s *psScannerState) back() uint16 {
	if len(s.indents) == 0 {
		return 0
	}
	return s.indents[len(s.indents)-1]
}

func (s *psScannerState) indentExists() bool {
	return len(s.indents) > 0
}

func (s *psScannerState) keepLayout(indent uint16) bool {
	return s.indentExists() && indent >= s.back()
}

func (s *psScannerState) sameIndent(indent uint32) bool {
	return s.indentExists() && uint16(indent) == s.back()
}

func (s *psScannerState) smallerIndent(indent uint32) bool {
	return s.indentExists() && uint16(indent) < s.back()
}

func (s *psScannerState) indentLessEq(indent uint32) bool {
	return s.indentExists() && uint16(indent) <= s.back()
}

func (s *psScannerState) uninitialized() bool {
	return !s.indentExists()
}

// psResult is a scanner result analogous to the C scanner's Result struct.
// finished=true means the scanner has made a decision.
// sym=psTokFail means failure; any other sym means success with that token.
type psResult struct {
	sym      int
	finished bool
}

var psResCont = psResult{sym: psTokFail, finished: false}
var psResFail = psResult{sym: psTokFail, finished: true}

func psResFinish(sym int) psResult {
	return psResult{sym: sym, finished: true}
}

// psState bundles the scanner state, lexer, and valid symbols for convenient passing.
type psState struct {
	lexer    *gotreesitter.ExternalLexer
	symbols  []bool
	indents  *psScannerState
	advanced bool
}

func psValid(symbols []bool, idx int) bool {
	return idx >= 0 && idx < len(symbols) && symbols[idx]
}

func (st *psState) sym(idx int) bool {
	return psValid(st.symbols, idx)
}

func (st *psState) peek() rune {
	return st.lexer.Lookahead()
}

func (st *psState) advance() {
	st.advanced = true
	st.lexer.Advance(false)
}

func (st *psState) skip() {
	st.lexer.Advance(true)
}

func (st *psState) markEnd() {
	st.lexer.MarkEnd()
}

func (st *psState) column() uint32 {
	return st.lexer.Column()
}

func (st *psState) isEOF() bool {
	return st.peek() == 0
}

// allSyms returns true when all tokens up to and including EMPTY are valid
// (indicates error recovery mode).
func (st *psState) allSyms() bool {
	for i := 0; i <= psTokEmpty; i++ {
		if !st.sym(i) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Character classification
// ---------------------------------------------------------------------------

func psVaridStartChar(c rune) bool {
	return c == '_' || unicode.IsLower(c)
}

func psIsNewline(c rune) bool {
	switch c {
	case '\n', '\r', '\f':
		return true
	}
	return false
}

func psTokenEnd(c rune) bool {
	switch c {
	case ' ', '\f', '\n', '\r', '\t', '\v', 0, '(', ')', '[', ']':
		return true
	}
	return false
}

// psUnicodeSymbol tests whether a character is a unicode symbol in categories
// used by PureScript/Haskell for symbolic operators:
// ConnectorPunctuation, DashPunctuation, OtherPunctuation,
// MathSymbol, CurrencySymbol, ModifierSymbol, OtherSymbol.
func psUnicodeSymbol(c rune) bool {
	if c < 128 {
		return false // ASCII symbols handled by psSymbolic
	}
	return unicode.Is(unicode.Pc, c) || // ConnectorPunctuation
		unicode.Is(unicode.Pd, c) || // DashPunctuation
		unicode.Is(unicode.Po, c) || // OtherPunctuation
		unicode.Is(unicode.Sm, c) || // MathSymbol
		unicode.Is(unicode.Sc, c) || // CurrencySymbol
		unicode.Is(unicode.Sk, c) || // ModifierSymbol
		unicode.Is(unicode.So, c) // OtherSymbol
}

func psSymbolic(c rune) bool {
	switch c {
	case '!', '#', '$', '%', '&', '*', '+', '.', '/', '<', '>',
		'?', '^', ':', '=', '-', '~', '@', '\\', '|':
		return true
	}
	return psUnicodeSymbol(c)
}

// Symbolic operator classification
const (
	psSOp       = iota // regular operator
	psStar             // *
	psTilde            // ~
	psSEquals          // =
	psSAtsign          // @
	psSImplicit        // ?varid
	psSBar             // |
	psSComment         // --...
	psSInvalid         // not a valid operator
)

// ---------------------------------------------------------------------------
// String and token matching helpers
// ---------------------------------------------------------------------------

// psSeq checks if the characters starting at the current position match the string s,
// advancing past them. Returns false (and leaves the lexer in an indeterminate position)
// if they don't match.
func psSeq(s string, st *psState) bool {
	for _, c := range s {
		if st.peek() != c {
			return false
		}
		st.advance()
	}
	return true
}

// psToken checks if the current position starts with the string s followed by a token-ending
// character (whitespace, brackets, or EOF).
func psToken(s string, st *psState) bool {
	return psSeq(s, st) && psTokenEnd(st.peek())
}

// psReadSymop reads a sequence of symbolic characters and classifies it.
func psReadSymop(st *psState) int {
	var chars []rune
	for psSymbolic(st.peek()) {
		chars = append(chars, st.peek())
		st.advance()
	}
	return psClassifySymop(chars, st)
}

func psClassifySymop(chars []rune, st *psState) int {
	if len(chars) == 0 {
		return psSInvalid
	}
	c := chars[0]
	if len(chars) == 1 {
		if c == '#' && psVaridStartChar(st.peek()) {
			return psSInvalid
		}
		if c == '?' && psVaridStartChar(st.peek()) {
			return psSImplicit
		}
		if c == '|' {
			return psSBar
		}
		switch c {
		case '*':
			return psStar
		case '~':
			return psTilde
		case '=':
			return psSEquals
		case '@':
			return psSAtsign
		case '.', '\\':
			return psSInvalid
		default:
			return psSOp
		}
	}
	// Multi-character
	isComment := chars[0] == '-' && chars[1] == '-'
	if isComment {
		return psSComment
	}
	if len(chars) == 2 {
		if !psValidSymopTwoChars(chars[0], chars[1]) {
			return psSInvalid
		}
	}
	return psSOp
}

func psValidSymopTwoChars(first, second rune) bool {
	switch first {
	case '-':
		return second != '-' && second != '>'
	case '=':
		return second != '>'
	case '<':
		return second != '-'
	case ':':
		return second != ':'
	}
	return true
}

// psExpressionOp returns true for symbolic types that can close a layout on a newline.
func psExpressionOp(symType int) bool {
	return symType == psSOp || symType == psStar
}

// ---------------------------------------------------------------------------
// Whitespace and indentation
// ---------------------------------------------------------------------------

func psSkipSpace(st *psState) {
	for {
		switch st.peek() {
		case ' ', '\t':
			st.skip()
		default:
			return
		}
	}
}

// psCountIndent skips whitespace/newlines and returns the indent of the first
// non-whitespace character on the next non-empty line.
func psCountIndent(st *psState) uint32 {
	var indent uint32
	for {
		switch st.peek() {
		case '\n', '\r', '\f':
			st.skip()
			indent = 0
		case ' ':
			st.skip()
			indent++
		case '\t':
			st.skip()
			indent += 8
		default:
			return indent
		}
	}
}

// ---------------------------------------------------------------------------
// Layout helpers
// ---------------------------------------------------------------------------

func psLayoutEnd(st *psState) psResult {
	if st.sym(psTokEnd) {
		st.indents.pop()
		return psResFinish(psTokEnd)
	}
	return psResCont
}

func psEndOrSemicolon(st *psState) psResult {
	res := psLayoutEnd(st)
	if res.finished {
		return res
	}
	if st.sym(psTokSemicolon) {
		return psResFinish(psTokSemicolon)
	}
	return psResCont
}

// ---------------------------------------------------------------------------
// Main parsing logic
// ---------------------------------------------------------------------------

func psEof(st *psState) psResult {
	if st.isEOF() {
		if st.sym(psTokEmpty) {
			return psResFinish(psTokEmpty)
		}
		res := psEndOrSemicolon(st)
		if res.finished {
			return res
		}
		return psResFail
	}
	return psResCont
}

func psInitialize(col uint32, st *psState) psResult {
	if st.indents.uninitialized() {
		st.markEnd()
		if psToken("module", st) {
			return psResFail
		}
		st.indents.push(uint16(col))
		return psResFinish(psTokIndent)
	}
	return psResCont
}

func psInitializeInit(st *psState) psResult {
	if st.indents.uninitialized() {
		col := st.column()
		if col == 0 {
			return psInitialize(col, st)
		}
	}
	return psResCont
}

func psDot(st *psState) psResult {
	if st.sym(psTokDot) && st.peek() == '.' {
		st.advance()
		st.markEnd()
		if st.sym(psTokDot) {
			return psResFinish(psTokDot)
		}
	}
	return psResCont
}

func psDedent(indent uint32, st *psState) psResult {
	if st.indents.smallerIndent(indent) {
		return psLayoutEnd(st)
	}
	return psResCont
}

func psNewlineWhere(indent uint32, st *psState) psResult {
	// is_newline_where: keep_layout && (SEMICOLON || END) && !WHERE && peek == 'w'
	if st.indents.keepLayout(uint16(indent)) &&
		(st.sym(psTokSemicolon) || st.sym(psTokEnd)) &&
		!st.sym(psTokWhere) &&
		st.peek() == 'w' {
		st.markEnd()
		if psToken("where", st) {
			return psEndOrSemicolon(st)
		}
		return psResFail
	}
	return psResCont
}

func psNewlineSemicolon(indent uint32, st *psState) psResult {
	if st.sym(psTokSemicolon) && st.indents.sameIndent(indent) {
		return psResFinish(psTokSemicolon)
	}
	return psResCont
}

func psNewlineInfix(indent uint32, symType int, st *psState) psResult {
	if st.indents.indentLessEq(indent) && (psExpressionOp(symType) || st.peek() == '`') {
		return psLayoutEnd(st)
	}
	return psResCont
}

func psWhere(st *psState) psResult {
	if psToken("where", st) {
		if st.sym(psTokWhere) {
			st.markEnd()
			return psResFinish(psTokWhere)
		}
		return psLayoutEnd(st)
	}
	return psResCont
}

func psIn(st *psState) psResult {
	if st.sym(psTokIn) && psToken("in", st) {
		st.markEnd()
		st.indents.pop()
		return psResFinish(psTokIn)
	}
	return psResCont
}

func psElse(st *psState) psResult {
	if psToken("else instance", st) {
		return psResCont
	}
	if psToken("else", st) {
		return psEndOrSemicolon(st)
	}
	return psResCont
}

func psInlineComment(st *psState) psResult {
	for {
		c := st.peek()
		if psIsNewline(c) || c == 0 {
			break
		}
		st.advance()
	}
	st.markEnd()
	return psResFinish(psTokComment)
}

func psMinus(st *psState) psResult {
	if !psSeq("--", st) {
		return psResCont
	}
	for st.peek() == '-' {
		st.advance()
	}
	if psSymbolic(st.peek()) {
		return psResFail
	}
	return psInlineComment(st)
}

func psMultilineComment(st *psState) psResult {
	for {
		switch st.peek() {
		case '-':
			st.advance()
			if st.peek() == '}' {
				st.advance()
				st.markEnd()
				return psResFinish(psTokComment)
			}
		case 0:
			res := psEof(st)
			if res.finished {
				return res
			}
			return psResFail
		default:
			st.advance()
		}
	}
}

func psBrace(st *psState) psResult {
	if st.peek() != '{' {
		return psResFail
	}
	st.advance()
	if st.peek() != '-' {
		return psResFail
	}
	st.advance()
	return psMultilineComment(st)
}

func psComment(st *psState) psResult {
	switch st.peek() {
	case '-':
		res := psMinus(st)
		if res.finished {
			return res
		}
		return psResFail
	case '{':
		res := psBrace(st)
		if res.finished {
			return res
		}
		return psResFail
	}
	return psResCont
}

func psSymopMarked(symType int, st *psState) psResult {
	switch symType {
	case psSInvalid, psStar, psTilde, psSImplicit:
		return psResFail
	case psSAtsign:
		return psResFinish(psTokAtsign)
	case psSEquals:
		return psResFinish(psTokEquals)
	case psSComment:
		return psInlineComment(st)
	default:
		return psResCont
	}
}

func psSymop(symType int, st *psState) psResult {
	if symType == psSBar {
		if st.sym(psTokBar) {
			st.markEnd()
			return psResFinish(psTokBar)
		}
		res := psLayoutEnd(st)
		if res.finished {
			return res
		}
		return psResFail
	}
	st.markEnd()
	res := psSymopMarked(symType, st)
	if res.finished {
		return res
	}
	return psResFail
}

func psCloseLayoutInList(st *psState) psResult {
	switch st.peek() {
	case ']':
		if st.sym(psTokEnd) {
			st.indents.pop()
			return psResFinish(psTokEnd)
		}
	case ',':
		st.advance()
		if st.sym(psTokComma) {
			st.markEnd()
			return psResFinish(psTokComma)
		}
		res := psLayoutEnd(st)
		if res.finished {
			return res
		}
		return psResFail
	}
	return psResCont
}

func psInlineTokens(st *psState) psResult {
	c := st.peek()
	isSymbolic := false

	switch c {
	case 'w':
		res := psWhere(st)
		if res.finished {
			return res
		}
		return psResFail
	case 'i':
		res := psIn(st)
		if res.finished {
			return res
		}
		return psResFail
	case 'e':
		res := psElse(st)
		if res.finished {
			return res
		}
		return psResFail
	case ')':
		res := psLayoutEnd(st)
		if res.finished {
			return res
		}
		return psResFail
	case '!', '#', '$', '%', '&', '*', '+', '.', '/', '<', '>',
		'?', '^', ':', '=', '-', '~', '@', '\\':
		isSymbolic = true
		// Fall through to comment check for '{' case below
		res := psComment(st)
		if res.finished {
			return res
		}
	case '{':
		res := psComment(st)
		if res.finished {
			return res
		}
	case '|':
		isSymbolic = true
	}

	if isSymbolic || psUnicodeSymbol(c) {
		s := psReadSymop(st)
		return psSymop(s, st)
	}
	return psCloseLayoutInList(st)
}

func psLayoutStart(col uint32, st *psState) psResult {
	if st.sym(psTokStart) {
		switch st.peek() {
		case '-':
			res := psMinus(st)
			if res.finished {
				return res
			}
		}
		st.indents.push(uint16(col))
		return psResFinish(psTokStart)
	}
	return psResCont
}

func psPostEndSemicolon(col uint32, st *psState) psResult {
	if st.sym(psTokSemicolon) && st.indents.indentLessEq(col) {
		return psResFinish(psTokSemicolon)
	}
	return psResCont
}

func psRepeatEnd(col uint32, st *psState) psResult {
	if st.sym(psTokEnd) && st.indents.smallerIndent(col) {
		return psLayoutEnd(st)
	}
	return psResCont
}

func psNewlineIndent(indent uint32, st *psState) psResult {
	res := psDedent(indent, st)
	if res.finished {
		return res
	}
	res = psCloseLayoutInList(st)
	if res.finished {
		return res
	}
	return psNewlineSemicolon(indent, st)
}

func psNewlineToken(indent uint32, st *psState) psResult {
	c := st.peek()
	isSymbolic := false
	switch c {
	case '!', '#', '$', '%', '&', '*', '+', '.', '/', '<', '>',
		'?', '^', ':', '=', '-', '~', '@', '\\', '|', '`':
		isSymbolic = true
	}
	if isSymbolic || psUnicodeSymbol(c) {
		s := psReadSymop(st)
		res := psNewlineInfix(indent, s, st)
		if res.finished {
			return res
		}
		return psResFail
	}
	res := psNewlineWhere(indent, st)
	if res.finished {
		return res
	}
	if st.peek() == 'i' {
		return psIn(st)
	}
	return psResCont
}

func psNewline(indent uint32, st *psState) psResult {
	res := psEof(st)
	if res.finished {
		return res
	}
	res = psInitialize(indent, st)
	if res.finished {
		return res
	}
	res = psComment(st)
	if res.finished {
		return res
	}
	res = psNewlineToken(indent, st)
	if res.finished {
		return res
	}
	return psNewlineIndent(indent, st)
}

func psImmediate(col uint32, st *psState) psResult {
	res := psLayoutStart(col, st)
	if res.finished {
		return res
	}
	res = psPostEndSemicolon(col, st)
	if res.finished {
		return res
	}
	res = psRepeatEnd(col, st)
	if res.finished {
		return res
	}
	return psInlineTokens(st)
}

func psInit(st *psState) psResult {
	res := psEof(st)
	if res.finished {
		return res
	}
	if st.allSyms() {
		return psResFail
	}
	res = psInitializeInit(st)
	if res.finished {
		return res
	}
	res = psDot(st)
	if res.finished {
		return res
	}
	return psResCont
}

func psScanMain(st *psState) psResult {
	psSkipSpace(st)
	res := psEof(st)
	if res.finished {
		return res
	}
	st.markEnd()
	if psIsNewline(st.peek()) {
		st.skip()
		indent := psCountIndent(st)
		return psNewline(indent, st)
	}
	col := st.column()
	return psImmediate(col, st)
}

func psScanAll(st *psState) psResult {
	res := psInit(st)
	if res.finished {
		return res
	}
	return psScanMain(st)
}

// PurescriptExternalScanner implements gotreesitter.ExternalScanner for tree-sitter-purescript.
//
// This is a Go port of the C external scanner from tree-sitter-purescript
// (https://github.com/purerl/tree-sitter-purescript). The scanner handles
// layout-sensitive indentation for PureScript's offside rule, tracking an
// indent stack and emitting layout tokens (semicolons, starts, ends), as
// well as qualified module dots, comments, and various keyword tokens.
//
// symbols holds the concrete gotreesitter.Symbol each external index maps to
// in the Language this instance was bound to (see ExternalScannerForLanguage).
// The scanner never hardcodes an absolute Symbol value: a blob regen can
// renumber the grammar's absolute symbol IDs without touching the externals
// list order, and a scanner that still emitted a stale hardcoded ID would
// silently produce the wrong (but still structurally valid) node type
// instead of failing loudly.
type PurescriptExternalScanner struct {
	symbols         [psTokenCount]gotreesitter.Symbol
	externalToToken []int
}

// ExternalScannerForLanguage binds the scanner's token slots to the loaded
// Language's ExternalSymbols positionally. A hardcoded absolute
// gotreesitter.Symbol constant here would emit the wrong token whenever a
// grammar bump renumbers purescript's external symbols.
func (PurescriptExternalScanner) ExternalScannerForLanguage(lang *gotreesitter.Language) gotreesitter.ExternalScanner {
	s := PurescriptExternalScanner{symbols: psDefaultSymTable}
	s.externalToToken = bindExternalScannerSpec(lang, psExternalScannerSpec, func(tokenIdx int, sym gotreesitter.Symbol) {
		s.symbols[tokenIdx] = sym
	})
	return s
}

func (s PurescriptExternalScanner) symbolTable() *[psTokenCount]gotreesitter.Symbol {
	if s.symbols == ([psTokenCount]gotreesitter.Symbol{}) {
		return &psDefaultSymTable
	}
	return &s.symbols
}

func (PurescriptExternalScanner) Create() any {
	return &psScannerState{}
}

func (PurescriptExternalScanner) Destroy(payload any) {}

func (PurescriptExternalScanner) Serialize(payload any, buf []byte) int {
	s := payload.(*psScannerState)
	if s.On() {
		n, ok := psSerializeExact(s.indents, buf)
		s.checkpointIncomplete = !ok
		return n
	}
	// Each indent is a uint16, so 2 bytes per entry.
	needed := len(s.indents) * 2
	if needed > len(buf) {
		return 0
	}
	for i, v := range s.indents {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return needed
}

func (PurescriptExternalScanner) Deserialize(payload any, buf []byte) {
	s := payload.(*psScannerState)
	if s.On() {
		s.checkpointIncomplete = false
		s.indents = psDeserializeExact(s.indents, buf)
		return
	}
	s.indents = s.indents[:0]
	els := len(buf) / 2
	if els == 0 {
		return
	}
	if cap(s.indents) < els {
		s.indents = make([]uint16, 0, els)
	}
	for i := 0; i < els; i++ {
		v := uint16(buf[i*2]) | uint16(buf[i*2+1])<<8
		s.indents = append(s.indents, v)
	}
}

func (sc PurescriptExternalScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	if len(sc.externalToToken) > 0 {
		var semanticValid [psTokenCount]bool
		for externalIdx, valid := range validSymbols {
			if !valid || externalIdx >= len(sc.externalToToken) {
				continue
			}
			tokenIdx := sc.externalToToken[externalIdx]
			if tokenIdx >= 0 && tokenIdx < psTokenCount {
				semanticValid[tokenIdx] = true
			}
		}
		validSymbols = semanticValid[:]
	}
	syms := sc.symbolTable()

	s := payload.(*psScannerState)
	if s.On() {
		return psScanExact(&s.indents, lexer, validSymbols, syms)
	}

	st := &psState{
		lexer:   lexer,
		symbols: validSymbols,
		indents: s,
	}

	result := psScanAll(st)
	if result.finished && result.sym != psTokFail {
		if result.sym >= 0 && result.sym < psTokenCount {
			// A separator owns the whitespace skipped to the next declaration.
			// Consume it here instead of emitting it again as newline extras.
			// Layout ends retain the earlier mark so enclosing declarations
			// stop before the newline, as they do in the C tree.
			if result.sym == psTokSemicolon && !st.advanced {
				lexer.MarkEnd()
			}
			lexer.SetResultSymbol(syms[result.sym])
		}
		return true
	}
	return false
}
