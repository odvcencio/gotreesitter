package grep

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/odvcencio/gotreesitter"
)

// Result represents a single structural match of a pattern against source code.
//
// Results returned by Match, MatchSexp, CompiledPattern.Match and the
// query pipeline share ownership of the parsed source tree that backs
// their capture nodes. Those nodes stay valid until ReleaseResults (or
// QueryResult.Release) is called on the result set; see ReleaseResults.
type Result struct {
	// StartByte is the byte offset where the overall match begins. For a
	// code pattern with a validated rewrite target this is the target's
	// start; the target may end at the pattern's last component when the
	// snippet is a prefix of a larger matched construct (e.g. a Go
	// signature before its body). A code-pattern result with no validated
	// target spans the whole matched root node instead.
	StartByte uint32

	// EndByte is the byte offset where the overall match ends (exclusive).
	EndByte uint32

	// Captures maps user-facing metavariable names (e.g., "NAME", "PARAMS")
	// to the captured node information. If a metavariable occurs more than
	// once in a pattern, only the last occurrence's capture is kept, while
	// the overall match span covers all occurrences.
	Captures map[string]Capture

	// treeOwner is the shared owner of the backing tree for every result
	// produced by one execution. Nil for results built by hand.
	treeOwner *resultTreeOwner

	// Validated structural rewrite target from the compiler's private
	// boundary captures (A13-02). hasTarget is false for raw S-expression
	// patterns and for ambiguous or missing targets; rewrite consumers
	// must skip such results instead of expanding to an arbitrary node.
	targetStartByte uint32
	targetEndByte   uint32
	hasTarget       bool
}

// targetBounds returns the validated structural rewrite target recorded
// for this result, and whether one was recorded. It is the shared
// representation both replacement paths consume: results without a
// target (raw S-expression matches, ambiguous or missing boundaries)
// report ok == false.
func (r Result) targetBounds() (start, end uint32, ok bool) {
	return r.targetStartByte, r.targetEndByte, r.hasTarget
}

// resultTreeOwner owns the parsed tree backing a set of Results. Every
// result from one execution shares a single owner, so copied or filtered
// result slices release the tree exactly once.
type resultTreeOwner struct {
	bt       *gotreesitter.BoundTree
	once     sync.Once
	releases int32 // atomic; incremented by the single effective release
}

func (o *resultTreeOwner) release() {
	if o == nil {
		return
	}
	o.once.Do(func() {
		atomic.AddInt32(&o.releases, 1)
		if o.bt != nil {
			o.bt.Release()
			o.bt = nil
		}
	})
}

// ReleaseResults releases the shared backing trees of a result set
// returned by Match, MatchSexp, CompiledPattern.Match or a query run.
// Capture nodes remain valid until their result set is released; after
// release they must not be used. Capture.Text is a copy and stays valid.
// Release is idempotent, including across copied or filtered slices, and
// releasing a nil or empty slice is a no-op.
func ReleaseResults(results []Result) {
	for _, r := range results {
		r.treeOwner.release()
	}
}

// Release releases the backing tree shared by the query's matches. See
// ReleaseResults for the lifetime contract; it is idempotent.
func (qr *QueryResult) Release() {
	if qr == nil {
		return
	}
	ReleaseResults(qr.Matches)
}

// Capture holds information about a single captured node within a match.
type Capture struct {
	// Name is the user-facing metavariable name (e.g., "NAME", "PARAMS").
	Name string

	// Text is a copy of the source text of the captured node. It is
	// independent of the backing tree and stays valid after release.
	Text []byte

	// StartByte is the byte offset where the capture begins.
	StartByte uint32

	// EndByte is the byte offset where the capture ends (exclusive).
	EndByte uint32

	// Node is the captured syntax tree node. It is only valid until the
	// result set is released with ReleaseResults or QueryResult.Release.
	Node *gotreesitter.Node
}

// Match finds all structural matches of a code pattern in source code.
// The pattern may contain metavariables ($NAME, $$$NAME, $_, $NAME:type).
// Returns an empty slice (not an error) when no matches are found. The
// caller owns the results' backing tree: release them with
// ReleaseResults when their capture nodes are no longer needed.
func Match(lang *gotreesitter.Language, pattern string, source []byte) ([]Result, error) {
	cp, err := CompilePattern(lang, pattern)
	if err != nil {
		return nil, fmt.Errorf("match: %w", err)
	}
	return executeMatch(cp, source)
}

