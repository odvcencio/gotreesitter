package grammargen

import "fmt"

// JavaScriptGrammar returns the canonical owned JavaScript grammar
// (tree-sitter-javascript 0.25.0, grammars/languages.lock), built by
// internal/tablebuild (TableBuilderTreeSitter) with ES2018 tagged-template
// invalid backslash escape support (#1669 / tree-sitter-javascript#337).
func JavaScriptGrammar() *Grammar {
	g := javascriptUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	// tree-sitter-javascript's tree-sitter.json, version 0.25.0.
	g.Version = [3]uint8{0, 25, 0}
	applyES2018TaggedTemplateEscapes(g)
	return g
}

// TypeScriptGrammar returns the canonical owned TypeScript grammar
// (tree-sitter-typescript 0.23.2, grammars/languages.lock, including the
// import_type/variance/tuple-label/generic-tagged-template overlay), built by
// internal/tablebuild (TableBuilderTreeSitter) with ES2018 tagged-template
// invalid backslash escape support (#1669 / tree-sitter-javascript#337) and
// contextual `as`/`satisfies` binding support after `let` (#2120).
// TSXGrammar derives TSX from this grammar without duplicating rules.
func TypeScriptGrammar() *Grammar {
	g := typescriptUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	// tree-sitter-typescript's tree-sitter.json, version 0.23.2.
	g.Version = [3]uint8{0, 23, 2}
	applyES2018TaggedTemplateEscapes(g)
	applyContextualLetBindings(g)
	return g
}

// applyContextualLetBindings allows contextual keywords `as` and `satisfies`
// as variable names immediately after `let` (e.g., `let as = 1;`,
// `let satisfies = 1;`, `for (let as of xs) {}`), while preserving
// `as_expression` / `satisfies_expression` (e.g., `let as number;`,
// `const x = let as number;`) and keeping `{lexical_declaration, primary_expression}`
// static for normal `let` declarations such as `let [a, b, c] = xs;` (#2120).
//
// In the baseline grammar, after shifting `let`, `primary_expression -> "let"`
// is active alongside `lexical_declaration -> "let" variable_declarator ...`.
// Because `as` and `satisfies` appear in FOLLOW(expression) via `as_expression`
// and `satisfies_expression`, the keyword lexer emits `"as"` / `"satisfies"`
// instead of falling back to `identifier` via KeywordCapture. The parser then
// commits to reducing `let` to `primary_expression` and fails on `=`, `:`, `!`,
// `,`, `;`, or `of`/`in`.
//
// Using a separate hidden `_contextual_lexical_declaration` (aliased to
// `lexical_declaration`) avoids changing the static precedence of
// `lexical_declaration` over `primary_expression` for `[` / `{` / identifiers.
// GLR forks only on `"as"` / `"satisfies"` right after `let`.
func applyContextualLetBindings(g *Grammar) {
	ctxName := func() *Rule {
		return Choice(
			Alias(Str("as"), "identifier", true),
			Alias(Str("satisfies"), "identifier", true),
		)
	}

	g.Define("_contextual_variable_declarator",
		Choice(
			Seq(
				Field("name", ctxName()),
				Field("type", Choice(Sym("type_annotation"), Blank())),
				Choice(Sym("_initializer"), Blank()),
			),
			PrecNamed("declaration",
				Seq(
					Field("name", ctxName()),
					Str("!"),
					Field("type", Sym("type_annotation")),
				),
			),
		))

	g.Define("_contextual_lexical_declaration",
		Seq(
			Field("kind", Str("let")),
			Seq(
				Alias(Sym("_contextual_variable_declarator"), "variable_declarator", true),
				Repeat(Seq(Str(","), Sym("variable_declarator"))),
			),
			Sym("_semicolon"),
		))

	decl, ok := g.Rules["declaration"]
	if !ok {
		panic(fmt.Sprintf("%s: missing declaration rule", g.Name))
	}
	if replaceRuleSymbol(decl, "lexical_declaration", func() *Rule {
		return Choice(
			Sym("lexical_declaration"),
			Alias(Sym("_contextual_lexical_declaration"), "lexical_declaration", true),
		)
	}) != 1 {
		panic(fmt.Sprintf("%s: expected exactly one lexical_declaration in declaration", g.Name))
	}

	forStmt, ok := g.Rules["for_statement"]
	if !ok {
		panic(fmt.Sprintf("%s: missing for_statement rule", g.Name))
	}
	if replaceRuleSymbol(forStmt, "lexical_declaration", func() *Rule {
		return Choice(
			Sym("lexical_declaration"),
			Alias(Sym("_contextual_lexical_declaration"), "lexical_declaration", true),
		)
	}) != 1 {
		panic(fmt.Sprintf("%s: expected exactly one lexical_declaration in for_statement", g.Name))
	}

	forHeader, ok := g.Rules["_for_header"]
	if !ok || len(forHeader.Children) < 2 || forHeader.Children[1].Kind != RuleChoice {
		panic(fmt.Sprintf("%s: unexpected _for_header shape", g.Name))
	}
	fhChoice := forHeader.Children[1]
	fhChoice.Children = append(fhChoice.Children,
		Seq(
			Field("kind", Str("let")),
			Field("left", ctxName()),
			Choice(Sym("_automatic_semicolon"), Blank()),
		),
	)

	g.Conflicts = append(g.Conflicts,
		[]string{"_contextual_lexical_declaration", "primary_expression"},
		[]string{"_contextual_lexical_declaration", "_for_header", "primary_expression"},
		[]string{"_contextual_variable_declarator", "_for_header"},
	)
}

