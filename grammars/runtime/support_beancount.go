//go:build !grammar_subset || grammar_subset_beancount

package grammarruntime

import "sync"

var beancountRuntimeOnce sync.Once

// RegisterBeancountSupport registers the runtime support for beancount.
func RegisterBeancountSupport() {
	beancountRuntimeOnce.Do(func() {
		registerBeancountScanner()
		registerBeancountExternalLexStates()
		RegisterExternalScanner("beancount", BeancountExternalScanner{})
	})
}
