//go:build !grammar_subset || grammar_subset_angular

package grammarruntime

import "sync"

var angularRuntimeOnce sync.Once

// RegisterAngularSupport registers the runtime support for angular.
func RegisterAngularSupport() {
	angularRuntimeOnce.Do(func() {
		registerAngularScanner()
		registerAngularLexExact()
		registerAngularExternalLexStates()
		RegisterExternalScanner("angular", AngularExternalScanner{})
	})
}
