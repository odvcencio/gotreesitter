//go:build !grammar_subset || grammar_subset_jsdoc

package grammarruntime

import "sync"

var jsdocRuntimeOnce sync.Once

// RegisterJsdocSupport registers the runtime support for jsdoc.
func RegisterJsdocSupport() {
	jsdocRuntimeOnce.Do(func() {
		registerJsdocScanner()
		registerJsdocExternalLexStates()
		RegisterExternalScanner("jsdoc", JsdocExternalScanner{})
	})
}
