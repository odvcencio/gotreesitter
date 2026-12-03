//go:build !grammar_subset || grammar_subset_twig

package grammarruntime

import "sync"

var twigRuntimeOnce sync.Once

// RegisterTwigSupport registers the runtime support for twig.
func RegisterTwigSupport() {
	twigRuntimeOnce.Do(func() {
		registerTwigLexExact()
	})
}
