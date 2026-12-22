//go:build !grammar_subset || grammar_subset_hack

package grammarruntime

import "sync"

var hackRuntimeOnce sync.Once

// RegisterHackSupport registers the runtime support for hack.
func RegisterHackSupport() {
	hackRuntimeOnce.Do(func() {
		registerHackScanner()
		registerHackExternalLexStates()
		RegisterExternalScanner("hack", HackExternalScanner{})
	})
}
