//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestParityIncrementalD8ProbeChild is the subprocess half of
// TestParityIncrementalD8FaultProbe. It only runs when the parent sets
// GTS_PARITY_INCREMENTAL_D8_PROBE_MODE; it installs parityIncrementalD8Hook
// and then calls the real TestParityIncrementalParse restricted to the go
// case. A gate that stops consulting the hook, stops using
// parityD8Differences, or builds CIncremental from the fresh C tree instead
// of the incremental C tree changes the child outcome (or the recorded
// provenance) and the parent fails.
func TestParityIncrementalD8ProbeChild(t *testing.T) {
	mode := os.Getenv("GTS_PARITY_INCREMENTAL_D8_PROBE_MODE")
	if mode == "" {
		t.Skip("incremental D8 probe child: GTS_PARITY_INCREMENTAL_D8_PROBE_MODE not set")
	}
	var fired bool
	var cIncrementalMismatch bool
	parityIncrementalD8Hook = func(lang, label string, in *parityD8Inputs, cIncrTree, cFreshTree *sitter.Tree) {
		if lang != "go" || fired {
			return
		}
		fired = true
		switch mode {
		case "diverge":
			// Force an error in both incremental records so the error
			// branch applies, and make CIncremental differ from CFresh.
			// GoIncremental keeps its authentic digest (== CFresh on
			// this clean case), so the error-branch comparison
			// GoIncremental vs CIncremental must diverge.
			in.GoIncremental.HasError, in.CIncremental.HasError = true, true
			in.CIncremental.Digest = in.CFresh.Digest + "/probe-incr"
		case "wiring":
			// Record whether CIncremental matches the record built
			// directly from cIncrTree when the two C records are
			// distinguishable. (On this clean case they are equal, so
			// substituting the fresh record is invisible at runtime;
			// TestParityIncrementalD8WiringSource pins the assignment
			// itself.) Then align each Go
			// record with its corresponding C record and force the
			// error branch: the child passes only when executeSite
			// compares GoIncremental vs CIncremental and GoFresh vs
			// CFresh separately while allowing the two C histories to
			// differ.
			if parityD8RecordC(cIncrTree) != in.CIncremental {
				cIncrementalMismatch = true
			}
			in.CIncremental.HasError = true
			in.GoIncremental = in.CIncremental
			in.GoFresh = in.CFresh
		default:
			t.Fatalf("unknown incremental D8 probe mode %q", mode)
		}
	}
	defer func() { parityIncrementalD8Hook = nil }()

	// Restrict the real gate to the go case so the child is a focused
	// go subtest run, regardless of the -test.run subtest filter.
	saved := parityCases
	var goCases []parityCase
	for _, tc := range saved {
		if tc.name == "go" {
			goCases = append(goCases, tc)
		}
	}
	if len(goCases) == 0 {
		t.Fatal("go parity case not found for incremental D8 probe child")
	}
	parityCases = goCases
	defer func() { parityCases = saved }()

	TestParityIncrementalParse(t)

	if mode == "wiring" && cIncrementalMismatch {
		t.Fatalf("CIncremental record was not built from the incremental C tree (parityD8RecordC(cIncrTree) != inputs.CIncremental)")
	}
	if !fired {
		t.Fatalf("incremental D8 probe hook did not fire (mode=%s)", mode)
	}
}

