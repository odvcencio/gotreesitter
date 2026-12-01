//go:build cgo && treesitter_c_parity

package cgoharness

// Item 11 of the graduation gate: included ranges against pinned C.
//
// The Ranges bit of a certificate (certified.Ranges) lets the core serve a parse
// that has included ranges. No shipped certificate grants it, so every ranged
// parse of a certified grammar runs on the present engine. This item is what a
// grant would have to pass. It runs only for a grammar whose certificate carries
// the bit, or under --report --census, which certifies the grammar for the item
// with the bit added.
//
// For each range set below the test compares, with pinned C:
//
//	a. the fresh parse with ranges: the public tree and every subtree record;
//	b. a range-only reparse (the ranges change, the bytes do not) of that tree:
//	   the public tree and every subtree record;
//	c. a reparse after an edit inside the first range, with the ranges moved by
//	   the edit: the public tree and every subtree record.
//
// It also requires that the core serves each of these (counters), because a set
// that declines proves nothing about the core.
//
// The sets, from the committed sample of n bytes (offsets rounded up to the next
// line start unless the name says otherwise):
//
//	injection_two_ranges   [n/4, n/2) and [5n/8, 7n/8): both start at a positive offset
//	single_interior        [n/4, 3n/4)
//	prefix                 [0, n/2)
//	suffix_to_eof          [n/2, n)
//	three_ranges           three ranges with gaps
//	contiguous_two_ranges  [0, n/2) and [n/2, n): together the whole text
//	gap_of_blanks          two ranges around a run of blank bytes
//	mid_line_boundaries    raw offsets [n/5, 2n/5) and [3n/5, 4n/5), inside lines
//
// A scan provider (the table-v1 token source of c, cpp and java) is not used:
// the item measures the core's own lexer. A grammar whose ranges are reached
// through a token-source factory needs its own set of cases before it can claim
// the bit.

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type gradRangeSet struct {
	name          string
	before, after [][2]int
}

// gradRangeSets builds the sets for a source. A set is left out when the source
// is too short for it to have non-empty, ordered ranges.
func gradRangeSets(src []byte) []gradRangeSet {
	n := len(src)
	align := func(off int) int {
		for i := off; i < n; i++ {
			if src[i] == '\n' {
				return i + 1
			}
		}
		return n
	}
	valid := func(spans [][2]int) bool {
		prev := 0
		for _, s := range spans {
			if s[0] < prev || s[0] >= s[1] || s[1] > n {
				return false
			}
			prev = s[1]
		}
		return len(spans) > 0
	}
	grow := func(spans [][2]int) [][2]int {
		out := append([][2]int(nil), spans...)
		last := len(out) - 1
		if end := out[last][1] + 32; end <= n {
			out[last][1] = end
			return out
		}
		// No room to grow by 32 at the end of the text: grow to EOF if possible,
		// otherwise trim the last range by at least one byte so after != before.
		if out[last][1] < n {
			out[last][1] = n
			return out
		}
		width := out[last][1] - out[last][0]
		if width > 1 {
			trim := width / 4
			if trim < 1 {
				trim = 1
			}
			out[last][1] -= trim
			return out
		}
		if len(out) > 1 {
			return out[:last]
		}
		return out
	}
	var out []gradRangeSet
	add := func(name string, spans [][2]int) {
		if valid(spans) {
			after := grow(spans)
			if valid(after) && !slices.Equal(spans, after) {
				out = append(out, gradRangeSet{name: name, before: spans, after: after})
			}
		}
	}
	add("injection_two_ranges", [][2]int{{align(n / 4), align(n / 2)}, {align(5 * n / 8), align(7 * n / 8)}})
	add("single_interior", [][2]int{{align(n / 4), align(3 * n / 4)}})
	add("prefix", [][2]int{{0, align(n / 2)}})
	add("suffix_to_eof", [][2]int{{align(n / 2), n}})
	add("three_ranges", [][2]int{{align(n / 8), align(2 * n / 8)}, {align(3 * n / 8), align(4 * n / 8)}, {align(5 * n / 8), align(6 * n / 8)}})
	// Two ranges that cover the whole text between them: the tree is the
	// document's, so it is clean when the sample is.
	add("contiguous_two_ranges", [][2]int{{0, align(n / 2)}, {align(n / 2), n}})
	// Two ranges around a gap of blanks: the omitted bytes are whitespace only.
	if i := gradBlankRun(src); i > 0 {
		add("gap_of_blanks", [][2]int{{0, i}, {i + gradBlankLen(src, i), n}})
	}
	add("mid_line_boundaries", [][2]int{{n / 5, 2 * n / 5}, {3 * n / 5, 4 * n / 5}})
	return out
}

