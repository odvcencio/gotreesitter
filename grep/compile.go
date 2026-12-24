package grep

import (
	"fmt"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// Private target-boundary capture names emitted by CompilePattern (A13-02).
// Preprocess rejects patterns containing the "__GREP_" prefix, so no
// user metavariable can collide with these names in a code pattern. Raw
// S-expression patterns (MatchSexp) record no target metadata, so a raw
// capture using either name stays a user capture there.
const (
	grepTargetRootCapture = "__GREP_MATCH_ROOT__"
	grepTargetLastCapture = "__GREP_MATCH_LAST__"
)

// CompiledPattern holds a compiled tree-sitter query along with metavariable
// metadata from the original code pattern.
type CompiledPattern struct {
	// Query is the compiled tree-sitter S-expression query ready for
	// matching against syntax trees.
	Query *gotreesitter.Query

	// MetaVars maps placeholder identifier to its MetaVar descriptor.
	// The keys are the same as in the Preprocess output.
	MetaVars map[string]*MetaVar

	// Lang is the language the pattern was compiled for.
	Lang *gotreesitter.Language

	// SExpr is the generated S-expression query string (useful for debugging).
	SExpr string

	// targetRootCapture is the private capture appended to the pattern
	// root; targetLastCapture (when non-empty) is the private capture on
	// the snippet's last named component. Match conversion turns them
	// into the validated bounds stored on each Result. Empty for raw
	// S-expression patterns and manually built CompiledPatterns.
	targetRootCapture string
	targetLastCapture string

	// endsAtLastComponent records whether the snippet root ends at its
	// last named component, with no trailing structural punctuation
	// (such as a closing delimiter) after it. Only then may match
	// conversion shorten the target to that component when the matched
	// construct continues past it (a prefix pattern, e.g. a Go signature
	// before its body). For a complete delimited pattern (e.g. JSON
	// `[1]`, where `]` follows the last component), extra named
	// siblings after the last component reject the target instead.
	endsAtLastComponent bool

	// rootNamedChildCount is the number of direct named children of the
	// snippet root. Match conversion requires the matched root to have
	// exactly that many named children up to and including the one
	// matched by the snippet's last component, for prefix and complete
	// patterns alike, so a rewrite target never spans a leading or
	// intervening named child of the root that the snippet did not match.
	rootNamedChildCount    int
	hasRootNamedChildCount bool

	// rootShape is the named-child shape of the snippet root when the
	// compiler emitted it as a typed branch. It is nil for a root that is
	// a metavariable or a literal leaf, for raw S-expression patterns and
	// for manually built CompiledPatterns. Match conversion requires every
	// typed branch below the matched root to have exactly its snippet
	// node's number of named children, so a rewrite target never spans a
	// nested named child the snippet did not match. When non-nil,
	// len(rootShape.children) == rootNamedChildCount.
	rootShape *patternShape
}

// CompilePattern compiles a code pattern string into a tree-sitter query for
// the given language. The pattern may contain metavariables ($NAME, $$$NAME,
// $_, $NAME:type) that are converted into query captures.
//
// The compilation pipeline:
//  1. Preprocess: replace metavariables with language-valid placeholders
//  2. Parse: parse the preprocessed string using the language's grammar
//  3. Translate: walk the parse tree and emit an S-expression query
func CompilePattern(lang *gotreesitter.Language, pattern string) (*CompiledPattern, error) {
	if lang == nil {
		return nil, fmt.Errorf("compile: nil language")
	}
	if strings.TrimSpace(pattern) == "" {
		return nil, fmt.Errorf("compile: empty pattern")
	}

	// Stage 1: Preprocess metavariables into placeholders.
	preprocessed, mvars, err := Preprocess(pattern)
	if err != nil {
		return nil, fmt.Errorf("compile: preprocess: %w", err)
	}

	// Build reverse lookup: placeholder text → *MetaVar.
	phLookup := make(map[string]*MetaVar, len(mvars))
	for _, mv := range mvars {
		phLookup[mv.Placeholder] = mv
	}

	// Stage 2: Parse the preprocessed pattern using the target language
	// grammar, inside the grammar's snippet context when it has one and the
	// pattern parses there without an error.
	var (
		interesting *gotreesitter.Node
		src         []byte
	)
	if ctx := snippetContextFor(lang); ctx != "" {
		if at := strings.Index(ctx, grammars.SnippetPlaceholder); at >= 0 {
			full := []byte(ctx[:at] + preprocessed + ctx[at+len(grammars.SnippetPlaceholder):])
			if ctxTree, err := parseSnippet(lang, full); err == nil && ctxTree != nil {
				ctxBound := gotreesitter.Bind(ctxTree)
				defer ctxBound.Release()
				if n := findInRegion(ctxBound.RootNode(), uint32(at), uint32(at+len(preprocessed)), lang); n != nil && !n.HasError() {
					interesting, src = n, full
				}
			}
		}
	}
	if interesting == nil {
		tree, err := parseSnippet(lang, []byte(preprocessed))
		if err != nil {
			return nil, fmt.Errorf("compile: parse: %w", err)
		}
		bt := gotreesitter.Bind(tree)
		defer bt.Release()

		root := bt.RootNode()
		if root == nil {
			return nil, fmt.Errorf("compile: parse produced nil tree")
		}

		// Stage 3: Find the interesting subtree and translate to S-expression.
		interesting = findInterestingNode(root, lang)
		src = []byte(preprocessed)
	}
	if interesting == nil {
		return nil, fmt.Errorf("compile: no meaningful syntax found in pattern")
	}

	tc := &treeCompiler{
		lang:     lang,
		source:   src,
		mvars:    phLookup,
		literals: make(map[string]string),
	}

	// The snippet may be a prefix of a larger construct in the matched
	// source (e.g. a Go signature with no body). Capture its last named
	// component as well as the pattern root so match conversion can stop
	// the rewrite target at that component instead of the whole matched
	// node. A pattern with a complete trailing component (e.g. a body)
	// captures that component last, so its target still ends at the root.
	// When the root ends past its last named component (trailing closing
	// punctuation), the snippet is complete rather than a prefix, and
	// endsAtLastComponent stays false so conversion never shortens it.
	lastCapture := ""
	endsAtLastComponent := false
	if last := lastNamedComponent(interesting); last != nil {
		endsAtLastComponent = last.EndByte() == interesting.EndByte()
		tc.lastTarget = &targetNodeRef{
			nodeType:  last.Type(lang),
			startByte: last.StartByte(),
			endByte:   last.EndByte(),
		}
		tc.lastCaptureName = grepTargetLastCapture
		lastCapture = grepTargetLastCapture
	}

	tc.branchShape = nil
	sexpr := tc.compile(interesting)
	if !tc.lastEmitted {
		lastCapture = ""
		endsAtLastComponent = false
	}
	rootShape := tc.branchShape
	if sexpr == "" {
		return nil, fmt.Errorf("compile: failed to generate query from parse tree")
	}
	sexpr += " @" + grepTargetRootCapture

	// Append #eq? predicates for literal text matches.
	if predicates := tc.predicateString(); predicates != "" {
		sexpr = "(" + sexpr + "\n" + predicates + ")"
	}

	// Compile the S-expression into a tree-sitter Query.
	query, err := gotreesitter.NewQuery(sexpr, lang)
	if err != nil {
		return nil, fmt.Errorf("compile: query compile: %w (sexpr: %s)", err, sexpr)
	}

	return &CompiledPattern{
		Query:                  query,
		MetaVars:               mvars,
		Lang:                   lang,
		SExpr:                  sexpr,
		targetRootCapture:      grepTargetRootCapture,
		targetLastCapture:      lastCapture,
		endsAtLastComponent:    endsAtLastComponent,
		rootNamedChildCount:    interesting.NamedChildCount(),
		hasRootNamedChildCount: true,
		rootShape:              rootShape,
	}, nil
}

// CompilePatternForLang is a convenience that looks up a language by name
// before compiling.
func CompilePatternForLang(langName, pattern string) (*CompiledPattern, error) {
	entry := grammars.DetectLanguageByName(langName)
	if entry == nil {
		return nil, fmt.Errorf("compile: unknown language %q", langName)
	}
	return CompilePattern(entry.Language(), pattern)
}

// parseSnippet parses all of source using the language's token source when
// one is registered. It releases partial trees on failure.
func parseSnippet(lang *gotreesitter.Language, source []byte) (*gotreesitter.Tree, error) {
	// Find the LangEntry to check for a TokenSourceFactory without
	// decompressing unrelated grammar blobs.
	var entry *grammars.LangEntry
	if lang != nil && lang.Name != "" {
		if e := grammars.DetectLanguageByName(lang.Name); e != nil && e.TokenSourceFactory != nil && e.Language() == lang {
			entry = e
		}
	}
	if entry == nil {
		for _, e := range grammars.AllLanguages() {
			if e.TokenSourceFactory != nil && e.Language() == lang {
				entry = &e
				break
			}
		}
	}

	parser := gotreesitter.NewParser(lang)

	var tree *gotreesitter.Tree
	var err error
	if entry != nil && entry.TokenSourceFactory != nil {
		ts := entry.TokenSourceFactory(source, lang)
		tree, err = parser.ParseWithTokenSourceStrict(source, ts)
	} else {
		tree, err = parser.ParseStrict(source)
	}
	if err != nil {
		tree.Release()
		return nil, err
	}
	return tree, nil
}

// findInterestingNode skips the top-level source_file (or equivalent) wrapper
// and returns the first meaningful child node. If the root has exactly one
// named child that isn't just wrapping structure, we descend into it.
func findInterestingNode(root *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	if root == nil {
		return nil
	}
	// If root has exactly one named child, descend (skip source_file wrapper).
	if root.NamedChildCount() == 1 {
		child := root.NamedChild(0)
		// Unwrap trivial statement wrappers like expression_statement.
		return unwrapTrivial(child, lang)
	}
	// Multiple top-level nodes: return root itself.
	return root
}

// unwrapTrivial descends through nodes that are trivial wrappers (containing
// exactly one named child) until we reach a non-trivial node. This handles
// wrapper nodes like expression_statement that tree-sitter inserts for
// statement-level expressions.
func unwrapTrivial(n *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	for n != nil && isTrivialWrapper(n, lang) {
		n = n.NamedChild(0)
	}
	return n
}

// trivialWrapperTypes are node types that tree-sitter grammars commonly insert
// as statement-level wrappers around expressions. When a user writes a pattern
// like "$X + $Y", tree-sitter wraps it in expression_statement, but the user
// intends to match the binary expression anywhere, not only as a statement.
var trivialWrapperTypes = map[string]bool{
	"expression_statement": true,
}

// isTrivialWrapper returns true if the node is a wrapper that contains
// exactly one named child and is of a known trivial wrapper type.
func isTrivialWrapper(n *gotreesitter.Node, lang *gotreesitter.Language) bool {
	if n == nil || n.NamedChildCount() != 1 {
		return false
	}
	return trivialWrapperTypes[n.Type(lang)]
}

// targetNodeRef identifies a snippet node by type and byte range within
// the snippet source (tc.source). Node pointers are not stable identity
// for generated occurrences, but a type+range pair is unique among the
// siblings the compiler emits captures for.
type targetNodeRef struct {
	nodeType  string
	startByte uint32
	endByte   uint32
}

// patternShape records the named-child shape of a snippet node that the
// compiler emitted as a typed branch `(type child ...)`. children has one
// entry per named child of the snippet node, in order. A non-nil entry is
// a child that was itself emitted as a typed branch. A nil entry is a
// child the query matches whole: a metavariable, a metavariable bubbled
// up through its wrappers, or a literal leaf checked by #eq?.
type patternShape struct {
	nodeType string
	children []*patternShape
}

// lastNamedComponent returns n's last named child, or nil if it has none.
// That child is the last structural component present in the snippet: for
// a Go signature pattern it is the parameter list, or the result type
// when the pattern has one.
func lastNamedComponent(n *gotreesitter.Node) *gotreesitter.Node {
	if n == nil {
		return nil
	}
	for i := n.ChildCount() - 1; i >= 0; i-- {
		if c := n.Child(i); c.IsNamed() {
			return c
		}
	}
	return nil
}

// treeCompiler walks a parse tree and generates an S-expression query string.
type treeCompiler struct {
	lang   *gotreesitter.Language
	source []byte
	mvars  map[string]*MetaVar // placeholder text → MetaVar

	// literals tracks capture names for literal leaf nodes that need
	// #eq? predicates. Maps capture name → literal text.
	literals map[string]string

	litSeq int // counter for generating unique literal capture names

	// lastTarget/lastCaptureName mark the snippet's last named component
	// so it receives the private end-boundary capture (A13-02).
	lastTarget      *targetNodeRef
	lastCaptureName string
	// lastEmitted records whether the private last capture was actually
	// appended to the generated query. A placeholder root returns from
	// compileUncaptured without visiting the last component, so the
	// caller must not record a last capture that was never emitted.
	lastEmitted bool

	// branchShape is the shape of the node most recently emitted by
	// branchExpr. branchExpr sets it on return. A caller clears it before
	// compiling a node and reads it afterwards, so it is nil when that
	// node was not emitted as a typed branch.
	branchShape *patternShape
}

// matchesLastTarget reports whether n is the snippet node recorded as
// the last structural component.
func (tc *treeCompiler) matchesLastTarget(n *gotreesitter.Node) bool {
	if tc.lastTarget == nil || n == nil || tc.lastCaptureName == "" {
		return false
	}
	return n.Type(tc.lang) == tc.lastTarget.nodeType &&
		n.StartByte() == tc.lastTarget.startByte &&
		n.EndByte() == tc.lastTarget.endByte
}

// compile generates the S-expression for a node and its subtree, adding
// the private last-component capture when n is that component.
func (tc *treeCompiler) compile(n *gotreesitter.Node) string {
	expr := tc.compileUncaptured(n)
	if expr != "" && tc.matchesLastTarget(n) {
		tc.lastEmitted = true
		expr += " @" + tc.lastCaptureName
	}
	return expr
}

func (tc *treeCompiler) compileUncaptured(n *gotreesitter.Node) string {
	if n == nil {
		return ""
	}

	text := n.Text(tc.source)

	// Check if this node's text is a placeholder.
	if mv, ok := tc.mvars[text]; ok {
		return tc.placeholderExpr(n, mv)
	}

	// Not a placeholder. Build a structured pattern.
	if !n.IsNamed() {
		// Anonymous nodes (keywords, punctuation) are structural — skip in query.
		return ""
	}

	nodeType := n.Type(tc.lang)

	// Leaf named node with literal text.
	if n.NamedChildCount() == 0 {
		return tc.literalLeafExpr(n, nodeType, text)
	}

	// Branch node: recurse into children.
	return tc.branchExpr(n, nodeType)
}

// placeholderExpr generates the S-expression for a node that directly IS a
// placeholder.
func (tc *treeCompiler) placeholderExpr(n *gotreesitter.Node, mv *MetaVar) string {
	switch {
	case mv.Wildcard:
		// $_ → (_) — wildcard, no capture
		return "(_)"
	case mv.TypeConstraint != "":
		// $NAME:type → (type) @NAME
		return fmt.Sprintf("(%s) @%s", mv.TypeConstraint, mv.Name)
	case mv.Variadic:
		// $$$NAME → (_) @NAME — capture at this level
		return fmt.Sprintf("(_) @%s", mv.Name)
	default:
		// $NAME → (_) @NAME
		return fmt.Sprintf("(_) @%s", mv.Name)
	}
}

// bubbledPlaceholderExpr generates the S-expression when a node's entire
// subtree contains only a single placeholder. Instead of matching the node's
// structure exactly, we match it as a wildcard/capture at this level.
func (tc *treeCompiler) bubbledPlaceholderExpr(n *gotreesitter.Node, mv *MetaVar) string {
	switch {
	case mv.Wildcard:
		return "(_)"
	case mv.TypeConstraint != "":
		return fmt.Sprintf("(%s) @%s", mv.TypeConstraint, mv.Name)
	case mv.Variadic:
		// For variadic captures that have been "wrapped" by grammar structure,
		// capture the wrapping node as a wildcard. This lets $$$PARAMS match
		// the entire parameter_list when tree-sitter wraps the placeholder
		// inside parameter_declaration nodes.
		return fmt.Sprintf("(_) @%s", mv.Name)
	default:
		return fmt.Sprintf("(_) @%s", mv.Name)
	}
}

// findSolePlaceholder checks if a node's subtree contains exactly one
// placeholder and no other semantic content. Returns the placeholder text
// and MetaVar if found.
func (tc *treeCompiler) findSolePlaceholder(n *gotreesitter.Node) (string, *MetaVar) {
	if n == nil || !n.IsNamed() {
		return "", nil
	}

	// Leaf node: check text.
	if n.ChildCount() == 0 {
		text := n.Text(tc.source)
		if mv, ok := tc.mvars[text]; ok {
			return text, mv
		}
		return "", nil
	}

	// Branch node: check if there's exactly one named child subtree
	// that contains a placeholder, and all other content is anonymous.
	var foundPh string
	var foundMV *MetaVar
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		if !child.IsNamed() {
			continue
		}
		ph, mv := tc.findSolePlaceholder(child)
		if mv == nil {
			// Named child has no placeholder → not a sole placeholder subtree.
			return "", nil
		}
		if foundMV != nil {
			// Multiple placeholders in different branches → not "sole".
			return "", nil
		}
		foundPh = ph
		foundMV = mv
	}
	return foundPh, foundMV
}

