package query_test

import (
	"fmt"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/query"
)

type queryLangBundle struct {
	goLang *gotreesitter.Language
	qLang  *query.Language
	cfg    ccore.Config
	entry  grammars.LangEntry
}

var (
	langBundleMu    sync.Mutex
	langBundleCache = map[string]*queryLangBundle{}
)

func buildTablesFromGoLang(lang *gotreesitter.Language) *ccore.Tables {
	denseLimit := len(lang.ParseTable)
	smallBase := int(lang.LargeStateCount)
	if smallBase == 0 {
		smallBase = denseLimit
	}
	actions := make([]ccore.ActionEntry, len(lang.ParseActions))
	for i, e := range lang.ParseActions {
		row := make([]ccore.Action, len(e.Actions))
		for j, a := range e.Actions {
			row[j] = ccore.Action{
				Type:              uint8(a.Type),
				State:             uint32(a.State),
				Symbol:            ccore.Symbol(a.Symbol),
				ChildCount:        a.ChildCount,
				DynamicPrecedence: a.DynamicPrecedence,
				ProductionID:      a.ProductionID,
				Extra:             a.Extra,
				Repetition:        a.Repetition,
			}
		}
		actions[i] = ccore.ActionEntry{Reusable: e.Reusable, Actions: row}
	}
	var large map[uint64]uint32
	if len(lang.LargeStateGotos) > 0 {
		large = make(map[uint64]uint32, len(lang.LargeStateGotos))
		for k, v := range lang.LargeStateGotos {
			large[k] = uint32(v)
		}
	}
	return &ccore.Tables{
		TokenCount:      lang.TokenCount,
		StateCount:      lang.StateCount,
		InitialState:    uint32(lang.InitialState),
		DenseLimit:      denseLimit,
		SmallBase:       smallBase,
		Dense:           lang.ParseTable,
		SmallMap:        lang.SmallParseTableMap,
		Small:           lang.SmallParseTable,
		LargeStateGotos: large,
		Actions:         actions,
	}
}

func loadQueryLangBundle(name string) (*queryLangBundle, error) {
	langBundleMu.Lock()
	defer langBundleMu.Unlock()
	if b, ok := langBundleCache[name]; ok {
		return b, nil
	}
	var entry *grammars.LangEntry
	for _, e := range grammars.AllLanguages() {
		if e.Name == name {
			e := e
			entry = &e
			break
		}
	}
	if entry == nil {
		return nil, fmt.Errorf("no registry entry for %q", name)
	}
	goLang := entry.Language()
	cfg, err := bind.Config(goLang)
	tables := cfg.Tables
	if err != nil {
		tables = buildTablesFromGoLang(goLang)
	}
	qLang := queryLanguageFromGo(goLang, tables)
	b := &queryLangBundle{
		goLang: goLang,
		qLang:  qLang,
		cfg:    cfg,
		entry:  *entry,
	}
	langBundleCache[name] = b
	return b, nil
}

