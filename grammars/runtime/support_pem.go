//go:build !grammar_subset || grammar_subset_pem

package grammarruntime

import "sync"

var pemRuntimeOnce sync.Once

// RegisterPemSupport registers the runtime support for pem.
func RegisterPemSupport() {
	pemRuntimeOnce.Do(func() {
		registerPemLexExact()
	})
}
