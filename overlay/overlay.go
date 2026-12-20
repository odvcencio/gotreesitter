package overlay

import (
	"bytes"
	"errors"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// Document is one file's content and how to parse it.
type Document struct {
	// Language is the grammar used to parse Source. It must not be nil.
	Language *gotreesitter.Language
	// Source is the file content. It must not be modified after Put.
	Source []byte
	// TokenSource optionally builds the token stream for parsing. It is
	// nil for most languages. A document with a TokenSource is always
	// parsed in full: it never shares an ancestor's tree and is never
	// derived incrementally from one, because Go cannot compare two
	// function values to tell whether a base and a view use the same
	// token source. The factory runs while the document's entry is
	// locked; it must not call back into the layer stack.
	TokenSource gotreesitter.TokenSourceFactory
}

// ErrSealed is returned when a sealed layer is asked to change. A layer
// becomes sealed when it is forked.
var ErrSealed = errors.New("overlay: layer is sealed")

// ErrClosed is returned when a closed layer is asked to do work.
var ErrClosed = errors.New("overlay: layer is closed")

// ErrNotFound is returned when a name is absent or deleted in a layer.
var ErrNotFound = errors.New("overlay: document not found")

// ErrNoLanguage is returned when a Document has no language.
var ErrNoLanguage = errors.New("overlay: document has no language")

// ErrNotAncestor is returned when the layer passed as ancestor is
// neither the receiver nor on its parent chain.
var ErrNotAncestor = errors.New("overlay: layer is not an ancestor")

// Stats counts the parses done by one stack of layers (a root layer and
// every layer forked from it share the same counters, and a layer made
// by Flatten shares the counters of the layers it came from, because
// Flatten reuses the same shared state as a fork does).
type Stats struct {
	// Fresh is the number of full parses.
	Fresh uint64
	// Incremental is the number of derivations served through
	// ParseIncremental and kept. The engine may itself parse in full
	// inside that call (an uncertified grammar, a base with errors,
	// edits it cannot describe); it is not a measure of reuse.
	Incremental uint64
	// Reparsed is the number of derivations whose result had a syntax
	// error (or no root) and were parsed again in full instead of
	// being kept.
	Reparsed uint64
	// Shared is the number of documents served by sharing an ancestor's
	// tree with no parse at all.
	Shared uint64
}

// Options configures the root layer created by NewWithOptions. A fork
// inherits its parent's options.
type Options struct {
	// FreshParse, when set, makes every changed file parse fresh from
	// its bytes instead of deriving a tree incrementally from the
	// nearest ancestor version, so a tree depends only on the file's
	// bytes and language. The cost is a full parse per changed file
	// (an unchanged file still shares its ancestor's tree, which in a
	// FreshParse stack is itself a fresh parse of the same bytes).
	// ChangedRanges keeps working: a fresh entry's ranges are computed
	// from the hunks against the comparable ancestor version, as for
	// any other fresh parse. That comparison walks the two trees
	// node by node on copies, so its cost is linear in the size of
	// the trees (about 15 ms on a 54 KB Go file), where the default
	// mode takes well under 1 ms.
	FreshParse bool
}

// sharedState is the state shared by one stack of layers: the parser
// pools and the parse counters. It is created by NewWithOptions and
// shared (not copied) by Fork, so a fork inherits the root's options.
type sharedState struct {
	freshParse  bool
	fresh       atomic.Uint64
	incremental atomic.Uint64
	reparsed    atomic.Uint64
	shared      atomic.Uint64
	// parserReturned counts pooled parsers put back into their
	// pool after a normal parse, and parserDropped counts parsers
	// not returned because the parse panicked or returned an
	// error. They let tests observe the pool without relying on
	// sync.Pool handing a particular parser back (sync.Pool may
	// drop puts at random, especially under -race).
	parserReturned atomic.Uint64
	parserDropped  atomic.Uint64

	mu    sync.Mutex
	pools map[*gotreesitter.Language]*sync.Pool
}

func newSharedState(opts Options) *sharedState {
	return &sharedState{freshParse: opts.FreshParse, pools: make(map[*gotreesitter.Language]*sync.Pool)}
}

// poolFor returns the parser pool for lang, creating it on first use.
// Parsers are created only here, never per layer or per document.
func (s *sharedState) poolFor(lang *gotreesitter.Language) *sync.Pool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pool, ok := s.pools[lang]
	if !ok {
		pool = &sync.Pool{New: func() any {
			return gotreesitter.NewParser(lang)
		}}
		s.pools[lang] = pool
	}
	return pool
}

// parseFresh parses doc.Source in full with a pooled parser. The
// parser goes back to the pool only when the parse returns normally
// (no panic and no error): a parser that panicked or failed mid-parse
// is dropped instead of being reused, so it cannot poison later
// parses. See review3 MINOR 8.
func (s *sharedState) parseFresh(doc Document) (*gotreesitter.Tree, error) {
	pool := s.poolFor(doc.Language)
	parser := pool.Get().(*gotreesitter.Parser)
	returned := false
	defer func() {
		if returned {
			s.parserReturned.Add(1)
			pool.Put(parser)
		} else {
			s.parserDropped.Add(1)
		}
	}()
	var tree *gotreesitter.Tree
	var err error
	if doc.TokenSource != nil {
		tree, err = parser.ParseWithTokenSourceFactory(doc.Source, doc.TokenSource)
	} else {
		tree, err = parser.Parse(doc.Source)
	}
	if err == nil {
		returned = true
	}
	return tree, err
}

// parseIncremental re-parses doc.Source against the edited tree oldTree
// with a pooled parser. Callers only use it for documents without a
// TokenSource. As in parseFresh, the parser returns to the pool only
// on a normal, error-free return; a panic or an error drops it.
func (s *sharedState) parseIncremental(doc Document, oldTree *gotreesitter.Tree) (*gotreesitter.Tree, error) {
	pool := s.poolFor(doc.Language)
	parser := pool.Get().(*gotreesitter.Parser)
	returned := false
	defer func() {
		if returned {
			s.parserReturned.Add(1)
			pool.Put(parser)
		} else {
			s.parserDropped.Add(1)
		}
	}()
	tree, err := parser.ParseIncremental(doc.Source, oldTree)
	if err == nil {
		returned = true
	}
	return tree, err
}

// entryKind says how an entry's tree was obtained.
type entryKind int

const (
	kindNone entryKind = iota
	kindFresh
	kindShared
	kindIncremental
	kindFailed
)

// entry is one document as set by one layer, plus its lazily built
// parse state. The Document and deleted fields never change after the
// entry is published in a layer; the rest is guarded by mu.
type entry struct {
	doc     Document
	deleted bool

	mu sync.Mutex
	// gone is set (without holding mu) by releaseTrees as soon as this
	// entry is replaced or its owning layer releases its trees. A
	// builder that still holds mu checks it when the build finishes
	// and releases what it built instead of keeping it.
	gone atomic.Bool

	tree     *gotreesitter.Tree
	parseErr error
	// borrowed is true when tree belongs to an ancestor entry and must
	// never be released by this entry.
	borrowed bool
	// built reports whether the lazy parse has been attempted.
	built bool
	// dead reports whether this entry's trees have been released (it
	// was replaced or its owning layer was finally released).
	dead bool
	kind entryKind
	// editedCopy is the edited copy of the ancestor tree kept for
	// ChangedRanges after an incremental parse. It is released once
	// the changed ranges have been computed, or by releaseTrees.
	editedCopy *gotreesitter.Tree
	// ranges caches the changed ranges computed from editedCopy.
	ranges         []gotreesitter.Range
	rangesComputed bool
	// hunks holds, for an incremental build, the hunks that turned
	// the base source into this entry's source (old and new byte
	// ranges), and baseEnt references the nearest ancestor entry
	// the tree was derived from. hunksGaveUp is the gave-up answer
	// from that same line diff (spanEditsChecked at build time),
	// kept so ChangedRanges does not run the diff again under the
	// base entry's mutex only to learn whether it gave up. Both are
	// kept so the per-hunk leaf comparison (see
	// hunkLeafContribution) can be computed lazily by the first
	// ChangedRanges call; nothing is copied
	// from the leaves at build time. They are cleared once the
	// changed ranges have been computed.
	hunks       []hunk
	hunksGaveUp bool
	baseEnt     *entry
	// derivedFrom is the entry this tree was derived from
	// incrementally, kept even after hunks/baseEnt are cleared once
	// the changed ranges have been computed. ChangedRangesSince
	// uses it to tell whether DiffChangedRanges (valid only for
	// the incremental reparse of exactly that entry's edited copy)
	// may be used against a given ancestor entry.
	derivedFrom *entry
}

// releaseTrees releases the trees this entry owns and marks the entry
// dead. Borrowed trees are never released. It is idempotent, and it
// releases both handles when the owned tree and the edited copy are
// the same tree (an incremental parse may return its input tree).
func (e *entry) releaseTrees() {
	// Mark the entry gone before waiting for mu: a builder holding mu
	// sees the mark when it finishes and releases what it built, so
	// this call then finds the entry already dead and releases nothing
	// a second time.
	e.gone.Store(true)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.dead {
		return
	}
	e.discardBuiltLocked()
	e.built = false
}

// discardBuiltLocked releases the trees this entry currently holds and
// marks the entry dead. Borrowed trees are never released. e.mu must
// be held. It is the shared tail of releaseTrees and of the end of a
// build that finished after the entry was replaced or released.
func (e *entry) discardBuiltLocked() {
	e.dead = true
	editedCopy := e.editedCopy
	e.editedCopy = nil
	tree := e.tree
	e.tree = nil
	e.parseErr = nil
	e.kind = kindNone
	e.ranges = nil
	e.rangesComputed = false
	e.hunks = nil
	e.hunksGaveUp = false
	e.baseEnt = nil
	e.derivedFrom = nil
	if editedCopy != nil {
		editedCopy.Release()
	}
	if !e.borrowed && tree != nil {
		tree.Release()
	}
	e.borrowed = false
}

