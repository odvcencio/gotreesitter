//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// v1InvariantD8Inputs is one edit step's D8 situation, reduced to the flags
// the verdict needs. The err flags mean "the root has an error or the tree
// contains an error or missing node" on that side.
type v1InvariantD8Inputs struct {
	errReuse                                   bool
	oldGoErr, oldCErr                          bool
	goIncrErr, goFreshErr, cIncrErr, cFreshErr bool
	goIncrPresent, goFreshPresent              bool
	cIncrPresent, cFreshPresent                bool
	goIncrEqCIncr, goFreshEqCFresh             bool
	goIncrEqGoFresh                            bool
	incrServed, freshFallback                  bool
	freshFallbackReason                        string
}

// v1InvariantD8Required reports whether an ErrReuse step needs both pinned-C
// comparisons: the old tree or any result tree carries an error, on either
// side. A non-ErrReuse grammar never requires them (its incremental result
// must equal its fresh result instead).
func v1InvariantD8Required(in v1InvariantD8Inputs) bool {
	if !in.errReuse {
		return false
	}
	return in.oldGoErr || in.oldCErr || in.goIncrErr || in.goFreshErr || in.cIncrErr || in.cFreshErr
}

// v1InvariantD8Verdict returns "" when the step satisfies D8, else the reason.
func v1InvariantD8Verdict(in v1InvariantD8Inputs) string {
	if !in.goIncrPresent || !in.goFreshPresent || !in.cIncrPresent || !in.cFreshPresent {
		return "a tree or root is missing"
	}
	if in.errReuse && in.freshFallback {
		return "unexpected fresh fallback on an ErrReuse incremental parse"
	}
	if in.errReuse && !in.incrServed {
		return "an ErrReuse incremental parse was not served incrementally"
	}
	if !in.errReuse {
		if !in.goIncrEqGoFresh {
			return "a non-ErrReuse incremental tree differs from its fresh parse"
		}
		if in.freshFallback && !gradServiceValid(false, in.oldGoErr, in.goIncrErr, in.incrServed, true, in.freshFallbackReason) {
			return "fresh fallback is not a declared error fallback"
		}
		if !in.incrServed && !in.freshFallback {
			return "an incremental parse was served neither incrementally nor by a declared fresh fallback"
		}
		return ""
	}
	if v1InvariantD8Required(in) {
		if !in.goIncrEqCIncr {
			return "Go incremental tree differs from the pinned C incremental tree"
		}
		if !in.goFreshEqCFresh {
			return "Go fresh tree differs from the pinned C fresh tree"
		}
	}
	return ""
}

func v1InvariantGoTreeErr(n *g.Node) bool {
	if n == nil {
		return false
	}
	if n.HasError() || n.IsError() || n.IsMissing() {
		return true
	}
	for i := 0; i < n.ChildCount(); i++ {
		if v1InvariantGoTreeErr(n.Child(i)) {
			return true
		}
	}
	return false
}

func v1InvariantCTreeErr(n *sitter.Node) bool {
	if n == nil {
		return false
	}
	if n.HasError() || n.IsError() || n.IsMissing() {
		return true
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		if v1InvariantCTreeErr(n.Child(i)) {
			return true
		}
	}
	return false
}

func v1InvariantStepList(steps []int) string {
	if len(steps) == 0 {
		return "-"
	}
	parts := make([]string, len(steps))
	for i, step := range steps {
		parts[i] = fmt.Sprintf("%d", step)
	}
	return strings.Join(parts, ",")
}

