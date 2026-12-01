package tablebuild

import (
	gotreesitter "github.com/odvcencio/gotreesitter"
)

// BuildLanguage runs the whole table build on the bytes of a grammar.json and
// returns the tables as a Language, as the generator's parser.c holds them:
// Prepare, GetVariableInfo, BuildRawTables, BuildTables with OptMergeStates,
// RenderTables and Layout.Language, in the generator's order
// (generate.rs: fn generate_parser_for_grammar_with_opts). abiVersion is the
// ABI the generator writes (ABIVersionMin to ABIVersionMax). Any error that
// the generator reports is returned; the build never falls back to another
// method.
func BuildLanguage(grammarJSON []byte, name string, abiVersion int) (*gotreesitter.Language, error) {
	layout, err := buildLayout(grammarJSON, abiVersion)
	if err != nil {
		return nil, err
	}
	return layout.Language(name)
}

// BuildLanguageExactEOF runs the same table build as BuildLanguage, but sets
// each lex state's EOF edge from Layout's exact OnEOF step (matching C's
// ts_lex at EOF including ADVANCE_MAP(0, ...) transitions).
func BuildLanguageExactEOF(grammarJSON []byte, name string, abiVersion int) (*gotreesitter.Language, error) {
	layout, err := buildLayout(grammarJSON, abiVersion)
	if err != nil {
		return nil, err
	}
	return layout.LanguageExactEOF(name)
}

func buildLayout(grammarJSON []byte, abiVersion int) (*Layout, error) {
	g, err := Prepare(grammarJSON)
	if err != nil {
		return nil, err
	}
	info, err := GetVariableInfo(g.Syntax, g.Lex, g.DefaultAliases)
	if err != nil {
		return nil, err
	}
	raw, err := BuildRawTables(g, info)
	if err != nil {
		return nil, err
	}
	tables, err := finishTables(g, raw, OptMergeStates)
	if err != nil {
		return nil, err
	}
	return RenderTables(tables, g, GetSupertypeSymbolMap(g.Syntax, g.DefaultAliases, info), abiVersion)
}
