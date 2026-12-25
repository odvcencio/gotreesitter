package engine

import (
	"runtime"
	"strings"
	"sync"
	"testing"
)

// buildPrefixContainerLanguage builds a container grammar that accepts one
// TEXT prefix token before '[', e.g. "é[1+2]" or "ab[1+2]". The prefix is
// outside the injected content range, so edits there can change UTF-16
// lengths without changing any byte ranges.
//
//	document -> prefix LBRACKET content RBRACKET
//	prefix   -> TEXT
//	content  -> TEXT
//
// Symbols: 0 EOF, 1 "[", 2 "]", 3 TEXT, 4 document, 5 content, 6 prefix.
func buildPrefixContainerLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:       "prefixcontainer",
		SymbolCount:        7,
		TokenCount:         4,
		ExternalTokenCount: 0,
		StateCount:         9,
		LargeStateCount:    9,
		InitialState:       1,
		FieldCount:         0,
		ProductionIDCount:  3,

		SymbolNames: []string{"EOF", "[", "]", "TEXT", "document", "content", "prefix"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "[", Visible: true, Named: false},
			{SymbolName: "]", Visible: true, Named: false},
			{SymbolName: "TEXT", Visible: true, Named: true},
			{SymbolName: "document", Visible: true, Named: true},
			{SymbolName: "content", Visible: true, Named: true},
			{SymbolName: "prefix", Visible: true, Named: true},
		},
		FieldNames: []string{""},

		FieldMapSlices:  [][2]uint16{{0, 0}, {0, 0}, {0, 0}},
		FieldMapEntries: []FieldMapEntry{},

		ParseActions: []ParseActionEntry{
			{Actions: nil}, // 0 error
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},                                   // 1 shift TEXT (prefix)
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 6, ChildCount: 1, ProductionID: 1}}}, // 2 prefix -> TEXT
			{Actions: []ParseAction{{Type: ParseActionShift, State: 4}}},                                   // 3 shift '['
			{Actions: []ParseAction{{Type: ParseActionShift, State: 5}}},                                   // 4 shift TEXT (content)
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 5, ChildCount: 1, ProductionID: 0}}}, // 5 content -> TEXT
			{Actions: []ParseAction{{Type: ParseActionShift, State: 7}}},                                   // 6 shift ']'
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 4, ChildCount: 4, ProductionID: 2}}}, // 7 document
			{Actions: []ParseAction{{Type: ParseActionAccept}}},                                            // 8 accept
		},

		// Columns: EOF(0), [(1), ](2), TEXT(3), document(4), content(5), prefix(6)
		ParseTable: [][]uint16{
			{0, 0, 0, 0, 0, 0, 0}, // 0 error
			{0, 0, 0, 1, 8, 0, 3}, // 1 start: TEXT shift, prefix goto 3, document goto 8
			{2, 2, 2, 2, 0, 0, 0}, // 2 saw prefix TEXT: reduce prefix
			{0, 3, 0, 0, 0, 0, 0}, // 3 saw prefix: shift '['
			{0, 0, 0, 4, 0, 6, 0}, // 4 saw '[': TEXT shift, content goto 6
			{5, 5, 5, 5, 0, 0, 0}, // 5 saw content TEXT: reduce content
			{0, 0, 6, 0, 0, 0, 0}, // 6 saw content: shift ']'
			{7, 7, 7, 7, 0, 0, 0}, // 7 saw ']': reduce document
			{8, 0, 0, 0, 0, 0, 0}, // 8 saw document: accept on EOF
		},

		LexModes: []LexMode{
			{LexState: 0}, {LexState: 0}, {LexState: 0},
			{LexState: 0}, {LexState: 0}, {LexState: 0},
			{LexState: 0}, {LexState: 0}, {LexState: 0},
		},

		LexStates: []LexState{
			{
				AcceptToken: 0, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '[', Hi: '[', NextState: 1},
					{Lo: ']', Hi: ']', NextState: 2},
					{Lo: '!', Hi: 'Z', NextState: 3},
					{Lo: '^', Hi: '~', NextState: 3},
					{Lo: 0x80, Hi: 0xFF, NextState: 3},
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
			{AcceptToken: 1, Skip: false, Default: -1, EOF: -1},
			{AcceptToken: 2, Skip: false, Default: -1, EOF: -1},
			{
				AcceptToken: 3, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '!', Hi: 'Z', NextState: 3},
					{Lo: '^', Hi: '~', NextState: 3},
					{Lo: 0x80, Hi: 0xFF, NextState: 3},
				},
			},
			{
				AcceptToken: 0, Skip: true, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
		},
	})
}

func prefixInjectionParser(t *testing.T, parentLang, childLang *Language) *InjectionParser {
	t.Helper()
	ip := NewInjectionParser()
	ip.RegisterLanguage("prefixcontainer", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)
	if err := ip.RegisterInjectionQuery("prefixcontainer", `((content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children))`); err != nil {
		t.Fatal(err)
	}
	return ip
}

