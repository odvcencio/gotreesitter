//go:build !grammar_subset || grammar_subset_html

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

type htmlC struct {
	lx   *gotreesitter.ExternalLexer
	vs   []bool
	syms *[htmlTokenCount]gotreesitter.Symbol
	s    *htmlScannerState
}

func (c *htmlC) la() int32   { return scanmode.CLookahead(c.lx) }
func (c *htmlC) eof() bool   { return scanmode.AtEOF(c.lx) }
func (c *htmlC) adv()        { c.lx.Advance(false) }
func (c *htmlC) skip()       { c.lx.Advance(true) }
func (c *htmlC) mark()       { c.lx.MarkEnd() }
func (c *htmlC) res(tok int) { c.lx.SetResultSymbol(c.syms[tok]) }
func (c *htmlC) valid(tok int) bool {
	return tok < len(c.vs) && c.vs[tok]
}
func (c *htmlC) pop() { c.s.ctags = c.s.ctags[:len(c.s.ctags)-1] }

// scanTagName is scan_tag_name (scanner.c:103-110).
func (c *htmlC) scanTagName() []byte {
	var name []byte
	for cIsAlnum(rune(c.la())) || c.la() == '-' || c.la() == ':' {
		name = append(name, byte(htmlCUpper(c.la())))
		c.adv()
	}
	return name
}

// scanComment is scan_comment (scanner.c:112-141).
func (c *htmlC) scanComment() bool {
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
				c.res(htmlTokComment)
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

// scanRawText is scan_raw_text (scanner.c:143-169).
func (c *htmlC) scanRawText() bool {
	if len(c.s.ctags) == 0 {
		return false
	}
	c.mark()
	end := "</STYLE"
	if c.s.ctags[len(c.s.ctags)-1].typ == htmlCScript {
		end = "</SCRIPT"
	}
	idx := 0
	for c.la() != 0 {
		if htmlCUpper(c.la()) == int32(end[idx]) {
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
	c.res(htmlTokRawText)
	return true
}

// scanImplicitEndTag is scan_implicit_end_tag (scanner.c:176-231).
func (c *htmlC) scanImplicitEndTag() bool {
	var parent *htmlCTag
	if n := len(c.s.ctags); n > 0 {
		parent = &c.s.ctags[n-1]
	}
	isClosing := false
	if c.la() == '/' {
		isClosing = true
		c.adv()
	} else if parent != nil && parent.typ < htmlCEndOfVoidTags {
		c.pop()
		c.res(htmlTokImplicitEndTag)
		return true
	}
	name := c.scanTagName()
	if len(name) == 0 && !c.eof() {
		return false
	}
	next := htmlCTagForName(name)
	if isClosing {
		// The tag correctly closes the topmost element on the stack
		if n := len(c.s.ctags); n > 0 && htmlCTagEq(&c.s.ctags[n-1], &next) {
			return false
		}
		// Otherwise, dig deeper and queue implicit end tags
		for i := len(c.s.ctags); i > 0; i-- {
			if c.s.ctags[i-1].typ == next.typ {
				c.pop()
				c.res(htmlTokImplicitEndTag)
				return true
			}
		}
	} else if parent != nil &&
		(!htmlCCanContain(parent, &next) ||
			((parent.typ == htmlCHTML || parent.typ == htmlCHead || parent.typ == htmlCBody) && c.eof())) {
		c.pop()
		c.res(htmlTokImplicitEndTag)
		return true
	}
	return false
}

// scanStartTagName is scan_start_tag_name (scanner.c:233-254).
func (c *htmlC) scanStartTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := htmlCTagForName(name)
	c.s.ctags = append(c.s.ctags, tag)
	switch tag.typ {
	case htmlCScript:
		c.res(htmlTokScriptTagName)
	case htmlCStyle:
		c.res(htmlTokStyleTagName)
	default:
		c.res(htmlTokStartTagName)
	}
	return true
}

// scanEndTagName is scan_end_tag_name (scanner.c:256-274).
func (c *htmlC) scanEndTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := htmlCTagForName(name)
	if n := len(c.s.ctags); n > 0 && htmlCTagEq(&c.s.ctags[n-1], &tag) {
		c.pop()
		c.res(htmlTokEndTagName)
	} else {
		c.res(htmlTokErrEndName)
	}
	return true
}

// scanSelfClosing is scan_self_closing_tag_delimiter (scanner.c:276-287). With an empty stack C
// returns true with the result symbol it started with (0).
func (c *htmlC) scanSelfClosing() bool {
	c.adv()
	if c.la() == '>' {
		c.adv()
		if len(c.s.ctags) > 0 {
			c.pop()
			c.res(htmlTokSelfClosingTag)
		} else {
			// C's lexer starts every scan with result_symbol 0, which is the external
			// START_TAG_NAME: the scan returns true with that symbol.
			c.res(htmlTokStartTagName)
		}
		return true
	}
	return false
}

// htmlScanC is scan (scanner.c:289-333).
func htmlScanC(s *htmlScannerState, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[htmlTokenCount]gotreesitter.Symbol) bool {
	c := &htmlC{lx: lexer, vs: validSymbols, syms: syms, s: s}
	if c.valid(htmlTokRawText) && !c.valid(htmlTokStartTagName) && !c.valid(htmlTokEndTagName) {
		return c.scanRawText()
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
		if c.valid(htmlTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case 0:
		if c.valid(htmlTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case '/':
		if c.valid(htmlTokSelfClosingTag) {
			return c.scanSelfClosing()
		}
	default:
		if (c.valid(htmlTokStartTagName) || c.valid(htmlTokEndTagName)) && !c.valid(htmlTokRawText) {
			if c.valid(htmlTokStartTagName) {
				return c.scanStartTagName()
			}
			return c.scanEndTagName()
		}
	}
	return false
}
