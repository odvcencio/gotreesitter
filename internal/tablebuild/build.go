package tablebuild

import (
	"context"

	"github.com/odvcencio/gotreesitter/internal/engine"
)

// BuildLanguage runs the whole table build on the bytes of a grammar.json and
// returns the fields of a Language with the tables of the generator's parser.c:
// Prepare, GetVariableInfo, BuildRawTables, BuildTables with OptMergeStates,
// RenderTables and Layout.Language, in the generator's order
// (generate.rs: fn generate_parser_for_grammar_with_opts). abiVersion is the
// ABI the generator writes (ABIVersionMin to ABIVersionMax). Any error that
// the generator reports is returned; the build never falls back to another
// method.
func BuildLanguage(grammarJSON []byte, name string, abiVersion int) (*engine.LanguageFields, error) {
	return BuildLanguageContext(context.Background(), grammarJSON, name, abiVersion)
}

// BuildLanguageContext is BuildLanguage with a context. If ctx is done before
// the build is, the build ends with the error of ctx. Only Prepare, which reads
// the grammar, does not look at ctx.
func BuildLanguageContext(ctx context.Context, grammarJSON []byte, name string, abiVersion int) (*engine.LanguageFields, error) {
	layout, err := buildLayout(ctx, grammarJSON, abiVersion)
	if err != nil {
		return nil, err
	}
	return layout.Language(name)
}

func buildLayout(ctx context.Context, grammarJSON []byte, abiVersion int) (*Layout, error) {
	g, err := Prepare(grammarJSON)
	if err != nil {
		return nil, err
	}
	g.Lex.Stop = ctx.Err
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
