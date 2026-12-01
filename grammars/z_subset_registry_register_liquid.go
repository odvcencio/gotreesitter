//go:build grammar_subset && grammar_subset_liquid

package grammars

func init() {
	Register(LangEntry{
		Name:           "liquid",
		Extensions:     []string{".liquid"},
		Language:       LiquidLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "([\n  \"{{\"\n  \"}}\"\n  \"{{-\"\n  \"-}}\"\n  \"{%\"\n  \"%}\"\n  \"{%-\"\n  \"-%}\"\n  ] @tag.delimiter\n (#set! priority 101))\n\n\n([\n  \"]\"\n  \"[\"\n  \")\"\n  \"(\"\n  ] @punctuation.bracket\n (#set! priority 101))\n\n([\n  \",\"\n  \".\"\n  ] @punctuation.delimiter\n (#set! priority 101))\n\n\n([\n  \"as\"\n  \"assign\"\n  (break_statement)\n  \"by\"\n  \"capture\"\n  \"case\"\n  (continue_statement)\n  (custom_unpaired_statement)\n  \"cycle\"\n  \"decrement\"\n  \"echo\"\n  \"else\"\n  \"elsif\"\n  \"endcapture\"\n  \"endcase\"\n  \"endfor\"\n  \"endform\"\n  \"endif\"\n  \"endjavascript\"\n  \"endpaginate\"\n  \"endraw\"\n  \"endschema\"\n  \"endstyle\"\n  \"endstylesheet\"\n  \"endtablerow\"\n  \"endunless\"\n  \"for\"\n  \"form\"\n  \"if\"\n  \"include\"\n  \"include_relative\"\n  \"increment\"\n  \"javascript\"\n  \"layout\"\n  \"liquid\"\n  \"paginate\"\n  \"raw\"\n  \"render\"\n  \"schema\"\n  \"section\"\n  \"sections\"\n  \"style\"\n  \"stylesheet\"\n  \"tablerow\"\n  \"unless\"\n  \"when\"\n  \"with\"\n  ] @keyword\n (#set! priority 101))\n\n([\n  \"and\"\n  \"contains\"\n  \"in\"\n  \"or\"\n  ] @keyword.operator\n (#set! priority 101))\n\n([\n  \"|\"\n  \":\"\n  \"=\"\n  (predicate)\n  ] @operator\n (#set! priority 101))\n\n((identifier) @variable (#set! priority 101))\n((string) @string (#set! priority 101))\n((boolean) @boolean (#set! priority 101))\n((number) @number (#set! priority 101))\n\n(filter\n  name: (identifier) @function.call (#set! priority 101))\n\n(raw_statement\n  (raw_content) @text.reference (#set! priority 102))\n\n((comment) @comment (#set! priority 102))\n",
	})
}
