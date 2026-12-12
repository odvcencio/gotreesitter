package engine

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestTreeExtraHandlesSaturate checks that the handle count stops at its
// maximum. Release must not free a saturated tree.
func TestTreeExtraHandlesSaturate(t *testing.T) {
	tree := &Tree{}
	for i := 0; i < int(maxTreeExtraHandles)+10; i++ {
		tree.retainUnchangedIncrementalResult()
	}
	if got := atomic.LoadUint32(&tree.extraHandles); got != maxTreeExtraHandles {
		t.Fatalf("extraHandles = %d, want %d", got, maxTreeExtraHandles)
	}
	for i := 0; i < 20; i++ {
		tree.Release()
	}
	if tree.released {
		t.Fatal("Release freed a saturated tree")
	}
	if got := atomic.LoadUint32(&tree.extraHandles); got != maxTreeExtraHandles {
		t.Fatalf("Release changed a saturated count to %d", got)
	}
}

// TestTreeRetainAfterReleaseDoesNothing checks that a released tree does not
// gain a handle.
func TestTreeRetainAfterReleaseDoesNothing(t *testing.T) {
	tree := &Tree{}
	tree.Release()
	tree.retainUnchangedIncrementalResult()
	if got := atomic.LoadUint32(&tree.extraHandles); got != 0 {
		t.Fatalf("released tree gained %d handles", got)
	}
}

// TestConcurrentUnchangedTreeHandles checks that concurrent unchanged
// incremental results each retain the shared old tree exactly once. The
// unchanged fast path in Parser.ParseIncremental returns
// retainUnchangedIncrementalResult, and a ParserPool may be used
// concurrently, so those retains race with each other (but not with Release).
func TestConcurrentUnchangedTreeHandles(t *testing.T) {
	const goroutines = 32
	for trial := 0; trial < 3; trial++ {
		lang := buildArithmeticLanguage()
		pool := NewParserPool(lang)
		src := []byte("1+2")
		oldTree, err := pool.Parse(src)
		if err != nil || oldTree == nil {
			t.Fatalf("trial %d: pool parse: tree=%v err=%v", trial, oldTree, err)
		}
		results := make([]*Tree, goroutines)
		errs := make([]error, goroutines)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < goroutines; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				p := pool.checkout()
				if p == nil {
					errs[idx] = errors.New("pool checkout returned nil parser")
					return
				}
				defer pool.release(p)
				results[idx] = oldTree.retainUnchangedIncrementalResult()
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
			t.Fatalf("trial %d: timed out waiting for concurrent retains", trial)
		}
		for i := range errs {
			if errs[i] != nil {
				t.Fatalf("trial %d goroutine %d: %v", trial, i, errs[i])
			}
			if results[i] != oldTree {
				t.Fatalf("trial %d goroutine %d: unchanged result is not the old tree", trial, i)
			}
		}
		if got := TreeExtraHandles(oldTree); got != goroutines {
			t.Fatalf("trial %d: extraHandles = %d, want %d", trial, got, goroutines)
		}
		oldTree.Release()
		for i := 0; i < goroutines-1; i++ {
			results[i].Release()
		}
		last := results[goroutines-1]
		if last == nil || last.RootNode() == nil {
			t.Fatalf("trial %d: last retained result was freed early", trial)
		}
		if got := last.RootNode().Text(src); got != "1+2" {
			t.Fatalf("trial %d: last retained result text = %q, want %q", trial, got, "1+2")
		}
		last.Release()
		if !oldTree.released {
			t.Fatal("final release did not release the tree")
		}
	}
}
