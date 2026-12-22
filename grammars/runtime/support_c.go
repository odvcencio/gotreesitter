//go:build !grammar_subset || grammar_subset_c

package grammarruntime

import "sync"

var cRuntimeOnce sync.Once

// RegisterCSupport registers the runtime support for c.
func RegisterCSupport() {
	cRuntimeOnce.Do(func() {
		registerBuiltinTokenSourceFactory("c", NewCTokenSourceOrEOF)
	})
}
