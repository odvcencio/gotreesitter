package gotreesitter_test

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// Run pure-Go benchmarks from this package.
// C baseline benchmarks live in the cgo_harness module:
//   cd cgo_harness
//   go test . -run '^$' -tags treesitter_c_bench -bench BenchmarkCTreeSitter -benchmem

func makeGoBenchmarkSource(funcCount int) []byte {
	var sb strings.Builder
	sb.Grow(funcCount * 48)
	sb.WriteString("package main\n\n")
	for i := 0; i < funcCount; i++ {
		fmt.Fprintf(&sb, "func f%d() int { v := %d; return v }\n", i, i)
	}
	return []byte(sb.String())
}

// makeGoLargeCompositeBenchmarkSource exercises the Go grammar's recurring
// paused-clean version comparisons without introducing recovery or malformed
// input. It guards the scaling behavior of large generated declarations.
func makeGoLargeCompositeBenchmarkSource(entryCount int) []byte {
	var sb strings.Builder
	sb.Grow(128 + entryCount*32)
	sb.WriteString("package p\n\ntype S struct { A string; B int; C int; D string }\nconst Method = 1\nvar X = map[string][]S{\"k\": {\n")
	for i := 0; i < entryCount; i++ {
		fmt.Fprintf(&sb, "{\"x%d\", Method, 1, \"\"},\n", i)
	}
	sb.WriteString("}}\n")
	return []byte(sb.String())
}

func pointAtOffset(src []byte, offset int) gotreesitter.Point {
	var row uint32
	var col uint32
	for i := 0; i < offset && i < len(src); {
		r, size := utf8.DecodeRune(src[i:])
		if r == '\n' {
			row++
			col = 0
		} else {
			col++
		}
		i += size
	}
	return gotreesitter.Point{Row: row, Column: col}
}

func benchmarkFuncCount(b *testing.B) int {
	if raw := strings.TrimSpace(os.Getenv("GOT_BENCH_FUNC_COUNT")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err == nil && n > 0 {
			return n
		}
		b.Fatalf("invalid GOT_BENCH_FUNC_COUNT=%q", raw)
	}
	if testing.Short() {
		return 100
	}
	return 500
}

func effectiveGLRMaxStacksForStats() int {
	const defaultGLRMaxStacks = 6
	raw := strings.TrimSpace(os.Getenv("GOT_GLR_MAX_STACKS"))
	if raw == "" {
		return defaultGLRMaxStacks
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultGLRMaxStacks
	}
	return n
}

func nonZeroBins(hist []uint64) string {
	var sb strings.Builder
	first := true
	for i, v := range hist {
		if v == 0 {
			continue
		}
		if !first {
			sb.WriteByte(',')
		}
		first = false
		fmt.Fprintf(&sb, "%d:%d", i, v)
	}
	if first {
		return "-"
	}
	return sb.String()
}

type editSite struct {
	offset int
	start  gotreesitter.Point
	end    gotreesitter.Point
}

func makeBenchmarkEditSites(src []byte, marker string) []editSite {
	needle := []byte(marker)
	sites := make([]editSite, 0, 64)
	from := 0
	for from < len(src) {
		idx := bytes.Index(src[from:], needle)
		if idx < 0 {
			break
		}
		offset := from + idx + len(marker)
		if offset >= len(src) {
			break
		}
		sites = append(sites, editSite{
			offset: offset,
			start:  pointAtOffset(src, offset),
			end:    pointAtOffset(src, offset+1),
		})
		from = offset + 1
	}
	return sites
}

func makeGoBenchmarkEditSites(src []byte) []editSite {
	return makeBenchmarkEditSites(src, "v := ")
}

func toggleDigitAt(src []byte, offset int) {
	if offset < 0 || offset >= len(src) {
		return
	}
	if src[offset] == '0' {
		src[offset] = '1'
		return
	}
	src[offset] = '0'
}

