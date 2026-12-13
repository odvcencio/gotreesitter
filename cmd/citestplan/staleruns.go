// Stale -run/--run name checking.
//
// CI workflows name specific Test/Benchmark/Fuzz/Example functions in
// `go test -run '<pattern>'` (or `--run`) arguments. When a test is renamed
// or deleted but the workflow reference is not updated, that CI step keeps
// passing while silently testing nothing. This file scans every workflow
// under a glob for `-run`/`--run` patterns, decomposes each pattern into its
// concrete name or prefix alternatives, and checks each alternative against
// every `func TestX`/`BenchmarkX`/`FuzzX`/`ExampleX` declaration found under
// a repository root. The declaration scan is a plain text scan of every
// `*_test.go` file, so it sees a name regardless of the file's build tags.
// When a `go test` command names explicit local target package(s) (such as `.`,
// `./internal/engine`, or `./grammars/`), each selector is checked only against
// declarations in those target package(s).
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// altKind classifies one concrete alternative produced by expandPattern.
type altKind int

const (
	// altExact requires an identical defined name.
	altExact altKind = iota
	// altPrefix requires some defined name to start with the alternative's
	// text (the pattern ends in an unbounded repetition such as ".*").
	altPrefix
	// altUnknown marks a regexp construct this decomposer does not model.
	// Alternatives of this kind are skipped rather than reported, so an
	// unmodeled construct never produces a false stale-name failure.
	altUnknown
	// altNeverMatch marks an alternative whose '/' lies inside a group
	// (or at the start of a group branch, or in a nested group) so that
	// testing's top-level '/' split can never expose it as a separate
	// level: the whole alternative would have to match a top-level test
	// name, and top-level names never contain '/'. Such an alternative
	// is reported instead of being truncated to a defined top-level
	// name (which would silently pass) unless the expanded set also
	// contains the alternative without its slash part, in which case
	// the slash part is optional and the alternative is dropped.
	altNeverMatch
)

type alt struct {
	text string
	kind altKind
	// classSlash reports whether text contains a '/' that came from a
	// character class (for example "[/]") rather than a literal '/'.
	// expandPattern uses it while filtering and clears it before
	// returning, so callers never see it set.
	classSlash bool
	// The slash* fields describe the first '/' in text while
	// expandRegexp builds alternatives. expandPattern uses them to
	// tell a top-level, first-level-group, and nested/branch-start
	// slash apart, and clears them before returning.
	//
	// slashDepth is the capture-group nesting depth of that '/'.
	// slashSegBefore is the text before the '/' within the innermost
	// capture/alternation segment containing it; slashSegEmpty reports
	// whether that text is empty (the '/' starts its segment).
	// slashSegOpen reports that no capture/alternation boundary lies
	// between the start of the alternative and the '/', so the segment
	// extends to the start of the alternative currently being built.
	hasSlash       bool
	slashDepth     int
	slashSegEmpty  bool
	slashSegOpen   bool
	slashSegBefore string
}

// expandPattern parses a Go regexp source string and enumerates the set of
// concrete alternatives it can match. An alternative that is not required to
// reach the end of the input (the pattern has no trailing "$"/"\z") is
// downgraded from an exact match requirement to a prefix requirement,
// matching how go test's -run actually behaves: regexp.MatchString accepts
// any substring match, so an unanchored tail lets arbitrary text follow.
func expandPattern(pattern string) ([]alt, error) {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, err
	}
	alts := expandRegexp(re, 0)
	if !endsAnchored(re) {
		for i := range alts {
			if alts[i].kind == altExact {
				alts[i].kind = altPrefix
			}
		}
	}
	// Alternatives containing "/" need care: "/" is go test's subtest
	// separator, but a '/' inside () or [] is part of the first level being
	// matched against a top-level name. testing splits -run at '/' only
	// at group depth 0, so a '/' inside a group or class can never match
	// a top-level test (top-level names contain no '/'), unless the
	// slash part is optional. For example "^TestReal(/.*)?$" expands to
	// the exact name "TestReal" plus the prefix "TestReal/"; the slash
	// alternative is dropped because the expanded set also contains the
	// alternative without its slash part ("TestReal"), so checking it
	// would report a false stale prefix. The same drop applies to
	// "^TestReal(/sub)?$".
	//
	// An alternative of the form Name/sub from a first-level group branch
	// (a literal '/' at group depth 1 whose name is inside the same
	// branch, as in "^(TestGhost/sub|TestReal)$") keeps the established
	// MINOR 2 behaviour: keep the text before the '/' and check that
	// top-level name. A '/' that came from a character class
	// ("^Test[/]Ghost$" -> "Test/Ghost") is not a separator the author
	// wrote between a name and a subtest, so it is kept whole, as it was
	// before slash alternatives were dropped.
	//
	// Every other group slash can never match: a slash at the start of
	// its group branch ("^TestReal(/sub)$", "^TestReal(/sub|/other)$",
	// "^(TestReal|/sub)$") or in a nested group
	// ("^(TestReal|(TestReal2/x|TestGhost2))$"). Those alternatives are
	// marked altNeverMatch with their full text, instead of being
	// truncated to a defined top-level name and silently passing.
	present := make(map[string]bool, len(alts))
	for _, a := range alts {
		present[a.text] = true
	}
	// syntax.Parse simplifies a single-rune class such as "[/]" to a
	// literal '/', losing the classSlash flag above, so also scan the
	// source pattern for a '/' inside [...] as a fallback.
	classSlashInPattern := patternHasClassSlash(pattern)
	type altKey struct {
		text string
		kind altKind
	}
	seenTruncated := make(map[altKey]bool)
	seenNeverMatch := make(map[string]bool)
	clearSlashMeta := func(a *alt) {
		a.hasSlash = false
		a.slashDepth = 0
		a.slashSegEmpty = false
		a.slashSegOpen = false
		a.slashSegBefore = ""
	}
	filtered := make([]alt, 0, len(alts))
	for _, a := range alts {
		slash := strings.IndexByte(a.text, '/')
		if slash < 0 {
			a.classSlash = false
			clearSlashMeta(&a)
			filtered = append(filtered, a)
			continue
		}
		before := a.text[:slash]
		// The alternative without its slash part is also expanded:
		// the slash part is optional, so drop this alternative.
		if present[before] {
			continue
		}
		if a.classSlash || classSlashInPattern {
			a.classSlash = false
			clearSlashMeta(&a)
			filtered = append(filtered, a)
			continue
		}
		// A first-level group branch Name/sub, or a top-level slash
		// (only reachable on a direct expandPattern call, since the
		// audit splits top-level '/' first), checks the top-level
		// name before the '/'.
		truncate := !a.hasSlash || a.slashDepth == 0 ||
			(a.slashDepth == 1 && !a.slashSegEmpty)
		if before != "" && truncate {
			a.text = before
			a.classSlash = false
			clearSlashMeta(&a)
			key := altKey{text: a.text, kind: a.kind}
			if seenTruncated[key] {
				continue
			}
			seenTruncated[key] = true
			filtered = append(filtered, a)
			continue
		}
		// Otherwise the '/' is inside a group at a branch start or in
		// a nested group (or the alternative starts with '/'): it can
		// never match a top-level test. Report the full alternative.
		if seenNeverMatch[a.text] {
			continue
		}
		seenNeverMatch[a.text] = true
		a.kind = altNeverMatch
		a.classSlash = false
		clearSlashMeta(&a)
		filtered = append(filtered, a)
	}
	return filtered, nil
}

// patternHasClassSlash reports whether pattern contains a '/' inside a
// character class, respecting backslash escapes and the rule that a ']'
// as the first character of a class (after an optional '^') is a literal.
func patternHasClassSlash(pattern string) bool {
	inClass := false
	first := false
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		if c == '\\' {
			if i+1 < len(pattern) {
				if inClass && pattern[i+1] == '/' {
					return true
				}
				i++
				first = false
			}
			continue
		}
		if !inClass {
			if c == '[' {
				inClass = true
				first = true
			}
			continue
		}
		if c == ']' && !first {
			inClass = false
			continue
		}
		if c == '/' {
			return true
		}
		if first && c == '^' {
			continue
		}
		first = false
	}
	return false
}

