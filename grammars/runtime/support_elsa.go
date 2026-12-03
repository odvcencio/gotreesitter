//go:build !grammar_subset || grammar_subset_elsa

package grammarruntime

import "sync"

var elsaRuntimeOnce sync.Once

// RegisterElsaSupport registers the runtime support for elsa.
func RegisterElsaSupport() {
	elsaRuntimeOnce.Do(func() {
		registerElsaLexExact()
	})
}