// TestParityIncrementalD8FaultProbe runs the real incremental gate in child
// processes (FU-033): the "diverge" leg must fail with the probe marker, the
// "wiring" leg must pass, and a nosuch subtest filter must trip the Fresh and
// Incremental completion Cleanups with "no cases selected".
func TestParityIncrementalD8FaultProbe(t *testing.T) {
	if os.Getenv("GTS_PARITY_INCREMENTAL_D8_PROBE_MODE") != "" {
		t.Skip("incremental D8 probe child process: parent logic runs only in the outer test binary")
	}

	t.Run("diverge", func(t *testing.T) {
		out, err := runParityIncrementalD8ProbeChild(t, "diverge")
		if err == nil {
			t.Fatalf("diverge leg: probe child succeeded, want --- FAIL\n%s", out)
		}
		if !strings.Contains(out, "--- FAIL") {
			t.Fatalf("diverge leg: probe child output must contain --- FAIL, err=%v\n%s", err, out)
		}
		if !strings.Contains(out, "/probe-incr") {
			t.Fatalf("diverge leg: probe child output must contain the probe marker from the forced CIncremental divergence, err=%v\n%s", err, out)
		}
	})

	t.Run("wiring", func(t *testing.T) {
		out, err := runParityIncrementalD8ProbeChild(t, "wiring")
		if err != nil {
			t.Fatalf("wiring leg: probe child failed (%v), want PASS\n%s", err, out)
		}
		if strings.Contains(out, "--- FAIL") {
			t.Fatalf("wiring leg: probe child output must not contain --- FAIL\n%s", out)
		}
	})

	for _, tc := range []struct{ gate, pattern string }{
		{gate: "TestParityFreshParse", pattern: "^TestParityFreshParse$/^nosuch$"},
		{gate: "TestParityIncrementalParse", pattern: "^TestParityIncrementalParse$/^nosuch$"},
	} {
		tc := tc
		t.Run(tc.gate+"/nosuch", func(t *testing.T) {
			out, err := runParityGateBinary(t, tc.pattern)
			if err == nil {
				t.Fatalf("%s nosuch: child succeeded, want --- FAIL with no cases selected\n%s", tc.gate, out)
			}
			if !strings.Contains(out, "--- FAIL") || !strings.Contains(out, "no cases selected") {
				t.Fatalf("%s nosuch: child output must contain --- FAIL and 'no cases selected', err=%v\n%s", tc.gate, err, out)
			}
			if !strings.Contains(out, tc.gate+" completion") {
				t.Fatalf("%s nosuch: child output must mention %q completion, err=%v\n%s", tc.gate, tc.gate+" completion", err, out)
			}
		})
	}
}

// TestParityIncrementalD8FaultProbeForcesSerialChild proves the probe
// child still exercises the hook when the parent environment asks for
// parallel parity subtests: runParityIncrementalD8ProbeChild must force
// GTS_PARITY_PARALLEL=0 in the child env, otherwise the go subtest pauses
// at t.Parallel() and resumes only after the hook has been nilled.
func TestParityIncrementalD8FaultProbeForcesSerialChild(t *testing.T) {
	if os.Getenv("GTS_PARITY_INCREMENTAL_D8_PROBE_MODE") != "" {
		t.Skip("incremental D8 probe child process: parent logic runs only in the outer test binary")
	}
	t.Setenv("GTS_PARITY_PARALLEL", "1")

	out, err := runParityIncrementalD8ProbeChild(t, "wiring")
	if err != nil {
		t.Fatalf("wiring leg under GTS_PARITY_PARALLEL=1: probe child failed (%v), want PASS\n%s", err, out)
	}
	if strings.Contains(out, "--- FAIL") {
		t.Fatalf("wiring leg under GTS_PARITY_PARALLEL=1: probe child output must not contain --- FAIL\n%s", out)
	}
	if strings.Contains(out, "hook did not fire") {
		t.Fatalf("wiring leg under GTS_PARITY_PARALLEL=1: probe child output must not contain 'hook did not fire'\n%s", out)
	}

	out, err = runParityIncrementalD8ProbeChild(t, "diverge")
	if err == nil {
		t.Fatalf("diverge leg under GTS_PARITY_PARALLEL=1: probe child succeeded, want --- FAIL\n%s", out)
	}
	if !strings.Contains(out, "--- FAIL") {
		t.Fatalf("diverge leg under GTS_PARITY_PARALLEL=1: probe child output must contain --- FAIL, err=%v\n%s", err, out)
	}
	if !strings.Contains(out, "/probe-incr") {
		t.Fatalf("diverge leg under GTS_PARITY_PARALLEL=1: probe child output must contain the probe marker, err=%v\n%s", err, out)
	}
	if strings.Contains(out, "hook did not fire") {
		t.Fatalf("diverge leg under GTS_PARITY_PARALLEL=1: probe child output must not contain 'hook did not fire'\n%s", out)
	}
}

