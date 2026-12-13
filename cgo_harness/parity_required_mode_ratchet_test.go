//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// parityGateDiagnosticExceptions lists merge-blocking selector tests that
// still call, or transitively reach through helpers in this package, a
// diagnostic C-setup helper. Each entry is an allow-listed exception only;
// the ratchet below fails if an entry stops reaching a diagnostic helper
// (stale) or is no longer selected, so an exception must be removed in the
// same change that switches its test to the required runner. The witness
// and query-order entries below reach their diagnostic helpers from files
// outside the FU-PARITY lane's owned files.
var parityGateDiagnosticExceptions = map[string]string{
	"TestParityJavaScriptAdjacentBlockCommentsDoNotConsumeFollowingToken": "reaches runParityCase via runWitnessSet in witness_table_test.go (outside FU-PARITY owned files); switch runWitnessSet to the required runner when that file is in lane scope",
	"TestParityJavaScriptAutomaticSemicolonBeforeTrailingComment":         "reaches runParityCase via runWitnessSet in witness_table_test.go (outside FU-PARITY owned files); switch runWitnessSet to the required runner when that file is in lane scope",
	"TestParityQueryMatchOrderGuard":                                      "reaches parityReferenceSkipReason via exactQueryMatchesGoAndC in parity_query_exact_test.go (outside FU-PARITY owned files); switch that helper to required-mode handling when that file is in lane scope",
	"TestParityHighlightAllGrammars":                                      "exhaustive all-grammars tier is diagnostic by design for non-curated languages",
	"TestCuratedParityRequiresOracle":                                     "unit test of parityReferenceSkipReason's classification: it asserts the helper's result and never skips on it",
	"TestParityKnownDegradedStructuralStillDiverges":                      "skip-list audit: a classified C load failure for an already-degraded entry is skip-eligible",
	"TestParityQuerySemantics":                                            "per-language breadth probe: classified C load/SetLanguage failures skip that language",
	"TestParityRecoveryBoard":                                             "per-language breadth board: classified C load/SetLanguage failures skip that language",
	"TestParityYAMLCorpus":                                                "per-document corpus breadth: classified C load/SetLanguage failures skip that document",
	"TestParityYAMLCorpusStructural":                                      "per-document corpus breadth: classified C load/SetLanguage failures skip that document",
	"TestParityYAMLCorpusSummary":                                         "per-document corpus breadth: classified C load/SetLanguage failures skip that document",
}

// TestParityGateRequiredModeRatchet is a static ratchet: it parses the
// ci-parity-cgo-smoke and ci-parity-cgo-exhaustive* selectors in
// .github/workflows/ci.yml, then fails if any selected test can reach a
// diagnostic entry point (runParityCase, runHighlightParity,
// runHighlightParityForSource, or parityReferenceSkipReason) through calls
// or functions passed as values within the package, without a listed
// exception above. The check is static, not runtime, so it does not
// depend on test execution order.
func TestParityGateRequiredModeRatchet(t *testing.T) {
	workflow, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	selected := parityGateSelectorTests(string(workflow))
	if len(selected) == 0 {
		t.Fatal("no tests parsed from ci-parity-cgo smoke/exhaustive selectors in ci.yml")
	}
	for _, want := range []string{"TestParityFreshParse", "TestParityIncrementalParse", "TestParityHighlight", "TestParityGLRCanarySet"} {
		if !selected[want] {
			t.Fatalf("selector parsing missed %s; selectors parsed: %v", want, sortedKeys(selected))
		}
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var files []parityGateSourceFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		files = append(files, parityGateSourceFile{Name: entry.Name(), Src: src})
	}
	violations, err := parityGateTransitiveViolations(files, selected)
	if err != nil {
		t.Fatalf("transitive required-mode model: %v", err)
	}

	usedExceptions := map[string]bool{}
	for _, name := range sortedKeys(violations) {
		calls := violations[name]
		sort.Strings(calls)
		if reason, ok := parityGateDiagnosticExceptions[name]; ok {
			usedExceptions[name] = true
			t.Logf("allow-listed diagnostic exception %s calls %s: %s", name, strings.Join(calls, ", "), reason)
			continue
		}
		t.Errorf("merge-blocking test %s calls diagnostic helper(s) %s; use runParityCaseRequired or the required highlight runner instead, or allow-list it in parityGateDiagnosticExceptions with a reason", name, strings.Join(calls, ", "))
	}
	for _, name := range sortedKeys(parityGateDiagnosticExceptions) {
		if !selected[name] {
			t.Errorf("stale diagnostic exception %q (%s) is not in the smoke/exhaustive selectors; remove it from parityGateDiagnosticExceptions", name, parityGateDiagnosticExceptions[name])
			continue
		}
		if !usedExceptions[name] {
			t.Errorf("stale diagnostic exception %q (%s) no longer calls a diagnostic helper; remove it from parityGateDiagnosticExceptions", name, parityGateDiagnosticExceptions[name])
		}
	}
}

