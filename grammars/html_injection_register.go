//go:build !grammar_subset

package grammars

import (
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// htmlInjectionQuery finds the scripts and styles of HTML and of the grammars that extend
// it. SCRIPT stands for the language of a script that does not name one. Each element
// matches one pattern at most: its lang attribute decides, then its type, then the
// default. The code of a script with another type, such as a template, stays plain.
const htmlInjectionQuery = `
([(script_element
    (start_tag (attribute
      (attribute_name) @_name
      [(attribute_value) @injection.language
       (quoted_attribute_value (attribute_value) @injection.language)]))
    (raw_text) @injection.content)
  (style_element
    (start_tag (attribute
      (attribute_name) @_name
      [(attribute_value) @injection.language
       (quoted_attribute_value (attribute_value) @injection.language)]))
    (raw_text) @injection.content)]
 (#eq? @_name "lang"))

((script_element
  (start_tag (attribute
    (attribute_name) @_name
    [(attribute_value) @_type
     (quoted_attribute_value (attribute_value) @_type)])) @_tag
  (raw_text) @injection.content)
 (#eq? @_name "type")
 (#match? @_type "(?i)^(module|(text|application)/(x-)?(java|ecma)script|text/(babel|jsx))$")
 (#not-match? @_tag "\\slang\\s*=")
 (#set! injection.language "SCRIPT"))

((script_element
  (start_tag (attribute
    (attribute_name) @_name
    [(attribute_value) @_type
     (quoted_attribute_value (attribute_value) @_type)])) @_tag
  (raw_text) @injection.content)
 (#eq? @_name "type")
 (#match? @_type "(?i)^(importmap|speculationrules|[a-z]+/([a-z0-9.-]+[+])?json)$")
 (#not-match? @_tag "\\slang\\s*=")
 (#set! injection.language "json"))

((script_element
  (start_tag) @_tag
  (raw_text) @injection.content)
 (#not-match? @_tag "\\s(lang|type)\\s*=")
 (#set! injection.language "SCRIPT"))

((style_element
  (start_tag) @_tag
  (raw_text) @injection.content)
 (#not-match? @_tag "\\slang\\s*=")
 (#set! injection.language "css"))
`

// The code that these grammars have outside of scripts and styles.
const (
	astroInjectionQuery = `
([(frontmatter_js_block)
  (attribute_js_expr)] @injection.content
 (#set! injection.language "typescript"))

((html_interpolation (permissible_text) @injection.content)
 (#set! injection.language "typescript"))
`
	svelteInjectionQuery = `
((svelte_raw_text) @injection.content
 (#set! injection.language "typescript"))
`
	vueInjectionQuery = `
((interpolation (raw_text) @injection.content)
 (#set! injection.language "typescript"))

((directive_attribute (quoted_attribute_value (attribute_value) @injection.content))
 (#set! injection.language "typescript"))
`
)

func init() {
	for _, parent := range []struct{ name, script, query string }{
		{"angular", "javascript", ""},
		{"astro", "typescript", astroInjectionQuery},
		{"blade", "javascript", ""},
		{"html", "javascript", ""},
		{"svelte", "javascript", svelteInjectionQuery},
		{"vue", "javascript", vueInjectionQuery},
	} {
		gotreesitter.RegisterHighlighterInjection(parent.name, gotreesitter.HighlighterInjectionSpec{
			Query:           strings.ReplaceAll(htmlInjectionQuery, "SCRIPT", parent.script) + parent.query,
			ResolveLanguage: resolveInjectedLanguage,
		})
	}
}