// 2029-1: a same-size in-place edit inside the child range must invalidate
// the old child even though the retained source aliases the edited buffer.
func TestInjectionInPlaceSameSizeEditInvalidatesChild(t *testing.T) {
	t.Run("edit inside child", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		src := []byte("[1+2]")
		oldResult, err := ip.Parse(src, "container")
		if err != nil {
			t.Fatal(err)
		}
		if len(oldResult.Injections) != 1 {
			t.Fatalf("injections = %d, want 1", len(oldResult.Injections))
		}
		oldChild := oldResult.Injections[0].Tree
		// In-place same-length replacement via the documented idiom: this
		// writes "[112]" into the very array the old parse retained.
		src = append(src[:2], append([]byte("1"), src[3:]...)...)
		if string(src) != "[112]" {
			t.Fatalf("setup src = %q, want %q", src, "[112]")
		}
		oldResult.Tree.Edit(InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 3, StartPoint: Point{0, 2}, OldEndPoint: Point{0, 3}, NewEndPoint: Point{0, 3}})
		newResult, err := ip.ParseIncremental(src, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		if len(newResult.Injections) != 1 {
			t.Fatalf("injections = %d, want 1", len(newResult.Injections))
		}
		inj := newResult.Injections[0]
		if inj.Tree == oldChild {
			t.Fatalf("stale child tree reused for in-place edited input; SExpr = %s", inj.Tree.RootNode().SExpr(childLang))
		}
		srcCopy := append([]byte(nil), src...)
		a2AssertChildMatchesFresh(t, parentLang, childLang, srcCopy, inj)
	})

	t.Run("in-place edit outside child still reuses", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		src := []byte("[1+2] ")
		oldResult, err := ip.Parse(src, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		// Replace the trailing space with a tab, in place, outside [1,4).
		src = append(src[:5], append([]byte("\t"), src[6:]...)...)
		oldResult.Tree.Edit(InputEdit{StartByte: 5, OldEndByte: 6, NewEndByte: 6, StartPoint: Point{0, 5}, OldEndPoint: Point{0, 6}, NewEndPoint: Point{0, 6}})
		newResult, err := ip.ParseIncremental(src, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		if newResult.Injections[0].Tree != oldChild {
			t.Fatal("child was reparsed for an in-place edit outside its ranges")
		}
	})
}

// 2029-2: a child whose range starts with padding has a root starting after
// the range start; that alone must not reject reuse. Incomplete coverage at
// the end must still reject.
func TestInjectionChildRootStartingAfterRangeStartReusable(t *testing.T) {
	t.Run("unit", func(t *testing.T) {
		childLang := buildArithmeticLanguage()
		doc := []byte("[ 1+2]")
		p := NewParser(childLang)
		tree, err := p.ParseIncremental(doc[1:5], nil)
		if err != nil {
			t.Fatal(err)
		}
		victim := Range{StartByte: 1, EndByte: 5, StartPoint: Point{0, 1}, EndPoint: Point{0, 5}}
		rebaseInjectionTree(tree, doc, victim)
		if root := tree.RootNode(); root.StartByte() <= victim.StartByte {
			t.Fatalf("setup: root start = %d, want > %d (padding)", root.StartByte(), victim.StartByte)
		}
		if !injectionTreeReusable(tree, []Range{victim}, doc, childLang, InputEncodingUTF8) {
			t.Fatal("child with padding at range start was rejected")
		}
		// End-side incompleteness must still reject: range extends past root.
		tooFar := Range{StartByte: 1, EndByte: 6, StartPoint: Point{0, 1}, EndPoint: Point{0, 6}}
		if injectionTreeReusable(tree, []Range{tooFar}, doc, childLang, InputEncodingUTF8) {
			t.Fatal("child was reusable for a range extending past its root end")
		}
		tooFarPoint := Range{StartByte: 1, EndByte: 5, StartPoint: Point{0, 1}, EndPoint: Point{0, 6}}
		if injectionTreeReusable(tree, []Range{tooFarPoint}, doc, childLang, InputEncodingUTF8) {
			t.Fatal("child was reusable for a range ending after its root end point")
		}
	})

	t.Run("end to end", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := NewInjectionParser()
		ip.RegisterLanguage("container", parentLang)
		ip.RegisterLanguage("arithmetic", childLang)
		q := `((content) @injection.content (#offset! @injection.content 0 -1 0 0) (#set! injection.language "arithmetic") (#set! injection.include-children))`
		if err := ip.RegisterInjectionQuery("container", q); err != nil {
			t.Fatal(err)
		}
		source := []byte("[ 1+2]")
		oldResult, err := ip.Parse(source, "container")
		if err != nil {
			t.Fatal(err)
		}
		if len(oldResult.Injections) != 1 {
			t.Fatalf("injections = %d, want 1", len(oldResult.Injections))
		}
		oldChild := oldResult.Injections[0].Tree
		if got := oldResult.Injections[0].Ranges[0].StartByte; got != 1 {
			t.Fatalf("setup: child range start = %d, want 1", got)
		}
		newResult, err := ip.ParseIncremental(source, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		if newResult.Injections[0].Tree != oldChild {
			t.Fatal("child with padding at range start was reparsed on unchanged input")
		}
	})
}

