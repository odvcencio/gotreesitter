//go:build !grammar_subset || grammar_subset_blade

package grammarruntime

import (
	"bytes"
	"encoding/binary"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// C-faithful Blade tag constants extending html_tags_c.go with X_SLOT
// (C/src/tag.h:142-146).
var (
	bladeCCustom = htmlCCustom     // CUSTOM (126)
	bladeCXSlot  = htmlCCustom + 1 // X_SLOT (127)
	bladeCEnd    = htmlCCustom + 2 // END_ (128)
)

const bladeCXSlotLen = len("X-SLOT")

// bladeCTypeForName matches tag_type_for_name (C/src/tag.h:297-314).
func bladeCTypeForName(name []byte) uint32 {
	for i, n := range htmlCTagNames {
		if string(name) == n {
			if i >= htmlCEndOfVoidTags {
				return uint32(i + 1)
			}
			return uint32(i)
		}
	}
	if string(name) == "X-SLOT" {
		return bladeCXSlot
	}
	if len(name) > bladeCXSlotLen+1 && bytes.HasPrefix(name, []byte("X-SLOT:")) {
		return bladeCXSlot
	}
	return bladeCCustom
}

// bladeCTagForName matches tag_for_name (C/src/tag.h:323-332).
func bladeCTagForName(name []byte) htmlCTag {
	t := htmlCTag{typ: bladeCTypeForName(name)}
	if t.typ == bladeCCustom || t.typ == bladeCXSlot {
		t.name = name
	}
	return t
}

// bladeCTagEq matches tag_eq (C/src/tag.h:344-362).
func bladeCTagEq(a, b *htmlCTag) bool {
	if a.typ != b.typ {
		return false
	}
	if a.typ == bladeCXSlot && len(b.name) == bladeCXSlotLen {
		return true
	}
	if a.typ == bladeCCustom || a.typ == bladeCXSlot {
		return bytes.Equal(a.name, b.name)
	}
	return true
}

// bladeSerializeC matches serialize (C/src/scanner.c:33-65).
func bladeSerializeC(tags []htmlCTag, buf []byte) (int, bool) {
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
		if tag.typ == bladeCCustom || tag.typ == bladeCXSlot {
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
			copy(buf[size:], tag.name[:n])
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

// bladeDeserializeC matches deserialize (C/src/scanner.c:67-106).
func bladeDeserializeC(tags []htmlCTag, buf []byte) []htmlCTag {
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
			if tag.typ == bladeCCustom || tag.typ == bladeCXSlot {
				n := int(at(size))
				size++
				for j := 0; j < n; j++ {
					tag.name = append(tag.name, at(size+j))
				}
				size += n
			}
		}
		for ; iter < tagCount; iter++ {
			tags = htmlCPush(tags, htmlCTag{typ: bladeCEnd})
		}
	}
	return tags
}

type bladeC struct {
	lx   *gotreesitter.ExternalLexer
	vs   []bool
	syms *[bladeTokenCount]gotreesitter.Symbol
	s    *bladeState
	name htmlCNameBuffer // the name that scanTagName returned last
}

func (c *bladeC) la() int32   { return cLookahead(c.lx) }
func (c *bladeC) eof() bool   { return c.lx.EOF() }
func (c *bladeC) adv()        { c.lx.Advance(false) }
func (c *bladeC) skip()       { c.lx.Advance(true) }
func (c *bladeC) mark()       { c.lx.MarkEnd() }
func (c *bladeC) res(tok int) { c.lx.SetResultSymbol(c.syms[tok]) }
func (c *bladeC) valid(tok int) bool {
	return tok < len(c.vs) && c.vs[tok]
}
func (c *bladeC) pop() { c.s.ctags = c.s.ctags[:len(c.s.ctags)-1] }

// scanTagName matches scan_tag_name (C/src/scanner.c:108-115).
func (c *bladeC) scanTagName() []byte {
	name := c.name[:0]
	for cIsAlnum(rune(c.la())) || c.la() == '-' || c.la() == ':' || c.la() == '.' {
		name = append(name, byte(htmlCUpper(c.la())))
		c.adv()
	}
	return name
}

// scanComment matches scan_comment (C/src/scanner.c:117-146).
func (c *bladeC) scanComment() bool {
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
				c.res(bladeTokComment)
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

// scanRawText matches scan_raw_text (C/src/scanner.c:148-174).
func (c *bladeC) scanRawText() bool {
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
	c.res(bladeTokRawText)
	return true
}

// scanImplicitEndTag matches scan_implicit_end_tag (C/src/scanner.c:181-236).
func (c *bladeC) scanImplicitEndTag() bool {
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
		c.res(bladeTokImplicitEndTag)
		return true
	}
	name := c.scanTagName()
	if len(name) == 0 && !c.eof() {
		return false
	}
	next := bladeCTagForName(name)
	if isClosing {
		if n := len(c.s.ctags); n > 0 && bladeCTagEq(&c.s.ctags[n-1], &next) {
			return false
		}
		for i := len(c.s.ctags); i > 0; i-- {
			if c.s.ctags[i-1].typ == next.typ {
				c.pop()
				c.res(bladeTokImplicitEndTag)
				return true
			}
		}
	} else if parent != nil &&
		(!htmlCCanContain(parent, &next) ||
			((parent.typ == htmlCHTML || parent.typ == htmlCHead || parent.typ == htmlCBody) && c.eof())) {
		c.pop()
		c.res(bladeTokImplicitEndTag)
		return true
	}
	return false
}

// scanStartTagName matches scan_start_tag_name (C/src/scanner.c:238-259).
func (c *bladeC) scanStartTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := bladeCTagForName(name)
	c.s.ctags = htmlCPush(c.s.ctags, tag)
	switch tag.typ {
	case htmlCScript:
		c.res(bladeTokScriptStartTagName)
	case htmlCStyle:
		c.res(bladeTokStyleStartTagName)
	default:
		c.res(bladeTokStartTagName)
	}
	return true
}

