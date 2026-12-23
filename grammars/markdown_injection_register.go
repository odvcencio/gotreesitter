//go:build !grammar_subset

package grammars

import gotreesitter "github.com/odvcencio/gotreesitter"

const markdownFenceInjectionQuery = `
((fenced_code_block
  (info_string
    (language) @injection.language)
  (block_continuation) @injection.start
  (code_fence_content) @injection.content))
`

func init() {
	gotreesitter.RegisterHighlighterInjection("markdown", gotreesitter.HighlighterInjectionSpec{
		Query:           markdownFenceInjectionQuery,
		ResolveLanguage: resolveInjectedLanguage,
	})
}
