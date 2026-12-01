//go:build !gotreesitter_no_copyleft

// SPDX-License-Identifier: GPL-3.0
// SPDX-FileCopyrightText: Copyright (C) 2023 Colin Kennedy

package grammargen

// DisassemblyGrammar returns Disassembly's grammar as the pinned upstream
// grammar.json states it (tree-sitter-disassembly
// 0229c0211dba909c5d45129ac784a3f4d49c243a, grammars/languages.lock).
// internal/tablebuild builds its tables identically to tree-sitter v0.27.1.
func DisassemblyGrammar() *Grammar {
	g := disassemblyUpstreamGrammar()
	g.TableBuilder = TableBuilderTreeSitter
	g.Version = [3]uint8{1, 3, 1}
	return g
}
