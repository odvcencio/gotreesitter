//go:build !grammar_subset || grammar_subset_fsharp

package grammarruntime

import "sync"

var fsharpRuntimeOnce sync.Once

// RegisterFsharpSupport registers the runtime support for fsharp.
func RegisterFsharpSupport() {
	fsharpRuntimeOnce.Do(func() {
		registerFsharpScanner()
		RegisterExternalScanner("fsharp", FsharpExternalScanner{})
	})
}
