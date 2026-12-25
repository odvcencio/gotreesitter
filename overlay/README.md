# overlay

Package `overlay` provides layered, read-only views over a set of parsed
documents so many concurrent workers can share one parsed repository while each
sees its own edits.

- **`New()`**: create a root layer.
- **`Fork()`**: seal the parent layer and create an independent child view without copying trees.
- **`Put` / `Delete`**: stage document changes visible only in that layer and its descendants.
- **`Tree`**: lazily parses, derives incrementally from the nearest ancestor version, or shares the ancestor's tree unchanged. The result is always the tree of a full parse of the same bytes. Returned trees are read-only; call `Tree.Copy()` before editing or releasing.
- **`ChangedRanges` / `ChangedRangesSince` / `ChangedSince` / `Parent` / `Flatten`**: compare worker views against ancestors and promote merged changes.

See [docs/api-guide.md](../docs/api-guide.md#many-views-of-the-same-files-package-overlay)
and [doc.go](doc.go) for full semantics and concurrency contracts.
