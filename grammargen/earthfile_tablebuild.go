package grammargen

// EarthfileGrammar returns Earthfile's grammar as the pinned upstream
// grammar.json states it (tree-sitter-earthfile
// 5baef88717ad0156fd29a8b12d0d8245bb1096a8, grammars/languages.lock).
// internal/tablebuild builds its tables identically to tree-sitter v0.27.1.
func EarthfileGrammar() *Grammar {
	g := earthfileUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	g.TableBuilderExactEOF = true
	g.Version = [3]uint8{0, 6, 0}
	return g
}