// Layer is one view over a set of named documents: its own entries on
// top of its parent's view. A Layer is safe for concurrent use. A
// Layer must be created with New or NewWithOptions; the zero value is
// not usable.
type Layer struct {
	shared *sharedState
	parent *Layer

	mu              sync.Mutex
	entries         map[string]*entry
	sealed          bool
	closed          bool
	openChildren    int
	pendingReleases int
	parentNotified  bool
	// treesReleased reports whether this layer's own trees have been
	// released for good. A closed layer with open children keeps its
	// trees until the last child closes.
	treesReleased bool
}

// New returns a root layer with no documents. It is
// NewWithOptions(Options{}).
func New() *Layer {
	return NewWithOptions(Options{})
}

// NewWithOptions returns a root layer with no documents, configured
// by opts. With opts.FreshParse set, every changed file is parsed
// fresh from its bytes (a full parse per changed file) instead of
// being derived incrementally, so a tree depends only on the file's
// bytes and language; see Options and Tree. A fork inherits the
// options.
func NewWithOptions(opts Options) *Layer {
	return &Layer{
		shared:  newSharedState(opts),
		entries: make(map[string]*entry),
	}
}

// Fork returns a child layer that sees everything l sees. Forking costs
// the same however many documents l has: no tree is copied or parsed.
// Fork seals l, so from then on l.Put and l.Delete return ErrSealed.
// Fork returns ErrClosed if l is closed. The child inherits l's
// options, including Options.FreshParse. Without FreshParse, a tree
// the child derives for a changed file is the result of tree-sitter's
// incremental parse from the ancestor tree and the edit, which for
// rare inputs differs from a fresh parse of the same bytes while both
// are valid parses, exactly as in the pinned C runtime (differential
// test TestCcoreIncrementalFreshWitnessMatchesC in
// cgo_harness/ccore_incremental_fresh_witness_c_test.go); see Tree.
func (l *Layer) Fork() (*Layer, error) {
	if l == nil {
		return nil, ErrClosed
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, ErrClosed
	}
	l.sealed = true
	l.openChildren++
	return &Layer{
		shared:  l.shared,
		parent:  l,
		entries: make(map[string]*entry),
	}, nil
}

// Parent returns the layer l was forked from, or nil for a layer
// made by New, NewWithOptions or Flatten, and for a nil receiver. It
// works on a closed layer: the parent never changes after l is
// created, so no lock is needed to read it.
func (l *Layer) Parent() *Layer {
	if l == nil {
		return nil
	}
	return l.parent
}

// Put sets the content of name in this layer only. It stores the
// document without parsing; parsing is lazy. Put replaces an earlier
// Put or Delete of name in this layer and releases the tree that the
// replaced entry owned. Put returns ErrNoLanguage when doc.Language is
// nil, ErrSealed if the layer is sealed, and ErrClosed if it is closed.
func (l *Layer) Put(name string, doc Document) error {
	if l == nil {
		return ErrClosed
	}
	return l.putEntry(name, &entry{doc: doc})
}

// Delete hides name in this layer and its future children. Delete
// returns ErrSealed if the layer is sealed and ErrClosed if it is
// closed.
func (l *Layer) Delete(name string) error {
	if l == nil {
		return ErrClosed
	}
	return l.putEntry(name, &entry{deleted: true})
}

// putEntry installs ent as this layer's own entry for name, releasing
// the trees of any entry it replaces.
func (l *Layer) putEntry(name string, ent *entry) error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return ErrClosed
	}
	if l.sealed {
		l.mu.Unlock()
		return ErrSealed
	}
	if !ent.deleted && ent.doc.Language == nil {
		l.mu.Unlock()
		return ErrNoLanguage
	}
	old := l.entries[name]
	l.entries[name] = ent
	if old != nil {
		// Mark the replaced entry gone at swap time, before
		// releaseTrees below waits for its mu: a builder still
		// running on it then discards what it built instead of
		// keeping it on a detached entry.
		old.gone.Store(true)
		// Keep this layer (and therefore any parent whose trees old may
		// have borrowed) alive until old.releaseTrees finishes.
		l.pendingReleases++
	}
	l.mu.Unlock()
	if old != nil {
		old.releaseTrees()
		l.mu.Lock()
		l.pendingReleases--
		l.mu.Unlock()
		l.maybeReleaseAndNotify()
	}
	return nil
}

// isClosed reports whether l is closed.
func (l *Layer) isClosed() bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

// lookupEntry returns the layer that owns the nearest entry for name
// (l itself first, then its ancestors) and that entry, or nil if no
// layer in the chain has an entry for name. The entry may be a deletion.
// Ancestor closed flags are ignored: an open layer still sees its
// ancestors' entries even after an ancestor was closed.
func (l *Layer) lookupEntry(name string) (*Layer, *entry) {
	for cur := l; cur != nil; cur = cur.parent {
		cur.mu.Lock()
		ent := cur.entries[name]
		cur.mu.Unlock()
		if ent != nil {
			return cur, ent
		}
	}
	return nil, nil
}

// findAncestorEntry returns the nearest ancestor entry for name and the
// layer that owns it. found is false when no ancestor has an entry.
func (l *Layer) findAncestorEntry(name string) (owner *Layer, ent *entry, found bool) {
	for cur := l.parent; cur != nil; cur = cur.parent {
		cur.mu.Lock()
		ancestor := cur.entries[name]
		cur.mu.Unlock()
		if ancestor != nil {
			return cur, ancestor, true
		}
	}
	return nil, nil, false
}

// Source returns the visible content of name: this layer's entry if it
// has one, else the nearest ancestor's. The returned slice is the
// stored buffer, shared with the trees built from it; it must not be
// modified. Its capacity equals its length, so appending to it cannot
// write into the stored bytes. The second result is false when name
// is absent, deleted, or this layer is closed.
func (l *Layer) Source(name string) ([]byte, bool) {
	if l == nil || l.isClosed() {
		return nil, false
	}
	_, ent := l.lookupEntry(name)
	if ent == nil || ent.deleted {
		return nil, false
	}
	return ent.doc.Source[:len(ent.doc.Source):len(ent.doc.Source)], true
}

// Document returns the document visible under name in this layer:
// its Language, Source and TokenSource exactly as they were Put,
// without parsing. It is the promotion accessor: a coordinator
// reads a worker's Document and Puts it into another layer, so each
// file keeps its own language (and token source). The second result
// is false when name is absent or deleted in this layer's view, or
// this layer is closed or nil (the same precedence as Tree, which
// reports ErrClosed before ErrNotFound). The returned Document
// shares the stored Source buffer, which must not be modified; its
// Source capacity equals its length, so appending to it cannot write
// into the stored bytes.
func (l *Layer) Document(name string) (Document, bool) {
	if l == nil || l.isClosed() {
		return Document{}, false
	}
	_, ent := l.lookupEntry(name)
	if ent == nil || ent.deleted {
		return Document{}, false
	}
	doc := ent.doc
	doc.Source = doc.Source[:len(doc.Source):len(doc.Source)]
	return doc, true
}

// Tree returns the visible syntax tree of name, parsing on first use.
// The tree is shared and read-only: the caller must not Edit or Release
// it, and takes tree.Copy() to keep it longer or to change it. The tree
// stays valid until this layer is closed, or the layer that set the
// document replaces it. Tree returns ErrNotFound when name is absent or
// deleted, and ErrClosed when this layer is closed.
//
// A derived tree is what tree-sitter's incremental parse produces
// from the base tree and the edit. For rare inputs it differs from a
// fresh parse of the same bytes while both are valid parses, exactly
// as in the pinned C runtime (differential test
// TestCcoreIncrementalFreshWitnessMatchesC in
// cgo_harness/ccore_incremental_fresh_witness_c_test.go specifies
// this behaviour for the Make and JavaScript witnesses). Set
// Options.FreshParse (see NewWithOptions) when a tree must depend on
// the file's bytes and language alone; that costs a full parse per
// changed file. Two fallback rules still apply in the default mode:
// a file is not derived from a base tree whose root has a syntax
// error (or no root), and if an incremental derivation produces a
// tree with syntax errors (or no root), it is discarded and the
// document is parsed in full instead, so a view of a file with syntax
// errors costs a full parse. A tree whose parse stopped early (see
// Tree.ParseStopReason in the root package) is cached and returned
// with a nil error, as Parser.Parse does.
func (l *Layer) Tree(name string) (*gotreesitter.Tree, error) {
	if l == nil || l.isClosed() {
		return nil, ErrClosed
	}
	retries := 0
	for {
		owner, ent := l.lookupEntry(name)
		if ent == nil || ent.deleted {
			return nil, ErrNotFound
		}
		tree, err, detached := owner.ensureEntryTree(ent, name)
		if detached {
			if l.isClosed() {
				return nil, ErrClosed
			}
			retries++
			if retries > 8 {
				runtime.Gosched()
			}
			continue
		}
		if tree == nil {
			if err != nil {
				return nil, err
			}
			return nil, ErrNotFound
		}
		return tree, err
	}
}

// ensureEntryTree builds ent's tree if needed and returns it. The
// boolean result reports whether ent was detached (replaced or
// released) while the caller was resolving it.
func (l *Layer) ensureEntryTree(ent *entry, name string) (*gotreesitter.Tree, error, bool) {
	ent.mu.Lock()
	defer ent.mu.Unlock()
	if ent.dead || ent.gone.Load() {
		return nil, nil, true
	}
	if !ent.built {
		l.buildEntryLocked(ent, name)
	}
	if ent.dead {
		return nil, nil, true
	}
	return ent.tree, ent.parseErr, false
}

// buildEntryLocked lazily builds ent's tree. ent.mu must be held and
// the entry must not be built or dead yet. If the entry was replaced
// or released while the build was running (releaseTrees marked it
// gone before waiting for mu), whatever the build produced is
// released here instead of being kept on a detached entry.
func (l *Layer) buildEntryLocked(ent *entry, name string) {
	l.buildEntryLockedInner(ent, name)
	if ent.gone.Load() {
		ent.discardBuiltLocked()
	}
}

