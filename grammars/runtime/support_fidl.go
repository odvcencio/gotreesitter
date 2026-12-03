//go:build !grammar_subset || grammar_subset_fidl

package grammarruntime

import "sync"

var fidlRuntimeOnce sync.Once

// RegisterFidlSupport registers the runtime support for fidl.
func RegisterFidlSupport() {
	fidlRuntimeOnce.Do(func() {
		registerFidlLexExact()
	})
}
