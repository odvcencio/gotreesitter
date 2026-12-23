; Source: this repository.

(comment) @comment

(variable) @variable

(number) @number

(string) @string

(quoted_atom) @string.special.symbol

(atom) @constant

((atom) @constant.builtin
  (#any-of? @constant.builtin "end_of_file" "fail" "false" "nl" "otherwise" "repeat" "true"))

(functional_notation
  (atom) @function.call)

; The head of a fact or a rule defines a predicate.
(clause_term
  .
  (compound_term
    .
    (functional_notation
      name: (atom) @function)))

(infix_operator
  left: [
    (compound_term
      (functional_notation
        name: (atom) @function))
    (atomic
      (atom) @function)
  ]
  operator: (operator) @_neck
  (#any-of? @_neck ":-" "-->"))

(directive_term
  (compound_term
    (functional_notation
      (atom) @keyword.directive)))

(cut) @keyword

(operator) @operator

((operator) @keyword.operator
  (#match? @keyword.operator "^[a-z]"))

((operator) @keyword
  (#any-of? @keyword ":-" "-->" "?-"))

[
  (bracket)
  (square_brackets)
  (curly_bracket)
] @punctuation.bracket

"," @punctuation.delimiter

; The period that ends a clause.
(clause_term
  (_) @punctuation.delimiter
  .)

(directive_term
  (_) @punctuation.delimiter
  .)
