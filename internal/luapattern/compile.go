// Package luapattern translates the Lua pattern subset used by tree-sitter queries.
//
// Lua matches bytes, whereas this package matches Unicode code
// points: a non-ASCII character in a pattern or in a character
// class matches that whole character here, while Lua 5.1 would
// match its individual bytes. Patterns should be valid UTF-8 and
// behaviour on invalid UTF-8 is unspecified: some such patterns
// are rejected by the regexp compiler and some compile and then
// match differently from Lua (for example, '%' before byte 0xFF
// compiles and matches the replacement character). A quantifier
// after a non-ASCII character repeats the whole character here,
// where Lua repeats its last byte. A NUL byte in a character
// class is accepted here, while Lua 5.1, which reads the pattern
// as a C string, reports a missing ']'.
package luapattern

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// posixNames maps a Lua class letter (lower case) to its POSIX class name.
// Lua's classes are the C <ctype.h> classes, which Go's [[:name:]] classes
// match for ASCII input ([[:space:]] includes \v, unlike Go's \s).
var posixNames = map[byte]string{
	'a': "alpha",
	'c': "cntrl",
	'd': "digit",
	'l': "lower",
	'p': "punct",
	's': "space",
	'u': "upper",
	'w': "alnum",
	'x': "xdigit",
}

// writeClassEscape writes the translation of "%<ch>" for a Lua class letter.
// It reports false when ch is not a class letter.
func writeClassEscape(out *strings.Builder, ch byte, inClass bool) bool {
	lower := ch | 0x20
	negated := ch >= 'A' && ch <= 'Z'
	if name, ok := posixNames[lower]; ok {
		neg := ""
		if negated {
			neg = "^"
		}
		if inClass {
			out.WriteString("[:" + neg + name + ":]")
		} else {
			out.WriteString("[[:" + neg + name + ":]]")
		}
		return true
	}
	switch ch {
	case 'z':
		out.WriteString(`\x00`)
	case 'Z':
		if inClass {
			// A negated single byte cannot be nested in a class, so list the
			// complement of NUL as a range.
			out.WriteString(`\x01-\x{10FFFF}`)
		} else {
			out.WriteString(`[^\x00]`)
		}
	default:
		return false
	}
	return true
}

// writeEscape handles the byte or rune after a '%'. It returns the number of
// bytes consumed after the '%'.
func writeEscape(out *strings.Builder, pattern string, i int, inClass bool) (int, error) {
	if i >= len(pattern) {
		return 0, fmt.Errorf("luapattern: malformed pattern %q (ends with '%%')", pattern)
	}
	ch := pattern[i]
	// Outside a character class, %b, %f and %0-%9 are constructs Go
	// regular expressions cannot express (balanced match, frontier,
	// back-reference), so they are errors. Inside a character class Lua
	// treats them as the literal characters, so "[%0]" matches "0".
	switch {
	case !inClass && (ch == 'b' || ch == 'f'):
		return 0, fmt.Errorf("luapattern: %%%c is not supported in pattern %q", ch, pattern)
	case !inClass && ch >= '0' && ch <= '9':
		return 0, fmt.Errorf("luapattern: back-reference %%%c is not supported in pattern %q", ch, pattern)
	}
	if writeClassEscape(out, ch, inClass) {
		return 1, nil
	}
	r, size := utf8.DecodeRuneInString(pattern[i:])
	if inClass && r == '-' {
		// QuoteMeta leaves '-' alone, but inside a class an unescaped '-'
		// between two characters forms a range.
		out.WriteString(`\-`)
		return size, nil
	}
	out.WriteString(regexp.QuoteMeta(string(r)))
	return size, nil
}

// luaClassEnd returns the index of the closing ']' of the character
// class starting at pattern[start] (which must be '['), or -1 if the
// class is unterminated. It mirrors classEnd in C/lstrlib.c (Lua 5.1
// matchbracketclass): after an optional '^', the body is read item by
// item until the closing ']', the first body character always being an
// item even if it is ']', and a '%' escapes the following character.
func luaClassEnd(pattern string, start int) int {
	p := start + 1
	if p < len(pattern) && pattern[p] == '^' {
		p++
	}
	for {
		if p >= len(pattern) {
			return -1
		}
		c := pattern[p]
		p++
		if c == '%' {
			if p >= len(pattern) {
				return -1
			}
			p++
		}
		if p >= len(pattern) {
			return -1
		}
		if pattern[p] == ']' {
			return p
		}
	}
}