// TestV1InvariantD8Comparison pins the D8 verdict on deterministic inputs.
// Tree labels are digests: equal labels are equal trees, "" is a missing
// tree. Every case is an error step (the old tree has an error) unless it
// says otherwise.
func TestV1InvariantD8Comparison(t *testing.T) {
	base := func(goIncr, goFresh, cIncr, cFresh string) v1InvariantD8Inputs {
		present := func(s string) bool { return s != "" }
		return v1InvariantD8Inputs{
			errReuse:        true,
			oldGoErr:        true,
			oldCErr:         true,
			goIncrErr:       true,
			goFreshErr:      true,
			cIncrErr:        true,
			cFreshErr:       true,
			goIncrPresent:   present(goIncr),
			goFreshPresent:  present(goFresh),
			cIncrPresent:    present(cIncr),
			cFreshPresent:   present(cFresh),
			goIncrEqCIncr:   present(goIncr) && present(cIncr) && goIncr == cIncr,
			goFreshEqCFresh: present(goFresh) && present(cFresh) && goFresh == cFresh,
			goIncrEqGoFresh: present(goIncr) && present(goFresh) && goIncr == goFresh,
			incrServed:      true,
		}
	}
	cases := []struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{
		{"all equal", base("A", "A", "A", "A"), true},
		{"legitimate split", base("A", "B", "A", "B"), true},
		{"wrong incremental", base("X", "B", "A", "B"), false},
		{"wrong fresh", base("A", "X", "A", "B"), false},
		{"both wrong but equal to each other", base("X", "X", "A", "B"), false},
		{"missing C incremental", base("A", "B", "", "B"), false},
		{"missing C fresh", base("A", "B", "A", ""), false},
		{"missing Go incremental", base("", "B", "A", "B"), false},
	}
	// An old-error/new-clean transition is still an applicable error step.
	cleanRepair := base("A", "B", "A", "B")
	cleanRepair.goIncrErr, cleanRepair.goFreshErr = false, false
	cleanRepair.cIncrErr, cleanRepair.cFreshErr = false, false
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"old error to clean split passes", cleanRepair, true})
	cleanRepairWrong := cleanRepair
	cleanRepairWrong.goFreshEqCFresh = false
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"old error to clean wrong fresh fails", cleanRepairWrong, false})
	// A fresh-only error (clean old tree, clean incremental results on both
	// sides, error only in the fresh trees) is applicable too.
	freshOnly := base("A", "B", "A", "B")
	freshOnly.oldGoErr, freshOnly.oldCErr = false, false
	freshOnly.goIncrErr, freshOnly.cIncrErr = false, false
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"fresh-only error passes when both match C", freshOnly, true})
	freshOnlyWrong := freshOnly
	freshOnlyWrong.goFreshEqCFresh = false
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"fresh-only error wrong fresh fails", freshOnlyWrong, false})
	// An unexpected fresh fallback fails an ErrReuse step even when the
	// trees match C.
	fallback := base("A", "A", "A", "A")
	fallback.incrServed, fallback.freshFallback = false, true
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"unexpected fresh fallback fails", fallback, false})
	// A clean ErrReuse step needs no C comparison.
	clean := base("A", "A", "X", "Y")
	clean.oldGoErr, clean.oldCErr = false, false
	clean.goIncrErr, clean.goFreshErr = false, false
	clean.cIncrErr, clean.cFreshErr = false, false
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"clean step needs no C comparison", clean, true})
	// A non-ErrReuse grammar must not split, and may fall back fresh only
	// as a declared error fallback.
	nonReuseSplit := base("A", "B", "A", "B")
	nonReuseSplit.errReuse = false
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"non-ErrReuse split fails", nonReuseSplit, false})
	nonReuseFallback := base("A", "A", "A", "A")
	nonReuseFallback.errReuse = false
	nonReuseFallback.incrServed, nonReuseFallback.freshFallback = false, true
	nonReuseFallback.freshFallbackReason = "old_has_error"
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"non-ErrReuse declared fresh fallback passes", nonReuseFallback, true})
	nonReuseBadFallback := nonReuseFallback
	nonReuseBadFallback.oldGoErr = false
	nonReuseBadFallback.freshFallbackReason = ""
	cases = append(cases, struct {
		name string
		in   v1InvariantD8Inputs
		pass bool
	}{"non-ErrReuse clean fresh fallback fails", nonReuseBadFallback, false})

	for _, tc := range cases {
		got := v1InvariantD8Verdict(tc.in)
		if tc.pass && got != "" {
			t.Errorf("%s: verdict = %q, want pass", tc.name, got)
		}
		if !tc.pass && got == "" {
			t.Errorf("%s: verdict passes, want failure", tc.name)
		}
	}
}

