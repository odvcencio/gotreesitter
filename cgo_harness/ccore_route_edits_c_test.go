//go:build cgo && treesitter_c_parity

package cgoharness

// Facts about the edit sessions that the byte-for-byte tree comparison does not see:
// the changed ranges after an edit and a reparse, and the edited flag (Node.HasChanges)
// of every node. Each is compared three ways: the route (core, converted tree), the
// present engine with the route off, and pinned C.

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// ccoreSpan is a half-open byte interval.
type ccoreSpan struct{ s, e uint32 }

// ccoreSpansOf returns the merged, sorted, non-empty byte intervals of ranges.
func ccoreSpansOf(ranges [][2]uint32) []ccoreSpan {
	var in []ccoreSpan
	for _, r := range ranges {
		if r[1] > r[0] {
			in = append(in, ccoreSpan{r[0], r[1]})
		}
	}
	sort.Slice(in, func(i, j int) bool { return in[i].s < in[j].s })
	var out []ccoreSpan
	for _, r := range in {
		if n := len(out); n > 0 && r.s <= out[n-1].e {
			if r.e > out[n-1].e {
				out[n-1].e = r.e
			}
			continue
		}
		out = append(out, r)
	}
	return out
}

func ccoreGoRanges(rs []g.Range) [][2]uint32 {
	out := make([][2]uint32, len(rs))
	for i, r := range rs {
		out[i] = [2]uint32{r.StartByte, r.EndByte}
	}
	return out
}

func ccoreCRanges(rs []sitter.Range) [][2]uint32 {
	out := make([][2]uint32, len(rs))
	for i, r := range rs {
		out[i] = [2]uint32{uint32(r.StartByte), uint32(r.EndByte)}
	}
	return out
}

func ccoreSpanBytes(sp []ccoreSpan) (n uint32) {
	for _, r := range sp {
		n += r.e - r.s
	}
	return n
}

// ccoreIntersectBytes is the number of bytes in both span lists.
func ccoreIntersectBytes(a, b []ccoreSpan) (n uint32) {
	for _, x := range a {
		for _, y := range b {
			lo, hi := max(x.s, y.s), min(x.e, y.e)
			if hi > lo {
				n += hi - lo
			}
		}
	}
	return n
}

// Relations of the bytes of ranges A to the bytes of ranges B.
const (
	ccoreRelSame   = "same_bytes"          // the same bytes
	ccoreRelLarger = "a_covers_b_and_more" // A holds every byte of B and more
	ccoreRelMisses = "a_misses_b_bytes"    // B has a byte that A lacks
)

func ccoreRelation(a, b [][2]uint32) string {
	sa, sb := ccoreSpansOf(a), ccoreSpansOf(b)
	common := ccoreIntersectBytes(sa, sb)
	switch {
	case common < ccoreSpanBytes(sb):
		return ccoreRelMisses
	case ccoreSpanBytes(sa) > common:
		return ccoreRelLarger
	}
	return ccoreRelSame
}

func ccoreShowRanges(rs [][2]uint32) string {
	var b strings.Builder
	for i, r := range rs {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d-%d", r[0], r[1])
	}
	return b.String()
}

// ccoreRangeFacts counts, over the steps of a session, the relation of each pair.
type ccoreRangeFacts struct {
	steps                            int
	identical                        map[string]int // pair -> steps whose range lists are identical
	rel                              map[string]int // "pair/relation" -> steps
	first                            map[string]string
	missSteps                        []string // steps where the route misses a byte C reports
	missRouteEqPresent               bool     // at every such step the route\'s ranges equal the present engine\'s
	emptyRoute, emptyPresent, emptyC int
}

func newCcoreRangeFacts() *ccoreRangeFacts {
	return &ccoreRangeFacts{missRouteEqPresent: true, identical: map[string]int{}, rel: map[string]int{}, first: map[string]string{}}
}

