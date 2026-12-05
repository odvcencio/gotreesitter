package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goSrc = "package main\n\nfunc add(a, b int) int { return a + b }\n\nfunc main() { _ = add(1, 2) }\n"

// runCLI runs the CLI in process and returns its exit code and output.
func runCLI(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	c := &cli{strings.NewReader(stdin), &out, &errb}
	return c.run(args), out.String(), errb.String()
}

func writeFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"bogus"},
		{"parse"},
		{"parse", "-l", "nosuchlang", "-"},
		{"parse", "no/such/file.go"},
		{"parse", "-badflag"},
		{"query", "x.go"},
		{"test"},
	} {
		if code, _, _ := runCLI(t, "", args...); code != 2 {
			t.Errorf("run(%v) = %d, want 2", args, code)
		}
	}
	if code, out, _ := runCLI(t, "", "help"); code != 0 || !strings.Contains(out, "usage:") {
		t.Errorf("help = %d %q", code, out)
	}
}

func TestParse(t *testing.T) {
	code, out, _ := runCLI(t, "", "parse", writeFile(t, "a.go", goSrc))
	if code != 0 || !strings.Contains(out, "(source_file") || !strings.Contains(out, "function_declaration") {
		t.Fatalf("parse go = %d %q", code, out)
	}
	code, out, _ = runCLI(t, `{"a": [1, 2]}`, "parse", "-l", "json", "-")
	if code != 0 || !strings.Contains(out, "(document") {
		t.Fatalf("parse stdin json = %d %q", code, out)
	}
	code, out, _ = runCLI(t, "", "parse", "-json", writeFile(t, "a.go", goSrc))
	var got struct {
		Language string
		HasError bool `json:"has_error"`
		Sexp     string
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 || got.Language != "go" || got.HasError || got.Sexp == "" {
		t.Fatalf("parse -json = %d %q (%v)", code, out, err)
	}
}

func TestParseSyntaxErrorExitsOne(t *testing.T) {
	code, _, errOut := runCLI(t, "", "parse", writeFile(t, "bad.go", "package main\n\nfunc ( {{{\n"))
	if code != 1 || !strings.Contains(errOut, "syntax error") {
		t.Fatalf("parse invalid = %d, stderr %q; want 1 and a syntax error", code, errOut)
	}
}

func TestQuery(t *testing.T) {
	f := writeFile(t, "a.go", goSrc)
	code, out, _ := runCLI(t, "", "query", "-q", "(function_declaration name: (identifier) @name)", f)
	if code != 0 || !strings.Contains(out, "@name") || !strings.Contains(out, "add") || !strings.Contains(out, "main") {
		t.Fatalf("query = %d %q", code, out)
	}
	if code, _, _ = runCLI(t, "", "query", "-q", "(nosuchnode) @x", f); code != 2 {
		t.Fatalf("bad query = %d, want 2", code)
	}
	code, out, _ = runCLI(t, "", "query", "-json", "-q", "(function_declaration) @fn", f)
	var matches []struct{ Captures []struct{ Name string } }
	if err := json.Unmarshal([]byte(out), &matches); err != nil || code != 0 || len(matches) != 2 {
		t.Fatalf("query -json = %d %q (%v)", code, out, err)
	}
}

func TestQueryEarlyParseStop(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	source := strings.Repeat("value = 1\n", 1024)
	code, stdout, stderr := runCLI(t, source, "query", "-json", "-l", "python", "-q", "(identifier) @name", "-")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "parse stopped early (memory_budget)") {
		t.Fatalf("query with 1 MiB budget = %d, stdout %q, stderr %q; want exit 1 and a memory-budget diagnostic", code, stdout, stderr)
	}
}

func TestQueryBatchMatchesSingleDocuments(t *testing.T) {
	pattern := "(function_declaration name: (identifier) @name)"
	sources := []string{goSrc, "package main\n// café\nfunc later() {}\n", "package main\n"}
	var input strings.Builder
	for _, source := range sources {
		encoded, err := json.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		input.Write(encoded)
		input.WriteByte('\n')
	}
	code, out, errOut := runCLI(t, input.String(), "query", "-batch", "-l", "go", "-q", pattern)
	if code != 0 || errOut != "" {
		t.Fatalf("batch = %d, stderr %q", code, errOut)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != len(sources) {
		t.Fatalf("batch returned %d results for %d documents", len(lines), len(sources))
	}
	for i, source := range sources {
		code, single, errOut := runCLI(t, source, "query", "-json", "-l", "go", "-q", pattern, "-")
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(single)); err != nil || code != 0 || compact.String() != lines[i] {
			t.Fatalf("document %d differs from single query: %s (exit %d, stderr %q, compact error %v)", i+1, lines[i], code, errOut, err)
		}
	}
}

