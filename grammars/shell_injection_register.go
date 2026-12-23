//go:build !grammar_subset

package grammars

import gotreesitter "github.com/odvcencio/gotreesitter"

// The queries that mark the shell code in build files.
var shellInjectionQueries = map[string]string{
	"dockerfile": `
((shell_command) @injection.content
 (#set! injection.include-children)
 (#set! injection.language "bash"))

((run_instruction
  (heredoc_block . (heredoc_line) @injection.content . (heredoc_end)))
 (#set! injection.language "bash"))

((run_instruction
  (heredoc_block . (heredoc_line) @injection.start (heredoc_line) @injection.content . (heredoc_end)))
 (#set! injection.language "bash"))
`,
	"earthfile": `
((shell_fragment) @injection.content
 (#set! injection.include-children)
 (#set! injection.language "bash"))
`,
	"just": `
((recipe_body !shebang) @injection.content
 (#set! injection.include-children)
 (#set! injection.language "bash"))

((recipe_line
  (recipe_line_prefix) @_prefix) @injection.content
 (#eq? @_prefix "-")
 (#set! injection.include-children)
 (#set! injection.language "bash")
 (#offset! @injection.content 0 1 0 0))

((recipe_body
  (shebang (language) @injection.language)) @injection.content
 (#set! injection.include-children))

((command_body) @injection.content
 (#set! injection.language "bash"))
`,
	// The keys of GitHub Actions and GitLab CI.
	"yaml": `
((block_mapping_pair
  key: (flow_node) @_key
  value: (flow_node (plain_scalar) @injection.content))
 (#any-of? @_key "run" "script" "before_script" "after_script")
 (#set! injection.include-children)
 (#set! injection.language "bash"))

((block_mapping_pair
  key: (flow_node) @_key
  value: (block_node (block_scalar) @injection.content))
 (#any-of? @_key "run" "script" "before_script" "after_script")
 (#set! injection.include-children)
 (#set! injection.language "bash")
 (#offset! @injection.content 0 1 0 0))

((block_mapping_pair
  key: (flow_node) @_key
  value: (block_node
    (block_sequence
      (block_sequence_item
        (flow_node (plain_scalar) @injection.content)))))
 (#any-of? @_key "script" "before_script" "after_script")
 (#set! injection.include-children)
 (#set! injection.language "bash"))
`,
}

func init() {
	for parent, query := range shellInjectionQueries {
		gotreesitter.RegisterHighlighterInjection(parent, gotreesitter.HighlighterInjectionSpec{
			Query:           query,
			ResolveLanguage: resolveInterpreter,
		})
	}
}

// resolveInterpreter finds the language of a script by the name of the program that runs it.
func resolveInterpreter(program string) (*gotreesitter.Language, string, func([]byte) gotreesitter.TokenSource, bool) {
	switch program {
	case "sh", "dash", "ash", "ksh", "zsh":
		program = "bash"
	case "python3":
		program = "python"
	case "node", "nodejs":
		program = "javascript"
	}
	entry := DetectLanguageByName(program)
	if entry == nil {
		return nil, "", nil, false
	}
	lang := entry.Language()
	return lang, entry.HighlightQuery, nil, lang != nil
}