// MatchSexp finds matches using a raw S-expression query string.
// This bypasses the code-pattern compiler and uses the S-expression directly
// as a tree-sitter query. Returns an empty slice when no matches are found.
// Release the results with ReleaseResults when done; see Match.
func MatchSexp(lang *gotreesitter.Language, sexp string, source []byte) ([]Result, error) {
	if lang == nil {
		return nil, fmt.Errorf("matchsexp: nil language")
	}
	if strings.TrimSpace(sexp) == "" {
		return nil, fmt.Errorf("matchsexp: empty S-expression")
	}

	query, err := gotreesitter.NewQuery(sexp, lang)
	if err != nil {
		return nil, fmt.Errorf("matchsexp: query compile: %w", err)
	}

	cp := &CompiledPattern{
		Query:    query,
		MetaVars: nil,
		Lang:     lang,
		SExpr:    sexp,
	}
	return executeMatch(cp, source)
}

// Compile parses a code pattern into a reusable CompiledPattern.
// The returned pattern can be matched against multiple source files
// via its Match method without re-compilation.
func Compile(lang *gotreesitter.Language, pattern string) (*CompiledPattern, error) {
	return CompilePattern(lang, pattern)
}

// Match executes this compiled pattern against source code, returning all
// structural matches. Returns an empty slice when no matches are found.
// Release the results with ReleaseResults when done; see Match.
func (cp *CompiledPattern) Match(source []byte) ([]Result, error) {
	return executeMatch(cp, source)
}

// executeMatch is the shared implementation for all match entry points.
// It parses the source, executes the compiled query, and converts the
// tree-sitter results into Result/Capture structs.
func executeMatch(cp *CompiledPattern, source []byte) ([]Result, error) {
	if cp == nil || cp.Query == nil || cp.Lang == nil {
		return nil, fmt.Errorf("execute: nil compiled pattern or query")
	}

	tree, err := parseSnippet(cp.Lang, source)
	if err != nil {
		return nil, fmt.Errorf("execute: parse source: %w", err)
	}
	bt := gotreesitter.Bind(tree)
	return executeMatchBound(cp, source, bt)
}

// executeMatchBound is executeMatch against an already-parsed tree. It
// takes ownership of bt: the tree is retained by the results' shared
// owner when there are matches and released otherwise, mirroring
// executeMatch. Callers that already parsed the source (Replace, for
// its error count) use this to avoid parsing the source twice.
func executeMatchBound(cp *CompiledPattern, source []byte, bt *gotreesitter.BoundTree) ([]Result, error) {
	if cp == nil || cp.Query == nil || cp.Lang == nil {
		if bt != nil {
			bt.Release()
		}
		return nil, fmt.Errorf("execute: nil compiled pattern or query")
	}

	root := bt.RootNode()
	if root == nil {
		bt.Release()
		return []Result{}, nil
	}

	// Build reverse lookup: capture name in S-expression → user-facing
	// metavariable name. Internal captures (like _lit_N) are excluded.
	capToMeta := buildCaptureMap(cp.MetaVars)

	matches := cp.Query.ExecuteNode(root, cp.Lang, source)
	results := make([]Result, 0, len(matches))

	for _, m := range matches {
		r := convertMatch(m, source, capToMeta, cp)
		results = append(results, r)
	}

	// Code-pattern results that are identical in span, user captures
	// and validated target differ only in a hidden (private or
	// wildcard) capture the user cannot see, so keeping both reports
	// one match twice. Raw S-expression results are never deduped:
	// distinct matches may share an empty span, and C returns one
	// match per pattern.
	if cp.targetRootCapture != "" {
		results = deduplicateCodePatternResults(results)
	}

	if len(results) == 0 {
		// No usable results: clean up immediately instead of handing
		// the tree to a nonexistent owner.
		bt.Release()
		return results, nil
	}

	// Transfer the tree to a shared owner retained by every result.
	// Capture nodes stay valid until ReleaseResults releases it.
	owner := &resultTreeOwner{bt: bt}
	for i := range results {
		results[i].treeOwner = owner
	}

	return results, nil
}

