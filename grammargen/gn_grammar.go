package grammargen

// GnGrammar returns the owned gn grammar.
//
// Baseline: tree-sitter-grammars/tree-sitter-gn bc06955bc1e3c9ff8e9b2b2a55b38b94da923c05.
// This Go DSL is the canonical gotreesitter source; internal/tablebuild builds its tables.
func GnGrammar() *Grammar {
	g := NewGrammar("gn")

	g.Define("source_file",
		Repeat(
			Sym("statement"),
		))

	g.Define("statement",
		Choice(
			Sym("import_statement"),
			Sym("if_statement"),
			Sym("foreach_statement"),
			Sym("assignment_statement"),
			Sym("expression"),
		))

	g.Define("import_statement",
		Seq(
			Str("import"),
			Str("("),
			Sym("expression"),
			Str(")"),
		))

	g.Define("if_statement",
		PrecRight(0,
			Seq(
				Str("if"),
				Str("("),
				Field("condition",
					Sym("expression"),
				),
				Str(")"),
				Field("consequence",
					Sym("block"),
				),
				Repeat(
					Sym("else_statement"),
				),
			),
		))

	g.Define("else_statement",
		Seq(
			Str("else"),
			Field("alternative",
				Choice(
					Sym("if_statement"),
					Sym("block"),
				),
			),
		))

	g.Define("foreach_statement",
		Seq(
			Str("foreach"),
			Str("("),
			Field("item",
				Sym("identifier"),
			),
			Str(","),
			Field("list",
				Sym("expression"),
			),
			Str(")"),
			Sym("block"),
		))

	g.Define("block",
		Seq(
			Str("{"),
			Repeat(
				Sym("statement"),
			),
			Str("}"),
		))

	g.Define("assignment_statement",
		Seq(
			Choice(
				Sym("identifier"),
				Sym("array_access"),
				Sym("scope_access"),
			),
			Choice(
				Str("="),
				Str("+="),
				Str("-="),
			),
			Sym("expression"),
		))

	g.Define("expression",
		Choice(
			Sym("unary_expression"),
			Sym("binary_expression"),
			Sym("primary_expression"),
		))

	g.Define("primary_expression",
		Choice(
			Sym("identifier"),
			Sym("integer"),
			Sym("string"),
			Sym("boolean"),
			Sym("call_expression"),
			Sym("array_access"),
			Sym("scope_access"),
			Sym("block"),
			Sym("parenthesized_expression"),
			Sym("list"),
		))

	g.Define("unary_expression",
		PrecLeft(1,
			Seq(
				Str("!"),
				Sym("primary_expression"),
			),
		))

	g.Define("binary_expression",
		Choice(
			PrecLeft(4,
				Seq(
					Field("left",
						Sym("expression"),
					),
					Field("operator",
						Choice(
							Str("+"),
							Str("-"),
						),
					),
					Field("right",
						Sym("expression"),
					),
				),
			),
			PrecLeft(4,
				Seq(
					Field("left",
						Sym("expression"),
					),
					Field("operator",
						Choice(
							Str("<"),
							Str("<="),
							Str(">"),
							Str(">="),
						),
					),
					Field("right",
						Sym("expression"),
					),
				),
			),
			PrecLeft(3,
				Seq(
					Field("left",
						Sym("expression"),
					),
					Field("operator",
						Choice(
							Str("=="),
							Str("!="),
						),
					),
					Field("right",
						Sym("expression"),
					),
				),
			),
			PrecLeft(2,
				Seq(
					Field("left",
						Sym("expression"),
					),
					Field("operator",
						Str("&&"),
					),
					Field("right",
						Sym("expression"),
					),
				),
			),
			PrecLeft(1,
				Seq(
					Field("left",
						Sym("expression"),
					),
					Field("operator",
						Str("||"),
					),
					Field("right",
						Sym("expression"),
					),
				),
			),
		))

	g.Define("call_expression",
		PrecLeft(5,
			Seq(
				Field("function",
					Sym("identifier"),
				),
				Str("("),
				Choice(
					Seq(
						Sym("expression"),
						Repeat(
							Seq(
								Str(","),
								Sym("expression"),
							),
						),
						Choice(
							Str(","),
							Blank(),
						),
					),
					Blank(),
				),
				Str(")"),
				Choice(
					Sym("block"),
					Blank(),
				),
			),
		))

	g.Define("array_access",
		PrecLeft(6,
			Seq(
				Field("array",
					Sym("expression"),
				),
				Str("["),
				Field("index",
					Sym("expression"),
				),
				Str("]"),
			),
		))

	g.Define("scope_access",
		PrecLeft(6,
			Seq(
				Field("scope",
					Sym("expression"),
				),
				Str("."),
				Field("field",
					Sym("identifier"),
				),
			),
		))

	g.Define("parenthesized_expression",
		Seq(
			Str("("),
			Sym("expression"),
			Str(")"),
		))

	g.Define("list",
		Seq(
			Str("["),
			Choice(
				Seq(
					Sym("expression"),
					Repeat(
						Seq(
							Str(","),
							Sym("expression"),
						),
					),
					Choice(
						Str(","),
						Blank(),
					),
				),
				Blank(),
			),
			Str("]"),
		))

	g.Define("string",
		Seq(
			Str("\""),
			Choice(
				Sym("string_content"),
				Blank(),
			),
			Str("\""),
		))

	g.Define("string_content",
		Repeat1(
			Choice(
				Sym("escape_sequence"),
				Sym("expansion"),
				Sym("_string_content"),
			),
		))

	g.Define("escape_sequence",
		Pat(`\\["$\\]`))

	g.Define("expansion",
		Choice(
			Seq(
				Str("$"),
				Choice(
					Sym("identifier"),
					Sym("hex"),
				),
			),
			Seq(
				Str("${"),
				Choice(
					Sym("identifier"),
					Sym("array_access"),
					Sym("scope_access"),
				),
				Str("}"),
			),
		))

	g.Define("integer",
		Pat(`-?\d+`))

	g.Define("hex",
		Pat(`0x[0-9a-fA-F]+`))

	g.Define("boolean",
		Choice(
			Str("true"),
			Str("false"),
		))

	g.Define("identifier",
		Pat(`[a-zA-Z_][a-zA-Z0-9_]*`))

	g.Define("comment",
		Token(
			Seq(
				Str("#"),
				Pat(`.*`),
			),
		))

	g.SetExtras(
		Pat(`\s`),
		Sym("comment"),
	)

	g.SetExternals(
		Sym("_string_content"),
	)

	g.SetWord("identifier")

	g.SetSupertypes("statement", "expression")

	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{1, 0, 0}

	return g
}
