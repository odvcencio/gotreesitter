package grammargen

import "fmt"

// PythonGrammar returns the canonical owned Python grammar
// (tree-sitter-python 0.25.0, grammars/languages.lock), built by
// internal/tablebuild (TableBuilderTreeSitter) with PEP 696 type parameter
// defaults (tree-sitter/tree-sitter-python#366).
func PythonGrammar() *Grammar {
	g := pythonUpstreamCoreGrammar()
	applyPythonPEP696TypeParameterDefaults(g)
	g.PreservePrimaryStateIDs = true
	return g
}

func pythonUpstreamCoreGrammar() *Grammar {
	g := pythonUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	// tree-sitter-python's tree-sitter.json, version 0.25.0.
	g.Version = [3]uint8{0, 25, 0}
	return g
}

// applyPythonPEP696TypeParameterDefaults adds PEP 696 default clauses to
// generic function, class, and type-alias declarations, matching
// tree-sitter/tree-sitter-python#366 and
// grammars/patches/tree-sitter-python-pep696-type-parameters.patch.
func applyPythonPEP696TypeParameterDefaults(g *Grammar) {
	replacedConflict := false
	for i, group := range g.Conflicts {
		if len(group) == 2 && group[0] == "type_alias_statement" && group[1] == "primary_expression" {
			g.Conflicts[i] = []string{"default_type_parameter", "primary_expression"}
			replacedConflict = true
			break
		}
	}
	if !replacedConflict {
		panic("python: missing [type_alias_statement, primary_expression] conflict group")
	}

	if n := rewritePythonTypeParametersField(g.Rules["function_definition"]); n != 1 {
		panic(fmt.Sprintf("python: expected 1 type_parameters field in function_definition, got %d", n))
	}
	if n := rewritePythonTypeParametersField(g.Rules["class_definition"]); n != 1 {
		panic(fmt.Sprintf("python: expected 1 type_parameters field in class_definition, got %d", n))
	}
	if n := rewritePythonTypeAliasLeftField(g.Rules["type_alias_statement"]); n != 1 {
		panic(fmt.Sprintf("python: expected 1 left field in type_alias_statement, got %d", n))
	}

	// Preserve grammar.js declaration order so generated symbol IDs and states
	// stay aligned with the patched C generator output.
	insertPythonRuleAfter(g, "type_alias_statement", "_generic_type_alias_name",
		Seq(
			Sym("identifier"),
			Alias(Sym("_declaration_type_parameters"), "type_parameter", true),
		))
	insertPythonRuleAfter(g, "type_alias_statement", "_type_alias_name",
		Choice(
			Sym("identifier"),
			Alias(Sym("_generic_type_alias_name"), "generic_type", true),
		))

	typeOrDefault := Choice(Sym("type"), Sym("default_type_parameter"))
	insertPythonRuleAfter(g, "type_parameter", "default_type_parameter",
		Choice(
			Seq(
				Field("name", Choice(Sym("identifier"), Sym("keyword_identifier"))),
				Optional(Seq(Str(":"), Field("bound", Sym("type")))),
				Str("="),
				Field("default", Sym("expression")),
			),
			Seq(
				Str("**"),
				Field("name", Choice(Sym("identifier"), Sym("keyword_identifier"))),
				Str("="),
				Field("default", Sym("expression")),
			),
			Seq(
				Str("*"),
				Field("name", Choice(Sym("identifier"), Sym("keyword_identifier"))),
				Str("="),
				Field("default", Choice(Sym("expression"), Sym("list_splat"))),
			),
		))
	insertPythonRuleAfter(g, "type_parameter", "_declaration_type_parameters",
		Seq(
			Str("["),
			Seq(
				typeOrDefault,
				Repeat(Seq(Str(","), typeOrDefault)),
			),
			Optional(Str(",")),
			Str("]"),
		))
}

func insertPythonRuleAfter(g *Grammar, after, name string, rule *Rule) {
	if _, exists := g.Rules[name]; exists {
		panic(fmt.Sprintf("python: rule %q already defined", name))
	}
	for i, existing := range g.RuleOrder {
		if existing == after {
			updated := make([]string, 0, len(g.RuleOrder)+1)
			updated = append(updated, g.RuleOrder[:i+1]...)
			updated = append(updated, name)
			updated = append(updated, g.RuleOrder[i+1:]...)
			g.RuleOrder = updated
			g.Rules[name] = rule
			return
		}
	}
	panic(fmt.Sprintf("python: missing anchor rule %q for %q", after, name))
}

func rewritePythonTypeParametersField(r *Rule) int {
	if r == nil {
		return 0
	}
	if r.Kind == RuleField && r.Value == "type_parameters" && len(r.Children) == 1 &&
		r.Children[0].Kind == RuleChoice && len(r.Children[0].Children) == 2 &&
		r.Children[0].Children[0].Kind == RuleSymbol && r.Children[0].Children[0].Value == "type_parameter" &&
		r.Children[0].Children[1].Kind == RuleBlank {
		r.Children[0].Children[0] = Alias(Sym("_declaration_type_parameters"), "type_parameter", true)
		return 1
	}
	count := 0
	for _, c := range r.Children {
		count += rewritePythonTypeParametersField(c)
	}
	return count
}

func rewritePythonTypeAliasLeftField(r *Rule) int {
	if r == nil {
		return 0
	}
	if r.Kind == RuleField && r.Value == "left" && len(r.Children) == 1 &&
		r.Children[0].Kind == RuleSymbol && r.Children[0].Value == "type" {
		r.Children[0] = Alias(Sym("_type_alias_name"), "type", true)
		return 1
	}
	count := 0
	for _, c := range r.Children {
		count += rewritePythonTypeAliasLeftField(c)
	}
	return count
}
