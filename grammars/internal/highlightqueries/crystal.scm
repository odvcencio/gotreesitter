; Source: this repository.

(identifier) @variable

((identifier) @variable.builtin
  (#eq? @variable.builtin "super"))

[
  (instance_var)
  (class_var)
  (special_variable)
] @property

(self) @variable.builtin

(constant) @type

((constant) @constant
  (#match? @constant "^[A-Z][A-Z0-9_]+$"))

[
  (nil)
  (true)
  (false)
  (pseudo_constant)
] @constant.builtin

[
  (integer)
  (float)
] @number

[
  (string)
  (chained_string)
  (command)
  (char)
  (heredoc_start)
  (heredoc_body)
  (heredoc_end)
] @string

(regex) @string.regexp

(symbol) @string.special.symbol

[
  (string_escape_sequence)
  (char_escape_sequence)
  (regex_escape_sequence)
  (ignored_backslash)
] @string.escape

(comment) @comment

(annotation
  "@["
  (constant) @attribute)

(annotation_def
  name: (constant) @attribute)

(param
  name: (identifier) @variable.parameter)

(splat_param
  (identifier) @variable.parameter)

(double_splat_param
  (identifier) @variable.parameter)

(block_param
  (identifier) @variable.parameter)

(named_expr
  name: (identifier) @property)

(method_def
  name: (_) @function)

(abstract_method_def
  name: (_) @function)

(call
  method: (identifier) @function.call)

(call
  method: (identifier) @keyword
  (#any-of? @keyword
    "include" "extend" "macro" "lib" "fun" "union" "select" "private" "protected"))

(call
  method: (identifier) @function.builtin
  (#any-of? @function.builtin
    "getter" "setter" "property" "record" "raise" "puts" "print" "p" "pp" "loop" "spawn" "as" "as?"
    "is_a?" "nil?" "responds_to?"))

[
  "abstract"
  "alias"
  "annotation"
  "begin"
  "case"
  "class"
  "def"
  "do"
  "else"
  "elsif"
  "end"
  "ensure"
  "enum"
  "forall"
  "if"
  "in"
  "instance_sizeof"
  "module"
  "of"
  "offsetof"
  "private"
  "protected"
  "require"
  "rescue"
  "return"
  "sizeof"
  "struct"
  "then"
  "typeof"
  "unless"
  "until"
  "when"
  "while"
  "with"
  "yield"
  (break)
  (next)
] @keyword

(operator) @operator

[
  "="
  "||="
  "&&="
  "+="
  "-="
  "*="
  "/="
  "//="
  "%="
  "**="
  "&+="
  "&-="
  "&*="
  "|="
  "&="
  "^="
  "<<="
  ">>="
  "<"
  "&&"
  "||"
  "!"
  "?"
  "->"
  "=>"
  "|"
  "*"
  "**"
  "&"
] @operator

[
  "("
  ")"
  "["
  "]"
  "{"
  "}"
] @punctuation.bracket

; The bars around the parameters of a block.
(block
  "|" @punctuation.bracket)

[
  ","
  "."
  ";"
  ":"
  "::"
] @punctuation.delimiter

; After the brackets, so that both ends of an interpolation match.
(interpolation
  [
    "#{"
    "}"
  ] @punctuation.special)
