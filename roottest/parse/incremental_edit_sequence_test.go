package parse_test

import (
	"fmt"
	"math/rand"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified/certifiedtest"
	"github.com/odvcencio/gotreesitter/internal/engine"
	"github.com/odvcencio/gotreesitter/internal/langtables"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// incrementalEditStep replaces source[start:oldEnd] with text.
type incrementalEditStep struct {
	start, oldEnd uint32
	text          string
}

// applyIncrementalEditSteps records each step on tree and returns the final
// source. Each step uses the coordinates of the source before that step.
func applyIncrementalEditSteps(tree *gts.Tree, source []byte, steps []incrementalEditStep) []byte {
	current := append([]byte(nil), source...)
	for _, step := range steps {
		next := make([]byte, 0, len(current)-int(step.oldEnd-step.start)+len(step.text))
		next = append(next, current[:step.start]...)
		next = append(next, step.text...)
		next = append(next, current[step.oldEnd:]...)
		newEnd := step.start + uint32(len(step.text))
		tree.Edit(gts.InputEdit{
			StartByte:   step.start,
			OldEndByte:  step.oldEnd,
			NewEndByte:  newEnd,
			StartPoint:  pointForOffset(current, int(step.start)),
			OldEndPoint: pointForOffset(current, int(step.oldEnd)),
			NewEndPoint: pointForOffset(next, int(newEnd)),
		})
		current = next
	}
	return current
}

func requireIncrementalMatchesFresh(t *testing.T, lang *gts.Language, incremental *gts.Tree, source []byte, label string) {
	t.Helper()
	fresh, err := gts.NewParser(lang).Parse(source)
	if err != nil {
		t.Fatalf("%s: fresh parse: %v", label, err)
	}
	defer fresh.Release()
	if d := incrGateFirstDivergence(lang, fresh.RootNode(), incremental.RootNode(), nil); d != nil {
		t.Fatalf("%s: incremental tree differs from fresh parse: %s %s at %s (%s)\nfresh: %s\nincr:  %s",
			label, d.kind, d.nodeType, d.path, d.detail, fresh.RootNode().SExpr(lang), incremental.RootNode().SExpr(lang))
	}
}

// TestParseIncrementalDeleteThenReinsertMatchesFresh checks an edit sequence
// whose net effect is empty. The first edit collapses a leaf. The second edit
// does not restore the leaf span, so the old tree must not be reused whole.
func TestParseIncrementalDeleteThenReinsertMatchesFresh(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lang   *gts.Language
		source string
		steps  []incrementalEditStep
	}{
		{"json", grammars.JsonLanguage(), "[10, 20, 30]", []incrementalEditStep{{5, 7, ""}, {5, 5, "20"}}},
		{"go", grammars.GoLanguage(), "package p\n\nvar a = 10\nvar b = 20\n", []incrementalEditStep{{30, 32, ""}, {30, 30, "20"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parser := gts.NewParser(tc.lang)
			source := []byte(tc.source)
			old, err := parser.Parse(source)
			if err != nil {
				t.Fatalf("initial parse: %v", err)
			}
			defer old.Release()
			edited := applyIncrementalEditSteps(old, source, tc.steps)
			if string(edited) != tc.source {
				t.Fatalf("edit steps changed the source: %q", edited)
			}
			tree, err := parser.ParseIncremental(edited, old)
			if err != nil {
				t.Fatalf("incremental parse: %v", err)
			}
			defer tree.Release()
			requireIncrementalMatchesFresh(t, tc.lang, tree, edited, tc.name)
		})
	}
}

// TestParseIncrementalTypeThenDeleteKeepsUndoReuse checks both batched
// overlapping type-then-delete (which must match a fresh parse) and sequential
// type-then-undo (which must reuse unchanged subtrees).
func TestParseIncrementalTypeThenDeleteKeepsUndoReuse(t *testing.T) {
	lang := grammars.JsonLanguage()
	source := []byte("[10, 20, 30]")
	parser := gts.NewParser(lang)
	old, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("initial parse: %v", err)
	}
	defer old.Release()
	edited := applyIncrementalEditSteps(old, source, []incrementalEditStep{{6, 6, "5"}, {6, 7, ""}})
	tree, _, err := parser.ParseIncrementalProfiled(edited, old)
	if err != nil {
		t.Fatalf("batched incremental parse: %v", err)
	}
	defer tree.Release()
	requireIncrementalMatchesFresh(t, lang, tree, edited, "batched type then delete")

	base, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("initial parse for sequential undo: %v", err)
	}
	defer base.Release()
	typed := applyIncrementalEditSteps(base, source, []incrementalEditStep{{6, 6, "5"}})
	mid, err := parser.ParseIncremental(typed, base)
	if err != nil {
		t.Fatalf("type incremental parse: %v", err)
	}
	defer mid.Release()
	undone := applyIncrementalEditSteps(mid, typed, []incrementalEditStep{{6, 7, ""}})
	final, profile, err := parser.ParseIncrementalProfiled(undone, mid)
	if err != nil {
		t.Fatalf("undo incremental parse: %v", err)
	}
	defer final.Release()
	requireIncrementalMatchesFresh(t, lang, final, undone, "sequential type then delete")
	if profile.ReusedBytes == 0 {
		t.Fatalf("sequential type then delete reused no bytes; profile=%+v", profile)
	}
}

