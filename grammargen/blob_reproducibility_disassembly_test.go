//go:build !gotreesitter_no_copyleft

package grammargen

func init() {
	extraBuiltinGrammars["disassembly"] = DisassemblyGrammar
	blobReproducibilityCases = append(blobReproducibilityCases, blobReproducibilityCase{
		name:     "disassembly",
		blobPath: "../grammars/grammar_blobs/disassembly.bin",
		lrSplit:  false,
	})
}
