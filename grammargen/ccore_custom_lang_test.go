package grammargen

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
)

func runWithTestTimeout(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("timed out after %v", d)
	}
}

func assertCoreTree(t *testing.T, tree *gotreesitter.Tree, label string) {
	t.Helper()
	if tree == nil || tree.RootNode() == nil {
		t.Fatalf("%s: nil tree/root", label)
	}
	_, rows := bind.CompactRecords(tree, io.Discard)
	if rows == 0 {
		t.Fatalf("%s: expected ccore CompactRecords rows > 0, got 0 (served by legacy)", label)
	}
}

type customSliceTokenSource struct {
	tokens []gotreesitter.Token
	idx    int
	eof    gotreesitter.Token
}

func (s *customSliceTokenSource) Next() gotreesitter.Token {
	if s.idx < len(s.tokens) {
		tok := s.tokens[s.idx]
		s.idx++
		return tok
	}
	return s.eof
}

func (s *customSliceTokenSource) SkipToByte(offset uint32) gotreesitter.Token {
	for s.idx < len(s.tokens) && s.tokens[s.idx].EndByte <= offset {
		s.idx++
	}
	return s.Next()
}

func pointAtByte(src []byte, off int) gotreesitter.Point {
	var row, col uint32
	for _, b := range src[:off] {
		if b == '\n' {
			row++
			col = 0
		} else {
			col++
		}
	}
	return gotreesitter.Point{Row: row, Column: col}
}

