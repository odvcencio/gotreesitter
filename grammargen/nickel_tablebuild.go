package grammargen

// NickelGrammar returns Nickel's grammar as the pinned upstream grammar.json
// states it (tree-sitter-nickel b5b6cc3bc7b9ea19f78fed264190685419cd17a8,
// grammars/languages.lock). internal/tablebuild builds its tables identically
// to tree-sitter v0.27.1.
func NickelGrammar() *Grammar {
	g := nickelUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 1, 0}
	return g
}
