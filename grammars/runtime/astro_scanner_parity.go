//go:build !grammar_subset || grammar_subset_astro

package grammarruntime

import (
	"bytes"
	"encoding/binary"
	"sync"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// Exact port of the pinned tree-sitter-astro C scanner (C/src/scanner.c and
// C/src/tag.h at commit 213f6e6973d9b456c6e50e86f19f66877e7ef0ee).

// astroExactTagNames lists the initialized tag names from TAG_TYPES_BY_TAG_NAME
// (C/src/tag.h:157-284): 21 void tags (0..20), 102 non-void tags (22..123;
// END_OF_VOID_TAGS sits at 21), plus "custom" mapped separately to CUSTOM (126).
// Entries 124 and 125 of the 126-element C array are zero-initialized ("", AREA).
var astroExactTagNames = [...]string{
	"area", "base", "br", "col", "command", "embed", "frame", "hr", "image", "img",
	"input", "isindex", "keygen", "link", "menuitem", "meta", "nextid", "param", "source", "track", "wbr",
	"a", "abbr", "address", "article", "aside", "audio", "b", "bdi", "bdo", "blockquote", "body", "button",
	"canvas", "caption", "cite", "code", "colgroup", "data", "datalist", "dd", "del", "details", "dfn",
	"dialog", "div", "dl", "dt", "em", "fieldset", "figcaption", "figure", "footer", "form", "h1", "h2",
	"h3", "h4", "h5", "h6", "head", "header", "hgroup", "html", "i", "iframe", "ins", "kbd", "label",
	"legend", "li", "main", "map", "mark", "math", "menu", "meter", "nav", "noscript", "object", "ol",
	"optgroup", "option", "output", "p", "picture", "pre", "progress", "q", "rb", "rp", "rt", "rtc", "ruby",
	"s", "samp", "script", "section", "select", "slot", "small", "span", "strong", "style", "sub", "summary",
	"sup", "svg", "table", "tbody", "td", "template", "textarea", "tfoot", "th", "thead", "time", "title",
	"tr", "u", "ul", "var", "video",
}

const (
	astroExactEndOfVoidTags = 21  // END_OF_VOID_TAGS (C/src/tag.h:28)
	astroExactInterpolation = 124 // INTERPOLATION (C/src/tag.h:134)
	astroExactFragment      = 125 // FRAGMENT (C/src/tag.h:138)
	astroExactCustom        = 126 // CUSTOM (C/src/tag.h:140)
	astroExactEnd           = 127 // END_ (C/src/tag.h:142)
)

// astroExactType returns the TagType enum value for a named tag in C/src/tag.h:6-143. It searches
// the table: a scan uses astroExactTypes.
func astroExactType(name string) uint32 {
	for i, n := range astroExactTagNames {
		if n == name {
			if i >= astroExactEndOfVoidTags {
				return uint32(i + 1)
			}
			return uint32(i)
		}
	}
	panic("astro: no exact tag " + name)
}

// astroExactTypes returns the TagType of every name of the table.
var astroExactTypes = sync.OnceValue(func() map[string]uint32 { return tagTypes(astroExactTagNames[:], astroExactType) })

var (
	astroExactScript   = astroExactType("script")
	astroExactStyle    = astroExactType("style")
	astroExactHTML     = astroExactType("html")
	astroExactHead     = astroExactType("head")
	astroExactBody     = astroExactType("body")
	astroExactLI       = astroExactType("li")
	astroExactDT       = astroExactType("dt")
	astroExactDD       = astroExactType("dd")
	astroExactP        = astroExactType("p")
	astroExactColgroup = astroExactType("colgroup")
	astroExactCol      = astroExactType("col")
	astroExactRB       = astroExactType("rb")
	astroExactRT       = astroExactType("rt")
	astroExactRP       = astroExactType("rp")
	astroExactOptgroup = astroExactType("optgroup")
	astroExactTR       = astroExactType("tr")
	astroExactTD       = astroExactType("td")
	astroExactTH       = astroExactType("th")
	astroExactNotInPar = func() map[uint32]bool { // TAG_TYPES_NOT_ALLOWED_IN_PARAGRAPHS (C/src/tag.h:286-291)
		m := map[uint32]bool{}
		for _, n := range []string{
			"address", "article", "aside", "blockquote", "details", "div", "dl",
			"fieldset", "figcaption", "figure", "footer", "form", "h1", "h2",
			"h3", "h4", "h5", "h6", "header", "hr", "main",
			"nav", "ol", "p", "pre", "section",
		} {
			m[astroExactType(n)] = true
		}
		return m
	}()
)

// astroExactTag mirrors Tag in C/src/tag.h:152-155.
type astroExactTag = htmlCTag

// astroExactTypeForName ports tag_type_for_name (C/src/tag.h:293-304).
// Note: TAG_TYPES_BY_TAG_NAME[126] has 124 initialized entries, so slots 124-125
// are {"", AREA}; an empty name therefore matches slot 124 and returns AREA (0).
func astroExactTypeForName(name []byte) uint32 {
	if len(name) == 0 {
		return 0
	}
	if t, ok := astroExactTypes()[string(name)]; ok {
		return t
	}
	return astroExactCustom // also for the name "custom"
}

// astroExactTagForName ports tag_for_name (C/src/tag.h:313-322).
func astroExactTagForName(name []byte) astroExactTag {
	t := astroExactTag{typ: astroExactTypeForName(name)}
	if t.typ == astroExactCustom {
		t.name = name
	}
	return t
}

// astroExactTagEq ports tag_eq (C/src/tag.h:334-349).
func astroExactTagEq(a, b *astroExactTag) bool {
	if a.typ != b.typ {
		return false
	}
	if a.typ == astroExactCustom {
		return bytes.Equal(a.name, b.name)
	}
	return true
}

// astroExactCanContain ports tag_can_contain (C/src/tag.h:351-398).
func astroExactCanContain(self, other *astroExactTag) bool {
	child := other.typ
	if child == astroExactInterpolation {
		return true
	}
	switch self.typ {
	case astroExactLI:
		return child != astroExactLI
	case astroExactDT, astroExactDD:
		return child != astroExactDT && child != astroExactDD
	case astroExactP:
		return !astroExactNotInPar[child]
	case astroExactColgroup:
		return child == astroExactCol
	case astroExactRB, astroExactRT, astroExactRP:
		return child != astroExactRB && child != astroExactRT && child != astroExactRP
	case astroExactOptgroup:
		return child != astroExactOptgroup
	case astroExactTR:
		return child != astroExactTR
	case astroExactTD, astroExactTH:
		return child != astroExactTD && child != astroExactTH && child != astroExactTR
	}
	return true
}

// copyStrncpyExact mirrors C strncpy(dst, src, n): copies bytes up to the first
// NUL byte and zero-pads the remaining bytes of dst[:n]. Reports whether every
// byte of src[:n] was preserved verbatim.
func copyStrncpyExact(dst, src []byte) bool {
	preserved := true
	stopped := false
	for i := range dst {
		if !stopped && i < len(src) {
			if src[i] == 0 {
				stopped = true
				dst[i] = 0
				continue
			}
			dst[i] = src[i]
		} else {
			dst[i] = 0
			if i < len(src) && src[i] != 0 {
				preserved = false
			}
		}
	}
	return preserved
}

// astroSerializeExact ports serialize (C/src/scanner.c:37-69) and reports
// whether the serialized bytes represent the full tag stack without loss.
func astroSerializeExact(tags []astroExactTag, buf []byte) (int, bool) {
	const limit = 1024 // TREE_SITTER_SERIALIZATION_BUFFER_SIZE
	if len(buf) < 4 {
		return 0, false
	}
	tagCount := min(len(tags), 0xFFFF)
	complete := tagCount == len(tags)
	serialized := 0
	size := 4
	for ; serialized < tagCount; serialized++ {
		tag := &tags[serialized]
		if tag.typ == astroExactCustom {
			n := len(tag.name)
			if n > 255 {
				n = 255
				complete = false
			}
			if size+2+n >= limit || size+2+n > len(buf) {
				break
			}
			buf[size] = byte(tag.typ)
			size++
			buf[size] = byte(n)
			size++
			if !copyStrncpyExact(buf[size:size+n], tag.name[:n]) {
				complete = false
			}
			size += n
		} else {
			if size+1 >= limit || size+1 > len(buf) {
				break
			}
			buf[size] = byte(tag.typ)
			size++
		}
	}
	binary.LittleEndian.PutUint16(buf[0:], uint16(serialized))
	binary.LittleEndian.PutUint16(buf[2:], uint16(tagCount))
	return size, complete && serialized == tagCount
}

// astroDeserializeExact ports deserialize (C/src/scanner.c:71-110).
func astroDeserializeExact(tags []htmlCTag, buf []byte) []htmlCTag {
	tags = tags[:0]
	if len(buf) == 0 {
		return tags
	}
	at := func(i int) byte {
		if i < len(buf) {
			return buf[i]
		}
		return 0
	}
	serialized := int(at(0)) | int(at(1))<<8
	tagCount := int(at(2)) | int(at(3))<<8
	size := 4
	if tagCount > 0 {
		iter := 0
		for ; iter < serialized; iter++ {
			tags = htmlCPush(tags, htmlCTag{typ: uint32(int32(int8(at(size))))})
			tag := &tags[len(tags)-1]
			size++
			if tag.typ == astroExactCustom {
				n := int(at(size))
				size++
				for j := 0; j < n; j++ {
					tag.name = append(tag.name, at(size+j))
				}
				size += n
			}
		}
		for ; iter < tagCount; iter++ {
			tags = htmlCPush(tags, htmlCTag{typ: astroExactEnd})
		}
	}
	return tags
}

type astroExactScan struct {
	lx   *gotreesitter.ExternalLexer
	vs   []bool
	syms *[astroTokenCount]gotreesitter.Symbol
	tags *[]astroExactTag
	name htmlCNameBuffer // the name that scanTagName returned last
}

func (a *astroExactScan) la() int32          { return cLookahead(a.lx) }
func (a *astroExactScan) eof() bool          { return a.lx.EOF() }
func (a *astroExactScan) adv()               { a.lx.Advance(false) }
func (a *astroExactScan) skip()              { a.lx.Advance(true) }
func (a *astroExactScan) mark()              { a.lx.MarkEnd() }
func (a *astroExactScan) res(tok int)        { a.lx.SetResultSymbol(a.syms[tok]) }
func (a *astroExactScan) valid(tok int) bool { return tok < len(a.vs) && a.vs[tok] }
func (a *astroExactScan) pop()               { *a.tags = (*a.tags)[:len(*a.tags)-1] }

// scanTagName ports scan_tag_name (C/src/scanner.c:112-121).
func (a *astroExactScan) scanTagName() []byte {
	name := a.name[:0]
	for cIsAlnum(rune(a.la())) || a.la() == '-' || a.la() == ':' || a.la() == '.' {
		name = append(name, byte(a.la()))
		a.adv()
	}
	return name
}

// scanComment ports scan_comment (C/src/scanner.c:123-152).
func (a *astroExactScan) scanComment() bool {
	if a.la() != '-' {
		return false
	}
	a.adv()
	if a.la() != '-' {
		return false
	}
	a.adv()
	dashes := 0
	for a.la() != 0 {
		switch a.la() {
		case '-':
			dashes++
		case '>':
			if dashes >= 2 {
				a.res(astroTokComment)
				a.adv()
				a.mark()
				return true
			}
			dashes = 0
		default:
			dashes = 0
		}
		a.adv()
	}
	return false
}

const (
	astroRawEndFrontmatter = 0
	astroRawEndCurly       = 1
)

// scanJSBacktickString ports scan_js_backtick_string (C/src/scanner.c:165-187).
func (a *astroExactScan) scanJSBacktickString() {
	a.adv()
	a.runJSFrames(astroJSFrame{kind: astroJSFrameBacktick})
}

// scanJSString ports scan_js_string (C/src/scanner.c:189-213).
func (a *astroExactScan) scanJSString() {
	if a.la() == '`' {
		a.scanJSBacktickString()
		return
	}
	a.scanJSQuotedString()
}

// scanJSQuotedString scans a single- or double-quoted JS string, including
// backslash escapes (C/src/scanner.c:189-213). It is a flat loop: a quoted
// string cannot contain a nested template, so it needs no frame.
func (a *astroExactScan) scanJSQuotedString() {
	endChar := int32(int8(a.la()))
	a.adv()
	for a.la() != 0 {
		if a.la() == '\\' {
			a.adv()
		} else if a.la() == endChar {
			a.adv()
			return
		}
		a.adv()
	}
}

// astroJSCommentState tracks whether the JS scanner is inside a comment.
type astroJSCommentState int

const (
	astroNotInComment astroJSCommentState = iota
	astroSingleLine
	astroMultiLine
)

// astroJSFrameKind identifies the explicit frames of runJSFrames.
type astroJSFrameKind int

const (
	astroJSFrameExpr astroJSFrameKind = iota
	astroJSFrameBacktick
)

// astroJSFrame is one explicit stack frame replacing one level of the
// mutual recursion between scan_js_backtick_string and
// scan_js_expr_with_delimiter in C/src/scanner.c:165-310. The frame slice
// in runJSFrames grows with actual nesting instead of the Go call stack.
type astroJSFrame struct {
	kind astroJSFrameKind
	// Expression-frame state (scan_js_expr_with_delimiter).
	endType        int
	delimiterIndex int
	curlyCount     int
	inComment      astroJSCommentState
}

// popJSFrame pops the top frame. When an expression frame returns to the
// backtick frame that entered it via "${", the backtick scanner advances
// once, consuming the "}" the expression stopped at (or nothing at EOF),
// exactly as after the recursive call in C/src/scanner.c:165-187.
func (a *astroExactScan) popJSFrame(stack []astroJSFrame) []astroJSFrame {
	popped := stack[len(stack)-1]
	stack = stack[:len(stack)-1]
	if popped.kind == astroJSFrameExpr && len(stack) > 0 && stack[len(stack)-1].kind == astroJSFrameBacktick {
		a.adv()
	}
	return stack
}

// scanJSExprWithDelimiter ports scan_js_expr_with_delimiter (C/src/scanner.c:216-310).
func (a *astroExactScan) scanJSExprWithDelimiter(endType int) {
	a.mark()
	a.runJSFrames(astroJSFrame{kind: astroJSFrameExpr, endType: endType, delimiterIndex: 1})
}

// runJSFrames is the iterative driver behind scanJSBacktickString and
// scanJSExprWithDelimiter (C/src/scanner.c:165-310; also entered from
// scan_permissible_text at C/src/scanner.c:476-559 and from scan at
// C/src/scanner.c:573). Each iteration performs one step of the top frame,
// mirroring one iteration of the corresponding C loop, including where
// that loop advances, breaks, or continues without advancing. "${" in a
// backtick frame pushes a curly expression frame; a backtick in an
// expression frame pushes a backtick frame. Every step advances the
// lexer, changes mode, pushes, pops, or ends via the EOF pop below.
func (a *astroExactScan) runJSFrames(initial astroJSFrame) {
	const endFrontmatter = "\n---"
	var buf [16]astroJSFrame
	stack := append(buf[:0], initial)
	for len(stack) > 0 {
		if a.la() == 0 {
			stack = a.popJSFrame(stack)
			continue
		}
		top := &stack[len(stack)-1]
		switch top.kind {
		case astroJSFrameBacktick:
			if a.la() == '$' {
				a.adv()
				if a.la() == '{' {
					a.adv()
					a.mark()
					stack = append(stack, astroJSFrame{kind: astroJSFrameExpr, endType: astroRawEndCurly, delimiterIndex: 1})
				}
				// "$" not followed by "{": the C loop continues without
				// the trailing advance and re-reads the current char.
			} else if a.la() == '`' {
				a.adv()
				stack = a.popJSFrame(stack)
			} else {
				a.adv()
			}
		case astroJSFrameExpr:
			if top.inComment == astroNotInComment {
				if top.endType == astroRawEndFrontmatter {
					if top.delimiterIndex == 0 {
						a.mark()
					}
					if a.la() == int32(endFrontmatter[top.delimiterIndex]) {
						top.delimiterIndex++
						if top.delimiterIndex == len(endFrontmatter) {
							stack = a.popJSFrame(stack)
							continue
						}
					} else {
						a.mark()
						if a.la() == '\n' {
							top.delimiterIndex = 1
						} else {
							top.delimiterIndex = 0
						}
					}
				} else if top.endType == astroRawEndCurly {
					a.mark()
					if a.la() == '{' {
						top.curlyCount++
					} else if a.la() == '}' {
						if top.curlyCount == 0 {
							a.mark()
							stack = a.popJSFrame(stack)
							continue
						}
						top.curlyCount--
					}
				}
				if a.la() == '"' || a.la() == '\'' {
					a.scanJSQuotedString()
					continue
				}
				if a.la() == '`' {
					a.adv()
					stack = append(stack, astroJSFrame{kind: astroJSFrameBacktick})
					continue
				}
				if a.la() == '/' {
					a.adv()
					if a.la() == '/' {
						top.inComment = astroSingleLine
					} else if a.la() == '*' {
						top.inComment = astroMultiLine
					}
					continue
				}
			} else if top.inComment == astroSingleLine {
				if a.la() == '\n' {
					top.inComment = astroNotInComment
					if top.endType == astroRawEndFrontmatter {
						top.delimiterIndex = 1
					} else {
						top.delimiterIndex = 0
					}
					a.mark()
				}
			} else if top.inComment == astroMultiLine {
				if a.la() == '*' {
					a.adv()
					if a.la() == '/' {
						top.inComment = astroNotInComment
						top.delimiterIndex = 0
					} else {
						continue
					}
				}
			}
			a.adv()
		}
	}
}

// scanRawText ports scan_raw_text (C/src/scanner.c:312-335).
// Upstream C calls array_back(&scanner->tags) at C/src/scanner.c:315 without
// checking scanner->tags.size == 0, which aborts under synthetic empty-stack
// RAW_TEXT calls (reproduced in TestAstroRawTextEmptyStackDoesNotPanic); in
// real parses RAW_TEXT is only valid after SCRIPT_START_TAG_NAME or
// STYLE_START_TAG_NAME pushes a tag.
func (a *astroExactScan) scanRawText() bool {
	if len(*a.tags) == 0 {
		return false
	}
	a.mark()
	endDelim := "</style"
	if (*a.tags)[len(*a.tags)-1].typ == astroExactScript {
		endDelim = "</script"
	}
	idx := 0
	for a.la() != 0 {
		if a.la() == int32(endDelim[idx]) {
			idx++
			if idx == len(endDelim) {
				break
			}
			a.adv()
		} else {
			idx = 0
			a.adv()
			a.mark()
		}
	}
	a.res(astroTokRawText)
	return true
}

// scanImplicitEndTag ports scan_implicit_end_tag (C/src/scanner.c:342-397).
func (a *astroExactScan) scanImplicitEndTag() bool {
	var parent *astroExactTag
	if n := len(*a.tags); n > 0 {
		parent = &(*a.tags)[n-1]
	}
	isClosing := false
	if a.la() == '/' {
		isClosing = true
		a.adv()
	} else if parent != nil && parent.typ < astroExactEndOfVoidTags {
		a.pop()
		a.res(astroTokImplicitEndTag)
		return true
	}

	name := a.scanTagName()
	if len(name) == 0 && !a.eof() {
		return false
	}
	next := astroExactTagForName(name)

	if isClosing {
		if n := len(*a.tags); n > 0 && astroExactTagEq(&(*a.tags)[n-1], &next) {
			return false
		}
		for i := len(*a.tags); i > 0; i-- {
			if (*a.tags)[i-1].typ == next.typ {
				a.pop()
				a.res(astroTokImplicitEndTag)
				return true
			}
		}
	} else if parent != nil &&
		(!astroExactCanContain(parent, &next) ||
			((parent.typ == astroExactHTML || parent.typ == astroExactHead || parent.typ == astroExactBody) && a.eof())) {
		a.pop()
		a.res(astroTokImplicitEndTag)
		return true
	}
	return false
}

// scanStartTagName ports scan_start_tag_name (C/src/scanner.c:399-429).
func (a *astroExactScan) scanStartTagName() bool {
	name := a.scanTagName()
	if len(name) == 0 {
		if a.la() == '>' {
			a.adv()
			*a.tags = htmlCPush(*a.tags, astroExactTag{typ: astroExactFragment})
			a.res(astroTokFragmentTagDelim)
			return true
		}
		return false
	}
	tag := astroExactTagForName(name)
	*a.tags = htmlCPush(*a.tags, tag)
	switch tag.typ {
	case astroExactScript:
		a.res(astroTokScriptStartTagName)
	case astroExactStyle:
		a.res(astroTokStyleStartTagName)
	default:
		a.res(astroTokStartTagName)
	}
	return true
}

// scanEndTagName ports scan_end_tag_name (C/src/scanner.c:431-461).
func (a *astroExactScan) scanEndTagName() bool {
	name := a.scanTagName()
	if len(name) == 0 {
		if a.la() == '>' {
			a.adv()
			if len(*a.tags) > 0 && (*a.tags)[len(*a.tags)-1].typ == astroExactFragment {
				a.pop()
				a.res(astroTokFragmentTagDelim)
				return true
			}
			a.res(astroTokErroneousEndTagName)
			return true
		}
		return false
	}
	tag := astroExactTagForName(name)
	if n := len(*a.tags); n > 0 && astroExactTagEq(&(*a.tags)[n-1], &tag) {
		a.pop()
		a.res(astroTokEndTagName)
	} else {
		a.res(astroTokErroneousEndTagName)
	}
	return true
}

// scanSelfClosing ports scan_self_closing_tag_delimiter (C/src/scanner.c:463-474).
// On an empty tag stack C leaves result_symbol at its initial 0 (START_TAG_NAME).
func (a *astroExactScan) scanSelfClosing() bool {
	a.adv()
	if a.la() == '>' {
		a.adv()
		if len(*a.tags) > 0 {
			a.pop()
			a.res(astroTokSelfClosingTagDelim)
		} else {
			a.res(astroTokStartTagName)
		}
		return true
	}
	return false
}

// scanPermissibleText ports scan_permissible_text (C/src/scanner.c:476-559).
func (a *astroExactScan) scanPermissibleText() bool {
	thereIsText := false
	for a.la() != 0 {
		if a.la() == '{' || a.la() == '}' {
			break
		}
		if a.la() == '\'' || a.la() == '"' || a.la() == '`' {
			a.scanJSString()
			thereIsText = true
			a.mark()
			continue
		}
		if a.la() == '/' {
			a.adv()
			thereIsText = true
			if a.la() == '/' {
				for a.la() != '\r' && a.la() != '\n' && a.la() != 0 {
					a.adv()
				}
			}
			if a.la() == '*' {
				for a.la() != 0 {
					a.adv()
					if a.la() == '*' {
						a.adv()
						if a.la() == '/' {
							a.adv()
							break
						}
					}
				}
			}
			thereIsText = true
			a.mark()
			continue
		}
		if a.la() == '<' {
			a.adv()
			if astroIsASCIIAlpha(rune(a.la())) || a.la() == '/' || a.la() == '?' || a.la() == '>' {
				break
			}
			thereIsText = true
			a.mark()
			continue
		}
		a.adv()
		thereIsText = true
		a.mark()
	}
	if thereIsText {
		a.res(astroTokPermissibleText)
		return true
	}
	return false
}

// astroScanExact ports scan (C/src/scanner.c:561-680).
func astroScanExact(tags *[]astroExactTag, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[astroTokenCount]gotreesitter.Symbol) bool {
	a := &astroExactScan{lx: lexer, vs: validSymbols, syms: syms, tags: tags}

	if a.valid(astroTokFrontmatterJSBlock) && len(*a.tags) == 0 {
		a.scanJSExprWithDelimiter(astroRawEndFrontmatter)
		a.res(astroTokFrontmatterJSBlock)
		return true
	}
	if a.valid(astroTokRawText) && !a.valid(astroTokStartTagName) && !a.valid(astroTokEndTagName) {
		return a.scanRawText()
	}
	if a.valid(astroTokAttributeJSExpr) {
		a.scanJSExprWithDelimiter(astroRawEndCurly)
		a.res(astroTokAttributeJSExpr)
		return true
	}

	if a.valid(astroTokPermissibleText) {
		if cIsSpace(rune(a.la())) {
			return a.scanPermissibleText()
		}
	} else {
		for cIsSpace(rune(a.la())) {
			a.skip()
		}
	}

	definitelyNotPermissibleText := false
	switch a.la() {
	case '<':
		a.mark()
		a.adv()
		if a.la() == '!' {
			a.adv()
			return a.scanComment()
		}
		if a.valid(astroTokImplicitEndTag) {
			return a.scanImplicitEndTag()
		}
		if a.valid(astroTokPermissibleText) {
			if astroIsASCIIAlpha(rune(a.la())) || a.la() == '/' || a.la() == '?' || a.la() == '>' {
				definitelyNotPermissibleText = true
			}
		}
	case 0:
		definitelyNotPermissibleText = true
		if a.valid(astroTokImplicitEndTag) {
			return a.scanImplicitEndTag()
		}
	case '/':
		if a.valid(astroTokSelfClosingTagDelim) {
			return a.scanSelfClosing()
		}
	case '{':
		if a.valid(astroTokInterpolationStart) {
			a.adv()
			*a.tags = htmlCPush(*a.tags, astroExactTag{typ: astroExactInterpolation})
			a.res(astroTokInterpolationStart)
			return true
		}
	case '}':
		if a.valid(astroTokImplicitEndTag) {
			return a.scanImplicitEndTag()
		}
		if a.valid(astroTokInterpolationEnd) && len(*a.tags) > 0 && (*a.tags)[len(*a.tags)-1].typ == astroExactInterpolation {
			a.adv()
			a.pop()
			a.res(astroTokInterpolationEnd)
			return true
		}
	case '`':
		if a.valid(astroTokAttributeBacktickStr) {
			a.scanJSBacktickString()
			a.mark()
			a.res(astroTokAttributeBacktickStr)
			return true
		}
	default:
		if (a.valid(astroTokStartTagName) || a.valid(astroTokEndTagName)) && !a.valid(astroTokRawText) {
			if a.valid(astroTokStartTagName) {
				return a.scanStartTagName()
			}
			return a.scanEndTagName()
		}
	}

	if !definitelyNotPermissibleText && a.valid(astroTokPermissibleText) {
		return a.scanPermissibleText()
	}
	return false
}
