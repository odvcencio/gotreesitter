package engine

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestParserPoolParseConcurrent(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	src := []byte("1 + 2 + 3 + 4")

	const workers = 16
	const iters = 64

	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				tree, err := pool.Parse(src)
				if err != nil {
					errs <- err
					return
				}
				if tree == nil || tree.RootNode() == nil {
					errs <- fmt.Errorf("nil parse tree")
					return
				}
				if tree.RootNode().HasError() {
					errs <- fmt.Errorf("unexpected parse error: %s", tree.RootNode().SExpr(lang))
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent parse failed: %v", err)
	}
}

func TestParserPoolAppliesParseWorkLimits(t *testing.T) {
	limits := ParseWorkLimits{
		IterationLimit: 1,
		NodeLimit:      1_000,
	}
	pool := NewParserPool(buildArithmeticLanguage(), WithParserPoolParseWorkLimits(limits))

	for run := 0; run < 2; run++ {
		tree, err := pool.Parse([]byte("1+2+3+4"))
		if err != nil {
			t.Fatalf("run %d: Parse error: %v", run, err)
		}
		if tree == nil {
			t.Fatalf("run %d: Parse returned nil tree", run)
		}
		runtime := tree.ParseRuntime()
		tree.Release()
		if runtime.StopReason != ParseStopIterationLimit {
			t.Fatalf("run %d: StopReason = %q, want %q (%s)", run, runtime.StopReason, ParseStopIterationLimit, runtime.Summary())
		}
		if runtime.IterationLimit != limits.IterationLimit || runtime.NodeLimit != limits.NodeLimit {
			t.Fatalf("run %d: resolved limits = iterations:%d nodes:%d, want %+v", run, runtime.IterationLimit, runtime.NodeLimit, limits)
		}
	}

	parser := pool.checkout()
	if got := parser.ParseWorkLimits(); got != limits {
		t.Fatalf("checked-out ParseWorkLimits = %+v, want %+v", got, limits)
	}
	parser.SetParseWorkLimits(ParseWorkLimits{NodeLimit: 7})
	pool.release(parser)
	parser = pool.checkout()
	if got := parser.ParseWorkLimits(); got != limits {
		t.Fatalf("reused ParseWorkLimits = %+v, want %+v", got, limits)
	}
	pool.release(parser)
}

func TestParserPoolParseWithTokenSource(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	src := []byte("1+2+3")

	ts := &testLexerTokenSource{lexer: NewLexer(lang.lexStates(), src)}

	tree, err := pool.ParseWithTokenSource(src, ts)
	if err != nil {
		t.Fatalf("ParseWithTokenSource failed: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("ParseWithTokenSource returned nil tree")
	}
	if tree.RootNode().HasError() {
		t.Fatalf("expected parse without errors, got: %s", tree.RootNode().SExpr(lang))
	}
}

func TestParserPoolParseUTF16Conveniences(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	source := utf16Units("1+2+3")

	tree, err := pool.ParseUTF16(source)
	if err != nil {
		t.Fatalf("ParseUTF16 failed: %v", err)
	}
	if got, want := tree.SourceEncoding(), InputEncodingUTF16; got != want {
		t.Fatalf("SourceEncoding = %s, want %s", got, want)
	}
	if got, want := tree.RootNode().Text(tree.Source()), "1+2+3"; got != want {
		t.Fatalf("ParseUTF16 root text = %q, want %q", got, want)
	}

	byteTree, err := pool.ParseUTF16Bytes(utf16BytesForTest(t, "1+2+3", UTF16LittleEndian), UTF16LittleEndian)
	if err != nil {
		t.Fatalf("ParseUTF16Bytes failed: %v", err)
	}
	if got, want := byteTree.RootNode().SExpr(lang), tree.RootNode().SExpr(lang); got != want {
		t.Fatalf("ParseUTF16Bytes SExpr = %q, want %q", got, want)
	}
}

func TestParserPoolParseUTF16TokenSourceFactoryConveniences(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	seedParser := NewParser(lang)
	factory := dfaTokenSourceFactoryForTest(t, seedParser)

	oldSource := utf16Units("1+2")
	oldTree, err := pool.ParseUTF16WithTokenSourceFactory(oldSource, factory)
	if err != nil {
		t.Fatalf("ParseUTF16WithTokenSourceFactory failed: %v", err)
	}

	newSource := utf16Units("1+3")
	if ok := oldTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, newSource); !ok {
		t.Fatal("EditUTF16 returned false")
	}
	incrTree, err := pool.ParseIncrementalUTF16WithTokenSourceFactory(newSource, oldTree, factory)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16WithTokenSourceFactory failed: %v", err)
	}
	if got, want := incrTree.RootNode().Text(incrTree.Source()), "1+3"; got != want {
		t.Fatalf("incremental UTF16 factory root text = %q, want %q", got, want)
	}

	byteTree, err := pool.ParseUTF16BytesWithTokenSourceFactory(utf16BytesForTest(t, "1+3", UTF16BigEndian), UTF16BigEndian, factory)
	if err != nil {
		t.Fatalf("ParseUTF16BytesWithTokenSourceFactory failed: %v", err)
	}
	if got, want := byteTree.RootNode().SExpr(lang), incrTree.RootNode().SExpr(lang); got != want {
		t.Fatalf("ParseUTF16BytesWithTokenSourceFactory SExpr = %q, want %q", got, want)
	}

	if ok := incrTree.EditUTF16(UTF16Edit{
		StartCodeUnit:  2,
		OldEndCodeUnit: 3,
		NewEndCodeUnit: 3,
	}, utf16Units("1+4")); !ok {
		t.Fatal("second EditUTF16 returned false")
	}
	byteIncrTree, err := pool.ParseIncrementalUTF16BytesWithTokenSourceFactory(utf16BytesForTest(t, "1+4", UTF16BigEndian), incrTree, UTF16BigEndian, factory)
	if err != nil {
		t.Fatalf("ParseIncrementalUTF16BytesWithTokenSourceFactory failed: %v", err)
	}
	if got, want := byteIncrTree.RootNode().Text(byteIncrTree.Source()), "1+4"; got != want {
		t.Fatalf("incremental UTF16 byte factory root text = %q, want %q", got, want)
	}
}

func TestParserPoolAppliesLoggerOption(t *testing.T) {
	lang := buildArithmeticLanguage()
	var logCount atomic.Int64
	pool := NewParserPool(
		lang,
		WithParserPoolLogger(func(kind ParserLogType, msg string) {
			logCount.Add(1)
		}),
	)

	if _, err := pool.Parse([]byte("1+2")); err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if logCount.Load() == 0 {
		t.Fatal("expected parser logger to receive at least one log")
	}
}

func TestParserPoolResetsProgressCallback(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)

	var calls atomic.Int64
	parser := pool.checkout()
	parser.SetProgressCallback(func(ParseState) bool {
		calls.Add(1)
		return false
	})
	if parser.progressCallback() == nil {
		t.Fatal("expected progress callback to be installed on checked-out parser")
	}
	pool.release(parser)
	if parser.progressCallback() != nil {
		t.Fatal("progress callback was not scrubbed when parser was released to the pool")
	}

	if _, err := pool.Parse([]byte("1+2+3")); err != nil {
		t.Fatalf("Parse after releasing parser with progress callback failed: %v", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("stale progress callback invoked %d times via pooled Parse, want 0", got)
	}

	parser = pool.checkout()
	if parser.progressCallback() != nil {
		t.Fatal("progress callback leaked into a subsequent pooled checkout")
	}
	pool.release(parser)
}
