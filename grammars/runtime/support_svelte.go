//go:build !grammar_subset || grammar_subset_svelte

package grammarruntime

import "sync"

var svelteRuntimeOnce sync.Once

// RegisterSvelteSupport registers the runtime support for svelte.
func RegisterSvelteSupport() {
	svelteRuntimeOnce.Do(func() {
		registerSvelteScanner()
		registerSvelteExternalLexStates()
		RegisterExternalScanner("svelte", SvelteExternalScanner{})
	})
}