func exerciseCustomJSONLanguageOnCore(t *testing.T, lang *gotreesitter.Language, label string) {
	t.Helper()
	p := gotreesitter.NewParser(lang)

	// 1. Fresh parses: normal, empty, and no final newline.
	for _, tc := range []struct {
		name    string
		src     []byte
		wantErr bool
	}{
		{"normal", []byte(`{"a": [1, 2, 3], "b": true}` + "\n"), false},
		{"no_final_newline", []byte(`{"k":123}`), false},
		{"empty", []byte(""), false},
	} {
		t.Run(label+"/fresh_"+tc.name, func(t *testing.T) {
			runWithTestTimeout(t, 5*time.Second, func() {
				_, fresh0, _ := bind.RouteCounters()
				tree, err := p.Parse(tc.src)
				if err != nil {
					t.Fatalf("Parse(%q): %v", tc.src, err)
				}
				defer tree.Release()
				_, fresh1, _ := bind.RouteCounters()
				if fresh1-fresh0 != 1 {
					t.Fatalf("fresh delta = %d, want 1", fresh1-fresh0)
				}
				assertCoreTree(t, tree, label+"/fresh_"+tc.name)
				if tree.RootNode().HasError() != tc.wantErr {
					t.Fatalf("HasError = %v, want %v (sexpr=%s)", tree.RootNode().HasError(), tc.wantErr, tree.RootNode().SExpr(lang))
				}
				if tree.RootNode().EndByte() != uint32(len(tc.src)) {
					t.Fatalf("EndByte = %d, want %d", tree.RootNode().EndByte(), len(tc.src))
				}
			})
		})
	}

	// 2. Incremental edit + 0-alloc unchanged reparse.
	t.Run(label+"/incremental_and_no_edit_zero_alloc", func(t *testing.T) {
		runWithTestTimeout(t, 5*time.Second, func() {
			src := []byte(`{"alpha": 100, "beta": [1, 2, 3, 4], "gamma": "hello"}`)
			old, err := p.Parse(src)
			if err != nil {
				t.Fatalf("initial Parse: %v", err)
			}
			defer old.Release()
			assertCoreTree(t, old, label+"/initial")

			// No-edit reparse returns old tree with 0 allocations.
			allocs := testing.AllocsPerRun(20, func() {
				same, err := p.ParseIncremental(src, old)
				if err != nil {
					t.Fatalf("unchanged ParseIncremental: %v", err)
				}
				if same != old {
					t.Fatalf("unchanged ParseIncremental returned a new tree")
				}
				same.Release()
			})
			if allocs != 0 {
				t.Fatalf("no-edit reparse allocated %v allocs/op, want 0", allocs)
			}

			// Single-byte edit on uncertified custom language uses core:fresh (D8)
			// and matches a fresh parse.
			at := bytes.Index(src, []byte("100"))
			edited := append([]byte(nil), src...)
			edited[at] = '9'
			old.Edit(gotreesitter.InputEdit{
				StartByte:   uint32(at),
				OldEndByte:  uint32(at + 1),
				NewEndByte:  uint32(at + 1),
				StartPoint:  pointAtByte(src, at),
				OldEndPoint: pointAtByte(src, at+1),
				NewEndPoint: pointAtByte(edited, at+1),
			})
			_, fresh0, incr0 := bind.RouteCounters()
			fb0 := bind.IncrFallbacks()["incr_not_certified"]
			updated, err := p.ParseIncremental(edited, old)
			if err != nil {
				t.Fatalf("ParseIncremental: %v", err)
			}
			defer updated.Release()
			_, fresh1, incr1 := bind.RouteCounters()
			fb1 := bind.IncrFallbacks()["incr_not_certified"]
			if fresh1-fresh0 != 1 || incr1-incr0 != 0 || fb1-fb0 != 1 {
				t.Fatalf("uncertified incremental: fresh=%d incr=%d incr_not_certified=%d, want 1, 0, 1",
					fresh1-fresh0, incr1-incr0, fb1-fb0)
			}
			assertCoreTree(t, updated, label+"/incremental")

			fresh, err := p.Parse(edited)
			if err != nil {
				t.Fatalf("fresh Parse: %v", err)
			}
			defer fresh.Release()
			if updated.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
				t.Fatalf("incremental != fresh:\n  incr:  %s\n  fresh: %s", updated.RootNode().SExpr(lang), fresh.RootNode().SExpr(lang))
			}
		})
	})

	// 3. Included ranges.
	t.Run(label+"/included_ranges", func(t *testing.T) {
		runWithTestTimeout(t, 5*time.Second, func() {
			src := []byte("prefix {\"x\": 42} suffix")
			start := bytes.IndexByte(src, '{')
			end := bytes.IndexByte(src, '}') + 1
			rp := gotreesitter.NewParser(lang)
			rp.SetIncludedRanges([]gotreesitter.Range{{
				StartByte:  uint32(start),
				EndByte:    uint32(end),
				StartPoint: pointAtByte(src, start),
				EndPoint:   pointAtByte(src, end),
			}})
			_, fresh0, _ := bind.RouteCounters()
			tree, err := rp.Parse(src)
			if err != nil {
				t.Fatalf("included range Parse: %v", err)
			}
			defer tree.Release()
			_, fresh1, _ := bind.RouteCounters()
			if fresh1-fresh0 != 1 {
				t.Fatalf("included range fresh delta = %d, want 1", fresh1-fresh0)
			}
			assertCoreTree(t, tree, label+"/included_ranges")
			if tree.RootNode().HasError() || tree.RootNode().StartByte() != uint32(start) || tree.RootNode().EndByte() != uint32(end) {
				t.Fatalf("unexpected ranged tree: hasError=%v span=[%d,%d) sexpr=%s",
					tree.RootNode().HasError(), tree.RootNode().StartByte(), tree.RootNode().EndByte(), tree.RootNode().SExpr(lang))
			}
		})
	})

	// 4. ParseWithTokenSource.
	t.Run(label+"/token_source", func(t *testing.T) {
		runWithTestTimeout(t, 5*time.Second, func() {
			src := []byte("[1,2]")
			sym := func(name string) gotreesitter.Symbol {
				s, ok := lang.SymbolByName(name)
				if !ok {
					t.Fatalf("symbol %q not found", name)
				}
				return s
			}
			ts := &customSliceTokenSource{
				tokens: []gotreesitter.Token{
					{Symbol: sym("["), StartByte: 0, EndByte: 1, StartPoint: pointAtByte(src, 0), EndPoint: pointAtByte(src, 1)},
					{Symbol: sym("number"), StartByte: 1, EndByte: 2, StartPoint: pointAtByte(src, 1), EndPoint: pointAtByte(src, 2)},
					{Symbol: sym(","), StartByte: 2, EndByte: 3, StartPoint: pointAtByte(src, 2), EndPoint: pointAtByte(src, 3)},
					{Symbol: sym("number"), StartByte: 3, EndByte: 4, StartPoint: pointAtByte(src, 3), EndPoint: pointAtByte(src, 4)},
					{Symbol: sym("]"), StartByte: 4, EndByte: 5, StartPoint: pointAtByte(src, 4), EndPoint: pointAtByte(src, 5)},
				},
				eof: gotreesitter.Token{Symbol: 0, StartByte: 5, EndByte: 5, StartPoint: pointAtByte(src, 5), EndPoint: pointAtByte(src, 5)},
			}
			_, fresh0, _ := bind.RouteCounters()
			tree, err := p.ParseWithTokenSource(src, ts)
			if err != nil {
				t.Fatalf("ParseWithTokenSource: %v", err)
			}
			defer tree.Release()
			_, fresh1, _ := bind.RouteCounters()
			if fresh1-fresh0 != 1 {
				t.Fatalf("ParseWithTokenSource fresh delta = %d, want 1", fresh1-fresh0)
			}
			assertCoreTree(t, tree, label+"/token_source")
			dfa, err := p.Parse(src)
			if err != nil {
				t.Fatalf("DFA Parse: %v", err)
			}
			defer dfa.Release()
			if tree.RootNode().SExpr(lang) != dfa.RootNode().SExpr(lang) {
				t.Fatalf("stream != dfa:\n  stream: %s\n  dfa:    %s", tree.RootNode().SExpr(lang), dfa.RootNode().SExpr(lang))
			}
		})
	})
}

