package grammargen

// PropertiesGrammar returns the owned properties grammar.
//
// Baseline: tree-sitter-grammars/tree-sitter-properties 6310671b24d4e04b803577b1c675d765cbd5773b.
// This Go DSL is the canonical gotreesitter source; internal/tablebuild builds its tables.
func PropertiesGrammar() *Grammar {
	g := NewGrammar("properties")

	g.Define("file",
		Repeat(
			Seq(
				Repeat(
					Sym("_space"),
				),
				Choice(
					Choice(
						Sym("property"),
						Sym("comment"),
					),
					Blank(),
				),
				Choice(
					Sym("_eol"),
					Sym("_eof"),
				),
			),
		))

	g.Define("property",
		PrecLeft(1,
			Seq(
				Sym("key"),
				Repeat(
					Sym("_space"),
				),
				Choice(
					Choice(
						Str("="),
						Str(":"),
					),
					Blank(),
				),
				Repeat(
					Sym("_space"),
				),
				Choice(
					Sym("value"),
					Blank(),
				),
			),
		))

	g.Define("key",
		PrecRight(0,
			Repeat1(
				Choice(
					Str("."),
					Sym("_char"),
					Sym("escape"),
					Sym("_index"),
				),
			),
		))

	g.Define("_index",
		Seq(
			Str("["),
			Alias(
				Repeat(
					Sym("_char"),
				),
				"index", true,
			),
			Str("]"),
		))

	g.Define("value",
		Repeat1(
			Choice(
				Sym("_char"),
				Sym("escape"),
				Sym("substitution"),
				Sym("_linebreak"),
			),
		))

	g.Define("substitution",
		Seq(
			Str("${"),
			Repeat1(
				Choice(
					Sym("key"),
					Sym("substitution"),
				),
			),
			Choice(
				Choice(
					Sym("_default"),
					Sym("_secret"),
				),
				Blank(),
			),
			Str("}"),
		))

	g.Define("_default",
		Seq(
			Str(":"),
			Choice(
				Field("default",
					Sym("_content"),
				),
				Blank(),
			),
		))

	g.Define("_secret",
		Seq(
			Str("::"),
			Alias(
				Sym("_content"),
				"secret", true,
			),
		))

	g.Define("_content",
		Repeat1(
			Choice(
				Sym("_char"),
				Sym("escape"),
				Sym("substitution"),
			),
		))

	g.Define("_linebreak",
		Seq(
			Str("\\"),
			Sym("_eol"),
		))

	g.Define("escape",
		Choice(
			Pat(`\\[^\r\n]`),
			Pat(`\\u[0-9a-fA-F]{4}`),
		))

	g.Define("comment",
		Pat(`[#!].*`))

	g.Define("_space",
		Pat(`[ \t\f]`))

	g.Define("_char",
		Prec(-1,
			Pat(`.`),
		))

	g.Define("_eol",
		Pat(`[\r\n]|\r\n`))

	g.SetExternals(
		Sym("_eof"),
	)

	g.EmptyReserved = true

	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{0, 3, 0}

	return g
}
