//go:build grammar_subset && grammar_subset_dot

package grammars

func init() {
	Register(LangEntry{
		Name:           "dot",
		Extensions:     []string{".dot", ".gv"},
		Language:       DotLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "[\n  \"strict\"\n  \"graph\"\n  \"digraph\"\n  \"subgraph\"\n  \"node\"\n  \"edge\"\n] @keyword\n(string_literal) @string\n(number_literal) @number\n\n[\n  (edgeop)\n  (operator)\n] @operator\n\n[\n  \",\"\n  \";\"\n] @punctuation.delimiter\n\n[\n  \"{\"\n  \"}\"\n  \"[\"\n  \"]\"\n  \"<\"\n  \">\"\n] @punctuation.bracket\n\n(subgraph\n  id: (id\n    (identifier) @namespace)\n)\n\n(attribute\n  name: (id\n    (identifier) @type)\n)\n\n(attribute\n  value: (id\n    (identifier) @constant)\n)\n\n[\n(comment)\n(preproc)\n] @comment\n\n(ERROR) @error\n\n(identifier) @variable\n",
	})
}
