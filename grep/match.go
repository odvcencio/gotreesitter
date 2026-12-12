package grep

import (
	"fmt"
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
	// StartByte is the byte offset where the overall match begins. For
	// code patterns this is the exact structural rewrite target: it may
	// end at the pattern's last component when the snippet is a prefix
	// of a larger matched construct (e.g. a Go signature before its body).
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
// public captures: the target starts at the pattern root and ends at the
// root's end, unless the snippet ends at its last component and the
// matched root has named components after it (the snippet is a prefix of
// a larger construct, e.g. a Go signature followed by a body), in which
// case it ends at that last component. A complete delimited snippet
// (trailing closing punctuation, per the compiler's record) whose match
// has named children beyond the snippet's root sequence (leading,
// intervening, or after its last component) gets no target at all,
// rather than a shortened span missing its closing delimiter.
// Ambiguous or missing boundaries leave hasTarget false.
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
			} else if cp != nil && !cp.endsAtLastComponent && cp.hasRootNamedChildCount && rootNode.NamedChildCount() != cp.rootNamedChildCount {
				valid = false
			} else if extra, found := hasNamedSiblingAfter(rootNode, lastNode, lang); !found {
				valid = false
			} else if extra && cp != nil && cp.endsAtLastComponent {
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

// hasNamedSiblingAfter reports whether parent has any named child after
// the child matching last (by type and byte range). That is how a matched
// construct larger than the snippet is detected structurally: components
// the snippet did not contain (e.g. a function body after a signature
// pattern) follow the snippet's last component. found is false when last
// is not a direct child of parent.
func hasNamedSiblingAfter(parent, last *gotreesitter.Node, lang *gotreesitter.Language) (extra, found bool) {
	lastType := ""
	if lang != nil {
		lastType = last.Type(lang)
	}
	for i := 0; i < parent.ChildCount(); i++ {
		c := parent.Child(i)
		if c.StartByte() != last.StartByte() || c.EndByte() != last.EndByte() {
			continue
		}
		if lang != nil && c.Type(lang) != lastType {
			continue
		}
		for j := i + 1; j < parent.ChildCount(); j++ {
			if parent.Child(j).IsNamed() {
				return true, true
			}
		}
		return false, true
	}
	return false, false
}
