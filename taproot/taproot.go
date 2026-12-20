// Package taproot is the common front-end harness shared by M31 DSLs that use
// the gotreesitter runtime. It provides grammar generation + caching, a CST
// Walker, and one-stop Parse helpers.
//
// The grammar-free core (Walker, blob-only language load, parse-from-blob) lives
// in the taproot/walk subpackage, which depends only on the gotreesitter runtime
// — no grammargen, no grammars registry. A DSL that embeds a pre-generated
// grammar blob should import taproot/walk so it doesn't link the ~200-grammar
// registry. The functions here add the grammargen DSL fallback (build-from-source
// when no blob is present) and re-export walk's Walker for backward compatibility.
//
// The Walker error-leaf finder is lifted from elio/parse/tree.go.
package taproot

import (
	"fmt"
	"sync"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/taproot/walk"
)

// Walker is the CST cursor helper. It is re-exported from taproot/walk so
// existing taproot.Walker / *taproot.Walker references keep working; new code
// that only needs the grammar-free path should import taproot/walk directly.
type Walker = walk.Walker

// NewWalker constructs a Walker for the given language and source.
func NewWalker(lang *gts.Language, src []byte) *walk.Walker {
	return walk.NewWalker(lang, src)
}

// ── grammargen DSL fallback cache ─────────────────────────────────────────────

// langEntry is the per-name generation state. Its Once runs outside genMu,
// so a builder may generate a different (acyclic) grammar nested inside an
// outer generation. A builder requesting its own name deadlocks on that Once.
type langEntry struct {
	once sync.Once
	lang *gts.Language
	err  error
}

var (
	genMu    sync.Mutex
	genCache = map[string]*langEntry{}
)

// Language generates and caches (once per name) the tree-sitter Language for a
// grammar. build is called only on a cache miss.
func Language(name string, build func() *grammargen.Grammar) (*gts.Language, error) {
	return language(name, nil, build)
}

// LanguageFromBlob loads and caches (once per name) the tree-sitter Language
// from blob when possible, falling back to build when blob is empty or corrupt.
// The blob path is grammar-free (delegated to taproot/walk); only the fallback
// pulls grammargen.
func LanguageFromBlob(name string, blob []byte, build func() *grammargen.Grammar) (*gts.Language, error) {
	return language(name, blob, build)
}

func language(name string, blob []byte, build func() *grammargen.Grammar) (*gts.Language, error) {
	var blobErr error
	if len(blob) > 0 {
		lang, err := walk.LanguageFromBlob(name, blob)
		if err == nil && lang != nil {
			return lang, nil
		}
		blobErr = err
	}
	if blobErr != nil && build == nil {
		return nil, fmt.Errorf("load grammar blob %q: %w", name, blobErr)
	}

	genMu.Lock()
	e, ok := genCache[name]
	if !ok {
		e = &langEntry{}
		genCache[name] = e
	}
	genMu.Unlock()

	e.once.Do(func() {
		// Preset a failure before invoking the builder: sync.Once marks
		// itself done even when f panics, so without this a panicking
		// build/generate would cache a false (nil, nil) success. The
		// completed result below overwrites this preset.
		e.err = fmt.Errorf("failed to generate language %q", name)
		if build == nil {
			e.err = fmt.Errorf("no grammar blob or build function for %q", name)
		} else {
			e.lang, _, e.err = grammargen.GenerateLanguageAndBlob(build())
		}
		if e.lang == nil && e.err == nil {
			e.err = fmt.Errorf("failed to generate language %q", name)
		}
	})
	return e.lang, e.err
}

// ── Parse ─────────────────────────────────────────────────────────────────────

// Parse runs the full common DSL parse flow: obtain (or generate+cache) the
// Language for name, then parse src.
//
// It has the same two outcomes as walk.ParseWithLanguage: a completed
// parse returns a root and Walker (with a syntax error when the tree
// has error/missing nodes), while a stopped-early parse returns a nil
// root, a nil Walker, and an error matching
// gts.ErrParseStoppedEarly. Check errors.Is(err,
// gts.ErrParseStoppedEarly) before using root. A language generation
// failure also returns a nil root, a nil Walker, and the error.
func Parse(name string, build func() *grammargen.Grammar, src []byte) (*gts.Node, *walk.Walker, error) {
	lang, err := Language(name, build)
	if err != nil {
		return nil, nil, fmt.Errorf("generate language %q: %w", name, err)
	}
	return walk.ParseWithLanguage(lang, src)
}

// ParseFromBlob is the blob-aware variant of Parse. It obtains the language via
// LanguageFromBlob, then follows the same parse/error flow as Parse:
// a completed parse returns a root and Walker (with a syntax error
// when the tree has error/missing nodes), while a stopped-early parse
// returns a nil root, a nil Walker, and an error matching
// gts.ErrParseStoppedEarly. Check errors.Is(err,
// gts.ErrParseStoppedEarly) before using root. A language load or
// generation failure also returns a nil root, a nil Walker, and the
// error.
func ParseFromBlob(name string, blob []byte, build func() *grammargen.Grammar, src []byte) (*gts.Node, *walk.Walker, error) {
	lang, err := LanguageFromBlob(name, blob, build)
	if err != nil {
		return nil, nil, fmt.Errorf("load language %q: %w", name, err)
	}
	return walk.ParseWithLanguage(lang, src)
}
