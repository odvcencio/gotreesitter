package grep

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
)

// Edit describes a byte-range replacement in source text.
type Edit struct {
	StartByte   uint32
	EndByte     uint32
	Replacement []byte
}

// Diagnostic reports a non-fatal issue encountered during rewriting.
type Diagnostic struct {
	Message   string
	StartByte uint32
	EndByte   uint32
}

// ReplaceResult holds the computed edits and any diagnostics produced by
// a Replace operation.
type ReplaceResult struct {
	Edits       []Edit
	Diagnostics []Diagnostic
}

// Replace finds all matches of pattern in source and computes replacement
// edits by substituting capture references ($NAME, $$$NAME) in the
// replacement template with matched text.
//
// Overlapping matches are discarded (the earlier match wins) and reported
// as diagnostics. After computing edits, the result is validated by
// re-parsing with tree-sitter; new ERROR nodes are reported as diagnostics.
func Replace(lang *gotreesitter.Language, pattern string, replacement string, source []byte) (*ReplaceResult, error) {
	cp, err := CompilePattern(lang, pattern)
	if err != nil {
		return nil, fmt.Errorf("replace: %w", err)
	}
	return replaceCompiled(cp, replacement, source)
}

func replaceCompiled(cp *CompiledPattern, replacement string, source []byte) (*ReplaceResult, error) {
	// Parse the source once: count its ERROR nodes for validation after
	// rewriting, then execute the match against the same tree.
	tree, err := parseSnippet(cp.Lang, source)
	if err != nil {
		return nil, fmt.Errorf("replace: parse source: %w", err)
	}
	bt := gotreesitter.Bind(tree)
	origErrors := 0
	if root := bt.RootNode(); root != nil {
		origErrors = countErrorNodes(root)
	}

	// Convert matches through the same conversion logic as query results
	// (executeMatchBound/convertMatch) so each result carries its validated
	// exact target bounds. The compiler's private boundary captures are
	// consumed during conversion and never widen an edit here.
	// executeMatchBound takes ownership of bt.
	results, err := executeMatchBound(cp, source, bt)
	if err != nil {
		return nil, fmt.Errorf("replace: %w", err)
	}
	defer ReleaseResults(results)

	if len(results) == 0 {
		return &ReplaceResult{}, nil
	}

	// Determine whether we have metavars (code-pattern mode) or are in
	// S-expression mode.
	hasMeta := len(cp.MetaVars) > 0

	// Convert each result into a candidate edit.
	type candidate struct {
		startByte uint32
		endByte   uint32
		edit      Edit
	}
	var candidates []candidate

	for _, r := range results {
		matchStart, matchEnd, ok := r.targetBounds()
		if !ok {
			// Skip code-pattern results with no validated target instead
			// of expanding to an arbitrary enclosing node.
			continue
		}

		capTexts := make(map[string]string, len(r.Captures))
		for name, capture := range r.Captures {
			capTexts[name] = string(capture.Text)
		}

		replaced := substituteTemplate(replacement, capTexts, hasMeta)

		candidates = append(candidates, candidate{
			startByte: matchStart,
			endByte:   matchEnd,
			edit: Edit{
				StartByte:   matchStart,
				EndByte:     matchEnd,
				Replacement: []byte(replaced),
			},
		})
	}

	if len(candidates) == 0 {
		return &ReplaceResult{}, nil
	}

	// Sort candidates by StartByte ascending, preferring outermost (larger
	// span) when starts are equal.
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].startByte == candidates[j].startByte {
			return candidates[i].endByte > candidates[j].endByte
		}
		return candidates[i].startByte < candidates[j].startByte
	})

	// Filter overlapping matches: keep the first, discard overlapping followers.
	var rr ReplaceResult
	rr.Edits = append(rr.Edits, candidates[0].edit)
	lastEnd := candidates[0].endByte

	for i := 1; i < len(candidates); i++ {
		c := candidates[i]
		if c.startByte < lastEnd {
			// Overlapping — discard and add diagnostic.
			rr.Diagnostics = append(rr.Diagnostics, Diagnostic{
				Message:   "overlapping match discarded",
				StartByte: c.startByte,
				EndByte:   c.endByte,
			})
			continue
		}
		rr.Edits = append(rr.Edits, c.edit)
		lastEnd = c.endByte
	}

	// Validate output: apply edits and re-parse to check for new ERROR nodes.
	newSource := ApplyEdits(source, rr.Edits)
	newErrors, err := countSourceErrors(cp.Lang, newSource)
	if err != nil {
		return nil, fmt.Errorf("replace: validate rewrite: %w", err)
	}
	if newErrors > origErrors {
		rr.Diagnostics = append(rr.Diagnostics, Diagnostic{
			Message: fmt.Sprintf(
				"rewrite introduced %d new parse error(s)",
				newErrors-origErrors,
			),
		})
	}

	return &rr, nil
}

