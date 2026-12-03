//go:build (!grammar_subset || grammar_subset_caddy) && !gotreesitter_no_copyleft

package grammarruntime

import "sync"

// caddyRuntimeOnce guards the registrations that panic when repeated: a
// program that imports both the grammars package and grammars/caddy calls
// RegisterCaddySupport twice.
var caddyRuntimeOnce sync.Once

// RegisterCaddySupport registers the caddy scanner, its spec and scan mode,
// and generated lex tables. They register here, not from init, so that only a
// program that calls this function links them: the grammars package and the
// standalone grammars/caddy package call it from init, before the first parse,
// which scanmode requires. See caddy_no_copyleft_stub.go for the
// gotreesitter_no_copyleft build, which keeps this function's signature but
// drops its GPL-3.0-derived body.
func RegisterCaddySupport() {
	caddyRuntimeOnce.Do(func() {
		registerCaddyScanner()
		registerCaddyLexExact()
		registerCaddyExternalLexStates()
		RegisterExternalScanner("caddy", CaddyExternalScanner{})
	})
}
