//go:build !grammar_subset || grammar_subset_authzed

package grammarruntime

import "sync"

var authzedRuntimeOnce sync.Once

// RegisterAuthzedSupport registers the runtime support for authzed.
func RegisterAuthzedSupport() {
	authzedRuntimeOnce.Do(func() {
		registerAuthzedLexExact()
		registerBuiltinTokenSourceFactory("authzed", NewAuthzedTokenSourceOrEOF)
	})
}