func prepareEditedBenchmarkSource(cur, scratch []byte, offset int) []byte {
	if len(scratch) != len(cur) {
		scratch = make([]byte, len(cur))
	}
	copy(scratch, cur)
	toggleDigitAt(scratch, offset)
	return scratch
}

func mustGoTokenSource(tb testing.TB, src []byte, lang *gotreesitter.Language) *grammars.GoTokenSource {
	tb.Helper()
	ts, err := grammars.NewGoTokenSource(src, lang)
	if err != nil {
		tb.Fatalf("NewGoTokenSource failed: %v", err)
	}
	return ts
}

func requireCompleteParse(tb testing.TB, tree *gotreesitter.Tree, src []byte, lang *gotreesitter.Language, phase string) *gotreesitter.Node {
	tb.Helper()
	if tree == nil {
		tb.Fatalf("%s parse returned nil tree", phase)
	}
	root := tree.RootNode()
	if root == nil {
		tb.Fatalf("%s parse returned nil root", phase)
	}
	if got, want := root.EndByte(), uint32(len(src)); got != want {
		rt := tree.ParseRuntime()
		tb.Fatalf("%s parse truncated: root.EndByte=%d want=%d type=%q hasError=%v %s",
			phase, got, want, root.Type(lang), root.HasError(), rt.Summary())
	}
	return root
}

func BenchmarkGoParseFull(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))
	ts := mustGoTokenSource(b, src, lang)

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		ts.Reset(src)
		tree, err := parser.ParseWithTokenSource(src, ts)
		if err != nil {
			b.Fatalf("parse error: %v", err)
		}
		requireCompleteParse(b, tree, src, lang, "full token-source")
		tree.Release()
	}
}

// BenchmarkGoParseFullDFA is the historical generated straight-LR control.
// Keep it for longitudinal regression comparisons, but use
// BenchmarkGoParseWarmRealDFA for representative human-authored Go source.
func BenchmarkGoParseFullDFA(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))
	statsEnabled := strings.TrimSpace(os.Getenv("GOT_STATS")) != ""

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	var lastRuntime gotreesitter.ParseRuntime
	for i := 0; i < b.N; i++ {
		tree, err := parser.Parse(src)
		if err != nil {
			b.Fatalf("parse error: %v", err)
		}
		requireCompleteParse(b, tree, src, lang, "full dfa")
		lastRuntime = tree.ParseRuntime()
		tree.Release()
	}
	if statsEnabled {
		fmt.Printf(
			"STATS_PARSE nodes_new=%d tokens=%d single_tokens=%d multi_tokens=%d max_stacks=%d\n",
			lastRuntime.NodesAllocated, lastRuntime.TokensConsumed, lastRuntime.SingleStackTokens, lastRuntime.MultiStackTokens, lastRuntime.MaxStacksSeen,
		)
	}
}

func BenchmarkGoParseLargeCompositeDFA(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoLargeCompositeBenchmarkSource(4096)

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		tree, err := parser.Parse(src)
		if err != nil {
			b.Fatalf("parse error: %v", err)
		}
		root := requireCompleteParse(b, tree, src, lang, "large composite dfa")
		if root.HasError() {
			b.Fatal("large composite parse returned an error-bearing tree")
		}
		tree.Release()
	}
}

func BenchmarkGoParseIncrementalSingleByteEdit(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))

	editAt := bytes.Index(src, []byte("v := 0"))
	if editAt < 0 {
		b.Fatal("could not find edit marker")
	}
	editAt += len("v := ")
	start := pointAtOffset(src, editAt)
	end := pointAtOffset(src, editAt+1)

	ts := mustGoTokenSource(b, src, lang)
	tree, err := parser.ParseWithTokenSource(src, ts)
	if err != nil {
		b.Fatalf("initial parse error: %v", err)
	}
	if tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}

	edit := gotreesitter.InputEdit{
		StartByte:   uint32(editAt),
		OldEndByte:  uint32(editAt + 1),
		NewEndByte:  uint32(editAt + 1),
		StartPoint:  start,
		OldEndPoint: end,
		NewEndPoint: end,
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	scratch := make([]byte, len(src))

	for i := 0; i < b.N; i++ {
		next := prepareEditedBenchmarkSource(src, scratch, editAt)
		tree.Edit(edit)
		ts.Reset(next)
		old := tree
		var err error
		tree, err = parser.ParseIncrementalWithTokenSource(next, tree, ts)
		if err != nil {
			b.Fatalf("incremental parse error: %v", err)
		}
		if tree.RootNode() == nil {
			b.Fatal("incremental parse returned nil root")
		}
		if old != tree {
			old.Release()
		}
		src, scratch = next, src
	}
	tree.Release()
}

