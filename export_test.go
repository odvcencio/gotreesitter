package gotreesitter

import (
	"github.com/odvcencio/gotreesitter/internal/declarationfacts"
	"github.com/odvcencio/gotreesitter/internal/syntaxfacts"
)

// CcoreTestFactWalkPeakCap runs a fresh unpooled coreFactWalk for prog over
// tree and returns the peak vals slice capacity reached during declaration,
// signature, and call-argument extraction.
func CcoreTestFactWalkPeakCap(tree *Tree, prog *FactProgram) (int, bool) {
	if tree == nil || prog == nil {
		return 0, false
	}
	rd, root, _, ok := directCoreTreeRoot(tree)
	if !ok {
		return 0, false
	}
	var walk coreFactWalk
	startFact, ok := walk.init(rd, prog.language, root)
	if !ok {
		return 0, false
	}
	source := tree.Source()
	var dst FactSet
	if prog.declarations != nil {
		declarationfacts.Extract(prog.declarations, &walk, startFact, source, &dst.Declarations)
	}
	if prog.signatures != nil {
		syntaxfacts.ExtractSignatures(prog.signatures, &walk, startFact, source, &dst.Signatures)
	}
	if prog.arguments != nil {
		syntaxfacts.ExtractArguments(prog.arguments, &walk, startFact, source, func(id coreFactID, src []byte) bool {
			return prog.acceptArgumentCallCore(rd, walk.nodeVal(id), src)
		}, &dst.CallArguments)
	}
	return cap(walk.vals), true
}