func TestQueryBatchStopsOnIncompleteDocument(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	first, _ := json.Marshal("first = 1\n")
	large, _ := json.Marshal(strings.Repeat("value = 1\n", 1024))
	input := string(first) + "\n" + string(large) + "\n" + string(first) + "\n"
	code, out, errOut := runCLI(t, input, "query", "-batch", "-l", "python", "-q", "(identifier) @name")
	if code != 1 || strings.Count(out, "\n") != 1 || !strings.Contains(out, "first") ||
		!strings.Contains(errOut, "document 2: parse stopped early (memory_budget)") {
		t.Fatalf("batch = %d, stdout %q, stderr %q; want only the first document's results", code, out, errOut)
	}
}

func TestQueryBatchProtocolV1(t *testing.T) {
	args := []string{"query", "-batch", "-batch-version", "1", "-l", "kotlin", "-q",
		"(function_declaration (simple_identifier) @name)"}
	first := `"// café\nfun answer() = 42\n"`
	firstResult := `[{"pattern":0,"captures":[{"name":"name","type":"simple_identifier","start":"2:5","end":"2:11","start_byte":13,"end_byte":19,"text":"answer"}]}]` + "\n"
	lastResult := `[{"pattern":0,"captures":[{"name":"name","type":"simple_identifier","start":"1:5","end":"1:10","start_byte":4,"end_byte":9,"text":"omega"}]}]` + "\n"
	input := first + "\n" + `""` + "\n" + `"fun omega() = 42"`
	code, out, errOut := runCLI(t, input, args...)
	if code != 0 || errOut != "" || out != firstResult+"null\n"+lastResult {
		t.Fatalf("batch v1 = %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, out, errOut := runCLI(t, "", args...); code != 0 || out != "" || errOut != "" {
		t.Fatalf("empty batch = %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, request := range []string{`null`, `{"source":"value"}`, `"unterminated`} {
		code, out, errOut := runCLI(t, first+"\n"+request, args...)
		if code != 2 || out != firstResult || !strings.Contains(errOut, "document 2:") {
			t.Fatalf("malformed request %q = %d, stdout %q, stderr %q", request, code, out, errOut)
		}
	}
	args[3] = "2"
	if code, out, errOut := runCLI(t, first, args...); code != 2 || out != "" ||
		!strings.Contains(errOut, "unsupported batch protocol version 2") {
		t.Fatalf("unsupported version = %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestCommandsRejectEarlyParseStop(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	source := strings.Repeat("value = 1\n", 1024)
	file := writeFile(t, "subject.py", source)
	for _, args := range [][]string{
		{"highlight", "-json", file},
		{"tags", "-json", file},
		{"outline", "-json", file},
		{"grep", "value = 1", file},
		{"grep", "-r", "value = 2", "value = 1", file},
		{"grep", "-w", "-r", "value = 2", "value = 1", file},
	} {
		code, out, errOut := runCLI(t, "", args...)
		if code != 1 || out != "" || !strings.Contains(errOut, "parse stopped") ||
			!strings.Contains(errOut, "memory_budget") {
			t.Errorf("%v = exit %d, %d stdout bytes, stderr %q; want exit 1 and a memory-budget diagnostic", args, code, len(out), errOut)
		}
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != source {
		t.Fatalf("grep -w changed stopped input: %v", err)
	}
	code, out, errOut := runCLI(t, "", "parse", "-json", file)
	if code != 1 || !strings.Contains(out, `"stopped_early": true`) ||
		!strings.Contains(errOut, "parse stopped early (memory_budget)") {
		t.Fatalf("parse = exit %d, stdout %q, stderr %q; want an early-stop report", code, out, errOut)
	}
}

func TestHighlightRejectsEarlyInjectionStop(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	source := "```python\n" + strings.Repeat("value = 1; ", 1023) + "value = 1\n```\n"
	file := writeFile(t, "fenced.md", source)
	if code, out, errOut := runCLI(t, "", "parse", "-json", file); code != 0 ||
		!strings.Contains(out, `"stopped_early": false`) {
		t.Fatalf("parent parse = exit %d, stderr %q; want a completed Markdown parse", code, errOut)
	}
	code, out, errOut := runCLI(t, "", "highlight", "-json", file)
	if code != 1 || out != "" || !strings.Contains(errOut, "memory_budget") {
		t.Fatalf("injected highlight = exit %d, %d stdout bytes, stderr %q; want exit 1", code, len(out), errOut)
	}
}

func TestGrepRejectsEarlyRewriteValidationStop(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	const source = "value = 1\n"
	file := writeFile(t, "grow.py", source)
	replacement := strings.TrimSuffix(strings.Repeat(source, 1024), "\n")
	code, out, errOut := runCLI(t, "", "grep", "-w", "-r", replacement, "value = 1", file)
	if code != 1 || out != "" || !strings.Contains(errOut, "validate rewrite:") ||
		!strings.Contains(errOut, "memory_budget") {
		t.Errorf("grep -w = exit %d, %d stdout bytes, stderr %q; want a rewrite validation error", code, len(out), errOut)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != source {
		t.Fatalf("grep -w changed input after validation stopped: %v", err)
	}
}

func TestCorpusRejectsEarlyStopInErrorCase(t *testing.T) {
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	root := t.TempDir()
	dir := filepath.Join(root, "python", "test", "corpus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture := "==================\nEarly stop with :error\n:error\n==================\n\n" +
		strings.Repeat("value = 1\n", 1024) + "\n------------------\n\n"
	if err := os.WriteFile(filepath.Join(dir, "memory.txt"), []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, "", "test", "--root", root, "--langs", "python", "-v")
	if code != 1 || !strings.Contains(out, "FAIL [go_parse_error]") || !strings.Contains(out, "memory_budget") {
		t.Fatalf("corpus = exit %d, stdout %q, stderr %q; want a failed case with the stop reason", code, out, errOut)
	}
}

func TestHighlight(t *testing.T) {
	code, out, _ := runCLI(t, "", "highlight", writeFile(t, "a.go", goSrc))
	if code != 0 || !strings.Contains(out, "@keyword") {
		t.Fatalf("highlight = %d %q", code, out)
	}
}

func TestTagsAndOutline(t *testing.T) {
	f := writeFile(t, "a.go", goSrc)
	code, out, _ := runCLI(t, "", "tags", f)
	if code != 0 || !strings.Contains(out, "definition.function\tadd") {
		t.Fatalf("tags = %d %q", code, out)
	}
	code, out, _ = runCLI(t, "", "outline", f)
	if code != 0 || !strings.Contains(out, "function add") {
		t.Fatalf("outline = %d %q", code, out)
	}
	code, out, _ = runCLI(t, "", "outline", "-json", f)
	if code != 0 || !json.Valid([]byte(out)) {
		t.Fatalf("outline -json = %d %q", code, out)
	}
}

func TestGrep(t *testing.T) {
	f := writeFile(t, "a.go", goSrc)
	code, out, _ := runCLI(t, "", "grep", "add($A, $B)", f)
	if code != 0 || !strings.Contains(out, "a.go:5:") {
		t.Fatalf("grep = %d %q", code, out)
	}
	code, out, _ = runCLI(t, "", "grep", "-r", "sum($A, $B)", "add($A, $B)", f)
	if code != 0 || !strings.Contains(out, "_ = sum(1, 2)") {
		t.Fatalf("grep -r = %d %q", code, out)
	}
	if code, _, _ = runCLI(t, "", "grep", "-r", "x", "add($A, $B)", f, f); code != 2 {
		t.Fatalf("grep -r on two files without -w = %d, want 2", code)
	}
	if code, _, _ = runCLI(t, "", "grep", "-w", "-r", "sum($A, $B)", "add($A, $B)", f); code != 0 {
		t.Fatalf("grep -w = %d", code)
	}
	if b, _ := os.ReadFile(f); !strings.Contains(string(b), "sum(1, 2)") {
		t.Fatalf("grep -w did not rewrite the file: %q", b)
	}
}

func TestLanguages(t *testing.T) {
	code, out, _ := runCLI(t, "", "languages")
	if code != 0 || !strings.Contains(out, "go\t.go") {
		t.Fatalf("languages = %d, output has no go row", code)
	}
}

func TestCorpusTest(t *testing.T) {
	// Lay the vendored CSS fixtures out as <root>/css/corpus/.
	src, err := os.ReadFile(filepath.Join("..", "..", "corpuscheck", "testdata", "upstream_corpus", "css", "declarations.txt"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "css", "corpus"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "css", "corpus", "declarations.txt"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "report.json")
	code, out, _ := runCLI(t, "", "test", "--root", root, "--langs", "css", "--json", report)
	if code != 0 || !strings.Contains(out, "pass rate (strict): 100.00%") {
		t.Fatalf("test css = %d\n%s", code, out)
	}
	if b, _ := os.ReadFile(report); !json.Valid(b) {
		t.Fatalf("report is not JSON: %q", b)
	}
	// With 'all', languages without a checkout are not attempted.
	if code, out, _ = runCLI(t, "", "test", "--root", root, "--langs", "all"); code != 0 || !strings.Contains(out, "css") {
		t.Fatalf("test all = %d\n%s", code, out)
	}
	// A named language with no checkout, or an empty list, is an input error.
	for _, langs := range []string{"css,json", "json", ","} {
		if code, _, _ = runCLI(t, "", "test", "--root", root, "--langs", langs); code != 2 {
			t.Fatalf("test --langs %q = %d, want 2", langs, code)
		}
	}
	// A wrong expectation is a failure, so the exit code is 1.
	bad := "==================\nx\n==================\n\n.a { color: red; }\n\n------------------\n\n(stylesheet (nothing))\n"
	if err := os.WriteFile(filepath.Join(root, "css", "corpus", "bad.txt"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ = runCLI(t, "", "test", "--root", root, "--langs", "css"); code != 1 {
		t.Fatalf("test with a mismatch = %d, want 1", code)
	}
}
