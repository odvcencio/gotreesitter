//go:build !grammar_subset || grammar_subset_rego

package grammarruntime

import "sync"

var regoRuntimeOnce sync.Once

// RegisterRegoSupport registers the runtime support for rego.
func RegisterRegoSupport() {
	regoRuntimeOnce.Do(func() {
		registerRegoLexExact()
	})
}
