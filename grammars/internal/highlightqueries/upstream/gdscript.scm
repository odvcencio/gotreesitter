(comment) @comment
(identifier) @variable
(name) @variable
(string) @string
(integer) @number
(float) @number.float
[
  (true)
  (false)
] @boolean
(class_definition
  (name) @type)
(function_definition
  (name) @function)
(call
  (identifier) @function.call)
[
  "func"
  "class_name"
  "extends"
  "if"
  "elif"
  "else"
  "for"
  "while"
  "return"
  "var"
  "const"
  "signal"
] @keyword