func runParityIncrementalD8ProbeChild(t *testing.T, mode string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestParityIncrementalD8ProbeChild$/^go$", "-test.v", "-test.count=1")
	// GTS_PARITY_PARALLEL=0 appended last overrides any inherited value: the
	// child subtest must run synchronously while the hook is installed.
	// Under --parity-parallel the paused subtest would resume only after
	// TestParityIncrementalD8ProbeChild returns and nils the hook.
	cmd.Env = append(os.Environ(), "GTS_PARITY_INCREMENTAL_D8_PROBE_MODE="+mode, "GTS_PARITY_PARALLEL=0")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("incremental D8 probe child timed out: %w", ctx.Err())
	}
	return string(out), err
}

func runParityGateBinary(t *testing.T, pattern string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run="+pattern, "-test.v", "-test.count=1")
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("gate binary child timed out: %w", ctx.Err())
	}
	return string(out), err
}

// TestParityIncrementalD8WiringSource pins, statically, the executeSite
// wiring that a clean-case runtime probe cannot see: on a clean edit the
// incremental and fresh C records are identical, so replacing
// parityD8RecordC(cIncrTree) with parityD8RecordC(cFreshTree) changes no
// runtime outcome. The probe must fail after each of these mutations, and
// the runtime legs above cover the error-branch and Cleanup mutations
// behaviourally as well:
//   - CIncremental built from cFreshTree instead of cIncrTree;
//   - either completion Cleanup (Fresh or Incremental) deleted;
//   - the hook call in executeSite removed;
//   - parityD8UsesErrorBranch no longer decided by GoIncremental.HasError;
//   - executeSite's detail pass no longer routed through
//     parityD8DetailDifferences, or any of that helper's compare calls
//     reverted to the default-gate compareNodes / compareGoNodes form or
//     passing parityCompareHasError instead of a literal true (FU-035).
func TestParityIncrementalD8WiringSource(t *testing.T) {
	srcBytes, err := os.ReadFile("parity_cgo_test.go")
	if err != nil {
		t.Fatalf("read parity_cgo_test.go: %v", err)
	}
	src := string(srcBytes)
	checks := []struct {
		name, want string
		count      int
	}{
		{name: "CIncremental built from incremental C tree", want: "parityD8RecordC(cIncrTree)", count: 1},
		{name: "CFresh built from fresh C tree", want: "parityD8RecordC(cFreshTree)", count: 1},
		{name: "incremental D8 hook consulted in executeSite", want: "parityIncrementalD8Hook(tc.name, candidate.label, &inputs, cIncrTree, cFreshTree)", count: 1},
		{name: "fresh completion Cleanup wired", want: "parityCompletionFailure(\"TestParityFreshParse\"", count: 1},
		{name: "incremental completion Cleanup wired", want: "parityCompletionFailure(\"TestParityIncrementalParse\"", count: 1},
		{name: "an error in the Go incremental tree selects the error branch", want: "return in.GoIncremental.HasError", count: 1},
		{name: "executeSite detail pass routed through parityD8DetailDifferences", want: "parityD8DetailDifferences(inputs, goIncrTree, goIncrLang, goFreshTree, goFreshLang, cIncrTree, cFreshTree)", count: 1},
		{name: "error-branch incremental detail compares HasError", want: "compareNodesWithHasError(goIncrTree.RootNode(), goIncrLang, cIncrTree.RootNode(), \"root/incremental\", true, &details)", count: 1},
		{name: "error-branch fresh detail compares HasError", want: "compareNodesWithHasError(goFreshTree.RootNode(), goFreshLang, cFreshTree.RootNode(), \"root/fresh\", true, &details)", count: 1},
		{name: "clean-branch incremental detail compares HasError", want: "compareGoNodesWithHasError(goIncrTree.RootNode(), goIncrLang, goFreshTree.RootNode(), \"root\", true, &details)", count: 1},
		{name: "clean-branch fresh detail compares HasError", want: "compareNodesWithHasError(goFreshTree.RootNode(), goFreshLang, cFreshTree.RootNode(), \"root\", true, &details)", count: 1},
	}
	for _, tc := range checks {
		if got := strings.Count(src, tc.want); got != tc.count {
			t.Fatalf("%s: parity_cgo_test.go contains %q %d time(s), want %d", tc.name, tc.want, got, tc.count)
		}
	}
	if err := checkParityD8InputsWiring(srcBytes); err != nil {
		t.Fatalf("parityD8Inputs literal wiring: %v", err)
	}
}

