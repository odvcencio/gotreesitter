package ccore_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// C edits a tree in place when no other tree shares the nodes on the path of
// the edit (C/subtree.c:285 ts_subtree_make_mut). These tests hold that route
// against the edit that copies the path; a live Copy of a tree forces the copy.

// allRecords is every field of every node of tr, in document order.
func allRecords(p *ccore.Parser, tr *ccore.Tree) string {
	var b strings.Builder
	p.Records(tr, &b)
	return b.String()
}

// point is the row and column of byte i of src.
func point(src string, i int) (row, col uint32) {
	head := src[:i]
	return uint32(strings.Count(head, "\n")), uint32(i - 1 - strings.LastIndexByte(head, '\n'))
}

// textEdit replaces src[start:oldEnd] by text and describes the change.
func textEdit(src string, start, oldEnd int, text string) (string, ccore.Edit) {
	next := src[:start] + text + src[oldEnd:]
	e := ccore.Edit{StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(start + len(text))}
	e.StartRow, e.StartCol = point(src, start)
	e.OldEndRow, e.OldEndCol = point(src, oldEnd)
	e.NewEndRow, e.NewEndCol = point(next, start+len(text))
	return next, e
}

// changesAt are the changes that the tests make at byte i of src.
func changesAt(src string, i int) [][2]any {
	type change = [2]any // the end of the replaced text, the new text
	out := []change{{i, "1"}, {i, "\n"}, {i, ""}, {i, strings.Repeat("7", 300)}, {i, strings.Repeat("\n", 20)}, {len(src), ""}, {len(src), "]"}}
	if i < len(src) {
		out = append(out, change{i + 1, src[i : i+1]}, change{i + 1, ""}, change{i + 1, "12"}, change{i + 1, "\n"})
	}
	if i+5 < len(src) {
		out = append(out, change{i + 5, "1"})
	}
	return out
}

func mustParse(t testing.TB, p *ccore.Parser, src string, old *ccore.Tree) *ccore.Tree {
	t.Helper()
	tr, stop := p.ParseWith([]byte(src), old)
	if tr == nil || stop != "" {
		t.Fatalf("parse %q: stop %q", src, stop)
	}
	return tr
}

func TestEditOfASoleOwnerIsMadeInPlace(t *testing.T) {
	g := goldenNamed(t, "json-object")
	p := mustParser(t, ccore.Config{Tables: g.Tables})
	src := string(g.Src)
	double, bad := p.DoubleFree(), p.BadRetain()
	tr := mustParse(t, p, src, nil)
	fresh, leak0 := p.Digest(tr), ccore.Leaked(tr)
	for i := 0; i < len(src); i++ { // each round edits the tree of the round before
		root := tr.Root()
		_, e := textEdit(src, i, i+1, src[i:i+1])
		tr.Edit(e)
		if tr.Root() != root || tr.LastEditRecords() != 0 {
			t.Fatalf("byte %d: the edit made %d records, root %d is now %d; no other tree shares this one", i, tr.LastEditRecords(), root, tr.Root())
		}
		if p.DigestOf(tr, true) == fresh {
			t.Fatalf("byte %d: the edit marked no node", i)
		}
		next := mustParse(t, p, src, tr)
		if got := p.Digest(next); got != fresh {
			t.Fatalf("byte %d: the reparse gives %s, want %s", i, got, fresh)
		}
		tr.Release()
		tr = next
	}
	if n := ccore.Leaked(tr); n != leak0 {
		t.Errorf("%d records are unreachable and not free, %d after the first parse", n, leak0)
	}
	if p.DoubleFree() != double || p.BadRetain() != bad {
		t.Errorf("counters moved: doubleFree %d, badRetain %d", p.DoubleFree()-double, p.BadRetain()-bad)
	}
	tr.Release()
	if !ccore.Ended(tr) {
		t.Error("the store did not end after the last tree")
	}
}

