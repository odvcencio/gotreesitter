//go:build !grammar_subset || grammar_subset_vhdl

package grammarruntime

import "sync"

var vhdlRuntimeOnce sync.Once

// RegisterVhdlSupport registers the runtime support for vhdl.
func RegisterVhdlSupport() {
	vhdlRuntimeOnce.Do(func() {
		registerVhdlScanner()
		registerVhdlLexExact()
		registerVhdlExternalLexStates()
		RegisterExternalScanner("vhdl", VhdlExternalScanner{})
	})
}