// ApplyEdits applies non-overlapping edits to source, returning new source.
// Edits are applied back-to-front (by StartByte descending) so that earlier
// byte offsets remain valid as later portions of the source are modified.
func ApplyEdits(source []byte, edits []Edit) []byte {
	if len(edits) == 0 {
		// Return a copy so the caller doesn't alias the original.
		out := make([]byte, len(source))
		copy(out, source)
		return out
	}

	// Sort edits by StartByte descending for back-to-front application.
	sorted := make([]Edit, len(edits))
	copy(sorted, edits)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].StartByte > sorted[j].StartByte
	})

	result := make([]byte, len(source))
	copy(result, source)

	for _, e := range sorted {
		start := int(e.StartByte)
		end := int(e.EndByte)
		if start > len(result) {
			start = len(result)
		}
		if end > len(result) {
			end = len(result)
		}
		if start > end {
			continue
		}

		// Splice: result[:start] + replacement + result[end:]
		newResult := make([]byte, 0, start+len(e.Replacement)+(len(result)-end))
		newResult = append(newResult, result[:start]...)
		newResult = append(newResult, e.Replacement...)
		newResult = append(newResult, result[end:]...)
		result = newResult
	}

	return result
}

// substituteTemplate replaces capture references in a replacement template
// with their captured text.
//
// In code-pattern mode (hasMeta=true):
//   - $$$NAME is replaced first (variadic captures)
//   - $NAME is replaced second (single captures)
//
// In S-expression mode (hasMeta=false):
//   - @name references are substituted as described in substituteAtNames:
//     when the whole capture-name run after "@" is a capture, or otherwise
//     when the longest prefix that ends just before a '.' or '-' and is a capture name
//     is substituted (so "@recv.close()" with capture "recv" and "@id." with
//     capture "id" substitute and keep the rest literal). $name is not
//     substituted in S-expression templates. See substituteAtNames.
//
// In code-pattern mode, capture names are sorted by length descending to
// avoid partial prefix matches (e.g., $NAMES replacing before $NAME is
// fully checked).
func substituteTemplate(template string, captures map[string]string, hasMeta bool) string {
	if len(captures) == 0 {
		return template
	}

	if !hasMeta {
		// S-expression mode: replace @name references.
		return substituteAtNames(template, captures)
	}

	// Code-pattern mode: one left-to-right scan. At each '$', try "$$$NAME"
	// then "$NAME", longest capture name first; captured text is copied
	// verbatim and never rescanned.
	names := make([]string, 0, len(captures))
	for name := range captures {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if len(names[i]) != len(names[j]) {
			return len(names[i]) > len(names[j])
		}
		return names[i] < names[j]
	})

	var b strings.Builder
	for i := 0; i < len(template); {
		if template[i] != '$' {
			b.WriteByte(template[i])
			i++
			continue
		}
		matched := false
		for _, prefix := range []string{"$$$", "$"} {
			if !strings.HasPrefix(template[i:], prefix) {
				continue
			}
			rest := template[i+len(prefix):]
			for _, name := range names {
				if strings.HasPrefix(rest, name) && (len(rest) == len(name) || !isMetaIdentByte(rest[len(name)])) {
					b.WriteString(captures[name])
					i += len(prefix) + len(name)
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			b.WriteByte('$')
			i++
		}
	}
	return b.String()
}

func isMetaIdentByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

// isAtCaptureNameChar reports whether r may appear in a capture name in
// an "@name" template reference: letters, digits, '_', '-', '.'. This is
// the continuation set of C stream_scan_identifier (C/query.c:427-436),
// matching internal/query's stream.scanIdentifier and
// stream_is_ident_start (C/query.c:423-425).
func isAtCaptureNameChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.'
}

