package overlay

// Tests for the rev-ov5 review findings fixed in overlay.go:
// BLOCKER 1 (quadratic leaf widening on whitespace-free input),
// the data race between Layer.Tree reading a base tree and
// Layer.Close releasing it, MAJOR 2 / MINOR 1 (structural and leaf
// walks interning Nodes on the stored trees while holding the entry
// locks), and NIT 1 / NIT 3 (ChangedRangesSince error reporting and
// Source/Document slice capacity). Every body runs under
// linRunWithDeadline (lineage_test.go), so a hang inside a single
// call is caught by the deadline instead of hanging the package.

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// widenMinJSON builds a whitespace-free JSON object with n entries.
// When mid is non-empty it replaces the middle entry's value.
func widenMinJSON(n int, mid string) string {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		v := fmt.Sprintf("%d", i)
		if i == n/2 && mid != "" {
			v = mid
		}
		fmt.Fprintf(&b, "\"k%d\":%s", i, v)
	}
	b.WriteString("}\n")
	return b.String()
}

// widenSpaceFreeJS builds space-free JavaScript statements
// a<i>=f(<i>,[<i>]); with the middle statement's first argument
// changed to 777777 in the second result.
func widenSpaceFreeJS(n int) (string, string) {
	var b, c strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "a%d=f(%d,[%d]);", i, i, i)
		v := i
		if i == n/2 {
			v = 777777
		}
		fmt.Fprintf(&c, "a%d=f(%d,[%d]);", i, v, i)
	}
	return b.String() + "\n", c.String() + "\n"
}

// widenMustCover fails unless some range fully covers [start,end).
func widenMustCover(t *testing.T, ranges []gotreesitter.Range, start, end int, what string) {
	t.Helper()
	for _, r := range ranges {
		if int(r.StartByte) <= start && end <= int(r.EndByte) {
			return
		}
	}
	t.Fatalf("%s: no range covers [%d,%d): %v", what, start, end, ranges)
}

// widenHeapInUse returns HeapInuse after two garbage collections.
func widenHeapInUse() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapInuse
}

// TestWidenMinifiedJSONChangedRanges: a one-value edit in about
// 50 KB of minified JSON must return ranges covering the changed
// value within 2 seconds in both modes. Before the widening fix
// this took about 40 seconds (rev-ov5 BLOCKER 1).
func TestWidenMinifiedJSONChangedRanges(t *testing.T) {
	linRunWithDeadline(t, 15*time.Second, func(t *testing.T) {
		lang := grammars.JsonLanguage()
		oldSrc := widenMinJSON(5000, "")
		newSrc := widenMinJSON(5000, "777777")
		if len(newSrc) < 45_000 {
			t.Fatalf("fixture too small: %d bytes, want about 50 KB", len(newSrc))
		}
		pos := strings.Index(newSrc, "777777")
		if pos < 0 {
			t.Fatalf("fixture does not contain the changed value")
		}
		for _, fresh := range []bool{false, true} {
			base := NewWithOptions(Options{FreshParse: fresh})
			defer base.Close()
			if err := base.Put("f.json", Document{Language: lang, Source: []byte(oldSrc)}); err != nil {
				t.Fatalf("base Put: %v", err)
			}
			child, err := base.Fork()
			if err != nil {
				t.Fatalf("Fork: %v", err)
			}
			defer child.Close()
			if err := child.Put("f.json", Document{Language: lang, Source: []byte(newSrc)}); err != nil {
				t.Fatalf("child Put: %v", err)
			}
			start := time.Now()
			ranges, err := child.ChangedRanges("f.json")
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("fresh=%v: ChangedRanges: %v", fresh, err)
			}
			if elapsed >= 2*time.Second {
				t.Fatalf("minified JSON (%d bytes) fresh=%v: ChangedRanges took %v, want under 2s", len(newSrc), fresh, elapsed)
			}
			widenMustCover(t, ranges, pos, pos+len("777777"), "changed value")
			t.Logf("minified JSON %d bytes fresh=%v: ChangedRanges in %v (%d ranges)", len(newSrc), fresh, elapsed, len(ranges))
		}
	})
}