// 2029-3: UTF-16 incremental parses reuse children after edits outside the
// child range, and a reused child's UTF-16 map follows the new document.
func TestInjectionUTF16ChildReuseAfterOutsideEdit(t *testing.T) {
	t.Run("append after child reuses pointer", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, childLang)
		oldResult, err := ip.ParseUTF16(utf16Units("[1+2]"), "container")
		if err != nil {
			t.Fatal(err)
		}
		oldChild := oldResult.Injections[0].Tree
		newUnits := utf16Units("[1+2] ")
		if !oldResult.Tree.EditUTF16(UTF16Edit{StartCodeUnit: 5, OldEndCodeUnit: 5, NewEndCodeUnit: 6}, newUnits) {
			t.Fatal("EditUTF16 returned false")
		}
		newResult, err := ip.ParseIncrementalUTF16(newUnits, "container", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		inj := newResult.Injections[0]
		if inj.Tree != oldChild {
			t.Fatal("utf16 child was reparsed for an edit after its range")
		}
		got, ok := inj.Tree.UTF16RangeForNode(inj.Tree.RootNode())
		if !ok {
			t.Fatal("UTF16RangeForNode failed")
		}
		if got != inj.Ranges[0] {
			t.Fatalf("child utf16 range = %+v, want %+v", got, inj.Ranges[0])
		}
	})

	t.Run("same byte length edit before child changes utf16 length", func(t *testing.T) {
		parentLang := buildPrefixContainerLanguage()
		childLang := buildArithmeticLanguage()
		ip := prefixInjectionParser(t, parentLang, childLang)
		oldUnits := utf16Units("é[1+2]")
		oldResult, err := ip.ParseUTF16(oldUnits, "prefixcontainer")
		if err != nil {
			t.Fatal(err)
		}
		if len(oldResult.Injections) != 1 {
			t.Fatalf("injections = %d, want 1 (%+v)", len(oldResult.Injections), oldResult.Injections)
		}
		oldChild := oldResult.Injections[0].Tree
		if got, want := oldResult.Injections[0].Ranges[0].StartCodeUnit, uint32(2); got != want {
			t.Fatalf("setup: old child utf16 start = %d, want %d", got, want)
		}
		// Sentinel in the parse runtime: Tree.Copy preserves it, a reparse
		// does not. This distinguishes reuse-by-copy from reparsing.
		rt := oldChild.ParseRuntime()
		rt.TokensConsumed = 424242
		oldChild.setParseRuntime(rt)

		newUnits := utf16Units("ab[1+2]")
		if !oldResult.Tree.EditUTF16(UTF16Edit{StartCodeUnit: 0, OldEndCodeUnit: 1, NewEndCodeUnit: 2}, newUnits) {
			t.Fatal("EditUTF16 returned false")
		}
		newResult, err := ip.ParseIncrementalUTF16(newUnits, "prefixcontainer", oldResult)
		if err != nil {
			t.Fatal(err)
		}
		inj := newResult.Injections[0]
		if inj.Tree == nil {
			t.Fatal("new child tree is nil")
		}
		if inj.Tree.ParseRuntime().TokensConsumed != 424242 {
			t.Fatalf("child was reparsed instead of reused: tokens = %d, want sentinel 424242", inj.Tree.ParseRuntime().TokensConsumed)
		}
		if got := inj.Ranges[0]; got.StartCodeUnit != 3 || got.EndCodeUnit != 6 {
			t.Fatalf("new child utf16 range = %+v, want units 3-6", got)
		}
		gotRange, ok := inj.Tree.UTF16RangeForNode(inj.Tree.RootNode())
		if !ok {
			t.Fatal("UTF16RangeForNode failed")
		}
		if gotRange != inj.Ranges[0] {
			t.Fatalf("child utf16 range = %+v, want %+v (stale utf16 map)", gotRange, inj.Ranges[0])
		}
		if got := inj.Tree.RootNode().Text(inj.Tree.Source()); got != "1+2" {
			t.Fatalf("child text = %q, want %q", got, "1+2")
		}
		if inj.Tree.SourceEncoding() != InputEncodingUTF16 {
			t.Fatalf("child encoding = %v, want UTF16", inj.Tree.SourceEncoding())
		}
		if got := string(inj.Tree.Source()); got != "ab[1+2]" {
			t.Fatalf("copied child Source() = %q, want new document %q", got, "ab[1+2]")
		}
		wantUnits := utf16Units("ab[1+2]")
		gotUnits := inj.Tree.SourceUTF16()
		if len(gotUnits) != len(wantUnits) {
			t.Fatalf("copied child SourceUTF16() = %v, want new units %v", gotUnits, wantUnits)
		}
		for i := range wantUnits {
			if gotUnits[i] != wantUnits[i] {
				t.Fatalf("copied child SourceUTF16() = %v, want new units %v", gotUnits, wantUnits)
			}
		}
	})
}

