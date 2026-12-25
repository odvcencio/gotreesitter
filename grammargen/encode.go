package grammargen

import (
	"context"

	"github.com/odvcencio/gotreesitter"
)

// Generate compiles a Grammar definition into a binary blob that
// gotreesitter.LoadLanguage reads.
//
// internal/tablebuild builds the tables the way the tree-sitter generator
// (release v0.27.1) does. Like that generator, it refuses a grammar with a
// conflict that no precedence, associativity or Conflicts entry settles.
func Generate(g *Grammar) ([]byte, error) {
	_, blob, err := GenerateLanguageAndBlob(g)
	return blob, err
}

// GenerateWithReport compiles a grammar and returns a full diagnostic report.
func GenerateWithReport(g *Grammar) (*GenerateReport, error) {
	return generate(context.Background(), g, true, g.PreservePrimaryStateIDs)
}

// GenerateLanguage compiles a Grammar into a Language struct without encoding.
func GenerateLanguage(g *Grammar) (*gotreesitter.Language, error) {
	return GenerateLanguageWithContext(context.Background(), g)
}

// GenerateLanguageAndBlob compiles a Grammar into both a Language and its
// serialized blob representation in a single generation pass.
func GenerateLanguageAndBlob(g *Grammar) (*gotreesitter.Language, []byte, error) {
	return GenerateLanguageAndBlobWithContext(context.Background(), g)
}

// GenerateLanguageWithContext is like GenerateLanguage but accepts a context.
// When the context is done, the build ends promptly with its error.
func GenerateLanguageWithContext(ctx context.Context, g *Grammar) (*gotreesitter.Language, error) {
	report, err := generate(ctx, g, false, g.PreservePrimaryStateIDs)
	if err != nil {
		return nil, err
	}
	return report.Language, nil
}

// GenerateLanguageForC compiles a Grammar into a Language struct suitable
// for C emission (EmitC / GenerateC). It keeps the primary state ids, which
// ts_primary_state_ids of the C text needs and which every other Language
// leaves out unless the grammar sets PreservePrimaryStateIDs.
func GenerateLanguageForC(g *Grammar) (*gotreesitter.Language, error) {
	report, err := generate(context.Background(), g, false, true)
	if err != nil {
		return nil, err
	}
	return report.Language, nil
}

// GenerateLanguageAndBlobWithContext is like GenerateLanguageAndBlob but
// accepts a context, as GenerateLanguageWithContext does.
func GenerateLanguageAndBlobWithContext(ctx context.Context, g *Grammar) (*gotreesitter.Language, []byte, error) {
	report, err := generate(ctx, g, true, g.PreservePrimaryStateIDs)
	if err != nil {
		return nil, nil, err
	}
	return report.Language, report.Blob, nil
}
