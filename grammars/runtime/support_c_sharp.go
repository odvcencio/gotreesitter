//go:build !grammar_subset || grammar_subset_c_sharp

package grammarruntime

import "sync"

var cSharpRuntimeOnce sync.Once

// RegisterC_sharpSupport registers the runtime support for c_sharp.
func RegisterC_sharpSupport() {
	cSharpRuntimeOnce.Do(func() {
		registerCSharpScanner()
		registerCSharpLexExact()
		registerCSharpExternalLexStates()
		RegisterExternalScanner("c_sharp", CSharpExternalScanner{})
	})
}
