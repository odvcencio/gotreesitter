//go:build !grammar_subset || grammar_subset_ebnf

package grammarruntime

import "sync"

var ebnfRuntimeOnce sync.Once

// RegisterEbnfSupport registers the runtime support for ebnf.
func RegisterEbnfSupport() {
	ebnfRuntimeOnce.Do(func() {
		registerEbnfLexExact()
	})
}
