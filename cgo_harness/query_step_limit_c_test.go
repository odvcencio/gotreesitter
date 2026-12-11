//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func qslCapturesC(t *testing.T, q *sitter.Query, tree *sitter.Tree, src []byte) []string {
	t.Helper()
	cursor := sitter.NewQueryCursor()
	defer cursor.Close()
	names := q.CaptureNames()
	var out []string
	matches := cursor.Matches(q, tree.RootNode(), src)
	for {
		m := matches.Next()
		if m == nil {
			break
		}
		if len(m.Captures) == 0 {
			out = append(out, fmt.Sprintf("p%d <none>", m.PatternIndex))
			continue
		}
		for _, c := range m.Captures {
			out = append(out, fmt.Sprintf("p%d %s [%d-%d]", m.PatternIndex, names[c.Index], c.Node.StartByte(), c.Node.EndByte()))
		}
	}
	return out
}

func qslCapturesGo(t *testing.T, q *gotreesitter.Query, tree *gotreesitter.Tree) []string {
	t.Helper()
	var out []string
	for _, m := range q.Execute(tree) {
		if len(m.Captures) == 0 {
			out = append(out, fmt.Sprintf("p%d <none>", m.PatternIndex))
			continue
		}
		for _, c := range m.Captures {
			out = append(out, fmt.Sprintf("p%d %s [%d-%d]", m.PatternIndex, c.Name, c.Node.StartByte(), c.Node.EndByte()))
		}
	}
	return out
}

func qslTrunc(err error) string {
	s := fmt.Sprintf("%v", err)
	if s == "<nil>" {
		return "<nil>"
	}
	if len(s) > 200 {
		s = s[:200] + "...(truncated)"
	}
	return s
}

func qslPatternCounts(s []string) string {
	counts := map[int]int{}
	for _, v := range s {
		var pi int
		if _, err := fmt.Sscanf(v, "p%d ", &pi); err == nil {
			counts[pi]++
		}
	}
	hist := map[int]int{}
	var bad []int
	for pi, n := range counts {
		hist[n]++
		if n != 1 {
			bad = append(bad, pi)
		}
	}
	sort.Ints(bad)
	shown := bad
	if len(shown) > 8 {
		shown = shown[:8]
	}
	return fmt.Sprintf("patterns=%d hist=%v badFirst=%v badTotal=%d", len(counts), hist, shown, len(bad))
}

func qslHead(s []string) []string {
	if len(s) > 3 {
		return s[:3]
	}
	return s
}

func qslTail(s []string) []string {
	if len(s) > 3 {
		return s[len(s)-3:]
	}
	return s
}

func qslSetup(t *testing.T) (*gotreesitter.Language, *sitter.Language, []byte, *sitter.Tree, *gotreesitter.Tree) {
	t.Helper()
	goLang := grammars.GoLanguage()
	cLang, err := COracleLanguage("go")
	if err != nil {
		t.Fatal(err)
	}
	// Has identifier (x, y), type_identifier (int) and int_literal (42)
	// nodes for the distinct-pattern cases below.
	src := []byte("package p\nvar x int\nvar y = 42\n")
	cParser := sitter.NewParser()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	cTree := cParser.Parse(src, nil)
	if cTree == nil {
		t.Fatal("C returned no tree")
	}
	goTree, err := gotreesitter.NewParser(goLang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	return goLang, cLang, src, cTree, goTree
}

func qslCompare(t *testing.T, name, query string) bool {
	t.Helper()
	goLang, cLang, src, cTree, goTree := qslSetup(t)
	defer cTree.Close()
	defer goTree.Release()

	cQuery, cErr := sitter.NewQuery(cLang, query)
	goQuery, goErr := gotreesitter.NewQuery(query, goLang)
	t.Logf("%s: C compile err=%s Go compile err=%s", name, qslTrunc(cErr), qslTrunc(goErr))
	if (cErr == nil) != (goErr == nil) {
		t.Logf("%s: compile disagreement C err=%s Go err=%s", name, qslTrunc(cErr), qslTrunc(goErr))
		return false
	}
	if cErr != nil {
		// Both reject: agreement on rejection (messages may differ in
		// wording/offset; logged above).
		return true
	}
	defer cQuery.Close()
	if goQuery.PatternCount() != int(cQuery.PatternCount()) {
		t.Logf("%s: pattern count Go=%d C=%d", name, goQuery.PatternCount(), cQuery.PatternCount())
		return false
	}
	want := qslCapturesC(t, cQuery, cTree, src)
	got := qslCapturesGo(t, goQuery, goTree)
	t.Logf("%s: captures C=%d Go=%d firstC=%v firstGo=%v lastC=%v lastGo=%v", name, len(want), len(got), qslHead(want), qslHead(got), qslTail(want), qslTail(got))
	t.Logf("%s: pattern counts C %s Go %s", name, qslPatternCounts(want), qslPatternCounts(got))
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		if want[i] != got[i] {
			t.Logf("%s: first capture mismatch at %d: C=%q Go=%q", name, i, want[i], got[i])
			return false
		}
	}
	return true
}