// TestParseIncrementalRandomEditSequencesMatchFresh applies short edit
// sequences before one reparse. It compares each incremental tree with a
// fresh parse of the same text. It checks only clean fresh trees, because
// error recovery can differ between routes.
func TestParseIncrementalRandomEditSequencesMatchFresh(t *testing.T) {
	cases := []struct {
		name     string
		lang     *gts.Language
		source   string
		alphabet string
	}{
		{"json", grammars.JsonLanguage(), "[10, [20, 30], {\"k\": 40}, 50]", "0123456789"},
		{"go", grammars.GoLanguage(), "package p\n\nvar alpha = 10\nvar beta = alpha + 20\n\nfunc f() int { return beta }\n", "abcxyz0123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rng := rand.New(rand.NewSource(20260919))
			source := []byte(tc.source)
			parser := gts.NewParser(tc.lang)
			fresh := gts.NewParser(tc.lang)
			checked := 0
			for iter := 0; iter < 300; iter++ {
				steps, edited := randomIncrementalEditSequence(rng, source, tc.alphabet)
				freshTree, err := fresh.Parse(edited)
				if err != nil {
					t.Fatalf("fresh parse: %v", err)
				}
				clean := freshTree.RootNode() != nil && !freshTree.RootNode().HasError() &&
					int(freshTree.RootNode().EndByte()) == len(edited)
				freshTree.Release()
				if !clean {
					continue
				}
				old, err := parser.Parse(source)
				if err != nil {
					t.Fatalf("initial parse: %v", err)
				}
				applyIncrementalEditSteps(old, source, steps)
				tree, err := parser.ParseIncremental(edited, old)
				if err != nil {
					t.Fatalf("incremental parse: %v", err)
				}
				requireIncrementalMatchesFresh(t, tc.lang, tree, edited, fmt.Sprintf("iteration %d steps %+v", iter, steps))
				tree.Release()
				old.Release()
				checked++
			}
			if checked < 50 {
				t.Fatalf("only %d clean edit sequences were checked; want at least 50", checked)
			}
		})
	}
}

