package grammargen

// RobotGrammar returns the owned Robot Framework grammar.
//
// Baseline: https://github.com/Hubro/tree-sitter-robot 278958ff2fc44732833f717ee864c9fe4dae6e11 (1.2.0, ISC).
// Tables are built by internal/tablebuild (TableBuilderTreeSitter).
func RobotGrammar() *Grammar {
	g := NewGrammar("robot")
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{1, 2, 0}

	g.Define("source_file",
		Seq(
			Choice(
				Pat(`\s+`),
				Blank(),
			),
			Repeat(
				Sym("section"),
			),
		))

	g.Define("section",
		Choice(
			Sym("settings_section"),
			Sym("variables_section"),
			Sym("keywords_section"),
			Sym("test_cases_section"),
		))

	g.Define("settings_section",
		Seq(
			Seq(
				Alias(
					Token(
						Seq(
							Str("***"),
							Choice(
								Str(" "),
								Blank(),
							),
							Pat(`[sS][eE][tT][tT][iI][nN][gG][sS]`),
							Choice(
								Str(" "),
								Blank(),
							),
							Str("***"),
						),
					),
					"section_header", true,
				),
				Choice(
					Alias(
						Pat(`[^\r\n]+`),
						"extra_text", true,
					),
					Blank(),
				),
				Sym("_line_break"),
			),
			Repeat(
				Choice(
					Sym("setting_statement"),
					Sym("_empty_line"),
				),
			),
		))

	g.Define("setting_statement",
		Seq(
			Field("name",
				Sym("setting_name"),
			),
			Sym("arguments"),
			Sym("_line_break"),
		))

	g.Define("setting_name",
		Choice(
			Pat(`[lL][iI][bB][rR][aA][rR][yY]`),
			Pat(`[rR][eE][sS][oO][uU][rR][cC][eE]`),
			Pat(`[vV][aA][rR][iI][aA][bB][lL][eE][sS]`),
			Pat(`[dD][oO][cC][uU][mM][eE][nN][tT][aA][tT][iI][oO][nN]`),
			Pat(`[mM][eE][tT][aA][dD][aA][tT][aA]`),
			Pat(`[sS][uU][iI][tT][eE][  ][sS][eE][tT][uU][pP]`),
			Pat(`[sS][uU][iI][tT][eE][  ][tT][eE][aA][rR][dD][oO][wW][nN]`),
			Pat(`[fF][oO][rR][cC][eE][  ][tT][aA][gG][sS]`),
			Pat(`[dD][eE][fF][aA][uU][lL][tT][  ][tT][aA][gG][sS]`),
			Pat(`[tT][eE][sS][tT][  ][sS][eE][tT][uU][pP]`),
			Pat(`[tT][eE][sS][tT][  ][tT][eE][aA][rR][dD][oO][wW][nN]`),
			Pat(`[tT][eE][sS][tT][  ][tT][eE][mM][pP][lL][aA][tT][eE]`),
			Pat(`[tT][eE][sS][tT][  ][tT][iI][mM][eE][oO][uU][tT]`),
			Pat(`[tT][aA][sS][kK][  ][sS][eE][tT][uU][pP]`),
			Pat(`[tT][aA][sS][kK][  ][tT][eE][aA][rR][dD][oO][wW][nN]`),
			Pat(`[tT][aA][sS][kK][  ][tT][eE][mM][pP][lL][aA][tT][eE]`),
			Pat(`[tT][aA][sS][kK][  ][tT][iI][mM][eE][oO][uU][tT]`),
		))

	g.Define("variables_section",
		Seq(
			Seq(
				Alias(
					Token(
						Seq(
							Str("***"),
							Choice(
								Str(" "),
								Blank(),
							),
							Pat(`[vV][aA][rR][iI][aA][bB][lL][eE][sS]`),
							Choice(
								Str(" "),
								Blank(),
							),
							Str("***"),
						),
					),
					"section_header", true,
				),
				Choice(
					Alias(
						Pat(`[^\r\n]+`),
						"extra_text", true,
					),
					Blank(),
				),
				Sym("_line_break"),
			),
			Repeat(
				Choice(
					Sym("variable_definition"),
					Sym("_empty_line"),
				),
			),
		))

	g.Define("variable_definition",
		Seq(
			Seq(
				Str("${"),
				Sym("variable_name"),
				Str("}"),
			),
			Choice(
				Choice(
					Str("="),
					Str(" ="),
				),
				Blank(),
			),
			Sym("arguments"),
			Sym("_line_break"),
		))

	g.Define("keywords_section",
		Seq(
			Seq(
				Alias(
					Token(
						Seq(
							Str("***"),
							Choice(
								Str(" "),
								Blank(),
							),
							Pat(`[kK][eE][yY][wW][oO][rR][dD][sS]`),
							Choice(
								Str(" "),
								Blank(),
							),
							Str("***"),
						),
					),
					"section_header", true,
				),
				Choice(
					Alias(
						Pat(`[^\r\n]+`),
						"extra_text", true,
					),
					Blank(),
				),
				Sym("_line_break"),
			),
			Repeat(
				Choice(
					Sym("keyword_definition"),
					Sym("_empty_line"),
				),
			),
		))

	g.Define("keyword_definition",
		Seq(
			Alias(
				Sym("keyword_name"),
				"name", true,
			),
			Sym("_line_break"),
			Alias(
				Sym("keyword_definition_body"),
				"body", true,
			),
		))

	g.Define("keyword_name",
		Seq(
			Sym("name_chunk"),
			Repeat(
				Seq(
					Choice(
						Str(" "),
						Blank(),
					),
					Choice(
						Sym("name_chunk"),
						Sym("scalar_variable"),
					),
				),
			),
		))

	g.Define("name_chunk",
		Sym("_text_chunk"))

	g.Define("keyword_definition_body",
		PrecRight(0,
			Repeat1(
				Choice(
					Seq(
						Sym("_indentation"),
						Sym("keyword_setting"),
						Sym("_line_break"),
					),
					Seq(
						Sym("_indentation"),
						Sym("statement"),
						Sym("_line_break"),
					),
					Sym("_empty_line"),
				),
			),
		))

	g.Define("keyword_setting",
		Seq(
			Str("["),
			Choice(
				Str(" "),
				Blank(),
			),
			Field("name",
				Sym("keyword_setting_name"),
			),
			Choice(
				Str(" "),
				Blank(),
			),
			Str("]"),
			Sym("arguments"),
		))

	g.Define("keyword_setting_name",
		Choice(
			Pat(`[dD][oO][cC][uU][mM][eE][nN][tT][aA][tT][iI][oO][nN]`),
			Pat(`[tT][aA][gG][sS]`),
			Pat(`[aA][rR][gG][uU][mM][eE][nN][tT][sS]`),
			Pat(`[rR][eE][tT][uU][rR][nN]`),
			Pat(`[tT][eE][aA][rR][dD][oO][wW][nN]`),
			Pat(`[tT][iI][mM][eE][oO][uU][tT]`),
		))

	g.Define("test_cases_section",
		Seq(
			Choice(
				Seq(
					Alias(
						Token(
							Seq(
								Str("***"),
								Choice(
									Str(" "),
									Blank(),
								),
								Pat(`[tT][eE][sS][tT][  ][cC][aA][sS][eE][sS]`),
								Choice(
									Str(" "),
									Blank(),
								),
								Str("***"),
							),
						),
						"section_header", true,
					),
					Choice(
						Alias(
							Pat(`[^\r\n]+`),
							"extra_text", true,
						),
						Blank(),
					),
					Sym("_line_break"),
				),
				Seq(
					Alias(
						Token(
							Seq(
								Str("***"),
								Choice(
									Str(" "),
									Blank(),
								),
								Pat(`[tT][aA][sS][kK][sS]`),
								Choice(
									Str(" "),
									Blank(),
								),
								Str("***"),
							),
						),
						"section_header", true,
					),
					Choice(
						Alias(
							Pat(`[^\r\n]+`),
							"extra_text", true,
						),
						Blank(),
					),
					Sym("_line_break"),
				),
			),
			Repeat(
				Choice(
					Sym("test_case_definition"),
					Sym("_empty_line"),
				),
			),
		))

	g.Define("test_case_definition",
		Seq(
			Alias(
				Sym("text_chunk"),
				"name", true,
			),
			Choice(
				Seq(
					Alias(
						Sym("arguments_without_continuation"),
						"arguments", true,
					),
					Sym("_line_break"),
				),
				Seq(
					Sym("_line_break"),
					Alias(
						Sym("test_case_definition_body"),
						"body", true,
					),
				),
			),
		))

	g.Define("test_case_definition_body",
		PrecRight(0,
			Repeat1(
				Choice(
					Seq(
						Sym("_indentation"),
						Sym("test_case_setting"),
						Sym("_line_break"),
					),
					Seq(
						Sym("_indentation"),
						Sym("statement"),
						Sym("_line_break"),
					),
					Sym("_empty_line"),
				),
			),
		))

	g.Define("test_case_setting",
		Seq(
			Str("["),
			Choice(
				Str(" "),
				Blank(),
			),
			Field("name",
				Sym("test_case_setting_name"),
			),
			Choice(
				Str(" "),
				Blank(),
			),
			Str("]"),
			Sym("arguments"),
		))

	g.Define("test_case_setting_name",
		Choice(
			Pat(`[dD][oO][cC][uU][mM][eE][nN][tT][aA][tT][iI][oO][nN]`),
			Pat(`[tT][aA][gG][sS]`),
			Pat(`[sS][eE][tT][uU][pP]`),
			Pat(`[tT][eE][aA][rR][dD][oO][wW][nN]`),
			Pat(`[tT][eE][mM][pP][lL][aA][tT][eE]`),
			Pat(`[tT][iI][mM][eE][oO][uU][tT]`),
		))

	g.Define("statement",
		Seq(
			Choice(
				Sym("variable_assignment"),
				Sym("keyword_invocation"),
				Sym("return_statement"),
				Sym("if_statement"),
				Sym("inline_if_statement"),
				Sym("try_statement"),
				Sym("while_statement"),
				Sym("for_statement"),
				Sym("continue_statement"),
				Sym("break_statement"),
			),
		))

	g.Define("return_statement",
		PrecRight(0,
			Seq(
				Str("RETURN"),
				Choice(
					Seq(
						Sym("_separator"),
						Alias(
							Sym("argument"),
							"return_value", true,
						),
					),
					Blank(),
				),
			),
		))

	g.Define("variable_assignment",
		Seq(
			Seq(
				Str("${"),
				Sym("variable_name"),
				Str("}"),
			),
			Choice(
				Choice(
					Str("="),
					Str(" ="),
				),
				Blank(),
			),
			Choice(
				Sym("arguments"),
				Blank(),
			),
		))

	g.Define("keyword_invocation",
		Seq(
			Sym("keyword"),
			Choice(
				Sym("arguments"),
				Blank(),
			),
		))

	g.Define("keyword",
		Seq(
			Pat(`[^\[{]`),
			Repeat(
				Seq(
					Choice(
						Str(" "),
						Blank(),
					),
					Choice(
						Sym("name_chunk"),
						Sym("scalar_variable"),
					),
				),
			),
		))

	g.Define("if_statement",
		Seq(
			Str("IF"),
			Sym("_separator"),
			Field("condition",
				Sym("argument"),
			),
			Sym("_line_break"),
			Choice(
				Field("consequence",
					Sym("block"),
				),
				Blank(),
			),
			Repeat(
				Field("alternative",
					Sym("elseif_statement"),
				),
			),
			Choice(
				Field("alternative",
					Sym("else_statement"),
				),
				Blank(),
			),
			Seq(
				Sym("_indentation"),
				Str("END"),
			),
		))

	g.Define("elseif_statement",
		PrecDynamic(100,
			Seq(
				Sym("_indentation"),
				Str("ELSE IF"),
				Sym("_separator"),
				Field("condition",
					Sym("argument"),
				),
				Sym("_line_break"),
				Field("consequence",
					Sym("block"),
				),
			),
		))

	g.Define("else_statement",
		PrecDynamic(100,
			Seq(
				Sym("_indentation"),
				Str("ELSE"),
				Sym("_line_break"),
				Field("consequence",
					Sym("block"),
				),
			),
		))

	g.Define("inline_if_statement",
		Seq(
			Str("IF"),
			Sym("_separator"),
			Sym("argument"),
			Sym("_separator"),
			Sym("inline_statement"),
			Repeat(
				Seq(
					Sym("_separator"),
					Sym("inline_elseif_statement"),
				),
			),
			Choice(
				Seq(
					Sym("_separator"),
					Sym("inline_else_statement"),
				),
				Blank(),
			),
		))

	g.Define("block",
		Repeat1(
			Choice(
				Sym("_empty_line"),
				Seq(
					Sym("_indentation"),
					Sym("statement"),
					Sym("_line_break"),
				),
			),
		))

	g.Define("inline_elseif_statement",
		PrecDynamic(100,
			Seq(
				Str("ELSE IF"),
				Sym("_separator"),
				Sym("argument"),
				Sym("_separator"),
				Sym("inline_statement"),
			),
		))

	g.Define("inline_else_statement",
		PrecDynamic(100,
			Seq(
				Str("ELSE"),
				Sym("_separator"),
				Sym("inline_statement"),
			),
		))

	g.Define("inline_statement",
		Seq(
			Choice(
				Sym("variable_assignment"),
				Sym("keyword_invocation"),
				Sym("return_statement"),
			),
		))

	g.Define("try_statement",
		Seq(
			Str("TRY"),
			Sym("_line_break"),
			Choice(
				Sym("block"),
				Blank(),
			),
			Repeat(
				Sym("except_statement"),
			),
			PrecDynamic(200,
				Choice(
					Sym("else_statement"),
					Blank(),
				),
			),
			Choice(
				Sym("finally_statement"),
				Blank(),
			),
			Sym("_indentation"),
			Str("END"),
		))

	g.Define("except_statement",
		PrecDynamic(100,
			Seq(
				Sym("_indentation"),
				Str("EXCEPT"),
				Choice(
					Sym("arguments"),
					Blank(),
				),
				Sym("_line_break"),
				Choice(
					Sym("block"),
					Blank(),
				),
			),
		))

	g.Define("finally_statement",
		PrecDynamic(100,
			Seq(
				Sym("_indentation"),
				Str("FINALLY"),
				Sym("_line_break"),
				Choice(
					Sym("block"),
					Blank(),
				),
			),
		))

	g.Define("while_statement",
		Seq(
			Str("WHILE"),
			Field("condition",
				Alias(
					Sym("arguments_without_continuation"),
					"arguments", true,
				),
			),
			Sym("_line_break"),
			Field("body",
				Choice(
					Sym("block"),
					Blank(),
				),
			),
			Sym("_indentation"),
			Str("END"),
		))

	g.Define("for_statement",
		Seq(
			Str("FOR"),
			Field("left",
				Alias(
					Repeat1(
						Seq(
							Sym("_separator"),
							Sym("scalar_variable"),
						),
					),
					"variable_list", true,
				),
			),
			Sym("_separator"),
			Field("right",
				Choice(
					Alias(
						Sym("_for_in"),
						"in", true,
					),
					Alias(
						Sym("_for_in_range"),
						"in_range", true,
					),
					Alias(
						Sym("_for_in_enumerate"),
						"in_enumerate", true,
					),
					Alias(
						Sym("_for_in_zip"),
						"in_zip", true,
					),
				),
			),
			Sym("_line_break"),
			Field("body",
				Sym("block"),
			),
			Sym("_indentation"),
			Str("END"),
		))

	g.Define("_for_in",
		Seq(
			Seq(
				Str("IN"),
				Sym("arguments"),
			),
		))

	g.Define("_for_in_range",
		Seq(
			Str("IN RANGE"),
			Sym("_separator"),
			Sym("argument"),
			Choice(
				Seq(
					Sym("_separator"),
					Sym("argument"),
					Choice(
						Seq(
							Sym("_separator"),
							Sym("argument"),
						),
						Blank(),
					),
				),
				Blank(),
			),
		))

	g.Define("_for_in_enumerate",
		Seq(
			Seq(
				Str("IN ENUMERATE"),
				Sym("arguments"),
			),
		))

	g.Define("_for_in_zip",
		Seq(
			Seq(
				Str("IN ZIP"),
				Sym("arguments"),
			),
		))

	g.Define("continue_statement",
		Str("CONTINUE"))

	g.Define("break_statement",
		Str("BREAK"))

	g.Define("arguments",
		Seq(
			Choice(
				Seq(
					Repeat1(
						Seq(
							Sym("_separator"),
							Sym("argument"),
						),
					),
					Repeat(
						Sym("continuation"),
					),
				),
				Repeat1(
					Sym("continuation"),
				),
			),
		))

	g.Define("arguments_without_continuation",
		Repeat1(
			Seq(
				Sym("_separator"),
				Sym("argument"),
			),
		))

	g.Define("continuation",
		PrecDynamic(100,
			Seq(
				Sym("_line_break"),
				Choice(
					Sym("_indentation"),
					Blank(),
				),
				Sym("ellipses"),
				Repeat(
					Seq(
						Sym("_separator"),
						Sym("argument"),
					),
				),
			),
		))

	g.Define("ellipses",
		Str("..."))

	g.Define("indented_ellipses",
		Token(
			Seq(
				Pat(`[ ]{2}|\t`),
				Choice(
					Pat(`[ \t]+`),
					Blank(),
				),
				Str("..."),
			),
		))

	g.Define("argument",
		Seq(
			Choice(
				Sym("text_chunk"),
				Sym("scalar_variable"),
				Sym("list_variable"),
				Sym("dictionary_variable"),
				Sym("inline_python_expression"),
			),
			Repeat(
				Seq(
					Choice(
						Str(" "),
						Blank(),
					),
					Choice(
						Sym("text_chunk"),
						Sym("scalar_variable"),
						Sym("inline_python_expression"),
					),
				),
			),
		))

	g.Define("scalar_variable",
		Seq(
			Str("${"),
			Choice(
				Str(" "),
				Blank(),
			),
			Sym("variable_name"),
			Choice(
				Str(" "),
				Blank(),
			),
			Str("}"),
		))

	g.Define("list_variable",
		Seq(
			Str("@{"),
			Choice(
				Str(" "),
				Blank(),
			),
			Sym("variable_name"),
			Choice(
				Str(" "),
				Blank(),
			),
			Str("}"),
		))

	g.Define("dictionary_variable",
		Seq(
			Str("&{"),
			Choice(
				Str(" "),
				Blank(),
			),
			Sym("variable_name"),
			Choice(
				Str(" "),
				Blank(),
			),
			Str("}"),
		))

	g.Define("inline_python_expression",
		PrecLeft(0,
			Seq(
				Str("${{"),
				Alias(
					Repeat(
						Choice(
							Str("}"),
							Pat(`[^\r\n}]+`),
						),
					),
					"python_expression", true,
				),
				Str("}}"),
			),
		))

	g.Define("variable_name",
		Pat(`[^{}]+`))

	g.Define("text_chunk",
		Sym("_text_chunk"))

	g.Define("_text_chunk",
		Token(
			Seq(
				Choice(
					Pat(`[^\s$@&{#]`),
					Pat(`[$@&][^{]`),
					Pat(`[^$@&]\{`),
				),
				Repeat(
					Choice(
						Pat(`[^\s$@&{]`),
						Pat(`[$@&][^{]`),
						Pat(`[^$@&]\{`),
					),
				),
				Repeat(
					Seq(
						Str(" "),
						Repeat1(
							Choice(
								Pat(`[^\s$@&{]`),
								Pat(`[$@&][^{]`),
								Pat(`[^$@&]\{`),
							),
						),
					),
				),
			),
		))

	g.Define("comment",
		Token(
			Seq(
				Choice(
					Pat(`[ \t]+`),
					Blank(),
				),
				Str("#"),
				Pat(`[^\n]*`),
			),
		))

	g.Define("_separator",
		Token(
			Seq(
				Pat(`[ ]{2}|\t`),
				Choice(
					Pat(`[ \t]+`),
					Blank(),
				),
			),
		))

	g.Define("_indentation",
		Sym("_separator"))

	g.Define("_whitespace",
		Pat(`[ \t]+`))

	g.Define("_line_break",
		Pat(`\s*(\r?\n)`))

	g.Define("_empty_line",
		Seq(
			Choice(
				Pat(`[ \t]+`),
				Blank(),
			),
			Sym("_line_break"),
		))

	g.SetExtras(
		Sym("comment"),
	)

	g.SetConflicts(
		[]string{"keyword_invocation"},
		[]string{"variable_assignment"},
		[]string{"arguments"},
		[]string{"continuation"},
		[]string{"block"},
		[]string{"except_statement"},
		[]string{"except_statement", "continuation"},
		[]string{"finally_statement"},
	)

	g.EmptyReserved = true

	return g
}
