package grammargen

import (
	"fmt"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// builderTreeCase is one input and the tree the pinned tree-sitter generator
// gives for it.
type builderTreeCase struct {
	src, want string
}

// checkTreesWithBothBuilders generates the grammar with grammargen's own
// table builder and with the port of the tree-sitter table builder, parses
// every input with both, and requires the wanted tree from each. The parser
// limits make a lexer or recovery loop fail quickly instead of hanging.
func checkTreesWithBothBuilders(t *testing.T, build func() *Grammar, cases []builderTreeCase) {
	t.Helper()
	lang, err := GenerateLanguage(build())
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	ref := build()
	ref.TableBuilder = TableBuilderTreeSitter
	refLang, err := GenerateLanguage(ref)
	if err != nil {
		t.Fatalf("generate with the tree-sitter table builder: %v", err)
	}
	parse := func(l *gotreesitter.Language, src string) (*gotreesitter.Tree, error) {
		p := gotreesitter.NewParser(l)
		p.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 10000})
		p.SetTimeoutMicros(10_000_000)
		return p.Parse([]byte(src))
	}
	for _, tc := range cases {
		tree, err := parse(lang, tc.src)
		if err != nil {
			t.Fatalf("%q: %v", tc.src, err)
		}
		if stop := tree.ParseStopReason(); stop != gotreesitter.ParseStopAccepted {
			t.Errorf("%q: parse stopped: %s", tc.src, stop)
			continue
		}
		root := tree.RootNode()
		if got := root.SExpr(lang); root.HasError() || got != tc.want {
			t.Errorf("%q: got %s (hasError=%t), want %s", tc.src, got, root.HasError(), tc.want)
		}
		if root.EndByte() != uint32(len(tc.src)) {
			t.Errorf("%q: root ends at byte %d, want %d", tc.src, root.EndByte(), len(tc.src))
		}
		refTree, err := parse(refLang, tc.src)
		if err != nil {
			t.Fatalf("%q: tree-sitter table builder parse: %v", tc.src, err)
		}
		if stop := refTree.ParseStopReason(); stop != gotreesitter.ParseStopAccepted {
			t.Errorf("%q: tree-sitter table builder parse stopped: %s", tc.src, stop)
			continue
		}
		if r := refTree.RootNode(); r.HasError() || r.SExpr(refLang) != tc.want {
			t.Errorf("%q: tree-sitter table builder gives %s, want %s", tc.src, r.SExpr(refLang), tc.want)
		} else if r.EndByte() != uint32(len(tc.src)) {
			t.Errorf("%q: tree-sitter table builder root ends at byte %d, want %d", tc.src, r.EndByte(), len(tc.src))
		}
	}
}

// wideInlineArms returns first followed by string arms, 18 alternatives in
// all: more than the 16 that grammargen's own table builder inlines.
func wideInlineArms(first *Rule) []*Rule {
	arms := []*Rule{first}
	for i := 0; len(arms) < 18; i++ {
		arms = append(arms, Str(fmt.Sprintf("@%d", i)))
	}
	return arms
}

// wideInlineConflictGrammar has the shape of tree-sitter-c's statements: an
// identifier followed by `;` is either a type specifier of an empty
// declaration or an expression statement, and the grammar declares the
// conflict [type_specifier, expression]. The expression reaches the
// identifier through _primary, an inline rule with 18 alternatives, as C's
// _expression_not_binary has 24.
func wideInlineConflictGrammar() *Grammar {
	return wideInlineConflictGrammarNamed("_primary")
}

// wideInlineConflictGrammarNamed is wideInlineConflictGrammar with the
// inline rule under the given name.
func wideInlineConflictGrammarNamed(inlineName string) *Grammar {
	g := NewGrammar("wide_inline_conflict")
	g.Define("source_file", Repeat(Choice(Sym("expression_statement"), Sym("declaration"))))
	g.Define("expression_statement", Seq(Sym("expression"), Str(";")))
	g.Define("declaration", Seq(Sym("type_specifier"), Str(";")))
	g.Define("type_specifier", Sym("identifier"))
	g.Define("expression", Sym(inlineName))
	g.Define(inlineName, Choice(wideInlineArms(Sym("identifier"))...))
	g.Define("identifier", Pat(`[a-z_]+`))
	g.SetExtras(Pat(`\s`))
	g.SetInline(inlineName)
	g.SetConflicts([]string{"type_specifier", "expression"})
	return g
}

