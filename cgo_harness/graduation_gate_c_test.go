//go:build cgo && treesitter_c_parity

package cgoharness

// Graduation gate checks that need the pinned C runtime. scripts/graduation_gate.sh
// runs one grammar per process; GRAD_LANG names it. Census tests certify the
// grammar and select the candidate route. Other runs use the shipped route.
// Comparisons use pinned C and the present engine.
//
// A test prints one result line
//
//	GRADRESULT item=<n> status=<pass|fail|na> <numbers> first=<input or reason>
//
// and exits normally whether the item passed or not; the script decides what a
// failure does. A test fails (non-zero exit) only when it cannot run. A check
// that did not run prints status=na with the reason. The decline counters of a
// test are printed as GRADDECL so that the script can check them against
// cgo_harness/testdata/graduation_deny.txt.
//
// Items: 1 fresh equality with C, 2 invariants, 3 incremental equality with C
// (public tree and the core's records, which hold the token lookahead bytes),
// 5 reuse against C, 6 tokens against C and other counters against the present engine,
// 7 query results, 9 peak memory (child process), 10 time.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type gradCtx struct {
	name  string
	entry *grammars.LangEntry
	lang  *g.Language
	cLang *sitter.Language
	blob  string // SHA-256 of the grammar blob, hex
}

func gradCensus() bool { return os.Getenv("GRAD_CENSUS") == "1" }

func gradCertify(t *testing.T) func() {
	t.Helper()
	if gradCensus() {
		return ccoreRouteCertify(t)
	}
	if _, set := os.LookupEnv("CCORE_VIEWS"); set {
		t.Fatal("CCORE_VIEWS is for --report --census; the gate measures the default views switch")
	}
	return func() {}
}

func gradRun(t *testing.T) {
	fmt.Printf("GRADRUN test=%s census=%t views=%t\n", t.Name(), gradCensus(), ccoreViewsEnabled())
}

func gradLoad(t *testing.T) *gradCtx {
	t.Helper()
	return gradLoadArmCheck(t, true)
}

// gradLoadMeasured loads the language as gradLoad does but without the arm-check
// parses. Item 9 uses it in the measured child, after the prepare step has run
// the arm check in its own process.
func gradLoadMeasured(t *testing.T) *gradCtx {
	t.Helper()
	return gradLoadArmCheck(t, false)
}

func gradLoadArmCheck(t *testing.T, checkArm bool) *gradCtx {
	t.Helper()
	name := os.Getenv("GRAD_LANG")
	if name == "" {
		gradRun(t)
		t.Skip("set GRAD_LANG")
	}
	t.Cleanup(gradCertify(t))
	gradRun(t)
	gl, cl := ccoreLanguages(t, name)
	sum, _ := gl.GrammarBlobSHA256()
	c := &gradCtx{name: name, entry: grammars.DetectLanguageByName(name), lang: gl, cLang: cl, blob: fmt.Sprintf("%x", sum)}
	if checkArm {
		gradAssertDefaultArm(t, c)
	}
	gradErrReuseOn = gradErrReuse(gl)
	return c
}

// gradNeg reports whether the negative check for an item is on. GRAD_NEGATIVE=<item>
// makes one comparison of that item use a corrupted expectation; the item must then
// fail. The script's --negative option sets it.
func gradNeg(item int) bool { return os.Getenv("GRAD_NEGATIVE") == fmt.Sprint(item) }

func gradResult(item int, status, numbers, first string) {
	fmt.Printf("GRADRESULT item=%d status=%s views=%t %s first=%q\n", item, status, ccoreViewsEnabled(), numbers, first)
}

// gradReparse reparses and reports whether the core served the request. A route
// that serves a reparse as a fresh parse counts it in the fresh counter, one
// that reuses the old tree in the incremental counter; either is a served reparse.
func gradReparse(p *g.Parser, src []byte, old *g.Tree) (*g.Tree, bool, error) {
	_, _, i0 := bind.RouteCounters()
	tree, err := p.ParseIncremental(src, old)
	_, _, i1 := bind.RouteCounters()
	return tree, i1 > i0, err
}

// gradService records the route's decision for each edited reparse.
type gradService struct {
	incremental, fresh, invalid int
	reasons                     map[string]int64
	first                       string
}

func (s *gradService) begin() (map[string]int64, int64, int64) {
	_, f, i := bind.RouteCounters()
	return bind.IncrFallbacks(), f, i
}

// gradErrReuseOn says that the certificate under test carries the ErrReuse mode
// (in a census run, that --err-reuse certified the grammar with it). Set by gradLoad.
var gradErrReuseOn bool

// gradErrReuse reads the ErrReuse mode of the language: the certificate's own in a
// gate run, the census's GRAD_ERR_REUSE=1 in a census run.
func gradErrReuse(lang *g.Language) bool {
	if gradCensus() {
		return os.Getenv("GRAD_ERR_REUSE") == "1"
	}
	sha, ok := lang.GrammarBlobSHA256()
	return ok && certified.Blobs[sha].Modes&certified.ErrReuse != 0
}

// gradServiceValid is the rule for how the route may serve one edited reparse.
// A reparse served incrementally is always valid. A fresh parse is valid only as
// the declared fallback for an error tree: the old tree has an error
// (old_has_error), or the clean old tree gave an error result (result_has_error).
// With the ErrReuse mode there is no such fallback: an error step is served
// incrementally, as C serves it, so any fresh parse is invalid.
func gradServiceValid(errReuse, oldError, resultError, incr, fresh bool, reason string) bool {
	if incr {
		return true
	}
	if !fresh || errReuse {
		return false
	}
	return (reason == "old_has_error" && oldError) || (reason == "result_has_error" && !oldError && resultError)
}

func (s *gradService) end(id string, before map[string]int64, f0, i0 int64, oldError bool, next *g.Tree) bool {
	_, f1, i1 := bind.RouteCounters()
	after := bind.IncrFallbacks()
	if s.reasons == nil {
		s.reasons = make(map[string]int64)
	}
	var count int64
	reason := ""
	for k, v := range after {
		n := v - before[k]
		if n != 0 {
			s.reasons[k] += n
			count += n
			reason = k
		}
	}
	incr := i1-i0 == 1 && f1-f0 == 0 && count == 0
	fresh := i1-i0 == 0 && f1-f0 == 1 && count == 1
	if incr {
		s.incremental++
	}
	if fresh {
		s.fresh++
	}
	resultError := next != nil && next.RootNode().HasError()
	valid := gradServiceValid(gradErrReuseOn, oldError, resultError, incr, fresh, reason)
	if !valid {
		s.invalid++
		if s.first == "" {
			s.first = fmt.Sprintf("%s: fresh=%d incremental=%d reason=%s count=%d old_error=%t", id, f1-f0, i1-i0, reason, count, oldError)
		}
	}
	return incr
}
func (s *gradService) numbers() string {
	keys := make([]string, 0, len(s.reasons))
	for k := range s.reasons {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, s.reasons[k]))
	}
	if len(parts) == 0 {
		parts = append(parts, "none")
	}
	return fmt.Sprintf("served_incremental=%d served_fresh=%d fresh_reasons=%s invalid_service=%d", s.incremental, s.fresh, strings.Join(parts, ","), s.invalid)
}

// gradDefault returns the default public parser for lang. Since the legacy Go
// parser engine has been removed, the default parser always routes through
// internal/ccore.
func gradDefault(lang *g.Language) *g.Parser {
	p := g.NewParser(lang)
	return p
}

// gradServedBy parses src once with p and reports whether the core served that parse
// (the route's fresh counter rose). The decision comes from the counters, not from
// the environment.
func gradServedBy(p *g.Parser, src []byte) (bool, error) {
	_, f0, _ := bind.RouteCounters()
	tree, err := p.Parse(src)
	_, f1, _ := bind.RouteCounters()
	if tree != nil {
		tree.Release()
	}
	return f1 > f0, err
}

// gradAssertDefaultArm verifies that internal/ccore serves the grammar on both
// gradRoute and gradDefault (failing closed if the core does not serve it).
// Since the legacy Go parser engine has been removed, legacy-comparison items
// (TestGraduationRSSChild arm=default and TestGraduationTime) fail closed
// explicitly instead of comparing internal/ccore against itself.
func gradAssertDefaultArm(t *testing.T, c *gradCtx) {
	t.Helper()
	src, _ := gradSample(t, c.name)
	rs, err := gradServedBy(gradRoute(c.lang), src)
	if err != nil {
		t.Fatalf("arm check: %v", err)
	}
	ds, err := gradServedBy(gradDefault(c.lang), src)
	if err != nil {
		t.Fatalf("arm check: %v", err)
	}
	fmt.Printf("GRADARM route_served=%v default_served=%v legacy_engine_removed=true\n", rs, ds)
	if !rs || !ds {
		t.Fatalf("core did not serve the grammar (route_served=%v default_served=%v)", rs, ds)
	}
}

// gradRoute uses the candidate route in a census and the default parser otherwise.
func gradRoute(lang *g.Language) *g.Parser {
	p := g.NewParser(lang)
	if gradCensus() {
	}
	return p
}

func gradDeclTotal(m map[string]int64) int64 {
	var n int64
	for _, v := range m {
		n += v
	}
	return n
}

// gradPrintDecl prints the decline counters since the test began.
func gradPrintDecl(item int, base map[string]int64, f0, i0 int64) {
	d, f1, i1 := bind.RouteCounters()
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		if v := d[k] - base[k]; v != 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", k, v))
		}
	}
	fmt.Printf("GRADDECL item=%d served_fresh=%d served_incr=%d declines=%s\n", item, f1-f0, i1-i0, strings.Join(parts, ","))
}

