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
// invalid backslash escape support (#1669 / tree-sitter-javascript#337).
// TSXGrammar derives TSX from this grammar without duplicating rules.
func TypeScriptGrammar() *Grammar {
	g := typescriptUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	// tree-sitter-typescript's tree-sitter.json, version 0.23.2.
	g.Version = [3]uint8{0, 23, 2}
	applyES2018TaggedTemplateEscapes(g)
	return g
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
