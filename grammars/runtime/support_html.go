//go:build !grammar_subset || grammar_subset_html

package grammarruntime

import "sync"

var htmlRuntimeOnce sync.Once

// RegisterHtmlSupport registers the runtime support for html.
func RegisterHtmlSupport() {
	htmlRuntimeOnce.Do(func() {
		registerHtmlScanner()
		registerHtmlLexExact()
		registerHtmlExternalLexStates()
		RegisterExternalScanner("html", HTMLExternalScanner{})
	})
}
