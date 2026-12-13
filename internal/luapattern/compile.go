// Package luapattern translates the Lua pattern subset used by tree-sitter queries.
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
	switch {
	case ch == 'b' || ch == 'f':
		return 0, fmt.Errorf("luapattern: %%%c is not supported in pattern %q", ch, pattern)
	case ch >= '0' && ch <= '9':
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

// Compile translates a Lua pattern into a Go regular expression.
//
// Unsupported features (%b, %f, back-references) return an error because Go
// regular expressions cannot express them.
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
			out.WriteByte('[')
			i++
			if i < len(pattern) && pattern[i] == '^' {
				out.WriteByte('^')
				i++
			}
			// Lua treats a ']' that opens the class as a literal.
			if i < len(pattern) && pattern[i] == ']' {
				out.WriteString(`\]`)
				i++
			}
			for ; i < len(pattern) && pattern[i] != ']'; i++ {
				c := pattern[i]
				switch c {
				case '%':
					n, err := writeEscape(&out, pattern, i+1, true)
					if err != nil {
						return nil, err
					}
					i += n
				case '\\', '[':
					out.WriteByte('\\')
					out.WriteByte(c)
				default:
					out.WriteByte(c)
				}
			}
			// An unterminated class is left for regexp.Compile to reject.
			if i < len(pattern) {
				out.WriteByte(']')
			}
			canQuantify = true
		case '%':
			n, err := writeEscape(&out, pattern, i+1, false)
			if err != nil {
				return nil, err
			}
			i += n
			// writeEscape rejects %b, %f and %1-%9, so a successful escape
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