// parityGateSourceFile is one in-memory source file for the ratchet's
// transitive model. Factoring the model over this type lets the self-test
// feed an in-memory file set instead of the on-disk package.
type parityGateSourceFile struct {
	Name string
	Src  []byte
}

var parityGateForbiddenHelpers = map[string]bool{
	"runParityCase":               true,
	"runHighlightParity":          true,
	"runHighlightParityForSource": true,
	"parityReferenceSkipReason":   true,
}

// parityGateStopHelpers are entry points whose bodies are not traversed:
// a call to one is classified by its mode argument instead (see
// parityGateTransitiveViolations), because their internals legitimately
// consult the diagnostic classification that required mode overrides.
var parityGateStopHelpers = map[string]bool{
	"runParityCaseMode":               true,
	"runHighlightParityForSourceMode": true,
	"paritySetupVerdict":              true,
}

func parityGateBoolArgIs(expr ast.Expr, literal string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == literal
}

// parityGateTransitiveViolations indexes every FuncDecl in files, records
// the identifiers each function calls or passes as a value (including
// inside function literals, e.g. helpers handed to t.Run), and reports,
// for each selected test, the diagnostic entry points reachable from it.
// Traversal stops at runParityCaseMode, runHighlightParityForSourceMode
// and paritySetupVerdict: each such call is classified by its mode
// argument (a literal false is diagnostic, a literal true is required,
// and any other expression is neither expanded nor flagged here, since
// the wrappers runParityCase/runParityCaseRequired and their highlight
// counterparts are the classified entry points). Cycles terminate via a
// visited set.
func parityGateTransitiveViolations(files []parityGateSourceFile, selected map[string]bool) (map[string][]string, error) {
	type funcBody struct {
		name string
		body *ast.BlockStmt
	}
	var bodies []funcBody
	index := map[string]bool{}
	fset := token.NewFileSet()
	for _, sf := range files {
		file, err := parser.ParseFile(fset, sf.Name, sf.Src, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", sf.Name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil {
				continue
			}
			bodies = append(bodies, funcBody{name: fn.Name.Name, body: fn.Body})
			index[fn.Name.Name] = true
		}
	}

	refs := map[string]map[string]bool{}
	direct := map[string]map[string]bool{}
	ensure := func(name string) {
		if refs[name] == nil {
			refs[name] = map[string]bool{}
		}
		if direct[name] == nil {
			direct[name] = map[string]bool{}
		}
	}
	for _, fb := range bodies {
		ensure(fb.name)
		var stack []ast.Node
		ast.Inspect(fb.body, func(n ast.Node) bool {
			if n == nil {
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				return true
			}
			var parent ast.Node
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok {
					switch id.Name {
					case "runParityCaseMode":
						if len(call.Args) > 0 && parityGateBoolArgIs(call.Args[len(call.Args)-1], "false") {
							direct[fb.name]["runParityCase"] = true
						}
					case "runHighlightParityForSourceMode":
						if len(call.Args) > 0 && parityGateBoolArgIs(call.Args[len(call.Args)-1], "false") {
							direct[fb.name]["runHighlightParityForSource"] = true
						}
					case "paritySetupVerdict":
						if len(call.Args) > 0 && parityGateBoolArgIs(call.Args[0], "false") {
							direct[fb.name]["paritySetupVerdict"] = true
						}
					default:
						refs[fb.name][id.Name] = true
					}
				}
			}
			if id, ok := n.(*ast.Ident); ok && index[id.Name] && !parityGateStopHelpers[id.Name] {
				isCallFun := false
				if call, ok := parent.(*ast.CallExpr); ok && call.Fun == n {
					isCallFun = true
				}
				isSelector := false
				if sel, ok := parent.(*ast.SelectorExpr); ok && sel.Sel == n {
					isSelector = true
				}
				if !isCallFun && !isSelector {
					refs[fb.name][id.Name] = true
				}
			}
			stack = append(stack, n)
			return true
		})
	}

	violations := map[string][]string{}
	for name := range selected {
		if !index[name] {
			continue
		}
		forbidden := map[string]bool{}
		visited := map[string]bool{}
		queue := []string{name}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if visited[cur] {
				continue
			}
			visited[cur] = true
			for d := range direct[cur] {
				forbidden[d] = true
			}
			for ref := range refs[cur] {
				if parityGateForbiddenHelpers[ref] {
					forbidden[ref] = true
				}
				if index[ref] && !visited[ref] && !parityGateStopHelpers[ref] {
					queue = append(queue, ref)
				}
			}
		}
		if len(forbidden) > 0 {
			violations[name] = sortedKeys(forbidden)
		}
	}
	return violations, nil
}

