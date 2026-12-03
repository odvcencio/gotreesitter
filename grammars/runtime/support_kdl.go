//go:build !grammar_subset || grammar_subset_kdl

package grammarruntime

import "sync"

var kdlRuntimeOnce sync.Once

// RegisterKdlSupport registers the runtime support for kdl.
func RegisterKdlSupport() {
	kdlRuntimeOnce.Do(func() {
		registerKdlScanner()
		registerKdlLexExact()
		registerKdlExternalLexStates()
		RegisterExternalScanner("kdl", KdlExternalScanner{})
	})
}
