// Package highlightquery holds the highlight-query composition helpers
// shared by package grammars and the grammar-package generator, so the two
// callers cannot drift apart. It imports only the standard library.
package highlightquery

import (
	"regexp"
	"slices"
	"strings"
	"sync"
)

// inheritsDirective matches the nvim-style "; inherits: a,b" line.
// Parentheses mark an optional parent in nvim; here every unknown parent is
// skipped, so they carry no extra meaning.
var inheritsDirective = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^;+\s*inherits:?\s*([A-Za-z0-9_,()\- ]+?)\s*$`)
})

// InheritsFromQuery returns the parents named by the "; inherits:"
// directive on the first non-blank line of a query. Like nvim, it ignores the
// directive anywhere else: a query that starts with a copy of its parent can
// name it mid-file, as the one in the glsl repository does, and composing the
// parent again would only duplicate patterns.
func InheritsFromQuery(query string) []string {
	line, _, _ := strings.Cut(strings.TrimSpace(query), "\n")
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, ";") {
		return nil
	}
	m := inheritsDirective().FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	var parents []string
	for _, p := range strings.Split(m[1], ",") {
		if p = strings.Trim(strings.TrimSpace(p), "()"); p != "" {
			parents = append(parents, p)
		}
	}
	return parents
}

// Parents returns the parents whose queries compose ahead of a
// language's own query: the entry's InheritHighlights, else the "; inherits:"
// directive, else the upstream convention in defaultInherits.
func Parents(name, explicit, raw string, defaultInherits map[string]string) []string {
	if explicit != "" {
		return []string{explicit}
	}
	if parents := InheritsFromQuery(raw); len(parents) > 0 {
		return parents
	}
	if parent := defaultInherits[name]; parent != "" {
		return []string{parent}
	}
	return nil
}

// DropQueryPatterns removes parent-query content that names node types the
// child's locked grammar lacks, so the child can still inherit the rest of the
// parent. A plain name such as module_name drops every top-level pattern that
// uses it. A quoted name such as "import" drops only the list item that sits
// on a line of its own, so the other items of the keyword list stay. Comments
// and blank lines between patterns stay.
func DropQueryPatterns(query string, nodes []string) string {
	var names, items []string
	for _, n := range nodes {
		if strings.HasPrefix(n, `"`) {
			items = append(items, n)
		} else {
			names = append(names, regexp.QuoteMeta(n))
		}
	}
	if len(items) > 0 {
		query = dropLines(query, items)
	}
	if len(names) == 0 {
		return query
	}
	uses := regexp.MustCompile(`\b(?:` + strings.Join(names, "|") + `)\b`)

	var out strings.Builder
	for i := 0; i < len(query); {
		start := i
		switch c := query[i]; {
		case c == ';':
			for i < len(query) && query[i] != '\n' {
				i++
			}
			out.WriteString(query[start:i])
			continue
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
			out.WriteString(query[start:i])
			continue
		}
		if i = EndOfQueryPattern(query, i); i == start {
			i++ // unknown byte: keep it and move on
		}
		if text := query[start:i]; !uses.MatchString(stripQueryComments(text)) {
			out.WriteString(text)
		}
	}
	return out.String()
}

// dropLines removes the lines that hold one of the items and nothing else but
// spaces and tabs.
func dropLines(query string, items []string) string {
	lines := slices.DeleteFunc(strings.SplitAfter(query, "\n"), func(line string) bool {
		if text, ok := strings.CutSuffix(line, "\n"); ok {
			line = strings.TrimSuffix(text, "\r")
		}
		return slices.Contains(items, strings.Trim(line, " \t"))
	})
	return strings.Join(lines, "")
}

// stripQueryComments removes ;-to-end-of-line comments from text, but
// only outside double-quoted string literals, so a comment mentioning a
// dropped node name does not spuriously drop the pattern itself. A
// semicolon inside a quoted string is not a comment start and the string
// (including any dropped name inside it) is preserved for matching.
func stripQueryComments(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	inString := false
	for i := 0; i < len(text); {
		c := text[i]
		if inString {
			b.WriteByte(c)
			i++
			if c == '\\' && i < len(text) {
				b.WriteByte(text[i])
				i++
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
			b.WriteByte(c)
			i++
		case ';':
			for i < len(text) && text[i] != '\n' {
				i++
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// EndOfQueryPattern returns the end offset of the top-level pattern that
// starts at query[i]: one group, string or bare token, plus the captures and
// quantifiers that trail it.
func EndOfQueryPattern(query string, i int) int {
	i = endOfQueryElement(query, i)
	for {
		j := i
		for j < len(query) && (query[j] == ' ' || query[j] == '\t' || query[j] == '\r' || query[j] == '\n') {
			j++
		}
		if j >= len(query) || (query[j] != '@' && query[j] != '*' && query[j] != '+' && query[j] != '?') {
			return i
		}
		j++
		for j < len(query) && isQueryNameByte(query[j]) {
			j++
		}
		i = j
	}
}

func endOfQueryElement(query string, i int) int {
	depth := 0
	for i < len(query) {
		switch query[i] {
		case '"':
			i++
			for i < len(query) && query[i] != '"' {
				if query[i] == '\\' {
					i++
				}
				i++
			}
			// An unterminated string ends at the end of the query.
			i = min(i+1, len(query))
		case ';':
			for i < len(query) && query[i] != '\n' {
				i++
			}
		case '(', '[':
			depth++
			i++
		case ')', ']':
			depth--
			i++
		default:
			if depth == 0 {
				// A bare token such as "_" or a field name ends at whitespace.
				if !isQueryNameByte(query[i]) && query[i] != ':' {
					return i
				}
			}
			i++
			continue
		}
		if depth <= 0 {
			return i
		}
	}
	return len(query)
}

func isQueryNameByte(c byte) bool {
	return c == '_' || c == '.' || c == '-' || c == '$' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