// TestWidenSpaceFreeJSChangedRanges: the same bound and coverage for
// about 40 KB of JavaScript with no spaces, in both modes.
func TestWidenSpaceFreeJSChangedRanges(t *testing.T) {
	linRunWithDeadline(t, 15*time.Second, func(t *testing.T) {
		lang := grammars.JavascriptLanguage()
		oldSrc, newSrc := widenSpaceFreeJS(2500)
		if len(newSrc) < 35_000 {
			t.Fatalf("fixture too small: %d bytes, want about 40 KB", len(newSrc))
		}
		pos := strings.Index(newSrc, "777777")
		if pos < 0 {
			t.Fatalf("fixture does not contain the changed value")
		}
		for _, fresh := range []bool{false, true} {
			base := NewWithOptions(Options{FreshParse: fresh})
			defer base.Close()
			if err := base.Put("f.js", Document{Language: lang, Source: []byte(oldSrc)}); err != nil {
				t.Fatalf("base Put: %v", err)
			}
			child, err := base.Fork()
			if err != nil {
				t.Fatalf("Fork: %v", err)
			}
			defer child.Close()
			if err := child.Put("f.js", Document{Language: lang, Source: []byte(newSrc)}); err != nil {
				t.Fatalf("child Put: %v", err)
			}
			start := time.Now()
			ranges, err := child.ChangedRanges("f.js")
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("fresh=%v: ChangedRanges: %v", fresh, err)
			}
			if elapsed >= 2*time.Second {
				t.Fatalf("space-free JS (%d bytes) fresh=%v: ChangedRanges took %v, want under 2s", len(newSrc), fresh, elapsed)
			}
			widenMustCover(t, ranges, pos, pos+len("777777"), "changed value")
			t.Logf("space-free JS %d bytes fresh=%v: ChangedRanges in %v (%d ranges)", len(newSrc), fresh, elapsed, len(ranges))
		}
	})
}

// TestWidenDeepJSONChangedRanges: JSON nested 10,000 deep with the
// centre value changed must return within 2 seconds in both modes
// and cover the changed value. Before the fix the FreshParse call
// took about 59 seconds.
func TestWidenDeepJSONChangedRanges(t *testing.T) {
	linRunWithDeadline(t, 15*time.Second, func(t *testing.T) {
		lang := grammars.JsonLanguage()
		const depth = 10000
		oldSrc := strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth) + "\n"
		newSrc := strings.Repeat("[", depth) + "2" + strings.Repeat("]", depth) + "\n"
		for _, fresh := range []bool{false, true} {
			base := NewWithOptions(Options{FreshParse: fresh})
			defer base.Close()
			if err := base.Put("f.json", Document{Language: lang, Source: []byte(oldSrc)}); err != nil {
				t.Fatalf("base Put: %v", err)
			}
			child, err := base.Fork()
			if err != nil {
				t.Fatalf("Fork: %v", err)
			}
			defer child.Close()
			if err := child.Put("f.json", Document{Language: lang, Source: []byte(newSrc)}); err != nil {
				t.Fatalf("child Put: %v", err)
			}
			start := time.Now()
			ranges, err := child.ChangedRanges("f.json")
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("fresh=%v: ChangedRanges: %v", fresh, err)
			}
			if elapsed >= 2*time.Second {
				t.Fatalf("nested JSON depth %d fresh=%v: ChangedRanges took %v, want under 2s", depth, fresh, elapsed)
			}
			widenMustCover(t, ranges, depth, depth+1, "changed centre value")
			t.Logf("nested JSON depth %d fresh=%v: ChangedRanges in %v (%d ranges)", depth, fresh, elapsed, len(ranges))
		}
	})
}

