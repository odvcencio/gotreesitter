package ccore

import (
	"io"
	"sync"
	"testing"
)

func TestStoppedTreeLifecycleAndConcurrency(t *testing.T) {
	tb := linTables(t)
	tb.BuildAscii()
	p, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}

	tr := NewStoppedTree()
	if tr.Root() == 0 || tr.Released() {
		t.Fatalf("NewStoppedTree root=%d released=%t", tr.Root(), tr.Released())
	}
	if tr.PageBytes() != 0 {
		t.Fatalf("PageBytes() = %d, want 0", tr.PageBytes())
	}
	if tr.StoreFailure() != "" {
		t.Fatalf("StoreFailure() = %q, want empty", tr.StoreFailure())
	}
	if got := p.LiveRecords(tr); got != 0 {
		t.Fatalf("LiveRecords() = %d, want 0", got)
	}
	rd := tr.Reader()
	if rd.Symbol(tr.Root()) != symError || !rd.Visible(tr.Root()) || !rd.Named(tr.Root()) || rd.ErrorCost(tr.Root()) == 0 {
		t.Fatalf("unexpected stopped error record: sym=%d vis=%t named=%t cost=%d",
			rd.Symbol(tr.Root()), rd.Visible(tr.Root()), rd.Named(tr.Root()), rd.ErrorCost(tr.Root()))
	}
	if sz := rd.Size(tr.Root()); sz.Bytes() != 0 || sz.Row() != 0 || sz.Col() != 0 {
		t.Fatalf("stopped error record size = %+v, want zero", sz)
	}
	hash, rows := p.Records(tr, io.Discard)
	if rows != 1 || hash == 0 {
		t.Fatalf("Records() = (%x, %d), want 1 row", hash, rows)
	}

	// Edit is a safe no-op on the static stopped tree.
	tr.Edit(Edit{StartByte: 0, OldEndByte: 0, NewEndByte: 1})
	if after, _ := p.Records(tr, io.Discard); after != hash {
		t.Fatal("an edit changed the static stopped tree")
	}

	// Concurrent Copy, Records, and Release must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 64; j++ {
				cp := tr.Copy()
				if cp == nil {
					t.Errorf("Copy() returned nil")
					return
				}
				if _, rows := p.Records(cp, io.Discard); rows != 1 {
					t.Errorf("copy Records() rows = %d, want 1", rows)
				}
				cp.Release()
			}
		}()
	}
	wg.Wait()

	// Passing a stopped tree to ParseWith parses fresh in a new store.
	fresh, stop := p.ParseWith([]byte("1"), tr)
	if stop != "" || fresh == nil || fresh.Root() == 0 {
		t.Fatalf("ParseWith(stopped) failed: stop=%q tree=%v", stop, fresh)
	}
	fresh.Release()

	tr.Release()
	if !tr.Released() || tr.Root() != 0 {
		t.Fatalf("after Release: released=%t root=%d", tr.Released(), tr.Root())
	}
	if tr.Copy() != nil {
		t.Fatal("Copy() after Release returned non-nil")
	}
	tr.Release() // idempotent
}

func TestWorkLimitsIterationAndNode(t *testing.T) {
	tb := linTables(t)
	tb.BuildAscii()
	p, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}
	src := []byte("[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20]")

	p.SetWorkLimits(WorkLimits{IterationLimit: 5})
	tr, stop := p.Parse(src)
	if tr != nil || stop != StopIterationLimit {
		t.Fatalf("IterationLimit=5: tree=%v stop=%q, want nil and %q", tr, stop, StopIterationLimit)
	}
	if ops := p.Operations(); ops <= 5 {
		t.Fatalf("Operations() = %d, want > 5", ops)
	}

	p.SetWorkLimits(WorkLimits{NodeLimit: 5})
	tr, stop = p.Parse(src)
	if tr != nil || stop != StopNodeLimit {
		t.Fatalf("NodeLimit=5: tree=%v stop=%q, want nil and %q", tr, stop, StopNodeLimit)
	}
	if recs := p.CreatedRecords(); recs <= 5 {
		t.Fatalf("CreatedRecords() = %d, want > 5", recs)
	}

	p.Reset()
	tr, stop = p.Parse(src)
	if tr == nil || stop != "" {
		t.Fatalf("after Reset(): tree=%v stop=%q, want accepted tree", tr, stop)
	}
	tr.Release()
}

