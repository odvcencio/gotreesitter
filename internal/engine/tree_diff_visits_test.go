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
	ccoreTablesMu.Lock()
	st := ccoreLanguageTablesForLocked(lang)
	ccoreTablesMu.Unlock()
	visits := func(n int) uint64 {
		var count uint64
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
			tables := *tree.owner.rd.T
			tables.ChildVisitsForTest = &count
			tree.owner.rd.T = &tables
			return tree
		}
		prefix := "[" + strings.Repeat("0,", n/2)
		suffix := strings.Repeat(",0", n-n/2-1) + "]"
		oldTree := parse(prefix + "10" + suffix)
		defer oldTree.Release()
		newTree := parse(prefix + "[]" + suffix)
		defer newTree.Release()
		count = 0
		ranges, ok := coreDiffChangedRanges(oldTree, newTree)
		if !ok || len(ranges) != 1 || ranges[0].StartByte != uint32(len(prefix)) || ranges[0].EndByte != uint32(len(prefix)+2) || count < uint64(4*n) {
			t.Fatalf("n=%d direct=%t ranges=%v visits=%d", n, ok, ranges, count)
		}
		return count
	}
	small, large := visits(1250), visits(5000)
	if large >= 8*small || large > 16*5000 {
		t.Fatalf("sibling visits for 1250 and 5000 elements: %d and %d", small, large)
	}
}
