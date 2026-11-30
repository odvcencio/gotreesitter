//go:build !grammar_subset || grammar_subset_vue

package grammarruntime

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// The C-faithful scan of vue: a line-by-line port of the pinned C scanner
// (tree-sitter-vue src/scanner.c and src/tag.h at the commit of vueExternalScannerSpec),
// used only when the core turns the scanner mode on (internal/scanmode). Its tag.h
// holds the same table as tree-sitter-html's (the tag numbers, the saved state and
// tag_can_contain are the html ones, html_tags_c.go); scanner.c adds the template
// tag, the text fragment and the interpolation text.

var htmlCTemplate = htmlCType("TEMPLATE")

type vueC struct {
	lx   *gotreesitter.ExternalLexer
	vs   []bool
	syms *[vueTokenCount]gotreesitter.Symbol
	tags *[]htmlCTag
}

func (c *vueC) la() int32   { return scanmode.CLookahead(c.lx) }
func (c *vueC) eof() bool   { return scanmode.AtEOF(c.lx) }
func (c *vueC) adv()        { c.lx.Advance(false) }
func (c *vueC) skip()       { c.lx.Advance(true) }
func (c *vueC) mark()       { c.lx.MarkEnd() }
func (c *vueC) res(tok int) { c.lx.SetResultSymbol(c.syms[tok]) }
func (c *vueC) valid(tok int) bool {
	return tok < len(c.vs) && c.vs[tok]
}
func (c *vueC) pop() { *c.tags = (*c.tags)[:len(*c.tags)-1] }

// scanTagName is scan_tag_name (scanner.c:118-125).
func (c *vueC) scanTagName() []byte {
	var name []byte
	for cIsAlnum(rune(c.la())) || c.la() == '-' || c.la() == ':' {
		name = append(name, byte(htmlCUpper(c.la())))
		c.adv()
	}
	return name
}

// scanComment is scan_comment (scanner.c:127-156).
func (c *vueC) scanComment() bool {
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
				c.res(vueTokComment)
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

// scanRawText is scan_raw_text (scanner.c:158-184).
func (c *vueC) scanRawText() bool {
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
	c.res(vueTokRawText)
	return true
}

// scanImplicitEndTag is scan_implicit_end_tag (scanner.c:191-242).
func (c *vueC) scanImplicitEndTag() bool {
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
		c.res(vueTokImplicitEndTag)
		return true
	}
	name := c.scanTagName()
	if len(name) == 0 && !c.eof() {
		return false
	}
	next := htmlCTagForName(name)
	if isClosing {
		if n := len(*c.tags); n > 0 && htmlCTagEq(&(*c.tags)[n-1], &next) {
			return false
		}
		for i := len(*c.tags); i > 0; i-- {
			if (*c.tags)[i-1].typ == next.typ {
				c.pop()
				c.res(vueTokImplicitEndTag)
				return true
			}
		}
	} else if parent != nil &&
		(!htmlCCanContain(parent, &next) ||
			((parent.typ == htmlCHTML || parent.typ == htmlCHead || parent.typ == htmlCBody) && c.eof())) {
		c.pop()
		c.res(vueTokImplicitEndTag)
		return true
	}
	return false
}

// scanStartTagName is scan_start_tag_name (scanner.c:244-270).
func (c *vueC) scanStartTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := htmlCTagForName(name)
	*c.tags = append(*c.tags, tag)
	switch tag.typ {
	case htmlCTemplate:
		c.res(vueTokTemplateStartTagName)
	case htmlCScript:
		c.res(vueTokScriptStartTagName)
	case htmlCStyle:
		c.res(vueTokStyleStartTagName)
	default:
		c.res(vueTokStartTagName)
	}
	return true
}

// scanEndTagName is scan_end_tag_name (scanner.c:272-290).
func (c *vueC) scanEndTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := htmlCTagForName(name)
	if n := len(*c.tags); n > 0 && htmlCTagEq(&(*c.tags)[n-1], &tag) {
		c.pop()
		c.res(vueTokEndTagName)
	} else {
		c.res(vueTokErroneousEndTagName)
	}
	return true
}

// scanSelfClosing is scan_self_closing_tag_delimiter (scanner.c:292-304). With an empty
// stack C returns true with the result symbol it started with (0, START_TAG_NAME).
func (c *vueC) scanSelfClosing() bool {
	c.adv()
	if c.la() == '>' {
		c.adv()
		if len(*c.tags) > 0 {
			c.pop()
			c.res(vueTokSelfClosingTagDelim)
		} else {
			c.res(vueTokStartTagName)
		}
		return true
	}
	return false
}

// scanText is the text block at the top of scan (scanner.c:307-395). handled is false when
// C falls through to the rest of scan (the `advanced_once` test at :391 failed).
func (c *vueC) scanText() (result, handled bool) {
	advancedOnce := false
	if !c.valid(vueTokComment) { // :312
		for cIsSpace(rune(c.la())) {
			c.skip()
		}
	}
	exit := false // goto loop_exit
	for !c.eof() && !exit {
		switch c.la() {
		case '<': // :320
			c.mark()
			c.adv()
			if cIsAlpha(rune(c.la())) || c.la() == '!' || c.la() == '?' || c.la() == '/' {
				exit = true
				break
			}
			advancedOnce = true
		case '{': // :330
			c.mark()
			c.adv()
			if c.la() == '{' {
				exit = true
				break
			}
			advancedOnce = true
		case '}': // :339
			if c.valid(vueTokInterpolationText) {
				c.mark()
				c.adv()
				if c.la() == '}' {
					c.res(vueTokInterpolationText)
					return advancedOnce, true
				}
				break
			}
			c.adv()
			advancedOnce = true
		case '\r', '\n': // :353 and :361
			if c.la() == '\r' {
				c.adv()
				if c.la() != '\n' {
					advancedOnce = true
					c.adv()
					break
				}
			}
			if c.valid(vueTokTextFragment) {
				c.mark()
				for cIsSpace(rune(c.la())) {
					if advancedOnce {
						c.adv()
					} else {
						c.skip()
					}
				}
				if c.la() == '<' || c.la() == '>' {
					exit = true
				}
			} else {
				c.adv()
			}
		default: // :379
			advancedOnce = advancedOnce || c.la() != '\n'
			c.adv()
		}
	}
	if !exit && c.eof() { // :386
		return false, true
	}
	if advancedOnce { // :391
		c.res(vueTokTextFragment)
		return true, true
	}
	return false, false
}

// vueScanC is scan (scanner.c:306-440).
func vueScanC(tags *[]htmlCTag, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[vueTokenCount]gotreesitter.Symbol) bool {
	c := &vueC{lx: lexer, vs: validSymbols, syms: syms, tags: tags}
	isErrorRecovery := c.valid(vueTokStartTagName) && c.valid(vueTokRawText)
	if !isErrorRecovery && c.la() != '<' && (c.valid(vueTokTextFragment) || c.valid(vueTokInterpolationText)) {
		if r, handled := c.scanText(); handled {
			return r
		}
	}
	if c.valid(vueTokRawText) && !c.valid(vueTokStartTagName) && !c.valid(vueTokEndTagName) {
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
		if c.valid(vueTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case 0:
		if c.valid(vueTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case '/':
		if c.valid(vueTokSelfClosingTagDelim) {
			return c.scanSelfClosing()
		}
	default:
		if (c.valid(vueTokStartTagName) || c.valid(vueTokEndTagName)) && !c.valid(vueTokRawText) {
			if c.valid(vueTokStartTagName) {
				return c.scanStartTagName()
			}
			return c.scanEndTagName()
		}
	}
	return false
}