// TestWidenScalingMinifiedJSON: the time for 200 KB of minified JSON
// must be under 8 times the time for 50 KB (the quadratic widening
// gave a factor of about 16). Trees are built before timing so the
// measurement is the ChangedRanges computation itself. Each size is
// sampled 7 times and the minimums are compared: a single sample
// (~1 ms and ~4 ms) could catch a ~50 ms stall on a loaded runner
// and fail spuriously (rev-ov6 MINOR 3). Each sample builds a fresh
// pair of layers, because ChangedRanges caches its result on the
// entry and a repeat call would time only the cache.
func TestWidenScalingMinifiedJSON(t *testing.T) {
	linRunWithDeadline(t, 60*time.Second, func(t *testing.T) {
		lang := grammars.JsonLanguage()
		const samples = 7
		measure := func(n int) (time.Duration, int) {
			oldSrc := widenMinJSON(n, "")
			newSrc := widenMinJSON(n, "777777")
			best := time.Duration(0)
			for sample := 0; sample < samples; sample++ {
				base := New()
				if err := base.Put("f.json", Document{Language: lang, Source: []byte(oldSrc)}); err != nil {
					base.Close()
					t.Fatalf("base Put: %v", err)
				}
				child, err := base.Fork()
				if err != nil {
					base.Close()
					t.Fatalf("Fork: %v", err)
				}
				if err := child.Put("f.json", Document{Language: lang, Source: []byte(newSrc)}); err != nil {
					child.Close()
					base.Close()
					t.Fatalf("child Put: %v", err)
				}
				if _, err := base.Tree("f.json"); err != nil {
					child.Close()
					base.Close()
					t.Fatalf("base Tree: %v", err)
				}
				if _, err := child.Tree("f.json"); err != nil {
					child.Close()
					base.Close()
					t.Fatalf("child Tree: %v", err)
				}
				start := time.Now()
				ranges, err := child.ChangedRanges("f.json")
				elapsed := time.Since(start)
				if err != nil {
					child.Close()
					base.Close()
					t.Fatalf("ChangedRanges: %v", err)
				}
				if len(ranges) == 0 {
					child.Close()
					base.Close()
					t.Fatalf("ChangedRanges returned no ranges for a changed value")
				}
				child.Close()
				base.Close()
				if best == 0 || elapsed < best {
					best = elapsed
				}
			}
			return best, len(newSrc)
		}
		t50, size50 := measure(5000)
		t200, size200 := measure(20000)
		t.Logf("minified JSON ChangedRanges (minimum of %d samples): 50 KB (%d bytes) in %v; 200 KB (%d bytes) in %v", samples, size50, t50, size200, t200)
		if t200 >= 8*t50 {
			t.Fatalf("scaling: %d bytes took %v, %d bytes took %v (minimums of %d samples): ratio at least 8x, want under 8x", size200, t200, size50, t50, samples)
		}
	})
}

// TestWidenChangedRangesSinceRetainsNoNodes: 20 calls of
// ChangedRangesSince across two layers (a FreshParse stack, so the
// structural route runs) on a Go file of about 50 KB must not retain
// nodes on the stored trees: heap in use after two GCs grows by
// under 1 MB. Walking the stored trees interned about 6 MB of Node
// objects for a file this size (rev-ov5 MAJOR 2).
func TestWidenChangedRangesSinceRetainsNoNodes(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, func(t *testing.T) {
		lang := grammars.GoLanguage()
		var b strings.Builder
		b.WriteString("package p\n\n")
		for i := 0; i < 1500; i++ {
			fmt.Fprintf(&b, "func f%d() int { return %d }\n", i, i)
		}
		oldSrc := b.String()
		newSrc := strings.Replace(oldSrc, "return 750 }", "return 777777 }", 1)
		if newSrc == oldSrc {
			t.Fatalf("fixture edit did not change the source")
		}
		if len(newSrc) < 40_000 {
			t.Fatalf("fixture too small: %d bytes, want about 50 KB", len(newSrc))
		}
		base := NewWithOptions(Options{FreshParse: true})
		defer base.Close()
		if err := base.Put("f.go", Document{Language: lang, Source: []byte(oldSrc)}); err != nil {
			t.Fatalf("base Put: %v", err)
		}
		child, err := base.Fork()
		if err != nil {
			t.Fatalf("Fork: %v", err)
		}
		defer child.Close()
		if err := child.Put("f.go", Document{Language: lang, Source: []byte(newSrc)}); err != nil {
			t.Fatalf("child Put: %v", err)
		}
		if _, err := base.Tree("f.go"); err != nil {
			t.Fatalf("base Tree: %v", err)
		}
		if _, err := child.Tree("f.go"); err != nil {
			t.Fatalf("child Tree: %v", err)
		}
		before := widenHeapInUse()
		var ranges []gotreesitter.Range
		for i := 0; i < 20; i++ {
			r, err := child.ChangedRangesSince(base, "f.go")
			if err != nil {
				t.Fatalf("call %d: ChangedRangesSince: %v", i, err)
			}
			if len(r) == 0 {
				t.Fatalf("call %d: ChangedRangesSince returned no ranges for a changed value", i)
			}
			ranges = r
		}
		runtime.KeepAlive(ranges)
		after := widenHeapInUse()
		growth := int64(after) - int64(before)
		t.Logf("ChangedRangesSince x20 on %d-byte Go file: heap in use %d -> %d (growth %d bytes)", len(newSrc), before, after, growth)
		if growth >= 1<<20 {
			t.Fatalf("heap in use grew by %d bytes after 20 ChangedRangesSince calls, want under 1 MB (nodes are being retained on the stored trees)", growth)
		}
	})
}

