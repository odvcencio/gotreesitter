package ccore

import (
	"bytes"
	"strings"
	"testing"
)

func TestShortcutEditReason(t *testing.T) {
	edit := editRange{start: Length{bytes: 1, col: 1}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 2, col: 2}}
	cases := []struct {
		name, old, src string
		edit           editRange
		want           string
	}{
		{"digit", "[1]", "[2]", edit, ""},
		{"old newline", "[\n]", "[2]", edit, "newline"},
		{"new newline", "[1]", "[\n]", edit, "newline"},
		{"outside edit", "[1]", "{2]", edit, "edit-mismatch"},
		{"out of bounds", "[", "[", edit, "edit-mismatch"},
		{"length change", "[1]", "[22]", editRange{start: edit.start, oldEnd: edit.oldEnd, newEnd: Length{bytes: 3, col: 3}}, "not-same-length"},
		{"bad columns", "[1]", "[2]", editRange{start: edit.start, oldEnd: Length{bytes: 2}, newEnd: edit.newEnd}, "not-same-length"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shortcutEditReason([]byte(tc.old), []byte(tc.src), tc.edit); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShortcutMergePatchesAndOverlay(t *testing.T) {
	var led Ledger
	base := []byte("0123456789abcdef")
	materialized := append([]byte(nil), base...)
	var patches []shortcutPatch

	apply := func(start uint32, repl string) {
		t.Helper()
		next, total, ok := shortcutMergePatches(&led, patches, start, []byte(repl))
		if !ok {
			t.Fatalf("shortcutMergePatches(%d, %q) refused", start, repl)
		}
		var sum int64
		for i, p := range next {
			if len(p.data) == 0 {
				t.Fatalf("patch %d empty", i)
			}
			if i > 0 && next[i-1].start+uint32(len(next[i-1].data)) > p.start {
				t.Fatalf("patches overlap or unsorted: %+v", next)
			}
			sum += int64(len(p.data))
		}
		if sum != total {
			t.Fatalf("patchBytes = %d, want %d", total, sum)
		}
		copy(materialized[start:], repl)
		patches = next

		// Verify overlay matches materialized text on every single-byte edit check.
		for pos := uint32(0); pos < uint32(len(base)); pos++ {
			cand := append([]byte(nil), materialized...)
			cand[pos] = 'Z'
			e := editRange{
				start:  Length{bytes: pos, col: pos},
				oldEnd: Length{bytes: pos + 1, col: pos + 1},
				newEnd: Length{bytes: pos + 1, col: pos + 1},
			}
			if got := shortcutEditReasonOverlay(base, patches, cand, e); got != "" {
				t.Fatalf("pos=%d: shortcutEditReasonOverlay = %q, want empty", pos, got)
			}
			// Mutating a byte outside [pos, pos+1) must fail with edit-mismatch.
			other := (pos + 1) % uint32(len(base))
			cand[other] ^= 1
			if got := shortcutEditReasonOverlay(base, patches, cand, e); got != "edit-mismatch" {
				t.Fatalf("pos=%d mismatch at %d: got %q, want edit-mismatch", pos, other, got)
			}
		}
	}

	apply(10, "AA")
	apply(2, "BCDE")
	apply(3, "XY")    // split inside existing patch [2,6)
	apply(1, "12345") // span across [2,3), [3,5), [5,6)
	apply(10, "ZZ")   // exact replacement of existing patch [10,12)
	apply(15, "Q")    // end boundary
	apply(0, "P")     // start boundary

	// Check newline detection through overlay.
	nlPatches, _, ok := shortcutMergePatches(&led, patches, 4, []byte("\n"))
	if !ok {
		t.Fatal("shortcutMergePatches newline refused")
	}
	cand := append([]byte(nil), materialized...)
	cand[4] = 'x'
	e := editRange{start: Length{bytes: 4, col: 4}, oldEnd: Length{bytes: 5, col: 5}, newEnd: Length{bytes: 5, col: 5}}
	if got := shortcutEditReasonOverlay(base, nlPatches, cand, e); got != "newline" {
		t.Fatalf("overlay newline: got %q, want newline", got)
	}
}

func TestShortcutPatchAvoidsFullSourceCopyAndPreservesIsolation(t *testing.T) {
	// Parse a ~262 KiB JSON array with repeated same-length edits and verify:
	//   1) shortcut reparses share the immutable base instead of copying 262 KiB,
	//   2) mutating caller's src after ParseWith does not corrupt the memo,
	//   3) editing a Copy() of an earlier tree independently stays sound,
	//   4) exceeding shortcutMaxPatches compacts cleanly and stays sound.
	tbl := linTables(t)
	tbl.Prepare()
	p, err := NewParser(Config{Tables: tbl})
	if err != nil {
		t.Fatalf("NewParser: %v", err)
	}
	p.SetShortcut(true)

	src := []byte("[" + strings.Repeat("123,", 65536) + "123]")
	old, stop := p.Parse(src)
	if old == nil || stop != "" {
		t.Fatalf("initial Parse: tree=%v stop=%q", old, stop)
	}
	defer old.Release()
	if old.c.shortcut == nil || len(old.c.shortcut.src) != len(src) {
		t.Fatalf("expected initial shortcut memo of len %d", len(src))
	}
	initialBacking := &old.c.shortcut.src[0]

	// Save a copy of the unedited tree before editing old.
	branchTree := old.Copy()
	defer branchTree.Release()
	branchSrc := append([]byte(nil), src...)

	// Perform a single-byte digit edit at offset 2 ("123" -> "183") and verify
	// shortcut reuses initialBacking without copying the full buffer.
	edit0 := Edit{StartByte: 2, OldEndByte: 3, NewEndByte: 3, StartCol: 2, OldEndCol: 3, NewEndCol: 3}
	old.Edit(edit0)
	src[2] = '8'
	next, stop := p.ParseWith(src, old)
	if next == nil || stop != "" || !p.ShortcutTaken() {
		t.Fatalf("reparse 1: tree=%v stop=%q taken=%v why=%q", next, stop, p.ShortcutTaken(), p.ShortcutWhy())
	}
	if next.c.shortcut == nil || &next.c.shortcut.src[0] != initialBacking {
		t.Fatal("shortcut reparse copied the full source buffer instead of sharing the immutable base")
	}
	if len(next.c.shortcut.patches) != 1 {
		t.Fatalf("patches len = %d, want 1", len(next.c.shortcut.patches))
	}

	// Mutate caller's src immediately after ParseWith; the memo must still hold '8'.
	src[2] = '9'
	badCheck := append([]byte(nil), src...)
	badCheck[6] = '7'
	edit2 := Edit{StartByte: 6, OldEndByte: 7, NewEndByte: 7, StartCol: 6, OldEndCol: 7, NewEndCol: 7}
	probe := next.Copy()
	probe.Edit(edit2)
	// Because badCheck[2]=='9' != memo[2]=='8', shortcut MUST decline edit-mismatch.
	recheck, stop := p.ParseWith(badCheck, probe)
	if recheck == nil || stop != "" {
		t.Fatalf("caller-mutation probe parse: stop=%q", stop)
	}
	if p.ShortcutTaken() || p.ShortcutWhy() != "edit-mismatch" {
		t.Fatalf("caller mutation leaked into memo: taken=%v why=%q", p.ShortcutTaken(), p.ShortcutWhy())
	}
	recheck.Release()
	probe.Release()
	src[2] = '8' // restore caller buffer to match next

	// Independently edit branchTree (copied from original unedited tree) at offset 6.
	branchTree.Edit(edit2)
	branchSrc[6] = '7'
	branchNext, stop := p.ParseWith(branchSrc, branchTree)
	if branchNext == nil || stop != "" || !p.ShortcutTaken() {
		t.Fatalf("independent Copy reparse: stop=%q taken=%v why=%q", stop, p.ShortcutTaken(), p.ShortcutWhy())
	}
	branchNext.Release()

	// Chain shortcutMaxPatches+5 distinct edits on next to verify compaction works.
	cur := next
	for step := 1; step <= shortcutMaxPatches+5; step++ {
		off := uint32(2 + step*4)
		e := Edit{StartByte: off, OldEndByte: off + 1, NewEndByte: off + 1, StartCol: off, OldEndCol: off + 1, NewEndCol: off + 1}
		cur.Edit(e)
		src[off] = byte('1' + (step % 8))
		n, stop := p.ParseWith(src, cur)
		if n == nil || stop != "" || !p.ShortcutTaken() {
			t.Fatalf("step %d: stop=%q taken=%v why=%q", step, stop, p.ShortcutTaken(), p.ShortcutWhy())
		}
		cur.Release()
		cur = n
	}
	if len(cur.c.shortcut.patches) == 0 && !bytes.Equal(cur.c.shortcut.src[:64], src[:64]) {
		t.Fatal("compacted shortcut memo does not match latest source")
	}
	cur.Release()
}

func TestShortcutLengthEditReason(t *testing.T) {
	cases := []struct {
		name, old, src string
		edit           editRange
		want           string
	}{
		{
			name: "insert single byte",
			old:  "[12]", src: "[192]",
			edit: editRange{start: Length{bytes: 2, col: 2}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 3, col: 3}},
			want: "",
		},
		{
			name: "delete single byte",
			old:  "[192]", src: "[12]",
			edit: editRange{start: Length{bytes: 2, col: 2}, oldEnd: Length{bytes: 3, col: 3}, newEnd: Length{bytes: 2, col: 2}},
			want: "",
		},
		{
			name: "replace longer",
			old:  "[1]", src: "[123]",
			edit: editRange{start: Length{bytes: 1, col: 1}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 4, col: 4}},
			want: "",
		},
		{
			name: "same length rejected by length check",
			old:  "[1]", src: "[2]",
			edit: editRange{start: Length{bytes: 1, col: 1}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 2, col: 2}},
			want: "not-same-length",
		},
		{
			name: "insert newline rejected",
			old:  "[1]", src: "[1\n]",
			edit: editRange{start: Length{bytes: 2, col: 2}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 3, col: 3}},
			want: "newline",
		},
		{
			name: "insert carriage return rejected",
			old:  "[1]", src: "[1\r]",
			edit: editRange{start: Length{bytes: 2, col: 2}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 3, col: 3}},
			want: "newline",
		},
		{
			name: "delete newline rejected",
			old:  "[1\n]", src: "[1]",
			edit: editRange{start: Length{bytes: 2, col: 2}, oldEnd: Length{bytes: 3, col: 3}, newEnd: Length{bytes: 2, col: 2}},
			want: "newline",
		},
		{
			name: "multi-row edit rejected",
			old:  "[1]", src: "[12]",
			edit: editRange{start: Length{bytes: 2, row: 0, col: 2}, oldEnd: Length{bytes: 2, row: 0, col: 2}, newEnd: Length{bytes: 3, row: 1, col: 0}},
			want: "not-same-length",
		},
		{
			name: "outside edit mismatch",
			old:  "[12]", src: "{192]",
			edit: editRange{start: Length{bytes: 2, col: 2}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 3, col: 3}},
			want: "edit-mismatch",
		},
		{
			name: "length delta mismatch",
			old:  "[12]", src: "[1992]",
			edit: editRange{start: Length{bytes: 2, col: 2}, oldEnd: Length{bytes: 2, col: 2}, newEnd: Length{bytes: 3, col: 3}},
			want: "edit-mismatch",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shortcutLengthEditReasonOverlay([]byte(tc.old), nil, []byte(tc.src), tc.edit); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLengthChangingLeafShortcutSoundnessAndRefcounts(t *testing.T) {
	tbl := linTables(t)
	tbl.Prepare()

	newP := func() *Parser {
		p, err := NewParser(Config{Tables: tbl})
		if err != nil {
			t.Fatalf("NewParser: %v", err)
		}
		p.SetShortcut(true)
		p.SetLengthShortcut(true)
		return p
	}
	assertMatchesFresh := func(t *testing.T, p *Parser, tree *Tree, src []byte) {
		t.Helper()
		fp := newP()
		fp.SetShortcut(false)
		fp.SetLengthShortcut(false)
		fresh, stop := fp.Parse(src)
		if fresh == nil || stop != "" {
			t.Fatalf("fresh parse failed: stop=%q", stop)
		}
		defer fresh.Release()
		if got, want := p.Digest(tree), fp.Digest(fresh); got != want {
			t.Fatalf("digest differs:\ngot:  %s\nwant: %s", got, want)
		}
		gh, gn := p.Records(tree, nil)
		fh, fn := fp.Records(fresh, nil)
		if gh != fh || gn != fn {
			t.Fatalf("records differ: shortcut=%x/%d fresh=%x/%d", gh, gn, fh, fn)
		}
	}

	// 1. Default SetShortcut(true) alone must still decline length-changing edits.
	t.Run("disabled_without_opt_in", func(t *testing.T) {
		p, err := NewParser(Config{Tables: tbl})
		if err != nil {
			t.Fatal(err)
		}
		p.SetShortcut(true)
		src := []byte("[12,34,56]")
		old, stop := p.Parse(src)
		if old == nil || stop != "" {
			t.Fatalf("parse: %q", stop)
		}
		defer old.Release()
		nextSrc := []byte("[192,34,56]")
		old.Edit(Edit{StartByte: 2, OldEndByte: 2, NewEndByte: 3, StartCol: 2, OldEndCol: 2, NewEndCol: 3})
		next, stop := p.ParseWith(nextSrc, old)
		if next == nil || stop != "" {
			t.Fatalf("reparse: %q", stop)
		}
		defer next.Release()
		if p.ShortcutTaken() || p.ShortcutWhy() != "not-same-length" {
			t.Fatalf("taken=%v why=%q, want false / not-same-length", p.ShortcutTaken(), p.ShortcutWhy())
		}
	})

	// 2. Chained insert -> same-length -> delete -> replace-longer -> delete on
	// input without trailing newline, plus Copy() isolation and caller mutation.
	t.Run("chained_edits_and_isolation", func(t *testing.T) {
		p := newP()
		src := []byte("[" + strings.Repeat("123,", 256) + "123]")
		cur, stop := p.Parse(src)
		if cur == nil || stop != "" {
			t.Fatalf("initial parse: %q", stop)
		}
		defer func() {
			if cur != nil {
				cur.Release()
			}
		}()

		branch := cur.Copy()
		defer branch.Release()
		branchSrc := append([]byte(nil), src...)

		// Insert '9' inside middle number (no trailing newline in file).
		mid := uint32(len(src) / 2)
		for src[mid] < '0' || src[mid] > '9' || src[mid-1] < '0' || src[mid-1] > '9' {
			mid++
		}
		nextSrc := append(append(append([]byte(nil), src[:mid]...), '9'), src[mid:]...)
		cur.Edit(Edit{StartByte: mid, OldEndByte: mid, NewEndByte: mid + 1, StartCol: mid, OldEndCol: mid, NewEndCol: mid + 1})
		n1, stop := p.ParseWith(nextSrc, cur)
		if n1 == nil || stop != "" || !p.ShortcutTaken() {
			t.Fatalf("insert step: stop=%q taken=%v why=%q", stop, p.ShortcutTaken(), p.ShortcutWhy())
		}
		if nodes, reusedBytes, _ := p.ReuseStats(); nodes == 0 || reusedBytes == 0 {
			t.Fatalf("expected reused subtrees/bytes > 0, got nodes=%d bytes=%d", nodes, reusedBytes)
		}
		assertMatchesFresh(t, p, n1, nextSrc)
		cur.Release()
		cur, src = n1, nextSrc

		// Same-length edit immediately after length-changing shortcut (populates overlay patches).
		sameSrc := append([]byte(nil), src...)
		sameSrc[mid] = '7'
		cur.Edit(Edit{StartByte: mid, OldEndByte: mid + 1, NewEndByte: mid + 1, StartCol: mid, OldEndCol: mid + 1, NewEndCol: mid + 1})
		n2, stop := p.ParseWith(sameSrc, cur)
		if n2 == nil || stop != "" || !p.ShortcutTaken() {
			t.Fatalf("same-length after insert: stop=%q taken=%v why=%q", stop, p.ShortcutTaken(), p.ShortcutWhy())
		}
		assertMatchesFresh(t, p, n2, sameSrc)
		cur.Release()
		cur, src = n2, sameSrc

		// Delete '7' immediately after patched same-length shortcut (exercises shifted overlay check!).
		delSrc := append(append([]byte(nil), src[:mid]...), src[mid+1:]...)
		cur.Edit(Edit{StartByte: mid, OldEndByte: mid + 1, NewEndByte: mid, StartCol: mid, OldEndCol: mid + 1, NewEndCol: mid})
		n3, stop := p.ParseWith(delSrc, cur)
		if n3 == nil || stop != "" || !p.ShortcutTaken() {
			t.Fatalf("delete after patched same-length: stop=%q taken=%v why=%q", stop, p.ShortcutTaken(), p.ShortcutWhy())
		}
		assertMatchesFresh(t, p, n3, delSrc)
		cur.Release()
		cur, src = n3, delSrc

		// Replace 1 digit with 3 digits.
		growSrc := append(append(append([]byte(nil), src[:mid]...), '4', '5', '6'), src[mid+1:]...)
		cur.Edit(Edit{StartByte: mid, OldEndByte: mid + 1, NewEndByte: mid + 3, StartCol: mid, OldEndCol: mid + 1, NewEndCol: mid + 3})
		n4, stop := p.ParseWith(growSrc, cur)
		if n4 == nil || stop != "" || !p.ShortcutTaken() {
			t.Fatalf("replace-longer: stop=%q taken=%v why=%q", stop, p.ShortcutTaken(), p.ShortcutWhy())
		}
		assertMatchesFresh(t, p, n4, growSrc)
		cur.Release()
		cur, src = n4, growSrc

		// Independent Copy() edit on the original tree stays sound.
		branchNextSrc := append(append(append([]byte(nil), branchSrc[:2]...), '8'), branchSrc[2:]...)
		branch.Edit(Edit{StartByte: 2, OldEndByte: 2, NewEndByte: 3, StartCol: 2, OldEndCol: 2, NewEndCol: 3})
		bn, stop := p.ParseWith(branchNextSrc, branch)
		if bn == nil || stop != "" || !p.ShortcutTaken() {
			t.Fatalf("branch insert: stop=%q taken=%v why=%q", stop, p.ShortcutTaken(), p.ShortcutWhy())
		}
		assertMatchesFresh(t, p, bn, branchNextSrc)
		bn.Release()

		if p.DoubleFree() != 0 || p.BadRetain() != 0 {
			t.Fatalf("store integrity failed: doubleFree=%d badRetain=%d", p.DoubleFree(), p.BadRetain())
		}
	})

	// 3. Declines cleanly on token split, token deletion to empty, empty input,
	// and newline insertion while still returning the exact fresh tree.
	t.Run("declines_soundly", func(t *testing.T) {
		p := newP()
		for _, tc := range []struct {
			name    string
			oldSrc  string
			newSrc  string
			edit    Edit
			wantWhy string
		}{
			{
				name:    "split_number_with_comma",
				oldSrc:  "[123,456]",
				newSrc:  "[1,23,456]",
				edit:    Edit{StartByte: 2, OldEndByte: 2, NewEndByte: 3, StartCol: 2, OldEndCol: 2, NewEndCol: 3},
				wantWhy: "relex-differs",
			},
			{
				name:    "delete_entire_leaf",
				oldSrc:  "[1,456]",
				newSrc:  "[,456]",
				edit:    Edit{StartByte: 1, OldEndByte: 2, NewEndByte: 1, StartCol: 1, OldEndCol: 2, NewEndCol: 1},
				wantWhy: "relex-differs",
			},
			{
				name:    "insert_newline",
				oldSrc:  "[12,34]",
				newSrc:  "[1\n2,34]",
				edit:    Edit{StartByte: 2, OldEndByte: 2, NewEndByte: 3, StartCol: 2, OldEndCol: 2, NewEndRow: 1, NewEndCol: 0},
				wantWhy: "not-same-length",
			},
			{
				name:    "empty_input_to_nonempty",
				oldSrc:  "",
				newSrc:  "[1]",
				edit:    Edit{StartByte: 0, OldEndByte: 0, NewEndByte: 3, StartCol: 0, OldEndCol: 0, NewEndCol: 3},
				wantWhy: "root-extent-or-error",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				old, stop := p.Parse([]byte(tc.oldSrc))
				if old == nil || stop != "" {
					t.Fatalf("initial parse: %q", stop)
				}
				defer old.Release()
				old.Edit(tc.edit)
				next, stop := p.ParseWith([]byte(tc.newSrc), old)
				if next == nil || stop != "" {
					t.Fatalf("reparse: %q", stop)
				}
				defer next.Release()
				if p.ShortcutTaken() {
					t.Fatalf("expected decline, but shortcut was taken")
				}
				if p.ShortcutWhy() != tc.wantWhy {
					t.Fatalf("why = %q, want %q", p.ShortcutWhy(), tc.wantWhy)
				}
				fp := newP()
				fp.SetShortcut(false)
				fp.SetLengthShortcut(false)
				fresh, stop := fp.Parse([]byte(tc.newSrc))
				if fresh == nil || stop != "" {
					t.Fatalf("fresh parse: %q", stop)
				}
				defer fresh.Release()
				if got, want := p.Digest(next), fp.Digest(fresh); got != want {
					t.Fatalf("digest differs after decline:\ngot:  %s\nwant: %s", got, want)
				}
			})
		}
	})
}