// 2029-4: a nested call of findInjections must not rebuild the transferred-tree
// set, and must not copy the injections inside it. Allocations per no-edit
// ParseIncremental should grow linearly with nesting depth, not quadratically.
func TestInjectionFindAndReuseAllocationsGrowLinearly(t *testing.T) {
	measure := func(depth int) uint64 {
		t.Helper()
		arith := buildArithmeticLanguage()
		ip := NewInjectionParser()
		ip.RegisterLanguage("arithmetic", arith)
		ip.SetMaxDepth(depth)
		if err := ip.RegisterInjectionQuery("arithmetic", `((NUMBER) @injection.content (#set! injection.language "arithmetic"))`); err != nil {
			t.Fatal(err)
		}
		source := []byte("1+2")
		result, err := ip.Parse(source, "arithmetic")
		if err != nil {
			t.Fatal(err)
		}
		// Warm up parser/query caches.
		result, err = ip.ParseIncremental(source, "arithmetic", result)
		if err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := ip.ParseIncremental(source, "arithmetic", result); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	alloc100 := measure(100)
	alloc200 := measure(200)
	t.Logf("no-edit ParseIncremental allocations: depth100=%d depth200=%d", alloc100, alloc200)
	if alloc100 == 0 {
		t.Fatalf("measured zero allocations at depth 100")
	}
	// Linear growth is a ratio of 2; copying the injections of each nested
	// call into the list of its caller measured 3.09 on this setup.
	if alloc200*10 >= alloc100*23 {
		t.Fatalf("allocations grow super-linearly: depth100=%d depth200=%d ratio=%.2f, want < 2.3", alloc100, alloc200, float64(alloc200)/float64(alloc100))
	}
}

// 2029-5: replacing a child language must invalidate reusable children even
// when the source bytes are unchanged.
func TestInjectionLanguageReplacementWithoutEdit(t *testing.T) {
	parentLang := buildContainerLanguage()
	arith1 := buildArithmeticLanguage()
	ip := a2InjectionParser(t, parentLang, arith1)
	source := []byte("[1+2]")
	oldResult, err := ip.Parse(source, "container")
	if err != nil {
		t.Fatal(err)
	}
	oldChild := oldResult.Injections[0].Tree

	replacement := buildArithmeticLanguage()
	ip.RegisterLanguage("arithmetic", replacement)
	newResult, err := ip.ParseIncremental(source, "container", oldResult)
	if err != nil {
		t.Fatal(err)
	}
	if len(newResult.Injections) != 1 {
		t.Fatalf("injections = %d, want 1", len(newResult.Injections))
	}
	inj := newResult.Injections[0]
	if inj.Tree == oldChild {
		t.Fatal("child parsed with obsolete language was reused after replacement")
	}
	if got := inj.Tree.Language(); got != replacement {
		t.Fatalf("child language = %p, want replacement %p", got, replacement)
	}
}

// 2029-6: error paths release parent and child trees exactly once.
func TestInjectionErrorPathReleasesTrees(t *testing.T) {
	t.Run("incremental no-edit bad child", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		good := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, good)
		source := []byte("[1+2]")
		oldResult, err := ip.Parse(source, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldParent := oldResult.Tree
		oldChild := oldResult.Injections[0].Tree
		ip.RegisterLanguage("arithmetic", a2BadChildNoDFA())
		result, err := ip.ParseIncremental(source, "container", oldResult)
		if err == nil {
			t.Fatalf("ParseIncremental succeeded with %+v, want registered-child error", result)
		}
		if result != nil {
			t.Fatalf("result = %+v, want nil on error", result)
		}
		if !strings.Contains(err.Error(), "arithmetic") || !strings.Contains(err.Error(), "no lexer tables") {
			t.Fatalf("error %q does not identify language and cause", err)
		}
		if ip.prevResult != nil {
			t.Fatal("prevResult retained after failed incremental parse")
		}
		if !oldParent.released {
			t.Fatal("parent tree was not released after failed no-edit incremental parse")
		}
		if !oldChild.released {
			t.Fatal("child tree was not released after failed no-edit incremental parse")
		}
	})

	t.Run("parse bad child releases previous result", func(t *testing.T) {
		parentLang := buildContainerLanguage()
		good := buildArithmeticLanguage()
		ip := a2InjectionParser(t, parentLang, good)
		source := []byte("[1+2]")
		oldResult, err := ip.Parse(source, "container")
		if err != nil {
			t.Fatal(err)
		}
		oldParent := oldResult.Tree
		oldChild := oldResult.Injections[0].Tree
		// The parent tree built by the failed Parse is unreachable
		// afterwards, so observe its release through its parse
		// runtime: Tree.Release zeroes the runtime and returns it
		// to parseRuntimePool, while an unreleased tree leaves the
		// parse statistics in it. Lock the goroutine to this
		// processor, record every runtime pool.New creates, and drain
		// the pool with Get until the recording New fires, so this
		// processor's pool and victim cache are empty and every
		// runtime the failed Parse can acquire is known: a drained
		// runtime, a previous-result runtime (released into the pool
		// first), or one the recording New creates during the Parse.
		// Acquisition itself is observed directly through
		// injectionParseRuntimeHook below, not inferred from which
		// known runtime was handed out: Parse releases the previous
		// result into the pool before acquiring, and pool entries
		// may be dropped or reused regardless of correct cleanup.
		// Poison the drained runtimes before putting them back: an
		// untouched pooled runtime keeps the sentinel, while a
		// handed-out runtime is zeroed on acquire and again on
		// release. Holding the pointers here keeps the check
		// independent of pool victim-cache drops under collection.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		known := make(map[*ParseRuntime]struct{})
		var mu sync.Mutex
		var created []*ParseRuntime
		createdCount := func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(created)
		}
		oldNew := parseRuntimePool.New
		parseRuntimePool.New = func() any {
			rt := &ParseRuntime{StopReason: ParseStopNone}
			mu.Lock()
			created = append(created, rt)
			known[rt] = struct{}{}
			mu.Unlock()
			return rt
		}
		defer func() { parseRuntimePool.New = oldNew }()
		for _, rt := range []*ParseRuntime{oldParent.parseRuntime, oldChild.parseRuntime} {
			if rt != nil && rt != &parseRuntimeNone {
				known[rt] = struct{}{}
			}
		}
		var drained []*ParseRuntime
		for i := 0; ; i++ {
			if i >= 100000 {
				t.Fatal("draining parseRuntimePool did not reach a recording New")
			}
			before := createdCount()
			rt := acquireParseRuntime()
			drained = append(drained, rt)
			if createdCount() > before {
				break
			}
		}
		sentinel := ParseRuntime{StopReason: ParseStopNone, TokensConsumed: 987654321}
		for _, rt := range drained {
			// Every drained runtime can be handed to the failed
			// Parse (the pool's private slot first), so the
			// post-release check below must inspect them all.
			known[rt] = struct{}{}
			*rt = sentinel
			parseRuntimePool.Put(rt)
		}
		ip.RegisterLanguage("arithmetic", a2BadChildNoDFA())
		// Move the pooled drained runtimes from the pool's local
		// storage to its victim cache, as one GC under -race may
		// (a second collection would drop the victim cache):
		// direct hook observation must still record the
		// runtime(s) the failed Parse acquires.
		runtime.GC()
		var acquired []*ParseRuntime
		injectionParseRuntimeHook = func(rt *ParseRuntime) {
			acquired = append(acquired, rt)
		}
		defer func() { injectionParseRuntimeHook = nil }()
		result, err := ip.Parse(source, "container")
		if err == nil {
			t.Fatalf("Parse succeeded with %+v, want registered-child error", result)
		}
		if result != nil {
			t.Fatalf("result = %+v, want nil on error", result)
		}
		if ip.prevResult != nil {
			t.Fatal("prevResult retained after failed parse")
		}
		if !oldParent.released {
			t.Fatal("previous parent tree was not released after failed parse")
		}
		if !oldChild.released {
			t.Fatal("previous child tree was not released after failed parse")
		}
		if len(acquired) == 0 {
			t.Fatal("failed Parse did not acquire any parse runtime")
		}
		for _, rt := range acquired {
			if *rt != (ParseRuntime{}) {
				t.Fatalf("a tree built by the failed Parse was not released: runtime still holds %+v", *rt)
			}
		}
		mu.Lock()
		knownRuntimes := make([]*ParseRuntime, 0, len(known))
		for rt := range known {
			knownRuntimes = append(knownRuntimes, rt)
		}
		mu.Unlock()
		for _, rt := range knownRuntimes {
			if v := *rt; v != (ParseRuntime{}) && v != sentinel {
				t.Fatalf("fresh parent tree of failed Parse was not released: runtime still holds %+v", v)
			}
		}
	})
}