// endsAnchored reports whether re's match is required to reach the end of
// the input (i.e. it ends in "$" / "\z").
func endsAnchored(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpEndText:
		return true
	case syntax.OpCapture:
		return endsAnchored(re.Sub[0])
	case syntax.OpConcat:
		if len(re.Sub) == 0 {
			return false
		}
		return endsAnchored(re.Sub[len(re.Sub)-1])
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return false
		}
		for _, s := range re.Sub {
			if !endsAnchored(s) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// expandRegexp enumerates concrete alternatives for re, tracking the
// capture-group depth and segment position of the first '/' in each
// alternative (see the slash* fields on alt) so expandPattern can tell
// a top-level slash from a group slash that starts its branch or sits
// in a nested group.
func expandRegexp(re *syntax.Regexp, depth int) []alt {
	switch re.Op {
	case syntax.OpBeginText, syntax.OpEndText, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpEmptyMatch, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return []alt{{kind: altExact}}
	case syntax.OpLiteral:
		text := string(re.Rune)
		a := alt{text: text, kind: altExact}
		if idx := strings.IndexByte(text, '/'); idx >= 0 {
			a.hasSlash = true
			a.slashDepth = depth
			a.slashSegBefore = text[:idx]
			a.slashSegEmpty = idx == 0
			a.slashSegOpen = true
		}
		return []alt{a}
	case syntax.OpCapture:
		alts := expandRegexp(re.Sub[0], depth+1)
		for i := range alts {
			if alts[i].hasSlash {
				alts[i].slashSegOpen = false
			}
		}
		return alts
	case syntax.OpAlternate:
		var out []alt
		for _, s := range re.Sub {
			subAlts := expandRegexp(s, depth)
			for i := range subAlts {
				if subAlts[i].hasSlash {
					subAlts[i].slashSegOpen = false
				}
			}
			out = append(out, subAlts...)
		}
		return out
	case syntax.OpConcat:
		combined := []alt{{kind: altExact}}
		for _, s := range re.Sub {
			subAlts := expandRegexp(s, depth)
			next := make([]alt, 0, len(combined)*len(subAlts))
			for _, c := range combined {
				if c.kind != altExact {
					// Already open-ended; further concatenation cannot
					// narrow it back down.
					next = append(next, c)
					continue
				}
				for _, a := range subAlts {
					merged := alt{text: c.text + a.text, kind: a.kind, classSlash: c.classSlash || a.classSlash}
					switch {
					case c.hasSlash:
						merged.hasSlash = true
						merged.slashDepth = c.slashDepth
						merged.slashSegEmpty = c.slashSegEmpty
						merged.slashSegOpen = c.slashSegOpen
						merged.slashSegBefore = c.slashSegBefore
					case a.hasSlash:
						merged.hasSlash = true
						merged.slashDepth = a.slashDepth
						if a.slashSegOpen {
							merged.slashSegBefore = c.text + a.slashSegBefore
							merged.slashSegEmpty = merged.slashSegBefore == ""
							merged.slashSegOpen = true
						} else {
							merged.slashSegBefore = a.slashSegBefore
							merged.slashSegEmpty = a.slashSegEmpty
							merged.slashSegOpen = false
						}
					}
					next = append(next, merged)
				}
			}
			combined = next
		}
		return combined
	case syntax.OpQuest:
		subAlts := expandRegexp(re.Sub[0], depth)
		return append([]alt{{kind: altExact}}, subAlts...)
	case syntax.OpStar, syntax.OpPlus, syntax.OpRepeat:
		// An unbounded (or wide) repetition makes everything from here to
		// the end of the pattern an open suffix; treat the alternative as a
		// prefix requirement from this point.
		return []alt{{kind: altPrefix}}
	case syntax.OpCharClass:
		// Go's regexp parser factors a single-character alternation such as
		// "TestA|TestB" into a shared literal prefix "Test" concatenated
		// with a character class "[AB]" rather than keeping it as a plain
		// OpAlternate. Enumerate small classes so that shape still expands
		// to exact per-character alternatives; a wide or unbounded-looking
		// class degrades to altUnknown to avoid a combinatorial blow-up.
		const maxClassRunes = 16
		var out []alt
		total := 0
		for i := 0; i+1 < len(re.Rune); i += 2 {
			lo, hi := re.Rune[i], re.Rune[i+1]
			total += int(hi-lo) + 1
			if total > maxClassRunes {
				return []alt{{kind: altUnknown}}
			}
			for r := lo; r <= hi; r++ {
				a := alt{text: string(r), kind: altExact, classSlash: r == '/'}
				if r == '/' {
					a.hasSlash = true
					a.slashDepth = depth
					a.slashSegEmpty = true
					a.slashSegOpen = true
				}
				out = append(out, a)
			}
		}
		if len(out) == 0 {
			return []alt{{kind: altUnknown}}
		}
		return out
	default:
		return []alt{{kind: altUnknown}}
	}
}

// splitTopLevel splits s on sep bytes that are outside [] and () and are
// not backslash-escaped, mirroring how go test's testing.splitRegexp splits
// a -run pattern into per-level patterns: backslash escapes the following
// byte, and separators inside a character class or a parenthesised group
// do not split. A '|' at the top level is handled by callers splitting on
// it first: each top-level alternative then has its own levels.
func splitTopLevel(s string, sep byte) []string {
	var parts []string
	bracketDepth := 0
	parenDepth := 0
	last := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				i++
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '(':
			if bracketDepth == 0 {
				parenDepth++
			}
		case ')':
			if bracketDepth == 0 && parenDepth > 0 {
				parenDepth--
			}
		default:
			if s[i] == sep && bracketDepth == 0 && parenDepth == 0 {
				parts = append(parts, s[last:i])
				last = i + 1
			}
		}
	}
	return append(parts, s[last:])
}

// firstSegment returns the portion of a -run pattern before the first
// top-level "/" (outside [] and (), and not escaped). go test's -run flag
// treats "/" as a subtest separator and matches each segment against the
// corresponding path element independently; only the first segment names a
// top-level Test/Benchmark/Fuzz/Example function. A top-level '|' is not a
// '/' separator for this helper; callers that need per-alternative first
// levels use firstLevelAlternatives.
func firstSegment(pattern string) string {
	return splitTopLevel(pattern, '/')[0]
}

// topLevelAlternatives splits a -run pattern on top-level '|' separators
// (outside [] and (), and not escaped). Each alternative is a whole
// pattern with its own '/'-separated levels.
func topLevelAlternatives(pattern string) []string {
	return splitTopLevel(pattern, '|')
}

// firstLevelAlternatives returns the first level of each top-level
// alternative in pattern: alternatives are split on top-level '|' first,
// then each alternative is split on its first top-level '/'.
func firstLevelAlternatives(pattern string) []string {
	alts := topLevelAlternatives(pattern)
	out := make([]string, 0, len(alts))
	for _, alt := range alts {
		out = append(out, firstSegment(alt))
	}
	return out
}

// looksDynamic reports whether s contains GitHub Actions template syntax
// ("${{ ... }}"), shell parameter expansion ("${...}", or "$name"/"$_name"
// when '$' is followed by a letter or underscore, as in "$lang" inside
// double quotes), or shell command substitution ("$(...)"). None of
// those constructs can be resolved statically, so content containing them
// is skipped rather than checked. A lone "$name" as a whole first level
// is handled by hasNonDynamicFirstLevel/resolveContent, which try to
// resolve it from the script's variables before skipping.
func looksDynamic(s string) bool {
	return looksDynamicQuoted(s, false)
}

// looksDynamicQuoted is looksDynamic for a -run argument whose shell
// quoting is known. singleQuoted reports that the argument was wrapped
// in single quotes: the shell does not expand "$name" there, so a '$'
// followed by a letter or underscore is literal text that go test
// receives (for example '^TestParity_$lang$' names TestParity_lang,
// which cannot exist) rather than a shell expansion to skip. In double
// quotes or unquoted text the shell would expand it, so it stays
// dynamic. The "${" and "$(" checks are deliberately not gated on
// quoting: they predate the "$name" rule, and GitHub Actions "${{ ... }}"
// expressions are substituted before the shell ever runs, in either
// quote kind.
func looksDynamicQuoted(s string, singleQuoted bool) bool {
	if strings.Contains(s, "${") || strings.Contains(s, "$(") {
		return true
	}
	if singleQuoted {
		return false
	}
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		c := s[i+1]
		if c == '_' || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') {
			return true
		}
	}
	return false
}

