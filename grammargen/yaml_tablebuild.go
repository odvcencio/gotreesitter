package grammargen

// YAMLGrammar returns YAML's grammar as the pinned upstream grammar.json
// states it (tree-sitter-yaml a1c4812a73ec5e089de8e441fdea3a921e8d5079,
// grammars/languages.lock). internal/tablebuild builds its tables identically
// to tree-sitter v0.27.1.
func YAMLGrammar() *Grammar {
	g := yamlUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 7, 2}
	return g
}

// YAMLCoreGrammar returns YAMLGrammar. It was the recipe of the shipped tables
// when the two differed.
//
// Deprecated: Use YAMLGrammar.
func YAMLCoreGrammar() *Grammar { return YAMLGrammar() }
