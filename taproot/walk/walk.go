// Package walk is the grammar-free core of taproot: load a tree-sitter Language
// from a pre-generated blob and navigate the CST with a Walker. It depends only
// on the gotreesitter runtime — NOT on grammargen or the grammars registry — so
// a DSL that embeds a generated grammar blob can parse and highlight without
// linking the ~200-grammar registry (~22MB). The grammargen-backed fallback
// helpers (build-from-DSL) stay in the parent taproot package.
package walk

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	gts "github.com/odvcencio/gotreesitter"
)

// ── Language cache ────────────────────────────────────────────────────────────

type langEntry struct {
	lang *gts.Language
}

type langCacheKey struct {
	name    string
	blobSHA [32]byte
}

var (
	cacheMu sync.Mutex
	cache   = map[langCacheKey]langEntry{}
)

// LanguageFromBlob loads and caches (once per name and blob content) the
// tree-sitter Language from a pre-generated grammar blob. Grammar-free:
// there is no grammargen DSL fallback (use taproot.LanguageFromBlob for
// that). Failed loads are not cached, so a later valid blob under the same
// name can still succeed.
func LanguageFromBlob(name string, blob []byte) (*gts.Language, error) {
	if len(blob) == 0 {
		return nil, fmt.Errorf("no grammar blob for %q", name)
	}
	key := langCacheKey{name: name, blobSHA: sha256.Sum256(blob)}

	cacheMu.Lock()
	if e, ok := cache[key]; ok {
		cacheMu.Unlock()
		return e.lang, nil
	}
	cacheMu.Unlock()

	// Decode without holding cacheMu so concurrent loads of other
	// languages are not blocked behind this one.
	lang, err := gts.LoadLanguage(blob)
	if err != nil {
		return nil, err
	}
	if lang == nil {
		return nil, fmt.Errorf("failed to load grammar blob for %q", name)
	}

	cacheMu.Lock()
	if e, ok := cache[key]; ok {
		cacheMu.Unlock()
		return e.lang, nil
	}
	cache[key] = langEntry{lang: lang}
	cacheMu.Unlock()
	return lang, nil
}

// ── Walker ────────────────────────────────────────────────────────────────────

// Walker bundles a parse's language and source bytes with CST cursor helpers.
type Walker struct {
	Lang *gts.Language
	Src  []byte
}

// NewWalker constructs a Walker for the given language and source.
func NewWalker(lang *gts.Language, src []byte) *Walker {
	return &Walker{Lang: lang, Src: src}
}

// Type returns the grammar type name of n.
func (w *Walker) Type(n *gts.Node) string {
	if n == nil {
		return ""
	}
	return n.Type(w.Lang)
}

// Text returns the source text spanned by n.
func (w *Walker) Text(n *gts.Node) string {
	if n == nil {
		return ""
	}
	return n.Text(w.Src)
}

// Field returns the child of n that is bound to the named field, or nil.
func (w *Walker) Field(n *gts.Node, field string) *gts.Node {
	if n == nil {
		return nil
	}
	return n.ChildByFieldName(field, w.Lang)
}

// ChildByType returns the first direct child of n with grammar type typ, or nil.
func (w *Walker) ChildByType(n *gts.Node, typ string) *gts.Node {
	if n == nil {
		return nil
	}
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		if w.Type(c) == typ {
			return c
		}
	}
	return nil
}

// Pos returns the 1-based line and column where n begins.
func (w *Walker) Pos(n *gts.Node) (line, col int) {
	if n == nil {
		return 1, 1
	}
	pt := n.StartPoint()
	return int(pt.Row) + 1, int(pt.Column) + 1
}

