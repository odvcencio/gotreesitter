//go:build !grammar_subset || grammar_subset_groovy

package grammarruntime

import "sync"

var groovyRuntimeOnce sync.Once

// RegisterGroovySupport registers the runtime support for groovy.
func RegisterGroovySupport() {
	groovyRuntimeOnce.Do(func() {
		registerGroovyLexExact()
	})
}
