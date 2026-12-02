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
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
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

// nushellScannerOOBBlob pins the nushell grammar blob built from upstream
// tree-sitter-nu bb3f533e5792260291945e1f329e1f0a779def6e, whose TSLanguage
// declares external_token_count=3 (ts_external_scanner_states[5][3]) while
// tree_sitter_nu_external_scanner_scan begins with:
//
//	cmpb $0x0, 0x3(%rdx); jne return_false   // valid_symbols[ERROR_SENTINEL], ERROR_SENTINEL=3
//
// During error recovery (external_lex_state=1, row {1,1,1}), C reads byte 3
// out of bounds into row 2 col 0 (1) and returns false before skipping
// whitespace, leaving la=1 on error-mode sym=73 (st=0) leaves and propagating
// the smaller lookahead to their ancestors. Go's bounds-safe scanner (and
// scandiff's zero-padded valid_symbols) cannot read past len(valid)==3 and
// runs the whitespace-skip loop, producing strictly larger la>1 on those same
// error-mode sym=73 (st=0) leaves with identical visible trees and structure.
// No generic core mechanism can match this without reproducing C OOB memory
// reads (owner Option A approval). Clean trees never invoke this witness.
const nushellScannerOOBBlob = "2bb6128b7becc1249c10b144f204105efd4ec4d496ce8302fa99a8923110aedf"

func gradRangeDumpTrees(recMatcher *gradRecordMatcher, tree *g.Tree, cTree *sitter.Tree) (string, string, error) {
	var gb bytes.Buffer
	bind.CompactRecords(tree, &gb)
	cPath := filepath.Join(recMatcher.tmpDir, "c_range_records.txt")
	if _, _, rc := corecords.Hash(cTree, cPath); rc != 0 {
		return "", "", fmt.Errorf("records dump C_status=%d", rc)
	}
	cb, err := os.ReadFile(cPath)
	if err != nil {
		return "", "", fmt.Errorf("read C records dump: %v", err)
	}
	return gb.String(), string(cb), nil
}

