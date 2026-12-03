//go:build !grammar_subset || grammar_subset_smithy

package grammarruntime

import "sync"

var smithyRuntimeOnce sync.Once

// RegisterSmithySupport registers the runtime support for smithy.
func RegisterSmithySupport() {
	smithyRuntimeOnce.Do(func() {
		registerSmithyLexExact()
	})
}
