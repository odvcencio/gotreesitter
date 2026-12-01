package grammargen

// RequirementsGrammar returns the owned requirements grammar.
//
// Baseline: tree-sitter-grammars/tree-sitter-requirements caeb2ba854dea55931f76034978de1fd79362939.
// This Go DSL is the canonical gotreesitter source; internal/tablebuild builds its tables.
func RequirementsGrammar() *Grammar {
	g := NewGrammar("requirements")

	g.Define("file",
		Repeat(
			Choice(
				Seq(
					Choice(
						Sym("_space"),
						Blank(),
					),
					Choice(
						Sym("comment"),
						Blank(),
					),
					Pat(`\r?\n`),
				),
				Seq(
					Choice(
						Sym("_space"),
						Blank(),
					),
					Choice(
						Sym("requirement"),
						Sym("url"),
						Alias(
							Pat(`[./]\S*`),
							"path", true,
						),
						Sym("global_opt"),
					),
					Sym("_end_of_line"),
				),
			),
		))

	g.Define("requirement",
		Seq(
			Sym("package"),
			Choice(
				Sym("extras"),
				Blank(),
			),
			Choice(
				Choice(
					Sym("version_spec"),
					Sym("url_spec"),
				),
				Blank(),
			),
			Choice(
				Sym("marker_spec"),
				Blank(),
			),
			Repeat(
				Sym("requirement_opt"),
			),
		))

	g.Define("package",
		Pat(`[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?`))

	g.Define("extras",
		Seq(
			Choice(
				Sym("_space"),
				Blank(),
			),
			Str("["),
			Choice(
				Sym("_space"),
				Blank(),
			),
			Sym("_package_list"),
			Choice(
				Sym("_space"),
				Blank(),
			),
			Str("]"),
		))

	g.Define("_package_list",
		Seq(
			Choice(
				Sym("_space"),
				Blank(),
			),
			Sym("package"),
			Repeat(
				Seq(
					Choice(
						Sym("_space"),
						Blank(),
					),
					Str(","),
					Choice(
						Sym("_space"),
						Blank(),
					),
					Sym("package"),
				),
			),
		))

	g.Define("url_spec",
		Seq(
			Choice(
				Sym("_space"),
				Blank(),
			),
			Str("@"),
			Choice(
				Sym("_space"),
				Blank(),
			),
			Sym("url"),
		))

	g.Define("url",
		Seq(
			Field("scheme",
				Choice(
					Pat(`[a-zA-Z+]+:\/\/`),
					Pat(`[bB][zZ][rR]\+[lL][pP]:`),
				),
			),
			Repeat1(
				Choice(
					Sym("env_var"),
					Pat(`\S`),
				),
			),
		))

	g.Define("version_spec",
		Choice(
			Sym("_version_list"),
			Seq(
				Choice(
					Sym("_space"),
					Blank(),
				),
				Str("("),
				Sym("_version_list"),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Str(")"),
			),
		))

	g.Define("_version_list",
		PrecLeft(0,
			Seq(
				Choice(
					Sym("_space"),
					Blank(),
				),
				Sym("version_cmp"),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Sym("version"),
				Repeat(
					Seq(
						Choice(
							Sym("_space"),
							Blank(),
						),
						Str(","),
						Choice(
							Sym("_space"),
							Blank(),
						),
						Sym("version_cmp"),
						Choice(
							Sym("_space"),
							Blank(),
						),
						Sym("version"),
					),
				),
			),
		))

	g.Define("version",
		Pat(`[a-zA-Z0-9*!+._-]+`))

	g.Define("version_cmp",
		Token(
			Choice(
				Str("<"),
				Str("<="),
				Str("!="),
				Str("=="),
				Str(">="),
				Str(">"),
				Str("!="),
				Str("==="),
				Str("~="),
			),
		))

	g.Define("marker_spec",
		PrecRight(0,
			Seq(
				Choice(
					Sym("_space"),
					Blank(),
				),
				Str(";"),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Sym("_marker"),
			),
		))

	g.Define("marker_op",
		Choice(
			Str("in"),
			Seq(
				Str("not"),
				Sym("_space"),
				Str("in"),
			),
		))

	g.Define("marker_var",
		Choice(
			Str("python_version"),
			Str("python_full_version"),
			Str("os_name"),
			Str("sys_platform"),
			Str("platform_release"),
			Str("platform_system"),
			Str("platform_version"),
			Str("platform_machine"),
			Str("platform_python_implementation"),
			Str("implementation_name"),
			Str("implementation_version"),
			Str("extra"),
		))

	g.Define("_marker",
		Choice(
			Sym("_marker_expr"),
			Sym("_marker_or"),
			Sym("_marker_and"),
			Sym("_marker_paren"),
		))

	g.Define("_marker_expr",
		Seq(
			Sym("marker_var"),
			Choice(
				Sym("_space"),
				Blank(),
			),
			Choice(
				Sym("version_cmp"),
				Sym("marker_op"),
			),
			Choice(
				Sym("_space"),
				Blank(),
			),
			Sym("quoted_string"),
		))

	g.Define("_marker_paren",
		PrecLeft(0,
			Seq(
				Str("("),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Sym("_marker"),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Str(")"),
			),
		))

	g.Define("_marker_and",
		PrecLeft(0,
			Seq(
				Sym("_marker"),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Alias(
					Str("and"),
					"marker_op", true,
				),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Sym("_marker"),
			),
		))

	g.Define("_marker_or",
		PrecLeft(0,
			Seq(
				Sym("_marker"),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Alias(
					Str("or"),
					"marker_op", true,
				),
				Choice(
					Sym("_space"),
					Blank(),
				),
				Sym("_marker"),
			),
		))

	g.Define("global_opt",
		PrecLeft(1,
			Choice(
				Seq(
					Alias(
						Choice(
							Str("--no-binary"),
							Str("--only-binary"),
							Str("--trusted-host"),
							Str("--use-feature"),
						),
						"option", true,
					),
					Choice(
						Str("="),
						Sym("_space"),
					),
					Choice(
						Sym("argument"),
						Sym("quoted_string"),
					),
				),
				Alias(
					Choice(
						Str("--no-index"),
						Str("--prefer-binary"),
						Str("--require-hashes"),
						Str("--pre"),
					),
					"option", true,
				),
				Seq(
					Alias(
						Str("-i"),
						"option", true,
					),
					Choice(
						Sym("_space"),
						Blank(),
					),
					Choice(
						Sym("url"),
						Sym("quoted_string"),
					),
				),
				Seq(
					Alias(
						Choice(
							Str("--index-url"),
							Str("--extra-index-url"),
						),
						"option", true,
					),
					Choice(
						Str("="),
						Sym("_space"),
					),
					Choice(
						Sym("url"),
						Sym("quoted_string"),
					),
				),
				Seq(
					Alias(
						Choice(
							Str("-c"),
							Str("-r"),
						),
						"option", true,
					),
					Choice(
						Sym("_space"),
						Blank(),
					),
					Choice(
						Alias(
							Sym("argument"),
							"path", true,
						),
						Sym("quoted_string"),
					),
				),
				Seq(
					Alias(
						Choice(
							Str("--constraint"),
							Str("--requirement"),
						),
						"option", true,
					),
					Choice(
						Str("="),
						Sym("_space"),
					),
					Choice(
						Alias(
							Sym("argument"),
							"path", true,
						),
						Sym("quoted_string"),
					),
				),
				Seq(
					Alias(
						Choice(
							Str("-e"),
							Str("-f"),
						),
						"option", true,
					),
					Choice(
						Sym("_space"),
						Blank(),
					),
					Choice(
						Alias(
							Sym("argument"),
							"path", true,
						),
						Sym("quoted_string"),
						Sym("url"),
					),
				),
				Seq(
					Alias(
						Choice(
							Str("--editable"),
							Str("--find-links"),
						),
						"option", true,
					),
					Choice(
						Str("="),
						Sym("_space"),
					),
					Choice(
						Alias(
							Sym("argument"),
							"path", true,
						),
						Sym("quoted_string"),
						Sym("url"),
					),
				),
			),
		))

	g.Define("requirement_opt",
		Seq(
			Choice(
				Sym("_space"),
				Blank(),
			),
			Alias(
				Choice(
					Str("--global-option"),
					Str("--config-settings"),
					Str("--hash"),
				),
				"option", true,
			),
			Choice(
				Str("="),
				Sym("_space"),
			),
			Choice(
				Sym("argument"),
				Sym("quoted_string"),
			),
		))

	g.Define("argument",
		Repeat1(
			Pat(`(\S|\\ )`),
		))

	g.Define("quoted_string",
		Choice(
			Seq(
				Str("\""),
				Field("content",
					Pat(`([^"]|\\")+`),
				),
				Str("\""),
			),
			Seq(
				Str("'"),
				Field("content",
					Pat(`([^']|\\')+`),
				),
				Str("'"),
			),
		))

	g.Define("env_var",
		Seq(
			Str("${"),
			Field("name",
				Pat(`[A-Z0-9_]+`),
			),
			Str("}"),
		))

	g.Define("linebreak",
		Seq(
			Str("\\"),
			Sym("_end_of_line"),
		))

	g.Define("_end_of_line",
		Choice(
			Seq(
				Sym("_space"),
				Sym("comment"),
				Pat(`\r?\n`),
			),
			Seq(
				Choice(
					Sym("_space"),
					Blank(),
				),
				Pat(`\r?\n`),
			),
		))

	g.Define("comment",
		Pat(`#[^\n]*`))

	g.Define("_space",
		Prec(-1,
			Repeat1(
				Pat(`[ \t]`),
			),
		))

	g.SetExtras(
		Sym("linebreak"),
	)

	g.SetConflicts(
		[]string{"requirement"},
	)

	g.SetInline("_package_list", "_end_of_line")

	g.SetWord("package")

	g.EmptyReserved = true

	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 5, 0}

	return g
}
