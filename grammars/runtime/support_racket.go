//go:build !grammar_subset || grammar_subset_racket

package grammarruntime

import "sync"

var racketRuntimeOnce sync.Once

// RegisterRacketSupport registers the runtime support for racket.
func RegisterRacketSupport() {
	racketRuntimeOnce.Do(func() {
		registerRacketScanner()
		registerRacketLexExact()
		RegisterExternalScanner("racket", RacketExternalScanner{})
	})
}
