//go:build !grammar_subset || grammar_subset_dtd

package grammarruntime

import "sync"

var dtdRuntimeOnce sync.Once

// RegisterDtdSupport registers the runtime support for dtd.
func RegisterDtdSupport() {
	dtdRuntimeOnce.Do(func() {
		registerDtdScanner()
		registerDtdLexExact()
		registerDtdExternalLexStates()
		RegisterExternalScanner("dtd", DtdExternalScanner{})
	})
}
