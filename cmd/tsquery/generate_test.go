package main

import (
	"strconv"
	"strings"
	"testing"
	"time"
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
	query := `(identifier) @name (#eq? @name "main")`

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

func TestExtractPatternsWithPredicates(t *testing.T) {
	query := `(string_content) @injection.content (#set! injection.language "javascript")`

	patterns, err := extractPatterns(query)
	if err != nil {
		t.Fatal(err)
	}

	if len(patterns) != 1 {
		t.Fatalf("expected 1 pattern, got %d", len(patterns))
	}

	p := patterns[0]
	if p.RootNodeType != "string_content" {
		t.Errorf("RootNodeType = %q, want %q", p.RootNodeType, "string_content")
	}

	// The capture @injection.content should be present.
	found := false
	for _, c := range p.Captures {
		if c.Name == "injection.content" {
			found = true
		}
	}
	if !found {
		t.Error("expected @injection.content capture")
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

func TestGeneratePredicateWithParenInString(t *testing.T) {
	// Inline predicate (depth > 0) with ')' inside a string literal.
	// This exercises the '#' handler inside parsePattern, not skipPredicates.
	query := `(call_expression function: (identifier) @fn (#eq? @fn "foo)") arguments: (argument_list) @args)`

	patterns, err := extractPatterns(query)
	if err != nil {
		t.Fatal(err)
	}

	if len(patterns) != 1 {
		t.Fatalf("expected 1 pattern, got %d", len(patterns))
	}
	if patterns[0].RootNodeType != "call_expression" {
		t.Errorf("RootNodeType = %q, want %q", patterns[0].RootNodeType, "call_expression")
	}
	// Should have both captures.
	if len(patterns[0].Captures) < 2 {
		t.Errorf("expected at least 2 captures, got %d", len(patterns[0].Captures))
	}
}

func TestExtractPatternsAnonymousCapture(t *testing.T) {
	query := `(identifier) @_`

	patterns, err := extractPatterns(query)
	if err != nil {
		t.Fatal(err)
	}

	if len(patterns) != 1 {
		t.Fatalf("expected 1 pattern, got %d", len(patterns))
	}

	// @_ should be skipped.
	if len(patterns[0].Captures) != 0 {
		t.Errorf("expected 0 captures (skip @_), got %d", len(patterns[0].Captures))
	}
}

func TestGenerate_NegatedFieldDoesNotHang(t *testing.T) {
	query := `(call_expression !type_arguments function: (identifier) @fn)`
	type result struct {
		code string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := Generate(query, "Calls", "queries", "go")
		done <- result{code: code, err: err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Generate error: %v", r.err)
		}
		if !strings.Contains(r.code, "Fn") {
			t.Errorf("expected generated code to contain Fn, got:\n%s", r.code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Generate did not return within 5s on negated-field query")
	}
}

func TestGenerate_NonASCIICaptureName(t *testing.T) {
	query := `((identifier) @tête)`
	type result struct {
		code string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := Generate(query, "Calls", "queries", "go")
		done <- result{code: code, err: err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			// Acceptable alternative: an error naming the capture,
			// with no generated code. Never a truncated "t".
			if r.code != "" {
				t.Errorf("expected no generated code on error, got:\n%s", r.code)
			}
			if !strings.Contains(r.err.Error(), "tête") {
				t.Errorf("expected error naming capture tête, got: %v", r.err)
			}
			return
		}
		if strings.Contains(r.code, `case "t":`) {
			t.Errorf("capture name was truncated to \"t\", got:\n%s", r.code)
		}
		if !strings.Contains(r.code, `case "tête":`) {
			t.Errorf("expected generated code to contain complete capture name tête, got:\n%s", r.code)
		}
		if !strings.Contains(r.code, "Tête *gotreesitter.Node") {
			t.Errorf("expected generated code to contain valid field Tête, got:\n%s", r.code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Generate did not return within 5s on non-ASCII capture query")
	}
}

func TestGenerate_UnexpectedCharacterIsError(t *testing.T) {
	queries := []string{
		`(function_declaration # @name)`,
		`(function_declaration $ @name)`,
		// Stray characters at the top level, outside any pattern.
		`(identifier) @a,`,
		`(identifier) @a $`,
	}
	for _, query := range queries {
		func(query string) {
			type result struct {
				code string
				err  error
			}
			done := make(chan result, 1)
			go func() {
				code, err := Generate(query, "Funcs", "queries", "go")
				done <- result{code: code, err: err}
			}()
			select {
			case r := <-done:
				if r.err == nil {
					t.Fatalf("expected error for stray character in %q, got code:\n%s", query, r.code)
				}
				if !strings.Contains(r.err.Error(), "unexpected character") {
					t.Errorf("expected unexpected-character error for %q, got: %v", query, r.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("Generate did not return within 5s on stray-character query %q", query)
			}
		}(query)
	}
}

// TestGenerateCaptureNamesMatchEngineReader states, for each input, the
// capture names the Go engine's query compiler reads (readIdentifier,
// internal/engine/query_compile_helpers.go:31-45: byte by byte, each byte
// a Latin-1 rune, accepting letters, digits, '_', '.', '-' and '/'), or
// that the engine rejects the query, and asserts tsquery reads the same
// capture names and never silently truncates a name.
func TestGenerateCaptureNamesMatchEngineReader(t *testing.T) {
	cases := []struct {
		name               string
		query              string
		engineCaptures     []string
		engineErr          bool
		wantGenErrContains string
		wantCodeContains   string
	}{
		{
			name:               "slash in trailing capture",
			query:              `(identifier) @a/b`,
			engineCaptures:     []string{"a/b"},
			wantGenErrContains: `"a/b"`,
		},
		{
			name:               "slash in inner capture",
			query:              `((identifier) @a/b)`,
			engineCaptures:     []string{"a/b"},
			wantGenErrContains: `"a/b"`,
		},
		{
			name:             "non-ASCII letter trailing capture",
			query:            `(identifier) @tête`,
			engineCaptures:   []string{"tête"},
			wantCodeContains: `case "tête":`,
		},
		{
			name:             "non-ASCII letter inner capture",
			query:            `((identifier) @tête)`,
			engineCaptures:   []string{"tête"},
			wantCodeContains: "Tête *gotreesitter.Node",
		},
		{
			name:               "comma after trailing capture is an engine error",
			query:              `(identifier) @a,`,
			engineErr:          true,
			wantGenErrContains: "unexpected character",
			wantCodeContains:   "",
		},
		{
			name:               "capital non-ASCII name is an engine error",
			query:              `((identifier) @Über)`,
			engineErr:          true,
			wantGenErrContains: "unexpected character",
		},
		{
			name:               "lowercase non-ASCII name is an engine error",
			query:              `(identifier) @über`,
			engineErr:          true,
			wantGenErrContains: "unexpected character",
		},
		{
			name:               "invalid UTF-8 byte is a Latin-1 letter to the engine",
			query:              "(identifier) @t\xffx",
			engineCaptures:     []string{"t\xffx"},
			wantGenErrContains: "cannot be converted",
		},
		{
			name:             "dotted dashed underscored capture",
			query:            `(identifier) @a.b-c_d`,
			engineCaptures:   []string{"a.b-c_d"},
			wantCodeContains: `case "a.b-c_d":`,
		},
		{
			name:             "top-level field shorthand with bare identifier",
			query:            `name: identifier @n`,
			engineCaptures:   []string{"n"},
			wantCodeContains: `case "n":`,
		},
		{
			name:             "capture after top-level plus quantifier is multiple",
			query:            `(comment)+ @c`,
			engineCaptures:   []string{"c"},
			wantCodeContains: "C []*gotreesitter.Node",
		},
		{
			name:             "capture after top-level star quantifier is multiple",
			query:            `[(identifier) (number)]* @x`,
			engineCaptures:   []string{"x"},
			wantCodeContains: "X []*gotreesitter.Node",
		},
		{
			name:             "capture after top-level optional quantifier is singular",
			query:            `"return"? @kw`,
			engineCaptures:   []string{"kw"},
			wantCodeContains: "Kw *gotreesitter.Node",
		},
		{
			name:             "capture after quantified bare wildcard is multiple",
			query:            `_* @n`,
			engineCaptures:   []string{"n"},
			wantCodeContains: "N []*gotreesitter.Node",
		},
		{
			name:             "capture after quantified field shorthand element is multiple",
			query:            `name: (identifier)* @n`,
			engineCaptures:   []string{"n"},
			wantCodeContains: "N []*gotreesitter.Node",
		},
		{
			name:             "capture after a comment following the pattern",
			query:            "(identifier) ; c\n@a",
			engineCaptures:   []string{"a"},
			wantCodeContains: "A *gotreesitter.Node",
		},
		{
			name:               "form feed is not whitespace",
			query:              "\f(identifier) @a",
			engineErr:          true,
			wantGenErrContains: "unexpected character",
		},
		{
			name:               "vertical tab is not whitespace",
			query:              "(identifier)\v@a",
			engineErr:          true,
			wantGenErrContains: "unexpected character",
		},
		{
			name:               "no-break space is not whitespace",
			query:              "(identifier)\u00a0@a",
			engineErr:          true,
			wantGenErrContains: "unexpected character",
		},
		{
			name:               "non-ASCII field name start is an engine error",
			query:              `é: (identifier) @n`,
			engineErr:          true,
			wantGenErrContains: "unexpected character",
		},
		{
			name:               "empty trailing capture name is an engine error",
			query:              `(identifier) @`,
			engineErr:          true,
			wantGenErrContains: "expected capture name",
		},
		{
			name:               "double at-sign is an empty capture name",
			query:              `(identifier) @@a`,
			engineErr:          true,
			wantGenErrContains: "expected capture name",
		},
		{
			name:               "empty inner capture name is an engine error",
			query:              `((identifier) @)`,
			engineErr:          true,
			wantGenErrContains: "expected capture name",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			patterns, err := extractPatterns(tc.query)
			if tc.engineErr {
				if err == nil {
					t.Fatalf("extractPatterns(%q) succeeded, want the engine's error", tc.query)
				}
			} else {
				if err != nil {
					t.Fatalf("extractPatterns(%q): %v", tc.query, err)
				}
				if len(patterns) != 1 {
					t.Fatalf("extractPatterns(%q) returned %d patterns, want 1", tc.query, len(patterns))
				}
				var got []string
				for _, c := range patterns[0].Captures {
					got = append(got, c.Name)
				}
				if len(got) != len(tc.engineCaptures) {
					t.Fatalf("captures = %q, want the engine's %q", got, tc.engineCaptures)
				}
				for i := range got {
					if got[i] != tc.engineCaptures[i] {
						t.Errorf("capture %d = %q, want the engine's %q", i, got[i], tc.engineCaptures[i])
					}
				}
			}
			code, genErr := Generate(tc.query, "Calls", "queries", "go")
			if tc.wantGenErrContains != "" {
				if genErr == nil {
					t.Fatalf("Generate(%q) succeeded, want error containing %q; code:\n%s", tc.query, tc.wantGenErrContains, code)
				}
				if !strings.Contains(genErr.Error(), tc.wantGenErrContains) {
					t.Errorf("Generate(%q) error = %v, want it to contain %q", tc.query, genErr, tc.wantGenErrContains)
				}
				return
			}
			if genErr != nil {
				t.Fatalf("Generate(%q): %v", tc.query, genErr)
			}
			if tc.wantCodeContains != "" && !strings.Contains(code, tc.wantCodeContains) {
				t.Errorf("generated code does not contain %q:\n%s", tc.wantCodeContains, code)
			}
		})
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