// hasNonDynamicFirstLevel reports whether at least one top-level
// alternative's first level is not dynamic. A dynamic first level in one
// alternative must not hide a checkable (or stale) name in another, so
// callers skip a pattern as dynamic only when no alternative is checkable
// on that basis; the audit loop then skips dynamic alternatives
// individually. A whole first level that is a lone "$name" counts as
// checkable here: resolveContent resolves it from the script's variables
// (or skips it as unresolved), whereas an embedded expansion such as
// "^TestReal_$lang$" is dynamic and is skipped per alternative.
func hasNonDynamicFirstLevel(pattern string) bool {
	return hasNonDynamicFirstLevelQuoted(pattern, false)
}

// hasNonDynamicFirstLevelQuoted is hasNonDynamicFirstLevel for a pattern
// whose shell quoting is known. In single quotes a lone "$name" is not
// a shell expansion, so it does not count as checkable-by-resolution
// the way it does in double quotes; the literal text is checked instead.
func hasNonDynamicFirstLevelQuoted(pattern string, singleQuoted bool) bool {
	for _, top := range firstLevelAlternatives(pattern) {
		if (!singleQuoted && bareVarRe.MatchString(top)) || !looksDynamicQuoted(top, singleQuoted) {
			return true
		}
	}
	return false
}

var bareVarRe = regexp.MustCompile(`^\$([A-Za-z_][A-Za-z0-9_]*)$`)

// scriptVars holds the shell variable assignments a single run: script
// makes, resolved just enough to recover the literal -run patterns it
// builds. It supports two shapes seen in this repository's workflows:
//
//   - a single-quoted single-line assignment holding a literal pattern
//     directly, e.g. admission='^TestFoo(A|B)$';
//   - a single-quoted multi-line assignment holding a whitespace-separated
//     list of names/fragments, e.g. tests='\nTestA\nTestB\n', which the
//     script later joins into "^(TestA|TestB)$" with tr/paste. Since that
//     join happens inside a command substitution this scanner cannot
//     evaluate literally, any later "-run \"$var\"" reference to an
//     unresolved variable falls back to the script's sole list variable;
//   - case-arm assignments holding a space-separated list of full test
//     names per arm, e.g. c) tests='TestA TestB' ;;. The union of every
//     arm's names becomes one combined block, so the same sole-block
//     fallback checks every listed name even though each arm runs alone.
type scriptVars struct {
	byName map[string]string
	blocks []string
	// exported holds the names assigned with an `export` prefix (or a
	// later bare `export NAME` line) in the extracted text. It is used
	// only to let a quoted heredoc body fall back to an outer value
	// that the outer shell exported to the child shell running the body.
	exported map[string]bool
}

// Go's regexp package (RE2) has no backreferences, so the single- and
// double-quoted single-line assignment forms need separate patterns instead
// of one pattern with a \1-style same-quote-close backreference. The anchored single-line, double-quoted and case-arm
// forms accept an optional `export` prefix (one or more spaces or tabs
// after `export`) exactly where a plain NAME=value assignment is
// accepted, e.g.
// `export NAME='value'`; group 1 captures that prefix (or is empty) so
// extractScriptVars can record the name in exported. A bare
// `export NAME` line (exportBareRe, also allowing several names on the
// line) records the name in exported with no value, so a plain
// assignment followed by a bare export line counts as exported.
// `env NAME=value cmd` is deliberately not handled here. The multi-line
// block pattern is unanchored, so it already matched starting at NAME
// after an `export` prefix; capturing the optional prefix there changes
// no name/body match, it only records the name as exported.
var (
	assignSingleQuoteRe = regexp.MustCompile(`(?m)^[ \t]*(export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)='([^'\n]*)'[ \t]*$`)
	assignDoubleQuoteRe = regexp.MustCompile(`(?m)^[ \t]*(export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)="([^"\n]*)"[ \t]*$`)
	assignBlockRe       = regexp.MustCompile(`(?s)(export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)='\n(.*?)\n[ \t]*'`)
	assignCaseArmRe     = regexp.MustCompile(`(?m)^[ \t]*\S+\)[ \t]*(export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)='([^'\n]*)'[ \t]*;;`)
	exportBareRe        = regexp.MustCompile(`(?m)^[ \t]*export[ \t]+([A-Za-z_][A-Za-z0-9_]*(?:[ \t]+[A-Za-z_][A-Za-z0-9_]*)*)[ \t]*$`)
)

var testNameTokenRe = regexp.MustCompile(`^(Test|Benchmark|Fuzz|Example)[A-Za-z0-9_]*$`)

// heredocDelimiter is one pending shell heredoc opener found on a line:
// the exact line that ends its body, whether leading tabs are
// stripped before comparing (the <<- form), and whether any part of
// the delimiter word was quoted or backslash-escaped (<<'WORD',
// <<"WORD", <<\WORD, <<E"O"F), which stops the outer shell expanding
// $-references in the body.
type heredocDelimiter struct {
	word      string
	stripTabs bool
	quoted    bool
}

// heredocBody is one closed heredoc: the opener line, the body lines
// (bodyStartLine up to but not including the delimiter line endLine),
// and the byte offsets of the body in the script. Unclosed openers
// produce no body (see scanHeredocBodies).
type heredocBody struct {
	openerLine    int
	bodyStartLine int
	endLine       int
	quoted        bool
	word          string
	startOffset   int
	endOffset     int
	openerOffset  int
}

// scanHeredocBodies returns the closed heredoc bodies in script, in
// closing order, together with script's lines. A heredoc whose
// delimiter line never appears produces no body: the scanner restores
// the lines it tentatively treated as a body (they are simply not
// blanked and not recorded), treating the opener as not a heredoc.
// Real bash would treat the rest of the script as heredoc data, but a
// misdetected opener (a `<<` inside a multi-line quoted argument or an
// arithmetic expansion, for example) that never closes would otherwise
// silently blank every later assignment in the step.
func scanHeredocBodies(script string) ([]heredocBody, []string) {
	lines := strings.Split(script, "\n")
	offsets := make([]int, len(lines))
	off := 0
	for i, line := range lines {
		offsets[i] = off
		off += len(line) + 1
	}
	type pendingHeredoc struct {
		delim         heredocDelimiter
		openerLine    int
		bodyStartLine int // -1 until the previous same-line heredoc closes
	}
	var pending []pendingHeredoc
	var bodies []heredocBody
	i := 0
	for {
		if i >= len(lines) {
			if len(pending) == 0 {
				break
			}
			// The first unclosed opener is not a heredoc: restore its
			// tentative body by rescanning from its first body line, so
			// a later genuine heredoc in those lines is still
			// recognised. Bodies closed before it stay recorded.
			// Openers that follow the dropped one on the same line are
			// re-queued (the first of them with its body starting where
			// the dropped opener's tentative body started, the rest
			// waiting for the previous one to close), so a genuine
			// opener later on that same line is not lost when the
			// rescan resumes on the next line. Each restore drops one
			// pending opener and rescans from strictly after its
			// opener line, and openers found during a rescan are on
			// later lines, so this terminates.
			dropped := pending[0]
			resume := dropped.bodyStartLine
			if resume < 0 {
				resume = dropped.openerLine + 1
			}
			var kept []pendingHeredoc
			for _, p := range pending[1:] {
				if p.openerLine == dropped.openerLine {
					kept = append(kept, p)
				}
			}
			if len(kept) > 0 {
				kept[0].bodyStartLine = resume
				for idx := 1; idx < len(kept); idx++ {
					kept[idx].bodyStartLine = -1
				}
			}
			pending = kept
			if resume <= 0 || resume >= len(lines) {
				break
			}
			i = resume
			continue
		}
		line := lines[i]
		if len(pending) > 0 {
			candidate := strings.TrimSuffix(line, "\r")
			if pending[0].delim.stripTabs {
				candidate = strings.TrimLeft(candidate, "\t")
			}
			if candidate == pending[0].delim.word {
				p := pending[0]
				bodies = append(bodies, heredocBody{
					openerLine:    p.openerLine,
					bodyStartLine: p.bodyStartLine,
					endLine:       i,
					quoted:        p.delim.quoted,
					word:          p.delim.word,
					startOffset:   offsets[p.bodyStartLine],
					endOffset:     offsets[i],
					openerOffset:  offsets[p.openerLine],
				})
				pending = pending[1:]
				if len(pending) > 0 && pending[0].bodyStartLine < 0 {
					pending[0].bodyStartLine = i + 1
				}
			}
			i++
			continue
		}
		for idx, opener := range heredocOpeners(line) {
			bodyStart := i + 1
			if idx > 0 {
				bodyStart = -1
			}
			pending = append(pending, pendingHeredoc{delim: opener, openerLine: i, bodyStartLine: bodyStart})
		}
		i++
	}
	return bodies, lines
}

