//go:build cgo && treesitter_c_parity

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	cgoharness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/editsession"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestAdjustEditOffsetsForRemoval(t *testing.T) {
	tests := []struct {
		name  string
		edits []ChainEdit
		start int
		end   int
		want  []ChainEdit
		valid bool
	}{
		{
			name:  "before edit",
			edits: []ChainEdit{{Start: 5, OldEnd: 7, Replacement: "Q"}, {Start: 10, OldEnd: 11}},
			start: 1, end: 2,
			want: []ChainEdit{{Start: 4, OldEnd: 6, Replacement: "Q"}, {Start: 9, OldEnd: 10}}, valid: true,
		},
		{
			name:  "after edit",
			edits: []ChainEdit{{Start: 5, OldEnd: 7, Replacement: "Q"}},
			start: 9, end: 10,
			want: []ChainEdit{{Start: 5, OldEnd: 7, Replacement: "Q"}}, valid: true,
		},
		{
			name:  "between edits",
			edits: []ChainEdit{{Start: 1, OldEnd: 2, Replacement: "XYZ"}, {Start: 6, OldEnd: 7}},
			start: 3, end: 4,
			want: []ChainEdit{{Start: 1, OldEnd: 2, Replacement: "XYZ"}, {Start: 5, OldEnd: 6}}, valid: true,
		},
		{
			name:  "inside edit",
			edits: []ChainEdit{{Start: 4, OldEnd: 7, Replacement: "x"}},
			start: 5, end: 6, valid: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := adjustEditOffsetsForRemoval(tc.edits, tc.start, tc.end)
			if ok != tc.valid {
				t.Fatalf("valid = %t, want %t", ok, tc.valid)
			}
			if ok && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("adjustEditOffsetsForRemoval = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestDDMinFindsMinimalSubset(t *testing.T) {
	src := []byte("aaaa(bbbb)cccc[dddd]")
	// Interesting while both '(' and ']' remain.
	got := shrinkBytes(src, func(candidate []byte) bool {
		return bytes.IndexByte(candidate, '(') >= 0 && bytes.IndexByte(candidate, ']') >= 0
	}, newShrinkBudget(100000, 0))
	if string(got) != "(]" {
		t.Fatalf("shrinkBytes = %q, want %q", got, "(]")
	}
}

func TestDDMinKeepsWholeInputWhenNothingCanGo(t *testing.T) {
	units := []int{1, 2, 3}
	got := ddmin(units, func(c []int) bool { return len(c) == 3 }, newShrinkBudget(100000, 0))
	if len(got) != 3 {
		t.Fatalf("ddmin removed required units: %v", got)
	}
}

func TestDiffEdit(t *testing.T) {
	cases := []struct {
		before, after         string
		start, oldEnd, newEnd int
	}{
		{"abc", "abxc", 2, 2, 3},
		{"abc", "ac", 1, 2, 1},
		{"abc", "axc", 1, 2, 2},
		{"aaa", "aaaa", 3, 3, 4},
		{"héllo", "hxllo", 1, 3, 2},
	}
	for _, tc := range cases {
		s, oe, ne := diffEdit([]byte(tc.before), []byte(tc.after))
		if s != tc.start || oe != tc.oldEnd || ne != tc.newEnd {
			t.Errorf("diffEdit(%q, %q) = %d,%d,%d; want %d,%d,%d", tc.before, tc.after, s, oe, ne, tc.start, tc.oldEnd, tc.newEnd)
		}
		b := []byte(tc.before)
		a := []byte(tc.after)
		rebuilt := editsession.ApplyEdit(b, s, oe, a[s:ne])
		if !bytes.Equal(rebuilt, a) {
			t.Errorf("editsession.ApplyEdit(diffEdit(%q, %q)) = %q", tc.before, tc.after, rebuilt)
		}
	}
}

func TestDivergenceSignatureIgnoresOffsets(t *testing.T) {
	a := &cgoharness.DumpV1Divergence{Path: "/program/list[3]/pipeline[0]", Category: "range", GoValue: "0:0-1:2 @0..9", CValue: "0:0-1:3 @0..10"}
	b := &cgoharness.DumpV1Divergence{Path: "/program/pipeline[0]", Category: "range", GoValue: "0:0-0:2 @0..2", CValue: "0:0-0:3 @0..3"}
	if divergenceSignature(a) != divergenceSignature(b) {
		t.Fatalf("range signatures differ: %q vs %q", divergenceSignature(a), divergenceSignature(b))
	}
	c := &cgoharness.DumpV1Divergence{Path: "/program/pipeline[0]", Category: "type", GoValue: "pipeline", CValue: "redirected_statement"}
	if got, want := divergenceSignature(c), "type:pipeline|redirected_statement@pipeline"; got != want {
		t.Fatalf("type signature = %q, want %q", got, want)
	}
	if divergenceSignature(nil) != "digest-only" {
		t.Fatalf("nil divergence signature = %q", divergenceSignature(nil))
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name      string
		cHasError bool
		out       RouteOutcome
		want      string
	}{
		{"match", false, RouteOutcome{Match: true}, "match"},
		{"recovery go clean", true, RouteOutcome{StopReason: "accepted"}, "recovery:c-error-go-clean"},
		{"recovery both", true, RouteOutcome{StopReason: "accepted", HasError: true}, "recovery:both-error"},
		{"go error on valid", false, RouteOutcome{StopReason: "accepted", HasError: true}, "valid:go-error"},
		{"external", false, RouteOutcome{StopReason: "accepted", Leaf: &LeafDiff{GoExternal: true}}, "valid:token-external-scanner"},
		{"token type", false, RouteOutcome{StopReason: "accepted", Leaf: &LeafDiff{SameSpan: true}}, "valid:token-type"},
		{"structure", false, RouteOutcome{StopReason: "accepted", Divergence: &cgoharness.DumpV1Divergence{Category: "shape"}}, "valid:structure-shape"},
		{"timeout", false, RouteOutcome{StopReason: "timeout"}, "go-stopped:timeout"},
	}
	for _, tc := range cases {
		if got := classify(tc.cHasError, tc.out); got != tc.want {
			t.Errorf("%s: classify = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCorpusFilePathRejectsEscapes(t *testing.T) {
	if _, err := corpusFilePath("/corpus", "go", "src/a.go"); err != nil {
		t.Fatalf("inside path rejected: %v", err)
	}
	for _, rel := range []string{"../x", "a/../../x", "/etc/passwd"} {
		if _, err := corpusFilePath("/corpus", "go", rel); err == nil {
			t.Errorf("path %q accepted", rel)
		}
	}
}

// The first case shrank from a V8 native-syntax file to four bytes. A
// skipped '%' before a reduce/shift conflict used to kill every Go version.
func TestRecoveryEquivSkippedGapBeforeConflict(t *testing.T) {
	t.Chdir("../..") // The locked C loader resolves paths from the harness root.
	h, err := newHarness("javascript", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	for _, source := range []string{";;%t", "a();%b();", "a();%b();c();%d();"} {
		t.Run(source, func(t *testing.T) {
			r := h.recoveryEquiv([]byte(source), "skipped-gap")
			if r.Error != "" || !r.CHasError || !r.HasErrorAgrees || !r.ErrorsOverlap || !r.CleanSubtrees {
				t.Fatalf("recovery equivalence: %+v", r)
			}
		})
	}
}

func TestUnsupportedMismatchControls(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config
	}{
		{name: "compact route", cfg: config{mode: "check", grammar: "bash", route: "compact"}},
		{name: "minroute mode", cfg: config{mode: "minroute", grammar: "bash"}},
		{name: "no conflict policies", cfg: config{mode: "check", grammar: "bash", noPolicies: true}},
		{name: "compact rejected before harness construction", cfg: config{mode: "check", grammar: "no-such-grammar", route: "compact"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(tc.cfg, &out)
			if err == nil {
				t.Fatal("unsupported control accepted")
			}
			if !strings.Contains(err.Error(), "retired") && !strings.Contains(err.Error(), "unsupported") {
				t.Fatalf("error = %q, want retired/unsupported diagnostic", err)
			}
			if out.Len() != 0 {
				t.Fatalf("output produced for unsupported control: %q", out.String())
			}
		})
	}
	for route, want := range map[string]string{"": "default", "auto": "default", "default": "default"} {
		got, err := resolveRoute(route)
		if err != nil || got != want {
			t.Fatalf("resolveRoute(%q) = %q, %v; want %q", route, got, err, want)
		}
	}
	if _, err := resolveRoute("compact"); err == nil {
		t.Fatal("resolveRoute(compact) accepted")
	}
}

func TestPublicRouteCheckRunsOnce(t *testing.T) {
	t.Chdir("../..") // The locked C loader resolves paths from the harness root.
	h, err := newHarness("bash", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	res := h.check([]byte("echo hi\n"))
	if h.parsersCreated != 1 {
		t.Fatalf("parsersCreated = %d, want exactly 1 public parse", h.parsersCreated)
	}
	if res.Default.Route != "default" {
		t.Fatalf("Default.Route = %q, want default", res.Default.Route)
	}
	if res.Compact.CompactRoute != "unavailable" || res.Compact.Match {
		t.Fatalf("retired compact result must be explicit unavailable without a match: %+v", res.Compact)
	}
	if res.Routes != "default-match" && res.Routes != "default-mismatch" {
		t.Fatalf("Routes = %q, want a default-only summary", res.Routes)
	}
}

func TestSessionTriageAppliesD8(t *testing.T) {
	tests := []struct {
		name string
		step StepReport
		want string
	}{
		{name: "permitted ErrReuse split has no finding", step: StepReport{D8Comparison: "err_reuse", D8Pass: true, GoIncEqualsFresh: false, GoIncEqualsCIncremental: true, GoFreshEqualsC: true}, want: ""},
		{name: "incorrect incremental match to fresh is an invariant finding", step: StepReport{D8Comparison: "err_reuse", D8Pass: false, GoIncEqualsFresh: true, GoIncEqualsCIncremental: false, GoFreshEqualsC: true}, want: "invariant"},
		{name: "clean incremental divergence is invariant", step: StepReport{D8Comparison: "clean", D8Pass: false, GoIncEqualsFresh: false, GoFreshEqualsC: true}, want: "invariant"},
		{name: "fresh mismatch only is edited parity", step: StepReport{D8Comparison: "clean", D8Pass: false, GoIncEqualsFresh: true, GoFreshEqualsC: false}, want: "edited-parity"},
		{name: "clean pass has no finding", step: StepReport{D8Comparison: "clean", D8Pass: true, GoIncEqualsFresh: true, GoFreshEqualsC: true}, want: ""},
		{name: "legacy report without D8 falls back to Go-versus-Go", step: StepReport{GoIncEqualsFresh: false, GoFreshEqualsC: true}, want: "invariant"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionTriageClass(tc.step); got != tc.want {
				t.Fatalf("sessionTriageClass = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShortestFailingChainSuffix(t *testing.T) {
	recorded := []recordedChainEdit{
		{ChainEdit: ChainEdit{Start: 0, OldEnd: 1, Replacement: "a"}, Before: []byte("s0")},
		{ChainEdit: ChainEdit{Start: 1, OldEnd: 2, Replacement: "b"}, Before: []byte("s1")},
		{ChainEdit: ChainEdit{Start: 2, OldEnd: 3, Replacement: "c"}, Before: []byte("s2")},
	}
	neverStopped := func() bool { return false }

	t.Run("shortest of one and three is one", func(t *testing.T) {
		calls := 0
		k, found, completed := shortestSuffix(3, recorded, neverStopped, func(first recordedChainEdit, edits []ChainEdit) bool {
			calls++
			return len(edits) == 1 || len(edits) == 3
		})
		if !found || !completed || k != 1 || calls != 1 {
			t.Fatalf("k=%d found=%v completed=%v calls=%d, want 1/true/true/1", k, found, completed, calls)
		}
	})
	t.Run("only two reproduces", func(t *testing.T) {
		var starts []string
		k, found, completed := shortestSuffix(3, recorded, neverStopped, func(first recordedChainEdit, edits []ChainEdit) bool {
			starts = append(starts, string(first.Before))
			return len(edits) == 2
		})
		if !found || !completed || k != 2 {
			t.Fatalf("k=%d found=%v completed=%v, want 2/true/true", k, found, completed)
		}
		if len(starts) != 2 || starts[1] != "s1" {
			t.Fatalf("suffix starts = %v, want second start s1 (the source before the suffix)", starts)
		}
	})
	t.Run("no suffix reproduces", func(t *testing.T) {
		k, found, completed := shortestSuffix(3, recorded, neverStopped, func(first recordedChainEdit, edits []ChainEdit) bool { return false })
		if found || !completed || k != 0 {
			t.Fatalf("k=%d found=%v completed=%v, want 0/false/true", k, found, completed)
		}
	})
	t.Run("cancellation before a match is incomplete", func(t *testing.T) {
		calls := 0
		k, found, completed := shortestSuffix(3, recorded, func() bool { return calls >= 1 }, func(first recordedChainEdit, edits []ChainEdit) bool {
			calls++
			return false
		})
		if found || completed || k != 0 || calls != 1 {
			t.Fatalf("k=%d found=%v completed=%v calls=%d, want 0/false/false/1", k, found, completed, calls)
		}
	})
}

func TestRemoveChainEditTracksMovingInterval(t *testing.T) {
	tests := []struct {
		name  string
		edits []ChainEdit
		want  []ChainEdit
		valid bool
	}{
		{
			name:  "prefix insertion moves the omitted bytes onto a later edit",
			edits: []ChainEdit{{Start: 1, OldEnd: 1, Replacement: "X"}, {Start: 0, OldEnd: 0, Replacement: "Y"}, {Start: 2, OldEnd: 3, Replacement: "Z"}},
			valid: false,
		},
		{
			name:  "edit targeting the original byte before the moved interval survives",
			edits: []ChainEdit{{Start: 1, OldEnd: 1, Replacement: "X"}, {Start: 0, OldEnd: 0, Replacement: "Y"}, {Start: 1, OldEnd: 2, Replacement: "Z"}},
			want:  []ChainEdit{{Start: 0, OldEnd: 0, Replacement: "Y"}, {Start: 1, OldEnd: 2, Replacement: "Z"}}, valid: true,
		},
		{
			name:  "prefix deletion moves the omitted bytes onto a later edit",
			edits: []ChainEdit{{Start: 2, OldEnd: 2, Replacement: "X"}, {Start: 0, OldEnd: 1}, {Start: 1, OldEnd: 2, Replacement: "Z"}},
			valid: false,
		},
		{
			name:  "edit before a prefix-deleted interval survives",
			edits: []ChainEdit{{Start: 2, OldEnd: 2, Replacement: "X"}, {Start: 0, OldEnd: 1}, {Start: 0, OldEnd: 1, Replacement: "Z"}},
			want:  []ChainEdit{{Start: 0, OldEnd: 1}, {Start: 0, OldEnd: 1, Replacement: "Z"}}, valid: true,
		},
		{
			name:  "insertion at the interval start stays before it",
			edits: []ChainEdit{{Start: 1, OldEnd: 1, Replacement: "X"}, {Start: 1, OldEnd: 1, Replacement: "Y"}},
			want:  []ChainEdit{{Start: 1, OldEnd: 1, Replacement: "Y"}}, valid: true,
		},
		{
			name:  "insertion at the interval end moves after the restored bytes",
			edits: []ChainEdit{{Start: 1, OldEnd: 1, Replacement: "X"}, {Start: 2, OldEnd: 2, Replacement: "Y"}},
			want:  []ChainEdit{{Start: 1, OldEnd: 1, Replacement: "Y"}}, valid: true,
		},
		{
			name:  "insertion at a zero-length deletion interval is ambiguous",
			edits: []ChainEdit{{Start: 1, OldEnd: 2}, {Start: 1, OldEnd: 1, Replacement: "Y"}},
			valid: false,
		},
		{
			name:  "insertion at a moved zero-length interval is ambiguous",
			edits: []ChainEdit{{Start: 1, OldEnd: 2}, {Start: 0, OldEnd: 0, Replacement: "Y"}, {Start: 2, OldEnd: 2, Replacement: "Z"}},
			valid: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := removeChainEdit(tc.edits, 0)
			if ok != tc.valid {
				t.Fatalf("valid = %v, want %v (got %#v)", ok, tc.valid, got)
			}
			if ok && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("removeChainEdit = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestDDMinStopsBeforeConstructingMoreCandidates(t *testing.T) {
	units := make([]int, 64)
	for i := range units {
		units[i] = i
	}
	budget := newShrinkBudget(1, 0)
	calls := 0
	done := make(chan []int, 1)
	go func() {
		done <- ddmin(units, func(c []int) bool { calls++; return false }, budget)
	}()
	select {
	case got := <-done:
		if calls != 1 {
			t.Fatalf("evaluations = %d, want 1", calls)
		}
		if budget.tests != 1 || budget.constructed != 1 || !budget.exhausted() {
			t.Fatalf("budget tests=%d constructed=%d exhausted=%v, want 1/1/true", budget.tests, budget.constructed, budget.exhausted())
		}
		if !reflect.DeepEqual(got, units) {
			t.Fatalf("ddmin after exhaustion = %v..., want the last verified input unchanged", got[:4])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ddmin did not stop after budget exhaustion")
	}

	// Cancellation between the line and character stages: the budget spent
	// in the line stage must not start the character stage.
	src := []byte(strings.Repeat("x\n", 32))
	budget = newShrinkBudget(1, 0)
	calls = 0
	got := shrinkBytes(src, func(candidate []byte) bool {
		calls++
		return bytes.Contains(candidate, []byte("x"))
	}, budget)
	if calls != 1 || budget.constructed != 1 {
		t.Fatalf("line-stage calls=%d constructed=%d, want 1/1 (no character stage)", calls, budget.constructed)
	}
	if len(got) != len(src)/2 {
		t.Fatalf("shrunk = %d bytes, want the verified half (%d)", len(got), len(src)/2)
	}

	// An expired deadline stops before any candidate is constructed.
	now := time.Unix(1000, 0)
	budget = newShrinkBudgetWithClock(100, time.Second, func() time.Time { return now })
	now = now.Add(time.Minute)
	calls = 0
	gotUnits := ddmin(units, func(c []int) bool { calls++; return true }, budget)
	if calls != 0 || budget.constructed != 0 || !reflect.DeepEqual(gotUnits, units) {
		t.Fatalf("expired budget calls=%d constructed=%d, want 0/0 with input preserved", calls, budget.constructed)
	}
}

func TestReceiptModesRequireOriginalSource(t *testing.T) {
	good := []byte("echo hi\n")
	goodSHA := sha256Hex(good)
	corpus := t.TempDir()
	grammarDir := filepath.Join(corpus, "bash", "src")
	if err := os.MkdirAll(grammarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCorpus := func(rel string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(grammarDir, rel), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeCorpus("good.sh", good)
	writeCorpus("changed.sh", []byte("echo changed\n"))
	if err := os.Mkdir(filepath.Join(grammarDir, "unreadable.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.sh")
	if err := os.WriteFile(outside, good, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(grammarDir, "escape.sh")); err != nil {
		t.Fatal(err)
	}

	if src, err := readReceiptCorpusFile(corpus, "bash", "src/good.sh", goodSHA, int64(len(good))); err != nil || !bytes.Equal(src, good) {
		t.Fatalf("correct source: %q, %v", src, err)
	}
	// FU-099: an explicit zero (or negative) byte count for a non-empty
	// file must fail, while a genuinely empty file with 0 passes.
	if _, err := readReceiptCorpusFile(corpus, "bash", "src/good.sh", goodSHA, 0); err == nil {
		t.Fatal("non-empty source with wantBytes 0 accepted")
	}
	if _, err := readReceiptCorpusFile(corpus, "bash", "src/good.sh", goodSHA, -1); err == nil {
		t.Fatal("non-empty source with wantBytes -1 accepted")
	}
	writeCorpus("empty.sh", nil)
	if src, err := readReceiptCorpusFile(corpus, "bash", "src/empty.sh", sha256Hex(nil), 0); err != nil || len(src) != 0 {
		t.Fatalf("empty source with wantBytes 0: %q, %v", src, err)
	}
	for _, tc := range []struct {
		name     string
		rel      string
		sha      string
		bytes    int64
		wantText string
	}{
		{name: "changed source", rel: "src/changed.sh", sha: goodSHA, wantText: "sha256"},
		{name: "missing source", rel: "src/missing.sh", sha: goodSHA},
		{name: "unreadable source", rel: "src/unreadable.sh", sha: goodSHA},
		{name: "escaping source", rel: "../outside.sh", sha: goodSHA, wantText: "leaves"},
		{name: "symlink escape", rel: "src/escape.sh", sha: goodSHA, wantText: "leaves"},
		{name: "missing expected hash", rel: "src/good.sh", sha: "", wantText: "unavailable"},
		{name: "wrong byte count", rel: "src/good.sh", sha: goodSHA, bytes: 999, wantText: "bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := readReceiptCorpusFile(corpus, "bash", tc.rel, tc.sha, tc.bytes); err == nil {
				t.Fatal("unverified source accepted")
			} else if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error = %q, want containing %q", err, tc.wantText)
			}
		})
	}

	// Injected C failures surface as unavailable recovery rows before any
	// clean-tree filtering; a clean C tree remains intentionally excluded.
	if emit, unavailable := recoveryRowDecision(RecoveryEquiv{Error: "locked C parse returned no tree"}); emit || !unavailable {
		t.Fatalf("injected C error decision = emit=%v unavailable=%v, want false/true", emit, unavailable)
	}
	if emit, unavailable := recoveryRowDecision(RecoveryEquiv{CHasError: false}); emit || unavailable {
		t.Fatalf("clean tree decision = emit=%v unavailable=%v, want false/false", emit, unavailable)
	}
	if emit, unavailable := recoveryRowDecision(RecoveryEquiv{CHasError: true}); !emit || unavailable {
		t.Fatalf("error tree decision = emit=%v unavailable=%v, want true/false", emit, unavailable)
	}

	t.Chdir("../..") // The locked C loader resolves paths from the harness root.
	h, err := newHarness("bash", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()

	receiptPath := filepath.Join(t.TempDir(), "receipt.json")
	receipt := `{"grammar":{"name":"bash"},"corpus":{"files":[{"path":"src/good.sh","sha256":"` + goodSHA + `","bytes":8},{"path":"src/changed.sh","sha256":"` + goodSHA + `","bytes":8}]},"fresh_parity":{"status":"fail","files":[{"path":"src/good.sh","source_sha256":"` + goodSHA + `","bytes":8,"pass":true},{"path":"src/changed.sh","source_sha256":"` + goodSHA + `","bytes":8,"pass":false}]},"incremental_parity":{"status":"pass"},"invariant_gate":{"incremental_fresh_failures":0}}`
	if err := os.WriteFile(receiptPath, []byte(receipt), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config{mode: "receipt-check", grammar: "bash", receipt: receiptPath, corpus: corpus}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := h.receiptCheck(cfg, enc); err == nil {
		t.Fatal("receipt-check accepted a changed source")
	}
	var rows []ReceiptFileCheck
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var row ReceiptFileCheck
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("decode row %q: %v", line, err)
		}
		rows = append(rows, row)
	}
	if len(rows) != 2 || rows[0].Error != "" || rows[1].Error == "" {
		t.Fatalf("receipt-check rows = %+v, want a good row and a failed changed row", rows)
	}
	if rows[0].CompactRoute != "unavailable" || rows[0].CompactMatch {
		t.Fatalf("retired compact check must be unavailable, not a match: %+v", rows[0])
	}

	// A receipt for another grammar is rejected before any row is emitted.
	badReceipt := strings.Replace(receipt, `"name":"bash"`, `"name":"python"`, 1)
	badPath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badPath, []byte(badReceipt), 0o644); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	cfg.receipt = badPath
	if err := h.receiptCheck(cfg, enc); err == nil {
		t.Fatal("mismatched-grammar receipt accepted")
	}
	if buf.Len() != 0 {
		t.Fatalf("rows emitted for a mismatched receipt: %q", buf.String())
	}

	// Malformed globs and unreadable receipt files propagate instead of
	// silently disappearing from recovery scoring.
	buf.Reset()
	if err := h.recoveryEquivMode(config{grammar: "bash", in: "[invalid"}, enc); err == nil {
		t.Fatal("malformed glob accepted")
	}
	missingReceipt := `{"grammar":{"name":"bash"},"corpus":{"files":[]},"fresh_parity":{"status":"fail","files":[{"path":"src/missing.sh","source_sha256":"` + goodSHA + `","bytes":8}]}}`
	missingPath := filepath.Join(t.TempDir(), "missing.json")
	if err := os.WriteFile(missingPath, []byte(missingReceipt), 0o644); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := h.recoveryEquivMode(config{grammar: "bash", receipt: missingPath, corpus: corpus}, enc); err == nil {
		t.Fatal("missing recovery source silently skipped")
	}
}

// TestDumpKindSequences pins dump selection for a step that fails on both
// sides followed by a fresh-only failure. With no invariant dumps allowed
// the both-sides step must not take the parity slot, so the fresh-only
// step is dumped as parity; with one invariant dump the first step is
// dumped as inv and the second still gets the parity slot.
func TestDumpKindSequences(t *testing.T) {
	steps := []struct {
		incFails   bool
		freshFails bool
	}{
		{incFails: true, freshFails: true},
		{incFails: false, freshFails: true},
	}
	for _, tc := range []struct {
		maxDumps int
		want     []string
	}{
		{maxDumps: 0, want: []string{"", "parity"}},
		{maxDumps: 1, want: []string{"inv", "parity"}},
	} {
		dumps := 0
		dumpedParity := false
		var got []string
		for _, step := range steps {
			kind := dumpKind(step.incFails, step.freshFails, dumps, tc.maxDumps, dumpedParity)
			got = append(got, kind)
			switch kind {
			case "inv":
				dumps++
			case "parity":
				dumpedParity = true
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("maxDumps=%d: dumpKind sequence = %q, want %q", tc.maxDumps, got, tc.want)
		}
	}
}

// TestErrReuseIncrementalInteresting pins the D8-aware shrink predicate
// for ErrReuse rows: a permitted split (Go A/B, C A/B) differs Go
// incremental from Go fresh but D8 accepts it, so it is not interesting;
// only an incremental-side D8 failure is interesting.
func TestErrReuseIncrementalInteresting(t *testing.T) {
	decide := func(in editsession.D8Input) editsession.D8Verdict {
		return editsession.DecideD8(in)
	}
	base := editsession.D8Input{
		ErrReuse:               true,
		OldTreeHasError:        true,
		GoIncrementalAvailable: true,
		GoFreshAvailable:       true,
		CIncrementalAvailable:  true,
		CFreshAvailable:        true,
	}
	permitted := base
	permitted.GoIncrementalDigest, permitted.GoFreshDigest = "A", "B"
	permitted.CIncrementalDigest, permitted.CFreshDigest = "A", "B"
	permitted.GoFreshHasError, permitted.CFreshHasError = true, true
	verdict := decide(permitted)
	if !verdict.Pass || verdict.GoIncrementalEqualsFresh {
		t.Fatalf("permitted split verdict = %+v, want pass with Go incremental != Go fresh", verdict)
	}
	if errReuseIncrementalInteresting(verdict) {
		t.Fatalf("permitted split must not be interesting to the ErrReuse shrink: %+v", verdict)
	}

	incMismatch := base
	incMismatch.GoIncrementalDigest, incMismatch.GoFreshDigest = "X", "B"
	incMismatch.CIncrementalDigest, incMismatch.CFreshDigest = "A", "B"
	incMismatch.GoIncrementalHasError, incMismatch.GoFreshHasError = true, true
	incMismatch.CFreshHasError = true
	verdict = decide(incMismatch)
	if verdict.Pass {
		t.Fatalf("Go incremental != C incremental must fail D8: %+v", verdict)
	}
	if !errReuseIncrementalInteresting(verdict) {
		t.Fatalf("incremental-side ErrReuse failure must be interesting: %+v", verdict)
	}

	freshOnly := base
	freshOnly.GoIncrementalDigest, freshOnly.GoFreshDigest = "A", "X"
	freshOnly.CIncrementalDigest, freshOnly.CFreshDigest = "A", "B"
	freshOnly.GoFreshHasError, freshOnly.CFreshHasError = true, true
	verdict = decide(freshOnly)
	if verdict.Pass {
		t.Fatalf("fresh-only mismatch must fail D8: %+v", verdict)
	}
	if errReuseIncrementalInteresting(verdict) {
		t.Fatalf("fresh-only failure must not be an incremental shrink witness: %+v", verdict)
	}

	clean := base
	clean.ErrReuse, clean.OldTreeHasError = false, false
	clean.GoIncrementalDigest, clean.GoFreshDigest = "B", "A"
	clean.CIncrementalDigest, clean.CFreshDigest = "A", "A"
	verdict = decide(clean)
	if verdict.Comparison != editsession.D8ComparisonClean || verdict.Pass {
		t.Fatalf("clean mismatch verdict = %+v", verdict)
	}
	if errReuseIncrementalInteresting(verdict) {
		t.Fatalf("clean comparison must not be interesting to the ErrReuse shrink: %+v", verdict)
	}
}

// FU-072/FU-098: nonpositive -max-tests or -timeout for a shrinking mode
// must be rejected in run() before any harness is built, instead of
// silently removing the shrink bound.
func TestRunRejectsNonpositiveShrinkLimits(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config
		want string
	}{
		{name: "min zero max-tests", cfg: config{mode: "min", grammar: "bash", maxTests: 0, timeout: time.Minute}, want: "-max-tests"},
		{name: "incmin zero timeout", cfg: config{mode: "incmin", maxTests: 10, timeout: 0}, want: "-timeout"},
		{name: "chainmin negative max-tests", cfg: config{mode: "chainmin", grammar: "bash", maxTests: -1, timeout: time.Minute}, want: "-max-tests"},
		{name: "triage negative timeout", cfg: config{mode: "triage", grammar: "bash", maxTests: 10, timeout: -time.Second}, want: "-timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			done := make(chan error, 1)
			go func() { done <- run(tc.cfg, &out) }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatalf("run(%s) accepted nonpositive shrink limit", tc.cfg.mode)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %q, want naming %q", err, tc.want)
				}
				if out.Len() != 0 {
					t.Fatalf("output produced for rejected shrink limit: %q", out.String())
				}
			case <-time.After(10 * time.Second):
				t.Fatal("run did not reject nonpositive shrink limit")
			}
		})
	}
}

// FU-100: a C oracle error still reports the retired compact route as
// explicitly unavailable.
func TestCheckCErrorReportsCompactUnavailable(t *testing.T) {
	// A parser with no language set makes the C parse fail, without
	// needing the locked C grammar loader.
	h := &harness{name: "bash", cParser: sitter.NewParser()}
	defer h.close()
	res := h.check([]byte("echo hi\n"))
	if res.Class != "c-oracle-error" {
		t.Fatalf("Class = %q, want c-oracle-error: %+v", res.Class, res)
	}
	if res.Compact.Route != "compact" || res.Compact.CompactRoute != "unavailable" {
		t.Fatalf("Compact = %+v, want compact/unavailable on the C error path", res.Compact)
	}
}

// FU-069(a): oneStepCompare selects the D8-aware ErrReuse predicate for
// err_reuse and the plain incremental predicate for clean.
func TestOneStepCompareSelectsPredicate(t *testing.T) {
	h := &harness{}
	errFn := h.oneStepCompare(editsession.D8ComparisonErrReuse)
	cleanFn := h.oneStepCompare(editsession.D8ComparisonClean)
	if reflect.ValueOf(errFn).Pointer() != reflect.ValueOf(h.errReuseIncrementalCompare).Pointer() {
		t.Fatal("oneStepCompare(err_reuse) does not select errReuseIncrementalCompare")
	}
	if reflect.ValueOf(cleanFn).Pointer() != reflect.ValueOf(h.incrementalCompare).Pointer() {
		t.Fatal("oneStepCompare(clean) does not select incrementalCompare")
	}
	if reflect.ValueOf(errFn).Pointer() == reflect.ValueOf(cleanFn).Pointer() {
		t.Fatal("oneStepCompare selects the same predicate for err_reuse and clean")
	}
}

// FU-069(b): with an injected parse stage, the ErrReuse decision follows
// the four digests from that stage.
func TestErrReuseCompareWithInjectedParseStage(t *testing.T) {
	build := func(goInc, goFresh, cInc, cFresh string) editsession.D8Input {
		return editsession.D8Input{
			ErrReuse: true, OldTreeHasError: true,
			GoIncrementalHasError: true, GoFreshHasError: true,
			CIncrementalHasError: true, CFreshHasError: true,
			GoIncrementalDigest: goInc, GoFreshDigest: goFresh,
			CIncrementalDigest: cInc, CFreshDigest: cFresh,
			GoIncrementalAvailable: true, GoFreshAvailable: true,
			CIncrementalAvailable: true, CFreshAvailable: true,
		}
	}
	current := build("A", "B", "A", "B")
	h := &harness{errReuseParseStage: func(before, after []byte, route string) (editsession.D8Input, bool) {
		return current, true
	}}
	compare := h.oneStepCompare(editsession.D8ComparisonErrReuse)

	interesting, ok := compare([]byte("a"), []byte("b"), "default")
	if ok != true || interesting != false {
		t.Fatalf("Go inc=C inc=A, Go fresh=C fresh=B: got (%v, %v), want (false, true)", interesting, ok)
	}

	current = build("X", "B", "A", "B")
	interesting, ok = compare([]byte("a"), []byte("b"), "default")
	if ok != true || interesting != true {
		t.Fatalf("perturbed Go incremental digest: got (%v, %v), want (true, true)", interesting, ok)
	}

	current = build("A", "B", "B", "A") // C digests swapped relative to Go.
	interesting, ok = compare([]byte("a"), []byte("b"), "default")
	if ok != true || interesting != true {
		t.Fatalf("swapped C digests must change the result: got (%v, %v), want (true, true)", interesting, ok)
	}
}

// FU-097: an ErrReuse incremental-side failure probes even when Go
// incremental equals Go fresh; a permitted split does not.
func TestNeedsOneStepProbe(t *testing.T) {
	decide := func(in editsession.D8Input) editsession.D8Verdict { return editsession.DecideD8(in) }
	base := editsession.D8Input{
		ErrReuse: true, OldTreeHasError: true,
		GoIncrementalHasError: true, GoFreshHasError: true,
		CIncrementalHasError: true, CFreshHasError: true,
		GoIncrementalAvailable: true, GoFreshAvailable: true,
		CIncrementalAvailable: true, CFreshAvailable: true,
	}
	incFailEqualGo := base
	incFailEqualGo.GoIncrementalDigest, incFailEqualGo.GoFreshDigest = "B", "B"
	incFailEqualGo.CIncrementalDigest, incFailEqualGo.CFreshDigest = "A", "B"
	verdict := decide(incFailEqualGo)
	if verdict.Comparison != editsession.D8ComparisonErrReuse || verdict.Pass {
		t.Fatalf("verdict = %+v, want failing err_reuse", verdict)
	}
	if !needsOneStepProbe(verdict, true) {
		t.Fatal("err_reuse incremental failure with GoIncEqualsFresh must probe")
	}

	permitted := base
	permitted.GoIncrementalDigest, permitted.GoFreshDigest = "A", "B"
	permitted.CIncrementalDigest, permitted.CFreshDigest = "A", "B"
	verdict = decide(permitted)
	if !verdict.Pass {
		t.Fatalf("permitted split verdict = %+v, want pass", verdict)
	}
	if needsOneStepProbe(verdict, false) {
		t.Fatal("permitted ErrReuse split must not probe")
	}

	clean := editsession.D8Input{
		GoIncrementalDigest: "B", GoFreshDigest: "A",
		CIncrementalDigest: "A", CFreshDigest: "A",
		GoIncrementalAvailable: true, GoFreshAvailable: true,
		CIncrementalAvailable: true, CFreshAvailable: true,
	}
	verdict = decide(clean)
	if verdict.Comparison != editsession.D8ComparisonClean || verdict.Pass {
		t.Fatalf("clean verdict = %+v, want failing clean", verdict)
	}
	if !needsOneStepProbe(verdict, false) {
		t.Fatal("clean divergence must probe when GoInc != GoFresh")
	}
	if needsOneStepProbe(verdict, true) {
		t.Fatal("clean comparison must keep the GoIncEqualsFresh gate")
	}
}

// FU-070: the ErrReuse final report compares Go incremental with C
// incremental, not with fresh C.
func TestIncMinFinalReportErrReuseUsesCIncremental(t *testing.T) {
	rep := incMinFinalReportFor(editsession.D8ComparisonErrReuse, true, true, "B", "B", "A", "B", true, true, true, true)
	if rep.GoIncAfterMatchesCIncremental {
		t.Fatal("goInc=goFresh=cFresh=B with cInc=A must not match C incremental")
	}
	found := false
	for _, failed := range rep.FailedComparisons {
		if failed == "go_incremental_equals_c_incremental" {
			found = true
		}
	}
	if !found {
		t.Fatalf("FailedComparisons = %v, want go_incremental_equals_c_incremental", rep.FailedComparisons)
	}
	if !rep.GoFreshMatch {
		t.Fatal("goFresh=B and cFresh=B must match on the fresh side")
	}

	cleanRep := incMinFinalReportFor(editsession.D8ComparisonClean, false, true, "A", "A", "", "A", false, false, false, false)
	if !cleanRep.GoIncMatch || !cleanRep.GoFreshMatch || len(cleanRep.FailedComparisons) != 0 || len(cleanRep.Missing) != 0 {
		t.Fatalf("clean report must keep the existing fields: %+v", cleanRep)
	}
}

// 2054a-4(a): a Go digest of the form "error:..." is unavailable, so the
// final report must list both Go sides in Missing (matching replay).
func TestIncMinFinalReportErrorDigestListsMissingGoSides(t *testing.T) {
	rep := incMinFinalReportFor(editsession.D8ComparisonClean, false, true, "error:x", "error:x", "", "cdigest", false, false, false, false)
	for _, want := range []string{"go_incremental_digest", "go_fresh_digest"} {
		found := false
		for _, missing := range rep.Missing {
			if missing == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("Missing = %v, want containing %q", rep.Missing, want)
		}
	}
}

// 2054a-3: a final report built for a clean old tree must use the clean
// comparison, not a hard-coded ErrReuse one. With every resulting tree
// clean and Go incremental = Go fresh = C fresh = B, the clean report
// matches even though C incremental differs.
func TestIncMinFinalReportCleanOldTreeUsesCleanComparison(t *testing.T) {
	rep := incMinFinalReportFor(editsession.D8ComparisonErrReuse, false, true, "B", "B", "A", "B", false, false, false, false)
	if !rep.GoIncMatch || !rep.GoFreshMatch || len(rep.FailedComparisons) != 0 {
		t.Fatalf("clean-old-tree report = %+v, want clean match with no failed comparisons", rep)
	}
}

// errReuseStageBAAA returns a D8Input in which Go incremental, Go fresh
// and C fresh all digest to B while C incremental digests to A, on an
// ErrReuse error step.
func errReuseStageBAAA() editsession.D8Input {
	return editsession.D8Input{
		ErrReuse: true, OldTreeHasError: true,
		GoIncrementalHasError: true, GoFreshHasError: true,
		CIncrementalHasError: true, CFreshHasError: true,
		GoIncrementalDigest: "B", GoFreshDigest: "B",
		CIncrementalDigest: "A", CFreshDigest: "B",
		GoIncrementalAvailable: true, GoFreshAvailable: true,
		CIncrementalAvailable: true, CFreshAvailable: true,
	}
}

// 2054a-4(b): once Reproduced is true, a final C parse that fails must
// still leave a report whose Missing names C fresh, instead of skipping
// the report entirely.
func TestIncMinFinalReportBuiltWhenFinalCParseFails(t *testing.T) {
	entry := grammars.DetectLanguageByName("bash")
	if entry == nil || entry.Language() == nil {
		t.Fatal("bash grammar unavailable")
	}
	h := &harness{name: "bash", lang: entry.Language(), cParser: sitter.NewParser()}
	defer h.close()
	h.errReuseParseStage = func(before, after []byte, route string) (editsession.D8Input, bool) {
		return errReuseStageBAAA(), true
	}
	res := h.minimizeIncrementalWith([]byte("a"), []byte("b"), "default", 100, time.Minute, editsession.D8ComparisonErrReuse, h.oneStepCompare(editsession.D8ComparisonErrReuse))
	if !res.Reproduced {
		t.Fatalf("Reproduced = false, want true with the injected ErrReuse stage: %+v", res)
	}
	found := false
	for _, missing := range res.Missing {
		if missing == "c_fresh_digest" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Missing = %v, want naming c_fresh_digest after the final C parse fails", res.Missing)
	}
}

// 2054a-2: the replay path must select the D8-aware predicate. With
// Go inc = Go fresh = C fresh = B and C inc = A on an err_reuse step
// (errReuseStageBAAA), the D8-aware predicate reports the mismatch;
// the clean predicate (Go inc vs Go fresh) would not.
func TestReplayOneStepProbeSelectsErrReusePredicate(t *testing.T) {
	entry := grammars.DetectLanguageByName("bash")
	if entry == nil || entry.Language() == nil {
		t.Fatal("bash grammar unavailable")
	}
	h := &harness{name: "bash", lang: entry.Language(), cParser: sitter.NewParser()}
	defer h.close()
	calls := 0
	h.errReuseParseStage = func(before, after []byte, route string) (editsession.D8Input, bool) {
		calls++
		return errReuseStageBAAA(), true
	}
	verdict := editsession.DecideD8(errReuseStageBAAA())
	if verdict.Comparison != editsession.D8ComparisonErrReuse || verdict.Pass {
		t.Fatalf("verdict = %+v, want failing err_reuse", verdict)
	}
	got := h.replayOneStepProbe(verdict, true, []byte("a"), []byte("b"), "default")
	if got == nil || !*got {
		t.Fatalf("replayOneStepProbe = %v, want true for the ErrReuse incremental mismatch", got)
	}
	if calls == 0 {
		t.Fatal("injected ErrReuse parse stage was not consulted by the replay path")
	}
}

// 2054a-2: the triage path must select the D8-aware predicate. For an
// err_reuse step, triageIncMin must shrink with the predicate
// oneStepCompare selects for err_reuse and report the incremental
// mismatch; the clean predicate would not reproduce.
func TestTriageIncMinSelectsErrReusePredicate(t *testing.T) {
	entry := grammars.DetectLanguageByName("bash")
	if entry == nil || entry.Language() == nil {
		t.Fatal("bash grammar unavailable")
	}
	h := &harness{name: "bash", lang: entry.Language(), cParser: sitter.NewParser()}
	defer h.close()
	calls := 0
	h.errReuseParseStage = func(before, after []byte, route string) (editsession.D8Input, bool) {
		calls++
		return errReuseStageBAAA(), true
	}
	step := StepReport{D8Comparison: string(editsession.D8ComparisonErrReuse)}
	res := h.triageIncMin(step, []byte("a"), []byte("b"), "default", 100, time.Minute)
	if !res.Reproduced {
		t.Fatalf("triageIncMin Reproduced = false, want true for the ErrReuse incremental mismatch: %+v", res)
	}
	if calls == 0 {
		t.Fatal("injected ErrReuse parse stage was not consulted by the triage path")
	}
}

// 2054b-2: when the final Go parse fails under err_reuse, the Go digests
// are unavailable and digests.oldHasError is the zero value. DecideD8
// must still apply the err_reuse comparison, so Missing names the
// unavailable C incremental digest instead of dropping it by switching
// to the clean comparison. A clean final report must not gain it.
func TestIncMinFinalReportErrReuseKeepsCIncrementalMissingWhenGoDigestsUnavailable(t *testing.T) {
	rep := incMinFinalReportFor(editsession.D8ComparisonErrReuse, false, false, "", "", "", "B", false, false, false, false)
	for _, want := range []string{"go_incremental_digest", "go_fresh_digest", "c_incremental_digest"} {
		found := false
		for _, missing := range rep.Missing {
			if missing == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("Missing = %v, want containing %q", rep.Missing, want)
		}
	}
	cleanRep := incMinFinalReportFor(editsession.D8ComparisonClean, false, false, "", "", "", "B", false, false, false, false)
	for _, missing := range cleanRep.Missing {
		if missing == "c_incremental_digest" {
			t.Fatalf("clean Missing = %v, must not name c_incremental_digest", cleanRep.Missing)
		}
	}
}

// A known-clean old tree (digestsOK=true, oldHasError=false) whose Go
// digests are "error:..." must use the clean comparison: Missing names
// the unavailable Go digests but not c_incremental_digest. Only a failed
// parse (digestsOK=false) keeps err_reuse above.
func TestIncMinFinalReportErrReuseKnownCleanErrorDigestDoesNotForceErrReuse(t *testing.T) {
	rep := incMinFinalReportFor(editsession.D8ComparisonErrReuse, false, true, "error:x", "error:x", "", "B", false, false, false, false)
	for _, want := range []string{"go_incremental_digest", "go_fresh_digest"} {
		found := false
		for _, missing := range rep.Missing {
			if missing == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("Missing = %v, want containing %q", rep.Missing, want)
		}
	}
	for _, missing := range rep.Missing {
		if missing == "c_incremental_digest" {
			t.Fatalf("Missing = %v, must not name c_incremental_digest for known-clean old tree", rep.Missing)
		}
	}
}

// 2054b-3: triage's session call site must shrink an err_reuse
// invariant step through triageIncMin, not the clean
// minimizeIncremental. Driving triage end to end with a canned
// err_reuse replay step whose one-step probe reproduced: the
// ErrReuse parse stage is consulted and the row carries a
// reproduced IncMin. Replacing h.triageIncMin(...) at the call
// site with h.minimizeIncremental(...) would use the clean
// predicate, which does not reproduce here.
func TestTriageSessionStepUsesTriageIncMin(t *testing.T) {
	entry := grammars.DetectLanguageByName("bash")
	if entry == nil || entry.Language() == nil {
		t.Fatal("bash grammar unavailable")
	}
	h := &harness{name: "bash", lang: entry.Language(), cParser: sitter.NewParser()}
	defer h.close()
	calls := 0
	h.errReuseParseStage = func(before, after []byte, route string) (editsession.D8Input, bool) {
		calls++
		return errReuseStageBAAA(), true
	}
	dir := t.TempDir()
	corpusRoot := filepath.Join(dir, "corpus")
	seed := []byte("a")
	seedPath := filepath.Join(corpusRoot, "bash", "seed.bash")
	if err := os.MkdirAll(filepath.Dir(seedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(seedPath, seed, 0o644); err != nil {
		t.Fatal(err)
	}
	dumpDir := filepath.Join(dir, "dump")
	if err := os.MkdirAll(dumpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dumped := filepath.Join(dumpDir, "bash-inv-step01")
	if err := os.WriteFile(dumped+".before", []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dumped+".after", []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	oneStep := true
	h.replaySessionStage = func(seed []byte, route, dumpDir string, maxDumps int) []StepReport {
		return []StepReport{{
			Step: 1, Dumped: dumped,
			D8Comparison: string(editsession.D8ComparisonErrReuse), D8Pass: false,
			OneStepReproduces: &oneStep, GoIncEqualsFresh: true,
			GoIncEqualsCIncremental: false, GoIncHasError: true, CIncHasError: true,
		}}
	}
	receiptJSON := `{"grammar":{"name":"bash"},"corpus":{"files":[{"path":"seed.bash","sha256":"` + sha256Hex(seed) + `","bytes":1}]},"fresh_parity":{"status":"pass","files":[]},"incremental_parity":{"status":"fail"},"invariant_gate":{"incremental_fresh_failures":0,"d8_err_reuse_failures":1}}`
	receiptPath := filepath.Join(dir, "receipt.json")
	if err := os.WriteFile(receiptPath, []byte(receiptJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config{receipt: receiptPath, corpus: corpusRoot, dumpDir: dumpDir, maxTests: 100, timeout: time.Minute, maxDumps: 2}
	var buf bytes.Buffer
	if err := h.triage(cfg, json.NewEncoder(&buf)); err != nil {
		t.Fatalf("triage: %v", err)
	}
	var row TriageRow
	if err := json.NewDecoder(&buf).Decode(&row); err != nil {
		t.Fatalf("decode triage row %q: %v", buf.String(), err)
	}
	if row.Kind != "invariant" || row.Class != "invariant:one-step" {
		t.Fatalf("row = %+v, want invariant:one-step", row)
	}
	if row.IncMin == nil || !row.IncMin.Reproduced {
		t.Fatalf("row IncMin = %+v, want reproduced err_reuse shrink", row.IncMin)
	}
	if calls == 0 {
		t.Fatal("ErrReuse parse stage was not consulted: triage did not shrink through triageIncMin")
	}
}

// 2054b-3: replaySession's call site must consult
// replayOneStepProbe for its one-step probe. Reverting that call
// site to an inline clean probe would bypass the injected probe
// stage and leave OneStepReproduces unset on a clean bash replay.
func TestReplaySessionUsesReplayOneStepProbe(t *testing.T) {
	t.Chdir("../..") // The locked C loader resolves paths from the harness root.
	h, err := newHarness("bash", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	probeCalls := 0
	probed := true
	h.replayProbeStage = func(verdict editsession.D8Verdict, goIncEqualsFresh bool, before, after []byte, route string) *bool {
		probeCalls++
		return &probed
	}
	reports := h.replaySession([]byte("a"), "default", t.TempDir(), 0)
	if len(reports) == 0 {
		t.Fatal("replaySession produced no reports")
	}
	if probeCalls == 0 {
		t.Fatal("replaySession did not consult replayOneStepProbe")
	}
	if reports[0].OneStepReproduces == nil || !*reports[0].OneStepReproduces {
		t.Fatalf("first report OneStepReproduces = %v, want true from the probe stage", reports[0].OneStepReproduces)
	}
}
