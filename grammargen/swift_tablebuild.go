package grammargen

// SwiftGrammar returns Swift's grammar as the upstream grammar text states it
// (tree-sitter-swift 0.7.4, grammars/languages.lock): swift_grammar.go is the
// emitted text and nothing else is added. internal/tablebuild builds its
// tables, the way the tree-sitter generator does (Grammar.TableBuilder).
func SwiftGrammar() *Grammar {
	g := swiftUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	// tree-sitter-swift's tree-sitter.json, version 0.7.4.
	g.Version = [3]uint8{0, 7, 4}
	return g
}