func TestReleaseAcquiredInjectionsExactlyOnce(t *testing.T) {
	p := NewParser(buildArithmeticLanguage())
	mk := func(src string) *Tree {
		tree, err := p.Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}
	tSkip := mk("1")
	tDup := mk("2")
	tOther := mk("3")
	// One extra handle: a second Release would only drop the count to 0
	// and keep the tree live; freeing it proves a double release.
	tDup.retainUnchangedIncrementalResult()
	if tDup.extraHandles != 1 {
		t.Fatalf("setup: extraHandles = %d, want 1", tDup.extraHandles)
	}
	skip := map[*Tree]struct{}{tSkip: {}}
	injections := []Injection{
		{Tree: tSkip},
		{Tree: tDup},
		{Tree: tDup},
		{Tree: tOther},
	}
	releaseAcquiredInjections(injections, skip)
	if tSkip.released || tSkip.RootNode() == nil {
		t.Fatal("skipped tree was released")
	}
	if tOther.released == false {
		t.Fatal("acquired tree was not released")
	}
	if tDup.released {
		t.Fatal("duplicate tree was released more than once (freed despite extra handle)")
	}
	if tDup.extraHandles != 0 {
		t.Fatalf("duplicate tree extraHandles = %d, want 0 after exactly one release", tDup.extraHandles)
	}
	if tDup.RootNode() == nil {
		t.Fatal("duplicate tree root is nil after exactly one release")
	}
	tSkip.Release()
	tDup.Release()
	if !tSkip.released || !tDup.released {
		t.Fatal("cleanup releases did not free trees")
	}
}

