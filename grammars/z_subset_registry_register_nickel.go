//go:build grammar_subset && grammar_subset_nickel

package grammars

func init() {
	Register(LangEntry{
		Name:           "nickel",
		Extensions:     []string{".ncl"},
		Language:       NickelLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "(comment) @comment @spell\n(annot_atom doc: (static_string) @spell)\n\n[\n  \"forall\"\n  \"in\"\n  \"let\"\n  \"default\"\n  \"doc\"\n  \"rec\"\n  \"optional\"\n  \"priority\"\n  \"force\"\n  \"not_exported\"\n] @keyword\n\n\"fun\" @keyword.function\n\n\"import\" @include\n\n[ \"if\" \"then\" \"else\" ] @keyword.conditional\n\"match\" @keyword.conditional\n\n(types) @type\n\"Array\" @type.builtin\n\n; BUILTIN Constants\n(bool) @boolean\n\"null\" @constant.builtin\n(enum_tag) @constant\n\n\n(num_literal) @number\n[\n (infix_op)\n \"|>\"\n \"=\"\n \"&\"\n \"==\"\n \"/\"\n \"!=\"\n \"<\"\n \">\"\n] @operator\n\n(type_atom) @type\n\n(chunk_literal_single) @string\n(chunk_literal_multi) @string\n\n(str_esc_char) @string.escape\n\n[\n \"{\" \"}\"\n \"(\" \")\"\n \"[|\" \"|]\"\n \"[\" \"]\"\n] @punctuation.bracket\n\n[\n \",\"\n \".\"\n \":\"\n \"|\"\n \"->\"\n \"+\"\n \"-\"\n \"*\"\n] @punctuation.delimiter\n\n(multstr_start) @punctuation.bracket\n(multstr_end) @punctuation.bracket\n(interpolation_start) @punctuation.special\n(interpolation_end) @punctuation.special\n\n\n(builtin) @function.builtin\n\n(fun_expr\n  (pattern_fun\n    (ident) @parameter\n  )\n)\n\n; application where the head terms is an identifier: function arg1 arg2 arg3\n(applicative t1:\n  (applicative . (record_operand (atom (ident))) @function)\n)\n\n; application where the head terms is a record field path: foo.bar.function arg1 arg2 arg3\n(applicative t1:\n  (applicative . (record_operand (record_operation_chain)) @function)\n)\n(str_chunks) @string\n\n(_\n  (interpolation_start)\n  (term) @string.special\n)\n\n(field_path_elem)  @property\n\n(infix_expr\n  op: (infix_b_op_6)\n  t2: (infix_expr (applicative . (record_operand (record_operation_chain) @function )))\n)\n",
	})
}