// lengthChangingEditCase describes an edit that changes the length of the
// source: with is the text that contains the one-byte letter at offset at, and
// without is the same text with that byte removed. Both must parse without
// error. A typing session alternates between the two.
type lengthChangingEditCase struct {
	with, without []byte
	at            int
	startWith     bool // the benchmark starts from the text that has the byte
}

// makeLengthChangingEditCase builds the two texts of an edit inside the first
// occurrence of prefix. For an insertion case the byte is letter and it is
// placed right after prefix; for a deletion case the byte is the one that
// follows prefix in src (a digit of an identifier).
func makeLengthChangingEditCase(tb testing.TB, src []byte, prefix string, letter byte, deleting bool) lengthChangingEditCase {
	tb.Helper()
	i := bytes.Index(src, []byte(prefix))
	if i < 0 {
		tb.Fatalf("could not find edit site %q", prefix)
	}
	at := i + len(prefix)
	if deleting {
		without := append(append([]byte(nil), src[:at]...), src[at+1:]...)
		return lengthChangingEditCase{with: append([]byte(nil), src...), without: without, at: at, startWith: true}
	}
	with := append(append(append([]byte(nil), src[:at]...), letter), src[at:]...)
	return lengthChangingEditCase{with: with, without: append([]byte(nil), src...), at: at}
}

// benchmarkParseIncrementalLengthChangingEdit reparses after an edit that
// inserts or deletes one byte inside an identifier. Each iteration applies the
// exact edit with Tree.Edit and moves between two valid texts, so every
// iteration changes the length of the source. The same-length replacement of
// BenchmarkGoParseIncrementalSingleByteEditDFA is answered without a parse;
// these benchmarks are not.
func benchmarkParseIncrementalLengthChangingEdit(b *testing.B, lang *gotreesitter.Language, c lengthChangingEditCase) {
	parser := gotreesitter.NewParser(lang)
	for _, text := range [][]byte{c.with, c.without} {
		tree, err := gotreesitter.NewParser(lang).Parse(text)
		if err != nil {
			b.Fatalf("parse error: %v", err)
		}
		if root := tree.RootNode(); root == nil || root.HasError() || root.EndByte() != uint32(len(text)) {
			b.Fatalf("benchmark text does not parse cleanly")
		}
		tree.Release()
	}
	cur, other := c.without, c.with
	if c.startWith {
		cur, other = c.with, c.without
	}
	tree, err := parser.Parse(cur)
	if err != nil {
		b.Fatalf("initial parse error: %v", err)
	}
	if tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}
	// removed describes the edit from the longer text to the shorter one.
	startPoint := pointAtOffset(c.without, c.at)
	insertEdit := gotreesitter.InputEdit{
		StartByte: uint32(c.at), OldEndByte: uint32(c.at), NewEndByte: uint32(c.at + 1),
		StartPoint: startPoint, OldEndPoint: startPoint, NewEndPoint: pointAtOffset(c.with, c.at+1),
	}
	deleteEdit := gotreesitter.InputEdit{
		StartByte: uint32(c.at), OldEndByte: uint32(c.at + 1), NewEndByte: uint32(c.at),
		StartPoint: startPoint, OldEndPoint: pointAtOffset(c.with, c.at+1), NewEndPoint: startPoint,
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(c.with)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		edit := insertEdit
		if len(cur) > len(other) {
			edit = deleteEdit
		}
		tree.Edit(edit)
		old := tree
		tree, err = parser.ParseIncremental(other, tree)
		if err != nil {
			b.Fatalf("incremental parse error: %v", err)
		}
		if tree.RootNode() == nil {
			b.Fatal("incremental parse returned nil root")
		}
		if old != tree {
			old.Release()
		}
		cur, other = other, cur
	}
	tree.Release()
}