// literalLeafExpr generates the S-expression for a named leaf node with
// literal text. We match the node type and add an #eq? predicate if the
// text is specific enough to warrant it.
func (tc *treeCompiler) literalLeafExpr(n *gotreesitter.Node, nodeType, text string) string {
	// For named leaf nodes (like identifiers, type_identifiers, etc.),
	// we want to match both the type AND the specific text.
	tc.litSeq++
	capName := fmt.Sprintf("_lit_%d", tc.litSeq)
	tc.literals[capName] = text
	return fmt.Sprintf("(%s) @%s", nodeType, capName)
}

// branchExpr generates the S-expression for a branch node by recursing
// into its children with field annotations.
func (tc *treeCompiler) branchExpr(n *gotreesitter.Node, nodeType string) string {
	var parts []string
	shape := &patternShape{nodeType: nodeType}

	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		fieldName := n.FieldNameForChild(i, tc.lang)

		if !child.IsNamed() {
			// Anonymous nodes (keywords, operators, punctuation) are included
			// in the query only when they have a field annotation, indicating
			// they carry structural significance (e.g., operator: "+").
			if fieldName != "" {
				text := child.Text(tc.source)
				parts = append(parts, fmt.Sprintf("%s: %q", fieldName, text))
			}
			continue
		}

		// Before recursing into the child normally, check if the child's
		// entire subtree contains only a single placeholder. This handles
		// cases like $$$PARAMS being wrapped in parameter_declaration inside
		// a parameter_list — we bubble the placeholder up to this child
		// position rather than generating intermediate structure.
		var childExpr string
		var childShape *patternShape
		if _, mv := tc.findSolePlaceholder(child); mv != nil {
			childExpr = tc.bubbledPlaceholderExpr(child, mv)
			if childExpr != "" && tc.matchesLastTarget(child) {
				tc.lastEmitted = true
				childExpr += " @" + tc.lastCaptureName
			}
		} else {
			tc.branchShape = nil
			childExpr = tc.compile(child)
			childShape = tc.branchShape
		}
		// One entry per named child, in order, whether or not it is a branch.
		shape.children = append(shape.children, childShape)
		if childExpr == "" {
			continue
		}

		if fieldName != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", fieldName, childExpr))
		} else {
			parts = append(parts, childExpr)
		}
	}

	tc.branchShape = shape
	if len(parts) == 0 {
		return fmt.Sprintf("(%s)", nodeType)
	}
	return fmt.Sprintf("(%s %s)", nodeType, strings.Join(parts, " "))
}