// randomIncrementalEditSequence builds two or three small edits. Half of the
// sequences end with a step that restores the original text.
func randomIncrementalEditSequence(rng *rand.Rand, source []byte, alphabet string) ([]incrementalEditStep, []byte) {
	current := append([]byte(nil), source...)
	var steps []incrementalEditStep
	apply := func(step incrementalEditStep) {
		next := append([]byte(nil), current[:step.start]...)
		next = append(next, step.text...)
		next = append(next, current[step.oldEnd:]...)
		current = next
		steps = append(steps, step)
	}
	randomText := func() string {
		n := 1 + rng.Intn(2)
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(b)
	}
	count := 2 + rng.Intn(2)
	for i := 0; i < count; i++ {
		start := uint32(rng.Intn(len(current) + 1))
		oldEnd := start
		if rng.Intn(2) == 0 && int(start) < len(current) {
			oldEnd = start + uint32(1+rng.Intn(min(3, len(current)-int(start))))
		}
		text := ""
		if oldEnd == start || rng.Intn(2) == 0 {
			text = randomText()
		}
		apply(incrementalEditStep{start, oldEnd, text})
	}
	if rng.Intn(2) == 0 {
		// Restore the original text with one replacement of the changed middle.
		prefix := 0
		for prefix < len(current) && prefix < len(source) && current[prefix] == source[prefix] {
			prefix++
		}
		suffix := 0
		for suffix < len(current)-prefix && suffix < len(source)-prefix &&
			current[len(current)-1-suffix] == source[len(source)-1-suffix] {
			suffix++
		}
		apply(incrementalEditStep{uint32(prefix), uint32(len(current) - suffix), string(source[prefix : len(source)-suffix])})
	}
	return steps, current
}

// TestParseIncrementalIncludedRangeChangeMatchesFresh checks that a changed
// included range forces the parser to read the new ranges. The source does
// not change.
func TestParseIncrementalIncludedRangeChangeMatchesFresh(t *testing.T) {
	lang := grammars.CLanguage()
	source := []byte("int a;\nint b;\n")
	first := []gts.Range{{StartByte: 0, EndByte: 7, EndPoint: gts.Point{Row: 1}}}
	full := []gts.Range{{StartByte: 0, EndByte: uint32(len(source)), EndPoint: gts.Point{Row: 2}}}

	parser := gts.NewParser(lang)
	parser.SetIncludedRanges(first)
	old, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("initial parse: %v", err)
	}
	defer old.Release()
	parser.SetIncludedRanges(full)
	for _, entry := range []struct {
		name  string
		parse func() (*gts.Tree, error)
	}{
		{"ParseIncremental", func() (*gts.Tree, error) { return parser.ParseIncremental(source, old) }},
		{"ParseIncrementalProfiled", func() (*gts.Tree, error) {
			tree, _, err := parser.ParseIncrementalProfiled(source, old)
			return tree, err
		}},
	} {
		tree, err := entry.parse()
		if err != nil {
			t.Fatalf("%s: %v", entry.name, err)
		}
		fresh := gts.NewParser(lang)
		fresh.SetIncludedRanges(full)
		want, err := fresh.Parse(source)
		if err != nil {
			t.Fatalf("fresh parse: %v", err)
		}
		if d := incrGateFirstDivergence(lang, want.RootNode(), tree.RootNode(), nil); d != nil {
			t.Fatalf("%s: tree ignores the new included range: %s at %s (%s)\nfresh: %s\nincr:  %s",
				entry.name, d.kind, d.path, d.detail, want.RootNode().SExpr(lang), tree.RootNode().SExpr(lang))
		}
		want.Release()
		tree.Release()
	}
}

// injected tree must not be reused by a plain parser given the document source;
// the incremental parse must equal a fresh parse.
func TestInjectionParseEmptySpanDoesNotReuseTree(t *testing.T) {
	parentLang := grammars.CLanguage()
	childLang := grammars.PythonLanguage()

	ip := gts.NewInjectionParser()
	ip.RegisterLanguage("c", parentLang)
	ip.RegisterLanguage("python", childLang)
	if err := ip.RegisterInjectionQuery("c",
		`((MISSING ";") @injection.content (#set! injection.language "python"))`); err != nil {
		t.Fatal(err)
	}
	source := []byte("int a\n")
	result, err := ip.Parse(source, "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Injections) != 1 {
		t.Fatalf("expected 1 injection, got %d", len(result.Injections))
	}
	inj := result.Injections[0]
	if len(inj.Ranges) != 1 || inj.Ranges[0].StartByte != inj.Ranges[0].EndByte {
		t.Fatalf("injection ranges = %+v, want one empty range", inj.Ranges)
	}
	if inj.Tree == nil {
		t.Fatal("injection has no tree")
	}

	again, err := gts.NewParser(childLang).ParseIncremental(inj.Tree.Source(), inj.Tree)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := gts.NewParser(childLang).Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	if again.RootNode() == inj.Tree.RootNode() {
		t.Fatal("ParseIncremental returned the empty injected tree unchanged")
	}
	if a, f := again.RootNode(), fresh.RootNode(); a.StartByte() != f.StartByte() || a.EndByte() != f.EndByte() || a.Type(childLang) != f.Type(childLang) {
		t.Fatalf("ParseIncremental root %s [%d,%d), fresh parse root %s [%d,%d)",
			a.Type(childLang), a.StartByte(), a.EndByte(), f.Type(childLang), f.StartByte(), f.EndByte())
	}
}