// SyntaxError walks the subtree rooted at root to find the best error or
// missing leaf and returns a formatted error.
func (w *Walker) SyntaxError(root *gts.Node) error {
	if root == nil {
		return fmt.Errorf("syntax error")
	}
	var best *gts.Node
	bestMissing := false

	// Iterative post-order traversal with an explicit stack, mirroring the
	// former recursion: children are visited in order (pushed in reverse)
	// and a node is evaluated as a leaf-error candidate only after its
	// children, preserving the exact selection order.
	type frame struct {
		node     *gts.Node
		expanded bool
	}
	stack := []frame{{node: root}}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := f.node
		if n == nil {
			continue
		}
		if !f.expanded {
			stack = append(stack, frame{node: n, expanded: true})
			for i := n.ChildCount() - 1; i >= 0; i-- {
				if c := n.Child(i); c != nil {
					stack = append(stack, frame{node: c})
				}
			}
			continue
		}
		bad := n.Type(w.Lang) == "ERROR" || n.IsError() || n.IsMissing()
		if !bad {
			continue
		}
		childBad := false
		for i := 0; i < n.ChildCount(); i++ {
			c := n.Child(i)
			if c == nil {
				continue
			}
			if c.Type(w.Lang) == "ERROR" || c.IsError() || c.IsMissing() {
				childBad = true
			}
		}
		if childBad { // not a leaf error/missing node
			continue
		}
		miss := n.IsMissing()
		switch {
		case best == nil:
		case miss && !bestMissing:
		case miss == bestMissing && n.StartByte() > best.StartByte():
		default:
			continue
		}
		best, bestMissing = n, miss
	}

	if best == nil {
		return fmt.Errorf("syntax error")
	}
	pt := best.StartPoint()
	line, col := int(pt.Row)+1, int(pt.Column)+1
	if best.IsMissing() {
		return fmt.Errorf("%d:%d: syntax error: expected %s", line, col, best.Type(w.Lang))
	}
	near := strings.TrimSpace(w.Text(best))
	if utf8.RuneCountInString(near) > 30 {
		near = string([]rune(near)[:30]) + "…"
	}
	return fmt.Errorf("%d:%d: syntax error near %q", line, col, near)
}

// ── Parse ─────────────────────────────────────────────────────────────────────

// ParseWithLanguage parses src with lang.
//
// A completed parse returns the root node and a Walker; when the tree
// has error/missing nodes the returned error is a syntax error and
// root and Walker are still non-nil. A stopped-early parse (or other
// parse failure) instead returns a nil root, a nil Walker, and an
// error; for a stopped parse the error matches
// gts.ErrParseStoppedEarly. Check
// errors.Is(err, gts.ErrParseStoppedEarly) before using root.
func ParseWithLanguage(lang *gts.Language, src []byte) (*gts.Node, *Walker, error) {
	return parseWithParser(gts.NewParser(lang), lang, src)
}

// parseWithParser parses src with parser (the internal boundary that lets
// tests inject work limits) and returns the root, a Walker, and a syntax
// error if the tree has error/missing nodes. A stopped-early parse is
// rejected (its tree released) with its exact stop reason instead of being
// published as ordinary output.
func parseWithParser(parser *gts.Parser, lang *gts.Language, src []byte) (*gts.Node, *Walker, error) {
	tree, err := parser.ParseStrict(src)
	if err != nil {
		if tree != nil {
			tree.Release()
		}
		return nil, nil, fmt.Errorf("parse: %w", err)
	}
	if tree == nil {
		return nil, nil, fmt.Errorf("parse: nil tree")
	}
	if tree.ParseStoppedEarly() {
		stopped := &gts.ParseStoppedEarlyError{Reason: tree.ParseStopReason(), Runtime: tree.ParseRuntime()}
		tree.Release()
		return nil, nil, fmt.Errorf("parse: %w", stopped)
	}
	root := tree.RootNode()
	if root == nil {
		tree.Release()
		return nil, nil, fmt.Errorf("parse: nil root")
	}
	w := NewWalker(lang, src)
	if root.HasError() {
		return root, w, w.SyntaxError(root)
	}
	return root, w, nil
}

// ParseFromBlob loads the language from a blob (grammar-free) then
// parses src. It has the same two outcomes as ParseWithLanguage: a
// completed parse returns a root and Walker (with a syntax error when
// the tree has error/missing nodes), while a stopped-early parse
// returns a nil root, a nil Walker, and an error matching
// gts.ErrParseStoppedEarly. A blob load failure also returns a nil
// root, a nil Walker, and the load error.
func ParseFromBlob(name string, blob []byte, src []byte) (*gts.Node, *Walker, error) {
	lang, err := LanguageFromBlob(name, blob)
	if err != nil {
		return nil, nil, fmt.Errorf("load language %q: %w", name, err)
	}
	return ParseWithLanguage(lang, src)
}