// TestWideInlineRuleKeepsDeclaredConflict checks that a declared conflict
// matches when one conflicting production comes from a wide inline rule.
// Tree-sitter inlines every nonterminal in `inline` other than the start
// rule (process_inlines.rs process_inlines, InlineBuilder::build), so the
// conflicting items on `;` are
// type_specifier -> identifier and expression -> identifier, which the
// declared conflict names (build_parse_table.rs handle_conflict). grammargen
// keeps _primary as a hidden rule because it has more than 16 alternatives;
// before the fix the conflict item _primary -> identifier did not match the
// declared conflict, the conflict was resolved while building the tables,
// and `x;` became a declaration.
func TestWideInlineRuleKeepsDeclaredConflict(t *testing.T) {
	checkTreesWithBothBuilders(t, wideInlineConflictGrammar, []builderTreeCase{
		{"", "(source_file)"},
		{"x;", "(source_file (expression_statement (expression (identifier))))"},
		{"@3;", "(source_file (expression_statement (expression)))"},
		{"x;\ny;\n", "(source_file (expression_statement (expression (identifier))) (expression_statement (expression (identifier))))"},
		{"x;\ny;", "(source_file (expression_statement (expression (identifier))) (expression_statement (expression (identifier))))"},
	})
}

// TestWideInlineRuleRenamedHiddenKeepsDeclaredConflict checks the same
// conflict when the inline rule has a visible name. grammargen keeps the
// rule under a new name with a leading '_', and the kept rule must still
// stand for the rule that uses it.
func TestWideInlineRuleRenamedHiddenKeepsDeclaredConflict(t *testing.T) {
	checkTreesWithBothBuilders(t, func() *Grammar {
		return wideInlineConflictGrammarNamed("primary")
	}, []builderTreeCase{
		{"", "(source_file)"},
		{"x;", "(source_file (expression_statement (expression (identifier))))"},
		{"x;\ny;", "(source_file (expression_statement (expression (identifier))) (expression_statement (expression (identifier))))"},
	})
}

// TestWideInlineRuleWithTwoUsersKeepsDeclaredConflict checks a kept inline
// rule that two rules use. call is defined first, so it has the lower
// symbol id, and only expression is in the declared conflict: the match must
// consider every rule that uses the kept rule, not only the first.
func TestWideInlineRuleWithTwoUsersKeepsDeclaredConflict(t *testing.T) {
	checkTreesWithBothBuilders(t, func() *Grammar {
		g := NewGrammar("wide_inline_two_users")
		g.Define("source_file", Repeat(Choice(Sym("expression_statement"), Sym("declaration"), Sym("call_statement"))))
		g.Define("call_statement", Seq(Sym("call"), Str(";")))
		g.Define("call", Seq(Sym("_primary"), Str("("), Str(")")))
		g.Define("expression_statement", Seq(Sym("expression"), Str(";")))
		g.Define("declaration", Seq(Sym("type_specifier"), Str(";")))
		g.Define("type_specifier", Sym("identifier"))
		g.Define("expression", Sym("_primary"))
		g.Define("_primary", Choice(wideInlineArms(Sym("identifier"))...))
		g.Define("identifier", Pat(`[a-z_]+`))
		g.SetExtras(Pat(`\s`))
		g.SetInline("_primary")
		g.SetConflicts([]string{"type_specifier", "expression"})
		return g
	}, []builderTreeCase{
		{"", "(source_file)"},
		{"x;", "(source_file (expression_statement (expression (identifier))))"},
		{"x();", "(source_file (call_statement (call (identifier))))"},
		{"x;\nx();", "(source_file (expression_statement (expression (identifier))) (call_statement (call (identifier))))"},
	})
}

// TestWideInlineRuleDeclaredConflictYieldsToPrecedence checks that the
// mapping does not override precedence. type_specifier has the higher
// precedence, and tree-sitter keeps only the reductions of the highest
// precedence before it compares a conflict with the declared conflicts
// (build_parse_table.rs add_actions), so `x;` is a declaration although the
// conflict is declared.
func TestWideInlineRuleDeclaredConflictYieldsToPrecedence(t *testing.T) {
	checkTreesWithBothBuilders(t, func() *Grammar {
		g := wideInlineConflictGrammar()
		g.Define("type_specifier", Prec(1, Sym("identifier")))
		return g
	}, []builderTreeCase{
		{"", "(source_file)"},
		{"x;", "(source_file (declaration (type_specifier (identifier))))"},
		{"@3;", "(source_file (expression_statement (expression)))"},
		{"x;\ny;", "(source_file (declaration (type_specifier (identifier))) (declaration (type_specifier (identifier))))"},
	})
}