// buildMultiGroupContainerLanguage builds a container grammar that accepts
// exactly three "[TEXT]" groups, e.g. "[1+2][1+2][123]".
//
//	document -> group group group
//	group    -> "[" content "]"
//	content  -> TEXT
//
// Symbols: 0 EOF, 1 "[", 2 "]", 3 TEXT, 4 document, 5 content, 6 group.
func buildMultiGroupContainerLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:       "multigroupcontainer",
		SymbolCount:        7,
		TokenCount:         4,
		ExternalTokenCount: 0,
		StateCount:         10,
		LargeStateCount:    10,
		InitialState:       1,
		FieldCount:         0,
		ProductionIDCount:  3,

		SymbolNames: []string{"EOF", "[", "]", "TEXT", "document", "content", "group"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "[", Visible: true, Named: false},
			{SymbolName: "]", Visible: true, Named: false},
			{SymbolName: "TEXT", Visible: true, Named: true},
			{SymbolName: "document", Visible: true, Named: true},
			{SymbolName: "content", Visible: true, Named: true},
			{SymbolName: "group", Visible: true, Named: true},
		},
		FieldNames: []string{""},

		FieldMapSlices:  [][2]uint16{{0, 0}, {0, 0}, {0, 0}},
		FieldMapEntries: []FieldMapEntry{},

		ParseActions: []ParseActionEntry{
			{Actions: nil}, // 0 error
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},                                   // 1 shift '['
			{Actions: []ParseAction{{Type: ParseActionShift, State: 3}}},                                   // 2 shift TEXT
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 5, ChildCount: 1, ProductionID: 0}}}, // 3 content -> TEXT
			{Actions: []ParseAction{{Type: ParseActionShift, State: 5}}},                                   // 4 shift ']'
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 6, ChildCount: 3, ProductionID: 1}}}, // 5 group -> [ content ]
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 4, ChildCount: 3, ProductionID: 2}}}, // 6 document -> group group group
			{Actions: []ParseAction{{Type: ParseActionAccept}}},                                            // 7 accept
		},

		// Columns: EOF(0), [(1), ](2), TEXT(3), document(4), content(5), group(6)
		ParseTable: [][]uint16{
			{0, 0, 0, 0, 0, 0, 0}, // 0 error
			{0, 1, 0, 0, 9, 0, 6}, // 1 start: '[' shift, group goto 6, document goto 9
			{0, 0, 0, 2, 0, 4, 0}, // 2 saw '[': TEXT shift, content goto 4
			{3, 3, 3, 3, 3, 3, 3}, // 3 saw TEXT: reduce content
			{0, 0, 4, 0, 0, 0, 0}, // 4 saw content: shift ']'
			{5, 5, 5, 5, 5, 5, 5}, // 5 saw ']': reduce group
			{0, 1, 0, 0, 0, 0, 7}, // 6 saw first group: '[' shift, group goto 7
			{0, 1, 0, 0, 0, 0, 8}, // 7 saw second group: '[' shift, group goto 8
			{6, 6, 6, 6, 6, 6, 6}, // 8 saw third group: reduce document
			{7, 0, 0, 0, 0, 0, 0}, // 9 saw document: accept on EOF
		},

		LexModes: []LexMode{
			{LexState: 0}, {LexState: 0}, {LexState: 0}, {LexState: 0}, {LexState: 0},
			{LexState: 0}, {LexState: 0}, {LexState: 0}, {LexState: 0}, {LexState: 0},
		},

		LexStates: []LexState{
			{
				AcceptToken: 0, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '[', Hi: '[', NextState: 1},
					{Lo: ']', Hi: ']', NextState: 2},
					{Lo: '!', Hi: 'Z', NextState: 3},
					{Lo: '^', Hi: '~', NextState: 3},
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
			{AcceptToken: 1, Skip: false, Default: -1, EOF: -1},
			{AcceptToken: 2, Skip: false, Default: -1, EOF: -1},
			{
				AcceptToken: 3, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '!', Hi: 'Z', NextState: 3},
					{Lo: '^', Hi: '~', NextState: 3},
				},
			},
			{
				AcceptToken: 0, Skip: true, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
		},
	})
}

// buildNewlinePrefixContainerLanguage is buildPrefixContainerLanguage with
// '\n' added to the TEXT token, so the prefix before '[' can span a
// newline, e.g. "é\nab[1+2]".
//
//	document -> prefix LBRACKET content RBRACKET
//	prefix   -> TEXT
//	content  -> TEXT
//
// Symbols: 0 EOF, 1 "[", 2 "]", 3 TEXT, 4 document, 5 content, 6 prefix.
func buildNewlinePrefixContainerLanguage() *Language {
	return NewLanguage(&LanguageFields{
		LanguageName:       "newlineprefixcontainer",
		SymbolCount:        7,
		TokenCount:         4,
		ExternalTokenCount: 0,
		StateCount:         9,
		LargeStateCount:    9,
		InitialState:       1,
		FieldCount:         0,
		ProductionIDCount:  3,

		SymbolNames: []string{"EOF", "[", "]", "TEXT", "document", "content", "prefix"},
		SymbolMetadata: []SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "[", Visible: true, Named: false},
			{SymbolName: "]", Visible: true, Named: false},
			{SymbolName: "TEXT", Visible: true, Named: true},
			{SymbolName: "document", Visible: true, Named: true},
			{SymbolName: "content", Visible: true, Named: true},
			{SymbolName: "prefix", Visible: true, Named: true},
		},
		FieldNames: []string{""},

		FieldMapSlices:  [][2]uint16{{0, 0}, {0, 0}, {0, 0}},
		FieldMapEntries: []FieldMapEntry{},

		ParseActions: []ParseActionEntry{
			{Actions: nil}, // 0 error
			{Actions: []ParseAction{{Type: ParseActionShift, State: 2}}},                                   // 1 shift TEXT (prefix)
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 6, ChildCount: 1, ProductionID: 1}}}, // 2 prefix -> TEXT
			{Actions: []ParseAction{{Type: ParseActionShift, State: 4}}},                                   // 3 shift '['
			{Actions: []ParseAction{{Type: ParseActionShift, State: 5}}},                                   // 4 shift TEXT (content)
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 5, ChildCount: 1, ProductionID: 0}}}, // 5 content -> TEXT
			{Actions: []ParseAction{{Type: ParseActionShift, State: 7}}},                                   // 6 shift ']'
			{Actions: []ParseAction{{Type: ParseActionReduce, Symbol: 4, ChildCount: 4, ProductionID: 2}}}, // 7 document
			{Actions: []ParseAction{{Type: ParseActionAccept}}},                                            // 8 accept
		},

		// Columns: EOF(0), [(1), ](2), TEXT(3), document(4), content(5), prefix(6)
		ParseTable: [][]uint16{
			{0, 0, 0, 0, 0, 0, 0}, // 0 error
			{0, 0, 0, 1, 8, 0, 3}, // 1 start: TEXT shift, prefix goto 3, document goto 8
			{2, 2, 2, 2, 0, 0, 0}, // 2 saw prefix TEXT: reduce prefix
			{0, 3, 0, 0, 0, 0, 0}, // 3 saw prefix: shift '['
			{0, 0, 0, 4, 0, 6, 0}, // 4 saw '[': TEXT shift, content goto 6
			{5, 5, 5, 5, 0, 0, 0}, // 5 saw content TEXT: reduce content
			{0, 0, 6, 0, 0, 0, 0}, // 6 saw content: shift ']'
			{7, 7, 7, 7, 0, 0, 0}, // 7 saw ']': reduce document
			{8, 0, 0, 0, 0, 0, 0}, // 8 saw document: accept on EOF
		},

		LexModes: []LexMode{
			{LexState: 0}, {LexState: 0}, {LexState: 0},
			{LexState: 0}, {LexState: 0}, {LexState: 0},
			{LexState: 0}, {LexState: 0}, {LexState: 0},
		},

		LexStates: []LexState{
			{
				AcceptToken: 0, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '[', Hi: '[', NextState: 1},
					{Lo: ']', Hi: ']', NextState: 2},
					{Lo: '!', Hi: 'Z', NextState: 3},
					{Lo: '^', Hi: '~', NextState: 3},
					{Lo: 0x80, Hi: 0xFF, NextState: 3},
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
			{AcceptToken: 1, Skip: false, Default: -1, EOF: -1},
			{AcceptToken: 2, Skip: false, Default: -1, EOF: -1},
			{
				AcceptToken: 3, Skip: false, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: '!', Hi: 'Z', NextState: 3},
					{Lo: '^', Hi: '~', NextState: 3},
					{Lo: 0x80, Hi: 0xFF, NextState: 3},
					{Lo: '\n', Hi: '\n', NextState: 3},
				},
			},
			{
				AcceptToken: 0, Skip: true, Default: -1, EOF: -1,
				Transitions: []LexTransition{
					{Lo: ' ', Hi: ' ', NextState: 4},
					{Lo: '\t', Hi: '\t', NextState: 4},
					{Lo: '\n', Hi: '\n', NextState: 4},
				},
			},
		},
	})
}