func parityGateSelectorTests(workflow string) map[string]bool {
	selected := map[string]bool{}
	capturing := false
	for _, line := range strings.Split(workflow, "\n") {
		if strings.Contains(line, "--label ci-parity-cgo-smoke") || strings.Contains(line, "--label ci-parity-cgo-exhaustive") {
			capturing = true
			continue
		}
		if !capturing {
			continue
		}
		if idx := strings.Index(line, "--run '"); idx >= 0 {
			rest := line[idx+len("--run '"):]
			end := strings.Index(rest, "'")
			if end < 0 {
				capturing = false
				continue
			}
			pattern := rest[:end]
			for _, part := range strings.Split(pattern, "|") {
				part = strings.TrimPrefix(part, "^")
				part = strings.TrimSuffix(part, "$")
				if i := strings.Index(part, "/"); i >= 0 {
					part = part[:i]
				}
				part = strings.TrimSuffix(part, "$")
				if strings.HasPrefix(part, "Test") {
					selected[part] = true
				}
			}
			capturing = false
			continue
		}
		if strings.Contains(line, "- name:") {
			capturing = false
		}
	}
	return selected
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestParityGateRequiredModeRatchetTransitiveSelfTest pins FU-034: the
// ratchet must follow calls (and functions passed as values, e.g. to
// t.Run) transitively within the package, stop at the Mode/verdict entry
// points and classify them by their mode argument, and terminate on
// cycles. On the pre-FU-034 ratchet TestX and TestZ were not reported
// because only a selected test's own body was inspected.
func TestParityGateRequiredModeRatchetTransitiveSelfTest(t *testing.T) {
	src := "package cgoharness\n" +
		"func TestX(t *testing.T) { helperY(t) }\n" +
		"func helperY(t *testing.T) { runParityCase(t, tc, \"x\", src) }\n" +
		"func TestZ(t *testing.T) { t.Run(\"z\", helperW) }\n" +
		"func helperW(t *testing.T) { _ = parityReferenceSkipReason(err) }\n" +
		"func TestOK(t *testing.T) { helperOK(t) }\n" +
		"func helperOK(t *testing.T) { runParityCaseRequired(t, tc, \"x\", src); runParityCaseMode(t, tc, \"x\", src, true); _, _ = paritySetupVerdict(true, \"load\", err) }\n" +
		"func TestDiagMode(t *testing.T) { runParityCaseMode(t, tc, \"x\", src, false) }\n" +
		"func TestDiagVerdict(t *testing.T) { _, _ = paritySetupVerdict(false, \"load\", err) }\n" +
		"func TestDiagHighlight(t *testing.T) { helperHighlight(t) }\n" +
		"func helperHighlight(t *testing.T) { runHighlightParityForSourceMode(t, tc, src, false) }\n" +
		"func TestCycle(t *testing.T) { helperCycle(t) }\n" +
		"func helperCycle(t *testing.T) { helperCycle(t); runHighlightParity(t, tc) }\n"
	selected := map[string]bool{
		"TestX": true, "TestZ": true, "TestOK": true,
		"TestDiagMode": true, "TestDiagVerdict": true,
		"TestDiagHighlight": true, "TestCycle": true,
	}
	violations, err := parityGateTransitiveViolations([]parityGateSourceFile{{Name: "synthetic_test.go", Src: []byte(src)}}, selected)
	if err != nil {
		t.Fatalf("parityGateTransitiveViolations on synthetic source: %v", err)
	}
	assertContains := func(test, want string) {
		t.Helper()
		for _, got := range violations[test] {
			if got == want {
				return
			}
		}
		t.Fatalf("violations[%q] = %v, want it to contain %q (all violations: %v)", test, violations[test], want, violations)
	}
	assertContains("TestX", "runParityCase")
	assertContains("TestZ", "parityReferenceSkipReason")
	assertContains("TestDiagMode", "runParityCase")
	assertContains("TestDiagVerdict", "paritySetupVerdict")
	assertContains("TestDiagHighlight", "runHighlightParityForSource")
	assertContains("TestCycle", "runHighlightParity")
	if got, ok := violations["TestOK"]; ok && len(got) != 0 {
		t.Fatalf("violations[\"TestOK\"] = %v, want none for required-mode calls", got)
	}
}