// blankHeredocBodies returns a copy of lines with every closed
// heredoc's body lines and delimiter line blanked, preserving line
// positions.
func blankHeredocBodies(lines []string, bodies []heredocBody) []string {
	out := make([]string, len(lines))
	copy(out, lines)
	for _, b := range bodies {
		for l := b.bodyStartLine; l <= b.endLine && l < len(out); l++ {
			out[l] = ""
		}
	}
	return out
}

// stripHeredocBodies blanks the body lines (and delimiter lines) of every
// closed heredoc in script, preserving line positions. Lines inside a heredoc
// body are data fed to the command on the opening line, not commands the
// outer shell runs, so an assignment-shaped line there (for example a
// generated script containing an export assignment) must not be
// collected as a variable of the outer script. The opening line itself
// is kept, so assignments on it still count. A heredoc that never
// closes is restored (see scanHeredocBodies). Only variable collection
// uses this; -run pattern discovery is unchanged.
func stripHeredocBodies(script string) string {
	bodies, lines := scanHeredocBodies(script)
	if len(bodies) == 0 {
		return script
	}
	return strings.Join(blankHeredocBodies(lines, bodies), "\n")
}

// heredocBodyForOffset returns the closed heredoc body containing byte
// offset in script, or nil if offset is outside every heredoc body.
func heredocBodyForOffset(bodies []heredocBody, offset int) *heredocBody {
	for i := range bodies {
		if offset >= bodies[i].startOffset && offset < bodies[i].endOffset {
			return &bodies[i]
		}
	}
	return nil
}

// heredocOpeners returns the heredocs opened on one shell line, in order.
// It recognises <<WORD, <<'WORD', <<"WORD" and the <<- forms (with
// optional blanks between the operator and the word). A << inside single
// or double quotes, inside an arithmetic expansion or command such as
// $((1<<2)), in a comment, or as part of a <<< here-string does not open
// a heredoc. There is deliberately no separate $(( case (the (( case
// below already skips it when the first '(' is reached) and no <<< case
// (parsing a delimiter at the third '<' fails, as '<' is a word break,
// and scanning resumes past it); both were verified redundant.
func heredocOpeners(line string) []heredocDelimiter {
	var openers []heredocDelimiter
	inSingle := false
	inDouble := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch {
		case c == '\\':
			i++
		case c == '\'':
			inSingle = true
		case c == '"':
			inDouble = true
		case c == '#' && (i == 0 || strings.IndexByte(" \t;&|(", line[i-1]) >= 0):
			return openers
		case c == '(' && i+1 < len(line) && line[i+1] == '(':
			i = skipArithmetic(line, i)
		case c == '<' && i+1 < len(line) && line[i+1] == '<':
			opener, end, ok := parseHeredocDelimiter(line, i+2)
			if !ok {
				i++
				continue
			}
			openers = append(openers, opener)
			i = end - 1
		}
	}
	return openers
}

