//go:build !grammar_subset || grammar_subset_markdown_inline

package grammarruntime

import "sync"

var markdownInlineRuntimeOnce sync.Once

// RegisterMarkdown_inlineSupport registers the runtime support for markdown_inline.
func RegisterMarkdown_inlineSupport() {
	markdownInlineRuntimeOnce.Do(func() {
		registerMarkdownInlineScanner()
		registerMarkdownInlineLexExact()
		RegisterExternalScanner("markdown_inline", MarkdownInlineExternalScanner{})
	})
}
