//go:build !grammar_subset || grammar_subset_tmux

package grammarruntime

import "sync"

var tmuxRuntimeOnce sync.Once

// RegisterTmuxSupport registers the runtime support for tmux.
func RegisterTmuxSupport() {
	tmuxRuntimeOnce.Do(func() {
		registerTmuxLexExact()
	})
}
