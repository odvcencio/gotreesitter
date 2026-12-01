package grammargen

// RstGrammar returns reStructuredText's grammar as the pinned upstream
// grammar.json states it (tree-sitter-rst
// 4e562e1598b95b93db4f3f64fe40ddefbc677a15, grammars/languages.lock).
// internal/tablebuild builds its tables identically to tree-sitter v0.27.1.
func RstGrammar() *Grammar {
	g := rstUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 2, 0}
	return g
}