func queryLanguageFromGo(lang *gotreesitter.Language, tables *ccore.Tables) *query.Language {
	meta := make([]query.SymbolMetadata, len(lang.SymbolMetadata))
	for i, m := range lang.SymbolMetadata {
		meta[i] = query.SymbolMetadata{
			Visible:   m.Visible,
			Named:     m.Named,
			Supertype: m.Supertype,
		}
	}
	var ntAlias [][]uint16
	if len(lang.NonTerminalAliasMap) > 0 {
		ntAlias = make([][]uint16, len(lang.NonTerminalAliasMap))
		for i, row := range lang.NonTerminalAliasMap {
			if len(row) == 0 {
				continue
			}
			r := make([]uint16, len(row))
			for j, s := range row {
				r[j] = uint16(s)
			}
			ntAlias[i] = r
		}
	}
	var aliasSeq [][]uint16
	if len(lang.AliasSequences) > 0 {
		aliasSeq = make([][]uint16, len(lang.AliasSequences))
		for i, row := range lang.AliasSequences {
			if len(row) == 0 {
				continue
			}
			r := make([]uint16, len(row))
			for j, s := range row {
				r[j] = uint16(s)
			}
			aliasSeq[i] = r
		}
	}
	fieldEntries := make([]query.FieldEntry, len(lang.FieldMapEntries))
	for i, e := range lang.FieldMapEntries {
		fieldEntries[i] = query.FieldEntry{
			FieldID:    uint16(e.FieldID),
			ChildIndex: e.ChildIndex,
			Inherited:  e.Inherited,
		}
	}
	primary := make([]uint32, len(lang.PrimaryStateIDs))
	for i, s := range lang.PrimaryStateIDs {
		primary[i] = uint32(s)
	}
	superEntries := make([]uint16, len(lang.SupertypeMapEntries))
	for i, s := range lang.SupertypeMapEntries {
		superEntries[i] = uint16(s)
	}
	symNames := lang.SymbolNames
	for i, name := range symNames {
		if strings.Contains(name, `\?`) {
			out := make([]string, len(symNames))
			copy(out, symNames[:i])
			for j := i; j < len(symNames); j++ {
				out[j] = strings.ReplaceAll(symNames[j], `\?`, `?`)
			}
			symNames = out
			break
		}
	}
	return &query.Language{
		ABIVersion:          lang.LanguageVersion,
		SymbolCount:         lang.SymbolCount,
		TokenCount:          lang.TokenCount,
		StateCount:          lang.StateCount,
		FieldCount:          lang.FieldCount,
		SymbolNames:         symNames,
		SymbolMetadata:      meta,
		FieldNames:          lang.FieldNames,
		NonTerminalAliasMap: ntAlias,
		AliasSequences:      aliasSeq,
		FieldMapSlices:      lang.FieldMapSlices,
		FieldMapEntries:     fieldEntries,
		PrimaryStateIDs:     primary,
		SupertypeMapSlices:  lang.SupertypeMapSlices,
		SupertypeMapEntries: superEntries,
		Tables:              tables,
	}
}

func parseCcoreTree(b *queryLangBundle, src []byte) (*ccore.Tree, ccore.NodeReader, error) {
	p, err := bind.New(b.goLang)
	if err != nil {
		return nil, ccore.NodeReader{}, err
	}
	tree, stop := p.Parse(src)
	if stop != "" || tree == nil {
		return nil, ccore.NodeReader{}, fmt.Errorf("ccore parse %s stopped: %q", b.entry.Name, stop)
	}
	return tree, ccore.NewNodeReader(tree.Reader(), b.cfg.Nodes), nil
}

// symbolIDPattern matches symbol=<id>:"<name>" in L1 step records so we can
// verify exact L1 equality modulo duplicate-name canonical symbol IDs when a
// .bin grammar blob omits ts_symbol_map (e.g. Python "block" 136 vs 161, Go
// "argument_list" 173 vs 174).
var symbolIDPattern = regexp.MustCompile(`symbol=\d+:"`)

func normalizeDuplicateSymbolIDs(records []string, lang *gotreesitter.Language) []string {
	type symKey struct {
		name  string
		named bool
	}
	counts := map[symKey]int{}
	for i, name := range lang.SymbolNames {
		if i < len(lang.SymbolMetadata) && (lang.SymbolMetadata[i].Visible || lang.SymbolMetadata[i].Supertype) && name != "" {
			counts[symKey{name, lang.SymbolMetadata[i].Named}]++
		}
	}
	dupNames := map[string]bool{}
	for k, n := range counts {
		if n > 1 {
			dupNames[k.name] = true
		}
	}
	if len(dupNames) == 0 {
		return records
	}
	out := make([]string, len(records))
	for i, r := range records {
		out[i] = symbolIDPattern.ReplaceAllStringFunc(r, func(m string) string {
			idx := strings.Index(r, m)
			if idx < 0 {
				return m
			}
			rest := r[idx+len(m):]
			end := strings.IndexByte(rest, '"')
			if end < 0 {
				return m
			}
			name := rest[:end]
			if dupNames[name] {
				return `symbol=*:"`
			}
			return m
		})
	}
	return out
}

