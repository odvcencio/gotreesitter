//go:build (!grammar_subset || grammar_subset_disassembly) && !gotreesitter_no_copyleft

package grammarruntime

import "sync"

// disassemblyRuntimeOnce guards the registrations that panic when repeated:
// a program that imports both the grammars package and grammars/disassembly
// calls RegisterDisassemblySupport twice.
var disassemblyRuntimeOnce sync.Once

// RegisterDisassemblySupport registers the disassembly scanner, its spec and
// scan mode, and generated external lex states. They register here, not from
// init, so that only a program that calls this function links them: the
// grammars package and the standalone grammars/disassembly package call it
// from init, before the first parse, which scanmode requires. See
// disassembly_no_copyleft_stub.go for the gotreesitter_no_copyleft build,
// which keeps this function's signature but drops its GPL-3.0-derived body.
func RegisterDisassemblySupport() {
	disassemblyRuntimeOnce.Do(func() {
		registerDisassemblyScanner()
		registerDisassemblyExternalLexStates()
		RegisterExternalScanner("disassembly", DisassemblyExternalScanner{})
	})
}