func gradCopyMap(m map[string]int64) map[string]int64 {
	out := map[string]int64{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

const (
	gradFreshTreeDifference    = "fresh_tree"
	gradCIncrementalDifference = "c_incremental_vs_fresh"
)

func gradKnownDifferences(t *testing.T) map[[4]string]string {
	t.Helper()
	const path = "testdata/graduation_known_differences.txt"
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out, err := gradReadKnownDifferences(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return out
}

func gradReadKnownDifferences(r io.Reader) (map[[4]string]string, error) {
	out := map[[4]string]string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 5 || strings.TrimSpace(fields[4]) == "" {
			return nil, fmt.Errorf("line %d: an entry needs a comparison, language, blob, witness and approval reference", n)
		}
		switch fields[0] {
		case gradFreshTreeDifference, gradCIncrementalDifference:
		default:
			return nil, fmt.Errorf("line %d: unknown comparison %q", n, fields[0])
		}
		out[[4]string{fields[0], fields[1], fields[2], fields[3]}] = fields[4]
	}
	return out, sc.Err()
}

func TestGraduationKnownDifferences(t *testing.T) {
	gradRun(t)
	const entry = "c_incremental_vs_fresh\tdart\tblob\twitness\tapproved"
	known, err := gradReadKnownDifferences(strings.NewReader(entry))
	if err != nil {
		t.Fatal(err)
	}
	if known[[4]string{gradCIncrementalDifference, "dart", "blob", "witness"}] != "approved" {
		t.Fatal("missing approved C incremental/fresh difference")
	}
	if known[[4]string{gradFreshTreeDifference, "dart", "blob", "witness"}] != "" {
		t.Fatal("C incremental/fresh approval leaked into fresh parity")
	}
	for _, invalid := range []string{"dart\tblob\twitness\tapproved", "unknown\tdart\tblob\twitness\tapproved", "fresh_tree\tdart\tblob\twitness\t"} {
		if _, err := gradReadKnownDifferences(strings.NewReader(invalid)); err == nil {
			t.Fatalf("invalid entry accepted: %q", invalid)
		}
	}
}

func gradSHA(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// gradSample is the committed real-code sample of the language, or its smoke sample.
func gradSample(t *testing.T, name string) ([]byte, string) {
	return ccoreRouteSource(t, name)
}

// gradInputs lists the fresh-parse inputs of a grammar: the committed sample,
// the other committed files and the end-of-input cases the equality tests use,
// and the files under GRAD_CORPUS_DIR/<language>/ (the parity corpus) when
// that folder exists.
func gradInputs(t *testing.T, name string) []ccoreInput {
	var out []ccoreInput
	seen := map[string]bool{}
	add := func(id string, src []byte) {
		h := gradSHA(src)
		if seen[h] {
			return
		}
		seen[h] = true
		out = append(out, ccoreInput{ID: id, Src: src})
	}
	switch name {
	case "json", "python", "c", "typescript":
		for _, set := range []string{name, name + "-eof"} {
			for _, in := range ccoreInputs(t, set, false) {
				add(in.ID, in.Src)
			}
		}
	default:
		src, kind := gradSample(t, name)
		add(name+"/"+kind, src)
		for _, in := range ccoreEOFInputs(name) {
			add(in.ID, in.Src)
		}
		for _, f := range ccoreExtraFiles(name) {
			b, err := os.ReadFile(filepath.Join("..", f))
			if err != nil {
				t.Fatalf("input=%s: %v", f, err)
			}
			add(name+"/file/"+filepath.ToSlash(f), b)
		}
	}
	if dir := os.Getenv("GRAD_CORPUS_DIR"); dir != "" {
		ents, err := os.ReadDir(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("corpus input=%s: %v", filepath.Join(dir, name), err)
		}
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			path := filepath.Join(dir, name, e.Name())
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("corpus input=%s: %v", path, err)
			}
			add(name+"/corpus/"+e.Name(), b)
		}
	}
	return out
}

func gradSitterEdit(e g.InputEdit) *sitter.InputEdit {
	return &sitter.InputEdit{
		StartByte: uint(e.StartByte), OldEndByte: uint(e.OldEndByte), NewEndByte: uint(e.NewEndByte),
		StartPosition:  sitter.Point{Row: uint(e.StartPoint.Row), Column: uint(e.StartPoint.Column)},
		OldEndPosition: sitter.Point{Row: uint(e.OldEndPoint.Row), Column: uint(e.OldEndPoint.Column)},
		NewEndPosition: sitter.Point{Row: uint(e.NewEndPoint.Row), Column: uint(e.NewEndPoint.Column)},
	}
}

func gradFirstDiv(tree *g.Tree, c *gradCtx, cTree *sitter.Tree) (int, string) {
	divs := compactT3StructuralDivergences(tree.RootNode(), c.lang, cTree.RootNode())
	n := len(divs)
	first := ""
	if n > 0 {
		first = compactT3FormatDivergence(divs[0])
	} else if tree.RootNode().HasError() != cTree.RootNode().HasError() {
		n, first = 1, "HasError differs"
	}
	return n, first
}

// Item 1: fresh parse of every input through the route against pinned C.
func TestGraduationFresh(t *testing.T) {
	c := gradLoad(t)
	known := gradKnownDifferences(t)
	base, f0, i0 := bind.RouteCounters()
	base = gradCopyMap(base)
	inputs := gradInputs(t, c.name)
	corpusDir := os.Getenv("GRAD_CORPUS_DIR")
	corpusFiles := 0
	if corpusDir != "" {
		entries, err := os.ReadDir(filepath.Join(corpusDir, c.name))
		if err != nil {
			t.Fatalf("item 1 corpus input=%s: %v", filepath.Join(corpusDir, c.name), err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				corpusFiles++
			}
		}
	}
	served, equal, declined, diffs, approved := 0, 0, 0, 0, 0
	first := ""
	for _, in := range inputs {
		cTree := compactT3ParseC(t, c.cLang, in.Src)
		_, fa, _ := bind.RouteCounters()
		rp := gradRoute(c.lang)
		tree, err := rp.Parse(in.Src)
		if err != nil || tree == nil {
			t.Fatalf("%s: parse: %v", in.ID, err)
		}
		_, fb, _ := bind.RouteCounters()
		if fb == fa {
			declined++
			tree.Release()
			cTree.Close()
			continue
		}
		served++
		n, why := gradFirstDiv(tree, c, cTree)
		if gradNeg(1) {
			n, why = n+1, "corrupted expectation"
		}
		switch {
		case n == 0:
			equal++
		case !gradNeg(1) && known[[4]string{gradFreshTreeDifference, c.name, c.blob, gradSHA(in.Src)}] != "":
			approved++
		default:
			diffs++
			if first == "" {
				first = fmt.Sprintf("%s (%d bytes): %d differences, first %s", in.ID, len(in.Src), n, why)
			}
		}
		tree.Release()
		cTree.Close()
	}
	status := "pass"
	switch {
	case served == 0:
		status, first = "na", "the route declined every input (see GRADDECL)"
	case diffs > 0:
		status = "fail"
	}
	corpus := "present"
	if corpusFiles == 0 {
		corpus = "none"
	}
	gradResult(1, status, fmt.Sprintf("inputs=%d served=%d equal=%d declined=%d differences=%d approved_known=%d corpus=%s corpus_files=%d", len(inputs), served, equal, declined, diffs, approved, corpus, corpusFiles), first)
	gradPrintDecl(1, base, f0, i0)
}

// gradChain is the edit session of the sample: step 0 is the sample, steps
// 1..72 are the pinned edits.
type gradStep struct {
	id   string
	src  []byte
	edit *g.InputEdit
}

func gradChain(sample []byte) []gradStep {
	chain := []gradStep{{id: "step0", src: sample}}
	for i, st := range benchfixtures.EditingSession(sample) {
		e := st.Edit
		chain = append(chain, gradStep{id: fmt.Sprintf("step%d", i+1), src: st.Source, edit: &e})
	}
	return chain
}

func gradCovered(tree *g.Tree, src []byte) bool {
	root := tree.RootNode()
	if root.EndByte() >= uint32(len(src)) {
		return true
	}
	r := tree.ParseRuntime().StopReason
	return r != "" && r != g.ParseStopAccepted
}

// gradSiteBase returns the base the sites are built on. Empty input has no
// applicable positions and is returned unchanged (coverage then reports
// incomplete). A nonempty short sample is extended deterministically by
// repeating it until at least 18 bytes are available, so 16 distinct
// interior offsets exist; sites on an extended base are identified with an
// "extend/" id prefix. The second result reports the extension.
func gradSiteBase(src []byte) ([]byte, bool) {
	if len(src) == 0 || len(src) >= 18 {
		return src, false
	}
	out := append([]byte(nil), src...)
	for len(out) < 18 {
		out = append(out, src...)
	}
	return out, true
}

// gradSiteClassOf returns the edit class of a site id, tolerating the
// "extend/" prefix used for sites on an extended base.
func gradSiteClassOf(id string) string {
	id = strings.TrimPrefix(id, "extend/")
	if class, _, ok := strings.Cut(id, "@"); ok {
		return class
	}
	return id
}

// gradSiteClassCounts counts distinct offsets per edit class. Duplicate
// sites (same class and offset) count once.
func gradSiteClassCounts(sites []gradStep) map[string]int {
	seen := map[string]bool{}
	counts := map[string]int{}
	for _, st := range sites {
		class := gradSiteClassOf(st.id)
		if st.edit == nil {
			continue
		}
		key := class + "@" + strconv.Itoa(int(st.edit.StartByte))
		if seen[key] {
			continue
		}
		seen[key] = true
		counts[class]++
	}
	return counts
}

// gradSiteCoverageIncomplete reports whether any edit class has fewer than
// 16 independent sites.
func gradSiteCoverageIncomplete(counts map[string]int) bool {
	for _, class := range []string{"insert", "delete", "replace"} {
		if counts[class] < 16 {
			return true
		}
	}
	return false
}

// gradSites builds 16 sites per edit class (insert, delete, replace), spread
// over the sample. Short nonempty samples use an extended base (see
// gradSiteBase); callers that run the sites must use gradSitesWithBase so the
// base step matches the sites.
func gradSites(src []byte) []gradStep {
	_, sites := gradSitesWithBase(src)
	return sites
}

func gradSitesWithBase(src []byte) ([]byte, []gradStep) {
	base, extended := gradSiteBase(src)
	if len(base) < 18 {
		return base, nil
	}
	prefix := ""
	if extended {
		prefix = "extend/"
	}
	var out []gradStep
	seen := map[string]bool{}
	for _, class := range []string{"insert", "delete", "replace"} {
		for k := 0; k < 16; k++ {
			at := (len(base)-2)*k/15 + 1
			if at >= len(base) {
				at = len(base) - 1
			}
			key := class + "@" + strconv.Itoa(at)
			if seen[key] {
				continue
			}
			seen[key] = true
			var next []byte
			e := g.InputEdit{StartByte: uint32(at), StartPoint: gradPoint(base, at)}
			switch class {
			case "insert":
				next = append(append(append([]byte(nil), base[:at]...), 'x'), base[at:]...)
				e.OldEndByte, e.NewEndByte = uint32(at), uint32(at+1)
			case "delete":
				next = append(append([]byte(nil), base[:at]...), base[at+1:]...)
				e.OldEndByte, e.NewEndByte = uint32(at+1), uint32(at)
			default:
				next = append([]byte(nil), base...)
				if next[at] == 'x' {
					next[at] = 'y'
				} else {
					next[at] = 'x'
				}
				e.OldEndByte, e.NewEndByte = uint32(at+1), uint32(at+1)
			}
			e.OldEndPoint, e.NewEndPoint = gradPoint(base, int(e.OldEndByte)), gradPoint(next, int(e.NewEndByte))
			out = append(out, gradStep{id: prefix + fmt.Sprintf("%s@%d", class, at), src: next, edit: &e})
		}
	}
	return base, out
}

func gradPoint(src []byte, at int) g.Point {
	var p g.Point
	for _, b := range src[:at] {
		if b == '\n' {
			p.Row, p.Column = p.Row+1, 0
		} else {
			p.Column++
		}
	}
	return p
}

// gradNoEditProbe runs op under AllocsPerRun, releasing every successful
// returned handle exactly once (including a same-pointer retained handle).
// A missing (nil) result is tracked separately from a non-nil error and is
// preserved across all measured runs.
func gradNoEditProbe(op func() (any, error), release func(any)) (float64, error) {
	var fail error
	allocs := testing.AllocsPerRun(3, func() {
		h, e := op()
		if h == nil {
			if fail == nil {
				if e != nil {
					fail = e
				} else {
					fail = fmt.Errorf("no-edit probe returned a missing result")
				}
			}
			return
		}
		release(h)
		if e != nil && fail == nil {
			fail = e
		}
	})
	return allocs, fail
}

// gradNoEditOp adapts a (*g.Tree, error) operation to gradNoEditProbe's
// (any, error) form, checking the concrete tree before boxing it so a
// typed nil tree cannot slip past the probe's missing-result check (2033-3).
func gradNoEditOp(op func() (*g.Tree, error)) func() (any, error) {
	return func() (any, error) {
		tree, err := op()
		if tree == nil {
			return nil, err
		}
		return tree, err
	}
}

// gradNoEditAllocs is the allocation probe for a public no-edit reparse. The
// public API may return the same tree with an extra retained handle; that
// handle is released unconditionally so the caller's ownership is preserved.
func gradNoEditAllocs(p *g.Parser, src []byte, next *g.Tree) (float64, error) {
	return gradNoEditProbe(gradNoEditOp(func() (*g.Tree, error) {
		return p.ParseIncremental(src, next)
	}), func(h any) {
		h.(*g.Tree).Release()
	})
}

// Item 2: the invariant gate through the route: the 72-step session and 16
// sites per edit class. Four lines per step.
func TestGraduationInvariants(t *testing.T) {
	c := gradLoad(t)
	base, f0, i0 := bind.RouteCounters()
	base = gradCopyMap(base)
	sample, _ := gradSample(t, c.name)
	p, fp := gradRoute(c.lang), gradRoute(c.lang)
	steps, okEq, okErr, okCov, okAlloc := 0, 0, 0, 0, 0
	siteDone := map[string]int{}
	var service gradService
	first := ""
	// With the ErrReuse mode, a step on an error tree follows the split rule: the
	// incremental tree equals C's incremental tree and the fresh tree equals C's
	// fresh tree. C itself can give two different trees at such a step.
	errReuse := gradErrReuseOn
	cpar := gradCParser(t, c, nil)
	defer cpar.Close()
	var cTree *sitter.Tree
	var stepOldErr bool
	note := func(id, what string) {
		if first == "" {
			first = id + ": " + what
		}
	}
	check := func(id string, tree *g.Tree, next *g.Tree, src []byte) {
		steps++
		fresh, err := fp.Parse(src)
		if err != nil || fresh == nil {
			t.Fatalf("%s: fresh parse: %v", id, err)
		}
		errStep := errReuse && (stepOldErr || next.RootNode().HasError() || cTree.RootNode().HasError())
		eq := ccoreLegacyDigest(next, c.lang) == ccoreLegacyDigest(fresh, c.lang) && next.RootNode().HasError() == fresh.RootNode().HasError()
		if errStep {
			freshC := cpar.Parse(src, nil)
			nIncr, _ := gradFirstDiv(next, c, cTree)
			nFresh, _ := gradFirstDiv(fresh, c, freshC)
			freshC.Close()
			eq = nIncr == 0 && nFresh == 0
		}
		if !gradNeg(2) && eq {
			okEq++
			if strings.HasPrefix(id, "site/") {
				siteDone[gradSiteClassOf(strings.TrimPrefix(id, "site/"))]++
			}
		} else {
			note(id, "incremental tree differs from fresh parse")
		}
		fresh.Release()
		root := next.RootNode()
		if !(root.Type(c.lang) == "ERROR" && !root.HasError()) {
			okErr++
		} else {
			note(id, "ERROR root without HasError()")
		}
		if gradCovered(next, src) {
			okCov++
		} else {
			note(id, fmt.Sprintf("root ends at %d of %d bytes, stop reason %q", root.EndByte(), len(src), next.ParseRuntime().StopReason))
		}
		allocs, perr := gradNoEditAllocs(p, src, next)
		if perr == nil && allocs == 0 {
			okAlloc++
		} else {
			note(id, fmt.Sprintf("reparse without edits allocates %g", allocs))
		}
		_ = tree
	}
	run := func(label string, chain []gradStep) {
		var tree *g.Tree
		for _, st := range chain {
			var next *g.Tree
			var err error
			if st.edit == nil || tree == nil {
				if tree != nil {
					tree.Release()
				}
				if cTree != nil {
					cTree.Close()
				}
				next, err = p.Parse(st.src)
				cTree = cpar.Parse(st.src, nil)
			} else {
				oldError := tree.RootNode().HasError()
				stepOldErr = oldError
				cTree.Edit(gradSitterEdit(*st.edit))
				cn := cpar.Parse(st.src, cTree)
				cTree.Close()
				cTree = cn
				tree.Edit(*st.edit)
				before, f0, i0 := service.begin()
				next, err = p.ParseIncremental(st.src, tree)
				service.end(label+"/"+st.id, before, f0, i0, oldError, next)
			}
			if err != nil || next == nil {
				t.Fatalf("%s %s: parse: %v", label, st.id, err)
			}
			if st.edit != nil {
				check(label+"/"+st.id, tree, next, st.src)
			}
			if tree != nil && tree != next {
				tree.Release()
			}
			tree = next
		}
		if tree != nil {
			tree.Release()
		}
		if cTree != nil {
			cTree.Close()
			cTree = nil
		}
	}
	chain := gradChain(sample)
	siteBase, sites := gradSitesWithBase(sample)
	_, siteExtended := gradSiteBase(sample)
	run("session", chain)
	// Sites: each starts from the site base (extended for short samples).
	for _, st := range sites {
		run("site", []gradStep{{id: "base", src: siteBase}, st})
	}
	siteCounts := gradSiteClassCounts(sites)
	siteIncomplete := gradSiteCoverageIncomplete(siteCounts) || siteDone["insert"] < 16 || siteDone["delete"] < 16 || siteDone["replace"] < 16
	oldSteps, oldEq, oldErr, oldCov, oldAlloc := steps, okEq, okErr, okCov, okAlloc
	oldService := service
	service = gradService{}
	cleanSource, cleanName := gradCleanSource(t, c, 4<<10)
	cleanChain := gradCleanEdits(t, c, cleanSource, 48, 4242)
	if cleanSource != nil {
		run("clean", append([]gradStep{{id: "base", src: cleanSource}}, cleanChain...))
	}
	status := "pass"
	switch {
	case oldService.invalid != 0:
		status, first = "fail", oldService.first
	case service.invalid != 0:
		status, first = "fail", service.first
	case okEq != steps || okErr != steps || okCov != steps || okAlloc != steps:
		status = "fail"
	case siteIncomplete:
		status, first = "na", fmt.Sprintf("incomplete site coverage insert=%d delete=%d replace=%d done_insert=%d done_delete=%d done_replace=%d", siteCounts["insert"], siteCounts["delete"], siteCounts["replace"], siteDone["insert"], siteDone["delete"], siteDone["replace"])
	case len(chain) != 73:
		status, first = "na", fmt.Sprintf("session_steps=%d", len(chain)-1)
	case service.incremental < 24:
		status, first = "na", gradCleanShortReason(cleanSource, len(cleanChain), service.incremental)
	}
	gradResult(2, status, fmt.Sprintf("steps=%d incr_equals_fresh=%d error_root_has_error=%d root_covers_input=%d no_edit_zero_alloc=%d %s site_insert=%d site_delete=%d site_replace=%d site_done_insert=%d site_done_delete=%d site_done_replace=%d site_extended=%t clean_source=%q clean_steps=%d clean_incremental=%d", oldSteps, oldEq, oldErr, oldCov, oldAlloc, oldService.numbers(), siteCounts["insert"], siteCounts["delete"], siteCounts["replace"], siteDone["insert"], siteDone["delete"], siteDone["replace"], siteExtended, cleanName, len(cleanChain), service.incremental), first)
	gradPrintDecl(2, base, f0, i0)
}

// Item 3: the session through the route against C's incremental parse, and the
// core's own parse against C's records (kind, range, flags, token lookahead bytes).
//
// The record comparison follows C's own chain: a core parser that the test drives
// beside the route applies every edit and reparses incrementally, as C does, with
// the shortcut off. The route's tree for a step can have another history (a fresh
// parse on a step with an error, an old tree returned by the shortcut), and its
// records then differ from C's by design; the route's tree is compared with C's
// tree, not record by record.
type gradIncrementalCounts struct {
	steps, edits, recordSteps, equalTrees, equalRecords, invalidService, cDifferences, unapproved int
	coreEdits, coreRecordSteps, coreEqualRecords                                                  int
}

// gradCoreRecordTally tracks the independent core chain: every edit must be
// compared exactly once against the uninterrupted C chain.
type gradCoreRecordTally struct {
	edits, compared, equal int
}

func (t *gradCoreRecordTally) record(ok bool) {
	t.edits++
	t.compared++
	if ok {
		t.equal++
	}
}

func gradIncrementalVerdict(c gradIncrementalCounts) (string, string) {
	switch {
	case c.invalidService != 0:
		return "fail", "invalid route service"
	case c.unapproved != 0:
		return "fail", "C incremental tree differs from fresh without approval"
	case c.equalTrees != c.steps || c.equalRecords != c.recordSteps:
		return "fail", "tree or record differs from C"
	case c.coreRecordSteps != c.coreEdits || c.coreEqualRecords != c.coreRecordSteps:
		return "fail", "independent core record comparison missing or duplicated"
	case c.steps == 0 || c.edits == 0 || c.recordSteps == 0 || c.coreEdits == 0:
		return "na", fmt.Sprintf("steps=%d edits=%d record_steps=%d core_edits=%d", c.steps, c.edits, c.recordSteps, c.coreEdits)
	default:
		return "pass", ""
	}
}

// TestGraduationServiceRule pins gradServiceValid: a failing and a passing case for
// each of the two certificate states. Without ErrReuse a fresh parse is valid as the
// declared fallback for an error tree. With ErrReuse the same fresh parse is invalid,
// and an error step must be served incrementally.
func TestGraduationServiceRule(t *testing.T) {
	gradRun(t)
	for _, tc := range []struct {
		name                                     string
		errReuse, oldErr, resultErr, incr, fresh bool
		reason                                   string
		want                                     bool
	}{
		{"no bit, clean step served incrementally", false, false, false, true, false, "", true},
		{"no bit, old error, fresh fallback", false, true, true, false, true, "old_has_error", true},
		{"no bit, result error, fresh fallback", false, false, true, false, true, "result_has_error", true},
		{"no bit, fresh parse with the wrong reason", false, true, true, false, true, "result_has_error", false},
		{"no bit, fresh parse for another reason", false, false, false, false, true, "edits_not_carried", false},
		{"bit, error step served incrementally (passing case)", true, true, true, true, false, "", true},
		{"bit, clean step to error served incrementally", true, false, true, true, false, "", true},
		{"bit, old error, fresh fallback (failing case)", true, true, true, false, true, "old_has_error", false},
		{"bit, result error, fresh fallback (failing case)", true, false, true, false, true, "result_has_error", false},
		{"bit, nothing served", true, true, true, false, false, "", false},
	} {
		if got := gradServiceValid(tc.errReuse, tc.oldErr, tc.resultErr, tc.incr, tc.fresh, tc.reason); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestGraduationIncrementalVerdict(t *testing.T) {
	gradRun(t)
	good := gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, equalRecords: 1, coreEdits: 1, coreRecordSteps: 1, coreEqualRecords: 1}
	for _, tc := range []struct {
		name         string
		counts       gradIncrementalCounts
		want, reason string
	}{
		{"pass", good, "pass", ""},
		{"unapproved C difference", gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, equalRecords: 1, cDifferences: 1, unapproved: 1, coreEdits: 1, coreRecordSteps: 1, coreEqualRecords: 1}, "fail", "C incremental tree differs from fresh without approval"},
		{"approved C differences", gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, equalRecords: 1, cDifferences: 2, coreEdits: 1, coreRecordSteps: 1, coreEqualRecords: 1}, "pass", ""},
		{"unapproved with no records", gradIncrementalCounts{steps: 1, edits: 1, equalTrees: 1, cDifferences: 1, unapproved: 1}, "fail", "C incremental tree differs from fresh without approval"},
		{"no steps", gradIncrementalCounts{}, "na", "steps=0 edits=0 record_steps=0 core_edits=0"},
		{"no edits", gradIncrementalCounts{steps: 1, equalTrees: 1}, "na", "steps=1 edits=0 record_steps=0 core_edits=0"},
		{"no records", gradIncrementalCounts{steps: 1, edits: 1, equalTrees: 1}, "na", "steps=1 edits=1 record_steps=0 core_edits=0"},
		{"tree mismatch with no records", gradIncrementalCounts{steps: 1, edits: 1}, "fail", "tree or record differs from C"},
		{"invalid service", gradIncrementalCounts{invalidService: 1}, "fail", "invalid route service"},
		{"tree mismatch", gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 1, equalRecords: 1, coreEdits: 1, coreRecordSteps: 1, coreEqualRecords: 1}, "fail", "tree or record differs from C"},
		{"record mismatch", gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, coreEdits: 1, coreRecordSteps: 1, coreEqualRecords: 1}, "fail", "tree or record differs from C"},
		{"missing independent core comparison", gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, equalRecords: 1, coreEdits: 1}, "fail", "independent core record comparison missing or duplicated"},
		{"duplicate independent core comparison", gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, equalRecords: 1, coreEdits: 1, coreRecordSteps: 2, coreEqualRecords: 2}, "fail", "independent core record comparison missing or duplicated"},
		{"independent core record differs", gradIncrementalCounts{steps: 2, edits: 1, recordSteps: 1, equalTrees: 2, equalRecords: 1, coreEdits: 1, coreRecordSteps: 1}, "fail", "independent core record comparison missing or duplicated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, reason := gradIncrementalVerdict(tc.counts)
			if status != tc.want || reason != tc.reason {
				t.Fatalf("got (%q, %q), want (%q, %q)", status, reason, tc.want, tc.reason)
			}
		})
	}
}

