//go:build !grammar_subset || grammar_subset_angular || grammar_subset_astro || grammar_subset_blade || grammar_subset_html || grammar_subset_svelte || grammar_subset_vue

package grammarruntime

import (
	"bytes"
	"encoding/binary"
	"slices"
	"sync"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

// Line-by-line port of the pinned C HTML tag table and state serializer
// (tree-sitter-html src/scanner.c and src/tag.h), shared by the html, blade,
// svelte, and vue scanners. The angular scanner uses its tags and its content
// rules, the astro scanner its stack of tags.
//
// Byte order: the pinned C scanner copies the two uint16_t counts of its saved state in native
// byte order (scanner.c:33-34, :58, :73-77): with one AREA tag it writes 01 00 01 00 00 on a
// little-endian target and 00 01 00 01 00 on a big-endian one. This port uses little-endian on
// every target to match the pinned x86-64 C reference.

// htmlCTagNames is TAG_TYPES_BY_TAG_NAME of tag.h:151-278 (126 entries). The tag
// type of an entry is its index, plus one from the entry after the last void tag
// (the enum has END_OF_VOID_TAGS between the void tags and A, tag.h:29).
var htmlCTagNames = [...]string{
	"AREA", "BASE", "BASEFONT", "BGSOUND", "BR", "COL", "COMMAND", "EMBED", "FRAME", "HR", "IMAGE", "IMG",
	"INPUT", "ISINDEX", "KEYGEN", "LINK", "MENUITEM", "META", "NEXTID", "PARAM", "SOURCE", "TRACK", "WBR",
	"A", "ABBR", "ADDRESS", "ARTICLE", "ASIDE", "AUDIO", "B", "BDI", "BDO", "BLOCKQUOTE", "BODY", "BUTTON",
	"CANVAS", "CAPTION", "CITE", "CODE", "COLGROUP", "DATA", "DATALIST", "DD", "DEL", "DETAILS", "DFN",
	"DIALOG", "DIV", "DL", "DT", "EM", "FIELDSET", "FIGCAPTION", "FIGURE", "FOOTER", "FORM", "H1", "H2",
	"H3", "H4", "H5", "H6", "HEAD", "HEADER", "HGROUP", "HTML", "I", "IFRAME", "INS", "KBD", "LABEL",
	"LEGEND", "LI", "MAIN", "MAP", "MARK", "MATH", "MENU", "METER", "NAV", "NOSCRIPT", "OBJECT", "OL",
	"OPTGROUP", "OPTION", "OUTPUT", "P", "PICTURE", "PRE", "PROGRESS", "Q", "RB", "RP", "RT", "RTC", "RUBY",
	"S", "SAMP", "SCRIPT", "SECTION", "SELECT", "SLOT", "SMALL", "SPAN", "STRONG", "STYLE", "SUB", "SUMMARY",
	"SUP", "SVG", "TABLE", "TBODY", "TD", "TEMPLATE", "TEXTAREA", "TFOOT", "TH", "THEAD", "TIME", "TITLE",
	"TR", "U", "UL", "VAR", "VIDEO", "CUSTOM",
}

const htmlCEndOfVoidTags = 23 // END_OF_VOID_TAGS (tag.h:29)

// htmlCType returns the TagType of a tag name of the table. It searches the table: a scan uses
// htmlCTypes.
func htmlCType(name string) uint32 {
	for i, n := range htmlCTagNames {
		if n == name {
			if i >= htmlCEndOfVoidTags {
				return uint32(i + 1)
			}
			return uint32(i)
		}
	}
	panic("html: no C tag " + name)
}

// htmlCTypes returns the TagType of every name of the table. The map is made for the first tag, so
// that programs without HTML do not pay for it when they start.
var htmlCTypes = sync.OnceValue(func() map[string]uint32 { return tagTypes(htmlCTagNames[:], htmlCType) })

func tagTypes(names []string, typeOf func(name string) uint32) map[string]uint32 {
	types := make(map[string]uint32, len(names))
	for _, name := range names {
		types[name] = typeOf(name)
	}
	return types
}

var (
	htmlCCustom   = htmlCType("CUSTOM")
	htmlCEnd      = htmlCCustom + 1 // END_ (tag.h:136)
	htmlCScript   = htmlCType("SCRIPT")
	htmlCStyle    = htmlCType("STYLE")
	htmlCHTML     = htmlCType("HTML")
	htmlCHead     = htmlCType("HEAD")
	htmlCBody     = htmlCType("BODY")
	htmlCLI       = htmlCType("LI")
	htmlCDT       = htmlCType("DT")
	htmlCDD       = htmlCType("DD")
	htmlCP        = htmlCType("P")
	htmlCColgroup = htmlCType("COLGROUP")
	htmlCCol      = htmlCType("COL")
	htmlCRB       = htmlCType("RB")
	htmlCRT       = htmlCType("RT")
	htmlCRP       = htmlCType("RP")
	htmlCOptgroup = htmlCType("OPTGROUP")
	htmlCTR       = htmlCType("TR")
	htmlCTD       = htmlCType("TD")
	htmlCTH       = htmlCType("TH")
	htmlCNotInPar = func() map[uint32]bool { // TAG_TYPES_NOT_ALLOWED_IN_PARAGRAPHS (tag.h:280-285)
		m := map[uint32]bool{}
		for _, n := range []string{"ADDRESS", "ARTICLE", "ASIDE", "BLOCKQUOTE", "DETAILS", "DIV", "DL",
			"FIELDSET", "FIGCAPTION", "FIGURE", "FOOTER", "FORM", "H1", "H2",
			"H3", "H4", "H5", "H6", "HEADER", "HR", "MAIN",
			"NAV", "OL", "P", "PRE", "SECTION"} {
			m[htmlCType(n)] = true
		}
		return m
	}()
)

// htmlCTag is the Tag of tag.h:146-149.
type htmlCTag struct {
	typ  uint32
	name []byte // custom_tag_name, for CUSTOM only
}

// htmlCNameBuffer is the memory for a tag name in the state of one scan. A longer name moves to the
// heap.
type htmlCNameBuffer [64]byte

// htmlCPush adds a copy of tag to tags. It writes the name into the memory of the tag that was in the
// slot before, so a scanner allocates only when its stack grows deeper than ever, or a name longer.
func htmlCPush(tags []htmlCTag, tag htmlCTag) []htmlCTag {
	tags = slices.Grow(tags, 1)
	tags = tags[:len(tags)+1]
	slot := &tags[len(tags)-1]
	slot.typ, slot.name = tag.typ, append(slot.name[:0], tag.name...)
	return tags
}

// htmlCTypeForName is tag_type_for_name (tag.h:287-298).
func htmlCTypeForName(name []byte) uint32 {
	if t, ok := htmlCTypes()[string(name)]; ok {
		return t
	}
	return htmlCCustom
}

// htmlCTagForName is tag_for_name (tag.h:307-316).
func htmlCTagForName(name []byte) htmlCTag {
	t := htmlCTag{typ: htmlCTypeForName(name)}
	if t.typ == htmlCCustom {
		t.name = name
	}
	return t
}

func htmlCTagEq(a, b *htmlCTag) bool { // tag_eq (tag.h:328-343)
	if a.typ != b.typ {
		return false
	}
	if a.typ == htmlCCustom {
		return bytes.Equal(a.name, b.name)
	}
	return true
}

// htmlCCanContain is tag_can_contain (tag.h:345-385).
func htmlCCanContain(self *htmlCTag, other *htmlCTag) bool {
	child := other.typ
	switch self.typ {
	case htmlCLI:
		return child != htmlCLI
	case htmlCDT, htmlCDD:
		return child != htmlCDT && child != htmlCDD
	case htmlCP:
		return !htmlCNotInPar[child]
	case htmlCColgroup:
		return child == htmlCCol
	case htmlCRB, htmlCRT, htmlCRP:
		return child != htmlCRB && child != htmlCRT && child != htmlCRP
	case htmlCOptgroup:
		return child != htmlCOptgroup
	case htmlCTR:
		return child != htmlCTR
	case htmlCTD, htmlCTH:
		return child != htmlCTD && child != htmlCTH && child != htmlCTR
	}
	return true
}

// htmlSerializeC is serialize (scanner.c:28-60). The first two bytes hold the number of
// tags written, the next two the number held; a tag that does not fit ends the list.
// It also reports when the wire format can restore the entire stack.
func htmlSerializeC(tags []htmlCTag, buf []byte) (int, bool) {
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
		if tag.typ == htmlCCustom {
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

// htmlDeserializeC is deserialize (scanner.c:62-101). Tags that the buffer had no room for come
// back as END_ tags. It reuses the memory of tags.
func htmlDeserializeC(tags []htmlCTag, buf []byte) []htmlCTag {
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
			if tag.typ == htmlCCustom {
				n := int(at(size))
				size++
				for j := 0; j < n; j++ {
					tag.name = append(tag.name, at(size+j))
				}
				size += n
			}
		}
		for ; iter < tagCount; iter++ {
			tags = htmlCPush(tags, htmlCTag{typ: htmlCEnd})
		}
	}
	return tags
}

// htmlCUpper is towupper in the C locale.
func htmlCUpper(ch int32) int32 {
	if ch >= 'a' && ch <= 'z' {
		return ch - 'a' + 'A'
	}
	return ch
}

var (
	htmlCommentStops = scanner.NewByteSet("-\x00")
	htmlRawTextStops = scanner.NewByteSet("<\x00")
)

// htmlCComment is scan_comment (scanner.c:112-141) without the result symbol.
func htmlCComment(lexer *gotreesitter.ExternalLexer) bool {
	l := coreLexer(lexer)
	for range 2 {
		if l.CLookahead() != '-' {
			return false
		}
		l.Advance(false)
	}
	for dashes := 0; ; l.Advance(false) {
		if dashes == 0 {
			l.AdvanceUntil(htmlCommentStops)
		}
		switch ch := l.CLookahead(); {
		case ch == 0:
			return false
		case ch == '-':
			dashes++
		case ch == '>' && dashes >= 2:
			l.Advance(false)
			l.MarkEnd()
			return true
		default:
			dashes = 0
		}
	}
}

// htmlCRawText is scan_raw_text (scanner.c:143-169) without the result symbol. fold is what the port
// does to a character before it compares it with the end tag. stops has NUL and each byte that begins
// a character that fits <.
func htmlCRawText(lexer *gotreesitter.ExternalLexer, tags []htmlCTag, fold func(int32) int32, stops *scanner.ByteSet) bool {
	if len(tags) == 0 {
		return false
	}
	end := "</STYLE"
	if tags[len(tags)-1].typ == htmlCScript {
		end = "</SCRIPT"
	}
	htmlCTextBefore(lexer, end, fold, stops)
	return true
}

// htmlCTextBefore is the loop of scan_raw_text (scanner.c:148-166). It stops at the last character of
// end, which begins the end tag, and marks the end of the text before the tag.
func htmlCTextBefore(lexer *gotreesitter.ExternalLexer, end string, fold func(int32) int32, stops *scanner.ByteSet) {
	l := coreLexer(lexer)
	for {
		l.AdvanceUntil(stops)
		l.MarkEnd()
		for i := 0; fold(l.CLookahead()) == int32(end[i]); l.Advance(false) {
			if i++; i == len(end) {
				return
			}
		}
		if l.CLookahead() == 0 {
			return
		}
		l.Advance(false) // a character that does not fit is text, also a second <
	}
}
