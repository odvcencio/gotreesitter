package main

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestGenerateSinglePattern(t *testing.T) {
	query := `(function_declaration
  name: (identifier) @name
  parameters: (parameter_list) @params
  body: (block) @body)`

	code, err := Generate(query, "GoFunctions", "queries", "go")
	if err != nil {
		t.Fatal(err)
	}

	// Should have a struct with Name, Params, Body fields.
	if !strings.Contains(code, "type FunctionDeclarationMatch struct") {
		t.Error("expected FunctionDeclarationMatch struct")
	}
	if !strings.Contains(code, "Name *gotreesitter.Node") {
		t.Error("expected Name field")
	}
	if !strings.Contains(code, "Params *gotreesitter.Node") {
		t.Error("expected Params field")
	}
	if !strings.Contains(code, "Body *gotreesitter.Node") {
		t.Error("expected Body field")
	}

	// Should have constructor.
	if !strings.Contains(code, "func NewGoFunctionsQuery(lang *gotreesitter.Language)") {
		t.Error("expected NewGoFunctionsQuery constructor")
	}

	// Should have Exec method.
	if !strings.Contains(code, "func (q *GoFunctionsQuery) Exec(") {
		t.Error("expected Exec method")
	}

	// Single-pattern should have direct Next() returning typed struct.
	if !strings.Contains(code, "func (c *GoFunctionsQueryCursor) Next() (FunctionDeclarationMatch, bool)") {
		t.Error("expected typed Next() method")
	}
}

func TestGenerateMultiPattern(t *testing.T) {
	query := `(function_declaration name: (identifier) @name)
(method_declaration name: (field_identifier) @name)`

	code, err := Generate(query, "Declarations", "queries", "go")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(code, "type FunctionDeclarationMatch struct") {
		t.Error("expected FunctionDeclarationMatch struct")
	}
	if !strings.Contains(code, "type MethodDeclarationMatch struct") {
		t.Error("expected MethodDeclarationMatch struct")
	}

	// Multi-pattern should use raw match + MatchPatternN helpers.
	if !strings.Contains(code, "func MatchPattern0(") {
		t.Error("expected MatchPattern0 function")
	}
	if !strings.Contains(code, "func MatchPattern1(") {
		t.Error("expected MatchPattern1 function")
	}
}

func TestGenerateDottedCaptureNames(t *testing.T) {
	query := `(call_expression function: (identifier) @function.name arguments: (argument_list) @function.args)`

	code, err := Generate(query, "Calls", "queries", "go")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(code, "FunctionName *gotreesitter.Node") {
		t.Error("expected FunctionName field (dotted capture → PascalCase)")
	}
	if !strings.Contains(code, "FunctionArgs *gotreesitter.Node") {
		t.Error("expected FunctionArgs field")
	}
}

func TestGeneratePredicatesPreserved(t *testing.T) {
	query := `((identifier) @name (#eq? @name "main"))`

	code, err := Generate(query, "MainIdent", "queries", "go")
	if err != nil {
		t.Fatal(err)
	}

	// The query source should be in the generated code (for compilation).
	if !strings.Contains(code, `#eq? @name "main"`) {
		t.Error("expected predicate preserved in query source")
	}
}

func TestGenerateEmptyQuery(t *testing.T) {
	_, err := Generate("", "Empty", "queries", "go")
	if err == nil {
		t.Fatal("expected error for empty query")
	}
}

func TestGenerateCommentOnlyQuery(t *testing.T) {
	_, err := Generate("; just a comment\n; another\n", "Comment", "queries", "go")
	if err == nil {
		t.Fatal("expected error for comment-only query")
	}
}