// writeClassByte writes one raw byte as a literal character in a Go
// character class, escaping the bytes that are special there.
func writeClassByte(out *strings.Builder, c byte) {
	switch c {
	case '\\', ']', '^', '-', '[':
		out.WriteByte('\\')
		out.WriteByte(c)
	default:
		if c < 0x20 || c == 0x7f {
			fmt.Fprintf(out, `\x%02x`, c)
		} else {
			out.WriteByte(c)
		}
	}
}

// Compile translates a Lua pattern into a Go regular expression.
//
// Unsupported features (%b, %f, back-references outside a character
// class) return an error because Go regular expressions cannot express
// them. Inside a character class, %b, %f and %0-%9 are literal characters.
// A class containing an escaped non-ASCII character followed by '-' and
// another class character, or a range ending in a non-ASCII character
// followed by '-' and another class character, also returns an error,
// because Lua reads those byte by byte (C/lstrlib.c matchbracketclass).
// A range with a non-ASCII low end is a code-point range, and a
// descending one matches nothing. Lua 5.1 works on bytes, so for
// [é-z] Lua keeps byte 0xC3 in the class and an unanchored match
// on "é" succeeds in Lua and never here; this follows the
// package's code-point rule.
func Compile(pattern string) (*regexp.Regexp, error) {
	var out strings.Builder
	// Lua's '.' matches every character, including newline.
	out.WriteString("(?s)")
	// canQuantify reports whether the previous token was a single-character
	// class with no quantifier yet. In Lua, '*', '+', '-' and '?' are
	// quantifiers only in that position; elsewhere they are literals.
	canQuantify := false

	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		switch ch {
		case '[':
			// Lua 5.1 lstrlib.c matchbracketclass reads the class
			// body item by item (see luaClassEnd for the closing
			// ']'): "%x" is one item (the class x if x is a class
			// letter, otherwise the literal character x); otherwise,
			// if the next character is '-' and at least one more
			// character follows it before the closing ']', the
			// item is a range from the current character to that
			// character taken as a raw byte (so a range may end at
			// '%' itself, and a range whose lower end is above its
			// upper end matches nothing); otherwise the item is
			// the one literal character. Hence a '-' at the start
			// or end of the class, or right after a finished range
			// or an escape, is a literal minus: [%0-9] is {0, -, 9}
			// and [0-%9] is {9}.
			negated := false
			bodyStart := i + 1
			if bodyStart < len(pattern) && pattern[bodyStart] == '^' {
				negated = true
				bodyStart++
			}
			ec := luaClassEnd(pattern, i)
			terminated := ec >= 0
			if !terminated {
				ec = len(pattern)
			}
			var body strings.Builder
			for p := bodyStart; p < ec; {
				if pattern[p] == '%' {
					// Lua 5.1 matchbracketclass in C/lstrlib.c
					// escapes exactly one byte after '%'. If
					// that byte starts a multi-byte UTF-8
					// character and the character is followed
					// by '-' and at least one more character
					// before the closing ']', Lua reads a
					// byte range starting at a continuation
					// byte, which a Go character class over
					// whole code points cannot express, so
					// reject that shape. A '-' that is last
					// before ']' is a literal in both, and an
					// escaped ASCII character is one byte in
					// both, so neither is rejected here.
					if terminated && p+1 < ec {
						if _, size := utf8.DecodeRuneInString(pattern[p+1 : ec]); size > 1 {
							after := p + 1 + size
							if after+1 < ec && pattern[after] == '-' {
								return nil, fmt.Errorf("luapattern: range after an escaped non-ASCII character is not supported in pattern %q", pattern)
							}
						}
					}
					n, err := writeEscape(&body, pattern, p+1, true)
					if err != nil {
						return nil, err
					}
					p += 1 + n
					continue
				}
				// A multi-byte rune at the low end of a range
				// must be consumed whole, so [-é-z] keeps the
				// already-written literal '-', reads é-z as
				// one code-point range, and a descending range
				// emits nothing (like [z-a]).
				if loRune, loSize := utf8.DecodeRuneInString(pattern[p:ec]); loSize > 1 && p+loSize+1 < ec && pattern[p+loSize] == '-' {
					hiStart := p + loSize + 1
					hiRune, hiSize := utf8.DecodeRuneInString(pattern[hiStart:ec])
					if hiRune != utf8.RuneError || hiSize != 1 {
						after := hiStart + hiSize
						if terminated && hiSize > 1 && after+1 < ec && pattern[after] == '-' {
							return nil, fmt.Errorf("luapattern: range ending in a non-ASCII character followed by another range is not supported in pattern %q", pattern)
						}
						if loRune <= hiRune {
							body.WriteRune(loRune)
							body.WriteByte('-')
							body.WriteRune(hiRune)
						}
						p = after
						continue
					}
				}
				if p+2 < ec && pattern[p+1] == '-' {
					// Lua 5.1 matchbracketclass in
					// C/lstrlib.c takes the range upper
					// end as one raw byte. If that byte
					// starts a multi-byte UTF-8 character
					// and the character is followed by
					// '-' and at least one more character
					// before the closing ']', Lua reads a
					// second byte range starting at a
					// continuation byte, which a Go
					// character class over whole code
					// points cannot express (it would join
					// the upper end with its continuation
					// bytes and read the following '-' as
					// a literal minus), so reject that
					// shape. A '-' that is last before ']'
					// is a literal in both, and a range
					// ending at a multi-byte character with
					// nothing after it is unchanged, so
					// neither is rejected here.
					if terminated {
						if _, size := utf8.DecodeRuneInString(pattern[p+2 : ec]); size > 1 {
							after := p + 2 + size
							if after+1 < ec && pattern[after] == '-' {
								return nil, fmt.Errorf("luapattern: range ending in a non-ASCII character followed by another range is not supported in pattern %q", pattern)
							}
						}
					}
					lo, hi := pattern[p], pattern[p+2]
					if lo <= hi {
						writeClassByte(&body, lo)
						body.WriteByte('-')
						writeClassByte(&body, hi)
					}
					// A range whose lower end is above its
					// upper end matches nothing, so it
					// emits nothing.
					p += 3
					continue
				}
				writeClassByte(&body, pattern[p])
				p++
			}
			switch {
			case !terminated:
				// An unterminated class is left for
				// regexp.Compile to reject.
				out.WriteByte('[')
				if negated {
					out.WriteByte('^')
				}
				out.WriteString(body.String())
				i = len(pattern)
			case body.Len() == 0:
				// Every item was an empty range, so the
				// class is empty (or, negated, universal).
				// Spell that out because "[]" and "[^]"
				// do not parse as empty classes in Go.
				if negated {
					out.WriteString(`[\x00-\x{10FFFF}]`)
				} else {
					out.WriteString(`[^\x00-\x{10FFFF}]`)
				}
				i = ec
			default:
				out.WriteByte('[')
				if negated {
					out.WriteByte('^')
				}
				out.WriteString(body.String())
				out.WriteByte(']')
				i = ec
			}
			canQuantify = true
		case '%':
			n, err := writeEscape(&out, pattern, i+1, false)
			if err != nil {
				return nil, err
			}
			i += n
			// writeEscape rejects %b, %f and %1-%9 outside a class, so a successful escape
			// here is always a single-character class or literal and may
			// be quantified. In Lua a quantifier after %b, %f or a
			// back-reference would be a literal (those items are not
			// single-character classes), but they never reach this
			// assignment: Compile returns the error above first.
			// writeEscape's (count, error) results cannot distinguish
			// escape kinds, so no per-kind flag is set for them.
			canQuantify = true
		case '-', '*', '+', '?':
			if !canQuantify {
				out.WriteByte('\\')
				out.WriteByte(ch)
				canQuantify = true
			} else if ch == '-' {
				out.WriteString("*?")
				canQuantify = false
			} else {
				out.WriteByte(ch)
				canQuantify = false
			}
		case '^':
			// Only an anchor at the start of the pattern.
			if i == 0 {
				out.WriteByte('^')
				canQuantify = false
			} else {
				out.WriteString(`\^`)
				canQuantify = true
			}
		case '$':
			// Only an anchor at the end of the pattern.
			if i == len(pattern)-1 {
				out.WriteByte('$')
				canQuantify = false
			} else {
				out.WriteString(`\$`)
				canQuantify = true
			}
		case '|', '{', '}', '\\':
			out.WriteByte('\\')
			out.WriteByte(ch)
			canQuantify = true
		default:
			out.WriteByte(ch)
			canQuantify = ch != '(' && ch != ')'
		}
	}

	return regexp.Compile(out.String())
}
