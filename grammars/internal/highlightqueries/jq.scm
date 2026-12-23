; Source: this repository.

(comment) @comment

(string) @string

(escape_sequence) @string.escape

(number) @number

[
  (true)
  (false)
  (null)
] @constant.builtin

(variable) @variable

[
  (dot)
  (recurse)
] @variable.builtin

(field_id) @property

(field
  name: (string) @property)

(pair
  key: (string) @property)

; A bare name is a call without arguments.
(identifier) @function.call

((identifier) @function.builtin
  (#any-of? @function.builtin
    "add" "all" "any" "arrays" "ascii_downcase" "ascii_upcase" "booleans" "capture" "contains" "debug" "del"
    "delpaths" "empty" "endswith" "env" "error" "explode" "first" "flatten" "floor" "from_entries" "fromjson"
    "getpath" "group_by" "gsub" "has" "implode" "in" "index" "indices" "input" "inputs" "inside" "isvalid" "iterables"
    "join" "keys" "keys_unsorted" "last" "length" "limit" "ltrimstr" "map" "map_values" "match" "max" "max_by" "min"
    "min_by" "not" "now" "nulls" "numbers" "objects" "path" "paths" "range" "recurse" "reverse" "rindex" "rtrimstr"
    "scalars" "scan" "select" "setpath" "sort" "sort_by" "split" "splits" "sqrt" "startswith" "strings" "strftime"
    "strptime" "sub" "test" "to_entries" "toarray" "todate" "tojson" "tonumber" "tostring" "transpose" "type"
    "unique" "unique_by" "until" "values" "walk" "while" "with_entries"))

(format) @function.builtin

(function_definition
  name: (identifier) @function)

(parameter_list
  name: [
    (identifier)
    (variable)
  ] @variable.parameter)

(import_statement
  [
    (identifier)
    (variable)
  ] @module)

[
  "as"
  "break"
  "catch"
  "def"
  "elif"
  "else"
  "end"
  "foreach"
  "if"
  "import"
  "include"
  "label"
  "module"
  "reduce"
  "then"
  "try"
] @keyword

[
  "and"
  "or"
] @keyword.operator

[
  "!="
  "%"
  "%="
  "*"
  "*="
  "+"
  "+="
  "-"
  "-="
  "/"
  "//"
  "//="
  "/="
  "<"
  "<="
  "="
  "=="
  ">"
  ">="
  "?"
  "?//"
  "|"
  "|="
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
  ":"
  ";"
] @punctuation.delimiter

; After the brackets, so that both ends of an interpolation match.
(interpolation
  [
    "\\("
    ")"
  ] @punctuation.special)
