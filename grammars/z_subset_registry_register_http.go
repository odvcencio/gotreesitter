//go:build grammar_subset && grammar_subset_http

package grammars

func init() {
	Register(LangEntry{
		Name:           "http",
		Extensions:     []string{".http"},
		Language:       HttpLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "; Methods\n(method) @function.method\n\n; Headers\n(header\n  name: (_) @constant)\n\n; Variables\n(variable_declaration\n  name: (identifier) @variable)\n\n; Operators\n(comment\n  \"=\" @operator)\n(variable_declaration\n  \"=\" @operator)\n\n; keywords\n(comment\n  \"@\" @keyword\n  name: (_) @keyword)\n\n; Literals\n(request\n  url: (_) @string.special.url)\n\n(http_version) @constant\n\n; Response\n(status_code) @number\n(status_text) @string\n\n; Punctuation\n[\n  \"{{\"\n  \"}}\"\n] @punctuation.bracket\n\n(header\n  \":\" @punctuation.delimiter)\n\n; external JSON body\n(external_body\n  path: (_) @string.special.path)\n\n; Comments\n[\n  (comment)\n  (request_separator)\n] @comment @spell\n",
	})
}
