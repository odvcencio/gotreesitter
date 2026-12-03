//go:build !grammar_subset || grammar_subset_meson

package grammarruntime

import "sync"

var mesonRuntimeOnce sync.Once

// RegisterMesonSupport registers the runtime support for meson.
func RegisterMesonSupport() {
	mesonRuntimeOnce.Do(func() {
		registerMesonLexExact()
	})
}
