package grammargen

import (
	"context"
	"fmt"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
	"github.com/odvcencio/gotreesitter/internal/tablebuild"
)

// tableBuilderABI is the language ABI that the generator writes.
const tableBuilderABI = tablebuild.ABIVersionMax

// generate builds the Language of g with internal/tablebuild, and its blob if
// withBlob is set. The grammar's JSON text (ExportGrammarJSON) is the whole
// input of the tables: the builder reads no other field of Grammar.
func generate(ctx context.Context, g *Grammar, withBlob, keepPrimaryStateIDs bool) (*GenerateReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report := &GenerateReport{Warnings: Validate(g)}
	text, err := ExportGrammarJSON(g)
	if err != nil {
		return nil, fmt.Errorf("export grammar.json: %w", err)
	}
	lang, err := tablebuild.BuildLanguageContext(ctx, text, g.Name, tableBuilderABI)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, fmt.Errorf("tablebuild: %w", err)
	}
	lang.Metadata = engine.LanguageMetadata{MajorVersion: g.Version[0], MinorVersion: g.Version[1], PatchVersion: g.Version[2]}
	finishBlobLanguage(lang, keepPrimaryStateIDs)
	report.Language = langtables.New(lang)
	report.SymbolCount = int(lang.SymbolCount)
	report.StateCount = int(lang.StateCount)
	report.TokenCount = int(lang.TokenCount)
	if withBlob {
		if report.Blob, err = gotreesitter.EncodeLanguageBlob(report.Language); err != nil {
			return nil, fmt.Errorf("encode: %w", err)
		}
	}
	return report, nil
}

// finishBlobLanguage gives the Language of a table build the shape that
// cmd/ts2go gives the Language of a parser.c before it encodes a blob, so
// that a blob built from the same tables decodes to the same Language:
//
//   - adjacent lex ranges with one target merge (cmd/ts2go/compact.go: fn
//     compactTransitions; the C text spells each range apart, and the merge
//     changes no step);
//   - generated repeat helpers are marked (InferGeneratedRepeatAuxMetadata,
//     which the loader also runs);
//   - the primary state ids are left out for blob builds: no runtime code
//     reads them (the C emitter reads them when keepPrimaryStateIDs is true,
//     and the layout check of internal/tablebuild compares them before this
//     step).
func finishBlobLanguage(lang *engine.LanguageFields, keepPrimaryStateIDs bool) {
	for i := range lang.LexStates {
		lang.LexStates[i].Transitions = mergeLexRanges(lang.LexStates[i].Transitions)
	}
	for i := range lang.KeywordLexStates {
		lang.KeywordLexStates[i].Transitions = mergeLexRanges(lang.KeywordLexStates[i].Transitions)
	}
	engine.InferGeneratedRepeatAuxMetadata(lang)
	if !keepPrimaryStateIDs {
		lang.PrimaryStateIDs = nil
	}
}

func mergeLexRanges(ts []engine.LexTransition) []engine.LexTransition {
	if len(ts) == 0 {
		return ts
	}
	merged := make([]engine.LexTransition, 0, len(ts))
	for _, tr := range ts {
		if n := len(merged); n > 0 {
			prev := merged[n-1]
			if prev.NextState == tr.NextState && prev.Skip == tr.Skip && prev.Hi < tr.Lo && prev.Hi+1 == tr.Lo {
				merged[n-1].Hi = tr.Hi
				continue
			}
		}
		merged = append(merged, tr)
	}
	return merged
}
