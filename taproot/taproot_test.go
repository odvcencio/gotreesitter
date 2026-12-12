package taproot_test

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/taproot"
)

// tinyGrammar builds a minimal grammar: a program is exactly
// "identifier ; identifier". Valid: "a ; b". Invalid: "a b" (missing ';').
// The mandatory semicolon ensures predictable MISSING/ERROR nodes.
func tinyGrammar() *grammargen.Grammar {
	g := grammargen.NewGrammar("tiny")
	g.Define("program", grammargen.Seq(
		grammargen.Field("first", grammargen.Sym("identifier")),
		grammargen.Str(";"),
		grammargen.Field("second", grammargen.Sym("identifier")),
	))
	g.Define("identifier", grammargen.Token(grammargen.Repeat1(grammargen.Pat(`[a-zA-Z_]`))))
	g.SetExtras(grammargen.Pat(`[ \t\r\n]+`))
	g.SetWord("identifier")
	return g
}

// TestLanguageCachesOnce checks that Language() returns the same *Language
// pointer on repeated calls and invokes build exactly once.
func TestLanguageCachesOnce(t *testing.T) {
	calls := 0
	build := func() *grammargen.Grammar {
		calls++
		return tinyGrammar()
	}

	l1, err := taproot.Language("cachetest", build)
	if err != nil {
		t.Fatalf("first Language call failed: %v", err)
	}
	if l1 == nil {
		t.Fatal("Language returned nil")
	}

	l2, err := taproot.Language("cachetest", build)
	if err != nil {
		t.Fatalf("second Language call failed: %v", err)
	}
	if l1 != l2 {
		t.Error("Language did not return cached pointer on second call")
	}
	if calls != 1 {
		t.Errorf("build invoked %d times; want 1", calls)
	}
}

func TestLanguageFromBlobUsesBlobWithoutBuild(t *testing.T) {
	_, blob, err := grammargen.GenerateLanguageAndBlob(tinyGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguageAndBlob: %v", err)
	}

	calls := 0
	lang, err := taproot.LanguageFromBlob("blobtest", blob, func() *grammargen.Grammar {
		calls++
		return tinyGrammar()
	})
	if err != nil {
		t.Fatalf("LanguageFromBlob: %v", err)
	}
	if lang == nil {
		t.Fatal("LanguageFromBlob returned nil")
	}
	if calls != 0 {
		t.Errorf("build invoked %d times; want 0", calls)
	}

	root, w, err := taproot.ParseFromBlob("blobparse", blob, nil, []byte("hello ; world"))
	if err != nil {
		t.Fatalf("ParseFromBlob: %v", err)
	}
	if root == nil || w == nil {
		t.Fatalf("ParseFromBlob returned root=%v walker=%v", root, w)
	}
}

func TestLanguageFromBlobFallsBackToBuild(t *testing.T) {
	calls := 0
	lang, err := taproot.LanguageFromBlob("blobfallback", []byte("not a language blob"), func() *grammargen.Grammar {
		calls++
		return tinyGrammar()
	})
	if err != nil {
		t.Fatalf("LanguageFromBlob fallback: %v", err)
	}
	if lang == nil {
		t.Fatal("LanguageFromBlob fallback returned nil")
	}
	if calls != 1 {
		t.Errorf("build invoked %d times; want 1", calls)
	}
}

// TestParseValid checks that valid source parses without error and returns a
// walkable root.
func TestParseValid(t *testing.T) {
	root, w, err := taproot.Parse("tinyvalid", tinyGrammar, []byte("hello ; world"))
	if err != nil {
		t.Fatalf("Parse returned unexpected error: %v", err)
	}
	if root == nil {
		t.Fatal("Parse returned nil root")
	}
	if w == nil {
		t.Fatal("Parse returned nil Walker")
	}
	// Check that Walker.Type works on the root node.
	typ := w.Type(root)
	if typ == "" {
		t.Error("Walker.Type returned empty string for root")
	}
}

