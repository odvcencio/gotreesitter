//go:build !grammar_subset || grammar_subset_apex

package grammarruntime

import "sync"

var apexRuntimeOnce sync.Once

// RegisterApexSupport registers the runtime support for apex.
func RegisterApexSupport() {
	apexRuntimeOnce.Do(func() {
		registerApexLexExact()
	})
}
