//go:build !grammar_subset || grammar_subset_scala

package grammarruntime

import "sync"

var scalaRuntimeOnce sync.Once

// RegisterScalaSupport registers the runtime support for scala.
func RegisterScalaSupport() {
	scalaRuntimeOnce.Do(func() {
		registerScalaScanner()
		registerScalaLexExact()
		registerScalaExternalLexStates()
		RegisterExternalScanner("scala", ScalaExternalScanner{})
	})
}
