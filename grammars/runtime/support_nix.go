//go:build !grammar_subset || grammar_subset_nix

package grammarruntime

import "sync"

var nixRuntimeOnce sync.Once

// RegisterNixSupport registers the runtime support for nix.
func RegisterNixSupport() {
	nixRuntimeOnce.Do(func() {
		registerNixScanner()
		registerNixLexExact()
		RegisterExternalScanner("nix", NixExternalScanner{})
	})
}
