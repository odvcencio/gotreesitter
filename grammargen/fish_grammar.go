package grammargen

// FishGrammar returns the fish grammar.
func FishGrammar() *Grammar {
	g := NewGrammar("fish")

	g.Define("program",
		Repeat(
			Seq(
				Choice(
					Sym("_statement"),
					Blank(),
				),
				Sym("_terminator"),
			),
		))

	g.Define("conditional_execution",
		Choice(
			PrecRight(-1,
				Seq(
					Choice(
						Str("and"),
						Str("or"),
					),
					Sym("_statement"),
				),
			),
			PrecRight(-1,
				Seq(
					Sym("_statement"),
					Choice(
						Str("||"),
						Str("&&"),
					),
					Sym("_statement"),
				),
			),
		))

	g.Define("pipe",
		PrecLeft(0,
			Seq(
				Sym("_statement"),
				Choice(
					Str("&|"),
					Str("2>|"),
					Str("|"),
				),
				Sym("_statement"),
			),
		))

	g.Define("redirect_statement",
		Seq(
			Sym("_statement"),
			Choice(
				Sym("file_redirect"),
				Sym("stream_redirect"),
			),
		))

	g.Define("_terminator",
		Choice(
			Str(";"),
			Str("&"),
			Str("\n"),
			Str("\r"),
			Str("\r\n"),
		))

	g.Define("_statement",
		Choice(
			Sym("conditional_execution"),
			Sym("pipe"),
			Sym("command"),
			Sym("redirect_statement"),
			Sym("begin_statement"),
			Sym("if_statement"),
			Sym("while_statement"),
			Sym("for_statement"),
			Sym("switch_statement"),
			Sym("function_definition"),
			Sym("break"),
			Sym("continue"),
			Sym("return"),
			Sym("negated_statement"),
		))

	g.Define("_terminated_statement",
		Seq(
			Sym("_statement"),
			Sym("_terminator"),
		))

	g.Define("_terminated_opt_statement",
		Seq(
			Choice(
				Sym("_statement"),
				Blank(),
			),
			Sym("_terminator"),
		))

	g.Define("negated_statement",
		PrecLeft(-1,
			Seq(
				Choice(
					Str("!"),
					Str("not"),
				),
				Sym("_statement"),
			),
		))

	g.Define("command_substitution",
		Seq(
			Choice(
				Str("$"),
				Blank(),
			),
			Str("("),
			Repeat(
				Seq(
					Choice(
						Sym("_statement"),
						Blank(),
					),
					Sym("_terminator"),
				),
			),
			Choice(
				Sym("_statement"),
				Blank(),
			),
			Str(")"),
		))

	g.Define("function_definition",
		Seq(
			Str("function"),
			Field("name",
				Sym("_expression"),
			),
			Repeat(
				Field("option",
					Sym("_expression"),
				),
			),
			Sym("_terminator"),
			Repeat(
				Sym("_terminated_statement"),
			),
			Str("end"),
		))

	g.Define("integer",
		Pat(`(-|\+)?\d+`))

	g.Define("float",
		Pat(`(-|\+)?\d+\.\d+`))

	g.Define("return",
		PrecLeft(0,
			Seq(
				Str("return"),
				Choice(
					Sym("_expression"),
					Blank(),
				),
			),
		))

	g.Define("switch_statement",
		Seq(
			Str("switch"),
			Field("value",
				Sym("_expression"),
			),
			Sym("_terminator"),
			Choice(
				Repeat1(
					Sym("case_clause"),
				),
				Blank(),
			),
			Str("end"),
		))

	g.Define("case_clause",
		Seq(
			Str("case"),
			Repeat1(
				Sym("_expression"),
			),
			Sym("_terminator"),
			Choice(
				Repeat1(
					Sym("_terminated_statement"),
				),
				Blank(),
			),
		))

	g.Define("break",
		Str("break"))

	g.Define("continue",
		Str("continue"))

	g.Define("for_statement",
		Seq(
			Str("for"),
			Field("variable",
				Sym("variable_name"),
			),
			Str("in"),
			Repeat1(
				Field("value",
					Sym("_expression"),
				),
			),
			Sym("_terminator"),
			Choice(
				Repeat1(
					Sym("_terminated_statement"),
				),
				Blank(),
			),
			Str("end"),
		))

	g.Define("while_statement",
		Seq(
			Str("while"),
			Field("condition",
				Sym("_terminated_statement"),
			),
			Choice(
				Repeat1(
					Sym("_terminated_opt_statement"),
				),
				Blank(),
			),
			Str("end"),
		))

	g.Define("if_statement",
		Seq(
			Str("if"),
			Field("condition",
				Sym("_terminated_statement"),
			),
			Choice(
				Repeat1(
					Sym("_terminated_opt_statement"),
				),
				Blank(),
			),
			Repeat(
				Sym("else_if_clause"),
			),
			Choice(
				Sym("else_clause"),
				Blank(),
			),
			Str("end"),
		))

	g.Define("else_if_clause",
		Seq(
			Seq(
				Str("else"),
				Str("if"),
			),
			Field("condition",
				Sym("_terminated_statement"),
			),
			Choice(
				Repeat1(
					Sym("_terminated_opt_statement"),
				),
				Blank(),
			),
		))

	g.Define("else_clause",
		Seq(
			Str("else"),
			Sym("_terminator"),
			Choice(
				Repeat1(
					Sym("_terminated_opt_statement"),
				),
				Blank(),
			),
		))

	g.Define("begin_statement",
		Choice(
			Seq(
				Str("begin"),
				Choice(
					Repeat1(
						Sym("_terminated_opt_statement"),
					),
					Blank(),
				),
				Str("end"),
			),
			Seq(
				Alias(
					Sym("_begin_brace"),
					"{", false,
				),
				Repeat(
					Sym("_terminated_opt_statement"),
				),
				Choice(
					Sym("_statement"),
					Blank(),
				),
				Str("}"),
			),
		))

	g.Define("comment",
		Token(
			Prec(-11,
				Pat(`#.*`),
			),
		))

	g.Define("variable_name",
		Pat(`[a-zA-Z0-9_]+`))

	g.Define("variable_expansion",
		PrecLeft(0,
			Seq(
				Str("$"),
				Choice(
					Sym("variable_name"),
					Sym("variable_expansion"),
				),
				Repeat(
					Seq(
						Sym("_concat_list"),
						Sym("list_element_access"),
					),
				),
			),
		))

	g.Define("index",
		Choice(
			Sym("integer"),
			Sym("single_quote_string"),
			Sym("variable_expansion"),
			Sym("double_quote_string"),
			Sym("command_substitution"),
		))

	g.Define("range",
		PrecRight(2,
			Seq(
				Choice(
					Sym("index"),
					Blank(),
				),
				Str(".."),
				Choice(
					Sym("index"),
					Blank(),
				),
			),
		))

	g.Define("list_element_access",
		Seq(
			Str("["),
			Repeat(
				Choice(
					Sym("index"),
					Sym("range"),
				),
			),
			Str("]"),
		))

	g.Define("brace_expansion",
		PrecRight(0,
			Seq(
				Str("{"),
				Seq(
					Choice(
						Sym("_brace_expression"),
						Blank(),
					),
					Repeat(
						Seq(
							Str(","),
							Choice(
								Sym("_brace_expression"),
								Blank(),
							),
						),
					),
				),
				Str("}"),
			),
		))

	g.Define("double_quote_string",
		Seq(
			Str("\""),
			Repeat(
				Choice(
					Pat(`[^\$\\"]+`),
					Sym("variable_expansion"),
					Sym("escape_sequence"),
					Sym("command_substitution"),
				),
			),
			Str("\""),
		))

	g.Define("single_quote_string",
		Seq(
			Str("'"),
			Repeat(
				Choice(
					Pat(`[^'\\]+`),
					Sym("escape_sequence"),
				),
			),
			Str("'"),
		))

	g.Define("escape_sequence",
		Token(
			Seq(
				Str("\\"),
				ImmToken(
					Choice(
						Pat(`[^xXuUc]`),
						Pat(`[0-7]{1,3}`),
						Pat(`x[0-9a-fA-F]{0,2}`),
						Pat(`X[0-9a-fA-F]{0,2}`),
						Pat(`u[0-9a-fA-F]{0,4}`),
						Pat(`U[0-9a-fA-F]{0,8}`),
						Pat(`c[a-zA-Z]?`),
					),
				),
			),
		))

	g.Define("command",
		PrecRight(0,
			Seq(
				Field("name",
					Sym("_expression"),
				),
				Repeat(
					Choice(
						Field("redirect",
							Choice(
								Sym("file_redirect"),
								Sym("stream_redirect"),
							),
						),
						Field("argument",
							Sym("_expression"),
						),
					),
				),
			),
		))

	g.Define("stream_redirect",
		Pat(`\d*(>>|>|<)&[012-]`))

	g.Define("direction",
		Pat(`(\d*|&)(>>?\??|<)`))

	g.Define("file_redirect",
		Seq(
			Field("operator",
				Sym("direction"),
			),
			Field("destination",
				Sym("_expression"),
			),
		))

	g.Define("_special_character",
		Choice(
			Str("["),
			Str("]"),
		))

	g.Define("concatenation",
		Seq(
			Choice(
				Sym("_base_expression"),
				Sym("_special_character"),
			),
			Repeat1(
				Seq(
					Sym("_concat"),
					Choice(
						Sym("_base_expression"),
						Sym("_special_character"),
						Str("#"),
					),
				),
			),
		))

	g.Define("_expression",
		Choice(
			Sym("_base_expression"),
			Sym("concatenation"),
			Alias(
				Sym("_special_character"),
				"word", true,
			),
		))

	g.Define("_base_expression",
		Choice(
			Sym("command_substitution"),
			Sym("single_quote_string"),
			Sym("double_quote_string"),
			Sym("variable_expansion"),
			Sym("word"),
			Sym("integer"),
			Sym("float"),
			Sym("brace_expansion"),
			Sym("escape_sequence"),
			Sym("glob"),
			Sym("home_dir_expansion"),
		))

	g.Define("brace_concatenation",
		Seq(
			Choice(
				Sym("_base_brace_expression"),
				Sym("brace_expansion"),
			),
			Repeat1(
				Seq(
					Sym("_brace_concat"),
					Choice(
						Sym("_base_brace_expression"),
						Sym("brace_expansion"),
					),
				),
			),
		))

	g.Define("_brace_expression",
		Choice(
			Alias(
				Sym("brace_concatenation"),
				"concatenation", true,
			),
			Sym("_base_brace_expression"),
			Sym("brace_expansion"),
		))

	g.Define("_base_brace_expression",
		Choice(
			Sym("command_substitution"),
			Sym("single_quote_string"),
			Sym("double_quote_string"),
			Sym("variable_expansion"),
			Alias(
				Sym("brace_word"),
				"word", true,
			),
			Sym("integer"),
			Sym("float"),
			Sym("escape_sequence"),
			Sym("glob"),
		))

	g.Define("home_dir_expansion",
		Str("~"))

	g.Define("glob",
		Token(
			Repeat1(
				Str("*"),
			),
		))

	g.Define("word",
		Pat(`[^\$\*~#\(\)\{\}\[\]<>"'&\|;\\\s][^\$\*~\(\)\{\}\[\]<>"'&\|;\\\s]*`))

	g.Define("brace_word",
		Pat(`[^\$'\*",\\\{\}\(\)]+`))

	g.SetExtras(
		Sym("comment"),
		Pat(`[\u0009-\u000D\u0085\u2028\u2029\u0020\u3000\u1680\u2000-\u2006\u2008-\u200A\u205F\u00A0\u2007\u202F]+`),
	)

	g.SetExternals(
		Sym("_concat"),
		Sym("_brace_concat"),
		Sym("_concat_list"),
		Sym("_begin_brace"),
	)

	g.SetInline("_terminator", "_statement", "_base_expression")

	// Upstream tree-sitter-fish sets word: ($) => $.word, which assigns
	// keyword_capture_token = sym_word and disables incremental subtree reuse
	// on statement-initial commands whenever _begin_brace is active. Dropping
	// SetWord restores O(log N) subtree reuse while keeping Fish keyword
	// tokenization via maximal-munch lexical precedence (matching
	// grammars/patches/tree-sitter-fish-no-word-token.patch).
	g.Version = [3]uint8{3, 7, 0}
	g.TableBuilder = TableBuilderTreeSitter

	return g
}
