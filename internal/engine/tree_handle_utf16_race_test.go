package engine

import (
	"sync"
	"testing"
	"time"
)

// concurrentUnchangedResults runs call from goroutines goroutines released
// together and returns their trees. It fails on any call error or timeout.
func concurrentUnchangedResults(t *testing.T, goroutines int, call func() (*Tree, error)) []*Tree {
	t.Helper()
	results := make([]*Tree, goroutines)
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = call()
		}(i)
	}
	close(start)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for concurrent unchanged results")
	}
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if results[i] == nil {
			t.Fatalf("goroutine %d: nil tree", i)
		}
	}
	return results
}

// releaseRetainedResults drops the original handle plus every retained
// result handle, checking the last result stays alive until its release.
func releaseRetainedResults(t *testing.T, oldTree *Tree, results []*Tree) {
	t.Helper()
	oldTree.Release()
	for i := 0; i < len(results)-1; i++ {
		results[i].Release()
	}
	last := results[len(results)-1]
	if last == nil || last.RootNode() == nil {
		t.Fatal("last retained result was freed early")
	}
	last.Release()
}

func TestPoolParseIncrementalUTF16UnchangedConcurrent(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	units := utf16Units("1+2")
	oldTree, err := pool.ParseUTF16(units)
	if err != nil || oldTree == nil {
		t.Fatalf("pool ParseUTF16: tree=%v err=%v", oldTree, err)
	}
	const goroutines = 32
	results := concurrentUnchangedResults(t, goroutines, func() (*Tree, error) {
		return pool.ParseIncrementalUTF16(units, oldTree)
	})
	for i, got := range results {
		if got != oldTree {
			t.Fatalf("goroutine %d: unchanged result is not the old tree", i)
		}
	}
	if got := TreeExtraHandles(oldTree); got != goroutines {
		t.Fatalf("extraHandles = %d, want %d", got, goroutines)
	}
	releaseRetainedResults(t, oldTree, results)
}

func TestPoolParseWithUnchangedConcurrent(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	src := []byte("1+2")
	oldTree, err := pool.Parse(src)
	if err != nil || oldTree == nil {
		t.Fatalf("pool Parse: tree=%v err=%v", oldTree, err)
	}
	const goroutines = 16
	results := concurrentUnchangedResults(t, goroutines, func() (*Tree, error) {
		res, err := pool.ParseWith(src, WithOldTree(oldTree))
		if err != nil {
			return nil, err
		}
		return res.Tree, nil
	})
	for i, got := range results {
		if got != oldTree {
			t.Fatalf("goroutine %d: unchanged result is not the old tree", i)
		}
	}
	if got := TreeExtraHandles(oldTree); got != goroutines {
		t.Fatalf("extraHandles = %d, want %d", got, goroutines)
	}
	releaseRetainedResults(t, oldTree, results)
}

func TestPoolParseIncrementalUTF16FromUTF8TreeReturnsNewTree(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	src := []byte("1+2")
	oldTree, err := pool.Parse(src)
	if err != nil || oldTree == nil {
		t.Fatalf("pool Parse: tree=%v err=%v", oldTree, err)
	}
	defer oldTree.Release()
	units := utf16Units("1+2")
	tree, err := pool.ParseIncrementalUTF16(units, oldTree)
	if err != nil || tree == nil {
		t.Fatalf("pool ParseIncrementalUTF16: tree=%v err=%v", tree, err)
	}
	defer tree.Release()
	if tree == oldTree {
		t.Fatal("unchanged UTF-8 old tree returned itself for a UTF-16 reparse")
	}
	if got := oldTree.SourceEncoding(); got != InputEncodingUTF8 {
		t.Fatalf("old tree sourceEncoding = %v, want %v", got, InputEncodingUTF8)
	}
	if got := tree.SourceEncoding(); got != InputEncodingUTF16 {
		t.Fatalf("new tree sourceEncoding = %v, want %v", got, InputEncodingUTF16)
	}
	assertUTF16UnitsEqual(t, tree.SourceUTF16(), units)
	if got := oldTree.RootNode().Text(src); got != "1+2" {
		t.Fatalf("old tree root text = %q, want %q", got, "1+2")
	}
}

func TestPoolParseIncrementalUTF16DifferentUnitsSameUTF8ReturnsNewTree(t *testing.T) {
	lang := buildArithmeticLanguage()
	pool := NewParserPool(lang)
	oldUnits := []uint16{0xD800} // lone lead surrogate, encodes to U+FFFD
	oldTree, err := pool.ParseUTF16(oldUnits)
	if err != nil || oldTree == nil {
		t.Fatalf("pool ParseUTF16: tree=%v err=%v", oldTree, err)
	}
	defer oldTree.Release()
	newUnits := []uint16{0xFFFD}
	tree, err := pool.ParseIncrementalUTF16(newUnits, oldTree)
	if err != nil || tree == nil {
		t.Fatalf("pool ParseIncrementalUTF16: tree=%v err=%v", tree, err)
	}
	defer tree.Release()
	if tree == oldTree {
		t.Fatal("old tree returned itself for different UTF-16 units with the same UTF-8")
	}
	assertUTF16UnitsEqual(t, oldTree.SourceUTF16(), oldUnits)
	assertUTF16UnitsEqual(t, tree.SourceUTF16(), newUnits)
}
