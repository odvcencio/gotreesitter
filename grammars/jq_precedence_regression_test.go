//go:build !grammar_subset && !gotreesitter_no_copyleft

package grammars

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// jq's operators bind, from loose to tight: |  ,  //  = and |=  or  and  == and <  + and -.
// The trees are those of tree-sitter-jq's own C parser.
func TestJqOperatorPrecedence(t *testing.T) {
	lang := JqLanguage()
	parser := gotreesitter.NewParser(lang)
	for _, tc := range []struct{ source, want string }{
		{". = . | f", "(program (pipeline (assignment_expression (dot) (dot)) (identifier)))"},
		{". | f = 1", "(program (pipeline (dot) (assignment_expression (identifier) (number))))"},
		{".a |= . + 1 | .b", "(program (pipeline (assignment_expression (field (dot) (field_id)) (binary_expression (dot) (number))) (field (dot) (field_id))))"},
		{"def f: 1; . = 1 | f", "(program (function_definition (identifier) (number)) (pipeline (assignment_expression (dot) (number)) (identifier)))"},
		{"a, b | c", "(program (pipeline (sequence_expression (identifier) (identifier)) (identifier)))"},
		{"a // b | c", "(program (pipeline (binary_expression (identifier) (identifier)) (identifier)))"},
		{"a // b, c", "(program (sequence_expression (binary_expression (identifier) (identifier)) (identifier)))"},
		{". = 1, 2", "(program (sequence_expression (assignment_expression (dot) (number)) (number)))"},
		{"1, 2 = 3", "(program (sequence_expression (number) (assignment_expression (number) (number))))"},
		{"a // 0 = 1", "(program (binary_expression (identifier) (assignment_expression (number) (number))))"},
		{"a // b // c", "(program (binary_expression (identifier) (binary_expression (identifier) (identifier))))"},
		{"a or b = c", "(program (assignment_expression (binary_expression (identifier) (identifier)) (identifier)))"},
	} {
		tree, err := parser.Parse([]byte(tc.source))
		if err != nil {
			t.Fatalf("%s: %v", tc.source, err)
		}
		if got := sexpr(tree.RootNode(), lang); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.source, got, tc.want)
		}
		tree.Release()
	}
}
