package overlay

import (
	"sync"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

func TestLeafBytesRejectsHighBitEndByte(t *testing.T) {
	src := []byte("hello world")
	if got := leafBytes(src, leafInfo{startByte: 0, endByte: 1 << 31}); got != nil {
		t.Fatalf("leafBytes returned %q, want nil for out-of-bounds endByte", got)
	}
}

func TestStructdiffNodeRangeClampsOutOfBounds(t *testing.T) {
	src := []byte("a\nb")
	got := byteRangeAt(src, 0, len(src))
	if got.StartByte != 0 || got.EndByte != uint32(len(src)) {
		t.Fatalf("byteRangeAt = %+v, want [0,%d]", got, len(src))
	}
	if leafBytes(src, leafInfo{startByte: 0, endByte: 2}) == nil {
		t.Fatal("expected valid slice")
	}
}

func TestConcurrentPutFlattenCloseWithBorrowedTrees(t *testing.T) {
	lang := grammars.GoLanguage()
	doc1 := Document{Language: lang, Source: []byte("package p\nfunc a() {}\n")}
	doc2 := Document{Language: lang, Source: []byte("package p\nfunc b() {}\n")}

	for i := 0; i < 40; i++ {
		root := New()
		if err := root.Put("a.go", doc1); err != nil {
			t.Fatal(err)
		}
		if _, err := root.Tree("a.go"); err != nil {
			t.Fatal(err)
		}
		mid, err := root.Fork()
		if err != nil {
			t.Fatal(err)
		}
		// Borrow root's tree into mid.
		if _, err := mid.Tree("a.go"); err != nil {
			t.Fatal(err)
		}
		child, err := mid.Fork()
		if err != nil {
			t.Fatal(err)
		}
		// Borrow mid's tree into child.
		if _, err := child.Tree("a.go"); err != nil {
			t.Fatal(err)
		}

		// Close parent and mid while child stays alive.
		root.Close()
		mid.Close()

		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			if flat, err := child.Flatten(); err == nil && flat != nil {
				flat.Close()
			}
		}()
		go func() {
			defer wg.Done()
			_ = child.Put("a.go", doc2)
		}()
		go func() {
			defer wg.Done()
			child.Close()
		}()
		wg.Wait()
	}
}