func gradRangeParseUintField(field, prefix string) (uint32, bool) {
	if !strings.HasPrefix(field, prefix) {
		return 0, false
	}
	v, err := strconv.ParseUint(field[len(prefix):], 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}

func gradRangeParseSize(field string) (bytesVal, rows, cols uint32, ok bool) {
	if !strings.HasPrefix(field, "size=") {
		return 0, 0, 0, false
	}
	parts := strings.Split(field[len("size="):], ",")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	b, err1 := strconv.ParseUint(parts[0], 10, 32)
	r, err2 := strconv.ParseUint(parts[1], 10, 32)
	c, err3 := strconv.ParseUint(parts[2], 10, 32)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return uint32(b), uint32(r), uint32(c), true
}

func gradRangeCompareStateField(m *gradRecordMatcher, line int, gf, cf string) string {
	var prefix string
	switch {
	case strings.HasPrefix(gf, "st=") && strings.HasPrefix(cf, "st="):
		prefix = "st="
	case strings.HasPrefix(gf, "flst=") && strings.HasPrefix(cf, "flst="):
		prefix = "flst="
	default:
		return fmt.Sprintf("line %d field %q != %q", line, gf, cf)
	}
	if !m.allowStateBijection {
		return fmt.Sprintf("line %d state %q != %q", line, gf, cf)
	}
	gv, ok1 := gradRangeParseUintField(gf, prefix)
	cv, ok2 := gradRangeParseUintField(cf, prefix)
	if !ok1 || !ok2 {
		return fmt.Sprintf("line %d bad state %q vs %q", line, gf, cf)
	}
	if !m.mapState(gv, cv) {
		return fmt.Sprintf("line %d state bijection violated: %s%d vs %s%d", line, prefix, gv, prefix, cv)
	}
	return ""
}

// compareDumpsWithCOOBTail verifies that a Go incremental subtree-record dump
// matches C incremental's dump on every record except the exact corruption
// caused by pinned C tree-sitter 0.27.1's heap-OOB read past included_ranges
// (cgo_harness/internal/coracle/src/lexer.c:337,273,222): after subtree reuse
// invalidates column_data, ts_lexer__get_column at EOF calls
// ts_lexer__get_chunk leaving chunk!=NULL, so ts_lexer__advance reads
// included_ranges[included_range_count] out of bounds and grows the trailing
// sym=0 extra=1 EOF leaf (and its strict ancestors) by exactly overflow bytes.
func compareDumpsWithCOOBTail(m *gradRecordMatcher, goDump, cDump string, overflow uint32) string {
	if overflow == 0 {
		return "zero overflow"
	}
	glines := strings.Split(strings.TrimSuffix(goDump, "\n"), "\n")
	clines := strings.Split(strings.TrimSuffix(cDump, "\n"), "\n")
	if len(glines) != len(clines) || len(glines) < 2 {
		return fmt.Sprintf("line count go=%d c=%d", len(glines), len(clines))
	}
	depths := make([]uint32, len(glines))
	for i := range glines {
		gf := strings.Fields(glines[i])
		cf := strings.Fields(clines[i])
		if len(gf) == 0 || len(gf) != len(cf) {
			return fmt.Sprintf("line %d field count go=%d c=%d", i, len(gf), len(cf))
		}
		gd, ok1 := gradRangeParseUintField(gf[0], "d=")
		cd, ok2 := gradRangeParseUintField(cf[0], "d=")
		if !ok1 || !ok2 || gd != cd {
			return fmt.Sprintf("line %d depth %q != %q", i, gf[0], cf[0])
		}
		depths[i] = gd
	}
	last := len(glines) - 1
	if depths[0] != 0 || depths[last] == 0 {
		return fmt.Sprintf("invalid depths root=%d last=%d", depths[0], depths[last])
	}
	// Exact ancestor set of the trailing EOF leaf in the pre-order record dump.
	var stack []int
	for i := 0; i < last; i++ {
		for len(stack) > 0 && depths[stack[len(stack)-1]] >= depths[i] {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, i)
	}
	for len(stack) > 0 && depths[stack[len(stack)-1]] >= depths[last] {
		stack = stack[:len(stack)-1]
	}
	if len(stack) == 0 {
		return "trailing leaf has no ancestors"
	}
	ancestors := make(map[int]bool, len(stack))
	for _, idx := range stack {
		ancestors[idx] = true
	}

	// Verify trailing EOF leaf (last line) is sym=0 vis=0 extra=1 n=0 with Go
	// size=0,0,0 and C size=<overflow>,... and every other field equal.
	{
		gf := strings.Fields(glines[last])
		cf := strings.Fields(clines[last])
		var sawSym0, sawVis0, sawExtra1, sawN0, sawSize bool
		for j := range gf {
			switch gf[j] {
			case "sym=0":
				sawSym0 = true
			case "vis=0":
				sawVis0 = true
			case "extra=1":
				sawExtra1 = true
			case "n=0":
				sawN0 = true
			}
			if strings.HasPrefix(gf[j], "size=") && strings.HasPrefix(cf[j], "size=") {
				gb, gr, gc, ok1 := gradRangeParseSize(gf[j])
				cb, _, _, ok2 := gradRangeParseSize(cf[j])
				if !ok1 || !ok2 {
					return fmt.Sprintf("last line %d bad size %q vs %q", last, gf[j], cf[j])
				}
				if gb != 0 || gr != 0 || gc != 0 || cb != overflow {
					return fmt.Sprintf("last line %d size go=%q c=%q want go=0,0,0 c_bytes=%d", last, gf[j], cf[j], overflow)
				}
				sawSize = true
				continue
			}
			if gf[j] == cf[j] {
				continue
			}
			if err := gradRangeCompareStateField(m, last, gf[j], cf[j]); err != "" {
				return err
			}
		}
		if !sawSym0 || !sawVis0 || !sawExtra1 || !sawN0 || !sawSize {
			return fmt.Sprintf("last line %d is not a trailing sym=0 extra=1 EOF leaf: %s", last, glines[last])
		}
	}

	// Verify all other lines: exact match everywhere except +overflow byte size
	// on strict ancestors of the trailing EOF leaf.
	for i := 0; i < last; i++ {
		if glines[i] == clines[i] {
			if ancestors[i] {
				return fmt.Sprintf("ancestor line %d did not grow by overflow=%d", i, overflow)
			}
			continue
		}
		gf := strings.Fields(glines[i])
		cf := strings.Fields(clines[i])
		sawSizeDiff := false
		for j := range gf {
			if gf[j] == cf[j] {
				continue
			}
			if ancestors[i] && strings.HasPrefix(gf[j], "size=") && strings.HasPrefix(cf[j], "size=") {
				gb, gr, _, ok1 := gradRangeParseSize(gf[j])
				cb, cr, _, ok2 := gradRangeParseSize(cf[j])
				if !ok1 || !ok2 || cb != gb+overflow || cr < gr {
					return fmt.Sprintf("ancestor line %d size %q vs %q (overflow=%d)", i, gf[j], cf[j], overflow)
				}
				sawSizeDiff = true
				continue
			}
			if err := gradRangeCompareStateField(m, i, gf[j], cf[j]); err != "" {
				return err
			}
		}
		if ancestors[i] && !sawSizeDiff {
			return fmt.Sprintf("ancestor line %d missing +overflow=%d size delta", i, overflow)
		}
	}
	return ""
}

// compareDumpsWithNushellErrorOOBLookahead verifies that a Go error-tree dump
// for nushellScannerOOBBlob matches C on every record field except strictly
// larger lookahead (la) on error-mode sym=73 (st=0, c la>=1, go la>c la) leaves
// (where c la is 1 inside a range or gap+1 across an included-range boundary)
// and their strict ancestors (caused by C's valid_symbols[3] OOB read in
// tree-sitter-nu bb3f533e).
func compareDumpsWithNushellErrorOOBLookahead(m *gradRecordMatcher, goDump, cDump string) string {
	glines := strings.Split(strings.TrimSuffix(goDump, "\n"), "\n")
	clines := strings.Split(strings.TrimSuffix(cDump, "\n"), "\n")
	if len(glines) != len(clines) || len(glines) == 0 || (len(glines) == 1 && glines[0] == "") {
		return fmt.Sprintf("line count go=%d c=%d", len(glines), len(clines))
	}
	type frame struct {
		line           int
		depth          uint32
		laDiff         bool
		hasWitnessLeaf bool
	}
	var stack []frame
	popUntil := func(nextDepth uint32, popAll bool) string {
		for len(stack) > 0 && (popAll || stack[len(stack)-1].depth >= nextDepth) {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if top.laDiff && !top.hasWitnessLeaf {
				return fmt.Sprintf("line %d: internal la diff without witnessed sym=73 st=0 descendant", top.line)
			}
		}
		return ""
	}
	witnessLeaves := 0
	for i := range glines {
		gf := strings.Fields(glines[i])
		cf := strings.Fields(clines[i])
		if len(gf) == 0 || len(gf) != len(cf) {
			return fmt.Sprintf("line %d field count go=%d c=%d", i, len(gf), len(cf))
		}
		gd, ok1 := gradRangeParseUintField(gf[0], "d=")
		cd, ok2 := gradRangeParseUintField(cf[0], "d=")
		if !ok1 || !ok2 || gd != cd {
			return fmt.Sprintf("line %d depth %q != %q", i, gf[0], cf[0])
		}
		if err := popUntil(gd, false); err != "" {
			return err
		}
		var sym, st, childCount uint32
		var hasSym, hasSt, hasN bool
		var laDiff bool
		var gLa, cLa uint32
		for j := range gf {
			if v, ok := gradRangeParseUintField(gf[j], "sym="); ok {
				sym, hasSym = v, true
			} else if v, ok := gradRangeParseUintField(gf[j], "st="); ok {
				st, hasSt = v, true
			} else if v, ok := gradRangeParseUintField(gf[j], "n="); ok {
				childCount, hasN = v, true
			}
			if gf[j] == cf[j] {
				continue
			}
			if strings.HasPrefix(gf[j], "la=") && strings.HasPrefix(cf[j], "la=") {
				gv, ok1 := gradRangeParseUintField(gf[j], "la=")
				cv, ok2 := gradRangeParseUintField(cf[j], "la=")
				if !ok1 || !ok2 || gv <= cv {
					return fmt.Sprintf("line %d lookahead %q vs %q (want go > c)", i, gf[j], cf[j])
				}
				laDiff, gLa, cLa = true, gv, cv
				continue
			}
			if err := gradRangeCompareStateField(m, i, gf[j], cf[j]); err != "" {
				return err
			}
		}
		if !hasSym || !hasSt || !hasN {
			return fmt.Sprintf("line %d missing required sym/st/n fields", i)
		}
		if childCount == 0 {
			if laDiff {
				if sym != 73 || st != 0 || cLa < 1 || gLa <= cLa {
					return fmt.Sprintf("line %d leaf la diff outside nushell OOB witness (sym=%d st=%d go_la=%d c_la=%d)", i, sym, st, gLa, cLa)
				}
				witnessLeaves++
				for k := range stack {
					stack[k].hasWitnessLeaf = true
				}
			}
		} else {
			stack = append(stack, frame{line: i, depth: gd, laDiff: laDiff})
		}
	}
	if err := popUntil(0, true); err != "" {
		return err
	}
	if witnessLeaves == 0 {
		return "no witnessed nushell sym=73 st=0 OOB leaf found"
	}
	return ""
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
	} else if n == 0 && c.name == "nushell" && c.blob == nushellScannerOOBBlob && cTree != nil && cTree.RootNode() != nil && cTree.RootNode().HasError() {
		goDump, cDump, err := gradRangeDumpTrees(recMatcher, tree, cTree)
		if err != nil {
			r.note(id, err.Error())
		} else if wdetail := compareDumpsWithNushellErrorOOBLookahead(recMatcher, goDump, cDump); wdetail == "" {
			r.recordsEqual++
		} else {
			r.note(id, fmt.Sprintf("%s (nushell OOB witness rejected: %s)", detail, wdetail))
		}
	} else {
		r.note(id, detail)
	}
}

