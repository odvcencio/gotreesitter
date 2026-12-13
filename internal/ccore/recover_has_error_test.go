package ccore

import (
	"strings"
	"testing"
	"time"
)

// TestRecoverFastSkipRecomputesHasErrorForProgress pins the C recompute in
// C/parser.c:1473-1481 on the fast skip paths in recover: the first skipped
// token (the invalid byte, as ERROR) leaves only the error version, so
// hasError is true; the second skip (the comma, taken by the dominated fast
// path while the recovered sibling can shift it) must clear it again.
//
// The progress callback is polled once per 100 advances (checkProgress in
// advance). The 48 ",1" elements before the invalid byte make the count
// line up so that poll fires on the comma advance itself: "[" and the
// first "1" are 2 advances, each ",1" is a comma advance plus a number
// advance (96 more), the ERROR advance is the 99th, and the comma advance
// is the 100th. That poll runs at the start of the comma advance, before
// recover takes the fast path, and records hasError=true. The long valid
// tail then gives later polls that would keep reporting the stale true for
// the rest of the parse if the fast path did not recompute the flag.
func TestRecoverFastSkipRecomputesHasErrorForProgress(t *testing.T) {
	tables := loadJSONTestTables(t)
	src := []byte("[1" + strings.Repeat(",1", 48) + "\xff" + strings.Repeat(",2", 400) + "]")

	p, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	// The dominated head is only observable while the sibling version is
	// about to advance; the process-version log line fires at exactly that
	// point, before the sibling lexes (and before its progress poll).
	sawFastSkip := false
	progressAtFastSkip := -1
	var progressValues []bool
	p.SetLogger(func(string) {
		if len(p.heads) > 0 && p.heads[0].status == headDominated {
			if !sawFastSkip {
				progressAtFastSkip = len(progressValues)
			}
			sawFastSkip = true
		}
	})
	p.SetProgress(func(_ uint32, hasError bool) bool {
		progressValues = append(progressValues, hasError)
		return false
	})

	type parseResult struct {
		tree *Tree
		stop string
	}
	done := make(chan parseResult, 1)
	go func() {
		tree, stop := p.Parse(src)
		done <- parseResult{tree: tree, stop: stop}
	}()
	var tree *Tree
	var stop string
	select {
	case result := <-done:
		tree, stop = result.tree, result.stop
	case <-time.After(20 * time.Second):
		t.Fatalf("parse did not finish within 20 seconds (progress callbacks so far: %d)", len(progressValues))
	}
	if stop != "" || tree == nil {
		t.Fatalf("parse failed: stop=%q tree=%v", stop, tree)
	}
	defer tree.Release()

	if !sawFastSkip {
		t.Fatalf("fast skip path did not run (no dominated error head observed, progress callbacks=%d)", len(progressValues))
	}
	if len(progressValues) == 0 {
		t.Fatalf("progress callback never ran")
	}
	sawTrueBeforeFastSkip := false
	for _, hasError := range progressValues[:progressAtFastSkip] {
		if hasError {
			sawTrueBeforeFastSkip = true
			break
		}
	}
	if !sawTrueBeforeFastSkip {
		t.Fatalf("no progress callback reported hasError=true before the fast skip (callbacks before fast skip=%d, total=%d, values=%v)",
			progressAtFastSkip, len(progressValues), progressValues)
	}
	if progressValues[len(progressValues)-1] {
		t.Fatalf("last progress callback hasError=true, want false (calls=%d, values=%v)", len(progressValues), progressValues)
	}
}