// checkParityD8InputsWiring pins the field-to-call binding in the
// executeSite parityD8Inputs literal: a strings.Count check cannot tell
// CIncremental: parityD8RecordC(cIncrTree) from the swapped binding. It
// also rejects any later assignment, including a range-clause assignment,
// whose left-hand side chain contains
// a `.CIncremental` or `.CFresh` selector at any depth, which would
// overwrite the literal binding, any `&` expression rooted at inputs
// other than the bare hook argument in executeSite, and any assignment
// to the plain identifier inputs other than its parityD8Inputs literal
// declaration, including a range clause that assigns to or redeclares inputs.
func checkParityD8InputsWiring(src []byte) error {
	file, err := parser.ParseFile(token.NewFileSet(), "parity_cgo_test.go", src, 0)
	if err != nil {
		return fmt.Errorf("parse parity_cgo_test.go: %w", err)
	}
	var candidates []map[string]string
	var reassignedField string
	var inputsAddrCount, hookInputsAddrCount int
	var inputsDeclCount int
	var inputsAssign bool
	lhsField := func(expr ast.Expr) string {
		for expr != nil {
			switch e := expr.(type) {
			case *ast.SelectorExpr:
				if e.Sel.Name == "CIncremental" || e.Sel.Name == "CFresh" {
					return e.Sel.Name
				}
				expr = e.X
			case *ast.IndexExpr:
				expr = e.X
			case *ast.IndexListExpr:
				expr = e.X
			case *ast.StarExpr:
				expr = e.X
			case *ast.ParenExpr:
				expr = e.X
			default:
				return ""
			}
		}
		return ""
	}
	rootName := func(expr ast.Expr) string {
		for expr != nil {
			switch e := expr.(type) {
			case *ast.Ident:
				return e.Name
			case *ast.SelectorExpr:
				expr = e.X
			case *ast.IndexExpr:
				expr = e.X
			case *ast.IndexListExpr:
				expr = e.X
			case *ast.ParenExpr:
				expr = e.X
			default:
				return ""
			}
		}
		return ""
	}
	isInputsIdent := func(expr ast.Expr) bool {
		for {
			paren, ok := expr.(*ast.ParenExpr)
			if !ok {
				break
			}
			expr = paren.X
		}
		id, ok := expr.(*ast.Ident)
		return ok && id.Name == "inputs"
	}
	isParityD8Lit := func(expr ast.Expr) bool {
		for {
			paren, ok := expr.(*ast.ParenExpr)
			if !ok {
				break
			}
			expr = paren.X
		}
		lit, ok := expr.(*ast.CompositeLit)
		if !ok {
			return false
		}
		ident, ok := lit.Type.(*ast.Ident)
		return ok && ident.Name == "parityD8Inputs"
	}
	corresponding := func(values []ast.Expr, count, i int) ast.Expr {
		if len(values) == count && i < len(values) {
			return values[i]
		}
		if len(values) == 1 {
			return values[0]
		}
		return nil
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if unary, ok := n.(*ast.UnaryExpr); ok && unary.Op == token.AND {
			if rootName(unary.X) == "inputs" {
				inputsAddrCount++
			}
		}
		if call, ok := n.(*ast.CallExpr); ok && len(call.Args) > 2 {
			if callee, ok := call.Fun.(*ast.Ident); ok && callee.Name == "parityIncrementalD8Hook" {
				if unary, ok := call.Args[2].(*ast.UnaryExpr); ok && unary.Op == token.AND {
					if id, ok := unary.X.(*ast.Ident); ok && id.Name == "inputs" {
						hookInputsAddrCount++
					}
				}
			}
		}
		if assign, ok := n.(*ast.AssignStmt); ok {
			for i, lhs := range assign.Lhs {
				if field := lhsField(lhs); field != "" && reassignedField == "" {
					reassignedField = field
				}
				if isInputsIdent(lhs) {
					if assign.Tok == token.DEFINE && isParityD8Lit(corresponding(assign.Rhs, len(assign.Lhs), i)) {
						inputsDeclCount++
					} else {
						inputsAssign = true
					}
				}
			}
		}
		if rangeStmt, ok := n.(*ast.RangeStmt); ok {
			for _, lhs := range []ast.Expr{rangeStmt.Key, rangeStmt.Value} {
				if lhs == nil {
					continue
				}
				if rangeStmt.Tok == token.ASSIGN {
					if field := lhsField(lhs); field != "" && reassignedField == "" {
						reassignedField = field
					}
					if isInputsIdent(lhs) {
						inputsAssign = true
					}
				} else if rangeStmt.Tok == token.DEFINE && isInputsIdent(lhs) {
					inputsDeclCount++
				}
			}
		}
		if incDec, ok := n.(*ast.IncDecStmt); ok {
			if field := lhsField(incDec.X); field != "" && reassignedField == "" {
				reassignedField = field
			}
			if isInputsIdent(incDec.X) {
				inputsAssign = true
			}
		}
		if spec, ok := n.(*ast.ValueSpec); ok {
			for i, name := range spec.Names {
				if name.Name != "inputs" {
					continue
				}
				if len(spec.Values) == 0 || isParityD8Lit(corresponding(spec.Values, len(spec.Names), i)) {
					inputsDeclCount++
				} else {
					inputsAssign = true
				}
			}
		}
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		ident, ok := lit.Type.(*ast.Ident)
		if !ok || ident.Name != "parityD8Inputs" {
			return true
		}
		fields := map[string]string{}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			call, ok := kv.Value.(*ast.CallExpr)
			if !ok {
				continue
			}
			callee, ok := call.Fun.(*ast.Ident)
			if !ok {
				continue
			}
			args := make([]string, 0, len(call.Args))
			allIdents := true
			for _, arg := range call.Args {
				argIdent, ok := arg.(*ast.Ident)
				if !ok {
					allIdents = false
					break
				}
				args = append(args, argIdent.Name)
			}
			if !allIdents {
				continue
			}
			fields[key.Name] = callee.Name + "(" + strings.Join(args, ", ") + ")"
		}
		if strings.HasPrefix(fields["CIncremental"], "parityD8RecordC(") {
			candidates = append(candidates, fields)
		}
		return true
	})
	if reassignedField != "" {
		return fmt.Errorf("assignment to selector .%s outside parityD8Inputs literal, want CIncremental/CFresh set only in the literal", reassignedField)
	}
	if inputsAddrCount != hookInputsAddrCount {
		return fmt.Errorf("found %d &inputs outside parityIncrementalD8Hook call, want &inputs only as the hook argument in executeSite", inputsAddrCount-hookInputsAddrCount)
	}
	if inputsAssign {
		return fmt.Errorf("assignment to inputs outside its parityD8Inputs literal declaration, want inputs set only by the parityD8Inputs literal in executeSite")
	}
	if inputsDeclCount > 1 {
		return fmt.Errorf("found %d inputs declarations, want at most 1 inputs declaration in executeSite", inputsDeclCount)
	}
	if len(candidates) != 1 {
		return fmt.Errorf("found %d parityD8Inputs literals with CIncremental built by parityD8RecordC, want exactly 1", len(candidates))
	}
	want := map[string]string{
		"CIncremental":  "parityD8RecordC(cIncrTree)",
		"CFresh":        "parityD8RecordC(cFreshTree)",
		"GoIncremental": "parityD8RecordGo(goIncrTree, goIncrLang)",
		"GoFresh":       "parityD8RecordGo(goFreshTree, goFreshLang)",
	}
	got := candidates[0]
	for _, field := range []string{"CIncremental", "CFresh", "GoIncremental", "GoFresh"} {
		if got[field] != want[field] {
			return fmt.Errorf("%s = %q, want %q", field, got[field], want[field])
		}
	}
	return nil
}

