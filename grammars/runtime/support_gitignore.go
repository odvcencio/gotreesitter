//go:build !grammar_subset || grammar_subset_gitignore

package grammarruntime

import "sync"

var gitignoreRuntimeOnce sync.Once

// RegisterGitignoreSupport registers the runtime support for gitignore.
func RegisterGitignoreSupport() {
	gitignoreRuntimeOnce.Do(func() {
		registerGitignoreLexExact()
	})
}
