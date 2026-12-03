//go:build !grammar_subset || grammar_subset_capnp

package grammarruntime

import "sync"

var capnpRuntimeOnce sync.Once

// RegisterCapnpSupport registers the runtime support for capnp.
func RegisterCapnpSupport() {
	capnpRuntimeOnce.Do(func() {
		registerCapnpLexExact()
	})
}