// TestWidenDocumentSourceCapacity: Source and Document return slices
// whose capacity equals their length, so a caller's append cannot
// write into the stored bytes (rev-ov5 NIT 3).
func TestWidenDocumentSourceCapacity(t *testing.T) {
	linRunWithDeadline(t, 10*time.Second, func(t *testing.T) {
		lang := grammars.GoLanguage()
		content := []byte("package p\n\nvar x = 1\n")
		backing := make([]byte, len(content), len(content)+32)
		copy(backing, content)
		layer := New()
		defer layer.Close()
		if err := layer.Put("f.go", Document{Language: lang, Source: backing}); err != nil {
			t.Fatalf("Put: %v", err)
		}
		src, ok := layer.Source("f.go")
		if !ok {
			t.Fatalf("Source: not found")
		}
		if cap(src) != len(src) {
			t.Fatalf("Source capacity = %d, want == length %d", cap(src), len(src))
		}
		doc, ok := layer.Document("f.go")
		if !ok {
			t.Fatalf("Document: not found")
		}
		if cap(doc.Source) != len(doc.Source) {
			t.Fatalf("Document.Source capacity = %d, want == length %d", cap(doc.Source), len(doc.Source))
		}
		appended := append(src, []byte("PAYLOADPAYLOAD")...)
		appendedDoc := append(doc.Source, []byte("OTHERPAYLOAD")...)
		runtime.KeepAlive(appended)
		runtime.KeepAlive(appendedDoc)
		src2, ok := layer.Source("f.go")
		if !ok || !bytes.Equal(src2, content) {
			t.Fatalf("Source after appends = %q, %v; want unchanged %q", src2, ok, content)
		}
		doc2, ok := layer.Document("f.go")
		if !ok || !bytes.Equal(doc2.Source, content) {
			t.Fatalf("Document after appends = %q, %v; want unchanged %q", doc2.Source, ok, content)
		}
		full := backing[:cap(backing)]
		for i := len(content); i < len(full); i++ {
			if full[i] != 0 {
				t.Fatalf("append overwrote stored backing at byte %d: %q (capacity was not capped)", i, full[len(content):])
			}
		}
	})
}

type widenFailingTokenSource struct{}

func (widenFailingTokenSource) Next() gotreesitter.Token { return gotreesitter.Token{} }

// TestWidenChangedRangesSinceSurfacesTokenError: on its early
// whole-document paths (name missing in the ancestor, languages
// differing, a TokenSource present) ChangedRangesSince must report
// this layer's build/parse error the way ChangedRanges does, not a
// whole-document range with a nil error (rev-ov5 NIT 1).
func TestWidenChangedRangesSinceSurfacesTokenError(t *testing.T) {
	linRunWithDeadline(t, 15*time.Second, func(t *testing.T) {
		jsonLang := grammars.JsonLanguage()
		goLang := grammars.GoLanguage()
		boom := errors.New("widen token factory boom")
		factory := func([]byte) (gotreesitter.TokenSource, error) {
			return nil, boom
		}
		cases := []struct {
			name     string
			basePut  bool
			baseLang *gotreesitter.Language
			baseSrc  string
			topLang  *gotreesitter.Language
			topSrc   string
		}{
			{"token source same language", true, jsonLang, "{\"a\":1}\n", jsonLang, "{\"a\":2}\n"},
			{"missing in ancestor", false, jsonLang, "", jsonLang, "{\"a\":2}\n"},
			{"language differs", true, jsonLang, "{\"a\":1}\n", goLang, "package p\n\nvar x = 1\n"},
		}
		for _, c := range cases {
			base := New()
			defer base.Close()
			if c.basePut {
				if err := base.Put("f", Document{Language: c.baseLang, Source: []byte(c.baseSrc)}); err != nil {
					t.Fatalf("%s: base Put: %v", c.name, err)
				}
			}
			child, err := base.Fork()
			if err != nil {
				t.Fatalf("%s: Fork: %v", c.name, err)
			}
			defer child.Close()
			if err := child.Put("f", Document{Language: c.topLang, Source: []byte(c.topSrc), TokenSource: factory}); err != nil {
				t.Fatalf("%s: child Put: %v", c.name, err)
			}
			if _, err := child.ChangedRanges("f"); err == nil {
				t.Fatalf("%s: ChangedRanges returned a nil error, want the token factory error (fixture stopped exercising the rule)", c.name)
			}
			ranges, err := child.ChangedRangesSince(base, "f")
			if err == nil {
				t.Fatalf("%s: ChangedRangesSince = %v, nil; want the build/parse error ChangedRanges reports", c.name, ranges)
			}
			if ranges != nil {
				t.Fatalf("%s: ChangedRangesSince = %v with error %v, want nil ranges", c.name, ranges, err)
			}
			t.Logf("%s: ChangedRangesSince error = %v (as ChangedRanges reports)", c.name, err)
		}
	})
}

