//go:build grammar_subset && grammar_subset_fish

package grammars

func init() {
	Register(LangEntry{
		Name:           "fish",
		Extensions:     []string{".fish"},
		Language:       FishLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "[(double_quote_string) (single_quote_string)] @string\n(escape_sequence) @string.escape\n\n(comment) @comment\n\n[(integer) (float)] @number\n\n[\n  \"&&\"\n  \"||\"\n  \"|\"\n  \"&|\"\n  \"2>|\"\n  \"&\"\n  \"..\"\n  (direction)\n  (stream_redirect)\n] @operator\n\n; match operators of test command\n(command\n  name: (word) @function (#match? @function \"^test$\")\n  argument: (word) @operator (#match? @operator \"^(!?=|-[a-zA-Z]+)$\"))\n\n; match operators of [ command\n(command\n  name: (word) @punctuation.bracket (#match? @punctuation.bracket \"^\\\\[$\")\n  argument: (word) @operator (#match? @operator \"^(!?=|-[a-zA-Z]+)$\"))\n\n(variable_expansion) @constant\n\n[\n \"[\"\n \"]\"\n \"{\"\n \"}\"\n \"(\"\n \")\"\n] @punctuation.bracket\n\n\",\" @punctuation.delimiter\n\n(function_definition name: [(word) (concatenation)] @function)\n(command name: (word) @function)\n\n[\n \"switch\"\n \"case\"\n \"in\"\n \"begin\"\n \"function\"\n \"if\"\n \"else\"\n \"end\"\n \"while\"\n \"for\"\n \"not\"\n \"!\"\n \"and\"\n \"or\"\n \"return\"\n (break)\n (continue)\n] @keyword\n",
	})
}
