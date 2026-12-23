; Source: this repository.

(symbol) @variable

(call
  .
  (symbol) @function.call)

; The names of the system start with a capital letter or "$".
(call
  .
  (symbol) @function.builtin
  (#match? @function.builtin "^[$A-Z]"))

((symbol) @constant.builtin
  (#any-of? @constant.builtin
    "All" "Automatic" "Catalan" "ComplexInfinity" "Degree" "E" "EulerGamma" "False" "GoldenRatio" "I" "Indeterminate"
    "Infinity" "Khinchin" "None" "Null" "Pi" "True"))

(call
  .
  (symbol) @keyword
  (#any-of? @keyword
    "Block" "Break" "Catch" "Continue" "Do" "For" "Function" "If" "Module" "Return" "Switch" "Table" "Throw" "Which"
    "While" "With"))

[
  (integer)
  (real)
] @number

(string) @string

(comment) @comment

[
  "!"
  "!!"
  "!="
  "&"
  "&&"
  "'"
  "*"
  "**"
  "*="
  "+"
  "++"
  "+="
  "-"
  "--"
  "-="
  "->"
  "."
  ".."
  "..."
  "/"
  "/*"
  "/."
  "//"
  "//."
  "//="
  "//@"
  "/;"
  "/="
  "/@"
  ":="
  ":>"
  "<"
  "<->"
  "<="
  "<>"
  "<|"
  "="
  "=!="
  "=="
  "==="
  ">"
  ">="
  "@"
  "@*"
  "@@"
  "@@@"
  "?"
  "^"
  "^:="
  "^="
  "|"
  "|->"
  "|>"
  "||"
  "~~"
] @operator

[
  "("
  ")"
  "["
  "]"
  "{"
  "}"
] @punctuation.bracket

[
  ","
  ";"
] @punctuation.delimiter
