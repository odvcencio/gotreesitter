//go:build !grammar_subset || grammar_subset_markdown

package grammarruntime

import "sync"

var markdownRuntimeOnce sync.Once

// RegisterMarkdownSupport registers the runtime support for markdown.
func RegisterMarkdownSupport() {
	markdownRuntimeOnce.Do(func() {
		registerMarkdownScanner()
		registerMarkdownLexExact()
		RegisterExternalScanner("markdown", MarkdownExternalScanner{})
	})
}
