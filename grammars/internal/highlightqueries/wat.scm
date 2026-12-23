; Source: this repository.

[
  (comment_line)
  (comment_line_annot)
  (comment_block)
  (comment_block_annot)
] @comment

(string) @string

(escape_sequence) @string.escape

[
  (int)
  (nat)
  (float)
  (nan)
] @number

(identifier) @variable

(module_field_func
  (identifier) @function)

(import_desc_func_type
  (identifier) @function)

(import_desc_type_use
  (identifier) @function)

(func_type_params_one
  (identifier) @variable.parameter)

(module_field_type
  (identifier) @type)

[
  (num_type_i32)
  (num_type_i64)
  (num_type_f32)
  (num_type_f64)
  (num_type_v128)
  (ref_type)
  (ref_kind)
] @type.builtin

[
  (op_const)
  (op_func_bind)
  (op_index)
  (op_index_opt)
  (op_index_opt_offset_opt_align_opt)
  (op_let)
  (op_nullary)
  (op_select)
  (op_simd_const)
  (op_simd_lane)
  (op_simd_offset_opt_align_opt)
  (op_table_copy)
  (op_table_init)
] @function.builtin

((op_index) @keyword
  (#any-of? @keyword "br" "br_if" "call" "return_call"))

((op_nullary) @keyword
  (#any-of? @keyword "return" "unreachable"))

[
  "block"
  "br_table"
  "call_indirect"
  "data"
  "declare"
  "elem"
  "else"
  "end"
  "export"
  "func"
  "global"
  "if"
  "import"
  "item"
  "let"
  "local"
  "loop"
  "memory"
  "module"
  "mut"
  "param"
  "result"
  "start"
  "table"
  "then"
  "type"
] @keyword

[
  "align"
  "offset"
] @property

"=" @operator

[
  "("
  ")"
] @punctuation.bracket
