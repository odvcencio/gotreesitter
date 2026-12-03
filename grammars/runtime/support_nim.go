//go:build (!grammar_subset || grammar_subset_nim) && !gotreesitter_no_copyleft

package grammarruntime

import "sync"

// nimRuntimeOnce guards the registrations that panic when repeated: a
// program that imports both the grammars package and grammars/nim calls
// RegisterNimSupport twice.
var nimRuntimeOnce sync.Once

// RegisterNimSupport registers the nim scanner, its spec and scan mode,
// and generated lex tables. They register here, not from init, so that only a
// program that calls this function links them: the grammars package and the
// standalone grammars/nim package call it from init, before the first parse,
// which scanmode requires. See nim_no_copyleft_stub.go for the
// gotreesitter_no_copyleft build, which keeps this function's signature but
// drops its MPL-2.0-derived body.
func RegisterNimSupport() {
	nimRuntimeOnce.Do(func() {
		registerNimScanner()
		registerNimLexExact()
		registerNimExternalLexStates()
		RegisterExternalScanner("nim", NimExternalScanner{})
	})
}