func (l *Layer) buildEntryLockedInner(ent *entry, name string) {
	baseLayer, baseEnt, found := l.findAncestorEntry(name)
	// A base is usable only when neither side has a TokenSource: Go
	// cannot compare two function values, so the package cannot know
	// that a base and a view use the same token source. When either
	// side has one, do not share and do not derive; parse fresh.
	usable := found && !baseEnt.deleted &&
		baseEnt.doc.Language == ent.doc.Language &&
		baseEnt.doc.TokenSource == nil && ent.doc.TokenSource == nil
	if usable {
		switch {
		case l.shared.freshParse && !bytes.Equal(baseEnt.doc.Source, ent.doc.Source):
			// Options.FreshParse: parse only this changed file
			// fresh from its bytes (fall through below) without
			// building the base tree first. The base is parsed
			// later only if ChangedRanges or ChangedRangesSince
			// needs it. ChangedRanges still works for the fresh
			// entry.
		case bytes.Equal(baseEnt.doc.Source, ent.doc.Source):
			baseTree, baseErr, detached := baseLayer.ensureEntryTree(baseEnt, name)
			if detached || baseErr != nil || baseTree == nil {
				// No usable base tree; fall through to a fresh parse.
				break
			}
			// Borrow the base tree only while holding baseEnt.mu
			// (ent.mu is already held by the caller, so the lock
			// order stays descendant entry before ancestor entry):
			// a Close cascade or a swap that released the base entry
			// first is seen here as dead/gone/a different tree, and
			// the caller falls back to a fresh parse instead of
			// keeping a released tree.
			borrowed := func() bool {
				baseEnt.mu.Lock()
				defer baseEnt.mu.Unlock()
				if baseEnt.dead || baseEnt.gone.Load() || baseEnt.tree != baseTree {
					return false
				}
				ent.tree = baseTree
				ent.borrowed = true
				ent.built = true
				ent.kind = kindShared
				return true
			}()
			if !borrowed {
				break
			}
			l.shared.shared.Add(1)
			return
		default:
			baseTree, baseErr, detached := baseLayer.ensureEntryTree(baseEnt, name)
			// Read the base tree's error flag only while holding
			// baseEnt.mu (descendant entry ent.mu is held by the
			// caller). ensureEntryTree returned without that lock,
			// and a concurrent Close of a replaced descendant entry
			// (whose release does not wait for this builder, because
			// the entry is no longer in its layer's map) can cascade
			// to releaseTrees on baseEnt, which releases baseTree
			// under baseEnt.mu. Reading HasError without the lock
			// raced that release (d8-race-overlay.log). If the base
			// entry was released or replaced first, usableBase is
			// false and the caller falls through to a fresh parse.
			usableBase, baseHasError := false, false
			if !detached && baseErr == nil && baseTree != nil {
				usableBase, baseHasError = baseTreeHasError(baseEnt, baseTree)
			}
			switch {
			case !usableBase:
				// No usable base tree; fall through to a fresh parse.
			case baseHasError:
				// Do not derive from a base tree with a syntax error (or no
				// root): parse the changed file fresh instead (fall
				// through below). See review3 MINOR 5.
			default:
				if l.buildIncrementalLocked(ent, baseEnt) {
					return
				}
				// Incremental derivation failed; fall through to fresh.
			}
		}
	}
	l.buildFreshLocked(ent)
}

// baseTreeHasError reports whether baseTree has no root or a root
// with a syntax error, reading the tree only while holding
// baseEnt.mu. The caller must not hold baseEnt.mu (the descendant
// entry's mutex may be held, as elsewhere). usable is false when the
// base entry is dead/gone or no longer holds baseTree, in which case
// the caller must not use baseTree at all: a concurrent releaseTrees
// released it under baseEnt.mu, so reading it without the lock would
// race that release. The mutex is unlocked with defer.
func baseTreeHasError(baseEnt *entry, baseTree *gotreesitter.Tree) (usable, hasError bool) {
	baseEnt.mu.Lock()
	defer baseEnt.mu.Unlock()
	if baseEnt.dead || baseEnt.gone.Load() || baseTree == nil || baseEnt.tree != baseTree {
		return false, false
	}
	root := baseTree.RootNode()
	return true, root == nil || root.HasError()
}

// treeCopyHook, when non-nil, replaces Tree.Copy for the snapshot
// copies taken under the entry locks below. It is nil in production
// and set only by tests in this package, to make a copy panic and
// so check that an earlier copy is still released on that path.
var treeCopyHook func(*gotreesitter.Tree) *gotreesitter.Tree

func snapshotTreeCopy(t *gotreesitter.Tree) *gotreesitter.Tree {
	if treeCopyHook != nil {
		return treeCopyHook(t)
	}
	return t.Copy()
}

// snapshotEntryTrees copies ancEnt's tree and descEnt's tree while
// holding both entry locks (descendant entry before ancestor entry,
// as elsewhere), checking both entries still alive with trees. The
// caller must hold neither lock. The copies are retains, so callers
// may release both locks and walk the copies while the stored trees
// are concurrently released: walking a copy, whose Node children are
// interned in the copy's own owner, also keeps no Node objects on the
// stored trees (rev-ov5 MAJOR 2). The caller must Release both copies.
// If the second Copy panics, the first copy is released on the way
// out (the committed flag keeps the normal path handing both copies
// to the caller); the deferred unlocks still run.
func snapshotEntryTrees(descEnt, ancEnt *entry) (oldCopy, newCopy *gotreesitter.Tree, ok bool) {
	if descEnt == ancEnt {
		descEnt.mu.Lock()
		defer descEnt.mu.Unlock()
		if descEnt.dead || descEnt.gone.Load() || descEnt.tree == nil {
			return nil, nil, false
		}
		oldC := snapshotTreeCopy(descEnt.tree)
		var newC *gotreesitter.Tree
		committed := false
		defer func() {
			if committed {
				return
			}
			if oldC != nil {
				oldC.Release()
			}
			if newC != nil {
				newC.Release()
			}
		}()
		newC = snapshotTreeCopy(descEnt.tree)
		if oldC == nil || newC == nil {
			return nil, nil, false
		}
		oldCopy, newCopy, ok = oldC, newC, true
		committed = true
		return oldCopy, newCopy, true
	}
	descEnt.mu.Lock()
	defer descEnt.mu.Unlock()
	if descEnt.dead || descEnt.gone.Load() || descEnt.tree == nil {
		return nil, nil, false
	}
	ancEnt.mu.Lock()
	defer ancEnt.mu.Unlock()
	if ancEnt.dead || ancEnt.gone.Load() || ancEnt.tree == nil {
		return nil, nil, false
	}
	oldC := snapshotTreeCopy(ancEnt.tree)
	var newC *gotreesitter.Tree
	committed := false
	defer func() {
		if committed {
			return
		}
		if oldC != nil {
			oldC.Release()
		}
		if newC != nil {
			newC.Release()
		}
	}()
	newC = snapshotTreeCopy(descEnt.tree)
	if oldC == nil || newC == nil {
		return nil, nil, false
	}
	oldCopy, newCopy, ok = oldC, newC, true
	committed = true
	return oldCopy, newCopy, true
}

// copyBaseTree copies baseEnt's tree while holding baseEnt.mu,
// after checking that the entry is not dead and its tree is
// non-nil. Holding mu serialises the copy against releaseTrees on
// the base entry (lock order stays descendant entry -> ancestor
// entry), so the copy can never run on a tree another goroutine has
// released: a Put that swapped the base entry out, or a Close chain
// that released the ancestor's trees while this build was under
// way, either finishes releasing before the copy (the dead check
// then fails and the caller falls back to a fresh parse) or waits
// for the copy and releases only the original, which the copy
// retains. The mutex is unlocked with defer, so a panic from Copy
// cannot leave it held.
func copyBaseTree(baseEnt *entry) *gotreesitter.Tree {
	baseEnt.mu.Lock()
	defer baseEnt.mu.Unlock()
	if baseEnt.dead || baseEnt.tree == nil {
		return nil
	}
	return baseEnt.tree.Copy()
}

// buildIncrementalLocked derives ent's tree from the tree of
// baseEnt. It reports whether derivation succeeded; on failure the
// edited copy (and any partial result) has been released and the
// caller falls back to a fresh parse. A derivation whose result has
// syntax errors (or no root) is also rejected and counted in
// Stats.Reparsed, and the caller falls back to a fresh parse: an
// incremental result with errors may differ from a fresh parse of the
// same bytes, so an error view is served by the fresh parse. The
// caller likewise does not derive at all from a base whose root has
// a syntax error (or no root), or in a FreshParse stack (see
// buildEntryLockedInner). A clean derived result is kept as the
// incremental parse produced it, even where that differs from a
// fresh parse, exactly as in the pinned C runtime.
func (l *Layer) buildIncrementalLocked(ent *entry, baseEnt *entry) bool {
	hunks, hunksGaveUp := spanEditsChecked(baseEnt.doc.Source, ent.doc.Source)
	if len(hunks) == 0 {
		return false
	}
	edits, _ := hunkInputEdits(baseEnt.doc.Source, ent.doc.Source, hunks)
	cp := copyBaseTree(baseEnt)
	if cp == nil {
		return false
	}
	// The edited copy is handed to the entry only on success;
	// release it (and any partial result) on every other path,
	// including a panic from the engine.
	var newTree *gotreesitter.Tree
	handedOff := false
	defer func() {
		if handedOff {
			return
		}
		if newTree != nil && newTree != cp {
			newTree.Release()
		}
		cp.Release()
	}()
	// Apply the edits from the last hunk to the first, so each edit's
	// old-side coordinates are its position in the old file.
	for i := len(edits) - 1; i >= 0; i-- {
		cp.Edit(edits[i])
	}
	var err error
	newTree, err = l.shared.parseIncremental(ent.doc, cp)
	if err != nil || newTree == nil {
		return false
	}
	if root := newTree.RootNode(); root == nil || root.HasError() {
		l.shared.reparsed.Add(1)
		return false
	}
	// Keep only what the lazy ChangedRanges computation needs: the
	// hunks, a reference to the base entry (whose tree and source
	// the first ChangedRanges call reads under the base entry's
	// mutex), the edited copy and the new tree. No leaf is copied
	// here, so deriving a view stays cheap.
	ent.tree = newTree
	ent.editedCopy = cp
	ent.hunks = hunks
	ent.hunksGaveUp = hunksGaveUp
	ent.baseEnt = baseEnt
	ent.derivedFrom = baseEnt
	ent.borrowed = false
	ent.built = true
	ent.kind = kindIncremental
	l.shared.incremental.Add(1)
	handedOff = true
	return true
}

