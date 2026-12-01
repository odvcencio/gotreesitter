//go:build grammar_subset && grammar_subset_uxntal

package grammars

func init() {
	Register(LangEntry{
		Name:           "uxntal",
		Extensions:     []string{".tal"},
		Language:       UxntalLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: "; Includes\n\n(include\n  \"~\" @include\n  _ @text.uri @string.special)\n\n; Variables\n\n(identifier) @variable\n\n; Macros\n\n(macro\n  \"%\"\n  (identifier) @function.macro)\n\n((identifier) @function.macro\n  (#lua-match? @function.macro \"^[a-z]?[0-9]*[A-Z-_]+$\"))\n\n(rune\n  . rune_start: (rune_char \",\")\n  . (identifier) @function.call)\n\n(rune\n  . rune_start: (rune_char \";\")\n  . (identifier) @function.call)\n\n((identifier) @function.call\n  (#lua-match? @function.call \"^:\"))\n\n; Keywords\n\n(opcode) @keyword\n\n; Labels\n\n(label\n  \"@\" @symbol\n  (identifier) @function)\n\n(sublabel_reference\n  (identifier) @namespace\n  \"/\" @punctuation.delimiter\n  (identifier) @label)\n\n; Repeats\n\n((identifier) @repeat\n  (#eq? @repeat \"while\"))\n\n; Literals\n\n(raw_ascii) @string\n\n(hex_literal\n  \"#\" @symbol\n  (hex_lit_value) @string.special)\n\n(number) @number\n\n; Punctuation\n\n[ \"{\" \"}\" ] @punctuation.bracket\n\n[ \"[\" \"]\" ] @punctuation.bracket\n\n[\n  \"%\"\n  \"|\"\n  \"$\"\n  \",\"\n  \"_\"\n  \".\"\n  \"-\"\n  \";\"\n  \"=\"\n  \"!\"\n  \"?\"\n  \"&\"\n] @punctuation.special\n\n; Comments\n\n(comment) @comment @spell\n",
	})
}