// skipArithmetic returns the index of the closing parenthesis matching
// the opening parenthesis at line[start], or the last index of line if
// the parentheses never balance.
func skipArithmetic(line string, start int) int {
	depth := 0
	for i := start; i < len(line); i++ {
		switch line[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(line) - 1
}

// parseHeredocDelimiter parses the delimiter word after << starting at
// pos: an optional - (the <<- form), optional blanks, then a shell word
// built from bare, single-quoted, double-quoted and backslash-escaped
// parts concatenated together, so <<E"O"F and <<\EOF both give the end
// word EOF (as bash's quote removal does) and any quoted or escaped
// part marks the delimiter quoted. A trailing '\r' ends the word, just
// as it is ignored on the delimiter line, so CRLF openers and end lines
// agree. It returns the opener and the index just past the delimiter.
func parseHeredocDelimiter(line string, pos int) (heredocDelimiter, int, bool) {
	stripTabs := false
	if pos < len(line) && line[pos] == '-' {
		stripTabs = true
		pos++
	}
	for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
		pos++
	}
	if pos >= len(line) {
		return heredocDelimiter{}, pos, false
	}
	var word strings.Builder
	quoted := false
parseWord:
	for pos < len(line) {
		ch := line[pos]
		if isHeredocWordBreak(ch) {
			break
		}
		switch ch {
		case '\'':
			quoted = true
			pos++
			start := pos
			for pos < len(line) && line[pos] != '\'' {
				pos++
			}
			if pos >= len(line) {
				return heredocDelimiter{}, pos, false
			}
			word.WriteString(line[start:pos])
			pos++
		case '"':
			quoted = true
			pos++
			closed := false
			for pos < len(line) {
				c := line[pos]
				if c == '"' {
					pos++
					closed = true
					break
				}
				if c == '\\' && pos+1 < len(line) {
					if n := line[pos+1]; n == '$' || n == '`' || n == '"' || n == '\\' {
						word.WriteByte(n)
						pos += 2
						continue
					}
				}
				word.WriteByte(c)
				pos++
			}
			if !closed {
				return heredocDelimiter{}, pos, false
			}
		case '\\':
			quoted = true
			if pos+1 >= len(line) {
				pos++
				break parseWord
			}
			if line[pos+1] == '\r' {
				pos++
				break parseWord
			}
			word.WriteByte(line[pos+1])
			pos += 2
		default:
			word.WriteByte(ch)
			pos++
		}
	}
	if word.Len() == 0 {
		return heredocDelimiter{}, pos, false
	}
	return heredocDelimiter{word: word.String(), stripTabs: stripTabs, quoted: quoted}, pos, true
}

func isHeredocWordBreak(ch byte) bool {
	switch ch {
	case ' ', '\t', '\r', ';', '&', '|', '<', '>', '(', ')':
		return true
	}
	return false
}

func extractScriptVars(script string) scriptVars {
	script = stripHeredocBodies(script)
	// A trailing carriage return per line (CRLF script) would keep the
	// anchored assignment patterns from matching; heredoc stripping
	// above already handled it for opener and delimiter lines.
	script = strings.TrimSuffix(strings.ReplaceAll(script, "\r\n", "\n"), "\r")
	sv := scriptVars{byName: map[string]string{}, exported: map[string]bool{}}
	for _, m := range assignSingleQuoteRe.FindAllStringSubmatch(script, -1) {
		if m[1] != "" {
			sv.exported[m[2]] = true
		}
		sv.byName[m[2]] = m[3]
	}
	for _, m := range assignDoubleQuoteRe.FindAllStringSubmatch(script, -1) {
		if m[1] != "" {
			sv.exported[m[2]] = true
		}
		sv.byName[m[2]] = m[3]
	}
	for _, m := range exportBareRe.FindAllStringSubmatch(script, -1) {
		for _, name := range strings.Fields(m[1]) {
			sv.exported[name] = true
		}
	}
	for _, m := range assignBlockRe.FindAllStringSubmatch(script, -1) {
		name, body := m[2], m[3]
		var tokens []string
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			tokens = append(tokens, line)
		}
		if len(tokens) == 0 {
			continue
		}
		resolved := "^(" + strings.Join(tokens, "|") + ")$"
		if m[1] != "" {
			sv.exported[name] = true
		}
		sv.byName[name] = resolved
		sv.blocks = append(sv.blocks, resolved)
	}
	var armTokens []string
	seenArm := map[string]bool{}
	for _, m := range assignCaseArmRe.FindAllStringSubmatch(script, -1) {
		tokens := strings.Fields(m[3])
		valid := len(tokens) > 0
		for _, token := range tokens {
			if !testNameTokenRe.MatchString(token) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		if m[1] != "" {
			sv.exported[m[2]] = true
		}
		for _, token := range tokens {
			if !seenArm[token] {
				seenArm[token] = true
				armTokens = append(armTokens, token)
			}
		}
	}
	if len(armTokens) > 0 {
		sv.blocks = append(sv.blocks, "^("+strings.Join(armTokens, "|")+")$")
	}
	return sv
}

func resolvePatternVar(name string, sv scriptVars) (string, bool) {
	if v, ok := sv.byName[name]; ok && hasNonDynamicFirstLevel(v) {
		return v, true
	}
	if len(sv.blocks) == 1 {
		return sv.blocks[0], true
	}
	return "", false
}

// resolveContent turns one raw -run/--run argument into a checkable regexp
// pattern, or reports why it cannot be checked statically.
func resolveContent(raw string, sv scriptVars) (pattern string, skip bool, reason string) {
	return resolveContentQuoted(raw, sv, false)
}

// resolveContentQuoted is resolveContent for a -run argument whose shell
// quoting is known. A single-quoted argument is not shell-expanded, so
// its "$name" parts are literal (see looksDynamicQuoted) and a lone
// "$name" is not resolved from the script's variables.
func resolveContentQuoted(raw string, sv scriptVars, singleQuoted bool) (pattern string, skip bool, reason string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "^$" {
		return "", true, "intentional no-op pattern"
	}
	if !hasNonDynamicFirstLevelQuoted(raw, singleQuoted) {
		return "", true, "dynamic value (GitHub Actions expression or shell substitution): " + raw
	}
	if !singleQuoted {
		if m := bareVarRe.FindStringSubmatch(raw); m != nil {
			resolved, ok := resolvePatternVar(m[1], sv)
			if !ok {
				return "", true, "unresolved shell variable: " + raw
			}
			return resolveContent(resolved, sv)
		}
	}
	return raw, false, ""
}

var (
	runSingleQuotedRe = regexp.MustCompile(`-{1,2}run\s+'([^']*)'`)
	runDoubleQuotedRe = regexp.MustCompile(`-{1,2}run\s+"([^"]*)"`)
)

// stripDocLines blanks out lines that quote a shell command inside
// backticks for a step-summary message (for example an `echo` line building
// Markdown). Those lines can contain an illustrative "-run '...'" example
// that was never passed to go test, so they must not be scanned as a real
// invocation.
func stripDocLines(script string) string {
	lines := strings.Split(script, "\n")
	for i, line := range lines {
		if strings.Contains(line, "`") {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

// findRunPatterns returns the raw (unresolved) quoted arguments that follow
// -run or --run in a shell script.
func findRunPatterns(script string) []string {
	var out []string
	for _, m := range runSingleQuotedRe.FindAllStringSubmatch(script, -1) {
		out = append(out, m[1])
	}
	for _, m := range runDoubleQuotedRe.FindAllStringSubmatch(script, -1) {
		out = append(out, m[1])
	}
	return out
}

type runPatternRef struct {
	raw  string
	pkgs []string
	// singleQuoted reports whether the shell treats the -run argument
	// as single-quoted, where it does not expand "$name". An argument
	// in single quotes inside an open double-quoted region is expanded
	// by the outer shell and reports false here (see
	// findRunPatternRefsWithWorkDir).
	singleQuoted bool
	// offset is the byte offset of the -run argument's content in the
	// script, used to tell whether the reference lies inside a heredoc
	// body (and, for a quoted heredoc, to scope resolution to that body).
	offset int
}

// resolveRefContent resolves one -run reference in script, scoping
// variables by whether the reference lies inside a heredoc body:
//
//   - Outside every heredoc body: the outer script's variables, as
//     before (sv).
//   - Inside a quoted heredoc body (<<'WORD', <<"WORD", <<\WORD, with
//     or without '-'): the outer shell does not expand $-references in
//     that body, so the body is a script of its own. Variables resolve
//     from assignments inside that same body, in order (only
//     assignments before the reference). svBody is built only from the
//     body's own text, so an outer sole block can never leak in through
//     it and never serves as the sole-block fallback; the body's own
//     sole block may still serve as that fallback. If the body does not
//     assign the referenced bare variable before the reference, the
//     outer value is used only when the outer script exported that name
//     before the opener line (a child shell running the body inherits
//     exported variables); otherwise the reference stays unresolved.
//     A literal pattern in the body needs no variable and is still
//     checked.
//   - Inside an unquoted heredoc body (<<WORD): the outer shell expands
//     $-references when it writes the body, so variables resolve from
//     the outer script's assignments made before the heredoc (the
//     stripped script up to the opener line, which excludes every
//     heredoc body), keeping the sole-block fallback.
func resolveRefContent(raw string, ref runPatternRef, script string, bodies []heredocBody, strippedLines []string, sv scriptVars) (pattern string, skip bool, reason string) {
	body := heredocBodyForOffset(bodies, ref.offset)
	if body == nil {
		return resolveContentQuoted(raw, sv, ref.singleQuoted)
	}
	if body.quoted {
		rel := ref.offset - body.startOffset
		if rel < 0 {
			rel = 0
		}
		if maxRel := body.endOffset - body.startOffset; rel > maxRel {
			rel = maxRel
		}
		svBody := extractScriptVars(script[body.startOffset : body.startOffset+rel])
		if !ref.singleQuoted {
			if m := bareVarRe.FindStringSubmatch(strings.TrimSpace(raw)); m != nil {
				name := m[1]
				if _, assigned := svBody.byName[name]; !assigned {
					svOuter := extractScriptVars(strings.Join(strippedLines[:body.openerLine], "\n"))
					if svOuter.exported[name] {
						if v, ok := svOuter.byName[name]; ok {
							svBody.byName[name] = v
						} else if len(svOuter.blocks) == 1 {
							// Case-arm assignments record no byName
							// entry; their combined sole block is
							// the outer value for the name.
							svBody.byName[name] = svOuter.blocks[0]
						}
					}
				}
			}
		}
		return resolveContentQuoted(raw, svBody, ref.singleQuoted)
	}
	svOuter := extractScriptVars(strings.Join(strippedLines[:body.openerLine], "\n"))
	return resolveContentQuoted(raw, svOuter, ref.singleQuoted)
}

// rootTestCommandRe matches "go test" aimed at the root package. Flags, flag
// values, and quoted tag lists may sit between "test" and the "." package, as in
// `go test -tags gts_parsercorephase0 . -run ...`.
var rootTestCommandRe = regexp.MustCompile(`\bgo\s+test\s+(?:-\S+\s+|'[^']*'\s+|"[^"]*"\s+|[^-.\s]\S*\s+)*\.\s+`)

var (
	goTestWordRe   = regexp.MustCompile(`\bgo\s+test\b`)
	standaloneCdRe = regexp.MustCompile(`^[ \t]*cd\s+([^\s;&|"']+)[ \t]*$`)
	inlineCdRe     = regexp.MustCompile(`\bcd\s+([^\s;&|"']+)`)
)

// goTestValueFlags lists `go test` flags that consume the following shell word
// when written without an `=` separator.
var goTestValueFlags = map[string]bool{
	"-run": true, "--run": true,
	"-bench": true, "--bench": true,
	"-fuzz": true, "--fuzz": true,
	"-fuzztime": true, "--fuzztime": true,
	"-fuzzminimizetime": true, "--fuzzminimizetime": true,
	"-count": true, "--count": true,
	"-timeout": true, "--timeout": true,
	"-p": true, "-parallel": true, "--parallel": true,
	"-tags": true, "--tags": true,
	"-cpu": true, "--cpu": true,
	"-benchtime": true, "--benchtime": true,
	"-list": true, "--list": true,
	"-skip": true, "--skip": true,
	"-coverprofile": true, "-covermode": true, "-coverpkg": true,
	"-cpuprofile": true, "-memprofile": true, "-blockprofile": true,
	"-mutexprofile": true, "-trace": true, "-outputdir": true,
	"-exec": true, "-gcflags": true, "-ldflags": true, "-asmflags": true,
	"-mod": true, "-modfile": true, "-o": true, "-shuffle": true,
	"-vet": true, "-C": true,
}

func normalizeWorkDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == "." || dir == "./" {
		return "."
	}
	dir = strings.ReplaceAll(dir, "\\", "/")
	clean := path.Clean(dir)
	if clean == "" || clean == "." {
		return "."
	}
	return strings.TrimPrefix(clean, "./")
}

func applyCdTarget(curDir, target string) string {
	target = strings.TrimSpace(target)
	if target == "" || looksDynamic(target) || strings.HasPrefix(target, "$") {
		return curDir
	}
	target = strings.ReplaceAll(target, "\\", "/")
	if target == "/workspace" || target == "/workspace/" {
		return "."
	}
	if strings.HasPrefix(target, "/workspace/") {
		return normalizeWorkDir(strings.TrimPrefix(target, "/workspace/"))
	}
	if strings.HasPrefix(target, "/") {
		return curDir
	}
	return normalizeWorkDir(path.Join(normalizeWorkDir(curDir), target))
}

func workingDirBeforeOffset(script string, offset int, initialDir string) string {
	dir := normalizeWorkDir(initialDir)
	for _, line := range strings.Split(script[:offset], "\n") {
		if m := standaloneCdRe.FindStringSubmatch(line); m != nil {
			dir = applyCdTarget(dir, m[1])
		}
	}
	return dir
}

// logicalCommandSpan returns the [start, end) byte span of the backslash-
// continued logical shell line containing offset.
func logicalCommandSpan(script string, offset int) (int, int) {
	start := strings.LastIndexByte(script[:offset], '\n') + 1
	for start > 0 {
		prevEnd := start - 1
		prevStart := strings.LastIndexByte(script[:prevEnd], '\n') + 1
		if !strings.HasSuffix(strings.TrimSpace(script[prevStart:prevEnd]), "\\") {
			break
		}
		start = prevStart
	}
	end := offset
	for {
		nl := strings.IndexByte(script[end:], '\n')
		var lineEnd int
		if nl < 0 {
			lineEnd = len(script)
		} else {
			lineEnd = end + nl
		}
		if nl < 0 || !strings.HasSuffix(strings.TrimSpace(script[end:lineEnd]), "\\") {
			end = lineEnd
			break
		}
		end = lineEnd + 1
	}
	return start, end
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// skipShellWord advances past optional horizontal whitespace and one shell word
// (such as a redirection target like `1`, `/tmp/out.log`, `$(mktemp)`, or `"hi"`),
// returning the index of the last consumed byte so the caller's loop increment
// moves to the next byte.
func skipShellWord(cmd string, i int) int {
	for i < len(cmd) && (cmd[i] == ' ' || cmd[i] == '\t') {
		i++
	}
	var quote byte
	cmdSubstDepth := 0
	for i < len(cmd) {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else if quote == '"' && c == '\\' && i+1 < len(cmd) {
				i++
			}
			i++
			continue
		}
		if c == '\\' && i+1 < len(cmd) {
			i += 2
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			i++
			continue
		}
		if c == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
			cmdSubstDepth++
			i += 2
			continue
		}
		if cmdSubstDepth > 0 {
			if c == '(' {
				cmdSubstDepth++
			} else if c == ')' {
				cmdSubstDepth--
			}
			i++
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '|' || c == ';' || c == '&' || c == '>' || c == '<' || c == ')' {
			break
		}
		i++
	}
	return i - 1
}

// shellTokens splits a single `go test` command segment into words, honoring
// single/double quotes, backslash line continuations, `$(...)` command
// substitutions, and shell redirections (such as `2>&1`, `>out.log`,
// `>$(mktemp)`, `>>out.log`, `<in`, `<<<str`, `&>all.log`), and stopping at
// shell command separators (`|`, `;`, `&&`, `||`, `&`, `)`).
func shellTokens(cmd string) []string {
	var tokens []string
	var cur strings.Builder
	inToken := false
	hasQuote := false
	cmdSubstDepth := 0
	var quote byte
	flush := func() {
		if inToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inToken = false
			hasQuote = false
		}
	}
	discard := func() {
		cur.Reset()
		inToken = false
		hasQuote = false
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			if quote == '"' && c == '\\' && i+1 < len(cmd) {
				if cmd[i+1] == '\n' {
					i++
					continue
				}
				if cmd[i+1] == '\r' && i+2 < len(cmd) && cmd[i+2] == '\n' {
					i += 2
					continue
				}
				i++
				cur.WriteByte(cmd[i])
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
			cmdSubstDepth++
			inToken = true
			cur.WriteString("$(")
			i++
			continue
		}
		if cmdSubstDepth > 0 {
			if c == '\\' && i+1 < len(cmd) {
				inToken = true
				cur.WriteByte(c)
				i++
				cur.WriteByte(cmd[i])
				continue
			}
			if c == '(' {
				cmdSubstDepth++
			} else if c == ')' {
				cmdSubstDepth--
			} else if c == '\'' || c == '"' {
				quote = c
				hasQuote = true
			}
			inToken = true
			cur.WriteByte(c)
			continue
		}
		switch c {
		case '\\':
			if i+1 < len(cmd) && cmd[i+1] == '\n' {
				i++
				continue
			}
			if i+2 < len(cmd) && cmd[i+1] == '\r' && cmd[i+2] == '\n' {
				i += 2
				continue
			}
			if i+1 < len(cmd) {
				i++
				inToken = true
				cur.WriteByte(cmd[i])
			}
		case '\'', '"':
			quote = c
			inToken = true
			hasQuote = true
		case ' ', '\t', '\r', '\n':
			flush()
		case '|', ';', ')':
			flush()
			return tokens
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '>' {
				// `&>` or `&>>` stdout+stderr redirection: skip operator + target word.
				flush()
				i += 2
				if i < len(cmd) && cmd[i] == '>' {
					i++
				}
				i = skipShellWord(cmd, i)
				continue
			}
			flush()
			return tokens
		case '>', '<':
			// An unquoted all-digit token immediately before `>` or `<` is a
			// file descriptor prefix (e.g. `2>&1`, `1>&2`, `2>err.log`), not a
			// positional command argument.
			if inToken && !hasQuote && isASCIIDigits(cur.String()) {
				discard()
			} else {
				flush()
			}
			j := i + 1
			if c == '>' {
				if j < len(cmd) && (cmd[j] == '>' || cmd[j] == '&' || cmd[j] == '|') {
					j++
				}
			} else {
				if j < len(cmd) && (cmd[j] == '&' || cmd[j] == '>') {
					j++
				} else if j < len(cmd) && cmd[j] == '<' {
					j++
					if j < len(cmd) && (cmd[j] == '<' || cmd[j] == '-') {
						j++
					}
				}
			}
			i = skipShellWord(cmd, j)
		default:
			inToken = true
			cur.WriteByte(c)
		}
	}
	flush()
	return tokens
}

// extractGoTestPackages returns the normalized local package directories
// targeted by the `go test` invocation owning the -run flag at relRunOffset
// within logicalLine, or nil if the invocation is not a direct `go test` call
// or uses wildcards / dynamic package expressions.
func extractGoTestPackages(logicalLine string, relRunOffset int, baseWorkDir string) []string {
	prefix := logicalLine[:relRunOffset]
	matches := goTestWordRe.FindAllStringIndex(prefix, -1)
	if len(matches) == 0 {
		return nil
	}
	last := matches[len(matches)-1]
	between := strings.ReplaceAll(prefix[last[1]:], "\\\r\n", " ")
	between = strings.ReplaceAll(between, "\\\n", " ")
	// Ensure no shell separator splits `go test` from `-run`.
	if strings.ContainsAny(between, ";|\n") || strings.Contains(between, "&&") || strings.Contains(between, "||") {
		return nil
	}

	// Track any inline `cd <dir>` in the same logical line before `go test`
	// (such as `-- "cd /workspace/cgo_harness && go test ..."`).
	workDir := normalizeWorkDir(baseWorkDir)
	for _, m := range inlineCdRe.FindAllStringSubmatch(prefix[:last[0]], -1) {
		workDir = applyCdTarget(workDir, m[1])
	}

	// Trim an enclosing outer double quote when the whole command was passed as
	// one quoted string (e.g. `run_parity_in_docker.sh -- "cd ... && go test ... ."`).
	rest := logicalLine[last[1]:]
	if strings.Count(prefix[:last[0]], `"`)%2 == 1 {
		if endQuote := findUnescapedDoubleQuote(rest); endQuote >= 0 {
			rest = rest[:endQuote]
		}
	}

	tokens := shellTokens(rest)
	var positional []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--" {
			break
		}
		if strings.HasPrefix(tok, "-") {
			if strings.Contains(tok, "=") {
				continue
			}
			if goTestValueFlags[tok] && i+1 < len(tokens) {
				i++
			}
			continue
		}
		positional = append(positional, tok)
	}

	if len(positional) == 0 {
		return []string{workDir}
	}

	seen := make(map[string]bool, len(positional))
	var pkgs []string
	for _, arg := range positional {
		if arg == "" || strings.Contains(arg, "$") || strings.Contains(arg, "...") || strings.ContainsAny(arg, "*?") {
			return nil
		}
		if arg != "." && arg != "./" && !strings.HasPrefix(arg, "./") {
			return nil
		}
		resolved := normalizeWorkDir(path.Join(workDir, strings.TrimSuffix(arg, "/")))
		if !seen[resolved] {
			seen[resolved] = true
			pkgs = append(pkgs, resolved)
		}
	}
	sort.Strings(pkgs)
	return pkgs
}

