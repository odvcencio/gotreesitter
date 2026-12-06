package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammargen"
)

func buildCustomGrammarBlob(t *testing.T) string {
	t.Helper()

	g := grammargen.NewGrammar("tsquery_custom_test_conf")
	g.Define("document", grammargen.Repeat(grammargen.Sym("entry")))
	g.Define("entry", grammargen.Seq(
		grammargen.Field("key", grammargen.Sym("identifier")),
		grammargen.Str("="),
		grammargen.Field("value", grammargen.Choice(
			grammargen.Sym("number"),
			grammargen.Sym("string"),
		)),
	))
	g.Define("identifier", grammargen.Pat(`[A-Za-z_][A-Za-z0-9_]*`))
	g.Define("number", grammargen.Pat(`[0-9]+`))
	g.Define("string", grammargen.Pat(`"[^"]*"`))
	g.SetExtras(grammargen.Pat(`\s`))

	blob, err := grammargen.Generate(g)
	if err != nil {
		t.Fatalf("generate custom grammar blob: %v", err)
	}
	blobPath := filepath.Join(t.TempDir(), "custom_conf.bin")
	if err := os.WriteFile(blobPath, blob, 0o644); err != nil {
		t.Fatalf("write custom grammar blob: %v", err)
	}
	return blobPath
}