// rangeBoundaryPublicScanner advances over two bytes and returns b_tok when
// the cursor sits at a range start after the first byte, a_tok otherwise.
type rangeBoundaryPublicScanner struct{ calls *int }

func (rangeBoundaryPublicScanner) Create() any               { return nil }
func (rangeBoundaryPublicScanner) Deserialize(any, []byte)   {}
func (rangeBoundaryPublicScanner) Destroy(any)               {}
func (rangeBoundaryPublicScanner) Serialize(any, []byte) int { return 0 }

func (s rangeBoundaryPublicScanner) Scan(_ any, lexer *gts.ExternalLexer, valid []bool) bool {
	if s.calls != nil {
		*s.calls++
	}
	if len(valid) < 2 || !(valid[0] || valid[1]) || lexer.EOF() || lexer.Lookahead() == 0 {
		return false
	}
	lexer.Advance(false)
	atStart := scanmode.AtRangeStart(lexer)
	if lexer.EOF() || lexer.Lookahead() == 0 {
		return false
	}
	lexer.Advance(false)
	lexer.MarkEnd()
	if atStart {
		lexer.SetResultSymbol(2)
	} else {
		lexer.SetResultSymbol(1)
	}
	return true
}

func rangeBoundaryPublicLanguage(sc gts.ExternalScanner) *gts.Language {
	return langtables.New(&engine.LanguageFields{
		LanguageName:       "range_boundary_test",
		SymbolCount:        4,
		TokenCount:         3,
		ExternalTokenCount: 2,
		StateCount:         4,
		LargeStateCount:    4,
		InitialState:       1,
		ProductionIDCount:  1,
		SymbolNames:        []string{"EOF", "a_tok", "b_tok", "root"},
		SymbolMetadata: []engine.SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "a_tok", Visible: true, Named: true},
			{SymbolName: "b_tok", Visible: true, Named: true},
			{SymbolName: "root", Visible: true, Named: true},
		},
		FieldNames: []string{""},
		ParseTable: [][]uint16{
			{0, 0, 0, 0},
			{0, 1, 1, 3},
			{2, 0, 0, 0},
			{3, 0, 0, 0},
		},
		ParseActions: []engine.ParseActionEntry{
			{},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionShift, State: 2}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionReduce, Symbol: 3, ChildCount: 1, ProductionID: 0}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionAccept}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionRecover}}},
		},
		LexModes: []engine.LexMode{
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 1},
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 0},
		},
		LexStates: []engine.LexState{
			{AcceptEOF: true, Default: -1, EOF: -1, Transitions: []engine.LexTransition{{Lo: ' ', Hi: ' ', NextState: 1}}},
			{Skip: true, AcceptEOF: true, Default: -1, EOF: -1},
		},
		ExternalScanner:   engine.WrapHostScanner(sc),
		ExternalSymbols:   []engine.Symbol{1, 2},
		ExternalLexStates: [][]bool{{false, false}, {true, true}},
	})
}

