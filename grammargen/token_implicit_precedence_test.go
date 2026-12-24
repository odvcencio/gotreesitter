package grammargen

import "testing"

// stringBeatsImmediatePatternGrammar has the shape of tree-sitter-c's
// preprocessor rules: after `f()` the string "\n" ends a statement and the
// pattern token.immediate(/\r?\n/) continues a definition. Both match the
// same newline in the same parser state.
func stringBeatsImmediatePatternGrammar() *Grammar {
	g := NewGrammar("string_beats_immediate_pattern")
	g.Define("source_file", Seq(
		Repeat(Seq(Sym("_statement"), Str("\n"))),
		Optional(Sym("_statement")),
	))
	g.Define("_statement", Choice(Sym("call"), Sym("definition")))
	g.Define("call", Seq(Sym("identifier"), Str("("), Str(")")))
	g.Define("definition", Seq(
		Sym("identifier"), Str("("), Str(")"),
		ImmToken(Pat(`\r?\n`)),
		Str("="), Sym("identifier"),
	))
	g.Define("identifier", Pat(`[a-z]+`))
	g.SetExtras(Pat(`[ \t]`))
	return g
}

// TestLexStringBeatsImmediatePatternOnSameSpan checks that a string token
// beats a pattern-bodied token.immediate() that matches the same text.
// Tree-sitter ranks the two by implicit precedence: 2 for a string and 1 for
// an immediate pattern (expand_tokens.rs get_implicit_precedence;
// token_conflicts.rs prefer_token compares it after explicit precedence).
func TestLexStringBeatsImmediatePatternOnSameSpan(t *testing.T) {
	checkTrees(t, stringBeatsImmediatePatternGrammar, []builderTreeCase{
		{"", "(source_file)"},
		{"f()", "(source_file (call (identifier)))"},
		{"f()\n", "(source_file (call (identifier)))"},
		{"f()\ng()", "(source_file (call (identifier)) (call (identifier)))"},
		{"f() \ng()\n", "(source_file (call (identifier)) (call (identifier)))"},
	})
}

// immediatePatternTwinGrammar has the shape of tree-sitter-earthfile's
// _string_base_alpha and _immediate_string_base_alpha: the same regex, once
// plain and once as token.immediate(). After `ab.` both are valid.
func immediatePatternTwinGrammar() *Grammar {
	g := NewGrammar("immediate_pattern_twin")
	g.Define("source_file", Repeat(Sym("name")))
	g.Define("name", Seq(
		Sym("alpha"),
		Repeat(Choice(Sym("imm_alpha"), ImmToken(Str(".")))),
	))
	g.Define("alpha", Pat(`[a-z]+`))
	g.Define("imm_alpha", ImmToken(Pat(`[a-z]+`)))
	g.SetExtras(Pat(`\s`))
	return g
}

// TestLexImmediatePatternBeatsPlainTwinOnSameSpan checks that a
// token.immediate() pattern beats a plain pattern that matches the same
// text: implicit precedence 1 against 0 (expand_tokens.rs
// get_implicit_precedence).
func TestLexImmediatePatternBeatsPlainTwinOnSameSpan(t *testing.T) {
	checkTrees(t, immediatePatternTwinGrammar, []builderTreeCase{
		{"", "(source_file)"},
		{"ab", "(source_file (name (alpha)))"},
		{"ab.cd", "(source_file (name (alpha) (imm_alpha)))"},
		{"ab.cd ef\n", "(source_file (name (alpha) (imm_alpha)) (name (alpha)))"},
	})
}

// immediateUnitGrammar has the shape of a CSS number: its unit is a
// token.immediate() pattern, and a plain value that starts with a letter can
// follow the digits as well. Only the plain value can hold a backslash.
func immediateUnitGrammar(unit *Rule) *Grammar {
	g := NewGrammar("immediate_unit")
	g.Define("source_file", Seq(
		Sym("number"),
		Choice(Sym("plain"), Seq(Sym("unit"), Optional(Sym("rest")))),
	))
	g.Define("number", Pat(`[0-9]+`))
	g.Define("plain", Pat(`[a-z][^;\s]*`))
	g.Define("unit", ImmToken(unit))
	g.Define("rest", Pat(`\\[0-9]+`))
	return g
}

// TestLexImmediateTokenPrecedence checks that the precedence written inside
// token.immediate() decides between the unit and the plain value
// (token_conflicts.rs prefer_token and prefer_transition). Without one, the
// unit wins on the same text and the plain value wins when it is longer. The
// trees are those of tree-sitter 0.27.1.
func TestLexImmediateTokenPrecedence(t *testing.T) {
	const unit, plain = "(source_file (number) (unit))", "(source_file (number) (plain))"
	for _, tc := range []struct {
		name         string
		unit         *Rule
		same, longer string
	}{
		{"none", Pat(`[a-z]+`), unit, plain},
		{"positive", Prec(2, Pat(`[a-z]+`)), unit, "(source_file (number) (unit) (rest))"},
		{"negative", Prec(-1, Pat(`[a-z]+`)), plain, plain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkTrees(t, func() *Grammar { return immediateUnitGrammar(tc.unit) }, []builderTreeCase{
				{"8px", tc.same},
				{`8px\9`, tc.longer},
			})
		})
	}
}