// substituteAtNames replaces @name references in a template with captured
// text. It makes one left-to-right scan; captured text is copied verbatim
// and never rescanned.
//
// At each '@', the longest run of capture-name characters after it
// (letters, digits, '_', '-', '.', as in isAtCaptureNameChar) is read. If
// that whole run is a capture name, it is substituted. Otherwise
// the longest prefix that ends just before a '.' or '-' and is a capture name
// is substituted and the rest of the run is kept as literal text (so
// "@recv.close()" with capture "recv" gives the captured text followed by
// ".close()", and "@a.b" with only capture "a" gives the captured text followed by
// ".b", while with captures "a" and "a.b" the whole run "a.b" wins).
// '_' is not such a boundary, so "@id_suffix" with only capture "id" is
// not substituted. If no such prefix is a capture name, the "@" and the
// run are copied unchanged (e.g. "@if_@i" with capture "i" keeps "@if_"
// and substitutes only the second reference).
//
// '@name' is substituted wherever the text after '@' is a capture name
// (or has a capture-name prefix that ends just before a '.' or '-'),
// with no requirement that the '@' start a word: literal text such as
// "user@example.com" is changed (to "user<text>.com") when a capture is
// named "example", and "@font-face" is changed when a capture is named
// "font". There is no escape for a literal "@name". A lone "@" or "@@"
// with no capture-name run after it is copied unchanged, so the second
// '@' in "@@id" can still start a reference.
func substituteAtNames(template string, captures map[string]string) string {
	var b strings.Builder
	b.Grow(len(template))
	for i := 0; i < len(template); {
		if template[i] != '@' {
			b.WriteByte(template[i])
			i++
			continue
		}
		j := i + 1
		for j < len(template) {
			r, size := utf8.DecodeRuneInString(template[j:])
			if !isAtCaptureNameChar(r) {
				break
			}
			j += size
		}
		if j == i+1 {
			b.WriteByte('@')
			i++
			continue
		}
		run := template[i+1 : j]
		if text, ok := captures[run]; ok {
			b.WriteString(text)
			i = j
			continue
		}
		// Otherwise
		// the longest prefix that ends just before a '.' or '-' and is a capture name
		// is substituted; the rest of the run stays literal and is
		// copied by later iterations (it contains no '@').
		matched := false
		for k := len(run) - 1; k >= 1; k-- {
			if run[k] != '.' && run[k] != '-' {
				continue
			}
			if text, ok := captures[run[:k]]; ok {
				b.WriteString(text)
				i = i + 1 + k
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		b.WriteString(template[i:j])
		i = j
	}
	return b.String()
}

// findMatchRoot walks the tree to find the smallest node that fully contains
// the span [start, end). This is used to determine the true match root when
// the query captures only cover part of the matched syntax.
func findMatchRoot(root *gotreesitter.Node, start, end uint32) *gotreesitter.Node {
	if root == nil {
		return nil
	}

	best := root
	var search func(n *gotreesitter.Node)
	search = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		if n.StartByte() <= start && n.EndByte() >= end {
			if (n.EndByte() - n.StartByte()) < (best.EndByte() - best.StartByte()) {
				best = n
			}
			for i := 0; i < n.ChildCount(); i++ {
				search(n.Child(i))
			}
		}
	}
	search(root)
	return best
}

// countSourceErrors parses source with the given language and returns the
// number of ERROR nodes in the resulting tree. Returns 0 if parsing fails.
func countSourceErrors(lang *gotreesitter.Language, source []byte) (int, error) {
	tree, err := parseSnippet(lang, source)
	if err != nil {
		return 0, err
	}
	bt := gotreesitter.Bind(tree)
	defer bt.Release()

	root := bt.RootNode()
	if root == nil {
		return 0, nil
	}
	return countErrorNodes(root), nil
}

// countErrorNodes counts the number of ERROR nodes in the tree.
func countErrorNodes(root *gotreesitter.Node) int {
	count := 0
	gotreesitter.Walk(root, func(n *gotreesitter.Node, depth int) gotreesitter.WalkAction {
		if n.IsError() {
			count++
			return gotreesitter.WalkSkipChildren
		}
		return gotreesitter.WalkContinue
	})
	return count
}
