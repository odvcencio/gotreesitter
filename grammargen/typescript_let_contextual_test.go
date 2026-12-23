package grammargen

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestTypeScriptContextualLetBindings covers issue #2120: `let as = 1;` and
// related declarations/for-headers using contextual keywords `as` and
// `satisfies` immediately after `let`, while preserving `as_expression`,
// `satisfies_expression`, and normal destructuring declarations.
func TestTypeScriptContextualLetBindings(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		wantSExpr string
		wantErr   bool
	}{
		{
			name:      "let_as_init",
			src:       `let as = 1;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier) (number))))`,
		},
		{
			name:      "let_satisfies_init",
			src:       `let satisfies = 1;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier) (number))))`,
		},
		{
			name:      "const_as_init",
			src:       `const as = 1;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier) (number))))`,
		},
		{
			name:      "var_as_init",
			src:       `var as = 1;`,
			wantSExpr: `(program (variable_declaration (variable_declarator (identifier) (number))))`,
		},
		{
			name:      "let_as_typed",
			src:       `let as: number = 1;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier) (type_annotation (predefined_type)) (number))))`,
		},
		{
			name:      "let_as_definite_assignment",
			src:       `let as!: number;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier) (type_annotation (predefined_type)))))`,
		},
		{
			name:      "let_as_multi_declarator",
			src:       `let as = 1, b = 2;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier) (number)) (variable_declarator (identifier) (number))))`,
		},
		{
			name:      "let_as_bare",
			src:       `let as;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier))))`,
		},
		{
			name:      "let_satisfies_bare",
			src:       `let satisfies;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier))))`,
		},
		{
			name:      "for_of_let_as",
			src:       `for (let as of xs) {}`,
			wantSExpr: `(program (for_in_statement (identifier) (identifier) (statement_block)))`,
		},
		{
			name:      "for_in_let_as",
			src:       `for (let as in xs) {}`,
			wantSExpr: `(program (for_in_statement (identifier) (identifier) (statement_block)))`,
		},
		{
			name:      "for_c_style_let_as",
			src:       `for (let as = 0; as < 10; as++) {}`,
			wantSExpr: `(program (for_statement (lexical_declaration (variable_declarator (identifier) (number))) (binary_expression (identifier) (number)) (update_expression (identifier)) (statement_block)))`,
		},
		{
			name:      "for_of_let_satisfies",
			src:       `for (let satisfies of xs) {}`,
			wantSExpr: `(program (for_in_statement (identifier) (identifier) (statement_block)))`,
		},
		{
			name:      "for_await_of_let_as",
			src:       `for await (let as of xs) {}`,
			wantSExpr: `(program (for_in_statement (identifier) (identifier) (statement_block)))`,
		},
		{
			name:      "let_as_expression_preserved",
			src:       `let as number;`,
			wantSExpr: `(program (expression_statement (as_expression (identifier) (predefined_type))))`,
		},
		{
			name:      "let_satisfies_expression_preserved",
			src:       `let satisfies number;`,
			wantSExpr: `(program (expression_statement (satisfies_expression (identifier) (predefined_type))))`,
		},
		{
			name:      "const_rhs_let_as_expression",
			src:       `const x = let as number;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (identifier) (as_expression (identifier) (predefined_type)))))`,
		},
		{
			name:      "as_expression",
			src:       `x as number`,
			wantSExpr: `(program (expression_statement (as_expression (identifier) (predefined_type))))`,
		},
		{
			name:      "as_const",
			src:       `x as const`,
			wantSExpr: `(program (expression_statement (as_expression (identifier))))`,
		},
		{
			name:      "import_alias_as",
			src:       `import { a as b } from 'm'`,
			wantSExpr: `(program (import_statement (import_clause (named_imports (import_specifier (identifier) (identifier)))) (string (string_fragment))))`,
		},
		{
			name:      "mapped_type_key_remapping",
			src:       `type M<T> = { [K in keyof T as string]: T[K] }`,
			wantSExpr: `(program (type_alias_declaration (type_identifier) (type_parameters (type_parameter (type_identifier))) (object_type (index_signature (mapped_type_clause (type_identifier) (index_type_query (type_identifier)) (predefined_type)) (type_annotation (lookup_type (type_identifier) (type_identifier)))))))`,
		},
		{
			name:      "array_destructuring_preserved",
			src:       `let [a, b, c] = xs;`,
			wantSExpr: `(program (lexical_declaration (variable_declarator (array_pattern (identifier) (identifier) (identifier)) (identifier))))`,
		},
		{
			name:      "for_of_array_destructuring_preserved",
			src:       `for (let [a, b, c] of xs) {}`,
			wantSExpr: `(program (for_in_statement (array_pattern (identifier) (identifier) (identifier)) (identifier) (statement_block)))`,
		},
		{
			name:      "invalid_let_as_as_number",
			src:       `let as as number;`,
			wantSExpr: `(program (expression_statement (as_expression (identifier) (ERROR (identifier)) (predefined_type))))`,
			wantErr:   true,
		},
	}

	langs := []struct {
		name string
		lang *gotreesitter.Language
	}{
		{"typescript", grammars.TypescriptLanguage()},
		{"tsx", grammars.TsxLanguage()},
	}

	for _, l := range langs {
		t.Run(l.name, func(t *testing.T) {
			p := gotreesitter.NewParser(l.lang)
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					tree, err := p.Parse([]byte(tc.src))
					if err != nil {
						t.Fatalf("parse %q: %v", tc.src, err)
					}
					root := tree.RootNode()
					if gotErr := root.HasError(); gotErr != tc.wantErr {
						t.Fatalf("HasError mismatch for %q: got %v, want %v (tree: %s)", tc.src, gotErr, tc.wantErr, root.SExpr(l.lang))
					}
					if got := root.SExpr(l.lang); got != tc.wantSExpr {
						t.Fatalf("SExpr mismatch for %q:\ngot:  %s\nwant: %s", tc.src, got, tc.wantSExpr)
					}
				})
			}

			// Verify fields and query matching remain identical to normal `let` declarations.
			src := []byte(`let as = 1; let satisfies = 2;`)
			tree, err := p.Parse(src)
			if err != nil {
				t.Fatalf("parse query sample: %v", err)
			}
			q, err := gotreesitter.NewQuery(`(lexical_declaration kind: "let" (variable_declarator name: (identifier) @name value: (_) @val))`, l.lang)
			if err != nil {
				t.Fatalf("compile query: %v", err)
			}
			matches := q.Execute(tree)
			if len(matches) != 2 {
				t.Fatalf("query match count: got %d, want 2", len(matches))
			}
			if got := string(src[matches[0].Captures[0].Node.StartByte():matches[0].Captures[0].Node.EndByte()]); got != "as" {
				t.Fatalf("match[0].name = %q, want %q", got, "as")
			}
			if got := string(src[matches[1].Captures[0].Node.StartByte():matches[1].Captures[0].Node.EndByte()]); got != "satisfies" {
				t.Fatalf("match[1].name = %q, want %q", got, "satisfies")
			}
		})
	}
}
