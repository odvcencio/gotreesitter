package grammargen

// HeexGrammar returns the owned HEEx grammar.
//
// Baseline: https://github.com/phoenixframework/tree-sitter-heex b5a7cb5f74dc695a9ff5f04919f872ebc7a895e9 (0.8.1, MIT).
// Tables are built by internal/tablebuild (TableBuilderTreeSitter).
func HeexGrammar() *Grammar {
	g := NewGrammar("heex")
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 8, 1}

	g.Define("fragment",
		Repeat(
			Sym("_node"),
		))

	g.Define("_node",
		Choice(
			Sym("doctype"),
			Sym("tag"),
			Sym("component"),
			Sym("text"),
			Sym("comment"),
			Sym("directive"),
			Sym("expression"),
		))

	g.Define("doctype",
		Seq(
			Str("<!"),
			Str("DOCTYPE"),
			Str("html"),
			Str(">"),
		))

	g.Define("tag",
		Choice(
			Seq(
				Sym("start_tag"),
				Repeat(
					Sym("_node"),
				),
				Sym("end_tag"),
			),
			Sym("self_closing_tag"),
		))

	g.Define("component",
		Choice(
			Seq(
				Sym("start_component"),
				Repeat(
					Choice(
						Sym("_node"),
						Sym("slot"),
					),
				),
				Sym("end_component"),
			),
			Sym("self_closing_component"),
		))

	g.Define("slot",
		Choice(
			Seq(
				Sym("start_slot"),
				Repeat(
					Sym("_node"),
				),
				Sym("end_slot"),
			),
			Sym("self_closing_slot"),
		))

	g.Define("start_tag",
		Seq(
			Str("<"),
			Sym("tag_name"),
			Repeat(
				Choice(
					Sym("attribute"),
					Sym("expression"),
					Sym("special_attribute"),
				),
			),
			Str(">"),
		))

	g.Define("end_tag",
		Seq(
			Str("</"),
			Sym("tag_name"),
			Str(">"),
		))

	g.Define("self_closing_tag",
		Seq(
			Str("<"),
			Sym("tag_name"),
			Repeat(
				Choice(
					Sym("attribute"),
					Sym("expression"),
					Sym("special_attribute"),
				),
			),
			Str("/>"),
		))

	g.Define("start_component",
		Seq(
			Str("<"),
			Sym("component_name"),
			Repeat(
				Choice(
					Sym("attribute"),
					Sym("expression"),
					Sym("special_attribute"),
				),
			),
			Str(">"),
		))

	g.Define("end_component",
		Seq(
			Str("</"),
			Sym("component_name"),
			Str(">"),
		))

	g.Define("self_closing_component",
		Seq(
			Str("<"),
			Sym("component_name"),
			Repeat(
				Choice(
					Sym("attribute"),
					Sym("expression"),
					Sym("special_attribute"),
				),
			),
			Str("/>"),
		))

	g.Define("start_slot",
		Seq(
			Str("<:"),
			Alias(
				Sym("tag_name"),
				"slot_name", true,
			),
			Repeat(
				Choice(
					Sym("attribute"),
					Sym("expression"),
					Sym("special_attribute"),
				),
			),
			Str(">"),
		))

	g.Define("end_slot",
		Seq(
			Str("</:"),
			Alias(
				Sym("tag_name"),
				"slot_name", true,
			),
			Str(">"),
		))

	g.Define("self_closing_slot",
		Seq(
			Str("<:"),
			Alias(
				Sym("tag_name"),
				"slot_name", true,
			),
			Repeat(
				Choice(
					Sym("attribute"),
					Sym("expression"),
					Sym("special_attribute"),
				),
			),
			Str("/>"),
		))

	g.Define("expression",
		Seq(
			Str("{"),
			PrecLeft(0,
				Seq(
					Alias(
						Repeat(
							Sym("_expression_value"),
						),
						"expression_value", true,
					),
					Str("}"),
				),
			),
		))

	g.Define("_expression_value",
		Choice(
			Pat(`[^{}]+`),
			Seq(
				Alias(
					Str("{"),
					"left", false,
				),
				Repeat(
					Sym("_expression_value"),
				),
				Alias(
					Str("}"),
					"right", false,
				),
			),
		))

	g.Define("special_attribute",
		Seq(
			Sym("special_attribute_name"),
			Str("="),
			Sym("expression"),
		))

	g.Define("special_attribute_name",
		Choice(
			Str(":let"),
			Str(":for"),
			Str(":stream"),
			Str(":if"),
		))

	g.Define("attribute",
		Seq(
			Sym("attribute_name"),
			Choice(
				Seq(
					Str("="),
					Choice(
						Sym("quoted_attribute_value"),
						Sym("attribute_value"),
						Sym("expression"),
					),
				),
				Blank(),
			),
		))

	g.Define("attribute_value",
		Pat(`[^<>{}"'=\s]+`))

	g.Define("quoted_attribute_value",
		Choice(
			Seq(
				Str("'"),
				Choice(
					Alias(
						Pat(`[^']+`),
						"attribute_value", true,
					),
					Blank(),
				),
				Str("'"),
			),
			Seq(
				Str("\""),
				Choice(
					Alias(
						Pat(`[^"]+`),
						"attribute_value", true,
					),
					Blank(),
				),
				Str("\""),
			),
		))

	g.Define("directive",
		Seq(
			Choice(
				Str("<%"),
				Str("<%="),
				Str("<%%"),
				Str("<%%="),
			),
			PrecLeft(0,
				Seq(
					Choice(
						Sym("partial_expression_value"),
						Sym("ending_expression_value"),
						Sym("expression_value"),
					),
					Str("%>"),
				),
			),
		))

	g.Define("comment",
		Choice(
			Sym("_html_comment"),
			Sym("_bang_comment"),
			Sym("_hash_comment"),
		))

	g.Define("_html_comment",
		Seq(
			Str("<!--"),
			PrecLeft(0,
				Seq(
					Repeat(
						Pat(`[^-]+|-`),
					),
					Str("-->"),
				),
			),
		))

	g.Define("_bang_comment",
		Seq(
			Str("<%!--"),
			PrecLeft(0,
				Seq(
					Repeat(
						Pat(`[^-]+|-`),
					),
					Str("--%>"),
				),
			),
		))

	g.Define("_hash_comment",
		Seq(
			Str("<%#"),
			PrecLeft(0,
				Seq(
					Repeat(
						Sym("_code"),
					),
					Str("%>"),
				),
			),
		))

	g.Define("expression_value",
		Repeat1(
			Sym("_code"),
		))

	g.Define("partial_expression_value",
		Seq(
			Repeat(
				Sym("_code"),
			),
			Choice(
				Str("do"),
				Str("->"),
			),
			Choice(
				Seq(
					Str("#"),
					Repeat(
						Sym("_code"),
					),
				),
				Blank(),
			),
		))

	g.Define("ending_expression_value",
		Seq(
			Pat(`end[\)\]\}]*`),
			Repeat(
				Sym("_code"),
			),
		))

	g.Define("component_name",
		Choice(
			Seq(
				Choice(
					Sym("module"),
					Blank(),
				),
				Seq(
					Str("."),
					Sym("function"),
				),
			),
			Sym("module"),
		))

	g.Define("module",
		Pat(`([A-Z][^\-<>{}!"'/=\s\.]*)(\.[A-Z][^\-<>{}!"'/=\s\.]*)*`))

	g.Define("function",
		Pat(`[a-z][^\-<>{}!"'/=\s\.]*`))

	g.Define("_code",
		Pat(`[^%\s]+|[%\s]`))

	g.Define("tag_name",
		Pat(`[a-z]+[^<>{}!"'/=\s]*`))

	g.Define("attribute_name",
		Token(
			Prec(-1,
				Pat(`[^:<>{}"'/=\s][^<>{}"'/=\s]*`),
			),
		))

	g.Define("text",
		Pat(`[^<>{}\s]([^<>{}]*[^<>{}\s])?`))

	g.SetExtras(
		Pat(`\s`),
	)

	return g
}