// buildFreshLocked parses ent's document in full and stores the tree,
// or the parse error when no tree could be produced.
func (l *Layer) buildFreshLocked(ent *entry) {
	tree, err := l.shared.parseFresh(ent.doc)
	l.shared.fresh.Add(1)
	ent.built = true
	ent.borrowed = false
	ent.tree = tree
	ent.parseErr = err
	if tree == nil {
		ent.kind = kindFailed
		if ent.parseErr == nil {
			ent.parseErr = errors.New("overlay: parser returned no tree")
		}
		return
	}
	ent.kind = kindFresh
}

// ChangedRanges returns sorted, non-overlapping byte ranges in this
// view's text covering every difference from the compared ancestor
// version of name: every byte that differs from the ancestor
// version lies in a range; every node in this view's tree with no
// counterpart in the ancestor tree lies in or touches a range; for
// a node whose extent moved at one edge, the bytes of that edge
// difference (not the whole node) lie in a range; and the place
// where an old node vanished lies in a range. Ranges may be wider
// than the change itself. The result is sorted by StartByte and
// merged where ranges overlap or touch.
//
// It returns nil only when the two versions have equal bytes
// (including when this layer did not change the name, or changed it
// to identical bytes). A whitespace-only edit is not nil: text
// inside a string, comment or other token without visible children
// cannot be told from padding through the public tree API, so
// whitespace changes are reported like any other change. A deletion
// that touches no token is reported as a zero-width range at the
// deletion point.
//
// For each tightened hunk (old range, new range) the hunk's new
// range is widened first to the full extent of every childless
// visible node it overlaps or touches in either tree, then only to
// nodes overlapping (not merely touching) a widened window edge,
// mapping old offsets to new offsets through the hunks, for at most
// a fixed number of rounds (see computeHunkChangedRanges). The result is the union of those widened hunk ranges,
// the structural changes between the two trees (DiffChangedRanges
// for an entry derived incrementally from the compared ancestor,
// whose tree is the incremental reparse of that ancestor's edited
// copy; structuralChangedRanges for an entry parsed in full), and the
// per-hunk leaf-sequence ranges (strip the common prefix and suffix
// by symbol and text from the leaves touching the widened windows;
// a hunk touching more than 100000 leaves instead contributes its
// whole widened new range). A view whose tree has syntax errors
// gets real ranges by this same rule when a comparable ancestor
// version exists, not the whole document. The whole document is
// returned when there is no comparable ancestor version (name is
// new, the ancestor deleted it, the language differs, or either
// side has a TokenSource), when the base entry is no longer usable
// at compute time, or when the line diff gave up under its existing
// size caps (the 2000-line window and 256 distance caps in
// spanEdits).
//
// The computation is lazy (Tree does not collect leaves) and the
// result is cached on the entry; later calls return the cached
// result. It copies both trees under their entry mutexes
// (descendant entry before ancestor entry, as elsewhere) and walks
// only the copies, with no entry lock held.
// ChangedRanges returns ErrNotFound if name is not visible and
// ErrClosed if this layer is closed.
func (l *Layer) ChangedRanges(name string) ([]gotreesitter.Range, error) {
	if l == nil || l.isClosed() {
		return nil, ErrClosed
	}
	for {
		owner, ent := l.lookupEntry(name)
		if ent == nil || ent.deleted {
			return nil, ErrNotFound
		}
		if owner != l {
			return nil, nil
		}
		ranges, err, detached := l.changedRangesForEntry(ent, name)
		if !detached {
			return ranges, err
		}
		if l.isClosed() {
			return nil, ErrClosed
		}
	}
}

// changedRangesForEntry computes (once) and returns the changed ranges
// for an entry owned by l, building its tree first if needed. The
// boolean result reports whether the entry was detached.
func (l *Layer) changedRangesForEntry(ent *entry, name string) ([]gotreesitter.Range, error, bool) {
	ent.mu.Lock()
	defer ent.mu.Unlock()
	if ent.dead || ent.gone.Load() {
		return nil, nil, true
	}
	if !ent.built {
		l.buildEntryLocked(ent, name)
	}
	if ent.dead {
		return nil, nil, true
	}
	if ent.tree == nil {
		return nil, ent.parseErr, false
	}
	switch ent.kind {
	case kindShared:
		return nil, nil, false
	case kindIncremental:
		if !ent.rangesComputed {
			// A hunk can change bytes inside a token without
			// changing structure or any visible leaf (text in a
			// string, comment or other token without visible
			// children), and a changed visible token can extend
			// just past the hunk window, so union in the widened
			// per-hunk ranges from the lazy leaf comparison.
			// computeIncrementalChangedRanges snapshots copies of
			// the trees under the entry locks and walks only the
			// copies, so ent.mu is released while it runs (Tree on
			// this view and derivations from the base do not wait
			// for the walk, and no Node is interned on a stored
			// tree). The closure's deferred Lock re-acquires ent.mu
			// even if the computation panics, so the deferred Unlock
			// at the top of this function always matches a held lock.
			ent.mu.Unlock()
			var ranges []gotreesitter.Range
			func() {
				defer ent.mu.Lock()
				ranges = computeIncrementalChangedRanges(ent)
			}()
			if ent.dead || ent.gone.Load() {
				return nil, nil, true
			}
			if !ent.rangesComputed {
				ent.ranges = ranges
				ent.rangesComputed = true
				ent.hunks = nil
				ent.hunksGaveUp = false
				ent.baseEnt = nil
				if ent.editedCopy != nil {
					cp := ent.editedCopy
					ent.editedCopy = nil
					cp.Release()
				}
			}
		}
		if len(ent.ranges) == 0 {
			return nil, nil, false
		}
		out := make([]gotreesitter.Range, len(ent.ranges))
		copy(out, ent.ranges)
		return out, nil, false
	case kindFresh:
		// A fresh parse does not by itself mean the whole
		// document changed: a view whose tree has syntax errors
		// is parsed in full, but a comparable ancestor version
		// still determines real ranges by the same hunk rule.
		// With no comparable ancestor (or a gave-up line diff)
		// freshChangedRanges returns the whole document.
		if !ent.rangesComputed {
			// As in the incremental case: freshChangedRanges locks
			// itself only to snapshot copies of both trees, then
			// walks the copies with no entry lock held. The
			// closure's deferred Lock re-acquires ent.mu even on a
			// panic, matching the deferred Unlock above.
			ent.mu.Unlock()
			var ranges []gotreesitter.Range
			func() {
				defer ent.mu.Lock()
				ranges = l.freshChangedRanges(ent, name)
			}()
			if ent.dead || ent.gone.Load() {
				return nil, nil, true
			}
			if !ent.rangesComputed {
				ent.ranges = ranges
				ent.rangesComputed = true
			}
		}
		if len(ent.ranges) == 0 {
			return nil, nil, false
		}
		out := make([]gotreesitter.Range, len(ent.ranges))
		copy(out, ent.ranges)
		return out, nil, false
	default:
		return []gotreesitter.Range{wholeDocumentRange(ent.doc.Source)}, nil, false
	}
}

// freshChangedRanges computes changed ranges for an entry parsed
// in full (kindFresh) from its nearest comparable ancestor version.
// ent.mu must not be held: it locks ent and the base entry only to
// snapshot copies of both trees (snapshotEntryTrees, descendant
// entry before ancestor entry), then runs the leaf and structural
// walks on the copies with no entry lock held and releases the
// copies. Walking copies also keeps every interned Node in the
// copies, never in the stored trees. A fresh parse alone does not mean the whole
// document changed: a view whose tree has syntax errors is parsed
// in full, yet the hunks and both trees still determine real
// ranges by the same rule as an incremental entry. The whole
// document is returned when there is no comparable ancestor version
// (none found, ancestor deleted, languages differ, or either side
// has a TokenSource), when the line diff gave up under its size
// caps, or when the ancestor entry is no longer usable. The
// structural comparison is structuralChangedRanges, not
// DiffChangedRanges: this entry's tree was parsed in full, not
// derived by an incremental reparse of an edited copy of the base
// tree, so the core diff route would be unsound. With equal bytes
// in a default-mode stack the two trees can still differ, so they
// are compared structurally with no hunks; with FreshParse a tree
// depends only on bytes and language, so equal bytes give nil.
func (l *Layer) freshChangedRanges(ent *entry, name string) []gotreesitter.Range {
	whole := []gotreesitter.Range{wholeDocumentRange(ent.doc.Source)}
	owner, baseEnt, found := l.findAncestorEntry(name)
	if !found || baseEnt == nil || baseEnt.deleted ||
		baseEnt.doc.Language != ent.doc.Language ||
		baseEnt.doc.TokenSource != nil || ent.doc.TokenSource != nil {
		return whole
	}
	var hunks []hunk
	if bytes.Equal(baseEnt.doc.Source, ent.doc.Source) {
		if l.shared.freshParse {
			return nil
		}
		// Default mode with equal bytes: the trees may still
		// differ. Compare them structurally with no hunks below.
	} else {
		var gaveUp bool
		hunks, gaveUp = spanEditsChecked(baseEnt.doc.Source, ent.doc.Source)
		if gaveUp || len(hunks) == 0 {
			return whole
		}
	}
	baseTree, _, detached := owner.ensureEntryTree(baseEnt, name)
	if detached || baseTree == nil {
		return whole
	}
	oldCopy, newCopy, ok := snapshotEntryTrees(ent, baseEnt)
	if !ok {
		return whole
	}
	defer oldCopy.Release()
	defer newCopy.Release()
	oldSource := baseEnt.doc.Source
	var all []gotreesitter.Range
	if len(hunks) > 0 {
		all = append(all, computeHunkChangedRanges(oldCopy, newCopy, oldSource, ent.doc.Source, hunks)...)
	}
	all = append(all, structuralChangedRanges(oldCopy, newCopy, oldSource, ent.doc.Source, hunks)...)
	return mergeChangedRanges(all)
}

