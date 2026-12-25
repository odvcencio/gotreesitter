package grammars_test

import (
	"bytes"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// TestIssue454CIncrementalDeleteMatchesFresh: in a C file of 137 KiB a deleted byte turns the name
// "x0" into the number 0, which is an error there. The reparse once ran into its memory budget and
// returned a tree of one ERROR node (#454). It must give the tree of a fresh parse, and the other two
// edits of one byte at the same place must reuse the old tree.
func TestIssue454CIncrementalDeleteMatchesFresh(t *testing.T) {
	runIssue454CRecoveryRoutes(t, testIssue454CIncrementalDeleteMatchesFresh)
}

func testIssue454CIncrementalDeleteMatchesFresh(t *testing.T, lang *gotreesitter.Language) {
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
		},
	}
	tests[0].edited[site] = 'y'

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			oldTree, err := newIssue454CRecoveryParser(lang).Parse(source)
			if err != nil {
				t.Fatalf("old Parse: %v", err)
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

			if profile.ReusedSubtrees == 0 {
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

// TestIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry: after the same edit ParseIncremental
// once took 3.56 s and ParseIncrementalProfiled 512 ms, because only the call with a profile gave up
// a hopeless reparse (#454). Both must give the same tree, and the plain call must not take more than
// three times as long.
func TestIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry(t *testing.T) {
	runIssue454CRecoveryRoutes(t, testIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry)
}

func testIssue454CParseIncrementalMatchesProfiledOnBudgetFullRetry(t *testing.T, lang *gotreesitter.Language) {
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
		old.Edit(edit)
		return old
	}

	const (
		repeats     = 3
		minProfiled = 10 * time.Millisecond
		maxBatch    = 256
	)

	// Scale the per-trial batch until ParseIncrementalProfiled's measured best
	// trial is well above coarse OS timer ticks (e.g. Windows rounding
	// sub-millisecond parses to 0s), preserving the exact 3x ratio check on
	// every platform.
	batch := 1
	var plainBest, profiledBest time.Duration
	var plainShape, profiledShape issue454CShape
	for {
		plainBest, profiledBest = 0, 0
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
			if d := time.Since(start); i == 0 || d < plainBest {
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
			if d := time.Since(start); i == 0 || d < profiledBest {
				profiledBest = d
			}
			if lastProfile.ReusedSubtrees == 0 || lastProfile.ReuseUnsupportedReason != "" {
				t.Fatalf("run %d: the core did not reuse the old tree: %+v", i, lastProfile)
			}
			profiledShape = issue454CTreeShape(t, lang, results[batch-1])
			for _, tr := range results {
				tr.Release()
			}
			old.Release()
		}

		if profiledBest >= minProfiled || batch >= maxBatch {
			break
		}
		batch *= 2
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

	if profiledBest < minProfiled {
		t.Fatalf("inconclusive timing measurement at max batch=%d: ParseIncrementalProfiled best=%v (< %v)", batch, profiledBest, minProfiled)
	}

	// The regression was plain ParseIncremental costing ~7x what
	// ParseIncrementalProfiled cost on the identical edit (3.56s vs 512ms).
	// The two entry points share one GLR loop and must make the same route
	// decision, so a >3x gap here is the divergence, not noise.
	if plainBest > profiledBest*3 {
		t.Fatalf("ParseIncremental (%v for batch=%d) took more than 3x ParseIncrementalProfiled (%v for batch=%d); the reuse-budget stop is not arming on the plain path", plainBest, batch, profiledBest, batch)
	}
}

func newIssue454CRecoveryParser(lang *gotreesitter.Language) *gotreesitter.Parser {
	parser := gotreesitter.NewParser(lang)
	return parser
}

func runIssue454CRecoveryRoutes(t *testing.T, check func(*testing.T, *gotreesitter.Language)) {
	t.Helper()
	language := *grammars.CLanguage()
	check(t, &language)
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
