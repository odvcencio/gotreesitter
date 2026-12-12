package ccore

import (
	"testing"
	"time"
)

// bpTables is a minimal table set for the balance progress tests: symbol 1 is
// a visible leaf, 3 a hidden repeat symbol, 4 a visible root symbol, and
// production 0 carries no alias.
func bpTables() *Tables {
	const (
		tokEscape  Symbol = 1
		tokContent Symbol = 2
		hiddenRep  Symbol = 3
		visString  Symbol = 4
		visContent Symbol = 5
	)
	meta := make([]SymbolMeta, 6)
	meta[tokEscape] = SymbolMeta{Visible: true, Named: true}
	meta[tokContent] = SymbolMeta{Visible: false, Named: false}
	meta[hiddenRep] = SymbolMeta{Visible: false, Named: false}
	meta[visString] = SymbolMeta{Visible: true, Named: true}
	meta[visContent] = SymbolMeta{Visible: true, Named: true}
	tables := &Tables{
		TokenCount: 3,
		StateCount: 2,
		Meta:       meta,
		Alias:      [][]Symbol{nil, {0, visContent}},
		Actions: []ActionEntry{
			{Actions: []Action{
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 1},
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 0},
			}},
		},
	}
	tables.Prepare()
	return tables
}

func bpParser(tables *Tables, fresh bool, progress func(uint32, bool) bool) *Parser {
	p := &Parser{t: tables, progress: progress}
	p.Store = newStoreCore().view()
	p.beginParse(fresh)
	return p
}

func bpBalance(t *testing.T, p *Parser) bool {
	t.Helper()
	type result struct {
		ok    bool
		panic any
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			r.panic = recover()
			done <- r
		}()
		r.ok = p.balance()
	}()
	select {
	case r := <-done:
		if r.panic != nil {
			t.Fatalf("balance() panicked: %v", r.panic)
		}
		return r.ok
	case <-time.After(20 * time.Second):
		t.Fatal("balance() timed out")
		return false
	}
}

// bpUnaryChain builds n visible unary internal nodes (symbol 4) over one leaf.
func bpUnaryChain(p *Parser, n int) Handle {
	cur := p.newLeaf(1, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false)
	for i := 0; i < n; i++ {
		cur = p.newNode(4, []Handle{cur}, 0)
	}
	return cur
}

func TestBalanceDiscoveryDoesNotCountAsParserProgress(t *testing.T) {
	tables := bpTables()
	run := func(fresh bool, n int, refuse bool, withLedger bool) (bool, int, int) {
		progressCalls := 0
		ledPolls := 0
		p := bpParser(tables, fresh, func(uint32, bool) bool {
			progressCalls++
			return false
		})
		root := bpUnaryChain(p, n)
		if withLedger {
			p.led.SetPoll(func(int64, bool) bool {
				ledPolls++
				return !refuse
			})
		}
		p.finished = root
		p.opCount = 0
		ok := bpBalance(t, p)
		return ok, progressCalls, ledPolls
	}

	cases := []struct {
		name       string
		fresh      bool
		n          int
		withLedger bool
		wantCalls  int
	}{
		{"fresh 70 no ledger", true, 70, false, 0},
		{"fresh 70 ledger", true, 70, true, 0},
		{"incremental 70 no ledger", false, 70, false, 0},
		{"incremental 70 ledger", false, 70, true, 0},
		{"fresh 100 no ledger", true, 100, false, 1},
		{"fresh 100 ledger", true, 100, true, 1},
		{"incremental 100 ledger", false, 100, true, 1},
	}
	for _, tc := range cases {
		ok, calls, _ := run(tc.fresh, tc.n, false, tc.withLedger)
		if !ok {
			t.Fatalf("%s: balance() returned false, want true", tc.name)
		}
		if calls != tc.wantCalls {
			t.Fatalf("%s: progress calls = %d, want %d", tc.name, calls, tc.wantCalls)
		}
	}

	// A ledger refusal during discovery stops the balance without ever
	// invoking the public progress callback.
	ok, calls, polls := run(true, 150, true, true)
	if ok {
		t.Fatal("ledger refusal during discovery: balance() returned true, want false")
	}
	if calls != 0 {
		t.Fatalf("ledger refusal during discovery: progress calls = %d, want 0", calls)
	}
	if polls == 0 {
		t.Fatal("ledger refusal during discovery: ledger was never polled")
	}
	// The incremental (new-record marks) discovery walk must stop too.
	ok, calls, polls = run(false, 150, true, true)
	if ok {
		t.Fatal("incremental ledger refusal during discovery: balance() returned true, want false")
	}
	if calls != 0 {
		t.Fatalf("incremental ledger refusal during discovery: progress calls = %d, want 0", calls)
	}
	if polls == 0 {
		t.Fatal("incremental ledger refusal during discovery: ledger was never polled")
	}
}

func bpLeaf(p *Parser, sym Symbol) Handle {
	return p.newLeaf(sym, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false)
}

// bpSpine builds a hidden binary repeat spine of the given repeat depth over
// a depth-0 base arm (two leaves).
func bpSpine(p *Parser, depth int) Handle {
	cur := p.newNode(3, []Handle{bpLeaf(p, 1), bpLeaf(p, 1)}, 0)
	for i := 0; i < depth; i++ {
		cur = p.newNode(3, []Handle{cur, bpLeaf(p, 1)}, 0)
	}
	return cur
}