// predicateString generates the #eq? predicates for literal text matches.
func (tc *treeCompiler) predicateString() string {
	if len(tc.literals) == 0 {
		return ""
	}

	// Sort for deterministic output.
	var preds []string
	for capName, text := range tc.literals {
		// Escape the text for S-expression string literals.
		escaped := strings.ReplaceAll(text, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		preds = append(preds, fmt.Sprintf(`(#eq? @%s "%s")`, capName, escaped))
	}

	// Sort for deterministic output (literal capture names are _lit_1, _lit_2, etc.)
	// They're already generated in order, but the map iteration is random.
	// Use a simple sort.
	sortStrings(preds)
	return strings.Join(preds, "\n")
}

// sortStrings sorts a slice of strings in place.
func sortStrings(ss []string) {
	for i := 1; i < len(ss); i++ {
		for j := i; j > 0 && ss[j] < ss[j-1]; j-- {
			ss[j], ss[j-1] = ss[j-1], ss[j]
		}
	}
}

// snippetContextFor returns the snippet context of the registered language
// that lang is, or "".
func snippetContextFor(lang *gotreesitter.Language) string {
	if lang == nil {
		return ""
	}
	if lang.Name != "" {
		if e := grammars.DetectLanguageByName(lang.Name); e != nil {
			if ctx := grammars.SnippetContext(e.Name); ctx != "" && e.Language() == lang {
				return ctx
			}
		}
	}
	for _, e := range grammars.AllLanguages() {
		if ctx := grammars.SnippetContext(e.Name); ctx != "" && e.Language() == lang {
			return ctx
		}
	}
	return ""
}

// findInRegion returns the node that stands for the snippet that sits at bytes
// [start, end) of a parsed snippet context: the smallest node that encloses the
// region, or, when it holds exactly one named child inside the region, that
// child, with trivial statement wrappers removed. It returns nil when no node
// lies inside the region.
func findInRegion(root *gotreesitter.Node, start, end uint32, lang *gotreesitter.Language) *gotreesitter.Node {
	n := root
	for n != nil {
		var next *gotreesitter.Node
		for i := 0; i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.StartByte() <= start && end <= c.EndByte() {
				next = c
				break
			}
		}
		if next == nil {
			break
		}
		n = next
	}
	if n == nil {
		return nil
	}
	if n.StartByte() >= start && n.EndByte() <= end {
		return unwrapTrivial(n, lang)
	}
	var inside []*gotreesitter.Node
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c.StartByte() >= start && c.EndByte() <= end {
			inside = append(inside, c)
		}
	}
	switch len(inside) {
	case 0:
		return nil
	case 1:
		return unwrapTrivial(inside[0], lang)
	}
	return n
}
