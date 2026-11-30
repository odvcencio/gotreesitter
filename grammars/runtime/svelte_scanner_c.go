//go:build !grammar_subset || grammar_subset_svelte

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// The C-faithful scan of svelte: a line-by-line port of the pinned C scanner
// (tree-sitter-svelte src/scanner.c and src/tag.h at the commit of
// svelteExternalScannerSpec), used only when the core turns the scanner mode on
// (internal/scanmode). Its tag.h numbers the tags like tree-sitter-html's (the saved
// state is the html one, html_tags_c.go) but keys the table by lowercase names and
// keeps the case of a tag name: <DIV> is a custom tag, <div> is DIV.

type svelteC struct {
	lx   *gotreesitter.ExternalLexer
	vs   []bool
	syms *[svelteTokenCount]gotreesitter.Symbol
	tags *[]htmlCTag
}

func (c *svelteC) la() int32   { return scanmode.CLookahead(c.lx) }
func (c *svelteC) eof() bool   { return scanmode.AtEOF(c.lx) }
func (c *svelteC) adv()        { c.lx.Advance(false) }
func (c *svelteC) skip()       { c.lx.Advance(true) }
func (c *svelteC) mark()       { c.lx.MarkEnd() }
func (c *svelteC) res(tok int) { c.lx.SetResultSymbol(c.syms[tok]) }
func (c *svelteC) valid(tok int) bool {
	return tok < len(c.vs) && c.vs[tok]
}
func (c *svelteC) pop() { *c.tags = (*c.tags)[:len(*c.tags)-1] }

// svelteCTagForName is tag_type_for_name and tag_for_name of tag.h:287-316: the table
// holds lowercase names, and the name is compared as it is.
func svelteCTagForName(name []byte) htmlCTag {
	for i, n := range htmlCTagNames {
		if len(n) != len(name) {
			continue
		}
		same := true
		for j := 0; j < len(n); j++ {
			l := n[j]
			if l >= 'A' && l <= 'Z' {
				l += 'a' - 'A'
			}
			if l != name[j] {
				same = false
				break
			}
		}
		if same {
			t := uint32(i)
			if i >= htmlCEndOfVoidTags {
				t = uint32(i + 1)
			}
			if t == htmlCCustom {
				return htmlCTag{typ: t, name: name}
			}
			return htmlCTag{typ: t}
		}
	}
	return htmlCTag{typ: htmlCCustom, name: name}
}

// scanTagName is scan_tag_name (scanner.c:107-135): the case is kept, and '.' is a name
// character.
func (c *svelteC) scanTagName() []byte {
	var name []byte
	for cIsAlnum(rune(c.la())) || c.la() == '-' || c.la() == ':' || c.la() == '.' {
		name = append(name, byte(c.la()))
		c.adv()
	}
	return name
}

// scanComment is scan_comment (scanner.c:137-165).
func (c *svelteC) scanComment() bool {
	if c.la() != '-' {
		return false
	}
	c.adv()
	if c.la() != '-' {
		return false
	}
	c.adv()
	dashes := 0
	for c.la() != 0 {
		switch c.la() {
		case '-':
			dashes++
		case '>':
			if dashes >= 2 {
				c.res(svelteTokComment)
				c.adv()
				c.mark()
				return true
			}
			dashes = 0
		default:
			dashes = 0
		}
		c.adv()
	}
	return false
}

// scanJSBlockComment is scan_javascript_block_comment (scanner.c:172-190).
func (c *svelteC) scanJSBlockComment() bool {
	if c.la() != '*' {
		return false
	}
	c.adv()
	for c.la() != 0 {
		if c.la() == '*' {
			c.adv()
			if c.la() == '/' {
				c.adv()
				return true
			}
		} else {
			c.adv()
		}
	}
	return false
}

// scanJSLineComment is scan_javascript_line_comment (scanner.c:196-211).
func (c *svelteC) scanJSLineComment() bool {
	if c.la() != '/' {
		return false
	}
	c.adv()
	for c.la() != 0 {
		switch c.la() {
		case '\n', '\r':
			c.adv()
			return true
		default:
			c.adv()
		}
	}
	return false
}

// scanJSBalancedBrace is scan_javascript_balanced_brace (scanner.c:215-249). The brace
// level is a uint8_t and wraps.
func (c *svelteC) scanJSBalancedBrace() bool {
	if c.la() != '{' {
		return false
	}
	var level uint8
	c.adv()
	for c.la() != 0 {
		switch c.la() {
		case '`':
			c.scanJSTemplateString()
		case '\\':
			c.adv()
			c.adv()
		case '\'', '"':
			c.scanJSQuotedString(c.la())
		case '{':
			level++
			c.adv()
		case '}':
			c.adv()
			if level == 0 {
				return true
			}
			level--
		default:
			c.adv()
		}
	}
	return false
}