// gradRecordMatcher compares Go ccore subtree records with pinned C subtree
// records. When Go's blob was generated at ABI 15 (internal/tablebuild) while
// the pinned upstream C parser.c was generated at an older ABI (< 15) with the
// exact same parse-state count, raw parse-state IDs (st, flst) may differ by a
// state-numbering permutation of the isomorphic LR(1) automaton. In that case
// only, after checking exact line count, every non-state field must match byte
// for byte and st/flst must satisfy a single session-wide bijection with fixed
// sentinels 0 and 65535.
type gradRecordMatcher struct {
	allowStateBijection bool
	tmpDir              string
	goToC               map[uint32]uint32
	cToGo               map[uint32]uint32
}

func newGradRecordMatcher(t *testing.T, c *gradCtx) *gradRecordMatcher {
	t.Helper()
	allow := c != nil && c.lang != nil && c.cLang != nil &&
		c.lang.LanguageVersion == 15 &&
		c.cLang.AbiVersion() < 15 &&
		c.lang.StateCount == c.cLang.ParseStateCount()
	return newGradRecordMatcherMode(t.TempDir(), allow)
}

func newGradRecordMatcherMode(tmpDir string, allowStateBijection bool) *gradRecordMatcher {
	m := &gradRecordMatcher{
		allowStateBijection: allowStateBijection,
		tmpDir:              tmpDir,
	}
	if allowStateBijection {
		m.goToC = map[uint32]uint32{0: 0, 65535: 65535}
		m.cToGo = map[uint32]uint32{0: 0, 65535: 65535}
	}
	return m
}

func (m *gradRecordMatcher) compareTree(goTree *g.Tree, cTree *sitter.Tree) (bool, string) {
	ch, ccount, rc := corecords.Hash(cTree, "")
	gh, gn := bind.CompactRecords(goTree, nil)
	if !m.allowStateBijection && rc == 0 && ccount > 0 && gn > 0 && ch == gh && ccount == gn {
		return true, ""
	}
	if !m.allowStateBijection || rc != 0 || ccount == 0 || gn == 0 || ccount != gn {
		return false, fmt.Sprintf("records route=%x/%d C=%x/%d C_status=%d", gh, gn, ch, ccount, rc)
	}
	var gb bytes.Buffer
	bind.CompactRecords(goTree, &gb)
	cPath := filepath.Join(m.tmpDir, "c_records.txt")
	if _, _, drc := corecords.Hash(cTree, cPath); drc != 0 {
		return false, fmt.Sprintf("records dump C_status=%d", drc)
	}
	cb, err := os.ReadFile(cPath)
	if err != nil {
		return false, fmt.Sprintf("read C records dump: %v", err)
	}
	if detail := m.compareDumps(gb.String(), string(cb)); detail != "" {
		return false, fmt.Sprintf("records route=%x/%d C=%x/%d (%s)", gh, gn, ch, ccount, detail)
	}
	return true, ""
}

func (m *gradRecordMatcher) compareCore(core *bindtest.Parser, cTree *sitter.Tree) (bool, string) {
	ch, ccount, rc := corecords.Hash(cTree, "")
	gh, gn := core.RecordsHash("")
	if !m.allowStateBijection && rc == 0 && ccount > 0 && gn > 0 && ch == gh && ccount == gn {
		return true, ""
	}
	if !m.allowStateBijection || rc != 0 || ccount == 0 || gn == 0 || ccount != gn {
		return false, fmt.Sprintf("core records=%x/%d C=%x/%d C_status=%d", gh, gn, ch, ccount, rc)
	}
	gPath := filepath.Join(m.tmpDir, "go_core_records.txt")
	cPath := filepath.Join(m.tmpDir, "c_core_records.txt")
	core.RecordsHash(gPath)
	if _, _, drc := corecords.Hash(cTree, cPath); drc != 0 {
		return false, fmt.Sprintf("core records dump C_status=%d", drc)
	}
	gb, err1 := os.ReadFile(gPath)
	cb, err2 := os.ReadFile(cPath)
	if err1 != nil || err2 != nil {
		return false, fmt.Sprintf("read records dump: %v %v", err1, err2)
	}
	if detail := m.compareDumps(string(gb), string(cb)); detail != "" {
		return false, fmt.Sprintf("core records=%x/%d C=%x/%d (%s)", gh, gn, ch, ccount, detail)
	}
	return true, ""
}

func (m *gradRecordMatcher) mapState(gs, cs uint32) bool {
	if m.goToC == nil {
		m.goToC = map[uint32]uint32{}
	}
	if m.cToGo == nil {
		m.cToGo = map[uint32]uint32{}
	}
	return gradMapStateIn(m.goToC, m.cToGo, gs, cs)
}

func gradMapStateIn(goToC, cToGo map[uint32]uint32, gs, cs uint32) bool {
	if prev, ok := goToC[gs]; ok {
		return prev == cs
	}
	if prevG, ok := cToGo[cs]; ok && prevG != gs {
		return false
	}
	goToC[gs] = cs
	cToGo[cs] = gs
	return true
}

// gradRunChains builds the record and core matchers once and runs each
// chain with them. The Go-to-C state bijection is a property of the two
// parse tables, so committed pairs deliberately carry across chains
// (2033-2): a per-chain reset or rebuild would discard them.
func gradRunChains(newMatcher func() *gradRecordMatcher, chains ...func(rec, core *gradRecordMatcher)) {
	rec := newMatcher()
	core := newMatcher()
	for _, chain := range chains {
		chain(rec, core)
	}
}

// gradRunIncrementalChain runs one edit chain step by step with the given
// matchers. It is the per-chain loop TestGraduationIncremental's run
// closure uses (through its step function), factored out so
// TestGradRecordMatcherChainStartKeepsBijection exercises the same chain
// start: resetting or rebuilding the matchers here at the start of a
// chain would discard pairs committed by an earlier chain and fail there.
func gradRunIncrementalChain(chain []gradStep, rec, core *gradRecordMatcher, step func(st gradStep, rec, core *gradRecordMatcher)) {
	for _, st := range chain {
		step(st, rec, core)
	}
}

