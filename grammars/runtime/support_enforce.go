//go:build !grammar_subset || grammar_subset_enforce

package grammarruntime

import "sync"

var enforceRuntimeOnce sync.Once

// RegisterEnforceSupport registers the runtime support for enforce.
func RegisterEnforceSupport() {
	enforceRuntimeOnce.Do(func() {
		registerEnforceLexExact()
	})
}
