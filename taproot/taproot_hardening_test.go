package taproot

import (
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
)

func TestLanguageFromBlobCorruptNilBuildDoesNotPoisonCache(t *testing.T) {
	const name = "taproot_corrupt_blob_no_poison"
	if lang, err := LanguageFromBlob(name, []byte("not-a-valid-blob"), nil); err == nil || lang != nil {
		t.Fatalf("LanguageFromBlob(corrupt, nil) = (%v, %v), want (nil, error)", lang, err)
	}

	build := func() *grammargen.Grammar {
		g := grammargen.NewGrammar(name)
		g.Define("doc", grammargen.Sym("word"))
		g.Define("word", grammargen.Pat(`[a-z]+`))
		return g
	}
	lang, err := Language(name, build)
	if err != nil || lang == nil {
		t.Fatalf("Language after corrupt nil-build call = (%v, %v), want valid language", lang, err)
	}
}
