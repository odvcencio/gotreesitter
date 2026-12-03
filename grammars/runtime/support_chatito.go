//go:build !grammar_subset || grammar_subset_chatito

package grammarruntime

import "sync"

var chatitoRuntimeOnce sync.Once

// RegisterChatitoSupport registers the runtime support for chatito.
func RegisterChatitoSupport() {
	chatitoRuntimeOnce.Do(func() {
		registerChatitoLexExact()
	})
}
