//go:build !grammar_subset || grammar_subset_vue

package grammarruntime

import "sync"

var vueRuntimeOnce sync.Once

// RegisterVueSupport registers the runtime support for vue.
func RegisterVueSupport() {
	vueRuntimeOnce.Do(func() {
		registerVueScanner()
		registerVueLexExact()
		registerVueExternalLexStates()
		RegisterExternalScanner("vue", VueExternalScanner{})
	})
}