// ChangedRangesSince returns the ranges of name's document in l
// whose syntax differs from name's document in ancestor, in the
// coordinates of l's document, with the same meaning and merging as
// ChangedRanges. The ancestor may be any layer on l's parent chain
// (l itself included); the computation uses only the two documents'
// trees and the byte hunks between their sources (see
// computeHunkChangedRanges), never the intermediate layers' ranges,
// and the result is not cached on the entry because the ancestor
// varies. When ancestor is l's parent and l's tree was derived
// incrementally from the ancestor's entry, the result equals
// ChangedRanges(name) (including when l did not put name, where both
// are nil because the visible documents are then the same); in
// every other case (a chain of two or more layers, Options.FreshParse,
// or a view parsed in full) the two trees are compared node by node
// with structuralChangedRanges, which is sound for any two trees of
// the same language. DiffChangedRanges is used only when l's tree
// is the incremental reparse of exactly the ancestor entry's edited
// copy (the entry recorded as derivedFrom), the one case where its
// core route is sound. With equal bytes, nil is returned only when
// both layers resolve to the same stored entry or the stack uses
// FreshParse and neither document has a token source; otherwise
// (without FreshParse two documents with equal bytes can still
// have different trees) the trees are compared structurally with
// no hunks. When name is visible in l but not in ancestor, when the
// languages differ, when either side has a TokenSource, when the
// line diff gives up under its size caps, or when the ancestor
// entry is no longer usable, the whole document is returned, the
// same convention ChangedRanges uses for a document that is new in
// a layer. Except that a build or parse error of this layer's
// document is returned instead (as ChangedRanges does) when the
// document's tree cannot be built at all. It returns ErrNotFound if name is not visible in l,
// ErrNotAncestor if ancestor is neither l nor on its parent chain,
// and ErrClosed if l is closed. A closed ancestor is accepted as
// long as l is open: Close releases a layer's trees only when it
// is closed and has no open children (see Close), and Fork counts
// each child, so while l is open every layer on its chain keeps
// its entries and trees.
func (l *Layer) ChangedRangesSince(ancestor *Layer, name string) ([]gotreesitter.Range, error) {
	if l == nil || l.isClosed() {
		return nil, ErrClosed
	}
	if ancestor == nil {
		return nil, ErrNotAncestor
	}
	isAncestor := false
	for cur := l; cur != nil; cur = cur.parent {
		if cur == ancestor {
			isAncestor = true
			break
		}
	}
	if !isAncestor {
		return nil, ErrNotAncestor
	}
	for {
		if l.isClosed() {
			return nil, ErrClosed
		}
		ownerL, entL := l.lookupEntry(name)
		if entL == nil || entL.deleted {
			return nil, ErrNotFound
		}
		// Build entL's tree first, holding no lock, exactly as Tree
		// does through ensureEntryTree on the owning layer. Every
		// early return below (name missing in the ancestor, the
		// languages differing, a TokenSource on either side, a
		// gave-up line diff, and the nil shortcuts) then reports a
		// build or parse error of this layer's document the way
		// ChangedRanges does -- ChangedRanges builds the entry
		// tree first and returns its parse error when no tree was
		// produced -- instead of returning a whole-document range
		// (or nil shortcuts) with a nil error for a document whose
		// TokenSource factory, say, fails (rev-ov5 NIT 1).
		treeL, errL, detachedL := ownerL.ensureEntryTree(entL, name)
		if detachedL {
			if l.isClosed() {
				return nil, ErrClosed
			}
			continue
		}
		if treeL == nil {
			if errL != nil {
				return nil, errL
			}
			return []gotreesitter.Range{wholeDocumentRange(entL.doc.Source)}, nil
		}
		ownerA, entA := ancestor.lookupEntry(name)
		if entA == nil || entA.deleted {
			return []gotreesitter.Range{wholeDocumentRange(entL.doc.Source)}, nil
		}
		if entL == entA {
			return nil, nil
		}
		if entA.doc.Language != entL.doc.Language ||
			entA.doc.TokenSource != nil || entL.doc.TokenSource != nil {
			return []gotreesitter.Range{wholeDocumentRange(entL.doc.Source)}, nil
		}
		var hunks []hunk
		if bytes.Equal(entA.doc.Source, entL.doc.Source) {
			if l.shared.freshParse {
				// Languages match and neither side has a token
				// source (checked above), so a fresh tree depends
				// only on the equal bytes: nil. The same-entry
				// case already returned nil above.
				return nil, nil
			}
			// Equal bytes without FreshParse: the trees may
			// still differ; compare them structurally with no
			// hunks below.
		} else {
			var gaveUp bool
			hunks, gaveUp = spanEditsChecked(entA.doc.Source, entL.doc.Source)
			if gaveUp || len(hunks) == 0 {
				return []gotreesitter.Range{wholeDocumentRange(entL.doc.Source)}, nil
			}
		}
		// Build the ancestor tree next, holding no lock, exactly as
		// Tree does through ensureEntryTree on the owning layer.
		// (entL's tree was built at the top of the loop.)
		treeA, _, detachedA := ownerA.ensureEntryTree(entA, name)
		if detachedA || treeA == nil {
			return []gotreesitter.Range{wholeDocumentRange(entL.doc.Source)}, nil
		}
		// Snapshot copies of both trees under their entry locks
		// (descendant entry before ancestor entry; the snapshot
		// closure's deferred unlocks run even if a Copy panics, so
		// no entry lock can leak), including a third copy of the
		// ancestor tree for the derived case below. The leaf,
		// structural and diff walks then run on the copies with no
		// entry lock held, and the copies are released when the
		// compute closure returns, so no Node is interned on the
		// stored trees and no Tree or derivation waits for the
		// walk (rev-ov5 MAJOR 2 / MINOR 1).
		type sinceSnapshot struct {
			oldCopy  *gotreesitter.Tree
			newCopy  *gotreesitter.Tree
			edited   *gotreesitter.Tree
			derived  bool
			whole    bool
			detached bool
		}
		snap := func() sinceSnapshot {
			entL.mu.Lock()
			defer entL.mu.Unlock()
			if entL.dead || entL.gone.Load() || entL.tree == nil {
				return sinceSnapshot{detached: true}
			}
			derived := entL.kind == kindIncremental && entL.derivedFrom == entA
			entA.mu.Lock()
			defer entA.mu.Unlock()
			if entA.dead || entA.gone.Load() || entA.tree == nil {
				return sinceSnapshot{whole: true}
			}
			oldCopy := snapshotTreeCopy(entA.tree)
			var newCopy, edited *gotreesitter.Tree
			// Release every copy made so far if a later Copy
			// panics (or returns nil below); committed keeps
			// the copies handed to the caller in sinceSnapshot.
			committed := false
			defer func() {
				if committed {
					return
				}
				if oldCopy != nil {
					oldCopy.Release()
				}
				if newCopy != nil {
					newCopy.Release()
				}
				if edited != nil {
					edited.Release()
				}
			}()
			newCopy = snapshotTreeCopy(entL.tree)
			if derived {
				edited = snapshotTreeCopy(entA.tree)
			}
			if oldCopy == nil || newCopy == nil || (derived && edited == nil) {
				return sinceSnapshot{whole: true}
			}
			committed = true
			return sinceSnapshot{oldCopy: oldCopy, newCopy: newCopy, edited: edited, derived: derived}
		}()
		if snap.detached {
			if l.isClosed() {
				return nil, ErrClosed
			}
			continue
		}
		ranges := func() []gotreesitter.Range {
			defer func() {
				if snap.oldCopy != nil {
					snap.oldCopy.Release()
				}
				if snap.newCopy != nil {
					snap.newCopy.Release()
				}
				if snap.edited != nil {
					snap.edited.Release()
				}
			}()
			whole := []gotreesitter.Range{wholeDocumentRange(entL.doc.Source)}
			if snap.whole {
				return whole
			}
			if snap.derived {
				// l's tree is the incremental reparse of exactly
				// this ancestor entry's edited copy: the one
				// case where DiffChangedRanges is sound.
				hunkChanged := computeHunkChangedRanges(snap.oldCopy, snap.newCopy, entA.doc.Source, entL.doc.Source, hunks)
				edits, _ := hunkInputEdits(entA.doc.Source, entL.doc.Source, hunks)
				for i := len(edits) - 1; i >= 0; i-- {
					snap.edited.Edit(edits[i])
				}
				all := gotreesitter.DiffChangedRanges(snap.edited, snap.newCopy)
				all = append(all, hunkChanged...)
				return mergeChangedRanges(all)
			}
			// Every other case: compare the two trees node by
			// node. entL's tree is not an incremental reparse of
			// an edited copy of entA (it was derived through
			// intermediate entries, parsed in full, or shared),
			// so DiffChangedRanges on an edited copy of entA
			// would skip real differences outside the hunks.
			var all []gotreesitter.Range
			if len(hunks) > 0 {
				all = append(all, computeHunkChangedRanges(snap.oldCopy, snap.newCopy, entA.doc.Source, entL.doc.Source, hunks)...)
			}
			all = append(all, structuralChangedRanges(snap.oldCopy, snap.newCopy, entA.doc.Source, entL.doc.Source, hunks)...)
			return mergeChangedRanges(all)
		}()
		return ranges, nil
	}
}