// A1-02 (public route): splitting a range at a touching boundary changes no
// covered byte, but the external scanner observes the boundary, so an
// incremental reparse must not reuse the old token.
func TestParseIncrementalContiguousBoundaryChangesExternalToken(t *testing.T) {
	calls := 0
	sc := rangeBoundaryPublicScanner{calls: &calls}
	scanmode.RegisterScanner(sc, nil, func(v any) (any, []byte, bool) {
		s := v.(rangeBoundaryPublicScanner)
		return s, []byte{1}, true
	})
	defer certifiedtest.Install(certified.Fresh|certified.Recover|certified.Scan|certified.Incr|certified.Ranges,
		[]string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"}, nil)()
	lang := rangeBoundaryPublicLanguage(sc)

	rng := func(s, e uint32) gts.Range {
		return gts.Range{StartByte: s, EndByte: e, StartPoint: gts.Point{Row: 0, Column: s}, EndPoint: gts.Point{Row: 0, Column: e}}
	}
	tokenType := func(tree *gts.Tree) string {
		root := tree.RootNode()
		if root == nil || root.ChildCount() == 0 {
			return ""
		}
		return root.Child(0).Type(lang)
	}
	requireMatch := func(label string, incr, fresh *gts.Tree) {
		t.Helper()
		if d := incrGateFirstDivergence(lang, fresh.RootNode(), incr.RootNode(), nil); d != nil {
			t.Fatalf("%s: incremental differs from fresh: %s at %s (%s)\nfresh: %s\nincr:  %s", label, d.kind, d.path, d.detail, fresh.RootNode().SExpr(lang), incr.RootNode().SExpr(lang))
		}
	}

	for _, tc := range []struct {
		name      string
		src       string
		oldRanges []gts.Range
		newRanges []gts.Range
		wantOld   string
		wantNew   string
	}{
		{"split", "ab", []gts.Range{rng(0, 2)}, []gts.Range{rng(0, 1), rng(1, 2)}, "a_tok", "b_tok"},
		{"merge", "ab", []gts.Range{rng(0, 1), rng(1, 2)}, []gts.Range{rng(0, 2)}, "b_tok", "a_tok"},
		{"split at one", "xab", []gts.Range{rng(1, 3)}, []gts.Range{rng(1, 2), rng(2, 3)}, "a_tok", "b_tok"},
		{"merge at one", "xab", []gts.Range{rng(1, 2), rng(2, 3)}, []gts.Range{rng(1, 3)}, "b_tok", "a_tok"},
	} {
		parser := gts.NewParser(lang)
		parser.SetIncludedRanges(tc.oldRanges)
		src := []byte(tc.src)
		old, err := parser.Parse(src)
		if err != nil {
			t.Fatalf("%s: original parse: %v", tc.name, err)
		}
		if got := tokenType(old); got != tc.wantOld || old.RootNode().HasError() {
			t.Fatalf("%s: original token=%q hasError=%v, want %q clean", tc.name, got, old.RootNode().HasError(), tc.wantOld)
		}
		calls = 0
		parser.SetIncludedRanges(tc.newRanges)
		incr, err := parser.ParseIncremental(src, old)
		if err != nil {
			t.Fatalf("%s: incremental parse: %v", tc.name, err)
		}
		if calls == 0 {
			t.Fatalf("%s: scanner was not invoked for the changed partition; the old token was reused", tc.name)
		}
		freshParser := gts.NewParser(lang)
		freshParser.SetIncludedRanges(tc.newRanges)
		fresh, err := freshParser.Parse(src)
		if err != nil {
			t.Fatalf("%s: fresh parse: %v", tc.name, err)
		}
		if got := tokenType(incr); got != tc.wantNew {
			t.Fatalf("%s: incremental token=%q, want %q (fresh %q)", tc.name, got, tc.wantNew, tokenType(fresh))
		}
		if incr.RootNode().HasError() || fresh.RootNode().HasError() {
			t.Fatalf("%s: error tree: incr=%v fresh=%v", tc.name, incr.RootNode().HasError(), fresh.RootNode().HasError())
		}
		requireMatch(tc.name, incr, fresh)
		incr.Release()
		fresh.Release()
		old.Release()
	}

	// Ordinary control: an edit outside the ranges with unchanged ranges
	// must be eligible for reuse (profile shows reused bytes), proving the
	// boundary cases above are not passing through a blanket fallback.
	{
		src := []byte("xab")
		ranges := []gts.Range{rng(1, 3)}
		parser := gts.NewParser(lang)
		parser.SetIncludedRanges(ranges)
		old, err := parser.Parse(src)
		if err != nil {
			t.Fatalf("control: original parse: %v", err)
		}
		defer old.Release()
		edited := applyIncrementalEditSteps(old, src, []incrementalEditStep{{0, 1, "y"}})
		parser.SetIncludedRanges(ranges)
		incr, profile, err := parser.ParseIncrementalProfiled(edited, old)
		if err != nil {
			t.Fatalf("control: incremental parse: %v", err)
		}
		defer incr.Release()
		if profile.ReusedBytes == 0 && profile.ReusedSubtrees == 0 {
			t.Fatalf("control: unchanged ranges reused nothing; profile=%+v", profile)
		}
		if got := tokenType(incr); got != "a_tok" {
			t.Fatalf("control: token=%q, want a_tok", got)
		}
		freshParser := gts.NewParser(lang)
		freshParser.SetIncludedRanges(ranges)
		fresh, err := freshParser.Parse(edited)
		if err != nil {
			t.Fatalf("control: fresh parse: %v", err)
		}
		defer fresh.Release()
		requireMatch("control", incr, fresh)
	}
}

// interiorRuneBoundaryPublicLanguage is the public-route counterpart of
// the core built-in-lexer grammar in internal/ccore: symbol 1 (tok) is a
// maximal run of the valid characters in "aé", symbol 2 (inv_tok) is a
// single ill-formed byte, and the root accepts tok alone or followed by
// inv_tok. There is no external scanner.
func interiorRuneBoundaryPublicLanguage() *gts.Language {
	valid := []engine.LexTransition{
		{Lo: 'a', Hi: 'a', NextState: 1},
		{Lo: 'é', Hi: 'é', NextState: 1},
	}
	return langtables.New(&engine.LanguageFields{
		LanguageName:       "interior_rune_boundary_builtin_test",
		SymbolCount:        4,
		TokenCount:         3,
		ExternalTokenCount: 0,
		StateCount:         5,
		LargeStateCount:    5,
		InitialState:       1,
		ProductionIDCount:  1,
		SymbolNames:        []string{"EOF", "tok", "inv_tok", "root"},
		SymbolMetadata: []engine.SymbolMetadata{
			{SymbolName: "EOF", Visible: false, Named: false},
			{SymbolName: "tok", Visible: true, Named: true},
			{SymbolName: "inv_tok", Visible: true, Named: true},
			{SymbolName: "root", Visible: true, Named: true},
		},
		FieldNames: []string{""},
		ParseTable: [][]uint16{
			{4, 4, 4, 0},
			{0, 1, 0, 3},
			{2, 0, 5, 0},
			{3, 0, 0, 0},
			{6, 0, 0, 0},
		},
		ParseActions: []engine.ParseActionEntry{
			{},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionShift, State: 2}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionReduce, Symbol: 3, ChildCount: 1, ProductionID: 0}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionAccept}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionRecover}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionShift, State: 4}}},
			{Actions: []engine.ParseAction{{Type: engine.ParseActionReduce, Symbol: 3, ChildCount: 2, ProductionID: 0}}},
		},
		LexModes: []engine.LexMode{
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 0},
			{LexState: 0, ExternalLexState: 0},
		},
		LexStates: []engine.LexState{
			{AcceptEOF: true, Default: -1, EOF: -1, Transitions: append(
				append([]engine.LexTransition(nil), valid...),
				// The ill-formed-byte step (lookahead -1) is the
				// broad target, as in the core test.
				engine.LexTransition{Lo: 1, Hi: 0x10FFFF, NextState: 2})},
			{AcceptToken: 1, Default: -1, EOF: -1, Transitions: valid},
			{AcceptToken: 2, Default: -1, EOF: -1},
		},
	})
}

