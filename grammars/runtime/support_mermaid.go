//go:build !grammar_subset || grammar_subset_mermaid

package grammarruntime

import "sync"

var mermaidRuntimeOnce sync.Once

// RegisterMermaidSupport registers the runtime support for mermaid.
func RegisterMermaidSupport() {
	mermaidRuntimeOnce.Do(func() {
		registerMermaidLexExact()
	})
}