// computeIncrementalChangedRanges computes the changed ranges for
// an incremental entry: the per-hunk leaf ranges plus
// DiffChangedRanges on the edited copy, as the caller previously
// computed inline. ent.mu must not be held. It locks ent.mu only to
// snapshot copies of ent's tree and edited copy (and the hunks and
// base entry reference), locks the base entry's mutex only to
// snapshot a copy of the base tree (descendant entry before
// ancestor entry, as in copyBaseTree, unlocked with defer inside a
// closure so a panic cannot leave it held -- rev-ov5 MINOR 2), then
// runs both walks on the copies with no entry lock held and
// releases them. The whole document is returned when no base entry
// was stored, the base entry is no longer usable, or the line diff
// gave up under its size caps; that answer was stored on the entry
// at build time (hunksGaveUp), so the diff is not run again under
// the base entry's mutex.
func computeIncrementalChangedRanges(ent *entry) []gotreesitter.Range {
	whole := []gotreesitter.Range{wholeDocumentRange(ent.doc.Source)}
	entSource := ent.doc.Source
	var hunks []hunk
	var hunksGaveUp bool
	var baseEnt *entry
	var editedCopy, newCopy *gotreesitter.Tree
	snapshotOK := func() bool {
		ent.mu.Lock()
		defer ent.mu.Unlock()
		if ent.dead || ent.gone.Load() || ent.tree == nil {
			return false
		}
		hunks = append([]hunk(nil), ent.hunks...)
		hunksGaveUp = ent.hunksGaveUp
		baseEnt = ent.baseEnt
		if ent.editedCopy != nil {
			editedCopy = snapshotTreeCopy(ent.editedCopy)
			if editedCopy == nil {
				return false
			}
		}
		// Release the edited copy if the second Copy below
		// panics (or returns nil); committed keeps both copies
		// for the caller of this closure on the normal path.
		committed := false
		defer func() {
			if committed {
				return
			}
			if editedCopy != nil {
				editedCopy.Release()
			}
			if newCopy != nil {
				newCopy.Release()
			}
		}()
		newCopy = snapshotTreeCopy(ent.tree)
		if newCopy == nil {
			return false
		}
		committed = true
		return true
	}()
	if !snapshotOK {
		return whole
	}
	defer func() {
		if editedCopy != nil {
			editedCopy.Release()
		}
		if newCopy != nil {
			newCopy.Release()
		}
	}()
	if baseEnt == nil || len(hunks) == 0 || hunksGaveUp {
		return whole
	}
	oldCopy, baseSource, usable := func() (*gotreesitter.Tree, []byte, bool) {
		baseEnt.mu.Lock()
		defer baseEnt.mu.Unlock()
		if baseEnt.dead || baseEnt.gone.Load() || baseEnt.tree == nil {
			return nil, nil, false
		}
		cp := snapshotTreeCopy(baseEnt.tree)
		if cp == nil {
			return nil, nil, false
		}
		return cp, baseEnt.doc.Source, true
	}()
	if oldCopy != nil {
		defer oldCopy.Release()
	}
	if !usable {
		return whole
	}
	changed := computeHunkChangedRanges(oldCopy, newCopy, baseSource, entSource, hunks)
	var all []gotreesitter.Range
	if editedCopy != nil {
		all = append(all, gotreesitter.DiffChangedRanges(editedCopy, newCopy)...)
	}
	all = append(all, changed...)
	return mergeChangedRanges(all)
}

// maxHunkWidenRounds caps the widening rounds in
// computeHunkChangedRanges. The first (touching) round widens to
// every token touching the hunk; later rounds only follow tokens
// that overlap a window edge, which needs at most a handful of
// rounds in practice (each such round grows a window to a whole
// token, and tokens are disjoint). At the cap the window as it
// stands is used.
const maxHunkWidenRounds = 16

// widenHunkWindows grows the old window [oa,ob] and new window
// [na,nb] by one round and reports whether either window grew. When
// overlapOnly is false (the first round) it widens to the first and
// last leaves touching each window; when true it widens only to a
// leaf overlapping (straddling) a window edge, so a run of adjacent
// tokens in whitespace-free input does not grow the window one token
// per round. Cross-mappings through hunks are applied in both
// directions, exactly as the previous whole-window loop did. Only
// the edge leaves are searched (binary-search descents), never the
// whole window.
func widenHunkWindows(oldTree, newTree *gotreesitter.Tree, hunks []hunk, oa, ob, na, nb int, overlapOnly bool, oldLen, newLen int) (int, int, int, int, bool) {
	nextOA, nextOB, nextNA, nextNB := oa, ob, na, nb
	edgeLeaves := func(tree *gotreesitter.Tree, a, b int) (first, last leafInfo, firstOk, lastOk bool) {
		if overlapOnly {
			first, firstOk = findEdgeOverlappingLeaf(tree, a, b, true)
			last, lastOk = findEdgeOverlappingLeaf(tree, a, b, false)
			return first, last, firstOk, lastOk
		}
		first, firstOk = findTouchingLeaf(tree, a, b, false)
		last, lastOk = findTouchingLeaf(tree, a, b, true)
		return first, last, firstOk, lastOk
	}
	if oldFirst, oldLast, firstOk, lastOk := edgeLeaves(oldTree, oa, ob); firstOk || lastOk {
		if firstOk {
			if v := int(oldFirst.startByte); v < nextOA {
				nextOA = v
			}
			if v := oldToNewStart(hunks, int(oldFirst.startByte)); v < nextNA {
				nextNA = v
			}
		}
		if lastOk {
			if v := int(oldLast.endByte); v > nextOB {
				nextOB = v
			}
			if v := oldToNewEnd(hunks, int(oldLast.endByte)); v > nextNB {
				nextNB = v
			}
		}
	}
	if newFirst, newLast, firstOk, lastOk := edgeLeaves(newTree, na, nb); firstOk || lastOk {
		if firstOk {
			if v := int(newFirst.startByte); v < nextNA {
				nextNA = v
			}
			if v := newToOldStart(hunks, int(newFirst.startByte)); v < nextOA {
				nextOA = v
			}
		}
		if lastOk {
			if v := int(newLast.endByte); v > nextNB {
				nextNB = v
			}
			if v := newToOldEnd(hunks, int(newLast.endByte)); v > nextOB {
				nextOB = v
			}
		}
	}
	if nextOA < 0 {
		nextOA = 0
	}
	if nextOB > oldLen {
		nextOB = oldLen
	}
	if nextNA < 0 {
		nextNA = 0
	}
	if nextNB > newLen {
		nextNB = newLen
	}
	expanded := nextOA != oa || nextOB != ob || nextNA != na || nextNB != nb
	return nextOA, nextOB, nextNA, nextNB, expanded
}

// computeHunkChangedRanges returns, for each hunk, the hunk's new
// range widened to the full extent of every childless visible node
// it overlaps or touches in either tree, plus the existing
// leaf-sequence contribution computed on the widened windows. A
// changed byte can therefore be covered even when it lies inside a
// token with no visible children (a string, comment or similar),
// and a changed token that extends just past the original hunk
// window is covered by the widening. Widening first grows each
// window to the touching leaves (a leaf ending exactly at the
// window start or starting exactly at its end counts as touching,
// as does a leaf overlapping the window), mapping old offsets to
// new offsets and back across the hunks. Later rounds grow a window
// only to a leaf that overlaps its edge (straddles the edge), not
// merely touches it: in a whitespace-free token run every neighbour
// touches the window, and repeating on touches would grow the
// window one token per round, recollecting every leaf each time
// (quadratic on minified input; rev-ov5 BLOCKER 1). A token that
// runs past the hunk overlaps it, so the first round already covers
// it in full, and structure changes are covered separately by the
// callers' structural/diff walks. Widening is capped at
// maxHunkWidenRounds rounds; at the cap the window as it stands is
// used, which is sound because the first (touching) round has
// already widened it to every token touching the hunk. The leaf
// sequences are collected once, for the final windows, not per
// round. A pure deletion contributes its zero-width new range rather than
// the widened window, so a deletion touching no token stays a
// zero-width range at the deletion point; the leaf contribution
// can still widen it to a shortened token. Callers pass trees that
// are safe to walk here -- at every call site copies taken under the
// entry locks (see snapshotEntryTrees) -- so no lock protecting a
// stored tree needs to be held, and the Node walks below intern
// nodes only in the copies, never in the stored trees.
func computeHunkChangedRanges(oldTree, newTree *gotreesitter.Tree, oldSource, newSource []byte, hunks []hunk) []gotreesitter.Range {
	var changed []gotreesitter.Range
	for _, h := range hunks {
		oa, ob, na, nb := h.start, h.oldEnd, h.newStart, h.newEnd
		if oa < 0 {
			oa = 0
		}
		if ob < oa {
			ob = oa
		}
		if ob > len(oldSource) {
			ob = len(oldSource)
		}
		if na < 0 {
			na = 0
		}
		if nb < na {
			nb = na
		}
		if nb > len(newSource) {
			nb = len(newSource)
		}
		// Round 0 widens by touching leaves; later rounds only by
		// leaves overlapping a window edge (see widenHunkWindows).
		// At most maxHunkWidenRounds rounds run; if the cap is hit
		// the windows as they stand are used below.
		for round := 0; round < maxHunkWidenRounds; round++ {
			var expanded bool
			oa, ob, na, nb, expanded = widenHunkWindows(oldTree, newTree, hunks, oa, ob, na, nb, round > 0, len(oldSource), len(newSource))
			if !expanded {
				break
			}
		}
		// Collect the leaf sequences once, for the final windows.
		// The previous loop recollected both whole windows on every
		// round, which is quadratic when widening grows by one
		// touching token per round.
		oldSeq, oldOverflow := collectLeaves(oldTree, oa, ob)
		newSeq, newOverflow := collectLeaves(newTree, na, nb)
		widened := byteRangeAt(newSource, na, nb)
		if h.newStart == h.newEnd {
			changed = append(changed, byteRangeAt(newSource, h.newStart, h.newStart))
		} else {
			changed = append(changed, widened)
		}
		if oldOverflow || newOverflow {
			changed = append(changed, hunkOverflowRange(newTree, na, nb, widened))
		} else if r, ok := hunkLeafContribution(oldSeq, newSeq, oldSource, newSource, widened); ok {
			changed = append(changed, r)
		}
	}
	return changed
}

// oldToNewStart maps an old offset's start edge to a new offset
// through hunks: inside a hunk it goes to the hunk's new start, so
// the image of an old span covers the whole replacement. The end
// variant goes to the hunk's new end. Both are conservative at
// hunk boundaries (wider is sound).
func oldToNewStart(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p < h.start {
			return p + shift
		}
		if p <= h.oldEnd {
			return h.newStart
		}
		shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
	}
	return p + shift
}

func oldToNewEnd(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p < h.start {
			return p + shift
		}
		if p <= h.oldEnd {
			return h.newEnd
		}
		shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
	}
	return p + shift
}

// newToOldStart and newToOldEnd are oldToNewStart and oldToNewEnd
// in the other direction.
func newToOldStart(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p < h.newStart {
			return p - shift
		}
		if p <= h.newEnd {
			return h.start
		}
		shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
	}
	return p - shift
}

