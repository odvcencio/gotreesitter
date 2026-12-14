package ccore

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func loadJSONTestTables(t *testing.T) *Tables {
	t.Helper()
	raw, err := os.ReadFile("testdata/tables/json.json")
	if err != nil {
		t.Fatal(err)
	}
	var tables Tables
	if err := json.Unmarshal(raw, &tables); err != nil {
		t.Fatal(err)
	}
	tables.BuildAscii()
	return &tables
}

// TestPublishWalkStackStaysBounded pins that incremental publication grows
// storeCore.walk to the actual DFS stack depth rather than pre-allocating
// nKids+1 handles, and still enforces the request ledger before serving a tree.
func TestPublishWalkStackStaysBounded(t *testing.T) {
	tables := loadJSONTestTables(t)
	src := []byte("[" + strings.Repeat(`{"a":1,"b":[2,3]},`, 6000) + `{"a":1,"b":[2,3]}]`)

	p, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	double0, bad0 := p.DoubleFree(), p.BadRetain()
	base, stop := p.Parse(src)
	if stop != "" || base == nil {
		t.Fatalf("fresh parse failed: %q", stop)
	}
	defer base.Release()

	// Insert a space right after '[' so the whole repeat spine rebuilds incrementally.
	nextSrc := append([]byte{'[', ' '}, src[1:]...)
	edit := Edit{StartByte: 1, OldEndByte: 1, NewEndByte: 2, StartCol: 1, OldEndCol: 1, NewEndCol: 2}
	edited := base.Copy()
	defer edited.Release()
	edited.Edit(edit)

	p.Ledger().SetPoll(func(int64, bool) bool { return true })
	next, stop := p.ParseWith(nextSrc, edited)
	if stop != "" || next == nil {
		t.Fatalf("incremental parse failed: %q", stop)
	}
	defer next.Release()

	if p.nKids < 10000 {
		t.Fatalf("fixture built only %d child handles, want >= 10000", p.nKids)
	}
	walkCap := cap(next.c.store.walk)
	if walkCap > 512 {
		t.Fatalf("publish walk stack capacity = %d handles (nKids=%d), want <= 512", walkCap, p.nKids)
	}

	fresh, stop := p.Parse(nextSrc)
	if stop != "" || fresh == nil {
		t.Fatalf("fresh control parse failed: %q", stop)
	}
	defer fresh.Release()
	if got, want := p.Digest(next), p.Digest(fresh); got != want {
		t.Fatalf("incremental digest differs from fresh")
	}

	// Verify budget enforcement when publish forces walk growth: refuse on the
	// post-exit check after the parse finishes, without poisoning the store.
	edited2 := base.Copy()
	defer edited2.Release()
	edited2.Edit(edit)

	q, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	// Reset walk so publish must grow it under the active ledger.
	edited2.c.store.lease.Lock()
	edited2.c.store.walk = nil
	edited2.c.store.lease.Unlock()

	sawFinished := false
	q.Ledger().SetPoll(func(total int64, _ bool) bool {
		if q.finished != 0 {
			sawFinished = true
		}
		// Reject only on the post-publish Check(false) after endParse cleared q.finished.
		return !(sawFinished && q.finished == 0)
	})
	bad, stop := q.ParseWith(nextSrc, edited2)
	if bad != nil || stop != stopProgress {
		t.Fatalf("post-publish refusal returned tree=%v stop=%q, want nil %q", bad, stop, stopProgress)
	}
	if fail := base.StoreFailure(); fail != "" {
		t.Fatalf("post-publish refusal poisoned store: %s", fail)
	}
	if p.DoubleFree() != double0 || p.BadRetain() != bad0 {
		t.Fatalf("integrity counters changed during the test up to the post-publish refusal: double=%d badRetain=%d", p.DoubleFree()-double0, p.BadRetain()-bad0)
	}
	q.Ledger().SetPoll(func(int64, bool) bool { return true })
	okTree, stop := q.ParseWith(nextSrc, edited2)
	if stop != "" || okTree == nil {
		t.Fatalf("follow-up parse after post-publish refusal failed: %q", stop)
	}
	okTree.Release()
	if p.DoubleFree() != double0 || p.BadRetain() != bad0 {
		t.Fatalf("integrity counters changed during the test: double=%d badRetain=%d", p.DoubleFree()-double0, p.BadRetain()-bad0)
	}
}

// TestFindMultiWalkIncrementalSkipsSeenSlice pins that incremental findMultiWalk
// clears heapMark through the allocation log (spans + taken) rather than growing
// a per-record Parser.seen slice, including when a ledger refusal aborts the walk.
func TestFindMultiWalkIncrementalSkipsSeenSlice(t *testing.T) {
	tables := loadJSONTestTables(t)
	src := []byte("[" + strings.Repeat(`{"a":1,"b":[2,3]},`, 4000) + `{"a":1,"b":[2,3]}]`)

	p, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	base, stop := p.Parse(src)
	if stop != "" || base == nil {
		t.Fatalf("fresh parse failed: %q", stop)
	}
	defer base.Release()

	// Use a fresh parser so p.seen starts nil (fresh parse may have populated p.seen).
	q, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	nextSrc := append([]byte{'[', ' '}, src[1:]...)
	edit := Edit{StartByte: 1, OldEndByte: 1, NewEndByte: 2, StartCol: 1, OldEndCol: 1, NewEndCol: 2}
	edited := base.Copy()
	defer edited.Release()
	edited.Edit(edit)

	q.Ledger().SetPoll(func(int64, bool) bool { return true })
	next, stop := q.ParseWith(nextSrc, edited)
	if stop != "" || next == nil {
		t.Fatalf("incremental parse failed: %q", stop)
	}
	defer next.Release()

	if cap(q.seen) != 0 {
		t.Fatalf("incremental findMultiWalk grew Parser.seen to cap=%d, want 0", cap(q.seen))
	}

	// Refuse inside findMultiWalk (when q.finished != 0) and confirm clearNewMarks
	// plus abort sweep leave zero stale heapMark/heapNew bits and an unpoisoned store.
	r, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	edited2 := base.Copy()
	defer edited2.Release()
	edited2.Edit(edit)
	r.Ledger().SetPoll(func(int64, bool) bool {
		return r.finished == 0
	})
	bad, stop := r.ParseWith(nextSrc, edited2)
	if bad != nil || stop != stopProgress {
		t.Fatalf("findMultiWalk refusal returned tree=%v stop=%q, want nil %q", bad, stop, stopProgress)
	}
	if cap(r.seen) != 0 {
		t.Fatalf("refused incremental findMultiWalk grew Parser.seen to cap=%d, want 0", cap(r.seen))
	}
	if fail := base.StoreFailure(); fail != "" {
		t.Fatalf("findMultiWalk refusal poisoned store: %s", fail)
	}
	c := base.c.store
	c.lease.Lock()
	c.mu.Lock()
	for pi, pg := range c.recs {
		for si := range pg {
			if pg[si].flags&(heapMark|heapNew) != 0 {
				c.mu.Unlock()
				c.lease.Unlock()
				t.Fatalf("stale flags 0x%x left on rec[%d][%d] after findMultiWalk refusal", pg[si].flags, pi, si)
			}
		}
	}
	c.mu.Unlock()
	c.lease.Unlock()
}