// RF-2021-1 (public route): the touching-boundary sequences [1,2] and []
// differ already at the first boundary, but the interior-rune boundary
// (2, inside é) is the second one. With the built-in lexer an incremental
// reparse must not reuse the old token across the interior split.
func TestParseIncrementalInteriorRuneBoundaryAfterEarlierMismatchBuiltinLexer(t *testing.T) {
	defer certifiedtest.Install(certified.Fresh|certified.Recover|certified.Scan|certified.Incr|certified.Ranges,
		[]string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"}, nil)()
	lang := interiorRuneBoundaryPublicLanguage()

	rng := func(s, e uint32) gts.Range {
		return gts.Range{StartByte: s, EndByte: e, StartPoint: gts.Point{Row: 0, Column: s}, EndPoint: gts.Point{Row: 0, Column: e}}
	}
	tokenSig := func(tree *gts.Tree) string {
		root := tree.RootNode()
		if root == nil {
			return ""
		}
		sig := ""
		for i := 0; i < root.ChildCount(); i++ {
			ch := root.Child(i)
			sig += fmt.Sprintf("%s[%d,%d)", ch.Type(lang), ch.StartByte(), ch.EndByte())
		}
		return sig
	}

	src := []byte("a\xc3\xa9")                            // "aé": bytes 61 c3 a9
	whole := []gts.Range{rng(0, 3)}                       // boundaries []
	split := []gts.Range{rng(0, 1), rng(1, 2), rng(2, 3)} // boundaries [1, 2]; 2 is inside é
	for _, tc := range []struct {
		name                   string
		oldRanges, newRanges   []gts.Range
		wantOldSig, wantNewSig string
	}{
		{"interior boundary added", whole, split, "tok[0,3)", "tok[0,2)inv_tok[2,3)"},
		{"interior boundary removed", split, whole, "tok[0,2)inv_tok[2,3)", "tok[0,3)"},
	} {
		parser := gts.NewParser(lang)
		parser.SetIncludedRanges(tc.oldRanges)
		old, err := parser.Parse(src)
		if err != nil {
			t.Fatalf("%s: original parse: %v", tc.name, err)
		}
		if got := tokenSig(old); got != tc.wantOldSig || old.RootNode().HasError() {
			t.Fatalf("%s: original tokens=%q hasError=%v, want %q clean", tc.name, got, old.RootNode().HasError(), tc.wantOldSig)
		}
		parser.SetIncludedRanges(tc.newRanges)
		incr, err := parser.ParseIncremental(src, old)
		if err != nil {
			t.Fatalf("%s: incremental parse: %v", tc.name, err)
		}
		freshParser := gts.NewParser(lang)
		freshParser.SetIncludedRanges(tc.newRanges)
		fresh, err := freshParser.Parse(src)
		if err != nil {
			t.Fatalf("%s: fresh parse: %v", tc.name, err)
		}
		if got := tokenSig(fresh); got != tc.wantNewSig || fresh.RootNode().HasError() {
			t.Fatalf("%s: fresh tokens=%q hasError=%v, want %q clean", tc.name, got, fresh.RootNode().HasError(), tc.wantNewSig)
		}
		if got := tokenSig(incr); got != tc.wantNewSig {
			t.Fatalf("%s: incremental tokens=%q, want %q (fresh %q)", tc.name, got, tc.wantNewSig, tokenSig(fresh))
		}
		if incr.RootNode().HasError() {
			t.Fatalf("%s: incremental tree has error (fresh %s)", tc.name, fresh.RootNode().SExpr(lang))
		}
		if d := incrGateFirstDivergence(lang, fresh.RootNode(), incr.RootNode(), nil); d != nil {
			t.Fatalf("%s: incremental differs from fresh: %s at %s (%s)\nfresh: %s\nincr:  %s", tc.name, d.kind, d.path, d.detail, fresh.RootNode().SExpr(lang), incr.RootNode().SExpr(lang))
		}
		incr.Release()
		fresh.Release()
		old.Release()
	}
}
