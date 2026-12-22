package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Set GTS_STANDALONE_LANGUAGES to one grammar, a comma-separated list, or all.
// Run this test in a bounded container. Each process loads one grammar.
func TestStandaloneGrammarPackages(t *testing.T) {
	names := strings.Split(os.Getenv("GTS_STANDALONE_LANGUAGES"), ",")
	if names[0] == "" {
		names = []string{"go", "json", "javascript", "python", "yaml"}
	}
	changeTestDirectory(t, filepath.Join("..", ".."))
	if names[0] == "all" {
		paths, err := filepath.Glob("grammars/grammar_blobs/*.bin")
		if err != nil {
			t.Fatal(err)
		}
		names = nil
		for _, path := range paths {
			names = append(names, strings.TrimSuffix(filepath.Base(path), ".bin"))
		}
	}
	dir := t.TempDir()
	run := func(t *testing.T, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	build := func(t *testing.T, name, imports, loader string) string {
		t.Helper()
		source := filepath.Join(dir, name+".go")
		if err := os.WriteFile(source, []byte(fmt.Sprintf(packageProbe, imports, loader)), 0644); err != nil {
			t.Fatal(err)
		}
		binary := filepath.Join(dir, name)
		run(t, "go", "build", "-o", binary, source)
		return binary
	}
	aggregate := build(t, "aggregate", `"github.com/odvcencio/gotreesitter/grammars"`, `grammars.DetectLanguageByName(os.Args[1]).Language()`)
	copyleft := copyleftGrammarSymbols(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			path := "github.com/odvcencio/gotreesitter/grammars/" + name
			deps := run(t, "go", "list", "-deps", path)
			for _, dep := range strings.Fields(string(deps)) {
				if dep == "github.com/odvcencio/gotreesitter/grammars" {
					t.Fatal("standalone package imports the aggregate catalog")
				}
			}
			binary := build(t, name, fmt.Sprintf("selected %q", path), "selected.Language()")
			symbols := run(t, "go", "tool", "nm", binary)
			count := bytes.Count(symbols, []byte("/grammars/grammar_blobs.blob"))
			if count != 1 {
				t.Fatalf("binary retains %d grammar blob symbols, want 1", count)
			}
			if bytes.Contains(symbols, []byte(".HighlightQuery")) {
				t.Fatal("binary retains unreferenced HighlightQuery symbol")
			}
			if bytes.Contains(symbols, []byte(".TagsQuery")) {
				t.Fatal("binary retains unreferenced TagsQuery symbol")
			}
			for _, symbol := range strings.Split(string(symbols), "\n") {
				for other, pattern := range copyleft {
					if other != name && pattern.MatchString(symbol) {
						t.Fatalf("binary links code of the %s grammar, whose license is copyleft: %s", other, symbol)
					}
				}
			}
			assertNoUnrelatedRuntimeSupport(t, name, symbols)
			// Compare every serializable language field before parsing mutates caches.
			got := run(t, binary, name)
			want := run(t, aggregate, name)
			if !bytes.Equal(got, want) {
				t.Fatalf("standalone output differs\ngot: %s\nwant: %s", got, want)
			}
			info, err := os.Stat(binary)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("standalone binary: %d bytes; one retained grammar blob", info.Size())
			// Keep disk use bounded during the complete catalog check.
			if err := os.Remove(binary); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestStandalonePackageRegistersAfterAnotherPackageParsedInInit builds a
// program whose package a parses bash during init and whose package b imports
// grammars/python. Go initializes packages in import-path order once their
// imports are initialized, so it runs a right after grammars/bash and before
// grammars/python: python's init registers its scan mode after bash's scanner
// was bound. Failure prevented: that program panicking at startup.
func TestStandalonePackageRegistersAfterAnotherPackageParsedInInit(t *testing.T) {
	changeTestDirectory(t, filepath.Join("..", ".."))
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, source := range map[string]string{
		"go.mod": "module example.com/initorder\n\ngo 1.22.0\n\nrequire github.com/odvcencio/gotreesitter v0.0.0\n\nreplace github.com/odvcencio/gotreesitter => " + root + "\n",
		"a/a.go": `package a

import (
	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/bash"
)

var Parsed bool

func init() {
	tree, err := gotreesitter.NewParser(bash.Language()).Parse([]byte("echo hi\n"))
	Parsed = err == nil && tree != nil
	if tree != nil {
		tree.Release()
	}
}
`,
		"b/b.go": `package b

import "github.com/odvcencio/gotreesitter/grammars/python"

func Name() string { return python.Language().Name }
`,
		"main.go": `package main

import (
	"fmt"

	"example.com/initorder/a"
	"example.com/initorder/b"
)

func main() { fmt.Println(a.Parsed, b.Name()) }
`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0644); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(dir, "initorder")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(binary).CombinedOutput()
	if err != nil {
		t.Fatalf("the program failed at startup: %v\n%s", err, out)
	}
	if got, want := strings.TrimSpace(string(out)), "true python"; got != want {
		t.Fatalf("output %q, want %q", got, want)
	}
}

func TestStandaloneHighlightQueryMatchesAggregate(t *testing.T) {
	changeTestDirectory(t, filepath.Join("..", ".."))
	names := []string{"go", "python", "sql", "typescript", "tsx", "cuda", "html", "angular"}
	dir := t.TempDir()
	run := func(t *testing.T, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	build := func(t *testing.T, name, imports, langExpr, queryExpr string) string {
		t.Helper()
		source := filepath.Join(dir, name+".go")
		if err := os.WriteFile(source, []byte(fmt.Sprintf(highlightProbe, imports, langExpr, queryExpr)), 0644); err != nil {
			t.Fatal(err)
		}
		binary := filepath.Join(dir, name)
		run(t, "go", "build", "-o", binary, source)
		return binary
	}
	aggregate := build(t, "aggregate_hl", `"github.com/odvcencio/gotreesitter/grammars"`, `grammars.DetectLanguageByName(os.Args[1]).Language()`, `grammars.DetectLanguageByName(os.Args[1]).HighlightQuery`)
	copyleft := copyleftGrammarSymbols(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			path := "github.com/odvcencio/gotreesitter/grammars/" + name
			binary := build(t, "hl_"+name, fmt.Sprintf("selected %q", path), "selected.Language()", "selected.HighlightQuery()")
			symbols := run(t, "go", "tool", "nm", binary)
			count := bytes.Count(symbols, []byte("/grammars/grammar_blobs.blob"))
			if count != 1 {
				t.Fatalf("binary retains %d grammar blob symbols, want 1", count)
			}
			for _, symbol := range strings.Split(string(symbols), "\n") {
				for other, pattern := range copyleft {
					if other != name && pattern.MatchString(symbol) {
						t.Fatalf("binary links code of the %s grammar, whose license is copyleft: %s", other, symbol)
					}
				}
			}
			assertNoUnrelatedRuntimeSupport(t, name, symbols)
			got := run(t, binary, name)
			want := run(t, aggregate, name)
			if !bytes.Equal(got, want) {
				t.Fatalf("standalone HighlightQuery differs from aggregate\ngot: %s\nwant: %s", got, want)
			}
			if err := os.Remove(binary); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResolvedHighlightQueriesMatchAllBuiltins(t *testing.T) {
	changeTestDirectory(t, filepath.Join("..", ".."))
	resolved, err := loadHighlightQueries()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "dump_queries.go")
	if err := os.WriteFile(source, []byte(allHighlightQueriesProbe), 0644); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "dump_queries")
	cmd := exec.Command("go", "build", "-o", binary, source)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(binary).CombinedOutput()
	if err != nil {
		t.Fatalf("dump_queries: %v\n%s", err, out)
	}
	var want map[string]string
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if len(want) == 0 {
		t.Fatal("aggregate catalog returned zero languages")
	}
	for name, wantHash := range want {
		gotHash := fmt.Sprintf("%x", sha256.Sum256([]byte(resolved[name])))
		if gotHash != wantHash {
			t.Errorf("%s: resolved highlight query sha256 = %s, want %s", name, gotHash, wantHash)
		}
	}
}

func TestStandaloneTagsQueryMatchesAggregate(t *testing.T) {
	changeTestDirectory(t, filepath.Join("..", ".."))
	names := []string{"go", "python", "rust", "typescript", "kotlin", "gleam", "less", "json"}
	dir := t.TempDir()
	run := func(t *testing.T, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	build := func(t *testing.T, name, imports, langExpr, queryExpr string) string {
		t.Helper()
		source := filepath.Join(dir, name+".go")
		if err := os.WriteFile(source, []byte(fmt.Sprintf(tagsProbe, imports, langExpr, queryExpr)), 0644); err != nil {
			t.Fatal(err)
		}
		binary := filepath.Join(dir, name)
		run(t, "go", "build", "-o", binary, source)
		return binary
	}
	aggregate := build(t, "aggregate_tags", `"github.com/odvcencio/gotreesitter/grammars"`, `grammars.DetectLanguageByName(os.Args[1]).Language()`, `grammars.ResolveTagsQuery(*grammars.DetectLanguageByName(os.Args[1]))`)
	copyleft := copyleftGrammarSymbols(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			path := "github.com/odvcencio/gotreesitter/grammars/" + name
			binary := build(t, "tags_"+name, fmt.Sprintf("selected %q", path), "selected.Language()", "selected.TagsQuery()")
			symbols := run(t, "go", "tool", "nm", binary)
			count := bytes.Count(symbols, []byte("/grammars/grammar_blobs.blob"))
			if count != 1 {
				t.Fatalf("binary retains %d grammar blob symbols, want 1", count)
			}
			for _, symbol := range strings.Split(string(symbols), "\n") {
				for other, pattern := range copyleft {
					if other != name && pattern.MatchString(symbol) {
						t.Fatalf("binary links code of the %s grammar, whose license is copyleft: %s", other, symbol)
					}
				}
			}
			assertNoUnrelatedRuntimeSupport(t, name, symbols)
			got := run(t, binary, name)
			want := run(t, aggregate, name)
			if !bytes.Equal(got, want) {
				t.Fatalf("standalone TagsQuery differs from aggregate\ngot: %s\nwant: %s", got, want)
			}
			if err := os.Remove(binary); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResolvedTagsQueriesMatchAllBuiltins(t *testing.T) {
	changeTestDirectory(t, filepath.Join("..", ".."))
	resolver, err := loadTagsResolver()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "dump_tags.go")
	if err := os.WriteFile(source, []byte(allTagsQueriesProbe), 0644); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "dump_tags")
	cmd := exec.Command("go", "build", "-o", binary, source)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(binary).CombinedOutput()
	if err != nil {
		t.Fatalf("dump_tags: %v\n%s", err, out)
	}
	var want map[string]string
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if len(want) == 0 {
		t.Fatal("aggregate catalog returned zero languages")
	}
	for name, wantHash := range want {
		blobData, err := os.ReadFile(filepath.Join("grammars", "grammar_blobs", name+".bin"))
		if err != nil {
			t.Fatalf("read %s blob: %v", name, err)
		}
		got, err := resolver.resolve(name, blobData)
		if err != nil {
			t.Fatalf("%s: resolve tags query: %v", name, err)
		}
		gotHash := fmt.Sprintf("%x", sha256.Sum256([]byte(got)))
		if gotHash != wantHash {
			t.Errorf("%s: resolved tags query sha256 = %s, want %s", name, gotHash, wantHash)
		}
	}
}

// copyleftGrammarSymbols returns, for each grammar that licenses/grammars.json
// marks copyleft, a pattern that matches its gotreesitter symbols: its package
// path (grammars/jq.Language) or a Go identifier that has the name as a whole
// word (caddyLexExact, (*NimExternalScanner).Scan). A standalone binary must
// link only its own grammar: the runtime support of the copyleft grammars
// registers in grammarruntime.Register<Name>Support, which it never calls.
func copyleftGrammarSymbols(t *testing.T) map[string]*regexp.Regexp {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("licenses", "grammars.json"))
	if err != nil {
		t.Fatal(err)
	}
	var audit struct {
		Entries []struct {
			Name     string `json:"name"`
			Copyleft bool   `json:"copyleft"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &audit); err != nil {
		t.Fatal(err)
	}
	patterns := map[string]*regexp.Regexp{}
	for _, entry := range audit.Entries {
		if !entry.Copyleft {
			continue
		}
		lower := regexp.QuoteMeta(entry.Name)
		upper := regexp.QuoteMeta(strings.ToUpper(entry.Name[:1]) + entry.Name[1:])
		patterns[entry.Name] = regexp.MustCompile(`odvcencio/gotreesitter.*(?:(?:^|[^A-Za-z])` + lower + `|` + upper + `)(?:[^a-z]|$)`)
	}
	if len(patterns) == 0 {
		t.Fatal("licenses/grammars.json marks no grammar copyleft")
	}
	return patterns
}

// TestReleaseToolsHoldNoCopyleftGrammar builds the tools that releases ship, with
// the gotreesitter_no_copyleft tag that releases use, and searches each binary for
// anything that comes from a grammar that licenses/grammars.json marks copyleft:
// its compiled table, its highlight query and its code. Two empty functions per
// grammar may stay, because the API is the same in every build: the
// grammars.<Name>Language loader and the Register<Name>Support stub.
func TestReleaseToolsHoldNoCopyleftGrammar(t *testing.T) {
	changeTestDirectory(t, filepath.Join("..", ".."))
	copyleft := copyleftGrammarSymbols(t)
	entries, err := parseBuiltinHighlightEntries("grammars/registry_builtin_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	queries := map[string]string{}
	for _, entry := range entries {
		queries[entry.name] = entry.rawQuery
	}
	allowed := regexp.MustCompile(`gotreesitter/grammars\.[A-Za-z]+Language$|gotreesitter/grammars/runtime\.Register[A-Za-z]+Support$`)
	dir := t.TempDir()
	for _, tool := range []string{"gotreesitter", "grammargen", "tsquery"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(dir, tool)
			if out, err := exec.Command("go", "build", "-tags", "gotreesitter_no_copyleft", "-o", path, "./cmd/"+tool).CombinedOutput(); err != nil {
				t.Fatalf("build: %v\n%s", err, out)
			}
			binary, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			symbols, err := exec.Command("go", "tool", "nm", path).Output()
			if err != nil {
				t.Fatal(err)
			}
			for name, pattern := range copyleft {
				table, err := os.ReadFile(filepath.Join("grammars", "grammar_blobs", name+".bin"))
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(binary, table) {
					t.Errorf("binary holds the compiled table of %s", name)
				}
				if queries[name] == "" {
					t.Errorf("found no highlight query of %s to search for", name)
				} else if bytes.Contains(binary, []byte(queries[name])) {
					t.Errorf("binary holds the highlight query of %s", name)
				}
				for _, symbol := range strings.Split(strings.TrimSpace(string(symbols)), "\n") {
					if pattern.MatchString(symbol) && !allowed.MatchString(symbol) {
						t.Errorf("binary links code of %s: %s", name, strings.TrimSpace(symbol))
						break
					}
				}
			}
		})
	}
}

var runtimePerGrammarSymbolRe = regexp.MustCompile(`grammars/runtime\.(?:register([A-Z][A-Za-z0-9]*)(?:Scanner|ScannerSpec|ScanMode|LexExact|ExternalLexStates|ReservedWords)|([a-z][A-Za-z0-9]*)(?:LexExact|ExternalLexStates|ReservedWords)|Register([A-Z][A-Za-z0-9_]*)Support|\(\*?([A-Z][A-Za-z0-9]*)ExternalScanner\)|New([A-Z][A-Za-z0-9]*)TokenSource)(?:\b|\.|$)`)

// assertNoUnrelatedRuntimeSupport checks that a standalone binary does not link
// another grammar's scanner, lex-exact, external-lex-states, reserved-words,
// token-source factory, or Register<Name>Support symbols from grammars/runtime.
func assertNoUnrelatedRuntimeSupport(t *testing.T, name string, symbols []byte) {
	t.Helper()
	wantNorm := strings.ToLower(strings.ReplaceAll(name, "_", ""))
	for _, line := range strings.Split(string(symbols), "\n") {
		if strings.Contains(line, ".attach") || strings.Contains(line, ".RegisterExternal") || strings.Contains(line, ".Lookup") {
			continue
		}
		m := runtimePerGrammarSymbolRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		got := ""
		for _, sub := range m[1:] {
			if sub != "" {
				got = sub
				break
			}
		}
		gotNorm := strings.ToLower(strings.ReplaceAll(got, "_", ""))
		// cpp shares C's token source (NewCTokenSourceOrEOF).
		if wantNorm == "cpp" && gotNorm == "c" && strings.Contains(line, "TokenSource") {
			continue
		}
		if gotNorm != wantNorm {
			t.Fatalf("standalone %s binary links unrelated runtime support symbol (%s): %s", name, got, line)
		}
	}
}

const packageProbe = `package main
import (
"crypto/sha256"
"encoding/json"
"fmt"
"os"
"reflect"
"github.com/odvcencio/gotreesitter"
grammarruntime "github.com/odvcencio/gotreesitter/grammars/runtime"
%s
)
func main() {
lang := %s
fields := make(map[string]any)
value := reflect.ValueOf(lang).Elem()
for i:=0; i<value.NumField(); i++ {
field := value.Type().Field(i)
if !field.IsExported() { continue }
if field.Name == "ExternalScanner" { fields[field.Name] = fmt.Sprintf("%%T", lang.ExternalScanner); continue }
fields[field.Name] = value.Field(i).Interface()
}
data, err := json.Marshal(fields)
if err != nil { panic(err) }
fmt.Printf("language=%%x\n", sha256.Sum256(data))
src := []byte("x\n")
parser := gotreesitter.NewParser(lang)
var tree *gotreesitter.Tree
if factory := grammarruntime.TokenSourceFactory(os.Args[1]); factory != nil {
tree, err = parser.ParseWithTokenSource(src, factory(src, lang))
} else { tree, err = parser.Parse(src) }
fmt.Printf("error=%%v\n", err)
if tree != nil {
defer tree.Release()
fmt.Printf("tree=%%x early=%%v\n", sha256.Sum256([]byte(tree.RootNode().SExpr(lang))), tree.ParseStoppedEarly())
}
}
`

const highlightProbe = `package main
import (
"crypto/sha256"
"fmt"
"os"
"github.com/odvcencio/gotreesitter"
%s
)
func main() {
_ = os.Args
lang := %s
q := %s
if _, err := gotreesitter.NewHighlighter(lang, q); err != nil {
panic(err)
}
fmt.Printf("len=%%d sha256=%%x\n", len(q), sha256.Sum256([]byte(q)))
}
`

const allHighlightQueriesProbe = `package main
import (
"crypto/sha256"
"encoding/json"
"fmt"
"os"
"github.com/odvcencio/gotreesitter/grammars"
)
func main() {
out := make(map[string]string)
for _, entry := range grammars.AllLanguages() {
out[entry.Name] = fmt.Sprintf("%x", sha256.Sum256([]byte(entry.HighlightQuery)))
}
if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
panic(err)
}
}
`

const tagsProbe = `package main
import (
"crypto/sha256"
"fmt"
"os"
"strings"
"github.com/odvcencio/gotreesitter"
%s
)
func main() {
_ = os.Args
lang := %s
q := %s
if strings.TrimSpace(q) != "" {
if _, err := gotreesitter.NewTagger(lang, q); err != nil {
panic(err)
}
}
fmt.Printf("len=%%d sha256=%%x\n", len(q), sha256.Sum256([]byte(q)))
}
`

const allTagsQueriesProbe = `package main
import (
"crypto/sha256"
"encoding/json"
"fmt"
"os"
"github.com/odvcencio/gotreesitter/grammars"
)
func main() {
out := make(map[string]string)
for _, entry := range grammars.AllLanguages() {
out[entry.Name] = fmt.Sprintf("%x", sha256.Sum256([]byte(grammars.ResolveTagsQuery(entry))))
}
if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
panic(err)
}
}
`
