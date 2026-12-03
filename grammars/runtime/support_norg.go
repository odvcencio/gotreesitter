//go:build !grammar_subset || grammar_subset_norg

package grammarruntime

import "sync"

var norgRuntimeOnce sync.Once

// RegisterNorgSupport registers the runtime support for norg.
func RegisterNorgSupport() {
	norgRuntimeOnce.Do(func() {
		registerNorgScanner()
		registerNorgLexExact()
		RegisterExternalScanner("norg", NorgExternalScanner{})
	})
}