// TestV1InvariantD8Oracle replays the 72-step edit session for one language
// (GOTREESITTER_V1_INVARIANT_LANGUAGE) on both Go and pinned C and, on every
// applicable D8 error step, compares Go with C for the incremental and the
// fresh histories. The replay preserves the two histories C distinguishes:
// the retained tree is edited in place (C/tree.c:97) and reparsed with that
// tree as the old tree (C/parser.c:2157); the fresh parses pass no old tree.
func TestV1InvariantD8Oracle(t *testing.T) {
	name := strings.TrimSpace(os.Getenv("GOTREESITTER_V1_INVARIANT_LANGUAGE"))
	if name == "" {
		t.Skip("set GOTREESITTER_V1_INVARIANT_LANGUAGE to one language")
	}
	gl, cl := ccoreLanguages(t, name)
	sha, ok := gl.GrammarBlobSHA256()
	if !ok {
		t.Fatalf("language %q has no grammar blob SHA-256", name)
	}
	cert, hasCert := certified.Blobs[sha]
	errReuse := hasCert && cert.Modes&certified.ErrReuse != 0
	ctx := &gradCtx{name: name, lang: gl, cLang: cl, blob: fmt.Sprintf("%x", sha)}

	source, kind := ccoreRouteSource(t, name)
	fixture := kind
	if fixture == "smoke" {
		fixture = "grammar-smoke"
	}
	sourceSum := sha256.Sum256(source)
	steps := benchfixtures.EditingSession(source)
	if len(steps) != benchfixtures.EditSessionSteps {
		t.Fatalf("session has %d steps, want %d", len(steps), benchfixtures.EditSessionSteps)
	}

	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}
	gp := g.NewParser(gl)

	cTree := cp.Parse(source, nil)
	if cTree == nil || cTree.RootNode() == nil {
		t.Fatal("pinned C initial parse returned no tree or root")
	}
	gTree, err := gp.Parse(source)
	if err != nil || gTree == nil || gTree.RootNode() == nil {
		t.Fatalf("Go initial parse: %v", err)
	}
	defer func() {
		if gTree != nil {
			gTree.Release()
		}
		if cTree != nil {
			cTree.Close()
		}
	}()

	completed := 0
	var goErrSteps, requiredSteps, incrComparedSteps, freshComparedSteps []int
	unexpectedFreshFallbacks := 0
	for i, step := range steps {
		stepNum := i + 1
		oldGoErr := v1InvariantGoTreeErr(gTree.RootNode())
		oldCErr := v1InvariantCTreeErr(cTree.RootNode())

		cTree.Edit(gradSitterEdit(step.Edit))
		cIncr := cp.Parse(step.Source, cTree)
		if cIncr == nil || cIncr.RootNode() == nil {
			t.Fatalf("step %d: pinned C incremental parse returned no tree or root", stepNum)
		}

		_, f0, i0 := bind.RouteCounters()
		beforeFallbacks := bind.IncrFallbacks()
		gTree.Edit(step.Edit)
		gIncr, err := gp.ParseIncremental(step.Source, gTree)
		_, f1, i1 := bind.RouteCounters()
		afterFallbacks := bind.IncrFallbacks()
		if err != nil || gIncr == nil || gIncr.RootNode() == nil {
			t.Fatalf("step %d: Go incremental parse: %v", stepNum, err)
		}
		fallbackCount := int64(0)
		reason := ""
		for k, v := range afterFallbacks {
			if n := v - beforeFallbacks[k]; n != 0 {
				fallbackCount += n
				reason = k
			}
		}
		incrServed := i1-i0 == 1 && f1-f0 == 0 && fallbackCount == 0
		freshFallback := i1-i0 == 0 && f1-f0 == 1 && fallbackCount == 1

		cFresh := cp.Parse(step.Source, nil)
		if cFresh == nil || cFresh.RootNode() == nil {
			t.Fatalf("step %d: pinned C fresh parse returned no tree or root", stepNum)
		}
		gFresh, err := g.NewParser(gl).Parse(step.Source)
		if err != nil || gFresh == nil || gFresh.RootNode() == nil {
			t.Fatalf("step %d: Go fresh parse: %v", stepNum, err)
		}

		in := v1InvariantD8Inputs{
			errReuse:            errReuse,
			oldGoErr:            oldGoErr,
			oldCErr:             oldCErr,
			goIncrErr:           v1InvariantGoTreeErr(gIncr.RootNode()),
			goFreshErr:          v1InvariantGoTreeErr(gFresh.RootNode()),
			cIncrErr:            v1InvariantCTreeErr(cIncr.RootNode()),
			cFreshErr:           v1InvariantCTreeErr(cFresh.RootNode()),
			goIncrPresent:       true,
			goFreshPresent:      true,
			cIncrPresent:        true,
			cFreshPresent:       true,
			goIncrEqCIncr:       true,
			goFreshEqCFresh:     true,
			goIncrEqGoFresh:     true,
			incrServed:          incrServed,
			freshFallback:       freshFallback,
			freshFallbackReason: reason,
		}
		if !errReuse {
			incrDigest, derr := benchfixtures.InspectGoTree(gIncr.RootNode(), gl)
			if derr != nil {
				t.Fatalf("step %d: Go incremental digest: %v", stepNum, derr)
			}
			freshDigest, derr := benchfixtures.InspectGoTree(gFresh.RootNode(), gl)
			if derr != nil {
				t.Fatalf("step %d: Go fresh digest: %v", stepNum, derr)
			}
			in.goIncrEqGoFresh = incrDigest.SHA256 == freshDigest.SHA256
		}
		required := v1InvariantD8Required(in)
		incrWhy, freshWhy := "", ""
		if required {
			requiredSteps = append(requiredSteps, stepNum)
			nIncr, whyIncr := gradFirstDiv(gIncr, ctx, cIncr)
			nFresh, whyFresh := gradFirstDiv(gFresh, ctx, cFresh)
			incrWhy, freshWhy = whyIncr, whyFresh
			in.goIncrEqCIncr = nIncr == 0
			in.goFreshEqCFresh = nFresh == 0
			if nIncr == 0 {
				incrComparedSteps = append(incrComparedSteps, stepNum)
			}
			if nFresh == 0 {
				freshComparedSteps = append(freshComparedSteps, stepNum)
			}
		}
		if oldGoErr || in.goIncrErr || in.goFreshErr {
			goErrSteps = append(goErrSteps, stepNum)
		}
		if freshFallback && errReuse {
			unexpectedFreshFallbacks++
		} else if freshFallback && !gradServiceValid(false, in.oldGoErr, in.goIncrErr, incrServed, true, reason) {
			unexpectedFreshFallbacks++
		}
		if verdict := v1InvariantD8Verdict(in); verdict != "" {
			detail := ""
			if incrWhy != "" {
				detail += " incremental: " + incrWhy
			}
			if freshWhy != "" {
				detail += " fresh: " + freshWhy
			}
			gFresh.Release()
			cFresh.Close()
			t.Fatalf("step %d: %s (oldGoErr=%t oldCErr=%t goIncrErr=%t goFreshErr=%t cIncrErr=%t cFreshErr=%t)%s",
				stepNum, verdict, in.oldGoErr, in.oldCErr, in.goIncrErr, in.goFreshErr, in.cIncrErr, in.cFreshErr, detail)
		}

		if gTree != gIncr {
			gTree.Release()
		}
		gTree = gIncr
		cTree.Close()
		cTree = cIncr
		gFresh.Release()
		cFresh.Close()
		completed++
	}
	if completed != benchfixtures.EditSessionSteps {
		t.Fatalf("completed %d steps, want %d", completed, benchfixtures.EditSessionSteps)
	}
	t.Logf("language=%s route=oracle fixture=%s sample_bytes=%d source_sha256=%s session_sha256=%s session_steps=%d completed_steps=%d err_reuse_cert=%t go_error_step_count=%d go_error_steps=%s required_step_count=%d required_steps=%s incr_compared_steps=%s fresh_compared_steps=%s incr_comparisons=%d fresh_comparisons=%d mismatches=%d unexpected_fresh_fallbacks=%d",
		name, fixture, len(source), hex.EncodeToString(sourceSum[:]),
		benchfixtures.EditingSessionSHA256(source), len(steps), completed, errReuse,
		len(goErrSteps), v1InvariantStepList(goErrSteps),
		len(requiredSteps), v1InvariantStepList(requiredSteps),
		v1InvariantStepList(incrComparedSteps), v1InvariantStepList(freshComparedSteps),
		len(incrComparedSteps), len(freshComparedSteps), 0, unexpectedFreshFallbacks)
}
