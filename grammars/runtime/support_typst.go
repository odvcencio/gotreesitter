//go:build !grammar_subset || grammar_subset_typst

package grammarruntime

import "sync"

var typstRuntimeOnce sync.Once

// RegisterTypstSupport registers the runtime support for typst.
func RegisterTypstSupport() {
	typstRuntimeOnce.Do(func() {
		registerTypstScanner()
		registerTypstLexExact()
		registerTypstExternalLexStates()
		RegisterExternalScanner("typst", TypstExternalScanner{})
	})
}