func TestCcoreServesGrammargenLanguageAllPaths(t *testing.T) {
	lang, err := GenerateLanguage(JSONGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguage(JSONGrammar): %v", err)
	}
	if _, ok := lang.GrammarBlobSHA256(); ok {
		t.Fatal("in-memory GenerateLanguage unexpectedly has a blob SHA")
	}
	if _, err := bind.New(lang); err != nil {
		t.Fatalf("bind.New(grammargen lang): %v", err)
	}
	exerciseCustomJSONLanguageOnCore(t, lang, "grammargen_in_memory")
}

func TestCcoreServesCustomLoadedBlob(t *testing.T) {
	_, blob, err := GenerateLanguageAndBlob(JSONGrammar())
	if err != nil {
		t.Fatalf("GenerateLanguageAndBlob: %v", err)
	}
	loaded, err := gotreesitter.LoadLanguage(blob)
	if err != nil {
		t.Fatalf("LoadLanguage(custom blob): %v", err)
	}
	sha, ok := loaded.GrammarBlobSHA256()
	if !ok {
		t.Fatal("custom loaded blob missing GrammarBlobSHA256")
	}
	if _, isBuiltinCert := certified.Blobs[sha]; isBuiltinCert {
		t.Fatal("custom generated blob unexpectedly matched a built-in certificate")
	}
	exerciseCustomJSONLanguageOnCore(t, loaded, "custom_loaded_blob")
}

// customTrackedIndentScanner wraps testIndentScanner as an unregistered custom
// ExternalScanner with lifecycle and state-roundtrip counters.
type customTrackedIndentScanner struct {
	inner               testIndentScanner
	tag                 int
	disableMatch        bool
	creates             int
	destroys            int
	serializes          int
	deserializes        int
	nonEmptyDeserialize int
	scans               int
}

func (s *customTrackedIndentScanner) Create() any {
	s.creates++
	return s.inner.Create()
}

func (s *customTrackedIndentScanner) Destroy(payload any) {
	s.destroys++
	s.inner.Destroy(payload)
}

func (s *customTrackedIndentScanner) Serialize(payload any, buf []byte) int {
	s.serializes++
	return s.inner.Serialize(payload, buf)
}

