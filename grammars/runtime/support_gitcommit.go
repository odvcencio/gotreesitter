//go:build !grammar_subset || grammar_subset_gitcommit

package grammarruntime

import "sync"

var gitcommitRuntimeOnce sync.Once

// RegisterGitcommitSupport registers the runtime support for gitcommit.
func RegisterGitcommitSupport() {
	gitcommitRuntimeOnce.Do(func() {
		registerGitcommitScanner()
		registerGitcommitLexExact()
		registerGitcommitExternalLexStates()
		RegisterExternalScanner("gitcommit", GitcommitExternalScanner{})
	})
}