func findUnescapedDoubleQuote(s string) int {
	inSingle := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if c == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if c == '\'' {
			inSingle = true
			continue
		}
		if c == '"' {
			return i
		}
	}
	return -1
}

// shellEnclosingQuote returns the shell quote ('\” or '"') enclosing
// byte offset upto in s[start:upto], or 0 if upto is outside any quote.
// It scans from start tracking single-quoted, double-quoted, and
// command-substitution ($( ... )) contexts: a backslash escapes the
// next byte outside single quotes (so \" inside double quotes does not
// close them, and a backslash-newline line continuation is skipped),
// single quotes have no escapes, and a command substitution starts a
// fresh quoting context that resumes the enclosing one at its closing
// ')'.
func shellEnclosingQuote(s string, start, upto int) byte {
	if start < 0 {
		start = 0
	}
	if upto > len(s) {
		upto = len(s)
	}
	if upto < start {
		return 0
	}
	type frame struct {
		quote byte
		subst bool
		depth int
	}
	stack := []frame{{}}
	for i := start; i < upto; i++ {
		f := &stack[len(stack)-1]
		c := s[i]
		if f.quote == '\'' {
			if c == '\'' {
				f.quote = 0
			}
			continue
		}
		if f.quote == '"' {
			if c == '\\' && i+1 < upto {
				i++
				continue
			}
			if c == '"' {
				f.quote = 0
				continue
			}
			if c == '$' && i+1 < upto && s[i+1] == '(' {
				stack = append(stack, frame{subst: true, depth: 1})
				i++
			}
			continue
		}
		if c == '\\' && i+1 < upto {
			i++
			continue
		}
		if c == '\'' || c == '"' {
			f.quote = c
			continue
		}
		if c == '$' && i+1 < upto && s[i+1] == '(' {
			stack = append(stack, frame{subst: true, depth: 1})
			i++
			continue
		}
		if f.subst {
			if c == '(' {
				f.depth++
			} else if c == ')' {
				f.depth--
				if f.depth == 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	return stack[len(stack)-1].quote
}

func findRunPatternRefsWithWorkDir(script, stepWorkDir string) []runPatternRef {
	var refs []runPatternRef
	for _, quoting := range []struct {
		re           *regexp.Regexp
		singleQuoted bool
	}{
		{re: runSingleQuotedRe, singleQuoted: true},
		{re: runDoubleQuotedRe, singleQuoted: false},
	} {
		for _, m := range quoting.re.FindAllStringSubmatchIndex(script, -1) {
			start, end := logicalCommandSpan(script, m[0])
			baseDir := workingDirBeforeOffset(script, start, stepWorkDir)
			pkgs := extractGoTestPackages(script[start:end], m[0]-start, baseDir)
			// Decide quoting from the shell quote state at the opening
			// quote, scanning from the start of the logical command
			// (which honours backslash line continuations). A '-run'
			// argument whose single quotes sit inside an open
			// double-quoted region -- ci.yml's
			// `-- "cd ... go test . -run '$pattern' ..."` -- is expanded
			// by the outer shell, so it is double-quoted, not literal.
			// The reverse override deliberately does not exist: a
			// double-quoted argument inside single quotes, as in
			// `bash -c 'go test . -run "$P"'`, `sh -c '... "$P"'` or
			// `eval '... "$P"'`, is text for an inner shell, and that
			// inner shell expands "$name" just as this shell would, so
			// it stays double-quoted (dynamic, or resolved from this
			// script's variables) instead of being misreported as the
			// literal name "P". A literal name there (`-run
			// "^TestGhost$"`) is still checked, because only a "$name"
			// expansion counts as dynamic. A top-level single-quoted
			// argument (state outside any quote) stays single-quoted.
			singleQuoted := quoting.singleQuoted
			if opening := m[2] - 1; opening >= start && opening < len(script) {
				if shellEnclosingQuote(script, start, opening) == '"' {
					singleQuoted = false
				}
			}
			refs = append(refs, runPatternRef{
				raw:          script[m[2]:m[3]],
				pkgs:         pkgs,
				singleQuoted: singleQuoted,
				offset:       m[2],
			})
		}
	}
	return refs
}

// finding describes one -run/--run reference this checker could not match
// to a real, defined test/benchmark/fuzz/example.
type finding struct {
	File    string
	Job     string
	Step    int
	Pattern string
	Name    string
	Package string
	Reason  string
}

func (f finding) String() string {
	pkgSuffix := ""
	if f.Package != "" {
		pkgSuffix = fmt.Sprintf(" (package %q)", f.Package)
	}
	if f.Reason != "" {
		return fmt.Sprintf("%s: job %q step %d: -run %q%s: %s", f.File, f.Job, f.Step, f.Pattern, pkgSuffix, f.Reason)
	}
	return fmt.Sprintf("%s: job %q step %d: -run %q%s references undefined test/benchmark/fuzz/example %q", f.File, f.Job, f.Step, f.Pattern, pkgSuffix, f.Name)
}

func hasPrefixMatch(sorted []string, prefix string) bool {
	if prefix == "" {
		return len(sorted) > 0
	}
	i := sort.SearchStrings(sorted, prefix)
	return i < len(sorted) && strings.HasPrefix(sorted[i], prefix)
}

// auditWorkflowFile checks every -run/--run reference in path's job steps
// against defined (and, for prefix alternatives, sortedNames). It returns
// the stale references found and the number of patterns it was able to
// check.
func auditWorkflowFile(path string, data []byte, defined map[string]bool, sortedNames []string) ([]finding, int, error) {
	return auditWorkflowFileByPackage(path, data, defined, sortedNames, nil)
}

func auditWorkflowFileScoped(path string, data []byte, defined map[string]bool, sortedNames []string, rootNames map[string]bool) ([]finding, int, error) {
	var byPackage map[string]map[string]bool
	if rootNames != nil {
		byPackage = map[string]map[string]bool{".": rootNames}
	}
	return auditWorkflowFileByPackage(path, data, defined, sortedNames, byPackage)
}

func scopedNamesForPackages(byPackage map[string]map[string]bool, pkgs []string) (map[string]bool, []string) {
	if len(pkgs) == 1 {
		scoped := byPackage[pkgs[0]]
		if scoped == nil {
			return map[string]bool{}, nil
		}
		return scoped, sortedKeys(scoped)
	}
	merged := make(map[string]bool)
	for _, pkg := range pkgs {
		for name := range byPackage[pkg] {
			merged[name] = true
		}
	}
	return merged, sortedKeys(merged)
}

func auditWorkflowFileByPackage(path string, data []byte, defined map[string]bool, sortedNames []string, byPackage map[string]map[string]bool) ([]finding, int, error) {
	findings, checked, _, err := auditWorkflowFileByPackageWithRefs(path, data, defined, sortedNames, byPackage)
	return findings, checked, err
}

func auditWorkflowFileByPackageWithRefs(path string, data []byte, defined map[string]bool, sortedNames []string, byPackage map[string]map[string]bool) ([]finding, int, int, error) {
	type runDefaults struct {
		Run struct {
			WorkingDirectory string `yaml:"working-directory"`
		} `yaml:"run"`
	}
	type runStep struct {
		Run              string `yaml:"run"`
		WorkingDirectory string `yaml:"working-directory"`
	}
	type runJob struct {
		Defaults runDefaults `yaml:"defaults"`
		Steps    []runStep   `yaml:"steps"`
	}
	var wf struct {
		Defaults runDefaults       `yaml:"defaults"`
		Jobs     map[string]runJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		return nil, 0, 0, fmt.Errorf("%s: %w", path, err)
	}
	if wf.Jobs == nil {
		return nil, 0, 0, fmt.Errorf("%s: %w", path, errNoJobs)
	}

	jobNames := make([]string, 0, len(wf.Jobs))
	for name := range wf.Jobs {
		jobNames = append(jobNames, name)
	}
	sort.Strings(jobNames)

	var findings []finding
	checked := 0
	refsFound := 0
	for _, jobName := range jobNames {
		j := wf.Jobs[jobName]
		jobDir := wf.Defaults.Run.WorkingDirectory
		if strings.TrimSpace(j.Defaults.Run.WorkingDirectory) != "" {
			jobDir = j.Defaults.Run.WorkingDirectory
		}
		for stepIdx, step := range j.Steps {
			if strings.TrimSpace(step.Run) == "" {
				continue
			}
			stepDir := jobDir
			if strings.TrimSpace(step.WorkingDirectory) != "" {
				stepDir = step.WorkingDirectory
			}
			script := stripDocLines(step.Run)
			sv := extractScriptVars(script)
			heredocBodies, scriptLines := scanHeredocBodies(script)
			strippedLines := blankHeredocBodies(scriptLines, heredocBodies)
			for _, ref := range findRunPatternRefsWithWorkDir(script, stepDir) {
				refsFound++
				raw := ref.raw
				names := defined
				sorted := sortedNames
				pkgLabel := ""
				if byPackage != nil && len(ref.pkgs) > 0 {
					names, sorted = scopedNamesForPackages(byPackage, ref.pkgs)
					pkgLabel = strings.Join(ref.pkgs, ", ")
				}
				pattern, skip, _ := resolveRefContent(raw, ref, script, heredocBodies, strippedLines, sv)
				if skip {
					continue
				}
				// Split on top-level '|' first, then take the first level of
				// each alternative: a top-level alternative (for example the
				// TestGhost in "^TestReal/x$|^TestGhost$") has its own levels
				// and must be checked separately, and a dynamic alternative
				// must not hide a stale name in another. A '/' inside [] or
				// () is not a level separator, so a pattern such as
				// "^(TestReal/${lang}|TestReal)$" has the whole pattern as its
				// only first level and is skipped as dynamic below (or in
				// resolveContent), never parsed as a truncated regexp.
				checkedAny := false
				for _, top := range firstLevelAlternatives(pattern) {
					if top == "" || top == "^$" || looksDynamicQuoted(top, ref.singleQuoted) {
						continue
					}
					alts, err := expandPattern(top)
					if err != nil {
						findings = append(findings, finding{
							File: path, Job: jobName, Step: stepIdx, Pattern: raw, Package: pkgLabel,
							Reason: "invalid regexp: " + err.Error(),
						})
						continue
					}
					checkedAny = true
					for _, a := range alts {
						switch a.kind {
						case altUnknown:
							continue
						case altNeverMatch:
							findings = append(findings, finding{
								File: path, Job: jobName, Step: stepIdx, Pattern: raw, Name: a.text, Package: pkgLabel,
								Reason: fmt.Sprintf("alternative %q can never match a top-level test", a.text),
							})
						case altExact:
							if a.text != "" && !names[a.text] {
								findings = append(findings, finding{
									File: path, Job: jobName, Step: stepIdx, Pattern: raw, Name: a.text, Package: pkgLabel,
								})
							}
						case altPrefix:
							if !hasPrefixMatch(sorted, a.text) {
								findings = append(findings, finding{
									File: path, Job: jobName, Step: stepIdx, Pattern: raw, Name: a.text, Package: pkgLabel,
									Reason: fmt.Sprintf("prefix %q matches no defined test/benchmark/fuzz/example", a.text),
								})
							}
						}
					}
				}
				if checkedAny {
					checked++
				}
			}
		}
	}
	return findings, checked, refsFound, nil
}

var funcDeclRe = regexp.MustCompile(`^func\s+((?:Test|Benchmark|Fuzz|Example)[A-Za-z0-9_]*)\s*\(`)

// collectDefinedFuncNames scans every *_test.go file under root for
// top-level Test/Benchmark/Fuzz/Example function declarations. It is a
// plain text scan, not a build, so a name is found regardless of the
// file's build tags or containing Go module.
func collectDefinedFuncNames(root string) (map[string]bool, error) {
	byPackage, err := collectDefinedFuncNamesByPackage(root)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool)
	for _, scoped := range byPackage {
		for name := range scoped {
			names[name] = true
		}
	}
	return names, nil
}

func collectDefinedFuncNamesByPackage(root string) (map[string]map[string]bool, error) {
	byPackage := make(map[string]map[string]bool)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		pkg, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg = filepath.ToSlash(pkg)
		if byPackage[pkg] == nil {
			byPackage[pkg] = make(map[string]bool)
		}
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimLeft(line, " \t")
			if !strings.HasPrefix(trimmed, "func ") {
				continue
			}
			if m := funcDeclRe.FindStringSubmatch(trimmed); m != nil {
				byPackage[pkg][m[1]] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return byPackage, nil
}

func sortedKeys(names map[string]bool) []string {
	keys := make([]string, 0, len(names))
	for name := range names {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	return keys
}

// runStaleRunNamesCheck is the entry point wired into cmd/citestplan's
// -stale-run-names mode.
func runStaleRunNamesCheck(workflowGlob, repoRoot string, out io.Writer) error {
	paths, err := filepath.Glob(workflowGlob)
	if err != nil {
		return fmt.Errorf("glob workflows %q: %w", workflowGlob, err)
	}
	if len(paths) == 0 {
		return fmt.Errorf("no workflow files matched %q", workflowGlob)
	}
	sort.Strings(paths)

	byPackage, err := collectDefinedFuncNamesByPackage(repoRoot)
	if err != nil {
		return fmt.Errorf("scan test definitions under %q: %w", repoRoot, err)
	}
	defined := make(map[string]bool)
	for _, names := range byPackage {
		for name := range names {
			defined[name] = true
		}
	}
	if len(defined) == 0 {
		return fmt.Errorf("found no Test/Benchmark/Fuzz/Example definitions under %q", repoRoot)
	}
	sortedNames := make([]string, 0, len(defined))
	for n := range defined {
		sortedNames = append(sortedNames, n)
	}
	sort.Strings(sortedNames)

	var allFindings []finding
	checked := 0
	refsFound := 0
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		findings, n, refs, err := auditWorkflowFileByPackageWithRefs(p, data, defined, sortedNames, byPackage)
		if err != nil {
			return err
		}
		allFindings = append(allFindings, findings...)
		checked += n
		refsFound += refs
	}

	if len(allFindings) > 0 {
		for _, f := range allFindings {
			fmt.Fprintln(out, f.String())
		}
		return fmt.Errorf("%d -run/--run reference(s) name a test, benchmark, fuzz target, or example that does not exist", len(allFindings))
	}

	// A gate that compares nothing must fail: if every pattern was
	// skipped as dynamic or unresolved, reporting success would let a
	// change that blinds this audit pass silently. When the workflows
	// contain no -run/--run pattern at all there was nothing to skip,
	// so that case gets its own text.
	if checked == 0 {
		fmt.Fprintf(out, "Checked 0 -run/--run pattern(s) across %d workflow file(s) against %d defined Test/Benchmark/Fuzz/Example function(s); no pattern could be checked.\n",
			len(paths), len(defined))
		if refsFound == 0 {
			return fmt.Errorf("found no -run/--run pattern in %d workflow file(s), so the audit compared nothing and cannot pass", len(paths))
		}
		return fmt.Errorf("checked 0 -run/--run pattern(s) across %d workflow file(s): every pattern was skipped as dynamic or unresolved, so the audit compared nothing and cannot pass", len(paths))
	}

	fmt.Fprintf(out, "Checked %d -run/--run pattern(s) across %d workflow file(s) against %d defined Test/Benchmark/Fuzz/Example function(s); no stale references found.\n",
		checked, len(paths), len(defined))
	return nil
}

var errNoJobs = errors.New("workflow has no jobs")
