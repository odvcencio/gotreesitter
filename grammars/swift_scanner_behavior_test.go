package grammars

import (
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

// swiftScannerBehaviorCases pin what the Swift scanner and tables give for
// short inputs, with the trees that the pinned C parser gives for the same
// inputs (tree-sitter-swift 0.7.4, generator v0.27.2, C runtime 0.27.1; the
// parity harness compared each tree with C's, with the error flag, and found
// no difference). They cover the end of the input in every place the scanner
// reads it: an empty source, a source that ends without a newline, an operator
// that ends the source, a raw string and a comment that the source ends inside,
// a compiler directive cut at the end, and bytes that are not UTF-8. The
// trees carry no field names: SExpr does not print them.
var swiftScannerBehaviorCases = []struct {
	src    string
	hasErr bool
	sexpr  string
}{
	{"", false, "(source_file)"},
	{"\n", false, "(source_file)"},
	{"let", true, "(source_file (ERROR (value_binding_pattern)))"},
	{"let x = 1", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)))"},
	{"let x = ", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier))) (ERROR))"},
	{"let x = 1 +", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (ERROR))"},
	{"let x = 1 ??", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (ERROR))"},
	{"let x = a ?? b\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (nil_coalescing_expression (simple_identifier) (simple_identifier))))"},
	{"var y: Int??\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (type_annotation (optional_type (user_type (type_identifier))))))"},
	{"let s = #\"raw\"#", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (raw_string_literal (raw_str_end_part))))"},
	{"let s = ##\"a \\##(x) b\"##\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (raw_string_literal (raw_str_part) (raw_str_interpolation (raw_str_interpolation_start) (interpolated_expression (simple_identifier))) (raw_str_end_part))))"},
	{"let s = #\"unterminated", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (ERROR (ERROR)) (line_string_literal (line_str_text))))"},
	{"let s = #\"a \\#(", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier))) (ERROR (raw_str_part) (raw_str_interpolation_start)))"},
	{"#", true, "(source_file (ERROR))"},
	{"#if", true, "(source_file (ERROR))"},
	{"#if os(macOS)", false, "(source_file (directive (simple_identifier)))"},
	{"#if A\nlet a = 1\n#elseif B\nlet a = 2\n#else\nlet a = 3\n#endif", false, "(source_file (directive (simple_identifier)) (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (directive (simple_identifier)) (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (directive) (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (directive))"},
	{"#else", false, "(source_file (directive))"},
	{"#endif", false, "(source_file (directive))"},
	{"#elseif", true, "(source_file (ERROR))"},
	{"#sel", false, "(source_file (macro_invocation (simple_identifier)))"},
	{"#selector(f)", false, "(source_file (selector_expression (simple_identifier)))"},
	{"/* open", false, "(source_file (prefix_expression (custom_operator) (simple_identifier)))"},
	{"/* nested /* in */ out */ let a = 1", false, "(source_file (multiline_comment) (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)))"},
	{"// line", false, "(source_file (comment))"},
	{"let a = 1 // end", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (comment))"},
	{"let a = 1\n// c\n.b", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (navigation_expression (integer_literal) (comment) (navigation_suffix (simple_identifier)))))"},
	{"let a = 1\n/* c */ .b\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (navigation_expression (integer_literal) (multiline_comment) (navigation_suffix (simple_identifier)))))"},
	{"let a = b\n  .c()\n  .d()\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (call_expression (navigation_expression (call_expression (navigation_expression (simple_identifier) (navigation_suffix (simple_identifier))) (call_suffix (value_arguments))) (navigation_suffix (simple_identifier))) (call_suffix (value_arguments)))))"},
	{"let a = try! f()\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (try_expression (try_operator) (call_expression (simple_identifier) (call_suffix (value_arguments))))))"},
	{"let a = x as? Int", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (as_expression (simple_identifier) (as_operator) (user_type (type_identifier)))))"},
	{"let a = x as! Int", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (as_expression (simple_identifier) (as_operator) (user_type (type_identifier)))))"},
	{"let a = x as Int\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (as_expression (simple_identifier) (as_operator) (user_type (type_identifier)))))"},
	{"func f() async throws {}\n", false, "(source_file (function_declaration (simple_identifier) (throws) (function_body)))"},
	{"func f() rethrows {}", false, "(source_file (function_declaration (simple_identifier) (throws) (function_body)))"},
	{"switch x { case 1: break\ndefault: break }", false, "(source_file (switch_statement (simple_identifier) (switch_entry (switch_pattern (pattern (integer_literal))) (statements (control_transfer_statement))) (switch_entry (default_keyword) (statements (control_transfer_statement)))))"},
	{"if a { } else { }\n", false, "(source_file (if_statement (simple_identifier) (else)))"},
	{"do { } catch { }\n", false, "(source_file (do_statement (catch_block (catch_keyword))))"},
	{"let a = 1 +\n  2\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (additive_expression (integer_literal) (integer_literal))))"},
	{"let a = 1\n+ 2\n", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (additive_expression (integer_literal) (integer_literal))))"},
	{"let a = 1\n  - 2", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (additive_expression (integer_literal) (integer_literal))))"},
	{"let x = a &+ b", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (infix_expression (simple_identifier) (custom_operator) (simple_identifier))))"},
	{"let x = a ... b", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (range_expression (simple_identifier) (simple_identifier))))"},
	{"let x = a.. b", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (navigation_expression (user_type (type_identifier)) (ERROR) (navigation_suffix (simple_identifier)))))"},
	{"x ?? y", false, "(source_file (nil_coalescing_expression (simple_identifier) (simple_identifier)))"},
	{";", true, "(source_file (ERROR))"},
	{"let a = 1; let b = 2;", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)))"},
	{"let a = 1;;", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (integer_literal)) (ERROR))"},
	{"a ;\n", true, "(source_file (simple_identifier) (ERROR))"},
	{"\xff", true, "(source_file (ERROR (ERROR)))"},
	{"let \u2028 x = 1", true, "(source_file (ERROR (value_binding_pattern) (ERROR)) (integer_literal))"},
	{"let a = 1\u00a0+ 2", true, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (additive_expression (integer_literal) (ERROR (ERROR)) (integer_literal))))"},
	{"let é = 1 ⊕ 2", false, "(source_file (property_declaration (value_binding_pattern) (pattern (simple_identifier)) (infix_expression (integer_literal) (custom_operator) (integer_literal))))"},
}

func TestSwiftScannerBehaviorMatchesPinnedC(t *testing.T) {
	lang := SwiftLanguage()
	for _, tc := range swiftScannerBehaviorCases {
		tc := tc
		t.Run("", func(t *testing.T) {
			done := make(chan struct{})
			var got string
			var hasErr bool
			go func() {
				defer close(done)
				parser := gotreesitter.NewParser(lang)
				tree, err := parser.Parse([]byte(tc.src))
				if err != nil {
					got = "parse error: " + err.Error()
					return
				}
				defer tree.Release()
				root := tree.RootNode()
				got, hasErr = root.SExpr(lang), root.HasError()
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatalf("parse of %q did not finish in 30s", tc.src)
			}
			if got != tc.sexpr || hasErr != tc.hasErr {
				t.Fatalf("%q: tree %s (error %v), want %s (error %v)", tc.src, got, hasErr, tc.sexpr, tc.hasErr)
			}
		})
	}
}
