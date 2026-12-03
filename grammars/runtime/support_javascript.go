//go:build !grammar_subset || grammar_subset_javascript

package grammarruntime

import "sync"

var javascriptRuntimeOnce sync.Once

// RegisterJavascriptSupport registers the runtime support for javascript.
func RegisterJavascriptSupport() {
	javascriptRuntimeOnce.Do(func() {
		registerJavascriptScanner()
		registerJavascriptExternalLexStates()
		RegisterExternalScanner("javascript", JavaScriptExternalScanner{})
	})
}
