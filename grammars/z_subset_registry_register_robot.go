//go:build grammar_subset && grammar_subset_robot

package grammars

func init() {
	Register(LangEntry{
		Name:           "robot",
		Extensions:     []string{".robot"},
		Language:       RobotLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "[\n  (comment)\n  (extra_text)\n] @comment\n\n[\n  (section_header)\n  (setting_statement)\n  (keyword_setting)\n  (test_case_setting)\n] @keyword\n\n(variable_definition (variable_name) @variable)\n(keyword_definition (name) @function)\n(test_case_definition (name) @function)\n\n(keyword_invocation (keyword) @function.call)\n(ellipses) @punctuation.delimiter\n\n(text_chunk) @string\n(inline_python_expression) @string.special\n[\n  (scalar_variable)\n  (list_variable)\n  (dictionary_variable)\n] @variable\n\n; Control structures\n\n[\n  \"FOR\"\n  \"IN\"\n  \"IN RANGE\"\n  \"IN ENUMERATE\"\n  \"IN ZIP\"\n  (break_statement)\n  (continue_statement)\n] @repeat\n(for_statement \"END\" @repeat)\n\n\"WHILE\" @repeat\n(while_statement \"END\" @repeat)\n\n[\n  \"IF\"\n  \"ELSE IF\"\n] @conditional\n(if_statement \"END\" @conditional)\n(if_statement (else_statement \"ELSE\" @conditional))\n\n[\n  \"TRY\"\n  \"EXCEPT\"\n  \"FINALLY\"\n] @exception\n(try_statement \"END\" @exception)\n(try_statement (else_statement \"ELSE\" @exception))\n",
	})
}
