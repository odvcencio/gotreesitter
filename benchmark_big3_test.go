package gotreesitter_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

type dfaBenchmarkSpec struct {
	name            string
	lang            func() *gotreesitter.Language
	source          func(int) []byte
	marker          string
	funcCount       int
	requireNoErrors bool
	warmupBeforeRun bool
}

func makeTypeScriptBenchmarkSource(funcCount int) []byte {
	const lineLen = len("export function f0(): number { const v = 0; return v }\n")
	buf := make([]byte, 0, funcCount*lineLen)
	for i := 0; i < funcCount; i++ {
		buf = append(buf, []byte("export function f")...)
		buf = append(buf, []byte(stringInt(i))...)
		buf = append(buf, []byte("(): number { const v = ")...)
		buf = append(buf, []byte(stringInt(i))...)
		buf = append(buf, []byte("; return v }\n")...)
	}
	return buf
}

func makePythonBenchmarkSource(funcCount int) []byte {
	const lineLen = len("def f0():\n    v = 0\n    return v\n\n")
	buf := make([]byte, 0, funcCount*lineLen)
	for i := 0; i < funcCount; i++ {
		buf = append(buf, []byte("def f")...)
		buf = append(buf, []byte(stringInt(i))...)
		buf = append(buf, []byte("():\n    v = ")...)
		buf = append(buf, []byte(stringInt(i))...)
		buf = append(buf, []byte("\n    return v\n\n")...)
	}
	return buf
}

func makePythonFStringCompatibilityBenchmarkSource(lineCount int) []byte {
	const line = "f\"{alpha, beta}\"\n"
	buf := make([]byte, 0, lineCount*len(line))
	for i := 0; i < lineCount; i++ {
		buf = append(buf, line...)
	}
	return buf
}

func makePythonFStringSplatBenchmarkSource(lineCount int) []byte {
	const line = "f\"{*values,}\"\n"
	buf := make([]byte, 0, lineCount*len(line))
	for i := 0; i < lineCount; i++ {
		buf = append(buf, line...)
	}
	return buf
}

