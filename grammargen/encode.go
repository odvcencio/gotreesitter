package grammargen

import (
	"context"
	"fmt"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
)

// Generate compiles a Grammar definition into a binary blob that
// gotreesitter can load via DecodeLanguageBlob / loadEmbeddedLanguage.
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

// encodeLanguageBlob keeps grammargen's internal call sites stable while the
// root package owns the single blob-format encoder shared with ts2go.
func encodeLanguageBlob(lang *gotreesitter.Language) ([]byte, error) {
	return gotreesitter.EncodeLanguageBlob(lang)
}

// decodeLanguageBlob deserializes a legacy gob+gzip Language blob, a
// version-enveloped blob containing the LargeStateGotos trailer, or a
// version-header-wrapped blob (all written by encodeLanguageBlob). Envelope
// and header detection are cheap no-ops for a legacy blob that has neither.
//
// This intentionally does not delegate to gotreesitter.LoadLanguage: this
// package's reproducibility test (TestGrammargenOwnedBlobsAreReproducible)
// compares two independently decoded *gotreesitter.Language values
// field-for-field to prove a regenerated blob's *content* matches a
// checked-in one. LoadLanguage stamps
// each decode with per-blob identity (GrammarBlobSHA256, BlobInfo) that
// legitimately differs between two separately encoded blobs of identical
// content -- gob's process-global type-ID counter alone can change a
// re-encoded blob's byte length -- which would make that comparison fail on
// identity metadata having nothing to do with grammar content. Keeping this
// decoder scoped to exactly what it decoded before (content, not identity)
// keeps that comparison meaningful. It still uses the same envelope and
// version-header unwrap functions LoadLanguage uses, so the wire format
// itself cannot drift between the two decoders.
func decodeLanguageBlob(data []byte) (*gotreesitter.Language, error) {
	engLang, err := engine.DecodeLanguageBlobContent(data)
	if err != nil {
		return nil, err
	}
	if engLang == nil {
		return nil, fmt.Errorf("decode language blob: nil language")
	}
	ptr := engLang.HostPtr()
	if ptr == nil {
		return nil, fmt.Errorf("decode language blob: host language unavailable")
	}
	return (*gotreesitter.Language)(ptr), nil
}
