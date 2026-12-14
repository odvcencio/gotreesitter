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

// TestRecoverDeferredSkipRecomputesHasErrorForProgress pins the recompute
// on the deferred fast path in recover (headAwaitingSkip), which only runs
// when reusing an old tree. C/parser.c:1466-1481 pushes the skipped token
// and recomputes has_error in the same call, so the flag must already be
// false while the skip is deferred, before the sibling lexes and resolves
// it. The old source is "[1nul\n}\n" + ",2"*150 + "]" and the edit
// deletes bytes [3,5) ("ul"), giving "[1n\n}\n" + ",2"*150 + "]".
// C reports hasError=false at all four progress callbacks for this input,
// so every Go callback must too. No progress poll in this input falls
// between a deferral and its resolution (which recomputes again at
// resolveDeferredSkip), so the callbacks alone cannot pin the
// deferral-time recompute; the logger hook below also records p.hasError
// at the deferral moment, which is the value the sibling advance's poll
// would read in that same advance.
func TestRecoverDeferredSkipRecomputesHasErrorForProgress(t *testing.T) {
	tables := loadJSONTestTables(t)
	oldSrc := []byte("[1nul\n}\n" + strings.Repeat(",2", 150) + "]")
	newSrc := append(append([]byte{}, oldSrc[:3]...), oldSrc[5:]...)

	p, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	oldTree, stop := p.Parse(oldSrc)
	if stop != "" || oldTree == nil {
		t.Fatalf("parse of old source failed: stop=%q tree=%v", stop, oldTree)
	}
	defer oldTree.Release()
	oldTree.Edit(Edit{
		StartByte: 3, OldEndByte: 5, NewEndByte: 3,
		StartRow: 0, StartCol: 3, OldEndRow: 0, OldEndCol: 5, NewEndRow: 0, NewEndCol: 3,
	})

	// The deferred head is observable at the sibling's "process version"
	// log line, before the sibling lexes and resolves the deferral: the
	// same logger hook the dominated-path test above uses. That hook also
	// records p.hasError at each "skip_token" log line: recover logs the
	// skip before taking a fast path, so the last such value before a
	// deferral is the flag the deferred recompute must clear.
	sawDeferredSkip := false
	var hasErrorAtDeferredSkip []bool
	var hasErrorAtLastSkipTokenBeforeDeferredSkip []bool
	lastSkipTokenHasError := false
	type progressCall struct {
		offset   uint32
		hasError bool
	}
	var progressValues []progressCall
	p.SetLogger(func(msg string) {
		if strings.HasPrefix(msg, "skip_token") {
			lastSkipTokenHasError = p.hasError
		}
		for i := range p.heads {
			if p.heads[i].status == headAwaitingSkip {
				sawDeferredSkip = true
				hasErrorAtDeferredSkip = append(hasErrorAtDeferredSkip, p.hasError)
				hasErrorAtLastSkipTokenBeforeDeferredSkip = append(hasErrorAtLastSkipTokenBeforeDeferredSkip, lastSkipTokenHasError)
				break
			}
		}
	})
	p.SetProgress(func(offset uint32, hasError bool) bool {
		progressValues = append(progressValues, progressCall{offset: offset, hasError: hasError})
		return false
	})

	type parseResult struct {
		tree *Tree
		stop string
	}
	done := make(chan parseResult, 1)
	go func() {
		tree, stop := p.ParseWith(newSrc, oldTree)
		done <- parseResult{tree: tree, stop: stop}
	}()
	var tree *Tree
	var stop2 string
	select {
	case result := <-done:
		tree, stop2 = result.tree, result.stop
	case <-time.After(20 * time.Second):
		t.Fatalf("incremental reparse did not finish within 20 seconds (progress callbacks so far: %d)", len(progressValues))
	}
	if stop2 != "" || tree == nil {
		t.Fatalf("incremental reparse failed: stop=%q tree=%v", stop2, tree)
	}
	defer tree.Release()

	if !sawDeferredSkip {
		t.Fatalf("deferred skip path did not run (no headAwaitingSkip head observed, progress callbacks=%d, values=%v)", len(progressValues), progressValues)
	}
	if len(progressValues) == 0 {
		t.Fatalf("progress callback never ran during incremental reparse")
	}
	for _, hasError := range hasErrorAtLastSkipTokenBeforeDeferredSkip {
		if !hasError {
			t.Fatalf("hasError=false at the last skip_token log line before the deferred skip, want true: the input no longer puts the parser in error before the deferral, so the test no longer exercises the deferred recompute (values=%v, at deferral=%v, progress=%v)", hasErrorAtLastSkipTokenBeforeDeferredSkip, hasErrorAtDeferredSkip, progressValues)
		}
	}
	for _, hasError := range hasErrorAtDeferredSkip {
		if hasError {
			t.Fatalf("hasError=true while a head was headAwaitingSkip, want false at deferral (values=%v, progress=%v)", hasErrorAtDeferredSkip, progressValues)
		}
	}
	for _, call := range progressValues {
		if call.hasError {
			t.Fatalf("progress callback hasError=true at offset %d, want all false (calls=%d, values=%v)", call.offset, len(progressValues), progressValues)
		}
	}
}

// TestRecoverHasErrorCleanAndEmptyInputs covers the inputs the fast-skip
// test above does not: empty input (recovery never runs and both C and Go
// make zero progress callbacks, so no callback is required, but the parse
// must still return a tree with an empty stop reason) and clean input
// without a final newline (every recorded hasError must be false).
func TestRecoverHasErrorCleanAndEmptyInputs(t *testing.T) {
	tables := loadJSONTestTables(t)
	cases := []struct {
		name            string
		src             []byte
		requireCallback bool
	}{
		{name: "empty", src: []byte{}, requireCallback: false},
		{name: "clean_without_final_newline", src: []byte("[" + strings.Repeat("1,", 400) + "1]"), requireCallback: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewParser(Config{Tables: tables})
			if err != nil {
				t.Fatal(err)
			}
			var progressValues []bool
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
				tree, stop := p.Parse(tc.src)
				done <- parseResult{tree: tree, stop: stop}
			}()
			var tree *Tree
			var stop string
			select {
			case result := <-done:
				tree, stop = result.tree, result.stop
			case <-time.After(20 * time.Second):
				t.Fatalf("parse of %s did not finish within 20 seconds (progress callbacks so far: %d)", tc.name, len(progressValues))
			}
			if tree != nil {
				defer tree.Release()
			}
			if stop != "" || tree == nil {
				t.Fatalf("parse failed: stop=%q tree=%v", stop, tree)
			}
			if tc.requireCallback {
				if len(progressValues) == 0 {
					t.Fatalf("progress callback never ran for clean input")
				}
			}
			for _, hasError := range progressValues {
				if hasError {
					t.Fatalf("progress callback hasError=true for %s, want all false (calls=%d, values=%v)", tc.name, len(progressValues), progressValues)
				}
			}
		})
	}
}