func benchmarkParseFullDFA(b *testing.B, spec dfaBenchmarkSpec) {
	lang := spec.lang()
	parser := gotreesitter.NewParser(lang)
	funcCount := benchmarkFuncCount(b)
	if spec.funcCount > 0 {
		funcCount = spec.funcCount
	}
	src := spec.source(funcCount)
	statsEnabled := strings.TrimSpace(os.Getenv("GOT_STATS")) != ""
	if spec.warmupBeforeRun {
		tree, err := parser.Parse(src)
		if err != nil {
			b.Fatalf("warmup parse error: %v", err)
		}
		root := requireCompleteParse(b, tree, src, lang, "warmup full dfa")
		if spec.requireNoErrors && root.HasError() {
			b.Fatalf("warmup full dfa parse produced errors: root=%q %s", root.Type(lang), tree.ParseRuntime().Summary())
		}
		tree.Release()
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	var lastRuntime gotreesitter.ParseRuntime
	for i := 0; i < b.N; i++ {
		tree, err := parser.Parse(src)
		if err != nil {
			b.Fatalf("parse error: %v", err)
		}
		root := requireCompleteParse(b, tree, src, lang, "full dfa")
		if spec.requireNoErrors && root.HasError() {
			b.Fatalf("full dfa parse produced errors: root=%q %s", root.Type(lang), tree.ParseRuntime().Summary())
		}
		lastRuntime = tree.ParseRuntime()
		tree.Release()
	}
	if statsEnabled {
		fmt.Printf(
			"STATS_PARSE name=%s nodes_new=%d tokens=%d max_stacks=%d\n",
			spec.name, lastRuntime.NodesAllocated, lastRuntime.TokensConsumed, lastRuntime.MaxStacksSeen,
		)
	}
}

func benchmarkParseIncrementalSingleByteEditDFA(b *testing.B, spec dfaBenchmarkSpec) {
	lang := spec.lang()
	parser := gotreesitter.NewParser(lang)
	src := spec.source(benchmarkFuncCount(b))
	sites := makeBenchmarkEditSites(src, spec.marker)
	if len(sites) == 0 {
		b.Fatalf("could not find edit marker %q", spec.marker)
	}
	site := sites[0]

	tree, err := parser.Parse(src)
	if err != nil {
		b.Fatalf("initial parse error: %v", err)
	}
	if tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}

	edit := gotreesitter.InputEdit{
		StartByte:   uint32(site.offset),
		OldEndByte:  uint32(site.offset + 1),
		NewEndByte:  uint32(site.offset + 1),
		StartPoint:  site.start,
		OldEndPoint: site.end,
		NewEndPoint: site.end,
	}
	statsEnabled := strings.TrimSpace(os.Getenv("GOT_STATS")) != ""
	var editTotalNS uint64
	var reuseTotalNS uint64
	var parseTotalNS uint64
	var reusedSubtrees uint64
	var reusedBytes uint64
	var newNodesAllocated uint64
	maxStacksSeen := 0
	reuseUnsupported := false
	reuseUnsupportedReason := ""

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		toggleDigitAt(src, site.offset)
		editStart := time.Now()
		tree.Edit(edit)
		old := tree
		if statsEnabled {
			editTotalNS += uint64(time.Since(editStart).Nanoseconds())
			var prof gotreesitter.IncrementalParseProfile
			tree, prof, err = parser.ParseIncrementalProfiled(src, tree)
			reuseTotalNS += uint64(prof.ReuseCursorNanos)
			parseTotalNS += uint64(prof.ReparseNanos)
			reusedSubtrees += prof.ReusedSubtrees
			reusedBytes += prof.ReusedBytes
			newNodesAllocated += prof.NewNodesAllocated
			if prof.MaxStacksSeen > maxStacksSeen {
				maxStacksSeen = prof.MaxStacksSeen
			}
			if prof.ReuseUnsupported {
				reuseUnsupported = true
				if reuseUnsupportedReason == "" {
					reuseUnsupportedReason = prof.ReuseUnsupportedReason
				}
			}
		} else {
			tree, err = parser.ParseIncremental(src, tree)
		}
		if err != nil {
			b.Fatalf("incremental parse error: %v", err)
		}
		if tree.RootNode() == nil {
			b.Fatal("incremental parse returned nil root")
		}
		if old != tree {
			old.Release()
		}
	}
	if statsEnabled {
		fmt.Printf(
			"STATS_LANG name=%s reuse_unsupported=%t reuse_reason=%q edits=%d edit_ns=%d reuse_ns=%d parse_ns=%d reused_subtrees=%d reused_bytes=%d new_nodes=%d max_stacks=%d\n",
			spec.name, reuseUnsupported, reuseUnsupportedReason, b.N, editTotalNS, reuseTotalNS, parseTotalNS, reusedSubtrees, reusedBytes, newNodesAllocated, maxStacksSeen,
		)
	}
	tree.Release()
}

func benchmarkParseIncrementalNoEditDFA(b *testing.B, spec dfaBenchmarkSpec) {
	lang := spec.lang()
	parser := gotreesitter.NewParser(lang)
	src := spec.source(benchmarkFuncCount(b))

	tree, err := parser.Parse(src)
	if err != nil {
		b.Fatalf("initial parse error: %v", err)
	}
	if tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		old := tree
		tree, err = parser.ParseIncremental(src, tree)
		if err != nil {
			b.Fatalf("incremental parse error: %v", err)
		}
		if tree.RootNode() == nil {
			b.Fatal("incremental parse returned nil root")
		}
		if old != tree {
			old.Release()
		}
	}
	tree.Release()
}