// gradBlankRun returns the offset of the first run of at least two blank bytes
// (space, tab or newline) after a quarter of the source, or 0.
func gradBlankRun(src []byte) int {
	blank := func(b byte) bool { return b == ' ' || b == '\t' || b == '\n' }
	for i := len(src) / 4; i+1 < len(src); i++ {
		if blank(src[i]) && blank(src[i+1]) && (i == 0 || !blank(src[i-1])) {
			return i
		}
	}
	return 0
}

func gradBlankLen(src []byte, at int) int {
	n := 0
	for at+n < len(src) && (src[at+n] == ' ' || src[at+n] == '\t' || src[at+n] == '\n') {
		n++
	}
	return n
}

func gradGoRanges(src []byte, spans [][2]int) []g.Range {
	core, _ := coreAndCIncludedRanges(src, spans)
	out := make([]g.Range, len(core))
	for i, r := range core {
		out[i] = g.Range{StartByte: r.StartByte, EndByte: r.EndByte,
			StartPoint: g.Point{Row: r.StartRow, Column: r.StartCol}, EndPoint: g.Point{Row: r.EndRow, Column: r.EndCol}}
	}
	return out
}

// gradShift moves the spans after an insert of one byte at at (the end of the first span).
func gradShift(spans [][2]int, at int) [][2]int {
	out := make([][2]int, len(spans))
	for i, s := range spans {
		if s[0] >= at {
			s[0]++
		}
		if s[1] >= at {
			s[1]++
		}
		out[i] = s
	}
	return out
}

type gradRangeTally struct {
	steps, served, incr, equal, recordsEqual int
	declined                                 int
	first                                    string
}

func (r *gradRangeTally) note(id, what string) {
	if r.first == "" {
		r.first = id + ": " + what
	}
}

// compare checks one route tree against C's: public tree and subtree records.
func (r *gradRangeTally) compare(c *gradCtx, recMatcher *gradRecordMatcher, id string, tree *g.Tree, cTree *sitter.Tree) {
	n, why := gradFirstDiv(tree, c, cTree)
	if gradNeg(11) {
		n, why = n+1, "corrupted expectation"
	}
	if n == 0 {
		r.equal++
	} else {
		r.note(id, fmt.Sprintf("route tree differs from C: %d differences, first %s", n, why))
	}
	if ok, detail := recMatcher.compareTree(tree, cTree); ok && !gradNeg(11) {
		r.recordsEqual++
	} else if gradNeg(11) {
		r.note(id, "records: corrupted expectation")
	} else {
		r.note(id, detail)
	}
}

// gradRouteMoves names the decline and fallback counters that moved since before.
func gradRouteMoves(beforeDecl, beforeFall map[string]int64) string {
	var parts []string
	d, _, _ := bind.RouteCounters()
	for k, v := range d {
		if v > beforeDecl[k] {
			parts = append(parts, "decline "+k)
		}
	}
	for k, v := range bind.IncrFallbacks() {
		if v > beforeFall[k] {
			parts = append(parts, "fresh because "+k)
		}
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "no counter named a reason"
	}
	return strings.Join(parts, ", ")
}

func gradSnapshot() (map[string]int64, map[string]int64) {
	d, _, _ := bind.RouteCounters()
	return gradCopyMap(d), gradCopyMap(bind.IncrFallbacks())
}

