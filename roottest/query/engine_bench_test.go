package query_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/query"
)

func makeLargeJSONArraySource(n int) []byte {
	var sb strings.Builder
	sb.Grow(n * 6)
	sb.WriteByte('[')
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(i))
	}
	sb.WriteByte(']')
	return []byte(sb.String())
}

func makeGoHighlightBenchSource(nFuncs int) []byte {
	var sb strings.Builder
	sb.WriteString("package bench\n\nimport \"fmt\"\n\n")
	for i := 0; i < nFuncs; i++ {
		fmt.Fprintf(&sb, "// Function %d computes a value.\nfunc compute%d(x int, y string) (int, error) {\n", i, i)
		fmt.Fprintf(&sb, "\tif x <= 0 {\n\t\treturn 0, fmt.Errorf(\"bad %%s\", y)\n\t}\n")
		fmt.Fprintf(&sb, "\tsum := x + %d\n\tfor j := 0; j < 3; j++ {\n\t\tsum += j * x\n\t}\n\treturn sum, nil\n}\n\n", i)
	}
	return []byte(sb.String())
}

func BenchmarkQueryLargeArray_CurrentExecute(b *testing.B) {
	bundle, err := loadQueryLangBundle("json")
	if err != nil {
		b.Fatal(err)
	}
	src := makeLargeJSONArraySource(10000)
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	q, err := gotreesitter.NewQuery(`(array (_) @x)`, bundle.goLang)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if n := len(q.Execute(tree)); n != 10000 {
			b.Fatalf("got %d matches, want 10000", n)
		}
	}
}

func BenchmarkQueryLargeArray_CurrentNextMatch(b *testing.B) {
	bundle, err := loadQueryLangBundle("json")
	if err != nil {
		b.Fatal(err)
	}
	src := makeLargeJSONArraySource(10000)
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	q, err := gotreesitter.NewQuery(`(array (_) @x)`, bundle.goLang)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur := q.Exec(tree.RootNode(), bundle.goLang, src)
		n := 0
		for {
			if _, ok := cur.NextMatch(); !ok {
				break
			}
			n++
		}
		if n != 10000 {
			b.Fatalf("got %d matches, want 10000", n)
		}
	}
}

func BenchmarkQueryLargeArray_InternalQueryNextMatch(b *testing.B) {
	bundle, err := loadQueryLangBundle("json")
	if err != nil {
		b.Fatal(err)
	}
	src := makeLargeJSONArraySource(10000)
	tree, reader, err := parseCcoreTree(bundle, src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())

	q, compErr := query.Compile(bundle.qLang, `(array (_) @x)`)
	if compErr != nil {
		b.Fatal(compErr)
	}
	cur := query.NewCursor()
	// Warm up cursor buffers so steady-state traversal is measured.
	cur.Exec(q, reader, root)
	for {
		if _, ok := cur.NextMatch(); !ok {
			break
		}
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur.Exec(q, reader, root)
		n := 0
		for {
			if _, ok := cur.NextMatch(); !ok {
				break
			}
			n++
		}
		if n != 10000 {
			b.Fatalf("got %d matches, want 10000", n)
		}
	}
}

func BenchmarkQueryLargeArray_InternalQueryNextCapture(b *testing.B) {
	bundle, err := loadQueryLangBundle("json")
	if err != nil {
		b.Fatal(err)
	}
	src := makeLargeJSONArraySource(10000)
	tree, reader, err := parseCcoreTree(bundle, src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())

	q, compErr := query.Compile(bundle.qLang, `(array (_) @x)`)
	if compErr != nil {
		b.Fatal(compErr)
	}
	cur := query.NewCursor()
	cur.Exec(q, reader, root)
	for {
		if _, _, ok := cur.NextCapture(); !ok {
			break
		}
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur.Exec(q, reader, root)
		n := 0
		for {
			if _, _, ok := cur.NextCapture(); !ok {
				break
			}
			n++
		}
		if n != 10000 {
			b.Fatalf("got %d captures, want 10000", n)
		}
	}
}

func BenchmarkQueryGoHighlight_CurrentExecute(b *testing.B) {
	bundle, err := loadQueryLangBundle("go")
	if err != nil {
		b.Fatal(err)
	}
	src := makeGoHighlightBenchSource(100)
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	q, err := gotreesitter.NewQuery(bundle.entry.HighlightQuery, bundle.goLang)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if n := len(q.Execute(tree)); n == 0 {
			b.Fatal("no matches")
		}
	}
}

func BenchmarkQueryGoHighlight_CurrentNextMatch(b *testing.B) {
	bundle, err := loadQueryLangBundle("go")
	if err != nil {
		b.Fatal(err)
	}
	src := makeGoHighlightBenchSource(100)
	tree, err := gotreesitter.NewParser(bundle.goLang).Parse(src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	q, err := gotreesitter.NewQuery(bundle.entry.HighlightQuery, bundle.goLang)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur := q.Exec(tree.RootNode(), bundle.goLang, src)
		n := 0
		for {
			if _, ok := cur.NextMatch(); !ok {
				break
			}
			n++
		}
		if n == 0 {
			b.Fatal("no matches")
		}
	}
}

func BenchmarkQueryGoHighlight_InternalQueryNextMatch(b *testing.B) {
	bundle, err := loadQueryLangBundle("go")
	if err != nil {
		b.Fatal(err)
	}
	src := makeGoHighlightBenchSource(100)
	tree, reader, err := parseCcoreTree(bundle, src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())

	q, compErr := query.Compile(bundle.qLang, bundle.entry.HighlightQuery)
	if compErr != nil {
		b.Fatal(compErr)
	}
	cur := query.NewCursor()
	// Warm up cursor pool so steady-state traversal is measured.
	cur.Exec(q, reader, root)
	for {
		if _, ok := cur.NextMatchWithText(src); !ok {
			break
		}
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur.Exec(q, reader, root)
		n := 0
		for {
			if _, ok := cur.NextMatchWithText(src); !ok {
				break
			}
			n++
		}
		if n == 0 {
			b.Fatal("no matches")
		}
	}
}

func BenchmarkQueryGoHighlight_InternalQueryNextCapture(b *testing.B) {
	bundle, err := loadQueryLangBundle("go")
	if err != nil {
		b.Fatal(err)
	}
	src := makeGoHighlightBenchSource(100)
	tree, reader, err := parseCcoreTree(bundle, src)
	if err != nil {
		b.Fatal(err)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())

	q, compErr := query.Compile(bundle.qLang, bundle.entry.HighlightQuery)
	if compErr != nil {
		b.Fatal(compErr)
	}
	cur := query.NewCursor()
	cur.Exec(q, reader, root)
	for {
		if _, _, ok := cur.NextCaptureWithText(src); !ok {
			break
		}
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cur.Exec(q, reader, root)
		n := 0
		for {
			if _, _, ok := cur.NextCaptureWithText(src); !ok {
				break
			}
			n++
		}
		if n == 0 {
			b.Fatal("no matches")
		}
	}
}

// Keep ccore import explicit for reader type clarity.
var _ ccore.NodeReader
