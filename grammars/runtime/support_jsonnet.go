//go:build !grammar_subset || grammar_subset_jsonnet

package grammarruntime

import "sync"

var jsonnetRuntimeOnce sync.Once

// RegisterJsonnetSupport registers the runtime support for jsonnet.
func RegisterJsonnetSupport() {
	jsonnetRuntimeOnce.Do(func() {
		registerJsonnetScanner()
		registerJsonnetExternalLexStates()
		RegisterExternalScanner("jsonnet", JsonnetExternalScanner{})
	})
}