// gradRangeVerdict computes the item 11 verdict from the accumulated tallies.
// Gating: the fresh phase of every set (clean and error, across every tested
// source), and both reparse phases of every clean set. At least one clean set
// must have been reparsed incrementally by the core.
func gradRangeVerdict(used int, tallies *[3][2]gradRangeTally) (status, first string) {
	status = "pass"
	gate := []*gradRangeTally{&tallies[0][0], &tallies[0][1], &tallies[1][0], &tallies[2][0]}
	for _, r := range gate {
		if r.served != r.steps || r.equal != r.served || r.recordsEqual != r.served {
			status = "fail"
		}
		if first == "" {
			first = r.first
		}
	}
	cleanIncr := tallies[1][0].incr + tallies[2][0].incr
	switch {
	case used == 0:
		return "na", "no range set produced a C tree"
	case status != "fail" && cleanIncr == 0:
		return "na", "no clean range set was reparsed incrementally by the core"
	}
	return status, first
}

func TestGradRangeSetsGrowDistinct(t *testing.T) {
	cases := []struct {
		name string
		src  []byte
		min  int
	}{
		{"corn_18B", []byte("{\n    foo = \"a\"\n}\n"), 4},
		{"short_single_line", []byte("package p;\n"), 2},
		{"three_short_lines", []byte("a\nb\nc\n"), 2},
		{"tiny_two_bytes", []byte("ab"), 1},
		{"one_byte_no_distinct_after", []byte("x"), 0},
	}
	for _, tc := range cases {
		sets := gradRangeSets(tc.src)
		if len(sets) < tc.min {
			t.Errorf("%s: got %d range sets, want at least %d", tc.name, len(sets), tc.min)
		}
		for _, set := range sets {
			if slices.Equal(set.before, set.after) {
				t.Errorf("%s/%s: after %v equals before %v (would trigger zero-alloc no-op)", tc.name, set.name, set.after, set.before)
			}
		}
	}
}

func TestGradRangeVerdict(t *testing.T) {
	okTally := func(steps, incr int) gradRangeTally {
		return gradRangeTally{steps: steps, served: steps, incr: incr, equal: steps, recordsEqual: steps}
	}
	t.Run("passing_sample_and_clean_source", func(t *testing.T) {
		var tallies [3][2]gradRangeTally
		tallies[0][0] = okTally(2, 0)
		tallies[0][1] = okTally(8, 0)
		tallies[1][0] = okTally(1, 1)
		tallies[2][0] = okTally(2, 2)
		if status, first := gradRangeVerdict(16, &tallies); status != "pass" || first != "" {
			t.Fatalf("got (%q, %q), want (pass, \"\")", status, first)
		}
	})
	t.Run("sample_error_failure_not_masked_by_clean_source", func(t *testing.T) {
		var tallies [3][2]gradRangeTally
		tallies[0][0] = okTally(2, 0)
		tallies[0][1] = gradRangeTally{steps: 8, served: 8, equal: 8, recordsEqual: 7, first: "three_ranges: records differ"}
		tallies[1][0] = okTally(1, 1)
		tallies[2][0] = okTally(2, 2)
		if status, first := gradRangeVerdict(16, &tallies); status != "fail" || first != "three_ranges: records differ" {
			t.Fatalf("got (%q, %q), want (fail, three_ranges: records differ)", status, first)
		}
	})
	t.Run("clean_source_reparse_failure_fails_gate", func(t *testing.T) {
		var tallies [3][2]gradRangeTally
		tallies[0][0] = okTally(2, 0)
		tallies[0][1] = okTally(8, 0)
		tallies[2][0] = gradRangeTally{steps: 2, served: 2, incr: 2, equal: 1, recordsEqual: 1, first: "clean:prefix/edit-in-range: tree differs"}
		if status, first := gradRangeVerdict(16, &tallies); status != "fail" || first != "clean:prefix/edit-in-range: tree differs" {
			t.Fatalf("got (%q, %q), want (fail, clean:prefix/edit-in-range: tree differs)", status, first)
		}
	})
	t.Run("no_clean_incremental_is_na", func(t *testing.T) {
		var tallies [3][2]gradRangeTally
		tallies[0][1] = okTally(8, 0)
		if status, _ := gradRangeVerdict(8, &tallies); status != "na" {
			t.Fatalf("got %q, want na", status)
		}
	})
}