// scanJSQuotedString is scan_javascript_quoted_string (scanner.c:253-272).
func (c *svelteC) scanJSQuotedString(delimiter int32) bool {
	if c.la() != delimiter {
		return false
	}
	c.adv()
	for c.la() != 0 {
		if c.la() == '\\' {
			c.adv()
			c.adv()
		} else {
			if c.la() == delimiter {
				c.adv()
				return true
			}
			c.adv()
		}
	}
	return false
}

// scanJSTemplateString is scan_javascript_template_string (scanner.c:276-300).
func (c *svelteC) scanJSTemplateString() bool {
	if c.la() != '`' {
		return false
	}
	c.adv()
	for c.la() != 0 {
		switch c.la() {
		case '$':
			c.adv()
			if c.la() == '{' {
				c.scanJSBalancedBrace()
			}
		case '\\':
			c.adv()
			c.adv()
		case '`':
			c.adv()
			return true
		default:
			c.adv()
		}
	}
	return false
}

// scanRawText is scan_raw_text (scanner.c:302-328). The comparison casts the upper-cased
// character to char, so a code point whose low byte is an ASCII letter of the delimiter
// matches it.
func (c *svelteC) scanRawText() bool {
	if len(*c.tags) == 0 {
		return false
	}
	c.mark()
	end := "</STYLE"
	if (*c.tags)[len(*c.tags)-1].typ == htmlCScript {
		end = "</SCRIPT"
	}
	idx := 0
	for c.la() != 0 {
		if int8(htmlCUpper(c.la())) == int8(end[idx]) {
			idx++
			if idx == len(end) {
				break
			}
			c.adv()
		} else {
			idx = 0
			c.adv()
			c.mark()
		}
	}
	c.res(svelteTokRawText)
	return true
}

// scanRawTextSnippet is scan_svelte_raw_text_snippet (scanner.c:333-386).
func (c *svelteC) scanRawTextSnippet() bool {
	for cIsSpace(rune(c.la())) {
		c.skip()
	}
	c.res(svelteTokSvelteRawTextSnippetArgs)
	var level uint8
	advancedOnce := false
	for !c.eof() {
		switch c.la() {
		case '/':
			c.adv()
			if c.la() == '*' {
				c.scanJSBlockComment()
			} else if c.la() == '/' {
				c.scanJSLineComment()
			}
		case '\\':
			c.adv()
		case '"', '\'':
			c.scanJSQuotedString(c.la())
		case '`':
			c.scanJSTemplateString()
		case ')':
			if level == 0 {
				c.mark()
				return advancedOnce
			}
			c.adv()
			level--
		case '(':
			c.adv()
			level++
		default:
			c.adv()
		}
		advancedOnce = true
	}
	return false
}

// scanSvelteRawText is scan_svelte_raw_text (scanner.c:388-519). When it returns true
// after the block comment of :412 it has set no result symbol, so the lexer's initial
// symbol 0 (START_TAG_NAME) stands.
func (c *svelteC) scanSvelteRawText() bool {
	for cIsSpace(rune(c.la())) {
		c.skip()
	}
	if (c.la() == '@' && c.valid(svelteTokAt)) || (c.la() == '#' && c.valid(svelteTokHash)) ||
		(c.la() == ':' && c.valid(svelteTokColon)) {
		return false
	}
	if c.la() == '@' || c.la() == '#' || c.la() == ':' {
		return false
	}
	advancedOnce := false
	if c.la() == '/' && c.valid(svelteTokSlash) {
		c.adv()
		if c.la() == '*' {
			if c.scanJSBlockComment() {
				c.res(svelteTokStartTagName)
				return true
			}
			return false
		}
		if c.la() != '/' {
			return false
		}
		advancedOnce = true
	}
	result := svelteTokSvelteRawText
	if c.valid(svelteTokSvelteRawTextEach) {
		result = svelteTokSvelteRawTextEach
	}
	c.res(result)
	var level uint8
	for !c.eof() {
		switch c.la() {
		case '/':
			c.adv()
			advancedOnce = true
			if c.la() == '*' {
				c.scanJSBlockComment()
			} else if c.la() == '/' {
				c.scanJSLineComment()
			}
		case '\\':
			c.adv()
			advancedOnce = true
		case '"', '\'':
			c.scanJSQuotedString(c.la())
			advancedOnce = true
		case '`':
			c.scanJSTemplateString()
			advancedOnce = true
		case '}':
			if level == 0 {
				c.mark()
				return advancedOnce
			}
			c.adv()
			level--
			advancedOnce = true
		case '{':
			c.adv()
			level++
			advancedOnce = true
		case 'a':
			if result == svelteTokSvelteRawTextEach {
				c.mark()
				c.adv()
				advancedOnce = true
				if c.la() == 's' {
					c.adv()
					if cIsSpace(rune(c.la())) {
						return advancedOnce
					}
				}
			} else {
				c.adv()
				advancedOnce = true
			}
		default:
			c.adv()
			advancedOnce = true
		}
	}
	return false
}

