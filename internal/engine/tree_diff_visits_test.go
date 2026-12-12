package engine

import (
	"os"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func TestCoreDiffSiblingVisits(t *testing.T) {
	blob, err := os.ReadFile("../../grammars/grammar_blobs/json.bin")
	if err != nil {
		t.Fatal(err)
	}
	lang, err := LoadLanguage(blob)
	if err != nil {
		t.Fatal(err)
	}
	// Not parallel: this installs the package-level coreDiffVisitHook and
	// other tests that diff must not run concurrently with it. The core
	// diff reads children only through (*coreDiffChildren).read, which
	// reports every visible child it materializes to the hook (there are
	// no rd.Child(i) calls left in the core diff path to count).
	var diffVisits uint64
	coreDiffVisitHook = func(n int) { diffVisits += uint64(n) }
	t.Cleanup(func() { coreDiffVisitHook = nil })
	ccoreTablesMu.Lock()
	st := ccoreLanguageTablesForLocked(lang)
	ccoreTablesMu.Unlock()
	visits := func(n int) uint64 {
		parse := func(text string) *Tree {
			t.Helper()
			p, err := st.get(lang)
			if err != nil {
				t.Fatal(err)
			}
			src := []byte(text)
			ct, stop := p.Parse(src)
			if stop != "" || ct == nil || ct.Root() == 0 {
				t.Fatalf("JSON parse failed: %s", stop)
			}
			var end ccoreConvEnd
			tree := ccorePublishTree(ct, src, lang, st, &ccore.Ledger{}, &end)
			if tree == nil || tree.RootNode().HasError() {
				t.Fatal("expected clean JSON")
			}
			return tree
		}
		prefix := "[" + strings.Repeat("0,", n/2)
		suffix := strings.Repeat(",0", n-n/2-1) + "]"
		oldTree := parse(prefix + "10" + suffix)
		defer oldTree.Release()
		newTree := parse(prefix + "[]" + suffix)
		defer newTree.Release()
		diffVisits = 0
		ranges, ok := coreDiffChangedRanges(oldTree, newTree)
		count := diffVisits
		if !ok || len(ranges) != 1 || ranges[0].StartByte != uint32(len(prefix)) || ranges[0].EndByte != uint32(len(prefix)+2) || count < uint64(4*n) {
			t.Fatalf("n=%d direct=%t ranges=%v visits=%d", n, ok, ranges, count)
		}
		return count
	}
	small, large := visits(1250), visits(5000)
	t.Logf("core diff child visits: 1250 elements %d, 5000 elements %d", small, large)
	if 2*large > 9*small {
		t.Fatalf("sibling visits grew super-linearly for 1250 and 5000 elements: %d and %d", small, large)
	}
}

// TestCoreDiffChildListAllocs pins that the child-list prefix scan allocates
// nothing per compared child: the scratch child buffers are reused across
// structurally-equal siblings, so the allocation count for one diff does not
// grow with the number of elements. The new tree carries one extra element,
// so the array comparison goes through diffCoreChildLists, whose prefix scan
// compares every equal object pairwise.
func TestCoreDiffChildListAllocs(t *testing.T) {
	blob, err := os.ReadFile("../../grammars/grammar_blobs/json.bin")
	if err != nil {
		t.Fatal(err)
	}
	lang, err := LoadLanguage(blob)
	if err != nil {
		t.Fatal(err)
	}
	ccoreTablesMu.Lock()
	st := ccoreLanguageTablesForLocked(lang)
	ccoreTablesMu.Unlock()
	parse := func(text string) *Tree {
		t.Helper()
		p, err := st.get(lang)
		if err != nil {
			t.Fatal(err)
		}
		src := []byte(text)
		ct, stop := p.Parse(src)
		if stop != "" || ct == nil || ct.Root() == 0 {
			t.Fatalf("JSON parse failed: %s", stop)
		}
		var end ccoreConvEnd
		tree := ccorePublishTree(ct, src, lang, st, &ccore.Ledger{}, &end)
		if tree == nil || tree.RootNode().HasError() {
			t.Fatal("expected clean JSON")
		}
		return tree
	}
	array := func(n int, extra bool) string {
		const obj = `{"k":0}`
		var b strings.Builder
		b.WriteByte('[')
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(obj)
		}
		if extra {
			b.WriteString("," + obj)
		}
		b.WriteByte(']')
		return b.String()
	}
	allocs := func(n int) float64 {
		oldTree := parse(array(n, false))
		defer oldTree.Release()
		newTree := parse(array(n, true))
		defer newTree.Release()
		if ranges, ok := coreDiffChangedRanges(oldTree, newTree); !ok || len(ranges) == 0 {
			t.Fatalf("n=%d direct=%t ranges=%v, want a changed range", n, ok, ranges)
		}
		return testing.AllocsPerRun(10, func() {
			_, _ = coreDiffChangedRanges(oldTree, newTree)
		})
	}
	small, large := allocs(500), allocs(2000)
	if large > small+10 {
		t.Fatalf("allocs per diff grew with element count: 500 elements %v, 2000 elements %v", small, large)
	}
}
