//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestCcoreD8BicepR4EditSessionMatchesPinnedC replays the 72-step R4 edit
// session for bicep on the default certified ErrReuse route and proves that
// Go matches pinned C on every step (structural nodes, deep digests, and raw
// subtree record hashes) for both incremental and fresh parses, including the
// error-bearing steps (starting at step 23) where pinned C's own incremental
// and fresh trees diverge under D8.
func TestCcoreD8BicepR4EditSessionMatchesPinnedC(t *testing.T) {
	gl, cl := ccoreLanguages(t, "bicep")
	sha, ok := gl.GrammarBlobSHA256()
	if !ok {
		t.Fatal("bicep language missing blob SHA-256")
	}
	cert, hasCert := certified.Blobs[sha]
	if !hasCert || cert.Modes&certified.ErrReuse == 0 {
		t.Fatalf("bicep certificate missing ErrReuse mode: has=%t modes=%d", hasCert, cert.Modes)
	}

	raw, err := os.ReadFile(filepath.Join("..", "internal", "benchfixtures", "real_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Entries []struct {
			Language      string `json:"language"`
			Role          string `json:"role"`
			CommittedPath string `json:"committed_path"`
			Bytes         int    `json:"bytes"`
			SHA256        string `json:"sha256"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	var samplePath, sampleSHA string
	var sampleBytes int
	for _, row := range manifest.Entries {
		if row.Language == "bicep" && row.Role == "sample" && row.CommittedPath != "" {
			samplePath = row.CommittedPath
			sampleBytes = row.Bytes
			sampleSHA = row.SHA256
			break
		}
	}
	if samplePath == "" {
		t.Fatal("bicep R4 sample not found in internal/benchfixtures/real_corpus.json")
	}
	source, err := os.ReadFile(filepath.Join("..", "internal", "benchfixtures", samplePath))
	if err != nil {
		t.Fatal(err)
	}
	if len(source) != sampleBytes {
		t.Fatalf("bicep R4 sample bytes=%d, want %d", len(source), sampleBytes)
	}
	sum := sha256.Sum256(source)
	if got := hex.EncodeToString(sum[:]); got != sampleSHA {
		t.Fatalf("bicep R4 sample digest=%s, want %s", got, sampleSHA)
	}

	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}
	gp := g.NewParser(gl)

	cTree := cp.Parse(source, nil)
	if cTree == nil {
		t.Fatal("pinned C initial parse returned nil")
	}
	defer func() {
		if cTree != nil {
			cTree.Close()
		}
	}()
	gTree, err := gp.Parse(source)
	if err != nil || gTree == nil {
		t.Fatalf("Go initial parse: %v", err)
	}
	defer func() {
		if gTree != nil {
			gTree.Release()
		}
	}()

	steps := benchfixtures.EditingSession(source)
	cDigestSplits := 0
	sawStep23DigestSplit := false
	for i, step := range steps {
		stepNum := i + 1
		oldErr := gTree.RootNode().HasError()

		cTree.Edit(gradSitterEdit(step.Edit))
		cNext := cp.Parse(step.Source, cTree)
		if cNext == nil {
			t.Fatalf("step %d: pinned C incremental parse returned nil", stepNum)
		}
		cTree.Close()
		cTree = cNext

		gTree.Edit(step.Edit)
		gNext, err := gp.ParseIncremental(step.Source, gTree)
		if err != nil || gNext == nil {
			t.Fatalf("step %d: Go incremental parse: %v", stepNum, err)
		}
		if gTree != gNext {
			gTree.Release()
		}
		gTree = gNext

		var incrDiffs []string
		compareNodes(gTree.RootNode(), gl, cTree.RootNode(), "root", &incrDiffs)
		if len(incrDiffs) != 0 {
			t.Fatalf("step %d: Go incr != C incr (%d diffs): first=%s", stepNum, len(incrDiffs), incrDiffs[0])
		}
		cIncrH, cIncrL, cIncrRC := corecords.Hash(cTree, "")
		gIncrH, gIncrL := bind.CompactRecords(gTree, nil)
		if cIncrRC != 0 || gIncrL == 0 || gIncrH != cIncrH || gIncrL != cIncrL {
			t.Fatalf("step %d: incremental records mismatch: Go=(%016x,%d) C=(%016x,%d,rc=%d)", stepNum, gIncrH, gIncrL, cIncrH, cIncrL, cIncrRC)
		}
		gIncrDigest, err := benchfixtures.InspectGoTree(gTree.RootNode(), gl)
		if err != nil {
			t.Fatalf("step %d: Go incremental digest: %v", stepNum, err)
		}
		cIncrDigest, err := COracleDeepDigest(cTree)
		if err != nil {
			t.Fatalf("step %d: C incremental digest: %v", stepNum, err)
		}
		if gIncrDigest.SHA256 != cIncrDigest {
			t.Fatalf("step %d: Go incremental digest=%s != C incremental digest=%s", stepNum, gIncrDigest.SHA256, cIncrDigest)
		}

		cFresh := cp.Parse(step.Source, nil)
		if cFresh == nil {
			t.Fatalf("step %d: pinned C fresh parse returned nil", stepNum)
		}
		cFreshDigest, err := COracleDeepDigest(cFresh)
		if err != nil {
			cFresh.Close()
			t.Fatalf("step %d: C fresh digest: %v", stepNum, err)
		}
		cFreshH, cFreshL, cFreshRC := corecords.Hash(cFresh, "")
		if cFreshRC != 0 {
			cFresh.Close()
			t.Fatalf("step %d: C fresh record hash rc=%d", stepNum, cFreshRC)
		}

		if cIncrDigest != cFreshDigest {
			cDigestSplits++
			if stepNum == 23 {
				sawStep23DigestSplit = true
			}
			if !oldErr && !cTree.RootNode().HasError() && !cFresh.RootNode().HasError() {
				cFresh.Close()
				t.Fatalf("step %d: pinned C incremental != fresh on a completely clean step", stepNum)
			}
		}
		if cIncrDigest != cFreshDigest || cIncrH != cFreshH || cIncrL != cFreshL {
			gFreshP := g.NewParser(gl)
			gFresh, err := gFreshP.Parse(step.Source)
			if err != nil || gFresh == nil {
				cFresh.Close()
				t.Fatalf("step %d: Go fresh parse: %v", stepNum, err)
			}
			var freshDiffs []string
			compareNodes(gFresh.RootNode(), gl, cFresh.RootNode(), "root", &freshDiffs)
			gFreshH, gFreshL := bind.CompactRecords(gFresh, nil)
			gFreshDigest, digestErr := benchfixtures.InspectGoTree(gFresh.RootNode(), gl)
			gFresh.Release()
			if len(freshDiffs) != 0 {
				cFresh.Close()
				t.Fatalf("step %d: Go fresh != C fresh (%d diffs): first=%s", stepNum, len(freshDiffs), freshDiffs[0])
			}
			if digestErr != nil {
				cFresh.Close()
				t.Fatalf("step %d: Go fresh digest: %v", stepNum, digestErr)
			}
			if gFreshDigest.SHA256 != cFreshDigest {
				cFresh.Close()
				t.Fatalf("step %d: Go fresh digest=%s != C fresh digest=%s", stepNum, gFreshDigest.SHA256, cFreshDigest)
			}
			if gFreshL == 0 || gFreshH != cFreshH || gFreshL != cFreshL {
				cFresh.Close()
				t.Fatalf("step %d: fresh records mismatch: Go=(%016x,%d) C=(%016x,%d)", stepNum, gFreshH, gFreshL, cFreshH, cFreshL)
			}
		}
		cFresh.Close()
	}
	if cDigestSplits == 0 || !sawStep23DigestSplit {
		t.Fatalf("expected pinned C D8 error-tree split including step 23 across %d steps, got cDigestSplits=%d sawStep23=%t", len(steps), cDigestSplits, sawStep23DigestSplit)
	}
	t.Logf("steps=%d cDigestSplits=%d step23DigestSplit=%t goVsCDiffs=0 goVsCRecDiffs=0", len(steps), cDigestSplits, sawStep23DigestSplit)
}