func newToOldEnd(hunks []hunk, p int) int {
	shift := 0
	for _, h := range hunks {
		if p < h.newStart {
			return p - shift
		}
		if p <= h.newEnd {
			return h.oldEnd
		}
		shift += (h.newEnd - h.newStart) - (h.oldEnd - h.start)
	}
	return p - shift
}

// byteRangeAt returns the range of source[start:end] (clamped to
// source) with points matching its bytes.
func byteRangeAt(source []byte, start, end int) gotreesitter.Range {
	if start < 0 {
		start = 0
	}
	if start > len(source) {
		start = len(source)
	}
	if end < start {
		end = start
	}
	if end > len(source) {
		end = len(source)
	}
	return gotreesitter.Range{
		StartByte:  uint32(start),
		EndByte:    uint32(end),
		StartPoint: pointAt(source[:start]),
		EndPoint:   pointAt(source[:end]),
	}
}

// mergeChangedRanges sorts ranges by StartByte and merges ranges
// that overlap or touch, returning nil when there are none.
func mergeChangedRanges(ranges []gotreesitter.Range) []gotreesitter.Range {
	if len(ranges) == 0 {
		return nil
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].StartByte != ranges[j].StartByte {
			return ranges[i].StartByte < ranges[j].StartByte
		}
		return ranges[i].EndByte < ranges[j].EndByte
	})
	out := ranges[:1]
	for _, r := range ranges[1:] {
		last := &out[len(out)-1]
		if r.StartByte <= last.EndByte {
			if r.EndByte > last.EndByte {
				last.EndByte = r.EndByte
				last.EndPoint = r.EndPoint
			}
			continue
		}
		out = append(out, r)
	}
	return out
}

// leafInfo is one leaf node of a tree: a node with no children,
// named or anonymous, extras such as comments included.
type leafInfo struct {
	symbol     gotreesitter.Symbol
	startByte  uint32
	endByte    uint32
	startPoint gotreesitter.Point
	endPoint   gotreesitter.Point
}

// maxLeavesPerHunk caps the leaf comparison for one hunk; a hunk
// touching more leaves contributes its whole new range widened to
// the leaves at its two ends instead of comparing sequences.
const maxLeavesPerHunk = 100000

// leafTouchesClosed reports whether the leaf span [start,end]
// touches the closed byte interval [a,b]: for a non-empty leaf,
// start <= b and end >= a; for an empty leaf (start == end),
// a <= start <= b.
func leafTouchesClosed(start, end, a, b uint32) bool {
	if start == end {
		return a <= start && start <= b
	}
	return start <= b && end >= a
}

func makeLeafInfo(node *gotreesitter.Node) leafInfo {
	return leafInfo{
		symbol:     node.Symbol(),
		startByte:  node.StartByte(),
		endByte:    node.EndByte(),
		startPoint: node.StartPoint(),
		endPoint:   node.EndPoint(),
	}
}

// leafBytes returns the bytes leaf covers in src, without copying.
// It returns nil when the leaf span is empty or outside src, which
// compares equal to any other empty leaf text.
func leafBytes(src []byte, leaf leafInfo) []byte {
	if leaf.startByte > leaf.endByte || uint64(leaf.endByte) > uint64(len(src)) {
		return nil
	}
	return src[leaf.startByte:leaf.endByte]
}

// collectLeaves returns, in document order, the leaves of tree
// touching the closed interval [a,b]. No leaf text is copied: a
// leafInfo carries only its symbol and span, and callers compare
// leaves by symbol and by the bytes they cover in their sources.
// Children are in document order, so their end bytes never
// decrease: in each node a binary search over the child index
// finds the first child whose EndByte() >= a, the walk goes
// forward while a child's StartByte() <= b, and it recurses only
// into those children. The second result reports overflow: more
// than maxLeavesPerHunk leaves touch the interval, in which case
// the returned sequence is nil.
func collectLeaves(tree *gotreesitter.Tree, a, b int) ([]leafInfo, bool) {
	if tree == nil || tree.RootNode() == nil {
		return nil, false
	}
	lo, hi := uint32(a), uint32(b)
	var out []leafInfo
	overflow := false
	var visit func(node *gotreesitter.Node)
	visit = func(node *gotreesitter.Node) {
		if node == nil || overflow {
			return
		}
		count := node.ChildCount()
		if count == 0 {
			if leafTouchesClosed(node.StartByte(), node.EndByte(), lo, hi) {
				out = append(out, makeLeafInfo(node))
				if len(out) > maxLeavesPerHunk {
					overflow = true
				}
			}
			return
		}
		first := sort.Search(count, func(i int) bool {
			child := node.Child(i)
			return child != nil && child.EndByte() >= lo
		})
		for i := first; i < count; i++ {
			child := node.Child(i)
			if child == nil {
				continue
			}
			if child.StartByte() > hi {
				break
			}
			visit(child)
			if overflow {
				return
			}
		}
	}
	visit(tree.RootNode())
	if overflow {
		return nil, true
	}
	return out, false
}

// findTouchingLeaf returns the first (or, when reverse is set, the
// last) leaf of tree in document order touching the closed
// interval [a,b]. It selects children with the same sibling-order
// binary searches as collectLeaves and recurses only into
// children whose span can touch the interval.
func findTouchingLeaf(tree *gotreesitter.Tree, a, b int, reverse bool) (leafInfo, bool) {
	if tree == nil || tree.RootNode() == nil {
		return leafInfo{}, false
	}
	lo, hi := uint32(a), uint32(b)
	var search func(node *gotreesitter.Node) (leafInfo, bool)
	search = func(node *gotreesitter.Node) (leafInfo, bool) {
		if node == nil {
			return leafInfo{}, false
		}
		count := node.ChildCount()
		if count == 0 {
			if leafTouchesClosed(node.StartByte(), node.EndByte(), lo, hi) {
				return makeLeafInfo(node), true
			}
			return leafInfo{}, false
		}
		if !reverse {
			first := sort.Search(count, func(i int) bool {
				child := node.Child(i)
				return child != nil && child.EndByte() >= lo
			})
			for i := first; i < count; i++ {
				child := node.Child(i)
				if child == nil {
					continue
				}
				if child.StartByte() > hi {
					break
				}
				if leaf, ok := search(child); ok {
					return leaf, true
				}
			}
			return leafInfo{}, false
		}
		past := sort.Search(count, func(i int) bool {
			child := node.Child(i)
			return child != nil && child.StartByte() > hi
		})
		for i := past - 1; i >= 0; i-- {
			child := node.Child(i)
			if child == nil {
				continue
			}
			if child.EndByte() < lo {
				break
			}
			if leaf, ok := search(child); ok {
				return leaf, true
			}
		}
		return leafInfo{}, false
	}
	return search(tree.RootNode())
}

// findEdgeOverlappingLeaf returns the leaf of tree that overlaps
// (straddles) one edge of the window [a,b]: with left set, the leaf
// with StartByte < a < EndByte; otherwise the leaf with
// StartByte < b < EndByte. A leaf merely touching the edge
// (EndByte == a or StartByte == b) does not qualify, and neither
// does a zero-width leaf at the edge. At most one leaf can qualify
// per edge (leaves are disjoint), and the search recurses only into
// the child straddling the edge, selected with the same
// sibling-order binary searches as findTouchingLeaf.
func findEdgeOverlappingLeaf(tree *gotreesitter.Tree, a, b int, left bool) (leafInfo, bool) {
	if tree == nil || tree.RootNode() == nil {
		return leafInfo{}, false
	}
	edgePos := b
	if left {
		edgePos = a
	}
	if edgePos < 0 {
		return leafInfo{}, false
	}
	edge := uint32(edgePos)
	var search func(node *gotreesitter.Node) (leafInfo, bool)
	search = func(node *gotreesitter.Node) (leafInfo, bool) {
		if node == nil {
			return leafInfo{}, false
		}
		count := node.ChildCount()
		if count == 0 {
			if node.StartByte() < edge && node.EndByte() > edge {
				return makeLeafInfo(node), true
			}
			return leafInfo{}, false
		}
		first := sort.Search(count, func(i int) bool {
			child := node.Child(i)
			return child != nil && child.EndByte() > edge
		})
		for i := first; i < count; i++ {
			child := node.Child(i)
			if child == nil {
				continue
			}
			if child.StartByte() >= edge {
				break
			}
			if leaf, ok := search(child); ok {
				return leaf, true
			}
		}
		return leafInfo{}, false
	}
	return search(tree.RootNode())
}

// hunkLeafContribution computes one hunk's changed range from the
// leaf sequences touching its old ([start,oldEnd] in the base tree)
// and new ([newStart,newEnd] in the new tree) closed intervals.
// The longest common prefix and then the longest common suffix of
// the two sequences (elements equal when symbol and text are equal)
// are stripped. If both remainders are empty the hunk changed no
// token and contributes nothing. Otherwise it contributes the span
// from the first remaining new leaf to the last remaining new leaf;
// if no new leaf remains (tokens were only removed), it contributes
// a zero-width range at the end of the last new leaf of the common
// prefix, else at the start of the first new leaf of the common
// suffix, else at the hunk's new start (hunkRange's start).
func hunkLeafContribution(oldSeq, newSeq []leafInfo, oldSource, newSource []byte, hunkRange gotreesitter.Range) (gotreesitter.Range, bool) {
	equal := func(a, b leafInfo) bool {
		return a.symbol == b.symbol && bytes.Equal(leafBytes(oldSource, a), leafBytes(newSource, b))
	}
	prefix := 0
	for prefix < len(oldSeq) && prefix < len(newSeq) && equal(oldSeq[prefix], newSeq[prefix]) {
		prefix++
	}
	suffix := 0
	for suffix < len(oldSeq)-prefix && suffix < len(newSeq)-prefix &&
		equal(oldSeq[len(oldSeq)-1-suffix], newSeq[len(newSeq)-1-suffix]) {
		suffix++
	}
	newRemaining := newSeq[prefix : len(newSeq)-suffix]
	oldRemaining := len(oldSeq) - prefix - suffix
	if oldRemaining == 0 && len(newRemaining) == 0 {
		return gotreesitter.Range{}, false
	}
	if len(newRemaining) > 0 {
		first := newRemaining[0]
		last := newRemaining[len(newRemaining)-1]
		return gotreesitter.Range{
			StartByte:  first.startByte,
			EndByte:    last.endByte,
			StartPoint: first.startPoint,
			EndPoint:   last.endPoint,
		}, true
	}
	// Tokens were only removed: mark the deletion point.
	var posByte uint32
	var posPoint gotreesitter.Point
	switch {
	case prefix > 0:
		prev := newSeq[prefix-1]
		posByte, posPoint = prev.endByte, prev.endPoint
	case suffix > 0:
		next := newSeq[len(newSeq)-suffix]
		posByte, posPoint = next.startByte, next.startPoint
	default:
		posByte, posPoint = hunkRange.StartByte, hunkRange.StartPoint
	}
	return gotreesitter.Range{
		StartByte:  posByte,
		EndByte:    posByte,
		StartPoint: posPoint,
		EndPoint:   posPoint,
	}, true
}

