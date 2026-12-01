package grammargen

// CobolGrammar returns COBOL's grammar as the pinned upstream grammar.json
// states it (tree-sitter-cobol e99dbdc3d800d5fa2796476efd60af91f6b43d93,
// grammars/languages.lock). internal/tablebuild builds its tables identically
// to tree-sitter v0.27.1 (Grammar.TableBuilder).
func CobolGrammar() *Grammar {
	g := cobolUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 0, 1}
	return g
}