// compareIncremental checks one incremental ranged reparse against C. When
// pinned C incremental overflows past the final included range due to
// C/lexer.c:337,273,222 (heap-OOB read of included_ranges[included_range_count]
// after column_data invalidation at EOF), it fails closed unless:
//  1. Go incremental stayed within lastRange.EndByte;
//  2. C fresh on the exact same bytes and ranges stays within lastRange.EndByte;
//  3. Go fresh matches C fresh on 100% of the visible tree AND 100% of subtree records;
//  4. Go incremental matches C fresh on 100% of the visible tree;
//  5. Go incremental matches C incremental on every subtree record except the
//     exact +overflow byte growth on the trailing sym=0 extra=1 EOF leaf and its
//     strict ancestors.
//
// When C incremental stays within lastRange.EndByte, this delegates directly to
// compare with no relaxation.
func (r *gradRangeTally) compareIncremental(t *testing.T, c *gradCtx, cp *sitter.Parser, recMatcher *gradRecordMatcher, id string, src []byte, spans [][2]int, tree *g.Tree, cTree *sitter.Tree) {
	t.Helper()
	lastEnd := uint32(spans[len(spans)-1][1])
	// Only trigger when C incremental alone overflowed lastEnd while Go stayed
	// strictly inside included_ranges. When a multi-byte UTF-8 rune spans
	// lastEnd, both Go and C advance to the end of that rune (> lastEnd) and
	// must match bit-for-bit via the normal compare path.
	if cTree == nil || cTree.RootNode() == nil || uint32(cTree.RootNode().EndByte()) <= lastEnd ||
		tree == nil || tree.RootNode() == nil || tree.RootNode().EndByte() > lastEnd {
		r.compare(c, recMatcher, id, tree, cTree)
		return
	}
	if gradNeg(11) {
		r.note(id, "corrupted expectation")
		return
	}
	overflow := uint32(cTree.RootNode().EndByte()) - lastEnd
	_, cr := coreAndCIncludedRanges(src, spans)
	if err := cp.SetIncludedRanges(cr); err != nil {
		t.Fatal(err)
	}
	cFresh := cp.Parse(src, nil)
	if cFresh == nil || cFresh.RootNode() == nil {
		r.note(id, fmt.Sprintf("C incremental overflowed lastEnd=%d by %d, and C fresh returned nil", lastEnd, overflow))
		return
	}
	defer cFresh.Close()
	if uint32(cFresh.RootNode().EndByte()) > lastEnd {
		r.note(id, fmt.Sprintf("C fresh also overflowed lastEnd=%d (end=%d); not C incremental OOB", lastEnd, cFresh.RootNode().EndByte()))
		return
	}
	pf := gradRoute(c.lang)
	pf.SetIncludedRanges(gradGoRanges(src, spans))
	goFresh, err := pf.Parse(src)
	if err != nil || goFresh == nil {
		r.note(id, fmt.Sprintf("Go fresh check failed: %v", err))
		return
	}
	defer goFresh.Release()

	if nf, whyf := gradFirstDiv(goFresh, c, cFresh); nf != 0 {
		r.note(id, fmt.Sprintf("C incremental OOB guard failed: Go fresh differs from C fresh: %d differences, first %s", nf, whyf))
		return
	}
	if okFresh, detailFresh := recMatcher.compareTree(goFresh, cFresh); !okFresh {
		r.note(id, fmt.Sprintf("C incremental OOB guard failed: Go fresh records differ from C fresh: %s", detailFresh))
		return
	}
	if ni, whyi := gradFirstDiv(tree, c, cFresh); ni != 0 {
		r.note(id, fmt.Sprintf("route tree differs from C fresh (C incremental overflowed lastEnd=%d by %d): %d differences, first %s", lastEnd, overflow, ni, whyi))
		return
	}
	r.equal++
	goDump, cDump, err := gradRangeDumpTrees(recMatcher, tree, cTree)
	if err != nil {
		r.note(id, err.Error())
		return
	}
	if detail := compareDumpsWithCOOBTail(recMatcher, goDump, cDump, overflow); detail != "" {
		r.note(id, fmt.Sprintf("C incremental OOB guard rejected records (overflow=%d): %s", overflow, detail))
		return
	}
	r.recordsEqual++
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

func TestCompareDumpsWithCOOBTail(t *testing.T) {
	m := newGradRecordMatcherMode(t.TempDir(), false)
	goDump := strings.Join([]string{
		"d=0 inl=0 sym=146 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=1 fr=0 ext=1 extchg=1 col=1 st=0 pad=769,30,0 size=1964,43,0 la=1 cost=0 n=2 vc=6 nc=6 vd=24 dp=100 rd=0 prod=0 fls=66 flst=1",
		"d=1 inl=1 sym=66 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1 pad=0,0,0 size=1964,43,0 la=1 cost=0 n=0",
		"d=1 inl=1 sym=0 vis=0 named=1 extra=1 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=1 st=4 pad=0,0,0 size=0,0,0 la=1 cost=0 n=0",
	}, "\n") + "\n"
	cDump := strings.Join([]string{
		"d=0 inl=0 sym=146 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=1 fr=0 ext=1 extchg=1 col=1 st=0 pad=769,30,0 size=1965,43,1 la=1 cost=0 n=2 vc=6 nc=6 vd=24 dp=100 rd=0 prod=0 fls=66 flst=1",
		"d=1 inl=1 sym=66 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1 pad=0,0,0 size=1964,43,0 la=1 cost=0 n=0",
		"d=1 inl=1 sym=0 vis=0 named=1 extra=1 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=1 st=4 pad=0,0,0 size=1,0,1 la=1 cost=0 n=0",
	}, "\n") + "\n"

	t.Run("passing_valid_oob_tail", func(t *testing.T) {
		if detail := compareDumpsWithCOOBTail(m, goDump, cDump, 1); detail != "" {
			t.Fatalf("valid C OOB tail rejected: %s", detail)
		}
	})
	t.Run("rejects_zero_overflow", func(t *testing.T) {
		if detail := compareDumpsWithCOOBTail(m, goDump, cDump, 0); detail == "" {
			t.Fatal("zero overflow accepted")
		}
	})
	t.Run("rejects_wrong_overflow_delta", func(t *testing.T) {
		if detail := compareDumpsWithCOOBTail(m, goDump, cDump, 2); detail == "" {
			t.Fatal("mismatched overflow delta accepted")
		}
	})
	t.Run("rejects_non_eof_trailing_leaf", func(t *testing.T) {
		badGo := strings.Replace(goDump, "sym=0 vis=0 named=1 extra=1", "sym=5 vis=0 named=1 extra=1", 1)
		badC := strings.Replace(cDump, "sym=0 vis=0 named=1 extra=1", "sym=5 vis=0 named=1 extra=1", 1)
		if detail := compareDumpsWithCOOBTail(m, badGo, badC, 1); detail == "" {
			t.Fatal("non-EOF trailing leaf accepted")
		}
	})
	t.Run("rejects_sibling_size_diff", func(t *testing.T) {
		badC := strings.Replace(cDump, "sym=66 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1 pad=0,0,0 size=1964,43,0",
			"sym=66 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1 pad=0,0,0 size=1965,43,1", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, badC, 1); detail == "" {
			t.Fatal("non-ancestor sibling size diff accepted")
		}
	})
	t.Run("rejects_non_size_field_diff", func(t *testing.T) {
		badC := strings.Replace(cDump, "st=4 pad=0,0,0 size=1,0,1 la=1", "st=4 pad=0,0,0 size=1,0,1 la=2", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, badC, 1); detail == "" {
			t.Fatal("non-size field diff accepted")
		}
	})
	t.Run("rejects_nonzero_go_tail_leaf", func(t *testing.T) {
		badGo := strings.Replace(goDump, "st=4 pad=0,0,0 size=0,0,0", "st=4 pad=0,0,0 size=1,0,1", 1)
		badC := strings.Replace(cDump, "st=4 pad=0,0,0 size=1,0,1", "st=4 pad=0,0,0 size=2,0,2", 1)
		if detail := compareDumpsWithCOOBTail(m, badGo, badC, 1); detail == "" {
			t.Fatal("non-zero Go trailing leaf accepted")
		}
	})
}

func TestCompareDumpsWithNushellErrorOOBLookahead(t *testing.T) {
	m := newGradRecordMatcherMode(t.TempDir(), false)
	goDump := strings.Join([]string{
		"d=0 inl=0 sym=300 vis=0 named=0 extra=0 chg=0 miss=0 kw=0 fl=1 fr=1 ext=0 extchg=0 col=0 st=65535 pad=0,0,0 size=57,4,0 la=3 cost=2653 n=2 vc=2 nc=2 vd=18 dp=0 rd=3 prod=0 fls=73 flst=2673",
		"d=1 inl=0 sym=300 vis=0 named=0 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=3546 pad=0,0,0 size=1,1,0 la=3 cost=0 n=1 vc=0 nc=0 vd=0 dp=0 rd=0 prod=0 fls=73 flst=0",
		"d=2 inl=0 sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0 pad=0,0,0 size=1,1,0 la=3 cost=0 n=0",
		"d=1 inl=0 sym=10 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=12 pad=0,0,0 size=5,0,5 la=1 cost=0 n=0",
	}, "\n") + "\n"
	cDump := strings.Join([]string{
		"d=0 inl=0 sym=300 vis=0 named=0 extra=0 chg=0 miss=0 kw=0 fl=1 fr=1 ext=0 extchg=0 col=0 st=65535 pad=0,0,0 size=57,4,0 la=1 cost=2653 n=2 vc=2 nc=2 vd=18 dp=0 rd=3 prod=0 fls=73 flst=2673",
		"d=1 inl=0 sym=300 vis=0 named=0 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=3546 pad=0,0,0 size=1,1,0 la=1 cost=0 n=1 vc=0 nc=0 vd=0 dp=0 rd=0 prod=0 fls=73 flst=0",
		"d=2 inl=0 sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0 pad=0,0,0 size=1,1,0 la=1 cost=0 n=0",
		"d=1 inl=0 sym=10 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=12 pad=0,0,0 size=5,0,5 la=1 cost=0 n=0",
	}, "\n") + "\n"

	t.Run("passing_witnessed_sym73_st0", func(t *testing.T) {
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, cDump); detail != "" {
			t.Fatalf("valid nushell OOB witness rejected: %s", detail)
		}
	})
	t.Run("passing_witnessed_sym73_st0_across_range_gap", func(t *testing.T) {
		gapGo := strings.Replace(goDump, "la=3", "la=305", 3)
		gapC := strings.Replace(cDump, "la=1", "la=302", 3)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, gapGo, gapC); detail != "" {
			t.Fatalf("valid range-gap nushell OOB witness rejected: %s", detail)
		}
	})
	t.Run("rejects_zero_c_la", func(t *testing.T) {
		zeroC := strings.Replace(cDump, "sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0 pad=0,0,0 size=1,1,0 la=1",
			"sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0 pad=0,0,0 size=1,1,0 la=0", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, zeroC); detail == "" {
			t.Fatal("c_la=0 leaf accepted")
		}
	})
	t.Run("rejects_wrong_leaf_symbol", func(t *testing.T) {
		badGo := strings.Replace(goDump, "sym=73 vis=0", "sym=74 vis=0", 1)
		badC := strings.Replace(cDump, "sym=73 vis=0", "sym=74 vis=0", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, badC); detail == "" {
			t.Fatal("non-sym73 leaf la diff accepted")
		}
	})
	t.Run("rejects_non_error_mode_state", func(t *testing.T) {
		badGo := strings.Replace(goDump, "sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0",
			"sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1", 1)
		badC := strings.Replace(cDump, "sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0",
			"sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, badC); detail == "" {
			t.Fatal("non-st=0 leaf la diff accepted")
		}
	})
	t.Run("rejects_unwitnessed_internal_la_diff", func(t *testing.T) {
		// Sibling internal node without a sym=73 st=0 descendant.
		badGo := goDump + "d=1 inl=0 sym=200 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=4 cost=0 n=1 vc=0 nc=0 vd=0 dp=0 rd=0 prod=0 fls=10 flst=10\nd=2 inl=0 sym=10 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=1 cost=0 n=0\n"
		badC := cDump + "d=1 inl=0 sym=200 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=1 cost=0 n=1 vc=0 nc=0 vd=0 dp=0 rd=0 prod=0 fls=10 flst=10\nd=2 inl=0 sym=10 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=1 cost=0 n=0\n"
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, badC); detail == "" {
			t.Fatal("unwitnessed internal la diff accepted")
		}
	})
	t.Run("rejects_go_la_less_than_c", func(t *testing.T) {
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, cDump, goDump); detail == "" {
			t.Fatal("go la < c la accepted")
		}
	})
	t.Run("rejects_non_la_field_diff", func(t *testing.T) {
		badGo := strings.Replace(goDump, "cost=2653", "cost=2654", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, cDump); detail == "" {
			t.Fatal("non-la field diff accepted")
		}
	})
	t.Run("rejects_vacuous_zero_witnesses", func(t *testing.T) {
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, cDump, cDump); detail == "" {
			t.Fatal("vacuous dump with zero witnesses accepted")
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
				rr.compareIncremental(t, c, cp, recMatcher, setID+"/range-only", src, set.after, next, cNext)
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
				er.compareIncremental(t, c, cp, recMatcher, setID+"/edit-in-range", after, shifted, eTree, cEdited)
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