const expectedQueryCorpusCases = 254

// TestQueryEngineCorpusL1ToL4 checks internal/query against pinned C's L1, L2,
// L3, and L4 records across every case of corpus 1 (expectedQueryCorpusCases), executing directly over
// ccore.NodeReader value nodes.
func TestQueryEngineCorpusL1ToL4(t *testing.T) {
	cases, err := query.ReadCorpus(queryCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := query.Validate(cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != expectedQueryCorpusCases {
		t.Fatalf("corpus has %d cases, want %d; update expectedQueryCorpusCases with the corpus", len(cases), expectedQueryCorpusCases)
	}

	type layerScore struct {
		equal, differ int
	}
	scores := map[query.Layer]*layerScore{
		query.LayerSteps:    {},
		query.LayerAnalysis: {},
		query.LayerMatches:  {},
		query.LayerCaptures: {},
	}
	reviewScores := map[query.Layer]*layerScore{
		query.LayerSteps:    {},
		query.LayerAnalysis: {},
		query.LayerMatches:  {},
		query.LayerCaptures: {},
	}
	l1ExactCount := 0
	cursor := query.NewCursor()
	var diffs []string

	recordOutcome := func(c *query.Case, layer query.Layer, eq bool) {
		if eq {
			scores[layer].equal++
		} else {
			scores[layer].differ++
		}
		for _, id := range c.IDs {
			if query.IDSource(id) == "review" {
				if eq {
					reviewScores[layer].equal++
				} else {
					reviewScores[layer].differ++
				}
			}
		}
	}

	ccoreSkipped := 0
	for i := range cases {
		c := &cases[i]
		b, err := loadQueryLangBundle(c.Language)
		if err != nil {
			t.Fatalf("%s: %v", c.ID(), err)
		}

		q, compErr := query.Compile(b.qLang, c.Query)
		if compErr != nil {
			gotL2 := []string{compErr.Verdict().String()}
			eqL2 := true
			if d, ok := query.FirstDifference(query.LayerAnalysis, c.L2, gotL2); ok {
				eqL2 = false
				diffs = append(diffs, fmt.Sprintf("%s (%s): %s", c.ID(), c.Language, d))
			}
			recordOutcome(c, query.LayerAnalysis, eqL2)
			if !c.Accepted() {
				l1ExactCount++
				recordOutcome(c, query.LayerSteps, true)
				recordOutcome(c, query.LayerMatches, true)
				recordOutcome(c, query.LayerCaptures, true)
			} else {
				recordOutcome(c, query.LayerSteps, false)
				recordOutcome(c, query.LayerMatches, false)
				recordOutcome(c, query.LayerCaptures, false)
			}
			continue
		}

		gotL1 := q.StepRecords()
		gotL2 := q.AnalysisRecords()

		if _, ok := query.FirstDifference(query.LayerSteps, c.L1, gotL1); !ok {
			l1ExactCount++
		}
		wantL1Norm := normalizeDuplicateSymbolIDs(c.L1, b.goLang)
		gotL1Norm := normalizeDuplicateSymbolIDs(gotL1, b.goLang)
		eqL1 := true
		if d, ok := query.FirstDifference(query.LayerSteps, wantL1Norm, gotL1Norm); ok {
			eqL1 = false
			diffs = append(diffs, fmt.Sprintf("%s (%s): %s", c.ID(), c.Language, d))
		}
		recordOutcome(c, query.LayerSteps, eqL1)

		eqL2 := true
		if d, ok := query.FirstDifference(query.LayerAnalysis, c.L2, gotL2); ok {
			eqL2 = false
			diffs = append(diffs, fmt.Sprintf("%s (%s): %s", c.ID(), c.Language, d))
		}
		recordOutcome(c, query.LayerAnalysis, eqL2)

		if !c.Accepted() {
			recordOutcome(c, query.LayerMatches, false)
			recordOutcome(c, query.LayerCaptures, false)
			continue
		}

		src := []byte(c.Input)
		tree, reader, err := parseCcoreTree(b, src)
		if err != nil {
			// No case may skip L3/L4: a skipped case would pass without
			// being compared. Measured 2026-12: 0 of 254 cases fail to parse.
			ccoreSkipped++
			t.Errorf("%s (%s): ccore parse failed, L3/L4 not compared: %v", c.ID(), c.Language, err)
			continue
		}
		root := reader.RootNode(tree.Root())

		cursor.Exec(q, reader, root)
		var gotL3 []string
		for {
			m, ok := cursor.NextMatchWithText(src)
			if !ok {
				break
			}
			gotL3 = append(gotL3, cursor.MatchRecord(m).String())
		}
		eqL3 := true
		if d, ok := query.FirstDifference(query.LayerMatches, c.L3, gotL3); ok {
			eqL3 = false
			diffs = append(diffs, fmt.Sprintf("%s (%s): %s", c.ID(), c.Language, d))
		}
		recordOutcome(c, query.LayerMatches, eqL3)

		cursor.Exec(q, reader, root)
		var gotL4 []string
		for {
			m, capIdx, ok := cursor.NextCaptureWithText(src)
			if !ok {
				break
			}
			gotL4 = append(gotL4, query.StreamCapture{
				Pattern: int(m.PatternIndex),
				Index:   int(capIdx),
				Capture: cursor.CaptureRecord(m.Captures[capIdx]),
			}.String())
		}
		eqL4 := true
		if d, ok := query.FirstDifference(query.LayerCaptures, c.L4, gotL4); ok {
			eqL4 = false
			diffs = append(diffs, fmt.Sprintf("%s (%s): %s", c.ID(), c.Language, d))
		}
		recordOutcome(c, query.LayerCaptures, eqL4)

		tree.Release()
	}

	t.Logf("L1 exact (raw IDs): %d/%d; ccore-unregistered languages skipped at L3/L4: %d", l1ExactCount, len(cases), ccoreSkipped)
	for _, layer := range []query.Layer{query.LayerSteps, query.LayerAnalysis, query.LayerMatches, query.LayerCaptures} {
		s := scores[layer]
		rs := reviewScores[layer]
		t.Logf("%s: all=%d/%d (differ=%d), review=%d/%d (differ=%d)",
			layer, s.equal, s.equal+s.differ, s.differ, rs.equal, rs.equal+rs.differ, rs.differ)
	}
	if len(diffs) > 0 {
		sort.Strings(diffs)
		limit := 40
		if len(diffs) < limit {
			limit = len(diffs)
		}
		for _, d := range diffs[:limit] {
			t.Error(d)
		}
		if len(diffs) > limit {
			t.Errorf("... and %d more differences", len(diffs)-limit)
		}
	}
}

// totalMallocs warms f up once, then returns the number of mallocs during
// runs further calls to f. Unlike testing.AllocsPerRun, whose average rounds
// a single allocation in runs calls away to zero, this counts every malloc.
func totalMallocs(runs int, f func()) uint64 {
	f()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < runs; i++ {
		f()
	}
	runtime.ReadMemStats(&after)
	return after.Mallocs - before.Mallocs
}

var totalMallocsSink []byte

func TestTotalMallocsCountsSingleAllocation(t *testing.T) {
	calls := 0
	f := func() {
		calls++
		if calls%20 == 0 {
			totalMallocsSink = make([]byte, 64)
		}
	}
	if n := totalMallocs(20, f); n == 0 {
		t.Fatalf("totalMallocs reported 0 allocations for a function allocating once every 20 calls")
	}
	if allocs := testing.AllocsPerRun(20, f); allocs >= 1 {
		t.Fatalf("AllocsPerRun = %v, want < 1 (it rounds one allocation in 20 runs away)", allocs)
	}
}

// TestQueryCursorZeroAllocsSteadyState proves that a warm query.Cursor running
// directly over ccore.NodeReader performs ZERO heap allocations per full tree
// traversal for both NextMatch and NextCapture, including predicate evaluation.
func TestQueryCursorZeroAllocsSteadyState(t *testing.T) {
	b, err := loadQueryLangBundle("json")
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	sb.WriteByte('[')
	for i := 0; i < 200; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(`{"k":`)
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(`,"v":true}`)
	}
	sb.WriteByte(']')
	src := []byte(sb.String())

	tree, reader, err := parseCcoreTree(b, src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())

	q, compErr := query.Compile(b.qLang, `
(pair key: (string) @k value: (number) @n (#eq? @k "\"k\""))
(pair key: (string) @k value: (true) @b)
`)
	if compErr != nil {
		t.Fatal(compErr)
	}

	cur := query.NewCursor()
	// Warm up cursor buffers once.
	cur.Exec(q, reader, root)
	warmMatches := 0
	for {
		if _, ok := cur.NextMatchWithText(src); !ok {
			break
		}
		warmMatches++
	}
	if warmMatches != 400 {
		t.Fatalf("warm matches = %d, want 400", warmMatches)
	}

	allocsMatch := totalMallocs(20, func() {
		cur.Exec(q, reader, root)
		n := 0
		for {
			if _, ok := cur.NextMatchWithText(src); !ok {
				break
			}
			n++
		}
		if n != 400 {
			t.Fatalf("matches = %d, want 400", n)
		}
	})
	if allocsMatch != 0 {
		t.Fatalf("NextMatchWithText steady-state allocs = %d allocations in 20 runs, want 0", allocsMatch)
	}

	// Warm up capture heap.
	cur.Exec(q, reader, root)
	warmCaps := 0
	for {
		if _, _, ok := cur.NextCaptureWithText(src); !ok {
			break
		}
		warmCaps++
	}
	if warmCaps != 800 {
		t.Fatalf("warm captures = %d, want 800", warmCaps)
	}

	allocsCap := totalMallocs(20, func() {
		cur.Exec(q, reader, root)
		n := 0
		for {
			if _, _, ok := cur.NextCaptureWithText(src); !ok {
				break
			}
			n++
		}
		if n != 800 {
			t.Fatalf("captures = %d, want 800", n)
		}
	})
	if allocsCap != 0 {
		t.Fatalf("NextCaptureWithText steady-state allocs = %d allocations in 20 runs, want 0", allocsCap)
	}
	t.Logf("steady-state allocs in 20 runs: NextMatchWithText=%d NextCaptureWithText=%d (400 matches / 800 captures, nodes_entered=%d)",
		allocsMatch, allocsCap, cur.Counters().NodesEntered)
}

// TestQueryCursorMatchLimitDeadStateNoHang guards against an infinite loop in
// advance when captureNode marks a state dead after a sibling split (C/query.c:4394-4398).
func TestQueryCursorMatchLimitDeadStateNoHang(t *testing.T) {
	b, err := loadQueryLangBundle("json")
	if err != nil {
		t.Fatal(err)
	}
	src := []byte(`[1, 2, 3, 4, 5, 6, 7, 8]`)
	tree, reader, err := parseCcoreTree(b, src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())

	q, compErr := query.Compile(b.qLang, `(array (number) @a (number) @b)`)
	if compErr != nil {
		t.Fatal(compErr)
	}

	cur := query.NewCursor()
	cur.SetMatchLimit(3)
	cur.Exec(q, reader, root)
	matches := 0
	for {
		if _, ok := cur.NextMatch(); !ok {
			break
		}
		matches++
	}
	if !cur.DidExceedMatchLimit() {
		t.Fatalf("DidExceedMatchLimit() = false, want true")
	}
	if matches != 10 {
		t.Fatalf("NextMatch count = %d, want 10 (pinned C 0.27.1)", matches)
	}

	cur2 := query.NewCursor()
	cur2.SetMatchLimit(3)
	cur2.Exec(q, reader, root)
	captures := 0
	for {
		if _, _, ok := cur2.NextCapture(); !ok {
			break
		}
		captures++
	}
	if !cur2.DidExceedMatchLimit() {
		t.Fatalf("NextCapture DidExceedMatchLimit() = false, want true")
	}
	if captures != 4 {
		t.Fatalf("NextCapture count = %d, want 4 (pinned C 0.27.1)", captures)
	}
}

// TestQueryEngineDerivedNonTerminalAliasHaskell verifies that when a shipped
// grammar blob omits NonTerminalAliasMap (and PublicSymbolMap), pattern
// analysis derives non-terminal alias targets from AliasSequences + the parse
// table so aliased non-terminals (e.g. Haskell's _qualifying_module -> module)
// participate in subgraph analysis and do not emit duplicate L4 captures.
func TestQueryEngineDerivedNonTerminalAliasHaskell(t *testing.T) {
	b, err := loadQueryLangBundle("haskell")
	if err != nil {
		t.Fatal(err)
	}
	src := []byte(grammars.ParseSmokeSample("haskell"))
	tree, reader, err := parseCcoreTree(b, src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := reader.RootNode(tree.Root())

	for _, pat := range []string{`(module (module_id)+ @run)`, `(module (module_id)* @run)`} {
		q, compErr := query.Compile(b.qLang, pat)
		if compErr != nil {
			t.Fatalf("%s: compile: %v", pat, compErr)
		}
		wantL2 := []string{
			"accept",
			"pattern 0 rooted local",
			"s0 contains_captures",
			"s1 contains_captures",
			"s2 -",
			"s3 root_guaranteed parent_guaranteed",
		}
		if d, ok := query.FirstDifference(query.LayerAnalysis, wantL2, q.AnalysisRecords()); ok {
			t.Fatalf("%s: L2 diff: %s", pat, d)
		}

		cur := query.NewCursor()
		cur.Exec(q, reader, root)
		matches := 0
		for {
			if _, ok := cur.NextMatch(); !ok {
				break
			}
			matches++
		}
		cur.Exec(q, reader, root)
		captures := 0
		for {
			if _, _, ok := cur.NextCapture(); !ok {
				break
			}
			captures++
		}
		if matches != 3 || captures != 3 {
			t.Fatalf("%s: got matches=%d captures=%d, want 3 and 3", pat, matches, captures)
		}
	}
}

// TestPublicQueryRoutingOverCcore verifies the public Query, QueryCursor, and
// Highlighter APIs when backed by ccore trees: parent chain identity on
// materialized captures, non-root Exec, all Go predicates/directives, limits,
// work budget, DisablePattern/DisableCapture, and Highlighter zero-view reuse.
func TestPublicQueryRoutingOverCcore(t *testing.T) {
	goEntry := grammars.DetectLanguageByName("go")
	if goEntry == nil {
		t.Fatal("go grammar missing")
	}
	goLang := goEntry.Language()
	goSrc := []byte(`package main

// doc 1
// doc 2
func ExportedFn(alpha int, beta string) int {
	x := 1
	y := 2
	return x + y
}

func internalFn() {}
`)
	goTree, err := gotreesitter.NewParser(goLang).Parse(goSrc)
	if err != nil {
		t.Fatalf("parse go: %v", err)
	}
	defer goTree.Release()

	t.Run("parent_chain_and_subnode_exec", func(t *testing.T) {
		q, err := gotreesitter.NewQuery(`(function_declaration name: (identifier) @fn)`, goLang)
		if err != nil {
			t.Fatal(err)
		}
		matches := q.Execute(goTree)
		if len(matches) != 2 {
			t.Fatalf("matches = %d, want 2", len(matches))
		}
		for i, want := range []string{"ExportedFn", "internalFn"} {
			n := matches[i].Captures[0].Node
			if n == nil || n.Text(goSrc) != want {
				t.Fatalf("match[%d] = %v, want %q", i, n, want)
			}
			p := n.Parent()
			if p == nil || p.Type(goLang) != "function_declaration" {
				t.Fatalf("match[%d].Parent = %v, want function_declaration", i, p)
			}
			if p.Parent() != goTree.RootNode() {
				t.Fatalf("match[%d].Parent.Parent != root", i)
			}
		}

		// Execute starting at a non-root node.
		fnDecl := matches[0].Captures[0].Node.Parent()
		idQ, err := gotreesitter.NewQuery(`(identifier) @id`, goLang)
		if err != nil {
			t.Fatal(err)
		}
		subCur := idQ.Exec(fnDecl, goLang, goSrc)
		var ids []string
		for {
			m, ok := subCur.NextMatch()
			if !ok {
				break
			}
			ids = append(ids, m.Captures[0].Node.Text(goSrc))
		}
		wantIDs := []string{"ExportedFn", "alpha", "beta", "x", "y", "x", "y"}
		if len(ids) != len(wantIDs) {
			t.Fatalf("subnode ids = %v, want %v", ids, wantIDs)
		}
		for i := range wantIDs {
			if ids[i] != wantIDs[i] {
				t.Fatalf("subnode ids[%d] = %q, want %q", i, ids[i], wantIDs[i])
			}
		}
	})

	t.Run("go_extended_predicates_and_directives", func(t *testing.T) {
		// #is-exported? + #has-ancestor? + #strip! + #offset! + #set! + DisableCapture
		q, err := gotreesitter.NewQuery(`
(function_declaration
  name: (identifier) @_name @fn
  (#is-exported? @_name)
  (#has-ancestor? @fn source_file)
  (#strip! @fn "^Exported")
  (#set! role "api"))
`, goLang)
		if err != nil {
			t.Fatal(err)
		}
		q.DisableCapture("_name")
		matches := q.Execute(goTree)
		if len(matches) != 1 {
			t.Fatalf("matches = %d, want 1", len(matches))
		}
		if len(matches[0].Captures) != 1 || matches[0].Captures[0].Name != "fn" {
			t.Fatalf("captures = %+v, want single @fn (with @_name disabled after predicate)", matches[0].Captures)
		}
		if got := matches[0].Captures[0].Text(goSrc); got != "Fn" {
			t.Fatalf("stripped text = %q, want %q", got, "Fn")
		}
		if vals := matches[0].SetValues(q, "role"); len(vals) != 1 || vals[0] != "api" {
			t.Fatalf("SetValues(role) = %v, want [api]", vals)
		}

		// #offset! + #count? + #not-has-parent?
		q2, err := gotreesitter.NewQuery(`
(source_file (comment)+ @c
  (#count? @c == 2))
(identifier) @ident
  (#not-has-parent? @ident function_declaration)
  (#offset! @ident 0 1 0 0)
`, goLang)
		if err != nil {
			t.Fatal(err)
		}
		m2 := q2.Execute(goTree)
		countMatches := 0
		for _, m := range m2 {
			if m.PatternIndex == 0 {
				countMatches++
			} else if len(m.Captures) > 0 && m.Captures[0].Node.Text(goSrc) == "alpha" {
				if got := m.Captures[0].Text(goSrc); got != "lpha" {
					t.Fatalf("#offset! text = %q, want %q", got, "lpha")
				}
			}
		}
		if countMatches != 1 {
			t.Fatalf("#count? matches = %d, want 1", countMatches)
		}
	})

	t.Run("limits_ranges_and_work_budget", func(t *testing.T) {
		jsonEntry := grammars.DetectLanguageByName("json")
		jsonLang := jsonEntry.Language()
		jsonSrc := []byte(`[1, 2, 3, 4, 5, 6, 7, 8, 9, 10]`)
		jsonTree, err := gotreesitter.NewParser(jsonLang).Parse(jsonSrc)
		if err != nil {
			t.Fatal(err)
		}
		defer jsonTree.Release()

		q, err := gotreesitter.NewQuery(`(number) @n`, jsonLang)
		if err != nil {
			t.Fatal(err)
		}

		// SetMatchLimit caps returned matches and sets DidExceedMatchLimit.
		cur := q.Exec(jsonTree.RootNode(), jsonLang, jsonSrc)
		cur.SetMatchLimit(3)
		got := 0
		for {
			if _, ok := cur.NextMatch(); !ok {
				break
			}
			got++
		}
		if got != 3 || !cur.DidExceedMatchLimit() {
			t.Fatalf("SetMatchLimit(3): got=%d exceeded=%v, want 3 and true", got, cur.DidExceedMatchLimit())
		}

		// SetMatchWorkBudget halts cleanly and sets DidExceedMatchLimit.
		curB := q.Exec(jsonTree.RootNode(), jsonLang, jsonSrc)
		curB.SetMatchWorkBudget(5)
		gotB := 0
		for {
			if _, ok := curB.NextMatch(); !ok {
				break
			}
			gotB++
		}
		if !curB.DidExceedMatchLimit() || gotB >= 10 {
			t.Fatalf("SetMatchWorkBudget(5): got=%d exceeded=%v, want <10 and true", gotB, curB.DidExceedMatchLimit())
		}

		// DisablePattern suppresses pattern 0 cleanly even after core compilation.
		q2, err := gotreesitter.NewQuery("(number) @n\n(array) @a", jsonLang)
		if err != nil {
			t.Fatal(err)
		}
		if len(q2.Execute(jsonTree)) != 11 {
			t.Fatalf("before DisablePattern: got %d, want 11", len(q2.Execute(jsonTree)))
		}
		q2.DisablePattern(0)
		after := q2.Execute(jsonTree)
		if len(after) != 1 || after[0].PatternIndex != 1 {
			t.Fatalf("after DisablePattern(0): got %+v, want single pattern 1 match", after)
		}
	})

	t.Run("highlighter_matches_ranges", func(t *testing.T) {
		hl, err := gotreesitter.NewHighlighter(goLang, goEntry.HighlightQuery)
		if err != nil {
			t.Fatal(err)
		}
		ranges := hl.Highlight(goSrc)
		if len(ranges) == 0 {
			t.Fatal("Highlighter.Highlight returned 0 ranges on Go source")
		}
		// Ensure sorted, non-overlapping ranges.
		for i := 1; i < len(ranges); i++ {
			if ranges[i].StartByte < ranges[i-1].EndByte {
				t.Fatalf("overlapping highlight ranges: %+v then %+v", ranges[i-1], ranges[i])
			}
		}
	})
}

func TestFsharpHighlightQueryCoreUnescapeAndAnchoredRepeat(t *testing.T) {
	var fsharpEntry grammars.LangEntry
	found := false
	for _, e := range grammars.AllLanguages() {
		if e.Name == "fsharp" {
			fsharpEntry = e
			found = true
			break
		}
	}
	if !found {
		t.Fatal("fsharp not found in grammars.AllLanguages()")
	}
	lang := fsharpEntry.Language()

	// The full F# highlight query uses "?" and ":?>" anonymous tokens, which
	// grammar blobs store as `\?` and `:\?>`. internal/query must compile it
	// directly without falling back to the legacy matcher.
	ql := queryLanguageFromGo(lang, buildTablesFromGoLang(lang))
	if _, err := query.CompileWithOptions(ql, fsharpEntry.HighlightQuery, query.CompileOptions{AllowImpossiblePatterns: true}); err != nil {
		t.Fatalf("internal/query rejected fsharp highlights query: %v", err)
	}

	// Pattern 65: ((long_identifier (identifier)+ @variable.member . (identifier)))
	// Must capture BOTH System and Runtime in open System.Runtime.CompilerServices.
	src := []byte("open System.Runtime.CompilerServices\n")
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	defer tree.Release()

	q, err := gotreesitter.NewQuery(fsharpEntry.HighlightQuery, lang)
	if err != nil {
		t.Fatalf("NewQuery failed: %v", err)
	}
	var members []string
	for _, m := range q.Execute(tree) {
		for _, c := range m.Captures {
			if c.Name == "variable.member" {
				members = append(members, c.Node.Text(src))
			}
		}
	}
	if len(members) != 2 || members[0] != "System" || members[1] != "Runtime" {
		t.Fatalf("variable.member captures = %v, want [System Runtime]", members)
	}
}
