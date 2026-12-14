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

// gradRangeGeometryNames is the complete included-range matrix every sample
// source must supply. gradRangeSets, the coverage matrix and the verdict all
// refer to this one list.
var gradRangeGeometryNames = []string{
	"injection_two_ranges",
	"single_interior",
	"prefix",
	"suffix_to_eof",
	"three_ranges",
	"contiguous_two_ranges",
	"gap_of_blanks",
	"mid_line_boundaries",
}

// gradRangeSets builds the sets for a source. The preferred cuts are
// line-aligned (rounded up to the next line start). When alignment collapses
// a set (valid(spans) fails, or grow cannot make a distinct after), a
// deterministic raw-offset alternate cut from the same source is tried, so a
// short sample such as the 18-byte Corn input still supplies every geometry.
// three_ranges additionally requires strictly positive gaps between successive
// spans; when alignment collapses a gap the alternate cuts are tried, and if
// they too lack gaps the geometry is omitted rather than credited contiguous.
// A geometry whose preferred and alternate cuts are both infeasible is left
// out; the coverage matrix then reports it as missing instead of the verdict
// silently passing on the remaining sets.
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
	// gapped reports whether successive spans are separated by a strictly
	// positive gap (next start > previous end). Contiguous spans have no gap.
	gapped := func(spans [][2]int) bool {
		for i := 1; i < len(spans); i++ {
			if spans[i][0] <= spans[i-1][1] {
				return false
			}
		}
		return len(spans) > 1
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
	add := func(name string, preferred, alternate [][2]int, requireGaps bool) {
		// Per-geometry predicate: single_interior must be interior on both
		// spans (0 < start and end < n). Without it a line-aligned cut that
		// reaches EOF duplicates suffix_to_eof and earns a second credit.
		interior := func(spans [][2]int) bool {
			return len(spans) == 1 && 0 < spans[0][0] && spans[0][1] < n
		}
		for _, spans := range [][][2]int{preferred, alternate} {
			if spans == nil || !valid(spans) || (requireGaps && !gapped(spans)) {
				continue
			}
			if name == "single_interior" && !interior(spans) {
				continue
			}
			after := grow(spans)
			if name == "single_interior" && !interior(after) {
				// Grow pushed the end to EOF: trim the span instead so the
				// after span stays interior while remaining distinct.
				trimmed := append([][2]int(nil), spans...)
				if width := trimmed[0][1] - trimmed[0][0]; width > 1 {
					trim := width / 4
					if trim < 1 {
						trim = 1
					}
					trimmed[0][1] -= trim
					after = trimmed
				}
			}
			if valid(after) && !slices.Equal(spans, after) && (!requireGaps || len(after) < 2 || gapped(after)) {
				if name == "single_interior" && !interior(after) {
					continue
				}
				duplicate := false
				for _, prev := range out {
					if slices.Equal(prev.before, spans) && slices.Equal(prev.after, after) {
						duplicate = true
						break
					}
				}
				if duplicate {
					continue
				}
				out = append(out, gradRangeSet{name: name, before: spans, after: after})
				return
			}
		}
	}
	injStart := n / 4
	if injStart < 1 {
		injStart = 1
	}
	gapAlternate := func() [][2]int {
		blank := func(b byte) bool { return b == ' ' || b == '\t' || b == '\n' }
		for i := 0; i < n; i++ {
			if !blank(src[i]) {
				continue
			}
			j := i
			for j < n && blank(src[j]) {
				j++
			}
			if i > 0 && j < n {
				return [][2]int{{0, i}, {j, n}}
			}
			i = j - 1
		}
		return nil
	}
	add("injection_two_ranges",
		[][2]int{{align(n / 4), align(n / 2)}, {align(5 * n / 8), align(7 * n / 8)}},
		[][2]int{{injStart, n / 2}, {5 * n / 8, 7 * n / 8}}, false)
	add("single_interior",
		[][2]int{{align(n / 4), align(3 * n / 4)}},
		[][2]int{{n / 4, 3 * n / 4}}, false)
	add("prefix",
		[][2]int{{0, align(n / 2)}},
		[][2]int{{0, n / 2}}, false)
	add("suffix_to_eof",
		[][2]int{{align(n / 2), n}},
		[][2]int{{n / 2, n}}, false)
	add("three_ranges",
		[][2]int{{align(n / 8), align(2 * n / 8)}, {align(3 * n / 8), align(4 * n / 8)}, {align(5 * n / 8), align(6 * n / 8)}},
		[][2]int{{n / 8, 2 * n / 8}, {3 * n / 8, 4 * n / 8}, {5 * n / 8, 6 * n / 8}}, true)
	// Two ranges that cover the whole text between them: the tree is the
	// document's, so it is clean when the sample is.
	add("contiguous_two_ranges",
		[][2]int{{0, align(n / 2)}, {align(n / 2), n}},
		[][2]int{{0, n / 2}, {n / 2, n}}, false)
	// Two ranges around a gap of blanks: the omitted bytes are whitespace only.
	var gapPreferred [][2]int
	if i := gradBlankRun(src); i > 0 {
		gapPreferred = [][2]int{{0, i}, {i + gradBlankLen(src, i), n}}
	}
	add("gap_of_blanks", gapPreferred, gapAlternate(), false)
	add("mid_line_boundaries",
		[][2]int{{n / 5, 2 * n / 5}, {3 * n / 5, 4 * n / 5}},
		[][2]int{{n / 5, 2 * n / 5}, {3 * n / 5, 4 * n / 5}}, false)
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

// gradShift moves the spans after an insert of one byte at at. The caller
// inserts at the end-1 of the first span, so the first span is the edited
// range: it owns the insertion at its start (and anywhere inside it), so its
// start stays fixed and its end grows by one, keeping [at,at+1) inside it.
// This is the harness's explicit new included-range selection, not C's
// ts_range_edit (C/get_changed_ranges.c:106, applied by C/tree.c:97-102),
// which shifts a range starting at the insertion point past the inserted
// byte; the harness supplies new ranges to both parsers afterward.
// Subsequent ranges shift by their original coordinates.
func gradShift(spans [][2]int, at int) [][2]int {
	out := make([][2]int, len(spans))
	for i, s := range spans {
		switch {
		case i == 0 && s[0] <= at && at <= s[1]:
			s[1]++
		case s[0] >= at:
			s[0]++
			s[1]++
		case i == 0 && s[1] >= at:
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

// gradRangeLength is a tree-sitter Length (bytes, rows, byte columns).
type gradRangeLength struct {
	bytes, rows, cols uint32
}

// gradRangeTailLength returns the length of the source bytes after the last
// included range. That trailing source is the only permitted COOB growth:
// the C lexer advances over the chunk bytes past the final range
// (C/lexer.c:208-219 increments the row and resets the column at LF, and
// otherwise advances the column by the lookahead size in bytes).
func gradRangeTailLength(src []byte, spans [][2]int) (gradRangeLength, bool) {
	if len(spans) == 0 {
		return gradRangeLength{}, false
	}
	prev := 0
	for _, sp := range spans {
		if sp[0] < prev || sp[0] >= sp[1] || sp[1] > len(src) {
			return gradRangeLength{}, false
		}
		prev = sp[1]
	}
	tail := src[spans[len(spans)-1][1]:]
	var out gradRangeLength
	out.bytes = uint32(len(tail))
	lastLF := -1
	for i, b := range tail {
		if b == '\n' {
			out.rows++
			lastLF = i
		}
	}
	if lastLF >= 0 {
		out.cols = uint32(len(tail) - lastLF - 1)
	} else {
		out.cols = uint32(len(tail))
	}
	return out, true
}

// gradRangeAddLength applies tree-sitter length addition
// (C/point.h:14): a nonzero row count in t replaces the column, otherwise
// the columns add.
func gradRangeAddLength(g, t gradRangeLength) gradRangeLength {
	if t.rows > 0 {
		return gradRangeLength{bytes: g.bytes + t.bytes, rows: g.rows + t.rows, cols: t.cols}
	}
	return gradRangeLength{bytes: g.bytes + t.bytes, rows: g.rows, cols: g.cols + t.cols}
}

// gradNushellMaxLookaheadDelta bounds the lookahead increase the bounds-safe
// Nushell scanner can produce. The pinned C scanner returns false at once
// on the out-of-bounds valid_symbols[3] read (see nushellScannerOOBBlob
// above); the Go port (grammars/runtime/nushell_scanner.go:159) instead
// runs its whitespace-skip loop for RAW_STRING_BEGIN, advancing over the
// visible whitespace run (cIsSpace bytes) starting at the scanner position.
// The increase is therefore at most the longest visible whitespace run in
// the included ranges, measured in absolute bytes so a run crossing a
// range gap includes the gap (C/lexer.c:208-219).
func gradNushellMaxLookaheadDelta(src []byte, spans [][2]int) (uint32, bool) {
	if len(spans) == 0 {
		return 0, false
	}
	prev := 0
	for _, sp := range spans {
		if sp[0] < prev || sp[0] >= sp[1] || sp[1] > len(src) {
			return 0, false
		}
		prev = sp[1]
	}
	isSpace := func(b byte) bool { return b == ' ' || (b >= '\t' && b <= '\r') }
	var maxDelta uint32
	runStart := -1
	for _, sp := range spans {
		for pos := sp[0]; pos < sp[1]; pos++ {
			if isSpace(src[pos]) {
				if runStart < 0 {
					runStart = pos
				}
				continue
			}
			if runStart >= 0 {
				if d := uint32(pos - runStart); d > maxDelta {
					maxDelta = d
				}
				runStart = -1
			}
		}
	}
	if runStart >= 0 {
		if d := uint32(spans[len(spans)-1][1] - runStart); d > maxDelta {
			maxDelta = d
		}
	}
	return maxDelta, true
}

// compareDumpsWithCOOBTail verifies that a Go incremental subtree-record dump
// matches C incremental's dump on every record except the exact corruption
// caused by pinned C tree-sitter 0.27.1's heap-OOB read past included_ranges
// (cgo_harness/internal/coracle/src/lexer.c:337,273,222): after subtree reuse
// invalidates column_data, ts_lexer__get_column at EOF calls
// ts_lexer__get_chunk leaving chunk!=NULL, so ts_lexer__advance reads
// included_ranges[included_range_count] out of bounds and grows the trailing
// sym=0 extra=1 EOF leaf (and its strict ancestors) by exactly overflow bytes.
func compareDumpsWithCOOBTail(m *gradRecordMatcher, goDump, cDump string, overflow uint32, src []byte, spans [][2]int) string {
	if overflow == 0 {
		return "zero overflow"
	}
	tail, okTail := gradRangeTailLength(src, spans)
	if !okTail {
		return "COOB tail: no valid source/range geometry after the last included range"
	}
	if tail.bytes != overflow {
		return fmt.Sprintf("COOB tail: overflow=%d does not equal permitted trailing length %d bytes after last included range", overflow, tail.bytes)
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
				cb, cr, cc, ok2 := gradRangeParseSize(cf[j])
				if !ok1 || !ok2 {
					return fmt.Sprintf("last line %d bad size %q vs %q", last, gf[j], cf[j])
				}
				if gb != 0 || gr != 0 || gc != 0 || cb != tail.bytes || cr != tail.rows || cc != tail.cols {
					return fmt.Sprintf("last line %d size go=%q c=%q want go=0,0,0 c=%d,%d,%d (trailing length)", last, gf[j], cf[j], tail.bytes, tail.rows, tail.cols)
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
				gb, gr, gc, ok1 := gradRangeParseSize(gf[j])
				cb, cr, cc, ok2 := gradRangeParseSize(cf[j])
				want := gradRangeAddLength(gradRangeLength{bytes: gb, rows: gr, cols: gc}, tail)
				if !ok1 || !ok2 || cb != want.bytes || cr != want.rows || cc != want.cols {
					return fmt.Sprintf("ancestor line %d size %q vs %q want exactly go+trailing=%d,%d,%d (overflow=%d)", i, gf[j], cf[j], want.bytes, want.rows, want.cols, overflow)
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

// gradNushellAllowedCLa is the C lookahead (in bytes) for a leaf ending at
// end: 1 while the next byte is inside the same included range, or
// (next range start - end) + 1 when the leaf ends exactly at a range end
// and the C lexer jumps the gap to the next range's first byte. At the
// end of the last range the ranged view is at EOF, again 1.
func gradNushellAllowedCLa(end int, spans [][2]int) (uint32, bool) {
	for i, sp := range spans {
		if end < sp[0] {
			return 0, false
		}
		if end < sp[1] {
			return 1, true
		}
		if end == sp[1] {
			if i+1 < len(spans) {
				return uint32(spans[i+1][0] - end + 1), true
			}
			return 1, true
		}
	}
	return 0, false
}

// gradNushellWhitespaceRunAt is the length of the visible whitespace run
// starting at the leaf's scan position (its end byte): consecutive
// whitespace bytes in the included ranges from that position, skipping
// range gaps (the lexer jumps them) and stopping at the first visible
// non-whitespace byte. This bounds the Go scanner's extra lookahead at
// that leaf, unlike the global maximum run anywhere in the ranges.
func gradNushellWhitespaceRunAt(src []byte, spans [][2]int, pos int) int {
	isSpace := func(b byte) bool { return b == ' ' || (b >= '\t' && b <= '\r') }
	run := 0
	started := false
	for _, sp := range spans {
		start := sp[0]
		if !started {
			if pos >= sp[1] {
				continue
			}
			if pos > start {
				start = pos
			}
			started = true
		}
		for at := start; at < sp[1]; at++ {
			if at >= len(src) || !isSpace(src[at]) {
				return run
			}
			run++
		}
	}
	return run
}

// compareDumpsWithNushellErrorOOBLookahead verifies that a Go error-tree dump
// for nushellScannerOOBBlob matches C on every record field except strictly
// larger lookahead (la) on error-mode sym=73 (st=0, go la>c la) leaves, where
// c la must equal the exact value for the leaf's end byte (1 inside a range,
// or gap+1 across an included-range boundary; gradNushellAllowedCLa) and
// go la-c la must not exceed the whitespace run at the leaf's scan position
// and their strict ancestors (caused by C's valid_symbols[3] OOB read in
// tree-sitter-nu bb3f533e).
func compareDumpsWithNushellErrorOOBLookahead(m *gradRecordMatcher, goDump, cDump string, src []byte, spans [][2]int) string {
	maxDelta, okGeom := gradNushellMaxLookaheadDelta(src, spans)
	if !okGeom {
		return "nushell OOB witness: no valid source/range geometry"
	}
	if maxDelta == 0 {
		return "nushell OOB witness: no whitespace run in included ranges can account for a lookahead increase"
	}
	glines := strings.Split(strings.TrimSuffix(goDump, "\n"), "\n")
	clines := strings.Split(strings.TrimSuffix(cDump, "\n"), "\n")
	if len(glines) != len(clines) || len(glines) == 0 || (len(glines) == 1 && glines[0] == "") {
		return fmt.Sprintf("line count go=%d c=%d", len(glines), len(clines))
	}
	type frame struct {
		line           int
		depth          uint32
		laDiff         bool
		delta          uint32
		hasWitnessLeaf bool
		witnessDelta   uint32
		pos            int // byte position before this node's padding
		nextChild      int // offset within this node consumed by earlier children (their pad+size)
	}
	var stack []frame
	popUntil := func(nextDepth uint32, popAll bool) string {
		for len(stack) > 0 && (popAll || stack[len(stack)-1].depth >= nextDepth) {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if top.laDiff && !top.hasWitnessLeaf {
				return fmt.Sprintf("line %d: internal la diff without witnessed sym=73 st=0 descendant", top.line)
			}
			// C/subtree.c:431-437 propagates lookahead_end as the maximum
			// child end, so an ancestor's delta is at most (not necessarily
			// equal to) the largest witnessed leaf delta beneath it: a
			// sibling subtree can hold the C maximum for the ancestor.
			if top.laDiff && top.delta > top.witnessDelta {
				return fmt.Sprintf("line %d: ancestor lookahead delta %d exceeds witnessed leaf delta %d", top.line, top.delta, top.witnessDelta)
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
		var padBytes, sizeBytes uint32
		var hasPad, hasSize bool
		var laDiff bool
		var gLa, cLa uint32
		for j := range gf {
			if v, ok := gradRangeParseUintField(gf[j], "sym="); ok {
				sym, hasSym = v, true
			} else if v, ok := gradRangeParseUintField(gf[j], "st="); ok {
				st, hasSt = v, true
			} else if v, ok := gradRangeParseUintField(gf[j], "n="); ok {
				childCount, hasN = v, true
			} else if strings.HasPrefix(gf[j], "pad=") {
				rest := gf[j][len("pad="):]
				if cut := strings.Index(rest, ","); cut >= 0 {
					rest = rest[:cut]
				}
				if v, err := strconv.ParseUint(rest, 10, 32); err == nil {
					padBytes, hasPad = uint32(v), true
				}
			} else if b, _, _, ok := gradRangeParseSize(gf[j]); ok {
				sizeBytes, hasSize = b, true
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
		if !hasPad || !hasSize {
			return fmt.Sprintf("line %d missing required pad/size fields", i)
		}
		// Byte position of this node before its padding: the root is at 0,
		// and a child is at its parent's position before padding plus the
		// earlier siblings' (pad+size). C/parser.c:647 measures a token's
		// padding from the start position (token_start - start_position:
		// C/parser.c:516,647), and C/subtree.c:425 gives a parent its first
		// child's padding, so the first token's pad already includes any
		// bytes before the first included range and any leading whitespace.
		// The leaf end byte is pos+pad+size.
		pos := 0
		if gd != 0 {
			if len(stack) == 0 {
				return fmt.Sprintf("line %d depth %d without a parent frame", i, gd)
			}
			parent := &stack[len(stack)-1]
			pos = parent.pos + parent.nextChild
			parent.nextChild += int(padBytes) + int(sizeBytes)
		}
		leafEnd := pos + int(padBytes) + int(sizeBytes)
		if childCount == 0 {
			if laDiff {
				delta := gLa - cLa
				if sym != 73 || st != 0 || cLa < 1 || gLa <= cLa {
					return fmt.Sprintf("line %d leaf la diff outside nushell OOB witness (sym=%d st=%d go_la=%d c_la=%d)", i, sym, st, gLa, cLa)
				}
				allowed, okAllowed := gradNushellAllowedCLa(leafEnd, spans)
				if !okAllowed || cLa != allowed {
					return fmt.Sprintf("line %d leaf c_la=%d, want %d for leaf end %d in ranges %v", i, cLa, allowed, leafEnd, spans)
				}
				if run := gradNushellWhitespaceRunAt(src, spans, leafEnd); delta > uint32(run) {
					return fmt.Sprintf("line %d leaf la delta %d exceeds whitespace run %d at scan position %d for this source/ranges", i, delta, run, leafEnd)
				}
				witnessLeaves++
				for k := range stack {
					stack[k].hasWitnessLeaf = true
					if delta > stack[k].witnessDelta {
						stack[k].witnessDelta = delta
					}
				}
			}
		} else {
			var delta uint32
			if laDiff {
				delta = gLa - cLa
			}
			stack = append(stack, frame{line: i, depth: gd, laDiff: laDiff, delta: delta, pos: pos})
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
func (r *gradRangeTally) compare(c *gradCtx, recMatcher *gradRecordMatcher, id string, src []byte, spans [][2]int, tree *g.Tree, cTree *sitter.Tree) {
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
		} else if wdetail := compareDumpsWithNushellErrorOOBLookahead(recMatcher, goDump, cDump, src, spans); wdetail == "" {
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
		r.compare(c, recMatcher, id, src, spans, tree, cTree)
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
	if detail := compareDumpsWithCOOBTail(recMatcher, goDump, cDump, overflow, src, spans); detail != "" {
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

// gradRangePhaseFresh, gradRangePhaseRangeOnly and gradRangePhaseEditInRange
// index the three phases of a range set; they match the tally phase index.
const (
	gradRangePhaseFresh = iota
	gradRangePhaseRangeOnly
	gradRangePhaseEditInRange
)

// gradRangeCoverageEntry tracks one (source identity, geometry) pair: which
// phases completed and whether an explicit failure was recorded.
type gradRangeCoverageEntry struct {
	phases uint8
	failed bool
	note   string
}

// gradRangeCoverage is the coverage matrix. Source identity is the runSource
// prefix: "" for the committed sample, "clean:" for a supplemental clean
// source. Only the sample ("") must be complete; a supplemental source can
// establish the clean-reparse requirement but never populates a missing
// sample geometry or phase.
type gradRangeCoverage struct {
	entries map[string]*gradRangeCoverageEntry
}

func newGradRangeCoverage() *gradRangeCoverage {
	return &gradRangeCoverage{entries: map[string]*gradRangeCoverageEntry{}}
}

func gradRangeCoverageKey(source, geometry string) string { return source + "\x00" + geometry }

func (m *gradRangeCoverage) entry(source, geometry string) *gradRangeCoverageEntry {
	if m.entries == nil {
		m.entries = map[string]*gradRangeCoverageEntry{}
	}
	k := gradRangeCoverageKey(source, geometry)
	e, ok := m.entries[k]
	if !ok {
		e = &gradRangeCoverageEntry{}
		m.entries[k] = e
	}
	return e
}

// record marks one phase of one geometry on one source complete (ok) or
// records an explicit gate failure (why) for it.
func (m *gradRangeCoverage) record(source, geometry string, phase int, ok bool, why string) {
	e := m.entry(source, geometry)
	if ok {
		e.phases |= 1 << uint(phase)
		return
	}
	e.failed = true
	if e.note == "" && why != "" {
		e.note = why
	}
}

// recordMissing records that a geometry could not be supplied or produced no
// C base on this source.
func (m *gradRangeCoverage) recordMissing(source, geometry, why string) {
	e := m.entry(source, geometry)
	e.failed = true
	if e.note == "" {
		e.note = why
	}
}

// requireGeometries records a missing entry for every expected geometry the
// sets do not supply on this source. It is only called for the sample.
func (m *gradRangeCoverage) requireGeometries(source string, sets []gradRangeSet) {
	present := map[string]bool{}
	for _, set := range sets {
		present[set.name] = true
	}
	for _, name := range gradRangeGeometryNames {
		if !present[name] {
			m.recordMissing(source, name, "no valid range set for geometry "+name+" on sample source")
		}
	}
}

// problems lists every missing sample geometry and incomplete sample phase,
// in gradRangeGeometryNames order.
func (m *gradRangeCoverage) problems() []string {
	if m == nil {
		return nil
	}
	var out []string
	phaseNames := []string{"fresh", "range-only", "edit-in-range"}
	for _, name := range gradRangeGeometryNames {
		id := "sample/" + name
		e, ok := m.entries[gradRangeCoverageKey("", name)]
		if !ok {
			out = append(out, id+": missing geometry on sample source")
			continue
		}
		if e.failed {
			note := e.note
			if note == "" {
				note = "incomplete coverage"
			}
			out = append(out, id+": "+note)
			continue
		}
		var missing []string
		for ph, pname := range phaseNames {
			if e.phases&(1<<uint(ph)) == 0 {
				missing = append(missing, pname)
			}
		}
		if len(missing) > 0 {
			out = append(out, fmt.Sprintf("%s: incomplete phases %s", id, strings.Join(missing, ",")))
		}
	}
	return out
}

func (m *gradRangeCoverage) complete(source, geometry string) bool {
	if m == nil {
		return false
	}
	e, ok := m.entries[gradRangeCoverageKey(source, geometry)]
	return ok && !e.failed && e.phases == 0b111
}

// gradRangeCompleteTestCoverage is a sample-complete matrix for unit tests.
func gradRangeCompleteTestCoverage() *gradRangeCoverage {
	m := newGradRangeCoverage()
	for _, name := range gradRangeGeometryNames {
		for ph := 0; ph < 3; ph++ {
			m.record("", name, ph, true, "")
		}
	}
	return m
}

// gradRangeVerdict computes the item 11 verdict from the accumulated tallies
// and the sample coverage matrix. Gating: the fresh phase of every set
// (clean and error, across every tested source), and both reparse phases of
// every clean set. When the certificate carries ErrReuse, both error
// reparse phases also gate and must have been served incrementally (a fresh
// parse behind an error reparse fails the certificate, even when the trees
// match). Without ErrReuse the error reparse phases stay report-only. The
// sample coverage matrix must be complete either way. At least one clean
// set must have been reparsed incrementally by the core.
func gradRangeVerdict(used int, errReuse bool, tallies *[3][2]gradRangeTally, cov *gradRangeCoverage) (status, first string) {
	status = "pass"
	gate := []*gradRangeTally{&tallies[0][0], &tallies[0][1], &tallies[1][0]}
	if errReuse {
		gate = append(gate, &tallies[1][1])
	}
	gate = append(gate, &tallies[2][0])
	if errReuse {
		gate = append(gate, &tallies[2][1])
	}
	for _, r := range gate {
		if r.served != r.steps || r.equal != r.served || r.recordsEqual != r.served {
			status = "fail"
		}
		if first == "" {
			first = r.first
		}
	}
	if errReuse {
		for _, r := range []*gradRangeTally{&tallies[1][1], &tallies[2][1]} {
			if r.incr != r.served {
				status = "fail"
				if first == "" {
					first = "error reparse was not served incrementally under ErrReuse"
				}
			}
		}
	}
	if probs := cov.problems(); len(probs) > 0 {
		status = "fail"
		if first == "" {
			first = probs[0]
		}
	}
	cleanIncr := tallies[1][0].incr + tallies[2][0].incr
	switch {
	case status == "fail":
	case used == 0:
		return "na", "no range set produced a C tree"
	case cleanIncr == 0:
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
	wantGeometries := []string{"injection_two_ranges", "single_interior", "prefix", "suffix_to_eof", "three_ranges", "contiguous_two_ranges", "gap_of_blanks", "mid_line_boundaries"}
	for _, tc := range []struct {
		name string
		src  []byte
	}{
		{"corn_18B_all_geometries", []byte("{\n    foo = \"a\"\n}\n")},
		{"ordinary_long_all_geometries", bytes.Repeat([]byte("foo = \"a\"\n  \n"), 40)},
	} {
		sets := gradRangeSets(tc.src)
		present := map[string]gradRangeSet{}
		for _, set := range sets {
			present[set.name] = set
			if slices.Equal(set.before, set.after) {
				t.Errorf("%s/%s: after equals before", tc.name, set.name)
			}
			prev := 0
			for _, sp := range set.before {
				if sp[0] < prev || sp[0] >= sp[1] || sp[1] > len(tc.src) {
					t.Errorf("%s/%s: invalid span %v in %v", tc.name, set.name, sp, set.before)
				}
				prev = sp[1]
			}
		}
		for _, name := range wantGeometries {
			if _, ok := present[name]; !ok {
				t.Errorf("%s: missing geometry %s (got %d sets)", tc.name, name, len(sets))
			}
		}
		if inj, ok := present["injection_two_ranges"]; ok {
			if len(inj.before) != 2 || inj.before[0][0] <= 0 || inj.before[1][0] <= 0 {
				t.Errorf("%s: injection_two_ranges starts not both positive: %v", tc.name, inj.before)
			}
		}
		if three, ok := present["three_ranges"]; ok {
			if len(three.before) != 3 || three.before[1][0] <= three.before[0][1] || three.before[2][0] <= three.before[1][1] {
				t.Errorf("%s: three_ranges gaps not both positive: %v", tc.name, three.before)
			}
		}
	}

}

// TestGradRangeSetsThreeRangesHaveGaps pins the three_ranges contract:
// three ranges with gaps. The 16-byte fixture's line-aligned preferred
// cuts are contiguous ([4,8),[8,12),[12,16) -- no gap), so the alternate
// raw cuts must be used instead of crediting the contiguous preferred
// set. A source too small for any gapped cut must not be credited
// three_ranges at all.
func TestGradRangeSetsThreeRangesHaveGaps(t *testing.T) {
	findThree := func(src []byte) (gradRangeSet, bool) {
		for _, set := range gradRangeSets(src) {
			if set.name == "three_ranges" {
				return set, true
			}
		}
		return gradRangeSet{}, false
	}
	assertGaps := func(label string, set gradRangeSet) {
		t.Helper()
		if len(set.before) != 3 {
			t.Errorf("%s: three_ranges before = %v, want 3 spans", label, set.before)
			return
		}
		if gap := set.before[1][0] - set.before[0][1]; gap <= 0 {
			t.Errorf("%s: three_ranges gap1 = %d (before %v), want > 0", label, gap, set.before)
		}
		if gap := set.before[2][0] - set.before[1][1]; gap <= 0 {
			t.Errorf("%s: three_ranges gap2 = %d (before %v), want > 0", label, gap, set.before)
		}
		if len(set.after) == 3 {
			if gap := set.after[1][0] - set.after[0][1]; gap <= 0 {
				t.Errorf("%s: three_ranges after gap1 = %d (after %v), want > 0", label, gap, set.after)
			}
			if gap := set.after[2][0] - set.after[1][1]; gap <= 0 {
				t.Errorf("%s: three_ranges after gap2 = %d (after %v), want > 0", label, gap, set.after)
			}
		}
	}
	src16 := []byte("aaa\naaa\naaa\naaa\n")
	if len(src16) != 16 {
		t.Fatalf("16-byte fixture is %d bytes", len(src16))
	}
	if set, ok := findThree(src16); !ok {
		t.Errorf("16-byte fixture: three_ranges missing, want gapped alternate cut")
	} else {
		assertGaps("16-byte fixture", set)
	}
	if set, ok := findThree(bytes.Repeat([]byte("foo = \"a\"\n  \n"), 40)); !ok {
		t.Errorf("ordinary long: three_ranges missing, want gapped set")
	} else {
		assertGaps("ordinary long", set)
	}
	if set, ok := findThree([]byte("a\nb\n")); ok {
		t.Errorf("tiny 4-byte source: three_ranges credited without gaps %v (after %v), want absent", set.before, set.after)
	}
}

// TestGradRangeSetsSingleInteriorNotAtEOF: duplicate ranges must not
// satisfy the geometry matrix. For this 16-byte source the line-aligned
// single_interior preferred cut is [8,16), identical to suffix_to_eof:
// an interior geometry must have 0 < start and end < n (before and
// after), or be omitted rather than credited a second time.
func TestGradRangeSetsSingleInteriorNotAtEOF(t *testing.T) {
	src := []byte("aaa\naaa\naaaaaaa\n")
	if len(src) != 16 {
		t.Fatalf("fixture is %d bytes, want 16", len(src))
	}
	var single, suffix gradRangeSet
	var hasSingle, hasSuffix bool
	for _, set := range gradRangeSets(src) {
		switch set.name {
		case "single_interior":
			single, hasSingle = set, true
		case "suffix_to_eof":
			suffix, hasSuffix = set, true
		}
	}
	if hasSingle {
		if len(single.before) != 1 || !(0 < single.before[0][0] && single.before[0][1] < 16) {
			t.Errorf("single_interior before %v, want one span with 0 < start and end < 16", single.before)
		}
		if len(single.after) == 1 && !(0 < single.after[0][0] && single.after[0][1] < 16) {
			t.Errorf("single_interior after %v, want interior (0 < start and end < 16)", single.after)
		}
	}
	if hasSingle && hasSuffix && slices.Equal(single.before, suffix.before) && slices.Equal(single.after, suffix.after) {
		t.Errorf("single_interior %v -> %v duplicates suffix_to_eof", single.before, single.after)
	}
}

func TestGradShiftIncludesInsertedByte(t *testing.T) {
	cases := []struct {
		name  string
		spans [][2]int
		at    int
		want  [][2]int
	}{
		{"one_byte_range", [][2]int{{1, 2}}, 1, [][2]int{{1, 3}}},
		{"two_byte_range", [][2]int{{1, 3}}, 2, [][2]int{{1, 4}}},
		{"two_byte_at_start", [][2]int{{1, 3}}, 1, [][2]int{{1, 4}}},
		{"adjacent_ranges", [][2]int{{1, 3}, {3, 5}}, 2, [][2]int{{1, 4}, {4, 6}}},
		{"later_range_shifted", [][2]int{{1, 2}, {4, 6}}, 1, [][2]int{{1, 3}, {5, 7}}},
		{"at_zero", [][2]int{{0, 2}, {2, 4}}, 0, [][2]int{{0, 3}, {3, 5}}},
	}
	for _, tc := range cases {
		got := gradShift(tc.spans, tc.at)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: gradShift(%v,%d)=%v want %v", tc.name, tc.spans, tc.at, got, tc.want)
		}
		if len(got) == 0 || !(got[0][0] <= tc.at && tc.at+1 <= got[0][1]) {
			t.Errorf("%s: inserted byte [%d,%d) not in shifted first range %v (from %v)", tc.name, tc.at, tc.at+1, got, tc.spans)
		}
	}
	_ = []byte("a\nb\nc\n")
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
		if status, first := gradRangeVerdict(16, false, &tallies, gradRangeCompleteTestCoverage()); status != "pass" || first != "" {
			t.Fatalf("got (%q, %q), want (pass, \"\")", status, first)
		}
	})
	t.Run("sample_error_failure_not_masked_by_clean_source", func(t *testing.T) {
		var tallies [3][2]gradRangeTally
		tallies[0][0] = okTally(2, 0)
		tallies[0][1] = gradRangeTally{steps: 8, served: 8, equal: 8, recordsEqual: 7, first: "three_ranges: records differ"}
		tallies[1][0] = okTally(1, 1)
		tallies[2][0] = okTally(2, 2)
		if status, first := gradRangeVerdict(16, false, &tallies, gradRangeCompleteTestCoverage()); status != "fail" || first != "three_ranges: records differ" {
			t.Fatalf("got (%q, %q), want (fail, three_ranges: records differ)", status, first)
		}
	})
	t.Run("clean_source_reparse_failure_fails_gate", func(t *testing.T) {
		var tallies [3][2]gradRangeTally
		tallies[0][0] = okTally(2, 0)
		tallies[0][1] = okTally(8, 0)
		tallies[2][0] = gradRangeTally{steps: 2, served: 2, incr: 2, equal: 1, recordsEqual: 1, first: "clean:prefix/edit-in-range: tree differs"}
		if status, first := gradRangeVerdict(16, false, &tallies, gradRangeCompleteTestCoverage()); status != "fail" || first != "clean:prefix/edit-in-range: tree differs" {
			t.Fatalf("got (%q, %q), want (fail, clean:prefix/edit-in-range: tree differs)", status, first)
		}
	})
	t.Run("err_reuse_error_reparse_failures_fail", func(t *testing.T) {
		for _, phase := range []int{1, 2} {
			variants := []struct {
				name  string
				tally gradRangeTally
			}{
				{"declined", gradRangeTally{steps: 2, served: 1, incr: 1, equal: 1, recordsEqual: 1, first: "error reparse declined"}},
				{"fresh_only", gradRangeTally{steps: 2, served: 2, incr: 0, equal: 2, recordsEqual: 2, first: "error reparse fresh only"}},
				{"tree_mismatch", gradRangeTally{steps: 2, served: 2, incr: 2, equal: 1, recordsEqual: 2, first: "error reparse tree differs"}},
				{"record_mismatch", gradRangeTally{steps: 2, served: 2, incr: 2, equal: 2, recordsEqual: 1, first: "error reparse records differ"}},
			}
			for _, v := range variants {
				var tallies [3][2]gradRangeTally
				tallies[0][0] = okTally(2, 0)
				tallies[0][1] = okTally(2, 0)
				tallies[1][0] = okTally(2, 2)
				tallies[2][0] = okTally(2, 2)
				tallies[1][1] = okTally(2, 2)
				tallies[2][1] = okTally(2, 2)
				tallies[phase][1] = v.tally
				status, first := gradRangeVerdict(16, true, &tallies, gradRangeCompleteTestCoverage())
				if status != "fail" || first != v.tally.first {
					t.Errorf("phase %d %s with ErrReuse: got (%q,%q), want (fail,%q)", phase, v.name, status, first, v.tally.first)
				}
				status2, first2 := gradRangeVerdict(16, false, &tallies, gradRangeCompleteTestCoverage())
				if status2 != "pass" || first2 != "" {
					t.Errorf("phase %d %s without ErrReuse: got (%q,%q), want (pass,\"\")", phase, v.name, status2, first2)
				}
			}
		}
	})
	t.Run("no_clean_incremental_is_na", func(t *testing.T) {
		var tallies [3][2]gradRangeTally
		tallies[0][1] = okTally(8, 0)
		if status, _ := gradRangeVerdict(8, false, &tallies, gradRangeCompleteTestCoverage()); status != "na" {
			t.Fatalf("got %q, want na", status)
		}
	})
}

func TestGradRangeCoverageMatrix(t *testing.T) {
	completeFromSets := func(src []byte, source string) *gradRangeCoverage {
		m := newGradRangeCoverage()
		m.requireGeometries(source, gradRangeSets(src))
		for _, set := range gradRangeSets(src) {
			for ph := 0; ph < 3; ph++ {
				m.record(source, set.name, ph, true, "")
			}
		}
		return m
	}
	hasProblem := func(m *gradRangeCoverage, substr string) bool {
		for _, prob := range m.problems() {
			if strings.Contains(prob, substr) {
				return true
			}
		}
		return false
	}
	okTallies := func() *[3][2]gradRangeTally {
		var tallies [3][2]gradRangeTally
		ok := func(steps, incr int) gradRangeTally {
			return gradRangeTally{steps: steps, served: steps, incr: incr, equal: steps, recordsEqual: steps}
		}
		tallies[0][0] = ok(8, 0)
		tallies[0][1] = ok(8, 0)
		tallies[1][0] = ok(8, 8)
		tallies[2][0] = ok(8, 8)
		tallies[1][1] = ok(8, 8)
		tallies[2][1] = ok(8, 8)
		return &tallies
	}

	t.Run("corn_complete_matrix_passes", func(t *testing.T) {
		m := completeFromSets([]byte("{\n    foo = \"a\"\n}\n"), "")
		if probs := m.problems(); len(probs) != 0 {
			t.Fatalf("corn problems %v, want none", probs)
		}
		if status, first := gradRangeVerdict(8, true, okTallies(), m); status != "pass" || first != "" {
			t.Fatalf("corn verdict (%q,%q), want (pass,\"\")", status, first)
		}
	})
	t.Run("ordinary_long_complete_matrix_passes", func(t *testing.T) {
		src := bytes.Repeat([]byte("foo = \"a\"\n  \nbar = 1\n"), 30)
		m := completeFromSets(src, "")
		if probs := m.problems(); len(probs) != 0 {
			t.Fatalf("long problems %v, want none", probs)
		}
	})
	t.Run("infeasibly_short_source_reports_missing_geometries", func(t *testing.T) {
		m := newGradRangeCoverage()
		m.requireGeometries("", gradRangeSets([]byte("x")))
		for _, name := range gradRangeGeometryNames {
			if !hasProblem(m, name) {
				t.Errorf("short source: no problem naming %s (problems %v)", name, m.problems())
			}
		}
		if status, first := gradRangeVerdict(0, false, okTallies(), m); status != "fail" || first == "" {
			t.Fatalf("short verdict (%q,%q), want (fail, <missing>)", status, first)
		}
	})
	t.Run("missing_positive_offset_pair", func(t *testing.T) {
		// gradRangeSets("ab") cannot supply injection_two_ranges: both starts
		// positive with two nonempty ordered ranges needs at least 3 bytes.
		m := completeFromSets([]byte("ab"), "")
		if !hasProblem(m, "injection_two_ranges") {
			t.Fatalf("missing injection problem not reported: %v", m.problems())
		}
	})
	t.Run("nil_c_base_is_gate_failure", func(t *testing.T) {
		m := gradRangeCompleteTestCoverage()
		// Replace the completed prefix entry with an explicit nil-base failure.
		m.entries[gradRangeCoverageKey("", "prefix")] = &gradRangeCoverageEntry{failed: true, note: "C produced no fresh tree for sample/prefix"}
		if !hasProblem(m, "C produced no fresh tree") {
			t.Fatalf("nil base problem not reported: %v", m.problems())
		}
		if status, _ := gradRangeVerdict(8, false, okTallies(), m); status != "fail" {
			t.Fatalf("nil base verdict %q, want fail", status)
		}
	})
	t.Run("missing_edit_phase", func(t *testing.T) {
		m := gradRangeCompleteTestCoverage()
		e := m.entries[gradRangeCoverageKey("", "suffix_to_eof")]
		e.phases &^= 1 << uint(gradRangePhaseEditInRange)
		if !hasProblem(m, "suffix_to_eof") || !hasProblem(m, "edit-in-range") {
			t.Fatalf("missing edit problem not reported: %v", m.problems())
		}
		if status, _ := gradRangeVerdict(8, false, okTallies(), m); status != "fail" {
			t.Fatalf("missing edit verdict %q, want fail", status)
		}
	})
	t.Run("complete_supplemental_does_not_fill_incomplete_sample", func(t *testing.T) {
		m := newGradRangeCoverage()
		for _, name := range gradRangeGeometryNames {
			for ph := 0; ph < 3; ph++ {
				m.record("clean:", name, ph, true, "")
			}
		}
		// Sample has only prefix complete; the supplemental source above must
		// not populate the missing sample geometries.
		for ph := 0; ph < 3; ph++ {
			m.record("", "prefix", ph, true, "")
		}
		if !hasProblem(m, "single_interior") || !hasProblem(m, "injection_two_ranges") {
			t.Fatalf("supplemental masked sample problems: %v", m.problems())
		}
		if status, _ := gradRangeVerdict(8, false, okTallies(), m); status != "fail" {
			t.Fatalf("supplemental verdict %q, want fail", status)
		}
	})
}

func TestCompareDumpsWithCOOBTail(t *testing.T) {
	m := newGradRecordMatcherMode(t.TempDir(), false)
	// Tail after the last range [0,4) is "x" (1 byte, 0 rows, 1 column); the
	// newline variant's tail is "x\ny" (3 bytes, 1 row, 1 column).
	baseSrc := []byte("abcdx")
	baseSpans := [][2]int{{0, 4}}
	nlSrc := []byte("abcdx\ny")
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
		if detail := compareDumpsWithCOOBTail(m, goDump, cDump, 1, baseSrc, baseSpans); detail != "" {
			t.Fatalf("valid C OOB tail rejected: %s", detail)
		}
	})
	t.Run("rejects_zero_overflow", func(t *testing.T) {
		if detail := compareDumpsWithCOOBTail(m, goDump, cDump, 0, baseSrc, baseSpans); detail == "" {
			t.Fatal("zero overflow accepted")
		}
	})
	t.Run("rejects_wrong_overflow_delta", func(t *testing.T) {
		if detail := compareDumpsWithCOOBTail(m, goDump, cDump, 2, baseSrc, baseSpans); detail == "" {
			t.Fatal("mismatched overflow delta accepted")
		}
	})
	t.Run("rejects_non_eof_trailing_leaf", func(t *testing.T) {
		badGo := strings.Replace(goDump, "sym=0 vis=0 named=1 extra=1", "sym=5 vis=0 named=1 extra=1", 1)
		badC := strings.Replace(cDump, "sym=0 vis=0 named=1 extra=1", "sym=5 vis=0 named=1 extra=1", 1)
		if detail := compareDumpsWithCOOBTail(m, badGo, badC, 1, baseSrc, baseSpans); detail == "" {
			t.Fatal("non-EOF trailing leaf accepted")
		}
	})
	t.Run("rejects_sibling_size_diff", func(t *testing.T) {
		badC := strings.Replace(cDump, "sym=66 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1 pad=0,0,0 size=1964,43,0",
			"sym=66 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1 pad=0,0,0 size=1965,43,1", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, badC, 1, baseSrc, baseSpans); detail == "" {
			t.Fatal("non-ancestor sibling size diff accepted")
		}
	})
	t.Run("rejects_non_size_field_diff", func(t *testing.T) {
		badC := strings.Replace(cDump, "st=4 pad=0,0,0 size=1,0,1 la=1", "st=4 pad=0,0,0 size=1,0,1 la=2", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, badC, 1, baseSrc, baseSpans); detail == "" {
			t.Fatal("non-size field diff accepted")
		}
	})
	t.Run("rejects_nonzero_go_tail_leaf", func(t *testing.T) {
		badGo := strings.Replace(goDump, "st=4 pad=0,0,0 size=0,0,0", "st=4 pad=0,0,0 size=1,0,1", 1)
		badC := strings.Replace(cDump, "st=4 pad=0,0,0 size=1,0,1", "st=4 pad=0,0,0 size=2,0,2", 1)
		if detail := compareDumpsWithCOOBTail(m, badGo, badC, 1, baseSrc, baseSpans); detail == "" {
			t.Fatal("non-zero Go trailing leaf accepted")
		}
	})
	t.Run("rejects_impossible_row_column_tail", func(t *testing.T) {
		badC := strings.Replace(cDump, "size=1,0,1", "size=1,99,99", 1)
		badC = strings.Replace(badC, "size=1965,43,1", "size=1965,99,99", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, badC, 1, baseSrc, baseSpans); detail == "" {
			t.Fatal("size=1,99,99 tail accepted")
		}
	})
	t.Run("rejects_inconsistent_ancestor_column", func(t *testing.T) {
		badC := strings.Replace(cDump, "size=1965,43,1", "size=1965,43,9", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, badC, 1, baseSrc, baseSpans); detail == "" {
			t.Fatal("inconsistent ancestor column accepted")
		}
	})
	t.Run("passing_newline_crossing_tail", func(t *testing.T) {
		nlC := strings.Replace(cDump, "size=1965,43,1", "size=1967,44,1", 1)
		nlC = strings.Replace(nlC, "size=1,0,1", "size=3,1,1", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, nlC, 3, nlSrc, baseSpans); detail != "" {
			t.Fatalf("newline-crossing tail rejected: %s", detail)
		}
	})
	t.Run("rejects_newline_tail_without_row_increase", func(t *testing.T) {
		badC := strings.Replace(cDump, "size=1965,43,1", "size=1967,43,4", 1)
		badC = strings.Replace(badC, "size=1,0,1", "size=3,0,3", 1)
		if detail := compareDumpsWithCOOBTail(m, goDump, badC, 3, nlSrc, baseSpans); detail == "" {
			t.Fatal("newline tail without row increase accepted")
		}
	})

}

func TestCompareDumpsWithNushellErrorOOBLookahead(t *testing.T) {
	m := newGradRecordMatcherMode(t.TempDir(), false)
	// A two-byte whitespace run bounds the basic witness (delta 2). The gap
	// witness (C la=302) uses ranges with a 301-byte gap and a long visible
	// whitespace run, so its delta 3 is inside the derived bound.
	baseSrc := []byte("a  b")
	baseSpans := [][2]int{{0, 4}}
	gapSrc := bytes.Repeat([]byte(" "), 306)
	gapSpans := [][2]int{{0, 2}, {303, 306}}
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
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, cDump, baseSrc, baseSpans); detail != "" {
			t.Fatalf("valid nushell OOB witness rejected: %s", detail)
		}
	})
	t.Run("passing_witnessed_sym73_st0_across_range_gap", func(t *testing.T) {
		// Sizes 2 (not the base fixture's 1) put the leaf end at the first
		// range's end (2), where C la = (303-2)+1 = 302 across the gap.
		gapGo := strings.Replace(strings.Replace(goDump, "la=3", "la=305", 3), "size=1,1,0", "size=2,2,0", 2)
		gapC := strings.Replace(strings.Replace(cDump, "la=1", "la=302", 3), "size=1,1,0", "size=2,2,0", 2)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, gapGo, gapC, gapSrc, gapSpans); detail != "" {
			t.Fatalf("valid range-gap nushell OOB witness rejected: %s", detail)
		}
	})
	t.Run("rejects_c_la_above_contiguous_value", func(t *testing.T) {
		// Same delta (2) as the passing witness, but C la=2 where the leaf
		// is inside the single contiguous range, so C's lookahead is 1.
		badGo := strings.Replace(goDump, "la=3", "la=4", 3)
		badC := strings.Replace(cDump, "la=1", "la=2", 3)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, badC, baseSrc, baseSpans); detail == "" {
			t.Fatal("c_la=2 inside a contiguous range accepted, want rejection (C lookahead is 1 there)")
		}
	})
	t.Run("rejects_zero_c_la", func(t *testing.T) {
		zeroC := strings.Replace(cDump, "sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0 pad=0,0,0 size=1,1,0 la=1",
			"sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0 pad=0,0,0 size=1,1,0 la=0", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, zeroC, baseSrc, baseSpans); detail == "" {
			t.Fatal("c_la=0 leaf accepted")
		}
	})
	t.Run("rejects_wrong_leaf_symbol", func(t *testing.T) {
		badGo := strings.Replace(goDump, "sym=73 vis=0", "sym=74 vis=0", 1)
		badC := strings.Replace(cDump, "sym=73 vis=0", "sym=74 vis=0", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, badC, baseSrc, baseSpans); detail == "" {
			t.Fatal("non-sym73 leaf la diff accepted")
		}
	})
	t.Run("rejects_non_error_mode_state", func(t *testing.T) {
		badGo := strings.Replace(goDump, "sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0",
			"sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1", 1)
		badC := strings.Replace(cDump, "sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=0",
			"sym=73 vis=0 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=1", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, badC, baseSrc, baseSpans); detail == "" {
			t.Fatal("non-st=0 leaf la diff accepted")
		}
	})
	t.Run("rejects_unwitnessed_internal_la_diff", func(t *testing.T) {
		// Sibling internal node without a sym=73 st=0 descendant.
		badGo := goDump + "d=1 inl=0 sym=200 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=4 cost=0 n=1 vc=0 nc=0 vd=0 dp=0 rd=0 prod=0 fls=10 flst=10\nd=2 inl=0 sym=10 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=1 cost=0 n=0\n"
		badC := cDump + "d=1 inl=0 sym=200 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=1 cost=0 n=1 vc=0 nc=0 vd=0 dp=0 rd=0 prod=0 fls=10 flst=10\nd=2 inl=0 sym=10 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=10 pad=0,0,0 size=2,0,2 la=1 cost=0 n=0\n"
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, badC, baseSrc, baseSpans); detail == "" {
			t.Fatal("unwitnessed internal la diff accepted")
		}
	})
	t.Run("rejects_go_la_less_than_c", func(t *testing.T) {
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, cDump, goDump, baseSrc, baseSpans); detail == "" {
			t.Fatal("go la < c la accepted")
		}
	})
	t.Run("rejects_non_la_field_diff", func(t *testing.T) {
		badGo := strings.Replace(goDump, "cost=2653", "cost=2654", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, cDump, baseSrc, baseSpans); detail == "" {
			t.Fatal("non-la field diff accepted")
		}
	})
	t.Run("rejects_vacuous_zero_witnesses", func(t *testing.T) {
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, cDump, cDump, baseSrc, baseSpans); detail == "" {
			t.Fatal("vacuous dump with zero witnesses accepted")
		}
	})
	t.Run("rejects_impossible_large_increase", func(t *testing.T) {
		badGo := strings.Replace(goDump, "la=3", "la=9999", 3)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, cDump, baseSrc, baseSpans); detail == "" {
			t.Fatal("impossible large lookahead increase accepted")
		}
	})
	t.Run("passing_ancestor_delta_below_leaf_delta", func(t *testing.T) {
		// Root delta 1 (la 2 vs 1) below the leaf delta 2: consistent with
		// C/subtree.c:431-437 max propagation when a sibling held the C max.
		badGo := strings.Replace(goDump, "la=3", "la=2", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, cDump, baseSrc, baseSpans); detail != "" {
			t.Fatalf("ancestor delta below leaf delta rejected: %s", detail)
		}
	})
	t.Run("rejects_mismatched_ancestor", func(t *testing.T) {
		badGo := strings.Replace(goDump, "la=3", "la=4", 1)
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, badGo, cDump, baseSrc, baseSpans); detail == "" {
			t.Fatal("mismatched ancestor lookahead accepted")
		}
	})

}

// TestCompareDumpsWithNushellErrorOOBLookaheadLeafEnds pins the leaf-end
// geometry: each node's position is tracked before its padding (root at
// 0), a child's position is its parent's position plus earlier siblings'
// (pad+size), and a leaf ends at position+pad+size. A first range above
// byte 0 and leading whitespace both contribute to the first token's pad
// (measured from 0), so neither may be added a second time.
func TestCompareDumpsWithNushellErrorOOBLookaheadLeafEnds(t *testing.T) {
	m := newGradRecordMatcherMode(t.TempDir(), false)
	dump := func(pad, size, cLa, goLa int) (string, string) {
		line := func(depth, sym, st, la, n int) string {
			return fmt.Sprintf("d=%d sym=%d st=%d pad=%d,0,0 size=%d,0,0 la=%d n=%d", depth, sym, st, pad, size, la, n)
		}
		goDump := strings.Join([]string{
			line(0, 300, 65535, goLa, 1),
			line(1, 300, 3546, goLa, 1),
			line(2, 73, 0, goLa, 0),
		}, "\n") + "\n"
		cDump := strings.Join([]string{
			line(0, 300, 65535, cLa, 1),
			line(1, 300, 3546, cLa, 1),
			line(2, 73, 0, cLa, 0),
		}, "\n") + "\n"
		return goDump, cDump
	}
	passing := []struct {
		name      string
		src       []byte
		spans     [][2]int
		pad, size int
		cLa, goLa int
	}{
		{"first_range_above_zero_with_leading_whitespace", []byte("xxxxxxxxxx  abcxxxxx  xxxxxxxx"), [][2]int{{10, 15}, {20, 30}}, 12, 3, 6, 8},
		{"first_range_above_zero_without_leading_whitespace", []byte("xxxxxxxxxxabcde  xxx"), [][2]int{{10, 20}}, 10, 5, 1, 3},
		{"zero_first_range_with_leading_whitespace", []byte("  abc  xxxx"), [][2]int{{0, 11}}, 2, 3, 1, 3},
	}
	for _, tc := range passing {
		t.Run(tc.name, func(t *testing.T) {
			goDump, cDump := dump(tc.pad, tc.size, tc.cLa, tc.goLa)
			if detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, cDump, tc.src, tc.spans); detail != "" {
				t.Fatalf("valid witness rejected: %s", detail)
			}
		})
	}
	t.Run("rejects_with_computed_leaf_end_above_zero", func(t *testing.T) {
		goDump, cDump := dump(12, 3, 1, 3)
		detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, cDump, []byte("xxxxxxxxxx  abcxxxxx  xxxxxxxx"), [][2]int{{10, 15}, {20, 30}})
		if !strings.Contains(detail, "want 6") || !strings.Contains(detail, "leaf end 15") {
			t.Fatalf("detail %q does not report want 6 for leaf end 15", detail)
		}
	})
	t.Run("rejects_with_computed_leaf_end_zero_start", func(t *testing.T) {
		goDump, cDump := dump(2, 3, 2, 4)
		detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, cDump, []byte("  abc  xxxx"), [][2]int{{0, 11}})
		if !strings.Contains(detail, "want 1") || !strings.Contains(detail, "leaf end 5") {
			t.Fatalf("detail %q does not report want 1 for leaf end 5", detail)
		}
	})
	t.Run("passing_witness_leaf_as_later_sibling_after_padded_earlier_sibling", func(t *testing.T) {
		// The witness leaf is the internal node's second child: its pos is
		// the earlier sibling's pad+size (3+2=5), so its leaf end is
		// 5+1+2=8, the first range's end. Allowed C la is then 13-8+1=6
		// and the 2-space run at bytes 13-14 bounds the delta 8-6=2.
		// Dropping parent.nextChild (leaf end 3) or the earlier sibling's
		// pad (leaf end 5) would both give allowed la 1 and reject this
		// witness; no earlier fixture checks a later sibling (finding 35).
		goDump := strings.Join([]string{
			"d=0 sym=300 st=65535 pad=0,0,0 size=8,0,0 la=8 n=1",
			"d=1 sym=300 st=3546 pad=0,0,0 size=8,0,0 la=8 n=2",
			"d=2 sym=10 st=12 pad=3,0,0 size=2,0,0 la=1 n=0",
			"d=2 sym=73 st=0 pad=1,0,0 size=2,0,0 la=8 n=0",
		}, "\n") + "\n"
		cDump := strings.Join([]string{
			"d=0 sym=300 st=65535 pad=0,0,0 size=8,0,0 la=6 n=1",
			"d=1 sym=300 st=3546 pad=0,0,0 size=8,0,0 la=6 n=2",
			"d=2 sym=10 st=12 pad=3,0,0 size=2,0,0 la=1 n=0",
			"d=2 sym=73 st=0 pad=1,0,0 size=2,0,0 la=6 n=0",
		}, "\n") + "\n"
		src := append(append(bytes.Repeat([]byte{'x'}, 8), bytes.Repeat([]byte{' '}, 7)...), bytes.Repeat([]byte{'x'}, 6)...)
		spans := [][2]int{{0, 8}, {13, 21}}
		if detail := compareDumpsWithNushellErrorOOBLookahead(m, goDump, cDump, src, spans); detail != "" {
			t.Fatalf("later-sibling witness rejected: %s", detail)
		}
	})
}

