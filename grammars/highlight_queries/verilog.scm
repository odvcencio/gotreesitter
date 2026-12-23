; Source: this repository.

(comment) @comment

[
  (string_literal)
  (double_quoted_string)
  (dpi_spec_string)
] @string

[
  (integral_number)
  (unsigned_number)
  (real_number)
  (fixed_point_number)
  (time_literal)
  (unbased_unsized_literal)
] @number

[
  (simple_identifier)
  (escaped_identifier)
] @variable

(port_identifier
  (simple_identifier) @variable.parameter)

(parameter_identifier
  (simple_identifier) @constant)

(enum_identifier
  (simple_identifier) @constant)

(module_header
  (simple_identifier) @type)

(module_instantiation
  .
  (simple_identifier) @type)

(class_identifier
  (simple_identifier) @type)

(interface_identifier
  (simple_identifier) @type)

(package_identifier
  (simple_identifier) @module)

(function_identifier
  (simple_identifier) @function)

(task_identifier
  (simple_identifier) @function)

(tf_call
  .
  (simple_identifier) @function.call)

(checker_identifier
  (simple_identifier) @function.call)

(system_tf_identifier) @function.builtin

(text_macro_identifier
  (simple_identifier) @constant.macro)

[
  (net_type)
  (integer_vector_type)
  (integer_atom_type)
  (non_integer_type)
  "event"
  "genvar"
  "string"
  "void"
] @type.builtin

[
  (port_direction)
  (module_keyword)
  (always_keyword)
  (case_keyword)
  (join_keyword)
  (edge_identifier)
  (lifetime)
  "alias"
  "assert"
  "assign"
  "assume"
  "automatic"
  "begin"
  "bind"
  "break"
  "checker"
  "class"
  "clocking"
  "const"
  "constraint"
  "continue"
  "cover"
  "covergroup"
  "deassign"
  "default"
  "defparam"
  "disable"
  "do"
  "else"
  "end"
  "endcase"
  "endchecker"
  "endclass"
  "endclocking"
  "endfunction"
  "endgenerate"
  "endgroup"
  "endinterface"
  "endmodule"
  "endpackage"
  "endprimitive"
  "endprogram"
  "endproperty"
  "endsequence"
  "endspecify"
  "endtable"
  "endtask"
  "enum"
  "export"
  "extends"
  "extern"
  "final"
  "for"
  "force"
  "foreach"
  "forever"
  "fork"
  "function"
  "generate"
  "if"
  "iff"
  "implements"
  "import"
  "initial"
  "inside"
  "interface"
  "let"
  "local"
  "localparam"
  "modport"
  "new"
  "package"
  "packed"
  "parameter"
  "primitive"
  "priority"
  "program"
  "property"
  "protected"
  "pure"
  "rand"
  "randc"
  "release"
  "repeat"
  "return"
  "sequence"
  "signed"
  "specify"
  "specparam"
  "static"
  "struct"
  "table"
  "task"
  "timeprecision"
  "timeunit"
  "typedef"
  "union"
  "unique"
  "unsigned"
  "virtual"
  "wait"
  "while"
  "with"
] @keyword

[
  "directive_begin_keywords"
  "directive_celldefine"
  "directive_default_nettype"
  "directive_define"
  "directive_else"
  "directive_elsif"
  "directive_end_keywords"
  "directive_endcelldefine"
  "directive_endif"
  "directive_ifdef"
  "directive_ifndef"
  "directive_include"
  "directive_line"
  "directive_resetall"
  "directive_timescale"
  "directive_undef"
] @keyword.directive

[
  (zero_directive)
  (macro_text)
] @constant.macro

[
  (assignment_operator)
  (unary_operator)
  (inc_or_dec_operator)
] @operator