// scanImplicitEndTag is scan_implicit_end_tag (scanner.c:526-577).
func (c *svelteC) scanImplicitEndTag() bool {
	var parent *htmlCTag
	if n := len(*c.tags); n > 0 {
		parent = &(*c.tags)[n-1]
	}
	isClosing := false
	if c.la() == '/' {
		isClosing = true
		c.adv()
	} else if parent != nil && parent.typ < htmlCEndOfVoidTags {
		c.pop()
		c.res(svelteTokImplicitEndTag)
		return true
	}
	name := c.scanTagName()
	if len(name) == 0 && !c.eof() {
		return false
	}
	next := svelteCTagForName(name)
	if isClosing {
		if n := len(*c.tags); n > 0 && htmlCTagEq(&(*c.tags)[n-1], &next) {
			return false
		}
		for i := len(*c.tags); i > 0; i-- {
			if (*c.tags)[i-1].typ == next.typ {
				c.pop()
				c.res(svelteTokImplicitEndTag)
				return true
			}
		}
	} else if parent != nil &&
		(!htmlCCanContain(parent, &next) ||
			((parent.typ == htmlCHTML || parent.typ == htmlCHead || parent.typ == htmlCBody) && c.eof())) {
		c.pop()
		c.res(svelteTokImplicitEndTag)
		return true
	}
	return false
}

// scanStartTagName is scan_start_tag_name (scanner.c:579-602).
func (c *svelteC) scanStartTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := svelteCTagForName(name)
	*c.tags = append(*c.tags, tag)
	switch tag.typ {
	case htmlCScript:
		c.res(svelteTokScriptStartTagName)
	case htmlCStyle:
		c.res(svelteTokStyleStartTagName)
	default:
		c.res(svelteTokStartTagName)
	}
	return true
}

// scanEndTagName is scan_end_tag_name (scanner.c:604-622).
func (c *svelteC) scanEndTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := svelteCTagForName(name)
	if n := len(*c.tags); n > 0 && htmlCTagEq(&(*c.tags)[n-1], &tag) {
		c.pop()
		c.res(svelteTokEndTagName)
	} else {
		c.res(svelteTokErroneousEndTagName)
	}
	return true
}

// scanSelfClosing is scan_self_closing_tag_delimiter (scanner.c:624-636). With an empty
// stack C returns true with the result symbol it started with (0, START_TAG_NAME).
func (c *svelteC) scanSelfClosing() bool {
	c.adv()
	if c.la() == '>' {
		c.adv()
		if len(*c.tags) > 0 {
			c.pop()
			c.res(svelteTokSelfClosingTagDelim)
		} else {
			c.res(svelteTokStartTagName)
		}
		return true
	}
	return false
}

// svelteScanC is scan (scanner.c:638-690).
func svelteScanC(tags *[]htmlCTag, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[svelteTokenCount]gotreesitter.Symbol) bool {
	c := &svelteC{lx: lexer, vs: validSymbols, syms: syms, tags: tags}
	if c.valid(svelteTokRawText) && !c.valid(svelteTokStartTagName) && !c.valid(svelteTokEndTagName) {
		return c.scanRawText()
	}
	if c.valid(svelteTokSvelteRawTextSnippetArgs) {
		return c.scanRawTextSnippet()
	}
	if c.valid(svelteTokSvelteRawText) || c.valid(svelteTokSvelteRawTextEach) {
		return c.scanSvelteRawText()
	}
	for cIsSpace(rune(c.la())) {
		c.skip()
	}
	switch c.la() {
	case '<':
		c.mark()
		c.adv()
		if c.la() == '!' {
			c.adv()
			return c.scanComment()
		}
		if c.valid(svelteTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case '{', 0:
		if c.valid(svelteTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case '/':
		if c.valid(svelteTokSelfClosingTagDelim) {
			return c.scanSelfClosing()
		}
	default:
		if (c.valid(svelteTokStartTagName) || c.valid(svelteTokEndTagName)) && !c.valid(svelteTokRawText) {
			if c.valid(svelteTokStartTagName) {
				return c.scanStartTagName()
			}
			return c.scanEndTagName()
		}
	}
	return false
}
