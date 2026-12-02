package grammars_test

import (
	"bytes"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// TestIssue454CIncrementalDeleteMatchesFresh is the named regression case for
// issue #454's C incremental-delete defect: ParseIncremental on a ~137 KiB
// repeated-function C fixture, after a single-byte delete at the first "x0"
// identifier (a transient-error edit: "x0" loses its leading letter and
// becomes the bare integer literal "0") that defeats incremental reuse,
// returned a 1-node ERROR tree against a fresh parse of tens of thousands of
// nodes.
//
// Root cause: the incremental GLR loop explored pathological ambiguity near
// the malformed declaration (observed ~3.08M allocated nodes for a ~64K-node
// file -- about 48x a clean parse) and tripped ParseStopMemoryBudget. The
// plain (DFA) ParseIncremental / ParseIncrementalProfiled entry points had no
// fail-closed fallback for that stop reason at all; the TokenSource entry
// points had a retry-as-full ladder (shouldRetryIncrementalParseAsFull) but
// it never triggers for ParseStopMemoryBudget either, since neither
// fullParseRetryMaxStacksOverrideForOrigin nor fullParseRetryNodeLimitOverride
// key off that stop reason (and widening the GLR stack/node cap is the wrong
// direction for a runaway-allocation failure regardless). The fix
// (shouldRetryIncrementalMemoryBudgetAsPlainFull and its DFA/TokenSource
// fallbacks, parser_retry.go) discards a memory-budget-aborted incremental
// attempt and substitutes exactly one plain, default-budget full parse. This
// test proves the result converges to a byte-identical tree (full deep-digest
// comparison, the same digest stream the cgo oracle uses) and that the other
// two single-byte edit classes at the same site keep genuine old-tree reuse
// (this fix is scoped narrower than c_sharp/php's blanket reuse decline).
// Both the legacy budget route and certified recovery are covered. Certified
// recovery keeps the suffix and completes its long EOF list reduction; both
// routes must accept and match the complete fresh digest.
func TestIssue454CIncrementalDeleteMatchesFresh(t *testing.T) {
	runIssue454CRecoveryRoutes(t, testIssue454CIncrementalDeleteMatchesFresh)
}

func testIssue454CIncrementalDeleteMatchesFresh(t *testing.T, lang *gotreesitter.Language, physicalRecoveryOrder bool) {
	source := benchfixtures.Issue454CSource()
	if got := len(source); got != benchfixtures.Issue454CFixtureBytes {
		t.Fatalf("fixture bytes = %d, want %d", got, benchfixtures.Issue454CFixtureBytes)
	}

	baseShape := issue454CFreshShape(t, lang, source)
	if baseShape.hasError {
		t.Fatal("base fresh parse has an error")
	}
	for run := 2; run <= 3; run++ {
		got := issue454CFreshShape(t, lang, source)
		if got != baseShape {
			t.Fatalf("fresh base parse %d changed: got %+v, want %+v", run, got, baseShape)
		}
	}

	site := bytes.Index(source, []byte("x0"))
	if site < 0 {
		t.Fatal("C edit marker is absent")
	}

	tests := []struct {
		name    string
		edited  []byte
		oldEnd  int
		newEnd  int
		oldCols uint32
		newCols uint32
		// wantFallbackReason is non-empty only for the edit class expected to
		// trip a fail-closed plain full retry (the reuse budget, or the memory
		// budget behind it).
		wantFallbackReason string
	}{
		{
			name:    "replace",
			edited:  append([]byte(nil), source...),
			oldEnd:  site + 1,
			newEnd:  site + 1,
			oldCols: 1,
			newCols: 1,
		},
		{
			name:    "insert",
			edited:  append(append(append([]byte(nil), source[:site]...), 'x'), source[site:]...),
			oldEnd:  site,
			newEnd:  site + 1,
			oldCols: 0,
			newCols: 1,
		},
		{
			name:    "delete",
			edited:  append(append([]byte(nil), source[:site]...), source[site+1:]...),
			oldEnd:  site + 1,
			newEnd:  site,
			oldCols: 1,
			newCols: 0,
			// The legacy route must retain its fail-closed full retry.
			wantFallbackReason: "incremental_parse_reuse_budget_full_retry",
		},
	}
	if physicalRecoveryOrder {
		tests[2].wantFallbackReason = ""
	}
	tests[0].edited[site] = 'y'

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			oldTree, err := newIssue454CRecoveryParser(lang).Parse(source)
			if err != nil {
				t.Fatalf("old Parse: %v", err)
			}
			if !physicalRecoveryOrder {
				oldTree = issue454CLegacyOldTree(t, oldTree, source, lang)
			}
			defer oldTree.Release()
			point := pointAtByte(source, site)
			oldTree.Edit(gotreesitter.InputEdit{
				StartByte:   uint32(site),
				OldEndByte:  uint32(test.oldEnd),
				NewEndByte:  uint32(test.newEnd),
				StartPoint:  point,
				OldEndPoint: gotreesitter.Point{Row: point.Row, Column: point.Column + test.oldCols},
				NewEndPoint: gotreesitter.Point{Row: point.Row, Column: point.Column + test.newCols},
			})

			incremental, profile, err := newIssue454CRecoveryParser(lang).ParseIncrementalProfiled(test.edited, oldTree)
			if err != nil {
				t.Fatalf("ParseIncrementalProfiled: %v", err)
			}
			defer incremental.Release()
			if incremental.ParseStoppedEarly() {
				t.Fatalf("incremental parse stopped early: %s", incremental.ParseRuntime().Summary())
			}

			if test.wantFallbackReason != "" {
				if !profile.ReuseUnsupported || profile.ReuseUnsupportedReason != test.wantFallbackReason {
					t.Fatalf("%s: expected the fail-closed plain full retry %q, profile = %+v", test.name, test.wantFallbackReason, profile)
				}
			} else if profile.ReusedSubtrees == 0 {
				t.Fatalf("%s: expected genuine old-tree reuse, got none: profile = %+v", test.name, profile)
			}

			fresh, err := newIssue454CRecoveryParser(lang).Parse(test.edited)
			if err != nil {
				t.Fatalf("fresh edited Parse: %v", err)
			}
			defer fresh.Release()

			got := issue454CTreeShape(t, lang, incremental)
			want := issue454CTreeShape(t, lang, fresh)
			if got != want {
				t.Fatalf("incremental shape = %+v, fresh shape = %+v", got, want)
			}
		})
	}
}

// TestIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry is the
// downstream #454 follow-up report's §6 finding: on the same reuse-hostile C
// delete that trips the incremental_parse_reuse_budget_full_retry fallback,
// plain ParseIncremental took 3.56s and ParseIncrementalProfiled took 512ms
// on the same edited old tree, producing the same resulting tree. Both entry
// points share one GLR loop (parseInternal); the only difference is whether a
// caller-visible *incrementalParseTiming record exists.
//
// Root cause: incrementalReuseHostile (parser_reuse_budget.go), the guard
// that arms the reuse-budget stop (ParseStopReuseBudget), read
// timing.reusedBytes and returned false unconditionally when timing was nil.
// Plain ParseIncremental never allocates a timing record, so the reuse-budget
// stop -- and the cheap single-full-parse fallback behind it
// (shouldRetryIncrementalMemoryBudgetAsPlainFull) -- never armed on that path.
// The unbudgeted incremental attempt kept exploring until some other, more
// expensive stop condition (or ladder) took over. Profiling was choosing the
// route, not only observing it.
//
// The fix threads reused-byte tracking through a local accumulator that both
// entry points populate unconditionally, so the same budget stop -- and the
// same cheap fallback -- fires regardless of whether the caller wants
// profiling output.
// The legacy route still requires the budget fallback; certified recovery
// must instead keep positive reuse without changing the profiling decision.
func TestIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry(t *testing.T) {
	runIssue454CRecoveryRoutes(t, testIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry)
}

func testIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry(t *testing.T, lang *gotreesitter.Language, physicalRecoveryOrder bool) {
	source := benchfixtures.Issue454CSource()
	site := bytes.Index(source, []byte("x0"))
	if site < 0 {
		t.Fatal("C edit marker is absent")
	}
	edited := append(append([]byte(nil), source[:site]...), source[site+1:]...)
	point := pointAtByte(source, site)
	edit := gotreesitter.InputEdit{
		StartByte:   uint32(site),
		OldEndByte:  uint32(site + 1),
		NewEndByte:  uint32(site),
		StartPoint:  point,
		OldEndPoint: gotreesitter.Point{Row: point.Row, Column: point.Column + 1},
		NewEndPoint: point,
	}

	newEditedOldTree := func(t *testing.T) *gotreesitter.Tree {
		t.Helper()
		old, err := newIssue454CRecoveryParser(lang).Parse(source)
		if err != nil {
			t.Fatalf("old Parse: %v", err)
		}
		if !physicalRecoveryOrder {
			old = issue454CLegacyOldTree(t, old, source, lang)
		}
		old.Edit(edit)
		return old
	}

	const (
		repeats     = 3
		minProfiled = 10 * time.Millisecond
		maxBatch    = 64
	)

	// Scale the per-trial batch until ParseIncrementalProfiled measures well
	// above coarse OS timer ticks (e.g. Windows rounding sub-millisecond parses
	// to 0s), preserving the exact 3x ratio check on every platform.
	batch := 1
	for batch < maxBatch {
		old := newEditedOldTree(t)
		results := make([]*gotreesitter.Tree, batch)
		start := time.Now()
		for j := 0; j < batch; j++ {
			incremental, _, err := newIssue454CRecoveryParser(lang).ParseIncrementalProfiled(edited, old)
			if err != nil {
				t.Fatalf("calibration ParseIncrementalProfiled: %v", err)
			}
			results[j] = incremental
		}
		elapsed := time.Since(start)
		for _, tr := range results {
			tr.Release()
		}
		old.Release()
		if elapsed >= minProfiled {
			break
		}
		batch *= 2
	}

	var plainBest, profiledBest time.Duration
	var plainShape, profiledShape issue454CShape

	for i := 0; i < repeats; i++ {
		old := newEditedOldTree(t)
		results := make([]*gotreesitter.Tree, batch)
		start := time.Now()
		for j := 0; j < batch; j++ {
			incremental, err := newIssue454CRecoveryParser(lang).ParseIncremental(edited, old)
			if err != nil {
				t.Fatalf("ParseIncremental: %v", err)
			}
			results[j] = incremental
		}
		if d := time.Since(start); plainBest == 0 || d < plainBest {
			plainBest = d
		}
		plainShape = issue454CTreeShape(t, lang, results[batch-1])
		for _, tr := range results {
			tr.Release()
		}
		old.Release()
	}

	for i := 0; i < repeats; i++ {
		old := newEditedOldTree(t)
		results := make([]*gotreesitter.Tree, batch)
		var lastProfile gotreesitter.IncrementalParseProfile
		start := time.Now()
		for j := 0; j < batch; j++ {
			incremental, profile, err := newIssue454CRecoveryParser(lang).ParseIncrementalProfiled(edited, old)
			if err != nil {
				t.Fatalf("ParseIncrementalProfiled: %v", err)
			}
			results[j] = incremental
			lastProfile = profile
		}
		if d := time.Since(start); profiledBest == 0 || d < profiledBest {
			profiledBest = d
		}
		wantRetry := "incremental_parse_reuse_budget_full_retry"
		if physicalRecoveryOrder {
			wantRetry = ""
			if lastProfile.ReusedSubtrees == 0 {
				t.Fatalf("run %d: certified recovery did not reuse the old tree: %+v", i, lastProfile)
			}
		}
		if lastProfile.ReuseUnsupportedReason != wantRetry {
			t.Fatalf("run %d: reuse unsupported reason = %q, want %q; profile=%+v", i, lastProfile.ReuseUnsupportedReason, wantRetry, lastProfile)
		}
		profiledShape = issue454CTreeShape(t, lang, results[batch-1])
		for _, tr := range results {
			tr.Release()
		}
		old.Release()
	}

	if plainShape != profiledShape {
		t.Fatalf("ParseIncremental tree shape = %+v, ParseIncrementalProfiled tree shape = %+v", plainShape, profiledShape)
	}

	freshStart := time.Now()
	fresh, err := newIssue454CRecoveryParser(lang).Parse(edited)
	freshElapsed := time.Since(freshStart)
	if err != nil {
		t.Fatalf("fresh edited Parse: %v", err)
	}
	fresh.Release()
	t.Logf("fresh=%v batch=%d plain(best of %d)=%v profiled(best of %d)=%v", freshElapsed, batch, repeats, plainBest, repeats, profiledBest)

	// The regression was plain ParseIncremental costing ~7x what
	// ParseIncrementalProfiled cost on the identical edit (3.56s vs 512ms).
	// The two entry points share one GLR loop and must make the same route
	// decision, so a >3x gap here is the divergence, not noise.
	if plainBest > profiledBest*3 {
		t.Fatalf("ParseIncremental (%v for batch=%d) took more than 3x ParseIncrementalProfiled (%v for batch=%d); the reuse-budget stop is not arming on the plain path", plainBest, batch, profiledBest, batch)
	}
}

