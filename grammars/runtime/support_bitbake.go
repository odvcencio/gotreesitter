//go:build !grammar_subset || grammar_subset_bitbake

package grammarruntime

import "sync"

var bitbakeRuntimeOnce sync.Once

// RegisterBitbakeSupport registers the runtime support for bitbake.
func RegisterBitbakeSupport() {
	bitbakeRuntimeOnce.Do(func() {
		registerBitbakeScanner()
		registerBitbakeLexExact()
		registerBitbakeExternalLexStates()
		RegisterExternalScanner("bitbake", BitbakeExternalScanner{})
	})
}
