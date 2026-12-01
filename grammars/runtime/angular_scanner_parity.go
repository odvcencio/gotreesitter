//go:build !grammar_subset || grammar_subset_angular

package grammarruntime

import (
	"bytes"
	"encoding/binary"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// Exact port of the pinned tree-sitter-angular C scanner (C/src/scanner.c and
// C/src/tag.h at commit 38a8014ed5452cd6b7cf1399c00177a1f5374256), used when
// the Go core enables scanmode on the payload.

// angularExactTagNames lists TAG_TYPES_BY_TAG_NAME (C/src/tag.h:154-281):
// 23 void tags (0..22), 102 non-void tags (24..125; END_OF_VOID_TAGS is 23),
// plus "CUSTOM" mapped separately to CUSTOM (128).
var angularExactTagNames = [...]string{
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
	"TR", "U", "UL", "VAR", "VIDEO",
}

const (
	angularExactEndOfVoidTags = 23  // END_OF_VOID_TAGS (C/src/tag.h:29)
	angularExactInterpolation = 126 // INTERPOLATION (C/src/tag.h:134)
	angularExactControlFlow   = 127 // CONTROL_FLOW (C/src/tag.h:135)
	angularExactCustom        = 128 // CUSTOM (C/src/tag.h:137)
	angularExactEnd           = 129 // END_ (C/src/tag.h:139)
)

// angularExactType returns the TagType enum value for a named tag in C/src/tag.h:5-140.
func angularExactType(name string) uint32 {
	for i, n := range angularExactTagNames {
		if n == name {
			if i >= angularExactEndOfVoidTags {
				return uint32(i + 1)
			}
			return uint32(i)
		}
	}
	panic("angular: no exact tag " + name)
}

var (
	angularExactScript   = angularExactType("SCRIPT")
	angularExactStyle    = angularExactType("STYLE")
	angularExactHTML     = angularExactType("HTML")
	angularExactHead     = angularExactType("HEAD")
	angularExactBody     = angularExactType("BODY")
	angularExactLI       = angularExactType("LI")
	angularExactDT       = angularExactType("DT")
	angularExactDD       = angularExactType("DD")
	angularExactP        = angularExactType("P")
	angularExactColgroup = angularExactType("COLGROUP")
	angularExactCol      = angularExactType("COL")
	angularExactRB       = angularExactType("RB")
	angularExactRT       = angularExactType("RT")
	angularExactRP       = angularExactType("RP")
	angularExactOptgroup = angularExactType("OPTGROUP")
	angularExactTR       = angularExactType("TR")
	angularExactTD       = angularExactType("TD")
	angularExactTH       = angularExactType("TH")
	angularExactNotInPar = func() map[uint32]bool { // TAG_TYPES_NOT_ALLOWED_IN_PARAGRAPHS (C/src/tag.h:283-288)
		m := map[uint32]bool{}
		for _, n := range []string{
			"ADDRESS", "ARTICLE", "ASIDE", "BLOCKQUOTE", "DETAILS", "DIV", "DL",
			"FIELDSET", "FIGCAPTION", "FIGURE", "FOOTER", "FORM", "H1", "H2",
			"H3", "H4", "H5", "H6", "HEADER", "HR", "MAIN",
			"NAV", "OL", "P", "PRE", "SECTION",
		} {
			m[angularExactType(n)] = true
		}
		return m
	}()
)

// angularExactTag mirrors Tag in C/src/tag.h:149-152.
type angularExactTag struct {
	typ  uint32
	name []byte
}

// angularExactTypeForName ports tag_type_for_name (C/src/tag.h:290-301).
func angularExactTypeForName(name []byte) uint32 {
	if string(name) == "CUSTOM" {
		return angularExactCustom
	}
	for i, n := range angularExactTagNames {
		if string(name) == n {
			if i >= angularExactEndOfVoidTags {
				return uint32(i + 1)
			}
			return uint32(i)
		}
	}
	return angularExactCustom
}

// angularExactTagForName ports tag_for_name (C/src/tag.h:310-321).
func angularExactTagForName(name []byte) angularExactTag {
	t := angularExactTag{typ: angularExactTypeForName(name)}
	if t.typ == angularExactCustom {
		t.name = name
	}
	return t
}

// angularExactTagEq ports tag_eq (C/src/tag.h:333-351).
func angularExactTagEq(a, b *angularExactTag) bool {
	if a.typ != b.typ {
		return false
	}
	if a.typ == angularExactCustom {
		return bytes.Equal(a.name, b.name)
	}
	return true
}

// angularExactCanContain ports tag_can_contain (C/src/tag.h:353-398).
func angularExactCanContain(self, other *angularExactTag) bool {
	child := other.typ
	if child == angularExactInterpolation {
		return true
	}
	switch self.typ {
	case angularExactLI:
		return child != angularExactLI
	case angularExactDT, angularExactDD:
		return child != angularExactDT && child != angularExactDD
	case angularExactP:
		return !angularExactNotInPar[child]
	case angularExactColgroup:
		return child == angularExactCol
	case angularExactRB, angularExactRT, angularExactRP:
		return child != angularExactRB && child != angularExactRT && child != angularExactRP
	case angularExactOptgroup:
		return child != angularExactOptgroup
	case angularExactTR:
		return child != angularExactTR
	case angularExactTD, angularExactTH:
		return child != angularExactTD && child != angularExactTH && child != angularExactTR
	}
	return true
}

// angularCopyStrncpy mirrors C strncpy(dst, src, len(dst)): stops at the first
// NUL byte and zero-fills the remainder, returning whether all bytes of src were
// preserved verbatim.
func angularCopyStrncpy(dst, src []byte) bool {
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

// angularUpperExact ports towupper in the C locale.
func angularUpperExact(ch int32) int32 {
	if ch >= 'a' && ch <= 'z' {
		return ch - 'a' + 'A'
	}
	return ch
}

// angularSerializeExact ports serialize (C/src/scanner.c:32-71) and reports
// whether the serialized bytes represent the full tag stack without loss.
func angularSerializeExact(tags []angularExactTag, buf []byte) (int, bool) {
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
		if tag.typ == angularExactCustom {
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
			if !angularCopyStrncpy(buf[size:size+n], tag.name[:n]) {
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

// angularDeserializeExact ports deserialize (C/src/scanner.c:73-119).
// Note C/src/scanner.c:100-101 casts buffer[size++] to unsigned char so CUSTOM
// (128) and END_ (129) stay positive rather than sign-extending.
func angularDeserializeExact(buf []byte) []angularExactTag {
	var tags []angularExactTag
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
			tag := angularExactTag{typ: uint32(at(size))}
			size++
			if tag.typ == angularExactCustom {
				n := int(at(size))
				size++
				if n > 0 {
					tag.name = make([]byte, n)
					for j := 0; j < n; j++ {
						tag.name[j] = at(size + j)
					}
					size += n
				}
			}
			tags = append(tags, tag)
		}
		for ; iter < tagCount; iter++ {
			tags = append(tags, angularExactTag{typ: angularExactEnd})
		}
	}
	return tags
}

type angularExactScan struct {
	lx   *gotreesitter.ExternalLexer
	vs   []bool
	syms *[angularTokenCount]gotreesitter.Symbol
	tags *[]angularExactTag
}

func (a *angularExactScan) la() int32          { return scanmode.CLookahead(a.lx) }
func (a *angularExactScan) eof() bool          { return scanmode.AtEOF(a.lx) }
func (a *angularExactScan) adv()               { a.lx.Advance(false) }
func (a *angularExactScan) skip()              { a.lx.Advance(true) }
func (a *angularExactScan) mark()              { a.lx.MarkEnd() }
func (a *angularExactScan) res(tok int)        { a.lx.SetResultSymbol(a.syms[tok]) }
func (a *angularExactScan) valid(tok int) bool { return tok < len(a.vs) && a.vs[tok] }
func (a *angularExactScan) pop()               { *a.tags = (*a.tags)[:len(*a.tags)-1] }

// scanTagName ports scan_tag_name (C/src/scanner.c:121-131).
func (a *angularExactScan) scanTagName() []byte {
	var name []byte
	for cIsAlnum(rune(a.la())) || a.la() == '-' || a.la() == ':' {
		name = append(name, byte(angularUpperExact(a.la())))
		a.adv()
	}
	return name
}

// scanComment ports scan_comment (C/src/scanner.c:133-163).
func (a *angularExactScan) scanComment() bool {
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
				a.res(angularTokComment)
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

// scanRawText ports scan_raw_text (C/src/scanner.c:165-191).
func (a *angularExactScan) scanRawText() bool {
	if len(*a.tags) == 0 {
		return false
	}
	a.mark()
	endDelim := "</STYLE"
	if (*a.tags)[len(*a.tags)-1].typ == angularExactScript {
		endDelim = "</SCRIPT"
	}
	idx := 0
	for a.la() != 0 {
		if angularUpperExact(a.la()) == int32(endDelim[idx]) {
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
	a.res(angularTokRawText)
	return true
}

// scanImplicitEndTag ports scan_implicit_end_tag (C/src/scanner.c:198-253).
func (a *angularExactScan) scanImplicitEndTag() bool {
	var parent *angularExactTag
	if n := len(*a.tags); n > 0 {
		parent = &(*a.tags)[n-1]
	}
	isClosing := false
	if a.la() == '/' {
		isClosing = true
		a.adv()
	} else if parent != nil && parent.typ < angularExactEndOfVoidTags {
		a.pop()
		a.res(angularTokImplicitEndTag)
		return true
	}

	name := a.scanTagName()
	if len(name) == 0 && !a.eof() {
		return false
	}
	next := angularExactTagForName(name)

	if isClosing {
		if n := len(*a.tags); n > 0 && angularExactTagEq(&(*a.tags)[n-1], &next) {
			return false
		}
		for i := len(*a.tags); i > 0; i-- {
			if (*a.tags)[i-1].typ == next.typ {
				a.pop()
				a.res(angularTokImplicitEndTag)
				return true
			}
		}
	} else if parent != nil &&
		(!angularExactCanContain(parent, &next) ||
			((parent.typ == angularExactHTML || parent.typ == angularExactHead || parent.typ == angularExactBody) && a.eof())) {
		a.pop()
		a.res(angularTokImplicitEndTag)
		return true
	}
	return false
}

// scanStartTagName ports scan_start_tag_name (C/src/scanner.c:255-277).
func (a *angularExactScan) scanStartTagName() bool {
	name := a.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := angularExactTagForName(name)
	*a.tags = append(*a.tags, tag)
	switch tag.typ {
	case angularExactScript:
		a.res(angularTokScriptStartTagName)
	case angularExactStyle:
		a.res(angularTokStyleStartTagName)
	default:
		a.res(angularTokStartTagName)
	}
	return true
}

// scanEndTagName ports scan_end_tag_name (C/src/scanner.c:279-297).
func (a *angularExactScan) scanEndTagName() bool {
	name := a.scanTagName()
	if len(name) == 0 {
		return false
	}
	tag := angularExactTagForName(name)
	if n := len(*a.tags); n > 0 && angularExactTagEq(&(*a.tags)[n-1], &tag) {
		a.pop()
		a.res(angularTokEndTagName)
	} else {
		a.res(angularTokErroneousEndTagName)
	}
	return true
}

// scanSelfClosing ports scan_self_closing_tag_delimiter (C/src/scanner.c:299-310).
// On an empty tag stack C leaves result_symbol at its initial 0 (START_TAG_NAME).
func (a *angularExactScan) scanSelfClosing() bool {
	a.adv()
	if a.la() == '>' {
		a.adv()
		if len(*a.tags) > 0 {
			a.pop()
			a.res(angularTokSelfClosingTagDelim)
		} else {
			a.res(angularTokStartTagName)
		}
		return true
	}
	return false
}

// angularScanExact ports scan (C/src/scanner.c:312-415).
func angularScanExact(tags *[]angularExactTag, lexer *gotreesitter.ExternalLexer, validSymbols []bool, syms *[angularTokenCount]gotreesitter.Symbol) bool {
	a := &angularExactScan{lx: lexer, vs: validSymbols, syms: syms, tags: tags}

	if a.valid(angularTokRawText) && !a.valid(angularTokStartTagName) && !a.valid(angularTokEndTagName) {
		return a.scanRawText()
	}

	for cIsSpace(rune(a.la())) {
		a.skip()
	}

	switch a.la() {
	case '<':
		a.mark()
		a.adv()
		if a.la() == '!' {
			a.adv()
			return a.scanComment()
		}
		if a.valid(angularTokImplicitEndTag) {
			return a.scanImplicitEndTag()
		}
	case 0:
		if a.valid(angularTokImplicitEndTag) {
			return a.scanImplicitEndTag()
		}
	case '/':
		if a.valid(angularTokSelfClosingTagDelim) {
			return a.scanSelfClosing()
		}
	case '{':
		if a.valid(angularTokInterpolationStart) {
			a.mark()
			a.adv()
			if a.la() == '{' {
				a.adv()
				a.mark()
				*a.tags = append(*a.tags, angularExactTag{typ: angularExactInterpolation})
				a.res(angularTokInterpolationStart)
				return true
			}
		}
	case '}':
		if a.valid(angularTokInterpolationEnd) {
			a.mark()
			a.adv()
			if a.la() == '}' && len(*a.tags) > 0 && (*a.tags)[len(*a.tags)-1].typ == angularExactInterpolation {
				a.adv()
				a.mark()
				a.pop()
				a.res(angularTokInterpolationEnd)
				return true
			}
		}
	case '@':
		if a.valid(angularTokControlFlowStart) {
			a.adv()
			a.mark()
			a.res(angularTokControlFlowStart)
			return true
		}
	case '"':
		if a.valid(angularTokEmptyQuotedString) {
			a.mark()
			a.adv()
			if a.la() == '"' {
				a.adv()
				a.mark()
				a.res(angularTokEmptyQuotedString)
				return true
			}
		}
	default:
		if (a.valid(angularTokStartTagName) || a.valid(angularTokEndTagName)) && !a.valid(angularTokRawText) {
			if a.valid(angularTokStartTagName) {
				return a.scanStartTagName()
			}
			return a.scanEndTagName()
		}
	}

	return false
}
