package grammargen

// DotGrammar returns the owned dot grammar.
//
// Baseline: rydesun/tree-sitter-dot 80327abbba6f47530edeb0df9f11bd5d5c93c14d.
// This Go DSL is the canonical gotreesitter source; internal/tablebuild builds its tables.
func DotGrammar() *Grammar {
	g := NewGrammar("dot")

	g.Define("source_file",
		Seq(
			Choice(
				Alias(
					Pat(`[sS][tT][rR][iI][cC][tT]`),
					"strict", false,
				),
				Blank(),
			),
			Choice(
				Alias(
					Pat(`[gG][rR][aA][pP][hH]`),
					"graph", false,
				),
				Alias(
					Pat(`[dD][iI][gG][rR][aA][pP][hH]`),
					"digraph", false,
				),
			),
			Choice(
				Field("id",
					Sym("id"),
				),
				Blank(),
			),
			Field("block",
				Sym("block"),
			),
		))

	g.Define("block",
		Seq(
			Str("{"),
			Choice(
				Sym("stmt_list"),
				Blank(),
			),
			Str("}"),
		))

	g.Define("stmt_list",
		Repeat1(
			Seq(
				Sym("_stmt"),
				Choice(
					Str(";"),
					Blank(),
				),
			),
		))

	g.Define("_stmt",
		Choice(
			Sym("subgraph"),
			Sym("node_stmt"),
			Sym("edge_stmt"),
			Sym("attr_stmt"),
			Sym("attribute"),
		))

	g.Define("subgraph",
		Seq(
			Choice(
				Seq(
					Alias(
						Pat(`[sS][uU][bB][gG][rR][aA][pP][hH]`),
						"subgraph", false,
					),
					Choice(
						Field("id",
							Sym("id"),
						),
						Blank(),
					),
				),
				Blank(),
			),
			Field("block",
				Sym("block"),
			),
		))

	g.Define("node_stmt",
		Seq(
			Sym("node_id"),
			Choice(
				Sym("attr_list"),
				Blank(),
			),
		))

	g.Define("edge_stmt",
		Seq(
			Choice(
				Sym("node_id"),
				Sym("subgraph"),
			),
			Repeat1(
				Seq(
					Sym("edgeop"),
					Choice(
						Sym("node_id"),
						Sym("subgraph"),
					),
				),
			),
			Choice(
				Sym("attr_list"),
				Blank(),
			),
		))

	g.Define("attr_stmt",
		Seq(
			Choice(
				Alias(
					Pat(`[gG][rR][aA][pP][hH]`),
					"graph", false,
				),
				Alias(
					Pat(`[nN][oO][dD][eE]`),
					"node", false,
				),
				Alias(
					Pat(`[eE][dD][gG][eE]`),
					"edge", false,
				),
			),
			Sym("attr_list"),
		))

	g.Define("node_id",
		Seq(
			Sym("id"),
			Choice(
				Sym("port"),
				Blank(),
			),
		))

	g.Define("port",
		Seq(
			Alias(
				Str(":"),
				"operator", true,
			),
			Sym("id"),
			Choice(
				Seq(
					Alias(
						Str(":"),
						"operator", true,
					),
					Sym("id"),
				),
				Blank(),
			),
		))

	g.Define("attr_list",
		Repeat1(
			Seq(
				Str("["),
				Choice(
					Sym("_a_list"),
					Blank(),
				),
				Str("]"),
			),
		))

	g.Define("_a_list",
		Repeat1(
			Seq(
				Sym("attribute"),
				Choice(
					Choice(
						Str(";"),
						Str(","),
					),
					Blank(),
				),
			),
		))

	g.Define("attribute",
		Seq(
			Field("name",
				Sym("id"),
			),
			Alias(
				Str("="),
				"operator", true,
			),
			Field("value",
				Sym("id"),
			),
		))

	g.Define("id",
		Choice(
			Sym("identifier"),
			Sym("number_literal"),
			Sym("html_string"),
			Seq(
				Sym("string_literal"),
				Repeat(
					Seq(
						Alias(
							Str("+"),
							"operator", true,
						),
						Sym("string_literal"),
					),
				),
			),
		))

	g.Define("identifier",
		Pat(`[_\p{XID_Start}][_\p{XID_Continue}]*`))

	g.Define("number_literal",
		Pat(`-?(\.[0-9]+|[0-9]+(\.[0-9]*)?)`))

	g.Define("string_literal",
		Seq(
			Str("\""),
			Pat(`([^"\\]+|\\.)*"`),
		))

	g.Define("html_string",
		Seq(
			Str("<"),
			Choice(
				Alias(
					Sym("_html_internal"),
					"html_internal", true,
				),
				Blank(),
			),
			Str(">"),
		))

	g.Define("_html_internal",
		Repeat1(
			Choice(
				Pat(`[^<>]+`),
				Seq(
					Str("<"),
					Choice(
						Sym("_html_internal"),
						Blank(),
					),
					Str(">"),
				),
			),
		))

	g.Define("edgeop",
		Choice(
			Str("->"),
			Str("--"),
		))

	g.Define("comment",
		Token(
			Choice(
				Seq(
					Str("//"),
					Pat(`.*`),
				),
				Seq(
					Str("/*"),
					Pat(`[^*]*\*+([^/*][^*]*\*+)*`),
					Str("/"),
				),
			),
		))

	g.Define("preproc",
		Seq(
			Str("#"),
			Pat(`.*`),
		))

	g.SetExtras(
		Pat(`\s|\r?\n`),
		Sym("comment"),
		Sym("preproc"),
	)

	g.SetWord("identifier")

	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 1, 5}

	return g
}