// charLiteralGrammar has the shape of tree-sitter-c's char_literal: a
// token.immediate() character class and a token(prec(1, ...)) escape
// sequence. The escape sequence is longer and has the higher explicit
// precedence, so it must win after a backslash (token_conflicts.rs
// prefer_transition).
func charLiteralGrammar() *Grammar {
	g := NewGrammar("char_literal_escape")
	g.Define("source_file", Repeat(Sym("char")))
	g.Define("char", Seq(
		Str("'"),
		Repeat1(Choice(Sym("escape"), Alias(ImmToken(Pat(`[^\n']`)), "character", true))),
		Str("'"),
	))
	g.Define("escape", Token(Prec(1, Seq(Str(`\`), Pat(`[^\n]`)))))
	g.SetExtras(Pat(`\s`))
	return g
}

// TestLexEscapeBeatsImmediateCharacter checks the C char_literal behaviour.
func TestLexEscapeBeatsImmediateCharacter(t *testing.T) {
	checkTrees(t, charLiteralGrammar, []builderTreeCase{
		{"", "(source_file)"},
		{"'a'", "(source_file (char (character)))"},
		{`'\n'`, "(source_file (char (escape)))"},
		{"'a' '\\0'\n", "(source_file (char (character)) (char (escape)))"},
	})
}

// choiceAlternativeGrammar has the shape of tree-sitter-hurl's method rule:
// a named rule that is a choice of strings and a pattern, written without
// token(), and a token.immediate() pattern that matches the same words. At
// the start of the file both are valid.
func choiceAlternativeGrammar() *Grammar {
	g := NewGrammar("choice_alternative_implicit_precedence")
	g.Define("source_file", Repeat(Choice(Sym("command"), Sym("word_list"))))
	g.Define("command", Seq(Sym("method"), Str(";")))
	g.Define("method", Choice(Str("GET"), Str("PUT"), Pat(`[A-Z][A-Z0-9]*`)))
	g.Define("word_list", Seq(Sym("word"), Str(";")))
	g.Define("word", ImmToken(Pat(`[A-Z]+`)))
	g.SetExtras(Pat(`\s`))
	return g
}

// TestLexChoiceAlternativesKeepTheirImplicitPrecedence checks that each
// alternative of a choice written outside token() keeps its own implicit
// precedence. Tree-sitter extracts "GET" as a string token (2) and the
// pattern as a pattern token (0) (extract_tokens.rs), so "GET" beats the
// immediate word (1) and "FOO" loses to it (token_conflicts.rs
// prefer_token).
func TestLexChoiceAlternativesKeepTheirImplicitPrecedence(t *testing.T) {
	checkTrees(t, choiceAlternativeGrammar, []builderTreeCase{
		{"", "(source_file)"},
		{"GET;", "(source_file (command (method)))"},
		{"FOO;", "(source_file (word_list (word)))"},
		{"GET;FOO;", "(source_file (command (method)) (word_list (word)))"},
		{"FOO; GET;\n", "(source_file (word_list (word)) (command (method)))"},
	})
}

// tokenOrderGrammar has the shape of tree-sitter-ron's escapes: a hidden
// rule holds an anonymous token.immediate() escape before the rule that
// defines the named escape_sequence, and both match `\a`.
func tokenOrderGrammar() *Grammar {
	g := NewGrammar("token_order_tie")
	g.Define("source_file", Repeat(Sym("string")))
	g.Define("string", Seq(
		Str(`"`),
		Repeat(Choice(Sym("_escape"), Sym("content"))),
		ImmToken(Str(`"`)),
	))
	g.Define("_escape", Choice(
		ImmToken(Seq(Str(`\`), Pat(`[^n]`))),
		Sym("escape_sequence"),
	))
	g.Define("escape_sequence", ImmToken(Seq(Str(`\`), Pat(`[a-z]`))))
	g.Define("content", ImmToken(Pat(`[^"\\]+`)))
	g.SetExtras(Pat(`\s`))
	return g
}

// TestLexSameSpanTieFollowsTreeSitterTokenOrder checks the last same-span
// tie-break: two tokens of equal explicit and implicit precedence go to the
// one tree-sitter numbered first (token_conflicts.rs prefer_token compares
// lexical variable indexes; extract_tokens.rs numbers tokens in grammar
// order). The anonymous escape in _escape comes first, so `\a` is not an
// escape_sequence node; `\n` matches only escape_sequence.
func TestLexSameSpanTieFollowsTreeSitterTokenOrder(t *testing.T) {
	checkTrees(t, tokenOrderGrammar, []builderTreeCase{
		{"", "(source_file)"},
		{`"\a"`, "(source_file (string))"},
		{`"\n"`, "(source_file (string (escape_sequence)))"},
		{"\"x\\ay\" \"\\n\"\n", "(source_file (string (content) (content)) (string (escape_sequence)))"},
	})
}
