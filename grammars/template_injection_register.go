//go:build !grammar_subset

package grammars

import gotreesitter "github.com/odvcencio/gotreesitter"

// The queries that mark the code and the HTML in templates. The pieces of a template make
// sense only together, for example the start and the end of a loop with text between them. So
// most patterns have injection.combined.
var templateInjectionQueries = map[string]string{
	"eex": `
((directive (expression) @injection.content)
 (#set! injection.language "elixir"))

((partial_expression) @injection.content
 (#set! injection.language "elixir")
 (#set! injection.include-children)
 (#set! injection.combined))
`,
	// ERB. The grammar serves EJS too, but it does not tell the two apart.
	"embedded_template": `
((content) @injection.content
 (#set! injection.language "html")
 (#set! injection.combined))

([(directive (code) @injection.content)
  (output_directive (code) @injection.content)]
 (#set! injection.language "ruby")
 (#set! injection.combined))

((graphql_directive (code) @injection.content)
 (#set! injection.language "graphql"))
`,
	"heex": `
((directive [(partial_expression_value) (ending_expression_value)] @injection.content)
 (#set! injection.language "elixir")
 (#set! injection.include-children)
 (#set! injection.combined))

((directive (expression_value) @injection.content)
 (#set! injection.language "elixir"))

((expression (expression_value) @injection.content)
 (#set! injection.language "elixir")
 (#set! injection.include-children))
`,
	"liquid": `
((template_content) @injection.content
 (#set! injection.language "html")
 (#set! injection.combined))

((json_content) @injection.content
 (#set! injection.language "json"))

((style_content) @injection.content
 (#set! injection.language "css")
 (#set! injection.combined))

((stylesheet_content) @injection.content
 (#set! injection.language "css")
 (#set! injection.combined))

((js_content) @injection.content
 (#set! injection.language "javascript")
 (#set! injection.combined))

((front_matter) @injection.content
 (#set! injection.language "yaml"))
`,
	"php": `
((text) @injection.content
 (#set! injection.language "html")
 (#set! injection.combined))

([(heredoc (heredoc_body) @injection.content (heredoc_end) @injection.language)
  (nowdoc (nowdoc_body) @injection.content (heredoc_end) @injection.language)]
 (#set! injection.include-children))
`,
	"templ": `
([(script_block_text) (script_element_text)] @injection.content
 (#set! injection.language "javascript"))

((style_element_text) @injection.content
 (#set! injection.language "css"))
`,
	"twig": `
((content) @injection.content
 (#set! injection.language "html")
 (#set! injection.combined))
`,
}

func init() {
	for parent, query := range templateInjectionQueries {
		gotreesitter.RegisterHighlighterInjection(parent, gotreesitter.HighlighterInjectionSpec{
			Query:           query,
			ResolveLanguage: resolveInjectedLanguage,
		})
	}
}
