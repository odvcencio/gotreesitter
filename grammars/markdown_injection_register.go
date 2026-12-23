//go:build !grammar_subset

package grammars

import gotreesitter "github.com/odvcencio/gotreesitter"

const markdownFenceInjectionQuery = `
((fenced_code_block
  (info_string
    (language) @injection.language)
  (block_continuation) @injection.start
  (code_fence_content) @injection.content))

([
  (inline)
  (pipe_table_cell)
 ] @injection.content
 (#set! injection.language "markdown_inline"))

((html_block) @injection.content
 (#set! injection.language "html"))

((minus_metadata) @injection.content
 (#set! injection.language "yaml"))

((plus_metadata) @injection.content
 (#set! injection.language "toml"))
`

func init() {
	gotreesitter.RegisterHighlighterInjection("markdown", gotreesitter.HighlighterInjectionSpec{
		Query:           markdownFenceInjectionQuery,
		ResolveLanguage: resolveInjectedLanguage,
	})
}
