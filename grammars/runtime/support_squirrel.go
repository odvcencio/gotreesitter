//go:build !grammar_subset || grammar_subset_squirrel

package grammarruntime

import "sync"

var squirrelRuntimeOnce sync.Once

// RegisterSquirrelSupport registers the runtime support for squirrel.
func RegisterSquirrelSupport() {
	squirrelRuntimeOnce.Do(func() {
		registerSquirrelScanner()
		registerSquirrelExternalLexStates()
		RegisterExternalScanner("squirrel", SquirrelExternalScanner{})
	})
}
