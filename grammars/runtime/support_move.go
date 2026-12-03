//go:build !grammar_subset || grammar_subset_move

package grammarruntime

import "sync"

var moveRuntimeOnce sync.Once

// RegisterMoveSupport registers the runtime support for move.
func RegisterMoveSupport() {
	moveRuntimeOnce.Do(func() {
		registerMoveScanner()
		registerMoveLexExact()
		registerMoveExternalLexStates()
		RegisterExternalScanner("move", MoveExternalScanner{})
	})
}