func TestGraduationRanges(t *testing.T) {
	c := gradLoad(t)
	base, f0, i0 := bind.RouteCounters()
	base = gradCopyMap(base)
	// The effective ErrReuse mode: gradLoad set gradErrReuseOn from the
	// certificate (or, in a census run, from GRAD_ERR_REUSE). The census
	// installation below preserves that requested bit instead of dropping it.
	errReuse := gradErrReuseOn
	if gradCensus() {
		// The census certifies the grammar for this item with the Ranges bit
		// added. A certificate that already carries it needs no help.
		modes := certified.Fresh | certified.Recover | certified.Scan | certified.Incr | certified.Ranges
		if gradErrReuse(c.lang) {
			modes |= certified.ErrReuse
		}
		restore, err := bindtest.CertifyForTests(modes,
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
	// no error, kind 1 a step where either has one. Without ErrReuse a
	// reparse of an error tree is a fresh parse on the core today (the
	// error-edit limit), so the incremental phases of kind 1 are reported and
	// do not gate; the fresh phase gates both kinds. With ErrReuse both
	// error reparse phases gate and must be served incrementally.
	var tallies [3][2]gradRangeTally
	cov := newGradRangeCoverage()
	recMatcher := newGradRecordMatcher(t, c)
	used := 0
	moved := func(f0, i0 int64) (fresh, incr int64) {
		_, f1, i1 := bind.RouteCounters()
		return f1 - f0, i1 - i0
	}
	runSource := func(src []byte, prefix string) {
		sets := gradRangeSets(src)
		if prefix == "" {
			cov.requireGeometries("", sets)
		}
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
				cov.recordMissing(prefix, set.name, setID+": C produced no fresh tree for this range set")
				continue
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
				cov.record(prefix, set.name, gradRangePhaseFresh, false, setID+": fresh parse with ranges was not served by the core")
				tree.Release()
				cOld.Close()
				continue
			}
			fr.served++
			fr.compare(c, recMatcher, setID, src, set.before, tree, cOld)
			cov.record(prefix, set.name, gradRangePhaseFresh, true, "")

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
			if df, di := moved(fa, ia); errReuse && rkind == 1 && !(df == 0 && di == 1) {
				rr.declined++
				rr.note(setID, "range-only error reparse was not served incrementally under ErrReuse: "+gradRouteMoves(dBefore, fBefore))
				cov.record(prefix, set.name, gradRangePhaseRangeOnly, false, setID+": range-only error reparse not served incrementally under ErrReuse")
			} else if df+di != 1 {
				rr.declined++
				rr.note(setID, "range-only reparse was not served by the core: "+gradRouteMoves(dBefore, fBefore))
				cov.record(prefix, set.name, gradRangePhaseRangeOnly, false, setID+": range-only reparse was not served by the core")
			} else {
				rr.served++
				rr.incr += int(di)
				rr.compareIncremental(t, c, cp, recMatcher, setID+"/range-only", src, set.after, next, cNext)
				cov.record(prefix, set.name, gradRangePhaseRangeOnly, true, "")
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
				cov.record(prefix, set.name, gradRangePhaseEditInRange, false, setID+": edit position outside the first range")
				continue
			}
			edit := g.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at), NewEndByte: uint32(at + 1),
				StartPoint: gradPoint(src, at), OldEndPoint: gradPoint(src, at)}
			after := append(append(append([]byte(nil), src[:at]...), ' '), src[at:]...)
			edit.NewEndPoint = gradPoint(after, at+1)
			shifted := gradShift(set.before, at)
			if len(shifted) == 0 || !(shifted[0][0] <= at && at+1 <= shifted[0][1]) {
				cov.record(prefix, set.name, gradRangePhaseEditInRange, false, setID+": shifted ranges do not contain the inserted byte")
				continue
			}
			setC(set.before)
			cBase := cp.Parse(src, nil)
			if cBase == nil {
				cov.record(prefix, set.name, gradRangePhaseEditInRange, false, setID+": C produced no edit-session base")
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
			if df, di := moved(fa, ia); errReuse && ekind == 1 && !(df == 0 && di == 1) {
				er.declined++
				er.note(setID, "edit-in-range error reparse was not served incrementally under ErrReuse: "+gradRouteMoves(dBefore, fBefore))
				cov.record(prefix, set.name, gradRangePhaseEditInRange, false, setID+": edit-in-range error reparse not served incrementally under ErrReuse")
			} else if df+di != 1 {
				er.declined++
				er.note(setID, "reparse after an edit in range was not served by the core: "+gradRouteMoves(dBefore, fBefore))
				cov.record(prefix, set.name, gradRangePhaseEditInRange, false, setID+": reparse after an edit in range was not served by the core")
			} else {
				er.served++
				er.incr += int(di)
				er.compareIncremental(t, c, cp, recMatcher, setID+"/edit-in-range", after, shifted, eTree, cEdited)
				cov.record(prefix, set.name, gradRangePhaseEditInRange, true, "")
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

	status, first := gradRangeVerdict(used, errReuse, &tallies, cov)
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
