// Package overlay gives callers layered, read-only views over a set of
// parsed documents so that many workers can share one parsed copy of a
// repository while each sees its own edits.
//
// A Layer is a view over named documents. New creates a root layer. Fork
// creates a child layer that sees everything its parent sees; forking
// seals the parent, so a sealed layer never changes and sibling layers
// are independent of one another. A layer may Put its own version of a
// document or Delete a name to hide it; those changes are visible only
// in that layer and its descendants.
//
// Parsing is lazy. The first Tree call for a document parses it in
// full, derives it incrementally from the nearest ancestor version, or
// shares the ancestor's tree when this layer's version is identical to
// the ancestor's. A derived tree is what tree-sitter's incremental
// parse produces from the base tree and the edit. For rare inputs it
// differs from a fresh parse of the same bytes while both are valid
// parses, exactly as in the pinned C runtime (differential test
// TestCcoreIncrementalFreshWitnessMatchesC in
// cgo_harness/ccore_incremental_fresh_witness_c_test.go specifies
// this behaviour for the Make and JavaScript witnesses). Set
// Options.FreshParse (NewWithOptions) when a tree must depend on the
// file's bytes and language alone; a fork inherits the option.
// Reading a changed file through Tree then costs one full parse of
// that file. ChangedRanges and ChangedRangesSince also need the
// other tree, so they parse it if nothing has read it yet. Two
// fallbacks apply in the default mode: a changed file is not derived
// from a base tree whose root has a syntax error, and if an
// incremental derivation produces a tree with syntax errors, the
// document is parsed in full instead, so a view of a file with
// syntax errors costs a full parse.
// A Document's TokenSource factory runs while the document's entry is
// locked; it must not call back into the layer stack. Trees returned
// by Tree are shared and read-only:
// callers must not Edit or Release them, and should call Tree.Copy if
// they need a tree of their own to keep or change. A tree stays valid
// until this layer is closed, or the layer that set the document
// replaces it. ChangedRanges reports, for a document this layer
// changed, sorted byte ranges in the view's text: every byte that
// differs from the ancestor's version lies in a range, and every
// new node with no counterpart in the old tree lies in or touches
// a range. For a node whose extent moved at one edge, the edge
// difference is reported, not the whole node, and the place where
// an old node vanished is reported. The ranges may be wider than
// the change. It returns nil only when the two versions have
// equal bytes: a whitespace-only edit is reported like any other
// change, because text inside a token without visible children
// cannot be told from padding through the public tree API, and a
// deletion that touches no token is a zero-width range at the
// deletion point. A view with syntax errors gets real ranges by the
// same rule; the whole document is returned when there is no
// comparable ancestor version or the line diff gave up under its
// size caps, and a result can still be wide when an edit changes
// how the text after it is parsed, such as a deleted quote or
// comment opener (see below).
//
// Lineage and promotion: Parent returns the layer a layer was forked
// from, or nil for a layer made by New, NewWithOptions or Flatten and
// for a nil receiver, and it works on a closed layer.
// Document(name) (Document, bool) returns the document visible under
// name (its bytes, language and token source) without parsing, and
// reports false when the name is not visible or the layer is closed;
// promotion uses it so that each file keeps its own language.
// ChangedSince returns, sorted, the names whose visible document
// differs from the one visible in an ancestor: visible in one view
// and not the other, different Source bytes, a different Language,
// or, when either document has a token source, the two are not the
// same stored entry. A name changed back to the ancestor's bytes
// and language is not reported unless either document has a token
// source (a Put always creates a new stored entry, so a changed-back
// name does not become the ancestor's stored entry). ChangedSince
// parses nothing and compares documents, not trees, and on an open
// layer it returns nil, nil when the ancestor is the layer itself.
// ErrNotAncestor is returned when an ancestor is neither the receiver
// nor on its parent chain, and ErrClosed when the receiver is closed; a
// closed ancestor is accepted as long as the receiver is open, because a
// closed layer keeps its documents and trees while it has open
// descendants. ChangedRangesSince returns the changed ranges of a
// name against an ancestor, in this layer's coordinates and with
// the same meaning and merging as ChangedRanges. It compares the
// two trees: when the receiver's tree was derived incrementally
// from the ancestor's entry, it takes the incremental route; this
// can also happen across a chain of two or more layers. When that
// ancestor is the receiver's parent, it also equals
// ChangedRanges(name). In every other case (Options.FreshParse, a
// view parsed in full, or a tree not derived incrementally from
// that ancestor entry) it compares the trees node by node. The
// node-by-node comparison (used with Options.FreshParse, for views
// that were parsed in full, and by ChangedRangesSince when the
// tree was not derived incrementally from the ancestor entry) runs
// on copies of the two trees, so it holds no lock while it walks
// and keeps no memory after it returns. Its time is linear in the
// size of the two trees, but it is slower than the incremental
// route (measured about 15 ms per call on a 54 KB Go file). An
// inserted or removed sibling is reported as that sibling only,
// not as everything after it. Changed ranges are widened to whole
// tokens around each changed byte span: a one-value edit in 1.2 MB
// of minified JSON or JavaScript gives one small range (8 bytes in
// the measured case). A wide result comes from an edit that
// changes how the text after it is parsed, such as a deleted quote
// or comment opener. Without FreshParse, two documents
// with equal bytes can still have different trees, because an
// incremental parse and a fresh parse can differ for rare inputs,
// exactly as in the pinned C runtime; then ChangedSince does not
// report the name and ChangedRangesSince still returns ranges. With
// FreshParse, a tree depends only on the bytes and the language, so
// equal bytes give nil when the language also matches and neither
// document has a token source. For a name
// visible here but not in the ancestor, ChangedRangesSince returns
// what ChangedRanges returns for a document that is new in a layer,
// and it returns ErrNotFound when the name is not visible here.
// Flatten walks every name visible through the chain and returns a
// new, unsealed root layer with the same Options, holding one entry
// for every visible name with the same Document: a tree already
// built is copied so nothing is parsed again, and an unbuilt tree
// stays lazy. The result shares the parser pools and the Stats
// counters of the layers it came from. Flatten does not seal or
// change the layer it is called on, the new layer is independent of
// it and of every ancestor and must be closed by the caller, and
// Flatten returns ErrClosed on a closed layer. In a swarm, keep one
// base layer and fork it for each worker. When a worker finishes,
// read worker.ChangedSince(base); for each name,
// `doc, ok := worker.Document(name)` gives the worker's document:
// if ok, Put doc into a fork of the newest base, otherwise Delete
// the name there. Compare the name sets of two workers to find
// conflicts, and from time to time Flatten the newest view. Close a
// layer only when no later call will name it as the receiver; a
// closed base can still be named as the ancestor by its open
// descendants.
//
// Close releases the trees a layer owns. A layer keeps its parent
// alive: a parent's trees are released only when the parent is closed
// and all of its children are closed, so a child keeps working after
// its parent is closed. Close a layer only when no later call will
// name it as the receiver; a closed layer keeps its documents and
// trees while it has open descendants, so an open descendant can
// still name it as an ancestor in ChangedSince or
// ChangedRangesSince. All Layer methods are safe for concurrent use.
//
// Example:
//
//	base := overlay.New()
//	_ = base.Put("main.go", overlay.Document{Language: lang, Source: src})
//	worker, err := base.Fork() // seals base
//	if err != nil {
//		panic(err)
//	}
//	_ = worker.Put("main.go", overlay.Document{Language: lang, Source: edited})
//	tree, _ := worker.Tree("main.go")
//	ranges, _ := worker.ChangedRanges("main.go")
//	_, _ = tree, ranges
//	worker.Close()
//	base.Close()
package overlay
