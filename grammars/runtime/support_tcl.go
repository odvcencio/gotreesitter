//go:build !grammar_subset || grammar_subset_tcl

package grammarruntime

import "sync"

var tclRuntimeOnce sync.Once

// RegisterTclSupport registers the runtime support for tcl.
func RegisterTclSupport() {
	tclRuntimeOnce.Do(func() {
		registerTclScanner()
		registerTclLexExact()
		registerTclExternalLexStates()
		RegisterExternalScanner("tcl", TclExternalScanner{})
	})
}