func (s *customTrackedIndentScanner) Deserialize(payload any, data []byte) {
	s.deserializes++
	if len(data) > 0 {
		s.nonEmptyDeserialize++
	}
	s.inner.Deserialize(payload, data)
}

func (s *customTrackedIndentScanner) Scan(payload any, lexer *gotreesitter.ExternalLexer, validSymbols []bool) bool {
	s.scans++
	if s.disableMatch {
		return false
	}
	return s.inner.Scan(payload, lexer, validSymbols)
}

// customComparableValueScanner is an unregistered comparable struct value scanner.
type customComparableValueScanner struct {
	lang *gotreesitter.Language
}

func (s customComparableValueScanner) Create() any {
	return (&testIndentScanner{lang: s.lang}).Create()
}
func (s customComparableValueScanner) Destroy(payload any) {
	(&testIndentScanner{lang: s.lang}).Destroy(payload)
}
func (s customComparableValueScanner) Serialize(payload any, b []byte) int {
	return (&testIndentScanner{lang: s.lang}).Serialize(payload, b)
}
func (s customComparableValueScanner) Deserialize(payload any, b []byte) {
	(&testIndentScanner{lang: s.lang}).Deserialize(payload, b)
}
func (s customComparableValueScanner) Scan(payload any, l *gotreesitter.ExternalLexer, v []bool) bool {
	return (&testIndentScanner{lang: s.lang}).Scan(payload, l, v)
}

// customNonComparableStructScanner contains a slice field so Go interface
// comparison (==) would panic if not guarded by reflect.Type.Comparable().
type customNonComparableStructScanner struct {
	lang    *gotreesitter.Language
	extSyms []gotreesitter.Symbol
}

func (s customNonComparableStructScanner) Create() any {
	return (&testIndentScanner{lang: s.lang}).Create()
}
func (s customNonComparableStructScanner) Destroy(payload any) {
	(&testIndentScanner{lang: s.lang}).Destroy(payload)
}
func (s customNonComparableStructScanner) Serialize(payload any, b []byte) int {
	return (&testIndentScanner{lang: s.lang}).Serialize(payload, b)
}
func (s customNonComparableStructScanner) Deserialize(payload any, b []byte) {
	(&testIndentScanner{lang: s.lang}).Deserialize(payload, b)
}
func (s customNonComparableStructScanner) Scan(payload any, l *gotreesitter.ExternalLexer, v []bool) bool {
	return (&testIndentScanner{lang: s.lang}).Scan(payload, l, v)
}

// customStatelessExtScanner is an unregistered stateless scanner (returns nil payload).
type customStatelessExtScanner struct {
	newlineSym gotreesitter.Symbol
	scans      *int
}

func (customStatelessExtScanner) Create() any               { return nil }
func (customStatelessExtScanner) Destroy(any)               {}
func (customStatelessExtScanner) Serialize(any, []byte) int { return 0 }
func (customStatelessExtScanner) Deserialize(any, []byte)   {}
func (s customStatelessExtScanner) Scan(_ any, lexer *gotreesitter.ExternalLexer, valid []bool) bool {
	if s.scans != nil {
		*s.scans++
	}
	if len(valid) > 2 && valid[2] && lexer.Lookahead() == '\n' {
		lexer.Advance(false)
		lexer.MarkEnd()
		lexer.SetResultSymbol(s.newlineSym)
		return true
	}
	return false
}

