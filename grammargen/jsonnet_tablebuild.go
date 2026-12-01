package grammargen

// JsonnetGrammar returns Jsonnet's grammar as the pinned upstream grammar.json
// states it (tree-sitter-jsonnet ddd075f1939aed8147b7aa67f042eda3fce22790,
// grammars/languages.lock). internal/tablebuild builds its tables identically
// to tree-sitter v0.27.1.
func JsonnetGrammar() *Grammar {
	g := jsonnetUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 0, 1}
	return g
}
