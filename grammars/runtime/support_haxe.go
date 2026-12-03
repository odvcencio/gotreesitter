//go:build !grammar_subset || grammar_subset_haxe

package grammarruntime

import "sync"

var haxeRuntimeOnce sync.Once

// RegisterHaxeSupport registers the runtime support for haxe.
func RegisterHaxeSupport() {
	haxeRuntimeOnce.Do(func() {
		registerHaxeScanner()
		registerHaxeLexExact()
		registerHaxeExternalLexStates()
		RegisterExternalScanner("haxe", HaxeExternalScanner{})
	})
}