func gradCloneStateMap(m map[uint32]uint32) map[uint32]uint32 {
	if m == nil {
		return nil
	}
	out := make(map[uint32]uint32, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (m *gradRecordMatcher) compareDumps(goDump, cDump string) string {
	glines := strings.Split(strings.TrimSuffix(goDump, "\n"), "\n")
	clines := strings.Split(strings.TrimSuffix(cDump, "\n"), "\n")
	if len(glines) != len(clines) || len(glines) == 0 || (len(glines) == 1 && glines[0] == "") {
		return fmt.Sprintf("line count go=%d c=%d", len(glines), len(clines))
	}
	// Provisional maps: registrations commit only after a successful
	// comparison, so a rejected comparison cannot contaminate later evidence.
	goToC := gradCloneStateMap(m.goToC)
	cToGo := gradCloneStateMap(m.cToGo)
	if m.allowStateBijection {
		if goToC == nil {
			goToC = map[uint32]uint32{0: 0, 65535: 65535}
		}
		if cToGo == nil {
			cToGo = map[uint32]uint32{0: 0, 65535: 65535}
		}
	}
	for i := range glines {
		gf := strings.Fields(glines[i])
		cf := strings.Fields(clines[i])
		if len(gf) != len(cf) {
			return fmt.Sprintf("line %d field count go=%d c=%d", i, len(gf), len(cf))
		}
		for j := range gf {
			var prefix string
			switch {
			case strings.HasPrefix(gf[j], "st=") && strings.HasPrefix(cf[j], "st="):
				prefix = "st="
			case strings.HasPrefix(gf[j], "flst=") && strings.HasPrefix(cf[j], "flst="):
				prefix = "flst="
			}
			if prefix == "" {
				if gf[j] != cf[j] {
					return fmt.Sprintf("line %d field %q != %q", i, gf[j], cf[j])
				}
				continue
			}
			if !m.allowStateBijection {
				if gf[j] != cf[j] {
					return fmt.Sprintf("line %d state %q != %q", i, gf[j], cf[j])
				}
				continue
			}
			gv, err1 := strconv.ParseUint(gf[j][len(prefix):], 10, 32)
			cv, err2 := strconv.ParseUint(cf[j][len(prefix):], 10, 32)
			if err1 != nil || err2 != nil {
				return fmt.Sprintf("line %d bad state %q vs %q", i, gf[j], cf[j])
			}
			if !gradMapStateIn(goToC, cToGo, uint32(gv), uint32(cv)) {
				return fmt.Sprintf("line %d state bijection violated: %s%d vs %s%d", i, prefix, gv, prefix, cv)
			}
		}
	}
	m.goToC = goToC
	m.cToGo = cToGo
	return ""
}

func TestGradRecordMatcher(t *testing.T) {
	gradRun(t)
	g1 := "d=0 inl=0 sym=28 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=70 pad=0,0,0 size=10,0,10 la=1 cost=0 n=1 vc=1 nc=1 vd=1 dp=0 rd=0 prod=0 fls=1 flst=68\n"
	c1 := "d=0 inl=0 sym=28 vis=1 named=1 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=76 pad=0,0,0 size=10,0,10 la=1 cost=0 n=1 vc=1 nc=1 vd=1 dp=0 rd=0 prod=0 fls=1 flst=77\n"

	// Passing: ABI 15 vs older ABI with consistent state bijection across steps.
	m := newGradRecordMatcherMode(t.TempDir(), true)
	if detail := m.compareDumps(g1, c1); detail != "" {
		t.Fatalf("valid bijection rejected: %s", detail)
	}
	g2 := "d=1 inl=1 sym=1 vis=0 named=0 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=68 pad=0,0,0 size=3,0,3 la=0 cost=0 n=0\n"
	c2 := "d=1 inl=1 sym=1 vis=0 named=0 extra=0 chg=0 miss=0 kw=0 fl=0 fr=0 ext=0 extchg=0 col=0 st=77 pad=0,0,0 size=3,0,3 la=0 cost=0 n=0\n"
	if detail := m.compareDumps(g2, c2); detail != "" {
		t.Fatalf("second step consistent bijection rejected: %s", detail)
	}

	// Failing: state bijection broken on a later step (68 mapped to 77, now 78).
	c2Bad := strings.Replace(c2, "st=77", "st=78", 1)
	if detail := m.compareDumps(g2, c2Bad); detail == "" {
		t.Fatal("broken state bijection was accepted")
	}

	// Failing: sentinel 0 or 65535 cannot map to a non-sentinel state.
	mSent := newGradRecordMatcherMode(t.TempDir(), true)
	if detail := mSent.compareDumps(strings.Replace(g2, "st=68", "st=0", 1), c2); detail == "" {
		t.Fatal("sentinel 0 remapped to non-zero state was accepted")
	}
	if detail := mSent.compareDumps(strings.Replace(g2, "st=68", "st=65535", 1), c2); detail == "" {
		t.Fatal("sentinel 65535 remapped to non-sentinel state was accepted")
	}

	// Failing: ANY non-state field diff (e.g. lookahead bytes, fragile flags, size) fails.
	c1BadLA := strings.Replace(c1, "la=1", "la=2", 1)
	if detail := m.compareDumps(g1, c1BadLA); detail == "" {
		t.Fatal("non-state field diff (la) was accepted")
	}
	c1BadFragile := strings.Replace(c1, "fr=0", "fr=1", 1)
	if detail := m.compareDumps(g1, c1BadFragile); detail == "" {
		t.Fatal("non-state field diff (fr) was accepted")
	}

	// Failing: state permutation rejected when allowStateBijection is false.
	strict := newGradRecordMatcherMode(t.TempDir(), false)
	if detail := strict.compareDumps(g1, c1); detail == "" {
		t.Fatal("state permutation accepted in strict mode")
	}
	if detail := strict.compareDumps(g1, g1); detail != "" {
		t.Fatalf("identical dump rejected in strict mode: %s", detail)
	}

	// A9-09: equal records must still register in bijection mode. After
	// 68->77, an equal 68->68 record conflicts and must be rejected, in
	// either order.
	mEq := newGradRecordMatcherMode(t.TempDir(), true)
	if detail := mEq.compareDumps(g2, c2); detail != "" {
		t.Fatalf("68->77 rejected: %s", detail)
	}
	if detail := mEq.compareDumps(g2, g2); detail == "" {
		t.Fatal("68->77 then equal 68->68 was accepted")
	}
	mRev := newGradRecordMatcherMode(t.TempDir(), true)
	if detail := mRev.compareDumps(g2, g2); detail != "" {
		t.Fatalf("identity 68->68 rejected: %s", detail)
	}
	if detail := mRev.compareDumps(g2, c2); detail == "" {
		t.Fatal("identity 68->68 then 68->77 was accepted")
	}
	// Inverse collision: 69 cannot also map to 77.
	mInv := newGradRecordMatcherMode(t.TempDir(), true)
	if detail := mInv.compareDumps(g2, c2); detail != "" {
		t.Fatalf("first inverse-collision mapping rejected: %s", detail)
	}
	g69 := strings.Replace(g2, "st=68", "st=69", 1)
	if detail := mInv.compareDumps(g69, c2); detail == "" {
		t.Fatal("inverse collision 69->77 after 68->77 was accepted")
	}
	// flst conflicts register too, including equal flst values.
	mFl := newGradRecordMatcherMode(t.TempDir(), true)
	gFl := strings.Replace(g2, "size=3,0,3", "size=3,0,3 fls=1 flst=68", 1)
	cFl := strings.Replace(c2, "size=3,0,3", "size=3,0,3 fls=1 flst=77", 1)
	if detail := mFl.compareDumps(gFl, cFl); detail != "" {
		t.Fatalf("flst 68->77 rejected: %s", detail)
	}
	cFlEq := strings.Replace(cFl, "flst=77", "flst=68", 1)
	if detail := mFl.compareDumps(gFl, cFlEq); detail == "" {
		t.Fatal("equal flst 68 after flst 68->77 was accepted")
	}
	// Identities and legal permutations pass, including repetition. A
	// rejected comparison must not contaminate later evidence.
	mID := newGradRecordMatcherMode(t.TempDir(), true)
	if detail := mID.compareDumps(g1, g1); detail != "" {
		t.Fatalf("identity dump rejected: %s", detail)
	}
	if detail := mID.compareDumps(g1, g1); detail != "" {
		t.Fatalf("repeated identity dump rejected: %s", detail)
	}
	if detail := mID.compareDumps(g1, c1); detail == "" {
		t.Fatal("identity then permuted st accepted after identity registration")
	}
	mClean := newGradRecordMatcherMode(t.TempDir(), true)
	if detail := mClean.compareDumps(g2, c2); detail != "" {
		t.Fatalf("clean mapping rejected: %s", detail)
	}
	badG := strings.Replace(g2, "sym=1", "sym=9", 1)
	badC := strings.Replace(c2, "sym=1", "sym=8", 1)
	if detail := mClean.compareDumps(badG, badC); detail == "" {
		t.Fatal("non-state mismatch accepted")
	}
	if detail := mClean.compareDumps(g2, c2); detail != "" {
		t.Fatalf("committed mapping contaminated by rejected compare: %s", detail)
	}
	// Provisional registration: a compare that registers a new mapping and
	// then fails on a later field must not commit the new mapping.
	mProv := newGradRecordMatcherMode(t.TempDir(), true)
	gNew := "st=90 sym=1\n"
	cNewBad := "st=91 sym=8\n"
	if detail := mProv.compareDumps(gNew, cNewBad); detail == "" {
		t.Fatal("provisional bad compare accepted")
	}
	// The rejected compare registered 90->91 provisionally before failing on
	// sym; committing it would make 90->92 fail here.
	if detail := mProv.compareDumps(gNew, "st=92 sym=1\n"); detail != "" {
		t.Fatalf("rejected compare contaminated the mapping (90->91 committed): %s", detail)
	}
}

// TestGradRecordMatcherChainStartKeepsBijection is the 2033-2 regression:
// starting a new chain must not discard committed state pairs. Both chains
// run through gradRunChains (which builds the matchers once) and through
// gradRunIncrementalChain, the per-chain loop TestGraduationIncremental's
// run closure uses, so a per-chain reset or rebuild in that loop would let
// chain 2 accept 68->78 and fail here.
func TestGradRecordMatcherChainStartKeepsBijection(t *testing.T) {
	gradRun(t)
	newMatcher := func() *gradRecordMatcher {
		return newGradRecordMatcherMode(t.TempDir(), true)
	}
	accept := func(st gradStep, rec, core *gradRecordMatcher) {
		for i, m := range []*gradRecordMatcher{rec, core} {
			if d := m.compareDumps("st=70 flst=68", "st=76 flst=77"); d != "" {
				t.Fatalf("chain 1 matcher %d: first mapping rejected: %s", i, d)
			}
			if d := m.compareDumps("st=68", "st=77"); d != "" {
				t.Fatalf("chain 1 matcher %d: second mapping rejected: %s", i, d)
			}
		}
	}
	rejectContradiction := func(st gradStep, rec, core *gradRecordMatcher) {
		for i, m := range []*gradRecordMatcher{rec, core} {
			if d := m.compareDumps("st=68", "st=78"); d == "" {
				t.Fatalf("chain 2 matcher %d: contradictory mapping 68->78 accepted after chain start", i)
			}
			if d := m.compareDumps("st=68", "st=77"); d != "" {
				t.Fatalf("chain 2 matcher %d: consistent mapping rejected after chain start: %s", i, d)
			}
		}
	}
	chain1 := func(rec, core *gradRecordMatcher) {
		gradRunIncrementalChain([]gradStep{{id: "step0"}}, rec, core, accept)
	}
	chain2 := func(rec, core *gradRecordMatcher) {
		gradRunIncrementalChain([]gradStep{{id: "step0"}}, rec, core, rejectContradiction)
	}
	gradRunChains(newMatcher, chain1, chain2)
}

func TestGraduationIncremental(t *testing.T) {
	c := gradLoad(t)
	base, f0, i0 := bind.RouteCounters()
	base = gradCopyMap(base)
	sample, _ := gradSample(t, c.name)
	chain := gradChain(sample)
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(c.cLang); err != nil {
		t.Fatal(err)
	}
	recordParser := sitter.NewParser()
	defer recordParser.Close()
	if err := recordParser.SetLanguage(c.cLang); err != nil {
		t.Fatal(err)
	}
	p := gradRoute(c.lang)
	var tree *g.Tree
	var cTree *sitter.Tree
	var cRecordTree *sitter.Tree
	var cStale *sitter.Tree
	steps, eqC, edits, cDiff, cUnapproved := 0, 0, 0, 0, 0
	known := gradKnownDifferences(t)
	firstUnapproved := ""
	var service gradService
	lastIncr := 0
	recordSteps, recordEqual := 0, 0
	var coreTally gradCoreRecordTally
	core := ccoreNew(c.lang)
	var coreTree bindtest.Tree
	first := ""
	note := func(id, what string) {
		if first == "" {
			first = id + ": " + what
		}
	}
	run := func(chain []gradStep, recMatcher, coreMatcher *gradRecordMatcher) {
		gradRunIncrementalChain(chain, recMatcher, coreMatcher, func(st gradStep, recMatcher, coreMatcher *gradRecordMatcher) {
			var next *g.Tree
			var err error
			if st.edit == nil {
				cTree = cp.Parse(st.src, nil)
				cRecordTree = recordParser.Parse(st.src, nil)
				if stop := core.Parse(st.src, nil); stop != "" {
					t.Fatalf("item 3 input=%s core stop=%s", st.id, stop)
				}
				coreTree = core.Tree()
				_, freshBefore, _ := bind.RouteCounters()
				next, err = p.Parse(st.src)
				_, freshAfter, _ := bind.RouteCounters()
				if freshAfter-freshBefore != 1 {
					service.invalid++
					if service.first == "" {
						service.first = st.id + ": fresh parse was not served by the core"
					}
				}
			} else {
				cTree.Edit(gradSitterEdit(*st.edit))
				cn := cp.Parse(st.src, cTree)
				cTree.Close()
				cTree = cn
				e := st.edit
				ce := bindtest.Edit{StartByte: e.StartByte, OldEndByte: e.OldEndByte, NewEndByte: e.NewEndByte, StartRow: e.StartPoint.Row, StartCol: e.StartPoint.Column, OldEndRow: e.OldEndPoint.Row, OldEndCol: e.OldEndPoint.Column, NewEndRow: e.NewEndPoint.Row, NewEndCol: e.NewEndPoint.Column}
				edited := core.Edit(coreTree, ce)
				newCore, stop := core.ParseIncremental(st.src, edited, nil)
				core.Release(edited)
				core.Release(coreTree)
				if stop != "" || !newCore.Valid() {
					t.Fatalf("item 3 input=%s core stop=%q", st.id, stop)
				}
				coreTree = newCore
				if ok, detail := coreMatcher.compareCore(core, cTree); ok {
					coreTally.record(true)
				} else {
					coreTally.record(false)
					note(st.id, "independent core: "+detail)
				}
				oldError := tree.RootNode().HasError()
				tree.Edit(*st.edit)
				before, f0, i0 := service.begin()
				_, _, v0 := bind.ViewCounters()
				next, err = p.ParseIncremental(st.src, tree)
				_, _, v1 := bind.ViewCounters()
				shortcutDelta := v1["shortcut_reparses"] - v0["shortcut_reparses"]
				incr := service.end(st.id, before, f0, i0, oldError, next)
				edits++
				if incr {
					recordSteps++
					sameLenEdit := st.edit.OldEndByte == st.edit.NewEndByte && st.edit.OldEndPoint == st.edit.NewEndPoint
					switch {
					case shortcutDelta == 0 || (shortcutDelta == 1 && !sameLenEdit):
						// Advance the matched-history C tree on the same edit.
						// A length-changing shortcut takes this ordinary path:
						// only a same-length old-tree shortcut may keep the
						// pre-edit C mirror.
						cRecordTree.Edit(gradSitterEdit(*st.edit))
						nextC := recordParser.Parse(st.src, cRecordTree)
						if nextC == nil {
							t.Fatalf("item 3 input=%s C returned no matched-history tree", st.id)
						}
						cRecordTree.Close()
						cRecordTree = nextC
						if ok, detail := recMatcher.compareTree(next, cRecordTree); ok {
							recordEqual++
						} else {
							note(st.id, detail)
						}
					case shortcutDelta == 1 && sameLenEdit:
						// A same-length shortcut kept the pre-edit root. Keep
						// cRecordTree on that pre-edit root (matching item 5's
						// mirrorTree); the independent core was already checked
						// unconditionally above.
						if ok, detail := recMatcher.compareTree(next, cRecordTree); ok {
							recordEqual++
						} else {
							note(st.id, detail)
						}
					default:
						note(st.id, fmt.Sprintf("invalid shortcut delta=%d edit=%+v", shortcutDelta, *st.edit))
					}
				}
			}
			if err != nil || next == nil {
				t.Fatalf("%s: parse: %v", st.id, err)
			}
			steps++
			cmp := cTree
			var freshC *sitter.Tree
			if st.edit != nil && service.incremental == lastIncr {
				freshC = cp.Parse(st.src, nil)
				incrementalDigest, err1 := COracleDeepDigest(cTree)
				freshDigest, err2 := COracleDeepDigest(freshC)
				if err1 != nil || err2 != nil {
					t.Fatalf("item 3 input=%s C tree digest: %v %v", st.id, err1, err2)
				}
				if incrementalDigest != freshDigest {
					cDiff++
					witness := gradSHA([]byte(strings.Join([]string{COracleRuntimeCommit, gradSHA(st.src), incrementalDigest, freshDigest}, "\n")))
					if _, ok := known[[4]string{gradCIncrementalDifference, c.name, c.blob, witness}]; !ok {
						cUnapproved++
						if firstUnapproved == "" {
							firstUnapproved = st.id
						}
					}
				}
				cmp = freshC
			}
			lastIncr = service.incremental
			if gradNeg(3) && cStale != nil {
				cmp = cStale // corrupted expectation: C's tree of the step before
			}
			if st.edit != nil && gradNeg(3) && cStale == nil {
				cStale = cp.Parse(chain[0].src, nil)
			}
			n, why := gradFirstDiv(next, c, cmp)
			if gradNeg(3) && st.edit != nil {
				n, why = n+1, "corrupted expectation"
			}
			if n == 0 {
				eqC++
			} else {
				note(st.id, fmt.Sprintf("route tree differs from C: %d differences, first %s", n, why))
			}
			if freshC != nil {
				if cRecordTree != nil {
					cRecordTree.Close()
				}
				cRecordTree = freshC
			}
			if tree != nil && tree != next {
				tree.Release()
			}
			tree = next
		})
		if tree != nil {
			tree.Release()
		}
		cTree.Close()
		if cRecordTree != nil {
			cRecordTree.Close()
			cRecordTree = nil
		}
		if cStale != nil {
			cStale.Close()
		}
		core.Release(coreTree)
		tree, cTree, cStale = nil, nil, nil
	}
	var oldSteps, oldEq, oldRecords, oldRecordEqual, oldCDiff, oldCUnapproved int
	var oldCoreTally gradCoreRecordTally
	var oldService gradService
	var cleanSource []byte
	var cleanName string
	var cleanChain []gradStep
	var firstRec, firstCore *gradRecordMatcher
	sessionChain := func(rec, core *gradRecordMatcher) {
		firstRec, firstCore = rec, core
		run(chain, rec, core)
		oldSteps, oldEq, oldRecords, oldRecordEqual, oldCDiff, oldCUnapproved = steps, eqC, recordSteps, recordEqual, cDiff, cUnapproved
		oldCoreTally = coreTally
		oldService = service
		oldService.reasons = gradCopyMap(service.reasons)
	}
	cleanChainRun := func(rec, core *gradRecordMatcher) {
		if rec != firstRec || core != firstCore {
			t.Fatalf("item 3: clean chain matchers %p/%p differ from session chain %p/%p; committed state pairs must carry across chains", rec, core, firstRec, firstCore)
		}
		cleanSource, cleanName = gradCleanSource(t, c, 4<<10)
		if cleanSource != nil {
			cleanChain = gradCleanEdits(t, c, cleanSource, 48, 4242)
			run(append([]gradStep{{id: "clean-base", src: cleanSource}}, cleanChain...), rec, core)
		}
	}
	gradRunChains(func() *gradRecordMatcher { return newGradRecordMatcher(t, c) }, sessionChain, cleanChainRun)
	cleanIncremental := service.incremental - oldService.incremental
	status, reason := gradIncrementalVerdict(gradIncrementalCounts{steps: steps, edits: edits, recordSteps: recordSteps, equalTrees: eqC, equalRecords: recordEqual, invalidService: service.invalid, cDifferences: cDiff, unapproved: cUnapproved, coreEdits: coreTally.edits, coreRecordSteps: coreTally.compared, coreEqualRecords: coreTally.equal})
	if service.invalid != 0 {
		first = service.first
	} else if status == "na" {
		first = reason
	}
	if status != "fail" && cleanIncremental < 24 {
		status, first = "na", gradCleanShortReason(cleanSource, len(cleanChain), cleanIncremental)
	}
	if cUnapproved != 0 {
		detail := firstUnapproved + ": C incremental tree differs from fresh without approval"
		if first == "" {
			first = detail
		} else {
			first += "; " + detail
		}
	}
	gradResult(3, status, fmt.Sprintf("steps=%d tree_equals_c=%d record_steps=%d records_equal_c=%d core_edits=%d core_record_steps=%d core_records_equal_c=%d c_incremental_differs_from_fresh=%d c_incremental_differs_unapproved=%d %s clean_source=%q clean_steps=%d clean_incremental=%d", oldSteps, oldEq, oldRecords, oldRecordEqual, oldCoreTally.edits, oldCoreTally.compared, oldCoreTally.equal, oldCDiff, oldCUnapproved, oldService.numbers(), cleanName, len(cleanChain), cleanIncremental), first)
	gradPrintDecl(3, base, f0, i0)
}

// Item 5: reuse per step of the session. The core-served arm is compared with C: the
// number of subtrees the route reuses at a step must equal the number of reuse_node
// events in C after the same history of edits and shortcuts. An independent C
// chain reparses every edit and checks the shortcut's public result.
// gradReuseStepRule checks a compared step after shortcut validation.
// Clean steps must reuse at least one subtree and match C's count; error steps
// (when ErrReuse is enabled) must match C's reuse count, which may legitimately
// be zero when C itself cannot reuse any subtree on the edited error tree.
// gradReuseStepRule validates one reuse step. The shortcut exemption applies
// only to a validated same-length old-tree shortcut (validSameLenShortcut
// from the caller); length-changing operations take the ordinary comparison.
func gradReuseStepRule(shortcut, validSameLenShortcut, cleanStep bool, route, c uint64) string {
	if shortcut {
		if !validSameLenShortcut {
			return "invalid shortcut"
		}
		return ""
	}
	if cleanStep && route == 0 {
		return "no subtree reused on a clean step"
	}
	if route != c {
		return fmt.Sprintf("route reused %d subtrees, C %d", route, c)
	}
	return ""
}

func TestGraduationReuseStepRule(t *testing.T) {
	gradRun(t)
	for _, tc := range []struct {
		name                   string
		shortcut, valid, clean bool
		route, c               uint64
		want                   string
	}{
		{"clean equal positive", false, false, true, 2, 2, ""},
		{"clean unequal", false, false, true, 2, 1, "route reused 2 subtrees, C 1"},
		{"clean zero", false, false, true, 0, 0, "no subtree reused on a clean step"},
		{"error equal zero", false, false, false, 0, 0, ""},
		{"error zero vs C positive", false, false, false, 0, 1, "route reused 0 subtrees, C 1"},
		{"error unequal", false, false, false, 2, 1, "route reused 2 subtrees, C 1"},
		{"valid same-length shortcut", true, true, true, 0, 0, ""},
		{"invalid shortcut", true, false, true, 0, 0, "invalid shortcut"},
		{"length-changing shortcut must meet ordinary reuse", true, false, true, 1, 2, "invalid shortcut"},
		{"length-changing shortcut with matching reuse is ordinary-validated separately", false, false, true, 2, 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradReuseStepRule(tc.shortcut, tc.valid, tc.clean, tc.route, tc.c); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGraduationReuse(t *testing.T) {
	c := gradLoad(t)
	sample, _ := gradSample(t, c.name)
	chain := gradChain(sample)
	rp, lp := gradRoute(c.lang), gradDefault(c.lang)
	cp := gradCParser(t, c, nil)
	defer cp.Close()
	var mirrorLog []string
	mirror := gradCParser(t, c, &mirrorLog)
	defer mirror.Close()
	var rt, lt *g.Tree
	var cTree, mirrorTree *sitter.Tree
	steps, compared, differ, shortcutSteps, noReuse := 0, 0, 0, 0, 0
	var service gradService
	var rSum, lSum, rNodes, cNodes, shortcutNodes uint64
	first := ""
	run := func(chain []gradStep) {
		for _, st := range chain {
			if st.edit == nil {
				var err error
				cTree = cp.Parse(st.src, nil)
				if cTree == nil {
					t.Fatalf("item 5 input=%s: C parse failed", st.id)
				}
				mirrorTree = cTree.Clone()
				if rt, err = rp.Parse(st.src); err != nil {
					t.Fatal(err)
				}
				if lt, err = lp.Parse(st.src); err != nil {
					t.Fatal(err)
				}
				continue
			}
			edit := gradSitterEdit(*st.edit)
			cTree.Edit(edit)
			cn := cp.Parse(st.src, cTree)
			cTree.Close()
			cTree = cn
			if cTree == nil {
				t.Fatalf("item 5 input=%s: C incremental parse failed", st.id)
			}
			oldError := rt.RootNode().HasError()
			rt.Edit(*st.edit)
			lt.Edit(*st.edit)
			before, f0, i0 := service.begin()
			_, _, v0 := bind.ViewCounters()
			rn, rprof, err := rp.ParseIncrementalProfiled(st.src, rt)
			_, _, v1 := bind.ViewCounters()
			shortcutDelta := v1["shortcut_reparses"] - v0["shortcut_reparses"]
			incr := service.end(st.id, before, f0, i0, oldError, rn)
			if err != nil {
				t.Fatal(err)
			}
			ln, lprof, err := lp.ParseIncrementalProfiled(st.src, lt)
			if err != nil {
				t.Fatal(err)
			}
			steps++
			var cReused int
			switch {
			case incr && (shortcutDelta == 0 || st.edit.OldEndByte != st.edit.NewEndByte):
				// Ordinary history, including a length-changing shortcut: apply
				// the same edit to the C mirror and collect its reuse events.
				mirrorLog = mirrorLog[:0]
				mirrorTree.Edit(edit)
				next := mirror.Parse(st.src, mirrorTree)
				mirrorTree.Close()
				mirrorTree = next
				cReused = gradCount(mirrorLog, "reuse_node ")
			case !incr:
				// The route reparsed from scratch. Match its input history
				// for subsequent edits while leaving the C chain above intact.
				mirrorLog = mirrorLog[:0]
				mirrorTree.Close()
				mirrorTree = mirror.Parse(st.src, nil)
				// A same-length shortcut kept the pre-edit root. Keep the mirror tree too.
			}
			if mirrorTree == nil {
				t.Fatalf("item 5 input=%s: C parse with matching history failed", st.id)
			}
			if incr || shortcutDelta != 0 {
				compared++
				rSum += rprof.ReusedBytes
				lSum += lprof.ReusedBytes
				problem := ""
				sameLenEdit := st.edit.OldEndByte == st.edit.NewEndByte && st.edit.OldEndPoint == st.edit.NewEndPoint
				if shortcutDelta != 0 && sameLenEdit {
					shortcutSteps++
					shortcutNodes += rprof.ReusedSubtrees
					wantBytes := uint64(len(st.src))
					if gradNeg(5) {
						wantBytes++
					}
					validShortcut := shortcutDelta == 1 && incr && ccoreViewsEnabled()
					switch {
					case gradReuseStepRule(true, validShortcut, true, rprof.ReusedSubtrees, uint64(cReused)) != "":
						problem = fmt.Sprintf("invalid shortcut: delta=%d incremental=%t views=%t edit=%+v", shortcutDelta, incr, ccoreViewsEnabled(), *st.edit)
					case rprof.ReusedSubtrees != 1 || rprof.ReusedBytes != wantBytes:
						problem = fmt.Sprintf("shortcut reused %d subtrees and %d bytes, want 1 subtree and %d bytes", rprof.ReusedSubtrees, rprof.ReusedBytes, wantBytes)
					default:
						if divs := compactT3StructuralDivergences(rn.RootNode(), c.lang, cTree.RootNode()); len(divs) != 0 {
							problem = "shortcut tree differs from C: " + compactT3FormatDivergence(divs[0])
						}
					}
				} else {
					if shortcutDelta != 0 {
						shortcutSteps++
						shortcutNodes += rprof.ReusedSubtrees
					}
					rNodes += rprof.ReusedSubtrees
					cNodes += uint64(cReused)
					cleanStep := !oldError && (rn == nil || !rn.RootNode().HasError())
					if cleanStep && rprof.ReusedSubtrees == 0 {
						noReuse++
					}
					wantSubtrees := uint64(cReused)
					if gradNeg(5) {
						wantSubtrees = rprof.ReusedSubtrees + 1
					}
					problem = gradReuseStepRule(false, false, cleanStep, rprof.ReusedSubtrees, wantSubtrees)
					if problem == "" && shortcutDelta > 1 {
						problem = fmt.Sprintf("invalid shortcut: delta=%d edit=%+v", shortcutDelta, *st.edit)
					}
				}
				if problem != "" {
					differ++
					if first == "" {
						first = st.id + ": " + problem
					}
				}
			}
			if rt != rn {
				rt.Release()
			}
			if lt != ln {
				lt.Release()
			}
			rt, lt = rn, ln
		}
		cTree.Close()
		mirrorTree.Close()
		if rt != nil {
			rt.Release()
		}
		if lt != nil {
			lt.Release()
		}
		rt, lt, cTree, mirrorTree = nil, nil, nil, nil
	}
	run(chain)
	oldNumbers := fmt.Sprintf("steps=%d compared=%d shortcut_steps=%d shortcut_subtrees_route=%d clean_steps_without_reuse=%d steps_differing_from_c=%d reused_subtrees_route=%d reused_subtrees_c=%d reused_bytes_route=%d reused_bytes_default_engine=%d %s", steps, compared, shortcutSteps, shortcutNodes, noReuse, differ, rNodes, cNodes, rSum, lSum, service.numbers())
	oldDiffer, oldInvalid, oldFirst := differ, service.invalid, first
	oldServiceFirst := service.first
	steps, compared, differ, shortcutSteps, noReuse = 0, 0, 0, 0, 0
	rSum, lSum, rNodes, cNodes, shortcutNodes = 0, 0, 0, 0, 0
	service, first = gradService{}, ""
	cleanSource, cleanName := gradCleanSource(t, c, 4<<10)
	var cleanChain []gradStep
	if cleanSource != nil {
		cleanChain = gradCleanEdits(t, c, cleanSource, 48, 4242)
		run(append([]gradStep{{id: "clean-base", src: cleanSource}}, cleanChain...))
	}
	noShortcutDiffer, noShortcutReason := gradCleanNoShortcut(t, c, cleanSource, cleanChain)
	status := "pass"
	switch {
	case oldInvalid != 0:
		status, first = "fail", oldServiceFirst
	case service.invalid != 0:
		status, first = "fail", service.first
	case oldDiffer > 0:
		status, first = "fail", oldFirst
	case differ > 0:
		status = "fail"
	case len(cleanChain) < 48 || service.incremental < 24:
		status, first = "na", gradCleanShortReason(cleanSource, len(cleanChain), service.incremental)
	case noShortcutDiffer < 0:
		status, first = "fail", "shortcut-off replay: "+noShortcutReason
	case noShortcutDiffer > 0:
		status, first = "fail", fmt.Sprintf("shortcut-off replay differed from C on %d steps", noShortcutDiffer)
	}
	gradResult(5, status, fmt.Sprintf("%s clean_source=%q clean_steps=%d clean_incremental=%d clean_compared=%d clean_shortcut_steps=%d clean_steps_differing_from_c=%d clean_reused_subtrees_route=%d clean_reused_subtrees_c=%d clean_noshortcut_steps_differing_from_c=%d clean_noshortcut_reason=%q", oldNumbers, cleanName, len(cleanChain), service.incremental, compared, shortcutSteps, differ, rNodes, cNodes, noShortcutDiffer, noShortcutReason), first)
}

// Item 6: the core against pinned C on the same history. On the ledger
// fixture and its first pinned edit, the core
//
//	(a) lexes exactly the tokens C lexes (C's lexed_lookahead events);
//	(b) has a processed version width equal to C's largest version_count at a
//	    "process version" event;
//	(c) makes at most 1.10 x C's subtree creations + 16 new heap records
//	    (core: leaves, nodes and copies; C: heap leaves, new nodes without the
//	    comparison trees of ts_parser__select_children, and clones, counted by
//	    the test-only counters of the oracle build with the tag
//	    gts_subtree_counters, reset before each parse and read right after it).
//
// The default engine's tokens, new nodes and maximum live versions are
// printed, not gated. A same-length shortcut that returns the old tree keeps
// its own rule: tokens between 1 and C's, and a tree equal to C's.
// The core is read through the binding on its own parser.
const (
	gradCountersSlackNum = 110 // records <= 1.10 x C's creations ...
	gradCountersSlackDen = 100
	gradCountersSlackAdd = 16 // ... + 16 (fixed by the owner's rule)
)

// gradCounterRow is one parse's numbers: the core, pinned C and the shortcut flag.
type gradCounterRow struct {
	name           string
	shortcut       bool
	lengthShortcut bool
	// validSameLenShortcut marks a validated same-length old-tree shortcut
	// with complete byte reuse; only it may use the reduced-token rule.
	validSameLenShortcut bool
	cLex                 int    // C lexed_lookahead events
	cWidth               int    // C largest version_count at a process version event
	cCreated             uint64 // C subtree creations (leaves + nodes - scratch + clones)
	cCountersOn          bool   // the oracle was built with gts_subtree_counters
	coreTokens           uint64
	coreRecords          uint64 // leaves + nodes + copies
	coreWidth            uint64
	coreSelected         uint64 // selectChildren comparisons (printed only)
}

// gradCountersVerdict applies the rule to one row.
func gradCountersVerdict(r gradCounterRow) (status, first string) {
	if r.cLex <= 0 {
		return "na", fmt.Sprintf("input=%s no C lexed_lookahead events", r.name)
	}
	if r.shortcut && r.validSameLenShortcut && !r.lengthShortcut {
		if r.coreTokens == 0 || r.coreTokens > uint64(r.cLex) {
			return "fail", fmt.Sprintf("input=%s shortcut tokens core=%d C=%d", r.name, r.coreTokens, r.cLex)
		}
		return "pass", ""
	}
	// Every other row, including a length-changing shortcut and a same-length
	// shortcut without complete byte reuse, takes the ordinary exact checks.
	if !r.cCountersOn {
		return "na", fmt.Sprintf("input=%s the oracle was built without gts_subtree_counters", r.name)
	}
	if r.cWidth <= 0 || r.cCreated == 0 {
		return "na", fmt.Sprintf("input=%s no C width or creations (width=%d creations=%d)", r.name, r.cWidth, r.cCreated)
	}
	if r.coreTokens == 0 || r.coreWidth == 0 {
		return "na", fmt.Sprintf("input=%s missing core counters tokens=%d width=%d", r.name, r.coreTokens, r.coreWidth)
	}
	if r.coreTokens != uint64(r.cLex) {
		return "fail", fmt.Sprintf("input=%s tokens core=%d C=%d", r.name, r.coreTokens, r.cLex)
	}
	if r.coreWidth != uint64(r.cWidth) {
		return "fail", fmt.Sprintf("input=%s processed width core=%d C=%d", r.name, r.coreWidth, r.cWidth)
	}
	if r.coreRecords*gradCountersSlackDen > r.cCreated*gradCountersSlackNum+gradCountersSlackAdd*gradCountersSlackDen {
		return "fail", fmt.Sprintf("input=%s new records core=%d C creations=%d bound=%d", r.name, r.coreRecords, r.cCreated, (r.cCreated*gradCountersSlackNum+gradCountersSlackAdd*gradCountersSlackDen)/gradCountersSlackDen)
	}
	return "pass", ""
}

// gradCMaxWidth is the largest version_count of the "process version" lines
// of a C parse log (as cParseVersionCount reads it).
func gradCMaxWidth(lines []string) int {
	max := 0
	for _, l := range lines {
		if !strings.HasPrefix(l, "process version:") {
			continue
		}
		for _, f := range strings.Split(l, ", ") {
			var n int
			if _, err := fmt.Sscanf(f, "version_count:%d", &n); err == nil && n > max {
				max = n
			}
		}
	}
	return max
}

// gradCounterNegative perturbs one number of a row for the negative check of
// item 6. GRAD_NEGATIVE_KIND picks it: tokens (default), width or records.
func gradCounterNegative(r *gradCounterRow) {
	switch os.Getenv("GRAD_NEGATIVE_KIND") {
	case "width":
		r.coreWidth++
	case "records":
		r.coreRecords = (r.cCreated*gradCountersSlackNum+gradCountersSlackAdd*gradCountersSlackDen)/gradCountersSlackDen + 1
	default:
		r.coreTokens = uint64(r.cLex) + 1
	}
}

// TestGraduationCountersRule checks the rule on made-up rows: each of the
// three parts alone fails a row that is otherwise equal, the records bound is
// exact, a shortcut keeps its rule, and missing data is n/a.
func TestGraduationCountersRule(t *testing.T) {
	base := gradCounterRow{name: "x", cLex: 50, cWidth: 2, cCreated: 100, cCountersOn: true, coreTokens: 50, coreRecords: 126, coreWidth: 2}
	// 1.10 x 100 + 16 = 126.
	cases := []struct {
		name   string
		edit   func(*gradCounterRow)
		status string
		reason string
	}{
		{"equal", func(r *gradCounterRow) {}, "pass", ""},
		{"records at the bound", func(r *gradCounterRow) { r.coreRecords = 126 }, "pass", ""},
		{"records over the bound only", func(r *gradCounterRow) { r.coreRecords = 127 }, "fail", "new records"},
		{"width only", func(r *gradCounterRow) { r.coreWidth = 3 }, "fail", "processed width"},
		{"width below C", func(r *gradCounterRow) { r.coreWidth = 1 }, "fail", "processed width"},
		{"tokens only", func(r *gradCounterRow) { r.coreTokens = 51 }, "fail", "tokens core"},
		{"fewer tokens", func(r *gradCounterRow) { r.coreTokens = 49 }, "fail", "tokens core"},
		{"fewer records pass", func(r *gradCounterRow) { r.coreRecords = 1 }, "pass", ""},
		{"zero creations is n/a", func(r *gradCounterRow) { r.cCreated = 0 }, "na", "no C width or creations"},
		{"no counters build is n/a", func(r *gradCounterRow) { r.cCountersOn = false }, "na", "without gts_subtree_counters"},
		{"no C width is n/a", func(r *gradCounterRow) { r.cWidth = 0 }, "na", "no C width"},
		{"core width 0 is n/a", func(r *gradCounterRow) { r.coreWidth = 0 }, "na", "missing core counters"},
		{"no C tokens is n/a", func(r *gradCounterRow) { r.cLex = 0 }, "na", "no C lexed_lookahead"},
		{"same-length shortcut inside C's tokens with complete reuse", func(r *gradCounterRow) {
			r.shortcut, r.validSameLenShortcut, r.coreTokens, r.coreWidth, r.coreRecords = true, true, 3, 0, 0
		}, "pass", ""},
		{"same-length shortcut with incomplete byte reuse", func(r *gradCounterRow) {
			r.shortcut, r.validSameLenShortcut, r.coreTokens, r.coreWidth, r.coreRecords = true, false, 3, 0, 0
		}, "na", "missing core counters"},
		{"shortcut with no token", func(r *gradCounterRow) { r.shortcut, r.validSameLenShortcut, r.coreTokens = true, true, 0 }, "fail", "shortcut tokens"},
		{"shortcut over C's tokens", func(r *gradCounterRow) { r.shortcut, r.validSameLenShortcut, r.coreTokens = true, true, 51 }, "fail", "shortcut tokens"},
		{"length shortcut width zero is not exempt", func(r *gradCounterRow) {
			r.shortcut, r.lengthShortcut, r.coreTokens, r.coreWidth, r.coreRecords = true, true, 1, 0, 12
		}, "na", "missing core counters"},
		{"length shortcut token mismatch", func(r *gradCounterRow) {
			r.shortcut, r.lengthShortcut, r.coreTokens, r.coreWidth, r.coreRecords = true, true, 1, 2, 12
		}, "fail", "tokens core"},
		{"length shortcut creation overflow", func(r *gradCounterRow) {
			r.shortcut, r.lengthShortcut, r.coreTokens, r.coreWidth, r.coreRecords = true, true, 50, 2, 127
		}, "fail", "new records"},
		{"length shortcut fully matching ordinary row", func(r *gradCounterRow) {
			r.shortcut, r.lengthShortcut, r.coreTokens, r.coreWidth, r.coreRecords = true, true, 50, 2, 12
		}, "pass", ""},
		{"length shortcut missing counters build", func(r *gradCounterRow) {
			r.shortcut, r.lengthShortcut, r.cCountersOn = true, true, false
		}, "na", "without gts_subtree_counters"},
	}
	for _, c := range cases {
		r := base
		c.edit(&r)
		status, first := gradCountersVerdict(r)
		if status != c.status || !strings.Contains(first, c.reason) {
			t.Errorf("%s: status=%s first=%q, want %s containing %q", c.name, status, first, c.status, c.reason)
		}
	}
	for _, kind := range []string{"", "width", "records"} {
		t.Setenv("GRAD_NEGATIVE_KIND", kind)
		r := base
		gradCounterNegative(&r)
		if status, _ := gradCountersVerdict(r); status != "fail" {
			t.Errorf("negative kind %q: status=%s, want fail", kind, status)
		}
	}
	if got := gradCMaxWidth([]string{"lexed_lookahead sym:x", "process version:0, version_count:1, state:1, row:0, col:0", "process version:1, version_count:3, state:2, row:0, col:0", "process version:0, version_count:2, state:1, row:0, col:1"}); got != 3 {
		t.Errorf("gradCMaxWidth = %d, want 3", got)
	}
}

func TestGraduationCounters(t *testing.T) {
	c := gradLoad(t)
	fixtures, problem := gradWorkInventory(t, c)
	if problem != "" {
		gradResult(6, "na", "fixtures=0 rows=0/0", problem)
		return
	}
	countersOn := sitter.SubtreeCountersEnabled()
	var rows []gradWorkRow
	var reports []string
	for _, fx := range fixtures {
		frows, report, status := gradMeasureWorkFixture(t, c, fx)
		if status != "" {
			kind, reason := "na", status
			if strings.HasPrefix(status, "fail:") {
				kind, reason = "fail", strings.TrimPrefix(status, "fail:")
			} else {
				reason = strings.TrimPrefix(status, "na:")
			}
			gradResult(6, kind, fmt.Sprintf("fixtures=%d rows=%d/%d counters=%t", len(fixtures), len(rows), 2*len(fixtures), countersOn), reason)
			return
		}
		rows = append(rows, frows...)
		reports = append(reports, report)
	}
	if gradNeg(6) && len(rows) > 0 {
		gradCounterNegative(&rows[0].Row)
	}
	status, first, completed := gradWorkRowsVerdict(fixtures, rows)
	gradResult(6, status, fmt.Sprintf("fixtures=%d rows=%d/%d %s counters=%t", len(fixtures), completed, 2*len(fixtures), strings.Join(reports, " "), countersOn), first)
}

// gradCaps is the sorted capture list (name, start, end) of a query on a Go tree.
func gradCaps(t *testing.T, lang *g.Language, tree *g.Tree, q string) []string {
	query, err := g.NewQuery(q, lang)
	if err != nil {
		t.Fatalf("Go query: %v", err)
	}
	set := map[string]bool{}
	for _, m := range query.Execute(tree) {
		for _, cp := range m.Captures {
			set[fmt.Sprintf("%s:%d-%d", cp.Name, cp.Node.StartByte(), cp.Node.EndByte())] = true
		}
	}
	return gradKeys(set)
}

func gradCapsC(t *testing.T, cl *sitter.Language, tree *sitter.Tree, q string, src []byte) []string {
	cq, qerr := sitter.NewQuery(cl, q)
	if qerr != nil {
		t.Fatalf("C query: %v", qerr)
	}
	defer cq.Close()
	cur := sitter.NewQueryCursor()
	defer cur.Close()
	matches := cur.Matches(cq, tree.RootNode(), src)
	names := cq.CaptureNames()
	set := map[string]bool{}
	for {
		m := matches.Next()
		if m == nil {
			break
		}
		if !cQueryMatchSatisfiesGeneralPredicates(m, cq, src) {
			continue
		}
		for _, cp := range m.Captures {
			set[fmt.Sprintf("%s:%d-%d", names[cp.Index], cp.Node.StartByte(), cp.Node.EndByte())] = true
		}
	}
	return gradKeys(set)
}

func gradKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func gradEqual(a, b []string) bool {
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

// gradMatchesGo preserves capture order and duplicate matches.
func gradMatchesGo(t *testing.T, lang *g.Language, tree *g.Tree, text string) []string {
	q, err := g.NewQuery(text, lang)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range q.Execute(tree) {
		row := fmt.Sprintf("%d", m.PatternIndex)
		for _, cp := range m.Captures {
			row += fmt.Sprintf(" %q:%d-%d", cp.Name, cp.Node.StartByte(), cp.Node.EndByte())
		}
		out = append(out, row)
	}
	sort.Strings(out)
	return out
}

func gradMatchesC(t *testing.T, lang *sitter.Language, tree *sitter.Tree, text string, src []byte) []string {
	q, err := sitter.NewQuery(lang, text)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	cur := sitter.NewQueryCursor()
	defer cur.Close()
	iter := cur.Matches(q, tree.RootNode(), src)
	names := q.CaptureNames()
	var out []string
	for m := iter.Next(); m != nil; m = iter.Next() {
		if !cQueryMatchSatisfiesGeneralPredicates(m, q, src) {
			continue
		}
		row := fmt.Sprintf("%d", m.PatternIndex)
		for _, cp := range m.Captures {
			row += fmt.Sprintf(" %q:%d-%d", names[cp.Index], cp.Node.StartByte(), cp.Node.EndByte())
		}
		out = append(out, row)
	}
	sort.Strings(out)
	return out
}

func gradFirstMatchDifference(got, want []string) string {
	i := 0
	for i < len(got) && i < len(want) && got[i] == want[i] {
		i++
	}
	if i < len(got) && (i == len(want) || got[i] < want[i]) {
		return "route=" + got[i]
	}
	return "expected=" + want[i]
}

// Item 7: highlight and tags query results on the item 1 inputs. The expected
// output is C's own query output on C's tree. Two extra patterns
// cover MISSING nodes and ERROR nodes; each supertype of the grammar gets a
// pattern too.
// Match differences are reported for review and do not change the verdict.
func TestGraduationQueries(t *testing.T) {
	c := gradLoad(t)
	queries := map[string]string{}
	if c.entry.HighlightQuery != "" {
		queries["highlight"] = c.entry.HighlightQuery
	}
	if tq := grammars.ResolveTagsQuery(*c.entry); tq != "" {
		queries["tags"] = tq
	}
	extra := "(MISSING) @missing\n(ERROR) @error\n"
	for _, s := range c.lang.SupertypeSymbols {
		if int(s) < len(c.lang.SymbolNames) {
			extra += fmt.Sprintf("(%s) @supertype\n", c.lang.SymbolNames[s])
		}
	}
	queries["missing-error-supertype"] = extra
	inputs := gradInputs(t, c.name)
	checked, diffs, viaPublicDefault, viaC := 0, 0, 0, 0
	matchChecked, matchDiffs, defaultMatchDiffs := 0, 0, 0
	matchFirst := ""
	first := ""
	names := make([]string, 0, len(queries))
	for k := range queries {
		names = append(names, k)
	}
	sort.Strings(names)
	loaded := make(map[string]bool)
	loadErrors, firstLoadError := 0, ""
	for _, name := range names {
		status, detail := "loaded", ""
		if _, err := g.NewQuery(queries[name], c.lang); err != nil {
			status, detail = "go_error", err.Error()
		} else if cq, err := sitter.NewQuery(c.cLang, queries[name]); err != nil {
			status, detail = "c_error", err.Error()
		} else {
			cq.Close()
			loaded[name] = true
		}
		fmt.Printf("GRADQUERY lang=%s query=%s status=%s detail=%q\n", c.name, name, status, detail)
		if status != "loaded" {
			loadErrors++
			if firstLoadError == "" {
				firstLoadError = fmt.Sprintf("query %s %s: %s", name, status, detail)
			}
		}
	}
	for _, in := range inputs {
		cTree := compactT3ParseC(t, c.cLang, in.Src)
		_, before, _ := bind.RouteCounters()
		rt, err := gradRoute(c.lang).Parse(in.Src)
		_, after, _ := bind.RouteCounters()
		if err != nil || rt == nil || after-before != 1 {
			t.Fatalf("item 7 input=%s served=%d error=%v", in.ID, after-before, err)
		}
		lt, err := gradDefault(c.lang).Parse(in.Src)
		if err != nil || lt == nil {
			t.Fatalf("%s: default parser: %v", in.ID, err)
		}
		for _, qn := range names {
			if !loaded[qn] {
				continue
			}
			q := queries[qn]
			got := gradCaps(t, c.lang, rt, q)
			// C's own query engine on C's tree is the judge. The default engine's result is
			// counted when it differs from C's: its tree can equal C's in structure and still
			// lack the hidden supertype ancestors that a supertype pattern reads.
			want := gradCapsC(t, c.cLang, cTree, q, in.Src)
			wantMatches := gradMatchesC(t, c.cLang, cTree, q, in.Src)
			gotMatches := gradMatchesGo(t, c.lang, rt, q)
			matchChecked++
			if !gradEqual(gradMatchesGo(t, c.lang, lt, q), wantMatches) {
				defaultMatchDiffs++
			}
			if !gradEqual(gotMatches, wantMatches) {
				matchDiffs++
				if matchFirst == "" {
					diff := gradFirstMatchDifference(gotMatches, wantMatches)
					row := strings.SplitN(diff, "=", 2)[1]
					pattern := strings.Fields(row)[0]
					matchFirst = fmt.Sprintf("query=%s input=%s pattern=%s first_difference=%q", qn, in.ID, pattern, diff)
				}
			}
			viaC++
			if !gradEqual(gradCaps(t, c.lang, lt, q), want) {
				viaPublicDefault++
			}
			checked++
			if gradNeg(7) {
				got = append(append([]string(nil), want...), "corrupted:0-0")
			}
			if !gradEqual(got, want) {
				diffs++
				if first == "" {
					first = fmt.Sprintf("%s %s: route %d captures, expected %d; %s", in.ID, qn, len(got), len(want), gradSymDiff(got, want))
				}
			}
		}
		rt.Release()
		lt.Release()
		cTree.Close()
	}
	status := "pass"
	switch {
	case diffs > 0:
		status = "fail"
	case loadErrors > 0:
		status, first = "na", firstLoadError
	case checked == 0:
		status, first = "na", fmt.Sprintf("input=%s comparisons=%d highlight=%t tags=%t", c.name, checked, queries["highlight"] != "", queries["tags"] != "")
	}
	omitted := []string{}
	for _, name := range []string{"highlight", "tags"} {
		if queries[name] == "" {
			omitted = append(omitted, name)
		}
	}
	if len(omitted) == 0 {
		omitted = append(omitted, "none")
	}
	if matchFirst != "" {
		fmt.Printf("GRADNOTE item=7 %s\n", matchFirst)
	}
	gradResult(7, status, fmt.Sprintf("omitted=%s queries=%s load_errors=%d inputs=%d comparisons=%d differences=%d default_engine_differs_from_c=%d expected_from_c=%d match_comparisons=%d match_differences=%d default_engine_match_differences=%d", strings.Join(omitted, "+"), strings.Join(names, "+"), loadErrors, len(inputs), checked, diffs, viaPublicDefault, viaC, matchChecked, matchDiffs, defaultMatchDiffs), first)
}

// gradSized builds a source of about target bytes. JSON uses an array and
// Protobuf uses a single header with several message declarations.
func gradSized(t *testing.T, name string, target int) []byte {
	if name == "proto" {
		var b strings.Builder
		b.WriteString("syntax = \"proto3\";\npackage graduation;\n\n")
		for n := 0; b.Len() < target; n++ {
			fmt.Fprintf(&b, `message WorkItem%d {
  string id = 1;
  repeated int64 values = 2;
  map<string, string> labels = 3;
  oneof result {
    string text = 4;
    bytes data = 5;
  }
}

`, n)
		}
		return []byte(b.String())
	}
	sample, _ := gradSample(t, name)
	if name == "json" {
		out, err := ccoreJSONArray(sample, target)
		if err != nil {
			t.Fatalf("gradSized json seed for %s: %v", name, err)
		}
		return out
	}
	var out []byte
	for len(out) < target {
		out = append(out, sample...)
		if len(out) > 0 && out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
	}
	return out
}

// gradEditAt returns the source with one space inserted at the first space
// or newline at or after at, and the edit.
func gradEditAt(src []byte, at int) ([]byte, g.InputEdit) {
	for at < len(src)-1 && src[at] != ' ' && src[at] != '\n' {
		at++
	}
	next := append(append(append([]byte(nil), src[:at]...), ' '), src[at:]...)
	p0 := gradPoint(src, at)
	return next, g.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at), NewEndByte: uint32(at + 1),
		StartPoint: p0, OldEndPoint: p0, NewEndPoint: gradPoint(next, at+1)}
}

// gradRSSHeadroom is how far above its size after setup the child's heap may grow
// before the collector must run.
const gradRSSHeadroom = 32 << 20

// gradResetPeakRSS makes the peak resident set size start again from the current
// size, after a collection that returns freed memory to the system. It returns the
// size the peak starts from. The setup of the child (loading the grammar and the C
// library, building the input) reaches a peak of its own that is the same for both
// arms and can be higher than the workload's; without the reset a comparison of
// two peaks compares that setup, not the parses.
//
// It also sets a soft memory limit gradRSSHeadroom above the memory the Go runtime
// holds now. The setup leaves a large live heap, and with the default pacing the
// collector would not run again until the heap had doubled: a short workload would
// then never be collected, and its peak would count every byte it allocated instead
// of the bytes it held. With the limit the collector runs as soon as the workload
// has allocated the headroom, in both arms alike.
func gradResetPeakRSS() (uint64, error) {
	runtime.GC()
	debug.FreeOSMemory()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	debug.SetMemoryLimit(int64(ms.Sys-ms.HeapReleased) + gradRSSHeadroom)
	if err := gradClearPeakRSS(); err != nil {
		return 0, err
	}
	peak, cur, err := gradProcRSS()
	if err != nil {
		return 0, err
	}
	// The peak may have grown a little between the reset and the read, not by much.
	if peak > cur+(16<<10) {
		return 0, fmt.Errorf("the peak was not reset: peak %d kB, current %d kB", peak, cur)
	}
	return peak, nil
}

// gradRSSEdits is the file of item 9's prepared edits: the SHA-256 of the
// source they apply to and the edits in order.
type gradRSSEdits struct {
	SourceSHA256 string
	Edits        []g.InputEdit
}

// gradWriteRSSEdits writes the prepared edits of a source.
func gradWriteRSSEdits(path string, src []byte, edits []g.InputEdit) error {
	b, err := json.Marshal(gradRSSEdits{SourceSHA256: gradSHA(src), Edits: edits})
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// gradReadRSSEdits reads prepared edits and checks that they were made for src.
func gradReadRSSEdits(path string, src []byte) ([]g.InputEdit, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f gradRSSEdits
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	if f.SourceSHA256 != gradSHA(src) {
		return nil, fmt.Errorf("prepared for source %s, not %s", f.SourceSHA256, gradSHA(src))
	}
	if len(f.Edits) != 1000 {
		return nil, fmt.Errorf("%d prepared edits, want 1000", len(f.Edits))
	}
	return f.Edits, nil
}

// Item 9, child process: one run of one workload; prints the peak resident set size
// that the workload reaches (maxrss_kb), measured from a peak that is reset after
// the setup (setup_rss_kb is the size it starts from).
//
//	GRAD_RSS_ARM=route|default GRAD_RSS_WORK=fresh|edits1000
func TestGraduationRSSChild(t *testing.T) {
	arm, work := os.Getenv("GRAD_RSS_ARM"), os.Getenv("GRAD_RSS_WORK")
	prepare := os.Getenv("GRAD_RSS_PREPARE") == "1"
	sourceFile := os.Getenv("GRAD_RSS_SOURCE_FILE")
	// The measured child reads the source the prepare step wrote and loads the
	// language without the arm-check parses: the prepare step already ran that
	// check in its own process, so a wrong arm still fails item 9 there.
	// Every other mode keeps the checked load.
	var c *gradCtx
	if arm == "route" && !prepare && sourceFile != "" {
		c = gradLoadMeasured(t)
	} else {
		c = gradLoad(t)
	}
	if arm == "" {
		t.Skip("set GRAD_RSS_ARM")
	}
	var p *g.Parser
	if arm != "route" && arm != "default" {
		t.Fatalf("item 9 arm=%q work=%q invalid arm", arm, work)
	}
	if work != "fresh" && work != "edits1000" {
		t.Fatalf("item 9 arm=%q work=%q invalid workload", arm, work)
	}
	if arm == "default" {
		const msg = "item 9 arm=default is run by scripts/graduation_gate.sh with the pinned legacy baseline binary (gotreesitter v0.59.0, cgo_harness/legacybaseline); this child measures only arm=route"
		fmt.Printf("GRADRSS arm=%s work=%s status=na source=%q bytes=0 reason=%q\n", arm, work, "", msg)
		t.Fatalf("item 9 arm=%s work=%s: %s", arm, work, msg)
	}
	_, served0, incr0 := bind.RouteCounters()
	p = gradRoute(c.lang)
	var src []byte
	var sourceName string
	if !prepare && sourceFile != "" {
		// Measured runs read the source the prepare step wrote, as the legacy
		// baseline reads the same file. Choosing a clean source with the C
		// oracle is setup work that belongs to the prepare step.
		b, err := os.ReadFile(sourceFile)
		if err != nil {
			t.Fatalf("item 9 arm=%s work=%s source file %s: %v", arm, work, sourceFile, err)
		}
		if len(b) == 0 {
			t.Fatalf("item 9 arm=%s work=%s source file %s is empty", arm, work, sourceFile)
		}
		src = b
		// The script passes the name the prepare step reported, so the
		// result lines name that file, not the prepared source file.
		sourceName = os.Getenv("GRAD_RSS_SOURCE_NAME")
		if sourceName == "" {
			sourceName = filepath.Base(sourceFile)
		}
	} else {
		src, sourceName = gradCleanSource(t, c, 1<<20)
		if src == nil {
			fmt.Printf("GRADRSS arm=%s work=%s status=na source=%q bytes=0 reason=%q\n", arm, work, sourceName, "no clean source")
			return
		}
	}
	sourceBytes := len(src)
	var prepared []g.InputEdit
	editsFile := os.Getenv("GRAD_RSS_EDITS_FILE")
	if work == "edits1000" && editsFile != "" && !prepare {
		// The edits were prepared once, outside the timed runs.
		var err error
		if prepared, err = gradReadRSSEdits(editsFile, src); err != nil {
			t.Fatalf("item 9 arm=%s work=%s prepared edits: %v", arm, work, err)
		}
	} else if work == "edits1000" {
		current := src
		used := make(map[uint32]bool)
		var gen benchfixtures.CleanEditGenerator
		sess := corecords.NewCleanSession(c.cLang, src)
		if sess != nil {
			defer sess.Close()
		}
		for step := 0; step < 1000; step++ {
			found := false
			for _, candidate := range gen.Candidates(current, "space+", 40, uint64(step)*7919) {
				proposal, err := gen.Apply(current, candidate)
				if err != nil || used[proposal.Edit.StartPoint.Row] {
					continue
				}
				var clean bool
				if sess != nil {
					e := proposal.Edit
					clean = sess.TryEdit(corecords.CleanEdit{
						StartByte:  e.StartByte,
						OldEndByte: e.OldEndByte,
						NewEndByte: e.NewEndByte,
						StartRow:   e.StartPoint.Row,
						StartCol:   e.StartPoint.Column,
						OldEndRow:  e.OldEndPoint.Row,
						OldEndCol:  e.OldEndPoint.Column,
						NewEndRow:  e.NewEndPoint.Row,
						NewEndCol:  e.NewEndPoint.Column,
					}, proposal.Source)
				} else {
					clean = gradCleanC(c, proposal.Source)
				}
				if !clean {
					continue
				}
				used[proposal.Edit.StartPoint.Row] = true
				gen.Accept(candidate)
				prepared = append(prepared, proposal.Edit)
				current, found = proposal.Source, true
				break
			}
			if !found {
				break
			}
		}
		if len(prepared) == 1000 && !gradCleanC(c, current) {
			fmt.Printf("GRADRSS arm=%s work=%s status=na source=%q bytes=%d reason=%q\n", arm, work, sourceName, len(src), "final edited source did not parse cleanly fresh in C")
			return
		}
		if len(prepared) != 1000 {
			fmt.Printf("GRADRSS arm=%s work=%s status=na source=%q bytes=%d reason=%q\n", arm, work, sourceName, len(src), fmt.Sprintf("only %d distinct C-clean line ends", len(prepared)))
			return
		}
		if prepare {
			if editsFile == "" {
				t.Fatalf("item 9 GRAD_RSS_PREPARE needs GRAD_RSS_EDITS_FILE")
			}
			if err := gradWriteRSSEdits(editsFile, src, prepared); err != nil {
				t.Fatalf("item 9 prepared edits: %v", err)
			}
			// The legacy baseline arm (run by the script) measures the same
			// source and edits; export the source it was prepared from.
			if sourceFile := os.Getenv("GRAD_RSS_SOURCE_FILE"); sourceFile != "" {
				if err := os.WriteFile(sourceFile, src, 0o644); err != nil {
					t.Fatalf("item 9 source file: %v", err)
				}
			}
			fmt.Printf("GRADRSSPREP status=pass source=%q bytes=%d edits=%d\n", sourceName, len(src), len(prepared))
			return
		}
	}
	runtime.GC()
	setupRSS, err := gradResetPeakRSS()
	if err != nil {
		t.Fatalf("item 9 arm=%s work=%s cannot reset the peak resident set size: %v", arm, work, err)
	}
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	if work == "edits1000" {
		// A run killed before its 25th edit still leaves a lower bound: the
		// peak after the first parse.
		if peak, _, err := gradProcRSS(); err == nil {
			fmt.Printf("GRADPROG arm=%s work=%s edits=0 maxrss_kb=%d setup_rss_kb=%d\n", arm, work, peak, setupRSS)
		}
		for i := 0; i < 1000; i++ {
			e := prepared[i]
			at := int(e.StartByte)
			next := make([]byte, 0, len(src)+1)
			next = append(next, src[:at]...)
			next = append(next, ' ')
			next = append(next, src[at:]...)
			tree.Edit(e)
			nt, err := p.ParseIncremental(next, tree)
			if err != nil || nt == nil {
				t.Fatalf("edit %d: %v", i, err)
			}
			if nt != tree {
				tree.Release()
			}
			tree, src = nt, next
			if i%25 == 24 { // progress lines survive a kill by the container's memory limit
				if peak, _, err := gradProcRSS(); err == nil {
					fmt.Printf("GRADPROG arm=%s work=%s edits=%d maxrss_kb=%d setup_rss_kb=%d\n", arm, work, i+1, peak, setupRSS)
				}
			}
		}
	}
	tree.Release()
	peakRSS, _, err := gradProcRSS()
	if err != nil {
		t.Fatalf("item 9 arm=%s work=%s cannot read the peak resident set size: %v", arm, work, err)
	}
	_, f, i := bind.RouteCounters()
	servedDelta, incrDelta := f-served0, i-incr0
	expectedIncr := int64(0)
	if work == "edits1000" {
		expectedIncr = 1000
	}
	if servedDelta != 1 || incrDelta != expectedIncr {
		t.Fatalf("item 9 arm=%s work=%s fresh=%d incremental=%d expected_incremental=%d", arm, work, servedDelta, incrDelta, expectedIncr)
	}
	fmt.Printf("GRADRSS arm=%s work=%s status=pass source=%q maxrss_kb=%d setup_rss_kb=%d bytes=%d core_fresh_served=%d core_incremental_served=%d\n", arm, work, sourceName, peakRSS, setupRSS, sourceBytes, servedDelta, incrDelta)
}

// Item 10: 20 seeded rounds per size, each in its own candidate/baseline
// process pair with alternating role order; the route side is timed here and the legacy
// side by the pinned baseline binary (gotreesitter v0.59.0,
// cgo_harness/legacybaseline, path in GRAD_LEGACY_BASELINE_BIN) on the same
// source and sites, in its own process. A cell passes when the route's
// median is at or below the baseline's median.
type gradTypedSite struct {
	label string
	text  []byte
	edit  g.InputEdit
}

func gradMedian(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[len(s)/2]
}
func gradRange(v []float64) (float64, float64) {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[0], s[len(s)-1]
}

// gradTimeCell resolves one comparison cell. GRAD_NEGATIVE=10 corrupts the
// expectation by making the baseline instant (0 ms), faster than any route
// median, so the cell must fail however fast the route is.
func gradTimeCell(routeMedian, baselineMedian float64, negative bool) (effectiveBaseline float64, pass bool) {
	effectiveBaseline = baselineMedian
	if negative {
		effectiveBaseline = 0
	}
	return effectiveBaseline, routeMedian <= effectiveBaseline
}

type gradBaselineTiming struct {
	seed      int64
	ms        float64
	editMS    float64
	reparseMS float64
}

// gradSeedOrder is the deterministic workload permutation for one seed. Both
// builds receive this identical order from the gate.
func gradSeedOrder(labels []string, seed int64) []string {
	out := append([]string(nil), labels...)
	rand.New(rand.NewSource(seed)).Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

type gradSeedSchedule struct {
	Seed           int64
	Labels         []string
	BaselineLabels []string
	CandidateFirst bool
}

func gradSeedSchedules(seeds []int64, labels []string) []gradSeedSchedule {
	out := make([]gradSeedSchedule, 0, len(seeds))
	for i, seed := range seeds {
		order := gradSeedOrder(labels, seed)
		out = append(out, gradSeedSchedule{Seed: seed, Labels: order, BaselineLabels: append([]string(nil), order...), CandidateFirst: i%2 == 0})
	}
	return out
}

// gradValidateSeedSchedules rejects missing or duplicate seeds, non-permutation
// workload orders, candidate/baseline order mismatches and non-alternating roles.
func gradValidateSeedSchedules(schedules []gradSeedSchedule, labels []string, seeds []int64) string {
	if len(schedules) != len(seeds) {
		return fmt.Sprintf("seed schedules=%d, want %d seeds", len(schedules), len(seeds))
	}
	wantSeed := map[int64]bool{}
	for _, seed := range seeds {
		if seed == 0 {
			return "seed 0 is not a seeded repetition"
		}
		if wantSeed[seed] {
			return fmt.Sprintf("duplicate seed %d in required seeds", seed)
		}
		wantSeed[seed] = true
	}
	gotSeed := map[int64]bool{}
	wantLabels := map[string]bool{}
	for _, l := range labels {
		wantLabels[l] = true
	}
	for i, sch := range schedules {
		if !wantSeed[sch.Seed] {
			return fmt.Sprintf("schedule %d has unexpected seed %d", i, sch.Seed)
		}
		if gotSeed[sch.Seed] {
			return fmt.Sprintf("duplicate seed %d", sch.Seed)
		}
		gotSeed[sch.Seed] = true
		if len(sch.Labels) != len(labels) || len(sch.BaselineLabels) != len(labels) {
			return fmt.Sprintf("seed %d workload order has %d labels, want %d", sch.Seed, len(sch.Labels), len(labels))
		}
		seen := map[string]bool{}
		for _, l := range sch.Labels {
			if !wantLabels[l] || seen[l] {
				return fmt.Sprintf("seed %d workload order visits %q more than once or not at all", sch.Seed, l)
			}
			seen[l] = true
		}
		if strings.Join(sch.Labels, ",") != strings.Join(sch.BaselineLabels, ",") {
			return fmt.Sprintf("seed %d candidate and baseline workload orders differ", sch.Seed)
		}
		if wantFirst := i%2 == 0; sch.CandidateFirst != wantFirst {
			return fmt.Sprintf("seed %d candidate-first=%t, want alternating %t", sch.Seed, sch.CandidateFirst, wantFirst)
		}
	}
	for seed := range wantSeed {
		if !gotSeed[seed] {
			return fmt.Sprintf("missing seed %d", seed)
		}
	}
	return ""
}

// gradBaselineTimingSetComplete requires exactly one observation per label
// and seed, with no unseeded or duplicate observations.
func gradBaselineTimingSetComplete(times map[string][]gradBaselineTiming, labels []string, seeds []int64) string {
	wantSeed := map[int64]bool{}
	for _, seed := range seeds {
		wantSeed[seed] = true
	}
	for _, label := range labels {
		seen := map[int64]bool{}
		for _, timing := range times[label] {
			if timing.seed == 0 || !wantSeed[timing.seed] {
				return fmt.Sprintf("label %s has an unseeded or unexpected observation seed=%d", label, timing.seed)
			}
			if seen[timing.seed] {
				return fmt.Sprintf("label %s has duplicate observations for seed %d", label, timing.seed)
			}
			seen[timing.seed] = true
		}
		for _, seed := range seeds {
			if !seen[seed] {
				return fmt.Sprintf("label %s is missing seed %d", label, seed)
			}
		}
	}
	return ""
}

// gradParseBaselineTimes parses GRADTIME lines printed by the legacy
// baseline binary (key=value fields) into per-label timings in print order.
func gradParseBaselineTimes(out string) map[string][]gradBaselineTiming {
	times := map[string][]gradBaselineTiming{}
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "GRADTIME ") {
			continue
		}
		fields := map[string]string{}
		for _, f := range strings.Fields(line) {
			if k, v, ok := strings.Cut(f, "="); ok {
				fields[k] = v
			}
		}
		label := fields["label"]
		ms, err := strconv.ParseFloat(fields["ms"], 64)
		if label == "" || err != nil {
			continue
		}
		timing := gradBaselineTiming{ms: ms}
		if v, err := strconv.ParseInt(fields["seed"], 10, 64); err == nil {
			timing.seed = v
		}
		if v, err := strconv.ParseFloat(fields["edit_ms"], 64); err == nil {
			timing.editMS = v
		}
		if v, err := strconv.ParseFloat(fields["reparse_ms"], 64); err == nil {
			timing.reparseMS = v
		}
		times[label] = append(times[label], timing)
	}
	return times
}

type gradBaselineSite struct {
	Label string
	Text  []byte
	Edit  g.InputEdit
}

// gradLegacyBaselineTimes writes src and sites to a temporary folder and
// runs the baseline binary's time mode on them for one size.
func gradLegacyBaselineTimes(bin string, lang string, size int, src []byte, sites []gradTypedSite, seed int64, order []string) (map[string][]gradBaselineTiming, error) {
	dir, err := os.MkdirTemp("", "grad-baseline-time-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	srcPath := filepath.Join(dir, "source")
	sitesPath := filepath.Join(dir, "sites.json")
	if err := os.WriteFile(srcPath, src, 0o644); err != nil {
		return nil, err
	}
	file := struct{ Sites []gradBaselineSite }{Sites: make([]gradBaselineSite, 0, len(sites))}
	for _, st := range sites {
		file.Sites = append(file.Sites, gradBaselineSite{Label: st.label, Text: st.text, Edit: st.edit})
	}
	siteBytes, err := json.Marshal(file)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(sitesPath, siteBytes, 0o644); err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, "time", "-lang", lang, "-source", srcPath, "-sites", sitesPath, "-seed", strconv.FormatInt(seed, 10), "-order", strings.Join(order, ","), "-size-kib", strconv.Itoa(size>>10))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &stdout)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 200 {
			detail = detail[len(detail)-200:]
		}
		return nil, fmt.Errorf("legacy baseline time run failed: %v: %s", err, detail)
	}
	times := gradParseBaselineTimes(stdout.String())
	labels := []string{"fresh"}
	for _, st := range sites {
		labels = append(labels, st.label)
	}
	if problem := gradBaselineTimingSetComplete(times, labels, []int64{seed}); problem != "" {
		return nil, fmt.Errorf("legacy baseline seed %d timings incomplete: %s", seed, problem)
	}
	return times, nil
}

// gradCandidateTimeRequest is one seed's candidate timing job: the source,
// the edit sites, the seed and the label order the child process times.
type gradCandidateTimeRequest struct {
	Lang  string
	Size  int
	Src   []byte
	Sites []gradTypedSite
	Seed  int64
	Order []string
}

// gradCandidateTimeLauncher runs one candidate timing job and returns the
// child's stdout (its GRADTIME lines). It is injected so tests can count
// dispatches without launching processes.
type gradCandidateTimeLauncher func(gradCandidateTimeRequest) (string, error)

// gradMeasureRoute times one seed on the candidate route in its own
// process (via launch) and validates the child's complete observations:
// exactly one GRADTIME per label for this seed, as for the baseline.
func gradMeasureRoute(req gradCandidateTimeRequest, launch gradCandidateTimeLauncher) (map[string][]gradBaselineTiming, error) {
	if launch == nil {
		return nil, fmt.Errorf("candidate seed %d: no launcher", req.Seed)
	}
	out, err := launch(req)
	if err != nil {
		return nil, fmt.Errorf("candidate seed %d: %w", req.Seed, err)
	}
	times := gradParseBaselineTimes(out)
	labels := []string{"fresh"}
	for _, st := range req.Sites {
		labels = append(labels, st.label)
	}
	if problem := gradBaselineTimingSetComplete(times, labels, []int64{req.Seed}); problem != "" {
		return nil, fmt.Errorf("candidate seed %d timings incomplete: %s", req.Seed, problem)
	}
	return times, nil
}

// gradBaselineTimeLauncher runs one baseline timing job for one seed and
// returns its per-label observations. It is injected so tests can count
// dispatches without launching the legacy baseline binary.
type gradBaselineTimeLauncher func(gradSeedSchedule) (map[string][]gradBaselineTiming, error)

// gradSeedScheduleMeasurements holds the per-label candidate (route) and
// baseline observations collected over a seed schedule.
type gradSeedScheduleMeasurements struct {
	routeVals     map[string][]float64
	routeEdits    map[string][]float64
	routeReparses map[string][]float64
	baseVals      map[string][]float64
	baseEdits     map[string][]float64
	baseReparses  map[string][]float64
}

// gradMeasureSeedSchedules runs the per-seed schedule shared by
// TestGraduationTime and its dispatch regression test: for each schedule
// it measures the candidate (through candidate, one child process per
// seed) and the baseline (through baseline), candidate-first or
// baseline-first per sch.CandidateFirst, requiring exactly one
// observation per label from each side. Both sides are measured even
// when the first fails; a baseline error takes precedence over a
// candidate error from the same seed. The first failing seed's merged
// error is returned with the measurements collected so far.
func gradMeasureSeedSchedules(schedules []gradSeedSchedule, labels []string, req gradCandidateTimeRequest, candidate gradCandidateTimeLauncher, baseline gradBaselineTimeLauncher) (gradSeedScheduleMeasurements, error) {
	m := gradSeedScheduleMeasurements{
		routeVals:     map[string][]float64{},
		routeEdits:    map[string][]float64{},
		routeReparses: map[string][]float64{},
		baseVals:      map[string][]float64{},
		baseEdits:     map[string][]float64{},
		baseReparses:  map[string][]float64{},
	}
	for _, label := range labels {
		m.routeVals[label], m.routeEdits[label], m.routeReparses[label] = []float64{}, []float64{}, []float64{}
		m.baseVals[label], m.baseEdits[label], m.baseReparses[label] = []float64{}, []float64{}, []float64{}
	}
	measureCandidate := func(sch gradSeedSchedule) error {
		r := req
		r.Seed = sch.Seed
		r.Order = sch.Labels
		times, err := gradMeasureRoute(r, candidate)
		if err != nil {
			return err
		}
		for _, label := range labels {
			if len(times[label]) != 1 {
				return fmt.Errorf("candidate seed %d label %s: %d observations, want 1", sch.Seed, label, len(times[label]))
			}
			timing := times[label][0]
			m.routeVals[label] = append(m.routeVals[label], timing.ms)
			m.routeEdits[label] = append(m.routeEdits[label], timing.editMS)
			m.routeReparses[label] = append(m.routeReparses[label], timing.reparseMS)
		}
		return nil
	}
	measureBaseline := func(sch gradSeedSchedule) error {
		if baseline == nil {
			return fmt.Errorf("baseline seed %d: no launcher", sch.Seed)
		}
		times, err := baseline(sch)
		if err != nil {
			return err
		}
		for _, label := range labels {
			if len(times[label]) != 1 {
				return fmt.Errorf("baseline seed %d label %s: %d observations, want 1", sch.Seed, label, len(times[label]))
			}
			timing := times[label][0]
			m.baseVals[label] = append(m.baseVals[label], timing.ms)
			m.baseEdits[label] = append(m.baseEdits[label], timing.editMS)
			m.baseReparses[label] = append(m.baseReparses[label], timing.reparseMS)
		}
		return nil
	}
	for _, sch := range schedules {
		var berr error
		var rerr error
		if sch.CandidateFirst {
			rerr = measureCandidate(sch)
			berr = measureBaseline(sch)
		} else {
			berr = measureBaseline(sch)
			rerr = measureCandidate(sch)
		}
		if rerr != nil && berr == nil {
			berr = rerr
		}
		if berr != nil {
			return m, berr
		}
	}
	return m, nil
}

// gradLaunchCandidateTimeChild writes the source and sites to a temporary
// folder and re-executes this test binary for the dedicated child test,
// one process per seed, mirroring gradLegacyBaselineTimes for the baseline.
func gradLaunchCandidateTimeChild(req gradCandidateTimeRequest) (string, error) {
	dir, err := os.MkdirTemp("", "grad-candidate-time-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	srcPath := filepath.Join(dir, "source")
	sitesPath := filepath.Join(dir, "sites.json")
	if err := os.WriteFile(srcPath, req.Src, 0o644); err != nil {
		return "", err
	}
	file := struct{ Sites []gradBaselineSite }{Sites: make([]gradBaselineSite, 0, len(req.Sites))}
	for _, st := range req.Sites {
		file.Sites = append(file.Sites, gradBaselineSite{Label: st.label, Text: st.text, Edit: st.edit})
	}
	siteBytes, err := json.Marshal(file)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(sitesPath, siteBytes, 0o644); err != nil {
		return "", err
	}
	cmd := exec.Command(os.Args[0],
		"-test.run=^TestGraduationTimeCandidateChild$",
		"-test.v", "-test.timeout=600s")
	cmd.Env = append(os.Environ(),
		"GRAD_TIME_CHILD=1",
		"GRAD_LANG="+req.Lang,
		"GRAD_TIME_SOURCE="+srcPath,
		"GRAD_TIME_SITES="+sitesPath,
		"GRAD_TIME_SEED="+strconv.FormatInt(req.Seed, 10),
		"GRAD_TIME_ORDER="+strings.Join(req.Order, ","),
		"GRAD_TIME_SIZE_KIB="+strconv.Itoa(req.Size>>10),
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 200 {
			detail = detail[len(detail)-200:]
		}
		return "", fmt.Errorf("candidate time child failed: %v: %s", err, detail)
	}
	return stdout.String(), nil
}

// TestGraduationTimeCandidateChild is the per-seed candidate child process
// for item 10, re-executed by gradLaunchCandidateTimeChild with
// GRAD_TIME_CHILD=1. It does the same warm-up as the legacy baseline (one
// fresh parse plus an edit+reparse per site), times one seeded round in
// the supplied order printing GRADTIME lines, and verifies the route
// counters for the round. Without the env marker it skips.
func TestGraduationTimeCandidateChild(t *testing.T) {
	if os.Getenv("GRAD_TIME_CHILD") != "1" {
		t.Skip("candidate time child only (GRAD_TIME_CHILD=1)")
	}
	c := gradLoad(t)
	src, err := os.ReadFile(os.Getenv("GRAD_TIME_SOURCE"))
	if err != nil {
		t.Fatalf("candidate child source: %v", err)
	}
	siteBytes, err := os.ReadFile(os.Getenv("GRAD_TIME_SITES"))
	if err != nil {
		t.Fatalf("candidate child sites: %v", err)
	}
	var file struct{ Sites []gradBaselineSite }
	if err := json.Unmarshal(siteBytes, &file); err != nil {
		t.Fatalf("candidate child sites json: %v", err)
	}
	seed, err := strconv.ParseInt(os.Getenv("GRAD_TIME_SEED"), 10, 64)
	if err != nil || seed == 0 {
		t.Fatalf("candidate child seed=%q err=%v", os.Getenv("GRAD_TIME_SEED"), err)
	}
	order := strings.Split(os.Getenv("GRAD_TIME_ORDER"), ",")
	kib, err := strconv.Atoi(os.Getenv("GRAD_TIME_SIZE_KIB"))
	if err != nil || kib == 0 {
		kib = len(src) >> 10
	}
	rp := gradRoute(c.lang)
	siteByLabel := map[string]gradBaselineSite{}
	for _, st := range file.Sites {
		siteByLabel[st.Label] = st
		base, err := rp.Parse(src)
		if err != nil || base == nil {
			t.Fatalf("warm-up parse: %v", err)
		}
		base.Edit(st.Edit)
		next, err := rp.ParseIncremental(st.Text, base)
		if err != nil || next == nil {
			base.Release()
			t.Fatalf("warm-up reparse: %v", err)
		}
		if base != next {
			base.Release()
		}
		next.Release()
	}
	_, beforeFresh, beforeIncr := bind.RouteCounters()
	for _, label := range order {
		if label == "fresh" {
			runtime.GC()
			t0 := time.Now()
			tree, err := rp.Parse(src)
			duration := time.Since(t0)
			if err != nil || tree == nil {
				t.Fatalf("fresh parse: %v", err)
			}
			fmt.Printf("GRADTIME label=fresh size_kib=%d seed=%d ms=%.6f\n", kib, seed, float64(duration.Nanoseconds())/1e6)
			tree.Release()
			continue
		}
		st, ok := siteByLabel[label]
		if !ok {
			t.Fatalf("candidate child unknown label %q", label)
		}
		base, err := rp.Parse(src)
		if err != nil || base == nil {
			t.Fatalf("edit base: %v", err)
		}
		runtime.GC()
		start := time.Now()
		base.Edit(st.Edit)
		editDuration := time.Since(start)
		reparseStart := time.Now()
		next, err := rp.ParseIncremental(st.Text, base)
		reparseDuration := time.Since(reparseStart)
		totalDuration := time.Since(start)
		if err != nil || next == nil {
			t.Fatalf("edit reparse: %v", err)
		}
		fmt.Printf("GRADTIME label=%s size_kib=%d seed=%d ms=%.6f edit_ms=%.6f reparse_ms=%.6f\n",
			st.Label, kib, seed,
			float64(totalDuration.Nanoseconds())/1e6,
			float64(editDuration.Nanoseconds())/1e6,
			float64(reparseDuration.Nanoseconds())/1e6)
		if base != next {
			base.Release()
		}
		next.Release()
	}
	_, afterFresh, afterIncr := bind.RouteCounters()
	if afterFresh-beforeFresh != int64(1+len(file.Sites)) || afterIncr-beforeIncr != int64(len(file.Sites)) {
		t.Fatalf("item 10 seed=%d fresh=%d want=%d incremental=%d want=%d", seed, afterFresh-beforeFresh, 1+len(file.Sites), afterIncr-beforeIncr, len(file.Sites))
	}
}

// TestGradMeasureRouteDispatchesOneChildPerSeed is the item 10 regression
// for process sharing: the candidate must be timed in a fresh child
// process per seed (as the baseline already is), not in this long-lived
// test process across all seeds. It drives gradMeasureSeedSchedules, the
// same schedule loop TestGraduationTime runs, with counting candidate and
// baseline launchers: each launcher must be dispatched exactly once per
// seed, in the schedule's candidate-first/baseline-first order, and a
// child whose GRADTIME lines omit a label must fail the round.
func TestGradMeasureRouteDispatchesOneChildPerSeed(t *testing.T) {
	gradRun(t)
	sites := []gradTypedSite{
		{label: "edit", text: []byte("package p //x\n")},
		{label: "typed", text: []byte("package p //y\n")},
	}
	labels := []string{"fresh", "edit", "typed"}
	seeds := make([]int64, 20)
	for i := range seeds {
		seeds[i] = int64(i + 1)
	}
	schedules := gradSeedSchedules(seeds, labels)
	calls, baseCalls := 0, 0
	var gotSeeds, gotBaseSeeds []int64
	var gotOrders, events []string
	fake := gradCandidateTimeLauncher(func(req gradCandidateTimeRequest) (string, error) {
		calls++
		gotSeeds = append(gotSeeds, req.Seed)
		gotOrders = append(gotOrders, strings.Join(req.Order, ">"))
		events = append(events, fmt.Sprintf("candidate:%d", req.Seed))
		var b strings.Builder
		for _, label := range req.Order {
			if label == "fresh" {
				fmt.Fprintf(&b, "GRADTIME label=fresh size_kib=%d seed=%d ms=1.000000\n", req.Size>>10, req.Seed)
			} else {
				fmt.Fprintf(&b, "GRADTIME label=%s size_kib=%d seed=%d ms=2.000000 edit_ms=0.500000 reparse_ms=1.500000\n", label, req.Size>>10, req.Seed)
			}
		}
		return b.String(), nil
	})
	baseline := gradBaselineTimeLauncher(func(sch gradSeedSchedule) (map[string][]gradBaselineTiming, error) {
		baseCalls++
		gotBaseSeeds = append(gotBaseSeeds, sch.Seed)
		events = append(events, fmt.Sprintf("baseline:%d", sch.Seed))
		times := map[string][]gradBaselineTiming{}
		for _, label := range sch.Labels {
			times[label] = []gradBaselineTiming{{seed: sch.Seed, ms: 3, editMS: 0.25, reparseMS: 2.75}}
		}
		return times, nil
	})
	req := gradCandidateTimeRequest{Lang: "go", Size: 32 << 10, Src: []byte("package p\n"), Sites: sites}
	measured, err := gradMeasureSeedSchedules(schedules, labels, req, fake, baseline)
	if err != nil {
		t.Fatalf("seed schedules: %v", err)
	}
	if calls != 20 {
		t.Fatalf("candidate launcher called %d times for 20 seeds, want one child process per seed", calls)
	}
	if baseCalls != 20 {
		t.Fatalf("baseline launcher called %d times for 20 seeds, want one dispatch per seed", baseCalls)
	}
	for i, seed := range seeds {
		if gotSeeds[i] != seed {
			t.Fatalf("candidate dispatch %d seed=%d, want %d", i, gotSeeds[i], seed)
		}
		if gotBaseSeeds[i] != seed {
			t.Fatalf("baseline dispatch %d seed=%d, want %d", i, gotBaseSeeds[i], seed)
		}
		if want := strings.Join(schedules[i].Labels, ">"); gotOrders[i] != want {
			t.Fatalf("candidate dispatch %d order=%q, want %q", i, gotOrders[i], want)
		}
	}
	var wantEvents []string
	for _, sch := range schedules {
		pair := []string{fmt.Sprintf("candidate:%d", sch.Seed), fmt.Sprintf("baseline:%d", sch.Seed)}
		if !sch.CandidateFirst {
			pair[0], pair[1] = pair[1], pair[0]
		}
		wantEvents = append(wantEvents, pair...)
	}
	if strings.Join(events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("dispatch events=%v, want %v", events, wantEvents)
	}
	for _, label := range labels {
		if len(measured.routeVals[label]) != 20 || len(measured.baseVals[label]) != 20 {
			t.Fatalf("label %s: route=%d baseline=%d observations, want 20 each", label, len(measured.routeVals[label]), len(measured.baseVals[label]))
		}
	}
	if measured.routeVals["fresh"][0] != 1 || measured.routeVals["edit"][0] != 2 || measured.baseVals["fresh"][0] != 3 {
		t.Fatalf("measurements route fresh=%v edit=%v baseline fresh=%v, want 1/2/3", measured.routeVals["fresh"], measured.routeVals["edit"], measured.baseVals["fresh"])
	}
	omit := gradCandidateTimeLauncher(func(req gradCandidateTimeRequest) (string, error) {
		return fmt.Sprintf("GRADTIME label=fresh size_kib=%d seed=%d ms=1.000000\n", req.Size>>10, req.Seed), nil
	})
	if _, err := gradMeasureSeedSchedules(gradSeedSchedules([]int64{99}, labels), labels, req, omit, baseline); err == nil {
		t.Fatal("a child omitting the edit/typed labels was accepted")
	}
	baselineOmit := gradBaselineTimeLauncher(func(sch gradSeedSchedule) (map[string][]gradBaselineTiming, error) {
		times := map[string][]gradBaselineTiming{}
		for _, label := range sch.Labels[:2] {
			times[label] = []gradBaselineTiming{{seed: sch.Seed, ms: 3}}
		}
		return times, nil
	})
	if _, err := gradMeasureSeedSchedules(gradSeedSchedules([]int64{99}, labels), labels, req, fake, baselineOmit); err == nil {
		t.Fatal("a baseline omitting a label was accepted")
	}
}

// TestGraduationTimePassesGradLaunchCandidateTimeChild pins the wiring
// TestGraduationTime uses for its candidate timing (finding 35): the
// cheap dispatch test injects a fake launcher and
// TestGraduationTimeCandidateChild skips unless GRAD_TIME_CHILD=1, so
// nothing else fails if TestGraduationTime stops launching the real
// per-seed child. It also pins the FU-088 wall-time reporting around
// that measurement (one wall@KiB part per size, timing the
// candidate+baseline children together).
func TestGraduationTimePassesGradLaunchCandidateTimeChild(t *testing.T) {
	gradRun(t)
	src, err := os.ReadFile("graduation_gate_c_test.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	const header = "func TestGraduationTime(t *testing.T) {"
	// Anchor at a line start so this test's own header literal above (and
	// its TestGraduationTimePasses... declaration) cannot match first.
	start := strings.Index(text, "\n"+header)
	if start < 0 {
		t.Fatalf("source pin: %q not found in graduation_gate_c_test.go", header)
	}
	rest := text[start+1+len(header):]
	end := strings.Index(rest, "\nfunc ")
	if end < 0 {
		t.Fatal("source pin: no top-level func after TestGraduationTime")
	}
	body := rest[:end]
	if n := strings.Count(body, "gradLaunchCandidateTimeChild, baseline)"); n != 1 {
		t.Fatalf("TestGraduationTime passes gradLaunchCandidateTimeChild, baseline) %d times, want exactly 1 (the real per-seed child launcher)", n)
	}
	if n := strings.Count(body, "wall@%dKiB="); n != 1 {
		t.Fatalf("TestGraduationTime reports wall@%%dKiB= %d times, want exactly 1 (FU-088 wall time per size)", n)
	}
	if n := strings.Count(body, "time.Since(wallStart)"); n != 1 {
		t.Fatalf("TestGraduationTime times the seed schedules with time.Since(wallStart) %d times, want exactly 1", n)
	}
}

func TestGraduationTime(t *testing.T) {
	c := gradLoad(t)
	const rounds = 20
	bin := os.Getenv("GRAD_LEGACY_BASELINE_BIN")
	if bin == "" {
		gradResult(10, "fail", "rounds=0 baseline=v0.59.0 baseline_build=failed", "legacy baseline binary not supplied (GRAD_LEGACY_BASELINE_BIN unset); scripts/graduation_gate.sh builds cgo_harness/legacybaseline (gotreesitter v0.59.0)")
		return
	}
	if info, err := os.Stat(bin); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		gradResult(10, "fail", "rounds=0 baseline=v0.59.0 baseline_build=failed", fmt.Sprintf("legacy baseline binary %s is not executable: %v", bin, err))
		return
	}
	status, first := "pass", ""
	var parts, unavailable []string
	seedReceipt := ""
	for _, size := range []int{32 << 10, 137 << 10, 1 << 20} {
		src, sourceName := gradCleanSource(t, c, size)
		if src == nil {
			unavailable = append(unavailable, fmt.Sprintf("%dKiB: no clean source (%s)", size>>10, sourceName))
			parts = append(parts, fmt.Sprintf("fresh@%dKiB source=%q bytes=0 status=na", size>>10, sourceName))
			continue
		}
		var sites []gradTypedSite
		for _, kind := range []struct{ label, candidate string }{{"edit", "space+"}, {"typed", "type"}, {"deleted", "del"}, {"same_length", "same"}} {
			var gen benchfixtures.CleanEditGenerator
			candidates := gen.Candidates(src, kind.candidate, 40, 0)
			middle := len(src) / 2
			distance := func(at int) int {
				if at < middle {
					return middle - at
				}
				return at - middle
			}
			sort.SliceStable(candidates, func(i, j int) bool { return distance(candidates[i].At) < distance(candidates[j].At) })
			found := false
			for _, candidate := range candidates {
				proposal, err := gen.Apply(src, candidate)
				if err == nil && gradCleanC(c, proposal.Source) {
					sites = append(sites, gradTypedSite{label: kind.label, text: proposal.Source, edit: proposal.Edit})
					found = true
					break
				}
			}
			if !found {
				unavailable = append(unavailable, fmt.Sprintf("%s@%dKiB: no C-clean edit", kind.label, size>>10))
			}
		}
		rp := gradRoute(c.lang)
		for _, st := range sites {
			base, err := rp.Parse(src)
			if err != nil || base == nil {
				t.Fatalf("warm-up parse: %v", err)
			}
			base.Edit(st.edit)
			next, err := rp.ParseIncremental(st.text, base)
			if err != nil || next == nil {
				t.Fatalf("warm-up reparse: %v", err)
			}
			if base != next {
				base.Release()
			}
			next.Release()
		}
		labels := []string{"fresh"}
		siteByLabel := map[string]gradTypedSite{}
		for _, st := range sites {
			labels = append(labels, st.label)
			siteByLabel[st.label] = st
		}
		seeds := make([]int64, rounds)
		for i := range seeds {
			seeds[i] = int64(i + 1)
		}
		schedules := gradSeedSchedules(seeds, labels)
		if problem := gradValidateSeedSchedules(schedules, labels, seeds); problem != "" {
			status = "fail"
			if first == "" {
				first = problem
			}
			break
		}
		var schedParts []string
		for _, sch := range schedules {
			role := "baseline-first"
			if sch.CandidateFirst {
				role = "candidate-first"
			}
			schedParts = append(schedParts, fmt.Sprintf("%d:%s:%s", sch.Seed, strings.Join(sch.Labels, ">"), role))
		}
		seedReceipt = strings.Join(schedParts, ";")
		baseline := gradBaselineTimeLauncher(func(sch gradSeedSchedule) (map[string][]gradBaselineTiming, error) {
			return gradLegacyBaselineTimes(bin, c.name, size, src, sites, sch.Seed, sch.Labels)
		})
		wallStart := time.Now()
		measurements, merr := gradMeasureSeedSchedules(schedules, labels, gradCandidateTimeRequest{Lang: c.name, Size: size, Src: src, Sites: sites}, gradLaunchCandidateTimeChild, baseline)
		if merr != nil {
			status = "fail"
			if first == "" {
				first = merr.Error()
			}
			break
		}
		parts = append(parts, fmt.Sprintf("wall@%dKiB=%.1fms children=%d", size>>10, float64(time.Since(wallStart).Nanoseconds())/1e6, 2*len(schedules)))
		routeVals := measurements.routeVals
		routeEdits := measurements.routeEdits
		routeReparses := measurements.routeReparses
		baseVals := measurements.baseVals
		baseEdits := measurements.baseEdits
		baseReparses := measurements.baseReparses
		compare := func(label string, routeValues []float64) {
			mr := gradMedian(routeValues)
			baseValues := baseVals[label]
			baseEdits := baseEdits[label]
			baseReparses := baseReparses[label]
			ml := gradMedian(baseValues)
			effectiveBaseline, pass := gradTimeCell(mr, ml, gradNeg(10))
			lo0, hi0 := gradRange(routeValues)
			lo1, hi1 := gradRange(baseValues)
			part := fmt.Sprintf("%s@%dKiB source=%q bytes=%d route=%.2fms[%.2f-%.2f] baseline=%.2fms[%.2f-%.2f]", label, size>>10, sourceName, len(src), mr, lo0, hi0, effectiveBaseline, lo1, hi1)
			if label != "fresh" {
				part += fmt.Sprintf(" route_edit=%.2fms route_reparse=%.2fms baseline_edit=%.2fms baseline_reparse=%.2fms", gradMedian(routeEdits[label]), gradMedian(routeReparses[label]), gradMedian(baseEdits), gradMedian(baseReparses))
			}
			parts = append(parts, part)
			if !pass {
				status = "fail"
				if first == "" {
					first = fmt.Sprintf("%s at %d KiB: route median %.2f ms, baseline %.2f ms", label, size>>10, mr, effectiveBaseline)
				}
			}
		}
		compare("fresh", routeVals["fresh"])
		for _, st := range sites {
			compare(st.label, routeVals[st.label])
		}
	}
	if status == "pass" && len(unavailable) > 0 {
		status, first = "na", strings.Join(unavailable, "; ")
	}
	gradResult(10, status, fmt.Sprintf("rounds=%d seeds=%d baseline=v0.59.0 seed_schedules=%s cells: %s", rounds, rounds, seedReceipt, strings.Join(parts, " ")), first)
}

// gradSymDiff names the first capture that only one side has.
func gradSymDiff(got, want []string) string {
	in := func(l []string, x string) bool {
		for _, y := range l {
			if y == x {
				return true
			}
		}
		return false
	}
	for _, x := range got {
		if !in(want, x) {
			return "only in route: " + x
		}
	}
	for _, x := range want {
		if !in(got, x) {
			return "only in expected: " + x
		}
	}
	return "same set"
}
