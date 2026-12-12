//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// parityGateDiagnosticExceptions lists merge-blocking selector tests that
// still call a diagnostic C-setup helper directly in their body. Each entry
// is an allow-listed exception only; the ratchet below fails if an entry
// stops calling a diagnostic helper (stale) or is no longer selected, so
// an exception must be removed in the same change that switches its test
// to the required runner. RF-2030o owns only the files it lists, so the
// switches for the GLR canary, cap-pressure, issue3, and corpus tests
// (all one-line changes to runParityCaseRequired in files outside that
// lane) are recorded here until their owning lanes land them.
var parityGateDiagnosticExceptions = map[string]string{
	"TestParityGLRCanaryGo":                          "switch runParityCase to runParityCaseRequired in parity_glr_canary_test.go (outside RF-2030o owned files)",
	"TestParityGLRCapPressureTopLanguages":           "switch runParityCase to runParityCaseRequired in parity_glr_cap_pressure_test.go (outside RF-2030o owned files)",
	"TestParityIssue3Repros":                         "switch runParityCase to runParityCaseRequired in parity_issue3_test.go (outside RF-2030o owned files)",
	"TestParityCorpusFreshParse":                     "switch runParityCase to runParityCaseRequired in parity_corpus_test.go (outside RF-2030o owned files)",
	"TestParityHighlightAllGrammars":                 "exhaustive all-grammars tier is diagnostic by design for non-curated languages",
	"TestParityKnownDegradedStructuralStillDiverges": "skip-list audit: a classified C load failure for an already-degraded entry is skip-eligible",
	"TestParityQuerySemantics":                       "per-language breadth probe: classified C load/SetLanguage failures skip that language",
	"TestParityRecoveryBoard":                        "per-language breadth board: classified C load/SetLanguage failures skip that language",
	"TestParityYAMLCorpus":                           "per-document corpus breadth: classified C load/SetLanguage failures skip that document",
	"TestParityYAMLCorpusStructural":                 "per-document corpus breadth: classified C load/SetLanguage failures skip that document",
	"TestParityYAMLCorpusSummary":                    "per-document corpus breadth: classified C load/SetLanguage failures skip that document",
}

// TestParityGateRequiredModeRatchet is a static ratchet: it parses the
// ci-parity-cgo-smoke and ci-parity-cgo-exhaustive* selectors in
// .github/workflows/ci.yml, then fails if any selected test's body calls
// a diagnostic entry point (runParityCase, runHighlightParity,
// runHighlightParityForSource, or parityReferenceSkipReason) without a
// listed exception above. The check is static, not runtime, so it does
// not depend on test execution order.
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

	forbidden := map[string]bool{
		"runParityCase":               true,
		"runHighlightParity":          true,
		"runHighlightParityForSource": true,
		"parityReferenceSkipReason":   true,
	}

	violations := map[string][]string{}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, entry.Name(), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil || !selected[fn.Name.Name] {
				continue
			}
			calls := map[string]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if id, ok := call.Fun.(*ast.Ident); ok && forbidden[id.Name] {
					calls[id.Name] = true
				}
				return true
			})
			if len(calls) > 0 {
				names := sortedKeys(calls)
				violations[fn.Name.Name] = append(violations[fn.Name.Name], names...)
			}
		}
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
