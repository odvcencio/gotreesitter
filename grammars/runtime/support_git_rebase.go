//go:build !grammar_subset || grammar_subset_git_rebase

package grammarruntime

import "sync"

var gitRebaseRuntimeOnce sync.Once

// RegisterGit_rebaseSupport registers the runtime support for git_rebase.
func RegisterGit_rebaseSupport() {
	gitRebaseRuntimeOnce.Do(func() {
		registerGitRebaseLexExact()
	})
}
