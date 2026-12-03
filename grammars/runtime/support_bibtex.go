//go:build !grammar_subset || grammar_subset_bibtex

package grammarruntime

import "sync"

var bibtexRuntimeOnce sync.Once

// RegisterBibtexSupport registers the runtime support for bibtex.
func RegisterBibtexSupport() {
	bibtexRuntimeOnce.Do(func() {
		registerBibtexLexExact()
	})
}
