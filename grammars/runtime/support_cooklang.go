//go:build !grammar_subset || grammar_subset_cooklang

package grammarruntime

import "sync"

var cooklangRuntimeOnce sync.Once

// RegisterCooklangSupport registers the runtime support for cooklang.
func RegisterCooklangSupport() {
	cooklangRuntimeOnce.Do(func() {
		registerCooklangScanner()
		registerCooklangExternalLexStates()
		RegisterExternalScanner("cooklang", CooklangExternalScanner{})
	})
}
