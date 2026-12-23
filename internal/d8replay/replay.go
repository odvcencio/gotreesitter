// Package d8replay connects pure-Go tests to the separately built pinned C
// harness. The runtime never depends on the harness.
package d8replay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

const TestName = "TestD8ReplayMatchesPinnedC"

// Request carries the entire edit chain. Re-parsing the previous source from
// scratch can change error recovery at the step under test.
type Request struct {
	Language string
	Initial  []byte
	Steps    []benchfixtures.EditStep
	Checks   []Check
}

type Check struct {
	Step               int // one-based
	Fresh, Incremental Tree
}

// Tree binds the visible tree and hidden subtree records of the live parse.
type Tree struct {
	Digest     string
	Hash, Rows uint64
	// Local says that a local reparse had a part in the tree. It does not keep the hidden
	// records of C, so only the visible trees can be compared.
	Local bool `json:",omitempty"`
}

func GoTree(tree *gts.Tree, digest string) Tree {
	hash, rows := bind.CompactRecords(tree, nil)
	return Tree{Digest: digest, Hash: hash, Rows: rows, Local: bind.Local(tree)}
}

// Matches reports whether t, a tree of pinned C, is what the check wants.
func (t Tree) Matches(want Tree) bool {
	if want.Local {
		return t.Digest == want.Digest
	}
	return t == want
}

// AddSplit records both live trees before the caller releases them.
func (r *Request) AddSplit(lang *gts.Language, fresh, incremental *gts.Tree) error {
	f, err := benchfixtures.InspectGoTree(fresh.RootNode(), lang)
	if err != nil {
		return err
	}
	i, err := benchfixtures.InspectGoTree(incremental.RootNode(), lang)
	if err != nil {
		return err
	}
	r.Checks = append(r.Checks, Check{
		Step: len(r.Steps), Fresh: GoTree(fresh, f.SHA256), Incremental: GoTree(incremental, i.SHA256),
	})
	return nil
}

// CheckFixture pins the deterministic pure-Go sweeps to the same complete
// edit histories and tree pairs independently checked by the two C tests in
// cgo_harness/ccore_d8_error_split_c_test.go. Fuzzing and R4 use Verify.
func (r Request) CheckFixture() error {
	if err := r.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	switch sum {
	// TestCcoreD8BashCleanOldPos2113MatchesPinnedC, delete, insert, replace.
	case "47e7252b4cff4514384aaa7e175baee649516137a2049680c9642a12c95a2b63",
		"529c90afbf41ae9c1dabe3c135481658231198766f1771d5710402efcec1d8bd",
		"2cbee62e4d670ab9c13b75578d5e6b31b538c1d71dc262f97caa99d75661d2bb":
		return nil
	// TestCcoreD8TypeScriptProbeLedgerMatchesPinnedC, steps 4 and 5 of 96.
	case "f10524e3cd775ce3d672e74df6c236175bb37973d03b49dd0f90a11d36458c8e":
		return nil
	}
	return fmt.Errorf("unverified D8 fixture for %s (%d edits, %d splits): %s", r.Language, len(r.Steps), len(r.Checks), sum)
}

func (r Request) Validate() error {
	if r.Language == "" || len(r.Checks) == 0 {
		return fmt.Errorf("D8 replay needs a language and at least one comparison")
	}
	previous := 0
	for _, c := range r.Checks {
		if c.Step <= previous || c.Step > len(r.Steps) {
			return fmt.Errorf("invalid D8 step %d after %d in %d edits", c.Step, previous, len(r.Steps))
		}
		for _, tree := range []Tree{c.Fresh, c.Incremental} {
			if tree.Digest == "" || tree.Rows == 0 {
				return fmt.Errorf("step %d missing tree digest or subtree records", c.Step)
			}
		}
		if c.Fresh.Local {
			return fmt.Errorf("step %d has a fresh tree from a local reparse", c.Step)
		}
		previous = c.Step
	}
	return nil
}

// Proof binds the harness verdict to the exact bytes, coordinates and trees.
func Proof(input []byte) string {
	return fmt.Sprintf("d8-verified %x", sha256.Sum256(input))
}

func matches(output, input []byte) bool {
	return bytes.Contains(output, []byte("\n"+Proof(input)+"\n")) &&
		bytes.Contains(output, []byte("\n--- PASS: "+TestName+" ("))
}

// Verify requires the named C test to check every requested pair. A successful
// exit alone could mean that the test was skipped or its name did not match.
func (r Request) Verify(ctx context.Context, bin, harnessDir string) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if bin == "" {
		return fmt.Errorf("a pinned C test binary is required for D8 replay")
	}
	input, err := json.Marshal(r)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "-test.run=^"+TestName+"$", "-test.v")
	cmd.Dir = harnessDir
	cmd.WaitDelay = time.Second
	cmd.Env = append(cmd.Environ(), "GRAD_LANG="+r.Language, "GTS_D8_REPLAY=1")
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pinned C replay for %s: %w\n%s", r.Language, err, out)
	}
	if !matches(out, input) {
		return fmt.Errorf("missing pinned C proof for %s (%d comparisons)\n%s", r.Language, len(r.Checks), out)
	}
	return nil
}
