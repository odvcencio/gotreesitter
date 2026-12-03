//go:build !grammar_subset || grammar_subset_tlaplus

package grammarruntime

import "sync"

var tlaplusRuntimeOnce sync.Once

// RegisterTlaplusSupport registers the runtime support for tlaplus.
func RegisterTlaplusSupport() {
	tlaplusRuntimeOnce.Do(func() {
		registerTlaplusScanner()
		registerTlaplusLexExact()
		RegisterExternalScanner("tlaplus", TlaplusExternalScanner{})
	})
}
