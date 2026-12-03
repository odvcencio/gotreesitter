//go:build !grammar_subset || grammar_subset_puppet

package grammarruntime

import "sync"

var puppetRuntimeOnce sync.Once

// RegisterPuppetSupport registers the runtime support for puppet.
func RegisterPuppetSupport() {
	puppetRuntimeOnce.Do(func() {
		registerPuppetLexExact()
	})
}