func TestGraduationRanges(t *testing.T) {
	c := gradLoad(t)
	base, f0, i0 := bind.RouteCounters()
	base = gradCopyMap(base)
	if gradCensus() {
		// The census certifies the grammar for this item with the Ranges bit
		// added. A certificate that already carries it needs no help.
		restore, err := bindtest.CertifyForTests(certified.Fresh|certified.Recover|certified.Scan|certified.Incr|certified.Ranges,
			[]string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer restore()
	} else {
		sha, _ := c.lang.GrammarBlobSHA256()
		if certified.Blobs[sha].Modes&certified.Ranges == 0 {
			gradResult(11, "na", "sets=0", "the certificate does not grant Ranges; run with --report --census to measure")
			return
		}
	}
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(c.cLang); err != nil {
		t.Fatal(err)
	}
	// tallies[phase][kind]: phases are the fresh parse, the range-only reparse and
	// the reparse after an edit; kind 0 is a step whose C trees (old and result) have
	// no error, kind 1 a step where either has one. A reparse of an error tree is a fresh parse on
	// the core today (the error-edit limit), so the incremental phases of kind 1 are
	// reported and do not gate; the fresh phase gates both kinds.
	var tallies [3][2]gradRangeTally
	recMatcher := newGradRecordMatcher(t, c)
	used := 0
	moved := func(f0, i0 int64) (fresh, incr int64) {
		_, f1, i1 := bind.RouteCounters()
		return f1 - f0, i1 - i0
	}
	runSource := func(src []byte, prefix string) {
		sets := gradRangeSets(src)
		setC := func(spans [][2]int) {
			t.Helper()
			_, cr := coreAndCIncludedRanges(src, spans)
			if err := cp.SetIncludedRanges(cr); err != nil {
				t.Fatal(err)
			}
		}
		for _, set := range sets {
			setID := prefix + set.name
			setC(set.before)
			cOld := cp.Parse(src, nil)
			if cOld == nil || cOld.RootNode() == nil {
				continue // C produced no tree for this set: it compares nothing
			}
			used++
			kind := 0
			if cOld.RootNode().HasError() {
				kind = 1
			}
			// a. The fresh parse with ranges.
			p := gradRoute(c.lang)
			p.SetIncludedRanges(gradGoRanges(src, set.before))
			_, fa, ia := bind.RouteCounters()
			tree, err := p.Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("%s: parse: %v", setID, err)
			}
			fr := &tallies[0][kind]
			fr.steps++
			if df, _ := moved(fa, ia); df != 1 {
				fr.declined++
				fr.note(setID, "fresh parse with ranges was not served by the core")
				tree.Release()
				cOld.Close()
				continue
			}
			fr.served++
			fr.compare(c, recMatcher, setID, tree, cOld)

			// b. Range-only reparse: same bytes, new ranges.
			setC(set.after)
			cNext := cp.Parse(src, cOld)
			if cNext == nil {
				t.Fatalf("%s: C returned no range-only reparse", setID)
			}
			p.SetIncludedRanges(gradGoRanges(src, set.after))
			_, fa, ia = bind.RouteCounters()
			dBefore, fBefore := gradSnapshot()
			next, err := p.ParseIncremental(src, tree)
			if err != nil || next == nil {
				t.Fatalf("%s: range-only reparse: %v", setID, err)
			}
			rkind := kind
			if cNext.RootNode().HasError() {
				rkind = 1 // the result has an error: C reused, the route reparses fresh (result_has_error)
			}
			rr := &tallies[1][rkind]
			rr.steps++
			if df, di := moved(fa, ia); df+di != 1 {
				rr.declined++
				rr.note(setID, "range-only reparse was not served by the core: "+gradRouteMoves(dBefore, fBefore))
			} else {
				rr.served++
				rr.incr += int(di)
				rr.compare(c, recMatcher, setID+"/range-only", next, cNext)
			}
			next.Release()
			if tree != next {
				tree.Release()
			}
			cNext.Close()
			cOld.Close()

			// c. An edit inside the first range, ranges moved with the bytes.
			at := set.before[0][1] - 1
			if at < set.before[0][0] || at >= len(src) {
				continue
			}
			edit := g.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at), NewEndByte: uint32(at + 1),
				StartPoint: gradPoint(src, at), OldEndPoint: gradPoint(src, at)}
			after := append(append(append([]byte(nil), src[:at]...), ' '), src[at:]...)
			edit.NewEndPoint = gradPoint(after, at+1)
			shifted := gradShift(set.before, at)
			setC(set.before)
			cBase := cp.Parse(src, nil)
			if cBase == nil {
				continue
			}
			p2 := gradRoute(c.lang)
			p2.SetIncludedRanges(gradGoRanges(src, set.before))
			old, err := p2.Parse(src)
			if err != nil || old == nil {
				t.Fatalf("%s: edit session base: %v", setID, err)
			}
			cBase.Edit(gradSitterEdit(edit))
			_, mc := coreAndCIncludedRanges(after, shifted)
			if err := cp.SetIncludedRanges(mc); err != nil {
				t.Fatal(err)
			}
			cEdited := cp.Parse(after, cBase)
			old.Edit(edit)
			p2.SetIncludedRanges(gradGoRanges(after, shifted))
			_, fa, ia = bind.RouteCounters()
			dBefore, fBefore = gradSnapshot()
			eTree, err := p2.ParseIncremental(after, old)
			if err != nil || eTree == nil || cEdited == nil {
				t.Fatalf("%s: edit in range: %v", setID, err)
			}
			ekind := kind
			if cEdited.RootNode().HasError() {
				ekind = 1
			}
			er := &tallies[2][ekind]
			er.steps++
			if df, di := moved(fa, ia); df+di != 1 {
				er.declined++
				er.note(setID, "reparse after an edit in range was not served by the core: "+gradRouteMoves(dBefore, fBefore))
			} else {
				er.served++
				er.incr += int(di)
				er.compare(c, recMatcher, setID+"/edit-in-range", eTree, cEdited)
			}
			eTree.Release()
			if old != eTree {
				old.Release()
			}
			cEdited.Close()
			cBase.Close()
		}
	}

	sample, _ := gradSample(t, c.name)
	runSource(sample, "")
	cleanSourceName := ""
	// When the committed sample has parse errors in every range set (0 clean
	// incremental steps), keep all of its error-phase checks intact and also
	// run the 8 range sets on the grammar's clean graduation source so clean
	// incremental range-edit parity is genuinely proved against pinned C.
	if tallies[1][0].incr+tallies[2][0].incr == 0 {
		if cleanSrc, cleanKind := gradCleanSource(t, c, 4<<10); len(cleanSrc) > 0 {
			cleanSourceName = cleanKind
			runSource(cleanSrc, "clean:")
		}
	}

	status, first := gradRangeVerdict(used, &tallies)
	nums := []string{fmt.Sprintf("sets=%d", used)}
	if cleanSourceName != "" {
		nums = append(nums, "clean_source="+cleanSourceName)
	}
	phases := []string{"fresh", "range_only", "edit_in_range"}
	kinds := []string{"clean", "error"}
	for i, ph := range phases {
		for k, kd := range kinds {
			r := tallies[i][k]
			nums = append(nums, fmt.Sprintf("%s_%s_steps=%d %s_%s_served=%d %s_%s_incremental=%d %s_%s_tree_equals_c=%d %s_%s_records_equal_c=%d",
				ph, kd, r.steps, ph, kd, r.served, ph, kd, r.incr, ph, kd, r.equal, ph, kd, r.recordsEqual))
		}
	}
	gradResult(11, status, strings.Join(nums, " "), first)
	gradPrintDecl(11, base, f0, i0)
}