// TestParseInvalid checks that broken source returns a non-nil error whose
// message includes a line:col position and "expected" or "near".
func TestParseInvalid(t *testing.T) {
	// Missing semicolon between the two identifiers triggers an ERROR/MISSING node.
	root, w, err := taproot.Parse("tinyinvalid", tinyGrammar, []byte("hello world"))
	if err == nil {
		t.Fatal("expected error from broken source, got nil")
	}
	msg := err.Error()
	// Must contain a line:col reference.
	if !strings.Contains(msg, ":") {
		t.Errorf("error message %q does not contain ':' (expected line:col)", msg)
	}
	// Must contain "expected" (missing token) or "near" (error token).
	if !strings.Contains(msg, "expected") && !strings.Contains(msg, "near") {
		t.Errorf("error message %q contains neither 'expected' nor 'near'", msg)
	}
	// root and walker should still be returned even on error.
	if root == nil {
		t.Error("Parse should return root node even on syntax error")
	}
	if w == nil {
		t.Error("Parse should return walker even on syntax error")
	}
}

// TestWalkerPos checks that Pos returns 1-based line and column.
func TestWalkerPos(t *testing.T) {
	src := []byte("hello ; world")
	root, w, err := taproot.Parse("tinypos", tinyGrammar, src)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	// Use the "first" field (the first identifier) to test Pos.
	child := w.Field(root, "first")
	if child == nil {
		t.Skip("no 'first' field to test Pos on")
	}
	line, col := w.Pos(child)
	if line < 1 {
		t.Errorf("Pos line = %d; want >= 1", line)
	}
	if col < 1 {
		t.Errorf("Pos col = %d; want >= 1", col)
	}
}

// TestWalkerText checks that Walker.Text and Walker.Field return correct values.
func TestWalkerText(t *testing.T) {
	src := []byte("hello ; world")
	root, w, err := taproot.Parse("tinytxt", tinyGrammar, src)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	// The program's "first" field is the first identifier.
	firstNode := w.Field(root, "first")
	if firstNode == nil {
		t.Fatal("Field(root, 'first') returned nil")
	}
	got := w.Text(firstNode)
	if got != "hello" {
		t.Errorf("Text(first) = %q; want %q", got, "hello")
	}
	// The program's "second" field is the second identifier.
	secondNode := w.Field(root, "second")
	if secondNode == nil {
		t.Fatal("Field(root, 'second') returned nil")
	}
	got2 := w.Text(secondNode)
	if got2 != "world" {
		t.Errorf("Text(second) = %q; want %q", got2, "world")
	}
}

func TestWalkerChildByType(t *testing.T) {
	src := []byte("hello ; world")
	root, w, err := taproot.Parse("tinychildbytype", tinyGrammar, src)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}

	child := w.ChildByType(root, "identifier")
	if child == nil {
		t.Fatal("ChildByType(root, identifier) returned nil")
	}
	if got := w.Text(child); got != "hello" {
		t.Errorf("ChildByType text = %q; want hello", got)
	}
	if missing := w.ChildByType(root, "does_not_exist"); missing != nil {
		t.Errorf("ChildByType(root, does_not_exist) = %v; want nil", missing)
	}
}

// TestLanguageNestedGeneration checks that a builder for one grammar may
// generate a different grammar: generation must not run under the global
// cache lock, whether the inner grammar is already cached or not.
func TestLanguageNestedGeneration(t *testing.T) {
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	run := func(t *testing.T, label string, preCacheB bool) {
		t.Helper()
		aName := "nested-a-" + label + "-" + suffix
		bName := "nested-b-" + label + "-" + suffix
		var bBuilds atomic.Int32
		buildB := func() *grammargen.Grammar {
			bBuilds.Add(1)
			return tinyGrammar()
		}
		if preCacheB {
			if _, err := taproot.Language(bName, buildB); err != nil {
				t.Fatalf("pre-cache Language(%q): %v", bName, err)
			}
		}
		var innerLang *gts.Language
		var innerErr error
		buildA := func() *grammargen.Grammar {
			innerLang, innerErr = taproot.Language(bName, buildB)
			return tinyGrammar()
		}
		type result struct {
			lang *gts.Language
			err  error
		}
		ch := make(chan result, 1)
		go func() {
			lang, err := taproot.Language(aName, buildA)
			ch <- result{lang, err}
		}()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatalf("outer Language(%q) failed: %v (inner err: %v)", aName, r.err, innerErr)
			}
			if r.lang == nil {
				t.Fatal("outer Language returned nil language")
			}
			if innerErr != nil {
				t.Fatalf("nested Language(%q) failed: %v", bName, innerErr)
			}
			if innerLang == nil {
				t.Fatal("nested Language returned nil language")
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("outer Language(%q) did not finish within 5s (preCacheB=%v): builder appears to run under the global cache lock", aName, preCacheB)
		}
		if got := bBuilds.Load(); got != 1 {
			t.Errorf("buildB invoked %d times; want 1", got)
		}
	}
	t.Run("cachedB", func(t *testing.T) { run(t, "cached", true) })
	t.Run("uncachedB", func(t *testing.T) { run(t, "uncached", false) })
}

