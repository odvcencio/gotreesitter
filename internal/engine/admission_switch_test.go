//lint:file-ignore SA1019 tests deprecated gotreesitter.NewTree contract on live core trees

package engine_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified/certifiedtest"
	"github.com/odvcencio/gotreesitter/internal/diag"
)

const ccoreAllModes = 1 | 2 | 4
const ccoreModesIncr = ccoreAllModes | 8

func ccoreCertifyAll() func() {
	return CcoreTestCertify(ccoreAllModes, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")
}

func ccoreRouteLang(t testing.TB, name string) *gts.Language {
	t.Helper()
	e := grammars.DetectLanguageByName(name)
	if e == nil || e.Language() == nil {
		t.Fatalf("language %q unavailable: the test would compare nothing", name)
	}
	return e.Language()
}

func ccoreRouteParser(lang *gts.Language) *gts.Parser {
	return gts.NewParser(lang)
}

func ccoreJSONSource(n int) []byte {
	var b strings.Builder
	b.WriteString("[\n")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "  {\"k\": %d, \"v\": [1, 2, \"x\"]}", i)
	}
	b.WriteString("\n]\n")
	return []byte(b.String())
}

func ccoreInsert(src []byte, at int, b byte) ([]byte, gts.InputEdit) {
	out := append(append(append([]byte(nil), src[:at]...), b), src[at:]...)
	p0 := ccorePoint(src, at)
	return out, gts.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at), NewEndByte: uint32(at + 1),
		StartPoint: p0, OldEndPoint: p0, NewEndPoint: ccorePoint(out, at+1)}
}

func ccorePoint(src []byte, at int) gts.Point {
	var pt gts.Point
	for _, b := range src[:at] {
		if b == '\n' {
			pt.Row, pt.Column = pt.Row+1, 0
		} else {
			pt.Column++
		}
	}
	return pt
}

func ccoreSExpr(tree *gts.Tree, lang *gts.Language) string { return tree.RootNode().SExpr(lang) }

func ccoreRouteSample(t testing.TB, name string) ([]byte, string) {
	t.Helper()
	raw, err := os.ReadFile(repoPath("internal", "benchfixtures", "real_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest v1InvariantCorpusManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, row := range manifest.Entries {
		if row.Language == name && row.Role == "sample" && row.CommittedPath != "" {
			src, err := os.ReadFile(repoPath("internal", "benchfixtures", row.CommittedPath))
			if err != nil {
				t.Fatal(err)
			}
			return src, "r4"
		}
	}
	return []byte(grammars.ParseSmokeSample(name)), "smoke"
}

func ccoreDeepJSON(depth int) []byte {
	return []byte(strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth) + "\n")
}

func ccoreWideJSON(n int) []byte {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "%d", i)
	}
	b.WriteString("]\n")
	return []byte(b.String())
}

func ccorePythonSource(minBytes int) []byte {
	var b strings.Builder
	for i := 0; b.Len() < minBytes; i++ {
		fmt.Fprintf(&b, "def f%d(a):\n    return a + %d\n\n", i, i)
	}
	return []byte(b.String())
}

func TestCcoreRouteChargesTheWholeFootprintDuringConversion(t *testing.T) {
	defer CcoreTestViewsOn(true)() // unified views; there is no disabled mode
	lang := ccoreRouteLang(t, "json")
	for _, c := range []struct {
		name string
		src  []byte
	}{{"deep", ccoreDeepJSON(2000)}, {"wide", ccoreWideJSON(30000)}} {
		t.Run(c.name, func(t *testing.T) {
			defer ccoreCertifyAll()()
			// The ledger counts the capacity a request starts with and every array it makes, so a
			// parser or an arena taken warm from a pool changes the total. The probe run and the
			// budget run both start cold: the pools are drained before each, so the totals are
			// equal and the test does not depend on what the collector did to the pools.
			cold := func() { CcoreTestDrainPool(lang) }
			probe := func() (parse, total int) {
				var base, alloc, held int64
				stop := CcoreTestAccountProbe(func(b, a, _, h int64) { base, alloc, held = b, a, h })
				cold()
				p := ccoreRouteParser(lang)
				p.SetMemoryBudgetBytes(1 << 40) // a limit that is never reached keeps the ledger on
				tr, err := p.Parse(c.src)
				stop()
				total, parse = int(base+alloc), int(base+alloc-held)
				if err != nil || tr == nil || !CcoreTestFromCore(tr) {
					t.Fatalf("no budget: parse %v, linked %t", err, tr != nil && CcoreTestFromCore(tr))
				}
				tr.Release()
				return
			}
			parse, total := probe()
			if total <= parse+1 {
				t.Fatalf("conversion added nothing to the footprint: parse %d, total %d", parse, total)
			}
			budget := int64(total - 1) // the parse passes it; the conversion does not
			var routed *gts.Tree
			var decl map[string]int64
			var served int64
			for attempt := 0; attempt < 5; attempt++ {
				cold()
				rp := ccoreRouteParser(lang)
				rp.SetMemoryBudgetBytes(budget)
				CcoreTestReset()
				var err error
				routed, err = rp.Parse(c.src)
				if err != nil || routed == nil {
					t.Fatalf("parse: %v", err)
				}
				decl, served = CcoreTestCounters()
				if routed.ParseRuntime().StopReason == gts.ParseStopMemoryBudget {
					break
				}
				routed.Release()
				parse, total = probe()
				budget = int64(total - 1)
			}
			defer routed.Release()
			if served != 1 || len(decl) != 0 || !CcoreTestFromCore(routed) {
				t.Errorf("budget %d (parse %d, total %d): core served %d, declines %v, fromCore %t", budget, parse, total, served, decl, CcoreTestFromCore(routed))
			}
			if routed.ParseRuntime().StopReason != gts.ParseStopMemoryBudget || !routed.ParseStoppedEarly() {
				t.Errorf("routed stop %q early=%t, want %q", routed.ParseRuntime().StopReason, routed.ParseStoppedEarly(), gts.ParseStopMemoryBudget)
			}
			if root := routed.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
				t.Errorf("stopped tree root = %v, want empty ERROR root", root)
			}
			t.Logf("%s: parse footprint %d, conversion total %d, routed stop %q", c.name, parse, total, routed.ParseRuntime().StopReason)
		})
	}
}

func TestCcoreRouteServesFreshAndOwnsNothing(t *testing.T) {
	lang := ccoreCopyLanguage(ccoreRouteLang(t, "json"))
	CcoreTestSetBlob(lang, [32]byte{1})
	defer ccoreCertifyAll()()
	src := ccoreJSONSource(200)
	p := ccoreRouteParser(lang)
	CcoreTestReset()
	tree, err := p.Parse(src)
	if err != nil || tree == nil || !CcoreTestFromCore(tree) {
		t.Fatalf("Parse: %v", err)
	}
	defer tree.Release()
	if n := CcoreTestPooledRecords(lang); n != 0 {
		t.Fatalf("the core's arena holds %d records after the call", n)
	}
	edited, edit := ccoreInsert(src, 40, ' ')
	tree.Edit(edit) // the public tree's own edit
	next, err := p.ParseIncremental(edited, tree)
	if err != nil || next == nil || next == tree || !CcoreTestFromCore(next) {
		t.Fatalf("ParseIncremental: %v", err)
	}
	defer next.Release()
	if decl, served := CcoreTestCounters(); served != 2 || len(decl) != 0 {
		t.Fatalf("served %d fresh parses, declines %v; want 2 (the parse and the reparse)", served, decl)
	}
	fresh, _ := ccoreRouteParser(lang).Parse(edited)
	defer fresh.Release()
	if ccoreSExpr(next, lang) != ccoreSExpr(fresh, lang) {
		t.Fatal("the reparse differs from the fresh parse")
	}
	cp := next.Copy()
	defer cp.Release()
	if cp.RootNode().Child(0).ParseState() != next.RootNode().Child(0).ParseState() {
		t.Fatal("a copy of a core tree lost the meaning of ParseState")
	}
}

func TestCcoreRouteEnforcesEveryMemoryLimit(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(3000)
	defer ccoreCertifyAll()()
	check := func(name string, configure func(*gts.Parser)) {
		t.Helper()
		// 1. the route alone: the core returns an empty stopped tree directly
		rp := ccoreRouteParser(lang)
		configure(rp)
		CcoreTestReset()
		tr, ok := CcoreTestFullParse(rp, src)
		decl, served := CcoreTestCounters()
		if tr == nil || !ok || served != 1 || len(decl) != 0 || tr.ParseStopReason() != gts.ParseStopMemoryBudget || !CcoreTestFromCore(tr) {
			t.Errorf("%s: route alone: tree %t, ok %t, core served %d, declines %v, reason %v; want core empty stopped tree for memory", name, tr != nil, ok, served, decl, tr)
		}
		if tr != nil {
			if root := tr.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
				t.Errorf("%s: route alone: want empty ERROR root", name)
			}
			tr.Release()
		}
		// 2. the certified arm through Parse: the core serves the stop directly without falling back
		cp := ccoreRouteParser(lang)
		configure(cp)
		CcoreTestReset()
		got, err := cp.Parse(src)
		decl, served = CcoreTestCounters()
		if err != nil || got == nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		defer got.Release()
		reason := got.ParseRuntime().StopReason
		if served != 1 || len(decl) != 0 || !CcoreTestFromCore(got) {
			t.Errorf("%s: certified arm: core served %d, declines %v, tree from core %t; want core served directly with no declines", name, served, decl, CcoreTestFromCore(got))
		}
		if reason != gts.ParseStopMemoryBudget {
			t.Errorf("%s: certified arm stop reason %q; want %q", name, reason, gts.ParseStopMemoryBudget)
		}
	}
	check("SetMemoryBudgetBytes", func(p *gts.Parser) { p.SetMemoryBudgetBytes(1 << 20) })
	t.Run("budget from the environment", func(t *testing.T) {
		t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
		ResetParseEnvConfigCacheForTests()
		t.Cleanup(ResetParseEnvConfigCacheForTests)
		check("GOT_PARSE_MEMORY_BUDGET_MB", func(*gts.Parser) {})
	})
	// GOT_PARSE_MEMORY_HARD_CEILING_MB is the present engine's heap-growth backstop, armed
	// around the whole routed attempt (TestCcoreRouteHardCeilingSeesMemoryOutsideTheCoreAccounting).
	budget, _, hooked, atBudget := CcoreTestLimits(gts.NewParser(lang), len(src))
	if budget <= 0 || !hooked || atBudget != gts.ParseStopMemoryBudget {
		t.Errorf("default budget %d, hook %t, poll at the budget gives %q", budget, hooked, atBudget)
	}
}

func TestCcoreRouteBudgetsMatchThePresentEngineInFreshProcesses(t *testing.T) {
	if os.Getenv("CCORE_BUDGET_PROCESSES") == "" {
		t.Skip("starts fresh test processes; set CCORE_BUDGET_PROCESSES=1")
	}
	run := func(arm string, kib int) map[string]string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCcoreRouteBudgetChild$", "-test.count=1", "-test.v")
		var env []string
		for _, kv := range os.Environ() { // a control variable inherited from the caller must not reach the child
			if !strings.HasPrefix(kv, "CCORE_BUDGET_CHILD=") && !strings.HasPrefix(kv, "CCORE_BUDGET_MIB=") && !strings.HasPrefix(kv, "CCORE_BUDGET_VIEWS=") {
				env = append(env, kv)
			}
		}
		cmd.Env = append(env, "CCORE_BUDGET_CHILD="+arm, fmt.Sprintf("CCORE_BUDGET_MIB=%d", kib), "CCORE_BUDGET_VIEWS=true", "GTS_TEST_CCORE_ROUTE=0", "GOMAXPROCS=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %d KiB: %v\n%s", arm, kib, err, out)
		}
		res := map[string]string{}
		for _, l := range strings.Split(string(out), "\n") {
			for _, key := range []string{"CCBUDGET ", "CCTREES ", "CCCORE ", "CCSERVED "} {
				if strings.HasPrefix(l, key) {
					res[key] = strings.TrimPrefix(l, key)
				}
			}
		}
		if res["CCBUDGET "] == "" || res["CCTREES "] == "" || res["CCCORE "] == "" || res["CCSERVED "] == "" {
			t.Fatalf("%s %d KiB: incomplete result lines\n%s", arm, kib, out)
		}
		return res
	}
	compared, viewsServed := 0, 0
	transcript := func(res map[string]string) ccoreBudgetTranscript {
		return ccoreBudgetTranscript{
			reasons:    strings.Split(res["CCBUDGET "], ","),
			trees:      strings.Split(res["CCTREES "], ","),
			coreLine:   res["CCCORE "],
			servedMask: res["CCSERVED "],
		}
	}
	// Obtain a reference tree at a large budget (256 MiB = 262144 KiB).
	ref := transcript(run("certified", 256*1024))
	if _, err := ccoreBudgetReferenceTree(ref); err != nil {
		t.Fatalf("reference transcript: %v (reasons=%v trees=%v core=%q mask=%q)", err, ref.reasons, ref.trees, ref.coreLine, ref.servedMask)
	}
	// Tight budgets (that must trigger memory_budget stops in a fresh process)
	// Tight and middle budgets on the unified core route, plus one normal
	// budget. The 3000-object JSON source's footprint is above 5 MiB and at
	// most 6 MiB, so 64 KiB and 2 MiB are tight rows that must stop every
	// request: they catch the route admitting more than the budget allows
	// well below the footprint. The 4 MiB row accepts either outcome, so a
	// memory improvement that brings the footprint to 4 MiB or less passes
	// instead of failing this lane. The 8 MiB row must accept every request.
	// Core counters and the served mask say the core handled each request,
	// including returning a stopped tree; reasons/trees say the outcome, so
	// served=6 does not imply accepted.
	for _, tc := range []struct {
		label string
		kib   int
		want  ccoreBudgetExpectation
	}{
		{"64KiB", 64, ccoreBudgetExpectStop},
		{"2MiB", 2 * 1024, ccoreBudgetExpectStop},
		{"4MiB", 4 * 1024, ccoreBudgetExpectEither},
		{"8MiB", 8 * 1024, ccoreBudgetExpectAccept},
	} {
		got := transcript(run("certified", tc.kib))
		accepted, err := ccoreBudgetTranscriptVerdict(ref, got, tc.want)
		if err != nil {
			t.Errorf("%s: %v (core %q mask %q reasons=%v trees=%v)", tc.label, err, got.coreLine, got.servedMask, got.reasons, got.trees)
		}
		viewsServed += accepted
		compared++
	}
	if compared == 0 {
		t.Fatal("nothing was compared")
	}
	if viewsServed == 0 {
		t.Fatal("no accepted request was compared against the 256 MiB reference")
	}
	t.Logf("unified core served %d of 24 requests as accepted under these budgets", viewsServed)
	countLine, acceptedLine := ccoreBudgetCountLines(compared, viewsServed)
	fmt.Println(countLine)
	fmt.Println(acceptedLine)
}

type gradStoreObservation struct {
	firstSlots, firstBytes             int
	settledSlots, settledBytes         int
	maxAfter100Slots, maxAfter100Bytes int
	maxSlots, maxBytes                 int
	edits                              int
	started                            bool
}

// observe records one accepted edit's live slots and page bytes. Edit numbers
// are 1-based: edit 1 is the first tree, edit 100 is the settled sample, and
// edits after 100 feed the post-settle maximum.
func (o *gradStoreObservation) observe(edit, slots, bytes int) {
	if edit < 1 {
		return
	}
	if !o.started {
		o.firstSlots, o.firstBytes = slots, bytes
		o.started = true
	}
	if slots > o.maxSlots {
		o.maxSlots = slots
	}
	if bytes > o.maxBytes {
		o.maxBytes = bytes
	}
	if edit == 100 {
		o.settledSlots, o.settledBytes = slots, bytes
	}
	if edit > 100 {
		if slots > o.maxAfter100Slots {
			o.maxAfter100Slots = slots
		}
		if bytes > o.maxAfter100Bytes {
			o.maxAfter100Bytes = bytes
		}
	}
	if edit > o.edits {
		o.edits = edit
	}
}

func gradStoreBoundOK(o gradStoreObservation, served, fallbacks int) bool {
	if o.firstSlots <= 0 || o.settledSlots <= 0 || o.edits != 300 || served != 300 || fallbacks != 0 {
		return false
	}
	if int64(o.maxSlots)*2 > int64(o.firstSlots)*5 { // session maximum at 2.5x the first tree
		return false
	}
	if int64(o.maxAfter100Slots)*100 > int64(o.settledSlots)*105 { // post-100 growth at 5%
		return false
	}
	return true
}

type gradStopDecisionInput struct {
	check, baseWant, got string
	served               int64
	decl                 map[string]int64
	strictBudgetStopped  bool
	negative             bool
}

func (in gradStopDecisionInput) evaluatedWant() string {
	if in.negative {
		return in.baseWant + "!"
	}
	return in.baseWant
}

func (in gradStopDecisionInput) ok() bool {
	return gradSafetyStopOK(in.check, "", in.got, in.evaluatedWant(), in.served, in.decl, in.strictBudgetStopped)
}

type gradIncrSnapshot struct {
	served    int64
	fallbacks map[string]int64
}

func gradIncrSnapshotNow() gradIncrSnapshot {
	fb, served := CcoreTestIncr()
	return gradIncrSnapshot{served: served, fallbacks: fb}
}

func (s gradIncrSnapshot) fallbackTotal() int64 {
	var n int64
	for _, v := range s.fallbacks {
		n += v
	}
	return n
}

func gradIncrDeltaOK(before, after gradIncrSnapshot, wantServed int64) bool {
	return after.served-before.served == wantServed && after.fallbackTotal()-before.fallbackTotal() == 0
}

type gradReaderStep struct {
	source []byte
	edit   gts.InputEdit
}

func gradInverseEdit(e gts.InputEdit) gts.InputEdit {
	return gts.InputEdit{
		StartByte: e.StartByte, OldEndByte: e.NewEndByte, NewEndByte: e.OldEndByte,
		StartPoint: e.StartPoint, OldEndPoint: e.NewEndPoint, NewEndPoint: e.OldEndPoint,
	}
}

// gradReaderHistory builds the alternating forward/inverse edit sequence the
// reader check applies to copies of a tree parsed from base. Every generated
// edit is validated against the source that precedes it.
func gradReaderHistory(base, next []byte, fwd gts.InputEdit, steps int) ([]gradReaderStep, error) {
	if steps < 0 {
		return nil, fmt.Errorf("negative step count %d", steps)
	}
	if !CcoreTestEditsDescribe(base, next, []gts.InputEdit{fwd}) {
		return nil, fmt.Errorf("forward edit does not describe base -> next")
	}
	inv := gradInverseEdit(fwd)
	if !CcoreTestEditsDescribe(next, base, []gts.InputEdit{inv}) {
		return nil, fmt.Errorf("inverse edit does not describe next -> base")
	}
	out := make([]gradReaderStep, 0, steps)
	prev := base
	for i := 0; i < steps; i++ {
		src, e := next, fwd
		if i%2 == 1 {
			src, e = base, inv
		}
		if !CcoreTestEditsDescribe(prev, src, []gts.InputEdit{e}) {
			return nil, fmt.Errorf("step %d: edit does not describe its preceding source", i)
		}
		out = append(out, gradReaderStep{source: src, edit: e})
		prev = src
	}
	return out, nil
}

func gradReaderVerdict(calls int, before, after gradIncrSnapshot, bad int32, reads int64) bool {
	return bad == 0 && reads > 0 && calls == 60 && gradIncrDeltaOK(before, after, 60)
}

// ccoreBudgetCountLines formats the budget count line exactly as the
// ccore_equality.sh parser reads it: the line must end right after
// checked=<n>, so the accepted count goes on its own line (2033-1).
func ccoreBudgetCountLines(checked, accepted int) (string, string) {
	count := fmt.Sprintf("CCCOUNT test=TestCcoreRouteBudgetsMatchThePresentEngineInFreshProcesses set=budget checked=%d", checked)
	return count, fmt.Sprintf("CCBUDGETACCEPTED accepted=%d", accepted)
}

type ccoreBudgetTranscript struct {
	reasons    []string
	trees      []string
	coreLine   string
	servedMask string
}

func parseCcoreBudgetTreeDesc(s string) (end, children int, hasErr bool, hash uint64, err error) {
	parts := strings.Split(s, "/")
	if len(parts) != 4 {
		return 0, 0, false, 0, fmt.Errorf("tree description %q: want end/children/hasError/hash", s)
	}
	if end, err = strconv.Atoi(parts[0]); err != nil {
		return 0, 0, false, 0, fmt.Errorf("tree description %q: bad end byte: %v", s, err)
	}
	if children, err = strconv.Atoi(parts[1]); err != nil {
		return 0, 0, false, 0, fmt.Errorf("tree description %q: bad child count: %v", s, err)
	}
	if hasErr, err = strconv.ParseBool(parts[2]); err != nil {
		return 0, 0, false, 0, fmt.Errorf("tree description %q: bad has-error flag: %v", s, err)
	}
	if len(parts[3]) != 8 {
		return 0, 0, false, 0, fmt.Errorf("tree description %q: hash %q is not 8 hex digits", s, parts[3])
	}
	if hash, err = strconv.ParseUint(parts[3], 16, 32); err != nil {
		return 0, 0, false, 0, fmt.Errorf("tree description %q: bad hash: %v", s, err)
	}
	return end, children, hasErr, hash, nil
}

func validateCcoreBudgetCore(label, coreLine, servedMask string) error {
	var served, memDeclines, other int64
	n, err := fmt.Sscanf(coreLine, "served=%d stop_memory_budget=%d other=%d", &served, &memDeclines, &other)
	if err != nil || n != 3 {
		return fmt.Errorf("%s: bad core counters %q (n=%d err=%v)", label, coreLine, n, err)
	}
	if served != 6 || memDeclines != 0 || other != 0 {
		return fmt.Errorf("%s: core counters %q; want served=6 stop_memory_budget=0 other=0", label, coreLine)
	}
	if servedMask != "111111" {
		return fmt.Errorf("%s: served mask %q; want 111111 (every request served by the core)", label, servedMask)
	}
	return nil
}

func ccoreBudgetReferenceTree(ref ccoreBudgetTranscript) (string, error) {
	if len(ref.reasons) != 6 {
		return "", fmt.Errorf("reference: got %d stop reasons, want 6", len(ref.reasons))
	}
	if len(ref.trees) != 6 {
		return "", fmt.Errorf("reference: got %d tree descriptions, want 6", len(ref.trees))
	}
	if err := validateCcoreBudgetCore("reference", ref.coreLine, ref.servedMask); err != nil {
		return "", err
	}
	wantEnd := len(ccoreJSONSource(3000))
	refTree := ""
	for i := range ref.reasons {
		if ref.reasons[i] != string(gts.ParseStopAccepted) {
			return "", fmt.Errorf("reference request %d: reason %q, want %q at the 256 MiB budget", i, ref.reasons[i], gts.ParseStopAccepted)
		}
		end, children, hasErr, hash, err := parseCcoreBudgetTreeDesc(ref.trees[i])
		if err != nil {
			return "", fmt.Errorf("reference request %d: %v", i, err)
		}
		if end != wantEnd || children <= 0 || hasErr || hash == 0 {
			return "", fmt.Errorf("reference request %d: tree %q; want end=%d, children>0, clean, nonzero hash", i, ref.trees[i], wantEnd)
		}
		if refTree == "" {
			refTree = ref.trees[i]
		} else if ref.trees[i] != refTree {
			return "", fmt.Errorf("reference request %d: inconsistent accepted tree %q, want %q", i, ref.trees[i], refTree)
		}
	}
	if refTree == "" {
		return "", fmt.Errorf("reference: no accepted tree to compare against")
	}
	return refTree, nil
}

// ccoreBudgetExpectation states what a budget row must do: stop every
// request (tight), accept every request (normal), or either (middle rows,
// where a memory improvement may legitimately move the outcome).
type ccoreBudgetExpectation int

const (
	ccoreBudgetExpectStop ccoreBudgetExpectation = iota
	ccoreBudgetExpectEither
	ccoreBudgetExpectAccept
)

func ccoreBudgetTranscriptVerdict(ref, got ccoreBudgetTranscript, want ccoreBudgetExpectation) (int, error) {
	refTree, err := ccoreBudgetReferenceTree(ref)
	if err != nil {
		return 0, err
	}
	if len(got.reasons) != 6 {
		return 0, fmt.Errorf("measured: got %d stop reasons, want 6", len(got.reasons))
	}
	if len(got.trees) != 6 {
		return 0, fmt.Errorf("measured: got %d tree descriptions, want 6", len(got.trees))
	}
	if err := validateCcoreBudgetCore("measured", got.coreLine, got.servedMask); err != nil {
		return 0, err
	}
	emptyHash := sha256.Sum256([]byte("(ERROR)"))
	emptyErrTree := fmt.Sprintf("0/0/true/%x", emptyHash[:4])
	accepted, memStops := 0, 0
	for i := range got.reasons {
		switch got.reasons[i] {
		case string(gts.ParseStopAccepted):
			if got.trees[i] != refTree {
				return 0, fmt.Errorf("request %d: accepted tree %q, want reference %q", i, got.trees[i], refTree)
			}
			accepted++
		case string(gts.ParseStopMemoryBudget):
			memStops++
			if got.trees[i] != emptyErrTree {
				return 0, fmt.Errorf("request %d: memory_budget tree %q, want empty stopped ERROR tree %q", i, got.trees[i], emptyErrTree)
			}
		default:
			return 0, fmt.Errorf("request %d: unexpected stop reason %q", i, got.reasons[i])
		}
	}
	switch want {
	case ccoreBudgetExpectStop:
		if memStops != len(got.reasons) {
			return 0, fmt.Errorf("tight budget: expected all memory_budget stops, got %d stops and %d accepted", memStops, accepted)
		}
	case ccoreBudgetExpectAccept:
		if accepted != len(got.reasons) {
			return 0, fmt.Errorf("normal budget: expected all accepted, got %d accepted and %d memory_budget stops", accepted, memStops)
		}
	case ccoreBudgetExpectEither:
		// Per-request checks above already required accepted trees to
		// match the reference and stops to match the empty ERROR tree.
	default:
		return 0, fmt.Errorf("unknown budget expectation %d", want)
	}
	return accepted, nil
}

func gradDeepWalkLevels(root *gts.Node) int {
	n, levels := root, 0
	for n != nil {
		levels++
		var next *gts.Node
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c.ChildCount() > 0 {
				next = c
				break
			}
		}
		n = next
	}
	return levels
}

func gradTreeTraversalMatches(candidate, reference *gts.Tree) bool {
	if candidate == nil || reference == nil || candidate.RootNode() == nil || reference.RootNode() == nil {
		return false
	}
	return gradDeepWalkLevels(candidate.RootNode()) == gradDeepWalkLevels(reference.RootNode()) &&
		candidate.RootNode().EndByte() == reference.RootNode().EndByte() &&
		candidate.RootNode().ChildCount() == reference.RootNode().ChildCount()
}

func TestGraduationStoreBoundObservations(t *testing.T) {
	build := func(slots []int, bytesPer int) gradStoreObservation {
		var o gradStoreObservation
		for i, s := range slots {
			o.observe(i+1, s, s*bytesPer)
		}
		return o
	}
	seq := func(post, peak, earlyPeak int) []int {
		s := make([]int, 300)
		for i := range s {
			s[i] = 100
		}
		s[10] = earlyPeak
		s[100] = post
		s[149] = post
		s[199] = peak
		s[299] = 100
		return s
	}
	pass := build(seq(105, 105, 150), 10)
	if pass.firstSlots != 100 || pass.settledSlots != 100 || pass.maxAfter100Slots != 105 || pass.maxSlots != 150 {
		t.Fatalf("observations = %+v, want first/settled 100, max-after-100 105, session max 150", pass)
	}
	if pass.settledBytes != 1000 || pass.maxAfter100Bytes != 1050 || pass.firstBytes != 1000 {
		t.Fatalf("byte observations = first %d settled %d max-after-100 %d, want 1000/1000/1050", pass.firstBytes, pass.settledBytes, pass.maxAfter100Bytes)
	}
	for _, tc := range []struct {
		name      string
		obs       gradStoreObservation
		served    int
		fallbacks int
		wantOK    bool
	}{
		{"stable at 105 after early peak 150", pass, 300, 0, true},
		{"106 after settle fails the 5 percent rule", build(seq(106, 106, 150), 10), 300, 0, false},
		{"late peak 130 fails", build(seq(130, 130, 100), 10), 300, 0, false},
		{"early session peak 251 fails the 2.5 times bound", build(seq(100, 100, 251), 10), 300, 0, false},
		{"zero settled count fails", func() gradStoreObservation {
			s := seq(100, 100, 100)
			s[99] = 0
			return build(s, 10)
		}(), 300, 0, false},
		{"incomplete session fails", build(seq(105, 105, 100)[:299], 10), 299, 0, false},
		{"fallback fails", pass, 300, 1, false},
		{"short served count fails", pass, 299, 0, false},
	} {
		if got := gradStoreBoundOK(tc.obs, tc.served, tc.fallbacks); got != tc.wantOK {
			t.Errorf("%s: gradStoreBoundOK = %t, want %t (obs %+v served %d fallbacks %d)", tc.name, got, tc.wantOK, tc.obs, tc.served, tc.fallbacks)
		}
	}
}

func TestGraduationDeadlineDriverDecision(t *testing.T) {
	accepted := string(gts.ParseStopAccepted)
	timeout := string(gts.ParseStopTimeout)
	for _, tc := range []struct {
		name     string
		in       gradStopDecisionInput
		wantEval string
		wantOK   bool
	}{
		{"ordinary served timeout", gradStopDecisionInput{check: "deadline-1us", baseWant: timeout, got: timeout, served: 1}, timeout, true},
		{"accepted never becomes a timeout success", gradStopDecisionInput{check: "deadline-1us", baseWant: timeout, got: accepted, served: 1}, timeout, false},
		{"timed out but declined", gradStopDecisionInput{check: "deadline-1us", baseWant: timeout, got: timeout, served: 1, decl: map[string]int64{"stop_deadline": 1}}, timeout, false},
		{"timed out with zero served", gradStopDecisionInput{check: "deadline-1us", baseWant: timeout, got: timeout, served: 0}, timeout, false},
		{"corrupted expectation stays corrupted", gradStopDecisionInput{check: "deadline-1us", baseWant: timeout, got: timeout, served: 1, negative: true}, timeout + "!", false},
		{"corrupted expectation with accepted outcome", gradStopDecisionInput{check: "deadline-1us", baseWant: timeout, got: accepted, served: 1, negative: true}, timeout + "!", false},
	} {
		if got := tc.in.evaluatedWant(); got != tc.wantEval {
			t.Errorf("%s: evaluatedWant = %q, want %q (logged and evaluated expectations must be identical)", tc.name, got, tc.wantEval)
		}
		if got := tc.in.ok(); got != tc.wantOK {
			t.Errorf("%s: ok = %t, want %t", tc.name, got, tc.wantOK)
		}
	}
}

func TestGraduationReaderPreparedSourceHistory(t *testing.T) {
	small := []byte("a\nb\n")
	prepared := []byte("package p\n// old\nvar x = 1\n")
	forced := prepared
	next, fwd := ccoreInsert(forced, 1, ' ')
	if string(next) == string(small) {
		t.Fatal("test sources must differ")
	}
	steps, err := gradReaderHistory(forced, next, fwd, 30)
	if err != nil {
		t.Fatalf("gradReaderHistory: %v", err)
	}
	if len(steps) != 30 {
		t.Fatalf("got %d steps, want 30", len(steps))
	}
	prev := forced
	for i, st := range steps {
		wantSrc := next
		if i%2 == 1 {
			wantSrc = forced
		}
		if string(st.source) != string(wantSrc) {
			t.Fatalf("step %d: source = %q, want alternating %q", i, st.source, wantSrc)
		}
		if !CcoreTestEditsDescribe(prev, st.source, []gts.InputEdit{st.edit}) {
			t.Fatalf("step %d: edit %+v does not describe %q -> %q", i, st.edit, prev, st.source)
		}
		prev = st.source
	}
	before := gradIncrSnapshot{served: 7}
	after59 := gradIncrSnapshot{served: 7 + 59}
	after60 := gradIncrSnapshot{served: 7 + 60}
	afterFB := gradIncrSnapshot{served: 7 + 60, fallbacks: map[string]int64{"stale": 1}}
	if gradReaderVerdict(59, before, after59, 0, 12) {
		t.Error("59 served with prior unrelated service must fail")
	}
	if !gradReaderVerdict(60, before, after60, 0, 12) {
		t.Error("fully served 60-step transcript must pass")
	}
	if gradReaderVerdict(60, before, afterFB, 0, 12) {
		t.Error("fallback transcript must fail")
	}
	if gradReaderVerdict(60, before, after60, 1, 12) {
		t.Error("a failed reparse must fail")
	}
}

func TestCcoreBudgetTranscriptVerdict(t *testing.T) {
	srcLen := len(ccoreJSONSource(3000))
	acceptedTree := fmt.Sprintf("%d/3/false/%08x", srcLen, 0x00abcdef)
	h := sha256.Sum256([]byte("(ERROR)"))
	emptyErrTree := fmt.Sprintf("0/0/true/%x", h[:4])
	rep := func(s string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = s
		}
		return out
	}
	ref := ccoreBudgetTranscript{reasons: rep(string(gts.ParseStopAccepted), 6), trees: rep(acceptedTree, 6), coreLine: "served=6 stop_memory_budget=0 other=0", servedMask: "111111"}
	mixed := ccoreBudgetTranscript{
		reasons:    []string{string(gts.ParseStopAccepted), string(gts.ParseStopMemoryBudget), string(gts.ParseStopAccepted), string(gts.ParseStopAccepted), string(gts.ParseStopMemoryBudget), string(gts.ParseStopAccepted)},
		trees:      []string{acceptedTree, emptyErrTree, acceptedTree, acceptedTree, emptyErrTree, acceptedTree},
		coreLine:   "served=6 stop_memory_budget=0 other=0",
		servedMask: "111111",
	}
	if n, err := ccoreBudgetTranscriptVerdict(ref, mixed, ccoreBudgetExpectEither); err != nil || n != 4 {
		t.Fatalf("valid mixed transcript: n=%d err=%v, want 4 nil", n, err)
	}
	allStop := ccoreBudgetTranscript{reasons: rep(string(gts.ParseStopMemoryBudget), 6), trees: rep(emptyErrTree, 6), coreLine: "served=6 stop_memory_budget=0 other=0", servedMask: "111111"}
	if n, err := ccoreBudgetTranscriptVerdict(ref, allStop, ccoreBudgetExpectStop); err != nil || n != 0 {
		t.Fatalf("deliberate memory-stop transcript: n=%d err=%v, want 0 nil", n, err)
	}
	for _, tc := range []struct {
		name     string
		ref, got ccoreBudgetTranscript
		want     ccoreBudgetExpectation
	}{
		{"all memory stops at a normal budget", ref, allStop, ccoreBudgetExpectAccept},
		{"missing reference", ccoreBudgetTranscript{}, mixed, ccoreBudgetExpectStop},
		{"incomplete reference tree list", ccoreBudgetTranscript{reasons: ref.reasons, trees: rep(acceptedTree, 5), coreLine: ref.coreLine, servedMask: "111111"}, mixed, ccoreBudgetExpectStop},
		{"inconsistent reference trees", ccoreBudgetTranscript{reasons: ref.reasons, trees: []string{acceptedTree, acceptedTree, fmt.Sprintf("%d/3/false/%08x", srcLen, 0x11111111), acceptedTree, acceptedTree, acceptedTree}, coreLine: ref.coreLine, servedMask: "111111"}, mixed, ccoreBudgetExpectStop},
		{"reference tree wrong endpoint", ccoreBudgetTranscript{reasons: ref.reasons, trees: rep(fmt.Sprintf("%d/3/false/%08x", srcLen-1, 0x00abcdef), 6), coreLine: ref.coreLine, servedMask: "111111"}, mixed, ccoreBudgetExpectStop},
		{"reference tree has error", ccoreBudgetTranscript{reasons: ref.reasons, trees: rep(fmt.Sprintf("%d/3/true/%08x", srcLen, 0x00abcdef), 6), coreLine: ref.coreLine, servedMask: "111111"}, mixed, ccoreBudgetExpectStop},
		{"accepted mismatch", ref, ccoreBudgetTranscript{reasons: mixed.reasons, trees: []string{fmt.Sprintf("%d/3/false/%08x", srcLen, 0x22222222), emptyErrTree, acceptedTree, acceptedTree, emptyErrTree, acceptedTree}, coreLine: mixed.coreLine, servedMask: "111111"}, ccoreBudgetExpectStop},
		{"incomplete measured reasons", ref, ccoreBudgetTranscript{reasons: mixed.reasons[:5], trees: mixed.trees, coreLine: mixed.coreLine, servedMask: "111111"}, ccoreBudgetExpectStop},
		{"wrong core mask", ref, ccoreBudgetTranscript{reasons: mixed.reasons, trees: mixed.trees, coreLine: mixed.coreLine, servedMask: "011111"}, ccoreBudgetExpectStop},
		{"no memory stop at the tight budget", ref, ccoreBudgetTranscript{reasons: rep(string(gts.ParseStopAccepted), 6), trees: rep(acceptedTree, 6), coreLine: mixed.coreLine, servedMask: "111111"}, ccoreBudgetExpectStop},
		{"partial stops at the tight budget", ref, mixed, ccoreBudgetExpectStop},
		{"partial acceptance at the normal budget", ref, mixed, ccoreBudgetExpectAccept},
	} {
		if n, err := ccoreBudgetTranscriptVerdict(tc.ref, tc.got, tc.want); err == nil {
			t.Errorf("%s: verdict n=%d err=nil, want descriptive error", tc.name, n)
		}
	}
}

// TestCcoreBudgetMiddleRowAcceptsEitherOutcome is the 2033-5 regression: a
// middle budget below the 8 MiB normal row must accept either outcome (all
// accepted matching the reference, as after a memory improvement, or memory
// stops), while the tight row below it still rejects over-admission.
func TestCcoreBudgetMiddleRowAcceptsEitherOutcome(t *testing.T) {
	srcLen := len(ccoreJSONSource(3000))
	acceptedTree := fmt.Sprintf("%d/3/false/%08x", srcLen, 0x00abcdef)
	rep := func(s string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = s
		}
		return out
	}
	ref := ccoreBudgetTranscript{reasons: rep(string(gts.ParseStopAccepted), 6), trees: rep(acceptedTree, 6), coreLine: "served=6 stop_memory_budget=0 other=0", servedMask: "111111"}
	allAccepted := ccoreBudgetTranscript{reasons: rep(string(gts.ParseStopAccepted), 6), trees: rep(acceptedTree, 6), coreLine: ref.coreLine, servedMask: "111111"}
	h := sha256.Sum256([]byte("(ERROR)"))
	emptyErrTree := fmt.Sprintf("0/0/true/%x", h[:4])
	allStop := ccoreBudgetTranscript{reasons: rep(string(gts.ParseStopMemoryBudget), 6), trees: rep(emptyErrTree, 6), coreLine: ref.coreLine, servedMask: "111111"}
	mixed := ccoreBudgetTranscript{reasons: []string{string(gts.ParseStopAccepted), string(gts.ParseStopMemoryBudget), string(gts.ParseStopAccepted), string(gts.ParseStopAccepted), string(gts.ParseStopMemoryBudget), string(gts.ParseStopAccepted)}, trees: []string{acceptedTree, emptyErrTree, acceptedTree, acceptedTree, emptyErrTree, acceptedTree}, coreLine: ref.coreLine, servedMask: "111111"}
	if n, err := ccoreBudgetTranscriptVerdict(ref, allAccepted, ccoreBudgetExpectEither); err != nil || n != 6 {
		t.Fatalf("all-accepted middle-budget transcript: n=%d err=%v, want 6 nil", n, err)
	}
	if n, err := ccoreBudgetTranscriptVerdict(ref, allStop, ccoreBudgetExpectEither); err != nil || n != 0 {
		t.Fatalf("all-stop middle-budget transcript: n=%d err=%v, want 0 nil", n, err)
	}
	if n, err := ccoreBudgetTranscriptVerdict(ref, mixed, ccoreBudgetExpectEither); err != nil || n != 4 {
		t.Fatalf("mixed middle-budget transcript: n=%d err=%v, want 4 nil", n, err)
	}
	if _, err := ccoreBudgetTranscriptVerdict(ref, allAccepted, ccoreBudgetExpectStop); err == nil {
		t.Fatal("all-accepted transcript passed at a tight budget (over-admission not caught)")
	}
	if _, err := ccoreBudgetTranscriptVerdict(ref, allStop, ccoreBudgetExpectAccept); err == nil {
		t.Fatal("all-stop transcript passed at the normal budget")
	}
}

// TestCcoreBudgetCountLineFormat is the 2033-1 regression: the CCCOUNT
// line must end right after checked=<n> for the ccore_equality.sh parser,
// and the accepted count must be on its own line.
func TestCcoreBudgetCountLineFormat(t *testing.T) {
	count, accepted := ccoreBudgetCountLines(4, 6)
	want := "CCCOUNT test=TestCcoreRouteBudgetsMatchThePresentEngineInFreshProcesses set=budget checked=4"
	if count != want {
		t.Fatalf("count line = %q, want %q (parser requires the line to end at checked)", count, want)
	}
	if accepted != "CCBUDGETACCEPTED accepted=6" {
		t.Fatalf("accepted line = %q, want separate CCBUDGETACCEPTED line", accepted)
	}
}

func TestDeepCopyTraversalChecksCandidate(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	origSrc := []byte("[[[[1]]]]\n")
	shallowSrc := []byte("[1234567]\n")
	if len(origSrc) != len(shallowSrc) {
		t.Fatalf("test sources must share the root span: %d vs %d bytes", len(origSrc), len(shallowSrc))
	}
	orig, err := ccoreRouteParser(lang).Parse(origSrc)
	if err != nil || orig == nil {
		t.Fatal(err)
	}
	defer orig.Release()
	shallow, err := ccoreRouteParser(lang).Parse(shallowSrc)
	if err != nil || shallow == nil {
		t.Fatal(err)
	}
	defer shallow.Release()
	if shallow.RootNode().EndByte() != orig.RootNode().EndByte() {
		t.Fatalf("shallow root end %d vs orig %d; test needs a comparable span", shallow.RootNode().EndByte(), orig.RootNode().EndByte())
	}
	if gradTreeTraversalMatches(shallow, orig) {
		t.Fatal("a shallow candidate with a comparable root span must not satisfy the traversal check")
	}
	cp := orig.Copy()
	if cp == nil {
		t.Fatal("Copy returned nil")
	}
	defer cp.Release()
	if !gradTreeTraversalMatches(cp, orig) {
		t.Fatal("a genuine copy must satisfy the traversal check")
	}
}

func TestStoreServiceCountUsesLocalDelta(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after gradIncrSnapshot
		wantServed    int64
		wantOK        bool
	}{
		{"baseline 0 with 999 local serves fails", gradIncrSnapshot{served: 0}, gradIncrSnapshot{served: 999}, 1000, false},
		{"baseline 4 with 999 local serves fails", gradIncrSnapshot{served: 4}, gradIncrSnapshot{served: 1003}, 1000, false},
		{"baseline 4 with 1000 local serves passes", gradIncrSnapshot{served: 4}, gradIncrSnapshot{served: 1004}, 1000, true},
		{"baseline 0 with 1000 local serves passes", gradIncrSnapshot{served: 0}, gradIncrSnapshot{served: 1000}, 1000, true},
		{"fallback in transcript fails", gradIncrSnapshot{served: 4}, gradIncrSnapshot{served: 1004, fallbacks: map[string]int64{"stale": 1}}, 1000, false},
	} {
		if got := gradIncrDeltaOK(tc.before, tc.after, tc.wantServed); got != tc.wantOK {
			t.Errorf("%s: gradIncrDeltaOK = %t, want %t", tc.name, got, tc.wantOK)
		}
	}
}

func TestCcoreSupportedViewSelection(t *testing.T) {
	for _, tc := range []struct {
		selection string
		wantOn    bool
		wantErr   string
	}{
		{"", true, ""},
		{"1", true, ""},
		{"0", false, "unsupported"},
		{"2", false, "invalid"},
		{"false", false, "invalid"},
	} {
		on, err := CcoreTestSupportedViewSelection(tc.selection)
		if tc.wantErr == "" {
			if err != nil || on != tc.wantOn {
				t.Errorf("selection %q: on=%t err=%v, want on=%t err=nil", tc.selection, on, err, tc.wantOn)
			}
			if !CcoreTestViewsEnabled() {
				t.Errorf("selection %q: views reported disabled, want unified views enabled", tc.selection)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("selection %q: err=%v, want an error containing %q", tc.selection, err, tc.wantErr)
		}
	}
	restore := CcoreTestViewsOn(true, true)
	if !CcoreTestShortcutOffForTest() {
		t.Fatal("shortcut disable must remain independently controllable")
	}
	if !CcoreTestViewsEnabled() {
		t.Fatal("disabling shortcuts must not disable unified views")
	}
	restore()
	if CcoreTestShortcutOffForTest() {
		t.Fatal("shortcut disable must be restored")
	}
}

func TestCcoreRouteBudgetChild(t *testing.T) {
	arm := os.Getenv("CCORE_BUDGET_CHILD")
	if arm == "" {
		t.Skip("run by TestCcoreRouteBudgetsMatchThePresentEngineInFreshProcesses")
	}
	var kib int
	fmt.Sscan(os.Getenv("CCORE_BUDGET_MIB"), &kib)
	if arm == "certified" {
		defer ccoreCertifyAll()()
	}
	lang := ccoreRouteLang(t, "json")
	if arm == "uncertified" {
		// json has a certificate in the generated list and custom/uncertified
		// blobs now default to ccore. Exclude this synthetic blob via the test
		// certification so this arm exercises the declined-with-not_certified path.
		lang = ccoreCopyLanguage(lang)
		CcoreTestSetBlob(lang, [32]byte{1})
		defer certifiedtest.Install(0, nil, [][32]byte{{1}})()
	}
	src := ccoreJSONSource(3000)
	var out, trees []string
	servedMask := ""
	CcoreTestReset()
	for i := 0; i < 6; i++ {
		p := gts.NewParser(lang)
		p.SetMemoryBudgetBytes(int64(kib) << 10)
		tr, err := p.Parse(src)
		if err != nil || tr == nil {
			out = append(out, "err")
			trees = append(trees, "err")
			servedMask += "0"
			continue
		}
		if CcoreTestFromCore(tr) {
			servedMask += "1"
		} else {
			servedMask += "0"
		}
		out = append(out, string(tr.ParseRuntime().StopReason))
		root := tr.RootNode()
		h := sha256.Sum256([]byte(ccoreSExpr(tr, lang)))
		trees = append(trees, fmt.Sprintf("%d/%d/%t/%x", root.EndByte(), root.ChildCount(), root.HasError(), h[:4]))
		tr.Release()
	}
	decl, served := CcoreTestCounters()
	other := int64(0)
	for k, v := range decl {
		if k != "stop_memory_budget" {
			other += v
		}
	}
	fmt.Printf("CCBUDGET %s\nCCTREES %s\nCCCORE served=%d stop_memory_budget=%d other=%d\nCCSERVED %s\n", strings.Join(out, ","), strings.Join(trees, ","), served, decl["stop_memory_budget"], other, servedMask)
}

// ccoreSkipUnderRace skips a test in a build with the race detector. It reads
// the race build tag: the build information of a test binary does not carry
// the -race setting.
func ccoreSkipUnderRace(t *testing.T, why string) {
	t.Helper()
	if raceEnabled {
		t.Skip(why)
	}
}

func ccoreObjectJSON(pairs int) []byte {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < pairs; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "\"k%d\":%d", i, i)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

func ccoreNestedArrays(n int) []byte {
	return []byte(strings.Repeat("[", n) + strings.Repeat("]", n) + "\n")
}

func TestCcoreLedgerEqualsTheRealAllocation(t *testing.T) {
	ccoreSkipUnderRace(t, "the race detector adds allocations of its own to the TotalAlloc bound")
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	for _, c := range []struct {
		name string
		src  []byte
	}{
		{"array of 300000", ccoreWideJSON(300000)},
		{"2000 nested arrays", ccoreNestedArrays(2000)},
		{"object of 60000 pairs", ccoreObjectJSON(60000)},
		{"20000 unbalanced brackets", []byte(strings.Repeat("[", 20000))},
	} {
		t.Run(c.name, func(t *testing.T) {
			var at0, at1 runtime.MemStats
			stopLease := CcoreTestParserLease(func(_ uintptr, before bool) {
				if before {
					runtime.ReadMemStats(&at0)
				}
			})
			defer stopLease()
			var total int64
			stopAcc := CcoreTestAccountProbe(func(b, a, _, _ int64) { runtime.ReadMemStats(&at1); total = b + a })
			defer stopAcc()
			CcoreTestEmptyPool(lang)
			p := ccoreRouteParser(lang)
			p.SetMemoryBudgetBytes(1 << 40)
			CcoreTestReset()
			tr, ok := CcoreTestFullParse(p, c.src)
			if tr != nil {
				tr.Release()
			}
			if total == 0 {
				t.Fatalf("the account hook never ran (ok %t): the request did not reach the end of the conversion", ok)
			}
			real := int64(at1.TotalAlloc - at0.TotalAlloc)
			t.Logf("counted %d, allocated %d (%.1f%%)", total, real, 100*float64(total)/float64(real))
			if float64(total) < 0.90*float64(real) || float64(total) > 1.05*float64(real)+16384 {
				t.Fatalf("counted %d bytes for %d bytes really allocated; want 0.90 x allocated <= counted <= 1.05 x allocated + 16384", total, real)
			}
		})
	}
}

func ccoreCertifyIncr() func() {
	return CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")
}

func ccoreWalkDigest(tree *gts.Tree, lang *gts.Language) string {
	h := sha256.New()
	var visit func(n *gts.Node, field string)
	visit = func(n *gts.Node, field string) {
		s, e := n.StartPoint(), n.EndPoint()
		fmt.Fprintf(h, "%s|%d|%d|%d.%d|%d.%d|%v|%v|%v|%s;", n.Type(lang), n.StartByte(), n.EndByte(), s.Row, s.Column, e.Row, e.Column, n.IsNamed(), n.IsMissing(), n.HasError(), field)
		for i := 0; i < n.ChildCount(); i++ {
			visit(n.Child(i), n.FieldNameForChild(i, lang))
		}
	}
	visit(tree.RootNode(), "")
	return fmt.Sprintf("%x", h.Sum(nil))
}

func ccoreReplace(src []byte, at int, b byte) ([]byte, gts.InputEdit) {
	out := append([]byte(nil), src...)
	out[at] = b
	p0 := ccorePoint(src, at)
	return out, gts.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at + 1), NewEndByte: uint32(at + 1),
		StartPoint: p0, OldEndPoint: ccorePoint(src, at+1), NewEndPoint: ccorePoint(out, at+1)}
}

func ccoreDeleteByte(src []byte, at int) ([]byte, gts.InputEdit) {
	out := append(append([]byte(nil), src[:at]...), src[at+1:]...)
	p0 := ccorePoint(src, at)
	return out, gts.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at + 1), NewEndByte: uint32(at),
		StartPoint: p0, OldEndPoint: ccorePoint(src, at+1), NewEndPoint: p0}
}

func ccoreGateSource(lang string, n int) []byte {
	switch lang {
	case "json":
		return ccoreJSONSource(n / 12)
	case "python":
		return ccorePythonSource(n)
	}
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		if lang == "c" {
			fmt.Fprintf(&b, "int f%d(int a) { return a + %d; }\n", i, i)
		} else {
			fmt.Fprintf(&b, "function f%d(a: number): number { return a + %d; }\n", i, i)
		}
	}
	return []byte(b.String())
}

func TestCcoreInvariantGateThroughTheRoute(t *testing.T) {
	defer ccoreCertifyIncr()()
	for _, name := range []string{"json", "python", "c", "typescript"} {
		t.Run(name, func(t *testing.T) {
			lang := ccoreRouteLang(t, name)
			src := ccoreGateSource(name, 4000)
			p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
			CcoreTestReset()
			tree, err := p.Parse(src)
			if err != nil || tree == nil || !CcoreTestFromCore(tree) {
				t.Fatalf("setup: %v", err)
			}
			steps, errSteps := 0, 0
			for i := 0; i < 72; i++ {
				at := 3 + (i*131)%(len(src)-8)
				for at < len(src)-3 && !(src[at] >= '0' && src[at] <= '8') {
					at++
				}
				var next []byte
				var e gts.InputEdit
				switch {
				case i%12 == 5: // a syntax break
					next, e = ccoreInsert(src, 4, '}')
				case i%12 == 6: // and its repair
					next, e = ccoreDeleteByte(src, 4)
				case i%3 == 0:
					next, e = ccoreReplace(src, at, src[at]+1)
				case i%3 == 1:
					next, e = ccoreInsert(src, at, '1')
				default:
					next, e = ccoreInsert(src, at, '2')
				}
				tree.Edit(e)
				nt, err := p.ParseIncremental(next, tree)
				if err != nil || nt == nil {
					t.Fatalf("step %d: %v", i, err)
				}
				fresh, err := fp.Parse(next)
				if err != nil {
					t.Fatal(err)
				}
				if ccoreWalkDigest(nt, lang) != ccoreWalkDigest(fresh, lang) {
					t.Fatalf("step %d: the incremental tree differs from a fresh parse", i)
				}
				root := nt.RootNode()
				if root.Type(lang) == "ERROR" && !root.HasError() {
					t.Fatalf("step %d: an ERROR root without HasError", i)
				}
				if root.HasError() {
					errSteps++
				}
				if int(root.EndByte()) != len(next) {
					t.Fatalf("step %d: the root ends at %d, the input has %d bytes", i, root.EndByte(), len(next))
				}
				fresh.Release()
				tree.Release()
				tree, src = nt, next
				steps++
			}
			// A reparse without edits returns the same tree and allocates nothing. Each closure
			// checks for a parse error and releases a handle that is not the tree it started with.
			var out *gts.Tree
			var reparseErr error
			routeAllocs := testing.AllocsPerRun(50, func() {
				var o *gts.Tree
				o, err := p.ParseIncremental(src, tree)
				if err != nil && reparseErr == nil {
					reparseErr = err
				}
				if o != nil {
					out = o
					o.Release() // every non-nil handle, also the old tree itself: the unchanged-tree path adds one each call
				}
			})
			if reparseErr != nil {
				t.Fatalf("a reparse without edits: %v", reparseErr)
			}
			if out != tree {
				t.Errorf("a reparse without edits returned another tree")
			}
			if n := TreeExtraHandles(tree); n != 0 {
				t.Errorf("%d handles of the tree are outstanding after the measured reparses", n)
			}
			if routeAllocs != 0 {
				t.Errorf("a reparse without edits allocated %v times, want 0", routeAllocs)
			}
			t.Logf("CCNOEDITALLOC lang=%s route_allocs_per_reparse=%v steps=%d error_steps=%d", name, routeAllocs, steps, errSteps)
			tree.Release()
			if errSteps == 0 {
				t.Errorf("no step had an error: the break steps proved nothing")
			}
		})
	}
}

func TestCcoreFieldLookupEqualsTheNodeReaders(t *testing.T) {
	defer ccoreCertifyAll()()
	for _, name := range []string{"json", "python", "c", "typescript"} {
		t.Run(name, func(t *testing.T) {
			lang := ccoreRouteLang(t, name)
			CcoreTestReset()
			// the gate input, and one text with equal leaves next to each other under different fields
			// (equal inline leaves share one record, so a lookup must name the occurrence)
			dup := map[string]string{
				"json":       `[1,1,[1,1],{"a":"a","b":"b"},[[1,1],[1,1]],{"a":{"a":{"a":"a"}}}]`,
				"python":     "a = a\nf(a, a)\nx = a + a\nx[a] = a\nb = a if a else a\nc = [a for a in a]\nd = {a: a}\na, a = a, a\nprint(a, a)\na.a.a(a)\nlambda a: a\nclass a(a): a = a\ndef a(a=a, *a, **a): return a\nfor a in a: a\nwith a as a: a\nimport a as a\nassert a, a\na[a:a]\na += a\nnot a == a\ntry:\n    a\nexcept a as a:\n    a\n",
				"c":          "int g(int a) { a = a; if (a == a) { return a + a; } x[a] = a; f(a, a); return a ? a : a; }\nint a = a;\nstruct a { int a; } a;\nvoid a(a a, a a) { a.a = a->a; a(a)(a); while (a) a++; for (a = a; a < a; a++) a; switch (a) { case a: a; } *a = &a; a = (a)a; a = sizeof(a); }\n",
				"typescript": "function g(a: number) { a = a; if (a == a) { return a + a; } x[a] = a; f(a, a); return a ? a : a; }\nclass a extends a { a: a = a; a(a: a): a { return a.a(a); } }\ninterface a { a: a; a(a: a): a }\nconst {a, a: a} = a; let [a, a] = a;\na => a; (a) => a; a<a>(a); new a(a); a as a; a!.a; a?.a; for (a of a) a; for (a in a) a; type a = a | a;\nimport a, {a as a} from 'a';\n",
			}[name]
			sample, _ := ccoreRouteSample(t, name)
			for _, src := range [][]byte{ccoreGateSource(name, 4000), []byte(dup), sample} {
				tree, err := ccoreRouteParser(lang).Parse(src)
				if err != nil || tree == nil || !CcoreTestFromCore(tree) {
					t.Fatalf("setup: not served by the core: %v", err)
				}
				ccoreCompareFieldLookup(t, tree, lang, len(src) > 1000)
				tree.Release()
			}
		})
	}
}

func ccoreCompareFieldLookup(t *testing.T, tree *gts.Tree, lang *gts.Language, big bool) {
	t.Helper()
	{
		{
			nodes, lookups, diffs := CcoreTestFieldLookupVsReaders(tree, lang)
			for _, d := range diffs {
				t.Error(d)
			}
			if (big && nodes < 100) || lookups < nodes {
				t.Fatalf("too little compared: %d nodes, %d lookups", nodes, lookups)
			}
			t.Logf("%d nodes, %d lookups compared, %d differences", nodes, lookups, len(diffs))
		}
	}
}

func TestCcoreDroppedTreeCopyIsCollectable(t *testing.T) {
	ccoreDroppedTreeCopyIsCollectable(t)
}

func TestCcoreViewsDroppedTreeCopyIsCollectable(t *testing.T) {
	defer CcoreTestViewsOn(true)()
	ccoreDroppedTreeCopyIsCollectable(t)
}

func ccoreDroppedTreeCopyIsCollectable(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(120)
	keep, err := ccoreRouteParser(lang).Parse(src) // stays alive: the copy is made from it
	if err != nil || keep == nil || !CcoreTestFromCore(keep) {
		t.Fatalf("setup: %v", err)
	}
	defer keep.Release()
	if pre, err := ccoreRouteParser(lang).Parse(src); err == nil { // a released tree puts an arena in the pool
		pre.Release()
	}
	var freed atomic.Int32
	func() {
		cp := keep.Copy()
		ct := CcoreTestCoreTree(cp)
		if ct == nil {
			t.Fatal("setup: the copy has no core tree")
		}
		runtime.SetFinalizer(ct, func(*ccore.Tree) { freed.Add(1) })
	}()
	for i := 0; i < 300 && freed.Load() < 1; i++ {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if freed.Load() != 1 {
		t.Fatal("the core tree of a dropped copy was not collected")
	}
}

type heapScanner struct {
	gts.ExternalScanner
	keep unsafe.Pointer // *func(n int)
}

func ccoreKeepFn(f func(n int)) unsafe.Pointer { return unsafe.Pointer(&f) }
func ccoreCallKeep(p unsafe.Pointer, n int)    { (*(*func(int))(p))(n) }
func (h heapScanner) Scan(payload any, lex *gts.ExternalLexer, valid []bool) bool {
	ccoreCallKeep(h.keep, 1<<20)
	return h.ExternalScanner.Scan(payload, lex, valid)
}

// GOT_PARSE_MEMORY_HARD_CEILING_MB is the present engine's heap-growth backstop: a
// scanner that allocates outside the core's accounting stops the routed parse.
func TestCcoreRouteHardCeilingSeesMemoryOutsideTheCoreAccounting(t *testing.T) {
	py := ccoreRouteLang(t, "python")
	src := ccorePythonSource(80 << 10)
	t.Setenv("GOT_PARSE_MEMORY_HARD_CEILING_MB", "48")
	ResetParseEnvConfigCacheForTests()
	t.Cleanup(ResetParseEnvConfigCacheForTests)
	defer ccoreCertifyAll()()
	lang := ccoreCopyLanguage(py)
	// The scanner keeps 1 MiB per call, but at most holdCap MiB in all. The core stops at its
	// first forced sample, after 256 calls. The request then falls back to the present
	// engine, which runs the same scanner: without the cap that parse kept one MiB for each of
	// the 31,509 calls of the input (about 31 GiB). The first run in a process got that memory
	// as fresh, untouched pages; a second run had to reuse and clear it and did not finish.
	const holdCap = 320
	var hold [][]byte
	lang.ExternalScanner = ccoreWrapped(py, func(in gts.ExternalScanner) gts.ExternalScanner {
		return heapScanner{ExternalScanner: in, keep: ccoreKeepFn(func(n int) {
			if len(hold) < holdCap {
				hold = append(hold, make([]byte, n))
			}
		})}
	})
	rp := ccoreRouteParser(lang)
	CcoreTestReset()
	// The ceiling measures heap growth from the live heap when the request starts. Memory
	// that an earlier test or an earlier run of this test left as garbage would sit in that
	// baseline; the collector then frees it in the middle of the parse and the growth stays
	// below the ceiling although the scanner holds 300 MiB. Collect first.
	runtime.GC()
	runtime.GC()
	heldAtFirstSample, samples := -1, 0
	defer CcoreTestPollProbe(func(total int64, sample bool, converting bool) {
		if sample {
			if samples++; samples == 1 {
				heldAtFirstSample = len(hold)
			}
		}
	})()
	tr, err := rp.Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("parse: %v", err)
	}
	decl, served := CcoreTestCounters()
	held := len(hold)
	hold = nil
	if served != 1 || len(decl) != 0 || tr.ParseRuntime().StopReason != gts.ParseStopMemoryBudget || !CcoreTestFromCore(tr) {
		t.Fatalf("the scanner held %d MiB outside the accounting; core served %d, declines %v, stop %q, fromCore %t", held, served, decl, tr.ParseRuntime().StopReason, CcoreTestFromCore(tr))
	}
	// The stop must come from the first forced heap sample inside the parse, not from the
	// check after the conversion.
	if heldAtFirstSample < 49 || heldAtFirstSample > holdCap {
		t.Fatalf("first forced sample saw %d MiB held (%d samples), want the sample inside the parse with more than 48 MiB", heldAtFirstSample, samples)
	}
	t.Logf("scanner held %d MiB at the first forced sample; routed result stop %q", heldAtFirstSample, tr.ParseRuntime().StopReason)
}

func ccoreCopyLanguage(l *gts.Language) *gts.Language {
	c := reflect.New(reflect.TypeOf(l).Elem())
	c.Elem().Set(reflect.ValueOf(l).Elem()) // a struct copy, as a caller's `c := *l` makes (reflect keeps go vet quiet)
	return c.Interface().(*gts.Language)
}

func TestCcoreJSONEndOfInputFlagCannotBeToldApart(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	sha, ok := lang.GrammarBlobSHA256()
	if !ok || fmt.Sprintf("%x", sha) != "eedc306970bfc5ef804869886aefa2e69b913fe0ab9d2b1e04c4ea86e11927df" {
		t.Fatalf("unexpected JSON blob: %x, present=%t", sha, ok)
	}
	unflagged := ccoreCopyLanguage(lang)
	unflagged.LexStates = append([]gts.LexState(nil), lang.LexStates...)
	seen := make(map[int]bool)
	for _, state := range lang.LexStates {
		if state.EOF >= 0 && !seen[state.EOF] {
			seen[state.EOF] = true
			target := &unflagged.LexStates[state.EOF]
			if target.AcceptToken == 0 && !target.Skip && target.AcceptEOF {
				target.AcceptEOF = false
			}
		}
	}
	if !lang.LexStates[21].AcceptEOF || unflagged.LexStates[21].AcceptEOF {
		t.Fatal("JSON end-of-input state changed")
	}
	defer ccoreCertifyAll()()
	inputs := []string{"", " ", "\n\n", "1", "-", "1.", "1e", "true", "tru", "nul", "\"", "\"abc", "\"a\\", "[", "[1", "[1,", "[1,]", "{", "{\"a\"", "{\"a\":", "{\"a\":1", "{\"a\":1,", "/", "/*", "// c", "[1] ", "[1]x", "\x00", "[\"\xff\"]", "[[[[[[[[1]]]]]]]]", string(ccoreJSONSource(30))}
	for _, input := range inputs {
		parse := func(l *gts.Language) string {
			CcoreTestReset()
			tree, err := ccoreRouteParser(l).Parse([]byte(input))
			if err != nil || tree == nil {
				t.Fatalf("%q: %v", input, err)
			}
			defer tree.Release()
			if _, served := CcoreTestCounters(); served != 1 {
				t.Fatalf("%q: core did not serve the parse", input)
			}
			return ccoreWalkDigest(tree, l)
		}
		if got, want := parse(lang), parse(unflagged); got != want {
			t.Fatalf("%q: end-of-input flag changed the tree: %s != %s", input, got, want)
		}
	}
}

func ccoreWrapped(l *gts.Language, wrap func(gts.ExternalScanner) gts.ExternalScanner) gts.ExternalScanner {
	return CcoreTestWrapScanner(l.ExternalScanner, wrap)
}

func ccoreColdRun(t *testing.T, lang *gts.Language, src []byte, budget int64) (base, alloc, charged, held int64, polls []ccorePoll, served bool, decl map[string]int64) {
	t.Helper()
	CcoreTestDrainPool(lang)
	stop1 := CcoreTestAccountProbe(func(b, a, c, h int64) { base, alloc, charged, held = b, a, c, h })
	defer stop1()
	stop2 := CcoreTestPollProbe(func(total int64, sample, conv bool) { polls = append(polls, ccorePoll{total, sample, conv}) })
	defer stop2()
	p := ccoreRouteParser(lang)
	p.SetMemoryBudgetBytes(budget)
	CcoreTestReset()
	tr, ok := CcoreTestFullParse(p, src)
	if tr != nil {
		tr.Release()
	}
	var n int64
	decl, n = CcoreTestCounters()
	return base, alloc, charged, held, polls, ok && n == 1, decl
}

type ccorePoll struct {
	total      int64
	sample     bool
	converting bool
}

func TestCcoreRoutePeakHeapIsAtMostThePresentEnginesPlusG(t *testing.T) {
	ccoreSkipUnderRace(t, "the race detector adds allocations of its own to the TotalAlloc bounds")
	defer ccoreCertifyAll()()
	json := ccoreRouteLang(t, "json")
	py := ccoreRouteLang(t, "python")
	type input struct {
		name string
		lang *gts.Language
		src  []byte
	}
	inputs := []input{
		{"array of 300000", json, ccoreWideJSON(300000)},
		{"2000 nested arrays", json, ccoreNestedArrays(2000)},
		{"object of 60000 pairs", json, ccoreObjectJSON(60000)},
		{"20000 unbalanced brackets", json, []byte(strings.Repeat("[", 20000))},
		{"python of 80 KiB", py, ccorePythonSource(80 << 10)},
	}
	old := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(old)
	alloc := func() uint64 { var m runtime.MemStats; runtime.ReadMemStats(&m); return m.TotalAlloc }
	for _, in := range inputs {
		base, a, _, _, _, served, decl := ccoreColdRun(t, in.lang, in.src, 1<<40)
		if !served {
			t.Errorf("%s: not served by the core (%v)", in.name, decl)
			continue
		}
		full := base + a
		for _, frac := range []int64{4, 2} {
			budget := full / frac
			var routeGrown int64
			CcoreTestDrainPool(in.lang)
			runtime.GC()
			rp := ccoreRouteParser(in.lang)
			rp.SetMemoryBudgetBytes(budget)
			CcoreTestReset()
			b0 := alloc()
			tr, ok := CcoreTestFullParse(rp, in.src)
			routeGrown = int64(alloc() - b0)
			var routeStop gts.ParseStopReason
			if tr != nil {
				routeStop = tr.ParseStopReason()
				tr.Release()
			}
			d, _ := CcoreTestCounters()
			t.Logf("%s, budget 1/%d of %d: route %q allocated %d (declines %v)", in.name, frac, full, routeStop, routeGrown, d)
			if !ok || routeStop != gts.ParseStopMemoryBudget || len(d) != 0 {
				t.Errorf("%s, budget %d: the route served %t stop %q, declines %v; want core-served memory_budget stop", in.name, budget, ok, routeStop, d)
			}
			if routeGrown > full+262144 {
				t.Errorf("%s, budget %d: the route allocated %d bytes, exceeding full %d + 256 KiB", in.name, budget, routeGrown, full)
			}
		}
	}
}

func TestCcoreLedgerEqualsTheRealAllocationOnAReparse(t *testing.T) {
	// Disable the single-token shortcut so the reparse exercises the full
	// incremental core reuse path without charging pre-existing retained source
	// bytes (oldShortcutBytes) into Ledger.Alloc.
	defer CcoreTestViewsOn(true, true)()
	ccoreSkipUnderRace(t, "the race detector adds allocations of its own to the TotalAlloc bound")
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	for _, c := range []struct {
		name string
		src  []byte
	}{
		{"array of 100000", ccoreWideJSON(100000)},
		{"object of 30000 pairs", ccoreObjectJSON(30000)},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := ccoreRouteParser(lang)
			p.SetMemoryBudgetBytes(1 << 40)
			CcoreTestReset()
			old, err := p.Parse(c.src)
			if err != nil || old == nil || !CcoreTestFromCore(old) {
				t.Fatalf("setup: %v", err)
			}
			defer old.Release()
			at := bytes.IndexByte(c.src[len(c.src)/2:], '1') + len(c.src)/2 // a digit in the middle
			next, e := ccoreReplace(c.src, at, c.src[at]+1)
			old.Edit(e)
			var at0, at1 runtime.MemStats
			stopLease := CcoreTestParserLease(func(_ uintptr, before bool) {
				if before {
					runtime.ReadMemStats(&at0)
				}
			})
			defer stopLease()
			var base, alloc int64
			// Exclude the old store, which was allocated before this request.
			oldPages := int64(CcoreTestStoreBytes(old))
			stopAcc := CcoreTestAccountProbe(func(b, a, _, _ int64) { runtime.ReadMemStats(&at1); base, alloc = b, a })
			defer stopAcc()
			CcoreTestDrainPool(lang)
			nt, err := p.ParseIncremental(next, old)
			if err != nil || nt == nil {
				t.Fatal(err)
			}
			defer nt.Release()
			if _, served := ccoreIncrCount(t); served != 1 {
				t.Fatalf("the reparse was not served incrementally (%d)", served)
			}
			if base == 0 && alloc == 0 {
				t.Fatal("the account hook never ran")
			}
			if base < oldPages {
				t.Fatalf("ledger base %d < old store bytes %d", base, oldPages)
			}
			charged := base + alloc - oldPages
			real := int64(at1.TotalAlloc - at0.TotalAlloc)
			t.Logf("reparse: charged %d (base %d, oldPages %d, alloc %d), allocated %d (%.1f%%)", charged, base, oldPages, alloc, real, 100*float64(charged)/float64(real))
			if float64(charged) < 0.90*float64(real) || float64(charged) > 1.05*float64(real)+16384 {
				t.Fatalf("charged %d bytes for %d bytes really allocated; want 0.90 x allocated <= charged <= 1.05 x allocated + 16384", charged, real)
			}
		})
	}
}

func init() {
	py := grammars.DetectLanguageByName("python").Language()
	inner := CcoreTestInnermostScanner(py.ExternalScanner)
	payload := inner.Create()
	inner.Destroy(payload)
	scanmode.RegisterScanner(heapScanner{}, payload, func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(gradPanicScanner{}, (*gradPanicPayload)(nil), func(v any) (any, []byte, bool) { return v, nil, true })
}

func TestCcoreDefaultServesJSON(t *testing.T) {
	if os.Getenv("GTS_TEST_CCORE_ROUTE") == "1" {
		t.Skip("the route-on run certifies every language")
	}
	lang := ccoreRouteLang(t, "json")
	p := gts.NewParser(lang)
	for i, src := range [][]byte{[]byte(`[123,456]`), []byte(`[123,]`)} {
		tree, err := p.Parse(src)
		if err != nil || tree == nil || !CcoreTestFromCore(tree) {
			t.Fatalf("default parse %q was not served: %v", src, err)
		}
		if tree.RootNode().HasError() != (i == 1) {
			t.Fatalf("unexpected error state for %q", src)
		}
		tree.Release()
	}
	src := []byte(`[123,456]`)
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	_, _, counts := CcoreTestViewCounters()
	before := counts["shortcut_reparses"]
	nextSrc, edit := ccoreReplace(src, 2, '4')
	tree.Edit(edit)
	next, err := p.ParseIncremental(nextSrc, tree)
	if err != nil || next == nil || !CcoreTestFromCore(next) {
		t.Fatalf("reparse: %v", err)
	}
	defer next.Release()
	_, incremental := CcoreTestIncr()
	_, _, counts = CcoreTestViewCounters()
	if incremental == 0 || counts["shortcut_reparses"] != before+1 {
		t.Fatal("reparse did not use the incremental shortcut")
	}
	// Uncertified/custom languages are served by internal/ccore by default (Q1).
	uncertified, err := gts.NewParser(ccoreUncertifiedJSONLanguage(t)).Parse(src)
	if err != nil || uncertified == nil || !CcoreTestFromCore(uncertified) {
		t.Fatalf("parse of an uncertified custom blob should use core: %v", err)
	}
	uncertified.Release()
	// An explicitly excluded uncertified blob is declined and returns an error.
	exclLang := ccoreCopyLanguage(lang)
	CcoreTestSetBlob(exclLang, [32]byte{9})
	restoreExcl := certifiedtest.Install(0, nil, [][32]byte{{9}})
	excluded, err := gts.NewParser(exclLang).Parse(src)
	restoreExcl()
	if err == nil || excluded != nil {
		if excluded != nil {
			excluded.Release()
		}
		t.Fatalf("parse of an explicitly excluded blob: tree=%v err=%v, want error", excluded != nil, err)
	}
}

func ccoreUncertifiedJSONLanguage(t *testing.T) *gts.Language {
	t.Helper()
	lang := ccoreCopyLanguage(ccoreRouteLang(t, "json"))
	CcoreTestSetBlob(lang, [32]byte{})
	return lang
}

// A reparse without edits returns the old tree for a grammar without a
// certificate, on the first call (which records the answer on the language) and
// on every later one (which reads it), and a parser that opted out of the core
// does not hand back a tree the core built.
//
// The body runs in a child process: there no test certification was ever
// installed, as in production, so the short first test of the reparse answers.
func TestCcoreUnchangedReparseWithACertificateInTheBuild(t *testing.T) {
	if os.Getenv("GTS_TEST_CCORE_ROUTE") == "1" {
		t.Skip("the route-on run certifies every language")
	}
	if os.Getenv("GTS_TEST_CCORE_UNCHANGED_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCcoreUnchangedReparseWithACertificateInTheBuild$", "-test.count=1")
		cmd.Env = append(os.Environ(), "GTS_TEST_CCORE_UNCHANGED_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child: %v\n%s", err, out)
		}
		return
	}
	if CcoreTestEverTest() {
		t.Fatal("setup: a test certification was installed in the child process")
	}
	uncertified := gts.NewParser(ccoreUncertifiedJSONLanguage(t))
	src := []byte(`[123,456]`)
	tree, err := uncertified.Parse(src)
	if err != nil || tree == nil || !CcoreTestFromCore(tree) {
		t.Fatalf("parse of an uncertified custom blob should use core: %v", err)
	}
	defer tree.Release()
	for i := 0; i < 3; i++ {
		again, err := uncertified.ParseIncremental(src, tree)
		if err != nil || again != tree {
			t.Fatalf("reparse %d without edits of an uncertified custom grammar did not return the old tree: %v", i, err)
		}
	}

	js := gts.NewParser(ccoreRouteLang(t, "json"))
	jsrc := []byte(`[123,456]`)
	core, err := js.Parse(jsrc)
	if err != nil || core == nil || !CcoreTestFromCore(core) {
		t.Fatalf("json parse was not served by the core: %v", err)
	}
	defer core.Release()
	same, err := js.ParseIncremental(jsrc, core)
	if err != nil || same != core {
		t.Fatalf("a reparse without edits by the core's own parser did not return the old tree: %v", err)
	}
}

func TestCcorePanicInConversionFallsBack(t *testing.T) {
	defer CcoreTestViewsOn(true)() // unified views; there is no disabled mode
	json := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(3000)
	defer ccoreCertifyAll()()
	var requests, poolReturns int
	defer CcoreTestParserLease(func(_ uintptr, before bool) {
		if before {
			requests++
		} else {
			poolReturns++
		}
	})()
	defer CcoreTestPanicInConversion(2048)()
	CcoreTestReset()
	tr, err := ccoreRouteParser(json).Parse(src)
	if tr != nil {
		tr.Release()
	}
	if err == nil || tr != nil {
		t.Fatalf("parse with injected panic: tree=%v err=%v, want error", tr != nil, err)
	}
	decl, served := CcoreTestCounters()
	if served != 0 || decl["panic"] != 1 {
		t.Fatalf("served %d, declines %v", served, decl)
	}
	if requests != 1 || poolReturns != 0 {
		t.Fatalf("parser leases=%d, pool returns=%d; want one lease and no returns", requests, poolReturns)
	}
}

func TestCcoreReparseDeclineAttemptsOnce(t *testing.T) {
	defer CcoreTestViewsOn(true)() // unified views; there is no disabled mode
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	for _, profiled := range []bool{false, true} {
		t.Run(fmt.Sprintf("profiled=%t", profiled), func(t *testing.T) {
			p := ccoreRouteParser(lang)
			src := ccoreJSONSource(400)
			old, err := p.Parse(src)
			if err != nil || old == nil {
				t.Fatalf("old parse: %v", err)
			}
			defer old.Release()
			end := uint32(len(src))
			old.Edit(gts.InputEdit{StartByte: end, OldEndByte: end, NewEndByte: end + 1})
			changed := append(append([]byte(nil), src...), ' ')
			attempts := 0
			defer CcoreTestParserLease(func(_ uintptr, before bool) {
				if before {
					attempts++
				}
			})()
			restorePanic := CcoreTestPanicInConversion(1024)
			defer restorePanic()
			CcoreTestReset()
			var tree *gts.Tree
			if profiled {
				tree, _, err = p.ParseIncrementalProfiled(changed, old)
			} else {
				tree, err = p.ParseIncremental(changed, old)
			}
			if tree != nil {
				tree.Release()
			}
			if err == nil || tree != nil {
				t.Fatalf("reparse with injected panic: tree=%v err=%v, want error", tree != nil, err)
			}
			decl, _ := CcoreTestCounters()
			if attempts != 1 || decl["panic"] != 1 {
				t.Fatalf("attempts=%d declines=%v, want one attempt and one panic decline", attempts, decl)
			}
			restorePanic()
			again, err := p.Parse(changed)
			if err != nil || again == nil || !CcoreTestFromCore(again) {
				t.Fatalf("later parse did not use core: %v", err)
			}
			again.Release()
		})
	}
}

func ccoreIncrCount(t *testing.T) (map[string]int64, int64) {
	t.Helper()
	return CcoreTestIncr()
}

func TestCcoreIncrProfile(t *testing.T) {
	defer ccoreCertifyIncr()()
	shippedLang := ccoreRouteLang(t, "json")
	// Use a synthetic blob identity when testing the non-ErrReuse fresh
	// fallback profile so the test stays independent of JSON's shipped ErrReuse
	// certificate.
	noErrReuseLang := ccoreCopyLanguage(shippedLang)
	CcoreTestSetBlob(noErrReuseLang, [32]byte{2})
	cases := []struct {
		name        string
		lang        *gts.Language
		oldHasError bool
		recordEdit  bool
		reason      string
	}{
		{name: "error=false", lang: shippedLang, recordEdit: true},
		{name: "error=true", lang: noErrReuseLang, oldHasError: true, recordEdit: true, reason: "ccore_fresh"},
		{name: "error=true/err_reuse=true", lang: shippedLang, oldHasError: true, recordEdit: true},
		{name: "missing_edit", lang: shippedLang, reason: "missing_edit_for_length_change"},
	}
	for _, useOptions := range []bool{false, true} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("options=%t/%s", useOptions, tc.name), func(t *testing.T) {
				p := ccoreRouteParser(tc.lang)
				src := ccoreJSONSource(300)
				if tc.oldHasError {
					src, _ = ccoreInsert(src, 20, '}')
				}
				old, err := p.Parse(src)
				if err != nil || old == nil || old.RootNode().HasError() != tc.oldHasError {
					t.Fatalf("old tree: %v", err)
				}
				defer old.Release()
				next, edit := ccoreInsert(src, 25, ' ')
				if tc.recordEdit {
					old.Edit(edit)
				}
				var tree *gts.Tree
				var profile gts.IncrementalParseProfile
				if useOptions {
					result, err := p.ParseWith(next, gts.WithOldTree(old), gts.WithProfiling())
					if err != nil || !result.ProfileAvailable {
						t.Fatalf("ParseWith: %v", err)
					}
					tree, profile = result.Tree, result.Profile
				} else {
					tree, profile, err = p.ParseIncrementalProfiled(next, old)
					if err != nil {
						t.Fatal(err)
					}
				}
				if tree == nil {
					t.Fatal("nil tree")
				}
				defer tree.Release()
				nodes, bytes, incremental := CcoreTestReuse(tree)
				if runtimeReuse := tree.ParseRuntime().IncrementalOldTreeReuseRoute; runtimeReuse != incremental {
					t.Fatalf("runtime old-tree reuse = %t, core reported incremental = %t", runtimeReuse, incremental)
				}
				if tc.reason != "" {
					if incremental || !profile.ReuseUnsupported || profile.ReuseUnsupportedReason != tc.reason || profile.OldTreeReuseRoute || profile.ReusedSubtrees != 0 || profile.ReusedBytes != 0 {
						t.Fatalf("fresh core profile: %+v", profile)
					}
				} else if !incremental || nodes == 0 || bytes == 0 || profile.ReusedSubtrees != uint64(nodes) || profile.ReusedBytes != bytes || profile.ReuseUnsupported || profile.ReuseUnsupportedReason != "" || !profile.OldTreeReuseRoute {
					t.Fatalf("incremental core reuse=(%d, %d, %t) profile=%+v", nodes, bytes, incremental, profile)
				}
			})
		}
	}
}

func TestCcoreIncrSessionEqualsFresh(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(300)
	p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
	CcoreTestReset()
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	steps, reused := 0, uint64(0)
	for i := 0; i < 60; i++ {
		var next []byte
		var e gts.InputEdit
		at := 5 + (i*131)%(len(src)-10)
		for at < len(src)-3 && !(src[at] >= '0' && src[at] <= '8') { // a digit: every edit below keeps the text valid json
			at++
		}
		switch i % 3 {
		case 0: // same-length replacement
			next, e = ccoreReplace(src, at, src[at]+1)
		case 1: // a typed character
			next, e = ccoreInsert(src, at, '1')
		default: // a deleted byte (the digit before a digit, or a typed one)
			if src[at+1] >= '0' && src[at+1] <= '9' {
				next, e = ccoreDeleteByte(src, at)
			} else {
				next, e = ccoreInsert(src, at, '2')
			}
		}
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree)
		if err != nil || nt == nil {
			t.Fatal(err)
		}
		fresh, err := fp.Parse(next)
		if err != nil {
			t.Fatal(err)
		}
		if ccoreWalkDigest(nt, lang) != ccoreWalkDigest(fresh, lang) {
			t.Fatalf("step %d: the incremental tree differs from a fresh parse", i)
		}
		if has, edits, broken := CcoreTestLink(nt); !has || edits != 0 || broken {
			t.Fatalf("step %d: new tree link has=%v edits=%d broken=%v", i, has, edits, broken)
		}
		if _, b, incr := CcoreTestReuse(nt); incr {
			reused += b
		}
		fresh.Release()
		tree.Release()
		tree, src = nt, next
		steps++
	}
	tree.Release()
	fb, served := ccoreIncrCount(t)
	if served != int64(steps) || len(fb) != 0 || reused == 0 {
		t.Fatalf("steps %d: served incrementally %d, fallbacks %v, reused bytes %d", steps, served, fb, reused)
	}
}

// Each case in which a reparse is a fresh core parse, with its counter.
func TestCcoreIncrFallbackCases(t *testing.T) {
	defer CcoreTestViewsOn(true)() // unified views; there is no disabled mode
	lang := ccoreCopyLanguage(ccoreRouteLang(t, "json"))
	CcoreTestSetBlob(lang, [32]byte{1})
	base := ccoreJSONSource(40)
	type tc struct {
		name  string
		modes uint8
		want  string // fallback counter that must be 1 ("" : served incrementally)
		setup func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree)
	}
	cases := []tc{
		{"clean", ccoreModesIncr, "", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			return out, tree
		}},
		{"incr_not_certified", ccoreAllModes, "incr_not_certified", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			return out, tree
		}},
		{"edit_over_budget", ccoreModesIncr, "edits_not_carried", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			// A budget one byte above the pages the tree holds: the first page the edit
			// claims is refused, the store of the core tree is poisoned, the edit does not
			// reach it, and the reparse is a fresh parse by the core in a new store (counted
			// as edits_not_carried, no route decline) that equals the present engine's.
			pages := CcoreTestEditBudget(tree, 1)
			CcoreTestEditBudget(tree, int64(pages)+1)
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			if _, _, broken := CcoreTestLink(tree); !broken {
				t.Fatal("an edit whose pages the budget refuses did not mark the link as broken")
			}
			return out, tree
		}},
		{"old_tree_foreign", ccoreModesIncr, "old_tree_foreign", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			CcoreTestStripCore(tree) // a tree whose core tree is gone: as one from the present engine
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			return out, tree
		}},
		{"edits_not_carried", ccoreModesIncr, "edits_not_carried", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			CcoreTestBreakLink(tree) // the edit did not reach the core tree
			return out, tree
		}},
		{"edit_mismatch", ccoreModesIncr, "edit_mismatch", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			out[300] = ' ' // a change the edit does not describe
			tree.Edit(e)
			return out, tree
		}},
		{"edit_mismatch_in_the_gap", ccoreModesIncr, "edit_mismatch", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			// Two recorded replacements that keep the length, and a third change between them
			// that no edit describes. Comparing only the text before the first edit and after
			// the last one accepts this; the unchanged number between them would be reused.
			var at []int
			for i := 30; i < len(src)-8 && len(at) < 3; i++ {
				if src[i] >= '0' && src[i] <= '8' && (len(at) == 0 || i > at[len(at)-1]+40) {
					at = append(at, i)
				}
			}
			if len(at) < 3 {
				t.Fatal("setup: no three digits")
			}
			out := append([]byte(nil), src...)
			out[at[1]]++ // the change nobody recorded
			out[at[0]]++
			out[at[2]]++
			for _, i := range []int{at[0], at[2]} {
				tree.Edit(gts.InputEdit{StartByte: uint32(i), OldEndByte: uint32(i + 1), NewEndByte: uint32(i + 1),
					StartPoint: ccorePoint(src, i), OldEndPoint: ccorePoint(src, i+1), NewEndPoint: ccorePoint(out, i+1)})
			}
			return out, tree
		}},
		{"old_has_error", ccoreModesIncr, "old_has_error", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			// make a tree with an error first, then edit that one
			bad, e0 := ccoreInsert(src, 20, '}')
			tree.Edit(e0)
			bt, err := p.ParseIncremental(bad, tree)
			if err != nil || !bt.RootNode().HasError() {
				t.Fatalf("setup: %v", err)
			}
			tree.Release()
			CcoreTestReset()
			out, e := ccoreInsert(bad, 25, ' ')
			bt.Edit(e)
			return out, bt
		}},
		{"result_has_error", ccoreModesIncr, "result_has_error", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, '}')
			tree.Edit(e)
			return out, tree
		}},
		{"old_tree_released", ccoreModesIncr, "old_tree_released", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			CcoreTestCoreTree(tree).Release() // the core tree's store entry is already released
			return out, tree
		}},
	}
	// With the ErrReuse mode the two error cases are served incrementally.
	for _, c := range cases {
		if c.name == "old_has_error" || c.name == "result_has_error" {
			withBit := c
			withBit.name += "_with_err_reuse"
			withBit.modes |= certified.ErrReuse
			withBit.want = ""
			cases = append(cases, withBit)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer CcoreTestCertify(c.modes, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
			p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
			tree, err := p.Parse(base)
			if err != nil {
				t.Fatal(err)
			}
			CcoreTestReset()
			next, tree := c.setup(t, p, tree, base)
			nt, err := p.ParseIncremental(next, tree)
			if err != nil || nt == nil {
				t.Fatal(err)
			}
			fresh, _ := fp.Parse(next)
			if ccoreWalkDigest(nt, lang) != ccoreWalkDigest(fresh, lang) {
				t.Fatal("the result differs from a fresh parse")
			}
			fb, served := ccoreIncrCount(t)
			decl, _ := CcoreTestCounters()
			if len(decl) != 0 {
				t.Fatalf("declines %v", decl)
			}
			if c.want == "" {
				if served != 1 || len(fb) != 0 {
					t.Fatalf("served %d fallbacks %v; want one incremental parse", served, fb)
				}
			} else if served != 0 || fb[c.want] != 1 || len(fb) != 1 {
				t.Fatalf("served %d fallbacks %v; want only %s", served, fb, c.want)
			}
			nt.Release()
			if tree != nt {
				tree.Release()
			}
			fresh.Release()
		})
	}
}

// ccoreEditsDescribe accepts the edit lists that turn the old text into the new one and refuses the rest.
func TestCcoreEditsDescribe(t *testing.T) {
	old := []byte("0123456789")
	ed := func(s, oe, ne uint32) gts.InputEdit {
		return gts.InputEdit{StartByte: s, OldEndByte: oe, NewEndByte: ne}
	}
	cases := []struct {
		name  string
		nw    string
		edits []gts.InputEdit
		ok    bool
	}{
		{"replace", "01234X6789", []gts.InputEdit{ed(5, 6, 6)}, true},
		{"insert", "01234XX56789", []gts.InputEdit{ed(5, 5, 7)}, true},
		{"two", "0Y2345X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, true},
		{"insert then delete after", "01X2345678", []gts.InputEdit{ed(2, 2, 3), ed(10, 11, 10)}, true},
		{"two with the gap unchanged", "0Y2345X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, true},
		{"two, a change in the gap between them", "0Y2Z45X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, false},
		{"two, a change in the gap, same lengths, wide", "0Y23Z5X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, false},
		{"second edit over the first (overlap)", "0AB3456789", []gts.InputEdit{ed(1, 3, 3), ed(1, 3, 3)}, false},
		{"second edit overlaps the first", "0AB3X56789", []gts.InputEdit{ed(1, 3, 3), ed(2, 5, 5)}, false},
		{"second edit overlaps the first, change outside both", "0AB3456780", []gts.InputEdit{ed(1, 3, 3), ed(2, 5, 5)}, false},
		{"insert inside the text the first edit wrote (overlap)", "0A1B3456789", []gts.InputEdit{ed(1, 3, 3), ed(2, 2, 3)}, false},
		{"touching edits: the second starts where the first ends", "0ABX456789", []gts.InputEdit{ed(1, 3, 3), ed(3, 4, 4)}, true},
		{"edits one byte apart", "0AB3X56789", []gts.InputEdit{ed(1, 3, 3), ed(4, 5, 5)}, true},
		{"touching edits: the second ends where the first starts", "0Y2B456789", []gts.InputEdit{ed(2, 4, 4), ed(1, 2, 2)}, true},
		{"edits one byte apart, the byte between changed", "0AB9X56789", []gts.InputEdit{ed(1, 3, 3), ed(4, 5, 5)}, false},
		{"delete then insert at the same place", "0123X56789", []gts.InputEdit{ed(4, 5, 4), ed(4, 4, 5)}, true},
		{"undescribed change", "01234X6789", []gts.InputEdit{ed(1, 2, 2)}, false},
		{"wrong length", "01234X678", []gts.InputEdit{ed(5, 6, 6)}, false},
		{"no edit, other text", "0123456780", nil, false},
		{"end before start", "0123456789", []gts.InputEdit{ed(5, 4, 4)}, false},
		{"past the end", "0123456789X", []gts.InputEdit{ed(11, 11, 12)}, false},
	}
	for _, c := range cases {
		if got := CcoreTestEditsDescribe(old, []byte(c.nw), c.edits); got != c.ok {
			t.Errorf("%s: got %v, want %v", c.name, got, c.ok)
		}
	}
	for _, n := range []int{64, 65} {
		edits := make([]gts.InputEdit, n)
		if got := CcoreTestEditsDescribe(old, old, edits); got != (n == 64) {
			t.Errorf("%d edits: got %v", n, got)
		}
	}
	// Two recorded replacements that keep the length; the number between them also became a
	// string, and no edit says so.
	oldJSON, newJSON := []byte("[1,0,123,0,3]"), []byte(`[4,0,"x",0,6]`)
	if CcoreTestEditsDescribe(oldJSON, newJSON, []gts.InputEdit{ed(1, 2, 2), ed(11, 12, 12)}) {
		t.Error("a change between two recorded edits was described by them")
	}
	if !CcoreTestEditsDescribe(oldJSON, newJSON, []gts.InputEdit{ed(1, 2, 2), ed(5, 8, 5+3), ed(11, 12, 12)}) {
		t.Error("three edits that cover every change were not accepted")
	}
}

// Copy, edit, reparse, then release the original, the copy and the new tree in
// every order: each tree has its own core tree, the others stay readable while
// one is released, and every core tree is released with its public tree.
func TestCcoreIncrLifecycleOrders(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(120)
	at := 41
	for !(src[at] >= '0' && src[at] <= '8') {
		at++
	}
	next, e := ccoreReplace(src, at, src[at]+1)
	fp := ccoreRouteParser(lang)
	f, err := fp.Parse(next)
	if err != nil {
		t.Fatal(err)
	}
	freshDigest := ccoreWalkDigest(f, lang)
	f.Release()
	perms := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, perm := range perms {
		p := ccoreRouteParser(lang)
		a, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		b := a.Copy()
		a.Edit(e)
		a2, err := p.ParseIncremental(next, a)
		if err != nil || a2 == nil {
			t.Fatal(err)
		}
		trees := [3]*gts.Tree{a, b, a2}
		cts := [3]*ccore.Tree{CcoreTestCoreTree(a), CcoreTestCoreTree(b), CcoreTestCoreTree(a2)}
		if cts[0] == nil || cts[1] == nil || cts[2] == nil || cts[0] == cts[1] || cts[0] == cts[2] || cts[1] == cts[2] {
			t.Fatalf("%v: the trees do not each have a core tree of their own", perm)
		}
		if ccoreWalkDigest(a2, lang) != freshDigest {
			t.Fatalf("%v: the reparse differs from a fresh parse", perm)
		}
		origDigest := ccoreWalkDigest(b, lang)
		for step, i := range perm {
			trees[i].Release()
			if !cts[i].Released() {
				t.Fatalf("%v: releasing tree %d left its core tree alive", perm, i)
			}
			for _, j := range perm[step+1:] {
				if cts[j].Released() || CcoreTestCoreWalk(cts[j]) == 0 {
					t.Fatalf("%v: releasing tree %d damaged tree %d", perm, i, j)
				}
			}
			if !cts[1].Released() && ccoreWalkDigest(b, lang) != origDigest {
				t.Fatalf("%v: the copy changed", perm)
			}
		}
	}
	// The new tree goes on after the old tree and the copy are released.
	p := ccoreRouteParser(lang)
	CcoreTestReset()
	a, _ := p.Parse(src)
	a.Edit(e)
	a2, _ := p.ParseIncremental(next, a)
	a.Release()
	at2 := 60
	for !(next[at2] >= '0' && next[at2] <= '8') {
		at2++
	}
	next2, e2 := ccoreReplace(next, at2, next[at2]+1)
	a2.Edit(e2)
	a3, err := p.ParseIncremental(next2, a2)
	if err != nil {
		t.Fatal(err)
	}
	if _, served := CcoreTestIncr(); served != 2 {
		t.Fatalf("served %d incremental parses, want 2", served)
	}
	f, _ = fp.Parse(next2)
	if ccoreWalkDigest(a3, lang) != ccoreWalkDigest(f, lang) {
		t.Fatal("second reparse differs from fresh")
	}
	f.Release()
	a2.Release()
	a3.Release()
}

// A public tree that is dropped without Release does not keep its core tree
// reachable, and a pooled core parser does not keep the tree of its last parse.
func TestCcoreIncrDroppedTreeIsCollectable(t *testing.T) {
	ccoreIncrDroppedTreeIsCollectable(t)
}

func TestCcoreViewsIncrDroppedTreeIsCollectable(t *testing.T) {
	defer CcoreTestViewsOn(true)()
	ccoreIncrDroppedTreeIsCollectable(t)
}

func ccoreIncrDroppedTreeIsCollectable(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(120)
	var freed atomic.Int32
	{ // a released tree first: its arena goes to the pool, and the next tree takes it from there
		pre, err := ccoreRouteParser(lang).Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		pre.Release()
	}
	func() {
		p := ccoreRouteParser(lang)
		tree, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		runtime.SetFinalizer(CcoreTestCoreTree(tree), func(*ccore.Tree) { freed.Add(1) })
		at := 41
		for !(src[at] >= '0' && src[at] <= '8') {
			at++
		}
		next, e := ccoreReplace(src, at, src[at]+1)
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree) // neither tree is released
		if err != nil {
			t.Fatal(err)
		}
		runtime.SetFinalizer(CcoreTestCoreTree(nt), func(*ccore.Tree) { freed.Add(1) })
	}()
	// Nothing else is parsed or released from here on: the dropped trees must be collectable
	// by themselves, without being retained by the arena pool.
	for i := 0; i < 300 && freed.Load() < 2; i++ {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if freed.Load() != 2 {
		t.Fatalf("%d of 2 core trees were collected after the public trees were dropped", freed.Load())
	}
}

// The store of a long edit chain does not grow: after 1,000 edits through the
// public API (each old tree released) the pages are at most 1.5 times the first tree's.
func TestCcoreIncrStoreBoundAfter1000Edits(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(300)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	first := CcoreTestStoreBytes(tree)
	beforeSrv := gradIncrSnapshotNow()
	maxSeen := first
	for i := 0; i < 1000; i++ {
		at := 5 + (i*977)%(len(src)-10)
		for !(src[at] >= '0' && src[at] <= '8') {
			at++
		}
		next, e := ccoreReplace(src, at, src[at]+1)
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree)
		if err != nil {
			t.Fatal(err)
		}
		tree.Release()
		tree, src = nt, next
		if b := CcoreTestStoreBytes(tree); b > maxSeen {
			maxSeen = b
		}
	}
	defer tree.Release()
	afterSrv := gradIncrSnapshotNow()
	if !gradIncrDeltaOK(beforeSrv, afterSrv, 1000) {
		t.Fatalf("local incremental delta: before=%+v after=%+v, want exactly 1000 served and no fallbacks", beforeSrv, afterSrv)
	}
	if float64(maxSeen) > 1.5*float64(first) {
		t.Fatalf("store pages grew from %d to %d bytes (more than 1.5 times) over 1,000 edits", first, maxSeen)
	}
	t.Logf("store pages: first tree %d bytes, largest %d, last %d", first, maxSeen, CcoreTestStoreBytes(tree))
}

// Readers of a copy on other goroutines while the original is edited and reparsed
// (run under -race).
func TestCcoreIncrConcurrentReaders(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(200)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	reader := func(cp *gts.Tree) {
		defer wg.Done()
		ct := CcoreTestCoreTree(cp)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if CcoreTestCoreWalk(ct) == 0 {
				t.Error("empty walk")
				return
			}
		}
	}
	for i := 0; i < 3; i++ {
		cp := tree.Copy()
		wg.Add(1)
		go func() { reader(cp); cp.Release() }()
	}
	for i := 0; i < 40; i++ {
		at := 41 + (i*13)%100
		for !(src[at] >= '0' && src[at] <= '8') {
			at++
		}
		next, e := ccoreReplace(src, at, src[at]+1)
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree)
		if err != nil {
			t.Fatal(err)
		}
		tree.Release()
		tree, src = nt, next
	}
	close(stop)
	wg.Wait()
	tree.Release()
}

// ccoreEdit reports whether the core tree
// took the edit and moves the core root; ccoreRoot reads it; ccoreLink is the one
// link (nil for a tree without a core tree).
func TestCcoreIncrSeams(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(50)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	r0, ok := CcoreTestSeamRoot(tree)
	if !ok || r0 == 0 || CcoreTestSeamLink(tree) != CcoreTestCoreTree(tree) {
		t.Fatalf("root %d ok %v", r0, ok)
	}
	at := 41
	for !(src[at] >= '0' && src[at] <= '8') {
		at++
	}
	_, e := ccoreReplace(src, at, src[at]+1)
	if !CcoreTestSeamEdit(tree, e) {
		t.Fatal("the core tree did not take the edit")
	}
	if r1, _ := CcoreTestSeamRoot(tree); r1 == r0 {
		t.Fatal("the core root did not move after the edit")
	}
	bad := e
	bad.StartByte, bad.OldEndByte = 9, 5 // start after end: refused, and the tree is marked as not carried
	if CcoreTestSeamEdit(tree, bad) {
		t.Fatal("an edit with start after end was taken")
	}
	if _, _, broken := CcoreTestLink(tree); !broken {
		t.Fatal("the refused edit did not mark the link")
	}
	CcoreTestStripCore(tree)
	if CcoreTestSeamLink(tree) != nil || CcoreTestSeamEdit(tree, e) {
		t.Fatal("a tree without a core tree took an edit")
	}
	if _, ok := CcoreTestSeamRoot(tree); ok {
		t.Fatal("a tree without a core tree has a core root")
	}
}

func TestCcoreReclamationIsCountedAgainstTheRequestBudget(t *testing.T) {
	ccoreSkipUnderRace(t, "the race detector changes the allocation sizes this test compares")
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreWideJSON(100000)
	lo, hi := len(src)/5, 4*len(src)/5
	changed := append([]byte(nil), src...)
	for i := lo; i < hi; i++ {
		if changed[i] == '1' {
			changed[i] = '7'
		}
	}
	final, e2 := ccoreReplace(changed, hi+1, changed[hi+1]) // a second, small edit for the reparse that drains
	// scenario: A -> B (the large replacement), release A, then reparse B -> C under a budget.
	var a *gts.Tree
	var m0, m1 runtime.MemStats // heap counters at the start of the request and after its drain
	var convs []bool            // for each limit check, whether the public tree was being built
	scenario := func(budget int64, releaseAt int) (totals []int64, declines map[string]int64, c *gts.Tree, fresh *gts.Tree) {
		p := ccoreRouteParser(lang)
		p.SetMemoryBudgetBytes(1 << 40)
		CcoreTestEmptyPool(lang)
		CcoreTestReset()
		var err error
		a, err = p.Parse(src)
		if err != nil || a == nil || !CcoreTestFromCore(a) {
			t.Fatalf("setup: %v", err)
		}
		a.Edit(gts.InputEdit{StartByte: uint32(lo), OldEndByte: uint32(hi), NewEndByte: uint32(hi),
			StartPoint: ccorePoint(src, lo), OldEndPoint: ccorePoint(src, hi), NewEndPoint: ccorePoint(changed, hi)})
		b, err := p.ParseIncremental(changed, a)
		if err != nil || b == nil || !CcoreTestFromCore(b) {
			t.Fatalf("setup: the large replacement was not served by the core: %v", err)
		}
		b.Edit(e2)
		// The buffers of the core parser that the request leases are part of the first
		// check's total. Which pooled parser it gets depends on the scheduler processor
		// (P) that the goroutine runs on: the one that parsed B, the one that parsed only
		// A (about 2 MB smaller), or a new one. An empty pool gives every scenario a new
		// parser, so the totals that the budgets below come from are the same each time.
		CcoreTestEmptyPool(lang)
		p.SetMemoryBudgetBytes(budget)
		stop := CcoreTestPollProbe(func(total int64, sample bool, converting bool) {
			totals = append(totals, total)
			convs = append(convs, converting)
			if len(totals) == 2 && releaseAt == 1 {
				runtime.ReadMemStats(&m1)
			}
			if len(totals) == 1 && releaseAt == 1 {
				runtime.ReadMemStats(&m0)
			}
			if len(totals) == releaseAt {
				// The request holds the store's lease: the release of A cannot be applied now. At
				// call 1 (the start of the request) it is queued ahead of the request's first drain,
				// which frees every record that only A holds. At call 2 (after that drain) it is
				// queued behind the parse and freed by the drain at the exit of the request.
				a.Release()
			}
		})
		CcoreTestReset()
		c, err = p.ParseIncremental(final, b)
		stop()
		if err != nil || c == nil {
			t.Fatalf("reparse: %v", err)
		}
		declines, _ = CcoreTestCounters()
		b.Release()
		pp := gts.NewParser(lang)
		fresh, _ = pp.Parse(final)
		return
	}
	// The first check is the start of the request (Begin); the second is the one after the drain.
	convs = nil
	totals, _, c0, f0 := scenario(1<<40, 1)
	if !CcoreTestFromCore(c0) {
		t.Fatal("setup: the reparse under a large budget was not served by the core")
	}
	c0.Release()
	f0.Release()
	if len(totals) < 3 {
		t.Fatalf("only %d limit checks ran", len(totals))
	}
	first, afterDrain := totals[0], totals[1]
	if afterDrain-first < 200<<10 {
		t.Fatalf("the drain added %d bytes to the account (%d to %d); the reclamation is not in it", afterDrain-first, first, afterDrain)
	}
	realDrain := int64(m1.TotalAlloc - m0.TotalAlloc)
	t.Logf("drain: counted %d bytes, allocated %d bytes (%.1f%%)", afterDrain-first, realDrain, 100*float64(afterDrain-first)/float64(realDrain))
	if float64(afterDrain-first) < 0.90*float64(realDrain) || float64(afterDrain-first) > 1.05*float64(realDrain)+16384 {
		t.Fatalf("the drain was counted as %d bytes for %d bytes really allocated; want 0.90 x allocated <= counted <= 1.05 x allocated + 16384", afterDrain-first, realDrain)
	}
	budget := first + 64<<10 // above the start of the request, below what the drain's growth adds
	totals2, decl, c1, f1 := scenario(budget, 1)
	defer c1.Release()
	defer f1.Release()
	// The budget sits between the start and the drain only if the request starts where the measured one did.
	if len(totals2) == 0 || totals2[0] != first {
		t.Fatalf("limit checks %v with a budget of %d: the request started at a different total than the measured request (%d)", totals2, budget, first)
	}
	if len(decl) != 0 || c1.ParseStopReason() != gts.ParseStopMemoryBudget || !CcoreTestFromCore(c1) {
		t.Fatalf("budget %d (the request starts at %d, the drain brings it to %d): declines %v, stop %q, core tree %t; want core-served memory_budget stop", budget, first, afterDrain, decl, c1.ParseStopReason(), CcoreTestFromCore(c1))
	}
	// The request ends at the check after the drain: nothing else was reserved for it.
	if len(totals2) != 2 || totals2[1] <= budget {
		t.Fatalf("limit checks %v with a budget of %d; want the request to end at the check after the drain", totals2, budget)
	}
	if root := c1.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
		t.Fatalf("stopped reparse root = %v; want empty ERROR root", root)
	}
	t.Logf("the request starts at %d bytes; the drain takes it to %d; with a budget of %d it stops there", first, afterDrain, budget)

	// A release that comes in during the parse is freed by the drain at the exit of the request.
	// That drain is counted too, and the check after it runs before the tree is served.
	convs = nil
	totals3, _, c2, f2 := scenario(1<<40, 2)
	if !CcoreTestFromCore(c2) {
		t.Fatal("setup: the reparse with a release during the parse was not served by the core")
	}
	c2.Release()
	f2.Release()
	last := -1
	for i, conv := range convs {
		if !conv {
			last = i
		}
	}
	if last < 2 {
		t.Fatalf("limit checks %v (conversion %v): no check ran at the exit of the parse", totals3, convs)
	}
	exitDrain := totals3[last] - totals3[last-1]
	if exitDrain < 200<<10 {
		t.Fatalf("the drain at the exit added %d bytes to the account (%d to %d); the cleanup is not in it", exitDrain, totals3[last-1], totals3[last])
	}
	budget2 := totals3[last-1] + 64<<10 // above everything the parse reserved, below what the exit drain adds
	totals4, decl2, c3, f3 := scenario(budget2, 2)
	defer c3.Release()
	defer f3.Release()
	if len(decl2) != 0 || c3.ParseStopReason() != gts.ParseStopMemoryBudget || !CcoreTestFromCore(c3) {
		t.Fatalf("budget %d (the parse ends at %d, the exit drain brings it to %d): declines %v, stop %q, core tree %t; want core-served memory_budget stop", budget2, totals3[last-1], totals3[last], decl2, c3.ParseStopReason(), CcoreTestFromCore(c3))
	}
	// The request ends at the check after the exit drain, not before it.
	if len(totals4) != last+1 || totals4[last] <= budget2 {
		t.Fatalf("limit checks %v with a budget of %d; want the request to end at check %d, the one after the exit drain (%v with no limit)", totals4, budget2, last+1, totals3)
	}
	if root := c3.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
		t.Fatalf("stopped exit-drain reparse root = %v; want empty ERROR root", root)
	}
	t.Logf("a release during the parse: the exit drain adds %d bytes; with a budget of %d the request stops after it (%d limit checks)", exitDrain, budget2, len(totals4))
}

// ---- Lazy public trees against the eager conversion ----
//
// The oracle parses with the views switch on and compares every node with the
// eager conversion of a copy of the same core tree, matched by path (the list
// of child indexes from the root). Parts: 1 scalars, 2 structure and fields,
// 4 identity, 5 access orders (the views are first made through position
// lookups and parent chains, through a cursor, or in reverse order).

type ccoreOraclePath struct {
	parent *ccoreOraclePath
	index  int
}

func (p *ccoreOraclePath) String() string {
	var parts []string
	for ; p != nil; p = p.parent {
		parts = append(parts, fmt.Sprint(p.index))
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return "/" + strings.Join(parts, "/")
}

type ccoreOracle struct {
	t      *testing.T
	lang   *gts.Language
	src    []byte
	name   string
	nodes  int
	checks int
	diffs  int
	shown  int
}

func (o *ccoreOracle) fail(p *ccoreOraclePath, format string, args ...any) {
	o.diffs++
	if o.shown < 8 {
		o.shown++
		o.t.Logf("ORACLEDIFF %s path=%s %s", o.name, p, fmt.Sprintf(format, args...))
	}
}

func (o *ccoreOracle) eq(p *ccoreOraclePath, what string, got, want any) {
	o.checks++
	if got != want {
		o.fail(p, "%s: view %v, eager %v", what, got, want)
	}
}

// triple names a node for comparison across trees.
func ccoreOracleTriple(n *gts.Node, lang *gts.Language) string {
	if n == nil {
		return "nil"
	}
	return fmt.Sprintf("%s@%d-%d", n.Type(lang), n.StartByte(), n.EndByte())
}

func (o *ccoreOracle) scalars(p *ccoreOraclePath, v, e *gts.Node) {
	o.eq(p, "Symbol", v.Symbol(), e.Symbol())
	o.eq(p, "Type", v.Type(o.lang), e.Type(o.lang))
	o.eq(p, "IsNamed", v.IsNamed(), e.IsNamed())
	o.eq(p, "IsExtra", v.IsExtra(), e.IsExtra())
	o.eq(p, "IsMissing", v.IsMissing(), e.IsMissing())
	o.eq(p, "IsError", v.IsError(), e.IsError())
	o.eq(p, "HasError", v.HasError(), e.HasError())
	o.eq(p, "HasErrorOrMissing", v.HasErrorOrMissing(), e.HasErrorOrMissing())
	o.eq(p, "HasChanges", v.HasChanges(), e.HasChanges())
	o.eq(p, "ParseState", v.ParseState(), e.ParseState())
	o.eq(p, "PreGotoState", v.PreGotoState(), e.PreGotoState())
	o.eq(p, "StartByte", v.StartByte(), e.StartByte())
	o.eq(p, "EndByte", v.EndByte(), e.EndByte())
	o.eq(p, "StartPoint", v.StartPoint(), e.StartPoint())
	o.eq(p, "EndPoint", v.EndPoint(), e.EndPoint())
	o.eq(p, "Range", v.Range(), e.Range())
	o.eq(p, "ChildCount", v.ChildCount(), e.ChildCount())
	o.eq(p, "NamedChildCount", v.NamedChildCount(), e.NamedChildCount())
	if v.EndByte() <= uint32(len(o.src)) {
		o.eq(p, "Text", v.Text(o.src), e.Text(o.src))
	}
}

// compare walks both trees with an explicit stack (the depth of a tree does not limit it).
func (o *ccoreOracle) compare(vroot, eroot *gts.Node) {
	type pair struct {
		v, e *gts.Node
		p    *ccoreOraclePath
	}
	o.eq(nil, "SExpr", vroot.SExpr(o.lang), eroot.SExpr(o.lang))
	stack := []pair{{vroot, eroot, nil}}
	nf := len(o.lang.FieldNames)
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		v, e, p := cur.v, cur.e, cur.p
		o.nodes++
		o.scalars(p, v, e)
		vk, ek := v.Children(), e.Children()
		o.eq(p, "len(Children)", len(vk), len(ek))
		if len(vk) != len(ek) {
			continue
		}
		wide := len(vk) > 512
		for i := range vk {
			if wide && i >= 32 && i+32 < len(vk) && i%211 != 0 {
				// A node with more than 512 children: the first 32, the last 32 and every 211th get the per-child checks.
				stack = append(stack, pair{vk[i], ek[i], &ccoreOraclePath{p, i}})
				continue
			}
			o.checks++
			if v.Child(i) != vk[i] {
				o.fail(p, "Child(%d) is not the same pointer twice", i)
			}
			if vk[i].Parent() != v {
				o.fail(p, "Parent of child %d is another node", i)
			}
			var wantNext, wantPrev *gts.Node
			if i+1 < len(vk) {
				wantNext = vk[i+1]
			}
			if i > 0 {
				wantPrev = vk[i-1]
			}
			if vk[i].NextSibling() != wantNext {
				o.fail(p, "NextSibling of child %d", i)
			}
			if vk[i].PrevSibling() != wantPrev {
				o.fail(p, "PrevSibling of child %d", i)
			}
			o.eq(p, fmt.Sprintf("FieldNameForChild(%d)", i), v.FieldNameForChild(i, o.lang), e.FieldNameForChild(i, o.lang))
			stack = append(stack, pair{vk[i], ek[i], &ccoreOraclePath{p, i}})
		}
		named := v.NamedChildCount()
		for j := 0; j < named; j++ {
			if wide && j >= 32 && j+32 < named {
				continue
			}
			vn, en := v.NamedChild(j), e.NamedChild(j)
			o.eq(p, fmt.Sprintf("NamedChild(%d)", j), ccoreOracleTriple(vn, o.lang), ccoreOracleTriple(en, o.lang))
			if vn != nil {
				found := false
				for _, k := range vk {
					if k == vn {
						found = true
						break
					}
				}
				o.checks++
				if !found && !wide {
					o.fail(p, "NamedChild(%d) is not one of the children", j)
				}
			}
		}
		if nf > 1 {
			// every field the children carry, and three others that rotate with the node
			seen := map[string]bool{}
			names := []string{}
			for i := range ek {
				if f := e.FieldNameForChild(i, o.lang); f != "" && !seen[f] {
					seen[f] = true
					names = append(names, f)
				}
			}
			for k := 0; k < 3; k++ {
				names = append(names, o.lang.FieldNames[1+(o.nodes+k)%(nf-1)])
			}
			for _, f := range names {
				if f == "" {
					continue
				}
				o.eq(p, "ChildByFieldName("+f+")", ccoreOracleTriple(v.ChildByFieldName(f, o.lang), o.lang), ccoreOracleTriple(e.ChildByFieldName(f, o.lang), o.lang))
			}
		}
	}
}

// ccoreOracleSamples returns the committed sample of each language that has one.
func ccoreOracleSamples(t *testing.T) map[string][]byte {
	raw, err := os.ReadFile(repoPath("internal", "benchfixtures", "real_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Entries []struct {
			Language      string `json:"language"`
			Role          string `json:"role"`
			CommittedPath string `json:"committed_path"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range m.Entries {
		if e.Role != "sample" || e.CommittedPath == "" || out[e.Language] != nil {
			continue
		}
		src, err := os.ReadFile(repoPath("internal", "benchfixtures", e.CommittedPath))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Language] = src
	}
	return out
}

// cursors walks a view tree and the eager tree with two tree cursors in step and
// compares the node, its field id and its field name at every step (up to a cap).
func (o *ccoreOracle) cursors(vt, et *gts.Tree) {
	vc, ec := gts.NewTreeCursorFromTree(vt), gts.NewTreeCursorFromTree(et)
	for steps := 0; steps < 300000; steps++ {
		vn, en := vc.CurrentNode(), ec.CurrentNode()
		o.eq(nil, "cursor Symbol", vn.Symbol(), en.Symbol())
		o.eq(nil, "cursor StartByte", vn.StartByte(), en.StartByte())
		o.eq(nil, "cursor EndByte", vn.EndByte(), en.EndByte())
		o.eq(nil, "cursor CurrentFieldID", vc.CurrentFieldID(), ec.CurrentFieldID())
		o.eq(nil, "cursor CurrentFieldName", vc.CurrentFieldName(), ec.CurrentFieldName())
		if a, b := vc.GotoFirstChild(), ec.GotoFirstChild(); a != b {
			o.fail(nil, "GotoFirstChild: view %v, eager %v", a, b)
			return
		} else if a {
			continue
		}
		for {
			a, b := vc.GotoNextSibling(), ec.GotoNextSibling()
			if a != b {
				o.fail(nil, "GotoNextSibling: view %v, eager %v", a, b)
				return
			}
			if a {
				break
			}
			a, b = vc.GotoParent(), ec.GotoParent()
			if a != b {
				o.fail(nil, "GotoParent: view %v, eager %v", a, b)
				return
			}
			if !a {
				return
			}
		}
	}
}

// ccoreOraclePrime makes views of a tree in an order other than the descent of compare.
func ccoreOraclePrime(root *gts.Node, tree *gts.Tree, src []byte, lang *gts.Language, mode int) {
	switch mode {
	case 1: // leaf first: position lookups, then the parent chain to the root
		step := max(1, len(src)/97)
		for at := 0; at < len(src); at += step {
			for n := root.DescendantForByteRange(uint32(at), uint32(at+1)); n != nil; n = n.Parent() {
			}
		}
	case 2: // a cursor over the whole tree
		c := gts.NewTreeCursorFromTree(tree)
		for {
			c.CurrentNode()
			if c.GotoFirstChild() {
				continue
			}
			for !c.GotoNextSibling() {
				if !c.GotoParent() {
					return
				}
			}
		}
	case 4: // NamedChild first, through the one-past-the-end index, before any other descent
		var visit func(n *gts.Node, depth int)
		visit = func(n *gts.Node, depth int) {
			if depth > 2000 {
				return
			}
			count := n.NamedChildCount()
			for i := 0; i <= count; i++ {
				if c := n.NamedChild(i); c != nil && i < count {
					visit(c, depth+1)
				}
			}
		}
		visit(root, 0)
	case 5: // field lookup first
		var visit func(n *gts.Node, depth int)
		visit = func(n *gts.Node, depth int) {
			if depth > 2000 {
				return
			}
			for f := 1; f < len(lang.FieldNames); f++ {
				n.ChildByFieldName(lang.FieldNames[f], lang)
			}
			for i := 0; i < n.ChildCount() && i < 64; i++ {
				visit(n.Child(i), depth+1)
			}
		}
		visit(root, 0)
	case 3: // reverse order
		var visit func(n *gts.Node, depth int)
		visit = func(n *gts.Node, depth int) {
			if depth > 2000 {
				return
			}
			for i := n.ChildCount() - 1; i >= 0; i-- {
				visit(n.Child(i), depth+1)
			}
		}
		visit(root, 0)
	}
}

// ccoreSameConversions reports the conversion counters that changed between two readings.
func ccoreSameConversions(before, after map[string]int64) []string {
	var changed []string
	for k, v := range after {
		if k != "root_only_edits" && v != before[k] {
			changed = append(changed, fmt.Sprintf("%s %d->%d", k, before[k], v))
		}
	}
	return changed
}

// TestCcoreViewsOracle is oracle parts 1, 2, 4 and 5 over the committed sample of every language
// the route serves, in six access orders. CCORE_VIEWS_LANGS=a,b limits the languages; a named
// language that is missing or not served fails. A language the route declines is reported as
// not covered; the test fails if nothing at all was compared. Every read-only comparison must
// leave the tree backed by views and make no whole-tree conversion.
func TestCcoreViewsOracle(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	names := make([]string, 0, len(samples))
	for n := range samples {
		names = append(names, n)
	}
	sort.Strings(names)
	explicit := os.Getenv("CCORE_VIEWS_LANGS") != ""
	if explicit {
		names = strings.Split(os.Getenv("CCORE_VIEWS_LANGS"), ",")
	}
	var nodes, checks, diffs, served int
	var notCovered []string
	for _, name := range names {
		src := samples[name]
		entry := grammars.DetectLanguageByName(name)
		if src == nil || entry == nil || entry.Language() == nil {
			if explicit {
				t.Fatalf("%s: no sample or no grammar", name)
			}
			notCovered = append(notCovered, name+" (no sample)")
			continue
		}
		lang := entry.Language()
		langNodes := 0
		for mode := 0; mode <= 5; mode++ {
			restore := CcoreTestViewsOn(true)
			tree, err := ccoreRouteParser(lang).Parse(src)
			restore()
			if err != nil || tree == nil {
				t.Fatalf("%s: parse: %v", name, err)
			}
			if _, ok := CcoreTestViewHeaders(tree); !ok {
				tree.Release() // the route declined this language
				break
			}
			eager := CcoreTestEager(tree)
			if eager == nil {
				tree.Release()
				t.Errorf("%s: no eager conversion", name)
				break
			}
			_, _, before := CcoreTestViewCounters()
			o := &ccoreOracle{t: t, lang: lang, src: src, name: fmt.Sprintf("%s/order%d", name, mode)}
			if root := tree.RootNode(); root != nil {
				if mode == 2 {
					o.cursors(tree, eager)
				}
				ccoreOraclePrime(root, tree, src, lang, mode)
				o.compare(root, eager.RootNode())
			}
			_, _, after := CcoreTestViewCounters()
			if ch := ccoreSameConversions(before, after); len(ch) != 0 {
				t.Errorf("%s order %d: read-only checks converted the tree: %v", name, mode, ch)
			}
			if _, ok := CcoreTestViewHeaders(tree); !ok {
				t.Errorf("%s order %d: the tree is no longer backed by views after read-only checks", name, mode)
			}
			nodes += o.nodes
			checks += o.checks
			diffs += o.diffs
			langNodes += o.nodes
			if mode == 0 {
				cp := tree.Copy() // identity: a copy has other pointers and equal answers
				if cp.RootNode() == tree.RootNode() || cp.RootNode().SExpr(lang) != tree.RootNode().SExpr(lang) {
					t.Errorf("%s: Copy gives the same root or another tree", name)
				}
				cp.Release()
			}
			eager.Release()
			tree.Release()
		}
		if langNodes == 0 {
			if explicit {
				t.Fatalf("%s: named, but the route did not serve it or nothing was compared", name)
			}
			notCovered = append(notCovered, name)
			continue
		}
		served++
	}
	trees, made, conv := CcoreTestViewCounters()
	fmt.Printf("VIEWSORACLE served=%d nodes=%d checks=%d differences=%d not_covered=%d %v view_trees=%d headers=%d conversions=%v\n", served, nodes, checks, diffs, len(notCovered), notCovered, trees, made, conv)
	if served == 0 || nodes == 0 || checks == 0 {
		t.Fatalf("nothing was checked: served %d, nodes %d, checks %d", served, nodes, checks)
	}
	if diffs != 0 {
		t.Errorf("%d differences between the views and the eager conversion", diffs)
	}
}

// Consumer oracle counters are deltas, so other tests do not affect the report.
type ccoreConsumerStats struct {
	languages, trees, steps, checks, captures, diffs int
	missing                                          []string
	treeBefore, viewBefore                           int64
	convBefore                                       map[string]int64
}

func newCcoreConsumerStats() *ccoreConsumerStats {
	a, b, c := CcoreTestViewCounters()
	return &ccoreConsumerStats{treeBefore: a, viewBefore: b, convBefore: c}
}
func (s *ccoreConsumerStats) report(t *testing.T, arm string) {
	a, b, c := CcoreTestViewCounters()
	for _, k := range []string{"tree_edit_with_views", "node_edit", "adopt", "offset_root", "test", "other"} {
		c[k] -= s.convBefore[k]
	}
	fmt.Printf("%s oracle languages=%d trees=%d steps=%d checks=%d captures=%d differences=%d view_trees=%d views_made=%d conversions=%v not_served=%v\n", arm, s.languages, s.trees, s.steps, s.checks, s.captures, s.diffs, a-s.treeBefore, b-s.viewBefore, c, s.missing)
	if s.languages == 0 || s.trees == 0 || s.checks == 0 {
		t.Errorf("%s oracle compared nothing", arm)
	}
	if s.diffs > 0 {
		t.Errorf("%s oracle found %d differences", arm, s.diffs)
	}
}
func (s *ccoreConsumerStats) compare(t *testing.T, where string, got, want any) {
	s.checks++
	if !reflect.DeepEqual(got, want) {
		s.diffs++
		if s.diffs <= 20 {
			t.Errorf("%s: view=%v eager=%v", where, got, want)
		}
	}
}
func ccoreConsumerNames(samples map[string][]byte) []string {
	names := make([]string, 0, len(samples))
	for n := range samples {
		names = append(names, n)
	}
	sort.Strings(names)
	if v := os.Getenv("CCORE_VIEWS_LANGS"); v != "" {
		names = strings.Split(v, ",")
	}
	return names
}
func ccoreConsumerTree(t *testing.T, lang *gts.Language, src []byte) (*gts.Tree, *gts.Tree) {
	t.Helper()
	restore := CcoreTestViewsOn(true)
	tree, err := ccoreRouteParser(lang).Parse(src)
	restore()
	if err != nil || tree == nil {
		t.Errorf("parse: %v", err)
		return nil, nil
	}
	if _, ok := CcoreTestViewHeaders(tree); !ok {
		tree.Release()
		return nil, nil
	}
	eager := CcoreTestEager(tree)
	if eager == nil {
		t.Error("eager conversion failed")
		tree.Release()
		return nil, nil
	}
	return tree, eager
}

type ccoreCursorSnapshot struct {
	Type, Field, Text    string
	Symbol               gts.Symbol
	Start, End           uint32
	StartPoint, EndPoint gts.Point
	Named                bool
	FieldID              gts.FieldID
	Depth                int
}

func ccoreCursorState(c *gts.TreeCursor, lang *gts.Language) ccoreCursorSnapshot {
	n := c.CurrentNode()
	if n == nil {
		return ccoreCursorSnapshot{}
	}
	return ccoreCursorSnapshot{n.Type(lang), c.CurrentFieldName(), c.CurrentNodeText(), n.Symbol(), n.StartByte(), n.EndByte(), n.StartPoint(), n.EndPoint(), n.IsNamed(), c.CurrentFieldID(), c.Depth()}
}
func ccoreCursorWalk(t *testing.T, s *ccoreConsumerStats, name string, vt, et *gts.Tree, lang *gts.Language, reverse bool, positions []uint32, points []gts.Point) {
	v, e := gts.NewTreeCursorFromTree(vt), gts.NewTreeCursorFromTree(et)
	positionParents := 0
	move := func(label string, vf, ef func() bool) bool {
		a, b := vf(), ef()
		s.compare(t, name+" "+label, a, b)
		s.steps++
		s.compare(t, name+" "+label+" destination", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
		return a && b
	}
	for {
		s.compare(t, name+" cursor", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
		s.compare(t, name+" CurrentNodeType", v.CurrentNodeType(), e.CurrentNodeType())
		s.compare(t, name+" CurrentNodeIsNamed", v.CurrentNodeIsNamed(), e.CurrentNodeIsNamed())
		for _, op := range []struct {
			name string
			fn   func(*gts.TreeCursor) bool
		}{
			{"first named", (*gts.TreeCursor).GotoFirstNamedChild}, {"last named", (*gts.TreeCursor).GotoLastNamedChild},
			{"next named", (*gts.TreeCursor).GotoNextNamedSibling}, {"previous named", (*gts.TreeCursor).GotoPrevNamedSibling},
		} {
			vc, ec := v.Copy(), e.Copy()
			a, b := op.fn(vc), op.fn(ec)
			s.compare(t, name+" "+op.name, a, b)
			s.compare(t, name+" "+op.name+" destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
		}
		// Test every field present on a child, as well as sentinel and absent IDs.
		ids := []gts.FieldID{0, e.CurrentFieldID()}
		probe := e.Copy()
		if probe.GotoFirstChild() {
			for {
				ids = append(ids, probe.CurrentFieldID())
				if !probe.GotoNextSibling() {
					break
				}
			}
		}
		if positionParents < 8 {
			positionParents++
			for i, pos := range positions {
				vc, ec := v.Copy(), e.Copy()
				a, b := vc.GotoFirstChildForByte(pos), ec.GotoFirstChildForByte(pos)
				s.compare(t, name+" byte index", a, b)
				s.compare(t, name+" byte destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
				vc, ec = v.Copy(), e.Copy()
				a, b = vc.GotoFirstChildForPoint(points[i]), ec.GotoFirstChildForPoint(points[i])
				s.compare(t, name+" point index", a, b)
				s.compare(t, name+" point destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
			}
		}
		if len(lang.FieldNames) > 1 {
			ids = append(ids, 1, gts.FieldID(len(lang.FieldNames)-1))
		}
		for _, id := range ids {
			vc, ec := v.Copy(), e.Copy()
			a, b := vc.GotoChildByFieldID(id), ec.GotoChildByFieldID(id)
			s.compare(t, name+" field ID", a, b)
			s.compare(t, name+" field ID destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
			if int(id) < len(lang.FieldNames) {
				vc, ec = v.Copy(), e.Copy()
				a, b = vc.GotoChildByFieldName(lang.FieldNames[id]), ec.GotoChildByFieldName(lang.FieldNames[id])
				s.compare(t, name+" field name", a, b)
				s.compare(t, name+" field name destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
			}
		}
		var child, sibling func(*gts.TreeCursor) bool
		if reverse {
			child = (*gts.TreeCursor).GotoLastChild
			sibling = (*gts.TreeCursor).GotoPrevSibling
		} else {
			child = (*gts.TreeCursor).GotoFirstChild
			sibling = (*gts.TreeCursor).GotoNextSibling
		}
		if move("child", func() bool { return child(v) }, func() bool { return child(e) }) {
			continue
		}
		for {
			if move("sibling", func() bool { return sibling(v) }, func() bool { return sibling(e) }) {
				break
			}
			if !move("parent", v.GotoParent, e.GotoParent) {
				goto done
			}
		}
	}
done:
	v.Reset(vt.RootNode())
	e.Reset(et.RootNode())
	s.compare(t, name+" Reset", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
	for i, pos := range positions {
		v.ResetTree(vt)
		e.ResetTree(et)
		a, b := v.GotoFirstChildForByte(pos), e.GotoFirstChildForByte(pos)
		s.compare(t, name+" byte index", a, b)
		s.compare(t, name+" byte destination", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
		v.ResetTree(vt)
		e.ResetTree(et)
		a, b = v.GotoFirstChildForPoint(points[i]), e.GotoFirstChildForPoint(points[i])
		s.compare(t, name+" point index", a, b)
		s.compare(t, name+" point destination", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
	}
}

// Collect boundaries using the eager tree, leaving the view untouched.
func ccoreCursorPositions(root *gts.Node, src []byte) ([]uint32, []gts.Point) {
	const capPositions = 128
	pos := []uint32{0, uint32(len(src))}
	stack := []*gts.Node{root}
	for len(stack) > 0 && len(pos) < capPositions {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		pos = append(pos, n.StartByte(), n.EndByte())
		for i := n.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, n.Child(i))
		}
	}
	rng := rand.New(rand.NewSource(41))
	for i := 0; i < 32; i++ {
		pos = append(pos, uint32(rng.Intn(len(src)+1)))
	}
	points := make([]gts.Point, len(pos))
	for i, p := range pos {
		for _, b := range src[:min(int(p), len(src))] {
			if b == '\n' {
				points[i].Row++
				points[i].Column = 0
			} else {
				points[i].Column++
			}
		}
	}
	return pos, points
}
func TestCcoreViewsCursorOracle(t *testing.T) {
	defer ccoreCertifyAll()()
	s := newCcoreConsumerStats()
	defer s.report(t, "CURSOR")
	samples := ccoreOracleSamples(t)
	for _, name := range ccoreConsumerNames(samples) {
		entry := grammars.DetectLanguageByName(name)
		src := samples[name]
		if entry == nil || src == nil || entry.Language() == nil {
			s.missing = append(s.missing, name+" (sample or grammar)")
			continue
		}
		lang := entry.Language()
		served := false
		for mode := 0; mode < 2; mode++ {
			view, eager := ccoreConsumerTree(t, lang, src)
			if view == nil {
				break
			}
			served = true
			s.trees++
			pos, points := ccoreCursorPositions(eager.RootNode(), src)
			if mode == 1 {
				stack := []*gts.Node{view.RootNode()}
				for len(stack) > 0 {
					n := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					for _, c := range n.Children() {
						stack = append(stack, c)
					}
					_ = n.Type(lang)
				}
			}
			ccoreCursorWalk(t, s, fmt.Sprintf("%s/mode%d/forward", name, mode), view, eager, lang, false, pos, points)
			ccoreCursorWalk(t, s, fmt.Sprintf("%s/mode%d/reverse", name, mode), view, eager, lang, true, pos, points)
			view.Release()
			eager.Release()
		}
		if served {
			s.languages++
		} else {
			s.missing = append(s.missing, name+" (route declined)")
		}
	}
}

type ccoreQueryCapture struct {
	Name, Type string
	Start, End uint32
}
type ccoreQueryMatch struct {
	Pattern  int
	Captures []ccoreQueryCapture
}

func ccoreQueryRecords(matches []gts.QueryMatch, lang *gts.Language) ([]ccoreQueryMatch, int) {
	var out []ccoreQueryMatch
	count := 0
	for _, m := range matches {
		r := ccoreQueryMatch{Pattern: m.PatternIndex}
		for _, c := range m.Captures {
			r.Captures = append(r.Captures, ccoreQueryCapture{c.Name, c.Node.Type(lang), c.Node.StartByte(), c.Node.EndByte()})
			count++
		}
		out = append(out, r)
	}
	return out, count
}
func TestCcoreViewsQueryOracle(t *testing.T) {
	defer ccoreCertifyAll()()
	s := newCcoreConsumerStats()
	defer s.report(t, "QUERY")
	samples := ccoreOracleSamples(t)
	for _, name := range ccoreConsumerNames(samples) {
		entry := grammars.DetectLanguageByName(name)
		src := samples[name]
		if entry == nil || src == nil || entry.Language() == nil {
			s.missing = append(s.missing, name+" (sample or grammar)")
			continue
		}
		lang := entry.Language()
		view, eager := ccoreConsumerTree(t, lang, src)
		if view == nil {
			s.missing = append(s.missing, name+" (route declined)")
			continue
		}
		for _, field := range lang.FieldNames {
			if field == "" {
				continue
			}
			for _, pattern := range []string{fmt.Sprintf("(_ %s: (_) @c)", field), fmt.Sprintf("(_ !%s) @n", field)} {
				q, err := gts.NewQuery(pattern, lang)
				if err != nil {
					t.Errorf("%s %q: %v", name, pattern, err)
					continue
				}
				var records [4][]ccoreQueryMatch
				for i, tree := range []*gts.Tree{eager, view} {
					records[2*i], _ = ccoreQueryRecords(q.Execute(tree), lang)
					cursor := q.Exec(tree.RootNode(), lang, src)
					var matches []gts.QueryMatch
					for {
						m, ok := cursor.NextMatch()
						if !ok {
							break
						}
						matches = append(matches, m)
					}
					records[2*i+1], _ = ccoreQueryRecords(matches, lang)
				}
				for i := 1; i < len(records); i++ {
					s.compare(t, fmt.Sprintf("%s %s field mode %d", name, pattern, i), records[0], records[i])
				}
			}
		}
		// Also prepare a fully-interned copy of view so ranged queries (which walk
		// hidden CST nodes per C/query.c:3985-3996) are compared between an
		// untouched lazy tree and a fully-populated unified tree.
		full := view.Copy()
		if full != nil {
			var stack []*gts.Node
			stack = append(stack, full.RootNode())
			for len(stack) > 0 {
				cur := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				for i := cur.ChildCount() - 1; i >= 0; i-- {
					stack = append(stack, cur.Child(i))
				}
			}
		}
		queries := []struct{ name, source string }{{"highlights", entry.HighlightQuery}, {"tags", entry.TagsQuery}}
		used := false
		for _, item := range queries {
			if strings.TrimSpace(item.source) == "" {
				continue
			}
			q, err := gts.NewQuery(item.source, lang)
			if err != nil {
				t.Errorf("%s %s query compile: %v", name, item.name, err)
				continue
			}
			used = true
			for _, mode := range []string{"execute", "stream", "range"} {
				var vm, em []gts.QueryMatch
				ref := eager
				if mode == "range" && full != nil {
					ref = full
				}
				if mode == "execute" {
					vm = q.Execute(view)
					em = q.Execute(ref)
				} else {
					vc, ec := q.Exec(view.RootNode(), lang, src), q.Exec(ref.RootNode(), lang, src)
					if mode == "range" {
						vc.SetByteRange(uint32(len(src)/3), uint32(2*len(src)/3))
						ec.SetByteRange(uint32(len(src)/3), uint32(2*len(src)/3))
					}
					for {
						m, ok := vc.NextMatch()
						if !ok {
							break
						}
						vm = append(vm, m)
					}
					for {
						m, ok := ec.NextMatch()
						if !ok {
							break
						}
						em = append(em, m)
					}
				}
				vr, vc := ccoreQueryRecords(vm, lang)
				er, ec := ccoreQueryRecords(em, lang)
				s.captures += max(vc, ec)
				s.compare(t, name+" "+item.name+" "+mode, vr, er)
			}
		}
		if used {
			s.languages++
			s.trees++
		} else {
			s.missing = append(s.missing, name+" (no compilable shipped query)")
		}
		if full != nil {
			full.Release()
		}
		view.Release()
		eager.Release()
	}
	if s.captures == 0 {
		t.Error("query oracle compared no captures")
	}
}

// TestCcoreMaterializedQueryRangeAndSubnodeParity verifies that materialized
// ccore trees (CcoreTestEager) walk their linked core CST for QueryCursor so
// ranged rootless patterns match lazy views and C (C/query.c:3985-3996),
// preserve existing *Node pointer identity, handle non-root Exec, stay in sync
// across Tree.Edit, and fall back cleanly after Node.Edit releases the core
// tree.
func TestCcoreMaterializedQueryRangeAndSubnodeParity(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	entry := grammars.DetectLanguageByName("nushell")
	src := samples["nushell"]
	if entry == nil || len(src) == 0 || entry.Language() == nil {
		t.Fatal("nushell sample or grammar unavailable")
	}
	lang := entry.Language()
	q, err := gts.NewQuery(entry.HighlightQuery, lang)
	if err != nil {
		t.Fatalf("compile nushell highlights: %v", err)
	}
	collect := func(root *gts.Node, start, end uint32, useRange bool) ([]gts.QueryMatch, []ccoreQueryMatch) {
		cur := q.Exec(root, lang, src)
		if useRange {
			cur.SetByteRange(start, end)
		}
		var matches []gts.QueryMatch
		for {
			m, ok := cur.NextMatch()
			if !ok {
				break
			}
			matches = append(matches, m)
		}
		recs, _ := ccoreQueryRecords(matches, lang)
		return matches, recs
	}
	hasAncestor := func(n, anc *gts.Node) bool {
		for cur := n; cur != nil; cur = cur.Parent() {
			if cur == anc {
				return true
			}
		}
		return false
	}

	makePair := func(t *testing.T) (*gts.Tree, *gts.Tree) {
		t.Helper()
		view, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || view == nil || !CcoreTestFromCore(view) {
			t.Fatalf("nushell route declined: err=%v", err)
		}
		// Copy and walk every descendant to populate the occurrence cache,
		// verifying that a fully-interned unified tree still uses its live
		// core CST for ranged rootless patterns and preserves pointer identity.
		full := view.Copy()
		var walk func(*gts.Node)
		walk = func(n *gts.Node) {
			for i := 0; i < n.ChildCount(); i++ {
				walk(n.Child(i))
			}
		}
		walk(full.RootNode())
		return view, full
	}

	t.Run("range_and_pointer_identity", func(t *testing.T) {
		view, eager := makePair(t)
		defer view.Release()
		defer eager.Release()

		start, end := uint32(len(src)/3), uint32(2*len(src)/3)
		_, vr := collect(view.RootNode(), start, end, true)
		em, er := collect(eager.RootNode(), start, end, true)
		if !reflect.DeepEqual(vr, er) {
			t.Fatalf("ranged rootless query mismatch: view=%d matches eager=%d matches", len(vr), len(er))
		}
		if len(em) == 0 {
			t.Fatal("expected non-empty ranged matches")
		}
		for _, m := range em {
			for _, cap := range m.Captures {
				if cap.Node == nil || !hasAncestor(cap.Node, eager.RootNode()) {
					t.Fatalf("captured node %v does not belong to eager root", cap.Node)
				}
				if p := cap.Node.Parent(); p != nil {
					found := false
					for i := 0; i < p.ChildCount(); i++ {
						if p.Child(i) == cap.Node {
							found = true
							break
						}
					}
					if !found {
						t.Fatalf("captured node %p broke interned pointer identity under parent %p", cap.Node, p)
					}
				}
			}
		}
	})

	t.Run("subnode_exec", func(t *testing.T) {
		view, eager := makePair(t)
		defer view.Release()
		defer eager.Release()

		var vSub, eSub *gts.Node
		for i := 0; i < eager.RootNode().ChildCount(); i++ {
			c := eager.RootNode().Child(i)
			if c.ChildCount() > 0 && c.EndByte()-c.StartByte() > 100 {
				vSub = view.RootNode().Child(i)
				eSub = c
				break
			}
		}
		if vSub == nil || eSub == nil {
			t.Fatal("no suitable subnode found")
		}
		mid := eSub.StartByte() + (eSub.EndByte()-eSub.StartByte())/2
		_, vr := collect(vSub, eSub.StartByte(), mid, true)
		em, er := collect(eSub, eSub.StartByte(), mid, true)
		if !reflect.DeepEqual(vr, er) {
			t.Fatalf("subnode ranged query mismatch: view=%d eager=%d", len(vr), len(er))
		}
		if len(em) == 0 {
			t.Fatal("expected non-empty subnode matches")
		}
		for _, m := range em {
			for _, cap := range m.Captures {
				if cap.Node == nil || !hasAncestor(cap.Node, eSub) {
					t.Fatalf("subnode captured node %v does not descend from %v", cap.Node, eSub)
				}
			}
		}
	})

	t.Run("tree_edit_and_node_edit", func(t *testing.T) {
		view, eager := makePair(t)
		defer view.Release()
		defer eager.Release()

		edit := gts.InputEdit{
			StartByte:   0,
			OldEndByte:  0,
			NewEndByte:  10,
			StartPoint:  gts.Point{Row: 0, Column: 0},
			OldEndPoint: gts.Point{Row: 0, Column: 0},
			NewEndPoint: gts.Point{Row: 0, Column: 10},
		}
		view.Edit(edit)
		eager.Edit(edit)
		start, end := uint32(len(src)/3)+10, uint32(2*len(src)/3)+10
		_, vr := collect(view.RootNode(), start, end, true)
		_, er := collect(eager.RootNode(), start, end, true)
		if !reflect.DeepEqual(vr, er) {
			t.Fatalf("post-Tree.Edit ranged query mismatch: view=%d eager=%d", len(vr), len(er))
		}

		// Node.Edit activates the edit overlay without editing the core tree, so
		// QueryCursor must drop direct core execution and use the overlay spans.
		view2, eager2 := makePair(t)
		defer view2.Release()
		defer eager2.Release()

		first := eager2.RootNode().Child(0)
		oldStart, oldEnd := first.StartByte(), first.EndByte()
		shift := uint32(10000)
		nodeEdit := gts.InputEdit{
			StartByte:   0,
			OldEndByte:  0,
			NewEndByte:  shift,
			StartPoint:  gts.Point{Row: 0, Column: 0},
			OldEndPoint: gts.Point{Row: 0, Column: 0},
			NewEndPoint: gts.Point{Row: 0, Column: shift},
		}
		eager2.RootNode().Edit(nodeEdit)
		if gotStart := eager2.RootNode().Child(0).StartByte(); gotStart != oldStart+shift {
			t.Fatalf("Node.Edit did not shift child start: got %d want %d", gotStart, oldStart+shift)
		}
		// Querying the pre-edit range [oldStart, oldEnd) must return 0 matches,
		// while querying the shifted range must find the shifted child's captures.
		_, preRecs := collect(eager2.RootNode(), oldStart, oldEnd, true)
		if len(preRecs) != 0 {
			t.Fatalf("post-Node.Edit query on pre-edit range [%d,%d) returned %d stale matches", oldStart, oldEnd, len(preRecs))
		}
		_, postRecs := collect(eager2.RootNode(), oldStart+shift, oldEnd+shift, true)
		if len(postRecs) == 0 {
			t.Fatalf("post-Node.Edit query on shifted range [%d,%d) returned 0 matches", oldStart+shift, oldEnd+shift)
		}
	})
}

// TestCcoreViewsEditSessions checks that Tree.Edit on a tree
// with only the root view leaves a root equal to the eager conversion of the edited core
// tree, converts nothing, and the reparse equals a fresh parse and passes the oracle.
func TestCcoreViewsEditSessions(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	names := []string{"json", "typescript", "tsx", "python", "go"}
	if only := os.Getenv("CCORE_VIEWS_LANGS"); only != "" {
		names = strings.Split(only, ",")
	}
	served := 0
	for _, name := range names {
		src := samples[name]
		entry := grammars.DetectLanguageByName(name)
		if src == nil || entry == nil || entry.Language() == nil {
			if os.Getenv("CCORE_VIEWS_LANGS") != "" {
				t.Fatalf("%s unavailable", name)
			}
			t.Logf("%s unavailable", name)
			continue
		}
		lang := entry.Language()
		restore := CcoreTestViewsOn(true)
		p := ccoreRouteParser(lang)
		tree, err := p.Parse(src)
		if err != nil || tree == nil {
			restore()
			t.Fatalf("%s: parse: %v", name, err)
		}
		if _, ok := CcoreTestViewHeaders(tree); !ok {
			restore()
			tree.Release()
			if os.Getenv("CCORE_VIEWS_LANGS") != "" {
				t.Fatalf("%s: the route declined it", name)
			}
			t.Logf("%s: the route declined it", name)
			continue
		}
		served++
		_, _, before := CcoreTestViewCounters()
		o := &ccoreOracle{t: t, lang: lang, name: name + "/session"}
		fresh, steps := 0, 0
		for i, step := range benchfixtures.EditingSession(src) {
			steps++
			tree.Edit(step.Edit)
			if made, ok := CcoreTestViewHeaders(tree); !ok || made != 1 {
				t.Fatalf("%s step %d: after Tree.Edit the tree has %d headers (view tree %t), want the root only", name, i+1, made, ok)
			}
			eager := CcoreTestEager(tree)
			if eager == nil {
				t.Fatalf("%s step %d: no eager conversion", name, i+1)
			}
			o.src = step.Source
			o.scalars(nil, tree.RootNode(), eager.RootNode())
			eager.Release()
			next, err := p.ParseIncremental(step.Source, tree)
			if err != nil || next == nil {
				t.Fatalf("%s step %d: reparse: %v", name, i+1, err)
			}
			tree.Release()
			tree = next
			freshTree, err := ccoreRouteParser(lang).Parse(step.Source)
			if err != nil || freshTree == nil {
				t.Fatalf("%s step %d: fresh parse: %v", name, i+1, err)
			}
			cpTree := tree.Copy() // read the whole tree through a copy: reading `tree` would make views below its root
			sexpr := cpTree.RootNode().SExpr(lang)
			cpTree.Release()
			if sexpr != freshTree.RootNode().SExpr(lang) || tree.RootNode().Range() != freshTree.RootNode().Range() {
				fresh++
				t.Errorf("%s step %d: the reparse differs from a fresh parse", name, i+1)
			}
			freshTree.Release()
			if i%12 == 0 { // the full oracle on a copy of the reparsed tree (the copy has its own views)
				cp := tree.Copy()
				eager := CcoreTestEager(tree)
				o.compare(cp.RootNode(), eager.RootNode())
				eager.Release()
				cp.Release()
			}
		}
		_, _, after := CcoreTestViewCounters()
		tree.Release()
		restore()
		if after["tree_edit_with_views"] != before["tree_edit_with_views"] {
			t.Errorf("%s: %d edits converted the tree although no view existed below the root", name, after["tree_edit_with_views"]-before["tree_edit_with_views"])
		}
		if steps == 0 || o.checks == 0 {
			t.Fatalf("%s: no edit-session comparisons", name)
		}
		if got := after["root_only_edits"] - before["root_only_edits"]; got != int64(steps) {
			t.Errorf("%s: %d root-only edits for %d steps", name, got, steps)
		}
		fmt.Printf("VIEWSSESSION lang=%s steps=%d differences=%d reparse_differs=%d root_only_edits=%d\n", name, steps, o.diffs, fresh, after["root_only_edits"]-before["root_only_edits"])
		if o.diffs != 0 {
			t.Errorf("%s: %d differences", name, o.diffs)
		}
	}
	if served == 0 {
		t.Fatal("no edit sessions were compared")
	}
}

// TestCcoreViewsEditKeepsHeldNodes: a node a caller holds stays correct after Tree.Edit. With a
// view below the root, Tree.Edit refreshes the headers that exist from the edited core tree (a
// sparse edit): it converts nothing and makes no header.
func TestCcoreViewsEditKeepsHeldNodes(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(60)
	restore := CcoreTestViewsOn(true)
	defer restore()
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	held := tree.RootNode().Child(0)          // the array
	last := held.Child(held.ChildCount() - 1) // its closing bracket
	startBefore, endBefore := last.StartByte(), last.EndByte()
	_, _, before := CcoreTestViewCounters()
	madeBefore, _ := CcoreTestViewHeaders(tree)
	out, edit := ccoreInsert(src, 3, ' ')
	tree.Edit(edit)
	_, _, after := CcoreTestViewCounters()
	if after["tree_edit_with_views"] != before["tree_edit_with_views"] || after["sparse_edits"] != before["sparse_edits"]+1 {
		t.Fatalf("conversions by reason: before %v, after %v; want one sparse edit and no conversion", before, after)
	}
	if made, isView := CcoreTestViewHeaders(tree); !isView || made != madeBefore {
		t.Fatalf("after the edit: view tree %t with %d headers, want a view tree with %d", isView, made, madeBefore)
	}
	if held != tree.RootNode().Child(0) {
		t.Errorf("the node held before the edit is not the first child after it")
	}
	if last.StartByte() != startBefore+1 || last.EndByte() != endBefore+1 {
		t.Errorf("a held node did not move with the edit: %d-%d, was %d-%d", last.StartByte(), last.EndByte(), startBefore, endBefore)
	}
	next, err := ccoreRouteParser(lang).ParseIncremental(out, tree)
	if err != nil || next == nil {
		t.Fatal(err)
	}
	defer next.Release()
	fresh, _ := ccoreRouteParser(lang).Parse(out)
	defer fresh.Release()
	if next.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
		t.Error("the reparse differs from a fresh parse")
	}
}

func TestCcoreViewsEditChangeFlagsMatchPinnedC(t *testing.T) {
	defer ccoreCertifyAll()()
	defer CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")

	cases := []struct {
		name          string
		source        string
		edit          gts.InputEdit
		numberIndex   int
		numberChanged bool
	}{
		{name: "empty edit at start", source: "[1]"},
		{
			name: "whitespace replacement before number", source: "[1, 2]",
			edit: gts.InputEdit{
				StartByte: 3, OldEndByte: 4, NewEndByte: 4,
				StartPoint: gts.Point{Column: 3}, OldEndPoint: gts.Point{Column: 4}, NewEndPoint: gts.Point{Column: 4},
			},
			numberIndex: 1, numberChanged: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree, err := ccoreRouteParser(lang).Parse([]byte(c.source))
			if err != nil || tree == nil || !CcoreTestFromCore(tree) {
				t.Fatalf("core parse: %v", err)
			}
			defer tree.Release()
			root := tree.RootNode()
			array := root.Child(0)
			number := array.NamedChild(c.numberIndex)
			if root.HasChanges() || array.HasChanges() || number.HasChanges() {
				t.Fatal("fresh nodes are marked changed")
			}
			numberRange := number.Range()

			tree.Edit(c.edit)

			if !root.HasChanges() || !array.HasChanges() || number.HasChanges() != c.numberChanged {
				t.Fatalf("changed flags for root, array and number are %t, %t, %t; want true, true, %t",
					root.HasChanges(), array.HasChanges(), number.HasChanges(), c.numberChanged)
			}
			if number.Range() != numberRange || root.Child(0).NamedChild(c.numberIndex) != number {
				t.Fatal("expected the same held number and range after the edit")
			}
		})
	}
}

func TestCcoreViewsShortcut(t *testing.T) {
	defer ccoreCertifyIncr()()
	defer CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")
	p := ccoreRouteParser(lang)
	src := []byte(`[123,456]`)
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer func() { tree.Release() }()
	shortcutReparses := func() int64 { _, _, c := CcoreTestViewCounters(); return c["shortcut_reparses"] }
	before := shortcutReparses()
	for i := 0; i < 8; i++ {
		old := tree
		held := old.RootNode().Child(0)
		beforeHeld := held.Range()
		beforeDigest := ccoreWalkDigest(old, lang)
		nextSrc, edit := ccoreReplace(src, 2, byte('2'+(i+1)%7))
		old.Edit(edit)
		oldDigest := ccoreWalkDigest(old, lang)
		if oldDigest != beforeDigest {
			t.Fatal("same-length edit changed old visible tree")
		}
		next, err := p.ParseIncremental(nextSrc, old)
		if err != nil || next == nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if shortcutReparses() != before+int64(i)+1 {
			t.Fatalf("step %d did not use shortcut", i)
		}
		fresh, err := ccoreRouteParser(lang).Parse(nextSrc)
		if err != nil || fresh == nil {
			t.Fatalf("fresh: %v", err)
		}
		if ccoreWalkDigest(next, lang) != ccoreWalkDigest(fresh, lang) {
			t.Fatalf("step %d differs from fresh", i)
		}
		if ccoreWalkDigest(old, lang) != oldDigest || held.Range() != beforeHeld {
			t.Fatalf("step %d changed old tree or held node", i)
		}
		seen := map[*gts.Node]bool{}
		var collect func(*gts.Node)
		collect = func(n *gts.Node) {
			seen[n] = true
			for j := 0; j < n.ChildCount(); j++ {
				collect(n.Child(j))
			}
		}
		collect(old.RootNode())
		var check func(*gts.Node)
		check = func(n *gts.Node) {
			if seen[n] {
				t.Fatal("new tree shares a node with old tree")
			}
			for j := 0; j < n.ChildCount(); j++ {
				check(n.Child(j))
			}
		}
		check(next.RootNode())
		fresh.Release()
		old.Release()
		tree, src = next, nextSrc
	}
	restore := CcoreTestViewsOn(true, true)
	defer restore()
	nextSrc, edit := ccoreReplace(src, 2, '9')
	tree.Edit(edit)
	count := shortcutReparses()
	_, normalBefore := CcoreTestIncr()
	next, err := p.ParseIncremental(nextSrc, tree)
	if err != nil || next == nil {
		t.Fatalf("shortcut off: %v", err)
	}
	defer next.Release()
	if shortcutReparses() != count {
		t.Fatal("shortcut ran while disabled")
	}
	if _, normalAfter := CcoreTestIncr(); normalAfter != normalBefore+1 {
		t.Fatal("disabled shortcut did not run the normal incremental route")
	}
	fresh, err := ccoreRouteParser(lang).Parse(nextSrc)
	if err != nil || fresh == nil {
		t.Fatalf("fresh with shortcut off: %v", err)
	}
	defer fresh.Release()
	if ccoreWalkDigest(next, lang) != ccoreWalkDigest(fresh, lang) {
		t.Fatal("normal incremental result differs from fresh")
	}
}

// TestCcoreViewsDeepTree checks that 30,000 nested brackets parse, walk and convert with views on
// (the eager conversion declines a tree deeper than CcoreTestMaxDepth).
func TestCcoreViewsDeepTree(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	const depth = 30000
	src := []byte(strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth) + "\n")
	defer CcoreTestViewsOn(true)()
	CcoreTestReset()
	tree, ok := CcoreTestFullParse(ccoreRouteParser(lang), src)
	if !ok || tree == nil {
		decl, _ := CcoreTestCounters()
		t.Fatalf("a %d-deep tree was declined: %v", depth, decl)
	}
	defer tree.Release()
	walk := func(root *gts.Node) int {
		n, levels := root, 0
		for n != nil {
			levels++
			var next *gts.Node
			for i := 0; i < n.ChildCount(); i++ {
				if c := n.Child(i); c.ChildCount() > 0 {
					next = c
					break
				}
			}
			n = next
		}
		return levels
	}
	levels := walk(tree.RootNode())
	if levels < depth {
		t.Fatalf("walked %d levels, want at least %d", levels, depth)
	}
	if sexpr := tree.RootNode().SExpr(lang); len(sexpr) == 0 {
		t.Fatal("empty SExpr on deep tree")
	}
	cp := tree.Copy()
	if cp == nil || cp.RootNode() == nil {
		t.Fatal("Copy returned no tree")
	}
	if !gradTreeTraversalMatches(cp, tree) {
		t.Errorf("the copied tree's traversal does not match the original (%d levels)", gradDeepWalkLevels(cp.RootNode()))
	}
	if again := walk(cp.RootNode()); again != levels {
		t.Errorf("after Copy the walk has %d levels, was %d", again, levels)
	}
	cp.Edit(gts.InputEdit{
		StartByte: 0, OldEndByte: 0, NewEndByte: 1,
		StartPoint: gts.Point{}, OldEndPoint: gts.Point{}, NewEndPoint: gts.Point{Column: 1},
	})
	if cp.RootNode().EndByte() != tree.RootNode().EndByte()+1 {
		t.Errorf("deep tree edit did not shift root end byte")
	}
	cp.Release()
}

// TestCcoreViewsRootEditWalksNothing: Tree.Edit on a routed tree with only the root view neither
// walks the tree nor synchronises the flags of its nodes (the control: an eager tree does).
// TestCcoreViewsOtherEntryPoints: Node.Edit on a view, adoption of a view into a hand-built
// tree, and a root with an offset each convert the view tree in place (counted by reason)
// and then answer as the eager tree answers.
func TestCcoreViewsOtherEntryPoints(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(40)
	parse := func() (*gts.Tree, *gts.Tree) {
		restore := CcoreTestViewsOn(true)
		tree, err := ccoreRouteParser(lang).Parse(src)
		restore()
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		eager := CcoreTestEager(tree)
		if eager == nil {
			t.Fatal("no eager conversion")
		}
		return tree, eager
	}
	count := func(reason string) int64 { _, _, c := CcoreTestViewCounters(); return c[reason] }
	t.Run("Node.Edit", func(t *testing.T) {
		tree, eager := parse()
		defer tree.Release()
		defer eager.Release()
		before := count("node_edit")
		_, edit := ccoreInsert(src, 3, ' ')
		tree.RootNode().Child(0).Edit(edit)
		eager.RootNode().Child(0).Edit(edit)
		if count("node_edit") != before+1 {
			t.Fatalf("conversions by reason: node_edit %d, want %d", count("node_edit"), before+1)
		}
		o := &ccoreOracle{t: t, lang: lang, src: src, name: "node-edit"}
		o.compare(tree.RootNode().Child(0), eager.RootNode().Child(0))
		if o.diffs != 0 {
			t.Errorf("%d differences after Node.Edit", o.diffs)
		}
	})
	t.Run("offset root", func(t *testing.T) {
		tree, eager := parse()
		defer tree.Release()
		defer eager.Release()
		off := gts.Point{Row: 3, Column: 2}
		before := count("offset_root")
		v, e := tree.RootNodeWithOffset(5, off), eager.RootNodeWithOffset(5, off)
		if count("offset_root") != before+1 {
			t.Fatalf("offset conversion count %d, want %d", count("offset_root"), before+1)
		}
		if _, ok := CcoreTestViewHeaders(tree); !ok {
			t.Fatal("offset converted the original view tree")
		}
		o := &ccoreOracle{t: t, lang: lang, src: src, name: "offset-root"}
		if v.StartByte() != e.StartByte() || v.EndByte() != e.EndByte() || v.StartPoint() != e.StartPoint() || v.SExpr(lang) != e.SExpr(lang) {
			t.Errorf("root with offset: view %d-%d %v, eager %d-%d %v", v.StartByte(), v.EndByte(), v.StartPoint(), e.StartByte(), e.EndByte(), e.StartPoint())
		}
		_ = o
		if tree.RootNode().StartByte() != eager.RootNode().StartByte() {
			t.Errorf("the offset moved the original root")
		}
	})
}

// TestCcoreViewsNamedChildFirstOnHurl: NamedChild is the first descent into a tree whose sample
// has an anonymous visible node that holds named children. The public tree selects the named
// nodes among the visible children in sequence: one past the count is nil, and every node found
// is a child of the node it was asked from, with that node as its parent.
func TestCcoreViewsNamedChildFirstOnHurl(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "hurl")
	src := ccoreOracleSamples(t)["hurl"]
	if src == nil {
		t.Skip("no hurl sample")
	}
	restore := CcoreTestViewsOn(true)
	tree, err := ccoreRouteParser(lang).Parse(src)
	restore()
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if _, ok := CcoreTestViewHeaders(tree); !ok {
		t.Fatal("not a view tree")
	}
	eager := CcoreTestEager(tree)
	defer eager.Release()
	type pair struct{ v, e *gts.Node }
	stack := []pair{{tree.RootNode(), eager.RootNode()}}
	pastEnd, checked := 0, 0
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		count := cur.v.NamedChildCount()
		for i := 0; i <= count; i++ {
			vn, en := cur.v.NamedChild(i), cur.e.NamedChild(i)
			checked++
			if ccoreOracleTriple(vn, lang) != ccoreOracleTriple(en, lang) {
				t.Fatalf("NamedChild(%d) of %s: view %s, eager %s", i, ccoreOracleTriple(cur.v, lang), ccoreOracleTriple(vn, lang), ccoreOracleTriple(en, lang))
			}
			if i == count {
				pastEnd++
			}
			if vn == nil {
				continue
			}
			if vn.Parent() != cur.v {
				t.Fatalf("NamedChild(%d) of %s has another parent", i, ccoreOracleTriple(cur.v, lang))
			}
			stack = append(stack, pair{vn, en})
		}
	}
	// after the named walk, an ordinary descent gives the same pointers with the same parents
	for _, k := range tree.RootNode().Children() {
		if k.Parent() != tree.RootNode() {
			t.Fatal("a child made by the named walk reports another parent")
		}
	}
	t.Logf("hurl: %d NamedChild calls, %d of them one past the count", checked, pastEnd)
}

// A cancellation flag set before a short parse, and a tiny memory budget, stop a routed parse
// with views on as they do with the eager conversion: the last poll runs before the tree is
// published, with the view arena charged.
func TestCcoreViewsShortParseHonoursCancellationAndBudget(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	{
		if !CcoreTestViewsEnabled() {
			t.Fatal("the unified views implementation is not enabled")
		}
		restore := CcoreTestViewsOn(true)
		for _, c := range []struct {
			name string
			stop gts.ParseStopReason
		}{{"cancelled", gts.ParseStopCancelled}, {"budget", gts.ParseStopMemoryBudget}} {
			p := ccoreRouteParser(lang)
			if c.name == "cancelled" {
				flag := uint32(1)
				p.SetCancellationFlag(&flag)
			} else {
				p.SetMemoryBudgetBytes(1)
			}
			CcoreTestReset()
			tree, _ := p.Parse([]byte("1"))
			decl, served := CcoreTestCounters()
			if served != 1 || len(decl) != 0 || tree == nil || tree.ParseStopReason() != c.stop || !CcoreTestFromCore(tree) {
				t.Errorf("%s: core served %d, declines %v, tree %v (want core-served %q)", c.name, served, decl, tree, c.stop)
			}
			if tree != nil {
				if root := tree.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
					t.Errorf("%s: want empty ERROR root", c.name)
				}
				tree.Release()
			}
		}
		restore()
	}
}

// TestCcoreViewsConcurrentFirstTouch: readers start together on a view tree that nobody has read,
// and make the same nodes by different routes (Child, NamedChild, field lookup, a position lookup
// then Parent, siblings, a cursor, Copy). Every path gives one pointer in all goroutines, with the
// right parent, and the values equal the eager conversion. Run it under the race detector.
func TestCcoreViewsConcurrentFirstTouch(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	for _, name := range []string{"json", "python"} {
		src := samples[name]
		entry := grammars.DetectLanguageByName(name)
		if src == nil || entry == nil || entry.Language() == nil {
			t.Fatalf("%s: no sample or grammar", name)
		}
		lang := entry.Language()
		restore := CcoreTestViewsOn(true)
		tree, err := ccoreRouteParser(lang).Parse(src)
		restore()
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		if made, ok := CcoreTestViewHeaders(tree); !ok || made != 1 {
			t.Fatalf("%s: setup: %d headers, view tree %t; want an untouched view tree", name, made, ok)
		}
		eager := CcoreTestEager(tree)
		const readers = 8
		seen := make([]map[string]*gts.Node, readers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < readers; g++ {
			seen[g] = map[string]*gts.Node{}
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				<-start
				var visit func(n *gts.Node, path string, depth int)
				visit = func(n *gts.Node, path string, depth int) {
					seen[g][path] = n
					if depth >= 6 {
						return
					}
					count := n.ChildCount()
					idxs := make([]int, count)
					for i := range idxs {
						idxs[i] = i
					}
					switch g % 4 { // the first touch differs between goroutines
					case 1:
						for i, j := 0, len(idxs)-1; i < j; i, j = i+1, j-1 {
							idxs[i], idxs[j] = idxs[j], idxs[i]
						}
					case 2:
						for f := 1; f < len(lang.FieldNames); f++ {
							n.ChildByFieldName(lang.FieldNames[f], lang)
						}
						for j := 0; j <= n.NamedChildCount(); j++ {
							n.NamedChild(j)
						}
					case 3:
						for j := n.NamedChildCount(); j >= 0; j-- {
							n.NamedChild(j)
						}
					}
					for _, i := range idxs {
						if i >= 24 {
							continue
						}
						c := n.Child(i)
						if c == nil {
							continue
						}
						if g%2 == 0 {
							_ = c.NextSibling()
							_ = c.PrevSibling()
						}
						visit(c, fmt.Sprintf("%s/%d", path, i), depth+1)
					}
				}
				switch g {
				case 6: // a position lookup, then the parent chain
					for at := 0; at < len(src); at += max(1, len(src)/40) {
						for n := tree.RootNode().DescendantForByteRange(uint32(at), uint32(at+1)); n != nil; n = n.Parent() {
						}
					}
				case 7: // a copy has its own headers
					cp := tree.Copy()
					_ = cp.RootNode().SExpr(lang)
					cp.Release()
				}
				c := gts.NewTreeCursorFromTree(tree)
				if g%3 == 0 {
					for steps := 0; steps < 2000; steps++ {
						c.CurrentNode()
						if !c.GotoFirstChild() && !c.GotoNextSibling() {
							if !c.GotoParent() {
								break
							}
						}
					}
				}
				visit(tree.RootNode(), "", 0)
			}(g)
		}
		close(start)
		wg.Wait()
		// one pointer per path in every goroutine, the right parent, the values of the eager tree
		var check func(v, e *gts.Node, path string, depth int)
		check = func(v, e *gts.Node, path string, depth int) {
			for g := 0; g < readers; g++ {
				if got, ok := seen[g][path]; !ok || got != v {
					t.Fatalf("%s %q: goroutine %d missed the path or holds another pointer", name, path, g)
				}
			}
			if ccoreOracleTriple(v, lang) != ccoreOracleTriple(e, lang) {
				t.Fatalf("%s %q: view %s, eager %s", name, path, ccoreOracleTriple(v, lang), ccoreOracleTriple(e, lang))
			}
			if depth >= 6 {
				return
			}
			for i := 0; i < v.ChildCount() && i < 24; i++ {
				vc := v.Child(i)
				if vc == nil || vc.Parent() != v {
					t.Fatalf("%s %q: child %d has the wrong parent", name, path, i)
				}
				check(vc, e.Child(i), fmt.Sprintf("%s/%d", path, i), depth+1)
			}
		}
		check(tree.RootNode(), eager.RootNode(), "", 0)
		eager.Release()
		tree.Release()
	}
}

// Overlay activation via Node.Edit is counted once on the transition; repeated
// Node.Edit calls stay on the active overlay without recounting.
func TestCcoreViewsConversionIsCountedWhoeverAsks(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	tree, err := ccoreRouteParser(lang).Parse(ccoreJSONSource(20))
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	child := tree.RootNode().Child(0)
	_, _, before := CcoreTestViewCounters()
	edit := gts.InputEdit{StartByte: 0, OldEndByte: 0, NewEndByte: 1, NewEndPoint: gts.Point{Column: 1}}
	child.Edit(edit)
	_, _, after := CcoreTestViewCounters()
	if after["node_edit"] != before["node_edit"]+1 {
		t.Fatalf("conversions by reason: before %v, after %v; want node_edit +1", before, after)
	}
	if !CcoreTestOwnerOverlayActive(tree) {
		t.Fatal("Node.Edit did not activate edit overlay on the owner")
	}
	child.Edit(edit) // already on overlay: nothing more is counted
	if _, _, again := CcoreTestViewCounters(); again["node_edit"] != after["node_edit"] {
		t.Fatalf("a second call counted another node_edit transition: %v", again)
	}
}

// A root-only edit uses the core and returns before the public edit walk.
// A synthetic snapshot tree is the control for the root's dirty flag.
func TestCcoreViewsRootEditWalksNothing(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(200)
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil || !CcoreTestFromCore(tree) {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	control := CcoreTestEager(tree)
	if control == nil {
		t.Fatal("snapshot control unavailable")
	}
	defer control.Release()
	_, edit := ccoreInsert(src, 3, ' ')
	_, _, before := CcoreTestViewCounters()
	tree.Edit(edit)
	_, _, after := CcoreTestViewCounters()
	if after["root_only_edits"] != before["root_only_edits"]+1 {
		t.Errorf("root-only edit was not taken: before %v after %v", before, after)
	}
	if made, ok := CcoreTestViewHeaders(tree); !ok || made != 1 {
		t.Errorf("unified tree: %d headers after edit, live core %t", made, ok)
	}
	if !tree.RootNode().HasChanges() {
		t.Errorf("unified tree: root does not report the edit")
	}
	control.Edit(edit)
	if _, _, afterCtrl := CcoreTestViewCounters(); afterCtrl["root_only_edits"] != after["root_only_edits"] {
		t.Errorf("synthetic control took the root-only core path")
	}
	if !control.RootNode().HasChanges() {
		t.Errorf("synthetic control: root does not report the edit")
	}
}

func TestCcoreViewsRefusedEditForcesFresh(t *testing.T) {
	defer ccoreCertifyIncr()()
	defer CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(200)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	if _, ok := CcoreTestViewHeaders(tree); !ok {
		t.Fatal("parse did not return views")
	}
	pages := CcoreTestEditBudget(tree, 1)
	CcoreTestEditBudget(tree, int64(pages)+1)
	next, edit := ccoreInsert(src, 3, ' ')
	tree.Edit(edit)
	if _, _, broken := CcoreTestLink(tree); !broken {
		t.Fatal("refused edit did not break the core link")
	}
	CcoreTestReset()
	result, err := p.ParseIncremental(next, tree)
	if err != nil || result == nil {
		t.Fatalf("reparse: %v", err)
	}
	defer result.Release()
	fallback, incremental := CcoreTestIncr()
	if incremental != 0 || fallback["edits_not_carried"] != 1 {
		t.Fatalf("incremental %d fallbacks %v", incremental, fallback)
	}
	fresh, err := ccoreRouteParser(lang).Parse(next)
	if err != nil || fresh == nil {
		t.Fatalf("fresh: %v", err)
	}
	defer fresh.Release()
	if result.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
		t.Fatal("reparse differs from fresh")
	}
}

func TestCcoreViewsPublishedRuntime(t *testing.T) {
	defer ccoreCertifyAll()()
	defer CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")
	tree, err := ccoreRouteParser(lang).Parse([]byte(`{"x":1}`))
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	if n, ok := CcoreTestViewHeaders(tree); !ok || n != 1 {
		t.Fatalf("view headers: %d, %v", n, ok)
	}
	rt := tree.ParseRuntime()
	if rt.NodesAllocated != 1 || rt.ArenaBytesAllocated <= 0 {
		t.Fatalf("publication runtime: nodes=%d arena=%d", rt.NodesAllocated, rt.ArenaBytesAllocated)
	}
}

type gradPanicScanner struct {
	inner gts.ExternalScanner
	calls *atomic.Int32
}

type gradPanicPayload struct{ inner any }

func (s gradPanicScanner) Create() any   { return &gradPanicPayload{inner: s.inner.Create()} }
func (s gradPanicScanner) Destroy(p any) { s.inner.Destroy(p.(*gradPanicPayload).inner) }
func (s gradPanicScanner) Serialize(p any, b []byte) int {
	return s.inner.Serialize(p.(*gradPanicPayload).inner, b)
}
func (s gradPanicScanner) Deserialize(p any, b []byte) {
	s.inner.Deserialize(p.(*gradPanicPayload).inner, b)
}
func (s gradPanicScanner) Scan(any, *gts.ExternalLexer, []bool) bool {
	s.calls.Add(1)
	panic("graduation gate: scanner failure")
}

func gradSafetySource(t *testing.T, name string, target int) []byte {
	t.Helper()
	var sample []byte
	for _, e := range gradManifest(t) {
		if e.Language == name && e.Role == "sample" && e.Path != "" {
			b, err := os.ReadFile(repoPath("internal", "benchfixtures", e.Path))
			if err != nil {
				t.Fatal(err)
			}
			sample = b
			break
		}
	}
	if sample == nil {
		sample = []byte(grammars.ParseSmokeSample(name))
	}
	var out []byte
	for len(out) < target {
		out = append(out, sample...)
		if len(out) == 0 {
			break
		}
		if out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
	}
	return out
}

type gradManifestEntry struct {
	Language, Role string
	Path           string
}

func gradManifest(t *testing.T) []gradManifestEntry {
	t.Helper()
	raw, err := os.ReadFile(repoPath("internal", "benchfixtures", "real_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Entries []struct {
			Language string `json:"language"`
			Role     string `json:"role"`
			Path     string `json:"committed_path"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var out []gradManifestEntry
	for _, e := range m.Entries {
		out = append(out, gradManifestEntry{e.Language, e.Role, e.Path})
	}
	return out
}

type gradSafetyEdit struct {
	kind     string
	at       int
	old, new byte
}

// gradSafetyEdits reads the C-prepared edits and checks their format and inputs.
func gradSafetyEdits(t *testing.T, small, source []byte) (gradSafetyEdit, string, []gradSafetyEdit, string) {
	t.Helper()
	path := os.Getenv("GRAD_EDITS_FILE")
	if path == "" {
		return gradSafetyEdit{}, "no C-prepared edits", nil, "no C-prepared edits"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("item 8 edit file: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) < 3 || lines[0] != "v1" {
		t.Fatal("item 8 edit file: expected v1 header, small edit and store edits")
	}
	var smallEdit gradSafetyEdit
	var store []gradSafetyEdit
	smallReason, storeReason := "", ""
	current := append([]byte(nil), source...)
	for i, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) == 2 && ((i == 0 && fields[0] == "small-na") || (i == 1 && fields[0] == "store-na" && len(lines) == 3)) {
			if i == 0 {
				smallReason = fields[1]
			} else {
				storeReason = fields[1]
			}
			continue
		}
		if len(fields) != 4 || (i == 0 && fields[0] != "small" && fields[0] != "small-source") || (i > 0 && fields[0] != "same") {
			t.Fatalf("item 8 edit file line %d: invalid record %q", i+2, line)
		}
		at, e1 := strconv.Atoi(fields[1])
		old, e2 := strconv.ParseUint(fields[2], 10, 8)
		newByte, e3 := strconv.ParseUint(fields[3], 10, 8)
		if e1 != nil || e2 != nil || e3 != nil {
			t.Fatalf("item 8 edit file line %d: invalid number", i+2)
		}
		e := gradSafetyEdit{fields[0], at, byte(old), byte(newByte)}
		input := current
		if i == 0 && e.kind == "small" {
			input = small
		}
		if at < 0 || at >= len(input) || input[at] != e.old || (i == 0 && (e.old != '\n' || e.new != ' ')) || (i > 0 && e.old == e.new) {
			t.Fatalf("item 8 edit file line %d: edit does not match source", i+2)
		}
		if i == 0 {
			smallEdit = e
		} else {
			store = append(store, e)
			current[at] = e.new
		}
	}
	if storeReason == "" && len(store) != 300 {
		t.Fatalf("item 8 edit file: got %d store edits, want 300", len(store))
	}
	return smallEdit, smallReason, store, storeReason
}

func TestGraduationSafetyEditFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edits")
	var b strings.Builder
	b.WriteString("v1\nsmall 1 10 32\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&b, "same 0 %d %d\n", '0'+i%10, '0'+(i+1)%10)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAD_EDITS_FILE", path)
	small, smallReason, store, storeReason := gradSafetyEdits(t, []byte("x\n"), []byte("0"))
	if small.at != 1 || smallReason != "" || len(store) != 300 || storeReason != "" {
		t.Fatalf("small=%+v smallReason=%q store=%d storeReason=%q", small, smallReason, len(store), storeReason)
	}
	prepared := strings.Replace(b.String(), "small 1 ", "small-source 1 ", 1)
	if err := os.WriteFile(path, []byte(prepared), 0600); err != nil {
		t.Fatal(err)
	}
	small, smallReason, store, storeReason = gradSafetyEdits(t, nil, []byte("0\n"))
	if small.kind != "small-source" || small.at != 1 || smallReason != "" || len(store) != 300 || storeReason != "" {
		t.Fatalf("small=%+v smallReason=%q store=%d storeReason=%q", small, smallReason, len(store), storeReason)
	}
	if err := os.WriteFile(path, []byte("v1\nsmall-na no-edit\nstore-na no-source\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, smallReason, store, storeReason = gradSafetyEdits(t, nil, nil)
	if smallReason != "no-edit" || storeReason != "no-source" || len(store) != 0 {
		t.Fatalf("small=%q store=%q edits=%d", smallReason, storeReason, len(store))
	}
}

func gradSafetyStatus(failed, na int) string {
	if failed > 0 {
		return "fail"
	}
	if na > 0 {
		return "na"
	}
	return "pass"
}

// gradSafetyNeedsScannerFallback reports whether scanner-panics should retry
// with testdata/graduation_scanner_inputs/<language>. It triggers whenever
// either route never reached the external scanner on the default sample
// (Racket misses on both; Doxygen misses in the present engine on its C++
// fixture; Move has no block comment in its default sample so the core parses
// it cleanly without scanning). Fallback only runs when a checked-in scanner
// fixture exists for the language, so a core bug on any other grammar still
// reports na.
func gradSafetyNeedsScannerFallback(routeCalls, presentCalls int32) bool {
	return routeCalls == 0 || presentCalls == 0
}

func TestGraduationSafetyNeedsScannerFallback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		routeCalls   int32
		presentCalls int32
		want         bool
	}{
		{"neither path reached scanner", 0, 0, true},
		{"core reached scanner during recovery, present did not", 1, 0, true},
		{"present reached scanner, core did not", 0, 1, true},
		{"both paths reached scanner", 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradSafetyNeedsScannerFallback(tc.routeCalls, tc.presentCalls); got != tc.want {
				t.Fatalf("gradSafetyNeedsScannerFallback(%d, %d) = %v, want %v", tc.routeCalls, tc.presentCalls, got, tc.want)
			}
		})
	}
}

// gradSafetyStopOK reports whether a stop-control check in TestGraduationSafety
// passed. The core serves stops directly (served > 0, no declines) with the
// matching stop reason. Under memory-budget, a core that fits within the 1 MiB
// budget may finish cleanly ("accepted", core_served > 0, no declines) whether
// the present engine hit "memory_budget" or also accepted, provided a strict
// 1-byte budget still stops with ParseStopMemoryBudget on the core. The inverse
// (core hitting "memory_budget" while the present engine accepts) fails.
func gradSafetyStopOK(check, _ string, got, want string, served int64, decl map[string]int64, strictBudgetStopped bool) bool {
	if got == want && served > 0 && len(decl) == 0 {
		if check == "memory-budget" && got == string(gts.ParseStopAccepted) {
			return strictBudgetStopped
		}
		return true
	}
	return check == "memory-budget" &&
		got == string(gts.ParseStopAccepted) &&
		(want == string(gts.ParseStopMemoryBudget) || want == string(gts.ParseStopAccepted)) &&
		served > 0 &&
		len(decl) == 0 &&
		strictBudgetStopped
}

func TestGraduationSafetyStopOK(t *testing.T) {
	accepted := string(gts.ParseStopAccepted)
	memBudget := string(gts.ParseStopMemoryBudget)
	cancelled := string(gts.ParseStopCancelled)
	timeout := string(gts.ParseStopTimeout)
	for _, tc := range []struct {
		name                string
		check, declKey      string
		got, want           string
		served              int64
		decl                map[string]int64
		strictBudgetStopped bool
		wantOK              bool
	}{
		{
			name:    "memory-budget both hit budget on core",
			check:   "memory-budget",
			declKey: "stop_memory_budget",
			got:     memBudget,
			want:    memBudget,
			served:  1,
			decl:    map[string]int64{},
			wantOK:  true,
		},
		{
			name:    "memory-budget declined to legacy fails",
			check:   "memory-budget",
			declKey: "stop_memory_budget",
			got:     memBudget,
			want:    memBudget,
			served:  0,
			decl:    map[string]int64{"stop_memory_budget": 1},
			wantOK:  false,
		},
		{
			name:                "memory-budget core accepts where default hits budget",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              true,
		},
		{
			name:                "memory-budget both accept with strict budget proof passes",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                accepted,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              true,
		},
		{
			name:                "memory-budget core accepts without strict budget proof fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: false,
			wantOK:              false,
		},
		{
			name:                "memory-budget core hits budget where default accepts fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 memBudget,
			want:                accepted,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "memory-budget accepted without core service fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              0,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "memory-budget accepted with unexpected decline fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              1,
			decl:                map[string]int64{"core_stop": 1},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "memory-budget negative check corrupted expectation fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget + "!",
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "cancel-before core accepts while default cancelled fails",
			check:               "cancel-before",
			declKey:             "stop_cancelled",
			got:                 accepted,
			want:                cancelled,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "deadline-1us core accepts while default timed out fails",
			check:               "deadline-1us",
			declKey:             "stop_deadline",
			got:                 accepted,
			want:                timeout,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:    "cancel-before matching stop on core passes",
			check:   "cancel-before",
			declKey: "stop_cancelled",
			got:     cancelled,
			want:    cancelled,
			served:  1,
			decl:    map[string]int64{},
			wantOK:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradSafetyStopOK(tc.check, tc.declKey, tc.got, tc.want, tc.served, tc.decl, tc.strictBudgetStopped); got != tc.wantOK {
				t.Fatalf("gradSafetyStopOK(%q, %q, got=%q, want=%q, served=%d, decl=%v, strict=%t) = %t, want %t",
					tc.check, tc.declKey, tc.got, tc.want, tc.served, tc.decl, tc.strictBudgetStopped, got, tc.wantOK)
			}
		})
	}
}

func TestGraduationSafetyStatus(t *testing.T) {
	fmt.Printf("GRADRUN test=%s census=%t views=%t\n", t.Name(), os.Getenv("GRAD_CENSUS") == "1", CcoreTestViewsEnabled())
	for _, tc := range []struct {
		name       string
		failed, na int
		want       string
	}{
		{"all checks pass or do not apply", 0, 0, "pass"},
		{"an applicable check could not run", 0, 1, "na"},
		{"a check fails", 1, 0, "fail"},
		{"failure takes precedence", 1, 1, "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradSafetyStatus(tc.failed, tc.na); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGraduationSafety(t *testing.T) {
	name := os.Getenv("GRAD_LANG")
	if name == "" {
		t.Skip("set GRAD_LANG")
	}
	census := os.Getenv("GRAD_CENSUS") == "1"
	if census {
		switch v := os.Getenv("CCORE_VIEWS"); v {
		case "":
		case "1":
			defer CcoreTestViewsOn(true)()
		case "0":
			t.Fatal("unsupported CCORE_VIEWS=0: views are unified and cannot be disabled")
		default:
			t.Fatalf("invalid CCORE_VIEWS=%q: want default or 1", v)
		}
		defer ccoreCertifyIncr()()
	} else if _, set := os.LookupEnv("CCORE_VIEWS"); set {
		t.Fatal("CCORE_VIEWS is for --report --census; the gate measures the default views switch")
	}
	views := CcoreTestViewsEnabled()
	fmt.Printf("GRADRUN test=%s census=%t views=%t\n", t.Name(), census, views)
	lang := ccoreRouteLang(t, name)
	route := func(l *gts.Language) *gts.Parser {
		if census {
			return ccoreRouteParser(l)
		}
		return gts.NewParser(l)
	}
	small := gradSafetySource(t, name, 1)
	big := gradSafetySource(t, name, 1<<20)
	var preparedSource []byte
	if path := os.Getenv("GRAD_SOURCE_FILE"); path != "" {
		var err error
		preparedSource, err = os.ReadFile(path)
		if err != nil {
			t.Fatalf("item 8 source file: %v", err)
		}
		if len(preparedSource) > 0 {
			big = big[:0]
			for len(big) < 1<<20 {
				big = append(big, preparedSource...)
				if big[len(big)-1] != '\n' {
					big = append(big, '\n')
				}
			}
		}
	}
	smallEdit, smallReason, storeEdits, storeReason := gradSafetyEdits(t, small, preparedSource)
	ownershipInput := small
	if smallEdit.kind == "small-source" {
		ownershipInput = preparedSource
	}
	failed, na, notApplicable, ran := 0, 0, 0, 0
	first := ""
	report := func(check, status, detail string) {
		fmt.Printf("GRADSAFE lang=%s check=%s status=%s %s\n", name, check, status, detail)
		switch status {
		case "ok":
			ran++
		case "na":
			na++
			if first == "" {
				first = check + ": " + detail
			}
		case "not-applicable":
			notApplicable++
		default:
			ran++
			failed++
			if first == "" {
				first = check + ": " + detail
			}
		}
	}
	if !census {
		CcoreTestReset()
		probe, err := route(lang).Parse(small)
		_, served := CcoreTestCounters()
		if probe != nil {
			probe.Release()
		}
		if err != nil || probe == nil || served == 0 {
			for _, check := range []string{"cancel-before", "deadline-1us", "memory-budget", "core-stop", "core-panic", "scanner-panics", "release-orders", "readers", "store-bound"} {
				report(check, "na", "default parser did not serve the sample through the core")
			}
			build := "plain"
			if raceEnabled {
				build = "race"
			}
			fmt.Printf("GRADRESULT item=8 status=na views=%t build=%s source=unavailable bytes=0 checks_run=%d checks_failed=%d checks_na=%d checks_not_applicable=%d first=%q\n", views, build, ran, failed, na, notApplicable, first)
			return
		}
	}
	stopOf := func(p *gts.Parser, src []byte) string {
		tr, err := p.Parse(src)
		if err != nil || tr == nil {
			return "err"
		}
		defer tr.Release()
		return string(tr.ParseRuntime().StopReason)
	}

	var flag uint32 = 1
	for _, c := range []struct {
		name, decl, want string
		set              func(*gts.Parser)
		src              []byte
	}{
		{"cancel-before", "stop_cancelled", string(gts.ParseStopCancelled), func(p *gts.Parser) { p.SetCancellationFlag(&flag) }, small},
		{"deadline-1us", "stop_deadline", string(gts.ParseStopTimeout), func(p *gts.Parser) { p.SetTimeoutMicros(1) }, big},
		{"memory-budget", "stop_memory_budget", string(gts.ParseStopMemoryBudget), func(p *gts.Parser) { p.SetMemoryBudgetBytes(1 << 20) }, big},
	} {
		rp := route(lang)
		c.set(rp)
		CcoreTestReset()
		got := stopOf(rp, c.src)
		decl, served := CcoreTestCounters()
		strictBudgetStopped := false
		strictDetail := ""
		if c.name == "memory-budget" && got == string(gts.ParseStopAccepted) &&
			served > 0 && len(decl) == 0 {
			sp := route(lang)
			sp.SetMemoryBudgetBytes(1)
			CcoreTestReset()
			sgot := stopOf(sp, c.src)
			sdecl, sserved := CcoreTestCounters()
			strictBudgetStopped = sgot == string(gts.ParseStopMemoryBudget) && sserved > 0 && len(sdecl) == 0
			strictDetail = fmt.Sprintf(" strict_1B_route=%q strict_served=%d strict_declines=%v", sgot, sserved, sdecl)
		}
		decision := gradStopDecisionInput{
			check: c.name, baseWant: c.want, got: got, served: served, decl: decl,
			strictBudgetStopped: strictBudgetStopped, negative: os.Getenv("GRAD_NEGATIVE") == "8",
		}
		detail := fmt.Sprintf("route=%q want=%q core_served=%d declines=%v", got, decision.evaluatedWant(), served, decl) + strictDetail
		if decision.ok() {
			report(c.name, "ok", detail)
		} else {
			report(c.name, "fail", detail)
		}
	}

	// A stopped or panicking core returns an error and records the decline.
	{
		for _, tc := range []struct {
			name, decline string
			panic         bool
		}{{"core-stop", "core_stop", false}, {"core-panic", "panic", true}} {
			CcoreTestReset()
			restore := CcoreTestStopAfter(1, tc.panic)
			got, err := route(lang).Parse(small)
			restore()
			decl, served := CcoreTestCounters()
			if got != nil {
				got.Release()
			}
			detail := fmt.Sprintf("input=%s served=%d decline_%s=%d error=%v", name, served, tc.decline, decl[tc.decline], err)
			if err != nil && got == nil && served == 0 && decl[tc.decline] > 0 {
				report(tc.name, "ok", detail)
			} else {
				report(tc.name, "fail", detail)
			}
		}
	}
	// A scanner that panics is reached by the core, recovered, and reported as an error.
	if lang.ExternalScanner == nil {
		report("scanner-panics", "not-applicable", "the grammar has no external scanner")
	} else {
		restoreCertificate := func() {}
		if !census {
			restoreCertificate = ccoreCertifyIncr()
		}
		outcome := func(input []byte) (result string, calls int32, declines map[string]int64) {
			l := ccoreCopyLanguage(lang)
			var n atomic.Int32
			l.ExternalScanner = ccoreWrapped(lang, func(inner gts.ExternalScanner) gts.ExternalScanner {
				return gradPanicScanner{inner: inner, calls: &n}
			})
			p := gts.NewParser(l)
			CcoreTestReset()
			func() {
				defer func() {
					if recover() != nil {
						result = "panic"
					}
				}()
				tr, err := p.Parse(input)
				if err != nil {
					result = "error"
					return
				}
				if tr == nil {
					result = "nil"
					return
				}
				tr.Release()
				result = "tree"
			}()
			declines, _ = CcoreTestCounters()
			return result, n.Load(), declines
		}
		inputName := name
		routed, routeCalls, declines := outcome(small)
		if routeCalls == 0 {
			scanPath := repoPath("testdata", "graduation_scanner_inputs", name)
			if extra, err := os.ReadFile(scanPath); err == nil {
				inputName = scanPath
				routed, routeCalls, declines = outcome(extra)
			} else if !os.IsNotExist(err) {
				t.Fatalf("scanner input %s: %v", scanPath, err)
			}
		}
		restoreCertificate()
		detail := fmt.Sprintf("input=%s route=%s route_scans=%d declines=%v", inputName, routed, routeCalls, declines)
		switch {
		case routeCalls == 0 || declines["panic"] == 0:
			report("scanner-panics", "na", "scanner panic was not observed as a core decline: "+detail)
		case routed == "error":
			report("scanner-panics", "ok", detail)
		default:
			report("scanner-panics", "fail", detail)
		}
	}
	// Every order of copy, edit, reparse and release.
	var next []byte
	var edit gts.InputEdit
	if smallReason != "" {
		report("release-orders", "na", smallReason)
	} else {
		next, edit = ccoreInsert(ownershipInput, smallEdit.at, smallEdit.new)
		CcoreTestReset()
		ft, _ := route(lang).Parse(next)
		wantNext := ccoreSExpr(ft, lang)
		ft.Release()
		n, reparses, copies, bad := 0, 0, 0, ""
		var rec func(a []string, k int)
		rec = func(a []string, k int) {
			if bad != "" {
				return
			}
			if k < len(a) {
				for i := k; i < len(a); i++ {
					a[k], a[i] = a[i], a[k]
					rec(a, k+1)
					a[k], a[i] = a[i], a[k]
				}
				return
			}
			n++
			p := route(lang)
			tree, err := p.Parse(ownershipInput)
			if err != nil {
				bad = err.Error()
				return
			}
			var cp, re *gts.Tree
			edited, released := false, false
			for _, s := range a {
				switch s {
				case "copy":
					if !released {
						cp = tree.Copy()
					}
				case "edit":
					if !released {
						tree.Edit(edit)
						edited = true
					}
				case "reparse":
					if edited && !released {
						if re, err = p.ParseIncremental(next, tree); err != nil {
							bad = err.Error()
							return
						}
					}
				case "release":
					tree.Release()
					released = true
				}
			}
			if re != nil {
				reparses++
				if ccoreSExpr(re, lang) != wantNext {
					bad = fmt.Sprintf("order %v: reparse differs from fresh", a)
				}
				re.Release()
			}
			if cp != nil {
				copies++
				if cp.RootNode() == nil {
					bad = fmt.Sprintf("order %v: the copy lost its tree", a)
				}
				cp.Release()
			}
			tree.Release()
		}
		rec([]string{"copy", "edit", "reparse", "release"}, 0)
		_, freshServed := CcoreTestCounters()
		_, incrementalServed := CcoreTestIncr()
		detail := fmt.Sprintf("orders=%d reparses=%d copies=%d fresh_served=%d incremental_served=%d %s", n, reparses, copies, freshServed, incrementalServed, bad)
		if bad == "" && n == 24 && reparses > 0 && copies > 0 && freshServed > 0 && incrementalServed > 0 {
			report("release-orders", "ok", detail)
		} else {
			report("release-orders", "fail", detail)
		}
	}

	// A reader walks a tree while two copies of it are edited and reparsed (meaningful under -race).
	{
		if smallReason != "" {
			report("readers", "na", smallReason)
		} else {
			CcoreTestReset()
			p0 := route(lang)
			tree, err := p0.Parse(ownershipInput)
			if err != nil {
				report("readers", "fail", err.Error())
			} else {
				copies := []*gts.Tree{tree.Copy(), tree.Copy()}
				svcBefore := gradIncrSnapshotNow()
				history, histErr := gradReaderHistory(ownershipInput, next, edit, 30)
				var wg sync.WaitGroup
				var bad, reads, calls atomic.Int32
				stop := make(chan struct{})
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						select {
						case <-stop:
							return
						default:
						}
						var walk func(n *gts.Node)
						walk = func(n *gts.Node) {
							_ = n.Type(lang)
							for i := 0; i < n.ChildCount(); i++ {
								walk(n.Child(i))
							}
						}
						walk(tree.RootNode())
						reads.Add(1)
					}
				}()
				var workers sync.WaitGroup
				for _, cp := range copies {
					workers.Add(1)
					go func(cp *gts.Tree) {
						defer workers.Done()
						p := route(lang)
						for _, st := range history {
							cp.Edit(st.edit)
							nx, err := p.ParseIncremental(st.source, cp)
							if err != nil || nx == nil {
								bad.Add(1)
								return
							}
							calls.Add(1)
							if nx != cp {
								cp.Release()
							}
							cp = nx
						}
						cp.Release()
					}(cp)
				}
				workers.Wait()
				close(stop)
				wg.Wait()
				tree.Release()
				svcAfter := gradIncrSnapshotNow()
				_, freshServed := CcoreTestCounters()
				verdictOK := histErr == nil && gradReaderVerdict(int(calls.Load()), svcBefore, svcAfter, bad.Load(), int64(reads.Load()))
				if verdictOK {
					report("readers", "ok", fmt.Sprintf("reader_walks=%d calls=%d incremental_served_delta=%d fallback_delta=%d fresh_served=%d", reads.Load(), calls.Load(), svcAfter.served-svcBefore.served, svcAfter.fallbackTotal()-svcBefore.fallbackTotal(), freshServed))
				} else {
					report("readers", "fail", fmt.Sprintf("history_error=%v failed_reparses=%d reader_walks=%d calls=%d served_before=%d served_after=%d fallbacks_before=%v fallbacks_after=%v", histErr, bad.Load(), reads.Load(), calls.Load(), svcBefore.served, svcAfter.served, svcBefore.fallbacks, svcAfter.fallbacks))
				}
			}
		}
	}

	// Store bound after many edits: the store belongs to the incremental half of the route.
	storeSourceName, storeSourceBytes := "gradSafetySource", 0
	{
		source := gradSafetySource(t, name, 32<<10)
		switch name {
		case "json", "python", "c", "typescript":
			source = ccoreGateSource(name, 32<<10)
			storeSourceName = "ccoreGateSource"
		}
		if os.Getenv("GRAD_SOURCE_REQUIRED") == "1" {
			storeSourceName = os.Getenv("GRAD_SOURCE_NAME")
			var err error
			source, err = os.ReadFile(os.Getenv("GRAD_SOURCE_FILE"))
			if err != nil {
				source = nil
			}
		}
		storeSourceBytes = len(source)
		if storeReason != "" {
			report("store-bound", "na", storeReason)
		} else {
			p := route(lang)
			tree, err := p.Parse(source)
			if err != nil || tree == nil {
				report("store-bound", "fail", fmt.Sprintf("initial parse error=%v", err))
			} else if tree.RootNode() == nil || tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(source)) {
				tree.Release()
				report("store-bound", "fail", "initial parse is not clean and complete")
			} else {
				// While a reparse runs, the old tree and the new one both live in the store,
				// so the store can reach about twice the first tree when a reparse rebuilds
				// most of it (a grammar whose scanner state changes after an edit does).
				// That is a fixed cost. What must not happen is growth with the number of
				// edits. The check therefore has two parts: the live record slots after 100
				// edits are what the session settles at (later edits add at most 5 percent),
				// and they stay under 2.5 times the first tree's. It bounds live slots
				// (handed out and not free), not page bytes: a store takes record pages of
				// about 300 KiB, so one heavy edit late in a session adds a whole page that a
				// later edit reuses, and page bytes measure that rounding, not retention
				// (owner's decision, 21 Nov 2026). Page bytes are still reported.
				var storeObs gradStoreObservation
				storeObs.observe(1, CcoreTestStoreLiveSlots(tree), CcoreTestStoreBytes(tree))
				// The first tree is the edit-0 reference for the 2.5x bound;
				// per-edit observations below start at edit 1. Seed the
				// session maxima from it without marking an edit.
				storeObs.maxSlots, storeObs.maxBytes = storeObs.firstSlots, storeObs.firstBytes
				cur, edits, served, rejected, problem := source, 0, 0, 0, ""
				CcoreTestReset()
				for edits < 300 {
					prepared := storeEdits[edits]
					var generator benchfixtures.CleanEditGenerator
					step, proposalErr := generator.Apply(cur, benchfixtures.CleanCandidate{Kind: "same", At: prepared.at})
					if proposalErr != nil || step.Source[prepared.at] != prepared.new {
						t.Fatalf("item 8 edit %d: invalid replacement", edits)
					}
					next, edit := step.Source, step.Edit
					tree.Edit(edit)
					_, before := CcoreTestIncr()
					nt, err := p.ParseIncremental(next, tree)
					_, after := CcoreTestIncr()
					if err != nil || nt == nil {
						problem = fmt.Sprintf("reparse error=%v", err)
						break
					}
					served += int(after - before)
					if tree != nt {
						tree.Release()
					}
					tree, cur = nt, next
					edits++
					if tree.RootNode() == nil || tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(cur)) {
						problem = "incremental parse is not clean and complete"
						break
					}
					storeObs.observe(edits, CcoreTestStoreLiveSlots(tree), CcoreTestStoreBytes(tree))
				}
				lastBytes, lastSlots := CcoreTestStoreBytes(tree), CcoreTestStoreLiveSlots(tree)
				tree.Release()
				fallbacks, _ := CcoreTestIncr()
				detail := fmt.Sprintf("source_bytes=%d edits=%d served=%d first_slots=%d after_100_edits_slots=%d max_slots=%d max_after_100_slots=%d last_slots=%d first_bytes=%d after_100_edits=%d max_bytes=%d max_after_100_bytes=%d last_bytes=%d fallbacks=%v rejected=%d %s", len(source), edits, served, storeObs.firstSlots, storeObs.settledSlots, storeObs.maxSlots, storeObs.maxAfter100Slots, lastSlots, storeObs.firstBytes, storeObs.settledBytes, storeObs.maxBytes, storeObs.maxAfter100Bytes, lastBytes, fallbacks, rejected, problem)
				if problem == "" && gradStoreBoundOK(storeObs, served, len(fallbacks)) {
					report("store-bound", "ok", detail)
				} else {
					report("store-bound", "fail", detail)
				}
			}
		}
	}
	status := gradSafetyStatus(failed, na)
	race := "plain"
	if raceEnabled {
		race = "race"
	}
	fmt.Printf("GRADRESULT item=8 status=%s views=%t build=%s source=%q bytes=%d checks_run=%d checks_failed=%d checks_na=%d checks_not_applicable=%d first=%q\n", status, views, race, storeSourceName, storeSourceBytes, ran, failed, na, notApplicable, first)
	if failed > 0 {
		t.Fail()
	}
}

// scanProbe is a token source that has no tokens: its tree is never the
// language's own, so a tree that it did not produce shows that the core ran in
// its place. It counts how often the parser reads and closes it.
type scanProbe struct{ next, closed int }

func (s *scanProbe) Next() gts.Token { s.next++; return gts.Token{} }
func (s *scanProbe) Close()          { s.closed++ }

// embeddedTrusted embeds the trusted wrapper and overrides Next. It is not the
// wrapper's own type, so it must stay an ordinary stream.
type embeddedTrusted struct {
	gts.TokenSource
	probe *scanProbe
}

func (e *embeddedTrusted) Next() gts.Token { e.probe.next++; return gts.Token{} }

// scanRig builds the sources of one variant and keeps every probe it made.
type scanRig struct {
	lang, other *gts.Language
	variant     string
	probes      []*scanProbe
}

func (r *scanRig) source(src []byte) gts.TokenSource {
	p := &scanProbe{}
	r.probes = append(r.probes, p)
	switch r.variant {
	case "stream":
		return p
	case "embedded":
		return &embeddedTrusted{TokenSource: NewCoreScanTokenSource(p, r.lang, src), probe: p}
	case "other_bytes":
		return NewCoreScanTokenSource(p, r.lang, append([]byte(nil), src...))
	case "other_language":
		return NewCoreScanTokenSource(p, r.other, src)
	default: // "trusted", "no_grant"
		return NewCoreScanTokenSource(p, r.lang, src)
	}
}

func (r *scanRig) factory() gts.TokenSourceFactory {
	return func(b []byte) (gts.TokenSource, error) { return r.source(b), nil }
}

func (r *scanRig) nexts() (n int) {
	for _, p := range r.probes {
		n += p.next
	}
	return n
}

// scanCall is one entry point of the parser that takes a token source.
type scanCall struct {
	name string
	incr bool // an edited old tree is passed
	same bool // the old tree and the source are unchanged
	run  func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error)
}

func scanCalls() []scanCall {
	return []scanCall{
		{name: "ParseWithTokenSource", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			return p.ParseWithTokenSource(src, r.source(src))
		}},
		{name: "ParseWithTokenSourceStrict", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			tree, err := p.ParseWithTokenSourceStrict(src, r.source(src))
			if tree != nil && err != nil && r.variant != "trusted" {
				err = nil // a stream with no tokens stops early; the tree is what is compared
			}
			return tree, err
		}},
		{name: "ParseWithTokenSourceFactory", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			return p.ParseWithTokenSourceFactory(src, r.factory())
		}},
		{name: "ParseWith", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			res, err := p.ParseWith(src, gts.WithTokenSource(r.source(src)))
			return res.Tree, err
		}},
		{name: "ParseUTF16WithTokenSourceFactory", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			return p.ParseUTF16WithTokenSourceFactory(utf16.Encode([]rune(string(src))), r.factory())
		}},
		{name: "ParseIncrementalWithTokenSource", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			return p.ParseIncrementalWithTokenSource(src, old, r.source(src))
		}},
		{name: "ParseIncrementalWithTokenSourceFactory", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			return p.ParseIncrementalWithTokenSourceFactory(src, old, r.factory())
		}},
		{name: "ParseIncrementalWithTokenSourceProfiled", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			tree, _, err := p.ParseIncrementalWithTokenSourceProfiled(src, old, r.source(src))
			return tree, err
		}},
		{name: "ParseWith_WithOldTree", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			res, err := p.ParseWith(src, gts.WithOldTree(old), gts.WithTokenSource(r.source(src)))
			return res.Tree, err
		}},
		{name: "ParseIncrementalWithTokenSource_unchanged", incr: true, same: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			return p.ParseIncrementalWithTokenSource(src, old, r.source(src))
		}},
		{name: "ParseIncrementalWithTokenSourceProfiled_unchanged", incr: true, same: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			tree, _, err := p.ParseIncrementalWithTokenSourceProfiled(src, old, r.source(src))
			return tree, err
		}},
	}
}

type scanOutcome struct {
	digest         string
	nexts          int
	closedFirst    int
	served, scans  int64
	probes         int
	expectedDigest string
	declines       map[string]int64
}

func scanSource(t *testing.T, name string) []byte {
	t.Helper()
	if name == "json" {
		return ccoreJSONSource(3)
	}
	return ccoreGateSource(name, 800)
}

// scanRun runs one call for one variant and returns what happened. The old
// tree, when the call takes one, is the core's own tree of src, edited.
func scanRun(t *testing.T, langName string, call scanCall, variant string, grants []string) scanOutcome {
	t.Helper()
	defer CcoreTestCertifyProviders(ccoreModesIncr, grants, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, langName)
	other := ccoreRouteLang(t, "python")
	if langName == "python" {
		other = ccoreRouteLang(t, "json")
	}
	src := scanSource(t, langName)
	p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
	reqSrc, old := src, (*gts.Tree)(nil)
	if call.incr {
		var err error
		if old, err = p.Parse(src); err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		if !call.same {
			var e gts.InputEdit
			reqSrc, e = ccoreInsert(src, 20, ' ')
			old.Edit(e)
		}
	}
	// What the core gives for the bytes of the request, from a parser of its own.
	want, err := fp.Parse(reqSrc)
	if err != nil || want == nil {
		t.Fatal(err)
	}
	defer want.Release()
	rig := &scanRig{lang: lang, other: other, variant: variant}
	CcoreTestReset()
	tree, err := call.run(p, rig, reqSrc, old)
	if tree == nil {
		t.Fatalf("%s/%s: no tree (error %v)", call.name, variant, err)
	}
	if err != nil && variant == "trusted" {
		t.Fatalf("%s/%s: %v", call.name, variant, err)
	}
	defer tree.Release() // an unchanged reparse returns the old tree with a handle of its own
	declines, fresh := CcoreTestCounters()
	_, incr := CcoreTestIncr()
	out := scanOutcome{
		digest: ccoreWalkDigest(tree, lang), expectedDigest: ccoreWalkDigest(want, lang),
		nexts: rig.nexts(), served: fresh + incr, scans: CcoreTestProviderScans(), probes: len(rig.probes),
		declines: declines,
	}
	if len(rig.probes) > 0 {
		out.closedFirst = rig.probes[0].closed
	}
	return out
}

var scanLangs = []string{"json", "python"}

// A token source that the core cannot vouch for as table-v1 is never replaced
// by the grammar's own DFA: its tokens give its own tree, the core reads it
// through the TokenStream seam (nexts > 0, served == 1, provider scans == 0).
// This holds for a plain stream, for a type that embeds the trusted wrapper,
// for a wrapper made over other bytes or for another language, and for a
// wrapper over a blob whose certificate lists no provider. Only the last counts
// provider_not_granted once (declining table-v1 before falling through to the
// stream seam), and the others count no such decline.
func TestCoreScanTokenSourceNeverReplacesAStream(t *testing.T) {
	for _, langName := range scanLangs {
		for _, call := range scanCalls() {
			control := scanRun(t, langName, call, "stream", []string{"table-v1"})
			if control.nexts == 0 || control.served != 1 || control.scans != 0 {
				t.Fatalf("%s/%s control: nexts %d served %d scans %d", langName, call.name, control.nexts, control.served, control.scans)
			}
			if control.digest == control.expectedDigest {
				t.Fatalf("%s/%s: the probe gives the language's own tree; the test would show nothing", langName, call.name)
			}
			for _, variant := range []string{"embedded", "other_bytes", "other_language", "no_grant"} {
				grants := []string{"table-v1"}
				if variant == "no_grant" {
					grants = nil
				}
				got := scanRun(t, langName, call, variant, grants)
				if got.digest != control.digest {
					t.Errorf("%s/%s/%s: tree differs from the stream's own tree", langName, call.name, variant)
				}
				if got.nexts == 0 || got.served != 1 || got.scans != 0 {
					t.Errorf("%s/%s/%s: nexts %d served %d provider scans %d, want the source read on core stream seam without table-v1", langName, call.name, variant, got.nexts, got.served, got.scans)
				}
				if variant != "embedded" && got.closedFirst != 1 {
					t.Errorf("%s/%s/%s: the first source was closed %d times, want 1", langName, call.name, variant, got.closedFirst)
				}
				wantDeclines := int64(0)
				if variant == "no_grant" {
					wantDeclines = 1
				}
				if n := got.declines["provider_not_granted"]; n != wantDeclines {
					t.Errorf("%s/%s/%s: provider_not_granted counted %d times, want %d (declines %v)", langName, call.name, variant, n, wantDeclines, got.declines)
				}
			}
			if n := control.declines["provider_not_granted"]; n != 0 {
				t.Errorf("%s/%s control: provider_not_granted counted %d times, want 0", langName, call.name, n)
			}
		}
	}
}

// With the grant, the trusted wrapper over its own language and bytes is served
// by the core: the provider answers scans, the fallback is never read, it is
// closed once, and the tree is the one Parser.Parse gives for the same bytes.
func TestCoreScanTokenSourceIsServedByTheCore(t *testing.T) {
	for _, langName := range scanLangs {
		for _, call := range scanCalls() {
			got := scanRun(t, langName, call, "trusted", []string{"table-v1"})
			if got.digest != got.expectedDigest {
				t.Errorf("%s/%s: tree differs from Parser.Parse on the same bytes", langName, call.name)
			}
			if got.nexts != 0 {
				t.Errorf("%s/%s: the fallback was read %d times", langName, call.name, got.nexts)
			}
			if got.closedFirst != 1 {
				t.Errorf("%s/%s: the fallback was closed %d times, want 1", langName, call.name, got.closedFirst)
			}
			if call.same {
				// Nothing is parsed: the old tree comes back.
				if got.served != 0 || got.scans != 0 {
					t.Errorf("%s/%s: unchanged reparse served %d scans %d, want none", langName, call.name, got.served, got.scans)
				}
				continue
			}
			if got.served != 1 || got.scans == 0 {
				t.Errorf("%s/%s: core serves %d, provider scans %d, want 1 and more than 0", langName, call.name, got.served, got.scans)
			}
		}
	}
}

// The wrapper is for the request it was made for: the parser's own language and
// the same bytes. A request over equal but separate bytes is an ordinary stream.
func TestCoreScanTokenSourceBindingIsTheBuffer(t *testing.T) {
	defer CcoreTestCertifyProviders(ccoreModesIncr, []string{"table-v1"}, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(2)
	probe := &scanProbe{}
	ts := NewCoreScanTokenSource(probe, lang, src)
	CcoreTestReset()
	tree, err := ccoreRouteParser(lang).ParseWithTokenSource(append([]byte(nil), src...), ts)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	tree.Release()
	if probe.next == 0 || CcoreTestProviderScans() != 0 {
		t.Fatalf("equal bytes in another buffer: nexts %d scans %d", probe.next, CcoreTestProviderScans())
	}
}

// The wrapper delegates to the fallback and never mints a second wrapper.
func TestCoreScanTokenSourceDelegates(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	if NewCoreScanTokenSource(nil, lang, nil) != nil {
		t.Fatal("a nil fallback gave a source")
	}
	probe := &scanProbe{}
	ts := NewCoreScanTokenSource(probe, lang, []byte("x"))
	ts.Next()
	ts.Next()
	if probe.next != 2 {
		t.Fatalf("Next reached the fallback %d times, want 2", probe.next)
	}
	ts.(interface{ Close() }).Close()
	if probe.closed != 1 {
		t.Fatalf("Close reached the fallback %d times, want 1", probe.closed)
	}
	if again := NewCoreScanTokenSource(ts, lang, []byte("x")); again == ts {
		t.Fatal("a wrapper was reused as a wrapper of itself")
	}
}

// The registered entries pass the source they get to the parser as it is: an
// overridden factory on a LangEntry and on the highlighter. A plain stream is
// read; the trusted wrapper is served by the core.
func TestCoreScanTokenSourceThroughEntries(t *testing.T) {
	defer CcoreTestCertifyProviders(ccoreModesIncr, []string{"table-v1"}, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	base := grammars.DetectLanguageByName("json")
	if base == nil {
		t.Fatal("json is not registered")
	}
	lang := base.Language()
	src := ccoreJSONSource(3)
	want, err := gts.NewParser(lang).Parse(src)
	if err != nil || want == nil {
		t.Fatal(err)
	}
	defer want.Release()
	wantDigest := ccoreWalkDigest(want, lang)

	for _, variant := range []string{"stream", "trusted"} {
		t.Run(variant, func(t *testing.T) {
			rig := &scanRig{lang: lang, variant: variant}
			entry := *base
			entry.TokenSourceFactory = func(b []byte, l *gts.Language) gts.TokenSource { return rig.source(b) }
			served := func() int64 {
				_, f := CcoreTestCounters()
				_, i := CcoreTestIncr()
				return f + i
			}
			check := func(what string, tree *gts.Tree, wantServed int64, digest string) {
				t.Helper()
				if tree == nil {
					t.Fatalf("%s: no tree", what)
				}
				if variant == "trusted" {
					if rig.nexts() != 0 || served() != wantServed || CcoreTestProviderScans() == 0 || ccoreWalkDigest(tree, lang) != digest {
						t.Errorf("%s: nexts %d served %d scans %d, want the core to serve %d", what, rig.nexts(), served(), CcoreTestProviderScans(), wantServed)
					}
					return
				}
				if rig.nexts() == 0 || served() != wantServed || CcoreTestProviderScans() != 0 || ccoreWalkDigest(tree, lang) == digest {
					t.Errorf("%s: nexts %d served %d scans %d, want the stream read on core stream seam without table-v1", what, rig.nexts(), served(), CcoreTestProviderScans())
				}
			}

			CcoreTestReset()
			tree, err := entry.Parse(src)
			if err != nil && variant == "trusted" {
				t.Fatal(err)
			}
			check("LangEntry.Parse", tree, 1, wantDigest)
			if tree != nil {
				tree.Release()
			}

			h, err := entry.NewHighlighter()
			if err != nil {
				t.Fatal(err)
			}
			CcoreTestReset()
			rig.probes = nil
			_, first := h.HighlightIncremental(src, nil)
			check("Highlighter fresh", first, 1, wantDigest)
			if first == nil {
				return
			}
			defer first.Release()
			edited, e := ccoreInsert(src, 5, ' ')
			first.Edit(e)
			wantEdited, err := gts.NewParser(lang).Parse(edited)
			if err != nil || wantEdited == nil {
				t.Fatal(err)
			}
			defer wantEdited.Release()
			CcoreTestReset()
			rig.probes = nil
			_, second := h.HighlightIncremental(edited, first)
			check("Highlighter incremental", second, 1, ccoreWalkDigest(wantEdited, lang))
			if second != nil && second != first {
				second.Release()
			}
		})
	}
}

const coreScanJavaSource = "class A {\n int x = 1;\n void f() { x++; }\n}\n"

func coreScanJavaCounts() (served, scans int64) {
	_, f := CcoreTestCounters()
	_, i := CcoreTestIncr()
	return f + i, CcoreTestProviderScans()
}

// Java's registered factory, with a test grant for its blob: LangEntry.Parse and
// the incremental entry points are served by the core, the provider answers the
// scans, and the tree is the one Parser.Parse gives. The production certificate
// grants the same provider, and its tree equals the unwrapped Java source's.
func TestCoreScanJavaRegisteredFactory(t *testing.T) {
	entry := grammars.DetectLanguageByName("java")
	if entry == nil || entry.TokenSourceFactory == nil {
		t.Fatal("java has no registered token source factory")
	}
	lang := entry.Language()
	src := []byte(coreScanJavaSource)
	edited, edit := ccoreInsert(src, 10, ' ')
	checked := []string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"}

	// What the present engine gives for the real Java source, with no core involved.
	plain := gts.NewParser(lang)
	raw, err := plain.ParseWithTokenSource(src, mustJavaSource(t, src, lang))
	if err != nil || raw == nil {
		t.Fatal(err)
	}
	defer raw.Release()
	rawEdited, err := gts.NewParser(lang).ParseWithTokenSource(edited, mustJavaSource(t, edited, lang))
	if err != nil || rawEdited == nil {
		t.Fatal(err)
	}
	defer rawEdited.Release()

	t.Run("granted", func(t *testing.T) {
		defer CcoreTestCertifyProviders(ccoreModesIncr, []string{"table-v1"}, checked...)()
		want, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || want == nil {
			t.Fatal(err)
		}
		defer want.Release()
		CcoreTestReset()
		tree, err := entry.Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		defer tree.Release()
		served, scans := coreScanJavaCounts()
		if served != 1 || scans == 0 {
			decl, _ := CcoreTestCounters()
			t.Fatalf("LangEntry.Parse: core serves %d, provider scans %d, want 1 and more than 0 (declines %v)", served, scans, decl)
		}
		if ccoreWalkDigest(tree, lang) != ccoreWalkDigest(want, lang) {
			t.Fatal("LangEntry.Parse differs from Parser.Parse on the same bytes")
		}

		// An edit through the token-source entry point.
		old, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		old.Edit(edit)
		CcoreTestReset()
		next, err := ccoreRouteParser(lang).ParseIncrementalWithTokenSource(edited, old, entry.TokenSourceFactory(edited, lang))
		if err != nil || next == nil {
			t.Fatal(err)
		}
		defer next.Release()
		if served, scans := coreScanJavaCounts(); served != 1 || scans == 0 {
			t.Fatalf("ParseIncrementalWithTokenSource: core serves %d, provider scans %d", served, scans)
		}
		wantEdited, _ := ccoreRouteParser(lang).Parse(edited)
		defer wantEdited.Release()
		if ccoreWalkDigest(next, lang) != ccoreWalkDigest(wantEdited, lang) {
			t.Fatal("incremental tree differs from Parser.Parse on the edited bytes")
		}

		// The same through the highlighter.
		h, err := entry.NewHighlighter()
		if err != nil {
			t.Fatal(err)
		}
		_, first := h.HighlightIncremental(src, nil)
		defer first.Release()
		first.Edit(edit)
		CcoreTestReset()
		_, second := h.HighlightIncremental(edited, first)
		defer second.Release()
		if served, scans := coreScanJavaCounts(); served != 1 || scans == 0 {
			t.Fatalf("highlighter incremental: core serves %d, provider scans %d", served, scans)
		}
	})

	// The generated list grants table-v1 to Java's blob, so the registered factory is
	// served with no test certification. A record without the provider stays on the
	// present engine: TestCoreScanCAndCppWithoutAGrantAreUnchanged covers that rule.
	t.Run("production_certificate", func(t *testing.T) {
		CcoreTestReset()
		tree, err := entry.Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if served, scans := coreScanJavaCounts(); served != 1 || scans == 0 {
			decl, _ := CcoreTestCounters()
			t.Fatalf("production certificate: core serves %d, provider scans %d, want 1 and more than 0 (declines %v)", served, scans, decl)
		}
		if ccoreWalkDigest(tree, lang) != ccoreWalkDigest(raw, lang) {
			t.Fatal("the production route's tree differs from the unwrapped Java source's")
		}
	})
}

func mustJavaSource(t *testing.T, src []byte, lang *gts.Language) gts.TokenSource {
	t.Helper()
	ts, err := grammars.NewJavaTokenSource(src, lang)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// The present engine sees the real Java source behind the wrapper: an
// end-of-file comment append is verified the same number of times, and gives the
// same tree, through the registered factory as through the unwrapped source.
func TestCoreScanJavaWrapperKeepsTheEOFExtraProof(t *testing.T) {
	lang := ccoreRouteLang(t, "java")
	source := []byte("class Main {\n int x = 2;\n}\n// ")
	edited := append(bytes.Clone(source), 'w')
	run := func(mk func([]byte) gts.TokenSource) (streams int, digest string) {
		factory := func(b []byte) (gts.TokenSource, error) { streams++; return mk(b), nil }
		p := gts.NewParser(lang)
		old, err := p.ParseWithTokenSourceFactory(source, factory)
		if err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		old.Edit(gts.InputEdit{StartByte: uint32(len(source)), OldEndByte: uint32(len(source)), NewEndByte: uint32(len(edited)),
			StartPoint: gts.Point{Row: 3, Column: 3}, OldEndPoint: gts.Point{Row: 3, Column: 3}, NewEndPoint: gts.Point{Row: 3, Column: 4}})
		streams = 0
		next, err := p.ParseIncrementalWithTokenSourceFactory(edited, old, factory)
		if err != nil || next == nil {
			t.Fatal(err)
		}
		defer next.Release()
		return streams, ccoreWalkDigest(next, lang)
	}
	wrapped, wd := run(func(b []byte) gts.TokenSource { return grammars.NewJavaTokenSourceOrEOF(b, lang) })
	rawStreams, rd := run(func(b []byte) gts.TokenSource { return mustJavaSource(t, b, lang) })
	if wrapped != rawStreams || wd != rd {
		t.Fatalf("wrapped: %d streams, raw: %d; trees equal %v", wrapped, rawStreams, wd == rd)
	}
}

// C and C++ mark their registered token source for the core scan provider, as
// Java does, and each follows its generated certificate. A record that lists the
// table-v1 provider has LangEntry.Parse served by the core, with the provider
// answering its scans and no decline. A record without it keeps LangEntry.Parse
// on the present engine and counts one provider_not_granted decline. A blob
// with no record keeps it on the present engine and counts nothing, as
// Parser.Parse counts nothing for such a blob. On this valid input the tree is
// the one the unwrapped source gives in every case.
func TestCoreScanCAndCppFollowTheirProviderGrants(t *testing.T) {
	for _, name := range []string{"c", "cpp"} {
		t.Run(name, func(t *testing.T) {
			entry := grammars.DetectLanguageByName(name)
			if entry == nil || entry.TokenSourceFactory == nil {
				t.Fatalf("%s has no registered token source factory", name)
			}
			lang := entry.Language()
			sha, _ := lang.GrammarBlobSHA256()
			cert, hasCert := certified.Blobs[sha]
			granted := hasCert && cert.HasProvider("table-v1")
			src := []byte("#include <stdio.h>\nint main(void) {\n  int x = 1;\n  return x + 2;\n}\n")
			raw, err := grammars.NewCTokenSource(src, lang)
			if err != nil {
				t.Fatal(err)
			}
			want, err := gts.NewParser(lang).ParseWithTokenSource(src, raw)
			if err != nil || want == nil {
				t.Fatal(err)
			}
			defer want.Release()
			CcoreTestReset()
			got, err := entry.Parse(src)
			if err != nil || got == nil {
				t.Fatal(err)
			}
			defer got.Release()
			served, scans := coreScanJavaCounts()
			declines, _ := CcoreTestCounters()
			switch {
			case granted:
				if served != 1 || scans == 0 || len(declines) != 0 {
					t.Fatalf("with the grant: core serves %d, provider scans %d, declines %v, want 1, some and none", served, scans, declines)
				}
			case hasCert:
				if served != 1 || scans != 0 || declines["provider_not_granted"] != 1 {
					t.Fatalf("without the grant: core serves %d, provider scans %d, declines %v, want 1 stream serve, 0 provider scans, and one provider_not_granted", served, scans, declines)
				}
			default:
				if served != 0 || scans != 0 || len(declines) != 0 {
					t.Fatalf("without a certificate: core serves %d, provider scans %d, declines %v, want none", served, scans, declines)
				}
			}
			if ccoreWalkDigest(got, lang) != ccoreWalkDigest(want, lang) {
				t.Fatal("LangEntry.Parse differs from the unwrapped source's tree")
			}
		})
	}
}

func TestCoreScanTokenSourceIncludedRanges(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := []byte("xx[1, 2, 3]yy")
	at := func(start, end uint32) gts.Range {
		return gts.Range{StartByte: start, EndByte: end,
			StartPoint: gts.Point{Column: start}, EndPoint: gts.Point{Column: end}}
	}
	before := []gts.Range{at(2, 11)}
	after := []gts.Range{at(2, 7), at(10, 11)}
	checked := []string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"}

	t.Run("granted", func(t *testing.T) {
		defer CcoreTestCertifyProviders(ccoreModesIncr|certified.Ranges, []string{ccore.TableScanID}, checked...)()
		fp := ccoreRouteParser(lang)
		fp.SetIncludedRanges(after)
		want, err := fp.Parse(src)
		if err != nil || want == nil {
			t.Fatalf("built-in ranged parse: %v", err)
		}
		defer want.Release()
		for _, call := range scanCalls() {
			t.Run(call.name, func(t *testing.T) {
				p := ccoreRouteParser(lang)
				var old *gts.Tree
				if call.incr {
					initial := before
					if call.same {
						initial = after
					}
					p.SetIncludedRanges(initial)
					var err error
					old, err = p.Parse(src)
					if err != nil || old == nil {
						t.Fatalf("initial ranged parse: %v", err)
					}
					defer old.Release()
				}
				p.SetIncludedRanges(after)
				rig := &scanRig{lang: lang, variant: "trusted"}
				CcoreTestReset()
				got, err := call.run(p, rig, src, old)
				if err != nil || got == nil {
					t.Fatalf("provider parse: %v", err)
				}
				defer got.Release()
				_, fresh := CcoreTestCounters()
				_, incr := CcoreTestIncr()
				scans := CcoreTestProviderScans()
				if len(rig.probes) != 1 || rig.probes[0].closed != 1 || rig.nexts() != 0 {
					t.Fatalf("provider call used the fallback or failed to close it once: %+v", rig)
				}
				switch {
				case call.same && (fresh != 0 || incr != 0 || scans != 0),
					call.incr && !call.same && (fresh != 0 || incr != 1 || scans == 0),
					!call.incr && (fresh != 1 || incr != 0 || scans == 0):
					t.Fatalf("fresh=%d incremental=%d provider scans=%d", fresh, incr, scans)
				}
				if got.ParseRuntime().ExpectedEOFByte != 11 || ccoreWalkDigest(got, lang) != ccoreWalkDigest(want, lang) {
					t.Fatal("provider tree differs from the built-in ranged DFA")
				}
			})
		}
	})

	for _, control := range []struct {
		name       string
		variant    string
		modes      uint8
		grants     []string
		wantServed int64
	}{
		{"missing range grant", "trusted", ccoreModesIncr, []string{ccore.TableScanID}, 0},
		{"missing provider grant", "trusted", ccoreModesIncr | certified.Ranges, nil, 1},
		{"ordinary source", "stream", ccoreModesIncr | certified.Ranges, []string{ccore.TableScanID}, 1},
	} {
		t.Run(control.name, func(t *testing.T) {
			if control.modes&certified.Ranges == 0 {
				// The control needs a blob without the range grant. The shipped
				// certificate of JSON carries it, so clear the bit for this run.
				blob, _ := lang.GrammarBlobSHA256()
				previous, present := certified.Blobs[blob]
				cleared := previous
				cleared.Modes &^= certified.Ranges
				certified.Blobs[blob] = cleared
				defer func() {
					if present {
						certified.Blobs[blob] = previous
					} else {
						delete(certified.Blobs, blob)
					}
				}()
			}
			defer CcoreTestCertifyProviders(control.modes, control.grants, checked...)()
			p := ccoreRouteParser(lang)
			p.SetIncludedRanges(after)
			rig := &scanRig{lang: lang, variant: control.variant}
			CcoreTestReset()
			got, err := p.ParseWithTokenSource(src, rig.source(src))
			if got != nil {
				defer got.Release()
			}
			served, scans := coreScanJavaCounts()
			if control.wantServed == 0 {
				if err == nil || got != nil || rig.nexts() != 0 || served != 0 || scans != 0 || rig.probes[0].closed != 1 {
					t.Fatalf("missing grant should decline cleanly: err=%v got=%v nexts=%d closed=%d served=%d scans=%d", err, got, rig.nexts(), rig.probes[0].closed, served, scans)
				}
				return
			}
			if err != nil || rig.nexts() == 0 || served != control.wantServed || scans != 0 || rig.probes[0].closed != 1 {
				t.Fatalf("err=%v nexts=%d closed=%d served=%d (want %d) provider scans=%d", err, rig.nexts(), rig.probes[0].closed, served, control.wantServed, scans)
			}
		})
	}
}

func TestCcoreShortcutPolicyKeepsFirstForestEditNative(t *testing.T) {
	defer CcoreTestViewsOn(true, false)()
	lang := grammars.DetectLanguageByName("nix").Language()
	blob, ok := lang.GrammarBlobSHA256()
	if !ok {
		t.Fatal("Nix has no embedded grammar identity")
	}
	config, err := bind.ConfigHash(lang)
	if err != nil {
		t.Fatal(err)
	}
	previous, present := certified.Blobs[blob]
	t.Cleanup(func() {
		if present {
			certified.Blobs[blob] = previous
		} else {
			delete(certified.Blobs, blob)
		}
	})
	base := certified.Cert{
		Modes:   certified.Fresh | certified.Recover | certified.Scan | certified.Incr | certified.Forest,
		Scanner: fmt.Sprintf("%T", lang.ExternalScanner),
		Config:  config,
		Checked: []string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"},
	}
	shortcutReparses := func() int64 {
		_, _, counters := CcoreTestViewCounters()
		return counters["shortcut_reparses"]
	}
	src := []byte("{ a = 42; }")
	const at = 7
	edited, edit := ccoreReplace(src, at, '3')
	for _, test := range []struct {
		name      string
		policy    certified.ShortcutPolicy
		shortcuts int64
	}{
		{"historical forest policy", certified.ShortcutDefault, 0},
		{"explicit ordinary policy", certified.ShortcutOrdinary, 0},
		{"explicit token-stable policy", certified.ShortcutTokenStable, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			cert := base
			cert.Shortcut = test.policy
			certified.Blobs[blob] = cert
			// Other tests may have cached the miss before this temporary certificate.
			parser := ccoreRouteParser(lang)
			old, err := parser.Parse(src)
			if old != nil {
				defer old.Release()
			}
			if err != nil || old == nil || !CcoreTestFromCore(old) {
				t.Fatalf("fresh input did not produce a core tree: %v", err)
			}
			old.Edit(edit)
			_, _, previousIncremental := bind.RouteCounters()
			previousShortcuts := shortcutReparses()
			updated, err := parser.ParseIncremental(edited, old)
			if updated != nil && updated != old {
				defer updated.Release()
			}
			_, _, incremental := bind.RouteCounters()
			if err != nil || updated == nil || !CcoreTestFromCore(updated) || incremental-previousIncremental != 1 {
				t.Fatalf("first edit did not reuse native forest backing: %v", err)
			}
			if got := shortcutReparses() - previousShortcuts; got != test.shortcuts {
				t.Fatalf("first edit used %d shortcuts, want %d", got, test.shortcuts)
			}
			fresh, err := parser.ParseStrict(edited)
			if err != nil || fresh == nil {
				t.Fatalf("fresh edit control: %v", err)
			}
			defer fresh.Release()
			hash, count := bind.CompactRecords(updated, nil)
			freshHash, freshCount := bind.CompactRecords(fresh, nil)
			if count == 0 || count != freshCount || hash != freshHash {
				t.Fatalf("first edit raw records: got %x/%d, want %x/%d", hash, count, freshHash, freshCount)
			}
		})
	}
}

// Under the test's own certificate the core route keeps the whole
// `if consteval` input, as pinned C does (issue #1633).
// cgo_harness/ccore_cpp_consteval_c_test.go checks the same inputs against C.
func TestCcoreCppConstevalKeepsLaterDefinitions(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "cpp")
	const ce = "constexpr int ce(int x) {\n    if consteval {\n        return 1;\n    } else {\n        return x;\n    }\n}\n"
	for _, c := range []struct {
		name, src, want string
	}{
		{"if_consteval", "void f() { if consteval { } }",
			"(translation_unit (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement (ERROR) (consteval_block_declaration (compound_statement)))))"},
		{"if_not_consteval", "void f() { if !consteval { } }",
			"(translation_unit (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement (ERROR) (consteval_block_declaration (compound_statement)))))"},
		{"bracket_then_bar", "[c]|",
			"(translation_unit (ERROR (structured_binding_declarator (identifier))))"},
		{"definitions_after_consteval", "void before() {}\n" + ce + "void after1() { f(); }\nvoid after2() {}\n",
			"(translation_unit (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement)) (function_definition (type_qualifier) (primitive_type) (function_declarator (identifier) (parameter_list (parameter_declaration (primitive_type) (identifier)))) (compound_statement (ERROR (consteval_block_declaration (compound_statement (return_statement (number_literal)))) (compound_literal_expression (type_identifier) (initializer_list (identifier) (ERROR (identifier))))))) (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement (expression_statement (call_expression (identifier) (argument_list))))) (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement)))"},
	} {
		t.Run(c.name, func(t *testing.T) {
			CcoreTestReset()
			p := ccoreRouteParser(lang)
			tree, err := p.Parse([]byte(c.src))
			if err != nil || tree == nil {
				t.Fatalf("Parse: %v", err)
			}
			defer tree.Release()
			if !CcoreTestFromCore(tree) {
				decl, _ := CcoreTestCounters()
				t.Fatalf("the core did not serve the parse; declines %v", decl)
			}
			if got := tree.ParseStopReason(); got != gts.ParseStopAccepted {
				t.Fatalf("stop reason %v, want accepted", got)
			}
			if end := tree.RootNode().EndByte(); int(end) != len(c.src) {
				t.Fatalf("root ends at %d of %d", end, len(c.src))
			}
			if !tree.RootNode().HasError() {
				t.Fatal("HasError is false; the grammar has no rule for this input and C reports an error")
			}
			if got := ccoreSExpr(tree, lang); got != c.want {
				t.Fatalf("tree\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

// A parser whose only observer is the logger is served by the core, which feeds the
// logger with its copy of C's log lines (C ts_parser_set_logger). The tree equals
// the tree of a parser without a logger, and a later request of the same pooled
// core parser sends nothing to the old logger.
func TestCcoreServesLoggerObserver(t *testing.T) {
	defer CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(20)
	plain, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Release()

	var lines []string
	var lexLines int
	p := ccoreRouteParser(lang)
	p.SetLogger(func(kind gts.ParserLogType, msg string) {
		lines = append(lines, msg)
		if kind == gts.ParserLogLex {
			lexLines++
		}
	})
	CcoreTestReset()
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	decl, fresh := CcoreTestCounters()
	if fresh != 1 || len(decl) != 0 {
		t.Fatalf("core served %d fresh parses, declines %v; want one served and no decline", fresh, decl)
	}
	if len(lines) == 0 || lexLines == 0 || lexLines == len(lines) {
		t.Fatalf("logger got %d lines, %d of them lex lines; want both kinds", len(lines), lexLines)
	}
	if ccoreWalkDigest(tree, lang) != ccoreWalkDigest(plain, lang) {
		t.Fatal("the logged parse differs from the parse without a logger")
	}

	// The logger is removed from the pooled core parser when the request ends.
	n := len(lines)
	p.SetLogger(nil)
	other, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	other.Release()
	if len(lines) != n {
		t.Fatalf("a later parse without a logger sent %d more lines", len(lines)-n)
	}

	// Ambiguity profile (internal/diag read-only hook) and GOT_PARSE_PROGRESS=1
	// are served by the core without falling back.
	for name, set := range map[string]func(*gts.Parser){
		"ambiguity profile": func(p *gts.Parser) { diag.SetParserAmbiguityProfile(p, diag.NewAmbiguityProfile()) },
	} {
		q := ccoreRouteParser(lang)
		set(q)
		CcoreTestReset()
		t2, err := q.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		decl2, fresh2 := CcoreTestCounters()
		if fresh2 != 1 || len(decl2) != 0 || !CcoreTestFromCore(t2) {
			t2.Release()
			t.Fatalf("%s: core served %d declines %v fromCore %t; want core served", name, fresh2, decl2, CcoreTestFromCore(t2))
		}
		if ccoreWalkDigest(t2, lang) != ccoreWalkDigest(plain, lang) {
			t2.Release()
			t.Fatalf("%s: observed parse differs from plain parse", name)
		}
		t2.Release()
	}

	// Verify GOT_PARSE_PROGRESS=1 also stays on the core.
	t.Run("GOT_PARSE_PROGRESS stays on core", func(t *testing.T) {
		t.Setenv("GOT_PARSE_PROGRESS", "1")
		ResetParseEnvConfigCacheForTests()
		defer ResetParseEnvConfigCacheForTests()
		q := ccoreRouteParser(lang)
		CcoreTestReset()
		t2, err := q.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer t2.Release()
		if decl2, fresh2 := CcoreTestCounters(); fresh2 != 1 || len(decl2) != 0 || !CcoreTestFromCore(t2) {
			t.Fatalf("GOT_PARSE_PROGRESS=1: served=%d declines=%v fromCore=%t; want core served", fresh2, decl2, CcoreTestFromCore(t2))
		}
	})

	// Verify internal/diag AmbiguityProfile receives real core fork/merge counts
	// on an ambiguous certified grammar, and that a pooled core parser drops the
	// observer once the request ends.
	cLang := ccoreRouteLang(t, "c")
	cSrc := []byte("int f(void) { T *x; return (a)(b); }\n")
	prof := diag.NewAmbiguityProfile()
	cp := ccoreRouteParser(cLang)
	diag.SetParserAmbiguityProfile(cp, prof)
	CcoreTestReset()
	cTree, err := cp.Parse(cSrc)
	if err != nil {
		t.Fatal(err)
	}
	cTree.Release()
	if declC, freshC := CcoreTestCounters(); freshC != 1 || len(declC) != 0 {
		t.Fatalf("c ambiguity profile: served=%d declines=%v; want core served", freshC, declC)
	}
	top := prof.SnapshotTop(10)
	var forks uint64
	for _, row := range top {
		forks += row.Forks
	}
	if len(top) == 0 || forks == 0 {
		t.Fatalf("c ambiguity profile recorded %d buckets / %d forks; want > 0", len(top), forks)
	}
	beforeHits := top[0].Hits
	diag.SetParserAmbiguityProfile(cp, nil)
	cTree2, err := cp.Parse(cSrc)
	if err != nil {
		t.Fatal(err)
	}
	cTree2.Release()
	if afterTop := prof.SnapshotTop(10); len(afterTop) != len(top) || afterTop[0].Hits != beforeHits {
		t.Fatalf("pooled core parser leaked ambiguity observer: hits %d -> %d", beforeHits, afterTop[0].Hits)
	}
}

// A step with a field waits for a later sibling only if C's cursor says one can fill the
// same field (can_have_later_siblings_with_this_field, C/tree_cursor.c:506-621, used at
// C/query.c:4296-4300). In Scala's `import a.b.c` the path identifiers sit in hidden
// wrapper nodes that each name the field once, so pinned C matches the first identifier of
// an import and no other. The route matched every identifier.
func TestCcoreQueryFieldStepWaitsOnlyWhereCursorAllows(t *testing.T) {
	defer CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "scala")
	src := []byte("package p\n\nimport scala.annotation.nowarn\nimport scala.collection.convert.JavaConverters\n")
	CcoreTestReset()
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if decl, fresh := CcoreTestCounters(); fresh != 1 || len(decl) != 0 {
		t.Fatalf("the core did not serve the parse: served %d, declines %v", fresh, decl)
	}
	q, err := gts.NewQuery("(import_declaration path: (identifier) @namespace)", lang)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	cursor := q.Exec(tree.RootNode(), lang, src)
	for {
		m, ok := cursor.NextMatch()
		if !ok {
			break
		}
		for _, c := range m.Captures {
			got = append(got, fmt.Sprintf("%s:%d-%d", c.Node.Text(src), c.Node.StartByte(), c.Node.EndByte()))
		}
	}
	// Pinned C 0.27.1 gives the first identifier of each import, nothing else.
	want := []string{"scala:18-23", "scala:49-54"}
	if !slices.Equal(got, want) {
		t.Fatalf("streaming cursor: captures %v, want %v", got, want)
	}
	// The non-streaming matcher (the one the highlighter runs) follows the same rule.
	var all []string
	for _, m := range q.Execute(tree) {
		for _, c := range m.Captures {
			all = append(all, fmt.Sprintf("%s:%d-%d", c.Node.Text(src), c.Node.StartByte(), c.Node.EndByte()))
		}
	}
	if !slices.Equal(all, want) {
		t.Fatalf("Execute: captures %v, want %v", all, want)
	}
}

// The progress callback is C's (TSParseOptions.progress_callback): the core calls it about
// every 100 operations with the byte offset and the error flag, and a true answer stops
// the parse as a raised cancellation flag does, with the callback not called again.
func TestCcoreProgressCallback(t *testing.T) {
	defer CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(400)

	t.Run("served by the core, never stops", func(t *testing.T) {
		var calls int
		var maxOff uint32
		p := ccoreRouteParser(lang)
		p.SetProgressCallback(func(s gts.ParseState) bool {
			calls++
			if s.CurrentByteOffset > maxOff {
				maxOff = s.CurrentByteOffset
			}
			if s.HasError {
				t.Error("clean source reported HasError")
			}
			return false
		})
		CcoreTestReset()
		tree, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		decl, fresh := CcoreTestCounters()
		if fresh != 1 || len(decl) != 0 {
			t.Fatalf("core served %d, declines %v; want one served", fresh, decl)
		}
		if calls < 5 || maxOff == 0 || int(maxOff) > len(src) {
			t.Fatalf("callback calls=%d max offset=%d of %d bytes", calls, maxOff, len(src))
		}
		if tree.ParseStopReason() != gts.ParseStopAccepted {
			t.Fatalf("stop reason %q", tree.ParseStopReason())
		}
	})

	t.Run("a true answer stops the parse", func(t *testing.T) {
		var calls int
		p := ccoreRouteParser(lang)
		p.SetProgressCallback(func(gts.ParseState) bool { calls++; return calls == 2 })
		CcoreTestReset()
		tree, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if calls != 2 {
			t.Fatalf("callback called %d times; want exactly 2 (no call after the true answer, none on the rerun)", calls)
		}
		if tree.ParseStopReason() != gts.ParseStopCancelled || !tree.ParseStoppedEarly() {
			t.Fatalf("stop reason %q early=%t; want cancelled", tree.ParseStopReason(), tree.ParseStoppedEarly())
		}
		decl, served := CcoreTestCounters()
		if served != 1 || len(decl) != 0 || !CcoreTestFromCore(tree) {
			t.Fatalf("served=%d declines=%v fromCore=%t; want core-served stop with no declines", served, decl, CcoreTestFromCore(tree))
		}
		if root := tree.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
			t.Fatalf("stopped tree root = %v; want empty ERROR root", root)
		}
		strict, serr := ccoreRouteParserWithProgress(lang, func(gts.ParseState) bool { return true }).ParseStrict(src)
		if strict != nil {
			defer strict.Release()
		}
		if serr == nil {
			t.Fatal("ParseStrict did not report the stop")
		}
	})

	t.Run("HasError follows C", func(t *testing.T) {
		// C/parser.c:1473-1481 recomputes self->has_error only at the end of
		// ts_parser__recover, after that recovery has pushed a skipped token:
		// the flag is then true only when EVERY stack version is in error, and
		// false when at least one version is not in error. The early returns in
		// ts_parser__recover (C/parser.c:1380, C/parser.c:1391, C/parser.c:1400
		// and C/parser.c:1411) leave self->has_error unchanged, so it holds the
		// value from the end of the last recovery that pushed a skipped token,
		// or false when no recovery in this parse has pushed a skipped token,
		// because C resets it in ts_parser_reset (C/parser.c:2122, called at
		// the exit of ts_parser_parse at C/parser.c:2254), so it is false at
		// the start of each parse, and the Go core does the same
		// (internal/ccore/parser.go:1022).
		// C/parser.c:1588 passes that flag to the progress callback
		// (parse_state.has_error).
		// C polls about every 100 operations, so after one stray closer the
		// flag is back to false long before the first callback once the next
		// token recovers; expecting a LATER callback to report HasError was
		// written against the old stale flag, not against C. The C differential
		// in cgo_harness (TestCcoreProgressHasErrorMatchesC) decides the exact
		// recordings; here assert only what the C rule implies without C.
		bad := append([]byte("}\n"), src...)
		var calls []gts.ParseState
		p := ccoreRouteParser(lang)
		p.SetProgressCallback(func(s gts.ParseState) bool { calls = append(calls, s); return false })
		tree, err := p.Parse(bad)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if !CcoreTestFromCore(tree) {
			t.Fatal("the Go core did not serve the error-tree witness")
		}
		if !tree.RootNode().HasError() {
			t.Fatal("the damaged source parsed clean")
		}
		// (i) No callback after the first 200 bytes reports HasError.
		for _, s := range calls {
			if s.CurrentByteOffset > 200 && s.HasError {
				t.Fatalf("single stray closer: callback at offset %d reported HasError after 200 bytes; want false, because the recovery that skipped the damaged token left a version that is not in error (C/parser.c:1473-1481, :1588); calls=%v", s.CurrentByteOffset, calls)
			}
		}
		// (ii) 300 stray closers: a callback inside the run reports HasError
		// (observed in the Go core: offsets 99, 199 and 299 with
		// HasError=true). Assert that witness.
		many := append([]byte(strings.Repeat("}", 300)+"\n"), src...)
		var calls2 []gts.ParseState
		p2 := ccoreRouteParser(lang)
		p2.SetProgressCallback(func(s gts.ParseState) bool { calls2 = append(calls2, s); return false })
		tree2, err := p2.Parse(many)
		if err != nil {
			t.Fatal(err)
		}
		defer tree2.Release()
		if !CcoreTestFromCore(tree2) {
			t.Fatal("the Go core did not serve the many-stray-closers witness")
		}
		if !tree2.RootNode().HasError() {
			t.Fatal("the many-stray-closers source parsed clean")
		}
		seenInRun := false
		for _, s := range calls2 {
			if s.CurrentByteOffset < 300 && s.HasError {
				seenInRun = true
				break
			}
		}
		if !seenInRun {
			t.Fatalf("many stray closers: no callback inside the first 300 bytes reported HasError; calls=%v", calls2)
		}
	})
}

func TestCcoreServesParseStopsDirectly(t *testing.T) {
	defer CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(400)

	cases := []struct {
		name  string
		setup func(*gts.Parser)
		want  gts.ParseStopReason
	}{
		{
			name: "cancelled before start",
			setup: func(p *gts.Parser) {
				flag := uint32(1)
				p.SetCancellationFlag(&flag)
			},
			want: gts.ParseStopCancelled,
		},
		{
			name: "memory budget 1B",
			setup: func(p *gts.Parser) {
				p.SetMemoryBudgetBytes(1)
			},
			want: gts.ParseStopMemoryBudget,
		},
		{
			name: "timeout 1us",
			setup: func(p *gts.Parser) {
				p.SetTimeoutMicros(1)
			},
			want: gts.ParseStopTimeout,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := src
			if tc.want == gts.ParseStopTimeout {
				in = ccoreJSONSource(5000)
			}
			p := ccoreRouteParser(lang)
			tc.setup(p)
			CcoreTestReset()
			tree, err := p.Parse(in)
			if err != nil || tree == nil {
				t.Fatalf("Parse: tree=%v err=%v", tree, err)
			}
			defer tree.Release()
			decl, served := CcoreTestCounters()
			if served != 1 || len(decl) != 0 || !CcoreTestFromCore(tree) {
				t.Fatalf("served=%d declines=%v fromCore=%t; want core-served stop", served, decl, CcoreTestFromCore(tree))
			}
			if tree.ParseStopReason() != tc.want || !tree.ParseStoppedEarly() {
				t.Fatalf("stop=%q early=%t, want %q", tree.ParseStopReason(), tree.ParseStoppedEarly(), tc.want)
			}
			root := tree.RootNode()
			if root == nil || !root.IsError() || !root.HasError() || root.StartByte() != 0 || root.EndByte() != 0 || root.ChildCount() != 0 {
				t.Fatalf("root=%v, want empty childless ERROR root", root)
			}
			if _, rows := bind.CompactRecords(tree, io.Discard); rows != 1 {
				t.Fatalf("CompactRecords rows = %d, want 1", rows)
			}
			// Copy and Edit stay safe on the stopped tree.
			cp := tree.Copy()
			if cp == nil || cp.ParseStopReason() != tc.want || !CcoreTestFromCore(cp) {
				t.Fatalf("Copy() lost stopped core state: %v", cp)
			}
			cp.Edit(gts.InputEdit{StartByte: 0, OldEndByte: 0, NewEndByte: 1})
			cp.Release()

			// ParseStrict wraps the core-served stop in ParseStoppedEarlyError.
			sp := ccoreRouteParser(lang)
			tc.setup(sp)
			strictTree, serr := sp.ParseStrict(in)
			if strictTree == nil {
				t.Fatal("ParseStrict returned nil tree")
			}
			defer strictTree.Release()
			var stoppedErr *gts.ParseStoppedEarlyError
			if !errors.As(serr, &stoppedErr) || stoppedErr.Reason != tc.want {
				t.Fatalf("ParseStrict err = %v, want %q", serr, tc.want)
			}
		})
	}

	// Clearing cancellation and reparsing unchanged source must not return the
	// prior stopped tree: it parses fresh on the core and accepts.
	flag := uint32(1)
	p := ccoreRouteParser(lang)
	p.SetCancellationFlag(&flag)
	stoppedTree, err := p.Parse(src)
	if err != nil || stoppedTree == nil || stoppedTree.ParseStopReason() != gts.ParseStopCancelled {
		t.Fatalf("initial cancelled parse: tree=%v err=%v", stoppedTree, err)
	}
	defer stoppedTree.Release()
	flag = 0
	CcoreTestReset()
	recovered, err := p.ParseIncremental(src, stoppedTree)
	if err != nil || recovered == nil {
		t.Fatalf("ParseIncremental after clearing cancel: tree=%v err=%v", recovered, err)
	}
	defer recovered.Release()
	if recovered == stoppedTree || recovered.ParseStopReason() != gts.ParseStopAccepted || recovered.RootNode().HasError() {
		t.Fatalf("ParseIncremental after clearing cancel returned stop=%q hasError=%t", recovered.ParseStopReason(), recovered.RootNode().HasError())
	}
	if decl, served := CcoreTestCounters(); served != 1 || len(decl) != 0 {
		t.Fatalf("recovery reparse: served=%d declines=%v; want core fresh parse", served, decl)
	}
}

func TestCcoreServesParseWorkLimits(t *testing.T) {
	defer CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(100)

	plain, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Release()

	// Generous limits accept cleanly on the core and echo the configured caps.
	high := gts.ParseWorkLimits{IterationLimit: 1 << 20, NodeLimit: 1 << 20}
	p := ccoreRouteParser(lang)
	p.SetParseWorkLimits(high)
	CcoreTestReset()
	tr, err := p.Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("high limits Parse: tree=%v err=%v", tr, err)
	}
	defer tr.Release()
	if decl, served := CcoreTestCounters(); served != 1 || len(decl) != 0 || !CcoreTestFromCore(tr) {
		t.Fatalf("high limits: served=%d declines=%v fromCore=%t", served, decl, CcoreTestFromCore(tr))
	}
	if rt := tr.ParseRuntime(); rt.StopReason != gts.ParseStopAccepted || rt.IterationLimit != high.IterationLimit || rt.NodeLimit != high.NodeLimit {
		t.Fatalf("high limits runtime: %+v", rt)
	}
	if ccoreWalkDigest(tr, lang) != ccoreWalkDigest(plain, lang) {
		t.Fatal("high limits tree differs from plain parse")
	}

	// IterationLimit and NodeLimit trip deterministically on the core.
	for _, tc := range []struct {
		name   string
		limits gts.ParseWorkLimits
		want   gts.ParseStopReason
	}{
		{"iteration limit", gts.ParseWorkLimits{IterationLimit: 5}, gts.ParseStopIterationLimit},
		{"node limit", gts.ParseWorkLimits{NodeLimit: 5}, gts.ParseStopNodeLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := ccoreRouteParser(lang)
			q.SetParseWorkLimits(tc.limits)
			CcoreTestReset()
			stopped, err := q.Parse(src)
			if err != nil || stopped == nil {
				t.Fatalf("Parse: tree=%v err=%v", stopped, err)
			}
			defer stopped.Release()
			if decl, served := CcoreTestCounters(); served != 1 || len(decl) != 0 || !CcoreTestFromCore(stopped) {
				t.Fatalf("served=%d declines=%v fromCore=%t", served, decl, CcoreTestFromCore(stopped))
			}
			if stopped.ParseStopReason() != tc.want || !stopped.ParseStoppedEarly() {
				t.Fatalf("stop=%q early=%t, want %q", stopped.ParseStopReason(), stopped.ParseStoppedEarly(), tc.want)
			}
			if root := stopped.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
				t.Fatalf("stopped root = %v, want empty ERROR root", root)
			}
			if _, rows := bind.CompactRecords(stopped, io.Discard); rows != 1 {
				t.Fatalf("CompactRecords rows = %d, want 1", rows)
			}
			strictTree, serr := q.ParseStrict(src)
			if strictTree != nil {
				defer strictTree.Release()
			}
			var se *gts.ParseStoppedEarlyError
			if !errors.As(serr, &se) || se.Reason != tc.want {
				t.Fatalf("ParseStrict err = %v, want %q", serr, tc.want)
			}
		})
	}

	// Clearing work limits restores normal parsing and pooled core parsers keep no prior caps.
	p.SetParseWorkLimits(gts.ParseWorkLimits{})
	clean, err := p.Parse(src)
	if err != nil || clean == nil || clean.ParseStopReason() != gts.ParseStopAccepted {
		t.Fatalf("after clearing limits: tree=%v err=%v", clean, err)
	}
	clean.Release()
}

func ccoreRouteParserWithProgress(lang *gts.Language, cb func(gts.ParseState) bool) *gts.Parser {
	p := ccoreRouteParser(lang)
	p.SetProgressCallback(cb)
	return p
}

// On a grammar the core does not serve, the callback is polled by the present engine.
func TestProgressCallbackPresentEngine(t *testing.T) {
	lang := ccoreRouteLang(t, "lua")
	src := []byte(strings.Repeat("local x = 1\n", 600))
	var calls int
	p := gts.NewParser(lang)
	p.SetProgressCallback(func(gts.ParseState) bool { calls++; return calls == 2 })
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if calls != 2 || tree.ParseStopReason() != gts.ParseStopCancelled {
		t.Fatalf("calls=%d stop=%q; want 2 calls and a cancelled parse", calls, tree.ParseStopReason())
	}
}

type streamSliceSource struct {
	tokens     []gts.Token
	eof        gts.Token
	idx        int
	nexts      int
	closes     int
	statesSeen []gts.StateID
	glrSeen    int
	repeatLast bool // misbehaving stream: keep returning tokens[len-1] forever
}

func (s *streamSliceSource) Next() gts.Token {
	s.nexts++
	if s.idx < len(s.tokens) {
		tok := s.tokens[s.idx]
		if !(s.repeatLast && s.idx == len(s.tokens)-1) {
			s.idx++
		}
		return tok
	}
	return s.eof
}

func (s *streamSliceSource) Close() { s.closes++ }

func (s *streamSliceSource) SetParserState(st gts.StateID) {
	s.statesSeen = append(s.statesSeen, st)
}

func (s *streamSliceSource) SetGLRStates(_ []gts.StateID) {
	s.glrSeen++
}

func runStreamWithTimeout(t *testing.T, timeout time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("stream TokenSource parse timed out after %v", timeout)
	}
}

// TestCcoreStreamTokenSourceEdgeCases covers PR-RC-3 ordinary caller
// TokenSource routing on internal/ccore with strict timeouts: empty input,
// no final newline, GLR ambiguity via GoTokenSource, invalid lookahead / error
// recovery, misbehaving zero-width/backwards/reversed/out-of-bounds streams,
// Missing and NoLookahead tokens, incremental edit (core:fresh + 0-alloc
// unchanged fast path), Close-once across all entry points, SetParserState,
// and included ranges.
func TestCcoreStreamTokenSourceEdgeCases(t *testing.T) {
	jsonLang := ccoreRouteLang(t, "json")
	sym := func(lang *gts.Language, name string) gts.Symbol {
		t.Helper()
		s, ok := lang.SymbolByName(name)
		if !ok {
			t.Fatalf("symbol %q not found in %s", name, lang.Name)
		}
		return s
	}

	t.Run("empty_input_and_empty_stream", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			for _, langName := range []string{"json", "python", "go"} {
				lang := ccoreRouteLang(t, langName)
				ts := &streamSliceSource{}
				CcoreTestReset()
				tree, err := gts.NewParser(lang).ParseWithTokenSourceStrict([]byte(""), ts)
				if err != nil || tree == nil {
					t.Fatalf("%s empty input: tree=%v err=%v", langName, tree, err)
				}
				defer tree.Release()
				served, scans := coreScanJavaCounts()
				if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
					t.Fatalf("%s empty: served=%d scans=%d nexts=%d closes=%d", langName, served, scans, ts.nexts, ts.closes)
				}
				if !CcoreTestFromCore(tree) {
					t.Fatalf("%s empty: tree not backed by core", langName)
				}
				if tree.ParseStopReason() != gts.ParseStopAccepted {
					t.Fatalf("%s empty: stop=%q, want accepted", langName, tree.ParseStopReason())
				}
			}
		})
	})

	t.Run("no_final_newline_and_state_callbacks", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			src := []byte("[1,2]")
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: sym(jsonLang, "["), StartByte: 0, EndByte: 1},
					{Symbol: sym(jsonLang, "number"), StartByte: 1, EndByte: 2},
					{Symbol: sym(jsonLang, ","), StartByte: 2, EndByte: 3},
					{Symbol: sym(jsonLang, "number"), StartByte: 3, EndByte: 4},
					{Symbol: sym(jsonLang, "]"), StartByte: 4, EndByte: 5},
				},
				eof: gts.Token{Symbol: 0, StartByte: 5, EndByte: 5},
			}
			CcoreTestReset()
			tree, err := gts.NewParser(jsonLang).ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("ParseWithTokenSourceStrict: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 || len(ts.statesSeen) == 0 {
				t.Fatalf("served=%d scans=%d nexts=%d closes=%d states=%d", served, scans, ts.nexts, ts.closes, len(ts.statesSeen))
			}
			want, err := gts.NewParser(jsonLang).ParseStrict(src)
			if err != nil || want == nil {
				t.Fatal(err)
			}
			defer want.Release()
			if ccoreWalkDigest(tree, jsonLang) != ccoreWalkDigest(want, jsonLang) {
				t.Fatalf("tree differs from DFA: got %s, want %s", tree.RootNode().SExpr(jsonLang), want.RootNode().SExpr(jsonLang))
			}
		})
	})

	t.Run("glr_ambiguity_go_token_source_and_no_final_newline", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			goLang := ccoreRouteLang(t, "go")
			src := []byte("package p\nfunc f() { _ = Foo[int](Foo[int](a)) }") // no final newline, GLR generic call
			ts, err := grammars.NewGoTokenSource(src, goLang)
			if err != nil {
				t.Fatal(err)
			}
			CcoreTestReset()
			tree, err := gts.NewParser(goLang).ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("GoTokenSource parse: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || !CcoreTestFromCore(tree) {
				t.Fatalf("GoTokenSource: served=%d scans=%d core=%v", served, scans, CcoreTestFromCore(tree))
			}
			if tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(src)) {
				t.Fatalf("GoTokenSource: hasError=%v end=%d/%d sexpr=%s", tree.RootNode().HasError(), tree.RootNode().EndByte(), len(src), tree.RootNode().SExpr(goLang))
			}
		})
	})

	t.Run("invalid_lookahead_and_recovery_never_uses_dfa", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			// Valid JSON bytes, invalid stream tokens -> must produce error tree via core stream.
			src := []byte("[1,2]")
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: sym(jsonLang, "{"), StartByte: 0, EndByte: 1},
					{Symbol: sym(jsonLang, ","), StartByte: 1, EndByte: 2},
					{Symbol: sym(jsonLang, ","), StartByte: 2, EndByte: 3},
					{Symbol: sym(jsonLang, "}"), StartByte: 3, EndByte: 5},
				},
				eof: gts.Token{Symbol: 0, StartByte: 5, EndByte: 5},
			}
			CcoreTestReset()
			tree, err := gts.NewParser(jsonLang).ParseWithTokenSource(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("invalid lookahead: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
				t.Fatalf("served=%d scans=%d nexts=%d closes=%d", served, scans, ts.nexts, ts.closes)
			}
			if !tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(src)) {
				t.Fatalf("expected error tree covering %d bytes, got hasError=%v end=%d", len(src), tree.RootNode().HasError(), tree.RootNode().EndByte())
			}
		})
	})

	t.Run("misbehaving_streams_terminate_cleanly", func(t *testing.T) {
		numSym := sym(jsonLang, "number")
		commaSym := sym(jsonLang, ",")
		cases := []struct {
			name string
			src  []byte
			ts   func() *streamSliceSource
		}{
			{
				name: "infinite_zero_width",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens:     []gts.Token{{Symbol: numSym, StartByte: 0, EndByte: 0}},
						repeatLast: true,
					}
				},
			},
			{
				name: "infinite_backwards",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens:     []gts.Token{{Symbol: numSym, StartByte: 0, EndByte: 1}},
						repeatLast: true,
					}
				},
			},
			{
				name: "reversed_and_oob_and_bad_symbol",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens: []gts.Token{
							{Symbol: numSym, StartByte: 2, EndByte: 1},           // reversed
							{Symbol: gts.Symbol(9999), StartByte: 2, EndByte: 3}, // invalid symbol
							{Symbol: commaSym, StartByte: 50, EndByte: 60},       // out of bounds
						},
					}
				},
			},
			{
				name: "missing_and_nolookahead",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens: []gts.Token{
							{Symbol: numSym, StartByte: 0, EndByte: 1},
							{Symbol: commaSym, StartByte: 1, EndByte: 1, Missing: true},
							{Symbol: 0, StartByte: 1, EndByte: 1, NoLookahead: true},
							{Symbol: numSym, StartByte: 1, EndByte: 3},
						},
						eof: gts.Token{Symbol: 0, StartByte: 3, EndByte: 3},
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				runStreamWithTimeout(t, 2*time.Second, func() {
					ts := tc.ts()
					CcoreTestReset()
					tree, err := gts.NewParser(jsonLang).ParseWithTokenSource(tc.src, ts)
					if err != nil || tree == nil || tree.RootNode() == nil {
						t.Fatalf("%s: tree=%v err=%v", tc.name, tree, err)
					}
					defer tree.Release()
					served, scans := coreScanJavaCounts()
					if served != 1 || scans != 0 || ts.closes != 1 || !CcoreTestFromCore(tree) {
						t.Fatalf("%s: served=%d scans=%d closes=%d core=%v", tc.name, served, scans, ts.closes, CcoreTestFromCore(tree))
					}
					if tree.RootNode().IsError() && !tree.RootNode().HasError() {
						t.Fatalf("%s: ERROR root has HasError()==false", tc.name)
					}
					if tree.RootNode().EndByte() > uint32(len(tc.src)) {
						t.Fatalf("%s: RootEndByte %d > len(src) %d", tc.name, tree.RootNode().EndByte(), len(tc.src))
					}
				})
			})
		}
	})

	t.Run("early_eof_strict_fails_closed", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			src := []byte("[1,2]")
			ts := &streamSliceSource{} // EOF at byte 0
			CcoreTestReset()
			tree, err := gts.NewParser(jsonLang).ParseWithTokenSourceStrict(src, ts)
			if tree == nil {
				t.Fatal("expected partial tree")
			}
			defer tree.Release()
			if !errors.Is(err, gts.ErrParseStoppedEarly) {
				t.Fatalf("err = %v, want ErrParseStoppedEarly", err)
			}
			rt := tree.ParseRuntime()
			if rt.StopReason != gts.ParseStopTokenSourceEOF || !rt.TokenSourceEOFEarly {
				t.Fatalf("StopReason=%q TokenSourceEOFEarly=%v", rt.StopReason, rt.TokenSourceEOFEarly)
			}
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.closes != 1 {
				t.Fatalf("served=%d scans=%d closes=%d", served, scans, ts.closes)
			}
		})
	})

	t.Run("incremental_edit_and_zero_alloc_unchanged_and_close_once", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			goLang := ccoreRouteLang(t, "go")
			src1 := []byte("package p\nvar x = 1\n")
			src2 := []byte("package p\nvar x = 2\n")
			p := gts.NewParser(goLang)

			makeGoStream := func(b []byte) *streamSliceSource {
				raw, err := grammars.NewGoTokenSource(b, goLang)
				if err != nil {
					t.Fatal(err)
				}
				var toks []gts.Token
				for {
					tok := raw.Next()
					if tok.Symbol == 0 {
						return &streamSliceSource{tokens: toks, eof: tok}
					}
					toks = append(toks, tok)
				}
			}

			// Fresh parse on stream.
			ts1 := makeGoStream(src1)
			CcoreTestReset()
			old, err := p.ParseWithTokenSourceStrict(src1, ts1)
			if err != nil || old == nil {
				t.Fatalf("fresh: %v", err)
			}
			defer old.Release()
			if served, scans := coreScanJavaCounts(); served != 1 || scans != 0 || ts1.closes != 1 {
				t.Fatalf("fresh: served=%d scans=%d closes=%d", served, scans, ts1.closes)
			}

			// Unchanged bytes with a distinct caller TokenSource must NOT silently
			// reuse old: arbitrary streams lack producer identity, so the new stream
			// must be read, closed once, and match a fresh parse with that stream.
			emptyTS := &streamSliceSource{}
			CcoreTestReset()
			reparseEmpty, err := p.ParseIncrementalWithTokenSource(src1, old, emptyTS)
			if err != nil || reparseEmpty == nil {
				t.Fatalf("distinct stream on unchanged bytes: %v", err)
			}
			defer reparseEmpty.Release()
			if reparseEmpty == old {
				t.Fatal("distinct caller stream unexpectedly reused old stream tree")
			}
			if served, scans := coreScanJavaCounts(); served != 1 || scans != 0 || emptyTS.nexts == 0 || emptyTS.closes != 1 {
				t.Fatalf("distinct stream: served=%d scans=%d nexts=%d closes=%d", served, scans, emptyTS.nexts, emptyTS.closes)
			}
			freshEmpty, err := p.ParseWithTokenSource(src1, &streamSliceSource{})
			if err != nil || freshEmpty == nil {
				t.Fatalf("fresh empty stream: %v", err)
			}
			defer freshEmpty.Release()
			if ccoreWalkDigest(reparseEmpty, goLang) != ccoreWalkDigest(freshEmpty, goLang) {
				t.Fatalf("distinct stream on unchanged bytes differs from fresh parse")
			}

			// Edited incremental reparse: core:fresh on stream, matches fresh parse.
			old.Edit(gts.InputEdit{
				StartByte: 18, OldEndByte: 19, NewEndByte: 19,
				StartPoint: gts.Point{Row: 1, Column: 8}, OldEndPoint: gts.Point{Row: 1, Column: 9}, NewEndPoint: gts.Point{Row: 1, Column: 9},
			})
			ts2 := makeGoStream(src2)
			CcoreTestReset()
			updated, profile, err := p.ParseIncrementalWithTokenSourceProfiled(src2, old, ts2)
			if err != nil || updated == nil {
				t.Fatalf("incremental profiled: %v", err)
			}
			defer updated.Release()
			_, fresh := CcoreTestCounters()
			_, incr := CcoreTestIncr()
			if fresh != 1 || incr != 0 || ts2.nexts == 0 || ts2.closes != 1 || !CcoreTestFromCore(updated) {
				t.Fatalf("edited stream: fresh=%d incr=%d nexts=%d closes=%d core=%v profile=%+v", fresh, incr, ts2.nexts, ts2.closes, CcoreTestFromCore(updated), profile)
			}
			want, err := p.ParseWithTokenSourceStrict(src2, makeGoStream(src2))
			if err != nil {
				t.Fatal(err)
			}
			defer want.Release()
			if ccoreWalkDigest(updated, goLang) != ccoreWalkDigest(want, goLang) {
				t.Fatalf("edited stream tree differs from fresh stream parse")
			}

			// Verify Close-once and core routing across every remaining strict/factory/option entry point.
			type entryCase struct {
				name string
				run  func(ts *streamSliceSource) (*gts.Tree, error)
			}
			entries := []entryCase{
				{"ParseWithTokenSource", func(ts *streamSliceSource) (*gts.Tree, error) { return p.ParseWithTokenSource(src2, ts) }},
				{"ParseWithTokenSourceStrict", func(ts *streamSliceSource) (*gts.Tree, error) { return p.ParseWithTokenSourceStrict(src2, ts) }},
				{"ParseWithTokenSourceFactory", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseWithTokenSourceFactory(src2, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseWithTokenSourceFactoryStrict", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseWithTokenSourceFactoryStrict(src2, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseIncrementalWithTokenSource", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSource(src2, old, ts)
				}},
				{"ParseIncrementalWithTokenSourceStrict", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSourceStrict(src2, old, ts)
				}},
				{"ParseIncrementalWithTokenSourceFactory", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSourceFactory(src2, old, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseIncrementalWithTokenSourceFactoryStrict", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSourceFactoryStrict(src2, old, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseWith_WithTokenSource", func(ts *streamSliceSource) (*gts.Tree, error) {
					res, err := p.ParseWith(src2, gts.WithTokenSource(ts))
					return res.Tree, err
				}},
			}
			for _, ec := range entries {
				ts := makeGoStream(src2)
				CcoreTestReset()
				tr, err := ec.run(ts)
				if err != nil || tr == nil {
					t.Fatalf("%s: err=%v tree=%v", ec.name, err, tr)
				}
				tr.Release()
				served, scans := coreScanJavaCounts()
				if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
					t.Fatalf("%s: served=%d scans=%d nexts=%d closes=%d", ec.name, served, scans, ts.nexts, ts.closes)
				}
			}
		})
	})

	t.Run("included_ranges_with_ordinary_stream", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			src := []byte("xx[1, 2]yy")
			ranges := []gts.Range{{StartByte: 2, EndByte: 8, StartPoint: gts.Point{Column: 2}, EndPoint: gts.Point{Column: 8}}}
			p := gts.NewParser(jsonLang)
			p.SetIncludedRanges(ranges)
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: sym(jsonLang, "number"), StartByte: 0, EndByte: 2}, // outside range -> filtered
					{Symbol: sym(jsonLang, "["), StartByte: 2, EndByte: 3},
					{Symbol: sym(jsonLang, "number"), StartByte: 3, EndByte: 4},
					{Symbol: sym(jsonLang, ","), StartByte: 4, EndByte: 5},
					{Symbol: sym(jsonLang, "number"), StartByte: 6, EndByte: 7},
					{Symbol: sym(jsonLang, "]"), StartByte: 7, EndByte: 8},
					{Symbol: sym(jsonLang, "number"), StartByte: 8, EndByte: 10}, // outside range -> EOF
				},
				eof: gts.Token{Symbol: 0, StartByte: 10, EndByte: 10},
			}
			CcoreTestReset()
			tree, err := p.ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("included ranges stream: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
				t.Fatalf("served=%d scans=%d nexts=%d closes=%d", served, scans, ts.nexts, ts.closes)
			}
			want, err := p.ParseStrict(src)
			if err != nil {
				t.Fatal(err)
			}
			defer want.Release()
			if ccoreWalkDigest(tree, jsonLang) != ccoreWalkDigest(want, jsonLang) {
				t.Fatalf("included ranges stream differs from DFA: got %s, want %s", tree.RootNode().SExpr(jsonLang), want.RootNode().SExpr(jsonLang))
			}
		})
	})
}

type handBuiltOrderScanner struct {
	tokSym gts.Symbol
	scans  *int
}

type handBuiltSliceScanner struct {
	handBuiltOrderScanner
	tags []string
}

type handBuiltEmbeddedIfaceScanner struct {
	gts.ExternalScanner
}

func (handBuiltOrderScanner) Create() any               { return nil }
func (handBuiltOrderScanner) Destroy(any)               {}
func (handBuiltOrderScanner) Serialize(any, []byte) int { return 0 }
func (handBuiltOrderScanner) Deserialize(any, []byte)   {}
func (s handBuiltOrderScanner) Scan(_ any, l *gts.ExternalLexer, valid []bool) bool {
	if s.scans != nil {
		*s.scans++
	}
	for l.Lookahead() == ' ' {
		l.Advance(true)
	}
	if len(valid) > 0 && valid[0] && l.Lookahead() == 'x' {
		l.Advance(false)
		l.MarkEnd()
		l.SetResultSymbol(s.tokSym)
		return true
	}
	return false
}

// TestCcoreServesHandBuiltLanguages proves minimal hand-built *Language structs
// (no blob identity) run on internal/ccore cleanly for both DFA and
// TokenSource-only grammars (even with LexStates == nil and LexModes == nil),
// that InitialState == 0 legacy test grammars decline cleanly without panicking,
// and that custom scanners wrapped in AdaptExternalScannerByExternalOrder bind
// and run on ccore.
func TestCcoreServesHandBuiltLanguages(t *testing.T) {
	// Grammar: root -> x | root x
	// Symbols: 0=end, 1=x, 2=root
	// States (InitialState=1, state 0=error):
	//   State 1: x -> shift 2, root -> goto 3
	//   State 2: EOF/x -> reduce root -> x (1 child)
	//   State 3: EOF -> accept, x -> shift 4
	//   State 4: EOF/x -> reduce root -> root x (2 children)
	makeHandBuilt := func(withLex bool) *gts.Language {
		lang := &gts.Language{
			Name:           "hand_built_x",
			SymbolCount:    3,
			TokenCount:     2,
			StateCount:     5,
			InitialState:   1,
			SymbolNames:    []string{"end", "x", "root"},
			SymbolMetadata: []gts.SymbolMetadata{{Name: "end"}, {Name: "x", Visible: true, Named: true}, {Name: "root", Visible: true, Named: true}},
			ParseActions: []gts.ParseActionEntry{
				{},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 1}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 4}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 2}}},
			},
			ParseTable: [][]uint16{
				{0, 0, 0},
				{0, 1, 3},
				{2, 2, 0},
				{3, 4, 0},
				{5, 5, 0},
			},
		}
		if withLex {
			lang.LexModes = make([]gts.LexMode, 5)
			lang.LexStates = []gts.LexState{
				{
					Default: -1,
					EOF:     -1,
					Transitions: []gts.LexTransition{
						{Lo: 'x', Hi: 'x', NextState: 1},
						{Lo: ' ', Hi: ' ', NextState: 2, Skip: true},
					},
				},
				{AcceptToken: 1, Default: -1, EOF: -1},
				{Skip: true, Default: -1, EOF: -1, Transitions: []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}},
			}
		}
		return lang
	}

	t.Run("dfa_hand_built", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			lang := makeHandBuilt(true)
			if _, ok := lang.GrammarBlobSHA256(); ok {
				t.Fatal("hand-built language unexpectedly has a blob SHA")
			}
			p := gts.NewParser(lang)
			for _, src := range [][]byte{[]byte(""), []byte("x"), []byte("x x x")} {
				CcoreTestReset()
				tree, err := p.Parse(src)
				if err != nil || tree == nil {
					t.Fatalf("Parse(%q): tree=%v err=%v", src, tree, err)
				}
				_, fresh := CcoreTestCounters()
				_, rows := bind.CompactRecords(tree, io.Discard)
				if fresh != 1 || rows == 0 || !CcoreTestFromCore(tree) {
					t.Fatalf("Parse(%q): fresh=%d rows=%d core=%v", src, fresh, rows, CcoreTestFromCore(tree))
				}
				if len(src) > 0 && (tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(src))) {
					t.Fatalf("Parse(%q): hasError=%v end=%d sexpr=%s", src, tree.RootNode().HasError(), tree.RootNode().EndByte(), tree.RootNode().SExpr(lang))
				}
				tree.Release()
			}

			// Incremental edit + 0-alloc unchanged reparse.
			src := []byte("x x x")
			old, err := p.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Release()
			allocs := testing.AllocsPerRun(20, func() {
				same, err := p.ParseIncremental(src, old)
				if err != nil || same != old {
					t.Fatalf("unchanged: tree=%v err=%v", same, err)
				}
				same.Release()
			})
			if allocs != 0 {
				t.Fatalf("unchanged reparse allocated %v allocs/op, want 0", allocs)
			}
			edited := []byte("x x x x")
			old.Edit(gts.InputEdit{
				StartByte: 5, OldEndByte: 5, NewEndByte: 7,
				StartPoint: gts.Point{Column: 5}, OldEndPoint: gts.Point{Column: 5}, NewEndPoint: gts.Point{Column: 7},
			})
			CcoreTestReset()
			next, err := p.ParseIncremental(edited, old)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			_, fresh := CcoreTestCounters()
			fb, incr := CcoreTestIncr()
			_, rows := bind.CompactRecords(next, io.Discard)
			if fresh != 1 || incr != 0 || fb["incr_not_certified"] != 1 || rows == 0 || !CcoreTestFromCore(next) {
				t.Fatalf("uncertified hand-built incremental: fresh=%d incr=%d fb=%v rows=%d core=%v", fresh, incr, fb, rows, CcoreTestFromCore(next))
			}
			freshWant, err := p.Parse(edited)
			if err != nil {
				t.Fatal(err)
			}
			defer freshWant.Release()
			if ccoreWalkDigest(next, lang) != ccoreWalkDigest(freshWant, lang) {
				t.Fatalf("uncertified hand-built incremental != fresh")
			}

			// Included ranges.
			rsrc := []byte("  x x  ")
			rp := gts.NewParser(lang)
			rp.SetIncludedRanges([]gts.Range{{StartByte: 2, EndByte: 5, StartPoint: gts.Point{Column: 2}, EndPoint: gts.Point{Column: 5}}})
			CcoreTestReset()
			rtree, err := rp.Parse(rsrc)
			if err != nil {
				t.Fatal(err)
			}
			defer rtree.Release()
			if _, fresh := CcoreTestCounters(); fresh != 1 || !CcoreTestFromCore(rtree) || rtree.RootNode().HasError() {
				t.Fatalf("included ranges: core=%v hasError=%v sexpr=%s", CcoreTestFromCore(rtree), rtree.RootNode().HasError(), rtree.RootNode().SExpr(lang))
			}
		})
	})

	t.Run("token_source_only_without_lex_tables", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			lang := makeHandBuilt(false) // LexStates == nil, LexModes == nil
			p := gts.NewParser(lang)
			src := []byte("x x")
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: 1, StartByte: 0, EndByte: 1, StartPoint: gts.Point{Column: 0}, EndPoint: gts.Point{Column: 1}},
					{Symbol: 1, StartByte: 2, EndByte: 3, StartPoint: gts.Point{Column: 2}, EndPoint: gts.Point{Column: 3}},
				},
				eof: gts.Token{Symbol: 0, StartByte: 3, EndByte: 3, StartPoint: gts.Point{Column: 3}, EndPoint: gts.Point{Column: 3}},
			}
			CcoreTestReset()
			tree, err := p.ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("ParseWithTokenSourceStrict: tree=%v err=%v", tree, err)
			}
			defer tree.Release()
			_, fresh := CcoreTestCounters()
			_, rows := bind.CompactRecords(tree, io.Discard)
			if fresh != 1 || rows == 0 || !CcoreTestFromCore(tree) || ts.closes != 1 {
				t.Fatalf("stream-only hand-built: fresh=%d rows=%d core=%v closes=%d", fresh, rows, CcoreTestFromCore(tree), ts.closes)
			}
			if tree.RootNode().HasError() || tree.RootNode().Type(lang) != "root" {
				t.Fatalf("unexpected tree: hasError=%v sexpr=%s", tree.RootNode().HasError(), tree.RootNode().SExpr(lang))
			}

			// Distinct stream on unchanged bytes must NOT silently reuse tree.
			other := &streamSliceSource{}
			CcoreTestReset()
			reparse, err := p.ParseIncrementalWithTokenSource(src, tree, other)
			if err != nil || reparse == nil {
				t.Fatalf("distinct stream on LexStates==nil language: tree=%v err=%v", reparse, err)
			}
			defer reparse.Release()
			if reparse == tree || other.nexts == 0 || other.closes != 1 {
				t.Fatalf("distinct stream: reused=%v nexts=%d closes=%d", reparse == tree, other.nexts, other.closes)
			}
		})
	})

	t.Run("initial_state_zero_declines_cleanly", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			lang := &gts.Language{
				Name:           "legacy_zero_state",
				SymbolCount:    3,
				TokenCount:     2,
				StateCount:     4,
				InitialState:   0,
				SymbolNames:    []string{"EOF", "x", "root"},
				SymbolMetadata: []gts.SymbolMetadata{{Name: "EOF"}, {Name: "x", Visible: true, Named: true}, {Name: "root", Visible: true, Named: true}},
				ParseActions: []gts.ParseActionEntry{
					{},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 1}}},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 1}}},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
				},
				ParseTable: [][]uint16{
					{0, 1, 3},
					{2, 2, 0},
					{4, 0, 0},
					{0, 0, 0},
				},
				LexModes: make([]gts.LexMode, 4),
				LexStates: []gts.LexState{
					{Default: -1, EOF: -1, Transitions: []gts.LexTransition{{Lo: 'x', Hi: 'x', NextState: 1}}},
					{AcceptToken: 1, Default: -1, EOF: -1},
				},
			}
			p := gts.NewParser(lang)
			src := []byte("x")
			CcoreTestReset()
			tree, err := p.Parse(src)
			if err == nil || tree != nil {
				if tree != nil {
					tree.Release()
				}
				t.Fatalf("InitialState=0 parse should fail cleanly: tree=%v err=%v", tree, err)
			}
			decl, fresh := CcoreTestCounters()
			if fresh != 0 || decl["no_binding"] == 0 {
				t.Fatalf("InitialState=0 should decline cleanly with no_binding: fresh=%d decl=%v", fresh, decl)
			}
		})
	})

	t.Run("custom_scanner_under_order_adapter", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			var scans int
			sourceLang := &gts.Language{
				SymbolNames:     []string{"end", "ext_x"},
				ExternalSymbols: []gts.Symbol{1},
				ExternalScanner: handBuiltOrderScanner{tokSym: 1, scans: &scans},
			}
			targetLang := makeHandBuilt(true)
			targetLang.SymbolNames[1] = "ext_x"
			targetLang.ExternalTokenCount = 1
			targetLang.ExternalSymbols = []gts.Symbol{1}
			targetLang.ExternalLexStates = [][]bool{{false}, {true}}
			for i := range targetLang.LexModes {
				targetLang.LexModes[i].ExternalLexState = 1
			}
			// Disable DFA recognition of 'x' so only the adapted custom external scanner matches it.
			targetLang.LexStates[0].Transitions = []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}
			adapted, ok := gts.AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
			if !ok || adapted == nil {
				t.Fatal("AdaptExternalScannerByExternalOrder failed")
			}
			targetLang.ExternalScanner = adapted

			p := gts.NewParser(targetLang)
			CcoreTestReset()
			tree, err := p.Parse([]byte("x x"))
			if err != nil || tree == nil {
				t.Fatalf("Parse with order-adapted custom scanner: tree=%v err=%v", tree, err)
			}
			defer tree.Release()
			_, fresh := CcoreTestCounters()
			_, rows := bind.CompactRecords(tree, io.Discard)
			if fresh != 1 || rows == 0 || !CcoreTestFromCore(tree) || scans == 0 {
				t.Fatalf("adapted custom scanner: fresh=%d rows=%d core=%v scans=%d", fresh, rows, CcoreTestFromCore(tree), scans)
			}
			if tree.RootNode().HasError() || tree.RootNode().EndByte() != 3 {
				t.Fatalf("unexpected tree: hasError=%v end=%d sexpr=%s", tree.RootNode().HasError(), tree.RootNode().EndByte(), tree.RootNode().SExpr(targetLang))
			}
		})
	})

	t.Run("embedded_noncomparable_scanner_parses_and_reparses", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			var scans int
			lang := makeHandBuilt(true)
			lang.SymbolNames[1] = "ext_x"
			lang.ExternalTokenCount = 1
			lang.ExternalSymbols = []gts.Symbol{1}
			lang.ExternalLexStates = [][]bool{{false}, {true}}
			for i := range lang.LexModes {
				lang.LexModes[i].ExternalLexState = 1
			}
			lang.LexStates[0].Transitions = []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}
			lang.ExternalScanner = handBuiltEmbeddedIfaceScanner{
				ExternalScanner: handBuiltSliceScanner{
					handBuiltOrderScanner: handBuiltOrderScanner{tokSym: 1, scans: &scans},
					tags:                  []string{"noncomparable"},
				},
			}

			p := gts.NewParser(lang)
			CcoreTestReset()
			first, err := p.Parse([]byte("x x"))
			if err != nil || first == nil || first.RootNode().HasError() || !CcoreTestFromCore(first) {
				t.Fatalf("first parse: tree=%v err=%v core=%v", first, err, first != nil && CcoreTestFromCore(first))
			}
			defer first.Release()

			// Second parse hits cached lang.ccoreTables -> ccoreScannerMatches.
			CcoreTestReset()
			second, err := p.Parse([]byte("x x x"))
			if err != nil || second == nil || second.RootNode().HasError() || !CcoreTestFromCore(second) {
				t.Fatalf("second parse: tree=%v err=%v core=%v", second, err, second != nil && CcoreTestFromCore(second))
			}
			defer second.Release()

			// Incremental edit + reparse must not panic or deadlock.
			first.Edit(gts.InputEdit{
				StartByte: 3, OldEndByte: 3, NewEndByte: 5,
				StartPoint: gts.Point{Column: 3}, OldEndPoint: gts.Point{Column: 3}, NewEndPoint: gts.Point{Column: 5},
			})
			CcoreTestReset()
			incrTree, err := p.ParseIncremental([]byte("x x x"), first)
			if err != nil || incrTree == nil || incrTree.RootNode().HasError() || !CcoreTestFromCore(incrTree) {
				t.Fatalf("incremental parse: tree=%v err=%v core=%v", incrTree, err, incrTree != nil && CcoreTestFromCore(incrTree))
			}
			defer incrTree.Release()
			if scans == 0 {
				t.Fatal("expected embedded custom scanner Scan to run")
			}
		})
	})
}

// TestCcoreNoEditIsolatesStreamAndDFA verifies that the no-edit fast path
// never lets a custom TokenSource stream tree satisfy an ordinary DFA or
// table-v1 provider parse, never reuses one caller stream's tree for a
// different caller stream on identical bytes, and preserves 0-alloc no-edit
// reuse for DFA -> DFA and certified table-v1 provider -> provider requests.
func TestCcoreNoEditIsolatesStreamAndDFA(t *testing.T) {
	jsonLang := ccoreRouteLang(t, "json")
	sym := func(lang *gts.Language, name string) gts.Symbol {
		t.Helper()
		s, ok := lang.SymbolByName(name)
		if !ok {
			t.Fatalf("symbol %q not found", name)
		}
		return s
	}

	t.Run("stream_tree_never_satisfies_dfa_no_edit", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			src := []byte("[1,2]")
			p := gts.NewParser(jsonLang)
			// Custom stream emits a single number token over "[1,2]", producing a
			// completely different tree than the JSON DFA.
			streamA := &streamSliceSource{
				tokens: []gts.Token{{Symbol: sym(jsonLang, "number"), StartByte: 0, EndByte: 5}},
				eof:    gts.Token{Symbol: 0, StartByte: 5, EndByte: 5},
			}
			streamTree, err := p.ParseWithTokenSource(src, streamA)
			if err != nil || streamTree == nil {
				t.Fatalf("stream parse: %v", err)
			}
			defer streamTree.Release()

			wantDFA, err := p.Parse(src)
			if err != nil || wantDFA == nil {
				t.Fatalf("fresh DFA parse: %v", err)
			}
			defer wantDFA.Release()
			if ccoreWalkDigest(streamTree, jsonLang) == ccoreWalkDigest(wantDFA, jsonLang) {
				t.Fatal("setup: custom stream tree matches DFA tree; test would prove nothing")
			}

			// ParseIncremental without edits must NOT reuse streamTree for DFA.
			CcoreTestReset()
			gotDFA, err := p.ParseIncremental(src, streamTree)
			if err != nil || gotDFA == nil {
				t.Fatalf("ParseIncremental after stream: %v", err)
			}
			defer gotDFA.Release()
			_, fresh := CcoreTestCounters()
			_, incr := CcoreTestIncr()
			if gotDFA == streamTree || fresh != 1 || incr != 0 {
				t.Fatalf("DFA no-edit after stream: reused=%v fresh=%d incr=%d, want false, 1, 0",
					gotDFA == streamTree, fresh, incr)
			}
			if ccoreWalkDigest(gotDFA, jsonLang) != ccoreWalkDigest(wantDFA, jsonLang) {
				t.Fatalf("DFA no-edit after stream != fresh DFA:\n  got:  %s\n  want: %s",
					gotDFA.RootNode().SExpr(jsonLang), wantDFA.RootNode().SExpr(jsonLang))
			}

			// ParseIncrementalProfiled without edits must also match fresh DFA.
			CcoreTestReset()
			gotProf, _, err := p.ParseIncrementalProfiled(src, streamTree)
			if err != nil || gotProf == nil {
				t.Fatalf("ParseIncrementalProfiled after stream: %v", err)
			}
			defer gotProf.Release()
			if gotProf == streamTree || ccoreWalkDigest(gotProf, jsonLang) != ccoreWalkDigest(wantDFA, jsonLang) {
				t.Fatalf("DFA profiled no-edit after stream reused or diverged")
			}
		})
	})

	t.Run("stream_tree_never_satisfies_provider_no_edit", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			cLang := ccoreRouteLang(t, "c")
			src := []byte("int x = 1;\n")
			p := gts.NewParser(cLang)
			// Emit an accepted, full-span, error-free C expression_statement over
			// "int x = 1;\n" (different AST than DFA's declaration) so base
			// ccoreUnchangedTreeAllowedFor would NOT reject it as stopped-early.
			altStream := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: sym(cLang, "number_literal"), StartByte: 0, EndByte: 9, StartPoint: gts.Point{Column: 0}, EndPoint: gts.Point{Column: 9}},
					{Symbol: sym(cLang, ";"), StartByte: 9, EndByte: 10, StartPoint: gts.Point{Column: 9}, EndPoint: gts.Point{Column: 10}},
				},
				eof: gts.Token{Symbol: 0, StartByte: 11, EndByte: 11, StartPoint: gts.Point{Row: 1, Column: 0}, EndPoint: gts.Point{Row: 1, Column: 0}},
			}
			streamOld, err := p.ParseWithTokenSourceStrict(src, altStream)
			if err != nil || streamOld == nil {
				t.Fatalf("full-span stream parse: %v", err)
			}
			defer streamOld.Release()
			if streamOld.ParseStoppedEarly() || streamOld.RootNode().HasError() || streamOld.ParseStopReason() != gts.ParseStopAccepted {
				t.Fatalf("setup: streamOld must be accepted and clean, got stopped=%v err=%v reason=%q",
					streamOld.ParseStoppedEarly(), streamOld.RootNode().HasError(), streamOld.ParseStopReason())
			}

			want, err := p.Parse(src)
			if err != nil || want == nil {
				t.Fatalf("fresh C parse: %v", err)
			}
			defer want.Release()
			if ccoreWalkDigest(streamOld, cLang) == ccoreWalkDigest(want, cLang) {
				t.Fatal("setup: full-span stream tree matches DFA tree; test would prove nothing")
			}

			CcoreTestReset()
			got, err := p.ParseIncrementalWithTokenSource(src, streamOld, grammars.NewCTokenSourceOrEOF(src, cLang))
			if err != nil || got == nil {
				t.Fatalf("provider no-edit after stream: %v", err)
			}
			defer got.Release()
			if got == streamOld || ccoreWalkDigest(got, cLang) != ccoreWalkDigest(want, cLang) {
				t.Fatalf("table-v1 provider no-edit reused stream tree or diverged from fresh C parse")
			}
		})
	})

	t.Run("provider_no_edit_remains_zero_alloc", func(t *testing.T) {
		cLang := ccoreRouteLang(t, "c")
		src := []byte("int x = 1;\n")
		p := gts.NewParser(cLang)
		old, err := p.ParseWithTokenSource(src, grammars.NewCTokenSourceOrEOF(src, cLang))
		if err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		// Use a non-pooled marked table-v1 source so repeating Close() inside
		// testing.AllocsPerRun never returns a pooled *cTokenSource to
		// cTokenSourcePool multiple times.
		probe := &scanProbe{}
		noEditTS := NewCoreScanTokenSource(probe, cLang, src)
		allocs := testing.AllocsPerRun(50, func() {
			same, err := p.ParseIncrementalWithTokenSource(src, old, noEditTS)
			if err != nil || same != old {
				t.Fatalf("provider no-edit: same=%v err=%v", same == old, err)
			}
			same.Release()
		})
		if allocs != 0 {
			t.Fatalf("table-v1 provider no-edit allocated %v allocs/op, want 0", allocs)
		}
		if probe.next != 0 {
			t.Fatalf("table-v1 provider no-edit read fallback %d times, want 0", probe.next)
		}
		if probe.closed == 0 {
			t.Fatal("table-v1 provider no-edit did not close source")
		}
	})

	t.Run("distinct_custom_streams_on_identical_bytes_never_alias", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			src := []byte("[1,2]")
			p := gts.NewParser(jsonLang)
			streamA := &streamSliceSource{
				tokens: []gts.Token{{Symbol: sym(jsonLang, "number"), StartByte: 0, EndByte: 5}},
				eof:    gts.Token{Symbol: 0, StartByte: 5, EndByte: 5},
			}
			treeA, err := p.ParseWithTokenSource(src, streamA)
			if err != nil || treeA == nil {
				t.Fatalf("streamA parse: %v", err)
			}
			defer treeA.Release()

			makeStreamB := func() *streamSliceSource {
				return &streamSliceSource{
					tokens: []gts.Token{
						{Symbol: sym(jsonLang, "["), StartByte: 0, EndByte: 1},
						{Symbol: sym(jsonLang, "number"), StartByte: 1, EndByte: 2},
						{Symbol: sym(jsonLang, ","), StartByte: 2, EndByte: 3},
						{Symbol: sym(jsonLang, "number"), StartByte: 3, EndByte: 4},
						{Symbol: sym(jsonLang, "]"), StartByte: 4, EndByte: 5},
					},
					eof: gts.Token{Symbol: 0, StartByte: 5, EndByte: 5},
				}
			}
			streamB := makeStreamB()
			CcoreTestReset()
			gotB, err := p.ParseIncrementalWithTokenSource(src, treeA, streamB)
			if err != nil || gotB == nil {
				t.Fatalf("streamB incremental parse: %v", err)
			}
			defer gotB.Release()
			if gotB == treeA || streamB.nexts == 0 || streamB.closes != 1 {
				t.Fatalf("streamB: reused=%v nexts=%d closes=%d", gotB == treeA, streamB.nexts, streamB.closes)
			}
			wantB, err := p.ParseWithTokenSource(src, makeStreamB())
			if err != nil || wantB == nil {
				t.Fatalf("fresh streamB parse: %v", err)
			}
			defer wantB.Release()
			if ccoreWalkDigest(gotB, jsonLang) != ccoreWalkDigest(wantB, jsonLang) {
				t.Fatalf("streamB incremental != fresh streamB:\n  got:  %s\n  want: %s",
					gotB.RootNode().SExpr(jsonLang), wantB.RootNode().SExpr(jsonLang))
			}
		})
	})

	t.Run("dfa_no_edit_remains_zero_alloc", func(t *testing.T) {
		src := []byte(`{"a": [1, 2, 3], "b": true}` + "\n")
		p := gts.NewParser(jsonLang)
		old, err := p.Parse(src)
		if err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		allocs := testing.AllocsPerRun(50, func() {
			same, err := p.ParseIncremental(src, old)
			if err != nil || same != old {
				t.Fatalf("DFA no-edit: same=%v err=%v", same == old, err)
			}
			same.Release()
		})
		if allocs != 0 {
			t.Fatalf("DFA no-edit allocated %v allocs/op, want 0", allocs)
		}
	})
}

// TestCcoreUncertifiedAndModifiedConfigsUseFreshIncremental enforces D8:
// uncertified custom languages and modified copies of certified languages
// fall back to core:fresh (incr_not_certified) on incremental edits while
// unmodified certified languages keep certified incremental reuse.
func TestCcoreUncertifiedAndModifiedConfigsUseFreshIncremental(t *testing.T) {
	jsonLang := ccoreRouteLang(t, "json")
	src := []byte(`{"alpha": 100, "beta": [1, 2, 3]}` + "\n")
	edited, edit := ccoreInsert(src, 10, ' ')

	checkFresh := func(t *testing.T, lang *gts.Language, label string) {
		t.Helper()
		p := gts.NewParser(lang)
		old, err := p.Parse(src)
		if err != nil || old == nil {
			t.Fatalf("%s initial parse: %v", label, err)
		}
		defer old.Release()
		old.Edit(edit)
		CcoreTestReset()
		next, err := p.ParseIncremental(edited, old)
		if err != nil || next == nil {
			t.Fatalf("%s incremental parse: %v", label, err)
		}
		defer next.Release()
		_, fresh := CcoreTestCounters()
		fb, incr := CcoreTestIncr()
		if fresh != 1 || incr != 0 || fb["incr_not_certified"] != 1 {
			t.Fatalf("%s: fresh=%d incr=%d fb=%v, want fresh=1 incr=0 incr_not_certified=1", label, fresh, incr, fb)
		}
		want, err := p.Parse(edited)
		if err != nil || want == nil {
			t.Fatalf("%s fresh parse: %v", label, err)
		}
		defer want.Release()
		if ccoreWalkDigest(next, lang) != ccoreWalkDigest(want, lang) {
			t.Fatalf("%s: incremental tree differs from fresh parse", label)
		}
	}

	t.Run("uncertified_copy", func(t *testing.T) {
		checkFresh(t, ccoreUncertifiedJSONLanguage(t), "uncertified_copy")
	})

	t.Run("modified_certified_config", func(t *testing.T) {
		mod := ccoreCopyLanguage(jsonLang)
		mod.SymbolNames = append([]string(nil), jsonLang.SymbolNames...)
		// Rename an internal symbol so configHash differs from json's certificate.
		for i, name := range mod.SymbolNames {
			if name == "pair" {
				mod.SymbolNames[i] = "pair_custom"
				break
			}
		}
		checkFresh(t, mod, "modified_certified_config")
	})

	t.Run("certified_unmodified_keeps_incr", func(t *testing.T) {
		p := gts.NewParser(jsonLang)
		old, err := p.Parse(src)
		if err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		old.Edit(edit)
		CcoreTestReset()
		next, err := p.ParseIncremental(edited, old)
		if err != nil || next == nil {
			t.Fatal(err)
		}
		defer next.Release()
		_, fresh := CcoreTestCounters()
		fb, incr := CcoreTestIncr()
		if incr != 1 || fresh != 0 || fb["incr_not_certified"] != 0 {
			t.Fatalf("certified json: fresh=%d incr=%d fb=%v, want fresh=0 incr=1 incr_not_certified=0", fresh, incr, fb)
		}
	})
}

// TestCcorePooledScannerDropsDocumentSliceAfterRelease verifies end-to-end that
// a live/pooled ccore.Parser for an external-scanner language (Python) does not
// retain the last parsed document backing array after Tree.Release() / Reset().
func TestCcorePooledScannerDropsDocumentSliceAfterRelease(t *testing.T) {
	pyLang := ccoreRouteLang(t, "python")
	cfg, err := bind.Config(pyLang)
	if err != nil {
		t.Fatal(err)
	}
	cp, err := ccore.NewParser(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reclaimed := make(chan struct{}, 1)
	func() {
		// Allocate a large buffer so it lives cleanly on the Go heap.
		doc := make([]byte, 256*1024)
		prefix := "def f(x):\n    return x + 1\n"
		copy(doc, prefix)
		for i := len(prefix); i < len(doc); i++ {
			doc[i] = ' '
		}
		doc[len(doc)-1] = '\n'
		runtime.SetFinalizer(&doc[0], func(*byte) {
			select {
			case reclaimed <- struct{}{}:
			default:
			}
		})
		ct, stop := cp.Parse(doc)
		if stop != "" || ct == nil || ct.Root() == 0 {
			t.Fatalf("Python core parse: stop=%q tree=%v", stop, ct)
		}
		ct.Release()
		cp.Reset()
	}()
	// Keep cp strongly live (modeling a pooled parser that survives GC) and
	// prove its scanner hook no longer retains doc.
	for i := 0; i < 8; i++ {
		runtime.GC()
		select {
		case <-reclaimed:
			runtime.KeepAlive(cp)
			return
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	runtime.KeepAlive(cp)
	t.Fatal("document backing array was not reclaimed while parser remained live; scanner still retains document slice")
}

// TestCcoreBindConfigExternalSymbolsWithAndWithoutScanner verifies that
// bind.Config uses the same unified scanner builder as first bind and pool
// refill: both absent-scanner (no-op hook) and supplied-scanner external-symbol
// grammars bind cleanly into ccore.NewParser and parse input.
func TestCcoreBindConfigExternalSymbolsWithAndWithoutScanner(t *testing.T) {
	makeExtLang := func(sc gts.ExternalScanner) *gts.Language {
		return &gts.Language{
			Name:               "bind_config_ext_test",
			SymbolCount:        4,
			TokenCount:         3,
			StateCount:         5,
			InitialState:       1,
			ExternalTokenCount: 1,
			ExternalSymbols:    []gts.Symbol{2},
			ExternalLexStates:  [][]bool{{false}, {true}},
			ExternalScanner:    sc,
			SymbolNames:        []string{"end", "a", "ext_x", "root"},
			SymbolMetadata: []gts.SymbolMetadata{
				{Name: "end"},
				{Name: "a", Visible: true, Named: true},
				{Name: "ext_x", Visible: true, Named: true},
				{Name: "root", Visible: true, Named: true},
			},
			ParseActions: []gts.ParseActionEntry{
				{},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 3, ChildCount: 1}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 4}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 3, ChildCount: 2}}},
			},
			ParseTable: [][]uint16{
				{0, 0, 0, 0},
				{0, 1, 1, 3},
				{2, 2, 2, 0},
				{3, 4, 4, 0},
				{5, 5, 5, 0},
			},
			LexModes: []gts.LexMode{
				{},
				{ExternalLexState: 1},
				{ExternalLexState: 1},
				{ExternalLexState: 1},
				{ExternalLexState: 1},
			},
			LexStates: []gts.LexState{
				{
					Default: -1,
					EOF:     -1,
					Transitions: []gts.LexTransition{
						{Lo: 'a', Hi: 'a', NextState: 1},
						{Lo: ' ', Hi: ' ', NextState: 2, Skip: true},
					},
				},
				{AcceptToken: 1, Default: -1, EOF: -1},
				{Skip: true, Default: -1, EOF: -1, Transitions: []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}},
			},
		}
	}

	t.Run("absent_scanner_installs_noop_hook", func(t *testing.T) {
		lang := makeExtLang(nil)
		cfg, err := bind.Config(lang)
		if err != nil {
			t.Fatalf("bind.Config(absent scanner): %v", err)
		}
		if cfg.Scanner == nil {
			t.Fatal("bind.Config left Scanner == nil for ExternalSymbols > 0")
		}
		cp, err := ccore.NewParser(cfg)
		if err != nil {
			t.Fatalf("ccore.NewParser(bind.Config): %v", err)
		}
		ct, stop := cp.Parse([]byte("a a"))
		if stop != "" || ct == nil || ct.Root() == 0 {
			t.Fatalf("ccore.Parse: stop=%q tree=%v", stop, ct)
		}
		ct.Release()
	})

	t.Run("supplied_scanner_is_invoked", func(t *testing.T) {
		var scans int
		lang := makeExtLang(handBuiltOrderScanner{tokSym: 2, scans: &scans})
		cfg, err := bind.Config(lang)
		if err != nil {
			t.Fatalf("bind.Config(supplied scanner): %v", err)
		}
		cp, err := ccore.NewParser(cfg)
		if err != nil {
			t.Fatalf("ccore.NewParser(bind.Config): %v", err)
		}
		ct, stop := cp.Parse([]byte("x x"))
		if stop != "" || ct == nil || ct.Root() == 0 {
			t.Fatalf("ccore.Parse: stop=%q tree=%v", stop, ct)
		}
		if ct.Reader().ErrorCost(ct.Root()) != 0 || scans == 0 {
			t.Fatalf("supplied scanner: errorCost=%d scans=%d", ct.Reader().ErrorCost(ct.Root()), scans)
		}
		ct.Release()
	})
}

type flakyCreateScanner struct {
	tokSym     gts.Symbol
	failOnce   atomic.Bool
	failAlways atomic.Bool
	reenter    atomic.Bool
	reenterFn  func()
	creates    atomic.Int64
	destroys   atomic.Int64
}

func (s *flakyCreateScanner) Create() any {
	s.creates.Add(1)
	if s.failAlways.Load() || s.failOnce.Swap(false) {
		panic("transient create panic")
	}
	if s.reenter.Swap(false) && s.reenterFn != nil {
		s.reenterFn()
	}
	return struct{}{}
}
func (s *flakyCreateScanner) Destroy(any)               { s.destroys.Add(1) }
func (s *flakyCreateScanner) Serialize(any, []byte) int { return 0 }
func (s *flakyCreateScanner) Deserialize(any, []byte)   {}
func (s *flakyCreateScanner) Scan(_ any, l *gts.ExternalLexer, valid []bool) bool {
	for l.Lookahead() == ' ' {
		l.Advance(true)
	}
	if len(valid) > 0 && valid[0] && l.Lookahead() == 'x' {
		l.Advance(false)
		l.MarkEnd()
		l.SetResultSymbol(s.tokSym)
		return true
	}
	return false
}

// TestCcoreScannerCallbacksOutsideBindOnce verifies that user scanner
// callbacks run outside per-language bindOnce.Do: a panic in Create() does not
// poison table initialization for later parses, and synchronous re-entry into
// Parse on the same language does not deadlock.
func TestCcoreScannerCallbacksOutsideBindOnce(t *testing.T) {
	makeLang := func(sc gts.ExternalScanner) *gts.Language {
		return &gts.Language{
			Name:               "bind_once_isolation_test",
			SymbolCount:        3,
			TokenCount:         2,
			StateCount:         5,
			InitialState:       1,
			ExternalTokenCount: 1,
			ExternalSymbols:    []gts.Symbol{1},
			ExternalLexStates:  [][]bool{{false}, {true}},
			ExternalScanner:    sc,
			SymbolNames:        []string{"end", "x", "root"},
			SymbolMetadata: []gts.SymbolMetadata{
				{Name: "end"},
				{Name: "x", Visible: true, Named: true},
				{Name: "root", Visible: true, Named: true},
			},
			ParseActions: []gts.ParseActionEntry{
				{},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 1}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 4}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 2}}},
			},
			ParseTable: [][]uint16{
				{0, 0, 0},
				{0, 1, 3},
				{2, 2, 0},
				{3, 4, 0},
				{5, 5, 0},
			},
			LexModes: []gts.LexMode{
				{},
				{ExternalLexState: 1},
				{ExternalLexState: 1},
				{ExternalLexState: 1},
				{ExternalLexState: 1},
			},
			LexStates: []gts.LexState{
				{Default: -1, EOF: -1, Transitions: []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 1, Skip: true}}},
				{Skip: true, Default: -1, EOF: -1, Transitions: []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 1, Skip: true}}},
			},
		}
	}

	t.Run("panic_in_create_does_not_poison_table_init", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			sc := &flakyCreateScanner{tokSym: 1}
			sc.failOnce.Store(true)
			lang := makeLang(sc)
			p := gts.NewParser(lang)

			// First parse triggers Create() panic; must fail cleanly without poisoning bindOnce.
			tree1, err1 := p.Parse([]byte("x"))
			if err1 == nil || tree1 != nil {
				if tree1 != nil {
					tree1.Release()
				}
				t.Fatalf("first parse should return error from Create() panic, got tree=%v err=%v", tree1 != nil, err1)
			}

			// Subsequent parses on the exact same *Language (including empty input and
			// input without a final newline) must succeed cleanly.
			for _, src := range [][]byte{[]byte(""), []byte("x"), []byte("x x")} {
				tree, err := p.Parse(src)
				if err != nil || tree == nil {
					t.Fatalf("post-panic Parse(%q): tree=%v err=%v", src, tree != nil, err)
				}
				if len(src) > 0 && (tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(src))) {
					t.Fatalf("post-panic Parse(%q): hasError=%v end=%d", src, tree.RootNode().HasError(), tree.RootNode().EndByte())
				}
				tree.Release()
			}
		})
	})

	t.Run("reentrant_create_does_not_deadlock", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			sc := &flakyCreateScanner{tokSym: 1}
			sc.reenter.Store(true)
			lang := makeLang(sc)
			var innerErr error
			sc.reenterFn = func() {
				var tr *gts.Tree
				tr, innerErr = gts.NewParser(lang).Parse([]byte("x"))
				if tr != nil {
					tr.Release()
				}
			}
			tree, err := gts.NewParser(lang).Parse([]byte("x x"))
			if err != nil || tree == nil || innerErr != nil {
				t.Fatalf("reentrant parse: err=%v innerErr=%v tree=%v", err, innerErr, tree != nil)
			}
			defer tree.Release()
			if tree.RootNode().HasError() || tree.RootNode().EndByte() != 3 {
				t.Fatalf("reentrant parse tree: hasError=%v end=%d sexpr=%s",
					tree.RootNode().HasError(), tree.RootNode().EndByte(), tree.RootNode().SExpr(lang))
			}
		})
	})

	t.Run("panic_on_no_edit_after_scanner_swap_does_not_escape", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			good := &flakyCreateScanner{tokSym: 1}
			lang := makeLang(good)
			p := gts.NewParser(lang)
			src := []byte("x x")
			old, err := p.Parse(src)
			if err != nil || old == nil {
				t.Fatalf("initial parse: %v", err)
			}
			defer old.Release()

			// 1. One-shot panic on no-edit ParseIncremental and ParseIncrementalProfiled
			// must fail that exact call (not be swallowed by an internal retry), then a
			// later call recovers cleanly.
			once := &flakyCreateScanner{tokSym: 1}
			once.failOnce.Store(true)
			lang.ExternalScanner = once
			gotOnce, errOnce := p.ParseIncremental(src, old)
			if errOnce == nil || gotOnce != nil {
				if gotOnce != nil {
					gotOnce.Release()
				}
				t.Fatalf("failOnce ParseIncremental after scanner swap: tree=%v err=%v, want nil, error", gotOnce != nil, errOnce)
			}
			recovered, errRec := p.ParseIncremental(src, old)
			if errRec != nil || recovered == nil {
				t.Fatalf("post-failOnce ParseIncremental should recover cleanly: tree=%v err=%v", recovered != nil, errRec)
			}
			recovered.Release()

			onceProf := &flakyCreateScanner{tokSym: 1}
			onceProf.failOnce.Store(true)
			lang.ExternalScanner = onceProf
			gotOnceProf, _, errOnceProf := p.ParseIncrementalProfiled(src, old)
			if errOnceProf == nil || gotOnceProf != nil {
				if gotOnceProf != nil {
					gotOnceProf.Release()
				}
				t.Fatalf("failOnce ParseIncrementalProfiled after scanner swap: tree=%v err=%v, want nil, error", gotOnceProf != nil, errOnceProf)
			}
			recoveredProf, _, errRecProf := p.ParseIncrementalProfiled(src, old)
			if errRecProf != nil || recoveredProf == nil {
				t.Fatalf("post-failOnce ParseIncrementalProfiled should recover cleanly: tree=%v err=%v", recoveredProf != nil, errRecProf)
			}
			recoveredProf.Release()

			// 2. Always-panicking scanner on ParseIncremental and ParseIncrementalProfiled.
			bad := &flakyCreateScanner{tokSym: 1}
			bad.failAlways.Store(true)
			lang.ExternalScanner = bad

			got, err := p.ParseIncremental(src, old)
			if err == nil || got != nil {
				if got != nil {
					got.Release()
				}
				t.Fatalf("ParseIncremental after panicking scanner swap: tree=%v err=%v, want nil, error", got != nil, err)
			}
			gotProf, _, errProf := p.ParseIncrementalProfiled(src, old)
			if errProf == nil || gotProf != nil {
				if gotProf != nil {
					gotProf.Release()
				}
				t.Fatalf("ParseIncrementalProfiled after panicking scanner swap: tree=%v err=%v, want nil, error", gotProf != nil, errProf)
			}
		})
	})

	t.Run("panic_during_table_v1_classification_does_not_escape_and_closes_source", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			good := &flakyCreateScanner{tokSym: 1}
			lang := makeLang(good)
			src := []byte("x x")
			old, err := gts.NewParser(lang).Parse(src)
			if err != nil || old == nil {
				t.Fatalf("initial parse: %v", err)
			}
			defer old.Release()

			p := gts.NewParser(lang)
			checkMarked := func(name string, run func(ts gts.TokenSource) (*gts.Tree, error)) {
				t.Helper()
				probe := &scanProbe{}
				marked := NewCoreScanTokenSource(probe, lang, src)
				tr, err := run(marked)
				if tr != nil {
					tr.Release()
				}
				if err == nil {
					t.Fatalf("%s: expected error from panicking scanner, got nil", name)
				}
				if probe.closed != 1 {
					t.Fatalf("%s: marked source closed %d times, want 1", name, probe.closed)
				}
			}

			// 1. One-shot panic during table-v1 classification must return an error
			// on that exact call (never swallowed by retry) and close the source once.
			for _, tc := range []struct {
				name string
				run  func(ts gts.TokenSource) (*gts.Tree, error)
			}{
				{"failOnce/ParseWithTokenSource", func(ts gts.TokenSource) (*gts.Tree, error) {
					return p.ParseWithTokenSource(src, ts)
				}},
				{"failOnce/ParseIncrementalWithTokenSource", func(ts gts.TokenSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSource(src, old, ts)
				}},
				{"failOnce/ParseIncrementalWithTokenSourceProfiled", func(ts gts.TokenSource) (*gts.Tree, error) {
					tr, _, err := p.ParseIncrementalWithTokenSourceProfiled(src, old, ts)
					return tr, err
				}},
			} {
				once := &flakyCreateScanner{tokSym: 1}
				once.failOnce.Store(true)
				lang.ExternalScanner = once
				checkMarked(tc.name, tc.run)
			}

			// 2. Always-panicking scanner across all three entry points.
			bad := &flakyCreateScanner{tokSym: 1}
			bad.failAlways.Store(true)
			lang.ExternalScanner = bad
			checkMarked("ParseWithTokenSource", func(ts gts.TokenSource) (*gts.Tree, error) {
				return p.ParseWithTokenSource(src, ts)
			})
			checkMarked("ParseIncrementalWithTokenSource", func(ts gts.TokenSource) (*gts.Tree, error) {
				return p.ParseIncrementalWithTokenSource(src, old, ts)
			})
			checkMarked("ParseIncrementalWithTokenSourceProfiled", func(ts gts.TokenSource) (*gts.Tree, error) {
				tr, _, err := p.ParseIncrementalWithTokenSourceProfiled(src, old, ts)
				return tr, err
			})
		})
	})
}

// TestRefusedEditOverlayWitness proves that when a core Tree.Edit is refused by
// the memory budget, observable edits are preserved through the public edit
// overlay for BOTH held pointers AND siblings discovered AFTER refusal, across
// accumulated edits, column-dependent propagation, TreeCursor, Query,
// Highlighter, DiffChangedRanges, Copy, RootNodeWithOffset, and fresh reparse.
func TestRefusedEditOverlayWitness(t *testing.T) {
	defer ccoreCertifyIncr()()

	t.Run("json_held_and_newly_discovered_siblings_and_consumers", func(t *testing.T) {
		lang := ccoreRouteLang(t, "json")
		src := []byte(`{"first": [1, 2, 3], "second": {"a": 10, "b": 20}, "third": 99}`)
		p := ccoreRouteParser(lang)
		tree, err := p.Parse(src)
		if err != nil || tree == nil || !CcoreTestFromCore(tree) {
			t.Fatalf("parse: %v", err)
		}
		defer tree.Release()

		// Reference copy whose edits apply cleanly via sparse rebind.
		ref := tree.Copy()
		defer ref.Release()

		// Hold ONLY the first pair before refusal; leave second & third pairs untouched!
		obj := tree.RootNode().Child(0)
		heldFirst := obj.Child(1) // "first": [1, 2, 3]
		if heldFirst == nil || heldFirst.Type(lang) != "pair" {
			t.Fatalf("setup: unexpected first pair %v", heldFirst)
		}
		refObj := ref.RootNode().Child(0)
		refFirst := refObj.Child(1)

		// Force budget refusal on tree.
		CcoreTestEditBudget(tree, 1)

		// Edit 1 (refused): insert 5 spaces before "first" (at byte 1).
		src1 := append([]byte(nil), src[:1]...)
		src1 = append(src1, []byte("     ")...)
		src1 = append(src1, src[1:]...)
		edit1 := gts.InputEdit{
			StartByte:   1,
			OldEndByte:  1,
			NewEndByte:  6,
			StartPoint:  gts.Point{Row: 0, Column: 1},
			OldEndPoint: gts.Point{Row: 0, Column: 1},
			NewEndPoint: gts.Point{Row: 0, Column: 6},
		}
		tree.Edit(edit1)
		ref.Edit(edit1)

		if !CcoreTestOwnerOverlayActive(tree) {
			t.Fatal("refused edit did not activate edit overlay")
		}
		if _, _, broken := CcoreTestLink(tree); !broken {
			t.Fatal("refused edit did not break core link")
		}

		// Edit 2 (accumulated on overlay): insert a newline + 2 spaces before "third".
		thirdPos := uint32(bytes.Index(src1, []byte(`"third"`)))
		src2 := append([]byte(nil), src1[:thirdPos]...)
		src2 = append(src2, []byte("\n  ")...)
		src2 = append(src2, src1[thirdPos:]...)
		edit2 := gts.InputEdit{
			StartByte:   thirdPos,
			OldEndByte:  thirdPos,
			NewEndByte:  thirdPos + 3,
			StartPoint:  gts.Point{Row: 0, Column: thirdPos},
			OldEndPoint: gts.Point{Row: 0, Column: thirdPos},
			NewEndPoint: gts.Point{Row: 1, Column: 2},
		}
		tree.Edit(edit2)
		ref.Edit(edit2)

		// 1. Held pointer identity and spans match ref.
		if obj.Child(1) != heldFirst {
			t.Fatal("held child lost pointer identity after refused + accumulated edits")
		}
		if heldFirst.Range() != refFirst.Range() || heldFirst.HasChanges() != refFirst.HasChanges() {
			t.Fatalf("held first mismatch: got %+v dirty=%v, want %+v dirty=%v",
				heldFirst.Range(), heldFirst.HasChanges(), refFirst.Range(), refFirst.HasChanges())
		}

		// 2. Discover untouched siblings & nested grandchildren AFTER refusal!
		for i := 0; i < obj.ChildCount(); i++ {
			got := obj.Child(i)
			want := refObj.Child(i)
			if got.Range() != want.Range() || got.HasChanges() != want.HasChanges() {
				t.Fatalf("newly discovered child %d mismatch: got %+v dirty=%v, want %+v dirty=%v",
					i, got.Range(), got.HasChanges(), want.Range(), want.HasChanges())
			}
			for j := 0; j < got.ChildCount(); j++ {
				gc, wc := got.Child(j), want.Child(j)
				if gc.Range() != wc.Range() || gc.HasChanges() != wc.HasChanges() {
					t.Fatalf("newly discovered grandchild %d/%d mismatch: got %+v dirty=%v, want %+v dirty=%v",
						i, j, gc.Range(), gc.HasChanges(), wc.Range(), wc.HasChanges())
				}
			}
		}

		// 3. TreeCursor byte/point seek & CurrentNode identity on overlay tree.
		thirdNode := obj.Child(obj.ChildCount() - 2) // "third": 99
		cur := gts.NewTreeCursor(obj, tree)
		if idx := cur.GotoFirstChildForByte(thirdNode.StartByte()); idx < 0 || cur.CurrentNode() != thirdNode {
			t.Fatalf("cursor GotoFirstChildForByte on overlay: idx=%d node=%p want=%p", idx, cur.CurrentNode(), thirdNode)
		}
		cur.Reset(obj)
		if idx := cur.GotoFirstChildForPoint(thirdNode.StartPoint()); idx < 0 || cur.CurrentNode() != thirdNode {
			t.Fatalf("cursor GotoFirstChildForPoint on overlay: idx=%d node=%p want=%p", idx, cur.CurrentNode(), thirdNode)
		}

		// 4. Direct core consumers (Query, QueryCursor with range, Highlighter, DiffChangedRanges)
		// must NOT read stale base coordinates from the pinned core store.
		q, err := gts.NewQuery(`(pair key: (string) @k)`, lang)
		if err != nil {
			t.Fatal(err)
		}
		execMatches := q.ExecuteNode(tree.RootNode(), lang, src2)
		if len(execMatches) < 3 {
			t.Fatalf("overlay query ExecuteNode matches = %d, want >= 3", len(execMatches))
		}
		qc := q.Exec(tree.RootNode(), lang, src2)
		qc.SetByteRange(thirdNode.StartByte(), thirdNode.EndByte())
		var rangedStarts []uint32
		for {
			m, ok := qc.NextMatch()
			if !ok {
				break
			}
			for _, c := range m.Captures {
				rangedStarts = append(rangedStarts, c.Node.StartByte())
			}
		}
		if len(rangedStarts) != 1 || rangedStarts[0] != thirdNode.Child(0).StartByte() {
			t.Fatalf("overlay ranged QueryCursor got starts %v, want [%d]", rangedStarts, thirdNode.Child(0).StartByte())
		}

		hl, err := gts.NewHighlighter(lang, `(pair key: (string) @property)`)
		if err != nil {
			t.Fatal(err)
		}
		hlRanges := HighlighterTestTree(hl, tree)
		foundShiftedThird := false
		for _, hr := range hlRanges {
			if hr.StartByte == thirdNode.Child(0).StartByte() && hr.EndByte == thirdNode.Child(0).EndByte() {
				foundShiftedThird = true
			}
		}
		if !foundShiftedThird {
			t.Fatalf("HighlighterTestTree on overlay tree missed shifted third key %d..%d in %+v",
				thirdNode.Child(0).StartByte(), thirdNode.Child(0).EndByte(), hlRanges)
		}

		// 5. Copy and RootNodeWithOffset on overlay tree survive original Release.
		cp := tree.Copy()
		offRoot := tree.RootNodeWithOffset(10, gts.Point{Row: 2, Column: 4})
		if cp == nil || offRoot == nil {
			t.Fatal("Copy or RootNodeWithOffset on overlay tree returned nil")
		}
		if cp.RootNode().Range() != ref.RootNode().Range() {
			t.Fatalf("overlay Copy root range = %+v, want %+v", cp.RootNode().Range(), ref.RootNode().Range())
		}
		wantOffEnd := ref.RootNode().EndByte() + 10
		if offRoot.EndByte() != wantOffEnd {
			t.Fatalf("overlay RootNodeWithOffset EndByte = %d, want %d", offRoot.EndByte(), wantOffEnd)
		}

		// 6. Next ParseIncremental forces fresh parse (edits_not_carried) and matches fresh.
		CcoreTestReset()
		nextTree, err := p.ParseIncremental(src2, tree)
		if err != nil || nextTree == nil {
			t.Fatalf("ParseIncremental after refused edit: %v", err)
		}
		defer nextTree.Release()
		fb, incr := CcoreTestIncr()
		if incr != 0 || fb["edits_not_carried"] != 1 {
			t.Fatalf("after refused edit: incr=%d fb=%v, want 0 and edits_not_carried=1", incr, fb)
		}
		fresh, err := ccoreRouteParser(lang).Parse(src2)
		if err != nil {
			t.Fatal(err)
		}
		defer fresh.Release()
		if nextTree.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
			t.Fatal("reparse after refused edit differs from fresh parse")
		}

		// Release original tree and verify Copy & RootNodeWithOffset still read cleanly.
		tree.Release()
		if cp.RootNode().Child(0).Child(1).Range() != refFirst.Range() {
			t.Fatal("overlay Copy failed after original Release")
		}
		if offRoot.Child(0).Child(1).StartByte() != refFirst.StartByte()+10 {
			t.Fatal("overlay RootNodeWithOffset child failed after original Release")
		}
		cp.Release()
	})

	t.Run("python_column_dependent_propagation_under_refused_edit", func(t *testing.T) {
		lang := ccoreRouteLang(t, "python")
		src := []byte("def f():\n    x = 1\n    y = 2\n")
		p := ccoreRouteParser(lang)
		tree, err := p.Parse(src)
		if err != nil || tree == nil || !CcoreTestFromCore(tree) {
			t.Fatalf("python parse: %v", err)
		}
		defer tree.Release()

		// Reference twin using CcoreTestSparseOff vs sparse rebind.
		ref := tree.Copy()
		defer ref.Release()

		// Expose only the function node before refusal; keep block statements untouched.
		fn := tree.RootNode().Child(0)
		refFn := ref.RootNode().Child(0)
		CcoreTestEditBudget(tree, 1)

		// Shift indentation on line 1 ("    x = 1" -> "      x = 1").
		edit := gts.InputEdit{
			StartByte:   9,
			OldEndByte:  9,
			NewEndByte:  11,
			StartPoint:  gts.Point{Row: 1, Column: 0},
			OldEndPoint: gts.Point{Row: 1, Column: 0},
			NewEndPoint: gts.Point{Row: 1, Column: 2},
		}
		tree.Edit(edit)
		ref.Edit(edit)

		if !CcoreTestOwnerOverlayActive(tree) {
			t.Fatal("python refused edit did not activate overlay")
		}
		// Walk every newly discovered descendant inside the block and compare spans & HasChanges.
		var check func(a, b *gts.Node, path string)
		check = func(a, b *gts.Node, path string) {
			if a.Range() != b.Range() {
				t.Errorf("%s: range got %+v want %+v", path, a.Range(), b.Range())
			}
			if a.HasChanges() != b.HasChanges() {
				t.Errorf("%s: HasChanges got %v want %v", path, a.HasChanges(), b.HasChanges())
			}
			for i := 0; i < a.ChildCount() && i < b.ChildCount(); i++ {
				check(a.Child(i), b.Child(i), fmt.Sprintf("%s/%d", path, i))
			}
		}
		check(fn, refFn, "fn")
	})
}

// TestTreeCursorLazyNoHeaderAllocation proves that walking an entire tree
// (including wide >64-child lists, byte/point seeks, named moves, and text/type
// queries) with TreeCursor interns ZERO new *Node headers until CurrentNode()
// is explicitly requested.
func TestTreeCursorLazyNoHeaderAllocation(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	var b strings.Builder
	b.WriteString(`{"items": [`)
	for i := 0; i < 150; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, `{"k%d": %d}`, i, i)
	}
	b.WriteString(`]}`)
	src := []byte(b.String())

	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil || !CcoreTestFromCore(tree) {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()

	if made, ok := CcoreTestViewHeaders(tree); !ok || made != 1 {
		t.Fatalf("initial headers = %d (ok=%v), want 1", made, ok)
	}

	cur := gts.NewTreeCursorFromTree(tree)
	visited := 0
	var walk func()
	walk = func() {
		for {
			visited++
			_ = cur.CurrentNodeType()
			_ = cur.CurrentNodeIsNamed()
			_ = cur.CurrentNodeText()
			_ = cur.CurrentFieldID()
			_ = cur.CurrentFieldName()
			if cur.GotoFirstChild() {
				walk()
				cur.GotoParent()
			}
			if !cur.GotoNextSibling() {
				break
			}
		}
	}
	walk()
	if visited < 900 {
		t.Fatalf("expected wide walk >= 900 nodes, got %d", visited)
	}

	// Also exercise reverse walk and byte/point binary-search seeks on the 150-element array.
	cur.ResetTree(tree)
	if !cur.GotoFirstChild() || !cur.GotoFirstNamedChild() || !cur.GotoChildByFieldName("value") {
		t.Fatal("failed to navigate to wide array")
	}
	if !cur.GotoLastChild() || !cur.GotoPrevSibling() {
		t.Fatal("failed reverse navigation on wide array")
	}
	cur.GotoParent()
	targetByte := uint32(bytes.Index(src, []byte(`"k120"`)))
	if idx := cur.GotoFirstChildForByte(targetByte); idx < 0 {
		t.Fatalf("GotoFirstChildForByte(%d) failed", targetByte)
	}
	cur.GotoParent()
	if idx := cur.GotoFirstChildForPoint(gts.Point{Row: 0, Column: targetByte}); idx < 0 {
		t.Fatalf("GotoFirstChildForPoint(%d) failed", targetByte)
	}

	// Zero new *Node headers should have been interned across the entire walk & seeks!
	if made, ok := CcoreTestViewHeaders(tree); !ok || made != 1 {
		t.Fatalf("lazy TreeCursor walk interned %d headers, want 1 (root only)", made)
	}

	// Calling CurrentNode() twice interns only the path to the current node and
	// returns the exact same pointer.
	depth := cur.Depth()
	n1 := cur.CurrentNode()
	n2 := cur.CurrentNode()
	if n1 == nil || n1 != n2 {
		t.Fatalf("CurrentNode pointer mismatch: %p vs %p", n1, n2)
	}
	if made, ok := CcoreTestViewHeaders(tree); !ok || made != int64(1+depth) {
		t.Fatalf("headers after CurrentNode at depth %d = %d, want %d", depth, made, 1+depth)
	}
}

// TestSparseRebindShiftedSubtreeWitness proves that exposed grandchildren inside
// an unchanged core record whose own start shifted across an edit keep pointer
// identity, updated spans, and consistent newly-discovered cousins.
func TestSparseRebindShiftedSubtreeWitness(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := []byte(`{"a": 1, "b": {"x": [10, 20], "y": {"z": 30}}}`)
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil || !CcoreTestFromCore(tree) {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()

	// Expose deep grandchildren inside "b" -> "y" -> "z": 30, while leaving "x" untouched.
	obj := tree.RootNode().Child(0)
	pairB := obj.Child(3) // "b": {...}
	valB := pairB.ChildByFieldName("value", lang)
	pairY := valB.Child(3) // "y": {"z": 30}
	valY := pairY.ChildByFieldName("value", lang)
	pairZ := valY.Child(1)
	num30 := pairZ.ChildByFieldName("value", lang)
	if num30 == nil || num30.Text(src) != "30" {
		t.Fatalf("setup: unexpected grandchild %v", num30)
	}
	oldRange := num30.Range()

	// Insert "\n   " before "a" (byte 1) so "b" is an unchanged core record that only shifts!
	edit := gts.InputEdit{
		StartByte:   1,
		OldEndByte:  1,
		NewEndByte:  5,
		StartPoint:  gts.Point{Row: 0, Column: 1},
		OldEndPoint: gts.Point{Row: 0, Column: 1},
		NewEndPoint: gts.Point{Row: 1, Column: 3},
	}
	tree.Edit(edit)
	if CcoreTestOwnerOverlayActive(tree) {
		t.Fatal("sparse rebind fell back to overlay unexpectedly")
	}
	if pairZ.ChildByFieldName("value", lang) != num30 {
		t.Fatal("grandchild inside shifted unchanged subtree lost pointer identity")
	}
	if num30.StartByte() != oldRange.StartByte+4 || num30.EndByte() != oldRange.EndByte+4 {
		t.Fatalf("shifted grandchild bytes = %d..%d, want %d..%d",
			num30.StartByte(), num30.EndByte(), oldRange.StartByte+4, oldRange.EndByte+4)
	}
	if num30.StartPoint().Row != 1 || num30.StartPoint().Column != oldRange.StartPoint.Column+2 {
		t.Fatalf("shifted grandchild start point = %+v, want row=1 col=%d",
			num30.StartPoint(), oldRange.StartPoint.Column+2)
	}
	// Newly discovered untouched cousin ("x": [10, 20]) inside the same shifted subtree.
	pairX := valB.Child(1)
	if pairX.StartByte() != uint32(bytes.Index(src, []byte(`"x"`)))+4 || pairX.StartPoint().Row != 1 {
		t.Fatalf("newly discovered cousin in shifted subtree has wrong span: %+v", pairX.Range())
	}
}

// TestUnifiedOwnerLifetimeGCAndConcurrency pins lifetime, GC reachability,
// borrowed NewTree ownership, Node.Edit no-op behavior, and concurrent reads
// plus independent copy edits under -race.
func TestUnifiedOwnerLifetimeGCAndConcurrency(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(40)

	t.Run("held_node_survives_gc_tree", func(t *testing.T) {
		treeGCed := make(chan struct{})
		getHeldNode := func() *gts.Node {
			tree, err := ccoreRouteParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("parse: %v", err)
			}
			runtime.SetFinalizer(tree, func(*gts.Tree) { close(treeGCed) })
			return tree.RootNode().Child(0).Child(1)
		}
		heldNode := getHeldNode()
		collected := false
		for i := 0; i < 20 && !collected; i++ {
			runtime.GC()
			select {
			case <-treeGCed:
				collected = true
			default:
				time.Sleep(5 * time.Millisecond)
			}
		}
		if !collected {
			t.Fatal("expected *Tree to be garbage-collected while only *Node is held")
		}
		if heldNode.Type(lang) == "" || heldNode.EndByte() <= heldNode.StartByte() {
			t.Fatalf("held node corrupted after tree GC: %+v", heldNode.Range())
		}
		if heldNode.NextSibling() == nil && heldNode.PrevSibling() == nil {
			t.Fatal("held node cannot traverse siblings after tree GC")
		}
	})

	t.Run("held_treeless_cursor_survives_gc_tree", func(t *testing.T) {
		treeGCed := make(chan struct{})
		getHeldCursor := func() *gts.TreeCursor {
			tree, err := ccoreRouteParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("parse: %v", err)
			}
			runtime.SetFinalizer(tree, func(*gts.Tree) { close(treeGCed) })
			cur := gts.NewTreeCursor(tree.RootNode(), nil)
			cur.GotoFirstChild()
			return cur
		}
		heldCursor := getHeldCursor()
		collected := false
		for i := 0; i < 20 && !collected; i++ {
			runtime.GC()
			select {
			case <-treeGCed:
				collected = true
			default:
				time.Sleep(5 * time.Millisecond)
			}
		}
		if !collected {
			t.Fatal("expected *Tree to be garbage-collected while only treeless *TreeCursor is held")
		}
		if !heldCursor.GotoFirstChild() || heldCursor.CurrentNode() == nil || heldCursor.CurrentNode().Type(lang) == "" {
			t.Fatal("held treeless cursor cannot navigate after tree GC")
		}
	})

	t.Run("borrowed_newtree_copy_and_release", func(t *testing.T) {
		orig, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || orig == nil {
			t.Fatalf("parse: %v", err)
		}
		defer orig.Release()
		sub := orig.RootNode().Child(0)
		wantSExpr := sub.SExpr(lang)
		borrowed := gts.NewTree(sub, src, lang)
		cp := borrowed.Copy()
		borrowed.Release() // must NOT release orig's treeOwner!
		if orig.RootNode().Child(0) != sub || sub.Parent() != orig.RootNode() {
			t.Fatal("releasing borrowed NewTree disturbed original tree")
		}
		if cp == nil || cp.RootNode().SExpr(lang) != wantSExpr {
			t.Fatal("copy of borrowed NewTree did not preserve subtree")
		}
		orig.Release() // cp must survive original release!
		if cp.RootNode().SExpr(lang) != wantSExpr {
			t.Fatal("copy of borrowed NewTree failed after original Release")
		}
		cp.Release()
	})

	t.Run("node_edit_noop_and_no_tree_edits_append", func(t *testing.T) {
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatalf("parse: %v", err)
		}
		defer tree.Release()
		child := tree.RootNode().Child(0)
		// Trivial no-op Node.Edit must NOT activate overlay or break core link.
		child.Edit(gts.InputEdit{
			StartByte: 5, OldEndByte: 5, NewEndByte: 5,
			StartPoint: gts.Point{Column: 5}, OldEndPoint: gts.Point{Column: 5}, NewEndPoint: gts.Point{Column: 5},
		})
		if CcoreTestOwnerOverlayActive(tree) {
			t.Fatal("no-op Node.Edit activated overlay")
		}
		if _, _, broken := CcoreTestLink(tree); broken {
			t.Fatal("no-op Node.Edit broke core link")
		}
		// Real Node.Edit must NOT append to Tree.Edits(), but must activate overlay.
		child.Edit(gts.InputEdit{
			StartByte: 0, OldEndByte: 0, NewEndByte: 2,
			StartPoint: gts.Point{}, OldEndPoint: gts.Point{}, NewEndPoint: gts.Point{Column: 2},
		})
		if len(tree.Edits()) != 0 {
			t.Fatalf("Node.Edit appended %d edits to Tree.Edits()", len(tree.Edits()))
		}
		if !CcoreTestOwnerOverlayActive(tree) {
			t.Fatal("real Node.Edit did not activate overlay")
		}
	})

	t.Run("concurrent_reads_interning_cursor_query_and_copy", func(t *testing.T) {
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatalf("parse: %v", err)
		}
		defer tree.Release()
		q, err := gts.NewQuery(`(pair key: (string) @k)`, lang)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		const workers = 8
		results := make([]*gts.Node, workers)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				root := tree.RootNode()
				c0 := root.Child(0)
				results[id] = c0.Child(1)
				_ = root.NamedChild(0)
				_ = root.SExpr(lang)
				cur := gts.NewTreeCursorFromTree(tree)
				if cur.GotoFirstChild() {
					for cur.GotoNextSibling() {
						_ = cur.CurrentNode()
					}
				}
				_ = q.Execute(tree)
				cp := tree.Copy()
				cp.Edit(gts.InputEdit{
					StartByte: 0, OldEndByte: 0, NewEndByte: 1,
					NewEndPoint: gts.Point{Column: 1},
				})
				_ = cp.RootNode().EndByte()
				cp.Release()
			}(w)
		}
		wg.Wait()
		for i := 1; i < workers; i++ {
			if results[i] == nil || results[i] != results[0] {
				t.Fatalf("concurrent interning produced distinct pointers: %p vs %p", results[i], results[0])
			}
		}
	})
}

func TestBorrowedSubtreeCopyOffsetAndNoUnchangedShortcut(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := []byte(`{"a": [1, 2], "b": 3}`)
	p := ccoreRouteParser(lang)
	donor, err := p.Parse(src)
	if err != nil || donor == nil {
		t.Fatalf("parse: %v", err)
	}
	defer donor.Release()

	wantFullSExpr := donor.RootNode().SExpr(lang)
	sub := donor.RootNode().Child(0) // object (not document)
	if sub == nil || sub.Type(lang) != "object" {
		t.Fatalf("setup: expected object child, got %v", sub)
	}
	wantSubSExpr := sub.SExpr(lang)

	borrowed := gts.NewTree(sub, src, lang)
	cp1 := borrowed.Copy()
	if cp1 == nil {
		t.Fatal("Copy of borrowed subtree returned nil")
	}
	defer cp1.Release()
	if got := cp1.RootNode().SExpr(lang); got != wantSubSExpr {
		t.Fatalf("cp1 root = %s, want subtree %s", got, wantSubSExpr)
	}

	// Unchanged-reparse shortcut MUST NOT return the borrowed subtree as the
	// full document root when reparsing identical src.
	reparsed, err := p.ParseIncremental(src, cp1)
	if err != nil || reparsed == nil {
		t.Fatalf("ParseIncremental on borrowed subtree copy: %v", err)
	}
	defer reparsed.Release()
	if reparsed == cp1 {
		t.Fatal("unchanged-reparse shortcut reused borrowed subtree copy")
	}
	if got := reparsed.RootNode().SExpr(lang); got != wantFullSExpr {
		t.Fatalf("reparsed root = %s, want full document %s", got, wantFullSExpr)
	}

	// Second Copy() on cp1 MUST stay rooted at sub, NOT restore donor's document root.
	cp2 := cp1.Copy()
	if cp2 == nil {
		t.Fatal("double Copy returned nil")
	}
	defer cp2.Release()
	if got := cp2.RootNode().SExpr(lang); got != wantSubSExpr {
		t.Fatalf("double Copy restored wrong root: got %s, want %s", got, wantSubSExpr)
	}

	// Nonzero RootNodeWithOffset on cp1 MUST also stay rooted at sub.
	off := cp1.RootNodeWithOffset(5, gts.Point{Row: 1, Column: 2})
	if off == nil {
		t.Fatal("RootNodeWithOffset returned nil")
	}
	if got := off.SExpr(lang); got != wantSubSExpr {
		t.Fatalf("RootNodeWithOffset restored wrong root: got %s, want %s", got, wantSubSExpr)
	}
	if off.StartByte() != sub.StartByte()+5 || off.EndByte() != sub.EndByte()+5 {
		t.Fatalf("RootNodeWithOffset span = %d..%d, want %d..%d",
			off.StartByte(), off.EndByte(), sub.StartByte()+5, sub.EndByte()+5)
	}
}

func TestEditOverflowMaxUint32RoutesToOverlay(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := []byte("[]")
	overflowEdit := gts.InputEdit{
		StartByte:   0,
		OldEndByte:  0,
		NewEndByte:  math.MaxUint32,
		StartPoint:  gts.Point{},
		OldEndPoint: gts.Point{},
		NewEndPoint: gts.Point{Column: math.MaxUint32},
	}

	for _, exposeChild := range []bool{false, true} {
		name := "root_only"
		if exposeChild {
			name = "exposed_descendant"
		}
		t.Run(name, func(t *testing.T) {
			tree, err := ccoreRouteParser(lang).Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("parse: %v", err)
			}
			defer tree.Release()

			var held *gts.Node
			if exposeChild {
				held = tree.RootNode().Child(0)
			}

			tree.Edit(overflowEdit)

			if !CcoreTestOwnerOverlayActive(tree) {
				t.Fatal("overflow edit did not route to public overlay")
			}
			if _, _, broken := CcoreTestLink(tree); !broken {
				t.Fatal("overflow edit did not mark core link broken")
			}
			// EndByte must saturate to MaxUint32, NOT wrap to 1!
			if got := tree.RootNode().EndByte(); got != math.MaxUint32 {
				t.Fatalf("root EndByte after overflow edit = %d, want %d", got, uint32(math.MaxUint32))
			}
			arr := tree.RootNode().Child(0)
			if exposeChild && arr != held {
				t.Fatal("held child pointer changed across overflow overlay fallback")
			}
			if got := arr.EndByte(); got != math.MaxUint32 {
				t.Fatalf("child EndByte after overflow edit = %d, want %d", got, uint32(math.MaxUint32))
			}
			// Next incremental parse must succeed via fresh fallback.
			next, err := ccoreRouteParser(lang).ParseIncremental([]byte("[1]"), tree)
			if err != nil || next == nil {
				t.Fatalf("ParseIncremental after overflow edit: %v", err)
			}
			defer next.Release()
			if next.RootNode().Child(0).NamedChildCount() != 1 {
				t.Fatalf("fresh fallback produced unexpected tree: %s", next.RootNode().SExpr(lang))
			}
		})
	}
}

func TestNodeEditUnpaddedRootCleanAndBorrowedOverlaySnapshotFidelity(t *testing.T) {
	defer ccoreCertifyIncr()()

	t.Run("unpadded_root_node_edit_stays_clean", func(t *testing.T) {
		lang := ccoreRouteLang(t, "json")
		src := []byte("[1,2]")
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatalf("parse: %v", err)
		}
		defer tree.Release()

		root := tree.RootNode()
		arr := root.Child(0)
		num := arr.NamedChild(0)
		insertAt0 := gts.InputEdit{
			StartByte:   0,
			OldEndByte:  0,
			NewEndByte:  1,
			StartPoint:  gts.Point{},
			OldEndPoint: gts.Point{},
			NewEndPoint: gts.Point{Column: 1},
		}
		root.Edit(insertAt0)

		if root.HasChanges() || arr.HasChanges() || num.HasChanges() {
			t.Fatalf("Node.Edit inserting before unpadded root marked clean nodes dirty: root=%t arr=%t num=%t",
				root.HasChanges(), arr.HasChanges(), num.HasChanges())
		}
		if root.StartByte() != 1 || root.EndByte() != 6 || num.StartByte() != 2 || num.EndByte() != 3 {
			t.Fatalf("unexpected shifted spans after Node.Edit: root=%d..%d num=%d..%d",
				root.StartByte(), root.EndByte(), num.StartByte(), num.EndByte())
		}
	})

	t.Run("borrowed_overlay_copy_preserves_field_paths_and_column_dep", func(t *testing.T) {
		// Find a certified grammar whose sample tree contains a descendant with
		// an inherited FieldPath (where ChildByFieldID differs from direct fields),
		// using Python for column-dependent edit fidelity.
		lang := ccoreRouteLang(t, "python")
		src := []byte("def f(x):\n    y = x + 1\n    return y\n")
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatalf("parse python: %v", err)
		}
		defer tree.Release()

		// Activate overlay via Node.Edit (noop shift at end so structure is intact).
		tree.RootNode().Edit(gts.InputEdit{
			StartByte:   uint32(len(src)),
			OldEndByte:  uint32(len(src)),
			NewEndByte:  uint32(len(src)) + 1,
			StartPoint:  gts.Point{Row: 3, Column: 0},
			OldEndPoint: gts.Point{Row: 3, Column: 0},
			NewEndPoint: gts.Point{Row: 3, Column: 1},
		})
		if !CcoreTestOwnerOverlayActive(tree) {
			t.Fatal("setup: expected overlay active")
		}

		sub := tree.RootNode().Child(0) // function_definition
		if sub == nil {
			t.Fatal("setup: missing function_definition")
		}
		cp := gts.NewTree(sub, src, lang).Copy()
		if cp == nil {
			t.Fatal("Copy of borrowed overlay subtree returned nil")
		}
		defer cp.Release()

		// Compare every ChildByFieldID answer across sub, cp, and offset clone of cp.
		off := cp.RootNodeWithOffset(4, gts.Point{Column: 4})
		var checkFields func(a, b, c *gts.Node)
		checkFields = func(a, b, c *gts.Node) {
			if a.ChildCount() != b.ChildCount() || a.ChildCount() != c.ChildCount() {
				t.Fatalf("child count mismatch: orig=%d cp=%d off=%d", a.ChildCount(), b.ChildCount(), c.ChildCount())
			}
			for fid := gts.FieldID(1); fid < gts.FieldID(len(lang.FieldNames)); fid++ {
				fname := lang.FieldNames[fid]
				if fname == "" {
					continue
				}
				fa, fb, fc := a.ChildByFieldName(fname, lang), b.ChildByFieldName(fname, lang), c.ChildByFieldName(fname, lang)
				if (fa == nil) != (fb == nil) || (fa == nil) != (fc == nil) {
					t.Fatalf("ChildByFieldName(%s) nil mismatch on %s: orig=%v cp=%v off=%v",
						fname, a.Type(lang), fa != nil, fb != nil, fc != nil)
				}
				if fa != nil {
					if fa.Type(lang) != fb.Type(lang) || fa.Type(lang) != fc.Type(lang) ||
						fa.StartByte() != fb.StartByte() || fa.StartByte()+4 != fc.StartByte() {
						t.Fatalf("ChildByFieldName(%s) target mismatch on %s", fname, a.Type(lang))
					}
				}
			}
			for i := 0; i < a.ChildCount(); i++ {
				checkFields(a.Child(i), b.Child(i), c.Child(i))
			}
		}
		checkFields(sub, cp.RootNode(), off)

		// Column-dependent edit inside the function signature (row 0) shifts columns
		// on row 0; compare dirty propagation on cp vs original overlay tree.
		colEdit := gts.InputEdit{
			StartByte:   4,
			OldEndByte:  4,
			NewEndByte:  6,
			StartPoint:  gts.Point{Row: 0, Column: 4},
			OldEndPoint: gts.Point{Row: 0, Column: 4},
			NewEndPoint: gts.Point{Row: 0, Column: 6},
		}
		sub.Edit(colEdit)
		cp.RootNode().Edit(colEdit)

		var checkDirty func(a, b *gts.Node)
		checkDirty = func(a, b *gts.Node) {
			if a.HasChanges() != b.HasChanges() || a.Range() != b.Range() {
				t.Fatalf("post-edit mismatch on %s: orig=(dirty=%t range=%+v) cp=(dirty=%t range=%+v)",
					a.Type(lang), a.HasChanges(), a.Range(), b.HasChanges(), b.Range())
			}
			for i := 0; i < a.ChildCount(); i++ {
				checkDirty(a.Child(i), b.Child(i))
			}
		}
		checkDirty(sub, cp.RootNode())
	})
}

func TestTreeCursorWrappedOffsetSeeksAndOverlayNoHeaders(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")

	t.Run("wrapped_uint32_byte_and_row0_point_seeks", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			src  string
		}{
			{name: "single_line", src: "[1]"},
			{name: "row0_wrap_before_row1", src: "[1,\n2]"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tree, err := ccoreRouteParser(lang).Parse([]byte(tc.src))
				if err != nil || tree == nil {
					t.Fatalf("parse: %v", err)
				}
				defer tree.Release()

				offBytes := uint32(math.MaxUint32 - 1)
				offPoint := gts.Point{Row: 0, Column: math.MaxUint32 - 1}

				// Check both direct core offset root AND synthetic offset root.
				coreOffRoot := tree.RootNodeWithOffset(offBytes, offPoint)
				eager := CcoreTestEager(tree)
				defer eager.Release()
				synthOffRoot := eager.RootNodeWithOffset(offBytes, offPoint)

				for kind, root := range map[string]*gts.Node{"core_offset": coreOffRoot, "synthetic_offset": synthOffRoot} {
					curByte := gts.NewTreeCursor(root, nil)
					if !curByte.GotoFirstChild() {
						t.Fatalf("%s: failed to enter array", kind)
					}
					if idx := curByte.GotoFirstChildForByte(1); idx != 0 {
						t.Fatalf("%s: GotoFirstChildForByte(1) = %d, want 0", kind, idx)
					}

					curPt := gts.NewTreeCursor(root, nil)
					if !curPt.GotoFirstChild() {
						t.Fatalf("%s: failed to enter array", kind)
					}
					if idx := curPt.GotoFirstChildForPoint(gts.Point{Row: 0, Column: 1}); idx != 0 {
						t.Fatalf("%s: GotoFirstChildForPoint((0,1)) = %d, want 0", kind, idx)
					}
				}
			})
		}
	})

	t.Run("overlay_seeks_and_text_publish_zero_headers", func(t *testing.T) {
		src := []byte(`{"alpha": [10, 20, 30], "beta": "hello"}`)
		tree, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || tree == nil {
			t.Fatalf("parse: %v", err)
		}
		defer tree.Release()

		// Activate overlay on root without interning any descendants.
		tree.RootNode().Edit(gts.InputEdit{
			StartByte:   0,
			OldEndByte:  0,
			NewEndByte:  1,
			StartPoint:  gts.Point{},
			OldEndPoint: gts.Point{},
			NewEndPoint: gts.Point{Column: 1},
		})
		if !CcoreTestOwnerOverlayActive(tree) {
			t.Fatal("setup: expected overlay active")
		}
		madeBefore, isView := CcoreTestViewHeaders(tree)
		if !isView || madeBefore != 1 {
			t.Fatalf("setup: expected only root header (1), got view=%t made=%d", isView, madeBefore)
		}

		cur := gts.NewTreeCursorFromTree(tree)
		if idx := cur.GotoFirstChildForByte(5); idx < 0 {
			t.Fatalf("GotoFirstChildForByte(5) on overlay returned %d", idx)
		}
		if idx := cur.GotoFirstChildForPoint(gts.Point{Row: 0, Column: 12}); idx < 0 {
			t.Fatalf("GotoFirstChildForPoint((0,12)) on overlay returned %d", idx)
		}
		_ = cur.CurrentNodeText()

		madeAfter, _ := CcoreTestViewHeaders(tree)
		if madeAfter != madeBefore {
			t.Fatalf("overlay cursor seeks/CurrentNodeText published %d headers (before=%d, after=%d), want 0",
				madeAfter-madeBefore, madeBefore, madeAfter)
		}
	})
}

func TestNewTreeErrorNodeConcurrentHasErrorRace(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	// Malformed JSON producing an ERROR node.
	src := []byte(`{"a": @@@}`)
	donor, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || donor == nil {
		t.Fatalf("parse: %v", err)
	}
	defer donor.Release()

	// Also test a stopped ERROR root where rootForceHasError is exercised.
	p := ccoreRouteParser(lang)
	p.SetParseWorkLimits(gts.ParseWorkLimits{NodeLimit: 1})
	stoppedDonor, err := p.Parse([]byte(`[1, 2, 3]`))
	if err != nil || stoppedDonor == nil {
		t.Fatalf("stopped parse: %v", err)
	}
	defer stoppedDonor.Release()

	var errChild *gts.Node
	var findErr func(*gts.Node)
	findErr = func(n *gts.Node) {
		if n == nil || errChild != nil {
			return
		}
		if n != donor.RootNode() && n.IsError() {
			errChild = n
			return
		}
		for i := 0; i < n.ChildCount(); i++ {
			findErr(n.Child(i))
		}
	}
	findErr(donor.RootNode())

	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if id%2 == 0 {
					_ = donor.RootNode().HasError()
					_ = stoppedDonor.RootNode().HasError()
				} else {
					t1 := gts.NewTree(stoppedDonor.RootNode(), []byte(`[1, 2, 3]`), lang)
					_ = t1.RootNode().HasError()
					t1.Release()
					if errChild != nil {
						t2 := gts.NewTree(errChild, src, lang)
						_ = t2.RootNode().HasError()
						t2.Release()
					}
				}
			}
		}(w)
	}
	wg.Wait()
}

func assertZeroNewHeaders(t *testing.T, label string, tree *gts.Tree, fn func()) {
	t.Helper()
	before, ok := CcoreTestViewHeaders(tree)
	if !ok {
		t.Fatalf("%s: expected live core tree", label)
	}
	fn()
	after, ok := CcoreTestViewHeaders(tree)
	if !ok {
		t.Fatalf("%s: lost live core tree", label)
	}
	if after != before {
		t.Fatalf("%s: allocated %d public *Node headers (before=%d after=%d), want 0", label, after-before, before, after)
	}
}

func parseEntryForDirectCoreTest(t *testing.T, langName string, src []byte) (*grammars.LangEntry, *gts.Language, *gts.Tree) {
	t.Helper()
	entry := grammars.DetectLanguageByName(langName)
	if entry == nil {
		t.Fatalf("grammar %q not registered", langName)
	}
	lang := entry.Language()
	parser := gts.NewParser(lang)
	var (
		tree *gts.Tree
		err  error
	)
	if entry.TokenSourceFactory != nil {
		tree, err = parser.ParseWithTokenSource(src, entry.TokenSourceFactory(src, lang))
	} else {
		tree, err = parser.Parse(src)
	}
	if err != nil || tree == nil || tree.RootNode() == nil {
		t.Fatalf("parse %s failed: tree=%v err=%v", langName, tree, err)
	}
	return entry, lang, tree
}

func TestDirectCoreConsumersZeroHeadersAndDifferential(t *testing.T) {
	t.Run("go_clean_rich", func(t *testing.T) {
		src := []byte(`package demo

import (
	"fmt"
	alias "net/http"
	. "strings"
	_ "embed"
	` + "`io`" + `
)

type Base struct {
	ID int
}

type Reader interface {
	Read(p []byte) (int, error)
}

type Store[T any] struct {
	Base
	nested struct {
		flag bool
	}
}

func (s *Store[T]) Get(a, b int, rest ...string) (T, error) {
	var zero T
	fmt.Println(a, b, rest...)
	_ = alias.StatusOK
	_ = ToUpper("ok")
	return zero, nil
}

func Top(x int) int {
	return helper(x, 1)
}

func helper(a, b int) int { return a + b }
`)
		entry, lang, tree := parseEntryForDirectCoreTest(t, "go", src)
		defer tree.Release()

		if h, ok := CcoreTestViewHeaders(tree); !ok || h != 1 {
			t.Fatalf("cold parsed tree headers = %d (ok=%v), want 1", h, ok)
		}
		eager := CcoreTestEager(tree)
		if eager == nil {
			t.Fatal("CcoreTestEager returned nil")
		}
		defer eager.Release()

		allKinds := gts.FactAll | gts.FactDeclarations | gts.FactSignatures | gts.FactCallArguments
		prog, err := gts.NewFactProgramWithOptions(lang, allKinds,
			gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
			gts.WithSignatureRules(grammars.SignatureRules(*entry)),
			gts.WithCallArgumentRules(grammars.CallArgumentRules(*entry)),
		)
		if err != nil {
			t.Fatalf("NewFactProgramWithOptions: %v", err)
		}
		importsOnlyProg, err := gts.NewFactProgram(lang, gts.FactImports)
		if err != nil {
			t.Fatalf("NewFactProgram imports: %v", err)
		}

		// Cold + repeated FactProgram checks.
		wantFacts := prog.Extract(eager)
		if len(wantFacts.Definitions) == 0 || len(wantFacts.Calls) == 0 || len(wantFacts.Imports) == 0 ||
			len(wantFacts.Declarations) == 0 || len(wantFacts.Signatures) == 0 || len(wantFacts.CallArguments) == 0 {
			t.Fatalf("expected non-empty rich Go facts: %+v", wantFacts)
		}
		for pass := 0; pass < 2; pass++ {
			var got gts.FactSet
			assertZeroNewHeaders(t, fmt.Sprintf("go FactProgram.Extract pass %d", pass), tree, func() {
				got = prog.Extract(tree)
			})
			if !reflect.DeepEqual(got, wantFacts) {
				t.Fatalf("FactProgram.Extract pass %d diff:\ngot:  %+v\nwant: %+v", pass, got, wantFacts)
			}
			var into gts.FactSet
			assertZeroNewHeaders(t, fmt.Sprintf("go FactProgram.ExtractInto pass %d", pass), tree, func() {
				prog.ExtractInto(tree, &into)
			})
			if !reflect.DeepEqual(into, wantFacts) {
				t.Fatalf("FactProgram.ExtractInto pass %d diff:\ngot:  %+v\nwant: %+v", pass, into, wantFacts)
			}
			var bound gts.FactSet
			assertZeroNewHeaders(t, fmt.Sprintf("go FactProgram.ExtractBound pass %d", pass), tree, func() {
				bound = prog.ExtractBound(gts.Bind(tree))
			})
			if !reflect.DeepEqual(bound, wantFacts) {
				t.Fatalf("FactProgram.ExtractBound pass %d diff", pass)
			}
			var impOnly gts.FactSet
			assertZeroNewHeaders(t, fmt.Sprintf("go FactProgram(FactImports) pass %d", pass), tree, func() {
				impOnly = importsOnlyProg.Extract(tree)
			})
			if !reflect.DeepEqual(impOnly, importsOnlyProg.Extract(eager)) {
				t.Fatalf("FactProgram(FactImports) pass %d diff", pass)
			}
		}

		// Understanding helpers (cold + repeated).
		wantDefs := gts.ExtractDefinitionSpans(eager)
		wantCalls := gts.ExtractCalls(eager)
		wantHeritage := gts.ExtractHeritage(eager)
		wantImports := gts.ExtractImports(eager)
		for pass := 0; pass < 2; pass++ {
			var defs []gts.DefinitionSpan
			assertZeroNewHeaders(t, fmt.Sprintf("go ExtractDefinitionSpans pass %d", pass), tree, func() {
				defs = gts.ExtractDefinitionSpans(tree)
			})
			if !reflect.DeepEqual(defs, wantDefs) {
				t.Fatalf("ExtractDefinitionSpans diff:\ngot:  %+v\nwant: %+v", defs, wantDefs)
			}
			var calls []gts.CallRef
			assertZeroNewHeaders(t, fmt.Sprintf("go ExtractCalls pass %d", pass), tree, func() {
				calls = gts.ExtractCalls(tree)
			})
			if !reflect.DeepEqual(calls, wantCalls) {
				t.Fatalf("ExtractCalls diff:\ngot:  %+v\nwant: %+v", calls, wantCalls)
			}
			var heritage []gts.HeritageRef
			assertZeroNewHeaders(t, fmt.Sprintf("go ExtractHeritage pass %d", pass), tree, func() {
				heritage = gts.ExtractHeritage(tree)
			})
			if !reflect.DeepEqual(heritage, wantHeritage) {
				t.Fatalf("ExtractHeritage diff:\ngot:  %+v\nwant: %+v", heritage, wantHeritage)
			}
			var imports []gts.ImportRef
			assertZeroNewHeaders(t, fmt.Sprintf("go ExtractImports pass %d", pass), tree, func() {
				imports = gts.ExtractImports(tree)
			})
			if !reflect.DeepEqual(imports, wantImports) {
				t.Fatalf("ExtractImports diff:\ngot:  %+v\nwant: %+v", imports, wantImports)
			}
			for _, off := range []uint32{0, uint32(bytes.Index(src, []byte("fmt.Println"))), uint32(bytes.Index(src, []byte("return a + b"))), uint32(len(src)), uint32(len(src) + 5)} {
				wantEnc, wantOK := gts.EnclosingDefinition(eager, off)
				var gotEnc gts.DefinitionSpan
				var gotOK bool
				assertZeroNewHeaders(t, fmt.Sprintf("go EnclosingDefinition(%d) pass %d", off, pass), tree, func() {
					gotEnc, gotOK = gts.EnclosingDefinition(tree, off)
				})
				if gotOK != wantOK || gotEnc != wantEnc {
					t.Fatalf("EnclosingDefinition(%d) diff: got=(%+v,%v) want=(%+v,%v)", off, gotEnc, gotOK, wantEnc, wantOK)
				}
			}
		}

		// Tagger: standard tags query, ancestor predicates, directives, nil vs empty slice, empty name fallback.
		tagsQuery := grammars.ResolveTagsQuery(*entry)
		tagger, err := gts.NewTagger(lang, tagsQuery)
		if err != nil {
			t.Fatalf("NewTagger: %v", err)
		}
		wantTags := tagger.TagTree(eager)
		if len(wantTags) == 0 {
			t.Fatal("expected Go tags")
		}
		for pass := 0; pass < 2; pass++ {
			var gotTags []gts.Tag
			assertZeroNewHeaders(t, fmt.Sprintf("go Tagger.TagTree pass %d", pass), tree, func() {
				gotTags = tagger.TagTree(tree)
			})
			if !reflect.DeepEqual(gotTags, wantTags) {
				t.Fatalf("Tagger.TagTree pass %d diff:\ngot:  %+v\nwant: %+v", pass, gotTags, wantTags)
			}
		}

		predDirTagsQuery := `
((function_declaration name: (identifier) @name) @definition.function
  (#has-parent? @name "function_declaration")
  (#has-ancestor? @name "source_file")
  (#not-has-ancestor? @name "method_declaration")
  (#strip! @name "^h")
  (#offset! @name 0 0 0 0))

((method_declaration name: (field_identifier) @name) @definition.method
  (#has-parent? @name "method_declaration")
  (#offset! @name 0 1 0 -1))

[
  ((function_declaration name: (identifier) @name) @definition.function
    (#eq? @name "Top")
    (#has-parent? @name "function_declaration"))
  ((method_declaration name: (field_identifier) @name) @definition.method
    (#eq? @name "Get")
    (#has-parent? @name "method_declaration"))
]

(call_expression function: (identifier) @name) @reference.call
`
		predTagger, err := gts.NewTagger(lang, predDirTagsQuery)
		if err != nil {
			t.Fatalf("NewTagger predDir: %v", err)
		}
		wantPredTags := predTagger.TagTree(eager)
		if len(wantPredTags) == 0 {
			t.Fatal("expected predDir tags")
		}
		for pass := 0; pass < 2; pass++ {
			var gotPredTags []gts.Tag
			assertZeroNewHeaders(t, fmt.Sprintf("go Tagger(pred+dir) pass %d", pass), tree, func() {
				gotPredTags = predTagger.TagTree(tree)
			})
			if !reflect.DeepEqual(gotPredTags, wantPredTags) {
				t.Fatalf("Tagger(pred+dir) pass %d diff:\ngot:  %+v\nwant: %+v", pass, gotPredTags, wantPredTags)
			}
		}

		// Tagger nil (0 matches) vs non-nil empty slice (matches without @definition.*/@reference.*).
		zeroMatchTagger, err := gts.NewTagger(lang, `(for_statement) @definition.loop`)
		if err != nil {
			t.Fatalf("NewTagger zero: %v", err)
		}
		var zeroTags []gts.Tag
		assertZeroNewHeaders(t, "go Tagger zero matches", tree, func() {
			zeroTags = zeroMatchTagger.TagTree(tree)
		})
		if zeroTags != nil {
			t.Fatalf("0-match tagger returned non-nil %#v, want nil", zeroTags)
		}

		nonTagMatchTagger, err := gts.NewTagger(lang, `(function_declaration name: (identifier) @name)`)
		if err != nil {
			t.Fatalf("NewTagger non-tag: %v", err)
		}
		wantNonTag := nonTagMatchTagger.TagTree(eager)
		var gotNonTag []gts.Tag
		assertZeroNewHeaders(t, "go Tagger non-tag matches", tree, func() {
			gotNonTag = nonTagMatchTagger.TagTree(tree)
		})
		if (gotNonTag == nil) != (wantNonTag == nil) || len(gotNonTag) != len(wantNonTag) {
			t.Fatalf("non-tag matches shape mismatch: got=%#v want=%#v", gotNonTag, wantNonTag)
		}

		// Empty @name fallback to body & last capture wins.
		bodyFallbackTagger, err := gts.NewTagger(lang, `(function_declaration) @definition.function`)
		if err != nil {
			t.Fatalf("NewTagger bodyFallback: %v", err)
		}
		wantBodyTags := bodyFallbackTagger.TagTree(eager)
		var gotBodyTags []gts.Tag
		assertZeroNewHeaders(t, "go Tagger body fallback", tree, func() {
			gotBodyTags = bodyFallbackTagger.TagTree(tree)
		})
		if !reflect.DeepEqual(gotBodyTags, wantBodyTags) {
			t.Fatalf("Tagger body fallback diff:\ngot:  %+v\nwant: %+v", gotBodyTags, wantBodyTags)
		}

		// Outliner: owner rules, ancestor predicates, directives, match limit, work budget.
		ownerRules := grammars.OutlineOwnerRules(*entry)
		outliner, err := gts.NewOutliner(lang, tagsQuery, gts.WithOutlineOwnerRules(ownerRules))
		if err != nil {
			t.Fatalf("NewOutliner: %v", err)
		}
		wantSyms, wantRep := outliner.OutlineTree(eager)
		if len(wantSyms) == 0 || wantRep.Symbols == 0 {
			t.Fatalf("expected Go outline symbols, got %+v", wantRep)
		}
		foundOwner := false
		for _, s := range wantSyms {
			if s.Owner == "Store" {
				foundOwner = true
			}
		}
		if !foundOwner {
			t.Fatalf("expected method owner 'Store' in outline symbols: %+v", wantSyms)
		}
		for pass := 0; pass < 2; pass++ {
			var gotSyms []gts.OutlineSymbol
			var gotRep gts.OutlineReport
			assertZeroNewHeaders(t, fmt.Sprintf("go Outliner.OutlineTree pass %d", pass), tree, func() {
				gotSyms, gotRep = outliner.OutlineTree(tree)
			})
			if !reflect.DeepEqual(gotSyms, wantSyms) || gotRep != wantRep {
				t.Fatalf("Outliner.OutlineTree pass %d diff:\nsyms got=%+v want=%+v\nrep  got=%+v want=%+v", pass, gotSyms, wantSyms, gotRep, wantRep)
			}
			var bSyms []gts.OutlineSymbol
			var bRep gts.OutlineReport
			assertZeroNewHeaders(t, fmt.Sprintf("go Outliner.OutlineBound pass %d", pass), tree, func() {
				bSyms, bRep = outliner.OutlineBound(gts.Bind(tree))
			})
			if !reflect.DeepEqual(bSyms, wantSyms) || bRep != wantRep {
				t.Fatalf("Outliner.OutlineBound pass %d diff", pass)
			}
		}

		// Outliner with ancestor predicates & directives.
		predOutliner, err := gts.NewOutliner(lang, predDirTagsQuery, gts.WithOutlineOwnerRules(ownerRules))
		if err != nil {
			t.Fatalf("NewOutliner predDir: %v", err)
		}
		wantPredSyms, wantPredRep := predOutliner.OutlineTree(eager)
		for pass := 0; pass < 2; pass++ {
			var gotSyms []gts.OutlineSymbol
			var gotRep gts.OutlineReport
			assertZeroNewHeaders(t, fmt.Sprintf("go Outliner(pred+dir) pass %d", pass), tree, func() {
				gotSyms, gotRep = predOutliner.OutlineTree(tree)
			})
			if !reflect.DeepEqual(gotSyms, wantPredSyms) || gotRep != wantPredRep {
				t.Fatalf("Outliner(pred+dir) pass %d diff:\nsyms got=%+v want=%+v\nrep  got=%+v want=%+v", pass, gotSyms, wantPredSyms, gotRep, wantPredRep)
			}
		}

		// Outliner with exact MatchLimit (n vs n+1 with interleaved rejected predicate matches).
		limitQuery := `
((function_declaration name: (identifier) @name) @definition.function
  (#not-eq? @name "Top"))
((method_declaration name: (field_identifier) @name) @definition.method)
`
		for _, lim := range []uint32{1, 2, 3} {
			limOutliner, err := gts.NewOutliner(lang, limitQuery, gts.WithOutlineOwnerRules(ownerRules), gts.WithOutlineMatchLimit(lim))
			if err != nil {
				t.Fatalf("NewOutliner limit=%d: %v", lim, err)
			}
			wantLSyms, wantLRep := limOutliner.OutlineTree(eager)
			var gotLSyms []gts.OutlineSymbol
			var gotLRep gts.OutlineReport
			assertZeroNewHeaders(t, fmt.Sprintf("go Outliner(limit=%d)", lim), tree, func() {
				gotLSyms, gotLRep = limOutliner.OutlineTree(tree)
			})
			if !reflect.DeepEqual(gotLSyms, wantLSyms) || gotLRep != wantLRep {
				t.Fatalf("Outliner(limit=%d) diff:\nsyms got=%+v want=%+v\nrep  got=%+v want=%+v", lim, gotLSyms, wantLSyms, gotLRep, wantLRep)
			}
		}

		// Outliner with tiny work budget triggering Truncated without allocating headers.
		budgetOutliner, err := gts.NewOutliner(lang, tagsQuery, gts.WithOutlineMatchWorkBudget(5))
		if err != nil {
			t.Fatalf("NewOutliner budget: %v", err)
		}
		var budRep gts.OutlineReport
		assertZeroNewHeaders(t, "go Outliner(workBudget=5)", tree, func() {
			_, budRep = budgetOutliner.OutlineTree(tree)
		})
		if !budRep.Truncated {
			t.Fatalf("expected Truncated=true for workBudget=5, got %+v", budRep)
		}
	})

	t.Run("typescript_clean_and_error", func(t *testing.T) {
		src := []byte(`
interface Root { id: number }
interface Sub extends Root { name: string }
class Base<T> { val?: T }
class Child extends Base<string> implements Root, Sub {
	id = 1;
	name = "x";
	method(a: number, b?: string, ...rest: number[]): void {
		const f = (x: number) => x + 1;
		const c1 = new Base<number>();
		const c2 = new a.b.Bar(1, ...rest);
		const c3 = new (getCtor())(1, 2);
		f(1, @@@);
	}
}
`)
		entry, lang, tree := parseEntryForDirectCoreTest(t, "typescript", src)
		defer tree.Release()
		eager := CcoreTestEager(tree)
		defer eager.Release()

		kinds := gts.FactAll | gts.FactDeclarations | gts.FactSignatures | gts.FactCallArguments | gts.FactConstructorCalls
		prog, err := gts.NewFactProgramWithOptions(lang, kinds,
			gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
			gts.WithSignatureRules(grammars.SignatureRules(*entry)),
			gts.WithCallArgumentRules(grammars.CallArgumentRules(*entry)),
		)
		if err != nil {
			t.Fatalf("NewFactProgramWithOptions ts: %v", err)
		}
		wantFacts := prog.Extract(eager)
		var gotFacts gts.FactSet
		assertZeroNewHeaders(t, "ts FactProgram.Extract", tree, func() {
			gotFacts = prog.Extract(tree)
		})
		if !reflect.DeepEqual(gotFacts, wantFacts) {
			t.Fatalf("ts FactProgram diff:\ngot:  %+v\nwant: %+v", gotFacts, wantFacts)
		}

		wantDefs := gts.ExtractDefinitionSpans(eager)
		wantCalls := gts.ExtractCalls(eager)
		wantHer := gts.ExtractHeritage(eager)
		var gotDefs []gts.DefinitionSpan
		var gotCalls []gts.CallRef
		var gotHer []gts.HeritageRef
		assertZeroNewHeaders(t, "ts Understanding", tree, func() {
			gotDefs = gts.ExtractDefinitionSpans(tree)
			gotCalls = gts.ExtractCalls(tree)
			gotHer = gts.ExtractHeritage(tree)
		})
		if !reflect.DeepEqual(gotDefs, wantDefs) || !reflect.DeepEqual(gotCalls, wantCalls) || !reflect.DeepEqual(gotHer, wantHer) {
			t.Fatalf("ts Understanding diff:\ndefs=%v calls=%v her=%v", reflect.DeepEqual(gotDefs, wantDefs), reflect.DeepEqual(gotCalls, wantCalls), reflect.DeepEqual(gotHer, wantHer))
		}

		if tq := grammars.ResolveTagsQuery(*entry); tq != "" {
			tagger, err := gts.NewTagger(lang, tq)
			if err != nil {
				t.Fatalf("ts NewTagger: %v", err)
			}
			wantTags := tagger.TagTree(eager)
			var gotTags []gts.Tag
			assertZeroNewHeaders(t, "ts Tagger.TagTree", tree, func() {
				gotTags = tagger.TagTree(tree)
			})
			if !reflect.DeepEqual(gotTags, wantTags) {
				t.Fatalf("ts Tagger diff")
			}

			outliner, err := gts.NewOutliner(lang, tq, gts.WithOutlineOwnerRules(grammars.OutlineOwnerRules(*entry)))
			if err != nil {
				t.Fatalf("ts NewOutliner: %v", err)
			}
			wantSyms, wantRep := outliner.OutlineTree(eager)
			var gotSyms []gts.OutlineSymbol
			var gotRep gts.OutlineReport
			assertZeroNewHeaders(t, "ts Outliner.OutlineTree", tree, func() {
				gotSyms, gotRep = outliner.OutlineTree(tree)
			})
			if !reflect.DeepEqual(gotSyms, wantSyms) || gotRep != wantRep {
				t.Fatalf("ts Outliner diff:\nrep got=%+v want=%+v", gotRep, wantRep)
			}
			if !gotRep.TreeHasError {
				t.Fatalf("expected ts malformed TreeHasError=true, got %+v", gotRep)
			}
		}
	})

	t.Run("python_java_starlark", func(t *testing.T) {
		cases := []struct {
			lang string
			src  []byte
		}{
			{
				lang: "python",
				src: []byte(`import os, sys as s
from .pkg.mod import (
    alpha as a,
    beta,
)

class Child(Base1, pkg.Base2, metaclass=Meta):
    def run(self, x):
        return helper(x)
`),
			},
			{
				lang: "java",
				src: []byte(`package com.example.app;

import java.util.List;
import static java.lang.Math.max;
import java.io.*;

public class Service extends /* base */ BaseService implements /* api */ AutoCloseable, Runnable {
    public Service() {}
    public void run() {
        max(1, 2);
    }
}
interface Api extends BaseApi {}
record Pair(int a, int b) implements Comparable {}
enum Mode implements Runnable { FAST, SAFE; public void run() {} }
`),
			},
			{
				lang: "starlark",
				src: []byte(`  load("//rules:defs.bzl", "my_rule", alias_fn = "other_fn")

def build(name):
    my_rule(name = name)
`),
			},
		}
		for _, tc := range cases {
			t.Run(tc.lang, func(t *testing.T) {
				entry, lang, tree := parseEntryForDirectCoreTest(t, tc.lang, tc.src)
				defer tree.Release()
				eager := CcoreTestEager(tree)
				defer eager.Release()

				prog, err := gts.NewFactProgramWithOptions(lang, gts.FactAll|gts.FactDeclarations|gts.FactSignatures|gts.FactCallArguments,
					gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
					gts.WithSignatureRules(grammars.SignatureRules(*entry)),
					gts.WithCallArgumentRules(grammars.CallArgumentRules(*entry)),
				)
				if err != nil {
					t.Fatalf("NewFactProgramWithOptions %s: %v", tc.lang, err)
				}
				wantFacts := prog.Extract(eager)
				var gotFacts gts.FactSet
				assertZeroNewHeaders(t, tc.lang+" FactProgram", tree, func() {
					gotFacts = prog.Extract(tree)
				})
				if !reflect.DeepEqual(gotFacts, wantFacts) {
					t.Fatalf("%s FactProgram diff:\ngot:  %+v\nwant: %+v", tc.lang, gotFacts, wantFacts)
				}

				wantImp := gts.ExtractImports(eager)
				wantDefs := gts.ExtractDefinitionSpans(eager)
				wantCalls := gts.ExtractCalls(eager)
				wantHer := gts.ExtractHeritage(eager)
				var gotImp []gts.ImportRef
				var gotDefs []gts.DefinitionSpan
				var gotCalls []gts.CallRef
				var gotHer []gts.HeritageRef
				assertZeroNewHeaders(t, tc.lang+" Imports+Understanding", tree, func() {
					gotImp = gts.ExtractImports(tree)
					gotDefs = gts.ExtractDefinitionSpans(tree)
					gotCalls = gts.ExtractCalls(tree)
					gotHer = gts.ExtractHeritage(tree)
				})
				if len(wantImp) == 0 {
					t.Fatalf("%s expected non-empty imports", tc.lang)
				}
				if !reflect.DeepEqual(gotImp, wantImp) {
					t.Fatalf("%s Imports diff:\ngot:  %+v\nwant: %+v", tc.lang, gotImp, wantImp)
				}
				if !reflect.DeepEqual(gotDefs, wantDefs) || !reflect.DeepEqual(gotCalls, wantCalls) || !reflect.DeepEqual(gotHer, wantHer) {
					t.Fatalf("%s Understanding diff", tc.lang)
				}
			})
		}
	})

	t.Run("stopped_and_edited_trees", func(t *testing.T) {
		entry := grammars.DetectLanguageByName("go")
		lang := entry.Language()
		src := []byte("package p\n\nfunc Alpha(x int) int { return Beta(x) }\nfunc Beta(y int) int { return y }\n")
		p := gts.NewParser(lang)
		p.SetParseWorkLimits(gts.ParseWorkLimits{NodeLimit: 1})
		stopped, err := p.Parse(src)
		if err != nil || stopped == nil {
			t.Fatalf("stopped parse: %v", err)
		}
		defer stopped.Release()
		eagerStopped := CcoreTestEager(stopped)
		defer eagerStopped.Release()

		prog, err := gts.NewFactProgram(lang, gts.FactAll)
		if err != nil {
			t.Fatal(err)
		}
		outliner, err := gts.NewOutliner(lang, grammars.ResolveTagsQuery(*entry))
		if err != nil {
			t.Fatal(err)
		}
		tagger, err := gts.NewTagger(lang, grammars.ResolveTagsQuery(*entry))
		if err != nil {
			t.Fatal(err)
		}

		wantStoppedFacts := prog.Extract(eagerStopped)
		wantStoppedSyms, wantStoppedRep := outliner.OutlineTree(eagerStopped)
		wantStoppedTags := tagger.TagTree(eagerStopped)
		var gotStoppedFacts gts.FactSet
		var gotStoppedSyms []gts.OutlineSymbol
		var gotStoppedRep gts.OutlineReport
		var gotStoppedTags []gts.Tag
		assertZeroNewHeaders(t, "go stopped tree", stopped, func() {
			gotStoppedFacts = prog.Extract(stopped)
			gotStoppedSyms, gotStoppedRep = outliner.OutlineTree(stopped)
			gotStoppedTags = tagger.TagTree(stopped)
			_ = gts.ExtractDefinitionSpans(stopped)
			_ = gts.ExtractCalls(stopped)
			_ = gts.ExtractImports(stopped)
			_, _ = gts.EnclosingDefinition(stopped, 0)
		})
		if !reflect.DeepEqual(gotStoppedFacts, wantStoppedFacts) ||
			!reflect.DeepEqual(gotStoppedSyms, wantStoppedSyms) ||
			gotStoppedRep != wantStoppedRep ||
			!reflect.DeepEqual(gotStoppedTags, wantStoppedTags) {
			t.Fatalf("stopped tree diff: rep got=%+v want=%+v", gotStoppedRep, wantStoppedRep)
		}
		if !gotStoppedRep.TreeHasError {
			t.Fatalf("expected stopped tree TreeHasError=true, got %+v", gotStoppedRep)
		}

		// Normal parse -> edit -> incremental reparse -> zero headers + exact parity.
		p2 := gts.NewParser(lang)
		tree, err := p2.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		newSrc, edit := ccoreInsert(src, bytes.Index(src, []byte("Alpha")), 'X')
		tree.Edit(edit)
		next, err := p2.ParseIncremental(newSrc, tree)
		tree.Release()
		if err != nil || next == nil {
			t.Fatalf("ParseIncremental: %v", err)
		}
		defer next.Release()
		eagerNext := CcoreTestEager(next)
		defer eagerNext.Release()

		wantNextFacts := prog.Extract(eagerNext)
		wantNextSyms, wantNextRep := outliner.OutlineTree(eagerNext)
		var gotNextFacts gts.FactSet
		var gotNextSyms []gts.OutlineSymbol
		var gotNextRep gts.OutlineReport
		assertZeroNewHeaders(t, "go edited+reparsed tree", next, func() {
			gotNextFacts = prog.Extract(next)
			gotNextSyms, gotNextRep = outliner.OutlineTree(next)
		})
		if !reflect.DeepEqual(gotNextFacts, wantNextFacts) || !reflect.DeepEqual(gotNextSyms, wantNextSyms) || gotNextRep != wantNextRep {
			t.Fatalf("edited+reparsed tree diff")
		}
	})

	t.Run("refused_edit_overlay_and_offset_root", func(t *testing.T) {
		src := []byte("package p\n\nfunc Alpha() { Beta() }\n")
		entry, lang, tree := parseEntryForDirectCoreTest(t, "go", src)
		defer tree.Release()

		// Hold a child and force overlay via CcoreTestSparseOff.
		held := tree.RootNode().Child(1)
		if held == nil {
			t.Fatal("missing child")
		}
		origStart := held.StartByte()
		restore := CcoreTestSparseOff()
		shiftedSrc := append([]byte("   "), src...)
		tree.Edit(gts.InputEdit{
			StartByte:   0,
			OldEndByte:  0,
			NewEndByte:  3,
			StartPoint:  gts.Point{Row: 0, Column: 0},
			OldEndPoint: gts.Point{Row: 0, Column: 0},
			NewEndPoint: gts.Point{Row: 0, Column: 3},
		})
		restore()
		if !CcoreTestOwnerOverlayActive(tree) {
			t.Fatal("expected edit overlay to be active")
		}
		// Wrap the overlay root with shifted source so text slicing aligns with shifted byte spans.
		overlayTree := gts.NewTree(tree.RootNode(), shiftedSrc, lang)
		defer overlayTree.Release()

		prog, err := gts.NewFactProgram(lang, gts.FactAll)
		if err != nil {
			t.Fatal(err)
		}
		facts := prog.Extract(overlayTree)
		if len(facts.Definitions) != 1 || facts.Definitions[0].StartByte != origStart+3 {
			t.Fatalf("overlay FactProgram got stale/wrong start: %+v (want %d)", facts.Definitions, origStart+3)
		}
		defs := gts.ExtractDefinitionSpans(overlayTree)
		if len(defs) != 1 || defs[0].StartByte != origStart+3 {
			t.Fatalf("overlay ExtractDefinitionSpans got %+v, want start %d", defs, origStart+3)
		}
		imps := gts.ExtractImports(overlayTree)
		if len(imps) != 1 || imps[0].StartByte != 3 {
			t.Fatalf("overlay ExtractImports got %+v, want start 3", imps)
		}
		tagger, err := gts.NewTagger(lang, grammars.ResolveTagsQuery(*entry))
		if err != nil {
			t.Fatal(err)
		}
		tags := tagger.TagTree(overlayTree)
		if len(tags) == 0 || tags[0].Range.StartByte != origStart+3 {
			t.Fatalf("overlay Tagger got %+v, want start %d", tags, origStart+3)
		}
		outliner, err := gts.NewOutliner(lang, grammars.ResolveTagsQuery(*entry))
		if err != nil {
			t.Fatal(err)
		}
		syms, rep := outliner.OutlineTree(overlayTree)
		if rep.Symbols != 1 || syms[0].Range.StartByte != origStart+3 {
			t.Fatalf("overlay Outliner got syms=%+v rep=%+v, want start %d", syms, rep, origStart+3)
		}

		// Offset-root tree must also fall back and report shifted ranges.
		_, _, baseTree := parseEntryForDirectCoreTest(t, "go", src)
		defer baseTree.Release()
		baseStart := baseTree.RootNode().Child(1).StartByte()
		const byteOff = uint32(10)
		offsetRoot := baseTree.RootNodeWithOffset(byteOff, gts.Point{Row: 2, Column: 3})
		paddedSrc := append(bytes.Repeat([]byte(" "), int(byteOff)), src...)
		offsetTree := gts.NewTree(offsetRoot, paddedSrc, lang)
		defer offsetTree.Release()

		offFacts := prog.Extract(offsetTree)
		if len(offFacts.Definitions) != 1 || offFacts.Definitions[0].StartByte != baseStart+byteOff {
			t.Fatalf("offset FactProgram got %+v, want start %d", offFacts.Definitions, baseStart+byteOff)
		}
		offSyms, _ := outliner.OutlineTree(offsetTree)
		if len(offSyms) != 1 || offSyms[0].Range.StartByte != baseStart+byteOff || offSyms[0].Range.StartPoint.Row < 2 {
			t.Fatalf("offset Outliner got %+v", offSyms)
		}
		offTags := tagger.TagTree(offsetTree)
		if len(offTags) == 0 || offTags[0].Range.StartByte != baseStart+byteOff {
			t.Fatalf("offset Tagger got %+v", offTags)
		}
	})

	t.Run("wrapped_subtree", func(t *testing.T) {
		src := []byte("package p\n\ntype Box struct {\n\tField int\n}\n\nfunc Work(x int) { _ = x }\n")
		entry, lang, donor := parseEntryForDirectCoreTest(t, "go", src)
		defer donor.Release()
		eagerDonor := CcoreTestEager(donor)
		defer eagerDonor.Release()

		// Wrap the type_declaration subtree and verify parent ancestry above root works cleanly.
		var sub, eagerSub *gts.Node
		for i := 0; i < donor.RootNode().ChildCount(); i++ {
			c := donor.RootNode().Child(i)
			if c.Type(lang) == "type_declaration" {
				sub = c
				eagerSub = eagerDonor.RootNode().Child(i)
				break
			}
		}
		if sub == nil || eagerSub == nil {
			t.Fatal("type_declaration not found")
		}
		wrapped := gts.NewTree(sub, src, lang)
		defer wrapped.Release()
		eagerWrapped := gts.NewTree(eagerSub, src, lang)
		defer eagerWrapped.Release()

		prog, err := gts.NewFactProgramWithOptions(lang, gts.FactAll|gts.FactDeclarations|gts.FactSignatures,
			gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
			gts.WithSignatureRules(grammars.SignatureRules(*entry)),
		)
		if err != nil {
			t.Fatal(err)
		}
		ancQuery := `((type_spec name: (type_identifier) @name) @definition.type (#has-ancestor? @name "source_file") (#has-parent? @definition.type "type_declaration"))`
		tagger, err := gts.NewTagger(lang, ancQuery)
		if err != nil {
			t.Fatal(err)
		}
		outliner, err := gts.NewOutliner(lang, ancQuery)
		if err != nil {
			t.Fatal(err)
		}

		wantFacts := prog.Extract(eagerWrapped)
		wantTags := tagger.TagTree(eagerWrapped)
		wantSyms, wantRep := outliner.OutlineTree(eagerWrapped)
		fieldOff := uint32(bytes.Index(src, []byte("Field")))
		wantEnc, wantEncOK := gts.EnclosingDefinition(eagerWrapped, fieldOff)

		var gotFacts gts.FactSet
		var gotTags []gts.Tag
		var gotSyms []gts.OutlineSymbol
		var gotRep gts.OutlineReport
		var gotEnc gts.DefinitionSpan
		var gotEncOK bool
		assertZeroNewHeaders(t, "wrapped subtree consumers", donor, func() {
			gotFacts = prog.Extract(wrapped)
			gotTags = tagger.TagTree(wrapped)
			gotSyms, gotRep = outliner.OutlineTree(wrapped)
			gotEnc, gotEncOK = gts.EnclosingDefinition(wrapped, fieldOff)
		})
		if !reflect.DeepEqual(gotFacts, wantFacts) {
			t.Fatalf("wrapped FactProgram diff:\ngot:  %+v\nwant: %+v", gotFacts, wantFacts)
		}
		if !reflect.DeepEqual(gotTags, wantTags) || len(gotTags) != 1 {
			t.Fatalf("wrapped Tagger diff: got=%+v want=%+v", gotTags, wantTags)
		}
		if !reflect.DeepEqual(gotSyms, wantSyms) || gotRep != wantRep || gotRep.Symbols != 1 {
			t.Fatalf("wrapped Outliner diff: got=(%+v,%+v) want=(%+v,%+v)", gotSyms, gotRep, wantSyms, wantRep)
		}
		if gotEncOK != wantEncOK || gotEnc != wantEnc {
			t.Fatalf("wrapped EnclosingDefinition diff: got=(%+v,%v) want=(%+v,%v)", gotEnc, gotEncOK, wantEnc, wantEncOK)
		}
	})

	t.Run("utf16_tagger_directives", func(t *testing.T) {
		entry := grammars.DetectLanguageByName("go")
		lang := entry.Language()
		// Contains an astral emoji (4 UTF-8 bytes, 2 UTF-16 code units) before the function.
		utf8Src := "package p\n// 😀\nfunc Hello() {}\n"
		units := utf16.Encode([]rune(utf8Src))
		p := gts.NewParser(lang)
		tree, err := p.ParseUTF16(units)
		if err != nil || tree == nil {
			t.Fatalf("ParseUTF16: %v", err)
		}
		defer tree.Release()

		tagger, err := gts.NewTagger(lang, `
((function_declaration name: (identifier) @name) @definition.function
  (#offset! @name 0 1 0 -1))
`)
		if err != nil {
			t.Fatal(err)
		}
		eagerUTF16 := CcoreTestEager(tree)
		defer eagerUTF16.Release()
		wantUTF8Tags := tagger.TagTree(eagerUTF16)
		for pass := 0; pass < 2; pass++ {
			var gotUTF8 []gts.Tag
			var got []gts.UTF16Tag
			assertZeroNewHeaders(t, fmt.Sprintf("utf16 Tagger.TagTreeUTF16 pass %d", pass), tree, func() {
				gotUTF8 = tagger.TagTree(tree)
				got = tagger.TagTreeUTF16(tree)
			})
			if !reflect.DeepEqual(gotUTF8, wantUTF8Tags) {
				t.Fatalf("pass %d: UTF8 tags diff got=%+v want=%+v", pass, gotUTF8, wantUTF8Tags)
			}
			if len(got) != 1 {
				t.Fatalf("pass %d: got %d tags (%+v), want 1", pass, len(got), got)
			}
			// "Hello" offset by (0,+1,0,-1) -> "ell" on row 2, cols [6,9).
			if got[0].Kind != "definition.function" || got[0].Name != "ell" {
				t.Fatalf("pass %d: unexpected tag %+v", pass, got[0])
			}
			if got[0].NameRange.StartPoint.Row != 2 || got[0].NameRange.StartPoint.Column != 6 || got[0].NameRange.EndPoint.Column != 9 {
				t.Fatalf("pass %d: unexpected UTF-16 NameRange %+v", pass, got[0].NameRange)
			}
		}

		// Verify #strip! + #offset! matches eager *Node path identically with zero headers.
		stripOffsetTagger, err := gts.NewTagger(lang, `
((function_declaration name: (identifier) @name) @definition.function
  (#offset! @name 0 1 0 -1)
  (#strip! @name "^H"))
`)
		if err != nil {
			t.Fatal(err)
		}
		wantStripUTF8 := stripOffsetTagger.TagTree(eagerUTF16)
		var gotStripUTF8 []gts.Tag
		var gotStripUTF16 []gts.UTF16Tag
		assertZeroNewHeaders(t, "utf16 Tagger strip+offset", tree, func() {
			gotStripUTF8 = stripOffsetTagger.TagTree(tree)
			gotStripUTF16 = stripOffsetTagger.TagTreeUTF16(tree)
		})
		if !reflect.DeepEqual(gotStripUTF8, wantStripUTF8) {
			t.Fatalf("strip+offset UTF8 diff: got=%+v want=%+v", gotStripUTF8, wantStripUTF8)
		}
		if len(gotStripUTF16) != 1 || gotStripUTF16[0].Name != "ello" || gotStripUTF16[0].NameRange.StartPoint.Column != 6 || gotStripUTF16[0].NameRange.EndPoint.Column != 9 {
			t.Fatalf("strip+offset UTF16 tag = %+v", gotStripUTF16)
		}

		// Offset splitting the 4-byte emoji UTF-8 sequence must skip the tag cleanly (no panic, zero headers).
		splitTagger, err := gts.NewTagger(lang, `
((comment) @definition.comment
  (#offset! @definition.comment 0 4 0 0))
`)
		if err != nil {
			t.Fatal(err)
		}
		var splitGot []gts.UTF16Tag
		assertZeroNewHeaders(t, "utf16 Tagger split-rune skip", tree, func() {
			splitGot = splitTagger.TagTreeUTF16(tree)
		})
		if len(splitGot) != 0 {
			t.Fatalf("expected mid-rune offset UTF-16 tag to be skipped, got %+v", splitGot)
		}
	})

	t.Run("fact_program_extract_into_clears_all_seven", func(t *testing.T) {
		entry, lang, tree := parseEntryForDirectCoreTest(t, "go", []byte("package p\nfunc F() {}\n"))
		defer tree.Release()
		otherEntry := grammars.DetectLanguageByName("json")
		otherLang := otherEntry.Language()
		otherTree, err := gts.NewParser(otherLang).Parse([]byte(`{"a":1}`))
		if err != nil {
			t.Fatal(err)
		}
		defer otherTree.Release()

		prog, err := gts.NewFactProgramWithOptions(lang, gts.FactAll|gts.FactDeclarations|gts.FactSignatures|gts.FactCallArguments,
			gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
			gts.WithSignatureRules(grammars.SignatureRules(*entry)),
			gts.WithCallArgumentRules(grammars.CallArgumentRules(*entry)),
		)
		if err != nil {
			t.Fatal(err)
		}
		seed := func() gts.FactSet {
			return gts.FactSet{
				Definitions:   []gts.DefinitionSpan{{Name: "d"}},
				Calls:         []gts.CallRef{{Name: "c"}},
				Heritage:      []gts.HeritageRef{{Name: "h"}},
				Imports:       []gts.ImportRef{{Name: "i"}},
				Declarations:  []gts.DeclarationFact{{Name: "dec"}},
				Signatures:    []gts.SignatureFact{{Name: "sig"}},
				CallArguments: []gts.CallArgumentFact{{Kind: "other"}},
			}
		}
		for name, badTree := range map[string]*gts.Tree{
			"nil":           nil,
			"nil_root":      gts.NewTree(nil, nil, lang),
			"lang_mismatch": otherTree,
		} {
			dst := seed()
			prog.ExtractInto(badTree, &dst)
			if len(dst.Definitions) != 0 || len(dst.Calls) != 0 || len(dst.Heritage) != 0 ||
				len(dst.Imports) != 0 || len(dst.Declarations) != 0 || len(dst.Signatures) != 0 ||
				len(dst.CallArguments) != 0 {
				t.Fatalf("%s: ExtractInto did not clear all 7 slices: %+v", name, dst)
			}
		}
	})

	t.Run("wide_signature_linear_arena", func(t *testing.T) {
		const paramCount = 250
		var b strings.Builder
		b.WriteString("package p\n\nfunc Wide(")
		for i := 0; i < paramCount; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "p%d int", i)
		}
		b.WriteString(") int {\n\treturn Wide(")
		for i := 0; i < paramCount; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "p%d", i)
		}
		b.WriteString(")\n}\n")
		src := []byte(b.String())

		entry, lang, tree := parseEntryForDirectCoreTest(t, "go", src)
		defer tree.Release()
		eager := CcoreTestEager(tree)
		defer eager.Release()

		prog, err := gts.NewFactProgramWithOptions(lang, gts.FactAll|gts.FactDeclarations|gts.FactSignatures|gts.FactCallArguments,
			gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
			gts.WithSignatureRules(grammars.SignatureRules(*entry)),
			gts.WithCallArgumentRules(grammars.CallArgumentRules(*entry)),
		)
		if err != nil {
			t.Fatal(err)
		}

		want := prog.Extract(eager)
		var got gts.FactSet
		assertZeroNewHeaders(t, "wide signature FactProgram", tree, func() {
			got = prog.Extract(tree)
		})
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("wide signature FactProgram mismatch vs eager")
		}
		if len(got.Signatures) != 1 || len(got.Signatures[0].Parameters) != paramCount {
			t.Fatalf("got signatures=%d params=%d, want 1/%d", len(got.Signatures), len(got.Signatures[0].Parameters), paramCount)
		}
		if len(got.CallArguments) != paramCount {
			t.Fatalf("got call args=%d, want %d", len(got.CallArguments), paramCount)
		}
	})

	t.Run("heritage_partial_source", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			src  string
			cut  string
		}{
			{
				name: "python",
				src:  "class Child(Base, Mixin):\n    pass\n",
				cut:  "class Child(",
			},
			{
				name: "typescript",
				src:  "class Child extends Base<T> implements Runnable {}\n",
				cut:  "class Child extends ",
			},
			{
				name: "java",
				src:  "class Child extends /* c */ Base implements I, J {}\n",
				cut:  "class Child extends /* c */ ",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				full := []byte(tc.src)
				cutIdx := len(tc.cut)
				_, lang, donor := parseEntryForDirectCoreTest(t, tc.name, full)
				defer donor.Release()
				eagerDonor := CcoreTestEager(donor)
				defer eagerDonor.Release()

				prog, err := gts.NewFactProgram(lang, gts.FactDefinitions|gts.FactHeritage)
				if err != nil {
					t.Fatal(err)
				}

				for _, mode := range []struct {
					label   string
					partial []byte
				}{
					{"cap_clamped", full[:cutIdx:cutIdx]},
					{"len_truncated", full[:cutIdx]},
				} {
					wrapped := gts.NewTree(donor.RootNode(), mode.partial, lang)
					eagerWrapped := gts.NewTree(eagerDonor.RootNode(), mode.partial, lang)

					wantHer := gts.ExtractHeritage(eagerWrapped)
					wantFacts := prog.Extract(eagerWrapped)

					var gotHer []gts.HeritageRef
					var gotFacts gts.FactSet
					assertZeroNewHeaders(t, tc.name+"/"+mode.label+" partial-source heritage", donor, func() {
						gotHer = gts.ExtractHeritage(wrapped)
						gotFacts = prog.Extract(wrapped)
					})
					wrapped.Release()
					eagerWrapped.Release()

					if len(wantHer) != 0 || len(gotHer) != 0 || len(wantFacts.Heritage) != 0 || len(gotFacts.Heritage) != 0 {
						t.Fatalf("%s: expected 0 heritage refs on partial source, got direct=%+v eager=%+v progDirect=%+v progEager=%+v",
							mode.label, gotHer, wantHer, gotFacts.Heritage, wantFacts.Heritage)
					}
					if !reflect.DeepEqual(gotFacts, wantFacts) {
						t.Fatalf("%s: FactProgram diff on partial source:\ngot:  %+v\nwant: %+v", mode.label, gotFacts, wantFacts)
					}
					if len(gotFacts.Definitions) != 1 || gotFacts.Definitions[0].Name != "Child" {
						t.Fatalf("%s: expected Child definition from partial source prefix, got %+v", mode.label, gotFacts.Definitions)
					}
				}
			})
		}
	})

	t.Run("wrapped_function_body_enclosing_definition", func(t *testing.T) {
		src := []byte("package p\n\nfunc Work(x int) int {\n\treturn x + 1\n}\n")
		_, lang, donor := parseEntryForDirectCoreTest(t, "go", src)
		defer donor.Release()
		eagerDonor := CcoreTestEager(donor)
		defer eagerDonor.Release()

		var funcDecl, eagerFuncDecl *gts.Node
		for i := 0; i < donor.RootNode().ChildCount(); i++ {
			c := donor.RootNode().Child(i)
			if c.Type(lang) == "function_declaration" {
				funcDecl = c
				eagerFuncDecl = eagerDonor.RootNode().Child(i)
				break
			}
		}
		if funcDecl == nil || eagerFuncDecl == nil {
			t.Fatal("function_declaration not found")
		}
		body := funcDecl.ChildByFieldName("body", lang)
		eagerBody := eagerFuncDecl.ChildByFieldName("body", lang)
		if body == nil || eagerBody == nil {
			t.Fatal("function body not found")
		}

		wrapped := gts.NewTree(body, src, lang)
		defer wrapped.Release()
		eagerWrapped := gts.NewTree(eagerBody, src, lang)
		defer eagerWrapped.Release()

		off := uint32(bytes.Index(src, []byte("x + 1")))
		wantEnc, wantOK := gts.EnclosingDefinition(eagerWrapped, off)
		if !wantOK || wantEnc.Name != "Work" || wantEnc.Kind != "function" {
			t.Fatalf("eager EnclosingDefinition = (%+v, %v), want function Work", wantEnc, wantOK)
		}

		var gotEnc gts.DefinitionSpan
		var gotOK bool
		assertZeroNewHeaders(t, "wrapped function body EnclosingDefinition", donor, func() {
			gotEnc, gotOK = gts.EnclosingDefinition(wrapped, off)
		})
		if gotOK != wantOK || gotEnc != wantEnc {
			t.Fatalf("wrapped EnclosingDefinition = (%+v, %v), want (%+v, %v)", gotEnc, gotOK, wantEnc, wantOK)
		}
	})

	t.Run("tagger_core_caps_buf_clears_high_water", func(t *testing.T) {
		src := []byte("package p\n\nfunc PrefixBig(a int) int { return a }\nfunc Small() {}\n")
		_, lang, tree := parseEntryForDirectCoreTest(t, "go", src)
		defer tree.Release()
		eager := CcoreTestEager(tree)
		defer eager.Release()

		qShortFinal := `
((function_declaration name: (identifier) @name parameters: (parameter_list) @p result: (type_identifier) @r body: (block) @b) @definition.function
  (#strip! @name "^Prefix"))
((function_declaration name: (identifier) @name) @definition.function
  (#eq? @name "Small")
  (#strip! @name "^NeverMatches"))
`
		tg1, err := gts.NewTagger(lang, qShortFinal)
		if err != nil {
			t.Fatal(err)
		}
		want1 := tg1.TagTree(eager)
		var got1 []gts.Tag
		assertZeroNewHeaders(t, "tagger shorter final match", tree, func() {
			got1 = tg1.TagTree(tree)
		})
		if !reflect.DeepEqual(got1, want1) {
			t.Fatalf("shorter final match tags diff:\ngot:  %+v\nwant: %+v", got1, want1)
		}
		if dirty := TaggerCoreCapsDirtyCountForTest(tg1); dirty != 0 {
			t.Fatalf("shorter final match left %d dirty entries in coreCapsBuf backing array", dirty)
		}

		qSelectAdjacent := `
((function_declaration name: (identifier) @name parameters: (parameter_list) @params body: (block) @body) @definition.function
  (#strip! @name "^Prefix")
  (#select-adjacent! @name @body))
`
		tg2, err := gts.NewTagger(lang, qSelectAdjacent)
		if err != nil {
			t.Fatal(err)
		}
		want2 := tg2.TagTree(eager)
		var got2 []gts.Tag
		assertZeroNewHeaders(t, "tagger select-adjacent shrink", tree, func() {
			got2 = tg2.TagTree(tree)
		})
		if !reflect.DeepEqual(got2, want2) {
			t.Fatalf("select-adjacent tags diff:\ngot:  %+v\nwant: %+v", got2, want2)
		}
		if dirty := TaggerCoreCapsDirtyCountForTest(tg2); dirty != 0 {
			t.Fatalf("select-adjacent shrink left %d dirty entries in coreCapsBuf backing array", dirty)
		}
	})
}

func TestDirectCoreConsumersConcurrentSafety(t *testing.T) {
	srcA := []byte(`package a
import "fmt"
type Alpha struct { x int }
func (a *Alpha) Run(n int) int { fmt.Println(n); return n + 1 }
func First() int { return 1 }
`)
	srcB := []byte(`package b
import "strings"
type Beta struct { y string }
func (b *Beta) Format(s string, parts ...string) string { return strings.Join(parts, s) }
func Second() string { return "two" }
func Third() string { return "three" }
`)
	entry, lang, treeA := parseEntryForDirectCoreTest(t, "go", srcA)
	defer treeA.Release()
	_, _, treeB := parseEntryForDirectCoreTest(t, "go", srcB)
	releasedB := false
	defer func() {
		if !releasedB {
			treeB.Release()
		}
	}()

	prog, err := gts.NewFactProgramWithOptions(lang, gts.FactAll|gts.FactDeclarations|gts.FactSignatures|gts.FactCallArguments,
		gts.WithDeclarationRules(grammars.DeclarationRules(*entry)),
		gts.WithSignatureRules(grammars.SignatureRules(*entry)),
		gts.WithCallArgumentRules(grammars.CallArgumentRules(*entry)),
	)
	if err != nil {
		t.Fatal(err)
	}
	outlineQuery := grammars.ResolveTagsQuery(*entry) + `
((function_declaration name: (identifier) @name) @definition.function
  (#has-ancestor? @name "source_file")
  (#strip! @name "^$"))
`
	outliner, err := gts.NewOutliner(lang, outlineQuery, gts.WithOutlineOwnerRules(grammars.OutlineOwnerRules(*entry)))
	if err != nil {
		t.Fatal(err)
	}

	wantFactsA := prog.Extract(treeA)
	wantFactsB := prog.Extract(treeB)
	wantSymsA, wantRepA := outliner.OutlineTree(treeA)
	wantSymsB, wantRepB := outliner.OutlineTree(treeB)

	hA0, _ := CcoreTestViewHeaders(treeA)
	hB0, _ := CcoreTestViewHeaders(treeB)
	if hA0 != 1 || hB0 != 1 {
		t.Fatalf("expected 1 root header each before concurrent run, got A=%d B=%d", hA0, hB0)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			var dst gts.FactSet
			for i := 0; i < 40; i++ {
				if (id+i)%2 == 0 {
					prog.ExtractInto(treeA, &dst)
					if !reflect.DeepEqual(dst, wantFactsA) {
						t.Errorf("worker %d treeA FactProgram mismatch", id)
						return
					}
					syms, rep := outliner.OutlineTree(treeA)
					if !reflect.DeepEqual(syms, wantSymsA) || rep != wantRepA {
						t.Errorf("worker %d treeA Outliner mismatch", id)
						return
					}
				} else {
					prog.ExtractInto(treeB, &dst)
					if !reflect.DeepEqual(dst, wantFactsB) {
						t.Errorf("worker %d treeB FactProgram mismatch", id)
						return
					}
					syms, rep := outliner.OutlineTree(treeB)
					if !reflect.DeepEqual(syms, wantSymsB) || rep != wantRepB {
						t.Errorf("worker %d treeB Outliner mismatch", id)
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()

	hA1, _ := CcoreTestViewHeaders(treeA)
	hB1, _ := CcoreTestViewHeaders(treeB)
	if hA1 != hA0 || hB1 != hB0 {
		t.Fatalf("concurrent run allocated headers: A %d->%d, B %d->%d", hA0, hA1, hB0, hB1)
	}

	// Edit + reparse treeA and release treeB; verify shared prog and outliner stay accurate.
	treeB.Release()
	releasedB = true
	p := gts.NewParser(lang)
	editedSrcA, edit := ccoreInsert(srcA, bytes.Index(srcA, []byte("First")), 'Z')
	treeA.Edit(edit)
	nextA, err := p.ParseIncremental(editedSrcA, treeA)
	if err != nil || nextA == nil {
		t.Fatalf("ParseIncremental treeA: %v", err)
	}
	defer nextA.Release()
	eagerNextA := CcoreTestEager(nextA)
	defer eagerNextA.Release()

	wantEditedFacts := prog.Extract(eagerNextA)
	wantEditedSyms, wantEditedRep := outliner.OutlineTree(eagerNextA)
	var gotEditedFacts gts.FactSet
	var gotEditedSyms []gts.OutlineSymbol
	var gotEditedRep gts.OutlineReport
	assertZeroNewHeaders(t, "post-edit+release shared prog/outliner", nextA, func() {
		gotEditedFacts = prog.Extract(nextA)
		gotEditedSyms, gotEditedRep = outliner.OutlineTree(nextA)
	})
	if !reflect.DeepEqual(gotEditedFacts, wantEditedFacts) || !reflect.DeepEqual(gotEditedSyms, wantEditedSyms) || gotEditedRep != wantEditedRep {
		t.Fatalf("post-edit+release mismatch")
	}
}