// Both routes give the same records, and the same tree after a reparse. The
// changes include texts that a leaf cannot take in its handle.
func TestEditInPlaceEqualsTheCopyingEdit(t *testing.T) {
	changed := 0
	for _, g := range loadGoldens(t) {
		p := mustParser(t, ccore.Config{Tables: g.Tables})
		src := string(g.Src)
		for i := 0; i <= len(src); i++ {
			for _, c := range changesAt(src, i) {
				next, e := textEdit(src, i, c[0].(int), c[1].(string))
				alone, shared := mustParse(t, p, src, nil), mustParse(t, p, src, nil)
				other := shared.Copy()
				root, before := alone.Root(), allRecords(p, other)
				alone.Edit(e)
				shared.Edit(e)
				if alone.LastEditRecords() != 0 || alone.Root() != root {
					t.Fatalf("%s: edit %+v copied %d records of a tree that nobody shares", g.Name, e, alone.LastEditRecords())
				}
				want := allRecords(p, shared)
				if got := allRecords(p, alone); got != want {
					t.Fatalf("%s: edit %+v:\n%s\nthe copying edit gives\n%s", g.Name, e, got, want)
				}
				if got := allRecords(p, other); got != before {
					t.Fatalf("%s: edit %+v changed the copy:\n%s\nwant\n%s", g.Name, e, got, before)
				}
				if want != before {
					changed++
				}
				a, b := mustParse(t, p, next, alone), mustParse(t, p, next, shared)
				if got, want := p.Digest(a), p.Digest(b); got != want {
					t.Fatalf("%s: reparse after edit %+v gives %s, after the copying edit %s", g.Name, e, got, want)
				}
				for _, tr := range []*ccore.Tree{alone, shared, other, a, b} {
					tr.Release()
				}
			}
		}
	}
	if changed == 0 {
		t.Fatal("no edit changed a tree")
	}
}

// The points of an edit can be wrong, for example when a caller counts rows from
// 1. More than one leaf can then outgrow its handle. The reparse goes by the
// marks and the bytes, so the tree must not depend on the route of the edit.
func TestEditWithPointsThatDoNotFitTheText(t *testing.T) {
	wrong := map[string]func(row, col *uint32, byteAt uint32){
		"rows from 1":            func(row, _ *uint32, _ uint32) { *row++ },
		"rows of another file":   func(row, _ *uint32, _ uint32) { *row += 40 },
		"columns of another one": func(_, col *uint32, _ uint32) { *col += 300 },
		"the byte as the column": func(row, col *uint32, at uint32) { *row, *col = 0, at },
		"no points":              func(row, col *uint32, _ uint32) { *row, *col = 0, 0 },
	}
	copied := 0
	for _, g := range loadGoldens(t) {
		p := mustParser(t, ccore.Config{Tables: g.Tables})
		src := string(g.Src)
		for i := 0; i <= len(src); i++ {
			for _, c := range changesAt(src, i) {
				next, right := textEdit(src, i, c[0].(int), c[1].(string))
				for name, change := range wrong {
					e := right
					change(&e.StartRow, &e.StartCol, e.StartByte)
					change(&e.OldEndRow, &e.OldEndCol, e.OldEndByte)
					change(&e.NewEndRow, &e.NewEndCol, e.NewEndByte)
					alone, shared := mustParse(t, p, src, nil), mustParse(t, p, src, nil)
					other := shared.Copy()
					alone.Edit(e)
					shared.Edit(e)
					if alone.LastEditRecords() != 0 {
						copied++
					}
					if got, want := allRecords(p, alone), allRecords(p, shared); got != want {
						t.Fatalf("%s: %s: edit %+v:\n%s\nthe copying edit gives\n%s", g.Name, name, e, got, want)
					}
					a, b := mustParse(t, p, next, alone), mustParse(t, p, next, shared)
					if got, want := p.Digest(a), p.Digest(b); got != want {
						t.Fatalf("%s: %s: reparse after edit %+v gives %s, after the copying edit %s", g.Name, name, e, got, want)
					}
					for _, tr := range []*ccore.Tree{alone, shared, other, a, b} {
						tr.Release()
					}
				}
			}
		}
	}
	if copied == 0 {
		t.Error("no edit made two leaves outgrow their handles: the test needs one")
	}
}

