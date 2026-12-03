//go:build !grammar_subset || grammar_subset_dhall

package grammarruntime

import "sync"

var dhallRuntimeOnce sync.Once

// RegisterDhallSupport registers the runtime support for dhall.
func RegisterDhallSupport() {
	dhallRuntimeOnce.Do(func() {
		registerDhallScanner()
		registerDhallLexExact()
		RegisterExternalScanner("dhall", DhallExternalScanner{})
	})
}
