// Package query is a function-by-function port of tree-sitter's query
// compiler, pattern analysis, and query cursor (query.c and tree_cursor.c in
// the pinned C runtime, tree-sitter 0.27.1). The cursor walks internal/ccore
// trees directly through ccore.NodeReader value nodes without allocating heap
// *Node headers during traversal.
//
// The port is compared with pinned C record by record in five layers:
//
//   - L1, steps: capture names, capture quantifiers, patterns, the pattern
//     map, the compiled steps, and the step offsets.
//   - L2, analysis: whether C accepts the query, the rooted and non-local
//     flags per pattern, the three analysis flags per step, and the repeat
//     symbols that rootless patterns need.
//   - L3, matches: the ordered matches, each with its pattern and captures.
//   - L4, captures: the ordered stream of single captures.
//   - L5, limits: the matches and the limit flag under byte/point ranges, a
//     maximum start depth, and a capture-list limit.
//
// The package imports only the standard library and internal/ccore, and never
// imports the root package.
package query