// A leaf that outgrows its handle needs a record. Without a free slot in the
// pages of the store the edit copies the path, and the result is the same.
func TestEditCopiesWhenAGrownLeafFindsNoSlot(t *testing.T) {
	g := goldenNamed(t, "json-object")
	p := mustParser(t, ccore.Config{Tables: g.Tables})
	const src = `{"a":[1,2,3]}`
	next, e := textEdit(src, 6, 6, "\n")
	want := ""
	for _, full := range []bool{false, true} {
		tr := mustParse(t, p, src, nil)
		if full {
			ccore.FillRecordPage(tr)
		}
		tr.Edit(e)
		if copied := tr.LastEditRecords() != 0; copied != full {
			t.Errorf("page full: %t, the edit copied: %t", full, copied)
		}
		got := allRecords(p, tr)
		if want == "" {
			want = got
		}
		if got != want {
			t.Errorf("the copying edit gives\n%s\nthe edit in place\n%s", got, want)
		}
		nt, fresh := mustParse(t, p, next, tr), mustParse(t, p, next, nil)
		if got, want := p.Digest(nt), p.Digest(fresh); got != want {
			t.Errorf("page full: %t: the reparse gives %s, a fresh parse %s", full, got, want)
		}
		for _, x := range []*ccore.Tree{tr, nt, fresh} {
			x.Release()
		}
	}
}

// A tree shares subtrees with the tree it was parsed from. An edit that reaches
// one of them leaves the older tree as it was.
func TestEditLeavesTheOlderTreeAlone(t *testing.T) {
	const src = `{"a":[1,2,{"b":[3,4]}],"c":[5,6,{"d":[7,8]}],"e":[9,10,{"f":[11,12]}]}`
	g := goldenNamed(t, "json-object")
	p := mustParser(t, ccore.Config{Tables: g.Tables})
	double, bad := p.DoubleFree(), p.BadRetain()
	inPlace, copied := 0, 0
	for i := 0; i < len(src); i++ {
		base := mustParse(t, p, src, nil)
		leak0 := ccore.Leaked(base)
		text, e := textEdit(src, 6, 7, "3") // the first number
		base.Edit(e)
		tr := mustParse(t, p, text, base)
		want := allRecords(p, base)
		_, e = textEdit(text, i, i+1, text[i:i+1])
		tr.Edit(e)
		if tr.LastEditRecords() == 0 {
			inPlace++
		} else {
			copied++
		}
		if got := allRecords(p, base); got != want {
			t.Fatalf("an edit at byte %d changed the older tree:\n%s\nwant\n%s", i, got, want)
		}
		plain := mustParse(t, p, text, nil)
		plain.Edit(e)
		if got, want := p.DigestOf(tr, true), p.DigestOf(plain, true); got != want {
			t.Fatalf("an edit at byte %d gives %s, on a fresh tree %s", i, got, want)
		}
		plain.Release()
		tr.Release()
		if n := ccore.Leaked(base); n != leak0 {
			t.Fatalf("byte %d: %d records are unreachable and not free, %d after the first parse", i, n, leak0)
		}
		base.Release()
	}
	if inPlace == 0 || copied == 0 {
		t.Errorf("%d edits in place, %d copied: the test needs both", inPlace, copied)
	}
	if p.DoubleFree() != double || p.BadRetain() != bad {
		t.Errorf("counters moved: doubleFree %d, badRetain %d", p.DoubleFree()-double, p.BadRetain()-bad)
	}
}

// Edit does not wait for a parse in the same store: it copies the path.
func TestEditDuringAParseCopiesAndDoesNotWait(t *testing.T) {
	g := goldenNamed(t, "json-object")
	p := mustParser(t, ccore.Config{Tables: g.Tables})
	tr := mustParse(t, p, string(g.Src), nil)
	ccore.LockLease(tr) // as a running parse does
	done := make(chan struct{})
	go func() { tr.Edit(selfEdit(g.Src, 6)); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Edit waits for the parse")
	}
	if tr.LastEditRecords() == 0 {
		t.Error("the edit wrote into records while a parse was running")
	}
	ccore.UnlockLease(tr)
	tr.Release()
}

