; Source: nvim-treesitter/nvim-treesitter runtime/queries/promql/highlights.scm at a2f694478be07f89c2d03cc17858a8745a400c4b (Apache-2.0)
; Change: none.

; highlights.scm
[
  "*"
  "/"
  "%"
  "+"
  "-"
  ">"
  ">="
  "<"
  "<="
  "="
  "=~"
  "!="
  "!~"
] @operator

[
  "{"
  "}"
  "["
  "]"
  "("
  ")"
] @punctuation.bracket

(float_literal) @number.float

(string_literal) @string

(metric_name) @type

(range_selection) @type

(subquery_range_selection) @type

(label_name) @variable.member

((label_name)
  [
    "=~"
    "!~"
  ]
  (label_value) @string.regexp)

((label_name)
  [
    "="
    "!="
  ]
  (label_value) @string)

(function_name) @function.call

(comment) @comment @spell