func TestBalanceCompressionProgressMatchesC(t *testing.T) {
	// The C conversion itself, pinned directly.
	for _, tc := range []struct {
		i    uint32
		want int
	}{
		{1, 1},
		{15, 1},
		{16, 1},
		{32, 2},
		{4080, 255},
		{4096, 0},
		{4112, 1},
	} {
		if got := compressionProgressOperations(tc.i); got != tc.want {
			t.Fatalf("compressionProgressOperations(%d) = %d, want %d", tc.i, got, tc.want)
		}
	}

	tables := bpTables()

	// Main fixture: top's left/right repeat-depth difference is 8192, so the
	// first requested compression is i=4096 and performs all 4096 rotations.
	// C/parser.c:1955 narrows its contribution to uint8(4096>>4)=0, so the
	// first callback fires only after the second compression (i=2048).
	buildMain := func(progress func(uint32, bool) bool) (*Parser, Handle, Handle) {
		p := bpParser(tables, true, progress)
		left := bpSpine(p, 8192)
		top := p.newNode(3, []Handle{left, bpLeaf(p, 1)}, 0)
		return p, left, top
	}

	// Witness on a separate identical tree: the first compression really can
	// perform its full requested rotation count.
	{
		p, _, top := buildMain(nil)
		var tmp []Handle
		_, rotated, aliasBlocked := p.compressCount(top, 4096, &tmp)
		if aliasBlocked {
			t.Fatal("witness: compression blocked by an alias")
		}
		if rotated != 4096 {
			t.Fatalf("witness: first compression rotated %d, want the full 4096", rotated)
		}
	}

	var p *Parser
	calls := 0
	compAtFirst := -1
	p, left, top := buildMain(func(uint32, bool) bool {
		calls++
		if calls == 1 {
			compAtFirst = int(p.compressions)
		}
		return true // cancel on the first callback
	})
	if d := p.repeatDepth(left); d != 8192 {
		t.Fatalf("left spine repeatDepth = %d, want 8192", d)
	}
	tr := p.rec(top)
	kids := p.kidSpan(tr.childrenStart, tr.childCount)
	if delta := p.repeatDepth(kids[0]) - p.repeatDepth(kids[len(kids)-1]); delta != 8192 {
		t.Fatalf("top left/right depth difference = %d, want 8192", delta)
	}
	if p.rec(top).flags&heapRepeatSpineAlias != 0 {
		t.Fatal("top spine carries heapRepeatSpineAlias, want an unaliased spine")
	}
	p.finished = top
	p.opCount = 0
	if bpBalance(t, p) {
		t.Fatal("balance() returned true, want false after the first callback cancels")
	}
	if calls != 1 {
		t.Fatalf("progress calls = %d, want 1", calls)
	}
	if compAtFirst != 2 {
		t.Fatalf("first callback after %d compressions, want 2 (C narrows 4096>>4 to 0)", compAtFirst)
	}

	// Partial-compression control: the same requested sizes (4096, then 2048)
	// but the first compression stops well short of 4096 rotations because
	// the first-child spine is short while the repeat depth is inflated by a
	// deep last child. The callback position must follow the requested sizes,
	// not the completed rotations, so it still fires after compression 2.
	buildPartial := func(progress func(uint32, bool) bool) (*Parser, Handle, Handle) {
		p := bpParser(tables, true, progress)
		short := bpSpine(p, 4081)
		deep := bpSpine(p, 8191)
		mid := p.newNode(3, []Handle{short, deep}, 0)
		top := p.newNode(3, []Handle{mid, bpLeaf(p, 1)}, 0)
		return p, mid, top
	}
	{
		p, _, top := buildPartial(nil)
		var tmp []Handle
		_, rotated, aliasBlocked := p.compressCount(top, 4096, &tmp)
		if aliasBlocked {
			t.Fatal("partial witness: compression blocked by an alias")
		}
		if rotated >= 4096 || rotated < 1600 {
			t.Fatalf("partial witness: first compression rotated %d, want a partial count in [1600,4096)", rotated)
		}
	}

	calls = 0
	compAtFirst = -1
	var mid Handle
	p, mid, top = buildPartial(func(uint32, bool) bool {
		calls++
		if calls == 1 {
			compAtFirst = int(p.compressions)
		}
		return true
	})
	if d := p.repeatDepth(mid); d != 8192 {
		t.Fatalf("partial mid repeatDepth = %d, want 8192", d)
	}
	tr = p.rec(top)
	kids = p.kidSpan(tr.childrenStart, tr.childCount)
	if delta := p.repeatDepth(kids[0]) - p.repeatDepth(kids[len(kids)-1]); delta != 8192 {
		t.Fatalf("partial top left/right depth difference = %d, want 8192", delta)
	}
	p.finished = top
	p.opCount = 0
	if bpBalance(t, p) {
		t.Fatal("partial: balance() returned true, want false after the first callback cancels")
	}
	if calls != 1 {
		t.Fatalf("partial: progress calls = %d, want 1", calls)
	}
	if compAtFirst != 2 {
		t.Fatalf("partial: first callback after %d compressions, want 2 (requested, not completed, counts)", compAtFirst)
	}
}