// TestWidenTreeCloseRace: a stress test of Tree on a child racing
// Put replacements on the child and Close of both the child and
// the base. It is not a regression test for the data race it was
// written for (buildEntryLockedInner reading the base tree's
// HasError without holding the base entry's mutex, the race in
// d8-race-overlay.log): it passes on the code from before that fix,
// so it does not pin it. That race was observed with
// TestPutCloseTreeRace in overlay_test.go under the race detector,
// about once in two package runs, and that test is the one that
// showed it. 2,000 iterations; meaningful under the race detector.
// The Tree goroutine deliberately does not read the tree it gets
// back: a concurrent Put or Close ends the returned tree's
// validity by contract.
func TestWidenTreeCloseRace(t *testing.T) {
	linRunWithDeadline(t, 180*time.Second, func(t *testing.T) {
		lang := grammars.GoLanguage()
		name := "main.go"
		variants := [][]byte{
			[]byte("package p\n\nfunc f() {}\n"),
			[]byte("// one\npackage p\n\nfunc f() {}\n"),
			[]byte("package p\n\nfunc longerName() {}\n"),
			[]byte("// two two\npackage p\n\nfunc f() {\n\tprintln(1)\n}\n"),
		}
		const iterations = 2000
		for iter := 0; iter < iterations; iter++ {
			root := New()
			if err := root.Put(name, Document{Language: lang, Source: variants[0]}); err != nil {
				t.Fatalf("iteration %d: root Put: %v", iter, err)
			}
			child, err := root.Fork()
			if err != nil {
				root.Close()
				t.Fatalf("iteration %d: Fork: %v", iter, err)
			}
			if err := child.Put(name, Document{Language: lang, Source: variants[1]}); err != nil {
				child.Close()
				root.Close()
				t.Fatalf("iteration %d: child Put: %v", iter, err)
			}

			start := make(chan struct{})
			stop := make(chan struct{})
			errCh := make(chan error, 4)
			report := func(err error) {
				if err == nil || errors.Is(err, ErrClosed) || errors.Is(err, ErrNotFound) {
					return
				}
				select {
				case errCh <- err:
				default:
				}
			}
			stopped := func() bool {
				select {
				case <-stop:
					return true
				default:
					return false
				}
			}

			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for i := 0; i < 4; i++ {
					if stopped() {
						return
					}
					_, err := child.Tree(name)
					report(err)
				}
			}()
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for i := 0; i < 4; i++ {
					if stopped() {
						return
					}
					report(child.Put(name, Document{Language: lang, Source: variants[i%len(variants)]}))
				}
			}()
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				child.Close()
				root.Close()
			}()
			close(start)

			done := make(chan struct{})
			go func() {
				wg.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				close(stop)
				select {
				case <-done:
				case <-time.After(10 * time.Second):
				}
				child.Close()
				root.Close()
				t.Fatalf("iteration %d: Tree/Put/Close race timed out", iter)
			}
			close(errCh)
			for err := range errCh {
				child.Close()
				root.Close()
				t.Fatalf("iteration %d: %v", iter, err)
			}
			child.Close()
			root.Close()
		}
	})
}

