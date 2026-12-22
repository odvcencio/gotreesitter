//go:build !grammar_subset || grammar_subset_cue

package grammarruntime

import "sync"

var cueRuntimeOnce sync.Once

// RegisterCueSupport registers the runtime support for cue.
func RegisterCueSupport() {
	cueRuntimeOnce.Do(func() {
		registerCueScanner()
		registerCueExternalLexStates()
		RegisterExternalScanner("cue", CueExternalScanner{})
	})
}