// These cases exercise the legacy budget guard and the physical recovery order.
func newIssue454CRecoveryParser(lang *gotreesitter.Language) *gotreesitter.Parser {
	parser := gotreesitter.NewParser(lang)
	return parser
}

func runIssue454CRecoveryRoutes(t *testing.T, check func(*testing.T, *gotreesitter.Language, bool)) {
	t.Helper()
	language := *grammars.CLanguage()
	check(t, &language, true)
}

type issue454CShape struct {
	digest   string
	nodes    uint64
	rootType string
	hasError bool
	endByte  uint32
}

func issue454CFreshShape(t *testing.T, lang *gotreesitter.Language, source []byte) issue454CShape {
	t.Helper()
	tree, err := newIssue454CRecoveryParser(lang).Parse(source)
	if err != nil {
		t.Fatalf("fresh Parse: %v", err)
	}
	defer tree.Release()
	return issue454CTreeShape(t, lang, tree)
}

func issue454CTreeShape(
	t *testing.T,
	lang *gotreesitter.Language,
	tree *gotreesitter.Tree,
) issue454CShape {
	t.Helper()
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("parse returned no root")
	}
	if tree.ParseStoppedEarly() {
		t.Fatalf("parse stopped early: %s", tree.ParseRuntime().Summary())
	}
	root := tree.RootNode()
	if got, want := root.EndByte(), uint32(len(tree.Source())); got != want {
		t.Fatalf("root end = %d, want %d", got, want)
	}
	inspection, err := benchfixtures.InspectGoTree(root, lang)
	if err != nil {
		t.Fatalf("inspect tree: %v", err)
	}
	var nodes uint64
	for _, count := range inspection.NodeKinds {
		nodes += count
	}
	return issue454CShape{
		digest:   inspection.SHA256,
		nodes:    nodes,
		rootType: root.Type(lang),
		hasError: root.HasError(),
		endByte:  root.EndByte(),
	}
}

// Reconstruct the public tree to keep the negative fixture on the legacy
// route: it carries no private runtime/reuse certificate. Keep the original
// arena alive until the test finishes. The source and budget stay unchanged.
func issue454CLegacyOldTree(t *testing.T, parsed *gotreesitter.Tree, source []byte, lang *gotreesitter.Language) *gotreesitter.Tree {
	t.Helper()
	t.Cleanup(parsed.Release)
	//lint:ignore SA1019 this test builds the old tree by hand to reproduce a reuse failure that only the hand-built constructor can set up
	return gotreesitter.NewTree(parsed.RootNode(), source, lang)
}