// TestParityIncrementalD8WiringSourceSelfTest proves
// checkParityD8InputsWiring accepts the correct field binding and rejects
// swapped C or Go record bindings, which a strings.Count check cannot see,
// a post-literal assignment through a .CIncremental or .CFresh selector at
// any depth on any expression, an address-of use rooted at inputs outside
// the hook call, a plain assignment to inputs after its declaration, and
// a range-clause assignment to or redeclaration of inputs.
func TestParityIncrementalD8WiringSourceSelfTest(t *testing.T) {
	correct := "package p\nvar _ = parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}\n"
	if err := checkParityD8InputsWiring([]byte(correct)); err != nil {
		t.Fatalf("correct wiring rejected: %v", err)
	}
	swappedC := "package p\nvar _ = parityD8Inputs{CIncremental: parityD8RecordC(cFreshTree), CFresh: parityD8RecordC(cIncrTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}\n"
	err := checkParityD8InputsWiring([]byte(swappedC))
	if err == nil {
		t.Fatalf("swapped CIncremental/CFresh wiring accepted, want error")
	}
	if !strings.Contains(err.Error(), "CIncremental") {
		t.Fatalf("swapped C wiring error = %v, want it to mention CIncremental", err)
	}
	swappedGo := "package p\nvar _ = parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goFreshTree, goFreshLang), GoFresh: parityD8RecordGo(goIncrTree, goIncrLang)}\n"
	if err := checkParityD8InputsWiring([]byte(swappedGo)); err == nil {
		t.Fatalf("swapped GoIncremental/GoFresh wiring accepted, want error")
	}
	overwritten := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; inputs.CIncremental = parityD8RecordC(cFreshTree); _ = inputs }\n"
	err = checkParityD8InputsWiring([]byte(overwritten))
	if err == nil {
		t.Fatalf("inputs.CIncremental assignment after literal accepted, want error")
	}
	if !strings.Contains(err.Error(), "CIncremental") {
		t.Fatalf("inputs.CIncremental assignment error = %v, want it to mention CIncremental", err)
	}
	throughPointer := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; p := &inputs; p.CIncremental = inputs.CFresh; _ = p }\n"
	err = checkParityD8InputsWiring([]byte(throughPointer))
	if err == nil {
		t.Fatalf("p.CIncremental assignment through &inputs accepted, want error")
	}
	if !strings.Contains(err.Error(), "CIncremental") {
		t.Fatalf("p.CIncremental assignment error = %v, want it to mention CIncremental", err)
	}
	addressOnly := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; _ = &inputs }\n"
	err = checkParityD8InputsWiring([]byte(addressOnly))
	if err == nil {
		t.Fatalf("&inputs outside hook call accepted, want error")
	}
	if !strings.Contains(err.Error(), "&inputs") {
		t.Fatalf("&inputs outside hook call error = %v, want it to mention &inputs", err)
	}
	overwrittenDigest := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; inputs.CIncremental.Digest = inputs.CFresh.Digest; _ = inputs }\n"
	err = checkParityD8InputsWiring([]byte(overwrittenDigest))
	if err == nil {
		t.Fatalf("inputs.CIncremental.Digest assignment after literal accepted, want error")
	}
	if !strings.Contains(err.Error(), "CIncremental") {
		t.Fatalf("inputs.CIncremental.Digest assignment error = %v, want it to mention CIncremental", err)
	}
	throughFieldPointer := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; p := &inputs.CIncremental; *p = inputs.CFresh; _ = p }\n"
	err = checkParityD8InputsWiring([]byte(throughFieldPointer))
	if err == nil {
		t.Fatalf("p := &inputs.CIncremental; *p assignment after literal accepted, want error")
	}
	if !strings.Contains(err.Error(), "&inputs") {
		t.Fatalf("p := &inputs.CIncremental; *p assignment error = %v, want it to mention &inputs", err)
	}
	wholeInputsReassigned := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; other := inputs; inputs = other; _ = other }\n"
	err = checkParityD8InputsWiring([]byte(wholeInputsReassigned))
	if err == nil {
		t.Fatalf("inputs = other assignment after literal accepted, want error")
	}
	if !strings.Contains(err.Error(), "assignment to inputs outside its parityD8Inputs literal declaration") {
		t.Fatalf("inputs = other assignment error = %v, want it to mention assignment to inputs outside its parityD8Inputs literal declaration", err)
	}
	rangeAssignField := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; for _, inputs.CIncremental.Digest = range xs {} }\n"
	err = checkParityD8InputsWiring([]byte(rangeAssignField))
	if err == nil {
		t.Fatalf("range assignment to inputs.CIncremental.Digest after literal accepted, want error")
	}
	if !strings.Contains(err.Error(), "assignment to selector .CIncremental outside parityD8Inputs literal") {
		t.Fatalf("range assignment to inputs.CIncremental.Digest error = %v, want it to mention assignment to selector .CIncremental outside parityD8Inputs literal", err)
	}
	rangeAssignInputs := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; for _, inputs = range xs {} }\n"
	err = checkParityD8InputsWiring([]byte(rangeAssignInputs))
	if err == nil {
		t.Fatalf("range assignment to inputs after literal accepted, want error")
	}
	if !strings.Contains(err.Error(), "assignment to inputs outside its parityD8Inputs literal declaration") {
		t.Fatalf("range assignment to inputs error = %v, want it to mention assignment to inputs outside its parityD8Inputs literal declaration", err)
	}
	rangeDefineInputs := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; for _, inputs := range xs {} }\n"
	err = checkParityD8InputsWiring([]byte(rangeDefineInputs))
	if err == nil {
		t.Fatalf("range declaration of inputs after literal accepted, want error")
	}
	if !strings.Contains(err.Error(), "inputs declarations, want at most 1") {
		t.Fatalf("range declaration of inputs error = %v, want it to mention inputs declarations, want at most 1", err)
	}
	hookAllowed := "package p\nfunc f() { inputs := parityD8Inputs{CIncremental: parityD8RecordC(cIncrTree), CFresh: parityD8RecordC(cFreshTree), GoIncremental: parityD8RecordGo(goIncrTree, goIncrLang), GoFresh: parityD8RecordGo(goFreshTree, goFreshLang)}; parityIncrementalD8Hook(lang, label, &inputs, cIncrTree, cFreshTree); _ = inputs }\n"
	if err := checkParityD8InputsWiring([]byte(hookAllowed)); err != nil {
		t.Fatalf("correct wiring with hook &inputs rejected: %v", err)
	}
}