// BenchmarkGoParseIncrementalTypedLetterEditDFA types one letter inside an
// identifier and deletes it again on the next iteration.
func BenchmarkGoParseIncrementalTypedLetterEditDFA(b *testing.B) {
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))
	benchmarkParseIncrementalLengthChangingEdit(b, grammars.GoLanguage(), makeLengthChangingEditCase(b, src, "{ v", 'x', false))
}

// BenchmarkGoParseIncrementalDeletedByteEditDFA deletes one character of an
// identifier and puts it back on the next iteration.
func BenchmarkGoParseIncrementalDeletedByteEditDFA(b *testing.B) {
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))
	benchmarkParseIncrementalLengthChangingEdit(b, grammars.GoLanguage(), makeLengthChangingEditCase(b, src, "func f", 0, true))
}

func BenchmarkGoParseIncrementalSingleByteEditDFA(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))
	statsEnabled := strings.TrimSpace(os.Getenv("GOT_STATS")) != ""
	var editTotalNS uint64
	var reuseTotalNS uint64
	var parseTotalNS uint64
	var reusedSubtrees uint64
	var reusedBytes uint64
	var newNodesAllocated uint64
	maxStacksSeen := 0
	var singleStackTokens uint64
	var multiStackTokens uint64

	editAt := bytes.Index(src, []byte("v := 0"))
	if editAt < 0 {
		b.Fatal("could not find edit marker")
	}
	editAt += len("v := ")
	start := pointAtOffset(src, editAt)
	end := pointAtOffset(src, editAt+1)

	tree, err := parser.Parse(src)
	if err != nil {
		b.Fatalf("initial parse error: %v", err)
	}
	if tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}

	edit := gotreesitter.InputEdit{
		StartByte:   uint32(editAt),
		OldEndByte:  uint32(editAt + 1),
		NewEndByte:  uint32(editAt + 1),
		StartPoint:  start,
		OldEndPoint: end,
		NewEndPoint: end,
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	scratch := make([]byte, len(src))

	for i := 0; i < b.N; i++ {
		next := prepareEditedBenchmarkSource(src, scratch, editAt)
		editStart := time.Time{}
		if statsEnabled {
			editStart = time.Now()
		}
		tree.Edit(edit)
		if statsEnabled {
			editTotalNS += uint64(time.Since(editStart).Nanoseconds())
		}
		old := tree
		if statsEnabled {
			var prof gotreesitter.IncrementalParseProfile
			tree, prof, err = parser.ParseIncrementalProfiled(next, tree)
			reuseTotalNS += uint64(prof.ReuseCursorNanos)
			parseTotalNS += uint64(prof.ReparseNanos)
			reusedSubtrees += prof.ReusedSubtrees
			reusedBytes += prof.ReusedBytes
			newNodesAllocated += prof.NewNodesAllocated
			singleStackTokens += prof.SingleStackTokens
			multiStackTokens += prof.MultiStackTokens
			if prof.MaxStacksSeen > maxStacksSeen {
				maxStacksSeen = prof.MaxStacksSeen
			}
		} else {
			tree, err = parser.ParseIncremental(next, tree)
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
		src, scratch = next, src
	}
	if statsEnabled {
		fmt.Printf(
			"STATS edits=%d edit_ns=%d reuse_ns=%d parse_ns=%d reused_subtrees=%d reused_bytes=%d new_nodes=%d single_tokens=%d multi_tokens=%d max_stacks=%d\n",
			b.N, editTotalNS, reuseTotalNS, parseTotalNS, reusedSubtrees, reusedBytes, newNodesAllocated, singleStackTokens, multiStackTokens, maxStacksSeen,
		)
	}
	tree.Release()
}

func BenchmarkGoParseIncrementalNoEdit(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))
	ts := mustGoTokenSource(b, src, lang)

	tree, err := parser.ParseWithTokenSource(src, ts)
	if err != nil {
		if tree != nil {
			tree.Release()
		}
		b.Fatalf("initial parse error: %v", err)
	}
	defer func() {
		if tree != nil {
			tree.Release()
		}
	}()
	if tree == nil || tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		ts.Reset(src)
		next, err := parser.ParseIncrementalWithTokenSource(src, tree, ts)
		if err != nil {
			if next != nil {
				next.Release()
			}
			b.Fatalf("incremental parse error: %v", err)
		}
		old := tree
		tree = next
		old.Release()
		if tree == nil || tree.RootNode() == nil {
			b.Fatal("incremental parse returned nil root")
		}
	}
}

