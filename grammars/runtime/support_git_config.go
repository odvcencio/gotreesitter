//go:build !grammar_subset || grammar_subset_git_config

package grammarruntime

import "sync"

var gitConfigRuntimeOnce sync.Once

// RegisterGit_configSupport registers the runtime support for git_config.
func RegisterGit_configSupport() {
	gitConfigRuntimeOnce.Do(func() {
		registerGitConfigLexExact()
	})
}
