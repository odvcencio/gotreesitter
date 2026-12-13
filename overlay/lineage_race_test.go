package overlay

// OV-RACE: one shared base -> mid -> top chain exercised concurrently
// for at least two seconds, in both parse modes. Readers call Tree,
// Source, Names, Changed, ChangedSince(base) and
// ChangedRangesSince(base, name) on top and on mid; dedicated
// flatteners call Flatten on top and on mid; writers Put and Delete
// on top; a forker Forks top and closes every fork. At the end the
// three layers are Closed in a random order while every goroutine is
// still running.
//
// The only acceptable errors are the package's documented ones
// (ErrClosed, ErrSealed, ErrNotFound, ErrNotAncestor); any other
// error, a panic, a malformed result, zero progress from any
// goroutine, or a hang fails the test. Hangs are caught twice: this
// body waits for its workers with a deadline, and the whole body is
// run through linRunWithDeadline (see lineage_test.go), which dumps
// all goroutine stacks if a single call never returns.

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// linRaceRunDuration is how long the concurrent phase runs before
// the deliberate Close phase. It must stay at or above two seconds.
const linRaceRunDuration = 2100 * time.Millisecond

// linRaceClosePause is the pause between closing successive layers
// in the shuffled Close phase, so readers observably run while some
// layers are already closed and others are still open.
const linRaceClosePause = 25 * time.Millisecond

// linRaceGoVariants lists every Go source ever Put for a name whose
// contents the readers verify (doc.go in any layer, and the
// flattener's snapshot check): base, mid, top and all writer
// variants. Readers may therefore assert that Source returns exactly
// one of these byte strings, never a torn mix.
var linRaceGoVariants = []string{
	linGoSource,
	"package p\n\n// greeting\nfunc hello(name string) string {\n\treturn \"hi \" + name\n}\n\nvar answer = 43\n",
	"package p\n\nvar answer = 44\n",
	"package p\n\nvar answer = 45",
}

var linRaceJSONVariants = []string{
	linJSONSource,
	"{\n  \"name\": \"world\",\n  \"count\": 43\n}\n",
	"{\"n\":1}\n",
}

// linRaceCounterSet holds one completed-cycle counter per goroutine,
// grouped by goroutine kind, so the test can report (and require)
// progress from every kind and every goroutine. flatteners[0]
// flattens top and flatteners[1] flattens mid.
type linRaceCounterSet struct {
	topReaders [2]atomic.Uint64
	midReaders [2]atomic.Uint64
	writers    [2]atomic.Uint64
	forkers    [1]atomic.Uint64
	flatteners [2]atomic.Uint64
}

func linRaceSum2(c *[2]atomic.Uint64) uint64 {
	return c[0].Load() + c[1].Load()
}

func linRaceAllowed(err error) bool {
	return err == nil ||
		errors.Is(err, ErrClosed) ||
		errors.Is(err, ErrSealed) ||
		errors.Is(err, ErrNotFound) ||
		errors.Is(err, ErrNotAncestor)
}