func BenchmarkGoParseIncrementalNoEditDFA(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))

	tree, err := parser.Parse(src)
	if err != nil {
		if tree != nil {
			tree.Release()
		}
		b.Fatalf("initial parse error: %v", err)
	}
	defer func() {
		if tree != nil {
			tree.Release()
		}
	}()
	if tree == nil || tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		next, err := parser.ParseIncremental(src, tree)
		if err != nil {
			if next != nil {
				next.Release()
			}
			b.Fatalf("incremental parse error: %v", err)
		}
		old := tree
		tree = next
		old.Release()
		if tree == nil || tree.RootNode() == nil {
			b.Fatal("incremental parse returned nil root")
		}
	}
}

func BenchmarkGoParseIncrementalRandomSingleByteEdit(b *testing.B) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	src := makeGoBenchmarkSource(benchmarkFuncCount(b))
	sites := makeGoBenchmarkEditSites(src)
	if len(sites) == 0 {
		b.Fatal("could not find random edit sites")
	}

	ts := mustGoTokenSource(b, src, lang)
	tree, err := parser.ParseWithTokenSource(src, ts)
	if err != nil {
		b.Fatalf("initial parse error: %v", err)
	}
	if tree.RootNode() == nil {
		b.Fatal("initial parse returned nil root")
	}

	seed := uint32(0x9e3779b9)
	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	scratch := make([]byte, len(src))

	for i := 0; i < b.N; i++ {
		seed = seed*1664525 + 1013904223
		site := sites[int(seed%uint32(len(sites)))]
		next := prepareEditedBenchmarkSource(src, scratch, site.offset)

		edit := gotreesitter.InputEdit{
			StartByte:   uint32(site.offset),
			OldEndByte:  uint32(site.offset + 1),
			NewEndByte:  uint32(site.offset + 1),
			StartPoint:  site.start,
			OldEndPoint: site.end,
			NewEndPoint: site.end,
		}

		tree.Edit(edit)
		ts.Reset(next)
		old := tree
		tree, err = parser.ParseIncrementalWithTokenSource(next, tree, ts)
		if err != nil {
			b.Fatalf("incremental parse error: %v", err)
		}
		if tree.RootNode() == nil {
			b.Fatal("incremental parse returned nil root")
		}
		if old != tree {
			old.Release()
		}
		src, scratch = next, src
	}
	tree.Release()
}

func scratchHandOutGoSource(n int) []byte {
	var buf bytes.Buffer
	buf.WriteString("package p\n\n")
	for buf.Len() < n {
		buf.WriteString("func f(a, b int) int {\n\tif a > b {\n\t\treturn a - b\n\t}\n\treturn b - a\n}\n\n")
	}
	return buf.Bytes()
}

func scratchHandOutPythonSource(n int) []byte {
	var buf bytes.Buffer
	for buf.Len() < n {
		buf.WriteString("def f(a, b):\n    if a > b:\n        return a - b\n    return b - a\n\n")
	}
	return buf.Bytes()
}