// The counts of owners are final only when nothing is queued.
func TestEditCopiesWhileAnOwnerIsQueued(t *testing.T) {
	g := goldenNamed(t, "json-object")
	p := mustParser(t, ccore.Config{Tables: g.Tables})
	tr := mustParse(t, p, string(g.Src), nil)
	other := tr.Copy() // queues the second owner of the root
	want := allRecords(p, other)
	if ccore.Pending(tr) == 0 {
		t.Fatal("the copy queued nothing: the test needs a queued owner")
	}
	tr.Edit(selfEdit(g.Src, 6))
	if tr.LastEditRecords() == 0 {
		t.Error("the edit wrote into the records of a copy")
	}
	if got := allRecords(p, other); got != want {
		t.Errorf("the edit changed the copy:\n%s\nwant\n%s", got, want)
	}
	tr.Release()
	other.Release()
	if !ccore.Ended(tr) {
		t.Error("the store did not end after the last tree")
	}
}

// The edit applies what is queued before it counts the owners. Of many edits of
// a copy, only the first one copies the path.
func TestEditAppliesTheQueueFirst(t *testing.T) {
	const src = `{"a":[1,2,3],"b":[4,5,6]}`
	g := goldenNamed(t, "json-object")
	_, insert := textEdit(src, 6, 6, "7")
	_, same := textEdit(src, 6, 7, "7")
	for _, tc := range []struct {
		name     string
		shortcut bool
		first    ccore.Edit
		others   func(tr *ccore.Tree) (release func())
		copied   []bool
	}{
		{"a copy of the tree", false, insert, func(tr *ccore.Tree) func() { return tr.Copy().Release }, []bool{true, false, false}},
		{"a copy that was released during a parse", false, insert, func(tr *ccore.Tree) func() {
			other := tr.Copy()
			ccore.LockLease(tr) // as a running parse does
			other.Release()
			ccore.UnlockLease(tr)
			return func() {}
		}, []bool{false, false, false}},
		{"a tree kept for the shortcut", true, same, func(tr *ccore.Tree) func() { return func() {} }, []bool{true, true, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParser(t, ccore.Config{Tables: g.Tables})
			p.SetShortcut(tc.shortcut)
			double, bad := p.DoubleFree(), p.BadRetain()
			tr := mustParse(t, p, src, nil)
			release := tc.others(tr)
			for i, want := range tc.copied {
				if i == 0 {
					tr.Edit(tc.first)
				} else {
					tr.Edit(insert)
				}
				if copied := tr.LastEditRecords() != 0; copied != want {
					t.Errorf("edit %d copied the path: %t, want %t", i+1, copied, want)
				}
			}
			release()
			tr.Release()
			if !ccore.Ended(tr) {
				t.Error("the store did not end after the last tree")
			}
			if p.DoubleFree() != double || p.BadRetain() != bad {
				t.Errorf("counters moved: doubleFree %d, badRetain %d", p.DoubleFree()-double, p.BadRetain()-bad)
			}
		})
	}
}

// A copy made while a tree is edited holds the tree from before the edit or
// from after it, never a tree edited in part.
func TestCopyDuringAnEditInPlaceIsWhole(t *testing.T) {
	src := "[" + strings.Repeat("[1,2,3],", 400) + "4]"
	g := goldenNamed(t, "json-object")
	p := mustParser(t, ccore.Config{Tables: g.Tables})
	_, e := textEdit(src, 1, len(src)-2, "") // reaches every node
	for round := 0; round < 40; round++ {
		tr := mustParse(t, p, src, nil)
		before := p.DigestOf(tr, true)
		var cp *ccore.Tree
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); cp = tr.Copy() }()
		tr.Edit(e)
		wg.Wait()
		after := p.DigestOf(tr, true)
		if got := p.DigestOf(cp, true); got != before && got != after {
			t.Fatalf("round %d: the copy is neither the tree before the edit nor the tree after it", round)
		}
		cp.Release()
		tr.Release()
	}
}