func stringInt(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func BenchmarkTypeScriptParseFullDFA(b *testing.B) {
	benchmarkParseFullDFA(b, dfaBenchmarkSpec{
		name:   "typescript",
		lang:   grammars.TypescriptLanguage,
		source: makeTypeScriptBenchmarkSource,
		marker: "const v = ",
	})
}

func BenchmarkTypeScriptParseIncrementalSingleByteEditDFA(b *testing.B) {
	benchmarkParseIncrementalSingleByteEditDFA(b, dfaBenchmarkSpec{
		name:   "typescript",
		lang:   grammars.TypescriptLanguage,
		source: makeTypeScriptBenchmarkSource,
		marker: "const v = ",
	})
}

// BenchmarkTypeScriptParseIncrementalTypedLetterEditDFA types one letter inside an
// identifier and deletes it again on the next iteration.
func BenchmarkTypeScriptParseIncrementalTypedLetterEditDFA(b *testing.B) {
	src := makeTypeScriptBenchmarkSource(benchmarkFuncCount(b))
	benchmarkParseIncrementalLengthChangingEdit(b, grammars.TypescriptLanguage(), makeLengthChangingEditCase(b, src, "const v", 'x', false))
}

// BenchmarkTypeScriptParseIncrementalDeletedByteEditDFA deletes one character of an
// identifier and puts it back on the next iteration.
func BenchmarkTypeScriptParseIncrementalDeletedByteEditDFA(b *testing.B) {
	src := makeTypeScriptBenchmarkSource(benchmarkFuncCount(b))
	benchmarkParseIncrementalLengthChangingEdit(b, grammars.TypescriptLanguage(), makeLengthChangingEditCase(b, src, "function f", 0, true))
}

func BenchmarkTypeScriptParseIncrementalNoEditDFA(b *testing.B) {
	benchmarkParseIncrementalNoEditDFA(b, dfaBenchmarkSpec{
		name:   "typescript",
		lang:   grammars.TypescriptLanguage,
		source: makeTypeScriptBenchmarkSource,
		marker: "const v = ",
	})
}

func BenchmarkPythonParseFullDFA(b *testing.B) {
	benchmarkParseFullDFA(b, dfaBenchmarkSpec{
		name:   "python",
		lang:   grammars.PythonLanguage,
		source: makePythonBenchmarkSource,
		marker: "v = ",
	})
}

func BenchmarkPythonParseIncrementalSingleByteEditDFA(b *testing.B) {
	benchmarkParseIncrementalSingleByteEditDFA(b, dfaBenchmarkSpec{
		name:   "python",
		lang:   grammars.PythonLanguage,
		source: makePythonBenchmarkSource,
		marker: "v = ",
	})
}

// BenchmarkPythonParseIncrementalTypedLetterEditDFA types one letter inside an
// identifier and deletes it again on the next iteration.
func BenchmarkPythonParseIncrementalTypedLetterEditDFA(b *testing.B) {
	src := makePythonBenchmarkSource(benchmarkFuncCount(b))
	benchmarkParseIncrementalLengthChangingEdit(b, grammars.PythonLanguage(), makeLengthChangingEditCase(b, src, "    v", 'x', false))
}

// BenchmarkPythonParseIncrementalDeletedByteEditDFA deletes one character of an
// identifier and puts it back on the next iteration.
func BenchmarkPythonParseIncrementalDeletedByteEditDFA(b *testing.B) {
	src := makePythonBenchmarkSource(benchmarkFuncCount(b))
	benchmarkParseIncrementalLengthChangingEdit(b, grammars.PythonLanguage(), makeLengthChangingEditCase(b, src, "def f", 0, true))
}

func BenchmarkPythonParseIncrementalNoEditDFA(b *testing.B) {
	benchmarkParseIncrementalNoEditDFA(b, dfaBenchmarkSpec{
		name:   "python",
		lang:   grammars.PythonLanguage,
		source: makePythonBenchmarkSource,
		marker: "v = ",
	})
}

func BenchmarkPythonParseFStringCompatibilityDFA(b *testing.B) {
	lang := grammars.PythonLanguage()
	parser := gotreesitter.NewParser(lang)
	source := makePythonFStringCompatibilityBenchmarkSource(2048)
	warm, err := parser.Parse(source)
	if err != nil {
		b.Fatal(err)
	}
	root := requireCompleteParse(b, warm, source, lang, "Python f-string compatibility warmup")
	if root.HasError() {
		warm.Release()
		b.Fatal("Python f-string compatibility warmup produced errors")
	}
	warm.Release()
	b.ReportAllocs()
	b.SetBytes(int64(len(source)))
	b.ResetTimer()

	var last gotreesitter.ParseRuntime
	for i := 0; i < b.N; i++ {
		tree, err := parser.Parse(source)
		if err != nil {
			b.Fatal(err)
		}
		root := requireCompleteParse(b, tree, source, lang, "Python f-string compatibility")
		if root.HasError() {
			tree.Release()
			b.Fatal("Python f-string compatibility parse produced errors")
		}
		last = tree.ParseRuntime()
		tree.Release()
	}
	b.StopTimer()
	b.ReportMetric(float64(last.TokensConsumed), "tokens/op")
	b.ReportMetric(float64(last.NodesAllocated), "nodes/op")
}