func benchmarkScratchAlternating(b *testing.B, first, second *gotreesitter.Language, firstSrc, secondSrc []byte) {
	p1 := gotreesitter.NewParser(first)
	p2 := gotreesitter.NewParser(second)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tree, err := p1.Parse(firstSrc)
		if err != nil {
			b.Fatal(err)
		}
		tree.Release()
		tree, err = p2.Parse(secondSrc)
		if err != nil {
			b.Fatal(err)
		}
		tree.Release()
	}
}

// BenchmarkScratchAlternatingGoTinyJSON alternates a 20 KiB Go parse with a
// tiny JSON parse. Scratch that the Go parse keeps must stay available to the
// next Go parse; B/op and allocs/op must not rise.
func BenchmarkScratchAlternatingGoTinyJSON(b *testing.B) {
	benchmarkScratchAlternating(b, grammars.GoLanguage(), grammars.JsonLanguage(),
		scratchHandOutGoSource(20<<10), []byte(`{"a": [1, 2, 3], "b": {"c": true, "d": null}}`))
}

// BenchmarkScratchAlternatingGoPython alternates a 20 KiB Go parse with a
// 20 KiB Python parse.
func BenchmarkScratchAlternatingGoPython(b *testing.B) {
	benchmarkScratchAlternating(b, grammars.GoLanguage(), grammars.PythonLanguage(),
		scratchHandOutGoSource(20<<10), scratchHandOutPythonSource(20<<10))
}

func pointForOffset(src []byte, offset int) gotreesitter.Point {
	var pt gotreesitter.Point
	if offset > len(src) {
		offset = len(src)
	}
	for _, b := range src[:offset] {
		if b == '\n' {
			pt.Row++
			pt.Column = 0
		} else {
			pt.Column++
		}
	}
	return pt
}

func requireIncrementalDeepTreeMatchesFresh(t *testing.T, incremental, fresh *gotreesitter.Tree, lang *gotreesitter.Language) {
	t.Helper()
	incrementalInspection, err := benchfixtures.InspectGoTree(incremental.RootNode(), lang)
	if err != nil {
		t.Fatal(err)
	}
	freshInspection, err := benchfixtures.InspectGoTree(fresh.RootNode(), lang)
	if err != nil {
		t.Fatal(err)
	}
	if incrementalInspection.SHA256 != freshInspection.SHA256 {
		t.Fatalf("incremental/fresh deep tree mismatch: incremental=%s fresh=%s", incrementalInspection.SHA256, freshInspection.SHA256)
	}
}

func w1bStructuralDiff(lang *gotreesitter.Language, fresh, incr *gotreesitter.Node, path string) string {
	if fresh == nil || incr == nil {
		if fresh == incr {
			return ""
		}
		return fmt.Sprintf("%s: nil mismatch fresh=%v incr=%v", path, fresh != nil, incr != nil)
	}
	ft, it := fresh.Type(lang), incr.Type(lang)
	if ft != it {
		return fmt.Sprintf("%s: type %s != %s", path, ft, it)
	}
	cur := path + ">" + ft
	if fresh.StartByte() != incr.StartByte() || fresh.EndByte() != incr.EndByte() {
		return fmt.Sprintf("%s: span [%d,%d) != [%d,%d)", cur, fresh.StartByte(), fresh.EndByte(), incr.StartByte(), incr.EndByte())
	}
	if fresh.IsNamed() != incr.IsNamed() {
		return fmt.Sprintf("%s: named %v != %v", cur, fresh.IsNamed(), incr.IsNamed())
	}
	if fresh.IsMissing() != incr.IsMissing() {
		return fmt.Sprintf("%s: missing %v != %v", cur, fresh.IsMissing(), incr.IsMissing())
	}
	if fresh.ChildCount() != incr.ChildCount() {
		return fmt.Sprintf("%s: childCount %d != %d", cur, fresh.ChildCount(), incr.ChildCount())
	}
	for i := 0; i < fresh.ChildCount(); i++ {
		if d := w1bStructuralDiff(lang, fresh.Child(i), incr.Child(i), cur); d != "" {
			return d
		}
	}
	return ""
}
