package admission_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

const admissionLiveReplay = "TestAdmissionLiveSplitMatchesPinnedC"

// A mutation of #2079 deliberately outside the committed witness list.
const admissionLiveSplitSeed = "02%%,{A0}\n1"

// The C harness has its own Go module and toolchain. Run its prebuilt test
// binary only on candidate splits, keeping the default test suite pure Go.
// Verify the trees from this worker, since replay alone would miss a bug
// that depends on the worker's previous parses.
func replayAdmissionWithC(bin string, lp admissionRouteEqualityLanguage, src []byte, edit gts.InputEdit, fresh, incr *gts.Tree) error {
	proof := fmt.Sprintf("admission-split %s %x %d", lp.name, sha256.Sum256(src), edit.StartByte)
	for _, tree := range []*gts.Tree{fresh, incr} {
		visible, err := benchfixtures.InspectGoTree(tree.RootNode(), lp.lang)
		if err != nil {
			return err
		}
		hash, rows := bind.CompactRecords(tree, nil)
		if rows == 0 {
			return fmt.Errorf("missing subtree records for live C replay")
		}
		proof += fmt.Sprintf(" %s %016x %d", visible.SHA256, hash, rows)
	}

	// Go's fuzz worker aborts after ten seconds per input.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.run=^"+admissionLiveReplay+"$", "-test.v")
	cmd.WaitDelay = time.Second
	cmd.Dir = repoRootPath("cgo_harness")
	// GRAD_LANG limits the harness's scanner initialization to this grammar.
	cmd.Env = append(cmd.Environ(), "GRAD_LANG="+lp.name, "GTS_ADMISSION_SPLIT_LANGUAGE="+lp.name)
	cmd.Stdin = bytes.NewReader(src)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pinned C replay: %w\n%s", err, out)
	}
	if !admissionReplayMatches(string(out), proof) {
		return fmt.Errorf("missing or mismatched pinned C replay: want %s\ngot %s", proof, out)
	}
	return nil
}

func admissionReplayMatches(output, proof string) bool {
	return strings.Contains(output, "\n"+proof+"\n") &&
		strings.Contains(output, "\n--- PASS: "+admissionLiveReplay+" (")
}

func TestAdmissionReplayMatches(t *testing.T) {
	const proof = "admission-split javascript source 0 fresh records 33 incr records 35"
	pass := "--- PASS: " + admissionLiveReplay + " (0.01s)"
	out := "=== RUN   " + admissionLiveReplay + "\n" + proof + "\n" + pass + "\nPASS\n"
	if !admissionReplayMatches(out, proof) {
		t.Fatal("rejected matching replay")
	}
	for _, field := range []string{"javascript", "source", "0", "fresh", "incr", "records", "35", pass} {
		if admissionReplayMatches(strings.Replace(out, field, "wrong", 1), proof) {
			t.Errorf("accepted replay with wrong %q", field)
		}
	}
	if admissionReplayMatches("PASS\n", proof) {
		t.Fatal("accepted a replay that ran no test")
	}
}
