//go:build !grammar_subset || grammar_subset_tablegen

package grammarruntime

import "sync"

var tablegenRuntimeOnce sync.Once

// RegisterTablegenSupport registers the runtime support for tablegen.
func RegisterTablegenSupport() {
	tablegenRuntimeOnce.Do(func() {
		registerTablegenScanner()
		registerTablegenLexExact()
		registerTablegenExternalLexStates()
		RegisterExternalScanner("tablegen", TablegenExternalScanner{})
	})
}
