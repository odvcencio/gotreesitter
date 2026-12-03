//go:build !grammar_subset || grammar_subset_cobol

package grammarruntime

import "sync"

var cobolRuntimeOnce sync.Once

// RegisterCobolSupport registers the runtime support for cobol.
func RegisterCobolSupport() {
	cobolRuntimeOnce.Do(func() {
		registerCobolScanner()
		registerCobolExternalLexStates()
		RegisterExternalScanner("cobol", CobolExternalScanner{})
	})
}