func TestCaptureToFieldName(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"name", "Name"},
		{"function.name", "FunctionName"},
		{"injection.content", "InjectionContent"},
		{"a.b.c", "ABC"},
		{"snake_case", "SnakeCase"},
		{"kebab-case", "KebabCase"},
	}
	for _, tt := range tests {
		got := captureToFieldName(tt.input)
		if got != tt.want {
			t.Errorf("captureToFieldName(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestToPascalCase(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"go_functions", "GoFunctions"},
		{"my-query", "MyQuery"},
		{"simple", "Simple"},
		{"a_b_c", "ABC"},
	}
	for _, tt := range tests {
		got := toPascalCase(tt.input)
		if got != tt.want {
			t.Errorf("toPascalCase(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestGeneratePackageDecl(t *testing.T) {
	query := `(identifier) @name`

	code, err := Generate(query, "Test", "mypackage", "go")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(code, "package mypackage") {
		t.Error("expected correct package declaration")
	}
}

func TestGenerateDoNotEditHeader(t *testing.T) {
	query := `(identifier) @name`

	code, err := Generate(query, "Test", "queries", "go")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(code, "DO NOT EDIT") {
		t.Error("expected DO NOT EDIT header")
	}
}

func TestGoStringLiteralQuotedFallbackEscapesCarriageReturn(t *testing.T) {
	input := "line1`\r\nline2\t\\\""
	lit := goStringLiteral(input)
	if !strings.HasPrefix(lit, "\"") || !strings.HasSuffix(lit, "\"") {
		t.Fatalf("expected quoted-string fallback, got %q", lit)
	}
	if !strings.Contains(lit, `\r`) {
		t.Fatalf("expected carriage return escape in literal, got %q", lit)
	}
	got, err := strconv.Unquote(lit)
	if err != nil {
		t.Fatalf("Unquote(%q): %v", lit, err)
	}
	if got != input {
		t.Fatalf("roundtrip mismatch: got %q, want %q", got, input)
	}
}

func TestGenerateDuplicateRootType(t *testing.T) {
	query := `(function_declaration name: (identifier) @name)
(function_declaration body: (block) @body)`

	code, err := Generate(query, "Funcs", "queries", "go")
	if err != nil {
		t.Fatal(err)
	}

	// Both patterns have root type function_declaration.
	// The second should get a disambiguated name.
	if strings.Count(code, "type FunctionDeclarationMatch struct") > 1 {
		t.Error("duplicate FunctionDeclarationMatch struct names")
	}
	// First pattern should still be FunctionDeclarationMatch.
	if !strings.Contains(code, "FunctionDeclarationMatch") {
		t.Error("expected FunctionDeclarationMatch for first pattern")
	}
}

func TestGenerateQuantifierReset(t *testing.T) {
	// @params is after +, so should be multiple.
	// @body is a sibling AFTER the quantified group, should NOT be multiple.
	query := `(function_declaration
  (parameter_list (parameter)+ @params)
  body: (block) @body)`

	code, err := Generate(query, "Funcs", "queries", "go")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(code, "Params []*gotreesitter.Node") {
		t.Error("expected Params to be []*Node (multiple)")
	}
	if !strings.Contains(code, "Body *gotreesitter.Node") {
		t.Errorf("expected Body to be *Node (singular), got multiple")
	}
}

func TestExtractPatterns(t *testing.T) {
	one := func(name string) CaptureInfo { return CaptureInfo{Name: name} }
	many := func(name string) CaptureInfo { return CaptureInfo{Name: name, IsMultiple: true} }
	for _, tc := range []struct {
		query    string
		root     string
		captures []CaptureInfo
	}{
		{`(identifier) @a.b-c_d`, "identifier", []CaptureInfo{one("a.b-c_d")}},
		{`((identifier) @tête)`, "", []CaptureInfo{one("tête")}},
		{"(identifier) ; c\n@a", "identifier", []CaptureInfo{one("a")}},
		{`(identifier) @_`, "identifier", nil},
		{`(call_expression !type_arguments function: (identifier) @fn)`, "call_expression", []CaptureInfo{one("fn")}},
		{`((string_content) @content (#set! injection.language "javascript"))`, "", []CaptureInfo{one("content")}},
		{`(call_expression function: (identifier) @fn (#eq? @fn "foo)") arguments: (argument_list) @args)`, "call_expression", []CaptureInfo{one("fn"), one("args")}},
		{`( expression/identifier) @e`, "expression", []CaptureInfo{one("e")}},
		{`"return"? @kw`, "string_literal", []CaptureInfo{one("kw")}},
		{`_* @n`, "_", []CaptureInfo{many("n")}},
		{`(_) @n`, "_", []CaptureInfo{one("n")}},
		{`name: (identifier)* @n`, "identifier", []CaptureInfo{many("n")}},
		{`(comment)+ @c`, "comment", []CaptureInfo{many("c")}},
		{`[(identifier) (number)]* @x`, "", []CaptureInfo{many("x")}},
		{`[(identifier) @x (number) @x]`, "", []CaptureInfo{one("x")}},
		{`(list ((item) @item ",")* (item) @last)`, "list", []CaptureInfo{many("item"), one("last")}},
		{`(pair (item) @item (item) @item)`, "pair", []CaptureInfo{many("item")}},
	} {
		want := []PatternInfo{{RootNodeType: tc.root, Captures: tc.captures}}
		if got, err := extractPatterns(tc.query); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("extractPatterns(%s) = %+v, %v; want %+v", tc.query, got, err, want)
		}
	}
}

func TestExtractPatternsErrors(t *testing.T) {
	for query, want := range map[string]string{
		`(function_declaration # @name)`:     "syntax error at line 1, column 23: # @name)",
		`(identifier) @a,`:                   "syntax error at line 1, column 16: ,",
		"(identifier)\n(identifier) @a/b":    "syntax error at line 2, column 16: /b",
		`(identifier) @`:                     "unexpected end at line 1, column 15",
		`(identifier) @@a`:                   "syntax error at line 1, column 15: @a",
		`(identifier) @a (#eq? @a "x")`:      "#eq? must be inside the parentheses of its pattern",
		`(variable name: identifier @n)`:     "syntax error at line 1, column 17: identifier @n)",
		`((identifier) @a (#eq? @b "x"))`:    "undefined capture @b",
		`(function_declaration name: (name)`: "unexpected end at line 1, column 35",
	} {
		if _, err := extractPatterns(query); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("extractPatterns(%s): %v; want %q", query, err, want)
		}
	}
}

func TestGenerateDuplicateFieldNameIsError(t *testing.T) {
	cases := []struct {
		query string
		want  []string
	}{
		{`(identifier) @a.b @a_b`, []string{`"a.b"`, `"a_b"`, "AB"}},
		{`(identifier) @aB @a_b`, []string{`"aB"`, `"a_b"`, "AB"}},
	}
	for _, tc := range cases {
		code, err := Generate(tc.query, "Calls", "queries", "go")
		if err == nil {
			t.Fatalf("Generate(%q) succeeded, want duplicate-field error; code:\n%s", tc.query, code)
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("Generate(%q) error = %v, want it to name %s", tc.query, err, want)
			}
		}
	}
	// The same capture repeated is deduplicated, not a collision.
	if _, err := Generate(`(identifier) @a @a`, "Calls", "queries", "go"); err != nil {
		t.Errorf("Generate with repeated same capture: %v", err)
	}
}