func TestAmbiguityObserverHook(t *testing.T) {
	tb := linTables(t)
	tb.BuildAscii()
	p, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}
	actionCalls := 0
	condenseCalls := 0
	p.SetAmbiguityObserver(&AmbiguityObserver{
		OnAction: func(state uint16, lookahead Symbol, actions []Action, versions int) {
			actionCalls++
		},
		OnCondense: func(before bool, states []uint16) {
			condenseCalls++
		},
	})
	// Invalid syntax forces multi-version error recovery in JSON, exercising both hooks.
	tr, stop := p.Parse([]byte("{[1, 2}"))
	if tr == nil || stop != "" {
		t.Fatalf("Parse with observer failed: stop=%q", stop)
	}
	tr.Release()
	if actionCalls == 0 || condenseCalls == 0 {
		t.Fatalf("observer calls: actions=%d condense=%d, want > 0 for both", actionCalls, condenseCalls)
	}
	prevActions, prevCondense := actionCalls, condenseCalls
	p.Reset()
	tr2, stop := p.Parse([]byte("{[1, 2}"))
	if tr2 == nil || stop != "" {
		t.Fatalf("Parse after Reset failed: stop=%q", stop)
	}
	tr2.Release()
	if actionCalls != prevActions || condenseCalls != prevCondense {
		t.Fatalf("Reset did not clear AmbiguityObserver: actions %d->%d condense %d->%d", prevActions, actionCalls, prevCondense, condenseCalls)
	}
}

// A1-06: the accept splice creates the final root record after the last
// per-step node-limit check, so a completed parse must be checked against
// the record threshold before it is published. The crossing step may still
// allocate more records than the threshold; it just may not succeed.
func TestNodeLimitIncludesAcceptRoot(t *testing.T) {
	tb := zeroKeywordTables(nil)
	p, err := NewParser(Config{Tables: tb})
	if err != nil {
		t.Fatal(err)
	}
	src := []byte("a")

	base, stop := p.Parse(src)
	if stop != "" || base == nil {
		t.Fatalf("unrestricted parse: tree=%v stop=%q", base, stop)
	}
	if recs := p.CreatedRecords(); recs != 2 {
		t.Fatalf("unrestricted CreatedRecords() = %d, want 2 (reduction plus accept root)", recs)
	}
	wantDigest := p.Digest(base)
	wantHash, wantLines := p.Records(base, nil)
	if wantLines == 0 || wantHash == 0 {
		t.Fatalf("baseline Records() = (%x, %d), want nonzero hash and count", wantHash, wantLines)
	}
	base.Release()

	p.SetWorkLimits(WorkLimits{NodeLimit: 1})
	tr, stop := p.Parse(src)
	if tr != nil || stop != StopNodeLimit {
		t.Fatalf("NodeLimit=1: tree=%v stop=%q, want nil and %q", tr, stop, StopNodeLimit)
	}
	if recs := p.CreatedRecords(); recs != 2 {
		t.Fatalf("NodeLimit=1 CreatedRecords() = %d, want 2", recs)
	}
	if !p.LeaseFree() {
		t.Fatal("lease not free after the node-limit stop")
	}

	p.SetWorkLimits(WorkLimits{NodeLimit: 2})
	tr, stop = p.Parse(src)
	if stop != "" || tr == nil {
		t.Fatalf("NodeLimit=2: tree=%v stop=%q, want a successful parse", tr, stop)
	}
	if d := p.Digest(tr); d != wantDigest {
		t.Fatalf("NodeLimit=2 digest %q, want %q", d, wantDigest)
	}
	tr.Release()

	p.SetWorkLimits(WorkLimits{})
	tr, stop = p.Parse(src)
	if stop != "" || tr == nil {
		t.Fatalf("unlimited reparse: tree=%v stop=%q", tr, stop)
	}
	defer tr.Release()
	if d := p.Digest(tr); d != wantDigest {
		t.Fatalf("unlimited reparse digest %q, want %q", d, wantDigest)
	}
	if hash, lines := p.Records(tr, nil); hash != wantHash || lines != wantLines {
		t.Fatalf("unlimited reparse Records() = (%x, %d), want (%x, %d)", hash, lines, wantHash, wantLines)
	}
}

func TestNewStoppedTreeConcurrent(t *testing.T) {
	const workers = 16
	const iters = 32

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan string, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < iters; j++ {
				tr := NewStoppedTree()
				if tr == nil {
					errs <- "NewStoppedTree returned nil"
					return
				}
				root := tr.Root()
				if root != stoppedErrorRoot {
					errs <- "unexpected stopped root handle"
					return
				}
				rd := tr.Reader()
				if rd.core == nil || !rd.core.static || !rd.core.poisoned.Load() {
					errs <- "stopped store flags not initialized"
					return
				}
				if got := rd.Symbol(root); got != symError {
					errs <- "stopped root symbol is not symError"
					return
				}
				if rd.ErrorCost(root) != 1 || !rd.Visible(root) || !rd.Named(root) {
					errs <- "stopped root metadata mismatch"
					return
				}
				tr.Release()
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}
