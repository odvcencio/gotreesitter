//go:build !grammar_subset || grammar_subset_kotlin

package grammarruntime

import "sync"

var kotlinRuntimeOnce sync.Once

// RegisterKotlinSupport registers the runtime support for kotlin.
func RegisterKotlinSupport() {
	kotlinRuntimeOnce.Do(func() {
		registerKotlinScanner()
		registerKotlinLexExact()
		registerKotlinExternalLexStates()
		RegisterExternalScanner("kotlin", KotlinExternalScanner{})
	})
}