// wideInlineContinuedGrammar uses the kept rule directly in
// expression_statement, followed by ';'. Where the rule that uses a kept
// inline rule continues after it, tree-sitter has a shift instead of the kept
// rule's reduction.
func wideInlineContinuedGrammar(typeSpecifier *Rule) *Grammar {
	g := NewGrammar("wide_inline_continued")
	g.Define("source_file", Repeat(Choice(Sym("expression_statement"), Sym("declaration"))))
	g.Define("expression_statement", Seq(Sym("_primary"), Str(";")))
	g.Define("declaration", Seq(Sym("type_specifier"), Str(";")))
	g.Define("type_specifier", typeSpecifier)
	g.Define("_primary", Choice(wideInlineArms(Sym("identifier"))...))
	g.Define("identifier", Pat(`[a-z_]+`))
	g.SetExtras(Pat(`\s`))
	g.SetInline("_primary")
	g.SetConflicts([]string{"type_specifier", "expression_statement"})
	return g
}

// TestWideInlineRuleContinuedKeepsDeclaredConflict checks the conflict when
// the rule that uses the kept rule continues after it, as tree-sitter-c's
// _top_level_expression_statement does: tree-sitter's shift/reduce conflict
// on ';' matches the declared conflict (build_parse_table.rs handle_conflict).
func TestWideInlineRuleContinuedKeepsDeclaredConflict(t *testing.T) {
	checkTreesWithBothBuilders(t, func() *Grammar {
		return wideInlineContinuedGrammar(Sym("identifier"))
	}, []builderTreeCase{
		{"", "(source_file)"},
		{"x;", "(source_file (expression_statement (identifier)))"},
		{"x;\ny;", "(source_file (expression_statement (identifier)) (expression_statement (identifier)))"},
	})
}

// TestWideInlineRuleDeclaredConflictYieldsToAssociativity checks that the
// mapping does not override associativity. Tree-sitter has a shift where
// expression_statement continues after the kept rule, and handle_conflict
// (build_parse_table.rs) removes that shift when every reduction of equal
// precedence is left associative, before it compares the declared
// conflicts, so `x;` is a declaration.
func TestWideInlineRuleDeclaredConflictYieldsToAssociativity(t *testing.T) {
	checkTreesWithBothBuilders(t, func() *Grammar {
		return wideInlineContinuedGrammar(PrecLeft(0, Sym("identifier")))
	}, []builderTreeCase{
		{"", "(source_file)"},
		{"x;", "(source_file (declaration (type_specifier (identifier))))"},
		{"x;\ny;", "(source_file (declaration (type_specifier (identifier))) (declaration (type_specifier (identifier))))"},
	})
}

// TestWideInlineRuleOwnAssociativityKeepsDeclaredConflict checks that an
// associativity on the kept rule's own arm does not switch the mapping off.
// Tree-sitter compares reductions only by precedence (build_parse_table.rs
// add_actions), and where the using rule continues, the kept rule's
// production is a shift, whose associativity handle_conflict does not use;
// so the declared conflict still applies. type_specifier has an explicit
// precedence of 0, so that a fallback cannot prefer the kept rule's arm for
// being explicit.
func TestWideInlineRuleOwnAssociativityKeepsDeclaredConflict(t *testing.T) {
	checkTreesWithBothBuilders(t, func() *Grammar {
		g := wideInlineConflictGrammar()
		g.Define("type_specifier", Prec(0, Sym("identifier")))
		g.Define("_primary", Choice(wideInlineArms(PrecLeft(0, Sym("identifier")))...))
		return g
	}, []builderTreeCase{
		{"", "(source_file)"},
		{"x;", "(source_file (expression_statement (expression (identifier))))"},
		{"x;\ny;", "(source_file (expression_statement (expression (identifier))) (expression_statement (expression (identifier))))"},
	})
}
