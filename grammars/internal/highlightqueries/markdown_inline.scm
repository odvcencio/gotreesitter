; Source: nvim-treesitter/nvim-treesitter runtime/queries/markdown_inline/highlights.scm at a2f694478be07f89c2d03cc17858a8745a400c4b (Apache-2.0).
; Change: patterns that only conceal text or set metadata were removed; delimiters, escapes, HTML tags, LaTeX and all entities were added.

; From MDeiml/tree-sitter-markdown

(code_span) @markup.raw

(latex_block) @markup.math

(emphasis) @markup.italic

(strong_emphasis) @markup.strong

(strikethrough) @markup.strikethrough

[
  (code_span_delimiter)
  (emphasis_delimiter)
  (latex_span_delimiter)
] @punctuation.delimiter

(inline_link
  [
    "["
    "]"
    "("
    ")"
  ] @markup.link)

(image
  [
    "!"
    "["
    "]"
    "("
    ")"
  ] @markup.link)

(full_reference_link
  [
    "["
    "]"
  ] @markup.link)

(collapsed_reference_link
  [
    "["
    "]"
  ] @markup.link)

(shortcut_link
  [
    "["
    "]"
  ] @markup.link)

[
  (link_label)
  (link_text)
  (link_title)
  (image_description)
] @markup.link.label

[
  (link_destination)
  (uri_autolink)
  (email_autolink)
] @markup.link.url

(html_tag) @tag

[
  (backslash_escape)
  (hard_line_break)
] @string.escape

[
  (entity_reference)
  (numeric_character_reference)
] @character.special
