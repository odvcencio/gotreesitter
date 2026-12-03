//go:build !grammar_subset || grammar_subset_cylc

package grammarruntime

import "sync"

var cylcRuntimeOnce sync.Once

// RegisterCylcSupport registers the runtime support for cylc.
func RegisterCylcSupport() {
	cylcRuntimeOnce.Do(func() {
		registerCylcLexExact()
	})
}