// TestWidenSnapshotCopyPanicReleasesFirstCopy: the closures that
// take two tree copies under the entry locks (snapshotEntryTrees,
// the snapshot in ChangedRangesSince, and
// computeIncrementalChangedRanges) must release the first copy if
// the second Copy panics (rev-ov6 NIT 5). The panic is injected
// through treeCopyHook (nil in production): its first call returns
// a real copy, recorded here, and its second call panics. A
// released copy has no root, while the recorded first copy is
// checked to have one when it was made, so RootNode() == nil after
// the panic shows the first copy was released.
func TestWidenSnapshotCopyPanicReleasesFirstCopy(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, func(t *testing.T) {
		lang := grammars.GoLanguage()
		name := "f.go"
		base := New()
		defer base.Close()
		if err := base.Put(name, Document{Language: lang, Source: []byte("package p\n\nfunc f() {}\n")}); err != nil {
			t.Fatalf("base Put: %v", err)
		}
		child, err := base.Fork()
		if err != nil {
			t.Fatalf("Fork: %v", err)
		}
		defer child.Close()
		if err := child.Put(name, Document{Language: lang, Source: []byte("// one\npackage p\n\nfunc f() {}\n")}); err != nil {
			t.Fatalf("child Put: %v", err)
		}
		if _, err := base.Tree(name); err != nil {
			t.Fatalf("base Tree: %v", err)
		}
		if _, err := child.Tree(name); err != nil {
			t.Fatalf("child Tree: %v", err)
		}
		_, descEnt := child.lookupEntry(name)
		_, ancEnt := base.lookupEntry(name)
		if descEnt == nil || ancEnt == nil || descEnt == ancEnt || descEnt.tree == nil || ancEnt.tree == nil {
			t.Fatalf("fixture entries: desc=%p anc=%p", descEnt, ancEnt)
		}
		if descEnt.kind != kindIncremental || descEnt.editedCopy == nil {
			t.Fatalf("fixture: child entry kind=%v editedCopy=%v, want an incremental entry with an edited copy", descEnt.kind, descEnt.editedCopy)
		}

		sentinel := errors.New("widen: injected second copy panic")
		expectFirstReleased := func(what string, body func()) {
			calls := 0
			var first *gotreesitter.Tree
			firstLive := false
			treeCopyHook = func(tr *gotreesitter.Tree) *gotreesitter.Tree {
				calls++
				if calls == 1 {
					first = tr.Copy()
					firstLive = first != nil && first.RootNode() != nil
					return first
				}
				panic(sentinel)
			}
			// Clear the hook even if this case fails or hangs and
			// linRunWithDeadline gives up, so later tests are unaffected.
			t.Cleanup(func() { treeCopyHook = nil })
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				body()
			}()
			treeCopyHook = nil
			if recovered != any(sentinel) {
				t.Fatalf("%s: recovered %v, want the injected copy panic", what, recovered)
			}
			if calls != 2 {
				t.Fatalf("%s: snapshot copy hook called %d times, want 2 (first copy, then panicking second)", what, calls)
			}
			if !firstLive {
				t.Fatalf("%s: fixture first copy had no root when made, so its release cannot be observed", what)
			}
			if first == nil || first.RootNode() != nil {
				t.Fatalf("%s: first copy was not released when the second copy panicked", what)
			}
		}

		expectFirstReleased("snapshotEntryTrees", func() {
			snapshotEntryTrees(descEnt, ancEnt)
		})
		expectFirstReleased("snapshotEntryTrees same entry", func() {
			snapshotEntryTrees(descEnt, descEnt)
		})
		expectFirstReleased("computeIncrementalChangedRanges", func() {
			computeIncrementalChangedRanges(descEnt)
		})
		expectFirstReleased("ChangedRangesSince snapshot", func() {
			child.ChangedRangesSince(base, name)
		})

		// Normal path (hook cleared): both copies are handed to
		// the caller unreleased, and no entry lock was leaked by
		// the panics above (this call locks both entries again).
		if treeCopyHook != nil {
			t.Fatalf("treeCopyHook still set after the panic cases")
		}
		oldCopy, newCopy, ok := snapshotEntryTrees(descEnt, ancEnt)
		if !ok || oldCopy == nil || newCopy == nil {
			t.Fatalf("snapshotEntryTrees on the normal path = (%v, %v, %v), want two copies", oldCopy, newCopy, ok)
		}
		if oldCopy.RootNode() == nil || newCopy.RootNode() == nil {
			oldCopy.Release()
			newCopy.Release()
			t.Fatalf("snapshotEntryTrees handed back a released copy on the normal path")
		}
		oldCopy.Release()
		newCopy.Release()
		if oldCopy.RootNode() != nil || newCopy.RootNode() != nil {
			t.Fatalf("fixture: released copy still has a root, so the panic cases above cannot observe a release")
		}
		ranges, err := child.ChangedRanges(name)
		if err != nil {
			t.Fatalf("ChangedRanges after the panic cases: %v", err)
		}
		if len(ranges) == 0 {
			t.Fatalf("ChangedRanges after the panic cases returned no ranges for a changed file")
		}
	})
}