// Queries whose total step count exceeds 65535. C's query.c stores
// step_index/pattern_index/alternative_index in uint16_t fields
// (PatternEntry query.c:161-162, QueryStep :110, QueryState :211-212,
// TSQueryMatch.pattern_index in api.h) with no overflow check, while
// array sizes, pattern slices (QueryPattern.steps offset/length),
// pattern_map search indexes and the compile locals
// pattern_index/start_step_index are uint32_t. Go's internal/query
// now keeps the same widths: stored fields wrap modulo 65536 exactly
// as C's do, while locals that C declares uint32_t stay wide, so a
// late pattern's captures are still attached to its own (unreachable)
// step during lowering/compile. Case A is homogeneous, so a wrapped
// PatternEntry.step_index still looks up an identical identifier
// step and C returns one capture per pattern by accident. Cases B
// and C are not interchangeable under the wrap: a late pattern's
// entry points at an early step with a different symbol (B) or a
// different capture name (C), so C and Go only agree if every stored
// width and every wide local matches C's.
func TestQueryStepLimitLockedC(t *testing.T) {
	// Case A: 33000 patterns, 2 steps each (identifier step + DONE) =
	// 66000 steps (>65535). C and Go must return the same captures:
	// one per pattern, in pattern order.
	var many strings.Builder
	for i := 0; i < 33000; i++ {
		many.WriteString("(identifier) @a\n")
	}
	agree := qslCompare(t, "many-patterns-33000", many.String())
	if !agree {
		t.Fatalf("Go captures disagree with C for >65535 steps (33000 patterns, 66000 steps); see logs above")
	}

	// Case B: 33000 patterns cycling (period 3) over three distinct
	// symbols, each with its own capture name. Pattern i and the step
	// its wrapped step_index points at (i-32768, for i >= 32768) are
	// in different phases, since 32768 mod 3 = 2, so the wrap is
	// observable in both the symbol a late entry resolves to and the
	// capture name it produces. C and Go must still agree exactly.
	cycle := []string{"(identifier) @a\n", "(int_literal) @b\n", "(type_identifier) @c\n"}
	var alternating strings.Builder
	for i := 0; i < 33000; i++ {
		alternating.WriteString(cycle[i%len(cycle)])
	}
	agree = qslCompare(t, "alternating-symbols-33000", alternating.String())
	if !agree {
		t.Fatalf("Go captures disagree with C for alternating symbols >65535 steps (33000 patterns, 66000 steps); see logs above")
	}

	// Case C: 33000 (identifier) patterns whose capture names cycle
	// @c0/@c1/@c2. Every step has the same symbol, so pattern-map
	// search is unaffected, but a late pattern (>= 32768) executes
	// the wrapped early step and therefore reports that step's
	// capture name, not its own. (Patterns stay below 65536 here, so
	// pattern_index itself does not wrap; step_index does.)
	var cycling strings.Builder
	for i := 0; i < 33000; i++ {
		fmt.Fprintf(&cycling, "(identifier) @c%d\n", i%3)
	}
	agree = qslCompare(t, "cycling-captures-33000", cycling.String())
	if !agree {
		t.Fatalf("Go captures disagree with C for cycling capture names >65535 steps (33000 patterns, 66000 steps); see logs above")
	}

	// An exploratory single-pattern query: one pattern with 66000 sequential
	// (identifier) steps under (source_file ...). C rejects it as an
	// impossible pattern at the first identifier step (1:14) because
	// source_file has no identifier children, while the public Go API
	// accepts impossible patterns unless strict validation is requested
	// (see NewQueryWithOptions). That divergence is about impossibility,
	// not the step limit, so it is not asserted here.
}