func multiGroupInjectionParser(t *testing.T, parentLang, childLang *Language) *InjectionParser {
	t.Helper()
	ip := NewInjectionParser()
	ip.RegisterLanguage("multigroupcontainer", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)
	if err := ip.RegisterInjectionQuery("multigroupcontainer", `((content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children))`); err != nil {
		t.Fatal(err)
	}
	return ip
}

func newlinePrefixInjectionParser(t *testing.T, parentLang, childLang *Language) *InjectionParser {
	t.Helper()
	ip := NewInjectionParser()
	ip.RegisterLanguage("newlineprefixcontainer", parentLang)
	ip.RegisterLanguage("arithmetic", childLang)
	if err := ip.RegisterInjectionQuery("newlineprefixcontainer", `((content) @injection.content (#set! injection.language "arithmetic") (#set! injection.include-children))`); err != nil {
		t.Fatal(err)
	}
	return ip
}

// 2029-r3-1: an edit entirely before an injection range shifts the range;
// an old child whose range equals the new range only in pre-edit
// coordinates holds different bytes, so it must not be reused even when
// an in-place edit makes the byte comparison compare new bytes with
// themselves.
func TestInjectionShiftedRangeAfterInPlaceDeleteNotReused(t *testing.T) {
	parentLang := buildMultiGroupContainerLanguage()
	childLang := buildArithmeticLanguage()
	ip := multiGroupInjectionParser(t, parentLang, childLang)
	src := []byte("[1+2][1+2][123]")
	oldResult, err := ip.Parse(src, "multigroupcontainer")
	if err != nil {
		t.Fatal(err)
	}
	if len(oldResult.Injections) != 3 {
		t.Fatalf("injections = %d, want 3", len(oldResult.Injections))
	}
	wantRanges := []Range{
		{StartByte: 1, EndByte: 4, StartPoint: Point{0, 1}, EndPoint: Point{0, 4}},
		{StartByte: 6, EndByte: 9, StartPoint: Point{0, 6}, EndPoint: Point{0, 9}},
		{StartByte: 11, EndByte: 14, StartPoint: Point{0, 11}, EndPoint: Point{0, 14}},
	}
	for i, want := range wantRanges {
		if got := oldResult.Injections[i].Ranges[0]; got != want {
			t.Fatalf("setup: injection %d range = %+v, want %+v", i, got, want)
		}
	}
	oldMiddleChild := oldResult.Injections[1].Tree
	if got := oldMiddleChild.RootNode().Text(oldMiddleChild.Source()); got != "1+2" {
		t.Fatalf("setup: middle child text = %q, want %q", got, "1+2")
	}
	// Delete the first group in place and append a group at the end
	// (the test grammar holds exactly three groups): the old third
	// group shifts into the old second group's coordinates, and the
	// old children's retained sources alias this array, so bytes
	// [6,9) now read "123".
	src = append(src[:0], src[5:]...)
	src = append(src, "[1+2]"...)
	if string(src) != "[1+2][123][1+2]" {
		t.Fatalf("setup: src = %q, want %q", src, "[1+2][123][1+2]")
	}
	oldResult.Tree.Edit(InputEdit{StartByte: 0, OldEndByte: 5, NewEndByte: 0, StartPoint: Point{0, 0}, OldEndPoint: Point{0, 5}, NewEndPoint: Point{0, 0}})
	oldResult.Tree.Edit(InputEdit{StartByte: 10, OldEndByte: 10, NewEndByte: 15, StartPoint: Point{0, 10}, OldEndPoint: Point{0, 10}, NewEndPoint: Point{0, 15}})
	newResult, err := ip.ParseIncremental(src, "multigroupcontainer", oldResult)
	if err != nil {
		t.Fatal(err)
	}
	if len(newResult.Injections) != 3 {
		t.Fatalf("injections = %d, want 3", len(newResult.Injections))
	}
	inj := newResult.Injections[1]
	if got := inj.Ranges[0]; got.StartByte != 6 || got.EndByte != 9 {
		t.Fatalf("setup: new injection range = %+v, want bytes 6-9", got)
	}
	if inj.Tree == oldMiddleChild {
		t.Fatalf("stale middle child reused for shifted range; SExpr = %s", inj.Tree.RootNode().SExpr(childLang))
	}
	freshIP := multiGroupInjectionParser(t, parentLang, childLang)
	freshSrc := append([]byte(nil), src...)
	freshResult, err := freshIP.Parse(freshSrc, "multigroupcontainer")
	if err != nil {
		t.Fatal(err)
	}
	if len(freshResult.Injections) != 3 {
		t.Fatalf("fresh injections = %d, want 3", len(freshResult.Injections))
	}
	freshInj := freshResult.Injections[1]
	gotRoot, wantRoot := inj.Tree.RootNode(), freshInj.Tree.RootNode()
	if got, want := gotRoot.SExpr(childLang), wantRoot.SExpr(childLang); got != want {
		t.Fatalf("child SExpr = %s, want %s", got, want)
	}
	if gotRoot.StartByte() != wantRoot.StartByte() || gotRoot.EndByte() != wantRoot.EndByte() {
		t.Fatalf("child root bytes = [%d,%d), want [%d,%d)", gotRoot.StartByte(), gotRoot.EndByte(), wantRoot.StartByte(), wantRoot.EndByte())
	}
	if gotRoot.StartPoint() != wantRoot.StartPoint() || gotRoot.EndPoint() != wantRoot.EndPoint() {
		t.Fatalf("child root points = [%v,%v), want [%v,%v)", gotRoot.StartPoint(), gotRoot.EndPoint(), wantRoot.StartPoint(), wantRoot.EndPoint())
	}
	if got := inj.Tree.RootNode().Text(inj.Tree.Source()); got != "123" {
		t.Fatalf("child text = %q, want %q", got, "123")
	}
}