func TestValidateQuery(t *testing.T) {
	tests := []struct {
		name  string
		query string
		lang  string
		want  string // substring of the error; empty means no error
	}{
		{"valid", "(function_declaration name: (identifier) @name body: (block) @body)", "go", ""},
		{"unknown node", "(no_such_node) @x", "go", "unknown node type"},
		{"unknown field", "(function_declaration nofield: (identifier) @n)", "go", "unknown field name"},
		{"unknown language", "(identifier) @x", "no_such_language", "unknown language"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateQuery(tt.query, tt.lang)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestValidateQueryWithBlob(t *testing.T) {
	customBlob := buildCustomGrammarBlob(t)
	corruptBlob := filepath.Join(t.TempDir(), "corrupt.bin")
	if err := os.WriteFile(corruptBlob, []byte("not a valid grammar blob"), 0o644); err != nil {
		t.Fatalf("write corrupt blob: %v", err)
	}
	missingBlob := filepath.Join(t.TempDir(), "missing.bin")
	pythonBlob := filepath.Join("..", "..", "grammars", "grammar_blobs", "python.bin")

	tests := []struct {
		name     string
		query    string
		blobPath string
		want     string
	}{
		{
			name:     "valid custom blob",
			query:    "(entry key: (identifier) @key value: (number) @val)",
			blobPath: customBlob,
		},
		{
			name:     "unknown node in custom blob",
			query:    "(no_such_node) @x",
			blobPath: customBlob,
			want:     "unknown node type",
		},
		{
			name:     "unknown field in custom blob",
			query:    "(entry bad_field: (identifier) @k)",
			blobPath: customBlob,
			want:     "unknown field name",
		},
		{
			name:     "shipped blob with external scanner",
			query:    "(function_definition name: (identifier) @name)",
			blobPath: pythonBlob,
		},
		{
			name:     "missing blob file",
			query:    "(entry) @e",
			blobPath: missingBlob,
			want:     "read grammar blob",
		},
		{
			name:     "corrupt blob file",
			query:    "(entry) @e",
			blobPath: corruptBlob,
			want:     "load grammar blob",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateQueryWithBlob(tt.query, tt.blobPath)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestRunCLI(t *testing.T) {
	customBlob := buildCustomGrammarBlob(t)

	writeQuery := func(t *testing.T, name, content string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write query %s: %v", name, err)
		}
		return p
	}

	assertValidGoFile := func(t *testing.T, path string, wantSnippets ...string) {
		t.Helper()
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read generated file %s: %v", path, err)
		}
		fset := token.NewFileSet()
		if _, err := parser.ParseFile(fset, path, src, parser.AllErrors); err != nil {
			t.Fatalf("generated Go file %s failed to parse: %v\n%s", path, err, src)
		}
		text := string(src)
		for _, want := range wantSnippets {
			if !strings.Contains(text, want) {
				t.Errorf("generated file missing %q:\n%s", want, text)
			}
		}
	}

	t.Run("lang registry success", func(t *testing.T) {
		in := writeQuery(t, "go_funcs.scm", "(function_declaration name: (identifier) @name)")
		out := filepath.Join(t.TempDir(), "go_funcs_query.go")
		var stderr bytes.Buffer
		code := run([]string{"-input", in, "-lang", "go", "-output", out, "-package", "queries"}, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
		}
		assertValidGoFile(t, out,
			"package queries",
			"type FunctionDeclarationMatch struct",
			"func NewGoFuncsQuery(lang *gotreesitter.Language)",
		)
	})

	t.Run("blob success", func(t *testing.T) {
		in := writeQuery(t, "custom_entries.scm", "(entry key: (identifier) @key value: (string) @val)")
		out := filepath.Join(t.TempDir(), "custom_entries_query.go")
		var stderr bytes.Buffer
		code := run([]string{"-input", in, "-blob", customBlob, "-output", out, "-package", "confq"}, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
		}
		assertValidGoFile(t, out,
			"package confq",
			"type EntryMatch struct",
			"Key *gotreesitter.Node",
			"Val *gotreesitter.Node",
			"func NewCustomEntriesQuery(lang *gotreesitter.Language)",
		)
	})

	t.Run("blob rejects invalid query without writing output", func(t *testing.T) {
		in := writeQuery(t, "bad.scm", "(nonexistent_rule) @x")
		out := filepath.Join(t.TempDir(), "bad_query.go")
		var stderr bytes.Buffer
		code := run([]string{"-input", in, "-blob", customBlob, "-output", out, "-package", "confq"}, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr:\n%s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "unknown node type") {
			t.Errorf("stderr = %q, want substring %q", stderr.String(), "unknown node type")
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("expected output file %s not to be created", out)
		}
	})

	t.Run("no-validate success", func(t *testing.T) {
		in := writeQuery(t, "dsl_rules.scm", "(custom_section title: (heading) @title (item)+ @items)")
		out := filepath.Join(t.TempDir(), "dsl_rules_query.go")
		var stderr bytes.Buffer
		code := run([]string{"-input", in, "-no-validate", "-output", out, "-package", "dslq"}, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
		}
		assertValidGoFile(t, out,
			"package dslq",
			"type CustomSectionMatch struct",
			"Title *gotreesitter.Node",
			"Items []*gotreesitter.Node",
			"func NewDslRulesQuery(lang *gotreesitter.Language)",
		)
	})

	t.Run("no-validate still rejects malformed query", func(t *testing.T) {
		in := writeQuery(t, "broken.scm", "(unclosed_pattern @x")
		out := filepath.Join(t.TempDir(), "broken_query.go")
		var stderr bytes.Buffer
		code := run([]string{"-input", in, "-no-validate", "-output", out, "-package", "dslq"}, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr:\n%s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "error generating code") {
			t.Errorf("stderr = %q, want substring %q", stderr.String(), "error generating code")
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("expected output file %s not to be created", out)
		}
	})

	t.Run("missing validation mode fails with usage", func(t *testing.T) {
		in := writeQuery(t, "q.scm", "(identifier) @x")
		out := filepath.Join(t.TempDir(), "q.go")
		var stderr bytes.Buffer
		code := run([]string{"-input", in, "-output", out, "-package", "q"}, &stderr)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr:\n%s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "usage: tsquery") {
			t.Errorf("stderr = %q, want usage message", stderr.String())
		}
	})

	t.Run("mutually exclusive validation flags", func(t *testing.T) {
		in := writeQuery(t, "q.scm", "(identifier) @x")
		out := filepath.Join(t.TempDir(), "q.go")

		combos := []struct {
			name string
			args []string
		}{
			{"lang and blob", []string{"-input", in, "-lang", "go", "-blob", customBlob, "-output", out, "-package", "q"}},
			{"lang and no-validate", []string{"-input", in, "-lang", "go", "-no-validate", "-output", out, "-package", "q"}},
			{"blob and no-validate", []string{"-input", in, "-blob", customBlob, "-no-validate", "-output", out, "-package", "q"}},
			{"all three", []string{"-input", in, "-lang", "go", "-blob", customBlob, "-no-validate", "-output", out, "-package", "q"}},
		}
		for _, tc := range combos {
			t.Run(tc.name, func(t *testing.T) {
				var stderr bytes.Buffer
				code := run(tc.args, &stderr)
				if code != 2 {
					t.Fatalf("exit code = %d, want 2; stderr:\n%s", code, stderr.String())
				}
				if !strings.Contains(stderr.String(), "specify only one of -lang, -blob, or -no-validate") {
					t.Errorf("stderr = %q, want conflict message", stderr.String())
				}
			})
		}
	})

	t.Run("unexpected positional argument fails with usage", func(t *testing.T) {
		in := writeQuery(t, "q.scm", "(identifier) @x")
		out := filepath.Join(t.TempDir(), "q.go")
		var stderr bytes.Buffer
		code := run([]string{"-input", in, "-no-validate", "-output", out, "-package", "q", "extra"}, &stderr)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr:\n%s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "unexpected positional argument") {
			t.Errorf("stderr = %q, want unexpected positional argument message", stderr.String())
		}
	})

	t.Run("help exits zero", func(t *testing.T) {
		var stderr bytes.Buffer
		code := run([]string{"-help"}, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
		}
		for _, flagName := range []string{"-lang", "-blob", "-no-validate"} {
			if !strings.Contains(stderr.String(), flagName) {
				t.Errorf("help output missing %q:\n%s", flagName, stderr.String())
			}
		}
	})
}