// scanEndTagName matches scan_end_tag_name (C/src/scanner.c:261-279).
func (c *bladeC) scanEndTagName() bool {
	name := c.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := bladeCTagForName(name)
	if n := len(c.s.ctags); n > 0 && bladeCTagEq(&c.s.ctags[n-1], &tag) {
		c.pop()
		c.res(bladeTokEndTagName)
	} else {
		c.res(bladeTokErroneousEndTagName)
	}
	return true
}

// scanSelfClosing matches scan_self_closing_tag_delimiter (C/src/scanner.c:281-292).
func (c *bladeC) scanSelfClosing() bool {
	c.adv()
	if c.la() == '>' {
		c.adv()
		if len(c.s.ctags) > 0 {
			c.pop()
			c.res(bladeTokSelfClosingTagDelim)
		} else {
			c.res(bladeTokStartTagName)
		}
		return true
	}
	return false
}

// bladeScanC matches scan (C/src/scanner.c:294-338).
func bladeScanC(s *bladeState, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[bladeTokenCount]gotreesitter.Symbol) bool {
	c := &bladeC{lx: lexer, vs: validSymbols, syms: syms, s: s}
	if c.valid(bladeTokRawText) && !c.valid(bladeTokStartTagName) && !c.valid(bladeTokEndTagName) {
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
		if c.valid(bladeTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case 0:
		if c.valid(bladeTokImplicitEndTag) {
			return c.scanImplicitEndTag()
		}
	case '/':
		if c.valid(bladeTokSelfClosingTagDelim) {
			return c.scanSelfClosing()
		}
	default:
		if (c.valid(bladeTokStartTagName) || c.valid(bladeTokEndTagName)) && !c.valid(bladeTokRawText) {
			if c.valid(bladeTokStartTagName) {
				return c.scanStartTagName()
			}
			return c.scanEndTagName()
		}
	}
	return false
}
