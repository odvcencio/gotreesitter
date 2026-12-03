//go:build !grammar_subset || grammar_subset_gitattributes

package grammarruntime

import "sync"

var gitattributesRuntimeOnce sync.Once

// RegisterGitattributesSupport registers the runtime support for gitattributes.
func RegisterGitattributesSupport() {
	gitattributesRuntimeOnce.Do(func() {
		registerGitattributesLexExact()
	})
}
