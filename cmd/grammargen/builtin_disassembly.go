//go:build !gotreesitter_no_copyleft

package main

import "github.com/odvcencio/gotreesitter/grammargen"

func init() {
	builtinGrammars["disassembly"] = grammargen.DisassemblyGrammar
}
