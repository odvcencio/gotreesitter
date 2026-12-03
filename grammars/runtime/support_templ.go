//go:build !grammar_subset || grammar_subset_templ

package grammarruntime

import "sync"

var templRuntimeOnce sync.Once

// RegisterTemplSupport registers the runtime support for templ.
func RegisterTemplSupport() {
	templRuntimeOnce.Do(func() {
		registerTemplScannerSpec()
		registerTemplScanMode()
		registerTemplLexExact()
		registerTemplExternalLexStates()
		registerTemplReservedWords()
		RegisterExternalScanner("templ", TemplExternalScanner{})
	})
}
