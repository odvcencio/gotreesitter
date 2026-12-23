//go:build !grammar_subset

package grammars

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// The benchmarks BenchmarkParse_<language> are the Go side of
// cgo_harness/pure_c/run_matrix_head_to_head.sh.
func benchmarkParse(b *testing.B, lang *gotreesitter.Language, text string) {
	src := []byte(text)
	parser := gotreesitter.NewParser(lang)
	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tree, err := parser.Parse(src)
		if err != nil {
			b.Fatal(err)
		}
		tree.Release()
	}
}

func BenchmarkParse_C(b *testing.B) {
	benchmarkParse(b, CLanguage(), "#include <stdio.h>\n#define MAX 100\nint main(void) { int x = MAX; printf(\"%d\\n\", x); return 0; }\n")
}

func BenchmarkParse_Go(b *testing.B) {
	benchmarkParse(b, GoLanguage(), "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n")
}

func BenchmarkParse_Java(b *testing.B) {
	benchmarkParse(b, JavaLanguage(), "public class Main {\n  public static void main(String[] args) {\n    System.out.println(\"hello\");\n  }\n}\n")
}

func BenchmarkParse_HTML(b *testing.B) {
	benchmarkParse(b, HtmlLanguage(), "<html><head><title>Test</title></head><body><p>Hello</p></body></html>")
}

func BenchmarkParse_Lua(b *testing.B) {
	benchmarkParse(b, LuaLanguage(), "local x = 1\nfunction foo(a, b)\n  return a + b\nend\nprint(foo(1, 2))\n")
}

func BenchmarkParse_YAML(b *testing.B) {
	benchmarkParse(b, YamlLanguage(), "key: value\nlist:\n  - one\n  - two\nnested:\n  a: 1\n  b: true\n")
}

func BenchmarkParse_TOML(b *testing.B) {
	benchmarkParse(b, TomlLanguage(), "[section]\nkey = \"value\"\nnum = 42\narr = [1, 2, 3]\n")
}