func ccoreSameRangeLists(a, b [][2]uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// add records one step. route, present and c are the byte ranges of the three engines; cFresh
// is C's answer when its old tree is a fresh parse of the old bytes (C's answer with the
// history of the session is c).
func (f *ccoreRangeFacts) add(id string, route, present, c, cFresh [][2]uint32) {
	f.steps++
	if ccoreRelation(route, c) == ccoreRelMisses {
		f.missSteps = append(f.missSteps, id)
		f.missRouteEqPresent = f.missRouteEqPresent && ccoreSameRangeLists(route, present)
	}
	if len(route) == 0 {
		f.emptyRoute++
	}
	if len(present) == 0 {
		f.emptyPresent++
	}
	if len(c) == 0 {
		f.emptyC++
	}
	for _, p := range []struct {
		name string
		a, b [][2]uint32
	}{{"route_vs_c", route, c}, {"route_vs_present", route, present}, {"present_vs_c", present, c}, {"route_vs_c_fresh_old", route, cFresh}, {"present_vs_c_fresh_old", present, cFresh}} {
		if ccoreSameRangeLists(p.a, p.b) {
			f.identical[p.name]++
		}
		rel := p.name + "/" + ccoreRelation(p.a, p.b)
		f.rel[rel]++
		if _, ok := f.first[rel]; !ok {
			f.first[rel] = fmt.Sprintf("%s route=[%s] present=[%s] c=[%s]", id, ccoreShowRanges(route), ccoreShowRanges(present), ccoreShowRanges(c))
		}
	}
}

func (f *ccoreRangeFacts) report(set string) {
	fmt.Printf("CCRANGEFACTS set=%s steps=%d empty_route=%d empty_present=%d empty_c=%d", set, f.steps, f.emptyRoute, f.emptyPresent, f.emptyC)
	for _, pair := range []string{"route_vs_c", "route_vs_present", "present_vs_c", "route_vs_c_fresh_old", "present_vs_c_fresh_old"} {
		fmt.Printf(" %s.identical=%d", pair, f.identical[pair])
		for _, rel := range []string{ccoreRelSame, ccoreRelLarger, ccoreRelMisses} {
			fmt.Printf(" %s.%s=%d", pair, rel, f.rel[pair+"/"+rel])
		}
	}
	fmt.Println()
	keys := make([]string, 0, len(f.first))
	for k := range f.first {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("CCRANGEFIRST set=%s %s first=%s\n", set, k, f.first[k])
	}
}

// ccoreEditClass places a node [s,e) relative to the edited region [start,newEnd) of the
// edited tree (a node of the edited tree is in the new coordinates).
func ccoreEditClass(s, e, start, newEnd uint32) string {
	empty := newEnd <= start
	switch {
	case !empty && s <= start && e >= newEnd, empty && s < start && e > start:
		return "contains_edit"
	case !empty && s < newEnd && e > start:
		return "overlaps_edit"
	case e == start:
		return "ends_at_edit_start"
	case s == newEnd:
		return "starts_at_edit_end"
	case e < start:
		return "before_edit"
	}
	return "after_edit"
}

// ccoreFlagFacts counts the nodes whose edited flag differs between two trees.
type ccoreFlagFacts struct {
	nodes, shapeMismatch int
	aOnly, bOnly         int            // flag set only in the first (route or present) / only in the second
	aSet, bSet           int            // nodes with the flag set in each
	byClass              map[string]int // "<direction>/<class>" -> nodes
}

func newCcoreFlagFacts() *ccoreFlagFacts { return &ccoreFlagFacts{byClass: map[string]int{}} }

func (f *ccoreFlagFacts) note(a, b bool, s, e uint32, ed *bindtest.Edit) {
	f.nodes++
	if a {
		f.aSet++
	}
	if b {
		f.bSet++
	}
	if a == b {
		return
	}
	dir := "first_only"
	if b {
		dir = "second_only"
		f.bOnly++
	} else {
		f.aOnly++
	}
	f.byClass[dir+"/"+ccoreEditClass(s, e, ed.StartByte, ed.NewEndByte)]++
}

// ccoreFlagsGoC compares Node.HasChanges of a public tree (first) with C (second).
func ccoreFlagsGoC(f *ccoreFlagFacts, gn *g.Node, cn *sitter.Node, ed *bindtest.Edit) {
	f.note(gn.HasChanges(), cn.HasChanges(), gn.StartByte(), gn.EndByte(), ed)
	n := gn.ChildCount()
	if n != int(cn.ChildCount()) {
		f.shapeMismatch++
		return
	}
	for i := 0; i < n; i++ {
		ccoreFlagsGoC(f, gn.Child(i), cn.Child(uint(i)), ed)
	}
}

// ccoreFlagsGoGo compares Node.HasChanges of two public trees (first, second).
func ccoreFlagsGoGo(f *ccoreFlagFacts, a, b *g.Node, ed *bindtest.Edit) {
	f.note(a.HasChanges(), b.HasChanges(), a.StartByte(), a.EndByte(), ed)
	n := a.ChildCount()
	if n != b.ChildCount() {
		f.shapeMismatch++
		return
	}
	for i := 0; i < n; i++ {
		ccoreFlagsGoGo(f, a.Child(i), b.Child(i), ed)
	}
}

func (f *ccoreFlagFacts) report(set, pair, when string) {
	fmt.Printf("CCFLAGFACTS set=%s pair=%s when=%s nodes=%d shape_mismatch=%d first_set=%d second_set=%d first_only=%d second_only=%d", set, pair, when, f.nodes, f.shapeMismatch, f.aSet, f.bSet, f.aOnly, f.bOnly)
	keys := make([]string, 0, len(f.byClass))
	for k := range f.byClass {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf(" %s=%d", strings.ReplaceAll(k, "/", "."), f.byClass[k])
	}
	fmt.Println()
}

// ccoreChainProbe plays the versions as one edit chain (a fresh parse of versions[0], then
// an edit and an incremental reparse per version) on C, on the route and on the present
// engine, and returns the changed ranges of the last step. ok is false when a parse has an
// error or fails, (a version with a syntax error is allowed: the sessions have them).
func ccoreChainProbe(cp *sitter.Parser, lang *g.Language, route, present *g.Parser, versions [][]byte) (routeR, presentR, cR, cFreshR [][2]uint32, ok bool) {
	last := len(versions) - 1
	cTree := cp.Parse(versions[0], nil)
	var trees [2]*g.Tree
	for i, p := range []*g.Parser{route, present} {
		tr, err := p.Parse(versions[0])
		if err != nil || tr == nil {
			cTree.Close()
			return nil, nil, nil, nil, false
		}
		trees[i] = tr
	}
	for k := 1; k <= last; k++ {
		e := ccoreDiffEdit(versions[k-1], versions[k])
		gedit := g.InputEdit{
			StartByte: e.StartByte, OldEndByte: e.OldEndByte, NewEndByte: e.NewEndByte,
			StartPoint:  g.Point{Row: e.StartRow, Column: e.StartCol},
			OldEndPoint: g.Point{Row: e.OldEndRow, Column: e.OldEndCol},
			NewEndPoint: g.Point{Row: e.NewEndRow, Column: e.NewEndCol},
		}
		cTree.Edit(ccoreSitterEdit(e))
		var cFresh [][2]uint32
		if k == last { // C with a history-free old tree: a fresh parse of the previous version
			fo := cp.Parse(versions[k-1], nil)
			fo.Edit(ccoreSitterEdit(e))
			fn := cp.Parse(versions[k], fo)
			cFresh = ccoreCRanges(fo.ChangedRanges(fn))
			fn.Close()
			fo.Close()
		}
		cn := cp.Parse(versions[k], cTree)
		if k == last {
			cR, cFreshR = ccoreCRanges(cTree.ChangedRanges(cn)), cFresh
		}
		cTree.Close()
		cTree = cn
		for i, p := range []*g.Parser{route, present} {
			trees[i].Edit(gedit)
			next, err := p.ParseIncremental(versions[k], trees[i])
			if err != nil || next == nil {
				cTree.Close()
				return nil, nil, nil, nil, false
			}
			if k == last {
				r := ccoreGoRanges(g.DiffChangedRanges(trees[i], next))
				if i == 0 {
					routeR = r
				} else {
					presentR = r
				}
			}
			if next != trees[i] {
				trees[i].Release()
			}
			trees[i] = next
		}
	}
	cTree.Close()
	trees[0].Release()
	trees[1].Release()
	return routeR, presentR, cR, cFreshR, true
}

// TestCcoreRouteRangeMissReduce finds the steps of a session where the route's changed
// ranges miss a byte that C reports, and reduces the first such step: first the history (the
// latest step j such that the chain from version j still misses at the step), then the lines
// before the first and after the last edited line (CCORE_RANGE_REDUCE=<lang>-session).
func TestCcoreRouteRangeMissReduce(t *testing.T) {
	set := os.Getenv("CCORE_RANGE_REDUCE")
	if set == "" {
		t.Skip("set CCORE_RANGE_REDUCE")
	}
	// Unified views: CCORE_VIEWS=0 is unsupported; this diagnostic exercises unified views.
	defer ccoreRouteCertify(t)()
	langName := strings.TrimSuffix(set, "-session")
	lang := grammars.DetectLanguageByName(langName).Language()
	cLang, err := ParityCLanguage(langName)
	if err != nil {
		t.Fatal(err)
	}
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	route := g.NewParser(lang)
	present := g.NewParser(lang)
	misses := func(vs [][]byte) bool {
		r, _, c, _, ok := ccoreChainProbe(cp, lang, route, present, vs)
		return ok && ccoreRelation(r, c) == ccoreRelMisses
	}
	found := 0
	for _, chain := range ccoreIncChains(t, set) {
		var versions [][]byte
		for _, st := range chain {
			versions = append(versions, st.src)
		}
		for i := 1; i < len(chain); i++ {
			if !misses(versions[:i+1]) {
				continue
			}
			found++
			r, pr, c, cf, _ := ccoreChainProbe(cp, lang, route, present, versions[:i+1])
			e := chain[i].edit
			fmt.Printf("CCRANGEMISS set=%s step=%s edit=[%d,%d)->[%d,%d) route=[%s] present=[%s] c=[%s] c_with_fresh_old_tree=[%s] route_vs_c_fresh=%s\n", set, chain[i].id, e.StartByte, e.OldEndByte, e.StartByte, e.NewEndByte, ccoreShowRanges(r), ccoreShowRanges(pr), ccoreShowRanges(c), ccoreShowRanges(cf), ccoreRelation(r, cf))
			if found > 1 {
				continue
			}
			// 1. the shortest history
			j := i - 1
			for j-1 >= 0 && !misses(versions[j:i+1]) {
				j--
			}
			hist := versions[j : i+1]
			fmt.Printf("CCRANGEHISTORY set=%s step=%s shortest_history_start=version%d edits_in_history=%d\n", set, chain[i].id, j, len(hist)-1)
			// 2. the lines before the first and after the last edit, common to all versions in the history
			base := strings.SplitAfter(string(hist[0]), "\n")
			pre, suf := len(base), len(base)
			for _, v := range hist[1:] {
				ls := strings.SplitAfter(string(v), "\n")
				k := 0
				for k < len(base) && k < len(ls) && base[k] == ls[k] {
					k++
				}
				pre = min(pre, k)
				k = 0
				for k < len(base)-pre && k < len(ls)-pre && base[len(base)-1-k] == ls[len(ls)-1-k] {
					k++
				}
				suf = min(suf, k)
			}
			total := pre + suf
			keep := make([]bool, total)
			for k := range keep {
				keep[k] = true
			}
			build := func() [][]byte {
				out := make([][]byte, len(hist))
				for vi, v := range hist {
					ls := strings.SplitAfter(string(v), "\n")
					var b strings.Builder
					for k := 0; k < pre; k++ {
						if keep[k] {
							b.WriteString(ls[k])
						}
					}
					for k := pre; k < len(ls)-suf; k++ {
						b.WriteString(ls[k])
					}
					for k := 0; k < suf; k++ {
						if keep[pre+k] {
							b.WriteString(ls[len(ls)-suf+k])
						}
					}
					out[vi] = []byte(b.String())
				}
				return out
			}
			for size := (total + 1) / 2; size >= 1; size /= 2 {
				for start := 0; start < total; start += size {
					saved := append([]bool(nil), keep...)
					for k := start; k < start+size && k < total; k++ {
						keep[k] = false
					}
					if !misses(build()) {
						copy(keep, saved)
					}
				}
				if size == 1 {
					break
				}
			}
			vs := build()
			r2, pr2, c2, cf2, _ := ccoreChainProbe(cp, lang, route, present, vs)
			fmt.Printf("CCRANGEMINIMAL set=%s step=%s versions=%d first_version_bytes=%d route=[%s] present=[%s] c=[%s] c_with_fresh_old_tree=[%s]\n", set, chain[i].id, len(vs), len(vs[0]), ccoreShowRanges(r2), ccoreShowRanges(pr2), ccoreShowRanges(c2), ccoreShowRanges(cf2))
			for vi, v := range vs {
				fmt.Printf("CCRANGEMINIMAL-VERSION %d %q\n", vi, v)
			}
		}
	}
	fmt.Printf("CCRANGEMISSCOUNT set=%s steps_missing=%d\n", set, found)
}

// counts summarizes the range comparisons for a session.
func (f *ccoreRangeFacts) counts() map[string]string {
	n := func(k string) string { return fmt.Sprint(f.rel[k]) }
	miss := "none"
	if len(f.missSteps) > 0 {
		miss = strings.Join(f.missSteps, "+")
	}
	return map[string]string{
		"steps":  fmt.Sprint(f.steps),
		"c_same": n("route_vs_c/" + ccoreRelSame), "c_larger": n("route_vs_c/" + ccoreRelLarger), "c_misses": n("route_vs_c/" + ccoreRelMisses),
		"c_miss_steps": miss,
		"p_same":       n("route_vs_present/" + ccoreRelSame), "p_larger": n("route_vs_present/" + ccoreRelLarger), "p_misses": n("route_vs_present/" + ccoreRelMisses),
		"pc_same": n("present_vs_c/" + ccoreRelSame), "pc_larger": n("present_vs_c/" + ccoreRelLarger), "pc_misses": n("present_vs_c/" + ccoreRelMisses),
	}
}

// ccoreCheckListed requires the route's answers to match C.
func ccoreCheckListed(t testing.TB, kind, lang string, got map[string]string) {
	t.Helper()
	keys := []string{"c_larger", "c_misses"}
	if kind == "flags" {
		keys = []string{"set_only_in_c", "set_only_in_route", "after_reparse_set"}
	}
	for _, key := range keys {
		if got[key] != "0" {
			t.Errorf("%s %s: %s=%s differs from C", kind, lang, key, got[key])
		}
	}
}

// Compare changed ranges on an input with an indentation edit.
func TestCcoreKnownDifferenceDiffChangedRangesMissesBytesThatCReports(t *testing.T) {
	if os.Getenv("CCORE_LANG") != "python" {
		t.Skip("set CCORE_LANG=python")
	}
	// Unified views: CCORE_VIEWS=0 is unsupported; this diagnostic exercises unified views.
	defer ccoreRouteCertify(t)()
	lang := grammars.DetectLanguageByName("python").Language()
	cLang, err := ParityCLanguage("python")
	if err != nil {
		t.Fatal(err)
	}
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	route := g.NewParser(lang)
	present := g.NewParser(lang)
	oldSrc := []byte("        writer = DecodeMapWriter(fpx \"cp949ext\", uhcdecmap)\n        writer.updat_decodxe_map(UHCL1_C1, UHCL1_C2)\n")
	newSrc := []byte("        writer = DecodeMapWriter(fpx \"cp949ext\", uhcdecmap)\n       xwriter.updat_decodxe_map(UHCL1_C1, UHCL1_C2)\n")
	r, p, c, _, ok := ccoreChainProbe(cp, lang, route, present, [][]byte{oldSrc, newSrc})
	if !ok {
		t.Fatal("probe failed")
	}
	ccoreRequirePositive(t, "ranges on the 113-byte input", len(c))
	fmt.Printf("CCRANGEDOC route=[%s] present=[%s] c=[%s]\n", ccoreShowRanges(r), ccoreShowRanges(p), ccoreShowRanges(c))
	if !ccoreSameRangeLists(r, p) {
		t.Errorf("the route's ranges [%s] differ from the present engine's [%s]: the miss is no longer shared", ccoreShowRanges(r), ccoreShowRanges(p))
	}
	if ccoreRelation(r, c) != ccoreRelSame {
		t.Errorf("the route's ranges [%s] differ from C's [%s]", ccoreShowRanges(r), ccoreShowRanges(c))
	}
	ccoreCount("TestCcoreKnownDifferenceDiffChangedRangesMissesBytesThatCReports", "python-known-range", 1)
}

// TestCcoreRouteOverlayPaddingEditsMatchC is a C-differential for the
// overlay padding predicate (A2-3): when a core edit is refused (or the
// tree otherwise falls back to treeEditOverlay), editHitsPadding in
// internal/engine/tree.go decides whether an edit ending at or before a
// node's first byte still marks that node through its padding. C's rule
// is C/subtree.c:781-805: a child is processed unless its padded start
// (child_left) is after the edit's old end, or equals the old end while
// the child is non-empty and is not the first child (plus column rules).
// The old Go predicate also required the edit to start at or after the
// padding start, which C does not, and it included the oldEnd ==
// padded-start boundary C breaks on.
//
// Route for every case below (a-g on both inputs, plus h/i on the
// leading-padding input, j on the no-leading-padding JSON input, and
// the custom v/m/k shapes): a fresh core tree is
// parsed, its root is wrapped with NewTree, and the edit is applied with
// Tree.Edit on the wrapper. Tree.Edit then takes its borrowed-root
// branch -- the same fallback as a refused core edit -- sets the owner
// broken, and calls applyOverlayEdit (includePadding=true), the only
// entry that consults editHitsPadding. Node.Edit is deliberately not
// used: it calls applyOverlayNodeEdit (includePadding=false), so the
// predicate would never run and inside-padding cases would differ for
// an unrelated reason. Each case also asserts the parse was served by
// the core route (bind.RouteCounters), so a language that falls back to
// the legacy engine fails here instead of comparing the wrong route.
//
// Shapes are relative to P (the first padding byte before the target
// token "2", i.e. right after the "," token) and S (the token's first
// byte): a/b start in the "," token and end inside the padding (same
// length, growing, shrinking -- the suspected A2-3 divergence); c starts
// and ends inside the padding; d ends exactly at S; e inserts exactly
// at P; f inserts exactly at S; g deletes the whole padding. c/d/f/g
// are the controls where the predicate and C should agree; e probes the
// oldEnd == padded-start boundary for a non-first child. A third JSON
// input starting with padding ("  [1, 2]") probes the same boundary for
// a first child: h inserts purely at byte 0 and i replaces [0,1), so the
// root's first child (whose padded start is 0) is reached even though
// the old end equals its padded start. A fourth JSON input with no
// leading padding (`{"a": 1}`) probes the same boundary without padding:
// j inserts purely at byte 0 and C marks the document, the object and
// the first brace. The remaining custom inputs are first-visible-child
// cases where a hidden or invisible raw sibling makes C stop before the
// visible node (C/subtree.c:793-805 at a raw level): v replaces [2,3)
// and inserts at byte 3 in vhdl "-- comment\n" (comment_content sits
// behind the hidden _line_comment_start), m replaces [5,6) in
// markdown_inline "hello **world**\n" (strong_emphasis behind hidden
// _inline wrappers), and k inserts at byte 0 in haskell (header behind
// two zero-size hidden _token1 children). Each case compares every node's
// HasChanges flag and byte range with C after the edit, before any
// reparse, and fails per differing node.
//
// A separate root_end_sweep block below sweeps no-op, a byte no-op
// with differing points, one-byte replacement, insertion and
// deletion edits starting at or after the
// end of three small JSON documents (one with trailing whitespace,
// and "[1, 2] [3]   " parsed with the included range [0,6) on both
// sides, whose root ends well before the document does, so its
// interesting starts lie inside the document) and compares every
// node's HasChanges flag and byte range with C, before any reparse,
// reusing the same comparison as the padding shapes. Because the
// sweep spans offsets inside, exactly at, and past the root's end
// plus lookahead, it covers the C/subtree.c:715-716 boundary against
// the pinned C runtime: a real edit at exactly that end still marks
// the root, a no-op there does not, and any edit past it is dropped.
// The block also records C's root HasChanges per comparison and
// fails unless, for every input, some start has C marking the root
// for a real edit while not marking it for the no-op at the same
// start, so the sweep is proven to reach that boundary.
func TestCcoreRouteOverlayPaddingEditsMatchC(t *testing.T) {
	defer ccoreRouteCertify(t)()

	type padShape struct {
		name   string
		start  int
		oldEnd int
		repl   string
	}
	type padInput struct {
		name     string
		langName string
		src      []byte
		padStart int
		tokStart int
		leading  bool
		// custom inputs carry explicit shapes and no padding geometry:
		// padStart/tokStart are unused for them.
		custom bool
		shapes []padShape
	}
	shapesFor := func(p, s int) []padShape {
		return []padShape{
			{name: "a_starts_in_prev_token_ends_in_padding_same_length", start: p - 1, oldEnd: p + 1, repl: ",\t"},
			{name: "b_starts_in_prev_token_ends_in_padding_growing", start: p - 1, oldEnd: p + 1, repl: ",\t\t"},
			{name: "b_starts_in_prev_token_ends_in_padding_shrinking", start: p - 1, oldEnd: p + 1, repl: ","},
			{name: "c_starts_and_ends_inside_padding", start: p, oldEnd: p + 2, repl: "\t "},
			{name: "d_ends_at_next_token_start", start: p, oldEnd: s, repl: strings.Repeat("\t", s-p)},
			{name: "e_pure_insertion_at_padding_start", start: p, oldEnd: p, repl: " "},
			{name: "f_pure_insertion_at_next_token_start", start: s, oldEnd: s, repl: " "},
			{name: "g_deletion_of_whole_padding", start: p, oldEnd: s, repl: ""},
		}
	}
	inputs := []padInput{
		{name: "json", langName: "json", src: []byte("[1,   2,  3]"), padStart: 3, tokStart: 6},
		{name: "javascript", langName: "javascript", src: []byte("foo(1,\n    2,  3)\n"), padStart: 6, tokStart: 11},
		{name: "json_leading_padding", langName: "json", src: []byte("  [1, 2]"), padStart: 0, tokStart: 2, leading: true, shapes: []padShape{
			{name: "h_pure_insertion_at_byte_0", start: 0, oldEnd: 0, repl: " "},
			{name: "i_edit_first_byte", start: 0, oldEnd: 1, repl: " "},
		}},
		{name: "json_no_leading_padding", langName: "json", src: []byte(`{"a": 1}`), custom: true, shapes: []padShape{
			{name: "j_pure_insertion_at_byte_0", start: 0, oldEnd: 0, repl: " "},
		}},
		{name: "vhdl", langName: "vhdl", src: []byte("-- comment\n"), custom: true, shapes: []padShape{
			{name: "v_repl_2_3", start: 2, oldEnd: 3, repl: " "},
			{name: "v_ins_3_3", start: 3, oldEnd: 3, repl: " "},
		}},
		{name: "markdown_inline", langName: "markdown_inline", src: []byte("hello **world**\n"), custom: true, shapes: []padShape{
			{name: "m_repl_5_6", start: 5, oldEnd: 6, repl: " "},
		}},
		{name: "haskell", langName: "haskell", src: []byte("module Main where\nimport Data.List\nmain :: IO ()\nmain = putStrLn \"hello\""), custom: true, shapes: []padShape{
			{name: "k_ins_0_0", start: 0, oldEnd: 0, repl: " "},
		}},
	}
	// compareOverlayEdit walks goTree and cTree in lockstep after an
	// edit, failing per node whose HasChanges flag or byte range
	// differs, and cross-checks the walk against ccoreFlagsGoC. It
	// returns the number of nodes compared.
	compareOverlayEdit := func(t *testing.T, name, countName string, lang *g.Language, e *bindtest.Edit, src []byte, goTree *g.Tree, cTree *sitter.Tree) int {
		t.Helper()
		nodes, flagDiffs, shapeDiffs := 0, 0, 0
		var walk func(gn *g.Node, cn *sitter.Node, path string)
		walk = func(gn *g.Node, cn *sitter.Node, path string) {
			if gn == nil || cn == nil {
				shapeDiffs++
				t.Errorf("%s %s: nil node go=%v c=%v (edit [%d,%d)->%d)", name, path, gn, cn, e.StartByte, e.OldEndByte, e.NewEndByte)
				return
			}
			nodes++
			if gn.HasChanges() != cn.HasChanges() {
				flagDiffs++
				t.Errorf("%s %s node go %q [%d,%d) c %q [%d,%d): HasChanges go=%t c=%t (edit [%d,%d)->%d src=%q)", name, path, gn.Type(lang), gn.StartByte(), gn.EndByte(), cn.Kind(), cn.StartByte(), cn.EndByte(), gn.HasChanges(), cn.HasChanges(), e.StartByte, e.OldEndByte, e.NewEndByte, src)
			}
			if uint(gn.StartByte()) != cn.StartByte() || uint(gn.EndByte()) != cn.EndByte() {
				t.Errorf("%s %s node go %q [%d,%d) c %q [%d,%d): byte range differs, HasChanges go=%t c=%t (edit [%d,%d)->%d src=%q)", name, path, gn.Type(lang), gn.StartByte(), gn.EndByte(), cn.Kind(), cn.StartByte(), cn.EndByte(), gn.HasChanges(), cn.HasChanges(), e.StartByte, e.OldEndByte, e.NewEndByte, src)
			}
			n := gn.ChildCount()
			if n != int(cn.ChildCount()) {
				shapeDiffs++
				t.Errorf("%s %s node go %q [%d,%d) c %q [%d,%d): child count go=%d c=%d HasChanges go=%t c=%t (edit [%d,%d)->%d src=%q)", name, path, gn.Type(lang), gn.StartByte(), gn.EndByte(), cn.Kind(), cn.StartByte(), cn.EndByte(), n, cn.ChildCount(), gn.HasChanges(), cn.HasChanges(), e.StartByte, e.OldEndByte, e.NewEndByte, src)
			} else {
				for i := 0; i < n; i++ {
					walk(gn.Child(i), cn.Child(uint(i)), fmt.Sprintf("%s/%d", path, i))
				}
			}
		}
		walk(goTree.RootNode(), cTree.RootNode(), "root")
		ccoreRequirePositive(t, name+" compared nodes", nodes)
		facts := newCcoreFlagFacts()
		ccoreFlagsGoC(facts, goTree.RootNode(), cTree.RootNode(), e)
		if facts.nodes != nodes || facts.aOnly+facts.bOnly != flagDiffs || facts.shapeMismatch != shapeDiffs {
			t.Errorf("%s: ccoreFlagsGoC counted nodes=%d flagDiffs=%d shapeMismatch=%d, walk counted nodes=%d flagDiffs=%d shapeDiffs=%d", name, facts.nodes, facts.aOnly+facts.bOnly, facts.shapeMismatch, nodes, flagDiffs, shapeDiffs)
		}
		ccoreCount("TestCcoreRouteOverlayPaddingEditsMatchC", countName, nodes)
		return nodes
	}
	for _, in := range inputs {
		t.Run(in.name, func(t *testing.T) {
			src := in.src
			if !in.custom {
				if (!in.leading && in.padStart <= 0) || in.tokStart <= in.padStart || in.tokStart >= len(src) {
					t.Fatalf("%s: bad padding setup padStart=%d tokStart=%d src=%q", in.name, in.padStart, in.tokStart, src)
				}
				if in.leading {
					if src[in.tokStart] != '[' {
						t.Fatalf("%s: setup tokStart=%d does not point at '[': padStart=%d tokStart=%d src=%q", in.name, in.tokStart, in.padStart, in.tokStart, src)
					}
				} else if src[in.padStart-1] != ',' || src[in.tokStart] != '2' {
					t.Fatalf("%s: setup indices do not bracket the padding before '2': padStart=%d tokStart=%d src=%q", in.name, in.padStart, in.tokStart, src)
				}
				for i := in.padStart; i < in.tokStart; i++ {
					if src[i] != ' ' && src[i] != '\t' && src[i] != '\n' {
						t.Fatalf("%s: byte %d of supposed padding is %q, want whitespace (src=%q)", in.name, i, src[i], src)
					}
				}
			}
			langName := in.langName
			if langName == "" {
				langName = in.name
			}
			entry := grammars.DetectLanguageByName(langName)
			if entry == nil {
				t.Fatalf("%s: no language by that name", langName)
			}
			lang := entry.Language()
			cLang, err := ParityCLanguage(langName)
			if err != nil {
				t.Fatal(err)
			}
			cp := sitter.NewParser()
			defer cp.Close()
			if err := cp.SetLanguage(cLang); err != nil {
				t.Fatal(err)
			}
			gp := g.NewParser(lang)
			checked := 0
			shapes := in.shapes
			if shapes == nil {
				shapes = shapesFor(in.padStart, in.tokStart)
			}
			for _, sh := range shapes {
				t.Run(sh.name, func(t *testing.T) {
					if sh.start < 0 || sh.oldEnd < sh.start || (!in.custom && sh.oldEnd > in.tokStart) || sh.oldEnd > len(src) {
						t.Fatalf("%s/%s: bad edit [%d,%d) repl=%q (padStart=%d tokStart=%d src=%q)", in.name, sh.name, sh.start, sh.oldEnd, sh.repl, in.padStart, in.tokStart, src)
					}
					switch {
					case strings.HasPrefix(sh.name, "a_"), strings.HasPrefix(sh.name, "b_"):
						if !(sh.start < in.padStart && sh.oldEnd > in.padStart && sh.oldEnd < in.tokStart) {
							t.Fatalf("%s/%s: a/b shape must start in the previous token and end inside the padding, got [%d,%d) padStart=%d tokStart=%d", in.name, sh.name, sh.start, sh.oldEnd, in.padStart, in.tokStart)
						}
					case strings.HasPrefix(sh.name, "c_"):
						if !(sh.start >= in.padStart && sh.oldEnd > sh.start && sh.oldEnd < in.tokStart) {
							t.Fatalf("%s/%s: c shape must start and end inside the padding, got [%d,%d) padStart=%d tokStart=%d", in.name, sh.name, sh.start, sh.oldEnd, in.padStart, in.tokStart)
						}
					case strings.HasPrefix(sh.name, "d_"), strings.HasPrefix(sh.name, "g_"):
						if !(sh.oldEnd == in.tokStart && sh.start >= in.padStart && sh.start < sh.oldEnd) {
							t.Fatalf("%s/%s: d/g shape must end at the next token's first byte, got [%d,%d) padStart=%d tokStart=%d", in.name, sh.name, sh.start, sh.oldEnd, in.padStart, in.tokStart)
						}
					case strings.HasPrefix(sh.name, "e_"):
						if !(sh.start == sh.oldEnd && sh.start == in.padStart) {
							t.Fatalf("%s/%s: e shape must be a pure insertion at the padding start, got [%d,%d) padStart=%d", in.name, sh.name, sh.start, sh.oldEnd, in.padStart)
						}
					case strings.HasPrefix(sh.name, "f_"):
						if !(sh.start == sh.oldEnd && sh.start == in.tokStart) {
							t.Fatalf("%s/%s: f shape must be a pure insertion at the next token's first byte, got [%d,%d) tokStart=%d", in.name, sh.name, sh.start, sh.oldEnd, in.tokStart)
						}
					case strings.HasPrefix(sh.name, "h_"):
						if !(sh.start == 0 && sh.oldEnd == 0 && in.leading && in.padStart == 0) {
							t.Fatalf("%s/%s: h shape must be a pure insertion at byte 0 of a leading-padding input, got [%d,%d) padStart=%d leading=%t", in.name, sh.name, sh.start, sh.oldEnd, in.padStart, in.leading)
						}
					case strings.HasPrefix(sh.name, "i_"):
						if !(sh.start == 0 && sh.oldEnd == 1 && in.leading && in.padStart == 0) {
							t.Fatalf("%s/%s: i shape must edit [0,1) of a leading-padding input, got [%d,%d) padStart=%d leading=%t", in.name, sh.name, sh.start, sh.oldEnd, in.padStart, in.leading)
						}
					case strings.HasPrefix(sh.name, "j_"):
						if !(sh.start == 0 && sh.oldEnd == 0 && in.custom && src[0] == '{') {
							t.Fatalf("%s/%s: j shape must be a pure insertion at byte 0 of the no-leading-padding JSON input, got [%d,%d) src=%q", in.name, sh.name, sh.start, sh.oldEnd, src)
						}
					case strings.HasPrefix(sh.name, "v_"):
						if !((sh.start == 2 && sh.oldEnd == 3) || (sh.start == 3 && sh.oldEnd == 3)) {
							t.Fatalf("%s/%s: v shape must edit [2,3) or insert at byte 3 of the vhdl input, got [%d,%d)", in.name, sh.name, sh.start, sh.oldEnd)
						}
					case strings.HasPrefix(sh.name, "m_"):
						if !(sh.start == 5 && sh.oldEnd == 6) {
							t.Fatalf("%s/%s: m shape must edit [5,6) of the markdown_inline input, got [%d,%d)", in.name, sh.name, sh.start, sh.oldEnd)
						}
					case strings.HasPrefix(sh.name, "k_"):
						if !(sh.start == 0 && sh.oldEnd == 0) {
							t.Fatalf("%s/%s: k shape must be a pure insertion at byte 0 of the haskell input, got [%d,%d)", in.name, sh.name, sh.start, sh.oldEnd)
						}
					}
					newSrc := make([]byte, 0, len(src)-(sh.oldEnd-sh.start)+len(sh.repl))
					newSrc = append(newSrc, src[:sh.start]...)
					newSrc = append(newSrc, sh.repl...)
					newSrc = append(newSrc, src[sh.oldEnd:]...)
					newEnd := sh.start + len(sh.repl)
					sr, sc := ccorePointAt(src, sh.start)
					er, ec := ccorePointAt(src, sh.oldEnd)
					nr, nc := ccorePointAt(newSrc, newEnd)
					e := &bindtest.Edit{
						StartByte: uint32(sh.start), OldEndByte: uint32(sh.oldEnd), NewEndByte: uint32(newEnd),
						StartRow: sr, StartCol: sc, OldEndRow: er, OldEndCol: ec, NewEndRow: nr, NewEndCol: nc,
					}
					gedit := g.InputEdit{
						StartByte: e.StartByte, OldEndByte: e.OldEndByte, NewEndByte: e.NewEndByte,
						StartPoint: g.Point{Row: sr, Column: sc}, OldEndPoint: g.Point{Row: er, Column: ec}, NewEndPoint: g.Point{Row: nr, Column: nc},
					}
					_, fresh0, incr0 := bind.RouteCounters()
					gt, err := gp.Parse(src)
					if err != nil || gt == nil {
						t.Fatalf("%s/%s: Go parse: %v", in.name, sh.name, err)
					}
					defer gt.Release()
					_, fresh1, incr1 := bind.RouteCounters()
					if fresh1+incr1 <= fresh0+incr0 {
						t.Fatalf("%s/%s: parse not served by the core route (fresh %d->%d incr %d->%d); overlay route not exercised", in.name, sh.name, fresh0, fresh1, incr0, incr1)
					}
					if gt.RootNode() == nil || gt.RootNode().HasError() {
						t.Fatalf("%s/%s: setup: Go tree has an error root for %q", in.name, sh.name, src)
					}
					ct := cp.Parse(src, nil)
					if ct == nil {
						t.Fatalf("%s/%s: C parse returned nil", in.name, sh.name)
					}
					defer ct.Close()
					if ct.RootNode() == nil || ct.RootNode().HasError() {
						t.Fatalf("%s/%s: setup: C tree has an error root for %q", in.name, sh.name, src)
					}
					// Overlay route for this case (all shapes a-i alike):
					// Tree.Edit on the NewTree-wrapped borrowed core root
					// falls back to applyOverlayEdit (includePadding=true);
					// see the route note on the test above.
					overlayTree := g.NewTree(gt.RootNode(), src, lang)
					defer overlayTree.Release()
					ct.Edit(ccoreSitterEdit(e))
					overlayTree.Edit(gedit)

					checked += compareOverlayEdit(t, in.name+"/"+sh.name, in.name+"-overlay-padding/"+sh.name, lang, e, newSrc, overlayTree, ct)
				})
			}
			ccoreRequirePositive(t, in.name+" overlay padding compared nodes", checked)
		})
	}

	// Root-end sweep: edits that start at or after the end of the
	// document, against the same overlay route and comparison as the
	// padding shapes above. The root's lookahead is not visible here,
	// so the sweep covers every start from len(src)-1 (inside the
	// root) to len(src)+4 (past any plausible end+lookahead): one of
	// those starts is exactly end = root size + lookahead
	// (C/subtree.c:715-716), where C still marks the root for a real
	// edit but drops a no-op, and past which C drops either edit. The
	// trees are compared before any reparse and neither edit changes
	// the source length, so no edited text is built -- the shape
	// loop's src[:start]/src[oldEnd:] slicing would go out of range
	// past the end. Go's public Tree.Edit reaches this route through
	// its borrowed-root branch (internal/engine/tree.go:3693-3701:
	// broken owner, applyOverlayEdit), which applies the edit
	// arithmetically to overlay spans with no bounds clamp,
	// rejection, or source slicing, so past-the-end edits are
	// accepted as-is.
	t.Run("root_end_sweep", func(t *testing.T) {
		const langName = "json"
		sweepInputs := []struct {
			name     string
			src      []byte
			included []g.Range
			starts   []int
		}{
			{name: "json", src: []byte("[1, 2]"), starts: []int{5, 6, 7, 8, 9, 10}},
			{name: "json_trailing_whitespace", src: []byte("[1, 2]  \n"), starts: []int{8, 9, 10, 11, 12, 13}},
			{
				name: "json_included",
				src:  []byte("[1, 2] [3]   "),
				// Included range [0,6) on both parsers below, as
				// in the reviewer's json_included probe: the C
				// root is [0,6) with lookahead 1, so start 7
				// (inside the 13-byte document) is the
				// end-plus-lookahead boundary.
				included: []g.Range{{StartByte: 0, EndByte: 6, StartPoint: g.Point{}, EndPoint: g.Point{Row: 0, Column: 6}}},
				starts:   []int{5, 6, 7, 8, 9, 10},
			},
		}
		// Five shapes at every start, relative to the start: a
		// no-op, a byte no-op whose new end point differs by one
		// column, a one-byte replacement, a one-byte insertion
		// (old end == start, new end == start+1) and a one-byte
		// deletion (old end == start+1, new end == start). The
		// insertion and deletion shapes go through the general
		// applyOverlayEditOverlap branch, not the single-byte
		// replacement branch.
		sweepShapes := []struct {
			name         string
			oldDelta     int
			newDelta     int
			pointsDiffer bool
		}{
			{name: "noop", oldDelta: 0, newDelta: 0},
			{name: "noop_points_differ", oldDelta: 0, newDelta: 0, pointsDiffer: true},
			{name: "one_byte_replacement", oldDelta: 1, newDelta: 1},
			{name: "insertion", oldDelta: 0, newDelta: 1},
			{name: "deletion", oldDelta: 1, newDelta: 0},
		}
		compared := 0
		// cRootChanged[input][start][shape] is C's root HasChanges
		// for that comparison, recorded while the sweep runs and
		// asserted after it (see the boundary witness below).
		cRootChanged := map[string]map[int]map[string]bool{}
		for _, in := range sweepInputs {
			src := in.src
			entry := grammars.DetectLanguageByName(langName)
			if entry == nil {
				t.Fatalf("%s: no language by that name", langName)
			}
			lang := entry.Language()
			if lang == nil {
				t.Fatalf("%s: language entry has no language", langName)
			}
			cLang, err := ParityCLanguage(langName)
			if err != nil {
				t.Fatal(err)
			}
			cp := sitter.NewParser()
			defer cp.Close()
			if err := cp.SetLanguage(cLang); err != nil {
				t.Fatal(err)
			}
			gp := g.NewParser(lang)
			if len(in.included) > 0 {
				gp.SetIncludedRanges(in.included)
				var cRanges []sitter.Range
				for _, r := range in.included {
					cRanges = append(cRanges, sitter.Range{
						StartByte:  uint(r.StartByte),
						EndByte:    uint(r.EndByte),
						StartPoint: sitter.Point{Row: uint(r.StartPoint.Row), Column: uint(r.StartPoint.Column)},
						EndPoint:   sitter.Point{Row: uint(r.EndPoint.Row), Column: uint(r.EndPoint.Column)},
					})
				}
				if err := cp.SetIncludedRanges(cRanges); err != nil {
					t.Fatal(err)
				}
			}
			// pointAt maps a byte offset to a point: row 0, column =
			// offset, up to the first newline; past the end of src
			// the column is extended on the last row by the
			// overshoot. Points past the end are synthetic; C and
			// Go receive identical edit structs.
			pointAt := func(off int) (uint32, uint32) {
				var row, col uint32
				for i := 0; i < off && i < len(src); i++ {
					if src[i] == '\n' {
						row++
						col = 0
					} else {
						col++
					}
				}
				if off > len(src) {
					col += uint32(off - len(src))
				}
				return row, col
			}
			for _, start := range in.starts {
				for _, shape := range sweepShapes {
					ed := struct {
						name         string
						oldEnd       int
						newEnd       int
						pointsDiffer bool
					}{name: shape.name, oldEnd: start + shape.oldDelta, newEnd: start + shape.newDelta, pointsDiffer: shape.pointsDiffer}
					t.Run(fmt.Sprintf("%s/start_%d_%s", in.name, start, ed.name), func(t *testing.T) {
						sr, sc := pointAt(start)
						er, ec := pointAt(ed.oldEnd)
						nr, nc := pointAt(ed.newEnd)
						if ed.pointsDiffer {
							nc++
						}
						e := &bindtest.Edit{
							StartByte: uint32(start), OldEndByte: uint32(ed.oldEnd), NewEndByte: uint32(ed.newEnd),
							StartRow: sr, StartCol: sc, OldEndRow: er, OldEndCol: ec, NewEndRow: nr, NewEndCol: nc,
						}
						gedit := g.InputEdit{
							StartByte: e.StartByte, OldEndByte: e.OldEndByte, NewEndByte: e.NewEndByte,
							StartPoint: g.Point{Row: sr, Column: sc}, OldEndPoint: g.Point{Row: er, Column: ec}, NewEndPoint: g.Point{Row: nr, Column: nc},
						}
						_, fresh0, incr0 := bind.RouteCounters()
						gt, err := gp.Parse(src)
						if err != nil || gt == nil {
							t.Fatalf("%s/start_%d/%s: Go parse: %v", in.name, start, ed.name, err)
						}
						defer gt.Release()
						_, fresh1, incr1 := bind.RouteCounters()
						if fresh1+incr1 <= fresh0+incr0 {
							t.Fatalf("%s/start_%d/%s: parse not served by the core route (fresh %d->%d incr %d->%d); overlay route not exercised", in.name, start, ed.name, fresh0, fresh1, incr0, incr1)
						}
						if gt.RootNode() == nil || gt.RootNode().HasError() {
							t.Fatalf("%s/start_%d/%s: setup: Go tree has an error root for %q", in.name, start, ed.name, src)
						}
						ct := cp.Parse(src, nil)
						if ct == nil {
							t.Fatalf("%s/start_%d/%s: C parse returned nil", in.name, start, ed.name)
						}
						defer ct.Close()
						if ct.RootNode() == nil || ct.RootNode().HasError() {
							t.Fatalf("%s/start_%d/%s: setup: C tree has an error root for %q", in.name, start, ed.name, src)
						}
						// Same borrowed-root overlay route as the
						// padding shapes (see the route note on
						// the test above); Node.Edit is not used.
						overlayTree := g.NewTree(gt.RootNode(), src, lang)
						defer overlayTree.Release()
						ct.Edit(ccoreSitterEdit(e))
						overlayTree.Edit(gedit)
						// Record C's root HasChanges for the boundary
						// witness asserted after the sweep.
						byStart := cRootChanged[in.name]
						if byStart == nil {
							byStart = map[int]map[string]bool{}
							cRootChanged[in.name] = byStart
						}
						byShape := byStart[start]
						if byShape == nil {
							byShape = map[string]bool{}
							byStart[start] = byShape
						}
						byShape[ed.name] = ct.RootNode().HasChanges()
						caseName := fmt.Sprintf("%s/start_%d_%s", in.name, start, ed.name)
						countName := fmt.Sprintf("%s-root-end-sweep/start_%d_%s", in.name, start, ed.name)
						compareOverlayEdit(t, caseName, countName, lang, e, src, overlayTree, ct)
						compared++
					})
				}
			}
		}
		ccoreRequirePositive(t, "root_end_sweep compared edits", compared)
		want := 0
		for _, in := range sweepInputs {
			want += len(in.starts) * len(sweepShapes)
		}
		if compared != want {
			t.Fatalf("root_end_sweep: compared %d edits, want %d", compared, want)
		}
		// Boundary witness: for every input, some start must have C
		// marking the root for a real edit while not marking it for
		// the no-op at the same start (C/subtree.c:715-716). A real
		// edit here excludes both byte no-ops, "noop" and
		// "noop_points_differ": C's no-op test compares bytes only
		// (C/subtree.c:706), so differing end points alone do not
		// count. Without such a start the sweep never reached the
		// root's end plus lookahead, so it would pass while missing
		// the boundary.
		for _, in := range sweepInputs {
			witnessed := false
			for _, start := range in.starts {
				byShape := cRootChanged[in.name][start]
				noopChanged, ok := byShape["noop"]
				if !ok || noopChanged {
					continue
				}
				for _, shape := range sweepShapes {
					if shape.name != "noop" && !shape.pointsDiffer && byShape[shape.name] {
						witnessed = true
						break
					}
				}
				if witnessed {
					break
				}
			}
			if !witnessed {
				t.Fatalf("root_end_sweep: %s: no start where C marks the root for a real edit but not for the no-op at the same start; the sweep did not reach the root end plus lookahead", in.name)
			}
		}
	})
}