func replaceRuleSymbol(r *Rule, symName string, replacement func() *Rule) int {
	if r == nil {
		return 0
	}
	count := 0
	for i, c := range r.Children {
		if c.Kind == RuleSymbol && c.Value == symName {
			r.Children[i] = replacement()
			count++
		} else {
			count += replaceRuleSymbol(c, symName, replacement)
		}
	}
	return count
}

// applyES2018TaggedTemplateEscapes relaxes escape-sequence matching inside
// tagged template literals (`call_expression` with `arguments: template_string`)
// per ES2018 (ECMA-262 §12.9.6), while keeping strict `escape_sequence` in
// regular strings and untagged template literals.
//
// In upstream tree-sitter-javascript, `escape_sequence` already accepts every
// backslash pair except incomplete `\x` (not followed by 2 hex digits) and
// incomplete `\u` (not followed by 4 hex digits or `{hex+}`). Adding a lower-
// priority immediate token `\\[xu]` aliased to `string_fragment` inside
// `_tagged_template_string` (aliased to `template_string` in `call_expression`)
// accepts all valid ES2018 raw tagged templates such as String.raw`\x`,
// String.raw`\u945`, and String.raw`C:\Users\a b\.t3\x` while preserving:
//   - identical AST node types (`template_string`, `string_fragment`, `escape_sequence`),
//   - maximal-munch preference for valid `\xHH` / `\uHHHH` / `\u{H+}` escapes,
//   - escaped backtick “ \` “, escaped backslash `\\`, and escaped `\$`,
//   - syntax errors on unterminated templates (trailing `\` or “ \` “ at EOF),
//   - strict error reporting on untagged templates (“ `\x` “) and strings (`"\x"`),
//   - identical ExternalLexStates rows (since `escape_sequence` stays valid).
func applyES2018TaggedTemplateEscapes(g *Grammar) {
	g.Define("_tagged_template_string",
		Seq(
			Str("`"),
			Repeat(
				Choice(
					Alias(
						Sym("_template_chars"),
						"string_fragment", true,
					),
					Sym("escape_sequence"),
					Alias(
						ImmToken(
							Prec(-1,
								Seq(
									Str("\\"),
									Pat(`[xu]`),
								),
							),
						),
						"string_fragment", true,
					),
					Sym("template_substitution"),
				),
			),
			Str("`"),
		))

	callExpr, ok := g.Rules["call_expression"]
	if !ok {
		panic(fmt.Sprintf("%s: missing call_expression rule", g.Name))
	}
	rewrote := rewriteTaggedTemplateArguments(callExpr)
	if rewrote == 0 {
		panic(fmt.Sprintf("%s: call_expression has no arguments: template_string branch", g.Name))
	}
}

func rewriteTaggedTemplateArguments(r *Rule) int {
	if r == nil {
		return 0
	}
	if r.Kind == RuleField && r.Value == "arguments" && len(r.Children) == 1 &&
		r.Children[0].Kind == RuleSymbol && r.Children[0].Value == "template_string" {
		r.Children[0] = Alias(Sym("_tagged_template_string"), "template_string", true)
		return 1
	}
	count := 0
	for _, c := range r.Children {
		count += rewriteTaggedTemplateArguments(c)
	}
	return count
}
