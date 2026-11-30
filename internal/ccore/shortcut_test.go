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