// 2029-r3-2: a UTF-16 edit before the child that keeps every byte and
// code-unit offset of the child's range can still move the child's
// column when a newline crosses a multi-byte character: old prefix
// "é\nab" puts the child at row 1, column 3 (in units, after "ab["),
// new prefix "ab\né" puts it at row 1, column 2 (after "é["). The
// reused child must follow the new document's map.
func TestInjectionUTF16ColumnChangeAfterNewlinePrefixEdit(t *testing.T) {
	parentLang := buildNewlinePrefixContainerLanguage()
	childLang := buildArithmeticLanguage()
	ip := newlinePrefixInjectionParser(t, parentLang, childLang)
	oldUnits := utf16Units("é\nab[1+2]")
	oldResult, err := ip.ParseUTF16(oldUnits, "newlineprefixcontainer")
	if err != nil {
		t.Fatal(err)
	}
	if len(oldResult.Injections) != 1 {
		t.Fatalf("injections = %d, want 1 (%+v)", len(oldResult.Injections), oldResult.Injections)
	}
	if got := oldResult.Injections[0].Ranges[0]; got.StartCodeUnit != 5 || got.EndCodeUnit != 8 || got.StartPoint != (Point{Row: 1, Column: 3}) {
		t.Fatalf("setup: old child utf16 range = %+v, want units 5-8 starting at {1 3}", got)
	}
	oldChild := oldResult.Injections[0].Tree
	// Sentinel in the parse runtime: Tree.Copy preserves it, a reparse
	// does not. This distinguishes reuse-by-copy from reparsing.
	rt := oldChild.ParseRuntime()
	rt.TokensConsumed = 424242
	oldChild.setParseRuntime(rt)

	newUnits := utf16Units("ab\né[1+2]")
	if !oldResult.Tree.EditUTF16(UTF16Edit{StartCodeUnit: 0, OldEndCodeUnit: 4, NewEndCodeUnit: 4}, newUnits) {
		t.Fatal("EditUTF16 returned false")
	}
	newResult, err := ip.ParseIncrementalUTF16(newUnits, "newlineprefixcontainer", oldResult)
	if err != nil {
		t.Fatal(err)
	}
	if len(newResult.Injections) != 1 {
		t.Fatalf("injections = %d, want 1", len(newResult.Injections))
	}
	inj := newResult.Injections[0]
	if got := inj.Ranges[0]; got.StartCodeUnit != 5 || got.EndCodeUnit != 8 || got.StartPoint != (Point{Row: 1, Column: 2}) || got.EndPoint != (Point{Row: 1, Column: 5}) {
		t.Fatalf("new child utf16 range = %+v, want units 5-8, points {1 2}-{1 5}", got)
	}
	if inj.Tree.ParseRuntime().TokensConsumed != 424242 {
		t.Fatalf("child was reparsed instead of reused: tokens = %d, want sentinel 424242", inj.Tree.ParseRuntime().TokensConsumed)
	}
	gotRange, ok := inj.Tree.UTF16RangeForNode(inj.Tree.RootNode())
	if !ok {
		t.Fatal("UTF16RangeForNode failed")
	}
	if gotRange.StartPoint != inj.Ranges[0].StartPoint {
		t.Fatalf("child utf16 start point = %v, want %v (stale utf16 map)", gotRange.StartPoint, inj.Ranges[0].StartPoint)
	}
	if gotRange != inj.Ranges[0] {
		t.Fatalf("child utf16 range = %+v, want %+v (stale utf16 map)", gotRange, inj.Ranges[0])
	}
}