func TestCcoreServesCustomUnregisteredExternalScanner(t *testing.T) {
	runWithTestTimeout(t, 10*time.Second, func() {
		genExtLang := func(t *testing.T) *gotreesitter.Language {
			t.Helper()
			lang, err := GenerateLanguage(ExtScannerGrammar())
			if err != nil {
				t.Fatalf("GenerateLanguage(ExtScannerGrammar): %v", err)
			}
			return lang
		}

		// 1. Stateful pointer scanner: fresh (normal, empty, no final newline),
		// incremental edit with state round-tripping, 0-alloc no-edit reparse,
		// and included ranges.
		t.Run("stateful_pointer", func(t *testing.T) {
			lang := genExtLang(t)
			sc := &customTrackedIndentScanner{inner: testIndentScanner{lang: lang}, tag: 1}
			lang.ExternalScanner = sc
			p := gotreesitter.NewParser(lang)

			// Empty input and no-final-newline input.
			for _, src := range [][]byte{[]byte(""), []byte("alpha;"), []byte("main:\n  body;")} {
				_, fresh0, _ := bind.RouteCounters()
				tree, err := p.Parse(src)
				if err != nil {
					t.Fatalf("Parse(%q): %v", src, err)
				}
				_, fresh1, _ := bind.RouteCounters()
				if fresh1-fresh0 != 1 {
					t.Fatalf("Parse(%q): fresh delta = %d, want 1", src, fresh1-fresh0)
				}
				assertCoreTree(t, tree, "stateful_pointer/"+string(src))
				if tree.RootNode().HasError() {
					t.Fatalf("Parse(%q): unexpected error: %s", src, tree.RootNode().SExpr(lang))
				}
				tree.Release()
			}
			if sc.creates == 0 || sc.destroys != sc.creates || sc.serializes == 0 || sc.nonEmptyDeserialize == 0 {
				t.Fatalf("scanner lifecycle/state mismatch: creates=%d destroys=%d serializes=%d deserializes=%d nonEmpty=%d scans=%d",
					sc.creates, sc.destroys, sc.serializes, sc.deserializes, sc.nonEmptyDeserialize, sc.scans)
			}

			// Incremental edit on nested block with external scanner state.
			src := []byte("outer:\n  inner:\n    one; two; three;")
			old, err := p.Parse(src)
			if err != nil {
				t.Fatalf("initial block parse: %v", err)
			}
			defer old.Release()
			assertCoreTree(t, old, "stateful_pointer/incr_initial")
			if old.RootNode().HasError() {
				t.Fatalf("initial block parse has error: %s", old.RootNode().SExpr(lang))
			}

			// In-place config mutation on an unregistered pointer scanner must not
			// silently reuse old on unchanged bytes (pointer equality cannot detect
			// in-place mutations).
			sc.disableMatch = true
			mutated, err := p.ParseIncremental(src, old)
			sc.disableMatch = false
			if err != nil {
				t.Fatalf("mutated unregistered scanner ParseIncremental: %v", err)
			}
			if mutated == old {
				mutated.Release()
				t.Fatal("unregistered pointer scanner mutated in-place unexpectedly reused stale old tree")
			}
			if !mutated.RootNode().HasError() {
				mutated.Release()
				t.Fatalf("expected mutated disabled scanner to produce error tree, got %s", mutated.RootNode().SExpr(lang))
			}
			mutated.Release()

			at := bytes.Index(src, []byte("three"))
			edited := append([]byte(nil), src...)
			copy(edited[at:at+5], "threz")
			old.Edit(gotreesitter.InputEdit{
				StartByte:   uint32(at + 4),
				OldEndByte:  uint32(at + 5),
				NewEndByte:  uint32(at + 5),
				StartPoint:  pointAtByte(src, at+4),
				OldEndPoint: pointAtByte(src, at+5),
				NewEndPoint: pointAtByte(edited, at+5),
			})
			_, fresh0, incr0 := bind.RouteCounters()
			fb0 := bind.IncrFallbacks()["incr_not_certified"]
			nonEmptyBefore := sc.nonEmptyDeserialize
			updated, err := p.ParseIncremental(edited, old)
			if err != nil {
				t.Fatalf("ParseIncremental: %v", err)
			}
			defer updated.Release()
			_, fresh1, incr1 := bind.RouteCounters()
			fb1 := bind.IncrFallbacks()["incr_not_certified"]
			if fresh1-fresh0 != 1 || incr1-incr0 != 0 || fb1-fb0 != 1 {
				t.Fatalf("unregistered scanner incremental: fresh=%d incr=%d incr_not_certified=%d, want 1, 0, 1",
					fresh1-fresh0, incr1-incr0, fb1-fb0)
			}
			if sc.nonEmptyDeserialize <= nonEmptyBefore {
				t.Fatalf("fresh reparse did not deserialize saved scanner state: before=%d after=%d", nonEmptyBefore, sc.nonEmptyDeserialize)
			}
			if sc.destroys != sc.creates {
				t.Fatalf("scanner lifecycle leak after incremental parse: creates=%d destroys=%d", sc.creates, sc.destroys)
			}
			assertCoreTree(t, updated, "stateful_pointer/incr_updated")
			fresh, err := p.Parse(edited)
			if err != nil {
				t.Fatalf("fresh Parse: %v", err)
			}
			defer fresh.Release()
			if updated.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
				t.Fatalf("incremental != fresh:\n  incr:  %s\n  fresh: %s", updated.RootNode().SExpr(lang), fresh.RootNode().SExpr(lang))
			}

			// Included ranges with stateful custom scanner.
			rangedSrc := []byte("XXXmain:\n  body;YYY")
			start := strings.Index(string(rangedSrc), "main:")
			end := strings.Index(string(rangedSrc), "YYY")
			rp := gotreesitter.NewParser(lang)
			rp.SetIncludedRanges([]gotreesitter.Range{{
				StartByte:  uint32(start),
				EndByte:    uint32(end),
				StartPoint: pointAtByte(rangedSrc, start),
				EndPoint:   pointAtByte(rangedSrc, end),
			}})
			_, fresh0, _ = bind.RouteCounters()
			rtree, err := rp.Parse(rangedSrc)
			if err != nil {
				t.Fatalf("included range parse: %v", err)
			}
			defer rtree.Release()
			_, fresh1, _ = bind.RouteCounters()
			if fresh1-fresh0 != 1 {
				t.Fatalf("included range fresh delta = %d, want 1", fresh1-fresh0)
			}
			assertCoreTree(t, rtree, "stateful_pointer/included_ranges")
			if rtree.RootNode().HasError() || !strings.Contains(rtree.RootNode().SExpr(lang), "(block") {
				t.Fatalf("unexpected ranged block tree: hasError=%v sexpr=%s", rtree.RootNode().HasError(), rtree.RootNode().SExpr(lang))
			}

			// Swapping the scanner pointer instance must rebuild binding and call the new scanner.
			sc2 := &customTrackedIndentScanner{inner: testIndentScanner{lang: lang}, tag: 2}
			lang.ExternalScanner = sc2
			swappedTree, err := p.Parse([]byte("main:\n  body;"))
			if err != nil {
				t.Fatalf("swapped scanner parse: %v", err)
			}
			defer swappedTree.Release()
			assertCoreTree(t, swappedTree, "stateful_pointer/swapped")
			if sc2.scans == 0 {
				t.Fatal("swapped scanner instance was not called (stale binding reused)")
			}
		})

		// 2. Comparable struct value and non-comparable struct value scanners.
		for _, tc := range []struct {
			name string
			make func(l *gotreesitter.Language) gotreesitter.ExternalScanner
		}{
			{
				name: "comparable_struct",
				make: func(l *gotreesitter.Language) gotreesitter.ExternalScanner {
					return customComparableValueScanner{lang: l}
				},
			},
			{
				name: "non_comparable_struct",
				make: func(l *gotreesitter.Language) gotreesitter.ExternalScanner {
					return customNonComparableStructScanner{lang: l, extSyms: append([]gotreesitter.Symbol(nil), l.ExternalSymbols...)}
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				lang := genExtLang(t)
				lang.ExternalScanner = tc.make(lang)
				p := gotreesitter.NewParser(lang)
				src := []byte("outer:\n  one; item;")
				_, fresh0, _ := bind.RouteCounters()
				old, err := p.Parse(src)
				if err != nil {
					t.Fatalf("Parse: %v", err)
				}
				defer old.Release()
				_, fresh1, _ := bind.RouteCounters()
				if fresh1-fresh0 != 1 {
					t.Fatalf("fresh delta = %d, want 1", fresh1-fresh0)
				}
				assertCoreTree(t, old, tc.name+"/fresh")
				if old.RootNode().HasError() || !strings.Contains(old.RootNode().SExpr(lang), "(block") {
					t.Fatalf("unexpected tree: %s", old.RootNode().SExpr(lang))
				}

				edited := []byte("outer:\n  one; itex;")
				at := bytes.Index(src, []byte("item")) + 3
				old.Edit(gotreesitter.InputEdit{
					StartByte:   uint32(at),
					OldEndByte:  uint32(at + 1),
					NewEndByte:  uint32(at + 1),
					StartPoint:  pointAtByte(src, at),
					OldEndPoint: pointAtByte(src, at+1),
					NewEndPoint: pointAtByte(edited, at+1),
				})
				_, fresh0, incr0 := bind.RouteCounters()
				fb0 := bind.IncrFallbacks()["incr_not_certified"]
				next, err := p.ParseIncremental(edited, old)
				if err != nil {
					t.Fatalf("ParseIncremental: %v", err)
				}
				defer next.Release()
				_, fresh1, incr1 := bind.RouteCounters()
				fb1 := bind.IncrFallbacks()["incr_not_certified"]
				if fresh1-fresh0 != 1 || incr1-incr0 != 0 || fb1-fb0 != 1 {
					t.Fatalf("%s incremental: fresh=%d incr=%d incr_not_certified=%d, want 1, 0, 1",
						tc.name, fresh1-fresh0, incr1-incr0, fb1-fb0)
				}
				assertCoreTree(t, next, tc.name+"/incr")
				freshCheck, err := p.Parse(edited)
				if err != nil {
					t.Fatalf("fresh Parse: %v", err)
				}
				defer freshCheck.Release()
				if next.RootNode().SExpr(lang) != freshCheck.RootNode().SExpr(lang) {
					t.Fatalf("%s incremental != fresh:\n  incr:  %s\n  fresh: %s", tc.name, next.RootNode().SExpr(lang), freshCheck.RootNode().SExpr(lang))
				}
			})
		}

		// 3. Stateless custom scanner.
		t.Run("stateless_scanner", func(t *testing.T) {
			lang := genExtLang(t)
			var scans int
			lang.ExternalScanner = customStatelessExtScanner{
				newlineSym: lang.ExternalSymbols[2],
				scans:      &scans,
			}
			p := gotreesitter.NewParser(lang)
			_, fresh0, _ := bind.RouteCounters()
			tree, err := p.Parse([]byte("hello;"))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			defer tree.Release()
			_, fresh1, _ := bind.RouteCounters()
			if fresh1-fresh0 != 1 {
				t.Fatalf("stateless fresh delta = %d, want 1", fresh1-fresh0)
			}
			assertCoreTree(t, tree, "stateless_scanner")
			if tree.RootNode().HasError() {
				t.Fatalf("unexpected error: %s", tree.RootNode().SExpr(lang))
			}
		})

		// 4. Typed-nil pointer under interface must fail closed before Create().
		t.Run("typed_nil_fails_closed", func(t *testing.T) {
			lang := genExtLang(t)
			var nilScanner *customTrackedIndentScanner
			lang.ExternalScanner = nilScanner
			if _, err := bind.New(lang); err == nil {
				t.Fatal("bind.New accepted typed-nil custom scanner")
			}
			decl0, fresh0, _ := bind.RouteCounters()
			refusedBefore := decl0["scanner_refused"]
			p := gotreesitter.NewParser(lang)
			// Parse does not panic on ccore admission; ccore declines with scanner_refused.
			func() {
				defer func() { _ = recover() }()
				if tree, _ := p.Parse([]byte("hello;")); tree != nil {
					tree.Release()
				}
			}()
			decl1, fresh1, _ := bind.RouteCounters()
			if fresh1 != fresh0 {
				t.Fatalf("typed-nil scanner was served by core: fresh %d -> %d", fresh0, fresh1)
			}
			if decl1["scanner_refused"] <= refusedBefore {
				t.Fatalf("typed-nil scanner did not record scanner_refused decline: %v -> %v", decl0, decl1)
			}
		})
	})
}
