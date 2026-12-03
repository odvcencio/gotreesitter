//go:build !grammar_subset || grammar_subset_crystal

package grammarruntime

import "sync"

var crystalRuntimeOnce sync.Once

// RegisterCrystalSupport registers the runtime support for crystal.
func RegisterCrystalSupport() {
	crystalRuntimeOnce.Do(func() {
		registerCrystalScanner()
		registerCrystalLexExact()
		registerCrystalExternalLexStates()
		RegisterExternalScanner("crystal", CrystalExternalScanner{})
	})
}
