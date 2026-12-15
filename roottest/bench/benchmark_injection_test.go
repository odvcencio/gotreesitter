package bench_test

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

var injectionBenchSink *gotreesitter.InjectionResult

func setupBench(b testing.TB) ([]byte, *gotreesitter.InjectionParser, string) {
	b.Helper()
	source := []byte(`
<html>
  <body>
    <script>
      function hello() {
        console.log("Hello, world!");
        const a = 1; const b = 2; return a + b;
      }
    </script>
  </body>
</html>
`)
	ip := gotreesitter.NewInjectionParser()

	htmlLang := grammars.HtmlLanguage()
	jsLang := grammars.JavascriptLanguage()

	ip.RegisterLanguage("html", htmlLang)
	ip.RegisterLanguage("javascript", jsLang)

	query := `(script_element (raw_text) @injection.content (#set! injection.language "javascript"))`
	if err := ip.RegisterInjectionQuery("html", query); err != nil {
		b.Fatalf("RegisterInjectionQuery: %v", err)
	}

	return source, ip, "html"
}

func BenchmarkInjectionParser_Parse(b *testing.B) {
	source, ip, langName := setupBench(b)
	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		res, err := ip.Parse(source, langName)
		if err != nil {
			b.Fatal(err)
		}
		if res == nil || res.Tree == nil {
			b.Fatal("res or res.Tree is nil")
		}
		injectionBenchSink = res
	}
}

func BenchmarkInjectionParser_ParseIncremental(b *testing.B) {
	source, ip, langName := setupBench(b)

	oldResult, err := ip.Parse(source, langName)
	if err != nil {
		b.Fatalf("initial parse failed: %v", err)
	}

	if oldResult == nil || oldResult.Tree == nil {
		b.Fatal("oldResult or oldResult.Tree is nil")
	}

	newSource := []byte(string(source) + "\n")

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		res, err := ip.ParseIncremental(newSource, langName, oldResult)
		if err != nil {
			b.Fatal(err)
		}
		oldResult = res
	}
}

func BenchmarkInjectionParser_ParseReuse(b *testing.B) {
	source, ip, langName := setupBench(b)

	// Warmup - parse once before measuring.
	res, err := ip.Parse(source, langName)
	if err != nil {
		b.Fatal(err)
	}
	if res == nil || res.Tree == nil {
		b.Fatal("res or res.Tree is nil")
	}
	injectionBenchSink = res

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ip.Parse(source, langName) // Same source, same parser
		if err != nil {
			b.Fatal(err)
		}
		if res == nil || res.Tree == nil {
			b.Fatal("res or res.Tree is nil")
		}
		injectionBenchSink = res
	}
}