// linRaceCheckErr reports err unless it is one of the documented
// errors this test allows.
func linRaceCheckErr(what string, err error) error {
	if linRaceAllowed(err) {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}

func linRaceSortedUnique(names []string) bool {
	for i := 1; i < len(names); i++ {
		if !(names[i-1] < names[i]) {
			return false
		}
	}
	return true
}

func linRaceContainsVariant(src []byte, variants []string) bool {
	for _, v := range variants {
		if bytes.Equal(src, []byte(v)) {
			return true
		}
	}
	return false
}

func linRaceRangesErr(ranges []gotreesitter.Range) error {
	for i, r := range ranges {
		if r.StartByte > r.EndByte {
			return fmt.Errorf("range %d has StartByte %d > EndByte %d", i, r.StartByte, r.EndByte)
		}
		if r.StartPoint.Row > r.EndPoint.Row ||
			(r.StartPoint.Row == r.EndPoint.Row && r.StartPoint.Column > r.EndPoint.Column) {
			return fmt.Errorf("range %d has StartPoint %+v after EndPoint %+v", i, r.StartPoint, r.EndPoint)
		}
		if i > 0 && ranges[i-1].StartByte > r.StartByte {
			return fmt.Errorf("ranges out of order at %d: %+v after %+v", i, r, ranges[i-1])
		}
	}
	return nil
}

func linRaceSend(errCh chan<- error, err error) {
	select {
	case errCh <- err:
	default:
	}
}

// linRaceRun runs fn, converting a panic into a test failure error
// (with a stack) and forwarding the first error any goroutine
// reports. A panic must fail the test, not crash past it.
func linRaceRun(errCh chan<- error, fn func() error) {
	defer func() {
		if r := recover(); r != nil {
			linRaceSend(errCh, fmt.Errorf("panic: %v\n%s", r, debug.Stack()))
		}
	}()
	if err := fn(); err != nil {
		linRaceSend(errCh, err)
	}
}

func linRaceStopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// linRaceReaderCycle performs one full read cycle against layer for
// one rotating name. The returned tree is deliberately not
// dereferenced: Tree documents that the tree stays valid only until
// the owning layer is closed or replaces the entry, and this test
// closes layers and replaces entries concurrently, so touching the
// tree after Tree returns could observe a released tree. The nil
// check, the error classification and every other call's result are
// still asserted.
func linRaceReaderCycle(layer, base *Layer, name string) error {
	tree, err := layer.Tree(name)
	if err := linRaceCheckErr(fmt.Sprintf("Tree(%q)", name), err); err != nil {
		return err
	}
	if err == nil && tree == nil {
		return fmt.Errorf("Tree(%q) returned a nil tree with a nil error", name)
	}

	if src, ok := layer.Source(name); ok {
		switch name {
		case "doc.go":
			if !linRaceContainsVariant(src, linRaceGoVariants) {
				return fmt.Errorf("Source(%q) = %q, want one of the known doc.go variants", name, src)
			}
		case "doc.json":
			if !linRaceContainsVariant(src, linRaceJSONVariants) {
				return fmt.Errorf("Source(%q) = %q, want one of the known doc.json variants", name, src)
			}
		}
	}

	if names := layer.Names(); !linRaceSortedUnique(names) {
		return fmt.Errorf("Names() = %v, want sorted unique names", names)
	}
	if changed := layer.Changed(); !linRaceSortedUnique(changed) {
		return fmt.Errorf("Changed() = %v, want sorted unique names", changed)
	}

	changedSince, err := layer.ChangedSince(base)
	if err := linRaceCheckErr("ChangedSince(base)", err); err != nil {
		return err
	}
	if err == nil && !linRaceSortedUnique(changedSince) {
		return fmt.Errorf("ChangedSince(base) = %v, want sorted unique names", changedSince)
	}

	ranges, err := layer.ChangedRangesSince(base, name)
	if err := linRaceCheckErr(fmt.Sprintf("ChangedRangesSince(base, %q)", name), err); err != nil {
		return err
	}
	if err == nil {
		if rerr := linRaceRangesErr(ranges); rerr != nil {
			return fmt.Errorf("ChangedRangesSince(base, %q): %w", name, rerr)
		}
	}
	return nil
}

func linRaceReaderLoop(layer, base *Layer, counter *atomic.Uint64, stop <-chan struct{}) error {
	names := []string{
		"doc.go",
		"doc.json",
		"mid.json",
		"top.json",
		"scratch.go",
		"scratch.json",
		"keep.go",
		"empty.json",
		"missing.go",
	}
	for iter := 0; !linRaceStopped(stop); iter++ {
		if err := linRaceReaderCycle(layer, base, names[iter%len(names)]); err != nil {
			return err
		}
		counter.Add(1)
		if iter%32 == 31 {
			runtime.Gosched()
		}
	}
	return nil
}

type linRacePutSpec struct {
	name     string
	lang     *gotreesitter.Language
	variants []string
}

func linRaceWriterLoop(top *Layer, goLang, jsonLang *gotreesitter.Language, writerIdx int, counter *atomic.Uint64, stop <-chan struct{}) error {
	specs := []linRacePutSpec{
		{name: "doc.go", lang: goLang, variants: linRaceGoVariants},
		{name: "doc.json", lang: jsonLang, variants: linRaceJSONVariants},
		{name: "scratch.go", lang: goLang, variants: linRaceGoVariants},
		{name: "scratch.json", lang: jsonLang, variants: linRaceJSONVariants},
	}
	for iter := 0; !linRaceStopped(stop); iter++ {
		spec := specs[(iter+writerIdx)%len(specs)]
		variant := spec.variants[(iter+writerIdx)%len(spec.variants)]
		// Each Put gets a fresh source slice; it is never modified
		// after Put, as Document requires.
		err := top.Put(spec.name, Document{Language: spec.lang, Source: []byte(variant)})
		if err := linRaceCheckErr(fmt.Sprintf("Put(%q)", spec.name), err); err != nil {
			return err
		}
		if iter%3 == 2 {
			delName := "scratch.go"
			if writerIdx%2 == 1 {
				delName = "scratch.json"
			}
			if err := linRaceCheckErr(fmt.Sprintf("Delete(%q)", delName), top.Delete(delName)); err != nil {
				return err
			}
		}
		if iter%7 == 6 {
			if err := linRaceCheckErr("Delete(doc.json)", top.Delete("doc.json")); err != nil {
				return err
			}
		}
		counter.Add(1)
		if iter%32 == 31 {
			runtime.Gosched()
		}
	}
	return nil
}

// linRaceForkCycle forks top, exercises the child's view briefly
// and always closes the child before returning.
func linRaceForkCycle(top, base *Layer) error {
	child, err := top.Fork()
	if err := linRaceCheckErr("Fork(top)", err); err != nil {
		return err
	}
	if err != nil {
		return nil
	}
	return func() error {
		defer child.Close()
		if names := child.Names(); !linRaceSortedUnique(names) {
			return fmt.Errorf("fork Names() = %v, want sorted unique names", names)
		}
		if _, terr := child.Tree("doc.go"); terr != nil {
			if cerr := linRaceCheckErr("fork Tree(doc.go)", terr); cerr != nil {
				return cerr
			}
		}
		if _, terr := child.ChangedSince(base); terr != nil {
			if cerr := linRaceCheckErr("fork ChangedSince(base)", terr); cerr != nil {
				return cerr
			}
		}
		ranges, err := child.ChangedRangesSince(base, "doc.go")
		if err := linRaceCheckErr("fork ChangedRangesSince(base, doc.go)", err); err != nil {
			return err
		}
		if err == nil {
			if rerr := linRaceRangesErr(ranges); rerr != nil {
				return fmt.Errorf("fork ChangedRangesSince(base, doc.go): %w", rerr)
			}
		}
		return nil
	}()
}

func linRaceForkerLoop(top, base *Layer, counter *atomic.Uint64, stop <-chan struct{}) error {
	for iter := 0; !linRaceStopped(stop); iter++ {
		if err := linRaceForkCycle(top, base); err != nil {
			return err
		}
		counter.Add(1)
		if iter%16 == 15 {
			runtime.Gosched()
		}
	}
	return nil
}

// linRaceFlattenCycle flattens layer, checks the independent root,
// and always closes the flattened layer before returning. The
// flattened layer is owned by this goroutine alone, so exercising
// its Tree (and dereferencing that tree) cannot race a concurrent
// Close of the source chain: Flatten copies built trees and the
// copy is independent.
func linRaceFlattenCycle(layer *Layer) error {
	flat, err := layer.Flatten()
	if err := linRaceCheckErr("Flatten", err); err != nil {
		return err
	}
	if err != nil {
		return nil
	}
	return func() error {
		defer flat.Close()
		if flat.Parent() != nil {
			return fmt.Errorf("Flatten() Parent() = %v, want nil", flat.Parent())
		}
		if names := flat.Names(); !linRaceSortedUnique(names) {
			return fmt.Errorf("Flatten() Names() = %v, want sorted unique names", names)
		}
		if src, ok := flat.Source("doc.go"); ok && !linRaceContainsVariant(src, linRaceGoVariants) {
			return fmt.Errorf("Flatten() Source(doc.go) = %q, want one of the known doc.go variants", src)
		}
		tree, err := flat.Tree("doc.go")
		if err := linRaceCheckErr("Flatten() Tree(doc.go)", err); err != nil {
			return err
		}
		if err == nil && (tree == nil || tree.RootNode() == nil) {
			return fmt.Errorf("Flatten() Tree(doc.go) returned no root")
		}
		return nil
	}()
}

func linRaceFlattenerLoop(layer *Layer, counter *atomic.Uint64, stop <-chan struct{}) error {
	for iter := 0; !linRaceStopped(stop); iter++ {
		if err := linRaceFlattenCycle(layer); err != nil {
			return err
		}
		counter.Add(1)
		if iter%16 == 15 {
			runtime.Gosched()
		}
	}
	return nil
}

func linRaceSharedChain(t *testing.T, freshParse bool) {
	t.Helper()
	goLang := grammars.GoLanguage()
	jsonLang := grammars.JsonLanguage()
	if goLang == nil || jsonLang == nil {
		t.Fatalf("go/json grammar is not available")
	}

	var base *Layer
	if freshParse {
		base = NewWithOptions(Options{FreshParse: true})
	} else {
		base = New()
	}
	defer base.Close()
	linMustPut(t, base, "doc.go", Document{Language: goLang, Source: []byte(linRaceGoVariants[0])})
	linMustPut(t, base, "doc.json", Document{Language: jsonLang, Source: []byte(linRaceJSONVariants[0])})
	linMustPut(t, base, "keep.go", Document{Language: goLang, Source: []byte("package p\n\nvar keep = 1\n")})
	linMustPut(t, base, "empty.json", Document{Language: jsonLang, Source: []byte{}})

	mid := linMustFork(t, base)
	defer mid.Close()
	linMustPut(t, mid, "doc.go", Document{Language: goLang, Source: []byte(linRaceGoVariants[1])})
	linMustPut(t, mid, "mid.json", Document{Language: jsonLang, Source: []byte(linRaceJSONVariants[1])})
	linMustPut(t, mid, "mid.go", Document{Language: goLang, Source: []byte("package p\n\nvar mid = 1\n")})

	top := linMustFork(t, mid)
	defer top.Close()
	linMustPut(t, top, "doc.go", Document{Language: goLang, Source: []byte(linRaceGoVariants[2])})
	linMustPut(t, top, "doc.json", Document{Language: jsonLang, Source: []byte(linRaceJSONVariants[1])})
	linMustPut(t, top, "top.json", Document{Language: jsonLang, Source: []byte(linRaceJSONVariants[2])})
	if err := top.Delete("keep.go"); err != nil {
		t.Fatalf("top Delete keep.go: %v", err)
	}

	counters := &linRaceCounterSet{}
	stop := make(chan struct{})
	// One slot per goroutine plus slack: linRaceSend never blocks.
	errCh := make(chan error, 16)
	var wg sync.WaitGroup
	launch := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			linRaceRun(errCh, fn)
		}()
	}

	for i := 0; i < 2; i++ {
		counter := &counters.topReaders[i]
		launch(func() error { return linRaceReaderLoop(top, base, counter, stop) })
	}
	for i := 0; i < 2; i++ {
		counter := &counters.midReaders[i]
		launch(func() error { return linRaceReaderLoop(mid, base, counter, stop) })
	}
	for i := 0; i < 2; i++ {
		counter := &counters.writers[i]
		writerIdx := i
		launch(func() error { return linRaceWriterLoop(top, goLang, jsonLang, writerIdx, counter, stop) })
	}
	launch(func() error { return linRaceForkerLoop(top, base, &counters.forkers[0], stop) })
	launch(func() error { return linRaceFlattenerLoop(top, &counters.flatteners[0], stop) })
	launch(func() error { return linRaceFlattenerLoop(mid, &counters.flatteners[1], stop) })

	start := time.Now()
	time.Sleep(linRaceRunDuration)
	concurrentElapsed := time.Since(start)

	// Close the shared chain in a random order while every
	// goroutine above is still running.
	type namedLayer struct {
		name  string
		layer *Layer
	}
	order := []namedLayer{{"base", base}, {"mid", mid}, {"top", top}}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	rng.Shuffle(len(order), func(i, j int) {
		order[i], order[j] = order[j], order[i]
	})
	closeOrder := make([]string, len(order))
	for i, e := range order {
		closeOrder[i] = e.name
		e.layer.Close()
		if i < len(order)-1 {
			time.Sleep(linRaceClosePause)
		}
	}
	close(stop)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatalf("workers did not stop within 15s of stop (possible hang); goroutine stacks:\n%s", linAllGoroutineStacks())
	}

	select {
	case err := <-errCh:
		t.Fatalf("concurrent worker: %v", err)
	default:
	}

	t.Logf("mode freshParse=%v concurrentPhase=%s closeOrder=%v iterations: topReaders=[%d %d] total=%d midReaders=[%d %d] total=%d writers=[%d %d] total=%d forkers=[%d] flatteners(top)=%d flatteners(mid)=%d flattenersTotal=%d",
		freshParse, concurrentElapsed, closeOrder,
		counters.topReaders[0].Load(), counters.topReaders[1].Load(), linRaceSum2(&counters.topReaders),
		counters.midReaders[0].Load(), counters.midReaders[1].Load(), linRaceSum2(&counters.midReaders),
		counters.writers[0].Load(), counters.writers[1].Load(), linRaceSum2(&counters.writers),
		counters.forkers[0].Load(),
		counters.flatteners[0].Load(), counters.flatteners[1].Load(), linRaceSum2(&counters.flatteners))

	if concurrentElapsed < 2*time.Second {
		t.Fatalf("concurrent phase lasted %s, want at least 2s", concurrentElapsed)
	}
	progress := []struct {
		what string
		got  uint64
	}{
		{"top reader 0", counters.topReaders[0].Load()},
		{"top reader 1", counters.topReaders[1].Load()},
		{"mid reader 0", counters.midReaders[0].Load()},
		{"mid reader 1", counters.midReaders[1].Load()},
		{"writer 0", counters.writers[0].Load()},
		{"writer 1", counters.writers[1].Load()},
		{"forker", counters.forkers[0].Load()},
		{"flattener(top)", counters.flatteners[0].Load()},
		{"flattener(mid)", counters.flatteners[1].Load()},
	}
	for _, p := range progress {
		if p.got == 0 {
			t.Fatalf("%s completed no iterations in %s (concurrent phase); a goroutine kind made no progress", p.what, concurrentElapsed)
		}
	}
}

func linRaceSharedChainBody(t *testing.T) {
	linRaceSharedChain(t, false)
}

func linRaceSharedChainFreshBody(t *testing.T) {
	linRaceSharedChain(t, true)
}

func TestLineageRaceSharedChain(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linRaceSharedChainBody)
}

func TestLineageRaceSharedChainFreshParse(t *testing.T) {
	linRunWithDeadline(t, 30*time.Second, linRaceSharedChainFreshBody)
}
