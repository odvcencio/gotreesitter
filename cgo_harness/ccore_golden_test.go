//go:build cgo && treesitter_c_parity

package cgoharness

// Golden traces for internal/ccore's own tests. Each golden holds a source
// text, the trace pinned C's logger gives for the same source, the visible-tree
// digest, and the hash and line count of C's subtree records. The language's
// tables are written once to testdata/tables/json.json. The test checks that
// ccore equals C on the source (trace, digest, records), then compares the
// goldens with the committed files. CCORE_UPDATE_GOLDEN=1 rewrites the
// committed files.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	"github.com/odvcencio/gotreesitter/internal/ccore/ccoretest"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

const ccoreGoldenMaxBytes = 200000

func TestCcoreGolden(t *testing.T) {
	gl, cl := ccoreLanguages(t, "json")
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}
	var clog []string
	cp.SetLogger(func(kind sitter.LogType, msg string) {
		if kind == sitter.LogTypeParse {
			clog = append(clog, msg)
		}
	})
	// The digest decision must compare both Go digests independently with
	// C's: a recorded and a replayed Go digest that agree with each other
	// but not with C (the shared-wrong-digest case) must be rejected, and
	// a rejected comparison must never reach the write callback.
	base := ccoreGoldenComparison{
		name: "x", cTrace: []string{"a", "b"}, cDigest: "c-digest", cHash: 123, cCount: 3, cRecordRC: 0,
		recordedDigest: "c-digest", recordedHash: 123, recordedCount: 3,
		replayTrace: []string{"a", "b"}, replayDigest: "c-digest", replayHash: 123, replayCount: 3, replayTreePresent: true,
	}
	for _, tc := range []struct {
		name    string
		mutate  func(*ccoreGoldenComparison)
		wantErr bool
	}{
		{"all_agree", func(c *ccoreGoldenComparison) {}, false},
		{"shared_wrong_digest", func(c *ccoreGoldenComparison) { c.recordedDigest, c.replayDigest = "wrong", "wrong" }, true},
		{"only_recorded_differs", func(c *ccoreGoldenComparison) { c.recordedDigest = "wrong" }, true},
		{"only_replayed_differs", func(c *ccoreGoldenComparison) { c.replayDigest = "wrong" }, true},
		{"zero_c_records", func(c *ccoreGoldenComparison) { c.cCount = 0 }, true},
		{"missing_replay_tree", func(c *ccoreGoldenComparison) { c.replayTreePresent = false }, true},
		{"trace_mismatch", func(c *ccoreGoldenComparison) { c.replayTrace = []string{"a", "x"} }, true},
		{"record_mismatch", func(c *ccoreGoldenComparison) { c.replayHash = 999 }, true},
		{"recorded_record_mismatch", func(c *ccoreGoldenComparison) { c.recordedCount = 999 }, true},
		{"stop_mismatch", func(c *ccoreGoldenComparison) { c.replayStop = "stopped by hook" }, true},
	} {
		t.Run("comparison/"+tc.name, func(t *testing.T) {
			comp := base
			tc.mutate(&comp)
			writes := 0
			stage := func(path string, raw []byte) error { writes++; return nil }
			err := stageCCoreGolden(comp, "x.json", []byte("raw"), stage)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("comparison accepted, want rejection")
				}
				if writes != 0 {
					t.Fatalf("write callback invoked %d times on a failed comparison", writes)
				}
				return
			}
			if err != nil {
				t.Fatalf("comparison rejected: %v", err)
			}
			if writes != 1 {
				t.Fatalf("write callback invoked %d times, want 1", writes)
			}
			flushed := 0
			if err := flushCCoreGoldenFiles([]ccoreGoldenFile{{path: "x.json", raw: []byte("raw")}}, func(path string, raw []byte) error {
				flushed++
				return nil
			}); err != nil || flushed != 1 {
				t.Fatalf("flush: err=%v writes=%d, want nil/1", err, flushed)
			}
		})
	}
	inputs := ccoretest.GoldenInputs()
	root := filepath.Join("..", "internal", "ccore", "testdata")
	dir := filepath.Join(root, "golden")
	tablesDir := filepath.Join(root, "tables")
	update := os.Getenv("CCORE_UPDATE_GOLDEN") != ""
	// Every input is parsed and checked against C first, and the verified
	// results are staged in memory. No golden or tables file is written (or
	// accepted as unchanged) until all nine checks pass, so a later mismatch
	// cannot leave a partial update.
	var staged []ccoreGoldenFile
	tablesStaged := false
	for _, in := range inputs {
		clog = clog[:0]
		ct := cp.Parse(in.Src, nil)
		if ct == nil {
			t.Fatalf("%s: C parser returned a nil tree", in.Name)
		}
		cDigest := ccoreCDigest(ct)
		cHash, cCount, cRC := corecords.Hash(ct, "")
		cTrace := append([]string(nil), clog...)
		ct.Close()
		golden, err := bindtest.RecordGolden(in.Name, gl, in.Src)
		if err != nil {
			t.Fatalf("%s: %v", in.Name, err)
		}
		golden.Trace = append([]string(nil), cTrace...)
		trace, digest, stop, rp, gtree := ccoretest.Replay(golden)
		var replayHash, replayCount uint64
		if gtree != nil {
			replayHash, replayCount = rp.Records(gtree, nil)
		}
		comp := ccoreGoldenComparison{
			name:   in.Name,
			cTrace: cTrace, cDigest: cDigest, cHash: cHash, cCount: cCount, cRecordRC: cRC,
			recordedDigest: golden.Digest, recordedStop: golden.Stop, recordedHash: golden.RecordHash, recordedCount: golden.RecordCount,
			replayTrace: trace, replayDigest: digest, replayStop: stop, replayHash: replayHash, replayCount: replayCount, replayTreePresent: gtree != nil,
		}
		if gtree != nil {
			gtree.Release()
		}
		if err := checkCCoreGolden(comp); err != nil {
			t.Fatalf("%s: source %q: %v", in.Name, in.Src, err)
		}
		// The serialized golden carries C's independently verified digest
		// and record hash/count, never a Go-only one.
		golden.Digest = cDigest
		golden.RecordHash, golden.RecordCount = cHash, cCount
		stage := func(path string, raw []byte) error {
			staged = append(staged, ccoreGoldenFile{path: path, raw: append([]byte(nil), raw...)})
			return nil
		}
		if !tablesStaged {
			traw, err := json.Marshal(golden.Tables)
			if err != nil {
				t.Fatal(err)
			}
			if err := stageCCoreGolden(comp, filepath.Join(tablesDir, "json.json"), traw, stage); err != nil {
				t.Fatalf("%s: %v", in.Name, err)
			}
			tablesStaged = true
		}
		golden.TablesRef, golden.Tables = "json", nil
		raw, err := json.Marshal(golden)
		if err != nil {
			t.Fatal(err)
		}
		if err := stageCCoreGolden(comp, filepath.Join(dir, in.Name+".json"), raw, stage); err != nil {
			t.Fatalf("%s: %v", in.Name, err)
		}
	}
	total := 0
	for _, f := range staged {
		total += len(f.raw)
	}
	if total > ccoreGoldenMaxBytes {
		t.Fatalf("golden files total %d bytes, limit %d", total, ccoreGoldenMaxBytes)
	}
	if update {
		for _, d := range []string{dir, tablesDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	write := func(path string, raw []byte) error {
		if update {
			return os.WriteFile(path, raw, 0o644)
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s: %v (run with CCORE_UPDATE_GOLDEN=1)", path, err)
		}
		if !bytes.Equal(old, raw) {
			return fmt.Errorf("%s: committed file differs from a fresh recording (run with CCORE_UPDATE_GOLDEN=1)", path)
		}
		return nil
	}
	if err := flushCCoreGoldenFiles(staged, write); err != nil {
		t.Fatal(err)
	}
	ccoreCount("TestCcoreGolden", "json", len(inputs))
}

// ccoreGoldenComparison holds everything the golden decision compares: C's
// trace, digest and subtree records from one C parse, the Go recording's
// digest, stop and records, and the Go replay's trace, digest, stop and
// records from the recorded golden.
type ccoreGoldenComparison struct {
	name              string
	cTrace            []string
	cDigest           string
	cHash             uint64
	cCount            uint64
	cRecordRC         int
	recordedDigest    string
	recordedStop      string
	recordedHash      uint64
	recordedCount     uint64
	replayTrace       []string
	replayDigest      string
	replayStop        string
	replayHash        uint64
	replayCount       uint64
	replayTreePresent bool
}

// checkCCoreGolden compares the recorded and the replayed Go results
// independently with C's. Digest errors name all three digests.
func checkCCoreGolden(c ccoreGoldenComparison) error {
	digests := fmt.Sprintf("recorded digest %s, replayed digest %s, C digest %s", c.recordedDigest, c.replayDigest, c.cDigest)
	if c.cRecordRC != 0 {
		return fmt.Errorf("%s: C records failed (%d); %s", c.name, c.cRecordRC, digests)
	}
	if c.cCount == 0 {
		return fmt.Errorf("%s: C record count is 0; %s", c.name, digests)
	}
	if !c.replayTreePresent {
		return fmt.Errorf("%s: replay returned no tree; %s", c.name, digests)
	}
	if c.recordedDigest != c.cDigest || c.replayDigest != c.cDigest {
		return fmt.Errorf("%s: digest %s", c.name, digests)
	}
	if c.recordedStop != c.replayStop {
		return fmt.Errorf("%s: stop recorded %q, replayed %q", c.name, c.recordedStop, c.replayStop)
	}
	if len(c.replayTrace) != len(c.cTrace) {
		return fmt.Errorf("%s: trace has %d lines, C has %d", c.name, len(c.replayTrace), len(c.cTrace))
	}
	for i := range c.replayTrace {
		if c.replayTrace[i] != c.cTrace[i] {
			return fmt.Errorf("%s: trace differs from C at line %d: %q against %q", c.name, i+1, c.replayTrace[i], c.cTrace[i])
		}
	}
	if c.recordedHash != c.cHash || c.recordedCount != c.cCount || c.replayHash != c.cHash || c.replayCount != c.cCount {
		return fmt.Errorf("%s: records recorded %016x over %d, replayed %016x over %d, C %016x over %d", c.name, c.recordedHash, c.recordedCount, c.replayHash, c.replayCount, c.cHash, c.cCount)
	}
	return nil
}

// stageCCoreGolden runs the comparison and, only when it passes, hands the
// serialized result to stage. In TestCcoreGolden stage appends to the
// in-memory staging slice; the files are flushed after every input passes.
func stageCCoreGolden(c ccoreGoldenComparison, path string, raw []byte, stage func(path string, raw []byte) error) error {
	if err := checkCCoreGolden(c); err != nil {
		return err
	}
	return stage(path, raw)
}

// ccoreGoldenFile is one verified serialized result awaiting its flush.
type ccoreGoldenFile struct {
	path string
	raw  []byte
}

// flushCCoreGoldenFiles writes (or checks) staged files in order through
// write, stopping at the first error.
func flushCCoreGoldenFiles(files []ccoreGoldenFile, write func(path string, raw []byte) error) error {
	for _, f := range files {
		if err := write(f.path, f.raw); err != nil {
			return err
		}
	}
	return nil
}