// The shortcut returns the tree from before the edit, so an edit that it can
// serve keeps that tree. Any other edit is made in place.
func TestEditKeepsTheTreeThatAShortcutNeeds(t *testing.T) {
	const src = `[123,456,"abc"]`
	g := goldenNamed(t, "json-object")
	for _, tc := range []struct {
		name         string
		same, length bool // the shortcuts that are on
		start, end   int
		text         string
		kept, taken  bool
		why          string
	}{
		{name: "no shortcut", start: 2, end: 3, text: "8"},
		{name: "same length", same: true, start: 2, end: 3, text: "8", kept: true, taken: true},
		{name: "insertion", same: true, start: 2, end: 2, text: "8", why: "not-same-length"},
		{name: "deletion", same: true, start: 2, end: 3, why: "not-same-length"},
		{name: "insertion of a line", same: true, length: true, start: 1, end: 1, text: "\n", why: "not-same-length"},
		{name: "insertion, length shortcut", same: true, length: true, start: 2, end: 2, text: "8", kept: true, taken: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParser(t, ccore.Config{Tables: g.Tables})
			p.SetShortcut(tc.same)
			p.SetLengthShortcut(tc.length)
			tr := mustParse(t, p, src, nil)
			next, e := textEdit(src, tc.start, tc.end, tc.text)
			tr.Edit(e)
			if kept := tr.LastEditRecords() != 0; kept != tc.kept {
				t.Errorf("the tree from before the edit was kept: %t, want %t", kept, tc.kept)
			}
			nt := mustParse(t, p, next, tr)
			if p.ShortcutTaken() != tc.taken || p.ShortcutWhy() != tc.why {
				t.Errorf("shortcut taken %t (%q), want %t (%q)", p.ShortcutTaken(), p.ShortcutWhy(), tc.taken, tc.why)
			}
			plain := mustParser(t, ccore.Config{Tables: g.Tables})
			fresh := mustParse(t, plain, next, nil)
			if got, want := p.Digest(nt), plain.Digest(fresh); got != want {
				t.Errorf("the reparse gives %s, a fresh parse %s", got, want)
			}
			fresh.Release()
			tr.Release()
			nt.Release()
			if !ccore.Ended(tr) {
				t.Error("the store did not end after the last tree")
			}
		})
	}
}

// Several edits before one reparse, as an editor with many cursors makes them.
func TestManyEditsInPlaceThenAReparse(t *testing.T) {
	g := goldenNamed(t, "json-object")
	for _, shortcut := range []bool{false, true} {
		t.Run(fmt.Sprintf("shortcut=%t", shortcut), func(t *testing.T) {
			p := mustParser(t, ccore.Config{Tables: g.Tables})
			p.SetShortcut(shortcut)
			text := `{"a":[1,2,3],"b":[4,5,6],"c":[7,8,9]}`
			tr := mustParse(t, p, text, nil)
			for i := len(text) - 1; i > 0; i-- {
				if text[i] == ',' {
					var e ccore.Edit
					text, e = textEdit(text, i, i, "0")
					tr.Edit(e)
					if tr.LastEditRecords() != 0 {
						t.Fatalf("the edit at byte %d made %d records", i, tr.LastEditRecords())
					}
				}
			}
			nt, fresh := mustParse(t, p, text, tr), mustParse(t, p, text, nil)
			if got, want := p.Digest(nt), p.Digest(fresh); got != want {
				t.Errorf("the reparse of %s gives %s, a fresh parse %s", text, got, want)
			}
			for _, x := range []*ccore.Tree{tr, nt, fresh} {
				x.Release()
			}
		})
	}
}

func TestEditInPlaceAllocatesNothing(t *testing.T) {
	g := goldenNamed(t, "json-object")
	p := mustParser(t, ccore.Config{Tables: g.Tables})
	const src = `{"a":[1,2,3],"b":[4,5,6]}`
	tr := mustParse(t, p, src, nil)
	next, insert := textEdit(src, 6, 6, "7")
	_, remove := textEdit(next, 6, 7, "")
	if n := testing.AllocsPerRun(100, func() { tr.Edit(insert); tr.Edit(remove) }); n != 0 {
		t.Errorf("an edit in place and its reverse allocate %v times", n)
	}
	tr.Release()
}