// deduplicateCodePatternResults drops code-pattern results that are
// identical in span, user-capture ranges and validated target. A
// target-less copy is replaced by a later copy carrying a target (and
// a target-less copy after a targeted one is dropped), so the kept
// result always carries a target when any duplicate does; copies with
// different target bounds are distinct results and are all kept.
func deduplicateCodePatternResults(results []Result) []Result {
	type baseKey struct {
		start, end uint32
		captures   string
	}
	type key struct {
		base                   baseKey
		hasTarget              bool
		targetStart, targetEnd uint32
	}
	seen := make(map[key]struct{}, len(results))
	noTargetAt := make(map[baseKey]int)
	baseHasTarget := make(map[baseKey]bool)
	kept := make([]Result, 0, len(results))
	for _, r := range results {
		bk := baseKey{start: r.StartByte, end: r.EndByte, captures: captureRangesKey(r.Captures)}
		k := key{base: bk, hasTarget: r.hasTarget}
		if r.hasTarget {
			k.targetStart, k.targetEnd = r.targetStartByte, r.targetEndByte
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		if r.hasTarget {
			baseHasTarget[bk] = true
			if idx, ok := noTargetAt[bk]; ok {
				delete(noTargetAt, bk)
				delete(seen, key{base: bk})
				kept[idx] = r
				continue
			}
		} else {
			if baseHasTarget[bk] {
				continue
			}
			noTargetAt[bk] = len(kept)
		}
		kept = append(kept, r)
	}
	return kept
}

// captureRangesKey canonically encodes capture names and byte ranges
// for use as a dedup map key.
func captureRangesKey(captures map[string]Capture) string {
	if len(captures) == 0 {
		return ""
	}
	names := make([]string, 0, len(captures))
	for name := range captures {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		c := captures[name]
		fmt.Fprintf(&b, "%d;%s=%d:%d;", len(name), name, c.StartByte, c.EndByte)
	}
	return b.String()
}

// buildCaptureMap builds a mapping from S-expression capture names to
// user-facing metavariable names. Captures generated by the compiler
// for metavariables use the metavariable's Name as the capture name
// (e.g., @NAME, @PARAMS), so the mapping is straightforward.
func buildCaptureMap(mvars map[string]*MetaVar) map[string]string {
	if len(mvars) == 0 {
		return nil
	}
	m := make(map[string]string, len(mvars))
	for _, mv := range mvars {
		if mv.Wildcard {
			continue // wildcards ($_ ) don't produce named captures
		}
		m[mv.Name] = mv.Name
	}
	return m
}

// convertMatch converts a single tree-sitter QueryMatch into a Result.
// When the same metavariable name is captured more than once, Captures[name]
// keeps the last occurrence, while the result's StartByte/EndByte span still
// covers every capture (the span is expanded from each capture above).
//
// The compiler's private boundary captures, when cp records them, are
// converted into validated target bounds before they are dropped from the
// public captures. The target starts at the pattern root. The compiled
// query is unanchored and may skip siblings, so two checks keep the
// target from spanning a named node the snippet did not match:
//
//   - The matched root's named children up to and including the one
//     matched by the snippet's last component must be exactly the snippet
//     root's named children (same count; the query matches them in
//     order). This rejects a skipped leading or intervening child, e.g.
//     Go type parameters between a name and its parameter list.
//   - Every node the query matched as a typed branch below the root must
//     have exactly as many named children as its snippet node,
//     recursively (cp.rootShape). This rejects a skipped nested child,
//     e.g. an extra argument or statement.
//
// The target ends at the root's end, unless the snippet ends at its
// last component: then it is a prefix of a larger construct (e.g. a Go
// signature followed by a body) or lacks trailing anonymous tokens
// such as a statement terminator, and its target ends at that
// component, preserving anything after it. A complete delimited
// snippet (trailing closing punctuation, per the compiler's record)
// with named children after the last component gets no target at all,
// rather than a shortened span missing its closing delimiter.
// Ambiguous or missing boundaries leave hasTarget false.
// Anonymous tokens are not counted: a keyword or punctuation token that
// the snippet lacks and that carries no field does not withhold the
// target.
func convertMatch(qm gotreesitter.QueryMatch, source []byte, capToMeta map[string]string, cp *CompiledPattern) Result {
	r := Result{
		StartByte: ^uint32(0), // max value, will be narrowed
		EndByte:   0,
		Captures:  make(map[string]Capture),
	}

	var lang *gotreesitter.Language
	var rootCapture, lastCapture string
	if cp != nil {
		lang = cp.Lang
		rootCapture = cp.targetRootCapture
		lastCapture = cp.targetLastCapture
	}
	var rootNode, lastNode *gotreesitter.Node
	rootAmbiguous, lastAmbiguous := false, false
	type byteRange struct{ start, end uint32 }
	var userRanges []byteRange

	for _, qc := range qm.Captures {
		node := qc.Node
		if node == nil {
			continue
		}

		sb := node.StartByte()
		eb := node.EndByte()

		// Expand result span to cover all captures.
		if sb < r.StartByte {
			r.StartByte = sb
		}
		if eb > r.EndByte {
			r.EndByte = eb
		}

		if rootCapture != "" && qc.Name == rootCapture {
			if rootNode == nil {
				rootNode = node
			} else if rootNode.StartByte() != sb || rootNode.EndByte() != eb {
				rootAmbiguous = true
			}
			continue
		}
		if lastCapture != "" && qc.Name == lastCapture {
			if lastNode == nil {
				lastNode = node
			} else if lastNode.StartByte() != sb || lastNode.EndByte() != eb {
				lastAmbiguous = true
			}
			continue
		}

		// Determine the user-facing name. If the capture maps to a
		// metavariable, use that name. Otherwise, use the raw capture
		// name (for MatchSexp or literal captures).
		name := qc.Name
		if capToMeta != nil {
			if metaName, ok := capToMeta[name]; ok {
				name = metaName
			}
		}

		// Skip internal literal captures (e.g., _lit_1, _lit_2).
		if strings.HasPrefix(name, "_lit_") {
			continue
		}

		userRanges = append(userRanges, byteRange{sb, eb})
		captureText := []byte(qc.Text(source))
		r.Captures[name] = Capture{
			Name:      name,
			Text:      captureText,
			StartByte: sb,
			EndByte:   eb,
			Node:      node,
		}
	}

	if rootCapture != "" && rootNode != nil && !rootAmbiguous && !lastAmbiguous {
		start := rootNode.StartByte()
		end := rootNode.EndByte()
		valid := start <= end && int(end) <= len(source)
		if valid && lastCapture != "" {
			if lastNode == nil {
				valid = false
			} else if lastNode.StartByte() < start || lastNode.EndByte() > end {
				valid = false
			} else if namedThrough, extra, found := lastComponentPosition(rootNode, lastNode, lang); !found {
				valid = false
			} else if cp != nil && cp.hasRootNamedChildCount && namedThrough != cp.rootNamedChildCount {
				// A leading or intervening named child of the matched
				// root was skipped by the unanchored query: no target.
				valid = false
			} else if cp != nil && cp.rootShape != nil && !namedChildrenMatchShape(rootNode, cp.rootShape, lang) {
				// A named child below the root was skipped: no target.
				valid = false
			} else if cp != nil && cp.endsAtLastComponent {
				end = lastNode.EndByte()
			} else if extra {
				valid = false
			}
		}
		if valid {
			for _, ur := range userRanges {
				if ur.start < start || ur.end > end {
					valid = false
					break
				}
			}
		}
		if valid {
			r.targetStartByte = start
			r.targetEndByte = end
			r.hasTarget = true
			r.StartByte = start
			r.EndByte = end
		}
	}

	// If no captures contributed to the span, reset to zero.
	if r.StartByte == ^uint32(0) {
		r.StartByte = 0
		r.EndByte = 0
	}

	return r
}

// lastComponentPosition locates last among parent's direct children (by
// type and byte range). namedThrough is the number of parent's named
// children up to and including that child. extra reports whether any
// named child follows it: components the snippet did not contain (e.g. a
// function body after a signature pattern). found is false when last is
// not a direct child of parent.
func lastComponentPosition(parent, last *gotreesitter.Node, lang *gotreesitter.Language) (namedThrough int, extra, found bool) {
	lastType := ""
	if lang != nil {
		lastType = last.Type(lang)
	}
	named := 0
	for i := 0; i < parent.ChildCount(); i++ {
		c := parent.Child(i)
		if c.IsNamed() {
			named++
		}
		if c.StartByte() != last.StartByte() || c.EndByte() != last.EndByte() {
			continue
		}
		if lang != nil && c.Type(lang) != lastType {
			continue
		}
		for j := i + 1; j < parent.ChildCount(); j++ {
			if parent.Child(j).IsNamed() {
				return named, true, true
			}
		}
		return named, false, true
	}
	return 0, false, false
}

// namedChildrenMatchShape reports whether node's first len(shape.children)
// named children have the named-child shapes the compiler recorded for
// the corresponding snippet children. A nil entry is a child the query
// matched whole (a metavariable or a literal leaf) and is not inspected.
// A non-nil entry is a child the query matched as a typed branch with
// unanchored child steps: the matched child must have that type and
// exactly as many named children as the snippet child, recursively.
// Then every child step bound a distinct named child in order, and no
// named descendant inside the replaced span was skipped.
func namedChildrenMatchShape(node *gotreesitter.Node, shape *patternShape, lang *gotreesitter.Language) bool {
	next := 0
	for i := 0; i < node.ChildCount() && next < len(shape.children); i++ {
		c := node.Child(i)
		if !c.IsNamed() {
			continue
		}
		if s := shape.children[next]; s != nil {
			if c.NamedChildCount() != len(s.children) {
				return false
			}
			if lang != nil && c.Type(lang) != s.nodeType {
				return false
			}
			if !namedChildrenMatchShape(c, s, lang) {
				return false
			}
		}
		next++
	}
	return next == len(shape.children)
}
