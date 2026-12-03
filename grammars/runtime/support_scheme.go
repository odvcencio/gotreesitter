//go:build !grammar_subset || grammar_subset_scheme

package grammarruntime

import "sync"

var schemeRuntimeOnce sync.Once

// RegisterSchemeSupport registers the runtime support for scheme.
func RegisterSchemeSupport() {
	schemeRuntimeOnce.Do(func() {
		registerSchemeLexExact()
	})
}
