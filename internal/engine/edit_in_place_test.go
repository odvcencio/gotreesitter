package engine_test

import (
	"math/rand"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// TestEditInPlaceAcrossGrammars makes the same keystrokes on two trees of every
// grammar. Nobody shares the first tree, so Tree.Edit writes into it. The second
// shares its nodes with a tree that the caller holds, a copy or the tree from
// before the last reparse, so Tree.Edit copies what they share. Both must have the
// same records after each edit, hidden nodes included, and after each reparse,
// with the same amount of work, and the held tree must stay as it was.
func TestEditInPlaceAcrossGrammars(t *testing.T) {
	texts := []string{"", " ", "\n", "x", "0", "\"", "}\n", "word "}
	languages, inPlace, copied := 0, 0, 0
	for i, entry := range grammars.AllLanguages() {
		if raceEnabled && i%8 != 0 {
			continue
		}
		lang := entry.Language()
		src := []byte(grammars.ParseSmokeSample(entry.Name))
		if lang == nil || len(src) == 0 {
			t.Errorf("%s: no language or no sample: the test would compare nothing", entry.Name)
			continue
		}
		languages++
		records := func(tree *gts.Tree) uint64 {
			hash, rows := bind.CompactRecords(tree, nil)
			if rows == 0 {
				t.Fatalf("%s: the tree has no core records", entry.Name)
			}
			return hash
		}
		parser := ccoreRouteParser(lang)
		parse := func(src []byte, old *gts.Tree) *gts.Tree {
			tree, err := parser.ParseIncremental(src, old)
			if old == nil {
				tree, err = parser.Parse(src)
			}
			if err != nil || tree == nil {
				t.Fatalf("%s: parse: %v", entry.Name, err)
			}
			return tree
		}
		alone, shared := parse(src, nil), parse(src, nil)
		held := shared.Copy()
		rng := rand.New(rand.NewSource(int64(i)))
		for step := range 8 {
			start := rng.Intn(len(src) + 1)
			end := min(len(src), start+rng.Intn(4))
			text := texts[rng.Intn(len(texts))]
			next := append(append(append([]byte(nil), src[:start]...), text...), src[end:]...)
			edit := gts.InputEdit{
				StartByte: uint32(start), OldEndByte: uint32(end), NewEndByte: uint32(start + len(text)),
				StartPoint: ccorePoint(src, start), OldEndPoint: ccorePoint(src, end), NewEndPoint: ccorePoint(next, start+len(text)),
			}
			before := records(held)
			alone.Edit(edit)
			shared.Edit(edit)
			if CcoreTestCoreTree(alone).LastEditRecords() == 0 {
				inPlace++
			} else {
				copied++
			}
			if got, want := records(alone), records(shared); got != want {
				t.Errorf("%s step %d: edit %+v: the edit in place and the copying edit give different records", entry.Name, step, edit)
			}
			if records(held) != before {
				t.Errorf("%s step %d: edit %+v changed a tree that the caller holds", entry.Name, step, edit)
			}
			nextAlone, nextShared := parse(next, alone), parse(next, shared)
			if got, want := records(nextAlone), records(nextShared); got != want {
				t.Errorf("%s step %d: edit %+v: the reparses give different records", entry.Name, step, edit)
			}
			if got, want := nextAlone.ParseRuntime(), nextShared.ParseRuntime(); got.TokensConsumed != want.TokensConsumed || got.Iterations != want.Iterations {
				t.Errorf("%s step %d: edit %+v: the reparse after the edit in place takes %d tokens and %d steps, the other %d and %d",
					entry.Name, step, edit, got.TokensConsumed, got.Iterations, want.TokensConsumed, want.Iterations)
			}
			alone.Release()
			held.Release()
			if held = shared; step%2 == 0 {
				held = nextShared.Copy()
				shared.Release()
			}
			alone, shared, src = nextAlone, nextShared, next
		}
		for _, tree := range []*gts.Tree{alone, shared, held} {
			tree.Release()
		}
	}
	// Only an edit that a shortcut of the next parse can serve is copied although
	// nobody shares the tree.
	if inPlace < 4*languages || copied == 0 {
		t.Errorf("%d edits in place and %d copied in %d languages: the test compares too little", inPlace, copied, languages)
	}
	t.Logf("%d languages, %d edits in place, %d copied for a shortcut", languages, inPlace, copied)
}