// hunkOverflowRange is the contribution of a hunk touching more
// than maxLeavesPerHunk leaves: its whole new range widened to the
// leaves at its two ends (the first and last new leaves touching
// the new interval), or the range itself when no leaf touches it.
func hunkOverflowRange(tree *gotreesitter.Tree, a, b int, hunkRange gotreesitter.Range) gotreesitter.Range {
	r := hunkRange
	if first, ok := findTouchingLeaf(tree, a, b, false); ok {
		r.StartByte = first.startByte
		r.StartPoint = first.startPoint
	}
	if last, ok := findTouchingLeaf(tree, a, b, true); ok {
		r.EndByte = last.endByte
		r.EndPoint = last.endPoint
	}
	return r
}

// Changed returns the names this layer itself put or deleted, sorted.
// It returns nil when the layer is closed.
func (l *Layer) Changed() []string {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	var names []string
	for name := range l.entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ChangedSince returns the names whose visible document in l
// differs from the one visible in ancestor, sorted. A name differs
// when it is visible in one view and not the other, or its Source
// bytes differ, or its Language differs, or when either document
// has a token source and the two are not the same stored entry
// (agreeing with ChangedRangesSince, which returns the whole
// document then). Only names put or deleted
// in l or in a layer between l and ancestor (that is, on the chain
// from l up to but not including ancestor) need checking, so a name
// changed and then changed back to the ancestor's bytes is not
// reported. ancestor == l gives nil, nil. It parses nothing: it
// compares only the stored Documents. It returns ErrNotAncestor if
// ancestor is neither l nor on its parent chain, and ErrClosed if l
// is closed (checked first, as in Tree). A closed ancestor is
// accepted as long as l is open: Close releases a layer's trees
// only when it is closed and has no open children (see Close), so
// a closed ancestor keeps its documents while l is open.
func (l *Layer) ChangedSince(ancestor *Layer) ([]string, error) {
	if l == nil || l.isClosed() {
		return nil, ErrClosed
	}
	if ancestor == nil {
		return nil, ErrNotAncestor
	}
	// Collect the layers whose entries can make l's view differ from
	// ancestor's: l itself and every layer between l and ancestor.
	// Holding no layer lock while walking: each layer's entries map
	// is copied under its own mutex, one layer at a time, as in
	// Names. Entry Documents are immutable once published, so they
	// can be compared after the owning layer is unlocked.
	var chain []*Layer
	found := false
	for cur := l; cur != nil; cur = cur.parent {
		if cur == ancestor {
			found = true
			break
		}
		chain = append(chain, cur)
	}
	if !found {
		return nil, ErrNotAncestor
	}
	if len(chain) == 0 {
		return nil, nil
	}
	candidates := make(map[string]bool)
	for _, cur := range chain {
		cur.mu.Lock()
		for name := range cur.entries {
			candidates[name] = true
		}
		cur.mu.Unlock()
	}
	var changed []string
	for name := range candidates {
		_, entL := l.lookupEntry(name)
		visibleL := entL != nil && !entL.deleted
		_, entA := ancestor.lookupEntry(name)
		visibleA := entA != nil && !entA.deleted
		switch {
		case visibleL != visibleA:
			changed = append(changed, name)
		case visibleL && visibleA:
			if entL.doc.Language != entA.doc.Language || !bytes.Equal(entL.doc.Source, entA.doc.Source) ||
				(entL != entA && (entL.doc.TokenSource != nil || entA.doc.TokenSource != nil)) {
				changed = append(changed, name)
			}
		}
	}
	sort.Strings(changed)
	return changed, nil
}

// Names returns all visible names in this layer (ancestors included,
// deletions applied), sorted. It returns nil when the layer is closed.
func (l *Layer) Names() []string {
	if l == nil || l.isClosed() {
		return nil
	}
	seen := make(map[string]bool)
	for cur := l; cur != nil; cur = cur.parent {
		cur.mu.Lock()
		for name, ent := range cur.entries {
			if _, ok := seen[name]; !ok {
				seen[name] = !ent.deleted
			}
		}
		cur.mu.Unlock()
	}
	var names []string
	for name, visible := range seen {
		if visible {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Flatten returns a new root layer that holds one entry for every
// name visible in l, with the same Document. The new layer has no
// parent, is not sealed, and shares l's options and parser pools
// (it shares the same shared state, as a fork does), so its Stats
// counters are the stack's counters; nothing is parsed again for a
// name whose tree l's view already built: the new entry gets its
// own copy of that tree, or it stays lazy otherwise. Flatten does
// not seal or change l, and the new layer is independent: closing l
// or any ancestor afterwards does not affect it, and the caller
// must close it. The cost is proportional to the number of visible
// documents. It returns ErrClosed if l is closed.
func (l *Layer) Flatten() (*Layer, error) {
	if l == nil || l.isClosed() {
		return nil, ErrClosed
	}
	// Snapshot the visible entries, nearest first, holding each
	// layer's mutex only while copying its names, as in Names. No
	// layer mutex is held while trees are copied below.
	visible := make(map[string]*entry)
	seen := make(map[string]bool)
	for cur := l; cur != nil; cur = cur.parent {
		cur.mu.Lock()
		for name, ent := range cur.entries {
			if _, ok := seen[name]; !ok {
				seen[name] = true
				if !ent.deleted {
					visible[name] = ent
				}
			}
		}
		cur.mu.Unlock()
	}
	// The new layer is not published yet, so its entries map needs
	// no lock while it is built here.
	flat := &Layer{
		shared:  l.shared,
		entries: make(map[string]*entry, len(visible)),
	}
	committed := false
	defer func() {
		if !committed {
			flat.releaseOwnTrees()
		}
	}()
	for name, ent := range visible {
		newEnt := &entry{doc: ent.doc}
		// Copy a built tree under the source entry's mutex, as
		// copyBaseTree does: the copy is then serialised against
		// releaseTrees on the source entry, so it can never run on
		// a tree another goroutine has released. A deferred unlock
		// keeps a panic from Copy from leaving the mutex held. An
		// entry with no built tree (or a dead one) keeps the new
		// entry lazy.
		func() {
			ent.mu.Lock()
			defer ent.mu.Unlock()
			if ent.dead || ent.gone.Load() {
				return
			}
			if ent.built && ent.tree != nil {
				cp := ent.tree.Copy()
				if cp == nil {
					// A released tree copies to nil: leave the
					// new entry lazy instead of built with no tree.
					return
				}
				newEnt.tree = cp
				newEnt.built = true
				newEnt.kind = kindFresh
				newEnt.borrowed = false
				newEnt.parseErr = ent.parseErr
				return
			}
		}()
		flat.entries[name] = newEnt
	}
	committed = true
	return flat, nil
}

// Stats returns the parse counters for the whole stack: the root layer
// and every layer forked from it share them, as does a layer made by
// Flatten (which shares the counters of the layers it came from).
func (l *Layer) Stats() Stats {
	if l == nil || l.shared == nil {
		return Stats{}
	}
	return Stats{
		Fresh:       l.shared.fresh.Load(),
		Incremental: l.shared.incremental.Load(),
		Reparsed:    l.shared.reparsed.Load(),
		Shared:      l.shared.shared.Load(),
	}
}

// Close releases the trees this layer owns. It is idempotent. A layer
// keeps its parent alive: a parent's trees are released only when the
// parent is closed and all of its children are closed, so a child keeps
// working after its parent's Close. After Close, the layer's methods
// return ErrClosed (Source returns nil, false; Names and Changed
// return nil).
func (l *Layer) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	l.mu.Unlock()
	l.maybeReleaseAndNotify()
}

// childClosed records that one of l's children has closed. When l is
// closed and its last open child has closed (and no putEntry release is
// in flight), it releases its own trees and notifies its parent in turn.
func (l *Layer) childClosed() {
	l.mu.Lock()
	if l.openChildren > 0 {
		l.openChildren--
	}
	l.mu.Unlock()
	l.maybeReleaseAndNotify()
}

func (l *Layer) maybeReleaseAndNotify() {
	l.mu.Lock()
	if !l.closed || l.openChildren != 0 || l.pendingReleases != 0 {
		l.mu.Unlock()
		return
	}
	parent := l.parent
	notifyParent := !l.parentNotified && parent != nil
	if notifyParent {
		l.parentNotified = true
	}
	l.mu.Unlock()
	l.releaseOwnTrees()
	if notifyParent {
		parent.childClosed()
	}
}

// releaseOwnTrees releases the trees of every entry this layer owns.
// It runs at most once per layer.
func (l *Layer) releaseOwnTrees() {
	l.mu.Lock()
	if l.treesReleased {
		l.mu.Unlock()
		return
	}
	l.treesReleased = true
	owned := make([]*entry, 0, len(l.entries))
	for _, ent := range l.entries {
		// Mark every owned entry gone at snapshot time: a builder
		// still running on any of them discards what it built when
		// it finishes, instead of keeping it for a layer that has
		// already released its trees.
		ent.gone.Store(true)
		owned = append(owned, ent)
	}
	l.mu.Unlock()
	for _, ent := range owned {
		ent.releaseTrees()
	}
}