// TestLanguageConcurrentGenerationOnce checks that concurrent callers for one
// name run the builder exactly once, all receive the same language pointer,
// and a failed generation caches its error (never a false (nil, nil)).
func TestLanguageConcurrentGenerationOnce(t *testing.T) {
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	name := "concurrent-once-" + suffix
	var calls atomic.Int32
	build := func() *grammargen.Grammar {
		calls.Add(1)
		return tinyGrammar()
	}
	const n = 16
	langs := make([]*gts.Language, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			langs[i], errs[i] = taproot.Language(name, build)
		}(i)
	}
	close(start)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent Language calls did not finish within 10s")
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d: unexpected error: %v", i, errs[i])
		}
		if langs[i] == nil {
			t.Fatalf("caller %d: nil language", i)
		}
		if langs[i] != langs[0] {
			t.Errorf("caller %d: got %p, want shared pointer %p", i, langs[i], langs[0])
		}
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("builder invoked %d times; want 1", got)
	}
	// Cached-error check: a missing builder caches its error; a later call
	// with a working builder must still see that error, not (nil, nil), and
	// must not invoke the new builder.
	errName := "concurrent-err-" + suffix
	lang, err := taproot.Language(errName, nil)
	if err == nil {
		t.Fatal("Language with nil builder: got nil error, want cached failure")
	}
	if lang != nil {
		t.Errorf("Language with nil builder: got lang %v, want nil", lang)
	}
	var errCalls atomic.Int32
	lang2, err2 := taproot.Language(errName, func() *grammargen.Grammar {
		errCalls.Add(1)
		return tinyGrammar()
	})
	if err2 == nil {
		t.Fatal("second Language after cached error: got nil error, want cached failure")
	}
	if lang2 != nil {
		t.Errorf("second Language after cached error: got lang %v, want nil", lang2)
	}
	if got := errCalls.Load(); got != 0 {
		t.Errorf("builder invoked %d times after cached error; want 0", got)
	}
}

// TestLanguageBuilderPanicCachesError checks that a panic in the builder (or
// in generation) propagates to the first caller and does not leave a false
// (nil, nil) success cached for later callers: sync.Once considers itself
// done even when its function panics, so the preset error must survive.
func TestLanguageBuilderPanicCachesError(t *testing.T) {
	name := "builder-panic-" + fmt.Sprintf("%d", time.Now().UnixNano())
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_, _ = taproot.Language(name, func() *grammargen.Grammar {
			panic("builder boom")
		})
	}()
	if !panicked {
		t.Fatal("Language with panicking builder: got no panic, want panic propagation")
	}
	var calls atomic.Int32
	lang, err := taproot.Language(name, func() *grammargen.Grammar {
		calls.Add(1)
		return tinyGrammar()
	})
	if lang == nil && err == nil {
		t.Fatal("second Language after builder panic returned (nil, nil); want cached non-nil error")
	}
	if err == nil {
		t.Fatal("second Language after builder panic: got nil error, want cached failure")
	}
	if lang != nil {
		t.Errorf("second Language after builder panic: got lang %v, want nil", lang)
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("builder invoked %d times after cached panic error; want 0", got)
	}
}
