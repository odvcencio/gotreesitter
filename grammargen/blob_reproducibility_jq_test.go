//go:build !gotreesitter_no_copyleft

package grammargen

func init() {
	extraBuiltinGrammars["jq"] = JqGrammar
	blobReproducibilityCases = append(blobReproducibilityCases, blobReproducibilityCase{
		name:     "jq",
		blobPath: "../grammars/grammar_blobs/jq.bin",
		lrSplit:  false,
	})
}
