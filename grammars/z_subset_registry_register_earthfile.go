//go:build grammar_subset && grammar_subset_earthfile

package grammars

func init() {
	Register(LangEntry{
		Name:           "earthfile",
		Language:       EarthfileLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "(string_array \",\" @punctuation.delimiter)\n(string_array [\"[\" \"]\"] @punctuation.bracket)\n\n[\n    \"ARG\"\n    \"AS LOCAL\"\n    \"BUILD\"\n    \"CACHE\"\n    \"CMD\"\n    \"COPY\"\n    \"DO\"\n    \"ENTRYPOINT\"\n    \"ENV\"\n    \"EXPOSE\"\n    \"FROM DOCKERFILE\"\n    \"FROM\"\n    \"FUNCTION\"\n    \"GIT CLONE\"\n    \"HOST\"\n    \"IMPORT\"\n    \"LABEL\"\n    \"LET\"\n    \"PROJECT\"\n    \"RUN\"\n    \"SAVE ARTIFACT\"\n    \"SAVE IMAGE\"\n    \"SET\"\n    \"USER\"\n    \"VERSION\"\n    \"VOLUME\"\n    \"WORKDIR\"\n] @keyword\n\n(for_command [\"FOR\" \"IN\" \"END\"] @keyword.control.repeat)\n\n(if_command [\"IF\" \"END\"] @keyword.control.conditional)\n(elif_block [\"ELSE IF\"] @keyword.control.conditional)\n(else_block [\"ELSE\"] @keyword.control.conditional)\n\n(import_command [\"IMPORT\" \"AS\"] @keyword.control.import)\n\n(try_command [\"TRY\" \"FINALLY\" \"END\"] @keyword.control.exception)\n\n(wait_command [\"WAIT\" \"END\"] @keyword.control)\n(with_docker_command [\"WITH DOCKER\" \"END\"] @keyword.control)\n\n[\n    (comment)\n    (line_continuation_comment)\n] @comment\n\n(line_continuation) @operator\n\n[\n    (target_ref)\n    (target_artifact)\n    (function_ref)\n] @function\n\n(target (identifier) @function)\n\n[\n    (double_quoted_string)\n    (single_quoted_string)\n] @string\n(unquoted_string) @string.special\n(escape_sequence) @constant.character.escape\n\n(variable) @variable\n(expansion [\"$\" \"{\" \"}\" \"(\" \")\"] @punctuation.special)\n(build_arg) @variable\n(options (_) @variable.parameter)\n\n\"=\" @operator\n",
	})
}
